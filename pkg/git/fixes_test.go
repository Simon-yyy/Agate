package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func isolateGlobalGitConfig(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"GIT_DIR",
		"GIT_WORK_TREE",
		"GIT_INDEX_FILE",
		"GIT_COMMON_DIR",
		"GIT_OBJECT_DIRECTORY",
		"GIT_ALTERNATE_OBJECT_DIRECTORIES",
		"GIT_PREFIX",
		"GIT_SUPER_PREFIX",
	} {
		if prev, ok := os.LookupEnv(key); ok {
			k := key
			v := prev
			t.Cleanup(func() { _ = os.Setenv(k, v) })
			_ = os.Unsetenv(key)
		}
	}
	emptyCfg := filepath.Join(t.TempDir(), "empty.gitconfig")
	if err := os.WriteFile(emptyCfg, []byte("[safe]\n\tdirectory = *\n"), 0644); err != nil {
		t.Fatalf("创建隔离 Git 配置失败: %v", err)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", emptyCfg)
}

func setupIsolatedGitRepo(t *testing.T) string {
	t.Helper()
	isolateGlobalGitConfig(t)
	dir, err := os.MkdirTemp("", "agate-git-fix-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	runGit := func(args ...string) {
		c := exec.Command("git", args...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v 失败: %v\n%s", args, err, out)
		}
	}
	runGit("init")
	runGit("config", "user.name", "AgateTester")
	runGit("config", "user.email", "tester@agate.local")
	return dir
}

