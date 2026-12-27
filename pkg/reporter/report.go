package reporter

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"agate/internal/templates"
	"agate/pkg/config"
	"agate/pkg/git"
	"agate/pkg/guard"
	"agate/pkg/harness"
	"agate/pkg/verification"
)

// CheckStatus 明确区分静态审计与动态测试的执行结论
const (
	CheckPassed  = "passed"
	CheckFailed  = "failed"
	CheckBlocked = "blocked"
	CheckSkipped = "skipped"
)

const EvidenceSchemaVersion = "2"

// PolicyDigest 仅对生效的静态规则和有序验证命令取摘要，不输出命令、配置路径和原始值。
func PolicyDigest(cfg config.Config) string {
	data, _ := json.Marshal(struct {
		Guard  config.GuardConfig
		Verify config.VerifyConfig
	}{cfg.Guard, cfg.Verify})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// DiffLine 表示格式化后的单行 Git Diff
type DiffLine struct {
	Type    string // "add", "del", "hunk", "file", "plain"
	Content string
}

// ReportData 汇聚自包含审查报告所需全部数据模型
type ReportData struct {
	ProjectName    string
	GeneratedAt    string
	GitBranch      string
	GitCommit      string
	Status         string // "PASS", "PARTIAL", or "FAIL"
	TotalDuration  string
	TaskContent    string
	ContextContent string
	ContextSource  string
	ContextError   string
	SchemaVersion  string
	DiffStatus     string
	AuditResult    *guard.AuditResult
	AuditError     string
	StaticStatus   string
	StaticReason   string
	TestOutput     string
	TestPassed     bool
	TestExecuted   bool
	DynamicStatus  string
	DynamicReason  string
	IsStaged       bool
	DiffSource     string
	DiffError      string
	GitDiffLines   []DiffLine
	TaskID         string
	RelayRole      string
	SnapshotDigest string
	VerifyMode     string
	ToolVersion    string
	PolicyDigest   string
	HTMLDigest     string `json:"-"`
}

// ReportOptions 导出选项
type ReportOptions struct {
	RootDir           string
	OutputFile        string // 可选，若为空则自动输出至 .ai-memory/reviews/
	Staged            bool
	StagedBaseTreeOID string // 可选，锁定 --staged 验证时的基线树 OID
	StagedTreeOID     string // 可选，锁定 --staged 验证时的固定 Git Tree OID
	CommitRef         string // 可选，锁定 --commit 验证时的指定 Git 提交引用
	GitBranch         string // 可选，冻结报告生成前的 Git 分支名
	GitCommit         string // 可选，冻结报告生成前的 Git 短 Hash
	SkipGuard         bool
	Shareable         bool // 可分享 / CI 产物模式：限制私有看板原文与超长日志
	TestOutput        string
	TestPassed        bool
	TestExecuted      bool
	ForceFail         bool
	AuditError        string
	StaticStatus      string
	StaticReason      string
	DynamicStatus     string
	DynamicReason     string
	Duration          string
	AuditResult       *guard.AuditResult
	DiffBase          string
	DiffHead          string
	DiffSource        string
	TaskID            string
	RelayRole         string
	SnapshotDigest    string
	VerifyMode        string
	ToolVersion       string
	PolicyDigest      string
}

const maxShareableDiffLines = 600
const maxReportTestLogLines = 300

func unquoteDiffPath(raw string) string {
	p := strings.TrimSpace(raw)
	if len(p) >= 2 && p[0] == '"' && p[len(p)-1] == '"' {
		if unquoted, err := strconv.Unquote(p); err == nil {
			p = unquoted
		}
	}
	return strings.TrimSpace(p)
}

func splitQuotedPrefix(s string) (token string, rest string) {
	if !strings.HasPrefix(s, `"`) {
		return "", s
	}
	escaped := false
	for i := 1; i < len(s); i++ {
		if escaped {
			escaped = false
			continue
		}
		if s[i] == '\\' {
			escaped = true
			continue
		}
		if s[i] == '"' {
			return s[:i+1], strings.TrimSpace(s[i+1:])
		}
	}
	return s, ""
}

func parseGitDiffHeaderPair(rest string) []string {
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return nil
	}
	if strings.HasPrefix(rest, `"`) {
		first, rem := splitQuotedPrefix(rest)
		if rem != "" {
			return []string{first, rem}
		}
		return []string{first}
	}
	if idx := strings.Index(rest, ` "b/`); idx >= 0 {
		return []string{rest[:idx], rest[idx+1:]}
	}
	if idx := strings.Index(rest, " b/"); idx >= 0 {
		return []string{rest[:idx], rest[idx+1:]}
	}
	return []string{rest}
}

