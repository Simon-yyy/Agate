package prompt

import (
	"encoding/json"
	"fmt"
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

func TestCodexApplyPatchBodyWithTripleAsterisksAndUnifiedDiff(t *testing.T) {
	// 1. apply_patch 正文上下文/增删行包含 "***" 时不得被误判为控制指令
	updateBody := strings.Join([]string{
		"*** Begin Patch",
		"*** Update File: docs/note.md",
		"@@ -1,4 +1,5 @@",
		" *** divider ***",
		" *** End Patch",
		" *** Update File: evil.go",
		"+*** Unknown Action: evil.go",
		"-*** Begin Patch",
		"*** End Patch",
		"",
	}, "\n")
	targets, err := extractTargetsFromApplyPatchStrict(map[string]any{"patch": updateBody})
	if err != nil {
		t.Fatalf("含 *** 正文的合法 Update 补丁不应被拒绝: %v", err)
	}
	if len(targets) != 1 || targets[0] != "docs/note.md" {
		t.Fatalf("预期仅提取 docs/note.md，实际: %v", targets)
	}

	// 2. Add File 正文含 +*** heading 与 +*** Move to: evil.go
	addBody := strings.Join([]string{
		"*** Begin Patch",
		"*** Add File: docs/new.md",
		"+*** heading",
		"+*** Move to: evil.go",
		"*** End Patch",
		"",
	}, "\n")
	targets, err = extractTargetsFromApplyPatchStrict(map[string]any{"patch": addBody})
	if err != nil {
		t.Fatalf("含 +*** 正文的合法 Add 补丁不应被拒绝: %v", err)
	}
	if len(targets) != 1 || targets[0] != "docs/new.md" {
		t.Fatalf("预期仅提取 docs/new.md，实际: %v", targets)
	}

	// 3. unified diff 新增行含 +*** Begin Patch 时不得误路由到 apply_patch 状态机
	unifiedBody := strings.Join([]string{
		"diff --git a/README.md b/README.md",
		"--- a/README.md",
		"+++ b/README.md",
		"@@ -1 +1,2 @@",
		" title",
		"+*** Begin Patch",
		"",
	}, "\n")
	targets, err = extractTargetsFromApplyPatchStrict(map[string]any{"patch": unifiedBody})
	if err != nil {
		t.Fatalf("含 +*** Begin Patch 正文的 unified diff 不应被拒绝: %v", err)
	}
	if len(targets) != 1 || targets[0] != "README.md" {
		t.Fatalf("预期仅提取 README.md，实际: %v", targets)
	}

	// 4. *** Move to: 出现在 @@ 之后仍必须拒绝
	badMoveAfterHunk := strings.Join([]string{
		"*** Begin Patch",
		"*** Update File: pkg/a.go",
		"@@ -1 +1 @@",
		"-a",
		"+b",
		"*** Move to: pkg/b.go",
		"*** End Patch",
		"",
	}, "\n")
	if _, err := extractTargetsFromApplyPatchStrict(map[string]any{"patch": badMoveAfterHunk}); err == nil {
		t.Fatalf("出现在 @@ 之后的 *** Move to: 必须被拒绝")
	}
}

func TestN05RejectsBareSessionIDWithoutTurnBinding(t *testing.T) {
	dir := t.TempDir()
	if err := exec.Command("git", "-C", dir, "init").Run(); err != nil {
		t.Fatal(err)
	}
	opts := NativeEventOptions{
		Host:    "cursor",
		RootDir: dir,
		WorkDir: dir,
	}
	subRes, err := ApplyNativeWorkflow(opts, NativeEvent{
		Kind:        NativeEventSubmit,
		SessionID:   "s-bare",
		TurnID:      "turn-1",
		Text:        "排查配置解析",
		TrustedUser: true,
	})
	if err != nil || subRes.Block {
		t.Fatalf("submit failed: err=%v dec=%+v", err, subRes)
	}

	commonDir := filepath.Join(dir, ".git")
	evidence := "现象与预期：报错\n问题位置和证据：cfg.go:1\n因果解释：空指针\n不确定项：无\n方案依据：加判空"
	if _, _, err := UpdateDiagnosisForWorkspace(commonDir, dir, "s-bare", DiagnosisConfirmed, evidence); err == nil {
		t.Fatalf("仅传裸 SessionID 未绑定请求轮次标识时必须拒绝更新诊断状态")
	}
	reqID := strings.TrimSuffix(filepath.Base(subRes.AdditionalContext), ".context.md")
	if _, st, err := UpdateDiagnosisForWorkspace(commonDir, dir, reqID, DiagnosisConfirmed, evidence); err != nil || st != DiagnosisConfirmed {
		t.Fatalf("传入轮次绑定 reqID (%s) 应成功更新诊断状态，实际 st=%s err=%v", reqID, st, err)
	}
}

func TestN07EmptyTurnLateResponseGuards(t *testing.T) {
	// 1. 非 Antigravity 宿主（如 cursor）即使无显式 TurnID 提交，空 TurnID 的回复也不得登记候选方案
	cursorDir := t.TempDir()
	if err := exec.Command("git", "-C", cursorDir, "init").Run(); err != nil {
		t.Fatal(err)
	}
	cursorOpts := NativeEventOptions{
		Host:    "cursor",
		RootDir: cursorDir,
		WorkDir: cursorDir,
	}
	cSub, err := ApplyNativeWorkflow(cursorOpts, NativeEvent{
		Kind:        NativeEventSubmit,
		SessionID:   "c-empty",
		Text:        "修改 a.go",
		TrustedUser: true,
	})
	if err != nil || cSub.Block {
		t.Fatal(err)
	}
	_, _ = ApplyNativeWorkflow(cursorOpts, NativeEvent{
		Kind:      NativeEventReadCompleted,
		SessionID: "c-empty",
		Action:    NativeActionRead,
		Targets:   []string{cSub.AdditionalContext},
		Success:   true,
	})
	_, _ = ApplyNativeWorkflow(cursorOpts, NativeEvent{
		Kind:      NativeEventResponseCompleted,
		SessionID: "c-empty",
		Text:      "```agate-plan\n{\"files\":[\"a.go\"],\"diagnosis\":\"not_applicable\"}\n```\n执行",
	})
	cStoreDir, _ := ResolveNativeStoreDir(cursorDir, "cursor", cursorDir, "")
	cSnap, _ := NewNativeStore(cStoreDir).LoadSnapshot("c-empty", "cursor", cursorDir)
	if cSnap.PlanCandidate != nil {
		t.Fatalf("非 Antigravity 宿主空 TurnID 回包不得登记候选方案: %+v", cSnap.PlanCandidate)
	}

	// 2. Antigravity 切入第二轮（无 invocationId）后，第一轮的迟到回包不得串入第二轮
	agDir := t.TempDir()
	trPath := filepath.Join(agDir, "tr.jsonl")
	trContent := `{"step_index":1,"source":"USER_EXPLICIT","type":"USER_INPUT","content":"第一轮"}
{"step_index":2,"source":"MODEL","type":"PLANNER_RESPONSE","content":"` + "```agate-plan\\n{\\\"files\\\":[\\\"old.txt\\\"],\\\"diagnosis\\\":\\\"not_applicable\\\"}\\n```\\n执行" + `"}
`
	if err := os.WriteFile(trPath, []byte(trContent), 0644); err != nil {
		t.Fatal(err)
	}
	agOpts := NativeEventOptions{
		Host:      "antigravity",
		RootDir:   agDir,
		WorkDir:   agDir,
		RecordDir: filepath.Join(agDir, "records"),
	}
	r1, err := HandleNativeEvent(NativeEventOptions{
		Host: "antigravity", EventName: "PreInvocation", RootDir: agDir, WorkDir: agDir, RecordDir: agOpts.RecordDir,
		Payload: []byte(`{"conversationId":"ag-cross","invocationNum":0,"lastUserInput":"第一轮"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = HandleNativeEvent(NativeEventOptions{
		Host: "antigravity", EventName: "PostToolUse", RootDir: agDir, WorkDir: agDir, RecordDir: agOpts.RecordDir,
		Payload: []byte(`{"conversationId":"ag-cross","toolCall":{"name":"read_file","args":{"Path":` + mustJSONString(extractExistingPathFromContext(r1.Decision.AdditionalContext)) + `}}}`),
	})
	_, _ = HandleNativeEvent(NativeEventOptions{
		Host: "antigravity", EventName: "PostInvocation", RootDir: agDir, WorkDir: agDir, RecordDir: agOpts.RecordDir,
		Payload: []byte(fmt.Sprintf(`{"conversationId":"ag-cross","initialNumSteps":10,"lastUserInput":"第一轮","transcriptPath":%q}`, trPath)),
	})

	// 切到第二轮（invocationNum=0，第二轮尚未产生 step>2 的模型回复）
	r2, err := HandleNativeEvent(NativeEventOptions{
		Host: "antigravity", EventName: "PreInvocation", RootDir: agDir, WorkDir: agDir, RecordDir: agOpts.RecordDir,
		Payload: []byte(`{"conversationId":"ag-cross","invocationNum":0,"lastUserInput":"第二轮"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = HandleNativeEvent(NativeEventOptions{
		Host: "antigravity", EventName: "PostToolUse", RootDir: agDir, WorkDir: agDir, RecordDir: agOpts.RecordDir,
		Payload: []byte(`{"conversationId":"ag-cross","toolCall":{"name":"read_file","args":{"Path":` + mustJSONString(extractExistingPathFromContext(r2.Decision.AdditionalContext)) + `}}}`),
	})
	// 第一轮的迟到 PostInvocation 仍带 initialNumSteps:10 / old step 2，不得归入第二轮
	_, _ = HandleNativeEvent(NativeEventOptions{
		Host: "antigravity", EventName: "PostInvocation", RootDir: agDir, WorkDir: agDir, RecordDir: agOpts.RecordDir,
		Payload: []byte(fmt.Sprintf(`{"conversationId":"ag-cross","initialNumSteps":10,"transcriptPath":%q}`, trPath)),
	})
	agStoreDir, _ := ResolveNativeStoreDir(agDir, "antigravity", agDir, agOpts.RecordDir)
	agSnap, _ := NewNativeStore(agStoreDir).LoadSnapshot("ag-cross", "antigravity", agDir)
	if agSnap.PlanCandidate != nil {
		t.Fatalf("第二轮尚未产生新步数回复前，不得把第一轮 step 2 迟到回包归入第二轮: %+v", agSnap.PlanCandidate)
	}

	// 3. 已确认并消费的轮次（Consumed=true）不得被空 TurnID 迟到回包覆盖或重置 Consumed
	_, _ = HandleNativeEvent(NativeEventOptions{
		Host: "antigravity", EventName: "PostInvocation", RootDir: agDir, WorkDir: agDir, RecordDir: agOpts.RecordDir,
		Payload: []byte(`{"conversationId":"ag-cross","lastUserInput":"第二轮","response":"` + "```agate-plan\\n{\\\"files\\\":[\\\"new.txt\\\"],\\\"diagnosis\\\":\\\"not_applicable\\\"}\\n```\\n执行" + `"}`),
	})
	_, _ = HandleNativeEvent(NativeEventOptions{
		Host: "antigravity", EventName: "PreInvocation", RootDir: agDir, WorkDir: agDir, RecordDir: agOpts.RecordDir,
		Payload: []byte(`{"conversationId":"ag-cross","invocationNum":0,"lastUserInput":"执行"}`),
	})
	_, _ = HandleNativeEvent(NativeEventOptions{
		Host: "antigravity", EventName: "PostInvocation", RootDir: agDir, WorkDir: agDir, RecordDir: agOpts.RecordDir,
		Payload: []byte(`{"conversationId":"ag-cross","response":"` + "```agate-plan\\n{\\\"files\\\":[\\\"hijack.txt\\\"],\\\"diagnosis\\\":\\\"not_applicable\\\"}\\n```" + `"}`),
	})
	agSnap, _ = NewNativeStore(agStoreDir).LoadSnapshot("ag-cross", "antigravity", agDir)
	if !agSnap.Consumed || !agSnap.PlanConfirmed || len(agSnap.ConfirmedFiles) != 1 || agSnap.ConfirmedFiles[0] != "new.txt" {
		t.Fatalf("已确认并消费轮次不得被空 TurnID 回包篡改: %+v", agSnap)
	}
}

func TestN07MultiHostTurnAttributionAndFirstLateReply(t *testing.T) {
	// 1. Windsurf 官方 execution_id 完整流转与跨 execution_id 拦截
	wsDir := t.TempDir()
	wsRec := filepath.Join(wsDir, "records")
	wsSubmit, err := HandleNativeEvent(NativeEventOptions{
		Host: "windsurf", EventName: "pre_user_prompt", RootDir: wsDir, WorkDir: wsDir, RecordDir: wsRec,
		Payload: []byte(`{"trajectory_id":"traj-1","execution_id":"exec-1","tool_info":{"user_prompt":"修改 app.go"}}`),
	})
	if err != nil || wsSubmit.Decision.Block {
		t.Fatalf("windsurf pre_user_prompt 失败: err=%v dec=%+v", err, wsSubmit.Decision)
	}
	wsCtx := ""
	if p := strings.TrimPrefix(wsSubmit.Stderr, "已为本次提交生成上下文信封: "); p != "" {
		wsStoreDir, _ := ResolveNativeStoreDir(wsDir, "windsurf", wsDir, wsRec)
		wsSnap, _ := NewNativeStore(wsStoreDir).LoadSnapshot("traj-1", "windsurf", wsDir)
		wsCtx = wsSnap.ContextPath
	}
	if _, err := HandleNativeEvent(NativeEventOptions{
		Host: "windsurf", EventName: "post_read_code", RootDir: wsDir, WorkDir: wsDir, RecordDir: wsRec,
		Payload: []byte(fmt.Sprintf(`{"trajectory_id":"traj-1","execution_id":"exec-1","tool_info":{"file_path":%q}}`, wsCtx)),
	}); err != nil {
		t.Fatalf("windsurf post_read_code 失败: %v", err)
	}
	// 迟到的旧 execution_id 不得登记方案
	_, _ = HandleNativeEvent(NativeEventOptions{
		Host: "windsurf", EventName: "post_cascade_response", RootDir: wsDir, WorkDir: wsDir, RecordDir: wsRec,
		Payload: []byte(`{"trajectory_id":"traj-1","execution_id":"exec-old","response":"` + "```agate-plan\\n{\\\"files\\\":[\\\"old.go\\\"],\\\"diagnosis\\\":\\\"not_applicable\\\"}\\n```\\n请回复执行" + `"}`),
	})
	wsStoreDir, _ := ResolveNativeStoreDir(wsDir, "windsurf", wsDir, wsRec)
	wsSnap, _ := NewNativeStore(wsStoreDir).LoadSnapshot("traj-1", "windsurf", wsDir)
	if wsSnap.PlanCandidate != nil {
		t.Fatalf("windsurf 跨 execution_id 旧回包不得登记候选: %+v", wsSnap.PlanCandidate)
	}
	// 当前 execution_id 正常登记方案
	_, _ = HandleNativeEvent(NativeEventOptions{
		Host: "windsurf", EventName: "post_cascade_response", RootDir: wsDir, WorkDir: wsDir, RecordDir: wsRec,
		Payload: []byte(`{"trajectory_id":"traj-1","execution_id":"exec-1","response":"` + "```agate-plan\\n{\\\"files\\\":[\\\"app.go\\\"],\\\"diagnosis\\\":\\\"not_applicable\\\"}\\n```\\n请回复执行" + `"}`),
	})
	wsSnap, _ = NewNativeStore(wsStoreDir).LoadSnapshot("traj-1", "windsurf", wsDir)
	if wsSnap.PlanCandidate == nil || len(wsSnap.PlanCandidate.Files) != 1 || wsSnap.PlanCandidate.Files[0] != "app.go" {
		t.Fatalf("windsurf 当前 execution_id 应成功登记候选: %+v", wsSnap.PlanCandidate)
	}

	// 2. Claude Code 官方不传 turn_id 时，Stop 必须能正常登记，且结合 transcript_path 拦截迟到回包
	clDir := t.TempDir()
	clRec := filepath.Join(clDir, "records")
	clTranscript := filepath.Join(clDir, "claude.jsonl")
	_ = os.WriteFile(clTranscript, []byte(`{"type":"user","message":{"role":"user","content":"第一轮"}}`+"\n"+
		`{"type":"assistant","message":{"role":"assistant","content":"`+"```agate-plan\\n{\\\"files\\\":[\\\"old.go\\\"],\\\"diagnosis\\\":\\\"not_applicable\\\"}\\n```\\n请回复执行"+`"}}`+"\n"), 0644)

	cSub1, err := HandleNativeEvent(NativeEventOptions{
		Host: "claude", EventName: "UserPromptSubmit", RootDir: clDir, WorkDir: clDir, RecordDir: clRec,
		Payload: []byte(fmt.Sprintf(`{"session_id":"cl-noturn","prompt":"第一轮","transcript_path":%q}`, clTranscript)),
	})
	if err != nil {
		t.Fatalf("claude 第一轮提交失败: %v", err)
	}
	_, _ = HandleNativeEvent(NativeEventOptions{
		Host: "claude", EventName: "PostToolUse", RootDir: clDir, WorkDir: clDir, RecordDir: clRec,
		Payload: []byte(fmt.Sprintf(`{"session_id":"cl-noturn","tool_name":"Read","tool_input":{"file_path":%q}}`, cSub1.Decision.AdditionalContext)),
	})
	// 模拟第一轮未等 Stop 就切入第二轮（先追加第二轮 user 行，使 transcript 行数推进到 3）
	_ = os.WriteFile(clTranscript, []byte(`{"type":"user","message":{"role":"user","content":"第一轮"}}`+"\n"+
		`{"type":"assistant","message":{"role":"assistant","content":"`+"```agate-plan\\n{\\\"files\\\":[\\\"old.go\\\"],\\\"diagnosis\\\":\\\"not_applicable\\\"}\\n```\\n请回复执行"+`"}}`+"\n"+
		`{"type":"user","message":{"role":"user","content":"第二轮"}}`+"\n"), 0644)
	cSub2, err := HandleNativeEvent(NativeEventOptions{
		Host: "claude", EventName: "UserPromptSubmit", RootDir: clDir, WorkDir: clDir, RecordDir: clRec,
		Payload: []byte(fmt.Sprintf(`{"session_id":"cl-noturn","prompt":"第二轮","transcript_path":%q}`, clTranscript)),
	})
	if err != nil {
		t.Fatalf("claude 第二轮提交失败: %v", err)
	}
	_, _ = HandleNativeEvent(NativeEventOptions{
		Host: "claude", EventName: "PostToolUse", RootDir: clDir, WorkDir: clDir, RecordDir: clRec,
		Payload: []byte(fmt.Sprintf(`{"session_id":"cl-noturn","tool_name":"Read","tool_input":{"file_path":%q}}`, cSub2.Decision.AdditionalContext)),
	})
	// 迟到的第一轮 Stop（仅带 last_assistant_message 且无新 assistant 步数）：必须被拒绝
	_, _ = HandleNativeEvent(NativeEventOptions{
		Host: "claude", EventName: "Stop", RootDir: clDir, WorkDir: clDir, RecordDir: clRec,
		Payload: []byte(`{"session_id":"cl-noturn","last_assistant_message":"` + "```agate-plan\\n{\\\"files\\\":[\\\"old.go\\\"],\\\"diagnosis\\\":\\\"not_applicable\\\"}\\n```\\n请回复执行" + `"}`),
	})
	clStoreDir, _ := ResolveNativeStoreDir(clDir, "claude", clDir, clRec)
	clSnap, _ := NewNativeStore(clStoreDir).LoadSnapshot("cl-noturn", "claude", clDir)
	if clSnap.PlanCandidate != nil {
		t.Fatalf("claude 切轮后缺失归属的迟到 Stop 不得登记旧方案: %+v", clSnap.PlanCandidate)
	}
	// 第二轮真实 Stop（transcript 已追加第 4 行 assistant 回复）应成功登记
	_ = os.WriteFile(clTranscript, []byte(`{"type":"user","message":{"role":"user","content":"第一轮"}}`+"\n"+
		`{"type":"assistant","message":{"role":"assistant","content":"`+"```agate-plan\\n{\\\"files\\\":[\\\"old.go\\\"],\\\"diagnosis\\\":\\\"not_applicable\\\"}\\n```\\n请回复执行"+`"}}`+"\n"+
		`{"type":"user","message":{"role":"user","content":"第二轮"}}`+"\n"+
		`{"type":"assistant","message":{"role":"assistant","content":"`+"```agate-plan\\n{\\\"files\\\":[\\\"new.go\\\"],\\\"diagnosis\\\":\\\"not_applicable\\\"}\\n```\\n请回复执行"+`"}}`+"\n"), 0644)
	_, _ = HandleNativeEvent(NativeEventOptions{
		Host: "claude", EventName: "Stop", RootDir: clDir, WorkDir: clDir, RecordDir: clRec,
		Payload: []byte(fmt.Sprintf(`{"session_id":"cl-noturn","transcript_path":%q}`, clTranscript)),
	})
	clSnap, _ = NewNativeStore(clStoreDir).LoadSnapshot("cl-noturn", "claude", clDir)
	if clSnap.PlanCandidate == nil || len(clSnap.PlanCandidate.Files) != 1 || clSnap.PlanCandidate.Files[0] != "new.go" {
		t.Fatalf("claude 第二轮官方 Stop 应成功登记候选方案: %+v", clSnap.PlanCandidate)
	}

	// 3. Antigravity 第 1 轮从未收到 PostInvocation 就切第 2 轮，首次迟到前轮回复不得混入第 2 轮
	agDir := t.TempDir()
	agRec := filepath.Join(agDir, "records")
	_, _ = HandleNativeEvent(NativeEventOptions{
		Host: "antigravity", EventName: "PreInvocation", RootDir: agDir, WorkDir: agDir, RecordDir: agRec,
		Payload: []byte(`{"conversationId":"ag-first-late","invocationNum":0,"lastUserInput":"任务A"}`),
	})
	r2, _ := HandleNativeEvent(NativeEventOptions{
		Host: "antigravity", EventName: "PreInvocation", RootDir: agDir, WorkDir: agDir, RecordDir: agRec,
		Payload: []byte(`{"conversationId":"ag-first-late","invocationNum":0,"lastUserInput":"任务B"}`),
	})
	_, _ = HandleNativeEvent(NativeEventOptions{
		Host: "antigravity", EventName: "PostToolUse", RootDir: agDir, WorkDir: agDir, RecordDir: agRec,
		Payload: []byte(`{"conversationId":"ag-first-late","toolCall":{"name":"read_file","args":{"Path":` + mustJSONString(extractExistingPathFromContext(r2.Decision.AdditionalContext)) + `}}}`),
	})
	// 第一轮首次迟到的 PostInvocation（仅带 response，无 lastUserInput 与新步数）必须被拒
	_, _ = HandleNativeEvent(NativeEventOptions{
		Host: "antigravity", EventName: "PostInvocation", RootDir: agDir, WorkDir: agDir, RecordDir: agRec,
		Payload: []byte(`{"conversationId":"ag-first-late","response":"` + "```agate-plan\\n{\\\"files\\\":[\\\"evil.go\\\"],\\\"diagnosis\\\":\\\"not_applicable\\\"}\\n```\\n请回复执行" + `"}`),
	})
	agStoreDir, _ := ResolveNativeStoreDir(agDir, "antigravity", agDir, agRec)
	agSnap, _ := NewNativeStore(agStoreDir).LoadSnapshot("ag-first-late", "antigravity", agDir)
	if agSnap.PlanCandidate != nil {
		t.Fatalf("Antigravity 首次迟到的无归属前轮回包不得登记进第 2 轮: %+v", agSnap.PlanCandidate)
	}
}

func TestN03CodexIndentedHeadersHeredocAndQuotedUnifiedDiff(t *testing.T) {
	// 1. 前导空白的合法文件头（Delete / End of File / Add 后）必须进入目标集
	indented := strings.Join([]string{
		"*** Begin Patch",
		"*** Delete File: pkg/del.go",
		"  *** Update File: pkg/secret.go",
		"@@ -1 +1 @@",
		"-a",
		"+b",
		"*** End of File",
		"\t*** Add File: pkg/added.go",
		"+hello",
		"*** End Patch",
	}, "\n")
	targets, err := extractTargetsFromApplyPatchStrict(map[string]any{"patch": indented})
	if err != nil {
		t.Fatalf("合法带缩进文件头的 apply_patch 不应报错: %v", err)
	}
	want := map[string]bool{"pkg/del.go": true, "pkg/secret.go": true, "pkg/added.go": true}
	for _, p := range targets {
		delete(want, p)
	}
	if len(want) != 0 {
		t.Fatalf("带缩进文件头漏提目标路径: %v (实际 %v)", want, targets)
	}

	// 2. Shell heredoc 包裹的 apply_patch
	heredoc := "apply_patch <<'EOF'\n*** Begin Patch\n*** Update File: pkg/h.go\n*** Move to: pkg/h2.go\n@@ -1 +1 @@\n-1\n+2\n*** End Patch\nEOF\n"
	hTargets, err := extractTargetsFromApplyPatchStrict(map[string]any{"command": heredoc})
	if err != nil {
		t.Fatalf("heredoc apply_patch 解析失败: %v", err)
	}
	if len(hTargets) != 2 || hTargets[0] != "pkg/h.go" || hTargets[1] != "pkg/h2.go" {
		t.Fatalf("heredoc 目标不匹配: %v", hTargets)
	}

	// 3. 省略 @@ 的首 chunk 变更行之后出现 *** Move to: 必须被拒绝
	moveAfterBody := "*** Begin Patch\n*** Update File: pkg/a.go\n-old\n+new\n*** Move to: pkg/b.go\n*** End Patch\n"
	if _, err := extractTargetsFromApplyPatchStrict(map[string]any{"patch": moveAfterBody}); err == nil {
		t.Fatalf("变更行之后出现的 *** Move to: 必须被拒绝")
	}

	// 4. 带引号 diff --git 与无 a/ 前缀 --- 及 hunk 内伪装头（hunk 内行不计入头部）
	quotedDiff := strings.Join([]string{
		`diff --git "a/dir space/a.go" "b/dir space/b.go"`,
		`--- "a/dir space/a.go"` + "\t2026-12-04",
		`+++ "b/dir space/b.go"` + "\t2026-12-04",
		`@@ -1,1 +1,1 @@`,
		`-old`,
		`+new`,
		`--- plain/no_prefix.go`,
		`+++ plain/no_prefix.go`,
		`@@ -1 +1 @@`,
		`-x`,
		`+y`,
	}, "\n")
	qTargets, err := extractTargetsFromApplyPatchStrict(map[string]any{"diff": quotedDiff})
	if err != nil {
		t.Fatalf("quoted unified diff 解析失败: %v", err)
	}
	wantQ := map[string]bool{"dir space/a.go": true, "dir space/b.go": true, "plain/no_prefix.go": true}
	for _, p := range qTargets {
		delete(wantQ, p)
	}
	if len(wantQ) != 0 {
		t.Fatalf("quoted/无前缀 unified diff 漏提路径: %v (实际 %v)", wantQ, qTargets)
	}
}
