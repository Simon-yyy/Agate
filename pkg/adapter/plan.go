package adapter

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"agate/internal/templates"
	"agate/pkg/agent"
	"agate/pkg/harness"
)

// Entry 是只读计划的展示信息，不暴露待写正文或用户文件内容。
type Entry struct {
	Target  AgentTarget
	Path    string
	Action  string
	Tracked bool
	Note    string
}

// RuleFile 区分物理存在、Git 跟踪和内容受管；不宣称客户端已加载。
type RuleFile struct {
	Target     AgentTarget
	Path       string
	Tracked    bool
	Managed    bool
	Digest     string // 入口声明的来源版本；指针入口仍指向完整规约。
	BodyDigest string // 去除区块头和摘要声明后独立计算。
	BodyValid  bool
}

type plannedFile struct {
	entry  Entry
	before []byte
	after  []byte
	exists bool
	mode   os.FileMode
}

// Plan 将读取、冲突检查与写入分开；不提供跨文件事务或会话刷新保证。
type Plan struct {
	mu           sync.Mutex
	root         string
	files        []plannedFile
	inventory    []RuleFile
	diagnostics  []string
	allowTracked bool
	isGit        bool
	trackedFiles []string
}

func (p *Plan) Entries() []Entry {
	entries := make([]Entry, 0, len(p.files))
	for _, file := range p.files {
		entries = append(entries, file.entry)
	}
	return entries
}

func (p *Plan) Inventory() []RuleFile { return append([]RuleFile(nil), p.inventory...) }
func (p *Plan) Diagnostics() []string { return append([]string(nil), p.diagnostics...) }

func (p *Plan) HasConflicts() bool {
	for _, file := range p.files {
		if file.entry.Action == "conflict" {
			return true
		}
	}
	return false
}

// BuildPlan 只读取项目，所有目标都完成检查后调用方才能决定是否执行。
func BuildPlan(root string, rules []byte, targets []AgentTarget, custom map[string]agent.Profile, allowTracked bool) (*Plan, error) {
	profiles, err := agent.Profiles(custom)
	if err != nil {
		return nil, err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("解析项目目录失败: %w", err)
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("没有待分发目标，请显式指定 --targets")
	}
	if rules == nil {
		rules = templates.DefaultSkill
	}
	if emptyRules(rules) {
		return nil, fmt.Errorf("规约正文不能为空白")
	}
	if strings.Contains(string(rules), "<!-- agate:") {
		return nil, fmt.Errorf("规约正文不能包含 Agate 受管标记")
	}
	p := &Plan{root: root, allowTracked: allowTracked}
	if err := p.refreshGit(); err != nil {
		return nil, err
	}
	seen := make(map[string]AgentTarget)
	for _, target := range targets {
		profile, ok := profiles[target]
		if !ok {
			return nil, fmt.Errorf("未知工具 %q，请在项目配置中声明经确认的档案", target)
		}
		if previous, found := seen[profile.Path]; found {
			if previous != target {
				p.diagnostics = append(p.diagnostics, fmt.Sprintf("%s 与 %s 共用 %s，仅分发一次；各宿主 Hook 独立规划", previous, target, profile.Path))
			}
			continue
		}
		seen[profile.Path] = target
		file := plannedFile{entry: Entry{Target: target, Path: profile.Path, Action: "create"}, mode: 0644}
		full, pathErr := safeRulePath(root, profile.Path)
		if pathErr != nil {
			file.entry.Action, file.entry.Note = "conflict", pathErr.Error()
			p.files = append(p.files, file)
			continue
		}
		info, statErr := os.Lstat(full)
		if statErr == nil {
			if !info.Mode().IsRegular() {
				file.entry.Action, file.entry.Note = "conflict", "目标不是普通文件"
				p.files = append(p.files, file)
				continue
			}
			file.exists, file.mode = true, info.Mode().Perm()
			file.before, err = os.ReadFile(full)
			if err != nil {
				return nil, fmt.Errorf("读取规则入口 %s 失败: %w", profile.Path, err)
			}
		} else if !os.IsNotExist(statErr) {
			return nil, fmt.Errorf("检查规则入口 %s 失败: %w", profile.Path, statErr)
		}
		file.entry.Tracked, err = p.tracked(profile.Path)
		if err != nil {
			return nil, err
		}
		file.after, file.entry.Note, err = mergeRulesWithProfile(file.before, target, profile, rules)
		if err != nil {
			file.entry.Action, file.entry.Note = "conflict", err.Error()
		} else if file.exists && bytes.Equal(file.before, file.after) {
			file.entry.Action = "skip"
		} else if file.entry.Tracked && !allowTracked {
			file.entry.Action, file.entry.Note = "conflict", "已被 Git 跟踪；审阅计划后使用 --allow-tracked 明确允许修改"
		} else if file.exists {
			file.entry.Action = "update"
		}
		p.files = append(p.files, file)
	}
	if err := p.inspect(profiles, targets, ruleDigest(rules)); err != nil {
		return nil, err
	}
	return p, nil
}