func extractDiffHeaderPaths(sec []string) []string {
	var paths []string
	for _, rawLine := range sec {
		line := strings.TrimSuffix(rawLine, "\r")
		if strings.HasPrefix(line, "@@") {
			break
		}
		switch {
		case strings.HasPrefix(line, "diff --git "):
			paths = append(paths, parseGitDiffHeaderPair(strings.TrimPrefix(line, "diff --git "))...)
		case strings.HasPrefix(line, "rename from "):
			paths = append(paths, strings.TrimPrefix(line, "rename from "))
		case strings.HasPrefix(line, "rename to "):
			paths = append(paths, strings.TrimPrefix(line, "rename to "))
		case strings.HasPrefix(line, "copy from "):
			paths = append(paths, strings.TrimPrefix(line, "copy from "))
		case strings.HasPrefix(line, "copy to "):
			paths = append(paths, strings.TrimPrefix(line, "copy to "))
		case strings.HasPrefix(line, "--- "):
			p := strings.SplitN(strings.TrimPrefix(line, "--- "), "\t", 2)[0]
			paths = append(paths, p)
		case strings.HasPrefix(line, "+++ "):
			p := strings.SplitN(strings.TrimPrefix(line, "+++ "), "\t", 2)[0]
			paths = append(paths, p)
		case strings.HasPrefix(line, "Binary files ") && strings.HasSuffix(line, " differ"):
			body := strings.TrimSuffix(strings.TrimPrefix(line, "Binary files "), " differ")
			if parts := strings.SplitN(body, " and ", 2); len(parts) == 2 {
				paths = append(paths, parts[0], parts[1])
			}
		}
	}
	return paths
}

func isSensitiveDiffPath(rawPath string, shareable bool) bool {
	p := strings.ReplaceAll(unquoteDiffPath(rawPath), "\\", "/")
	if p == "" || p == "/dev/null" {
		return false
	}
	if strings.HasPrefix(p, "a/") {
		p = strings.TrimPrefix(p, "a/")
	} else if strings.HasPrefix(p, "b/") {
		p = strings.TrimPrefix(p, "b/")
	}
	norm := strings.ToLower(path.Clean(p))
	if norm == "." || norm == "/" || norm == "/dev/null" {
		return false
	}
	base := path.Base(norm)
	// 团队策略可以受版本控制，但共享报告不得经命令配置补丁暴露原始参数。
	if shareable && (norm == config.FileName || strings.HasSuffix(norm, "/"+config.FileName)) {
		return true
	}
	if _, matched := guard.ForbiddenPrivatePath(norm); matched {
		return true
	}
	if strings.HasSuffix(base, ".pem") || strings.HasSuffix(base, ".key") {
		return true
	}
	if strings.Contains(base, "id_rsa") || strings.Contains(base, "id_ed25519") {
		return true
	}
	return false
}

// isSensitiveDiffSection 逐路径核验 Diff 文件头（含 diff --git、rename/copy、---/+++），任一路径命中敏感规则即整节抑制。
func isSensitiveDiffSection(sec []string, shareable bool) bool {
	paths := extractDiffHeaderPaths(sec)
	if len(paths) > 0 {
		for _, p := range paths {
			if isSensitiveDiffPath(p, shareable) {
				return true
			}
		}
		return false
	}
	if len(sec) == 0 {
		return false
	}
	lower := strings.ToLower(sec[0])
	for _, pat := range []string{"task.md", "memory.md", ".env", ".agate/config.local.toml", ".pem", ".key", "id_rsa", "id_ed25519", ".agate.bak"} {
		if strings.Contains(lower, pat) {
			return true
		}
	}
	return false
}

