package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"agate/pkg/agent"
	"agate/pkg/harness"
)

// WorkspaceFolder VSCode .code-workspace 目录项
type WorkspaceFolder struct {
	Path string `json:"path"`
}

// WorkspaceSettings VSCode .code-workspace 配置项
type WorkspaceSettings struct {
	FilesExclude map[string]bool `json:"files.exclude"`
}

// WorkspaceConfig VSCode .code-workspace 顶层结构
type WorkspaceConfig struct {
	Folders      []WorkspaceFolder `json:"folders"`
	Settings     WorkspaceSettings `json:"settings"`
	AgateManaged bool              `json:"agateManaged,omitempty"`
	AgateTarget  string            `json:"agateTarget,omitempty"`
	AgateDigest  string            `json:"agateDigest,omitempty"`
}

// TargetView 单个工具的独立视图计划
type TargetView struct {
	Target        string          `json:"target"`
	Supported     bool            `json:"supported"`
	SelfRulePath  string          `json:"self_rule_path"`
	WorkspacePath string          `json:"workspace_path"`
	HiddenPaths   []string        `json:"hidden_paths"`
	VisiblePaths  []string        `json:"visible_paths"`
	Reason        string          `json:"reason,omitempty"`
	Config        WorkspaceConfig `json:"config"`
}

// ViewPlan 独立视图工作区总体计划
type ViewPlan struct {
	RootDir string       `json:"root_dir"`
	Views   []TargetView `json:"views"`
}

var protectedPaths = map[string]bool{
	"MAP.md":              true,
	"contexts/context.md": true,
	"TASK.md":             true,
	"MEMORY.md":           true,
}

// NormalizeTarget 归一化工具名称
func NormalizeTarget(target string) string {
	t := strings.ToLower(strings.TrimSpace(target))
	switch t {
	case "gemini":
		return "antigravity"
	case "claude-code":
		return "claude"
	default:
		return t
	}
}

func isSafeTargetName(target string) bool {
	if target == "" || target == "." || target == ".." {
		return false
	}
	if strings.ContainsAny(target, `/\:*?"<>|`) || strings.Contains(target, "..") {
		return false
	}
	return true
}

// SupportsWorkspaceView 判定目标工具是否支持生成 GUI .code-workspace 独立视图
// 纯 CLI / 非 VSCode 工作区工具标记为不支持，GUI 工具与自定义档案支持。
func SupportsWorkspaceView(target string) bool {
	t := NormalizeTarget(target)
	if !isSafeTargetName(t) || t == "all" {
		return false
	}
	switch t {
	case "codex", "claude", "opencode", "qwen-code", "antigravity-cli", "gemini-cli":
		return false
	default:
		return true
	}
}

func cleanRulePath(p string) string {
	s := filepath.ToSlash(strings.TrimSpace(p))
	s = strings.TrimPrefix(s, "./")
	s = strings.TrimPrefix(s, "/")
	return s
}

func isProtectedOrDirectoryPath(p string) bool {
	if p == "" {
		return true
	}
	if protectedPaths[p] {
		return true
	}
	// 严禁隐藏整个工具目录或核心目录
	switch strings.TrimSuffix(p, "/") {
	case ".", ".gemini", ".cursor", ".vscode", ".agate", ".ai-memory", "contexts":
		return true
	}
	return false
}

// mergeRulePaths 从统一工具注册表（全部内置+扩展档案）及自定义档案提取有效规则路径。
func mergeRulePaths(profiles map[agent.Kind]agent.Profile) map[string]string {
	merged := make(map[string]string)
	for k, prof := range agent.BuiltinProfiles() {
		name := NormalizeTarget(string(k))
		if !isSafeTargetName(name) {
			continue
		}
		if cleaned := cleanRulePath(prof.Path); cleaned != "" {
			merged[name] = cleaned
		}
	}
	for k, prof := range profiles {
		name := NormalizeTarget(string(k))
		if !isSafeTargetName(name) {
			continue
		}
		if cleaned := cleanRulePath(prof.Path); cleaned != "" {
			merged[name] = cleaned
		}
	}
	return merged
}

