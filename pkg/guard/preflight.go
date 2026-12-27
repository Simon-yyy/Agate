// Package guard 提供了工程准入与安全红线的核心判定引擎。
// 涵盖私有文件泄露、二进制/大文件拦截、个人绝对路径硬编码、
// 临时草稿文件遗留以及源码级内容洁癖（冲突、断点、伪代码占位符）等多维度的安全合规静态审计。
package guard

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"agate/pkg/config"
	"agate/pkg/harness"
)

const maxScanTokenSize = 10 * 1024 * 1024 // 支持最大 10MB 单行源码扫描，防止超长行静默截断

func newSafeScanner(r io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(r)
	buf := make([]byte, 64*1024)
	scanner.Buffer(buf, maxScanTokenSize)
	return scanner
}

// Violation 记录一处具体的合规违规项
type Violation struct {
	Level       string // "ERROR" 或 "WARN"
	Category    string // "硬编码路径", "私有文件泄露", "大文件拦截", "Vendor依赖污染"
	File        string
	LineNumber  int
	LineContent string
	Message     string
	Suggestion  string
}

// AuditResult 汇总所有违规检查结果
type AuditResult struct {
	Violations []Violation
}

// HasErrors 是否存在阻断级错误
func (r *AuditResult) HasErrors() bool {
	for _, v := range r.Violations {
		if v.Level == "ERROR" {
			return true
		}
	}
	return false
}

var (
	sensitivePattern    = regexp.MustCompile(`(?i)(['"]?[a-zA-Z0-9_.-]*(?:password|passwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|auth)[a-zA-Z0-9_.-]*['"]?)\s*([:=]+)\s*(['"][^'"]+['"]|[^\s,;}\]]+)`)
	pemPrivateKeyRegex  = regexp.MustCompile(`(?i)-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----[^\r\n]*-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----`)
	pemBeginLineRegex   = regexp.MustCompile(`(?i)-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----`)
	pemEndLineRegex     = regexp.MustCompile(`(?i)-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----`)
	pemBodyLineRegex    = regexp.MustCompile(`^(?:[A-Za-z0-9+/=_-]{4,}|(?:Proc-Type|DEK-Info):\s*\S+)$`)
	bearerAuthRegex     = regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+[A-Za-z0-9._~+/=-]{8,}`)
	knownTokenPrefixReg = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{12,}|gh[pou]_[A-Za-z0-9]{16,}|AKIA[0-9A-Z]{16}|xox[baprs]-[A-Za-z0-9-]{10,}|glpat-[A-Za-z0-9_-]{16,})\b`)
)

// maskSensitiveLine 对代码行中可能包含的数据库密码、Secret 或 API Token 执行掩码遮蔽，防二次泄露
func maskSensitiveLine(line string) string {
	masked := bearerAuthRegex.ReplaceAllString(line, `$1 ******`)
	masked = knownTokenPrefixReg.ReplaceAllString(masked, `******`)
	masked = sensitivePattern.ReplaceAllStringFunc(masked, func(match string) string {
		sub := sensitivePattern.FindStringSubmatch(match)
		if len(sub) == 4 {
			op := sub[2]
			if op == ":" {
				return fmt.Sprintf("%s: \"******\"", sub[1])
			}
			return fmt.Sprintf("%s %s \"******\"", sub[1], op)
		}
		return match
	})
	return masked
}

func splitDiffLinePrefix(line string) (string, string) {
	if len(line) > 0 && (line[0] == '+' || line[0] == '-' || line[0] == ' ') &&
		!strings.HasPrefix(line, "+++") && !strings.HasPrefix(line, "---") {
		return line[:1], line[1:]
	}
	return "", line
}

func isDiffStructureBoundary(body string) bool {
	trimmed := strings.TrimSpace(body)
	return strings.HasPrefix(trimmed, "diff --git ") ||
		strings.HasPrefix(trimmed, "@@ ") ||
		strings.HasPrefix(trimmed, "+++ ") ||
		strings.HasPrefix(trimmed, "--- ")
}

func isPEMBodyContent(body string) bool {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" || isDiffStructureBoundary(trimmed) {
		return false
	}
	return pemBodyLineRegex.MatchString(trimmed)
}

// MaskSensitiveText 对任意多行文本（Diff 增删及上下文行、日志、任务看板与技术契约）执行集中脱敏。
func MaskSensitiveText(text string) string {
	if text == "" {
		return ""
	}
	cleaned := pemPrivateKeyRegex.ReplaceAllString(text, "-----BEGIN PRIVATE KEY----- [REDACTED] -----END PRIVATE KEY-----")
	lines := strings.Split(cleaned, "\n")
	inPEM := false
	for i, line := range lines {
		prefix, body := splitDiffLinePrefix(line)
		hasBegin := pemBeginLineRegex.MatchString(body)
		hasEnd := pemEndLineRegex.MatchString(body)

		if hasBegin && hasEnd {
			lines[i] = prefix + pemPrivateKeyRegex.ReplaceAllString(body, "-----BEGIN PRIVATE KEY----- [REDACTED] -----END PRIVATE KEY-----")
			inPEM = false
			continue
		}
		if hasBegin {
			lines[i] = prefix + pemBeginLineRegex.ReplaceAllString(body, "-----BEGIN PRIVATE KEY----- [REDACTED]")
			inPEM = true
			continue
		}
		if hasEnd {
			lines[i] = prefix + pemEndLineRegex.ReplaceAllString(body, "-----END PRIVATE KEY----- [REDACTED]")
			if !inPEM {
				// 兼容仅出现 END 的截断 PEM 私钥：向上回溯连续的 PEM 体行一并脱敏
				for j := i - 1; j >= 0; j-- {
					prevPrefix, prevBody := splitDiffLinePrefix(lines[j])
					if !isPEMBodyContent(prevBody) {
						break
					}
					lines[j] = prevPrefix + "[REDACTED PEM PRIVATE KEY BODY]"
				}
			}
			inPEM = false
			continue
		}
		if inPEM {
			if isDiffStructureBoundary(body) || !isPEMBodyContent(body) {
				inPEM = false
			} else {
				lines[i] = prefix + "[REDACTED PEM PRIVATE KEY BODY]"
				continue
			}
		}

		lines[i] = prefix + maskSensitiveLine(body)
	}
	return strings.Join(lines, "\n")
}

// PrintReport 打印彩色审计报告
func (r *AuditResult) PrintReport() {
	if len(r.Violations) == 0 {
		fmt.Println("  \033[92m[✓] 仓库安全与代码洁癖合规\033[0m")
		return
	}

	fmt.Printf("\n\033[91m[!] 触发工程护栏拦截，发现 %d 处违规项:\033[0m\n", len(r.Violations))
	for i, v := range r.Violations {
		prefix := "\033[91m[ERROR]\033[0m"
		if v.Level == "WARN" {
			prefix = "\033[93m[WARN]\033[0m"
		}

		location := v.File
		if v.LineNumber > 0 {
			location = fmt.Sprintf("%s:%d", v.File, v.LineNumber)
		}

		fmt.Printf("  %d. %s [%s] %s\n", i+1, prefix, v.Category, location)
		fmt.Printf("     问题: %s\n", v.Message)
		if v.LineContent != "" {
			fmt.Printf("     代码: %s\n", maskSensitiveLine(strings.TrimSpace(v.LineContent)))
		}
		if v.Suggestion != "" {
			fmt.Printf("     建议: \033[96m%s\033[0m\n", v.Suggestion)
		}
		fmt.Println()
	}
}

