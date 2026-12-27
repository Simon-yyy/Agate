package git

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func reviewRepo(t *testing.T) string {
	t.Helper()
	dir := setupIsolatedGitRepo(t)
	orig, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(orig); err != nil {
			t.Error(err)
		}
	})
	return dir
}

func TestReviewEffectiveHooks(t *testing.T) {
	dir := reviewRepo(t)
	runGitTestCommand(t, dir, "config", "extensions.worktreeConfig", "true")
	runGitTestCommand(t, dir, "config", "--worktree", "core.hooksPath", "custom-user-hooks")
	if err := InstallHooks(); err == nil {
		t.Fatal("工作树覆盖时应拒绝安装")
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "custom-hooks")); !os.IsNotExist(err) {
		t.Fatal("冲突应在安装前发现")
	}
}

func TestReviewHookLifecycle(t *testing.T) {
	dir := reviewRepo(t)
	for _, k := range []string{"COPILOT_AGENT", "TRAE_AGENT", "OPENCODE_AGENT", "QWEN_CODE", "CLINE_AGENT", "KIRO_AGENT", "ANTIGRAVITY_CLI", "GEMINI_CLI"} {
		if !strings.Contains(prePushScript, "$"+k) {
			t.Errorf("缺少 Runner 信号 %s", k)
		}
	}
	src := filepath.Join(dir, ".git", "hooks")
	dest := filepath.Join(dir, ".git", "custom-hooks")
	for _, name := range []string{"commit-msg", "post-checkout", "pre-rebase"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := InstallHooks(); err != nil {
		t.Fatal(err)
	}
	status, err := GetHookStatus()
	if err != nil || !status.PreCommitCurrent || !status.PrePushCurrent {
		t.Errorf("应识别为最新模板 %+v %v", status, err)
	}
	proxy := filepath.Join(dest, "post-checkout")
	data, err := os.ReadFile(proxy)
	if err != nil {
		t.Fatal(err)
	}
	modified := string(data) + "# user\n"
	if err := os.WriteFile(proxy, []byte(modified), 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"commit-msg", "post-checkout"} {
		if err := os.Remove(filepath.Join(src, name)); err != nil {
			t.Fatal(err)
		}
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(filepath.Join(src, "pre-rebase"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := InstallHooks(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest, "commit-msg")); !os.IsNotExist(err) {
		t.Error("同目录已删除的上游不可保留代理")
	}
	if runtime.GOOS != "windows" {
		if _, err := os.Stat(filepath.Join(dest, "pre-rebase")); !os.IsNotExist(err) {
			t.Error("不可代理无执行权限的脚本")
		}
	}
	pushPath := filepath.Join(dest, "pre-push")
	original, err := os.ReadFile(pushPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "pre-push"), []byte(strings.ReplaceAll(prePushScript, "verify --commit", "verify")), 0755); err != nil {
		t.Fatal(err)
	}
	if status, err := GetHookStatus(); err != nil || !status.PrePushAgate || status.PrePushCurrent {
		t.Error("标记不能证明脚本为当前模板")
	}
	for _, change := range []func() error{InstallHooks, UninstallHooks} {
		if err := change(); err == nil {
			t.Error("带标记的手改脚本必须先人工复核")
		}
		if body, err := os.ReadFile(pushPath); err != nil || strings.Contains(string(body), "verify --commit") {
			t.Error("不得改写用户内容")
		}
	}
	if err := os.WriteFile(pushPath, original, 0755); err != nil {
		t.Fatal(err)
	}
	if err := UninstallHooks(); err != nil {
		t.Fatal(err)
	}
	if body, err := os.ReadFile(proxy); err != nil || string(body) != modified {
		t.Error("用户编辑过的代理应保留")
	}
}