// Apply 在任何写入前核对全部快照，防止旧计划覆盖期间的用户修改。
func (p *Plan) Apply() (applyErr error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.HasConflicts() {
		return fmt.Errorf("分发计划存在冲突，未写入任何规则")
	}
	allSkip := true
	for _, file := range p.files {
		if file.entry.Action != "skip" {
			allSkip = false
			break
		}
	}
	if allSkip {
		if err := p.refreshGit(); err != nil {
			return err
		}
		for _, file := range p.files {
			if err := p.checkSnapshot(file); err != nil {
				return err
			}
		}
		return nil
	}
	release, err := p.acquireDistributionLock()
	if err != nil {
		return err
	}
	defer func() {
		if err := release(); err != nil && applyErr == nil {
			applyErr = err
		}
	}()
	if err := p.refreshGit(); err != nil {
		return err
	}
	for _, file := range p.files {
		if err := p.checkSnapshot(file); err != nil {
			return err
		}
	}
	for _, file := range p.files {
		if file.entry.Action == "skip" {
			continue
		}
		if err := p.checkSnapshot(file); err != nil {
			return fmt.Errorf("分发中止，之前已写入的入口保留，请重新预览: %w", err)
		}
		full, err := safeRulePath(p.root, file.entry.Path)
		if err != nil {
			return err
		}
		if err := harness.WriteFileAtomic(full, file.after, file.mode); err != nil {
			return fmt.Errorf("写入 %s 失败，之前已写入的入口保留: %w", file.entry.Path, err)
		}
	}
	return nil
}

func (p *Plan) checkSnapshot(file plannedFile) error {
	full, err := safeRulePath(p.root, file.entry.Path)
	if err != nil {
		return err
	}
	current, readErr := os.ReadFile(full)
	if (!file.exists && !os.IsNotExist(readErr)) || (file.exists && (readErr != nil || !bytes.Equal(current, file.before))) {
		return fmt.Errorf("规则入口 %s 在计划生成后发生变化，请重新预览", file.entry.Path)
	}
	if file.exists {
		info, err := os.Lstat(full)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != file.mode {
			return fmt.Errorf("规则入口 %s 的类型或权限在计划生成后变化", file.entry.Path)
		}
	}
	tracked, err := p.tracked(file.entry.Path)
	if err != nil {
		return err
	}
	if tracked && !p.allowTracked && file.entry.Action != "skip" {
		return fmt.Errorf("规则入口 %s 现在已被 Git 跟踪，拒绝旧计划写入", file.entry.Path)
	}
	return nil
}

func (p *Plan) refreshGit() error {
	p.trackedFiles = nil
	probe := exec.Command("git", "-C", p.root, "rev-parse", "--is-inside-work-tree")
	out, err := probe.Output()
	if err == nil {
		p.isGit = strings.TrimSpace(string(out)) == "true"
		if p.isGit {
			lsCmd := exec.Command("git", "--literal-pathspecs", "-c", "core.quotepath=false", "-C", p.root, "ls-files", "-z")
			lsOut, lsErr := lsCmd.Output()
			if lsErr != nil {
				return fmt.Errorf("无法读取项目 Git 索引文件列表: %w", lsErr)
			}
			for _, item := range bytes.Split(lsOut, []byte{0}) {
				if len(item) > 0 {
					p.trackedFiles = append(p.trackedFiles, filepath.ToSlash(string(item)))
				}
			}
		}
		return nil
	}
	if _, statErr := os.Stat(filepath.Join(p.root, ".git")); statErr == nil || p.isGit {
		return fmt.Errorf("无法核对项目 Git 跟踪状态: %w", err)
	}
	return nil
}

