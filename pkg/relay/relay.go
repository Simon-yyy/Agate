package relay

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"agate/internal/templates"
	agentinfo "agate/pkg/agent"
	"agate/pkg/config"
	"agate/pkg/git"
	"agate/pkg/guard"
	"agate/pkg/harness"
	"agate/pkg/reporter"
)

// removeReportFile 与 renameReportFile 负责清理或原子发布审查物证文件（支持测试注入故障验证错误传播与回滚）
var (
	removeReportFile = os.Remove
	renameReportFile = os.Rename
)

func preparePendingReportPath(root string) (string, string, error) {
	if err := harness.CheckProjectPath(root, ".ai-memory/reviews"); err != nil {
		return "", "", err
	}
	reviewsDir := filepath.Join(root, ".ai-memory", "reviews")
	if err := os.MkdirAll(reviewsDir, 0755); err != nil {
		return "", "", fmt.Errorf("创建审查报告目录失败 [%s]: %w", reviewsDir, err)
	}
	timestamp := time.Now().Format("20060102-150405.000000000")
	pendingPath := filepath.Join(reviewsDir, fmt.Sprintf(".pending-review-%s.html", timestamp))
	finalPath := filepath.Join(reviewsDir, fmt.Sprintf("review-%s.html", timestamp))
	return pendingPath, finalPath, nil
}

// RelayBaseline 记录锁外耗时自检前采集的任务看板与租约锁基线，防止验证期间状态漂移被当作新基线提交
type RelayBaseline struct {
	TaskPath       string
	TaskID         string
	Status         TaskStatus
	Revision       int64
	EffectiveRole  string
	LockGeneration uint64
	LockOwner      string
	LockSession    string
	binding        evidenceBinding
	ReceiptDigest  string
}

// HandoverOptions 交接参数选项
type HandoverOptions struct {
	RootDir         string
	CurrentAgent    string
	NextAgent       string
	CurrentRole     string
	NextRole        string
	Note            string
	SkipVerify      bool
	Force           bool
	TestPassed      bool
	TestExecuted    bool
	TestSkipped     bool
	TestOutput      string
	PreVerifyDigest string
	ToolVersion     string
	PolicyDigest    string
	Baseline        *RelayBaseline
}

// ResumeResult 接棒唤醒结果
type ResumeResult struct {
	Manifest    *TaskManifest
	Quartet     HandoverQuartet
	ReceiptHTML string
	Lock        *TaskLock
	Warnings    []string
}

// TaskStatusResult 任务状态查询模型
type TaskStatusResult struct {
	Manifest       *TaskManifest
	Lock           *TaskLock
	Quartet        HandoverQuartet
	RecentTimeline []string
}

// relaySnapshot 记录锁外耗时检查前的任务与租约状态基线，供提交前事务复核
type relaySnapshot struct {
	RootDir        string
	TaskPath       string
	TaskId         string
	Status         TaskStatus
	Revision       int64
	EffectiveRole  string
	LockGeneration uint64
	LockOwner      string
	LockSession    string
	binding        evidenceBinding
	ReceiptDigest  string
}

type fileBackup struct {
	path    string
	existed bool
	data    []byte
}

func captureFileBackups(paths ...string) ([]fileBackup, error) {
	backups := make([]fileBackup, 0, len(paths))
	for _, p := range paths {
		if p == "" {
			continue
		}
		data, err := os.ReadFile(p)
		if err == nil {
			backups = append(backups, fileBackup{path: p, existed: true, data: data})
			continue
		}
		if errors.Is(err, os.ErrNotExist) {
			backups = append(backups, fileBackup{path: p, existed: false})
			continue
		}
		return nil, fmt.Errorf("读取并备份关键状态文件失败 [%s]: %w", p, err)
	}
	return backups, nil
}

func restoreFileBackups(backups []fileBackup) error {
	var errs []error
	for _, b := range backups {
		if b.existed {
			if err := harness.WriteFileAtomic(b.path, b.data, 0644); err != nil {
				errs = append(errs, fmt.Errorf("回滚写回 [%s] 失败: %w", b.path, err))
			}
		} else {
			if err := os.Remove(b.path); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, fmt.Errorf("回滚清理 [%s] 失败: %w", b.path, err))
			}
		}
	}
	return errors.Join(errs...)
}

func wrapRollbackError(origErr error, backups []fileBackup) error {
	if rbErr := restoreFileBackups(backups); rbErr != nil {
		return fmt.Errorf("%w；且状态回滚失败: %v", origErr, rbErr)
	}
	return origErr
}