func computeWorkspaceConfigDigest(cfg WorkspaceConfig) string {
	canonical := struct {
		Folders  []WorkspaceFolder `json:"folders"`
		Settings WorkspaceSettings `json:"settings"`
	}{
		Folders:  cfg.Folders,
		Settings: cfg.Settings,
	}
	raw, _ := json.Marshal(canonical)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func verifyManagedWorkspaceFile(fullPath string, expectedTarget string) (managed bool, conflictReason string) {
	data, err := os.ReadFile(fullPath)
	if err != nil {
		return false, fmt.Sprintf("读取工作区文件失败: %v", err)
	}
	var cfg WorkspaceConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return false, "非有效 JSON 或用户自建工作区文件"
	}
	if !cfg.AgateManaged || strings.TrimSpace(cfg.AgateDigest) == "" {
		return false, "缺少 Agate 托管归属标识（用户自建或旧版文件）"
	}
	if cfg.AgateTarget == "" || NormalizeTarget(cfg.AgateTarget) != NormalizeTarget(expectedTarget) {
		return false, fmt.Sprintf("文件托管目标 %q 与操作目标 %q 不一致", cfg.AgateTarget, expectedTarget)
	}
	if computeWorkspaceConfigDigest(cfg) != cfg.AgateDigest {
		return false, "文件已被用户手动编辑（内容校验值不匹配）"
	}
	var rawObj map[string]any
	if err := json.Unmarshal(data, &rawObj); err != nil {
		return false, "非有效 JSON 工作区文件"
	}
	for key := range rawObj {
		switch key {
		case "folders", "settings", "agateManaged", "agateTarget", "agateDigest":
		default:
			return false, fmt.Sprintf("文件已被用户手动扩展配置（包含额外顶层字段 %q）", key)
		}
	}
	if settingsObj, ok := rawObj["settings"].(map[string]any); ok {
		for key := range settingsObj {
			if key != "files.exclude" {
				return false, fmt.Sprintf("文件已被用户手动扩展配置（包含额外设置项 %q）", key)
			}
		}
	}
	if foldersArr, ok := rawObj["folders"].([]any); ok {
		for _, item := range foldersArr {
			folderMap, ok := item.(map[string]any)
			if !ok {
				return false, "文件已被用户手动修改 folders 结构"
			}
			for key := range folderMap {
				if key != "path" {
					return false, fmt.Sprintf("文件已被用户手动扩展 folders 配置（包含额外字段 %q）", key)
				}
			}
		}
	}
	return true, ""
}

func resolveRequestedTargets(targets []string, known map[string]string) ([]string, error) {
	var rawList []string
	for _, item := range targets {
		for _, part := range strings.Split(item, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed != "" {
				rawList = append(rawList, trimmed)
			}
		}
	}

	if len(rawList) == 0 {
		rawList = []string{"cursor", "antigravity", "windsurf"}
	}

	seen := make(map[string]bool)
	var resolved []string
	for _, raw := range rawList {
		t := NormalizeTarget(raw)
		if t == "all" {
			var allKeys []string
			for k := range known {
				allKeys = append(allKeys, k)
			}
			sort.Strings(allKeys)
			for _, k := range allKeys {
				if !seen[k] {
					seen[k] = true
					resolved = append(resolved, k)
				}
			}
			continue
		}
		if !isSafeTargetName(t) {
			return nil, fmt.Errorf("非法的目标工具名称 %q", raw)
		}
		if _, ok := known[t]; !ok {
			return nil, fmt.Errorf("未知的目标工具 %q (未在内建档案或自定义 profiles 中定义)", raw)
		}
		if !seen[t] {
			seen[t] = true
			resolved = append(resolved, t)
		}
	}
	return resolved, nil
}