// CheckPathTracked 供原生 Hook 与规则分发共用的 Git 跟踪核对入口。
func CheckPathTracked(root, relPath string) (bool, error) {
	// 目标可能已被索引以不同大小写登记，即便工作区文件暂时被删除也必须保护。
	cmd := exec.Command("git", "--no-optional-locks", "-C", root, "ls-files", "-z", "--", ":(icase,literal)"+filepath.ToSlash(relPath))
	out, err := cmd.Output()
	if err != nil {
		if _, statErr := os.Lstat(filepath.Join(root, ".git")); os.IsNotExist(statErr) {
			return false, nil
		}
		return false, fmt.Errorf("核对 %s 的 Git 跟踪状态失败: %w", relPath, err)
	}
	return len(out) > 0, nil
}

func (p *Plan) tracked(path string) (bool, error) {
	if !p.isGit {
		return false, nil
	}
	normPath := filepath.ToSlash(path)
	for _, entry := range p.trackedFiles {
		if entry == normPath {
			return true, nil
		}
	}
	targetFull := filepath.Join(p.root, filepath.FromSlash(normPath))
	targetInfo, targetErr := os.Stat(targetFull)
	for _, entry := range p.trackedFiles {
		if strings.EqualFold(entry, normPath) {
			if targetErr == nil {
				entryFull := filepath.Join(p.root, filepath.FromSlash(entry))
				if entryInfo, entryErr := os.Stat(entryFull); entryErr == nil && os.SameFile(targetInfo, entryInfo) {
					return true, nil
				}
			}
		}
	}
	cmd := exec.Command("git", "--literal-pathspecs", "-C", p.root, "ls-files", "--error-unmatch", "--", path)
	if _, err := cmd.Output(); err != nil {
		if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 1 {
			return false, nil
		}
		return false, fmt.Errorf("核对 %s 的 Git 跟踪状态失败: %w", path, err)
	}
	return true, nil
}

func safeRulePath(root, relative string) (string, error) {
	clean, err := agent.NormalizeRulePath(relative)
	if err != nil {
		return "", err
	}
	return noSymlinkPath(root, clean)
}

func noSymlinkPath(root, relative string) (string, error) {
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("项目根目录不存在、类型变化或被替换为符号链接")
	}
	if err := harness.CheckProjectPath(root, relative); err != nil {
		return "", err
	}
	return filepath.Join(root, filepath.FromSlash(relative)), nil
}

// acquireDistributionLock 仅串行化遵循本接口的规则写入，不替代任务锁或文件访问隔离。
func (p *Plan) acquireDistributionLock() (func() error, error) {
	relative := ".ai-memory/locks/rules-distribution.lock"
	full, err := noSymlinkPath(p.root, relative)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		return nil, err
	}
	full, err = noSymlinkPath(p.root, relative)
	if err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(full, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, fmt.Errorf("无法取得规则分发锁；已有初始化可能正在执行，请检查 %s: %w", relative, err)
	}
	info, err := lock.Stat()
	if err != nil {
		_ = lock.Close()
		_ = os.Remove(full)
		return nil, err
	}
	return func() error {
		if err := lock.Close(); err != nil {
			return fmt.Errorf("关闭规则分发锁失败: %w", err)
		}
		current, err := os.Lstat(full)
		if err != nil || !os.SameFile(info, current) {
			return fmt.Errorf("规则分发锁被外部修改，未自动删除: %s", relative)
		}
		if err := os.Remove(full); err != nil {
			return fmt.Errorf("释放规则分发锁失败: %w", err)
		}
		return nil
	}, nil
}

func markers(target AgentTarget) (string, string) {
	return "<!-- agate:" + string(target) + "-rules:start -->", "<!-- agate:" + string(target) + "-rules:end -->"
}

// 两个宿主共用同一正文。新入口采用 IDE 标记，存量 CLI 标记沿用原归属。
func ruleOwner(target AgentTarget, text string) AgentTarget {
	if target != agent.Antigravity && target != agent.AntigravityCLI {
		return target
	}
	start, end := markers(agent.AntigravityCLI)
	if strings.Contains(text, start) || strings.Contains(text, end) {
		return agent.AntigravityCLI
	}
	return agent.Antigravity
}

func ruleHeading(target AgentTarget) string {
	if target == TargetCodex {
		return "## Agate Codex Guardrails"
	}
	return "## Agate " + string(target) + " Guardrails"
}

