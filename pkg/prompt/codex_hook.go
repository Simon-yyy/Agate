package prompt

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
)

// CodexAdapter 实现 NativeAdapter 接口，处理 Codex 专有协议。
type CodexAdapter struct{}

func init() {
	RegisterNativeAdapter("codex", &CodexAdapter{})
}

type codexEventBody struct {
	SessionID string
	TurnID    string
	Prompt    string
	Response  string
	ToolName  string
	ToolInput map[string]any
	Success   *bool
}

func decodeCodexBody(payload []byte) (codexEventBody, error) {
	var raw map[string]any
	if len(bytes.TrimSpace(payload)) == 0 {
		return codexEventBody{}, nil
	}
	if err := json.Unmarshal(bytes.TrimSpace(payload), &raw); err != nil {
		return codexEventBody{}, fmt.Errorf("无效载荷: %w", err)
	}
	body := codexEventBody{
		SessionID: firstMapString(raw, "session_id", "sessionId"),
		TurnID:    firstMapString(raw, "turn_id", "turnId"),
		Prompt:    firstMapString(raw, "prompt", "user_prompt"),
		Response:  firstMapString(raw, "last_assistant_message", "response"),
		ToolName:  firstMapString(raw, "tool_name", "toolName"),
		Success:   mapBoolPtr(raw, "success"),
	}
	if input := firstMapObject(raw, "tool_input", "toolInput"); input != nil {
		body.ToolInput = input
	}
	return body, nil
}

func (a *CodexAdapter) Decode(eventName string, payload []byte) (NativeEvent, error) {
	body, err := decodeCodexBody(payload)
	if err != nil {
		return NativeEvent{}, err
	}

	event := NativeEvent{
		SessionID: body.SessionID,
		TurnID:    body.TurnID,
	}

	switch eventName {
	case "UserPromptSubmit":
		event.Kind = NativeEventSubmit
		event.Text = body.Prompt
		event.TrustedUser = strings.TrimSpace(body.Prompt) != ""
		if strings.TrimSpace(event.Text) == "" {
			return event, fmt.Errorf("缺少自然语言指令")
		}

	case "PreToolUse":
		event.Kind = NativeEventBeforeTool
		toolName := strings.ToLower(strings.TrimSpace(body.ToolName))
		if toolName == "apply_patch" {
			event.Action = NativeActionEdit
			targets, parseErr := extractTargetsFromApplyPatchStrict(body.ToolInput)
			if parseErr != nil {
				event.ParseError = parseErr.Error()
			} else {
				event.Targets = targets
			}
		} else {
			action, targets, command := classifyToolAction(body.ToolName, body.ToolInput)
			event.Action = action
			event.Command = command
			event.Targets = targets
		}

	case "PostToolUse":
		if isKnownReadToolName(body.ToolName) || isReadToolName(body.ToolName) {
			event.Kind = NativeEventReadCompleted
			event.Action = NativeActionRead
			if target := extractTargetFromMap(body.ToolInput); target != "" {
				event.Targets = []string{target}
			}
			event.Success = body.Success == nil || *body.Success
		} else {
			event.Kind = NativeEventObserve
			event.Action = NativeActionOther
		}

	case "Stop":
		event.Kind = NativeEventResponseCompleted
		event.Text = body.Response

	default:
		return NativeEvent{}, fmt.Errorf("%w: 宿主 codex 不支持事件 %q", ErrUnsupportedHookTarget, eventName)
	}

	return event, nil
}

