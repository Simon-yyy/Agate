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

func TestReviewNativeWorktreeAndRelativePaths(t *testing.T) {
	root := t.TempDir()
	if err := exec.Command("git", "-C", root, "init").Run(); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "src")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	send := func(dir string, e NativeEvent) NativeDecision {
		t.Helper()
		e.SessionID = "workspace"
		e.ClaimedRoots = []string{root}
		d, err := ApplyNativeWorkflow(NativeEventOptions{Host: "cursor", WorkDir: dir}, e)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := send(root, NativeEvent{Kind: NativeEventSubmit, TurnID: "request", Text: "新功能", TrustedUser: true})
	key := strings.TrimSuffix(filepath.Base(d.AdditionalContext), ".context.md")
	if _, _, err := UpdateDiagnosisForWorkspace(filepath.Join(root, ".git"), sub, key, DiagnosisNotApplicable, ""); err != nil {
		t.Fatal(err)
	}
	send(sub, NativeEvent{Kind: NativeEventReadCompleted, TurnID: "request", Targets: []string{d.AdditionalContext}, Success: true})
	send(root, NativeEvent{Kind: NativeEventResponseCompleted, TurnID: "request", Text: reviewPlan("src/a.go")})
	d = send(sub, NativeEvent{Kind: NativeEventSubmit, TurnID: "confirm", Text: "执行", TrustedUser: true})
	send(root, NativeEvent{Kind: NativeEventReadCompleted, TurnID: "confirm", Success: true, Targets: []string{d.AdditionalContext}})
	edit := NativeEvent{Kind: NativeEventBeforeTool, TurnID: "confirm", Action: NativeActionEdit, Targets: []string{"a.go"}}
	if send(sub, edit).Block || !send(root, edit).Block {
		t.Fatal("相对路径应按调用目录解释，方案文件按物理根目录解释")
	}
}

func TestReviewMapFallback(t *testing.T) {
	legacy := "# 项目模块地图\n### 模块 (pkg/demo/)\n正文"
	for _, tc := range []struct {
		name, mapData, agents string
		want                  int
	}{
		{"未接入", "", "", 0}, {"旧地图", "", legacy, 1}, {"规则", "", "# Codex\n### 规则 (pkg/demo/)\n正文", 0},
		{"空地图", " ", legacy, 0}, {"删除新地图", "", legacy + "\n<!-- agate:codex-rules:start -->", 0},
		{"现有地图", legacy, "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, data := range map[string]string{"AGENTS.md": tc.agents, "MAP.md": tc.mapData} {
				if data != "" {
					if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			if excerpts := extractMapExcerpts(dir, []string{"pkg/demo"}, nil); len(excerpts) != tc.want {
				t.Fatalf("地图切片错误：%v", excerpts)
			}
		})
	}
}

func reviewPlan(file string) string {
	return fmt.Sprintf("方案\n```agate-plan\n{\"diagnosis\":\"not_applicable\",\"files\":[%q]}\n```\n请回复‘执行’", file)
}