func TestGetStagedChangesWhitespaceUnicodeDeleteAndTypeChange(t *testing.T) {
	dir := setupIsolatedGitRepo(t)
	runGit := func(args ...string) {
		c := exec.Command("git", args...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v 失败: %v\n%s", args, err, out)
		}
	}

	// 初始提交含两个文件
	if err := os.WriteFile(filepath.Join(dir, "base.txt"), []byte("base\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "to_delete.txt"), []byte("bye\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "base.txt", "to_delete.txt")
	runGit("commit", "-m", "init")

	// 1. 删除一个文件
	runGit("rm", "to_delete.txt")
	// 2. 新增含尾随空格与中文的路径（在 Windows 不允许尾空格文件名，使用前置/中间空格和中文验证不被 TrimSpace 破坏）
	special := " 模块 空格 文件.txt"
	if err := os.WriteFile(filepath.Join(dir, special), []byte("hello"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit("add", special)

	changes, err := GetStagedChanges(dir)
	if err != nil {
		t.Fatalf("GetStagedChanges 失败: %v", err)
	}

	foundDel := false
	foundSpecial := false
	for _, ch := range changes {
		if ch.Status == "D" && ch.Path == "to_delete.txt" {
			foundDel = true
		}
		if ch.Status == "A" && ch.Path == special {
			foundSpecial = true
		}
	}
	if !foundDel {
		t.Errorf("GetStagedChanges 未捕获仅删除条目 D to_delete.txt: %+v", changes)
	}
	if !foundSpecial {
		t.Errorf("GetStagedChanges 未完整保留前导空格与中文路径 %q: %+v", special, changes)
	}

	files, err := GetStagedFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f == "to_delete.txt" {
			t.Errorf("GetStagedFiles 不应包含已删除文件")
		}
	}
}

func TestHookInstallChainAndSafeUninstall(t *testing.T) {
	dir := setupIsolatedGitRepo(t)
	origWd, _ := os.Getwd()
	_ = os.Chdir(dir)
	defer os.Chdir(origWd)

	// 创建已有自定义 hooksPath 与第三方脚本（pre-commit 与 commit-msg）
	customDir := filepath.Join(dir, "third-party-hooks")
	if err := os.MkdirAll(customDir, 0755); err != nil {
		t.Fatal(err)
	}
	userPreCommit := "#!/usr/bin/env bash\necho user-pre-commit\n"
	userCommitMsg := "#!/usr/bin/env bash\necho user-commit-msg\n"
	_ = os.WriteFile(filepath.Join(customDir, "pre-commit"), []byte(userPreCommit), 0755)
	_ = os.WriteFile(filepath.Join(customDir, "commit-msg"), []byte(userCommitMsg), 0755)

	if err := exec.Command("git", "config", "--local", "core.hooksPath", customDir).Run(); err != nil {
		t.Fatal(err)
	}

	// 未安装前卸载不得清掉用户自己的 core.hooksPath
	if err := UninstallHooks(); err != nil {
		t.Fatalf("未安装时 UninstallHooks 失败: %v", err)
	}
	val, present, _ := resolveGitConfigValue(dir, true, "core.hooksPath")
	if !present || val != customDir {
		t.Fatalf("未安装时卸载误删了用户 core.hooksPath: present=%v val=%q", present, val)
	}

	// 安装 Agate Hook
	if err := InstallHooks(); err != nil {
		t.Fatalf("InstallHooks 失败: %v", err)
	}

	// 断言保留了原有 commit-msg 代理及 pre-commit 链式调用
	proxyMsg, err := os.ReadFile(filepath.Join(dir, ".git", "custom-hooks", "commit-msg"))
	if err != nil || !strings.Contains(string(proxyMsg), agateHookProxyMarker) {
		t.Fatalf("安装后应为原目录其它事件生成代理脚本: err=%v content=%s", err, proxyMsg)
	}
	preCommitBytes, _ := os.ReadFile(filepath.Join(dir, ".git", "custom-hooks", "pre-commit"))
	if !strings.Contains(string(preCommitBytes), "third-party-hooks/pre-commit") {
		t.Fatalf("pre-commit 应链式保留原目录第三方 pre-commit 执行")
	}

	// 卸载应还原原 local core.hooksPath 并清除代理
	if err := UninstallHooks(); err != nil {
		t.Fatalf("UninstallHooks 失败: %v", err)
	}
	restoredVal, restoredPresent, _ := resolveGitConfigValue(dir, true, "core.hooksPath")
	if !restoredPresent || restoredVal != customDir {
		t.Fatalf("卸载后应还原原 core.hooksPath (%s)，实际: present=%v val=%q", customDir, restoredPresent, restoredVal)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "custom-hooks", "commit-msg")); !os.IsNotExist(err) {
		t.Errorf("卸载后代理脚本应清理")
	}

	// 重复卸载幂等
	if err := UninstallHooks(); err != nil {
		t.Fatalf("重复卸载失败: %v", err)
	}

	// 安装后若用户自己换了 core.hooksPath，卸载不得覆盖用户的新路径
	if err := InstallHooks(); err != nil {
		t.Fatal(err)
	}
	userNewDir := filepath.Join(dir, "user-new-hooks")
	if err := exec.Command("git", "config", "--local", "core.hooksPath", userNewDir).Run(); err != nil {
		t.Fatal(err)
	}
	if err := UninstallHooks(); err != nil {
		t.Fatal(err)
	}
	afterVal, afterPresent, _ := resolveGitConfigValue(dir, true, "core.hooksPath")
	if !afterPresent || afterVal != userNewDir {
		t.Fatalf("用户改换路径后卸载不应清除新路径: present=%v val=%q", afterPresent, afterVal)
	}
}

func TestHookScriptsDoNotFallbackToVerifyWithoutStaticAudit(t *testing.T) {
	if strings.Contains(preCommitScript, "verify.cmd") || strings.Contains(preCommitScript, "verify.sh") {
		t.Errorf("pre-commit 脚本不应在缺少 agate 时降级运行无静态审计的 verify 脚本")
	}
	if strings.Contains(prePushScript, "verify.cmd") || strings.Contains(prePushScript, "verify.sh") {
		t.Errorf("pre-push 脚本不应在缺少 agate 时降级运行无静态审计的 verify 脚本")
	}
	if !strings.Contains(prePushScript, "verify --commit") {
		t.Errorf("pre-push 脚本必须绑定待推送提交执行 verify --commit")
	}
}

func TestHookStatusFromSubdirWithRelativePath(t *testing.T) {
	dir := setupIsolatedGitRepo(t)
	origWd, _ := os.Getwd()
	_ = os.Chdir(dir)
	defer os.Chdir(origWd)

	if err := InstallHooks(); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(dir, "pkg", "nested")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatal(err)
	}
	st, err := GetHookStatus(subDir)
	if err != nil {
		t.Fatalf("子目录 GetHookStatus 失败: %v", err)
	}
	if !st.IsGitRepo || !st.PreCommitExists || !st.PreCommitAgate || !st.PrePushExists || !st.PrePushAgate {
		t.Fatalf("子目录使用相对 core.hooksPath 时应正确识别已托管 Hook: %+v", st)
	}
}

func TestEnsureRepositoryPhysicalSymlinkAndGetGitDiffRange(t *testing.T) {
	dir := setupIsolatedGitRepo(t)
	c1 := filepath.Join(dir, "f.txt")
	_ = os.WriteFile(c1, []byte("v1\n"), 0644)
	_ = exec.Command("git", "-C", dir, "add", "f.txt").Run()
	_ = exec.Command("git", "-C", dir, "commit", "-m", "c1").Run()
	_ = os.WriteFile(c1, []byte("v2\n"), 0644)
	_ = exec.Command("git", "-C", dir, "add", "f.txt").Run()
	_ = exec.Command("git", "-C", dir, "commit", "-m", "c2").Run()

	diff, err := GetGitDiffRange("HEAD~1", "HEAD", dir)
	if err != nil || !strings.Contains(diff, "+v2") {
		t.Fatalf("GetGitDiffRange 应提取基线差异: err=%v diff=%s", err, diff)
	}
	if _, err := GetGitDiffRange("nonexistent-ref", "HEAD", dir); err == nil {
		t.Errorf("无效基线引用应报错")
	}

	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		if reason := gitInitPathRefusal(home); !strings.Contains(reason, "拒绝在家目录") {
			t.Errorf("家目录应被拒绝建库: %q", reason)
		}
	}
}

