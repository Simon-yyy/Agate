package prompt

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// CodexAdapter 实现 NativeAdapter 接口，处理 Codex 专有协议。
type CodexAdapter struct{}

func init() {
	RegisterNativeAdapter("codex", &CodexAdapter{})
}

type codexEventBody struct {
	WorkDir   string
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
		WorkDir:   firstMapString(raw, "cwd"),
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
		ClaimedCWD: body.WorkDir,
		SessionID:  body.SessionID,
		TurnID:     body.TurnID,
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

func unwrapApplyPatchHeredoc(chunk string) string {
	normalized := strings.ReplaceAll(chunk, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	if len(lines) < 2 {
		return chunk
	}
	first := strings.TrimSpace(lines[0])
	idx := strings.Index(first, "<<")
	if idx < 0 {
		return chunk
	}
	delim := strings.TrimSpace(first[idx+2:])
	delim = strings.TrimPrefix(delim, "-")
	delim = strings.TrimSpace(delim)
	if len(delim) >= 2 && ((delim[0] == '\'' && delim[len(delim)-1] == '\'') || (delim[0] == '"' && delim[len(delim)-1] == '"')) {
		delim = delim[1 : len(delim)-1]
	}
	if delim == "" {
		return chunk
	}
	for i := len(lines) - 1; i >= 1; i-- {
		if strings.TrimSpace(lines[i]) == "" {
			continue
		}
		if strings.TrimSpace(lines[i]) == delim {
			return strings.Join(lines[1:i], "\n")
		}
		break
	}
	return chunk
}

func isKnownApplyPatchHeader(trimmed string) bool {
	return trimmed == "*** Begin Patch" ||
		trimmed == "*** End Patch" ||
		trimmed == "*** End of File" ||
		strings.HasPrefix(trimmed, "*** Add File:") ||
		strings.HasPrefix(trimmed, "*** Update File:") ||
		strings.HasPrefix(trimmed, "*** Delete File:") ||
		strings.HasPrefix(trimmed, "*** Move File:") ||
		strings.HasPrefix(trimmed, "*** Move to:")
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

	const (
		stateOutside = iota
		stateExpectHeader
		stateAddBody
		stateUpdateHeader
		stateUpdateBody
	)

	for _, rawChunk := range chunks {
		chunk := unwrapApplyPatchHeredoc(rawChunk)
		if !hasApplyPatchHeaderAtLineStart(chunk) {
			patchTargets, patchErr := extractTargetsFromPatchStrict(chunk)
			if patchErr != nil {
				return nil, patchErr
			}
			for _, t := range patchTargets {
				addTarget(t)
			}
			continue
		}

		// Codex 上游 apply_patch 语法严格状态机解析（对齐 parser.rs 在文件头边界的 trim 行为）
		scanner := newPatchScanner(chunk)
		state := stateExpectHeader
		openPatchBlocks := 0
		sawBeginPatch := false
		sawEndPatch := false
		sawMoveToInSection := false

		for scanner.Scan() {
			rawLine := strings.TrimSuffix(scanner.Text(), "\r")
			trimmed := strings.TrimSpace(rawLine)

		reprocess:
			switch state {
			case stateOutside:
				if trimmed == "" {
					continue
				}
				if trimmed == "*** Begin Patch" {
					openPatchBlocks++
					sawBeginPatch = true
					state = stateExpectHeader
					sawMoveToInSection = false
					continue
				}
				return nil, fmt.Errorf("apply_patch 在 *** End Patch 之外包含未识别内容 (%q)", trimmed)

			case stateExpectHeader:
				if trimmed == "" {
					continue
				}
				switch {
				case trimmed == "*** Begin Patch":
					if openPatchBlocks > 0 {
						return nil, fmt.Errorf("apply_patch 出现嵌套或未闭合的 *** Begin Patch，拒绝结构化编辑")
					}
					openPatchBlocks++
					sawBeginPatch = true
					sawMoveToInSection = false
				case trimmed == "*** End Patch":
					if openPatchBlocks == 0 {
						return nil, fmt.Errorf("apply_patch 出现孤立的 *** End Patch（缺少 *** Begin Patch）")
					}
					openPatchBlocks--
					sawEndPatch = true
					state = stateOutside
					sawMoveToInSection = false
				case trimmed == "*** End of File":
					return nil, fmt.Errorf("apply_patch *** End of File 必须位于有效文件节中")
				case strings.HasPrefix(trimmed, "*** Add File:"):
					p := strings.TrimSpace(strings.TrimPrefix(trimmed, "*** Add File:"))
					if p == "" {
						return nil, fmt.Errorf("apply_patch 补丁头部缺少文件路径 (%q)", trimmed)
					}
					addTarget(p)
					state = stateAddBody
					sawMoveToInSection = false
				case strings.HasPrefix(trimmed, "*** Update File:"):
					p := strings.TrimSpace(strings.TrimPrefix(trimmed, "*** Update File:"))
					if p == "" {
						return nil, fmt.Errorf("apply_patch 补丁头部缺少文件路径 (%q)", trimmed)
					}
					addTarget(p)
					state = stateUpdateHeader
					sawMoveToInSection = false
				case strings.HasPrefix(trimmed, "*** Delete File:"):
					p := strings.TrimSpace(strings.TrimPrefix(trimmed, "*** Delete File:"))
					if p == "" {
						return nil, fmt.Errorf("apply_patch 补丁头部缺少文件路径 (%q)", trimmed)
					}
					addTarget(p)
					state = stateExpectHeader
					sawMoveToInSection = false
				case strings.HasPrefix(trimmed, "*** Move File:"):
					rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "*** Move File:"))
					parts := strings.Split(rest, " -> ")
					if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
						return nil, fmt.Errorf("apply_patch *** Move File: 格式不完整 (%q)", trimmed)
					}
					addTarget(parts[0])
					addTarget(parts[1])
					state = stateExpectHeader
					sawMoveToInSection = false
				case strings.HasPrefix(trimmed, "*** Move to:"):
					return nil, fmt.Errorf("apply_patch 出现非法位置的 *** Move to: 指令（仅允许紧随 *** Update File: 且在正文前出现一次）")
				default:
					return nil, fmt.Errorf("apply_patch 包含未识别的补丁指令 (%q)，拒绝放行", trimmed)
				}

			case stateAddBody:
				if len(rawLine) > 0 && rawLine[0] == '+' {
					continue
				}
				state = stateExpectHeader
				goto reprocess

			case stateUpdateHeader:
				if strings.HasPrefix(trimmed, "*** Move to:") {
					if sawMoveToInSection {
						return nil, fmt.Errorf("apply_patch 出现重复的 *** Move to: 指令")
					}
					p := strings.TrimSpace(strings.TrimPrefix(trimmed, "*** Move to:"))
					if p == "" {
						return nil, fmt.Errorf("apply_patch *** Move to: 缺少目标路径")
					}
					addTarget(p)
					sawMoveToInSection = true
					continue
				}
				if trimmed == "*** End of File" {
					state = stateExpectHeader
					sawMoveToInSection = false
					continue
				}
				if isKnownApplyPatchHeader(trimmed) {
					state = stateExpectHeader
					goto reprocess
				}
				if strings.HasPrefix(trimmed, "***") {
					return nil, fmt.Errorf("apply_patch 包含未识别的补丁指令 (%q)，拒绝放行", trimmed)
				}
				state = stateUpdateBody

			case stateUpdateBody:
				if len(rawLine) > 0 && (rawLine[0] == ' ' || rawLine[0] == '+' || rawLine[0] == '-') {
					continue
				}
				if trimmed == "*** End of File" {
					state = stateExpectHeader
					sawMoveToInSection = false
					continue
				}
				if strings.HasPrefix(trimmed, "*** Move to:") {
					return nil, fmt.Errorf("apply_patch 出现非法位置的 *** Move to: 指令（仅允许紧随 *** Update File: 且在 @@ 或变更行之前出现一次）")
				}
				if isKnownApplyPatchHeader(trimmed) {
					state = stateExpectHeader
					goto reprocess
				}
				if strings.HasPrefix(rawLine, "***") {
					return nil, fmt.Errorf("apply_patch 包含未识别的补丁指令 (%q)，拒绝放行", trimmed)
				}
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

func hasApplyPatchHeaderAtLineStart(chunk string) bool {
	unwrapped := unwrapApplyPatchHeredoc(chunk)
	scanner := newPatchScanner(unwrapped)
	for scanner.Scan() {
		rawLine := strings.TrimSuffix(scanner.Text(), "\r")
		if len(rawLine) > 0 && (rawLine[0] == '+' || rawLine[0] == '-') {
			continue
		}
		trimmed := strings.TrimSpace(rawLine)
		if isKnownApplyPatchHeader(trimmed) {
			return true
		}
	}
	return false
}

// extractTargetsFromPatch 从 git diff / patch 文本中提取涉及的所有目标文件路径。
func extractTargetsFromPatch(patchText string) []string {
	targets, err := extractTargetsFromPatchStrict(patchText)
	if err != nil {
		return nil
	}
	return targets
}

func unquotePatchHeaderPath(raw string) string {
	p := strings.TrimSpace(raw)
	if idx := strings.IndexByte(p, '\t'); idx >= 0 {
		p = strings.TrimSpace(p[:idx])
	}
	if len(p) >= 2 && p[0] == '"' && p[len(p)-1] == '"' {
		if unq, err := strconv.Unquote(p); err == nil {
			p = unq
		}
	}
	return strings.TrimSpace(p)
}

func stripPatchPrefixPath(raw string, prefixes ...string) string {
	p := unquotePatchHeaderPath(raw)
	for _, prefix := range prefixes {
		if strings.HasPrefix(p, prefix) {
			return strings.TrimPrefix(p, prefix)
		}
	}
	return p
}

func splitQuotedGitPatchPair(rest string) ([]string, bool) {
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return nil, false
	}
	if strings.HasPrefix(rest, `"`) {
		escaped := false
		for i := 1; i < len(rest); i++ {
			if escaped {
				escaped = false
				continue
			}
			if rest[i] == '\\' {
				escaped = true
				continue
			}
			if rest[i] == '"' {
				first := rest[:i+1]
				rem := strings.TrimSpace(rest[i+1:])
				if rem == "" {
					return nil, false
				}
				return []string{first, rem}, true
			}
		}
		return nil, false
	}
	if idx := strings.Index(rest, ` "b/`); idx >= 0 {
		return []string{rest[:idx], rest[idx+1:]}, true
	}
	if idx := strings.Index(rest, " b/"); idx >= 0 {
		return []string{rest[:idx], rest[idx+1:]}, true
	}
	return nil, false
}

func parseUnifiedHunkCounts(line string) (oldCount, newCount int, ok bool) {
	if !strings.HasPrefix(line, "@@ ") {
		return 0, 0, false
	}
	rest := strings.TrimPrefix(line, "@@ ")
	endIdx := strings.Index(rest, " @@")
	if endIdx < 0 {
		return 0, 0, false
	}
	header := strings.TrimSpace(rest[:endIdx])
	fields := strings.Fields(header)
	if len(fields) < 2 {
		return 0, 0, false
	}
	parseRange := func(tok string, prefix byte) (int, bool) {
		if len(tok) < 2 || tok[0] != prefix {
			return 0, false
		}
		body := tok[1:]
		if comma := strings.IndexByte(body, ','); comma >= 0 {
			n, err := strconv.Atoi(body[comma+1:])
			return n, err == nil && n >= 0
		}
		return 1, true
	}
	oc, ok1 := parseRange(fields[0], '-')
	nc, ok2 := parseRange(fields[1], '+')
	if !ok1 || !ok2 {
		return 0, 0, false
	}
	return oc, nc, true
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
	hunkOldRem := 0
	hunkNewRem := 0

	scanner := newPatchScanner(patchText)
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if hunkOldRem > 0 || hunkNewRem > 0 {
			switch {
			case strings.HasPrefix(line, "-"):
				if hunkOldRem > 0 {
					hunkOldRem--
				}
				continue
			case strings.HasPrefix(line, "+"):
				if hunkNewRem > 0 {
					hunkNewRem--
				}
				continue
			case strings.HasPrefix(line, " "):
				if hunkOldRem > 0 {
					hunkOldRem--
				}
				if hunkNewRem > 0 {
					hunkNewRem--
				}
				continue
			case strings.HasPrefix(line, "\\"):
				continue
			}
		}

		if oc, nc, isHunk := parseUnifiedHunkCounts(line); isHunk {
			hunkOldRem = oc
			hunkNewRem = nc
			continue
		}

		switch {
		case line == "+++ /dev/null" || unquotePatchHeaderPath(strings.TrimPrefix(line, "+++ ")) == "/dev/null":
			if strings.HasPrefix(line, "+++ ") {
				pendingMinusHeader = false
			}
		case strings.HasPrefix(line, "+++ "):
			add(stripPatchPrefixPath(strings.TrimPrefix(line, "+++ "), "b/"))
			pendingMinusHeader = false
		case line == "--- /dev/null" || (strings.HasPrefix(line, "--- ") && unquotePatchHeaderPath(strings.TrimPrefix(line, "--- ")) == "/dev/null"):
			if pendingMinusHeader {
				return nil, fmt.Errorf("unified diff 出现连续未闭合的 --- 头部")
			}
			pendingMinusHeader = true
		case strings.HasPrefix(line, "--- "):
			if pendingMinusHeader {
				return nil, fmt.Errorf("unified diff 出现连续未闭合的 --- 头部")
			}
			add(stripPatchPrefixPath(strings.TrimPrefix(line, "--- "), "a/"))
			pendingMinusHeader = true
		case strings.HasPrefix(line, "rename from "):
			if pendingRenameFrom {
				return nil, fmt.Errorf("unified diff rename from 缺少配对的 rename to")
			}
			add(unquotePatchHeaderPath(strings.TrimPrefix(line, "rename from ")))
			pendingRenameFrom = true
		case strings.HasPrefix(line, "rename to "):
			if !pendingRenameFrom {
				return nil, fmt.Errorf("unified diff 出现孤立的 rename to（缺少 rename from）")
			}
			add(unquotePatchHeaderPath(strings.TrimPrefix(line, "rename to ")))
			pendingRenameFrom = false
		case strings.HasPrefix(line, "copy from "):
			if pendingCopyFrom {
				return nil, fmt.Errorf("unified diff copy from 缺少配对的 copy to")
			}
			add(unquotePatchHeaderPath(strings.TrimPrefix(line, "copy from ")))
			pendingCopyFrom = true
		case strings.HasPrefix(line, "copy to "):
			if !pendingCopyFrom {
				return nil, fmt.Errorf("unified diff 出现孤立的 copy to（缺少 copy from）")
			}
			add(unquotePatchHeaderPath(strings.TrimPrefix(line, "copy to ")))
			pendingCopyFrom = false
		case strings.HasPrefix(line, "diff --git "):
			if pendingRenameFrom || pendingCopyFrom || pendingMinusHeader {
				return nil, fmt.Errorf("unified diff 文件头不完整，存在未配对的变更声明")
			}
			rest := strings.TrimPrefix(line, "diff --git ")
			pair, ok := splitQuotedGitPatchPair(rest)
			if !ok {
				return nil, fmt.Errorf("diff --git 头格式不完整 (%q)", line)
			}
			add(stripPatchPrefixPath(pair[0], "a/"))
			add(stripPatchPrefixPath(pair[1], "b/"))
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