func fileSHA256(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func validateRelayTransition(action string, from TaskStatus, force bool) error {
	switch action {
	case "claim":
		if from == StatusDone {
			return fmt.Errorf("任务已处于 DONE 终态，禁止重新认领")
		}
		return nil
	case "resume":
		if from == StatusDone {
			return fmt.Errorf("任务已处于 DONE 终态，禁止接棒恢复")
		}
		if !force && from != StatusHandoverReady && from != StatusBlocked {
			return fmt.Errorf("任务当前状态为 [%s]，仅允许从 HANDOVER_READY 或 BLOCKED 状态接棒恢复（其余非交接状态请使用 claim 或 --force）", from)
		}
		return nil
	case "handover":
		if from == StatusDone {
			return fmt.Errorf("任务已处于 DONE 终态，禁止再次交接")
		}
		if !force && from != StatusClaimed && from != StatusInProgress && from != StatusBlocked {
			return fmt.Errorf("任务当前状态为 [%s]，不允许流转至 HANDOVER_READY（需先认领或恢复为施工状态）", from)
		}
		return nil
	case "done":
		if from == StatusDone {
			return fmt.Errorf("任务已处于 DONE 终态，禁止重复归档交付")
		}
		if !force && from != StatusClaimed && from != StatusInProgress && from != StatusBlocked && from != StatusHandoverReady {
			return fmt.Errorf("任务当前状态为 [%s]，不允许直接归档为 DONE（需先认领任务）", from)
		}
		return nil
	default:
		return fmt.Errorf("未知的任务状态迁移操作: %s", action)
	}
}

func validateLockAndRole(manifest *TaskManifest, lock *TaskLock, agent, requestedRole string, force bool) (string, error) {
	if lock == nil {
		return "", fmt.Errorf("当前任务未被认领，禁止执行状态流转")
	}
	if !force {
		if lock.TaskId != "" && manifest.TaskId != "" && lock.TaskId != manifest.TaskId {
			return "", fmt.Errorf("任务锁关联的任务 ID [%s] 与当前看板 [%s] 不一致，拒绝状态流转", lock.TaskId, manifest.TaskId)
		}
		if lock.OwnerAgent != agent {
			if lock.IsExpired() {
				return "", fmt.Errorf("任务租约已过期且原持有人为 [%s]，非原持有人 [%s] 不能直接流转状态（请先认领或使用 --force）", lock.OwnerAgent, agent)
			}
			return "", fmt.Errorf("无权操作由 [%s] 持有的任务锁 (请使用 --force 强制操作)", lock.OwnerAgent)
		}
		currentSessionId := DetectCurrentSessionId()
		if lock.SessionId != "" && lock.SessionId != currentSessionId {
			return "", fmt.Errorf("任务当前正被同一工具 [%s] 的另一会话 (%s) 锁定施工，请等待其交接或使用 --force",
				lock.OwnerAgent, lock.SessionId)
		}
	}

	boundRole := strings.ToLower(strings.TrimSpace(lock.Role))
	if boundRole == "" || boundRole == "none" || boundRole == "any" {
		boardRole := strings.ToLower(strings.TrimSpace(manifest.CurrentRole))
		if boardRole != "" && boardRole != "none" && boardRole != "any" {
			boundRole = boardRole
		}
	}

	reqRole := strings.ToLower(strings.TrimSpace(requestedRole))
	if reqRole != "" && reqRole != "none" && reqRole != "any" &&
		boundRole != "" && boundRole != "none" && boundRole != "any" &&
		reqRole != boundRole && !force {
		return "", fmt.Errorf("当前任务锁与看板已绑定角色 [%s]，拒绝通过参数越权冒用角色 [%s] (如需覆盖请使用 --force)", boundRole, reqRole)
	}

	effectiveRole := boundRole
	if effectiveRole == "" && reqRole != "" {
		effectiveRole = reqRole
	}
	return effectiveRole, nil
}

func resolveRelayRoot(rootDir string) string {
	root := rootDir
	if root == "" {
		root = "."
	}
	if repoRoot, err := git.GetRepoRoot(root); err == nil && repoRoot != "" {
		root = repoRoot
	}
	return root
}

func hashDigestFile(h io.Writer, label, filePath string) {
	info, err := os.Lstat(filePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		_, _ = fmt.Fprintf(h, "%s_ERR_STAT:%v\n", label, err)
		return
	}
	if !info.Mode().IsRegular() {
		return
	}
	_, _ = fmt.Fprintf(h, "%s:%o:%d:", label, info.Mode().Perm(), info.Size())
	f, openErr := os.Open(filePath)
	if openErr != nil {
		_, _ = fmt.Fprintf(h, "ERR_OPEN:%v\n", openErr)
		return
	}
	if _, copyErr := io.Copy(h, f); copyErr != nil {
		_, _ = fmt.Fprintf(h, "ERR_COPY:%v", copyErr)
	}
	_ = f.Close()
	_, _ = h.Write([]byte{'\n'})
}

// ComputeWorkspaceDigest 计算当前工作区源码快照摘要（含 node_modules、符号链接真实目标内容、权限位与 Git 暂存树输入）
func ComputeWorkspaceDigest(root string) string {
	if root == "" {
		root = "."
	}
	h := sha256.New()
	headCmd := exec.Command("git", "--no-optional-locks", "rev-parse", "HEAD")
	headCmd.Dir = root
	if headOut, err := headCmd.Output(); err == nil {
		_, _ = fmt.Fprintf(h, "HEAD:%s\n", strings.TrimSpace(string(headOut)))
	}
	if commonDir, err := git.GetGitCommonDir(root); err == nil && commonDir != "" {
		hashDigestFile(h, "GIT_EXCLUDE", filepath.Join(commonDir, "info", "exclude"))
	}
	// 通过 git --no-optional-locks ls-files --stage 读取逻辑暂存树，避免 git status 刷新索引 stat 缓存引发假变化
	stageCmd := exec.Command("git", "--no-optional-locks", "ls-files", "--stage", "-z")
	stageCmd.Dir = root
	if stageOut, err := stageCmd.Output(); err == nil {
		_, _ = h.Write([]byte("GIT_STAGE:"))
		_, _ = h.Write(stageOut)
		_, _ = h.Write([]byte{'\n'})
	}

	var files []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil || rel == "." {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		if d.IsDir() {
			switch d.Name() {
			case ".git", ".ai-memory":
				return filepath.SkipDir
			}
			return nil
		}
		if slashRel == "TASK.md" || slashRel == "MEMORY.md" {
			return nil
		}
		files = append(files, slashRel)
		return nil
	})
	sort.Strings(files)
	for _, slashRel := range files {
		full := filepath.Join(root, filepath.FromSlash(slashRel))
		info, err := os.Lstat(full)
		if err != nil {
			_, _ = fmt.Fprintf(h, "ERR_STAT:%s:%v\n", slashRel, err)
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, rErr := os.Readlink(full)
			if rErr != nil {
				_, _ = fmt.Fprintf(h, "SYMLINK_ERR:%s:%v\n", slashRel, rErr)
			} else {
				_, _ = fmt.Fprintf(h, "SYMLINK:%s:%s\n", slashRel, filepath.ToSlash(target))
				hashSymlinkTarget(h, full, slashRel)
			}
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		_, _ = fmt.Fprintf(h, "FILE:%s:%o:%d:", slashRel, info.Mode().Perm(), info.Size())
		f, openErr := os.Open(full)
		if openErr != nil {
			_, _ = fmt.Fprintf(h, "ERR_READ:%v\n", openErr)
			continue
		}
		if _, copyErr := io.Copy(h, f); copyErr != nil {
			_, _ = fmt.Fprintf(h, "ERR_READ:%v", copyErr)
		}
		_ = f.Close()
		_, _ = h.Write([]byte{'\n'})
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// hashSymlinkTarget 解析符号链接真实目标（支持单文件或目录递归），防止环路并纳入内容摘要
func hashSymlinkTarget(h io.Writer, linkPath, slashRel string) {
	resolved, err := filepath.EvalSymlinks(linkPath)
	if err != nil {
		_, _ = fmt.Fprintf(h, "SYMLINK_TARGET_ERR:%s:%v\n", slashRel, err)
		return
	}
	visited := make(map[string]bool)
	hashResolvedSymlinkTarget(h, filepath.Clean(resolved), slashRel, visited)
}

func hashResolvedSymlinkTarget(h io.Writer, targetPath, logicalRel string, visited map[string]bool) {
	cleanPath := filepath.Clean(targetPath)
	info, err := os.Stat(cleanPath)
	if err != nil {
		_, _ = fmt.Fprintf(h, "SYMLINK_TARGET_ERR:%s:%v\n", logicalRel, err)
		return
	}
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return
		}
		_, _ = fmt.Fprintf(h, "SYMLINK_FILE:%s:%o:%d:", logicalRel, info.Mode().Perm(), info.Size())
		f, openErr := os.Open(cleanPath)
		if openErr != nil {
			_, _ = fmt.Fprintf(h, "ERR_READ:%v\n", openErr)
			return
		}
		if _, copyErr := io.Copy(h, f); copyErr != nil {
			_, _ = fmt.Fprintf(h, "ERR_READ:%v", copyErr)
		}
		_ = f.Close()
		_, _ = h.Write([]byte{'\n'})
		return
	}
	if visited[cleanPath] {
		_, _ = fmt.Fprintf(h, "SYMLINK_CYCLE:%s\n", logicalRel)
		return
	}
	visited[cleanPath] = true
	_, _ = fmt.Fprintf(h, "SYMLINK_DIR:%s\n", logicalRel)
	entries, readErr := os.ReadDir(cleanPath)
	if readErr != nil {
		_, _ = fmt.Fprintf(h, "SYMLINK_DIR_ERR:%s:%v\n", logicalRel, readErr)
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() && (name == ".git" || name == ".ai-memory") {
			continue
		}
		subPath := filepath.Join(cleanPath, name)
		subRel := logicalRel + "/" + name
		linfo, lerr := os.Lstat(subPath)
		if lerr != nil {
			_, _ = fmt.Fprintf(h, "SYMLINK_TARGET_ERR:%s:%v\n", subRel, lerr)
			continue
		}
		if linfo.Mode()&os.ModeSymlink != 0 {
			rawTarget, _ := os.Readlink(subPath)
			_, _ = fmt.Fprintf(h, "SYMLINK:%s:%s\n", subRel, filepath.ToSlash(rawTarget))
			subResolved, evalErr := filepath.EvalSymlinks(subPath)
			if evalErr != nil {
				_, _ = fmt.Fprintf(h, "SYMLINK_TARGET_ERR:%s:%v\n", subRel, evalErr)
				continue
			}
			hashResolvedSymlinkTarget(h, subResolved, subRel, visited)
			continue
		}
		if entry.IsDir() {
			subResolved, evalErr := filepath.EvalSymlinks(subPath)
			if evalErr != nil {
				subResolved = subPath
			}
			hashResolvedSymlinkTarget(h, subResolved, subRel, visited)
			continue
		}
		hashResolvedSymlinkTarget(h, subPath, subRel, visited)
	}
}

// DetectCurrentAgent 智能嗅探当前执行环境对应的 Agent 名称。
// 若无法确定当前调用者身份，严格返回 ""，不依赖历史任务与硬编码猜测。
func DetectCurrentAgent(rootDir string) string {
	return detectCurrentAgentWithInspector(rootDir, nil)
}

func detectCurrentAgentWithInspector(rootDir string, inspector agentinfo.ProcessInspector) string {
	if rootDir == "" {
		rootDir = "."
	}

	termProgram := strings.ToLower(os.Getenv("TERM_PROGRAM"))
	gitIpc := strings.ToLower(os.Getenv("VSCODE_GIT_IPC_HANDLE"))
	cfg, _, cfgErr := config.LoadWithGlobal(rootDir)

	profiles := cfg.Agent.Profiles
	if cfgErr != nil {
		profiles = nil
	}

	ctx := agentinfo.InspectContextFull(os.Getenv, termProgram, gitIpc, profiles, inspector, time.Now())
	if ctx.RunnerStatus == agentinfo.StatusAmbiguous {
		return ""
	}
	if ctx.RunnerStatus == agentinfo.StatusKnown && ctx.Runner != "" {
		return ctx.Runner
	}

	return ""
}

// GetActiveRoleCardPath 获取当前会话角色边界卡片路径（私有会话级，不污染根目录共享规则）
func GetActiveRoleCardPath(rootDir string) string {
	if rootDir == "" {
		rootDir = "."
	}
	return filepath.Join(rootDir, ".ai-memory", "sessions", "active-role.md")
}

func writeActiveRoleCard(rootDir, agent, role, taskId string) error {
	normRole, err := NormalizeRole(role)
	if err != nil {
		return err
	}
	if normRole != RoleDev && normRole != RoleTest && normRole != RoleOps {
		return nil
	}

	var roleDesc string
	switch normRole {
	case RoleDev:
		roleDesc = "负责依据 MAP.md 与 contexts/context.md 开展架构寻路、核心功能编码实现与本地单测编写，完成后执行 agate task handover 移交测试角色。"
	case RoleTest:
		roleDesc = "负责独立复核前序开发快照与审查物证、补充边界测试并运行 agate verify 验收，通过后移交运维部署角色。"
	case RoleOps:
		roleDesc = "负责核验测试验收物证与工作区快照指纹 (snapshot_digest) 一致性，确认全量门禁绿灯后执行交付归档。"
	}

	cardPath := GetActiveRoleCardPath(rootDir)
	if err := os.MkdirAll(filepath.Dir(cardPath), 0755); err != nil {
		return fmt.Errorf("创建会话角色卡片目录失败: %w", err)
	}

	content := fmt.Sprintf(`# Agate 会话角色边界卡 (Session Active Role)

- **任务编号**: %s
- **当前执行工具**: %s
- **当前绑定角色**: %s
- **更新时间**: %s

## 角色核心职责
%s

## 绝对安全边界
> ⚠️ **安全边界声明**：角色职责不自动授予 Git 提交、推送、发布或生产部署权限，外溢动作仍须人类显式指令授权。
`, taskId, agent, normRole, time.Now().Format("2006-01-02 15:04:05"), roleDesc)

	return harness.WriteFileAtomic(cardPath, []byte(content), 0644)
}

// ClaimTask 认领当前任务，抢占租约锁并将状态流转至 CLAIMED
func ClaimTask(rootDir string, agent string, force bool) (*TaskManifest, *TaskLock, error) {
	return ClaimTaskWithRole(rootDir, agent, "", force)
}

// ClaimTaskWithRole 以指定角色认领当前任务，抢占租约锁并将状态流转至 CLAIMED
func ClaimTaskWithRole(rootDir, agent, role string, force bool) (*TaskManifest, *TaskLock, error) {
	normRole, err := NormalizeRole(role)
	if err != nil {
		return nil, nil, err
	}
	return claimTaskWithStatus(rootDir, agent, normRole, force, StatusClaimed)
}

func claimTaskWithStatus(rootDir string, agent string, role string, force bool, targetStatus TaskStatus) (*TaskManifest, *TaskLock, error) {
	cleanAgent := strings.TrimSpace(agent)
	if cleanAgent == "" {
		return nil, nil, fmt.Errorf("无法确定任务执行者身份 (agent 为空)，拒绝认领或流转任务状态")
	}
	agent = cleanAgent
	root := resolveRelayRoot(rootDir)

	releaseGuard, err := acquireLockTransitionGuard(root)
	if err != nil {
		return nil, nil, err
	}
	defer releaseGuard()

	return claimTaskLocked(root, agent, role, force, targetStatus)
}

func claimTaskLocked(root, agent, role string, force bool, targetStatus TaskStatus) (*TaskManifest, *TaskLock, error) {
	taskPath := filepath.Join(root, "TASK.md")
	lockPath := GetLockPath(root)
	cardPath := GetActiveRoleCardPath(root)
	backups, bakErr := captureFileBackups(taskPath, lockPath, cardPath)
	if bakErr != nil {
		return nil, nil, bakErr
	}

	// 确保 TASK.md 存在
	if _, err := os.Stat(taskPath); os.IsNotExist(err) {
		if err := harness.WriteFileAtomic(taskPath, templates.DefaultTaskTpl, 0644); err != nil {
			return nil, nil, fmt.Errorf("初始化 TASK.md 失败: %w", err)
		}
	}

	manifest, err := LoadTaskBoard(taskPath)
	if err != nil {
		return nil, nil, err
	}
	action := "claim"
	if targetStatus == StatusInProgress {
		action = "resume"
	}
	if err := validateRelayTransition(action, manifest.Status, force); err != nil {
		return nil, nil, err
	}
	effectiveRole := role
	if !force && (manifest.Status == StatusInProgress || manifest.Status == StatusClaimed) {
		// 续租不能改变角色或将施工中的任务退回 CLAIMED。角色变更须交接或显式强制改派。
		targetStatus = manifest.Status
		bound := strings.ToLower(strings.TrimSpace(manifest.CurrentRole))
		lease, err := ReadLock(root)
		if err != nil {
			return nil, nil, err
		}
		if lease != nil && lease.Role != "" && lease.Role != "none" && lease.Role != "any" {
			if bound != "" && bound != "none" && bound != "any" && lease.Role != bound {
				return nil, nil, fmt.Errorf("租约角色与看板不一致，请核对任务后再认领")
			}
			bound = lease.Role
		}
		if bound != "" && bound != "none" && bound != "any" {
			if role != "" && role != bound {
				return nil, nil, fmt.Errorf("角色 [%s] 续租时不能改为 [%s]，请先交接或使用 --force 改派", bound, role)
			}
			effectiveRole = bound
		}
	}
	if !force && (manifest.Status == StatusHandoverReady || manifest.Status == StatusBlocked) {
		resolvedRole, hErr := validateHandoffTarget(manifest, agent, role)
		if hErr != nil {
			return nil, nil, hErr
		}
		effectiveRole = resolvedRole
	}

	allowSteal := force
	lock, err := acquireLockLocked(root, manifest.TaskId, agent, effectiveRole, DefaultLeaseDuration, allowSteal)
	if err != nil {
		return nil, nil, wrapRollbackError(err, backups)
	}

	if force {
		appendHandoverTimeline(manifest, manifest.CurrentAgent, agent, "", fmt.Sprintf("--force 强制认领，原角色 %s，新角色 %s", manifest.CurrentRole, lock.Role))
	}
	manifest.Status = targetStatus
	manifest.CurrentAgent = agent
	if effectiveRole != "" {
		manifest.CurrentRole = effectiveRole
	} else if manifest.CurrentRole == "" {
		manifest.CurrentRole = "none"
	}
	if manifest.NextRole == "" {
		manifest.NextRole = "any"
	}
	manifest.Revision++

	if err := SaveTaskBoard(taskPath, manifest); err != nil {
		return nil, nil, wrapRollbackError(err, backups)
	}

	if err := writeActiveRoleCard(root, agent, manifest.CurrentRole, manifest.TaskId); err != nil {
		return nil, nil, wrapRollbackError(err, backups)
	}

	return manifest, lock, nil
}

func parseEvidenceMetaFromHTML(htmlContent string) map[string]string {
	meta := make(map[string]string)
	marker := `<meta name="agate-evidence" content="`
	idx := strings.Index(htmlContent, marker)
	if idx < 0 {
		return meta
	}
	rest := htmlContent[idx+len(marker):]
	endIdx := strings.IndexByte(rest, '"')
	if endIdx < 0 {
		return meta
	}
	if strings.Contains(rest[endIdx:], marker) {
		return nil
	}
	raw := html.UnescapeString(rest[:endIdx])
	for _, part := range strings.Split(raw, ";") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			return nil
		}
		k := strings.TrimSpace(kv[0])
		if _, duplicate := meta[k]; k == "" || duplicate {
			return nil
		}
		v, err := url.QueryUnescape(kv[1])
		if err != nil {
			return nil
		}
		meta[k] = v
	}
	return meta
}