type gitContext struct {
	root         string
	isGitRepo    bool
	trackedMap   map[string]bool
	ignoredCache map[string]bool
	ignoredDirs  map[string]bool
	indexError   error
}

func newGitContext(root string) *gitContext {
	ctx := &gitContext{
		root:         root,
		trackedMap:   make(map[string]bool),
		ignoredCache: make(map[string]bool),
		ignoredDirs:  make(map[string]bool),
	}

	// 探测是否为 git 仓库
	checkCmd := exec.Command("git", "rev-parse", "--is-inside-work-tree")
	checkCmd.Dir = root
	if err := checkCmd.Run(); err != nil {
		// 仓库损坏或 Git 不可用时不能把索引覆盖缺口当作普通无仓库工程。
		if _, statErr := os.Lstat(filepath.Join(root, ".git")); !os.IsNotExist(statErr) {
			ctx.indexError = err
		}
		return ctx
	}
	ctx.isGitRepo = true

	// 路径允许空格、制表符和换行。以 NUL 分隔，不能按行切分或去除首尾空白。
	list := func(args ...string) ([]string, error) {
		cmd := exec.Command("git", append([]string{"ls-files", "-z"}, args...)...)
		cmd.Dir = root
		out, err := cmd.Output()
		if err != nil {
			return nil, err
		}
		return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00"), nil
	}
	tracked, err := list()
	if err != nil {
		ctx.indexError = err
	}
	for _, file := range tracked {
		if file != "" {
			ctx.trackedMap[file] = true
		}
	}
	// 忽略缓存失败时由 isIgnored 逐项查询，不放宽对已跟踪路径的检查。
	ignored, _ := list("--others", "-i", "--exclude-standard")
	for _, file := range ignored {
		if file != "" {
			ctx.ignoredCache[file] = true
		}
	}
	dirs, _ := list("--others", "-i", "--exclude-standard", "--directory")
	for _, file := range dirs {
		if strings.HasSuffix(file, "/") {
			ctx.ignoredDirs[strings.TrimSuffix(file, "/")] = true
		}
	}

	return ctx
}

func (c *gitContext) isTracked(slashPath string) bool {
	if !c.isGitRepo {
		return false
	}
	return c.trackedMap[slashPath]
}

func (c *gitContext) isIgnored(slashPath string) bool {
	if !c.isGitRepo {
		return false
	}
	// 若已被版本库跟踪，直接视为未被忽略
	if c.trackedMap[slashPath] {
		return false
	}
	// 内存精准命中
	if c.ignoredCache[slashPath] {
		return true
	}
	// 检查是否位于某个已包含被忽略文件的父级目录中
	parts := strings.Split(slashPath, "/")
	for i := 1; i < len(parts); i++ {
		parent := strings.Join(parts[:i], "/")
		if c.ignoredDirs[parent] {
			c.ignoredCache[slashPath] = true
			return true
		}
	}

	// 缓存未命中时的保底单文件查询并持久化至缓存
	cmd := exec.Command("git", "check-ignore", "-q", "--", slashPath)
	cmd.Dir = c.root
	ignored := (cmd.Run() == nil)
	c.ignoredCache[slashPath] = ignored
	return ignored
}

func resolveGuardPolicies(root string) (int64, string, string) {
	maxFileSizeBytes := int64(5 * 1024 * 1024)
	todoLevel := "WARN"
	absPathLevel := "ERROR"

	cfg, _, err := config.Load(root)
	if err != nil {
		return maxFileSizeBytes, todoLevel, absPathLevel
	}
	if cfg.Guard.LargeFileMB > 0 {
		maxFileSizeBytes = int64(cfg.Guard.LargeFileMB) * 1024 * 1024
	}
	if cfg.Guard.Todo != "" {
		normTodo, todoErr := config.NormalizeGuardPolicy("todo", cfg.Guard.Todo)
		if todoErr == nil {
			switch normTodo {
			case "error":
				todoLevel = "ERROR"
			case "off":
				todoLevel = ""
			case "warning":
				todoLevel = "WARN"
			}
		}
	}
	if cfg.Guard.AbsolutePath != "" {
		normAbs, absErr := config.NormalizeGuardPolicy("absolute_path", cfg.Guard.AbsolutePath)
		if absErr == nil {
			switch normAbs {
			case "warning":
				absPathLevel = "WARN"
			case "off":
				absPathLevel = ""
			case "error":
				absPathLevel = "ERROR"
			}
		}
	}
	return maxFileSizeBytes, todoLevel, absPathLevel
}

// RunPreflightAudit 执行全套工程预检审计
func RunPreflightAudit(root string) *AuditResult {
	res := &AuditResult{}
	gitCtx := newGitContext(root)
	maxFileSizeBytes, todoLevel, absPathLevel := resolveGuardPolicies(root)

	// 1. 检查私有文件泄露与未隔离状态
	auditForbiddenFiles(root, res, gitCtx)

	// 2. 检查大文件与可疑二进制资产
	auditBinaryAndLargeFiles(root, res, gitCtx, maxFileSizeBytes)

	// 3. 检查代码中的个人机器绝对路径硬编码
	auditHardcodedPaths(root, res, gitCtx, absPathLevel)

	// 4. 检查临时残留文件与调试草稿（代码洁癖）
	auditTemporaryAndScratchFiles(root, res, gitCtx)

	// 5. 检查源码内容级洁癖（冲突标记、调试断点、伪代码占位符）
	auditContentHygiene(root, res, gitCtx, todoLevel)

	// 6. 检查 vendor 目录纯净度
	auditVendorCleanliness(root, res)

	// 7. 检查 3-Hop 双地图完备性 (MAP.md 与 contexts/context.md 架构契约)
	auditArchitectureMaps(root, res)

	// 若当前目录非 Git 仓库，不存在版本库提交风险，将依赖 Git 隔离机制的违规降级为 WARN（平滑降级原则）
	if !gitCtx.isGitRepo {
		for i := range res.Violations {
			switch res.Violations[i].Category {
			case "私有文件泄露", "二进制文件拦截", "大文件图片拦截", "代码洁癖-临时文件残留":
				res.Violations[i].Level = "WARN"
			}
		}
	}

	return res
}

// isSafeEnvTemplate 判定是否为公开安全的环境变量示例模板文件
func isSafeEnvTemplate(baseName string) bool {
	switch strings.ToLower(baseName) {
	case ".env.example", ".env.sample", ".env.template":
		return true
	default:
		return false
	}
}