func TestHookG02PreCommitOrderAndG03LegacyUpgrade(t *testing.T) {
	// 1. G02: pre-commit 模板中第三方钩子必须在 agate verify --staged 之前执行
	bakIdx := strings.Index(preCommitScript, "pre-commit.agate.bak")
	verifyIdx := strings.Index(preCommitScript, `"$AGATE_BIN" verify --staged`)
	if bakIdx < 0 || verifyIdx < 0 || bakIdx >= verifyIdx {
		t.Fatalf("第三方 pre-commit 钩子必须排在 verify --staged 之前 (bakIdx=%d verifyIdx=%d)", bakIdx, verifyIdx)
	}

	// 2. G03: 模拟旧版升级场景（仅有 .agate_orig_hooks_path 无 .agate_hooks_meta.json），重装再卸载必须还原原路径
	dir := setupIsolatedGitRepo(t)
	origWd, _ := os.Getwd()
	_ = os.Chdir(dir)
	defer os.Chdir(origWd)

	legacyOrigDir := filepath.Join(dir, "legacy-user-hooks")
	if err := os.MkdirAll(legacyOrigDir, 0755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(legacyOrigDir, "commit-msg"), []byte("#!/bin/sh\nexit 0\n"), 0755)

	customDir := filepath.Join(dir, ".git", "custom-hooks")
	if err := os.MkdirAll(customDir, 0755); err != nil {
		t.Fatal(err)
	}
	// 预置旧版痕迹：core.hooksPath=.git/custom-hooks 且存在 .agate_orig_hooks_path，没有 .agate_hooks_meta.json
	if err := os.WriteFile(filepath.Join(customDir, legacyOrigHooksFileName), []byte(legacyOrigDir), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(customDir, "pre-commit"), []byte("#!/bin/sh\n# agate 自动生成的 pre-commit\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("git", "config", "--local", "core.hooksPath", filepath.Join(".git", "custom-hooks")).Run(); err != nil {
		t.Fatal(err)
	}

	if err := InstallHooks(); err != nil {
		t.Fatalf("旧版升级 InstallHooks 失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(customDir, "commit-msg")); err != nil {
		t.Fatalf("旧版升级后应继续为原目录生成代理钩子 commit-msg: %v", err)
	}
	if err := UninstallHooks(); err != nil {
		t.Fatalf("旧版升级后 UninstallHooks 失败: %v", err)
	}
	restoredVal, present, _ := resolveGitConfigValue(dir, true, "core.hooksPath")
	if !present || restoredVal != legacyOrigDir {
		t.Fatalf("旧版升级卸载后应还原原 core.hooksPath (%s)，实际 present=%v val=%q", legacyOrigDir, present, restoredVal)
	}
}

func TestPrePushG01IntermediateCommitsAndNoOpPush(t *testing.T) {
	bashPath, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("当前环境未安装 Bash，跳过 pre-push shell 集成测试")
	}
	if err := exec.Command(bashPath, "-c", "exit 0").Run(); err != nil {
		t.Skipf("当前环境无法执行 Bash: %v", err)
	}

	dir := setupIsolatedGitRepo(t)
	origWd, _ := os.Getwd()
	_ = os.Chdir(dir)
	defer os.Chdir(origWd)

	// 提交 c1（含脏标记，随后在 c2 清理，使 HEAD 看似干净而中间历史 c1 脏）
	if err := os.WriteFile(filepath.Join(dir, "app.js"), []byte("debugger;\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "add", "app.js").CombinedOutput(); err != nil {
		t.Fatalf("git add c1 失败: %v (%s)", err, out)
	}
	if out, err := exec.Command("git", "commit", "-m", "c1-dirty").CombinedOutput(); err != nil {
		t.Fatalf("git commit c1 失败: %v (%s)", err, out)
	}
	c1Out, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	c1 := strings.TrimSpace(string(c1Out))

	if err := os.WriteFile(filepath.Join(dir, "app.js"), []byte("const clean = 1;\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "add", "app.js").CombinedOutput(); err != nil {
		t.Fatalf("git add c2 失败: %v (%s)", err, out)
	}
	if out, err := exec.Command("git", "commit", "-m", "c2-clean").CombinedOutput(); err != nil {
		t.Fatalf("git commit c2 失败: %v (%s)", err, out)
	}
	c2Out, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	c2 := strings.TrimSpace(string(c2Out))

	if err := InstallHooks(); err != nil {
		t.Fatal(err)
	}

	// 在 PATH 前注入桩 agate 脚本：记录收到 --commit，当看到 c1 时模拟拦截失败
	binDir, err := os.MkdirTemp("", "agate-fakebin-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(binDir)
	logFile := filepath.Join(binDir, "calls.log")
	fakeAgate := filepath.Join(binDir, "agate")
	fakeScript := "#!/usr/bin/env bash\necho \"$*\" >> \"" + filepath.ToSlash(logFile) + "\"\nif [ \"$1\" = \"verify\" ] && [ \"$2\" = \"--commit\" ] && [ \"$3\" = \"" + c1 + "\" ]; then\n  exit 1\nfi\nexit 0\n"
	if err := os.WriteFile(fakeAgate, []byte(fakeScript), 0755); err != nil {
		t.Fatal(err)
	}

	prePushPath := filepath.Join(dir, ".git", "custom-hooks", "pre-push")
	buildEnv := func() []string {
		var env []string
		for _, e := range os.Environ() {
			if !strings.HasPrefix(strings.ToUpper(e), "PATH=") && !strings.HasPrefix(e, "ALLOW_AUTOMATED_PUSH=") {
				env = append(env, e)
			}
		}
		env = append(env, "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
		env = append(env, "ALLOW_AUTOMATED_PUSH=1")
		return env
	}

	// Case 1: 管道空引用列表（已授权无更新推送）必须正常退出 0
	noopCmd := exec.Command(bashPath, prePushPath, "origin", "https://example.invalid/repo.git")
	noopCmd.Dir = dir
	noopCmd.Env = buildEnv()
	noopCmd.Stdin = strings.NewReader("")
	if out, nErr := noopCmd.CombinedOutput(); nErr != nil {
		t.Fatalf("已授权的无更新空引用推送应退出 0，实际 err=%v out=%s", nErr, out)
	}

	// Case 2: 推送包含中间脏提交 c1 与干净尖端提交 c2，必须对 c1 执行 verify --commit 并拦截
	pushLine := "refs/heads/main " + c2 + " refs/heads/main 0000000000000000000000000000000000000000\n"
	pushCmd := exec.Command(bashPath, prePushPath, "origin", "https://example.invalid/repo.git")
	pushCmd.Dir = dir
	pushCmd.Env = buildEnv()
	pushCmd.Stdin = strings.NewReader(pushLine)
	if out, pErr := pushCmd.CombinedOutput(); pErr == nil {
		t.Fatalf("中间历史包含脏提交 c1 时 pre-push 必须拦截，实际放行: %s", out)
	}
	calls, _ := os.ReadFile(logFile)
	if !strings.Contains(string(calls), c1) {
		t.Fatalf("pre-push 必须校验中间提交 %s，实际调用日志:\n%s", c1, calls)
	}
}

func TestG09LinkedWorktreeHookStatusConsistency(t *testing.T) {
	dir := setupIsolatedGitRepo(t)
	origWd, _ := os.Getwd()
	_ = os.Chdir(dir)
	defer os.Chdir(origWd)

	_ = os.WriteFile(filepath.Join(dir, "base.txt"), []byte("base\n"), 0644)
	_ = exec.Command("git", "add", "base.txt").Run()
	_ = exec.Command("git", "commit", "-m", "init").Run()

	if err := InstallHooks(); err != nil {
		t.Fatalf("主工作树 InstallHooks 失败: %v", err)
	}

	wtDir, err := os.MkdirTemp("", "agate-git-wt-*")
	if err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(wtDir)
	t.Cleanup(func() {
		_ = exec.Command("git", "-C", dir, "worktree", "remove", "--force", wtDir).Run()
		_ = os.RemoveAll(wtDir)
	})
	if out, wtErr := exec.Command("git", "-C", dir, "worktree", "add", wtDir, "-b", "wt-branch").CombinedOutput(); wtErr != nil {
		t.Fatalf("创建 linked worktree 失败: %v (%s)", wtErr, out)
	}

	st, err := GetHookStatus(wtDir)
	if err != nil {
		t.Fatalf("linked worktree GetHookStatus 失败: %v", err)
	}
	if !st.IsGitRepo || !st.PreCommitExists || !st.PreCommitAgate || !st.PrePushExists || !st.PrePushAgate {
		t.Fatalf("linked worktree 应一致识别主仓挂载的 Agate Hook: %+v", st)
	}
}