// ParseDiffLines 解析原始 git diff 文本为带类型的行流（按文件块执行多行敏感值脱敏与敏感文件抑制）
func ParseDiffLines(rawDiff string) []DiffLine {
	return parseDiffLines(rawDiff, false)
}

func parseDiffLines(rawDiff string, shareable bool) []DiffLine {
	if strings.TrimSpace(rawDiff) == "" {
		return nil
	}

	rawLines := strings.Split(rawDiff, "\n")
	var sections [][]string
	for _, line := range rawLines {
		if strings.HasPrefix(line, "diff --git") || len(sections) == 0 {
			sections = append(sections, []string{line})
		} else {
			last := len(sections) - 1
			sections[last] = append(sections[last], line)
		}
	}

	var lines []DiffLine
	for _, sec := range sections {
		if len(sec) == 0 {
			continue
		}
		header := sec[0]
		if strings.HasPrefix(header, "diff --git") && isSensitiveDiffSection(sec, shareable) {
			lines = append(lines, DiffLine{
				Type:    "file",
				Content: guard.MaskSensitiveText(header),
			})
			lines = append(lines, DiffLine{
				Type:    "plain",
				Content: "  [已脱敏：检测到敏感配置文件，已抑制 Diff 详细行内容]",
			})
			continue
		}

		// 按完整文件切片执行多行脱敏，确保跨行 PEM 与截断私钥不按单行切散
		maskedSection := guard.MaskSensitiveText(strings.Join(sec, "\n"))
		for _, line := range strings.Split(maskedSection, "\n") {
			t := "plain"
			switch {
			case strings.HasPrefix(line, "diff --git"):
				t = "file"
			case strings.HasPrefix(line, "@@"):
				t = "hunk"
			case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
				t = "add"
			case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
				t = "del"
			}
			lines = append(lines, DiffLine{
				Type:    t,
				Content: line,
			})
		}
	}

	return lines
}

func sanitizeReportData(data *ReportData, shareable bool) {
	if data == nil {
		return
	}
	data.TaskContent = guard.MaskSensitiveText(data.TaskContent)
	data.ContextContent = guard.MaskSensitiveText(data.ContextContent)
	data.ContextSource = guard.MaskSensitiveText(data.ContextSource)
	data.ContextError = guard.MaskSensitiveText(data.ContextError)
	data.DiffSource = guard.MaskSensitiveText(data.DiffSource)
	data.TestOutput = guard.MaskSensitiveText(data.TestOutput)
	data.StaticReason = guard.MaskSensitiveText(data.StaticReason)
	data.DynamicReason = guard.MaskSensitiveText(data.DynamicReason)
	data.DiffError = guard.MaskSensitiveText(data.DiffError)
	data.AuditError = guard.MaskSensitiveText(data.AuditError)

	if shareable {
		if data.TaskContent != "" {
			if data.TaskID != "" {
				data.TaskContent = fmt.Sprintf("[可分享/CI 报告策略已脱敏省略私有 TASK.md 正文；任务标识: %s]", data.TaskID)
			} else {
				data.TaskContent = "[可分享/CI 报告策略已脱敏省略私有 TASK.md 正文]"
			}
		}
		if data.ContextContent != "" {
			lines := strings.Split(data.ContextContent, "\n")
			if len(lines) > 60 {
				data.ContextContent = strings.Join(lines[:60], "\n") + "\n... [可分享报告已截断超长契约正文]"
			}
		}
		if len(data.GitDiffLines) > maxShareableDiffLines {
			truncated := append([]DiffLine(nil), data.GitDiffLines[:maxShareableDiffLines]...)
			truncated = append(truncated, DiffLine{
				Type:    "plain",
				Content: fmt.Sprintf("... [可分享报告已截断剩余 %d 行 Diff]", len(data.GitDiffLines)-maxShareableDiffLines),
			})
			data.GitDiffLines = truncated
		}
	}

	if data.TestOutput != "" {
		lines := strings.Split(strings.ReplaceAll(data.TestOutput, "\r\n", "\n"), "\n")
		if len(lines) > maxReportTestLogLines {
			data.TestOutput = fmt.Sprintf("... (前 %d 行已截断，仅保留尾部 %d 行) ...\n%s",
				len(lines)-maxReportTestLogLines, maxReportTestLogLines, strings.Join(lines[len(lines)-maxReportTestLogLines:], "\n"))
		}
	}

	for i := range data.GitDiffLines {
		data.GitDiffLines[i].Content = guard.MaskSensitiveText(data.GitDiffLines[i].Content)
	}
	if data.AuditResult != nil {
		for i := range data.AuditResult.Violations {
			data.AuditResult.Violations[i].LineContent = guard.MaskSensitiveText(data.AuditResult.Violations[i].LineContent)
			data.AuditResult.Violations[i].Message = guard.MaskSensitiveText(data.AuditResult.Violations[i].Message)
		}
	}
}

