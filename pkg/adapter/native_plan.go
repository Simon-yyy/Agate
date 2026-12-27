package adapter

import (
	"bytes"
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

// NativeHookPlan 描述宿主原生 Hook 的文件落盘计划。
type NativeHookPlan struct {
	Target       agent.Kind
	Path         string
	Content      []byte
	Existing     bool
	Tracked      bool
	Skipped      bool
	Conflict     bool
	Reason       string
	BackupPath   string
	SourceDigest string
	Unchanged    bool
	root         string
	allowTracked bool
	sourceInfo   os.FileInfo
	backupInfo   os.FileInfo
}

// isVerifiedNativeHookHost 判断目标是否已有核对过的原生适配器。
func isVerifiedNativeHookHost(target agent.Kind) bool {
	return agent.SupportsNativeHook(target)
}

type hookInvocation struct {
	Prefix   string
	Diverged bool
	Note     string
}

// resolveHookInvocation 决定 Hook 命令前缀。测试可替换。
var resolveHookInvocation = defaultHookInvocation

func desiredHookEvents(target agent.Kind, prefix string) (relPath string, events map[string]string, topLevelVersion bool, err error) {
	if strings.TrimSpace(prefix) == "" {
		prefix = "agate"
	}
	cmd := func(host, event string) string {
		return prefix + " prompt --hook --host " + host + " --event " + event
	}
	switch target {
	case agent.Cursor:
		return filepath.Join(".cursor", "hooks.json"), map[string]string{
			"beforeSubmitPrompt": cmd("cursor", "beforeSubmitPrompt"),
			"postToolUse":        cmd("cursor", "postToolUse"),
			"afterAgentResponse": cmd("cursor", "afterAgentResponse"),
			"preToolUse":         cmd("cursor", "preToolUse"),
		}, true, nil
	case agent.Antigravity:
		return filepath.Join(".agents", "hooks.json"), map[string]string{
			"PreInvocation":  cmd("antigravity", "PreInvocation"),
			"PostToolUse":    cmd("antigravity", "PostToolUse"),
			"PostInvocation": cmd("antigravity", "PostInvocation"),
			"PreToolUse":     cmd("antigravity", "PreToolUse"),
		}, true, nil
	case agent.Claude:
		return filepath.Join(".claude", "settings.json"), map[string]string{
			"UserPromptSubmit": cmd("claude", "UserPromptSubmit"),
			"PostToolUse":      cmd("claude", "PostToolUse"),
			"Stop":             cmd("claude", "Stop"),
			"PreToolUse":       cmd("claude", "PreToolUse"),
		}, false, nil
	case agent.Codex:
		return filepath.Join(".codex", "hooks.json"), map[string]string{
			"UserPromptSubmit": cmd("codex", "UserPromptSubmit"),
			"PostToolUse":      cmd("codex", "PostToolUse"),
			"Stop":             cmd("codex", "Stop"),
			"PreToolUse":       cmd("codex", "PreToolUse"),
		}, false, nil
	case agent.Windsurf:
		return filepath.Join(".windsurf", "hooks.json"), map[string]string{
			"pre_user_prompt":       cmd("windsurf", "pre_user_prompt"),
			"post_read_code":        cmd("windsurf", "post_read_code"),
			"post_cascade_response": cmd("windsurf", "post_cascade_response"),
			"pre_write_code":        cmd("windsurf", "pre_write_code"),
		}, false, nil
	default:
		return "", nil, false, fmt.Errorf("非受管宿主")
	}
}

func defaultHookInvocation() hookInvocation {
	exe, err := os.Executable()
	if err != nil {
		return hookInvocation{Prefix: "agate"}
	}
	base := strings.ToLower(filepath.Base(exe))
	if base != "agate" && base != "agate.exe" {
		return hookInvocation{Prefix: "agate"}
	}
	found, lookErr := exec.LookPath("agate")
	if lookErr != nil {
		return hookInvocation{
			Prefix:   quoteExecutable(exe),
			Diverged: true,
			Note:     "PATH 上没有 agate，隔离配置使用当前程序的绝对路径",
		}
	}
	same, sameErr := sameExecutable(exe, found)
	if sameErr == nil && same {
		return hookInvocation{Prefix: "agate"}
	}
	return hookInvocation{
		Prefix:   quoteExecutable(exe),
		Diverged: true,
		Note:     "PATH 上的 agate 指向另一份程序，隔离配置使用当前程序的绝对路径",
	}
}

func sameExecutable(left, right string) (bool, error) {
	leftInfo, err := os.Stat(left)
	if err != nil {
		return false, err
	}
	rightInfo, err := os.Stat(right)
	if err != nil {
		return false, err
	}
	return os.SameFile(leftInfo, rightInfo), nil
}

func quoteExecutable(path string) string {
	if strings.ContainsAny(path, " \t\"") {
		return `"` + strings.ReplaceAll(path, `"`, `\"`) + `"`
	}
	return path
}

const agateManagedKey = "agateManaged"

// 命令相同只说明调用了 Agate。所有权还要求显式标记和原始条目未变。
func isAgateInvocation(host agent.Kind, eventName string, entry map[string]any) bool {
	cmd := entryCommand(entry)
	prefix, ok := strings.CutSuffix(cmd, " prompt --hook --host "+string(host)+" --event "+eventName)
	if !ok {
		return false
	}
	prefix = strings.TrimSpace(prefix)
	if len(prefix) >= 2 && prefix[0] == '"' && prefix[len(prefix)-1] == '"' {
		prefix = prefix[1 : len(prefix)-1]
	}
	prefix = strings.ReplaceAll(prefix, "\\", "/")
	if strings.Contains(prefix, "/") {
		if !(strings.HasPrefix(prefix, "/") || (len(prefix) > 2 && prefix[1:3] == ":/")) {
			return false
		}
		prefix = prefix[strings.LastIndexByte(prefix, '/')+1:]
	}
	return strings.EqualFold(prefix, "agate") || strings.EqualFold(prefix, "agate.exe")
}

func isMarkedAgateEntry(host agent.Kind, eventName string, entry map[string]any) bool {
	if entry[agateManagedKey] != true || !isAgateInvocation(host, eventName, entry) {
		return false
	}
	if digest, exists := entry["agateDigest"]; exists {
		return digest == hookEntryDigest(entry)
	}
	// 老版本没有条目摘要，保留扩展过的条目供人工核对。
	for key, value := range entry {
		switch key {
		case "command", agateManagedKey:
		case "failClosed":
			if host != agent.Cursor || eventName != "preToolUse" || value != true {
				return false
			}
		case "type":
			if host != agent.Antigravity || value != "command" {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func hookEntryDigest(entry map[string]any) string {
	copy := cloneEntry(entry)
	delete(copy, "agateDigest")
	data, _ := json.Marshal(copy)
	return hookSourceDigest(data)
}

func entryCommand(entry map[string]any) string {
	cmd, _ := entry["command"].(string)
	return strings.TrimSpace(cmd)
}

func cloneEntry(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func newAgateEntry(host agent.Kind, eventName, command string) map[string]any {
	entry := map[string]any{"command": command, agateManagedKey: true}
	if host == agent.Cursor && eventName == "preToolUse" {
		entry["failClosed"] = true
	}
	if host == agent.Antigravity {
		entry["type"] = "command"
	}
	entry["agateDigest"] = hookEntryDigest(entry)
	return entry
}

func decodeHookConfig(data []byte) (map[string]any, error) {
	if data == nil {
		return map[string]any{}, nil
	}
	var root map[string]any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if !json.Valid(data) || dec.Decode(&root) != nil || root == nil {
		return nil, fmt.Errorf("非法 JSON，原生 Hook 配置必须是单个对象")
	}
	return root, nil
}

// mergeNativeHookConfig 按宿主结构合并已有 JSON：保留用户条目、未知字段、启停属性与顺序。
func mergeNativeHookConfig(host agent.Kind, existing []byte, desiredEvents map[string]string, withVersion bool) ([]byte, error) {
	root, err := decodeHookConfig(existing)
	if err != nil {
		return nil, err
	}
	hooksVal, ok := root["hooks"]
	var hooks map[string]any
	if !ok {
		hooks = map[string]any{}
		root["hooks"] = hooks
	} else {
		hooks, ok = hooksVal.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("hooks 字段类型冲突")
		}
	}

	for eventName, command := range desiredEvents {
		rawList, exists := hooks[eventName]
		var list []any
		if exists {
			arr, ok := rawList.([]any)
			if !ok {
				return nil, fmt.Errorf("事件 %s 的 hooks 列表类型冲突", eventName)
			}
			list = arr
		}

		newList, count, err := rewriteManagedCommands(host, list, eventName, command)
		if err != nil {
			return nil, err
		}
		if count == 0 {
			newList = append(newList, newAgateEntry(host, eventName, command))
		}
		hooks[eventName] = newList
	}

	if withVersion {
		if _, ok := root["version"]; !ok {
			root["version"] = 1
		}
	}

	return json.MarshalIndent(root, "", "  ")
}

const antigravityHookGroup = "agate"

func isAntigravityToolEvent(name string) bool {
	return name == "PreToolUse" || name == "PostToolUse"
}

func mergeAntigravityHookConfig(existing []byte, desiredEvents map[string]string) ([]byte, error) {
	root, err := decodeHookConfig(existing)
	if err != nil {
		return nil, err
	}
	rawGroup, ok := root[antigravityHookGroup]
	var group map[string]any
	if !ok {
		group = map[string]any{}
		root[antigravityHookGroup] = group
	} else {
		group, ok = rawGroup.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("agate 分组类型冲突")
		}
	}
	for eventName, command := range desiredEvents {
		if isAntigravityToolEvent(eventName) {
			if err := mergeAntigravityToolEvent(group, eventName, command); err != nil {
				return nil, err
			}
			continue
		}
		if err := mergeAntigravityDirectEvent(group, eventName, command); err != nil {
			return nil, err
		}
	}
	return json.MarshalIndent(root, "", "  ")
}

func mergeAntigravityDirectEvent(group map[string]any, eventName, command string) error {
	var list []any
	if raw, ok := group[eventName]; ok {
		arr, ok := raw.([]any)
		if !ok {
			return fmt.Errorf("事件 %s 的配置类型冲突", eventName)
		}
		list = arr
	}
	rewritten, count, err := rewriteManagedCommands(agent.Antigravity, list, eventName, command)
	if err != nil {
		return err
	}
	if count == 0 {
		rewritten = append(rewritten, newAgateEntry(agent.Antigravity, eventName, command))
	}
	group[eventName] = rewritten
	return nil
}

func mergeAntigravityToolEvent(group map[string]any, eventName, command string) error {
	var groups []any
	if raw, ok := group[eventName]; ok {
		arr, ok := raw.([]any)
		if !ok {
			return fmt.Errorf("事件 %s 的配置类型冲突", eventName)
		}
		groups = arr
	}
	total := 0
	for i, item := range groups {
		bucket, ok := item.(map[string]any)
		if !ok {
			continue
		}
		hooks, ok := bucket["hooks"].([]any)
		if !ok {
			continue
		}
		rewritten, count, err := rewriteManagedCommands(agent.Antigravity, hooks, eventName, command)
		if err != nil {
			return err
		}
		total += count
		if total > 1 {
			return fmt.Errorf("事件 %s 存在多条归属不明的 Agate Hook 条目", eventName)
		}
		bucket["hooks"] = rewritten
		groups[i] = bucket
	}
	if total == 0 {
		groups = append(groups, map[string]any{
			"matcher": "*",
			"hooks":   []any{newAgateEntry(agent.Antigravity, eventName, command)},
		})
	}
	group[eventName] = groups
	return nil
}

func rewriteManagedCommands(host agent.Kind, list []any, eventName, command string) ([]any, int, error) {
	count := 0
	for i, item := range list {
		entry, ok := item.(map[string]any)
		if !ok || !isAgateInvocation(host, eventName, entry) {
			if entry[agateManagedKey] == true {
				return nil, 0, fmt.Errorf("事件 %s 的受管命令已变化，请先人工核对", eventName)
			}
			continue
		}
		if !isMarkedAgateEntry(host, eventName, entry) {
			return nil, 0, fmt.Errorf("事件 %s 包含未托管或手改的 Agate 调用，拒绝接管或重复安装", eventName)
		}
		count++
		if count > 1 {
			return nil, 0, fmt.Errorf("事件 %s 存在多条 Agate Hook 条目", eventName)
		}
		if entryCommand(entry) != command {
			entry = cloneEntry(entry)
			entry["command"] = command
			entry["agateDigest"] = hookEntryDigest(entry)
			list[i] = entry
		}
	}
	return list, count, nil
}

func rollbackAntigravityHooks(rootObj map[string]any, events map[string]string) (int, error) {
	group, _ := rootObj[antigravityHookGroup].(map[string]any)
	if group == nil {
		return 0, fmt.Errorf("当前文件缺少 agate 分组，拒绝回退")
	}
	removed := 0
	for eventName := range events {
		raw, ok := group[eventName]
		if !ok || raw == nil {
			continue
		}
		if isAntigravityToolEvent(eventName) {
			groups, ok := raw.([]any)
			if !ok {
				return removed, fmt.Errorf("事件 %s 列表类型异常", eventName)
			}
			keptGroups := make([]any, 0, len(groups))
			for _, item := range groups {
				bucket, ok := item.(map[string]any)
				if !ok {
					keptGroups = append(keptGroups, item)
					continue
				}
				hooks, ok := bucket["hooks"].([]any)
				if !ok {
					keptGroups = append(keptGroups, bucket)
					continue
				}
				kept, count := stripMarkedCommands(agent.Antigravity, eventName, hooks)
				removed += count
				if count > 0 && len(kept) == 0 && len(bucket) == 2 && bucket["matcher"] == "*" {
					continue
				}
				bucket["hooks"] = kept
				keptGroups = append(keptGroups, bucket)
			}
			if len(keptGroups) == 0 && len(groups) > 0 {
				delete(group, eventName)
			} else {
				group[eventName] = keptGroups
			}
			continue
		}
		arr, ok := raw.([]any)
		if !ok {
			return removed, fmt.Errorf("事件 %s 列表类型异常", eventName)
		}
		kept, count := stripMarkedCommands(agent.Antigravity, eventName, arr)
		if count == 0 {
			continue
		}
		removed += count
		if len(kept) == 0 {
			delete(group, eventName)
		} else {
			group[eventName] = kept
		}
	}
	return removed, nil
}

func stripMarkedCommands(host agent.Kind, eventName string, list []any) ([]any, int) {
	kept := make([]any, 0, len(list))
	removed := 0
	for _, item := range list {
		entry, ok := item.(map[string]any)
		if ok && isMarkedAgateEntry(host, eventName, entry) {
			removed++
			continue
		}
		kept = append(kept, item)
	}
	return kept, removed
}

// PlanNativeHooks 生成指定宿主的原生 Hook 装配计划。
func PlanNativeHooks(root string, target agent.Kind, rt agent.NativeRuntime, mode agent.NativeMode) (*NativeHookPlan, error) {
	return PlanNativeHooksWithOptions(root, target, rt, mode, false)
}

// PlanNativeHooksWithOptions 支持 Git 跟踪保护开关。
func PlanNativeHooksWithOptions(root string, target agent.Kind, rt agent.NativeRuntime, mode agent.NativeMode, allowTracked bool) (*NativeHookPlan, error) {
	if mode == agent.NativeModeOff {
		return &NativeHookPlan{Target: target, Skipped: true, Reason: "用户显式指定 --native-hooks=off"}, nil
	}

	verified := isVerifiedNativeHookHost(target)
	if !verified {
		reason := fmt.Sprintf("宿主 %s 协议未核对，保持阻塞（不生成可加载 Hook）", target)
		if mode == agent.NativeModeRequire {
			return nil, fmt.Errorf("%s (--native-hooks=require)", reason)
		}
		return &NativeHookPlan{Target: target, Skipped: true, Reason: reason, Conflict: false}, nil
	}

	if mode == agent.NativeModeAuto {
		if rt.Host != "" && rt.Host != target {
			return &NativeHookPlan{
				Target:  target,
				Skipped: true,
				Reason:  fmt.Sprintf("证据不足：检测宿主为 %s，跳过目标 %s", rt.Host, target),
			}, nil
		}
		if !rt.SupportsHook {
			return &NativeHookPlan{Target: target, Skipped: true, Reason: fmt.Sprintf("宿主 %s 尚未开启原生 Hook 自动装配", target)}, nil
		}
	}

	if mode == agent.NativeModeRequire {
		if rt.Host != target {
			return nil, fmt.Errorf("require 模式要求单一目标与检测宿主匹配: 目标=%s 宿主=%s", target, rt.Host)
		}
		if strings.TrimSpace(rt.ClientVer) == "" {
			return nil, fmt.Errorf("require 模式需要已验证的客户端版本，当前宿主 %s 版本未知", target)
		}
		if !rt.SupportsHook {
			return nil, fmt.Errorf("宿主 %s 尚未提供经验证的原生 Hook 适配支持 (--native-hooks=require)", target)
		}
	}

	if mode == agent.NativeModeAuto || mode == agent.NativeModeRequire {
		if !agent.NativeHookVersionAccepted(target, rt.ClientVer) {
			reason := fmt.Sprintf("宿主 %s 的版本 %q 尚未验收", target, strings.TrimSpace(rt.ClientVer))
			if mode == agent.NativeModeRequire {
				return nil, fmt.Errorf("%s (--native-hooks=require)", reason)
			}
			return &NativeHookPlan{Target: target, Skipped: true, Reason: reason}, nil
		}
	}

	inv := resolveHookInvocation()
	_, events, withVersion, err := desiredHookEvents(target, inv.Prefix)
	if err != nil {
		return nil, err
	}
	plan, existingBytes, err := snapshotNativeHook(root, target, allowTracked)
	if err != nil {
		return nil, err
	}
	reject := func(reason string, conflict bool) (*NativeHookPlan, error) {
		if mode == agent.NativeModeRequire {
			return nil, fmt.Errorf("%s (--native-hooks=require)", reason)
		}
		plan.Conflict, plan.Skipped, plan.Reason = conflict, true, reason
		return plan, nil
	}
	if inv.Diverged && plan.Tracked {
		return reject("PATH 上的 agate 与当前程序不是同一文件，拒绝把本机绝对路径写入已跟踪的 Hook 配置", false)
	}
	if target == agent.Antigravity {
		plan.Content, err = mergeAntigravityHookConfig(existingBytes, events)
	} else {
		plan.Content, err = mergeNativeHookConfig(target, existingBytes, events, withVersion)
	}
	if err != nil {
		return reject(err.Error(), true)
	}
	if plan.Existing {
		// 配置语义未变时保留用户的空格、换行和键顺序。
		current, err := decodeHookConfig(existingBytes)
		if err != nil {
			return nil, err
		}
		formatted, err := json.MarshalIndent(current, "", "  ")
		if err != nil {
			return nil, err
		}
		if bytes.Equal(formatted, plan.Content) {
			plan.Unchanged = true
			return plan, nil
		}
	}
	if plan.Tracked && !allowTracked {
		return reject("Hook 配置已被 Git 跟踪，需 --allow-tracked 才可更新受管条目", true)
	}
	if inv.Diverged {
		plan.Reason = inv.Note
	}
	if plan.Existing {
		plan.backupInfo, err = nativeFileInfo(plan.root, plan.BackupPath)
		if err != nil {
			return nil, err
		}
		if plan.backupInfo != nil {
			plan.Reason = strings.TrimSpace(plan.Reason + " 保留已有备份，不覆盖 " + plan.BackupPath)
		} else if tracked, err := CheckPathTracked(plan.root, plan.relativePath()+".agate-backup"); err != nil {
			return nil, err
		} else if tracked {
			return reject("备份位置已被 Git 跟踪，拒绝创建", true)
		}
	}
	return plan, nil
}

// NativeHookPath 返回与规划、回退一致的宿主入口。
func NativeHookPath(root string, host agent.Kind) (string, error) {
	rel, _, _, err := desiredHookEvents(host, "agate")
	if err != nil {
		return "", err
	}
	return filepath.Abs(filepath.Join(root, rel))
}

func nativeFileInfo(root, path string) (os.FileInfo, error) {
	if err := harness.CheckProjectPath(root, path); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("Hook 路径不是普通文件: %s", path)
	}
	return info, nil
}

func snapshotNativeHook(root string, host agent.Kind, allowTracked bool) (*NativeHookPlan, []byte, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, nil, err
	}
	path, err := NativeHookPath(root, host)
	if err != nil {
		return nil, nil, err
	}
	info, err := nativeFileInfo(root, path)
	if err != nil {
		return nil, nil, err
	}
	p := &NativeHookPlan{root: root, Target: host, Path: path, BackupPath: path + ".agate-backup", Existing: info != nil, sourceInfo: info, allowTracked: allowTracked}
	p.Tracked, err = CheckPathTracked(root, p.relativePath())
	if err != nil {
		return nil, nil, err
	}
	var data []byte
	if info != nil {
		data, err = os.ReadFile(path)
		if err != nil {
			return nil, nil, fmt.Errorf("读取当前 Hook 配置失败: %w", err)
		}
	}
	p.SourceDigest = hookSourceDigest(data)
	return p, data, nil
}

func (p *NativeHookPlan) relativePath() string {
	rel, _, _, _ := desiredHookEvents(p.Target, "agate")
	return filepath.ToSlash(rel)
}

func (p *NativeHookPlan) recheck() ([]byte, error) {
	latest, data, err := snapshotNativeHook(p.root, p.Target, p.allowTracked)
	if err != nil {
		return nil, err
	}
	if latest.Path != p.Path || latest.BackupPath != p.BackupPath || p.Existing != latest.Existing || latest.SourceDigest != p.SourceDigest ||
		(p.Existing && (!os.SameFile(p.sourceInfo, latest.sourceInfo) || p.sourceInfo.Mode() != latest.sourceInfo.Mode())) {
		return nil, fmt.Errorf("Hook 配置在计划生成后已变化，拒绝写入")
	}
	if p.Tracked != latest.Tracked || (latest.Tracked && !p.allowTracked && !p.Unchanged) {
		return nil, fmt.Errorf("Hook 配置的 Git 跟踪状态已变化或未获授权，拒绝写入")
	}
	return data, nil
}

func hookSourceDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// CreatesBackup 仅代表该计划将新建备份，不把用户已有同名文件纳入隔离清单。
func (p *NativeHookPlan) CreatesBackup() bool {
	return p.Existing && !p.Skipped && !p.Conflict && !p.Unchanged && p.backupInfo == nil
}

// ExecuteNativeHookPlan 创建首份备份前和替换配置前独立复核，回退也使用相同的写保护。
func ExecuteNativeHookPlan(plan *NativeHookPlan) error {
	if plan == nil || plan.Skipped || plan.Conflict {
		return nil
	}
	current, err := plan.recheck()
	if err != nil || plan.Unchanged {
		return err
	}
	if plan.Existing {
		if err := plan.backup(current); err != nil {
			return err
		}
		if _, err := plan.recheck(); err != nil {
			return err
		}
	}
	perm := os.FileMode(0600)
	if plan.sourceInfo != nil {
		perm = plan.sourceInfo.Mode().Perm()
	}
	return harness.WriteFileAtomic(plan.Path, plan.Content, perm)
}

func (p *NativeHookPlan) backup(current []byte) error {
	info, err := nativeFileInfo(p.root, p.BackupPath)
	if err != nil {
		return err
	}
	if info != nil && p.backupInfo != nil && os.SameFile(info, p.backupInfo) {
		return nil
	}
	if info != nil || p.backupInfo != nil {
		return fmt.Errorf("Hook 备份位置已变化，请重新预览")
	}
	if tracked, err := CheckPathTracked(p.root, p.relativePath()+".agate-backup"); err != nil {
		return err
	} else if tracked {
		return fmt.Errorf("Hook 备份路径已被 Git 跟踪，拒绝写入")
	}
	if err := harness.CheckProjectPath(p.root, p.BackupPath); err != nil {
		return err
	}
	f, err := os.OpenFile(p.BackupPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("独占创建 Hook 备份失败: %w", err)
	}
	_, err = f.Write(current)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("写入 Hook 备份失败，请人工核对 %s: %w", p.BackupPath, err)
	}
	return nil
}

// NativeHookStatus 描述单个宿主 Hook 的当前状态。
type NativeHookStatus struct {
	Host            agent.Kind `json:"host"`
	Path            string     `json:"path"`
	Exists          bool       `json:"exists"`
	Tracked         bool       `json:"tracked"`
	HasAgate        bool       `json:"has_agate"`
	ExpectedEvents  int        `json:"expected_events"`
	ManagedEvents   []string   `json:"managed_events,omitempty"`
	UnmanagedEvents []string   `json:"unmanaged_events,omitempty"`
	MissingEvents   []string   `json:"missing_managed_events,omitempty"`
	BackupPath      string     `json:"backup_path,omitempty"`
	Blocked         bool       `json:"blocked"`
	Reason          string     `json:"reason,omitempty"`
}

// inspectHookEvents 按不同的事件计数，区分可管理命令和仅能观察到的调用。
func (st *NativeHookStatus) inspectHookEvents(data []byte, events map[string]string) error {
	root, err := decodeHookConfig(data)
	if err != nil {
		return err
	}
	key := "hooks"
	if st.Host == agent.Antigravity {
		key = antigravityHookGroup
	}
	group, ok := root[key].(map[string]any)
	if !ok && root[key] != nil {
		return fmt.Errorf("Hook 分组 %s 类型异常", key)
	}
	for event := range events {
		list, ok := group[event].([]any)
		if !ok && group[event] != nil {
			return fmt.Errorf("事件 %s 列表类型异常", event)
		}
		if st.Host == agent.Antigravity && isAntigravityToolEvent(event) {
			var commands []any
			for _, item := range list {
				bucket, _ := item.(map[string]any)
				hooks, _ := bucket["hooks"].([]any)
				commands = append(commands, hooks...)
			}
			list = commands
		}
		managed, external := 0, false
		for _, item := range list {
			entry, _ := item.(map[string]any)
			if isMarkedAgateEntry(st.Host, event, entry) {
				managed++
			} else if isAgateInvocation(st.Host, event, entry) {
				external = true
			}
		}
		if managed > 1 {
			return fmt.Errorf("事件 %s 存在多条 Agate Hook 条目", event)
		}
		if managed > 0 {
			st.ManagedEvents = append(st.ManagedEvents, event)
		} else {
			st.MissingEvents = append(st.MissingEvents, event)
		}
		if external {
			st.UnmanagedEvents = append(st.UnmanagedEvents, event)
		}
	}
	sort.Strings(st.ManagedEvents)
	sort.Strings(st.UnmanagedEvents)
	sort.Strings(st.MissingEvents)
	st.HasAgate = len(st.ManagedEvents) > 0
	return nil
}

// ListNativeHookStatus 汇总已核对与阻塞宿主的 Hook 状态。
func ListNativeHookStatus(root string) ([]NativeHookStatus, error) {
	var out []NativeHookStatus
	for _, kind := range agent.All() {
		st := NativeHookStatus{Host: kind}
		if !isVerifiedNativeHookHost(kind) {
			st.Blocked = true
			st.Reason = "协议未核对"
			out = append(out, st)
			continue
		}
		_, events, _, err := desiredHookEvents(kind, "agate")
		if err != nil {
			return nil, err
		}
		st.Path, err = NativeHookPath(root, kind)
		if err != nil {
			return nil, err
		}
		st.BackupPath = st.Path + ".agate-backup"
		st.ExpectedEvents = len(events)
		p, data, err := snapshotNativeHook(root, kind, false)
		if err == nil {
			st.Exists, st.Tracked = p.Existing, p.Tracked
			if p.Existing {
				err = st.inspectHookEvents(data, events)
			}
		}
		if err != nil {
			st.Blocked = true
			st.Reason = err.Error()
		}
		out = append(out, st)
	}
	return out, nil
}

// RollbackNativeHooks 回退指定宿主的 Agate Hook 条目，保留用户后来添加的条目。
func RollbackNativeHooks(root string, host agent.Kind) error {
	_, err := RollbackNativeHooksCount(root, host)
	return err
}

// RollbackNativeHooksCount 回退指定宿主的 Agate Hook 条目并返回实际移除条目数量。
func RollbackNativeHooksCount(root string, host agent.Kind) (int, error) {
	return RollbackNativeHooksWithOptions(root, host, false)
}

// RollbackNativeHooksWithOptions 仅在明确允许时更新已跟踪文件，回退前再次检查快照。
func RollbackNativeHooksWithOptions(root string, host agent.Kind, allowTracked bool) (int, error) {
	if !isVerifiedNativeHookHost(host) {
		return 0, fmt.Errorf("宿主 %s 协议未核对，无法回退", host)
	}
	p, data, err := snapshotNativeHook(root, host, allowTracked)
	if err != nil {
		return 0, err
	}
	if !p.Existing {
		return 0, fmt.Errorf("当前 Hook 配置不存在: %s", p.Path)
	}
	if p.Tracked && !allowTracked {
		return 0, fmt.Errorf("Hook 配置已被 Git 跟踪，请审阅后显式指定 --allow-tracked")
	}
	rootObj, err := decodeHookConfig(data)
	if err != nil {
		return 0, err
	}
	_, events, _, err := desiredHookEvents(host, "agate")
	if err != nil {
		return 0, err
	}
	status := NativeHookStatus{Host: host}
	if err := status.inspectHookEvents(data, events); err != nil {
		return 0, err
	}
	if !status.HasAgate {
		return 0, nil
	}
	removed := 0
	if host == agent.Antigravity {
		removed, err = rollbackAntigravityHooks(rootObj, events)
		if err != nil {
			return 0, err
		}
	} else {
		hooks, _ := rootObj["hooks"].(map[string]any)
		for event := range events {
			list, _ := hooks[event].([]any)
			kept, count := stripMarkedCommands(host, event, list)
			if count == 0 {
				continue
			}
			removed += count
			if len(kept) == 0 {
				delete(hooks, event)
			} else {
				hooks[event] = kept
			}
		}
	}
	if removed == 0 {
		return 0, nil
	}
	out, err := json.MarshalIndent(rootObj, "", "  ")
	if err != nil {
		return 0, err
	}
	if _, err := p.recheck(); err != nil {
		return 0, err
	}
	if err := harness.WriteFileAtomic(p.Path, out, p.sourceInfo.Mode().Perm()); err != nil {
		return 0, err
	}
	return removed, nil
}