// ForbiddenPrivatePath 为工作区、Git 快照及审查报告提供相同的私有路径规则。
func ForbiddenPrivatePath(slashRel string) (string, bool) {
	norm := strings.ToLower(strings.ReplaceAll(slashRel, "\\", "/"))
	if norm == ".agate/config.local.toml" || strings.HasSuffix(norm, "/.agate/config.local.toml") {
		return "本机私有配置文件，严禁提交至版本库", true
	}
	lower := filepath.Base(norm)
	if msg, ok := stagedForbiddenBaseNames[lower]; ok {
		return msg, true
	}
	if strings.HasPrefix(lower, ".env.") && !isSafeEnvTemplate(lower) {
		return "环境密钥配置，严禁提交至版本库", true
	}
	if strings.HasSuffix(lower, ".agate.bak") || strings.HasSuffix(lower, ".agate-backup") {
		return "Agate 钩子/配置备份文件，应放入 .git/info/exclude 隔离或清理", true
	}
	return "", false
}

// incomplete 保留未能审计的路径和错误类别。同一文件可能被多项检查读取，避免重复报告。
func (res *AuditResult) incomplete(root, path, operation string, err error) {
	if err == nil {
		return
	}
	if rel, relErr := filepath.Rel(root, path); relErr == nil {
		path = filepath.ToSlash(rel)
	}
	for _, v := range res.Violations {
		if v.Category == "审计不完整" && v.File == path {
			return
		}
	}
	res.Violations = append(res.Violations, Violation{
		Level: "ERROR", Category: "审计不完整", File: path,
		Message:    MaskSensitiveText(fmt.Sprintf("%s失败，无法完成检查: %v", operation, err)),
		Suggestion: "请检查文件权限、单行长度和 Git 对象完整性后重试",
	})
}

func auditForbiddenFiles(root string, res *AuditResult, gitCtx *gitContext) {
	// 路径级禁令覆盖完整索引，包括依赖目录、忽略目录和工作区中已经删除的索引文件。
	res.incomplete(root, root, "列出 Git 跟踪文件", gitCtx.indexError)
	var blocked []string
	for name := range gitCtx.trackedMap {
		if _, ok := ForbiddenPrivatePath(name); ok {
			blocked = append(blocked, name)
		}
	}
	sort.Strings(blocked)
	for _, name := range blocked {
		msg, _ := ForbiddenPrivatePath(name)
		res.Violations = append(res.Violations, Violation{
			Level: "ERROR", Category: "私有文件泄露", File: name,
			Message:    msg + " (当前已被 Git 跟踪，随时会被提交)",
			Suggestion: "请将私有文件移出索引，并运行 agate isolate",
		})
	}

	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			res.incomplete(root, path, "遍历目录", err)
			return nil
		}
		if d.IsDir() {
			if path != root && isCommonIgnoredDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		name := filepath.ToSlash(rel)
		if gitCtx.isTracked(name) {
			return nil
		}
		if msg, ok := ForbiddenPrivatePath(name); ok && !gitCtx.isIgnored(name) {
			res.Violations = append(res.Violations, Violation{
				Level: "ERROR", Category: "私有文件泄露", File: name,
				Message:    msg + " (当前未被 .git/info/exclude 忽略，存在泄露风险)",
				Suggestion: "运行 agate isolate 将其加入本地忽略",
			})
		}
		return nil
	})
}

// isCommonIgnoredDir 统一判定第三方依赖包、编译器构建产物与缓存目录，执行秒级剪枝
func isCommonIgnoredDir(dirName string) bool {
	switch strings.ToLower(dirName) {
	case ".git", ".github", ".agent", ".idea", ".vscode",
		"node_modules", "vendor", "venv", ".venv",
		"dist", "build", "out", "target", "release", "bin", "obj",
		"testdata", ".next", ".nuxt", ".cache", ".temp":
		return true
	default:
		return false
	}
}

// isDocOrAssetPath 判定是否为文档、静态资产或公开资源路径（合法图片存放地，提高大小容忍度至 2MB，避免误报，AG-010）
func isDocOrAssetPath(slashPath string) bool {
	lower := strings.ToLower(slashPath)
	return strings.HasPrefix(lower, "docs/") ||
		strings.HasPrefix(lower, "assets/") ||
		strings.HasPrefix(lower, "static/") ||
		strings.HasPrefix(lower, "public/") ||
		strings.HasPrefix(lower, ".github/") ||
		strings.Contains(lower, "/docs/") ||
		strings.Contains(lower, "/assets/") ||
		strings.Contains(lower, "/static/") ||
		strings.Contains(lower, "/public/")
}

// auditBinaryAndLargeFiles 扫描非代码大文件与二进制资产
func auditBinaryAndLargeFiles(root string, res *AuditResult, gitCtx *gitContext, maxFileSizeBytes int64) {
	if maxFileSizeBytes <= 0 {
		maxFileSizeBytes = 5 * 1024 * 1024
	}
	forbiddenExts := map[string]string{
		".exe":   "编译可执行二进制",
		".dll":   "动态链接库",
		".so":    "动态链接库",
		".dylib": "动态链接库",
		".zip":   "压缩包文件",
		".tar":   "压缩包归档",
		".gz":    "压缩包文件",
	}

	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			res.incomplete(root, path, "遍历目录", err)
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		if rel == "." {
			return nil
		}

		// 忽略依赖、构建产物与缓存目录
		if d.IsDir() {
			if path != root && isCommonIgnoredDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}

		slashRel := filepath.ToSlash(rel)
		ext := strings.ToLower(filepath.Ext(path))

		// 检查危险后缀
		if desc, ok := forbiddenExts[ext]; ok {
			tracked := gitCtx.isTracked(slashRel)
			ignored := gitCtx.isIgnored(slashRel)

			// 仅当未被 ignore 或是已被 tracked 时报警
			if tracked || !ignored {
				res.Violations = append(res.Violations, Violation{
					Level:      "ERROR",
					Category:   "二进制文件拦截",
					File:       slashRel,
					Message:    fmt.Sprintf("检测到未忽略的%s (%s)", desc, ext),
					Suggestion: "请在 .gitignore 中添加该后缀，并从版本库中删除该文件",
				})
			}
			return nil
		}

		// 图片文件大小检查 (精细化区分文档资产与源码目录，AG-010)
		if ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".gif" {
			tracked := gitCtx.isTracked(slashRel)
			ignored := gitCtx.isIgnored(slashRel)

			if tracked || !ignored {
				if fi, err := d.Info(); err != nil {
					res.incomplete(root, path, "读取图片信息", err)
				} else {
					size := fi.Size()
					if isDocOrAssetPath(slashRel) {
						if size > maxFileSizeBytes {
							res.Violations = append(res.Violations, Violation{
								Level:      "ERROR",
								Category:   "大文件拦截",
								File:       slashRel,
								Message:    fmt.Sprintf("检测到超大文件 (%d KB > %d KB)，严禁直接入库", size/1024, maxFileSizeBytes/1024),
								Suggestion: "请压缩文件、使用外部存储或将其加入 .gitignore",
							})
						} else if size > 2*1024*1024 {
							res.Violations = append(res.Violations, Violation{
								Level:      "WARN",
								Category:   "大文件图片提醒",
								File:       slashRel,
								Message:    fmt.Sprintf("文档图片较大 (%d KB > 2048 KB)，建议适当压缩或使用外部图床", size/1024),
								Suggestion: "可使用 TinyPNG 等工具压缩，或将大图托管在 CDN",
							})
						}
					} else {
						if size > 50*1024 {
							res.Violations = append(res.Violations, Violation{
								Level:      "ERROR",
								Category:   "大文件图片拦截",
								File:       slashRel,
								Message:    fmt.Sprintf("源码/根目录检测到大图片 (%d KB > 50 KB)，严禁直接入库", size/1024),
								Suggestion: "请将图片移至 docs/ 或 assets/ 文档目录，或使用外部 CDN",
							})
						}
					}
				}
			}
			return nil
		}

		if fi, err := d.Info(); err != nil {
			res.incomplete(root, path, "读取文件信息", err)
		} else if fi.Size() > maxFileSizeBytes {
			if gitCtx.isTracked(slashRel) || !gitCtx.isIgnored(slashRel) {
				res.Violations = append(res.Violations, Violation{
					Level:      "ERROR",
					Category:   "大文件拦截",
					File:       slashRel,
					Message:    fmt.Sprintf("检测到超大文件 (%d KB > %d KB)，严禁直接入库", fi.Size()/1024, maxFileSizeBytes/1024),
					Suggestion: "请使用外部存储或将其加入 .gitignore / .git/info/exclude",
				})
			}
		}

		return nil
	})
}

