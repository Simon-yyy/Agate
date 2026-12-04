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

	switch eventName {
	case "UserPromptSubmit":
		event.Kind = NativeEventSubmit
		event.Text = body.Prompt
		event.TrustedUser = strings.TrimSpace(body.Prompt) != ""
		if strings.TrimSpace(event.Text) == "" {
			return event, fmt.Errorf("缺少自然语言指令")
		}
		if stepCount, _, _, ok := scanClaudeTranscript(body.TranscriptPath); ok {
			event.StepIndex = stepCount
			event.HasStepBound = true
		}

	case "PreToolUse":
		event.Kind = NativeEventBeforeTool
		// 官方工具：Read / Edit / Write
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
		event.Text = body.Response
		if _, userText, assistantText, assistantLine, ok := scanClaudeTranscriptStop(body.TranscriptPath); ok {
			if userText != "" {
				event.UserInput = userText
			}
			if assistantLine > 0 {
				event.StepIndex = assistantLine
				event.HasStepBound = true
			}
			if strings.TrimSpace(event.Text) == "" && assistantText != "" {
				event.Text = assistantText
			}
		}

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
			continue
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
	return claudeTranscriptMeta{totalLines: totalLines, userText: lastUserText}, lastAssistantText, lastAssistantLine, true
}

func extractClaudeTranscriptText(entry map[string]any) string {
	if s := firstMapString(entry, "text", "content", "prompt", "response"); s != "" {
		return s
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
					if t := firstMapString(m, "text", "content"); t != "" {
						parts = append(parts, t)
					}
				}
			}
			return strings.TrimSpace(strings.Join(parts, "\n"))
		}
	}
	return ""
}
