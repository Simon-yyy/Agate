package relay

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func prepareReview(t *testing.T, next string) (string, *TaskManifest, string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "empty.gitconfig"))
	t.Setenv("AGATE_GLOBAL_CONFIG", filepath.Join(t.TempDir(), "policy.toml"))
	initGitRepo(t, dir)
	if _, _, err := ClaimTaskWithRole(dir, "tester", RoleTest, false); err != nil {
		t.Fatal(err)
	}
	_, report, err := HandoverTask(HandoverOptions{
		RootDir: dir, CurrentAgent: "tester", CurrentRole: RoleTest, NextAgent: "reviewer", NextRole: next,
		TestPassed: true, TestExecuted: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := ResumeTaskWithRole(dir, "reviewer", next)
	if err != nil {
		t.Fatal(err)
	}
	return dir, resumed.Manifest, report
}

func TestSkipNonOpsDoesNotClaimReuse(t *testing.T) {
	for _, role := range []string{RoleDev, RoleTest} {
		dir, _, _ := prepareReview(t, role)
		m, path, err := DoneTask(HandoverOptions{RootDir: dir, CurrentAgent: "reviewer", CurrentRole: role, SkipVerify: true})
		if err != nil {
			t.Fatal(err)
		}
		html, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if m.VerifyMode != "skipped" || parseEvidenceMetaFromHTML(string(html))["verify_mode"] != "skipped" {
			t.Errorf("角色 %s 未执行凭据校验时应标为 skipped，实际 %s", role, m.VerifyMode)
		}
	}
}

func TestOpsReceiptValidity(t *testing.T) {
	dir, board, path := prepareReview(t, RoleOps)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	ev := parseEvidenceMetaFromHTML(string(raw))
	if ev["overall_status"] != "PASS" || ev["diff_status"] != "passed" || len(ev["policy_digest"]) != 64 || ev["schema_version"] == "" || ev["tool_version"] == "" {
		t.Error("验收凭据元数据不完整")
	}
	binding, err := currentBinding(dir, HandoverOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := binding.verifyOpsReusableReceipt(dir, board); err != nil {
		t.Fatal(err)
	}
	legacy := strings.Replace(string(raw), "schema_version="+ev["schema_version"]+";", "", 1)
	if err := os.WriteFile(path, []byte(legacy), 0644); err != nil {
		t.Fatal(err)
	}
	board.ReceiptDigest, err = fileSHA256(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := binding.verifyOpsReusableReceipt(dir, board); err == nil {
		t.Error("无版本历史报告不得作为复用凭据")
	}
	for _, key := range []string{"schema_version", "overall_status", "diff_status", "policy_digest", "tool_version", "verify_mode"} {
		changed := strings.Replace(string(raw), key+"="+ev[key], key+"=invalid", 1)
		if err := os.WriteFile(path, []byte(changed), 0644); err != nil {
			t.Fatal(err)
		}
		board.ReceiptDigest, err = fileSHA256(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := binding.verifyOpsReusableReceipt(dir, board); err == nil {
			t.Errorf("不应允许复用 %s 不匹配的凭据", key)
		}
	}
	if err := os.WriteFile(path, raw, 0644); err != nil {
		t.Fatal(err)
	}
	board.ReceiptDigest, err = fileSHA256(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(os.Getenv("AGATE_GLOBAL_CONFIG"), []byte("[verify]\ncommand = \"echo policy-change\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := PreflightDone(HandoverOptions{RootDir: dir, CurrentAgent: "reviewer", CurrentRole: RoleOps, SkipVerify: true}); err == nil {
		t.Fatal("外部验证策略已变更，须重新验证")
	}
}

func TestWorkspaceDigestRetainsIgnoredInputs(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "empty.gitconfig"))
	initGitRepo(t, dir)
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("target/\nnode_modules/\n*.go\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"target/report.xml", "node_modules/pkg/lib.js", "untracked.go"} {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		before := ComputeWorkspaceDigest(dir)
		if err := os.WriteFile(file, []byte("input"), 0644); err != nil {
			t.Fatal(err)
		}
		if ComputeWorkspaceDigest(dir) == before {
			t.Errorf("忽略规则不能证明文件不参与测试输入 %s", name)
		}
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		if ComputeWorkspaceDigest(dir) != before {
			t.Errorf("已清理临时输出不应造成快照变化 %s", name)
		}
	}
}

func TestNonGitReceiptCannotClaimFullVerification(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AGATE_GLOBAL_CONFIG", filepath.Join(t.TempDir(), "empty.toml"))
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	if _, _, err := ClaimTaskWithRole(dir, "reviewer", RoleTest, false); err != nil {
		t.Fatal(err)
	}
	m, path, err := DoneTask(HandoverOptions{RootDir: dir, CurrentAgent: "reviewer", CurrentRole: RoleTest, TestPassed: true, TestExecuted: true})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	ev := parseEvidenceMetaFromHTML(string(raw))
	if ev["overall_status"] != "PARTIAL" || ev["diff_status"] != "skipped" || ev["verify_mode"] != "partial" || m.VerifyMode != "partial" || m.LastVerifiedAt != "none" {
		t.Fatalf("非 Git 工作区不应宣称完整验收 %v，模式 %s", ev, m.VerifyMode)
	}
}

func TestInProgressRenewalPreservesRole(t *testing.T) {
	dir, _, _ := prepareReview(t, RoleOps)
	for _, role := range []string{RoleDev, "any", "none"} {
		paths := []string{filepath.Join(dir, "TASK.md"), GetLockPath(dir), GetActiveRoleCardPath(dir)}
		saved, err := captureFileBackups(paths...)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := ClaimTaskWithRole(dir, "reviewer", role, false); err == nil {
			t.Fatalf("禁止续租更换角色 %s", role)
		}
		for _, b := range saved {
			current, err := os.ReadFile(b.path)
			if err != nil || !bytes.Equal(current, b.data) {
				t.Errorf("拒绝续租后不应改写 %s", b.path)
			}
		}
	}
	for _, role := range []string{"", RoleOps} {
		board, lease, err := ClaimTaskWithRole(dir, "reviewer", role, false)
		if err != nil {
			t.Fatal(err)
		}
		if board.Status != StatusInProgress || board.CurrentRole != RoleOps || lease.Role != RoleOps {
			t.Fatal("续租应保留原角色和状态")
		}
	}
	board, _, err := ClaimTaskWithRole(dir, "other", RoleDev, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(board.Body, "--force") {
		t.Error("强制改派缺少时间线记录")
	}
}
