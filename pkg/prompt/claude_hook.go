package prompt

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ClaudeAdapter 实现 NativeAdapter 接口，处理 Claude Code 专有协议。
type ClaudeAdapter struct{}

func init() {
	RegisterNativeAdapter("claude", &ClaudeAdapter{})
}

type claudeEventBody struct {
	SessionID      string
	TurnID         string
	EventID        string
	WorkDir        string
	Prompt         string
	Response       string
	TranscriptPath string
	ToolName       string
	ToolInput      map[string]any
	Success        *bool
}

func decodeClaudeBody(payload []byte) (claudeEventBody, error) {
	var raw map[string]any
	if len(bytes.TrimSpace(payload)) == 0 {
		return claudeEventBody{}, nil
	}
	if err := json.Unmarshal(bytes.TrimSpace(payload), &raw); err != nil {
		return claudeEventBody{}, fmt.Errorf("无效载荷: %w", err)
	}
	body := claudeEventBody{
		SessionID:      firstMapString(raw, "session_id", "sessionId"),
		TurnID:         firstMapString(raw, "turn_id", "turnId"),
		EventID:        firstMapString(raw, "event_id", "eventId"),
		WorkDir:        firstMapString(raw, "cwd"),
		Prompt:         firstMapString(raw, "prompt", "user_prompt"),
		Response:       firstMapString(raw, "response", "last_assistant_message"),
		TranscriptPath: firstMapString(raw, "transcript_path", "transcriptPath"),
		ToolName:       firstMapString(raw, "tool_name", "toolName"),
		Success:        mapBoolPtr(raw, "success"),
	}
	if input := firstMapObject(raw, "tool_input", "toolInput"); input != nil {
		body.ToolInput = input
	}
	return body, nil
}

func (a *ClaudeAdapter) Decode(eventName string, payload []byte) (NativeEvent, error) {
	body, err := decodeClaudeBody(payload)
	if err != nil {
		return NativeEvent{}, err
	}

	event := NativeEvent{
		SessionID: body.SessionID,
		TurnID:    body.TurnID,
	}
	event.ClaimedCWD = body.WorkDir
	if body.TranscriptPath != "" {
		event.TranscriptID = hashText(filepath.Clean(body.TranscriptPath))
	}

	switch eventName {
	case "UserPromptSubmit":
		event.Kind = NativeEventSubmit
		event.EventID = body.EventID
		event.Text = body.Prompt
		event.TrustedUser = strings.TrimSpace(body.Prompt) != ""
		if strings.TrimSpace(event.Text) == "" {
			return event, fmt.Errorf("缺少自然语言指令")
		}
		if meta, _, _, ok := scanClaudeTranscriptDetails(body.TranscriptPath); ok {
			event.StepIndex = meta.totalLines
			event.HasStepBound = true
			if meta.userText == event.Text {
				event.UserStep = meta.userLine
			}
		}

	case "PreToolUse":
		event.Kind = NativeEventBeforeTool
		if strings.EqualFold(body.ToolName, "NotebookEdit") {
			event.Action = NativeActionEdit
			if path, ok := body.ToolInput["notebook_path"].(string); ok && strings.TrimSpace(path) != "" {
				event.Targets = []string{path}
			} else {
				event.ParseError = "NotebookEdit 缺少有效的 notebook_path"
			}
			break
		}
		action, targets, command := classifyToolAction(body.ToolName, body.ToolInput)
		event.Action = action
		event.Command = command
		event.Targets = targets

	case "PostToolUse":
		if isKnownReadToolName(body.ToolName) || isReadToolName(body.ToolName) || strings.EqualFold(body.ToolName, "Read") {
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
		// 有轮次标识的直接回复独立归属；无标识时严禁借用另一条回复的行号。
		if body.TurnID != "" && body.Response != "" && body.TranscriptPath == "" {
			event.Text = body.Response
			break
		}
		meta, text, line, ok := scanClaudeTranscriptDetails(body.TranscriptPath)
		if !ok || meta.userLine == 0 || line <= meta.userLine || (body.Response != "" && body.Response != text) {
			event.ParseError = "Claude 回复与对话记录无法关联，忽略候选方案"
			break
		}
		event.Text, event.UserInput = text, meta.userText
		event.StepIndex, event.UserStep = line, meta.userLine
		event.HasStepBound, event.FromTranscript = true, true

	default:
		return NativeEvent{}, fmt.Errorf("%w: 宿主 claude 不支持事件 %q", ErrUnsupportedHookTarget, eventName)
	}

	return event, nil
}

func (a *ClaudeAdapter) Encode(eventName string, decision NativeDecision) (stdout []byte, stderr string, exitCode int, err error) {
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
				"additionalContext": fmt.Sprintf("Agate 已为本次请求生成上下文。请先读取：%s", decision.AdditionalContext),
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
		stderr = decision.Reason

	default:
		stdout = []byte("{}")
	}

	return stdout, stderr, 0, nil
}

