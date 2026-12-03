package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agate/pkg/agent"
)

func TestWorkspaceW01ProtectsUserCreatedAndUserEditedFiles(t *testing.T) {
	dir := t.TempDir()
	profiles := agent.BuiltinProfiles()

	plan, err := BuildViewPlan(dir, []string{"cursor"}, profiles)
	if err != nil {
		t.Fatalf("BuildViewPlan 失败: %v", err)
	}
	if len(plan.Views) != 1 {
		t.Fatalf("预期 1 个视图项，实际 %d", len(plan.Views))
	}
	targetFile := plan.Views[0].WorkspacePath

	// Case 1: Pre-existing unmanaged user .code-workspace must NOT be overwritten
	if err := os.MkdirAll(filepath.Dir(targetFile), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetFile, []byte(`{"folders":[{"path":"."}],"custom":true}`), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyViewPlan(plan); err == nil {
		t.Fatalf("存在用户自建 .code-workspace 时 ApplyViewPlan 应返回冲突错误")
	}
	if _, err := RestoreViews(dir, []string{"cursor"}); err == nil {
		t.Fatalf("存在用户自建 .code-workspace 时 RestoreViews 应拒绝删除")
	}
	if _, err := os.Stat(targetFile); err != nil {
		t.Fatalf("用户自建 .code-workspace 不应被删除: %v", err)
	}

	// Case 2: Clean up user file, apply managed view, then manually edit -> RestoreViews must protect it
	if err := os.Remove(targetFile); err != nil {
		t.Fatal(err)
	}
	written, err := ApplyViewPlan(plan)
	if err != nil || len(written) != 1 {
		t.Fatalf("全新生成托管视图应成功，written=%v err=%v", written, err)
	}

	// Tamper with managed file (top-level userEdited key + folders[].name custom field)
	raw, err := os.ReadFile(targetFile)
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(raw), `"folders"`, `"userEdited": true, "folders"`, 1)
	if err := os.WriteFile(targetFile, []byte(edited), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreViews(dir, []string{"cursor"}); err == nil {
		t.Fatalf("用户手动编辑过的托管 .code-workspace 在 RestoreViews 时应拒绝删除")
	}
	editedFolder := strings.Replace(string(raw), `"path": "../.."`, `"name": "Custom Root", "path": "../.."`, 1)
	if err := os.WriteFile(targetFile, []byte(editedFolder), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyViewPlan(plan); err == nil {
		t.Fatalf("用户扩展 folders[].name 后 ApplyViewPlan 应检测到冲突并拒绝覆盖")
	}
	if _, err := RestoreViews(dir, []string{"cursor"}); err == nil {
		t.Fatalf("用户扩展 folders[].name 后 RestoreViews 应拒绝删除")
	}
	if _, err := os.Stat(targetFile); err != nil {
		t.Fatalf("修改 folders[] 后的文件应保留: %v", err)
	}

	// Case 3: Freshly re-applied untouched managed file CAN be restored cleanly
	if err := os.Remove(targetFile); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyViewPlan(plan); err != nil {
		t.Fatalf("重生成托管视图失败: %v", err)
	}
	removed, err := RestoreViews(dir, []string{"cursor"})
	if err != nil || len(removed) != 1 {
		t.Fatalf("未篡改的托管视图 RestoreViews 应成功清理: removed=%v err=%v", removed, err)
	}
	if _, err := os.Stat(targetFile); !os.IsNotExist(err) {
		t.Fatalf("未篡改的托管视图应已被清理，stat err=%v", err)
	}
}

func TestWorkspaceW02CoversAllBuiltinToolsAndExcludesCLIFromView(t *testing.T) {
	dir := t.TempDir()
	profiles := agent.BuiltinProfiles()

	plan, err := BuildViewPlan(dir, []string{"cursor"}, profiles)
	if err != nil {
		t.Fatalf("BuildViewPlan(cursor) 失败: %v", err)
	}
	joinedHidden := strings.Join(plan.Views[0].HiddenPaths, "\n")
	for _, expected := range []string{".trae", ".kiro", ".cline/rules/agate.md", ".github/copilot-instructions.md", ".gemini", "GEMINI.md"} {
		if !strings.Contains(joinedHidden, expected) {
			t.Fatalf("Cursor 视图 HiddenPaths 缺少内置工具规则路径 %q:\n%s", expected, joinedHidden)
		}
	}

	// CLI tools must remain unsupported for .code-workspace generation
	for _, cliTarget := range []string{"codex", "claude", "opencode", "qwen-code", "antigravity-cli", "gemini-cli"} {
		if SupportsWorkspaceView(cliTarget) {
			t.Fatalf("CLI 工具 %s 不应支持 .code-workspace 视图生成", cliTarget)
		}
	}
	for _, ideTarget := range []string{"cursor", "windsurf", "vscode", "trae", "kiro", "antigravity", "cline"} {
		if !SupportsWorkspaceView(ideTarget) {
			t.Fatalf("IDE 工具 %s 应支持 .code-workspace 视图生成", ideTarget)
		}
	}

	// Check `all` target builds views without crashing and marks all IDE paths
	allPlan, err := BuildViewPlan(dir, []string{"all"}, profiles)
	if err != nil {
		t.Fatalf("BuildViewPlan(all) 失败: %v", err)
	}
	if len(allPlan.Views) < 5 {
		t.Fatalf("all 目标预期覆盖所有视图，实际 %d", len(allPlan.Views))
	}
}