// RenderHTML 编译模板生成最终的自包含 HTML 字符串（包含渲染前的集中脱敏保护）
func RenderHTML(data *ReportData) (string, error) {
	if data == nil {
		data = &ReportData{}
	}
	if data.AuditResult == nil {
		data.AuditResult = &guard.AuditResult{}
	}
	sanitizeReportData(data, false)

	tmpl, err := template.New("review").Parse(string(templates.ReviewHtmlTpl))
	if err != nil {
		return "", fmt.Errorf("解析 HTML 审查模板失败: %w", err)
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("渲染审查报告模板失败: %w", err)
	}

	return guard.MaskSensitiveText(buf.String()), nil
}

func resolveDiff(root string, opts ReportOptions) ([]DiffLine, string, string, bool) {
	inGitRepo := false
	if _, err := git.GetGitCommonDir(root); err == nil {
		inGitRepo = true
	} else if _, err := git.GetRepoRoot(root); err == nil {
		inGitRepo = true
	}
	if !inGitRepo {
		return nil, "Git 不可用（当前目录非 Git 仓库）", "当前目录不是有效的 Git 仓库，未采集代码变更 Diff", false
	}

	if strings.TrimSpace(opts.DiffBase) != "" && strings.TrimSpace(opts.DiffHead) != "" {
		raw, err := git.GetGitDiffRange(opts.DiffBase, opts.DiffHead, root)
		src := opts.DiffSource
		if src == "" {
			src = fmt.Sprintf("CI 范围 (%s..%s)", opts.DiffBase, opts.DiffHead)
		}
		if err != nil {
			return nil, src, err.Error(), true
		}
		return parseDiffLines(raw, opts.Shareable), src, "", false
	}

	if strings.TrimSpace(opts.CommitRef) != "" {
		raw, shortSHA, err := git.GetGitCommitDiff(opts.CommitRef, root)
		src := opts.DiffSource
		if src == "" {
			label := shortSHA
			if label == "" {
				label = strings.TrimSpace(opts.CommitRef)
			}
			src = fmt.Sprintf("提交快照 (%s)", label)
		}
		if err != nil {
			return nil, src, err.Error(), true
		}
		return parseDiffLines(raw, opts.Shareable), src, "", false
	}

	if strings.TrimSpace(opts.StagedTreeOID) != "" {
		var raw string
		var err error
		if strings.TrimSpace(opts.StagedBaseTreeOID) != "" {
			raw, err = git.GetGitDiffBetweenTrees(opts.StagedBaseTreeOID, opts.StagedTreeOID, root)
		} else {
			raw, err = git.GetGitDiffToTree(opts.StagedTreeOID, root)
		}
		src := opts.DiffSource
		if src == "" {
			shortOID := strings.TrimSpace(opts.StagedTreeOID)
			if len(shortOID) > 12 {
				shortOID = shortOID[:12]
			}
			src = fmt.Sprintf("暂存区快照 (%s)", shortOID)
		}
		if err != nil {
			return nil, src, err.Error(), true
		}
		return parseDiffLines(raw, opts.Shareable), src, "", false
	}

	src := opts.DiffSource
	if src == "" {
		if opts.Staged {
			src = "暂存区 (Staged Index)"
		} else {
			src = "工作区 (Working Tree)"
		}
	}
	raw, err := git.GetGitDiff(opts.Staged, root)
	if err != nil {
		return nil, src, err.Error(), true
	}
	return parseDiffLines(raw, opts.Shareable), src, "", false
}

