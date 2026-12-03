package prompt

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestHookEnvelopeGuideAndConfirmedScope(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "demo.go"), []byte("package main\n"), 0644)
	res, err := CompilePrompt(CompileOptions{
		RootDir:        dir,
		Instruction:    "修改 demo.go",
		HookMode:       true,
		ConfirmedFiles: []string{"demo.go"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.CompiledPrompt, "```agate-plan") {
		t.Fatalf("Hook 编译信封必须包含 agate-plan 登记格式说明")
	}
	if !strings.Contains(res.CompiledPrompt, "本轮已确认授权写入范围") || !strings.Contains(res.CompiledPrompt, "`demo.go`") {
		t.Fatalf("确认轮编译信封应带出已确认范围 demo.go")
	}

	// 验证按信封指引输出的响应可以被 ParseNativePlan 成功登记
	reply := "现状与预期：补齐注释\n```agate-plan\n{\n  \"diagnosis\": \"not_applicable\",\n  \"files\": [\"demo.go\"]\n}\n```\n请回复「执行」"
	cand := ParseNativePlan(reply, dir)
	if cand == nil || len(cand.Files) != 1 || cand.Files[0] != "demo.go" {
		t.Fatalf("按信封格式生成的方案应能成功登记: %+v", cand)
	}
}

func extractExistingPathFromContext(msg string) string {
	for _, tok := range strings.Fields(msg) {
		clean := strings.Trim(tok, "`'\"()[]{}.,;:!?")
		if clean == "" {
			continue
		}
		if idx := strings.Index(clean, ":"); idx > 1 && idx != 1 {
			// strip Chinese/ASCII label prefix like "路径:" when not a Windows drive letter C:\
			if !strings.HasPrefix(clean[idx:], ":\\") && !strings.HasPrefix(clean[idx:], ":/") {
				clean = strings.TrimSpace(clean[idx+1:])
			}
		}
		if clean != "" {
			if st, err := os.Stat(clean); err == nil && !st.IsDir() {
				return clean
			}
		}
	}
	return ""
}

func TestAntigravityStandardEditsGated(t *testing.T) {
	dir := t.TempDir()
	opts := NativeEventOptions{
		Host:      "antigravity",
		RootDir:   dir,
		WorkDir:   dir,
		RecordDir: filepath.Join(dir, "records"),
	}

	// 1. PreInvocation
	opts.EventName = "PreInvocation"
	opts.Payload = []byte(`{"conversationId":"ag-1","invocationId":"turn-1","invocationNum":0,"prompt":"修改 demo.go"}`)
	subRes, err := HandleNativeEvent(opts)
	if err != nil {
		t.Fatal(err)
	}
	if ctxPath := extractExistingPathFromContext(subRes.Decision.AdditionalContext); ctxPath != "" {
		opts.EventName = "PostToolUse"
		opts.Payload, _ = json.Marshal(map[string]any{
			"conversationId": "ag-1",
			"invocationId":   "turn-1",
			"toolCall": map[string]any{
				"name": "view_file",
				"args": map[string]any{"AbsolutePath": ctxPath},
			},
		})
		if _, err := HandleNativeEvent(opts); err != nil {
			t.Fatal(err)
		}
	}

	// 2. 未确认时 replace_file_content 与 multi_replace_file_content 均必须被拦截
	for _, toolName := range []string{"replace_file_content", "multi_replace_file_content"} {
		opts.EventName = "PreToolUse"
		opts.Payload, _ = json.Marshal(map[string]any{
			"conversationId": "ag-1",
			"invocationId":   "turn-1",
			"toolCall": map[string]any{
				"name": toolName,
				"args": map[string]any{"TargetFile": filepath.Join(dir, "demo.go")},
			},
		})
		res, _ := HandleNativeEvent(opts)
		if !res.Decision.Block {
			t.Fatalf("未确认前 %s 必须被阻断，实际放行！", toolName)
		}
	}

	// 3. 登记方案并确认执行后，demo.go 放行而 other.go 拒绝
	opts.EventName = "PostInvocation"
	opts.Payload, _ = json.Marshal(map[string]any{
		"conversationId": "ag-1",
		"invocationId":   "turn-1",
		"response":       "```agate-plan\n{\"diagnosis\":\"not_applicable\",\"files\":[\"demo.go\"]}\n```\n请回复执行",
	})
	if _, err := HandleNativeEvent(opts); err != nil {
		t.Fatal(err)
	}
	opts.EventName = "PreInvocation"
	opts.Payload = []byte(`{"conversationId":"ag-1","invocationId":"turn-2","invocationNum":0,"prompt":"执行"}`)
	turn2Res, err := HandleNativeEvent(opts)
	if err != nil {
		t.Fatal(err)
	}
	if ctxPath := extractExistingPathFromContext(turn2Res.Decision.AdditionalContext); ctxPath != "" {
		opts.EventName = "PostToolUse"
		opts.Payload, _ = json.Marshal(map[string]any{
			"conversationId": "ag-1",
			"invocationId":   "turn-2",
			"toolCall": map[string]any{
				"name": "view_file",
				"args": map[string]any{"AbsolutePath": ctxPath},
			},
		})
		if _, err := HandleNativeEvent(opts); err != nil {
			t.Fatal(err)
		}
	}

	for _, toolName := range []string{"replace_file_content", "multi_replace_file_content"} {
		opts.EventName = "PreToolUse"
		opts.Payload, _ = json.Marshal(map[string]any{
			"conversationId": "ag-1",
			"invocationId":   "turn-2",
			"toolCall": map[string]any{
				"name": toolName,
				"args": map[string]any{"TargetFile": filepath.Join(dir, "demo.go")},
			},
		})
		okRes, _ := HandleNativeEvent(opts)
		if okRes.Decision.Block {
			t.Fatalf("范围内 %s 应放行: %s", toolName, okRes.Decision.Reason)
		}

		opts.Payload, _ = json.Marshal(map[string]any{
			"conversationId": "ag-1",
			"invocationId":   "turn-2",
			"toolCall": map[string]any{
				"name": toolName,
				"args": map[string]any{"TargetFile": filepath.Join(dir, "other.go")},
			},
		})
		badRes, _ := HandleNativeEvent(opts)
		if !badRes.Decision.Block {
			t.Fatalf("范围外 %s 必须拒绝", toolName)
		}
	}

	// 4. Shell / MCP 工具在有效会话内保持放行
	opts.EventName = "PreToolUse"
	opts.Payload = []byte(`{"conversationId":"ag-1","invocationId":"turn-2","toolCall":{"name":"run_command","args":{"CommandLine":"echo hi"}}}`)
	shellRes, _ := HandleNativeEvent(opts)
	if shellRes.Decision.Block {
		t.Fatalf("有效会话内的 Shell 工具应保持放行: %s", shellRes.Decision.Reason)
	}
}

func TestCodexApplyPatchMoveToAndMalformedRejection(t *testing.T) {
	targets, err := extractTargetsFromApplyPatchStrict(map[string]any{
		"patch": "*** Begin Patch\n*** Update File: pkg/old.go\n*** Move to: pkg/new.go\n@@ -1 +1 @@\n-a\n+b\n*** End Patch\n",
	})
	if err != nil {
		t.Fatalf("合法 Move to 补丁解析失败: %v", err)
	}
	want := map[string]bool{"pkg/old.go": true, "pkg/new.go": true}
	for _, tp := range targets {
		delete(want, tp)
	}
	if len(want) != 0 {
		t.Fatalf("未提取完整源与重命名目标路径，缺少: %v, 实际: %v", want, targets)
	}

	// 不完整或未知格式必须拒绝
	for _, bad := range []map[string]any{
		{"patch": "*** Begin Patch\n*** Update File: pkg/a.go\n"},
		{"patch": "*** Update File: pkg/a.go\n*** End Patch\n"},
		{"patch": "*** Add File: pkg/a.go\n*** End of File\n"},
		{"patch": "*** Begin Patch\n*** Add File: pkg/a.go\n*** Move to: pkg/b.go\n*** End Patch\n"},
		{"patch": "*** Move to: pkg/orphan.go\n"},
		{"patch": "*** Unknown Action: pkg/x.go\n"},
		{"patch": "diff --git a/a.go b/b.go\nrename from a.go\n"},
		{"patch": "diff --git a/a.go b/b.go\n--- a/a.go\n"},
		{"patch": "not a patch at all"},
	} {
		if _, err := extractTargetsFromApplyPatchStrict(bad); err == nil {
			t.Fatalf("不完整或未知补丁应被拒绝: %+v", bad)
		}
	}

	// N03 端到端宿主协议验证：Codex PreToolUse 重命名补丁仅批准单边时必须阻断，双边均批准才放行
	testCodexRenameAuth := func(confirmed []string, wantBlock bool) {
		t.Helper()
		dir := t.TempDir()
		opts := NativeEventOptions{
			Host:      "codex",
			RootDir:   dir,
			WorkDir:   dir,
			RecordDir: filepath.Join(dir, "records"),
		}
		subPayload, _ := json.Marshal(map[string]any{
			"session_id": "codex-n03",
			"turn_id":    "turn-1",
			"prompt":     "重命名文件",
		})
		opts.EventName = "UserPromptSubmit"
		opts.Payload = subPayload
		subRes, err := HandleNativeEvent(opts)
		if err != nil {
			t.Fatal(err)
		}
		if ctxPath := extractExistingPathFromContext(subRes.Decision.AdditionalContext); ctxPath != "" {
			opts.EventName = "PostToolUse"
			opts.Payload, _ = json.Marshal(map[string]any{
				"session_id": "codex-n03",
				"turn_id":    "turn-1",
				"tool_name":  "read_file",
				"tool_input": map[string]any{"path": ctxPath},
			})
			_, _ = HandleNativeEvent(opts)
		}
		filesJSON, _ := json.Marshal(confirmed)
		opts.EventName = "Stop"
		opts.Payload, _ = json.Marshal(map[string]any{
			"session_id": "codex-n03",
			"turn_id":    "turn-1",
			"response":   "```agate-plan\n{\"diagnosis\":\"not_applicable\",\"files\":" + string(filesJSON) + "}\n```\n请回复执行",
		})
		_, _ = HandleNativeEvent(opts)

		opts.EventName = "UserPromptSubmit"
		opts.Payload, _ = json.Marshal(map[string]any{
			"session_id": "codex-n03",
			"turn_id":    "turn-2",
			"prompt":     "执行",
		})
		sub2, err := HandleNativeEvent(opts)
		if err != nil {
			t.Fatal(err)
		}
		if ctxPath := extractExistingPathFromContext(sub2.Decision.AdditionalContext); ctxPath != "" {
			opts.EventName = "PostToolUse"
			opts.Payload, _ = json.Marshal(map[string]any{
				"session_id": "codex-n03",
				"turn_id":    "turn-2",
				"tool_name":  "read_file",
				"tool_input": map[string]any{"path": ctxPath},
			})
			_, _ = HandleNativeEvent(opts)
		}

		opts.EventName = "PreToolUse"
		opts.Payload, _ = json.Marshal(map[string]any{
			"session_id": "codex-n03",
			"turn_id":    "turn-2",
			"tool_name":  "apply_patch",
			"tool_input": map[string]any{
				"patch": "*** Begin Patch\n*** Update File: old.go\n*** Move to: new.go\n@@ -1 +1 @@\n-a\n+b\n*** End Patch\n",
			},
		})
		res, _ := HandleNativeEvent(opts)
		if res.Decision.Block != wantBlock {
			t.Fatalf("Codex 重命名补丁确认列表 %v 预期 block=%v，实际 block=%v reason=%s", confirmed, wantBlock, res.Decision.Block, res.Decision.Reason)
		}
	}
	testCodexRenameAuth([]string{"old.go"}, true)
	testCodexRenameAuth([]string{"new.go"}, true)
	testCodexRenameAuth([]string{"old.go", "new.go"}, false)
}

func TestClaudeAndCodexHookSpecificOutput(t *testing.T) {
	claude := &ClaudeAdapter{}
	for _, ev := range []string{"UserPromptSubmit", "PostToolUse"} {
		out, _, _, err := claude.Encode(ev, NativeDecision{AdditionalContext: "/tmp/ctx.md"})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(out), `"hookSpecificOutput"`) || !strings.Contains(string(out), `"additionalContext"`) {
			t.Fatalf("Claude %s 应把 additionalContext 放入 hookSpecificOutput: %s", ev, out)
		}
	}

	codex := &CodexAdapter{}
	out, _, _, err := codex.Encode("PostToolUse", NativeDecision{AdditionalContext: "/tmp/ctx.md"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"hookSpecificOutput"`) || !strings.Contains(string(out), `"additionalContext"`) {
		t.Fatalf("Codex PostToolUse 应把 additionalContext 放入 hookSpecificOutput: %s", out)
	}
}

func TestUpdateDiagnosisForWorkspaceUpdatesV2AndRejectsStale(t *testing.T) {
	dir := t.TempDir()
	if err := exec.Command("git", "-C", dir, "init").Run(); err != nil {
		t.Fatal(err)
	}
	opts := NativeEventOptions{
		Host:    "cursor",
		RootDir: dir,
		WorkDir: dir,
	}
	res, err := ApplyNativeWorkflow(opts, NativeEvent{
		Kind:        NativeEventSubmit,
		SessionID:   "s-diag",
		TurnID:      "t-1",
		Text:        "排查问题",
		TrustedUser: true,
	})
	if err != nil || res.Block {
		t.Fatalf("submit failed: %v %+v", err, res)
	}

	// 从上下文文件路径取出 recordID
	reqID := strings.TrimSuffix(filepath.Base(res.AdditionalContext), ".context.md")
	commonDir := filepath.Join(dir, ".git")
	evidence := "现象与预期：报错\n问题位置和证据：a.go:1\n因果解释：因为空指针\n不确定项：无\n方案依据：加判空"
	if _, st, err := UpdateDiagnosisForWorkspace(commonDir, dir, reqID, DiagnosisConfirmed, evidence); err != nil || st != DiagnosisConfirmed {
		t.Fatalf("应成功更新 v2 快照诊断状态: st=%s err=%v", st, err)
	}

	// 跨工作区拒绝
	otherDir := t.TempDir()
	if _, _, err := UpdateDiagnosisForWorkspace(commonDir, otherDir, reqID, DiagnosisConfirmed, evidence); err == nil {
		t.Fatalf("跨工作区更新诊断状态必须被拒绝")
	}

	// 新提交切换轮次后，旧 reqID 拒绝更新
	_, _ = ApplyNativeWorkflow(opts, NativeEvent{
		Kind:        NativeEventSubmit,
		SessionID:   "s-diag",
		TurnID:      "t-2",
		Text:        "新问题",
		TrustedUser: true,
	})
	if _, _, err := UpdateDiagnosisForWorkspace(commonDir, dir, reqID, DiagnosisConfirmed, evidence); err == nil {
		t.Fatalf("已结束轮次更新诊断状态必须被拒绝")
	}
}

func TestAntigravityTranscriptLowerBoundPreventsCrossTurnLeak(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "transcript.jsonl")
	content := `{"step_index":1,"source":"USER_EXPLICIT","type":"USER_INPUT","content":"第一轮"}
{"step_index":2,"source":"MODEL","type":"PLANNER_RESPONSE","content":"` + "```agate-plan\\n{\\\"files\\\":[\\\"old.txt\\\"],\\\"diagnosis\\\":\\\"not_applicable\\\"}\\n```\\n执行" + `"}
{"step_index":3,"source":"USER_EXPLICIT","type":"USER_INPUT","content":"第二轮"}
`
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	// 第二轮还没有 PLANNER_RESPONSE 时，绝不能把 step 2 的旧回复当成第二轮候选
	reply := antigravityPlannerContent(path, 3, "第二轮")
	if reply != "" {
		t.Fatalf("第二轮尚未产生模型回复时不得捞取上一轮回复，实际: %q", reply)
	}
}

func TestCollectGitSnapshotPorcelainZUnicode(t *testing.T) {
	dir := t.TempDir()
	if err := exec.Command("git", "-C", dir, "init").Run(); err != nil {
		t.Fatal(err)
	}
	cnFile := filepath.Join(dir, "中文 路径.go")
	if err := os.WriteFile(cnFile, []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	_, _, dirty, _ := collectGitSnapshot(dir)
	found := false
	for _, f := range dirty {
		if f == "中文 路径.go" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("porcelain -z 应准确提取含中文和空格的路径，实际: %v", dirty)
	}
}

func TestN05DiagnosisPreservedAcrossConfirmAndN07RejectsEmptyTurn(t *testing.T) {
	// N05: UpdateDiagnosisForWorkspace 升级诊断后，用户回复「执行」不得被候选旧诊断覆盖
	dir := t.TempDir()
	if err := exec.Command("git", "-C", dir, "init").Run(); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "fix.go"), []byte("package main\n"), 0644)
	opts := NativeEventOptions{
		Host:    "cursor",
		RootDir: dir,
		WorkDir: dir,
	}
	subRes, err := ApplyNativeWorkflow(opts, NativeEvent{
		Kind:        NativeEventSubmit,
		SessionID:   "s-n05",
		TurnID:      "t-1",
		Text:        "修复崩溃",
		TrustedUser: true,
	})
	if err != nil || subRes.Block {
		t.Fatal(err)
	}
	_, _ = ApplyNativeWorkflow(opts, NativeEvent{
		Kind:      NativeEventReadCompleted,
		SessionID: "s-n05",
		TurnID:    "t-1",
		Action:    NativeActionRead,
		Targets:   []string{subRes.AdditionalContext},
		Success:   true,
	})
	// 候选方案最初带 not_applicable，随后由 CLI UpdateDiagnosisForWorkspace 覆盖为 hypothesis，确认「执行」时不得被候选诊断覆盖回 not_applicable
	_, _ = ApplyNativeWorkflow(opts, NativeEvent{
		Kind:      NativeEventResponseCompleted,
		SessionID: "s-n05",
		TurnID:    "t-1",
		Text:      "方案如下\n```agate-plan\n{\"diagnosis\":\"not_applicable\",\"files\":[\"fix.go\"]}\n```\n请回复执行",
	})
	reqID := strings.TrimSuffix(filepath.Base(subRes.AdditionalContext), ".context.md")
	evidence := "现象与预期：崩\n问题位置和证据：fix.go:1\n因果解释：空\n不确定项：尚需验证\n方案依据：暂缓"
	if _, st, err := UpdateDiagnosisForWorkspace(filepath.Join(dir, ".git"), dir, reqID, DiagnosisHypothesis, evidence); err != nil || st != DiagnosisHypothesis {
		t.Fatalf("UpdateDiagnosisForWorkspace 设置 hypothesis 失败: st=%s err=%v", st, err)
	}
	sub2, err := ApplyNativeWorkflow(opts, NativeEvent{
		Kind:        NativeEventSubmit,
		SessionID:   "s-n05",
		TurnID:      "t-2",
		EventID:     "ev-2",
		Text:        "执行",
		TrustedUser: true,
	})
	if err != nil || sub2.Block {
		t.Fatal(err)
	}
	_, _ = ApplyNativeWorkflow(opts, NativeEvent{
		Kind:      NativeEventReadCompleted,
		SessionID: "s-n05",
		TurnID:    "t-2",
		Action:    NativeActionRead,
		Targets:   []string{sub2.AdditionalContext},
		Success:   true,
	})
	editDec, _ := ApplyNativeWorkflow(opts, NativeEvent{
		Kind:      NativeEventBeforeTool,
		SessionID: "s-n05",
		TurnID:    "t-2",
		Action:    NativeActionEdit,
		Targets:   []string{filepath.Join(dir, "fix.go")},
	})
	if !editDec.Block || !strings.Contains(editDec.Reason, "待验证假设") {
		t.Fatalf("CLI 设置 hypothesis 后确认执行应保留 hypothesis 并阻断修改，实际: %+v", editDec)
	}

	// N07: 显式轮次活跃时空 TurnID 晚到回复不得登记方案；Antigravity 缺少 USER_INPUT 边界不得捞取旧回复
	agDir := t.TempDir()
	agOpts := NativeEventOptions{
		Host:      "antigravity",
		RootDir:   agDir,
		WorkDir:   agDir,
		RecordDir: filepath.Join(agDir, "records"),
	}
	r1, err := HandleNativeEvent(NativeEventOptions{
		Host:      "antigravity",
		EventName: "PreInvocation",
		RootDir:   agDir,
		WorkDir:   agDir,
		RecordDir: agOpts.RecordDir,
		Payload:   []byte(`{"conversationId":"ag-n07","invocationId":"turn-explicit","invocationNum":0,"prompt":"修改 a.go"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if ctxPath := extractExistingPathFromContext(r1.Decision.AdditionalContext); ctxPath != "" {
		_, _ = HandleNativeEvent(NativeEventOptions{
			Host:      "antigravity",
			EventName: "PostToolUse",
			RootDir:   agDir,
			WorkDir:   agDir,
			RecordDir: agOpts.RecordDir,
			Payload:   []byte(`{"conversationId":"ag-n07","invocationId":"turn-explicit","toolCall":{"name":"view_file","args":{"AbsolutePath":` + mustJSONString(ctxPath) + `}}}`),
		})
	}
	// 空 invocationId 的迟到 PostInvocation 必须忽略
	_, _ = HandleNativeEvent(NativeEventOptions{
		Host:      "antigravity",
		EventName: "PostInvocation",
		RootDir:   agDir,
		WorkDir:   agDir,
		RecordDir: agOpts.RecordDir,
		Payload:   []byte(`{"conversationId":"ag-n07","response":"` + "```agate-plan\\n{\\\"files\\\":[\\\"a.go\\\"],\\\"diagnosis\\\":\\\"not_applicable\\\"}\\n```" + `"}`),
	})
	storeDir, _ := ResolveNativeStoreDir(agDir, "antigravity", agDir, agOpts.RecordDir)
	snap, _ := NewNativeStore(storeDir).LoadSnapshot("ag-n07", "antigravity", agDir)
	if snap.PlanCandidate != nil {
		t.Fatalf("显式活跃轮次下空 invocationId 的 PostInvocation 不得登记候选方案: %+v", snap.PlanCandidate)
	}

	// 无 USER_INPUT 边界时 antigravityPlannerContent 返回空
	trPath := filepath.Join(agDir, "no-user.jsonl")
	_ = os.WriteFile(trPath, []byte(`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","content":"old"}`+"\n"), 0644)
	if got := antigravityPlannerContent(trPath, 5, "新指令"); got != "" {
		t.Fatalf("缺少 USER_INPUT 边界时不得返回历史模型回复，实际: %q", got)
	}
}

func mustJSONString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