// CLI 使用发行版本号。直接调用库且未传版本时，按当前可执行文件的摘要区分开发构建。
var localVersion = sync.OnceValues(func() (string, error) {
	name, err := os.Executable()
	if err != nil {
		return "", err
	}
	digest, err := fileSHA256(name)
	if err != nil {
		return "", err
	}
	return "local-" + digest, nil
})

type evidenceBinding struct {
	policyDigest string
	toolVersion  string
}

func currentBinding(root string, opts HandoverOptions) (evidenceBinding, error) {
	cfg, _, err := config.LoadWithGlobal(root)
	if err != nil {
		return evidenceBinding{}, err
	}
	b := evidenceBinding{policyDigest: reporter.PolicyDigest(cfg), toolVersion: strings.TrimSpace(opts.ToolVersion)}
	if opts.PolicyDigest != "" && b.policyDigest != opts.PolicyDigest {
		return evidenceBinding{}, fmt.Errorf("验证策略在自检期间发生变化，请重新验证")
	}
	if b.toolVersion == "" {
		b.toolVersion, err = localVersion()
		if err != nil {
			return evidenceBinding{}, fmt.Errorf("无法确定工具版本: %w", err)
		}
	}
	return b, nil
}

func (binding evidenceBinding) verifyOpsReusableReceipt(root string, manifest *TaskManifest) error {
	if manifest == nil || manifest.ReceiptHTML == "" || manifest.ReceiptHTML == "none" {
		return fmt.Errorf("运维角色 [ops] 在跳过验证时缺少前序审查物证，禁止交付")
	}
	if strings.TrimSpace(manifest.ReceiptDigest) == "" {
		return fmt.Errorf("运维角色 [ops] 在跳过验证时前序审查物证缺少 receipt_digest 校验摘要，禁止复用")
	}
	receiptRel := filepath.FromSlash(manifest.ReceiptHTML)
	if !filepath.IsLocal(receiptRel) || harness.CheckProjectPath(root, receiptRel) != nil {
		return fmt.Errorf("运维角色 [ops] 前序物证路径无效，禁止复用")
	}
	receiptFull := filepath.Join(root, receiptRel)
	htmlBytes, readErr := os.ReadFile(receiptFull)
	if readErr != nil {
		return fmt.Errorf("运维角色 [ops] 前序审查物证缺失或不可读 [%s]: %w", manifest.ReceiptHTML, readErr)
	}
	sum := sha256.Sum256(htmlBytes)
	actualDigest := hex.EncodeToString(sum[:])
	if manifest.ReceiptDigest != actualDigest {
		return fmt.Errorf("运维角色 [ops] 前序审查物证校验值不匹配，可能已被篡改或替换")
	}

	ev := parseEvidenceMetaFromHTML(string(htmlBytes))
	if len(ev) == 0 {
		return fmt.Errorf("运维角色 [ops] 前序审查物证缺少有效的结构化元数据，禁止复用")
	}
	if manifest.TaskId == "" || ev["task"] != manifest.TaskId {
		return fmt.Errorf("运维角色 [ops] 前序物证绑定任务 ID (%s) 与当前任务 (%s) 不一致", ev["task"], manifest.TaskId)
	}
	evRole := strings.ToLower(strings.TrimSpace(ev["role"]))
	if evRole != RoleTest {
		return fmt.Errorf("运维角色 [ops] 跳过复验时仅允许复用测试角色 [test] 产出的物证，当前前序物证角色为 %q，禁止复用", ev["role"])
	}
	if ev["static"] != reporter.CheckPassed {
		return fmt.Errorf("运维角色 [ops] 前序物证静态检查未通过 (static=%q)，禁止跳过复验", ev["static"])
	}
	if ev["dynamic"] != reporter.CheckPassed {
		return fmt.Errorf("运维角色 [ops] 前序物证动态测试未实际通过 (dynamic=%q)，禁止跳过复验", ev["dynamic"])
	}
	if ev["schema_version"] != reporter.EvidenceSchemaVersion || ev["overall_status"] != "PASS" || ev["diff_status"] != reporter.CheckPassed {
		return fmt.Errorf("运维角色 [ops] 前序物证版本过旧、综合状态非 PASS 或 Diff 不完整，须重新验证")
	}
	if ev["policy_digest"] != binding.policyDigest || ev["tool_version"] != binding.toolVersion {
		return fmt.Errorf("运维角色 [ops] 前序物证验证策略或工具版本不匹配，须重新验证")
	}
	if ev["verify_mode"] != "reverified" || manifest.VerifyMode != "reverified" {
		return fmt.Errorf("运维角色 [ops] 前序物证验证模式为 %q，未包含完整动态测试通过物证，禁止复用", ev["verify_mode"])
	}

	curDigest := ComputeWorkspaceDigest(root)
	if manifest.SnapshotDigest == "" || manifest.SnapshotDigest == "none" || curDigest != manifest.SnapshotDigest || ev["snapshot"] != manifest.SnapshotDigest {
		return fmt.Errorf("运维角色 [ops] 检测到代码快照已过期或与前序物证绑定不一致，跳过验证时禁止直接交付")
	}
	return nil
}