func (a *CodexAdapter) Encode(eventName string, decision NativeDecision) (stdout []byte, stderr string, exitCode int, err error) {
	switch eventName {
	case "PreToolUse":
		if decision.Block {
			resp := map[string]any{
				"hookSpecificOutput": map[string]any{
					"hookEventName":            "PreToolUse",
					"permissionDecision":       "deny",
					"permissionDecisionReason": decision.Reason,
				},
			}
			stdout, _ = json.Marshal(resp)
			stderr = decision.Reason
		} else {
			stdout = []byte("{}")
		}

	case "UserPromptSubmit":
		resp := map[string]any{}
		if decision.AdditionalContext != "" {
			resp["hookSpecificOutput"] = map[string]any{
				"hookEventName":     "UserPromptSubmit",
				"additionalContext": decision.AdditionalContext,
			}
			stderr = fmt.Sprintf("已为本次提交生成上下文信封: %s", filepath.Base(decision.AdditionalContext))
		}
		if decision.Block {
			stderr = decision.Reason
		}
		stdout, _ = json.Marshal(resp)

	case "PostToolUse":
		resp := map[string]any{}
		if decision.AdditionalContext != "" {
			resp["hookSpecificOutput"] = map[string]any{
				"hookEventName":     "PostToolUse",
				"additionalContext": fmt.Sprintf("Agate 已为本次请求生成上下文。请先读取：%s", decision.AdditionalContext),
			}
		}
		stdout, _ = json.Marshal(resp)

	case "Stop":
		stdout = []byte("{}")

	default:
		stdout = []byte("{}")
	}

	return stdout, stderr, 0, nil
}

const maxPatchScanTokenSize = 10 * 1024 * 1024

func newPatchScanner(text string) *bufio.Scanner {
	scanner := bufio.NewScanner(strings.NewReader(text))
	scanner.Buffer(make([]byte, 64*1024), maxPatchScanTokenSize)
	return scanner
}

func normalizePatchPath(p string) string {
	cleaned := strings.TrimSpace(p)
	if cleaned == "" {
		return ""
	}
	return filepath.ToSlash(filepath.Clean(cleaned))
}

// extractTargetsFromApplyPatch 兼容提取 apply_patch 涉及的所有目标文件路径。
func extractTargetsFromApplyPatch(input map[string]any) []string {
	targets, err := extractTargetsFromApplyPatchStrict(input)
	if err != nil {
		return nil
	}
	return targets
}