func managedRange(existing string, target AgentTarget) (int, int, error) {
	startMarker, endMarker := markers(target)
	starts, ends := strings.Count(existing, startMarker), strings.Count(existing, endMarker)
	if starts == 0 && ends == 0 {
		return -1, -1, nil
	}
	start, end := strings.Index(existing, startMarker), strings.Index(existing, endMarker)
	if starts != 1 || ends != 1 || end < start {
		return 0, 0, fmt.Errorf("%s 受管区块标记不完整、重复或顺序错误", target)
	}
	return start, end + len(endMarker), nil
}

func ruleDigest(rules []byte) string {
	normalized := strings.TrimSpace(strings.ReplaceAll(string(rules), "\r\n", "\n"))
	return fmt.Sprintf("%x", sha256.Sum256([]byte(normalized)))
}

func hasForeignManagedMarkers(text string, target AgentTarget) bool {
	startMarker, endMarker := markers(target)
	search := text
	for {
		idx := strings.Index(search, "<!-- agate:")
		if idx < 0 {
			return false
		}
		rest := search[idx:]
		endIdx := strings.Index(rest, "-->")
		if endIdx < 0 {
			return false
		}
		token := rest[:endIdx+3]
		if (strings.HasSuffix(token, "-rules:start -->") || strings.HasSuffix(token, "-rules:end -->")) &&
			token != startMarker && token != endMarker {
			return true
		}
		search = rest[endIdx+3:]
	}
}

func pointerBody() string {
	return strings.Join([]string{
		"本文件为 Agate 轻量引导指针入口。处理本仓库任何任务前，必须严格执行以下规约：",
		"1. **3-Hop 寻路**：按顺序读取 `MAP.md` (架构地图) -> `contexts/context.md` (技术契约) -> `AGENTS.md` (核心规约)，再进入目标源码，严禁全仓盲扫。",
		"2. **两阶段硬门禁与指令语义扩写**：遇到未显式指明具体文件/模块的简短指令时，须先调用 `agate prompt \"<原始指令>\"`（支持 `-s <路径>` 显式纠偏与 `--no-dirty` 排除脏文件）锚定四源物理现场；清晰指令免调命令并收敛隐式展开；首轮回复开头必须输出 `【指令语义解码与隐式需求展开 (Intent Expansion)】` 四要素块、精简方案与拟改动文件清单；只读查询直通回答，修改任务提示用户确认“执行”或指出解码偏差，收到纠偏意见必须重新解码对齐并再次等待“执行”，严禁抢跑改代码。",
		"3. **闭环验证**：代码落盘后必须调用 `agate verify` 通过自检；未获显式指令严禁执行 git commit/push 等外溢操作。",
	}, "\n")
}

func splitFrontmatter(text string) (string, string, bool) {
	var firstEnd int
	if strings.HasPrefix(text, "---\r\n") {
		firstEnd = 5
	} else if strings.HasPrefix(text, "---\n") {
		firstEnd = 4
	} else {
		return "", text, false
	}
	pos := firstEnd
	for pos < len(text) {
		nextNL := strings.IndexByte(text[pos:], '\n')
		var line string
		var lineEnd int
		if nextNL < 0 {
			line = strings.TrimSuffix(text[pos:], "\r")
			lineEnd = len(text)
		} else {
			line = strings.TrimSuffix(text[pos:pos+nextNL], "\r")
			lineEnd = pos + nextNL
		}
		if line == "---" {
			return text[:lineEnd], text[lineEnd:], true
		}
		if nextNL < 0 {
			break
		}
		pos = pos + nextNL + 1
	}
	return "", text, false
}

func mergeRules(existing []byte, target AgentTarget, rules []byte) ([]byte, string, error) {
	return mergeRulesWithProfile(existing, target, agent.Profile{Format: "markdown"}, rules)
}