func preflightRelayCheck(action string, opts HandoverOptions) (relaySnapshot, *TaskManifest, error) {
	root := resolveRelayRoot(opts.RootDir)

	if _, err := NormalizeRole(opts.CurrentRole); err != nil {
		return relaySnapshot{}, nil, err
	}
	if action == "handover" {
		if _, err := NormalizeRole(opts.NextRole); err != nil {
			return relaySnapshot{}, nil, err
		}
	}

	currentAgent := strings.TrimSpace(opts.CurrentAgent)
	if currentAgent == "" {
		currentAgent = strings.TrimSpace(DetectCurrentAgent(root))
	}
	if currentAgent == "" {
		return relaySnapshot{}, nil, fmt.Errorf("无法确定任务执行者身份 (currentAgent 为空)，拒绝流转任务")
	}

	taskPath := filepath.Join(root, "TASK.md")
	manifest, err := LoadTaskBoard(taskPath)
	if err != nil {
		return relaySnapshot{}, nil, err
	}
	if err := validateRelayTransition(action, manifest.Status, opts.Force); err != nil {
		return relaySnapshot{}, nil, err
	}

	lock, err := ReadLock(root)
	if err != nil {
		return relaySnapshot{}, nil, err
	}
	effectiveRole, err := validateLockAndRole(manifest, lock, currentAgent, opts.CurrentRole, opts.Force)
	if err != nil {
		return relaySnapshot{}, nil, err
	}

	binding, err := currentBinding(root, opts)
	if err != nil {
		return relaySnapshot{}, nil, err
	}
	if effectiveRole == RoleOps && opts.SkipVerify {
		if err := binding.verifyOpsReusableReceipt(root, manifest); err != nil {
			return relaySnapshot{}, nil, err
		}
	}

	snap := relaySnapshot{
		RootDir:        root,
		TaskPath:       taskPath,
		TaskId:         manifest.TaskId,
		Status:         manifest.Status,
		Revision:       manifest.Revision,
		EffectiveRole:  effectiveRole,
		LockGeneration: lock.Generation,
		LockOwner:      lock.OwnerAgent,
		LockSession:    lock.SessionId,
		binding:        binding,
		ReceiptDigest:  manifest.ReceiptDigest,
	}
	return snap, manifest, nil
}