// extractTargetsFromApplyPatchStrict 按 Codex 上游 apply_patch 语法与 unified diff 严格解析全部源与目标路径。
// 遇到 *** Move to: 重命名目标、未知指令、不完整补丁、扫描错误或无法提取目标时返回错误，拒绝整次编辑。
func extractTargetsFromApplyPatchStrict(input map[string]any) ([]string, error) {
	if input == nil {
		return nil, fmt.Errorf("apply_patch 缺少 tool_input 参数，拒绝结构化编辑")
	}
	var chunks []string
	for _, k := range []string{"command", "patch", "diff", "content", "input"} {
		if v, ok := input[k]; ok {
			s := strings.TrimSpace(fmt.Sprint(v))
			if s != "" && s != "<nil>" {
				chunks = append(chunks, fmt.Sprint(v))
			}
		}
	}
	if len(chunks) == 0 {
		return nil, fmt.Errorf("apply_patch 缺少补丁内容，拒绝结构化编辑")
	}

	seen := make(map[string]bool)
	var targets []string
	addTarget := func(raw string) {
		norm := normalizePatchPath(raw)
		if norm == "" || norm == "." || norm == "/dev/null" {
			return
		}
		if !seen[norm] {
			seen[norm] = true
			targets = append(targets, norm)
		}
	}

	for _, chunk := range chunks {
		// 仅在非 apply_patch 协议块上运行 unified diff 头配对检查，避免误将补丁正文中的 `---`/`+++` 行当作头信息
		hasApplyHeader := strings.Contains(chunk, "*** Begin Patch") ||
			strings.Contains(chunk, "*** Add File:") ||
			strings.Contains(chunk, "*** Update File:") ||
			strings.Contains(chunk, "*** Delete File:") ||
			strings.Contains(chunk, "*** Move File:") ||
			strings.Contains(chunk, "*** End Patch")
		if !hasApplyHeader {
			patchTargets, patchErr := extractTargetsFromPatchStrict(chunk)
			if patchErr != nil {
				return nil, patchErr
			}
			for _, t := range patchTargets {
				addTarget(t)
			}
			continue
		}

		// Codex 上游 apply_patch 语法严格状态机解析
		scanner := newPatchScanner(chunk)
		openPatchBlocks := 0
		sawBeginPatch := false
		sawEndPatch := false
		currentSection := "" // "", "add", "update", "delete", "move"
		sawMoveToInSection := false
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if !strings.HasPrefix(line, "***") {
				continue
			}
			switch {
			case line == "*** Begin Patch":
				if openPatchBlocks > 0 {
					return nil, fmt.Errorf("apply_patch 出现嵌套或未闭合的 *** Begin Patch，拒绝结构化编辑")
				}
				openPatchBlocks++
				sawBeginPatch = true
				currentSection = ""
				sawMoveToInSection = false
			case line == "*** End Patch":
				if openPatchBlocks == 0 {
					return nil, fmt.Errorf("apply_patch 出现孤立的 *** End Patch（缺少 *** Begin Patch）")
				}
				openPatchBlocks--
				sawEndPatch = true
				currentSection = ""
				sawMoveToInSection = false
			case line == "*** End of File":
				if openPatchBlocks == 0 || currentSection == "" {
					return nil, fmt.Errorf("apply_patch *** End of File 必须位于 *** Begin Patch ... *** End Patch 块内的有效文件节中")
				}
			case strings.HasPrefix(line, "*** Add File:"):
				p := strings.TrimSpace(strings.TrimPrefix(line, "*** Add File:"))
				if p == "" {
					return nil, fmt.Errorf("apply_patch 补丁头部缺少文件路径 (%q)", line)
				}
				addTarget(p)
				currentSection = "add"
				sawMoveToInSection = false
			case strings.HasPrefix(line, "*** Update File:"):
				p := strings.TrimSpace(strings.TrimPrefix(line, "*** Update File:"))
				if p == "" {
					return nil, fmt.Errorf("apply_patch 补丁头部缺少文件路径 (%q)", line)
				}
				addTarget(p)
				currentSection = "update"
				sawMoveToInSection = false
			case strings.HasPrefix(line, "*** Delete File:"):
				p := strings.TrimSpace(strings.TrimPrefix(line, "*** Delete File:"))
				if p == "" {
					return nil, fmt.Errorf("apply_patch 补丁头部缺少文件路径 (%q)", line)
				}
				addTarget(p)
				currentSection = "delete"
				sawMoveToInSection = false
			case strings.HasPrefix(line, "*** Move to:"):
				if currentSection != "update" || sawMoveToInSection {
					return nil, fmt.Errorf("apply_patch 出现非法位置的 *** Move to: 指令（仅允许紧随 *** Update File: 出现一次）")
				}
				p := strings.TrimSpace(strings.TrimPrefix(line, "*** Move to:"))
				if p == "" {
					return nil, fmt.Errorf("apply_patch *** Move to: 缺少目标路径")
				}
				addTarget(p)
				sawMoveToInSection = true
			case strings.HasPrefix(line, "*** Move File:"):
				rest := strings.TrimSpace(strings.TrimPrefix(line, "*** Move File:"))
				parts := strings.Split(rest, " -> ")
				if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
					return nil, fmt.Errorf("apply_patch *** Move File: 格式不完整 (%q)", line)
				}
				addTarget(parts[0])
				addTarget(parts[1])
				currentSection = "move"
				sawMoveToInSection = false
			default:
				return nil, fmt.Errorf("apply_patch 包含未识别的补丁指令 (%q)，拒绝放行", line)
			}
		}
		if err := scanner.Err(); err != nil {
			return nil, fmt.Errorf("扫描 apply_patch 内容失败: %w", err)
		}
		if openPatchBlocks != 0 || (sawBeginPatch != sawEndPatch) {
			return nil, fmt.Errorf("apply_patch 补丁不完整（缺少配对闭合的 *** Begin Patch / *** End Patch），拒绝结构化编辑")
		}
	}

	if len(targets) == 0 {
		return nil, fmt.Errorf("apply_patch 未解析出任何合法目标路径，拒绝未知格式编辑")
	}
	return targets, nil
}

