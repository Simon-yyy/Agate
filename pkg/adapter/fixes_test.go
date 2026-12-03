package adapter

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agate/pkg/agent"
)

func TestRequireModeRejectsDivergedTrackedAndRollbackIgnoresPathPrefix(t *testing.T) {
	orig := resolveHookInvocation
	t.Cleanup(func() { resolveHookInvocation = orig })
	resolveHookInvocation = func() hookInvocation {
		return hookInvocation{Prefix: `C:\old\agate.exe`, Diverged: true}
	}
	restore := agent.TestingAcceptNativeHookVersion(agent.Cursor, "1.2.3")
	defer restore()

	dir, err := os.MkdirTemp("", "agate-adapter-n06-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	gitCmd(t, dir, "init")
	_ = os.MkdirAll(filepath.Join(dir, ".cursor"), 0755)
	hookPath := filepath.Join(dir, ".cursor", "hooks.json")
	_ = os.WriteFile(hookPath, []byte(`{"version":1,"hooks":{}}`), 0644)
	gitCmd(t, dir, "add", "--", ".cursor/hooks.json")

	rt := agent.NativeRuntime{Host: agent.Cursor, ClientVer: "1.2.3", SupportsHook: true, WorkDir: dir}
	if _, err := PlanNativeHooksWithOptions(dir, agent.Cursor, rt, agent.NativeModeRequire, true); err == nil {
		t.Fatalf("--native-hooks=require 在 diverged+tracked 时必须返回错误而非 Skipped")
	}

	// 换到未跟踪路径，用旧前缀写入，再把当前前缀改掉，验证 status 和 rollback 仍可识别并精准计数
	dir2 := t.TempDir()
	plan, err := PlanNativeHooks(dir2, agent.Cursor, agent.NativeRuntime{Host: agent.Cursor, ClientVer: "1.2.3", SupportsHook: true, WorkDir: dir2}, agent.NativeModeAuto)
	if err != nil || plan.Skipped {
		t.Fatalf("生成计划失败: err=%v plan=%+v", err, plan)
	}
	if err := ExecuteNativeHookPlan(plan); err != nil {
		t.Fatal(err)
	}

	// 模拟环境 PATH 变更
	resolveHookInvocation = func() hookInvocation {
		return hookInvocation{Prefix: "agate", Diverged: false}
	}
	st := statusFor(t, dir2, agent.Cursor)
	if !st.HasAgate {
		t.Fatalf("PATH 变化后 ListNativeHookStatus 仍应识别旧托管条目: %+v", st)
	}
	removed, err := RollbackNativeHooksCount(dir2, agent.Cursor)
	if err != nil || removed != 4 {
		t.Fatalf("PATH 变化后回退应移除 4 条受管条目，实际 removed=%d err=%v", removed, err)
	}
	removedZero, err := RollbackNativeHooksCount(dir2, agent.Cursor)
	if err != nil || removedZero != 0 {
		t.Fatalf("再次回退应明确返回 0 项，实际 removed=%d err=%v", removedZero, err)
	}
	data, _ := os.ReadFile(filepath.Join(dir2, ".cursor", "hooks.json"))
	if strings.Contains(string(data), "agateManaged") {
		t.Fatalf("回退后不应残留托管条目: %s", data)
	}
}