func snapshotToBaseline(snap relaySnapshot) *RelayBaseline {
	return &RelayBaseline{
		TaskPath:       snap.TaskPath,
		TaskID:         snap.TaskId,
		Status:         snap.Status,
		Revision:       snap.Revision,
		EffectiveRole:  snap.EffectiveRole,
		LockGeneration: snap.LockGeneration,
		LockOwner:      snap.LockOwner,
		LockSession:    snap.LockSession,
		binding:        snap.binding,
		ReceiptDigest:  snap.ReceiptDigest,
	}
}

func assertSnapshotMatchesBaseline(snap relaySnapshot, baseline *RelayBaseline) error {
	if baseline == nil {
		return nil
	}
	if snap.binding != baseline.binding {
		return fmt.Errorf("验证策略或工具版本已变化，请重新验证")
	}
	if snap.ReceiptDigest != baseline.ReceiptDigest || snap.EffectiveRole != baseline.EffectiveRole || snap.TaskId != baseline.TaskID || snap.Status != baseline.Status || snap.Revision != baseline.Revision {
		return fmt.Errorf("并发冲突：任务看板在自检期间已被其他会话更新，取消本次操作")
	}
	if snap.LockGeneration != baseline.LockGeneration || snap.LockOwner != baseline.LockOwner || snap.LockSession != baseline.LockSession {
		return fmt.Errorf("并发冲突：任务租约锁在自检期间已发生变更，取消本次操作")
	}
	return nil
}

// PreflightHandoverBaseline 在运行耗时动态自检前执行只读预检并锁定看板与租约基线快照。
func PreflightHandoverBaseline(opts HandoverOptions) (*RelayBaseline, error) {
	snap, _, err := preflightRelayCheck("handover", opts)
	if err != nil {
		return nil, err
	}
	return snapshotToBaseline(snap), nil
}

// PreflightDoneBaseline 在运行耗时终态自检前执行只读预检并锁定看板与租约基线快照。
func PreflightDoneBaseline(opts HandoverOptions) (*RelayBaseline, error) {
	snap, _, err := preflightRelayCheck("done", opts)
	if err != nil {
		return nil, err
	}
	return snapshotToBaseline(snap), nil
}

// PreflightHandover 在运行耗时动态自检与改变熔断状态之前执行只读预检。
func PreflightHandover(opts HandoverOptions) error {
	_, err := PreflightHandoverBaseline(opts)
	return err
}

// PreflightDone 在运行耗时终态自检与改变熔断状态之前执行只读预检。
func PreflightDone(opts HandoverOptions) error {
	_, err := PreflightDoneBaseline(opts)
	return err
}

func resolveRelayDynamicStatus(opts HandoverOptions) (executed bool, status, reason string) {
	if opts.TestExecuted {
		return true, reporter.CheckPassed, ""
	}
	return false, reporter.CheckSkipped, opts.TestOutput
}

// 只有通过前置物证校验的 ops 才能标记为复用，提交时再次核对同一份物证。
func relayVerifyMode(snap relaySnapshot, opts HandoverOptions, executed bool) string {
	switch {
	case opts.SkipVerify && snap.EffectiveRole == RoleOps:
		return "reused"
	case opts.SkipVerify:
		return "skipped"
	case !executed:
		return "static_only"
	default:
		return "reverified"
	}
}

func (snap relaySnapshot) recheckReceipt(opts HandoverOptions, latest *TaskManifest, report *reporter.ReportData, path string) error {
	current, err := currentBinding(snap.RootDir, opts)
	if err != nil {
		return err
	}
	if current != snap.binding || current.policyDigest != report.PolicyDigest || current.toolVersion != report.ToolVersion {
		return fmt.Errorf("验证策略或工具版本在报告生成期间变化，取消状态流转")
	}
	if snap.ReceiptDigest != latest.ReceiptDigest {
		return fmt.Errorf("前序物证在验证期间被替换，取消状态流转")
	}
	if opts.SkipVerify && snap.EffectiveRole == RoleOps {
		if err := current.verifyOpsReusableReceipt(snap.RootDir, latest); err != nil {
			return err
		}
		if latest.SnapshotDigest != report.SnapshotDigest {
			return fmt.Errorf("复用的前序物证与本次快照不一致")
		}
	}
	if err := harness.CheckProjectPath(snap.RootDir, path); err != nil {
		return err
	}
	if digest, err := fileSHA256(path); err != nil || digest != report.HTMLDigest {
		return fmt.Errorf("暂存审查物证已变化或不可读，取消状态流转")
	}
	return nil
}