// isWhitelistedSystemPath 检查提取到的绝对路径是否属于合法的标准系统路径
func isWhitelistedSystemPath(p string) bool {
	p = filepath.ToSlash(strings.TrimSpace(p))
	p = strings.Trim(p, "\"'`<>(),;[]{}")

	whitelistExact := map[string]bool{
		"/dev/null":    true,
		"/dev/zero":    true,
		"/dev/urandom": true,
		"/dev/random":  true,
		"/dev/stdout":  true,
		"/dev/stderr":  true,
		"/dev/stdin":   true,
	}
	if whitelistExact[p] {
		return true
	}

	whitelistPrefixes := []string{
		"/dev/",
		"/tmp",
		"/var/tmp",
		"/var/run",
		"/proc/",
		"/sys/",
	}
	for _, prefix := range whitelistPrefixes {
		if p == prefix || strings.HasPrefix(p, prefix+"/") || strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}

var (
	winMachinePathRegex = regexp.MustCompile(`(?i)[a-zA-Z]:[\\/](?:Users|hclaw|code_files|Software|AppData)[\\/][^\s"'` + "`" + `<>]+`)
	unixUserPathRegex   = regexp.MustCompile(`/(?:home|Users)/[a-zA-Z0-9_.-]+/[^\s"'` + "`" + `<>]+`)
)

// findHardcodedMachinePath 匹配代码行中的个人机器绝对路径，并自动排除合法的标准系统资源路径
func findHardcodedMachinePath(line string) string {
	// 源码字符串中的 Windows 路径常以 C:\\Users\\name 形式出现；先还原转义分隔符，
	// 再复用同一套路径规则，避免审计因字面量转义而漏检。
	normalizedLine := strings.ReplaceAll(line, `\\`, `\`)
	// 1. 匹配 Windows 盘符型机器路径
	if m := winMachinePathRegex.FindString(normalizedLine); m != "" {
		return m
	}
	// 2. 匹配 Unix / macOS 个人主目录型路径 (如 /home/user/... 或 /Users/user/...)
	if m := unixUserPathRegex.FindString(normalizedLine); m != "" {
		if !isWhitelistedSystemPath(m) {
			return m
		}
	}
	return ""
}

// auditHardcodedPaths 扫描代码中写死的个人开发机绝对路径
func auditHardcodedPaths(root string, res *AuditResult, gitCtx *gitContext, absPathLevel string) {
	if absPathLevel == "" {
		return
	}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			res.incomplete(root, path, "遍历目录", err)
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		slashPath := filepath.ToSlash(rel)

		if d.IsDir() {
			if path != root && (isCommonIgnoredDir(d.Name()) || d.Name() == "docs" || slashPath == "internal/templates" || strings.HasPrefix(slashPath, "internal/templates/")) {
				return filepath.SkipDir
			}
			return nil
		}

		// 若当前文件未被 Git 跟踪且已被 Git 忽略（如本地构建产物），直接跳过
		if !gitCtx.isTracked(slashPath) && gitCtx.isIgnored(slashPath) {
			return nil
		}

		// 仅扫描源码与脚本文件（与 stagedValidCodeExts 保持一致）
		ext := strings.ToLower(filepath.Ext(path))
		if !stagedValidCodeExts[ext] {
			return nil
		}

		// 豁免当前 guard 包自身的规则定义源码与单元测试文件
		if strings.HasPrefix(slashPath, "pkg/guard/") || strings.HasSuffix(slashPath, "_test.go") {
			return nil
		}

		f, err := os.Open(path)
		if err != nil {
			res.incomplete(root, path, "打开文件", err)
			return nil
		}
		defer f.Close()

		scanner := newSafeScanner(f)
		lineNum := 0
		for scanner.Scan() {
			lineNum++
			line := scanner.Text()

			// 忽略注释中的文档与路径示例（以 //、#、/*、* 开头，或包含 <YourUser>、示例 等）
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "#") ||
				strings.HasPrefix(trimmed, "/*") || strings.HasPrefix(trimmed, "*") ||
				strings.Contains(line, "<YourUser>") || strings.Contains(line, "示例") {
				continue
			}

			if matches := findHardcodedMachinePath(line); matches != "" {
				res.Violations = append(res.Violations, Violation{
					Level:       absPathLevel,
					Category:    "机器绝对路径泄露",
					File:        slashPath,
					LineNumber:  lineNum,
					LineContent: maskSensitiveLine(strings.TrimSpace(line)),
					Message:     fmt.Sprintf("代码中检测到写死的个人本地磁盘路径: %s", matches),
					Suggestion:  "请改用相对路径、环境变量探测（如 os.UserHomeDir()、os.Getenv）",
				})
			}
		}

		res.incomplete(root, path, "扫描源码", scanner.Err())
		return nil
	})
}

// auditVendorCleanliness 检查 vendor 目录是否混入了上游第三方库的工作流和文档资产
func auditVendorCleanliness(root string, res *AuditResult) {
	vendorDir := filepath.Join(root, "vendor")
	if fi, err := os.Stat(vendorDir); err != nil || !fi.IsDir() {
		if err != nil && !os.IsNotExist(err) {
			res.incomplete(root, vendorDir, "读取依赖目录", err)
		}
		return
	}

	_ = filepath.WalkDir(vendorDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			res.incomplete(root, path, "遍历目录", err)
			return nil
		}
		rel, _ := filepath.Rel(vendorDir, path)
		slashPath := filepath.ToSlash(rel)

		// 检查是否有上游的 .github 工作流
		if d.IsDir() && d.Name() == ".github" {
			res.Violations = append(res.Violations, Violation{
				Level:      "ERROR",
				Category:   "Vendor依赖污染",
				File:       filepath.ToSlash(filepath.Join("vendor", rel)),
				Message:    "vendor 目录混入了上游第三方库的 .github 工作流文件",
				Suggestion: "请运行 `go mod tidy && go mod vendor` 自动净化上游非代码文件",
			})
			return filepath.SkipDir
		}

		// 检查是否有上游的静态网站或大图片
		if !d.IsDir() {
			ext := strings.ToLower(filepath.Ext(path))
			if ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".gif" {
				res.Violations = append(res.Violations, Violation{
					Level:      "ERROR",
					Category:   "Vendor依赖污染",
					File:       filepath.ToSlash(filepath.Join("vendor", rel)),
					Message:    fmt.Sprintf("vendor 依赖包中存在非代码图片资产 (%s)", d.Name()),
					Suggestion: "请剔除 vendor 中的非必要多媒体资产或运行 `go mod vendor` 重新精简",
				})
			}
			if (strings.Contains(slashPath, "/site/") || strings.Contains(slashPath, "/doc/")) && ext == ".md" {
				res.Violations = append(res.Violations, Violation{
					Level:      "WARN",
					Category:   "Vendor依赖冗余",
					File:       filepath.ToSlash(filepath.Join("vendor", rel)),
					Message:    "vendor 中存在上游开源库自带的网页或文档目录",
					Suggestion: "运行 `go mod vendor` 重新瘦身依赖包",
				})
			}
		}

		return nil
	})
}

// auditTemporaryAndScratchFiles 检查未隔离的临时文件与草稿测试文件
func auditTemporaryAndScratchFiles(root string, res *AuditResult, gitCtx *gitContext) {
	tempExts := map[string]string{
		".tmp":  "临时生成文件",
		".temp": "临时生成文件",
		".bak":  "临时备份文件",
		".swp":  "编辑器交换临时文件",
		".orig": "合并冲突备份文件",
	}

	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			res.incomplete(root, path, "遍历目录", err)
			return nil
		}
		if d.IsDir() {
			if path != root && isCommonIgnoredDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}

		rel, _ := filepath.Rel(root, path)
		slashRel := filepath.ToSlash(rel)
		if strings.HasSuffix(strings.ToLower(d.Name()), ".agate.bak") {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))

		if desc, ok := tempExts[ext]; ok {
			tracked := gitCtx.isTracked(slashRel)
			ignored := gitCtx.isIgnored(slashRel)
			if tracked || !ignored {
				res.Violations = append(res.Violations, Violation{
					Level:      "ERROR",
					Category:   "代码洁癖-临时文件残留",
					File:       slashRel,
					Message:    fmt.Sprintf("检测到未隔离的%s: %s", desc, d.Name()),
					Suggestion: "请物理删除该临时文件，或将其添加至 .git/info/exclude 隐形隔离",
				})
			}
		}
		return nil
	})
}

// auditContentHygiene 扫描源码中的 Git 冲突标记、调试断点与伪代码占位符
func auditContentHygiene(root string, res *AuditResult, gitCtx *gitContext, todoLevel string) {
	conflictRegex := regexp.MustCompile(`^(<{7}|={7}|>{7})(\s|$)`)
	debuggerRegex := regexp.MustCompile(`(?:^debugger(?:\s*;)?$|breakpoint\(\)|pdb\.set_trace\(\))`)
	lazyRegex := regexp.MustCompile(`(?i)(?://|/\*|#)\s*(?:\.{2,}|…)\s*(?:保持.*不变|其余.*不变|原有.*不变|代码.*不变|现有.*不变|rest of code unchanged)`)
	todoRegex := regexp.MustCompile(`(?i)^(?://|/\*|#)\s*(?:TODO|FIXME)(?:\b|:)`)

	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			res.incomplete(root, path, "遍历目录", err)
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		slashPath := filepath.ToSlash(rel)

		if d.IsDir() {
			if path != root && (isCommonIgnoredDir(d.Name()) || d.Name() == "docs" || slashPath == "internal/templates" || strings.HasPrefix(slashPath, "internal/templates/")) {
				return filepath.SkipDir
			}
			return nil
		}

		// 若当前文件未被 Git 跟踪且已被 Git 忽略（如构建产物 release/builder-debug.yml 等），直接跳过
		if !gitCtx.isTracked(slashPath) && gitCtx.isIgnored(slashPath) {
			return nil
		}

		ext := strings.ToLower(filepath.Ext(path))
		if !stagedValidCodeExts[ext] {
			return nil
		}

		// 豁免 guard 包自身与单测中的反例定义与单元测试文件
		if strings.HasPrefix(slashPath, "pkg/guard/") || strings.HasSuffix(slashPath, "_test.go") {
			return nil
		}

		f, err := os.Open(path)
		if err != nil {
			res.incomplete(root, path, "打开文件", err)
			return nil
		}
		defer f.Close()

		scanner := newSafeScanner(f)
		lineNum := 0
		for scanner.Scan() {
			lineNum++
			line := scanner.Text()
			trimmed := strings.TrimSpace(line)

			// 忽略单行注释（以 //、#、/*、* 开头），避免注释中提及 debugger 误报
			isComment := strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "#") ||
				strings.HasPrefix(trimmed, "/*") || strings.HasPrefix(trimmed, "*")

			if conflictRegex.MatchString(trimmed) {
				res.Violations = append(res.Violations, Violation{
					Level:       "ERROR",
					Category:    "代码洁癖-Git冲突残留",
					File:        slashPath,
					LineNumber:  lineNum,
					LineContent: maskSensitiveLine(strings.TrimSpace(line)),
					Message:     "检测到未解决的 Git 冲突标记",
					Suggestion:  "请人工核对并消除 Git 冲突标记",
				})
			} else if !isComment && debuggerRegex.MatchString(trimmed) {
				res.Violations = append(res.Violations, Violation{
					Level:       "ERROR",
					Category:    "代码洁癖-调试断点残留",
					File:        slashPath,
					LineNumber:  lineNum,
					LineContent: maskSensitiveLine(strings.TrimSpace(line)),
					Message:     "检测到残留的调试断点代码",
					Suggestion:  "请清理 debugger 或 breakpoint 等临时排错语句",
				})
			} else if lazyRegex.MatchString(line) {
				res.Violations = append(res.Violations, Violation{
					Level:       "ERROR",
					Category:    "代码洁癖-伪代码占位符",
					File:        slashPath,
					LineNumber:  lineNum,
					LineContent: maskSensitiveLine(strings.TrimSpace(line)),
					Message:     "检测到未落地的伪代码占位符（防伪代码红线）",
					Suggestion:  "代码必须完整可运行，请补齐真实完整实现",
				})
			} else if todoLevel != "" && todoRegex.MatchString(trimmed) {
				res.Violations = append(res.Violations, Violation{
					Level:       todoLevel,
					Category:    "代码洁癖-TODO占位符",
					File:        slashPath,
					LineNumber:  lineNum,
					LineContent: maskSensitiveLine(strings.TrimSpace(line)),
					Message:     "检测到未完成的 TODO/FIXME 占位注释",
					Suggestion:  "请完成对应逻辑实现或清理过期 TODO 标记",
				})
			}
		}
		res.incomplete(root, path, "扫描源码", scanner.Err())
		return nil
	})
}