func extractTargetFromMap(input map[string]any) string {
	if input == nil {
		return ""
	}
	for _, k := range []string{"path", "filePath", "file_path", "target", "target_file", "file"} {
		if v, ok := input[k]; ok {
			return fmt.Sprint(v)
		}
	}
	return ""
}

func firstMapString(raw map[string]any, keys ...string) string {
	for _, key := range keys {
		if v, ok := raw[key]; ok {
			if s := strings.TrimSpace(fmt.Sprint(v)); s != "" && s != "<nil>" {
				return s
			}
		}
	}
	return ""
}

func firstMapObject(raw map[string]any, keys ...string) map[string]any {
	for _, key := range keys {
		if v, ok := raw[key]; ok {
			if m, ok := v.(map[string]any); ok {
				return m
			}
		}
	}
	return nil
}

func mapBoolPtr(raw map[string]any, key string) *bool {
	v, ok := raw[key]
	if !ok {
		return nil
	}
	switch t := v.(type) {
	case bool:
		return &t
	default:
		return nil
	}
}

func scanClaudeTranscript(path string) (lineCount int, lastUser string, lastAssistant string, ok bool) {
	u, a, _, found := scanClaudeTranscriptDetails(path)
	if !found {
		return 0, "", "", false
	}
	return u.totalLines, u.userText, a, true
}

func scanClaudeTranscriptStop(path string) (totalLines int, userText string, assistantText string, assistantLine int, ok bool) {
	u, a, aLine, found := scanClaudeTranscriptDetails(path)
	if !found {
		return 0, "", "", 0, false
	}
	return u.totalLines, u.userText, a, aLine, true
}

type claudeTranscriptMeta struct {
	totalLines int
	userText   string
	userLine   int
}

func scanClaudeTranscriptDetails(path string) (claudeTranscriptMeta, string, int, bool) {
	p := strings.TrimSpace(path)
	if p == "" {
		return claudeTranscriptMeta{}, "", 0, false
	}
	f, err := os.Open(p)
	if err != nil {
		return claudeTranscriptMeta{}, "", 0, false
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	totalLines := 0
	lastUserLine := 0
	lastUserText := ""
	lastAssistantLine := 0
	lastAssistantText := ""

	for scanner.Scan() {
		raw := bytes.TrimSpace(scanner.Bytes())
		if len(raw) == 0 {
			continue
		}
		totalLines++
		var entry map[string]any
		if json.Unmarshal(raw, &entry) != nil {
			return claudeTranscriptMeta{}, "", 0, false
		}
		role := strings.ToLower(firstMapString(entry, "type", "role"))
		if role == "" {
			if msgObj := firstMapObject(entry, "message"); msgObj != nil {
				role = strings.ToLower(firstMapString(msgObj, "role", "type"))
			}
		}
		text := extractClaudeTranscriptText(entry)
		switch role {
		case "user", "human":
			if text != "" {
				lastUserLine = totalLines
				lastUserText = text
				lastAssistantLine = 0
				lastAssistantText = ""
			}
		case "assistant", "model":
			if text != "" && totalLines > lastUserLine {
				lastAssistantLine = totalLines
				lastAssistantText = text
			}
		}
	}
	if scanner.Err() != nil {
		return claudeTranscriptMeta{}, "", 0, false
	}
	return claudeTranscriptMeta{totalLines: totalLines, userText: lastUserText, userLine: lastUserLine}, lastAssistantText, lastAssistantLine, true
}

func extractClaudeTranscriptText(entry map[string]any) string {
	for _, key := range []string{"text", "content", "prompt", "response"} {
		if s, ok := entry[key].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	if msgObj := firstMapObject(entry, "message"); msgObj != nil {
		if s := firstMapString(msgObj, "text"); s != "" {
			return s
		}
		switch content := msgObj["content"].(type) {
		case string:
			return strings.TrimSpace(content)
		case []any:
			var parts []string
			for _, item := range content {
				if m, ok := item.(map[string]any); ok {
					if kind := firstMapString(m, "type"); kind != "" && kind != "text" {
						continue
					}
					if t, ok := m["text"].(string); ok && t != "" {
						parts = append(parts, t)
					}
				}
			}
			return strings.TrimSpace(strings.Join(parts, "\n"))
		}
	}
	return ""
}