// HandoverTask 执行安全自检、编译物证、并在同一事务锁边界下流转至 HANDOVER_READY 并释放锁
func HandoverTask(opts HandoverOptions) (retManifest *TaskManifest, retPath string, retErr error) {
	curRole, err := NormalizeRole(opts.CurrentRole)
	if err != nil {
		return nil, "", err
	}
	nextRole, err := NormalizeRole(opts.NextRole)
	if err != nil {
		return nil, "", err
	}

	snap, manifest, err := preflightRelayCheck("handover", opts)
	if err != nil {
		return nil, "", err
	}
	if err := assertSnapshotMatchesBaseline(snap, opts.Baseline); err != nil {
		return nil, "", err
	}
	root := snap.RootDir
	currentAgent := strings.TrimSpace(opts.CurrentAgent)
	if currentAgent == "" {
		currentAgent = strings.TrimSpace(DetectCurrentAgent(root))
	}

	preDigest := opts.PreVerifyDigest
	if preDigest == "" {
		preDigest = ComputeWorkspaceDigest(root)
	}

	// 1. 锁外执行耗时验证门禁拦截
	var auditResult *guard.AuditResult
	staticStatus := reporter.CheckSkipped
	staticReason := "使用 --skip-verify 应急跳过静态审计"
	dynamicStatus := reporter.CheckSkipped
	dynamicReason := "使用 --skip-verify 应急跳过动态自检"
	testExecuted := false
	testPassed := false
	testOutput := opts.TestOutput

	if !opts.SkipVerify {
		auditResult = guard.RunPreflightAudit(root)
		if auditResult.HasErrors() {
			return nil, "", fmt.Errorf("交接前门禁自检未通过，发现 %d 处阻断违规项，禁止交接！请先修复", len(auditResult.Violations))
		}
		staticStatus = reporter.CheckPassed
		staticReason = ""
		if !opts.TestPassed {
			msg := guard.MaskSensitiveText(opts.TestOutput)
			if msg == "" {
				msg = "(动态测试未通过，无标准输出)"
			}
			return nil, "", fmt.Errorf("交接前动态测试未通过: %s，禁止交接！请先修复", msg)
		}
		testPassed = true
		testExecuted, dynamicStatus, dynamicReason = resolveRelayDynamicStatus(opts)
	} else {
		auditResult = &guard.AuditResult{}
	}

	postDigest := ComputeWorkspaceDigest(root)
	if !opts.SkipVerify && postDigest != preDigest {
		return nil, "", fmt.Errorf("自检验证期间工作区文件发生变化，验证物证已失效，请重新执行交接")
	}

	verifyMode := relayVerifyMode(snap, opts, testExecuted)

	effectiveRole := snap.EffectiveRole
	if effectiveRole == "" {
		effectiveRole = curRole
	}
	if effectiveRole == "" {
		effectiveRole = "none"
	}

	// 2. 锁外编译暂存 HTML 审查报告（仅当事务锁提交成功后再原子发布为正式 review-*.html）
	pendingPath, finalPath, pErr := preparePendingReportPath(root)
	if pErr != nil {
		return nil, "", fmt.Errorf("准备交接物证路径失败: %w", pErr)
	}
	start := time.Now()
	outPath, reportData, rErr := reporter.BuildReport(reporter.ReportOptions{
		RootDir:        root,
		OutputFile:     pendingPath,
		SkipGuard:      opts.SkipVerify,
		Duration:       time.Since(start).Round(time.Millisecond).String(),
		AuditResult:    auditResult,
		StaticStatus:   staticStatus,
		StaticReason:   staticReason,
		TestExecuted:   testExecuted,
		TestPassed:     testPassed,
		TestOutput:     testOutput,
		DynamicStatus:  dynamicStatus,
		DynamicReason:  dynamicReason,
		TaskID:         manifest.TaskId,
		RelayRole:      effectiveRole,
		SnapshotDigest: postDigest,
		VerifyMode:     verifyMode,
		ToolVersion:    snap.binding.toolVersion,
		PolicyDigest:   snap.binding.policyDigest,
	})
	if rErr != nil {
		return nil, "", fmt.Errorf("编译交接物证报告失败: %w", rErr)
	}
	activeReportPath := outPath
	committed := false
	defer func() {
		if !committed && activeReportPath != "" {
			if rmErr := removeReportFile(activeReportPath); rmErr != nil && !os.IsNotExist(rmErr) {
				retErr = errors.Join(retErr, fmt.Errorf("清理未提交审查物证文件 [%s] 失败: %w", activeReportPath, rmErr))
			}
		}
	}()
	if reportData.Status == "FAIL" {
		return nil, "", fmt.Errorf("交接审查报告为 FAIL，禁止流转: %s %s", reportData.DiffError, reportData.ContextError)
	}
	verifyMode = reportData.VerifyMode

	// 3. 在事务锁下复核快照与租约代次并原子提交看板、角色卡和释放锁
	releaseGuard, gErr := acquireLockTransitionGuard(root)
	if gErr != nil {
		return nil, "", gErr
	}
	defer releaseGuard()

	latestManifest, err := LoadTaskBoard(snap.TaskPath)
	if err != nil {
		return nil, "", err
	}
	latestLock, err := ReadLock(root)
	if err != nil {
		return nil, "", err
	}
	expected := snap
	if opts.Baseline != nil {
		expected.TaskId = opts.Baseline.TaskID
		expected.Status = opts.Baseline.Status
		expected.Revision = opts.Baseline.Revision
		expected.LockGeneration = opts.Baseline.LockGeneration
		expected.LockOwner = opts.Baseline.LockOwner
		expected.LockSession = opts.Baseline.LockSession
	}
	if latestManifest.TaskId != expected.TaskId || latestManifest.Status != expected.Status || latestManifest.Revision != expected.Revision {
		return nil, "", fmt.Errorf("并发冲突：任务看板在验证期间已被其他会话更新，取消本次交接提交")
	}
	if latestLock == nil || latestLock.Generation != expected.LockGeneration || latestLock.OwnerAgent != expected.LockOwner || latestLock.SessionId != expected.LockSession {
		return nil, "", fmt.Errorf("并发冲突：任务租约锁在验证期间已发生变更，取消本次交接提交")
	}
	if _, err := validateLockAndRole(latestManifest, latestLock, currentAgent, opts.CurrentRole, opts.Force); err != nil {
		return nil, "", err
	}
	if err := snap.recheckReceipt(opts, latestManifest, reportData, outPath); err != nil {
		return nil, "", err
	}
	if !opts.SkipVerify && ComputeWorkspaceDigest(root) != postDigest {
		return nil, "", fmt.Errorf("提交前检测到工作区文件再次变化，交接物证与工作区不一致，已中止提交")
	}

	lockPath := GetLockPath(root)
	cardPath := GetActiveRoleCardPath(root)
	backups, bakErr := captureFileBackups(snap.TaskPath, lockPath, cardPath)
	if bakErr != nil {
		return nil, "", bakErr
	}

	latestManifest.Status = StatusHandoverReady
	latestManifest.CurrentAgent = currentAgent
	if opts.NextAgent != "" {
		latestManifest.NextAgent = opts.NextAgent
	} else {
		latestManifest.NextAgent = "any"
	}
	latestManifest.CurrentRole = effectiveRole
	if nextRole != "" {
		latestManifest.NextRole = nextRole
	} else if latestManifest.NextRole == "" {
		latestManifest.NextRole = "any"
	}

	relReportPath := finalPath
	if rel, err := filepath.Rel(root, finalPath); err == nil && !strings.HasPrefix(rel, "..") {
		relReportPath = filepath.ToSlash(rel)
	}
	latestManifest.ReceiptHTML = relReportPath
	latestManifest.ReceiptDigest = reportData.HTMLDigest
	latestManifest.VerifyMode = verifyMode
	latestManifest.SnapshotDigest = postDigest
	if verifyMode == "reverified" {
		latestManifest.LastVerifiedAt = time.Now().Format("2006-01-02 15:04:05")
	}
	latestManifest.Revision++

	if strings.TrimSpace(opts.Note) != "" {
		appendNoteToBody(latestManifest, opts.Note)
	}
	appendHandoverTimeline(latestManifest, currentAgent, latestManifest.NextAgent, relReportPath, opts.Note)

	if err := writeActiveRoleCard(root, currentAgent, latestManifest.CurrentRole, latestManifest.TaskId); err != nil {
		return nil, "", wrapRollbackError(err, backups)
	}
	if err := SaveTaskBoard(snap.TaskPath, latestManifest); err != nil {
		return nil, "", wrapRollbackError(fmt.Errorf("保存交接任务看板失败: %w", err), backups)
	}
	if err := releaseLockLocked(root, currentAgent, opts.Force); err != nil {
		return nil, "", wrapRollbackError(fmt.Errorf("释放任务锁失败，已回滚交接状态: %w", err), backups)
	}
	if renameErr := renameReportFile(pendingPath, finalPath); renameErr != nil {
		return nil, "", wrapRollbackError(fmt.Errorf("发布交接审查物证失败 [%s]: %w", finalPath, renameErr), backups)
	}
	activeReportPath = finalPath

	committed = true
	return latestManifest, finalPath, nil
}