// auditArchitectureMaps 只在新地图不存在时识别旧版地图。Codex 规约不能充当地图。
func auditArchitectureMaps(root string, res *AuditResult) {
	checkMapPair(root, res, func(rel string) ([]byte, error) {
		if err := harness.CheckProjectPath(root, rel); err != nil {
			return nil, err
		}
		return os.ReadFile(filepath.Join(root, rel))
	})
}

func checkMapPair(root string, res *AuditResult, read func(string) ([]byte, error)) {
	load := func(rel string) ([]byte, bool) {
		data, err := read(rel)
		if os.IsNotExist(err) {
			return nil, false
		}
		if err != nil {
			res.incomplete(root, filepath.Join(root, rel), "读取地图", err)
		}
		return bytes.TrimSpace(data), true
	}
	project, hasProject := load("MAP.md")
	context, hasContext := load("contexts/context.md")
	validMap := len(project) > 0
	if !hasProject {
		legacy, _ := load("AGENTS.md")
		validMap = harness.IsLegacyMap(legacy)
		if !hasContext && !validMap && !bytes.Contains(legacy, []byte("agate:codex-rules:")) {
			return // 未接入 Agate 的普通仓库
		}
	}
	missing := func(rel string) {
		res.Violations = append(res.Violations, Violation{
			Level: "ERROR", Category: "架构地图缺失", File: rel,
			Message:    rel + " 缺失或为空，3-Hop 寻路链条断裂",
			Suggestion: "请补齐 MAP.md 和 contexts/context.md，暂存检查时需同时加入索引",
		})
	}
	if !validMap {
		missing("MAP.md")
	}
	if len(context) == 0 {
		missing("contexts/context.md")
	}
}