func mergeRulesWithProfile(existing []byte, target AgentTarget, profile agent.Profile, rules []byte) ([]byte, string, error) {
	text := string(existing)
	target = ruleOwner(target, text)
	if hasForeignManagedMarkers(text, target) {
		return nil, "", fmt.Errorf("包含其他工具的受管区块标记，拒绝混入")
	}
	start, end, err := managedRange(text, target)
	if err != nil {
		return nil, "", err
	}
	if start >= 0 {
		if _, err := inspectManagedBody(text[start:end], target, profile); err != nil {
			return nil, "", err
		}
	}
	newline := "\n"
	if strings.Contains(text, "\r\n") {
		newline = "\r\n"
	}
	startMarker, endMarker := markers(target)
	body := strings.TrimSpace(strings.ReplaceAll(string(rules), "\r\n", "\n"))
	if profile.Format == "pointer" {
		body = pointerBody()
	}
	heading := ruleHeading(target)
	block := startMarker + newline + heading + newline + "<!-- agate:rules-sha256:" + ruleDigest(rules) + " -->" + newline + strings.ReplaceAll(body, "\n", newline) + newline + endMarker

	if profile.Format == "frontmatter-md" {
		fmBlock, rest, hasFM := splitFrontmatter(text)
		if hasFM {
			if start >= 0 {
				if start < len(fmBlock) {
					return nil, "", fmt.Errorf("%s 受管区块标记不能位于 YAML Frontmatter 内部", target)
				}
				return []byte(text[:start] + block + text[end:]), "仅更新受管区块，保留 Frontmatter 与用户内容", nil
			}
			if strings.TrimSpace(rest) == "" {
				return []byte(fmBlock + newline + newline + block + newline), "保留已有 Frontmatter 并建立受管区块", nil
			}
			separator := newline + newline
			if strings.HasSuffix(text, newline) {
				separator = newline
			}
			return []byte(text + separator + block + newline), "保留已有 Frontmatter 与原正文并追加受管区块；请核验原规则是否重复或冲突", nil
		}
		fmContent := strings.TrimSpace(strings.ReplaceAll(profile.Frontmatter, "\r\n", "\n"))
		if fmContent == "" {
			fmContent = "description: Agate Engineering Guardrails\nalwaysApply: true"
		}
		generatedFM := "---" + newline + strings.ReplaceAll(fmContent, "\n", newline) + newline + "---"
		if start >= 0 {
			updated := strings.TrimLeft(text[:start]+block+text[end:], "\r\n")
			return []byte(generatedFM + newline + newline + updated), "补齐 Frontmatter 并更新受管区块，保留用户内容", nil
		}
		if len(bytes.TrimSpace(existing)) == 0 {
			return []byte(generatedFM + newline + newline + block + newline), "建立 Frontmatter 与受管区块", nil
		}
		separator := newline + newline
		if strings.HasSuffix(text, newline) {
			separator = newline
		}
		return []byte(generatedFM + newline + newline + text + separator + block + newline), "生成 Frontmatter、保留原正文并追加受管区块；请核验原规则是否重复或冲突", nil
	}

	if start >= 0 {
		return []byte(text[:start] + block + text[end:]), "仅更新受管区块，保留用户内容", nil
	}
	if len(bytes.TrimSpace(existing)) == 0 {
		return []byte(block + newline), "建立受管区块", nil
	}
	separator := newline + newline
	if strings.HasSuffix(text, newline) {
		separator = newline
	}
	return []byte(text + separator + block + newline), "保留原正文并追加受管区块；请核验原规则是否重复或冲突", nil
}

// inspectManagedBody 只接收经 managedRange 校验的单个区块。旧版无摘要的
// 区块可升级，但其内容不能据此断言为已验证；指针正文不能与完整来源直接比较。
func inspectManagedBody(block string, owner AgentTarget, profile agent.Profile) (RuleFile, error) {
	start, end := markers(owner)
	text := strings.ReplaceAll(block[len(start):len(block)-len(end)], "\r\n", "\n")
	file := RuleFile{Managed: true}
	heading, rest, _ := strings.Cut(strings.TrimPrefix(text, "\n"), "\n")
	const prefix = "<!-- agate:rules-sha256:"
	if !strings.Contains(text, prefix) && heading != ruleHeading(owner) {
		file.BodyDigest = ruleDigest([]byte(text))
		return file, nil
	}
	line, body, found := strings.Cut(rest, "\n")
	file.BodyDigest = ruleDigest([]byte(body))
	if !found || heading != ruleHeading(owner) || !strings.HasPrefix(line, prefix) || !strings.HasSuffix(line, " -->") {
		return file, fmt.Errorf("受管正文标题或来源摘要缺失、格式异常，请人工核对后重试")
	}
	declared := strings.TrimSuffix(strings.TrimPrefix(line, prefix), " -->")
	if _, err := hex.DecodeString(declared); err != nil || len(declared) != sha256.Size*2 {
		return file, fmt.Errorf("受管正文来源摘要无效，请人工核对后重试")
	}
	file.Digest = declared
	want := declared
	if profile.Format == "pointer" {
		want = ruleDigest([]byte(pointerBody()))
	}
	file.BodyValid = file.BodyDigest == want
	if !file.BodyValid {
		return file, fmt.Errorf("受管正文有差异（实际 %s，预期 %s），请先备份并核对手工修改，未自动覆盖", file.BodyDigest, want)
	}
	return file, nil
}