// DoneTask 完成任务并流转至 DONE 终态，生成终态审查物证并在事务锁内释放互斥锁
func DoneTask(opts HandoverOptions) (retManifest *TaskManifest, retPath string, retErr error) {
	curRole, err := NormalizeRole(opts.CurrentRole)
	if err != nil {
		return nil, "", err
	}

	snap, manifest, err := preflightRelayCheck("done", opts)
	if err != nil {
		return nil, "", err
	}
	if err := assertSnapshotMatchesBaseline(snap, opts.Baseline); err != nil {
		return nil, "", err
	}
	root := snap.RootDir
	currentAgent := strings.TrimSpace(opts.CurrentAgent)
	if currentAgent == "" {
		currentAgent = strings.TrimSpace(DetectCurrentAgent(root))
	}

	effectiveRole := snap.EffectiveRole
	if effectiveRole == "" {
		effectiveRole = curRole
	}
	if effectiveRole == "" {
		effectiveRole = "none"
	}

	preDigest := opts.PreVerifyDigest
	if preDigest == "" {
		preDigest = ComputeWorkspaceDigest(root)
	}

	// 1. 锁外执行门禁拦截
	var auditResult *guard.AuditResult
	staticStatus := reporter.CheckSkipped
	staticReason := "使用 --skip-verify 应急跳过静态审计"
	dynamicStatus := reporter.CheckSkipped
	dynamicReason := "使用 --skip-verify 应急跳过动态自检"
	testExecuted := false
	testPassed := false
	testOutput := opts.TestOutput

	if !opts.SkipVerify {
		auditResult = guard.RunPreflightAudit(root)
		if auditResult.HasErrors() {
			return nil, "", fmt.Errorf("任务归档自检未通过，发现 %d 处阻断违规项，禁止交付！请先修复", len(auditResult.Violations))
		}
		staticStatus = reporter.CheckPassed
		staticReason = ""
		if !opts.TestPassed {
			msg := guard.MaskSensitiveText(opts.TestOutput)
			if msg == "" {
				msg = "(动态测试未通过，无标准输出)"
			}
			return nil, "", fmt.Errorf("任务归档动态自检未通过: %s，禁止交付！请先修复", msg)
		}
		testPassed = true
		testExecuted, dynamicStatus, dynamicReason = resolveRelayDynamicStatus(opts)
	} else {
		auditResult = &guard.AuditResult{}
	}

	postDigest := ComputeWorkspaceDigest(root)
	if !opts.SkipVerify && postDigest != preDigest {
		return nil, "", fmt.Errorf("自检验证期间工作区文件发生变化，终态验证物证已失效，请重新执行归档")
	}

	verifyMode := relayVerifyMode(snap, opts, testExecuted)

	// 2. 锁外编译暂存 HTML 终态审查报告（仅当事务锁提交成功后再原子发布为正式 review-*.html）
	pendingPath, finalPath, pErr := preparePendingReportPath(root)
	if pErr != nil {
		return nil, "", fmt.Errorf("准备交付物证路径失败: %w", pErr)
	}
	start := time.Now()
	outPath, reportData, rErr := reporter.BuildReport(reporter.ReportOptions{
		RootDir:        root,
		OutputFile:     pendingPath,
		SkipGuard:      opts.SkipVerify,
		Duration:       time.Since(start).Round(time.Millisecond).String(),
		AuditResult:    auditResult,
		StaticStatus:   staticStatus,
		StaticReason:   staticReason,
		TestExecuted:   testExecuted,
		TestPassed:     testPassed,
		TestOutput:     testOutput,
		DynamicStatus:  dynamicStatus,
		DynamicReason:  dynamicReason,
		TaskID:         manifest.TaskId,
		RelayRole:      effectiveRole,
		SnapshotDigest: postDigest,
		VerifyMode:     verifyMode,
		ToolVersion:    snap.binding.toolVersion,
		PolicyDigest:   snap.binding.policyDigest,
	})
	if rErr != nil {
		return nil, "", fmt.Errorf("编译交付物证报告失败: %w", rErr)
	}
	activeReportPath := outPath
	committed := false
	defer func() {
		if !committed && activeReportPath != "" {
			if rmErr := removeReportFile(activeReportPath); rmErr != nil && !os.IsNotExist(rmErr) {
				retErr = errors.Join(retErr, fmt.Errorf("清理未提交审查物证文件 [%s] 失败: %w", activeReportPath, rmErr))
			}
		}
	}()

	if reportData.Status == "FAIL" {
		return nil, "", fmt.Errorf("终态审查报告为 FAIL，禁止归档: %s %s", reportData.DiffError, reportData.ContextError)
	}
	verifyMode = reportData.VerifyMode
	if effectiveRole == RoleOps && !opts.SkipVerify {
		if _, statErr := os.Stat(outPath); statErr != nil {
			return nil, "", fmt.Errorf("运维角色 [ops] 交付失败: 缺少有效审查物证文件 [%s]", outPath)
		}
		if postDigest == "" || postDigest == "none" {
			return nil, "", fmt.Errorf("运维角色 [ops] 交付失败: 无法计算有效源码快照摘要 snapshot_digest")
		}
	}

	// 3. 事务锁内复核并原子提交看板、角色卡与释放锁
	releaseGuard, gErr := acquireLockTransitionGuard(root)
	if gErr != nil {
		return nil, "", gErr
	}
	defer releaseGuard()

	latestManifest, err := LoadTaskBoard(snap.TaskPath)
	if err != nil {
		return nil, "", err
	}
	latestLock, err := ReadLock(root)
	if err != nil {
		return nil, "", err
	}
	expected := snap
	if opts.Baseline != nil {
		expected.TaskId = opts.Baseline.TaskID
		expected.Status = opts.Baseline.Status
		expected.Revision = opts.Baseline.Revision
		expected.LockGeneration = opts.Baseline.LockGeneration
		expected.LockOwner = opts.Baseline.LockOwner
		expected.LockSession = opts.Baseline.LockSession
	}
	if latestManifest.TaskId != expected.TaskId || latestManifest.Status != expected.Status || latestManifest.Revision != expected.Revision {
		return nil, "", fmt.Errorf("并发冲突：任务看板在归档验证期间已被其他会话更新，取消本次归档")
	}
	if latestLock == nil || latestLock.Generation != expected.LockGeneration || latestLock.OwnerAgent != expected.LockOwner || latestLock.SessionId != expected.LockSession {
		return nil, "", fmt.Errorf("并发冲突：任务租约锁在归档验证期间已发生变更，取消本次归档")
	}
	if _, err := validateLockAndRole(latestManifest, latestLock, currentAgent, opts.CurrentRole, opts.Force); err != nil {
		return nil, "", err
	}
	if err := snap.recheckReceipt(opts, latestManifest, reportData, outPath); err != nil {
		return nil, "", err
	}
	if !opts.SkipVerify && ComputeWorkspaceDigest(root) != postDigest {
		return nil, "", fmt.Errorf("提交前检测到工作区文件发生变化，终态物证与工作区不一致，已中止提交")
	}

	lockPath := GetLockPath(root)
	cardPath := GetActiveRoleCardPath(root)
	backups, bakErr := captureFileBackups(snap.TaskPath, lockPath, cardPath)
	if bakErr != nil {
		return nil, "", bakErr
	}

	latestManifest.Status = StatusDone
	latestManifest.CurrentAgent = currentAgent
	latestManifest.NextAgent = "none"
	latestManifest.CurrentRole = effectiveRole
	latestManifest.NextRole = "none"

	relReportPath := finalPath
	if rel, err := filepath.Rel(root, finalPath); err == nil && !strings.HasPrefix(rel, "..") {
		relReportPath = filepath.ToSlash(rel)
	}
	latestManifest.ReceiptHTML = relReportPath
	latestManifest.ReceiptDigest = reportData.HTMLDigest
	latestManifest.VerifyMode = verifyMode
	latestManifest.SnapshotDigest = postDigest
	if verifyMode == "reverified" {
		latestManifest.LastVerifiedAt = time.Now().Format("2006-01-02 15:04:05")
	}
	latestManifest.Revision++

	note := strings.TrimSpace(opts.Note)
	if note == "" {
		if verifyMode == "reused" {
			note = "任务已归档，已核验并复用测试角色物证"
		} else if verifyMode == "partial" {
			note = "任务已归档，缺少完整 Git 差异物证"
		} else if opts.SkipVerify {
			note = "任务已归档（注意：本次使用 --skip-verify 跳过验证）"
		} else if !testExecuted {
			note = "任务已归档（仅通过静态合规检查，未执行动态测试）"
		} else {
			note = "任务完成，经全量自检通过并归档"
		}
	}
	if effectiveRole == RoleOps {
		note = fmt.Sprintf("%s [role=ops, snapshot_digest=%s, verify_mode=%s]", note, latestManifest.SnapshotDigest, verifyMode)
	}
	appendHandoverTimeline(latestManifest, currentAgent, "none (DONE)", relReportPath, "🏁 "+note)

	if err := writeActiveRoleCard(root, currentAgent, latestManifest.CurrentRole, latestManifest.TaskId); err != nil {
		return nil, "", wrapRollbackError(err, backups)
	}
	if err := SaveTaskBoard(snap.TaskPath, latestManifest); err != nil {
		return nil, "", wrapRollbackError(fmt.Errorf("保存任务看板失败: %w", err), backups)
	}
	if err := releaseLockLocked(root, currentAgent, opts.Force); err != nil {
		return nil, "", wrapRollbackError(fmt.Errorf("释放任务锁失败，已回滚归档状态: %w", err), backups)
	}
	if renameErr := renameReportFile(pendingPath, finalPath); renameErr != nil {
		return nil, "", wrapRollbackError(fmt.Errorf("发布终态审查物证失败 [%s]: %w", finalPath, renameErr), backups)
	}
	activeReportPath = finalPath

	committed = true
	return latestManifest, finalPath, nil
}