// readReportContext 在快照缺失文件或读取失败时绝不回退到当前工作区。
func readReportContext(root string, opts ReportOptions) (body, source, issue string) {
	const rel = "contexts/context.md"
	var raw []byte
	var err error
	switch {
	case opts.CommitRef != "":
		source = "提交快照 " + opts.CommitRef
		raw, err = guard.ReadSnapshotDocument(root, opts.CommitRef, rel)
	case opts.StagedTreeOID != "":
		source = "暂存树快照 " + opts.StagedTreeOID
		raw, err = guard.ReadSnapshotDocument(root, opts.StagedTreeOID, rel)
	case opts.DiffBase != "" && opts.DiffHead != "":
		source = "比较目标 " + opts.DiffHead
		raw, err = guard.ReadSnapshotDocument(root, opts.DiffHead, rel)
	case opts.Staged:
		source = "生成报告时的 Git 索引"
		raw, err = guard.ReadSnapshotDocument(root, "", rel)
	default:
		source = "生成报告时的工作区"
		err = harness.CheckProjectPath(root, rel)
		if err == nil {
			raw, err = os.ReadFile(filepath.Join(root, rel))
		}
	}
	if err != nil && !os.IsNotExist(err) {
		return "", source, fmt.Sprintf("无法读取技术契约: %v", err)
	}
	return strings.TrimSpace(string(raw)), source, ""
}