var (
	stagedConflictRegex = regexp.MustCompile(`^(<{7}|={7}|>{7})(\s|$)`)
	stagedDebuggerRegex = regexp.MustCompile(`(?:^debugger(?:\s*;)?$|breakpoint\(\)|pdb\.set_trace\(\))`)
	stagedLazyRegex     = regexp.MustCompile(`(?i)(?://|/\*|#)\s*(?:\.{2,}|…)\s*(?:保持.*不变|其余.*不变|原有.*不变|代码.*不变|现有.*不变|rest of code unchanged)`)
	stagedTodoRegex     = regexp.MustCompile(`(?i)^(?://|/\*|#)\s*(?:TODO|FIXME)(?:\b|:)`)

	stagedForbiddenExts = map[string]string{
		".exe":   "编译可执行二进制",
		".dll":   "动态链接库",
		".so":    "动态链接库",
		".dylib": "动态链接库",
		".zip":   "压缩包文件",
		".tar":   "压缩包归档",
		".gz":    "压缩包文件",
	}

	stagedTempExts = map[string]string{
		".tmp":  "临时生成文件",
		".temp": "临时生成文件",
		".bak":  "临时备份文件",
		".swp":  "编辑器交换临时文件",
		".orig": "合并冲突备份文件",
	}

	stagedForbiddenBaseNames = map[string]string{
		".env":       "环境密钥配置，严禁提交至版本库",
		".env.local": "本地密钥配置，严禁提交至版本库",
		"task.md":    "AI 任务工作状态草稿，应放入 .git/info/exclude 隔离",
		"memory.md":  "AI 记忆文件，应放入 .git/info/exclude 隔离",
	}

	stagedValidCodeExts = map[string]bool{
		".go": true, ".js": true, ".ts": true, ".jsx": true, ".tsx": true,
		".py": true, ".java": true, ".vue": true, ".html": true, ".sh": true,
		".cmd": true, ".bat": true, ".rb": true, ".php": true, ".rs": true,
		".c": true, ".cpp": true, ".h": true, ".yaml": true, ".yml": true,
	}
)

// StagedEntry 描述 Git 暂存区中的一条待审核变更记录
type StagedEntry struct {
	Status  string // A, C, M, R, D, T
	Path    string
	OldPath string
}

// RunStagedAudit 针对 Git 暂存区 (Index) 待提交文件执行定向安全与代码洁癖审查
func RunStagedAudit(root string, stagedFiles []string) *AuditResult {
	entries := make([]StagedEntry, 0, len(stagedFiles))
	for _, f := range stagedFiles {
		entries = append(entries, StagedEntry{
			Status: "M",
			Path:   f,
		})
	}
	return RunStagedChangesAudit(root, entries)
}

// RunStagedChangesAudit 针对 Git 暂存区全部变更（含删除与类型变更）执行严格的 Index 快照审查
func RunStagedChangesAudit(root string, entries []StagedEntry) *AuditResult {
	return RunStagedChangesAuditWithSnapshot(root, root, "", entries)
}