// validateHandoffTarget 校验接棒工具与角色是否匹配任务看板指定目标
func validateHandoffTarget(manifest *TaskManifest, agent, reqRole string) (string, error) {
	if manifest.NextAgent != "" &&
		!strings.EqualFold(manifest.NextAgent, "any") &&
		!strings.EqualFold(manifest.NextAgent, "none") &&
		!strings.EqualFold(manifest.NextAgent, agent) {
		return "", fmt.Errorf("当前任务指定由 [%s] 接棒，拒绝 [%s] 越权接棒 (如需强制接管请使用 agate task claim --force)", manifest.NextAgent, agent)
	}

	normReq := strings.ToLower(strings.TrimSpace(reqRole))
	effectiveRole := normReq
	if manifest.NextRole != "" &&
		!strings.EqualFold(manifest.NextRole, "any") &&
		!strings.EqualFold(manifest.NextRole, "none") {
		if normReq != "" && !strings.EqualFold(manifest.NextRole, normReq) {
			return "", fmt.Errorf("当前任务指定由角色 [%s] 接棒，拒绝角色 [%s] 越权接棒 (如需强制接管请使用 agate task claim --force)", manifest.NextRole, normReq)
		}
		if normReq == "" {
			effectiveRole = strings.ToLower(strings.TrimSpace(manifest.NextRole))
		}
	}
	return effectiveRole, nil
}

// ResumeTask 新 Agent 唤醒接棒
func ResumeTask(rootDir string, agent string) (*ResumeResult, error) {
	return ResumeTaskWithRole(rootDir, agent, "")
}

// ResumeTaskWithRole 新 Agent 按指定或继承角色唤醒接棒（全流程位于统一事务锁内）
func ResumeTaskWithRole(rootDir, agent, role string) (*ResumeResult, error) {
	normRole, err := NormalizeRole(role)
	if err != nil {
		return nil, err
	}
	root := resolveRelayRoot(rootDir)

	agent = strings.TrimSpace(agent)
	if agent == "" {
		agent = strings.TrimSpace(DetectCurrentAgent(root))
	}
	if agent == "" {
		return nil, fmt.Errorf("无法确定任务执行者身份 (agent 为空且未能从当前环境中推断)，拒绝恢复任务")
	}

	releaseGuard, gErr := acquireLockTransitionGuard(root)
	if gErr != nil {
		return nil, gErr
	}
	defer releaseGuard()

	taskPath := filepath.Join(root, "TASK.md")
	if _, err := os.Stat(taskPath); os.IsNotExist(err) {
		return nil, fmt.Errorf("未检测到 TASK.md，项目尚未初始化任务看板")
	}

	manifest, err := LoadTaskBoard(taskPath)
	if err != nil {
		return nil, err
	}
	if err := validateRelayTransition("resume", manifest.Status, false); err != nil {
		return nil, err
	}

	effectiveRole, err := validateHandoffTarget(manifest, agent, normRole)
	if err != nil {
		return nil, err
	}

	var warnings []string
	receiptMissing := false
	snapshotStale := false
	if manifest.ReceiptHTML == "" || manifest.ReceiptHTML == "none" {
		receiptMissing = true
	} else {
		receiptFullPath := filepath.Join(root, filepath.FromSlash(manifest.ReceiptHTML))
		actualDigest, dErr := fileSHA256(receiptFullPath)
		if dErr != nil {
			receiptMissing = true
			warnings = append(warnings, "交接审查物证文件缺失: "+manifest.ReceiptHTML)
		} else if manifest.ReceiptDigest != "" && manifest.ReceiptDigest != actualDigest {
			receiptMissing = true
			warnings = append(warnings, "交接审查物证校验值与看板记录不一致，物证文件可能已被替换")
		}
	}
	if manifest.SnapshotDigest != "" && manifest.SnapshotDigest != "none" {
		if ComputeWorkspaceDigest(root) != manifest.SnapshotDigest {
			snapshotStale = true
			warnings = append(warnings, "工作区代码在交接后已发生变化，历史交接物证已过期，请重新运行 agate verify")
		}
	}
	if (effectiveRole == RoleTest || effectiveRole == RoleOps) && (snapshotStale || receiptMissing) {
		warnings = append(warnings, fmt.Sprintf("[角色复验门禁:%s] 检测到前序交接快照已过期或审查物证缺失，阻塞直接放行，请立即运行 agate verify 完成复验", effectiveRole))
	}

	// 在同一事务锁内直接完成抢锁、看板与角色卡提交（R03: 接棒禁止强抢他人有效未过期租约）
	updatedManifest, lock, cErr := claimTaskLocked(root, agent, effectiveRole, false, StatusInProgress)
	if cErr != nil {
		return nil, cErr
	}

	quartet := ExtractHandoverQuartet(updatedManifest.Body)

	return &ResumeResult{
		Manifest:    updatedManifest,
		Quartet:     quartet,
		ReceiptHTML: updatedManifest.ReceiptHTML,
		Lock:        lock,
		Warnings:    warnings,
	}, nil
}

// GetTaskStatus 获取当前任务看板与锁综合状态
func GetTaskStatus(rootDir string) (*TaskStatusResult, error) {
	root := resolveRelayRoot(rootDir)

	taskPath := filepath.Join(root, "TASK.md")
	manifest, err := LoadTaskBoard(taskPath)
	if err != nil {
		return nil, err
	}

	lock, _ := ReadLock(root)
	quartet := ExtractHandoverQuartet(manifest.Body)

	return &TaskStatusResult{
		Manifest:       manifest,
		Lock:           lock,
		Quartet:        quartet,
		RecentTimeline: ExtractRecentTimeline(manifest.Body, 3),
	}, nil
}

func appendNoteToBody(m *TaskManifest, note string) {
	noteLine := fmt.Sprintf("\n- **最新交接批注 (%s)**: %s", time.Now().Format("15:04:05"), note)
	if strings.Contains(m.Body, "3. **接棒建议与下一步 (Next Action)**:") {
		m.Body = strings.Replace(m.Body, "3. **接棒建议与下一步 (Next Action)**:", "3. **接棒建议与下一步 (Next Action)**:"+noteLine, 1)
	} else if strings.Contains(m.Body, "3. **接棒建议与下一步**:") {
		m.Body = strings.Replace(m.Body, "3. **接棒建议与下一步**:", "3. **接棒建议与下一步**:"+noteLine, 1)
	} else if strings.Contains(m.Body, "接力四要素") {
		m.Body = m.Body + noteLine
	} else {
		m.Body = m.Body + "\n\n## 交接备忘\n" + noteLine
	}
}

func appendHandoverTimeline(m *TaskManifest, fromAgent, toAgent, receiptPath, note string) {
	timeStr := time.Now().Format("2006-01-02 15:04:05")
	if strings.TrimSpace(note) == "" {
		note = "常规交接就绪"
	}
	noteClean := strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "|", `\|`).Replace(strings.TrimSpace(note))
	receiptDisplay := receiptPath
	if receiptPath != "" && receiptPath != "none" {
		receiptDisplay = fmt.Sprintf("[%s](%s)", filepath.Base(receiptPath), receiptPath)
	}

	tableHeader := "\n\n## 📜 跨 Agent 交接流转日志 (Handover Timeline)\n| 交接时间 | 交接者 (From) | 接棒者 (To) | 审查物证凭单 | 核心备忘批注 |\n| :--- | :--- | :--- | :--- | :--- |\n"
	row := fmt.Sprintf("| %s | %s | %s | %s | %s |\n", timeStr, fromAgent, toAgent, receiptDisplay, noteClean)

	if strings.Contains(m.Body, "## 📜 跨 Agent 交接流转日志 (Handover Timeline)") {
		m.Body = strings.TrimRight(m.Body, "\n") + "\n" + row
	} else {
		m.Body = strings.TrimRight(m.Body, "\n") + tableHeader + row
	}
}