// BuildViewPlan 计算各目标工具的私有 .code-workspace 视图过滤计划
func BuildViewPlan(root string, targets []string, profiles map[agent.Kind]agent.Profile) (*ViewPlan, error) {
	if strings.TrimSpace(root) == "" {
		root = "."
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	knownRules := mergeRulePaths(profiles)
	resolvedTargets, err := resolveRequestedTargets(targets, knownRules)
	if err != nil {
		return nil, err
	}

	plan := &ViewPlan{
		RootDir: root,
		Views:   make([]TargetView, 0, len(resolvedTargets)),
	}

	for _, target := range resolvedTargets {
		selfPath := knownRules[target]
		if !SupportsWorkspaceView(target) {
			plan.Views = append(plan.Views, TargetView{
				Target:       target,
				Supported:    false,
				SelfRulePath: selfPath,
				VisiblePaths: []string{selfPath, "MAP.md", "contexts/context.md", "TASK.md", "MEMORY.md"},
				Reason:       fmt.Sprintf("[%s] 为纯 CLI / 非 VSCode 工作区工具，不支持 GUI .code-workspace 视图过滤，已安全降级跳过", target),
			})
			continue
		}

		hiddenSet := make(map[string]bool)
		for otherTarget, otherPath := range knownRules {
			if otherTarget == target {
				continue
			}
			if otherPath == "" || otherPath == selfPath {
				continue
			}
			if isProtectedOrDirectoryPath(otherPath) {
				continue
			}
			hiddenSet[otherPath] = true
		}

		hiddenPaths := make([]string, 0, len(hiddenSet))
		excludeMap := make(map[string]bool, len(hiddenSet))
		for p := range hiddenSet {
			hiddenPaths = append(hiddenPaths, p)
			excludeMap[p] = true
		}
		sort.Strings(hiddenPaths)

		wsFile := filepath.Join(root, ".ai-memory", "workspaces", target+".code-workspace")
		if err := harness.CheckProjectPath(root, wsFile); err != nil {
			return nil, err
		}
		cfg := WorkspaceConfig{
			Folders: []WorkspaceFolder{
				{Path: "../.."},
			},
			Settings: WorkspaceSettings{
				FilesExclude: excludeMap,
			},
			AgateManaged: true,
			AgateTarget:  target,
		}
		cfg.AgateDigest = computeWorkspaceConfigDigest(cfg)

		plan.Views = append(plan.Views, TargetView{
			Target:        target,
			Supported:     true,
			SelfRulePath:  selfPath,
			WorkspacePath: wsFile,
			HiddenPaths:   hiddenPaths,
			VisiblePaths:  []string{selfPath, "MAP.md", "contexts/context.md", "TASK.md", "MEMORY.md"},
			Config:        cfg,
		})
	}

	return plan, nil
}

// ApplyViewPlan 原子写入生成各工具独立的 .code-workspace 文件（遇用户自建或手动修改过的同名文件时保留并拒绝覆盖）
func ApplyViewPlan(plan *ViewPlan) ([]string, error) {
	if plan == nil {
		return nil, fmt.Errorf("视图计划不能为空")
	}

	var conflicts []string
	for _, view := range plan.Views {
		if !view.Supported || strings.TrimSpace(view.WorkspacePath) == "" {
			continue
		}
		if err := harness.CheckProjectPath(plan.RootDir, view.WorkspacePath); err != nil {
			return nil, err
		}
		if info, statErr := os.Lstat(view.WorkspacePath); statErr == nil {
			if !info.Mode().IsRegular() {
				return nil, fmt.Errorf("工作区视图不是普通文件: %s", view.WorkspacePath)
			}
			if managed, reason := verifyManagedWorkspaceFile(view.WorkspacePath, view.Target); !managed {
				conflicts = append(conflicts, fmt.Sprintf("%s (%s)", filepath.Base(view.WorkspacePath), reason))
			}
		} else if !os.IsNotExist(statErr) {
			return nil, statErr
		}
	}
	if len(conflicts) > 0 {
		return nil, fmt.Errorf("检测到非 Agate 托管或已被手动修改的工作区视图文件，已保留原文件拒绝覆盖: %s", strings.Join(conflicts, "; "))
	}

	var written []string
	for _, view := range plan.Views {
		if !view.Supported || strings.TrimSpace(view.WorkspacePath) == "" {
			continue
		}
		data, err := json.MarshalIndent(view.Config, "", "  ")
		if err != nil {
			return nil, fmt.Errorf("序列化工作区视图配置失败 [%s]: %w", view.Target, err)
		}
		data = append(data, '\n')
		if err := harness.CheckProjectPath(plan.RootDir, view.WorkspacePath); err != nil {
			return written, err
		}
		if _, err := os.Lstat(view.WorkspacePath); err == nil {
			if managed, reason := verifyManagedWorkspaceFile(view.WorkspacePath, view.Target); !managed {
				return written, fmt.Errorf("工作区视图写入前复核失败: %s", reason)
			}
		} else if !os.IsNotExist(err) {
			return written, err
		}
		if err := harness.WriteFileAtomic(view.WorkspacePath, data, 0644); err != nil {
			return nil, fmt.Errorf("写入工作区视图文件失败 [%s]: %w", view.WorkspacePath, err)
		}
		written = append(written, view.WorkspacePath)
	}
	return written, nil
}

// RestoreViews 只清理确认由 Agate 托管且未被手动编辑的 .code-workspace 文件，保留用户文件或已编辑文件并提示冲突
func RestoreViews(root string, targets []string) ([]string, error) {
	if strings.TrimSpace(root) == "" {
		root = "."
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	wsDir := filepath.Join(root, ".ai-memory", "workspaces")
	if err := harness.CheckProjectPath(root, wsDir); err != nil {
		return nil, err
	}

	restoreAll := len(targets) == 0
	var normalized []string
	for _, item := range targets {
		for _, part := range strings.Split(item, ",") {
			t := NormalizeTarget(part)
			if t == "" {
				continue
			}
			if t == "all" {
				restoreAll = true
				break
			}
			if !isSafeTargetName(t) {
				return nil, fmt.Errorf("非法的目标工具名称 %q", part)
			}
			normalized = append(normalized, t)
		}
	}

	if restoreAll {
		entries, err := os.ReadDir(wsDir)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, nil
			}
			return nil, fmt.Errorf("读取工作区视图目录失败 [%s]: %w", wsDir, err)
		}
		normalized = nil
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".code-workspace") {
				continue
			}
			normalized = append(normalized, strings.TrimSuffix(entry.Name(), ".code-workspace"))
		}
	}

	var removed []string
	var conflicts []string
	seen := make(map[string]bool)
	for _, t := range normalized {
		if seen[t] {
			continue
		}
		seen[t] = true
		fullPath := filepath.Join(wsDir, t+".code-workspace")
		if err := harness.CheckProjectPath(root, fullPath); err != nil {
			return removed, err
		}
		info, err := os.Lstat(fullPath)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return removed, fmt.Errorf("检查工作区视图文件失败 [%s]: %w", fullPath, err)
		}
		if !info.Mode().IsRegular() {
			return removed, fmt.Errorf("工作区视图不是普通文件: %s", fullPath)
		}
		if managed, reason := verifyManagedWorkspaceFile(fullPath, t); !managed {
			conflicts = append(conflicts, fmt.Sprintf("%s (%s)", filepath.Base(fullPath), reason))
			continue
		}
		if err := harness.CheckProjectPath(root, fullPath); err != nil {
			return removed, err
		}
		if now, err := os.Lstat(fullPath); err != nil || !os.SameFile(info, now) || now.Size() != info.Size() || !now.ModTime().Equal(info.ModTime()) {
			return removed, fmt.Errorf("视图校验后发生变化，拒绝删除: %s", fullPath)
		}
		if err := os.Remove(fullPath); err != nil && !os.IsNotExist(err) {
			return removed, fmt.Errorf("删除工作区视图文件失败 [%s]: %w", fullPath, err)
		}
		removed = append(removed, fullPath)
	}
	sort.Strings(removed)
	if len(conflicts) > 0 {
		return removed, fmt.Errorf("已清理 %d 个托管视图，同时保留了用户自建或已手动编辑的文件: %s", len(removed), strings.Join(conflicts, "; "))
	}
	return removed, nil
}

// OpenTarget 在展开批量目标之前校验唯一的 GUI 启动器。
func OpenTarget(target string) (string, error) {
	t := NormalizeTarget(target)
	switch t {
	case "cursor", "windsurf", "antigravity":
		return t, nil
	default:
		return "", fmt.Errorf("无法打开目标 %q，请指定单个 GUI 启动器 cursor、windsurf 或 antigravity", target)
	}
}

// BuildOpenCommand 为支持 GUI 的工具构造直接打开 workspaceFile 的命令。
func BuildOpenCommand(goos string, target string, workspaceFile string) (*exec.Cmd, error) {
	bin, err := OpenTarget(target)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(workspaceFile) == "" {
		return nil, fmt.Errorf("工作区视图文件路径不能为空")
	}
	return exec.Command(bin, workspaceFile), nil
}