// RunStagedChangesAuditWithSnapshot 面向同一不可变索引快照树对象（treeRef）与快照配置目录（configRoot）执行暂存区审查
func RunStagedChangesAuditWithSnapshot(repoRoot, configRoot, treeRef string, entries []StagedEntry) *AuditResult {
	res := &AuditResult{}
	if len(entries) == 0 {
		return res
	}
	if strings.TrimSpace(configRoot) == "" {
		configRoot = repoRoot
	}
	maxFileSizeBytes, todoLevel, absPathLevel := resolveGuardPolicies(configRoot)

	for _, entry := range entries {
		slashPath := filepath.ToSlash(entry.Path)
		if slashPath == "" {
			continue
		}
		baseName := filepath.Base(slashPath)
		ext := strings.ToLower(filepath.Ext(slashPath))

		// 删除条目不读取 blob，交由后续架构地图完整性检查统一核对
		if entry.Status == "D" {
			continue
		}

		// 0. 检查私有文件泄露（含 .agate/config.local.toml、.env.* 与 *.agate.bak）
		if msg, ok := ForbiddenPrivatePath(slashPath); ok {
			res.Violations = append(res.Violations, Violation{
				Level:      "ERROR",
				Category:   "私有文件泄露",
				File:       slashPath,
				Message:    fmt.Sprintf("%s (当前位于暂存区，一旦提交将泄露至版本库)", msg),
				Suggestion: fmt.Sprintf("执行 `git rm --cached %s` 移出暂存区，并运行 `agate isolate` 加入隐形隔离", slashPath),
			})
			continue
		}

		// 1. 检查 vendor/ 目录污染与依赖冗余
		if strings.HasPrefix(slashPath, "vendor/") {
			if strings.Contains(slashPath, "/.github/") || strings.HasSuffix(slashPath, "/.github") {
				res.Violations = append(res.Violations, Violation{
					Level:      "ERROR",
					Category:   "Vendor依赖污染",
					File:       slashPath,
					Message:    "vendor 目录混入了上游第三方库的 .github 工作流文件",
					Suggestion: "请运行 `go mod tidy && go mod vendor` 自动净化上游非代码文件",
				})
			} else if ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".gif" {
				res.Violations = append(res.Violations, Violation{
					Level:      "ERROR",
					Category:   "Vendor依赖污染",
					File:       slashPath,
					Message:    fmt.Sprintf("vendor 依赖包中存在非代码图片资产 (%s)", baseName),
					Suggestion: "请剔除 vendor 中的非必要多媒体资产或运行 `go mod vendor` 重新精简",
				})
			} else if (strings.Contains(slashPath, "/site/") || strings.Contains(slashPath, "/doc/")) && ext == ".md" {
				res.Violations = append(res.Violations, Violation{
					Level:      "WARN",
					Category:   "Vendor依赖冗余",
					File:       slashPath,
					Message:    "vendor 中存在上游开源库自带的网页或文档目录",
					Suggestion: "运行 `go mod vendor` 重新瘦身依赖包",
				})
			} else {
				res.Violations = append(res.Violations, Violation{
					Level:      "WARN",
					Category:   "Vendor依赖污染",
					File:       slashPath,
					Message:    "检测到暂存区包含 vendor/ 目录下的依赖文件变动",
					Suggestion: "请确认是否需要提交 vendor 目录，或运行 `go mod tidy && go mod vendor` 保持依赖纯净",
				})
			}
			continue
		}

		// 2. 检查危险二进制与归档大文件
		if desc, ok := stagedForbiddenExts[ext]; ok {
			res.Violations = append(res.Violations, Violation{
				Level:      "ERROR",
				Category:   "二进制文件拦截",
				File:       slashPath,
				Message:    fmt.Sprintf("检测到待提交的%s (%s)", desc, ext),
				Suggestion: fmt.Sprintf("执行 `git rm --cached %s` 并将其添加至 .gitignore", slashPath),
			})
			continue
		}

		// 3. 检查临时残留文件
		if desc, ok := stagedTempExts[ext]; ok {
			res.Violations = append(res.Violations, Violation{
				Level:      "ERROR",
				Category:   "代码洁癖-临时文件残留",
				File:       slashPath,
				Message:    fmt.Sprintf("检测到待提交的%s: %s", desc, baseName),
				Suggestion: fmt.Sprintf("执行 `git rm --cached %s` 并清理本地临时文件", slashPath),
			})
			continue
		}

		isSymlink := isStagedSymlinkRef(repoRoot, treeRef, slashPath)

		// 4. 图片文件大小检查 (严格读 Index/Tree 快照对象，禁止回退工作树)
		if ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".gif" {
			size, sizeErr := getStagedFileSizeRef(repoRoot, treeRef, slashPath)
			if sizeErr != nil {
				res.Violations = append(res.Violations, Violation{
					Level:      "ERROR",
					Category:   "暂存区索引读取失败",
					File:       slashPath,
					Message:    fmt.Sprintf("无法从 Git 暂存区索引读取文件大小: %v", sizeErr),
					Suggestion: "请检查 Git 索引完整性，必要时重新执行 git add",
				})
				continue
			}
			if isDocOrAssetPath(slashPath) {
				if size > maxFileSizeBytes {
					res.Violations = append(res.Violations, Violation{
						Level:      "ERROR",
						Category:   "大文件拦截",
						File:       slashPath,
						Message:    fmt.Sprintf("检测到待提交的超大文件 (%d KB > %d KB)，严禁直接入库", size/1024, maxFileSizeBytes/1024),
						Suggestion: fmt.Sprintf("执行 `git rm --cached %s` 并将其添加至 .gitignore", slashPath),
					})
				} else if size > 2*1024*1024 {
					res.Violations = append(res.Violations, Violation{
						Level:      "WARN",
						Category:   "大文件图片提醒",
						File:       slashPath,
						Message:    fmt.Sprintf("文档图片较大 (%d KB > 2048 KB)，建议适当压缩或使用外部图床", size/1024),
						Suggestion: "可使用 TinyPNG 等工具压缩，或将大图托管在 CDN",
					})
				}
			} else {
				if size > 50*1024 {
					res.Violations = append(res.Violations, Violation{
						Level:      "ERROR",
						Category:   "大文件图片拦截",
						File:       slashPath,
						Message:    fmt.Sprintf("源码/根目录检测到大图片 (%d KB > 50 KB)，严禁直接入库", size/1024),
						Suggestion: "请将图片移至 docs/ 或 assets/ 文档目录，或使用外部 CDN",
					})
				}
			}
			continue
		}

		size, sizeErr := getStagedFileSizeRef(repoRoot, treeRef, slashPath)
		if sizeErr != nil {
			res.Violations = append(res.Violations, Violation{
				Level:      "ERROR",
				Category:   "暂存区索引读取失败",
				File:       slashPath,
				Message:    fmt.Sprintf("无法从 Git 暂存区索引读取文件大小: %v", sizeErr),
				Suggestion: "请检查 Git 索引完整性，必要时重新执行 git add",
			})
			continue
		}
		if size > maxFileSizeBytes {
			res.Violations = append(res.Violations, Violation{
				Level:      "ERROR",
				Category:   "大文件拦截",
				File:       slashPath,
				Message:    fmt.Sprintf("检测到待提交的超大文件 (%d KB > %d KB)，严禁直接入库", size/1024, maxFileSizeBytes/1024),
				Suggestion: fmt.Sprintf("执行 `git rm --cached %s` 并将其添加至 .gitignore", slashPath),
			})
			continue
		}

		// 符号链接类型条目不将其目标文本视为源码内容扫描
		if isSymlink {
			continue
		}

		// 5. 源码内容级洁癖检查
		if !stagedValidCodeExts[ext] {
			continue
		}

		// 忽略 docs 或 internal/templates 等豁免目录
		if strings.HasPrefix(slashPath, "docs/") || slashPath == "docs" ||
			strings.HasPrefix(slashPath, "internal/templates/") || slashPath == "internal/templates" {
			continue
		}

		// 豁免 guard 自身的测试与规则定义
		if strings.HasPrefix(slashPath, "pkg/guard/") || strings.HasSuffix(slashPath, "_test.go") {
			continue
		}

		// 严格从 Git Index/Tree 快照读取 blob 内容，失败或超长行扫描错误立即上报，绝不回退工作树
		lines, err := readStagedFileLinesRef(repoRoot, treeRef, slashPath)
		if err != nil {
			res.Violations = append(res.Violations, Violation{
				Level:      "ERROR",
				Category:   "暂存区索引读取失败",
				File:       slashPath,
				Message:    fmt.Sprintf("读取暂存区对象内容失败: %v", err),
				Suggestion: "请检查文件内容大小与单行长度限制，或重新暂存后重试",
			})
			continue
		}
		auditStagedLines(slashPath, lines, res, todoLevel, absPathLevel)
	}

	// 6. 面向同一索引快照校验 3-Hop 双地图完备性
	auditStagedArchitectureMapsRef(repoRoot, treeRef, res)

	return res
}

