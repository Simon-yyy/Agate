package agent

import (
	"testing"
	"time"
)

func TestSessionMissingSourceRejectedAndTermProgramExactPriority(t *testing.T) {
	now := time.Unix(1700000000, 0)
	// 1. 缺省 src 字段的 AGATE_SESSION_CONTEXT 必须被拒绝
	env := map[string]string{
		"AGATE_SESSION_CONTEXT": "v=1;runner=codex;exp=1700001000",
	}
	sc, evs, warnings := InspectSessionContext(func(k string) string { return env[k] }, now)
	if sc != nil || len(evs) > 0 || len(warnings) == 0 {
		t.Fatalf("缺省 src 字段的会话声明必须被拒绝，实际 sc=%+v evs=%v", sc, evs)
	}

	// 2. TERM_PROGRAM=antigravity-cli 精确匹配 antigravity-cli，不应被 antigravity 子串误报歧义
	ctx := InspectContextFull(func(string) string { return "" }, "antigravity-cli", "", nil, &mockProcessInspector{}, now)
	if ctx.EditorStatus != StatusKnown || ctx.Editor != string(AntigravityCLI) {
		t.Fatalf("antigravity-cli 精确匹配不应报歧义，实际 status=%s editor=%s warnings=%v", ctx.EditorStatus, ctx.Editor, ctx.Warnings)
	}
}