// BuildReport 自动化采集数据、脱敏、编译并安全原子输出 HTML 报告至目标路径
func BuildReport(opts ReportOptions) (string, *ReportData, error) {
	root := opts.RootDir
	if root == "" {
		root = "."
	}

	repoRoot, err := git.GetRepoRoot(root)
	if err == nil && repoRoot != "" {
		root = repoRoot
	}

	absRoot, err := filepath.Abs(root)
	if err != nil {
		absRoot = root
	}
	projectName := filepath.Base(absRoot)

	// 1. 采集 Git 元数据（优先使用上游已锁定的快照元数据，避免测试期间工作树或 HEAD 漂移）
	branch := strings.TrimSpace(opts.GitBranch)
	commit := strings.TrimSpace(opts.GitCommit)
	if opts.CommitRef != "" {
		if branch == "" {
			branch = "提交快照"
		}
		if commit == "" {
			commit = opts.CommitRef
		}
	} else if opts.DiffBase != "" && opts.DiffHead != "" {
		if branch == "" {
			branch = "比较目标"
		}
		if commit == "" {
			commit = opts.DiffHead
		}
	} else if branch == "" || commit == "" {
		liveBranch, liveCommit, _ := git.GetGitMetadata(root)
		if branch == "" {
			branch = liveBranch
		}
		if commit == "" {
			commit = liveCommit
		}
	}

	// 2. 工作区任务仅作现场参考，契约附录必须与被测快照同源。
	taskContent := ""
	if opts.Shareable {
		taskContent = "[可分享/CI 报告策略已脱敏省略私有 TASK.md 正文]"
	} else if harness.CheckProjectPath(root, "TASK.md") == nil {
		if taskData, err := os.ReadFile(filepath.Join(root, "TASK.md")); err == nil {
			taskContent = strings.TrimSpace(string(taskData))
		}
	}
	contextContent, contextSource, contextError := readReportContext(root, opts)

	// 3. 采集或复用 Phase 0 静态审计结果（严禁在 SkipGuard 模式下私自补跑审计覆盖上游跳过决定）
	auditResult := opts.AuditResult
	auditError := strings.TrimSpace(opts.AuditError)
	staticStatus := strings.TrimSpace(opts.StaticStatus)
	staticReason := strings.TrimSpace(opts.StaticReason)

	if opts.SkipGuard {
		if auditResult == nil {
			auditResult = &guard.AuditResult{}
		}
		if staticStatus == "" {
			staticStatus = CheckSkipped
		}
		if staticReason == "" {
			staticReason = "已启用 --skip-guard 跳过 Phase 0 静态审计"
		}
	} else {
		if auditResult == nil {
			if opts.CommitRef != "" || opts.StagedTreeOID != "" || (opts.DiffBase != "" && opts.DiffHead != "") {
				// 缺少上游冻结审计时，不能从当前工作区或实时索引补造历史证据。
				auditResult = &guard.AuditResult{}
				if staticStatus == "" || staticStatus == CheckPassed {
					staticStatus = CheckSkipped
					staticReason = "缺少目标快照的静态审计结果"
				}
			} else if opts.Staged {
				if _, repoErr := git.GetGitCommonDir(root); repoErr == nil {
					changes, chErr := git.GetStagedChanges(root)
					if chErr != nil {
						auditError = fmt.Sprintf("读取 Git 暂存区失败: %v", chErr)
						auditResult = &guard.AuditResult{}
						staticStatus = CheckFailed
					} else {
						entries := make([]guard.StagedEntry, 0, len(changes))
						for _, ch := range changes {
							entries = append(entries, guard.StagedEntry{
								Status:  ch.Status,
								Path:    ch.Path,
								OldPath: ch.OldPath,
							})
						}
						auditResult = guard.RunStagedChangesAudit(root, entries)
					}
				} else {
					auditError = "当前目录不在 Git 仓库，无法执行暂存区静态审计"
					auditResult = &guard.AuditResult{}
					staticStatus = CheckFailed
				}
			} else {
				auditResult = guard.RunPreflightAudit(root)
			}
		}
		if staticStatus == "" {
			if auditError != "" {
				staticStatus = CheckFailed
			} else if auditResult.HasErrors() {
				staticStatus = CheckBlocked
			} else {
				staticStatus = CheckPassed
			}
		}
	}

	// 4. 采集 Git Diff（严格区分非 Git 环境、采集失败与真实空差异）
	diffLines, diffSource, diffError, diffFailed := resolveDiff(root, opts)

	// 5. 确定动态测试显式状态（严禁靠 TestOutput != "" 推断测试已执行）
	dynamicStatus := strings.TrimSpace(opts.DynamicStatus)
	dynamicReason := strings.TrimSpace(opts.DynamicReason)
	if dynamicStatus == "" {
		if opts.TestExecuted {
			if opts.TestPassed {
				dynamicStatus = CheckPassed
			} else {
				dynamicStatus = CheckFailed
			}
		} else {
			dynamicStatus = CheckSkipped
			if dynamicReason == "" {
				dynamicReason = "未执行动态测试"
			}
		}
	}

	// 6. 分别保留静态、动态和 Diff 事实，汇总失败不覆盖单项检查结果。
	diffStatus := CheckPassed
	if diffFailed {
		diffStatus = CheckFailed
	} else if diffError != "" {
		diffStatus = CheckSkipped
	}
	failed := opts.ForceFail || auditResult.HasErrors() || auditError != "" || diffFailed || contextError != "" || (opts.TestExecuted && !opts.TestPassed)
	partial := diffStatus != CheckPassed || opts.SkipGuard || !opts.TestExecuted || !opts.TestPassed
	status := verification.OverallStatus(staticStatus, dynamicStatus, failed, partial)
	mode := opts.VerifyMode
	if status == "PARTIAL" && mode == "reverified" {
		mode = "partial"
	}

	duration := opts.Duration
	if duration == "" {
		duration = "0ms"
	}

	data := &ReportData{
		ProjectName:    projectName,
		GeneratedAt:    time.Now().Format("2006-01-02 15:04:05"),
		GitBranch:      branch,
		GitCommit:      commit,
		Status:         status,
		TotalDuration:  duration,
		TaskContent:    taskContent,
		ContextContent: contextContent,
		ContextSource:  contextSource,
		ContextError:   contextError,
		SchemaVersion:  EvidenceSchemaVersion,
		ToolVersion:    opts.ToolVersion,
		PolicyDigest:   opts.PolicyDigest,
		DiffStatus:     diffStatus,
		AuditResult:    auditResult,
		AuditError:     auditError,
		StaticStatus:   staticStatus,
		StaticReason:   staticReason,
		TestOutput:     opts.TestOutput,
		TestPassed:     opts.TestPassed && opts.TestExecuted,
		TestExecuted:   opts.TestExecuted,
		DynamicStatus:  dynamicStatus,
		DynamicReason:  dynamicReason,
		IsStaged:       opts.Staged,
		DiffSource:     diffSource,
		DiffError:      diffError,
		GitDiffLines:   diffLines,
		TaskID:         opts.TaskID,
		RelayRole:      opts.RelayRole,
		SnapshotDigest: opts.SnapshotDigest,
		VerifyMode:     mode,
	}

	// 在组装层先按当前模式集中脱敏和内容限制
	sanitizeReportData(data, opts.Shareable)

	// 7. 渲染单文件 HTML
	htmlContent, err := RenderHTML(data)
	if err != nil {
		return "", nil, err
	}

	sum := sha256.Sum256([]byte(htmlContent))
	data.HTMLDigest = hex.EncodeToString(sum[:])

	// 8. 确定最终输出目标路径
	outPath := opts.OutputFile
	if outPath == "" {
		reviewsDir := filepath.Join(root, ".ai-memory", "reviews")
		if err := harness.CheckProjectPath(root, ".ai-memory/reviews"); err != nil {
			return "", nil, err
		}
		if err := os.MkdirAll(reviewsDir, 0755); err != nil {
			return "", nil, fmt.Errorf("创建审查报告目录失败 [%s]: %w", reviewsDir, err)
		}
		timestamp := time.Now().Format("20060102-150405.000000000")
		outPath = filepath.Join(reviewsDir, fmt.Sprintf("review-%s.html", timestamp))
	} else {
		if dir := filepath.Dir(outPath); dir != "." && dir != "" {
			_ = os.MkdirAll(dir, 0755)
		}
	}

	// 9. 默认归档位置始终属于项目，显式 export -o 仍允许用户选择项目外的路径。
	if opts.OutputFile == "" {
		if err := harness.CheckProjectPath(root, filepath.Join(".ai-memory", "reviews", filepath.Base(outPath))); err != nil {
			return "", nil, err
		}
	}
	if err := harness.WriteFileAtomic(outPath, []byte(htmlContent), 0644); err != nil {
		return "", nil, fmt.Errorf("落盘审查报告文件失败 [%s]: %w", outPath, err)
	}

	return outPath, data, nil
}

// FindLatestReport 在指定的 .ai-memory/reviews 目录下查找最新生成的 HTML 报告
func FindLatestReport(baseDir string) (string, error) {
	if baseDir == "" {
		baseDir = "."
	}
	if repoRoot, err := git.GetRepoRoot(baseDir); err == nil && repoRoot != "" {
		baseDir = repoRoot
	}
	reviewsDir := filepath.Join(baseDir, ".ai-memory", "reviews")
	entries, err := os.ReadDir(reviewsDir)
	if err != nil {
		return "", fmt.Errorf("未找到审查报告目录 [%s]: %w", reviewsDir, err)
	}

	var reports []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasPrefix(entry.Name(), "review-") && strings.HasSuffix(entry.Name(), ".html") {
			reports = append(reports, filepath.Join(reviewsDir, entry.Name()))
		}
	}

	if len(reports) == 0 {
		return "", fmt.Errorf("在 [%s] 下未找到任何已生成的审查报告", reviewsDir)
	}

	// 按文件名升序排序，时间戳后生成的排在最后
	sort.Strings(reports)
	return reports[len(reports)-1], nil
}