func stagedObjectSpec(treeRef, slashPath string) string {
	if strings.TrimSpace(treeRef) != "" {
		return treeRef + ":" + slashPath
	}
	return ":" + slashPath
}

func isStagedSymlinkRef(root, treeRef, slashPath string) bool {
	var cmd *exec.Cmd
	if strings.TrimSpace(treeRef) != "" {
		cmd = exec.Command("git", "ls-tree", "-z", treeRef, "--", slashPath)
	} else {
		cmd = exec.Command("git", "ls-files", "-s", "-z", "--", slashPath)
	}
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		return false
	}
	return strings.HasPrefix(string(out), "120000 ")
}

// ReadSnapshotDocument 从固定树或当前索引获取文档。先读对象标识，区分缺失和读取失败。
func ReadSnapshotDocument(root, treeRef, rel string) ([]byte, error) {
	if strings.HasPrefix(treeRef, "-") {
		return nil, fmt.Errorf("无效的 Git 快照标识")
	}
	args := []string{"ls-files", "--stage", "-z"}
	if treeRef != "" {
		args = []string{"ls-tree", "-z", treeRef}
	}
	cmd := exec.Command("git", append(args, "--", rel)...)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("查询 Git 文档对象失败: %w", err)
	}
	if len(out) == 0 {
		return nil, os.ErrNotExist
	}
	header, name, ok := strings.Cut(strings.TrimSuffix(string(out), "\x00"), "\t")
	fields := strings.Fields(header)
	if !ok || name != rel || len(fields) != 3 || !strings.HasPrefix(fields[0], "100") {
		return nil, fmt.Errorf("Git 文档不是唯一的普通文件")
	}
	oid := fields[1]
	if treeRef != "" {
		oid = fields[2]
	}
	cmd = exec.Command("git", "cat-file", "blob", oid)
	cmd.Dir = root
	return cmd.Output()
}

func auditStagedArchitectureMapsRef(root, treeRef string, res *AuditResult) {
	checkMapPair(root, res, func(rel string) ([]byte, error) {
		return ReadSnapshotDocument(root, treeRef, rel)
	})
}

func getStagedFileSizeRef(root, treeRef, slashPath string) (int64, error) {
	spec := stagedObjectSpec(treeRef, slashPath)
	cmd := exec.Command("git", "cat-file", "-s", spec)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return 0, fmt.Errorf("git cat-file -s %s 失败: %w", spec, err)
	}
	var size int64
	if _, scanErr := fmt.Sscanf(strings.TrimSpace(string(out)), "%d", &size); scanErr != nil {
		return 0, fmt.Errorf("解析索引对象大小失败: %w", scanErr)
	}
	return size, nil
}

func readStagedFileLinesRef(root, treeRef, slashPath string) ([]string, error) {
	spec := stagedObjectSpec(treeRef, slashPath)
	cmd := exec.Command("git", "show", spec)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git show %s 失败: %w", spec, err)
	}
	var lines []string
	scanner := newSafeScanner(strings.NewReader(string(out)))
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if scanErr := scanner.Err(); scanErr != nil {
		return nil, fmt.Errorf("扫描暂存区文件内容失败: %w", scanErr)
	}
	return lines, nil
}

func auditStagedLines(slashPath string, lines []string, res *AuditResult, todoLevel, absPathLevel string) {
	for lineIdx, line := range lines {
		actualLine := lineIdx + 1
		trimmed := strings.TrimSpace(line)

		// Git 冲突标记
		if stagedConflictRegex.MatchString(trimmed) {
			res.Violations = append(res.Violations, Violation{
				Level:       "ERROR",
				Category:    "代码洁癖-Git冲突残留",
				File:        slashPath,
				LineNumber:  actualLine,
				LineContent: maskSensitiveLine(trimmed),
				Message:     "检测到未解决的 Git 冲突标记",
				Suggestion:  "请人工核对并消除 Git 冲突标记",
			})
		}

		isComment := strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "#") ||
			strings.HasPrefix(trimmed, "/*") || strings.HasPrefix(trimmed, "*")

		// 调试断点
		if !isComment && stagedDebuggerRegex.MatchString(trimmed) {
			res.Violations = append(res.Violations, Violation{
				Level:       "ERROR",
				Category:    "代码洁癖-调试断点残留",
				File:        slashPath,
				LineNumber:  actualLine,
				LineContent: maskSensitiveLine(trimmed),
				Message:     "检测到残留的调试断点代码",
				Suggestion:  "请清理 debugger 或 breakpoint 等临时排错语句",
			})
		}

		// 伪代码占位符与 TODO 占位注释
		if stagedLazyRegex.MatchString(line) {
			res.Violations = append(res.Violations, Violation{
				Level:       "ERROR",
				Category:    "代码洁癖-伪代码占位符",
				File:        slashPath,
				LineNumber:  actualLine,
				LineContent: maskSensitiveLine(trimmed),
				Message:     "检测到未落地的伪代码占位符（防伪代码红线）",
				Suggestion:  "代码必须完整可运行，请补齐真实完整实现",
			})
		} else if todoLevel != "" && stagedTodoRegex.MatchString(trimmed) {
			res.Violations = append(res.Violations, Violation{
				Level:       todoLevel,
				Category:    "代码洁癖-TODO占位符",
				File:        slashPath,
				LineNumber:  actualLine,
				LineContent: maskSensitiveLine(trimmed),
				Message:     "检测到未完成的 TODO/FIXME 占位注释",
				Suggestion:  "请完成对应逻辑实现或清理过期 TODO 标记",
			})
		}

		// 机器绝对路径
		if absPathLevel != "" && !isComment && !strings.Contains(line, "<YourUser>") && !strings.Contains(line, "示例") {
			if matches := findHardcodedMachinePath(line); matches != "" {
				res.Violations = append(res.Violations, Violation{
					Level:       absPathLevel,
					Category:    "机器绝对路径泄露",
					File:        slashPath,
					LineNumber:  actualLine,
					LineContent: maskSensitiveLine(trimmed),
					Message:     fmt.Sprintf("代码中检测到写死的个人本地磁盘路径: %s", matches),
					Suggestion:  "请改用相对路径、环境变量探测（如 os.UserHomeDir()、os.Getenv）",
				})
			}
		}
	}
}