func reviewSession(t *testing.T, host string) (NativeEventOptions, func(NativeEvent) NativeDecision, func() NativeSnapshot) {
	t.Helper()
	dir := t.TempDir()
	opts := NativeEventOptions{Host: host, RootDir: dir, WorkDir: dir, RecordDir: t.TempDir()}
	send := func(e NativeEvent) NativeDecision {
		t.Helper()
		e.SessionID = "review"
		d, err := ApplyNativeWorkflow(opts, e)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	load := func() NativeSnapshot {
		t.Helper()
		storeDir, err := ResolveNativeStoreDir(dir, host, dir, opts.RecordDir)
		if err != nil {
			t.Fatal(err)
		}
		s, err := NewNativeStore(storeDir).LoadSnapshot("review", host, dir)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	return opts, send, load
}

func TestReviewConfirmationReplay(t *testing.T) {
	for _, id := range []string{"event", "turn", "both"} {
		t.Run(id, func(t *testing.T) {
			_, send, load := reviewSession(t, "cursor")
			plan := func(turn string) {
				d := send(NativeEvent{Kind: NativeEventSubmit, TurnID: turn, Text: "改" + turn, TrustedUser: true})
				send(NativeEvent{Kind: NativeEventReadCompleted, TurnID: turn, Targets: []string{d.AdditionalContext}, Success: true})
				send(NativeEvent{Kind: NativeEventResponseCompleted, TurnID: turn, Text: reviewPlan(turn + ".go")})
			}
			plan("A")
			confirm := NativeEvent{Kind: NativeEventSubmit, Text: "执行", TrustedUser: true}
			if id != "event" {
				confirm.TurnID = "T"
			}
			if id != "turn" {
				confirm.EventID = "E"
			}
			initial := send(confirm)
			if !load().PlanConfirmed || send(confirm).AdditionalContext != initial.AdditionalContext {
				t.Fatal("第一次确认或紧邻重试失败")
			}
			plan("B")
			send(confirm)
			if s := load(); s.PlanConfirmed || s.ActiveTurnID != "B" || s.PlanCandidate == nil || s.PlanCandidate.Files[0] != "B.go" {
				t.Fatal("旧确认重投改变了新方案")
			}
			send(NativeEvent{Kind: NativeEventSubmit, TurnID: "T2", EventID: "E2", Text: "执行", TrustedUser: true})
			if s := load(); !s.PlanConfirmed || s.ConfirmedFiles[0] != "B.go" {
				t.Fatal("新方案的独立确认失败")
			}
		})
	}
}

func TestReviewResponseOrder(t *testing.T) {
	_, send, load := reviewSession(t, "antigravity")
	d := send(NativeEvent{Kind: NativeEventSubmit, Text: "新功能", TrustedUser: true})
	send(NativeEvent{Kind: NativeEventReadCompleted, Targets: []string{d.AdditionalContext}, Success: true})
	respond := func(i int, text string) {
		send(NativeEvent{Kind: NativeEventResponseCompleted, Text: text, StepIndex: i, HasStepBound: true})
	}
	respond(8, reviewPlan("new.go"))
	respond(6, reviewPlan("old.go"))
	respond(8, reviewPlan("duplicate.go"))
	respond(9, "")
	if s := load(); s.PlanCandidate == nil || s.PlanCandidate.Files[0] != "new.go" {
		t.Fatal("迟到、重复或空消息覆盖了新方案")
	}
	respond(10, "撤回方案")
	respond(8, reviewPlan("old.go"))
	if load().PlanCandidate != nil {
		t.Fatal("撤回后旧方案再次生效")
	}
}

func TestReviewClaudeEvidenceAndNotebook(t *testing.T) {
	opts, send, load := reviewSession(t, "claude")
	path := filepath.Join(opts.RootDir, "messages.jsonl")
	write := func(content string) {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	decode := func(event string, fields map[string]any) NativeEvent {
		fields["session_id"] = "review"
		b, _ := json.Marshal(fields)
		ev, err := (&ClaudeAdapter{}).Decode(event, b)
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}
	notebook := func(file string) NativeDecision {
		e := decode("PreToolUse", map[string]any{"tool_name": "NotebookEdit", "tool_input": map[string]any{"notebook_path": file, "file_path": "demo.ipynb"}})
		return send(e)
	}
	if !notebook("demo.ipynb").Block {
		t.Error("未确认的 NotebookEdit 被放行")
	}
	prefix := "{\"type\":\"user\",\"content\":\"修改笔记\"}\n"
	write(prefix)
	d := send(decode("UserPromptSubmit", map[string]any{"prompt": "修改笔记", "transcript_path": path}))
	send(NativeEvent{Kind: NativeEventReadCompleted, Targets: []string{d.AdditionalContext}, Success: true})
	b, _ := json.Marshal(map[string]string{"type": "assistant", "content": reviewPlan("demo.ipynb")})
	write(prefix + string(b) + "\n")
	for _, fields := range []map[string]any{
		{"last_assistant_message": reviewPlan("old.go")},
		{"last_assistant_message": reviewPlan("old.go"), "transcript_path": path},
	} {
		send(decode("Stop", fields))
		if load().PlanCandidate != nil {
			t.Fatal("无归属的 Claude 正文登记成了方案")
		}
	}
	send(decode("Stop", map[string]any{"transcript_path": path}))
	if load().PlanCandidate == nil {
		t.Fatal("有同源证据的回复未登记")
	}
	confirm := func() NativeDecision {
		return send(decode("UserPromptSubmit", map[string]any{"prompt": "执行", "transcript_path": path}))
	}
	okLine := "{\"type\":\"user\",\"content\":\"执行\"}\n"
	thread := prefix + string(b) + "\n" + okLine
	write(thread)
	d = confirm()
	send(NativeEvent{Kind: NativeEventReadCompleted, Targets: []string{d.AdditionalContext}, Success: true})
	if notebook("demo.ipynb").Block || !notebook("other.ipynb").Block || !notebook("").Block {
		t.Fatal("笔记本精确路径授权失败")
	}
	if send(decode("PreToolUse", map[string]any{"tool_name": "MCP"})).Block {
		t.Fatal("普通非编辑工具被拦截")
	}
	thread += prefix
	write(thread)
	d = send(decode("UserPromptSubmit", map[string]any{"prompt": "修改笔记", "transcript_path": path}))
	send(NativeEvent{Kind: NativeEventReadCompleted, Targets: []string{d.AdditionalContext}, Success: true})
	thread += strings.Replace(string(b), "demo.ipynb", "new.ipynb", 1) + "\n"
	write(thread)
	send(decode("Stop", map[string]any{"transcript_path": path}))
	confirm()
	if s := load(); s.PlanConfirmed || s.PlanCandidate == nil || s.PlanCandidate.Files[0] != "new.ipynb" {
		t.Fatal("不能将最新对话总行数当作新的用户确认")
	}
	write(thread + okLine)
	confirm()
	if !load().PlanConfirmed {
		t.Fatal("独立的新确认应当生效")
	}
}

func TestReviewDiagnosisFields(t *testing.T) {
	valid := "现象与预期：读取报错。位置与证据：foo.go:20。原因：直接访问空指针。不确定项：无。依据：为读取增加判空。"
	plan := strings.Replace(reviewPlan("foo.go"), "not_applicable", "confirmed", 1)
	if ParseNativePlan(valid+"\n"+plan, t.TempDir()) == nil {
		t.Fatal("完整诊断不应被拒绝")
	}
	for _, text := range []string{
		"现象 原因 待验证\n" + plan,
		"现象：。位置与证据：。原因：。不确定项：。依据：。\n" + plan,
		"```text\n" + valid + "\n```\n" + plan,
		strings.Replace(valid, "直接访问空指针", "可能是环境变量缺失", 1) + "\n" + plan,
		strings.Replace(valid, "foo.go:20", "请执行", 1) + "\n" + plan,
		valid + "\n" + strings.Replace(plan, "请回复‘执行’", "请勿执行", 1),
		valid + "\n" + strings.Replace(plan, "请回复‘执行’", "不要回复‘执行’", 1),
	} {
		if ParseNativePlan(text, t.TempDir()) != nil {
			t.Errorf("无效诊断或确认提示被接受：%s", text)
		}
	}
}

func TestLegacyApprovalRequiresNewPlan(t *testing.T) {
	opts, send, load := reviewSession(t, "cursor")
	plan := func(turn string) {
		d := send(NativeEvent{Kind: NativeEventSubmit, TurnID: turn, Text: "修改 " + turn, TrustedUser: true})
		send(NativeEvent{Kind: NativeEventReadCompleted, TurnID: turn, Targets: []string{d.AdditionalContext}, Success: true})
		send(NativeEvent{Kind: NativeEventResponseCompleted, TurnID: turn, Text: reviewPlan("demo.go")})
	}
	plan("a")
	confirm := NativeEvent{Kind: NativeEventSubmit, TurnID: "old", EventID: "event-old", Text: "执行", TrustedUser: true}
	send(confirm)
	snap := load()
	if !snap.validApproval() {
		t.Fatal("未建立初始批准")
	}
	snap.ApprovalDigest = ""
	snap.ConfirmationHistory = nil
	dir, err := ResolveNativeStoreDir(opts.RootDir, opts.Host, opts.RootDir, opts.RecordDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := NewNativeStore(dir).SaveSnapshot(snap); err != nil {
		t.Fatal(err)
	}
	edit := NativeEvent{Kind: NativeEventBeforeTool, Action: NativeActionEdit, Targets: []string{"demo.go"}}
	rejected := NativeEvent{Kind: NativeEventSubmit, TurnID: "rejected", EventID: "rejected-id", Text: "执行", TrustedUser: true}
	for _, e := range []NativeEvent{edit, rejected} {
		d := send(e)
		if !d.Block || !strings.Contains(d.Reason, "旧版") || !strings.Contains(d.Reason, "重新") {
			t.Fatalf("缺失摘要须明确提示重新登记方案 %+v", d)
		}
	}
	if d := send(NativeEvent{Kind: NativeEventBeforeTool}); d.Block {
		t.Fatal("旧批准不能影响普通工具")
	}
	plan("b")
	if d := send(confirm); !d.Block || load().PlanConfirmed {
		t.Fatal("旧批准不得授权新方案")
	}
	if d := send(rejected); !d.Block || load().PlanConfirmed {
		t.Fatal("旧会话已拒绝的确认重投时不能授权新方案")
	}
	confirm.TurnID, confirm.EventID = "new", "event-new"
	d := send(confirm)
	send(NativeEvent{Kind: NativeEventReadCompleted, TurnID: "new", Targets: []string{d.AdditionalContext}, Success: true})
	if !load().PlanConfirmed {
		t.Fatal("重新登记与独立确认后应恢复工作")
	}
	if d := send(edit); d.Block {
		t.Fatalf("新确认失败 %+v", d)
	}
}

func TestLegacyStepOnlyApprovalCannotReplay(t *testing.T) {
	opts, send, load := reviewSession(t, "antigravity")
	plan := func(turn string) {
		d := send(NativeEvent{Kind: NativeEventSubmit, TurnID: turn, Text: "调整 " + turn, TrustedUser: true})
		send(NativeEvent{Kind: NativeEventReadCompleted, TurnID: turn, Targets: []string{d.AdditionalContext}, Success: true})
		send(NativeEvent{Kind: NativeEventResponseCompleted, TurnID: turn, Text: reviewPlan("demo.go")})
	}
	plan("a")
	confirm := NativeEvent{Kind: NativeEventSubmit, HasStepBound: true, StepIndex: 8, Text: "执行", TrustedUser: true}
	send(confirm)
	snap := load()
	if !snap.validApproval() || snap.MinResponseStep != 8 {
		t.Fatal("缺少旧版步数确认夹具")
	}
	snap.ApprovalDigest = ""
	snap.ConfirmationHistory = nil
	dir, err := ResolveNativeStoreDir(opts.RootDir, opts.Host, opts.RootDir, opts.RecordDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := NewNativeStore(dir).SaveSnapshot(snap); err != nil {
		t.Fatal(err)
	}
	plan("b")
	if d := send(confirm); !d.Block || load().PlanConfirmed {
		t.Fatal("旧步数不得授权新方案")
	}
	confirm.StepIndex = 9
	if d := send(confirm); d.Block || !load().PlanConfirmed {
		t.Fatal("新步数应能独立确认")
	}
}