// extractTargetsFromPatch 从 git diff / patch 文本中提取涉及的所有目标文件路径。
func extractTargetsFromPatch(patchText string) []string {
	targets, err := extractTargetsFromPatchStrict(patchText)
	if err != nil {
		return nil
	}
	return targets
}

func extractTargetsFromPatchStrict(patchText string) ([]string, error) {
	var targets []string
	seen := make(map[string]bool)
	add := func(raw string) {
		norm := normalizePatchPath(raw)
		if norm != "" && norm != "." && norm != "/dev/null" && !seen[norm] {
			seen[norm] = true
			targets = append(targets, norm)
		}
	}

	pendingRenameFrom := false
	pendingCopyFrom := false
	pendingMinusHeader := false

	scanner := newPatchScanner(patchText)
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "+++ b/"):
			add(strings.TrimPrefix(line, "+++ b/"))
			pendingMinusHeader = false
		case line == "+++ /dev/null":
			pendingMinusHeader = false
		case strings.HasPrefix(line, "+++ "):
			add(strings.TrimPrefix(line, "+++ "))
			pendingMinusHeader = false
		case strings.HasPrefix(line, "--- a/"):
			if pendingMinusHeader {
				return nil, fmt.Errorf("unified diff 出现连续未闭合的 --- 头部")
			}
			add(strings.TrimPrefix(line, "--- a/"))
			pendingMinusHeader = true
		case line == "--- /dev/null":
			if pendingMinusHeader {
				return nil, fmt.Errorf("unified diff 出现连续未闭合的 --- 头部")
			}
			pendingMinusHeader = true
		case strings.HasPrefix(line, "rename from "):
			if pendingRenameFrom {
				return nil, fmt.Errorf("unified diff rename from 缺少配对的 rename to")
			}
			add(strings.TrimPrefix(line, "rename from "))
			pendingRenameFrom = true
		case strings.HasPrefix(line, "rename to "):
			if !pendingRenameFrom {
				return nil, fmt.Errorf("unified diff 出现孤立的 rename to（缺少 rename from）")
			}
			add(strings.TrimPrefix(line, "rename to "))
			pendingRenameFrom = false
		case strings.HasPrefix(line, "copy from "):
			if pendingCopyFrom {
				return nil, fmt.Errorf("unified diff copy from 缺少配对的 copy to")
			}
			add(strings.TrimPrefix(line, "copy from "))
			pendingCopyFrom = true
		case strings.HasPrefix(line, "copy to "):
			if !pendingCopyFrom {
				return nil, fmt.Errorf("unified diff 出现孤立的 copy to（缺少 copy from）")
			}
			add(strings.TrimPrefix(line, "copy to "))
			pendingCopyFrom = false
		case strings.HasPrefix(line, "diff --git a/"):
			if pendingRenameFrom || pendingCopyFrom || pendingMinusHeader {
				return nil, fmt.Errorf("unified diff 文件头不完整，存在未配对的变更声明")
			}
			rest := strings.TrimPrefix(line, "diff --git a/")
			if idx := strings.Index(rest, " b/"); idx >= 0 {
				add(rest[:idx])
				add(rest[idx+len(" b/"):])
			} else {
				return nil, fmt.Errorf("diff --git 头格式不完整 (%q)", line)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("扫描补丁 diff 失败: %w", err)
	}
	if pendingRenameFrom || pendingCopyFrom || pendingMinusHeader {
		return nil, fmt.Errorf("unified diff 头部不完整或已截断，拒绝结构化编辑")
	}
	return targets, nil
}