func (p *Plan) inspect(profiles map[agent.Kind]agent.Profile, targets []AgentTarget, digest string) error {
	names := make([]string, 0, len(profiles))
	for name := range profiles {
		names = append(names, string(name))
	}
	sort.Strings(names)
	present := make(map[string]bool)
	var codexDigest string
	for _, name := range names {
		profile := profiles[agent.Kind(name)]
		if present[profile.Path] {
			continue
		}
		full, err := safeRulePath(p.root, profile.Path)
		if err != nil {
			p.diagnostics = append(p.diagnostics, name+" 入口无法安全检查: "+err.Error())
			continue
		}
		data, err := os.ReadFile(full)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			p.diagnostics = append(p.diagnostics, name+" 入口无法读取，加载关系未知")
			continue
		}
		tracked, err := p.tracked(profile.Path)
		if err != nil {
			return err
		}
		text := string(data)
		owner := ruleOwner(AgentTarget(name), text)
		file := RuleFile{}
		start, end, checkErr := managedRange(text, owner)
		if checkErr == nil && start >= 0 {
			file, checkErr = inspectManagedBody(text[start:end], owner, profile)
		}
		if checkErr != nil {
			p.diagnostics = append(p.diagnostics, profile.Path+" "+checkErr.Error())
		}
		file.Target, file.Path, file.Tracked = owner, profile.Path, tracked
		if owner == TargetCodex && file.BodyValid {
			codexDigest = file.Digest
		}
		p.inventory = append(p.inventory, file)
		present[profile.Path] = true
		if file.Digest != "" && file.Digest != digest {
			p.diagnostics = append(p.diagnostics, profile.Path+" 声明的来源版本与待分发规约不同；只更新所选目标，不代表全部入口同版")
		}
	}
	for _, file := range p.files {
		if file.entry.Action != "conflict" {
			present[file.entry.Path] = true
			if file.entry.Target == TargetCodex {
				codexDigest = digest
			}
		}
	}
	selectedSet := make(map[AgentTarget]bool, len(targets))
	for _, target := range targets {
		selectedSet[target] = true
	}
	seenDiag := make(map[string]bool)
	addDiag := func(msg string) {
		if !seenDiag[msg] {
			seenDiag[msg] = true
			p.diagnostics = append(p.diagnostics, msg)
		}
	}
	for _, target := range targets {
		profile := profiles[target]
		if profile.Format == "pointer" && codexDigest != digest {
			addDiag(profile.Path + " 的指针目标 AGENTS.md 缺失、正文未核实或来源版本不同，请核对后再使用该指针")
		}
		addDiag(fmt.Sprintf("%s: 仅确认规则写入路径，客户端加载及会话刷新未验证 (来源: %s，适用版本: %s)", target, profile.Source, versionLabel(profile.Version)))
		for _, read := range profile.Reads {
			if read == profile.Path {
				continue
			}
			full, err := safeRulePath(p.root, read)
			if err != nil {
				addDiag(fmt.Sprintf("%s 的声明读取入口 %s 无法安全核验", target, read))
				continue
			}
			if _, err := os.Stat(full); err == nil || present[read] {
				addDiag(fmt.Sprintf("%s 可能同时读取 %s 与 %s；请核验实际版本、配置和规则冲突", target, profile.Path, read))
			}
		}
		for _, name := range names {
			otherTarget := AgentTarget(name)
			if otherTarget == target || selectedSet[otherTarget] {
				continue
			}
			otherProfile := profiles[otherTarget]
			if !present[otherProfile.Path] || otherProfile.Path == profile.Path {
				continue
			}
			for _, read := range otherProfile.Reads {
				if read == profile.Path {
					addDiag(fmt.Sprintf("项目中已存在 %s (%s)，该工具可能同时读取 %s；请核验实际版本、配置和规则冲突", otherTarget, otherProfile.Path, profile.Path))
				}
			}
		}
	}
	return nil
}

func versionLabel(version string) string {
	if version == "" {
		return "未核验"
	}
	return version
}
