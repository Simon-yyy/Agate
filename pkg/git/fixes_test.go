package git

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

func resolveTestBashPath(t *testing.T) string {
	t.Helper()
	bashPath, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("当前环境未安装 Bash，跳过 pre-push shell 集成测试")
	}
	if runtime.GOOS == "windows" {
		clean := filepath.Clean(bashPath)
		if strings.EqualFold(filepath.Base(clean), "bash.exe") && strings.EqualFold(filepath.Base(filepath.Dir(clean)), "bin") {
			usrBash := filepath.Join(filepath.Dir(filepath.Dir(clean)), "usr", "bin", "bash.exe")
			if info, sErr := os.Stat(usrBash); sErr == nil && !info.IsDir() {
				bashPath = usrBash
			}
		}
	}
	if err := exec.Command(bashPath, "-c", "exit 0").Run(); err != nil {
		t.Skipf("当前环境无法执行 Bash: %v", err)
	}
	return bashPath
}

func runPrePushWithStubBin(bashPath, binDir, workDir, prePushPath string, env []string, stdin string, hookArgs ...string) ([]byte, error) {
	wrapper := `stub_dir="$1"; if command -v cygpath >/dev/null 2>&1; then stub_dir="$(cygpath -u "$stub_dir")"; fi; export PATH="$stub_dir:$PATH"; shift; exec "$BASH" "$@"`
	args := append([]string{"-c", wrapper, "_", binDir, prePushPath}, hookArgs...)
	cmd := exec.Command(bashPath, args...)
	cmd.Dir = workDir
	cmd.Env = env
	cmd.Stdin = strings.NewReader(stdin)
	return cmd.CombinedOutput()
}

func TestPrePushG01IntermediateCommitsAndNoOpPush(t *testing.T) {
	bashPath := resolveTestBashPath(t)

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
	if out, nErr := runPrePushWithStubBin(bashPath, binDir, dir, prePushPath, buildEnv(), "", "origin", "https://example.invalid/repo.git"); nErr != nil {
		t.Fatalf("已授权的无更新空引用推送应退出 0，实际 err=%v out=%s", nErr, out)
	}

	// Case 2: 推送包含中间脏提交 c1 与干净尖端提交 c2，必须对 c1 执行 verify --commit 并拦截
	pushLine := "refs/heads/main " + c2 + " refs/heads/main 0000000000000000000000000000000000000000\n"
	if out, pErr := runPrePushWithStubBin(bashPath, binDir, dir, prePushPath, buildEnv(), pushLine, "origin", "https://example.invalid/repo.git"); pErr == nil {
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

func TestPrePushG01RevListFailureBlocksInsteadOfTipFallback(t *testing.T) {
	bashPath := resolveTestBashPath(t)
	realGitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("当前环境未安装 Git")
	}

	dir := setupIsolatedGitRepo(t)
	origWd, _ := os.Getwd()
	_ = os.Chdir(dir)
	defer os.Chdir(origWd)

	if err := os.WriteFile(filepath.Join(dir, "app.js"), []byte("const v1 = 1;\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "add", "app.js").CombinedOutput(); err != nil {
		t.Fatalf("git add c1 失败: %v (%s)", err, out)
	}
	if out, err := exec.Command("git", "commit", "-m", "c1").CombinedOutput(); err != nil {
		t.Fatalf("git commit c1 失败: %v (%s)", err, out)
	}
	c1Out, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	c1 := strings.TrimSpace(string(c1Out))

	if err := os.WriteFile(filepath.Join(dir, "app.js"), []byte("const v2 = 2;\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "add", "app.js").CombinedOutput(); err != nil {
		t.Fatalf("git add c2 失败: %v (%s)", err, out)
	}
	if out, err := exec.Command("git", "commit", "-m", "c2").CombinedOutput(); err != nil {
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

	binDir := t.TempDir()
	logFile := filepath.Join(binDir, "calls.log")
	fakeAgate := filepath.Join(binDir, "agate")
	fakeAgateScript := "#!/usr/bin/env bash\necho \"$*\" >> \"" + filepath.ToSlash(logFile) + "\"\nexit 0\n"
	if err := os.WriteFile(fakeAgate, []byte(fakeAgateScript), 0755); err != nil {
		t.Fatal(err)
	}

	fakeGit := filepath.Join(binDir, "git")
	fakeGitScript := "#!/usr/bin/env bash\nfor arg in \"$@\"; do\n  if [ \"$arg\" = \"rev-list\" ]; then\n    echo \"simulated rev-list failure\" >&2\n    exit 128\n  fi\ndone\nexec \"" + filepath.ToSlash(realGitPath) + "\" \"$@\"\n"
	if err := os.WriteFile(fakeGit, []byte(fakeGitScript), 0755); err != nil {
		t.Fatal(err)
	}

	var env []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(e), "PATH=") && !strings.HasPrefix(e, "ALLOW_AUTOMATED_PUSH=") {
			env = append(env, e)
		}
	}
	env = append(env, "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	env = append(env, "ALLOW_AUTOMATED_PUSH=1")

	prePushPath := filepath.Join(dir, ".git", "custom-hooks", "pre-push")
	pushLine := "refs/heads/main " + c2 + " refs/heads/main " + c1 + "\n"
	out, runErr := runPrePushWithStubBin(bashPath, binDir, dir, prePushPath, env, pushLine, "origin", "https://example.invalid/repo.git")
	if runErr == nil {
		t.Fatalf("git rev-list 失败时 pre-push 必须 fail-closed 阻断，实际放行: %s", out)
	}
	if !strings.Contains(string(out), "禁止退化为仅验证尖端") {
		t.Fatalf("pre-push 报错应明确说明禁止退化为仅验证尖端，实际输出:\n%s", out)
	}
	if calls, readErr := os.ReadFile(logFile); readErr == nil && strings.TrimSpace(string(calls)) != "" {
		t.Fatalf("历史枚举失败后不应继续调用 agate 验证尖端，实际调用记录:\n%s", calls)
	}
}

func TestG03RestoreHookBackupPreservesBackupWhenCopyFails(t *testing.T) {
	hookDir := t.TempDir()
	dst := filepath.Join(hookDir, "pre-commit")
	bak := dst + ".agate.bak"
	origContent := []byte("#!/usr/bin/env bash\necho user-hook\n")
	if err := os.WriteFile(bak, origContent, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte(preCommitScript), 0644); err != nil {
		t.Fatal(err)
	}

	// 1. rename 与 copy 同时失败时必须返回错误，且严禁删除 .agate.bak
	failRename := func(string, string) error { return errors.New("cross-device rename failed") }
	failCopy := func(string, string) error { return errors.New("disk full copy failed") }
	if err := restoreHookBackupFile(bak, dst, failRename, failCopy); err == nil {
		t.Fatalf("rename 与 copy 均失败时必须返回错误")
	}
	bakData, err := os.ReadFile(bak)
	if err != nil {
		t.Fatalf("copy 失败后必须保留原备份文件 %s，实际读取失败: %v", bak, err)
	}
	if string(bakData) != string(origContent) {
		t.Fatalf("原备份文件内容被破坏: got=%q want=%q", bakData, origContent)
	}

	// 2. rename 失败但兜底 copy 成功时，目标文件应还原且清理 .agate.bak
	okCopy := func(src, target string) error {
		data, rErr := os.ReadFile(src)
		if rErr != nil {
			return rErr
		}
		return os.WriteFile(target, data, 0755)
	}
	if err := restoreHookBackupFile(bak, dst, failRename, okCopy); err != nil {
		t.Fatalf("兜底 copy 成功时不应返回错误: %v", err)
	}
	restoredData, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if string(restoredData) != string(origContent) {
		t.Fatalf("还原后的钩子内容不匹配: got=%q want=%q", restoredData, origContent)
	}
	if _, err := os.Stat(bak); !os.IsNotExist(err) {
		t.Fatalf("还原成功后应清理备份文件 %s", bak)
	}
}

func TestG03UninstallKeepsHooksPathWhenBackupRestoreFails(t *testing.T) {
	dir := setupIsolatedGitRepo(t)
	origWd, _ := os.Getwd()
	_ = os.Chdir(dir)
	defer os.Chdir(origWd)

	if err := InstallHooks(); err != nil {
		t.Fatalf("InstallHooks 失败: %v", err)
	}

	origRestore := restoreHookBackupsFn
	t.Cleanup(func() { restoreHookBackupsFn = origRestore })
	restoreHookBackupsFn = func(string) error {
		return errors.New("simulated backup restore failure")
	}

	if err := UninstallHooks(); err == nil {
		t.Fatalf("还原备份失败时 UninstallHooks 必须返回错误")
	}

	val, present, err := resolveGitConfigValue(dir, true, "core.hooksPath")
	if err != nil || !present {
		t.Fatalf("恢复备份失败后不应提前卸载 core.hooksPath，实际 present=%v err=%v", present, err)
	}
	expectedDir := filepath.Join(dir, ".git", "custom-hooks")
	if !samePhysicalPath(resolveEffectiveHookDir(dir, filepath.Join(dir, ".git"), val), expectedDir) {
		t.Fatalf("恢复备份失败后 core.hooksPath 应仍指向 %s，实际 %q", expectedDir, val)
	}
}

func TestPrePushG01NewBranchToOriginDoesNotSkipCommitsFromOtherRemote(t *testing.T) {
	bashPath := resolveTestBashPath(t)

	dir := setupIsolatedGitRepo(t)
	origWd, _ := os.Getwd()
	_ = os.Chdir(dir)
	defer os.Chdir(origWd)

	// 创建两个 bare 远端：other 与 origin
	otherRemote := filepath.Join(t.TempDir(), "other.git")
	originRemote := filepath.Join(t.TempDir(), "origin.git")
	if out, err := exec.Command("git", "init", "--bare", otherRemote).CombinedOutput(); err != nil {
		t.Fatalf("init bare other 失败: %v (%s)", err, out)
	}
	if out, err := exec.Command("git", "init", "--bare", originRemote).CombinedOutput(); err != nil {
		t.Fatalf("init bare origin 失败: %v (%s)", err, out)
	}
	_ = exec.Command("git", "remote", "add", "other", otherRemote).Run()
	_ = exec.Command("git", "remote", "add", "origin", originRemote).Run()

	// c1（含脏代码）并先推给 other，使本地存在 refs/remotes/other/*
	_ = os.WriteFile(filepath.Join(dir, "app.js"), []byte("debugger;\n"), 0644)
	_ = exec.Command("git", "add", "app.js").Run()
	if out, err := exec.Command("git", "commit", "-m", "c1-dirty").CombinedOutput(); err != nil {
		t.Fatalf("git commit c1 失败: %v (%s)", err, out)
	}
	c1Out, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	c1 := strings.TrimSpace(string(c1Out))
	if out, err := exec.Command("git", "push", "other", "HEAD:refs/heads/feat").CombinedOutput(); err != nil {
		t.Fatalf("git push other 失败: %v (%s)", err, out)
	}

	// c2（清理脏代码）
	_ = os.WriteFile(filepath.Join(dir, "app.js"), []byte("const clean = 1;\n"), 0644)
	_ = exec.Command("git", "add", "app.js").Run()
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

	binDir, err := os.MkdirTemp("", "agate-fakebin-g01-*")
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

	var env []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(e), "PATH=") && !strings.HasPrefix(e, "ALLOW_AUTOMATED_PUSH=") {
			env = append(env, e)
		}
	}
	env = append(env, "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	env = append(env, "ALLOW_AUTOMATED_PUSH=1")

	prePushPath := filepath.Join(dir, ".git", "custom-hooks", "pre-push")
	pushLine := "refs/heads/main " + c2 + " refs/heads/main 0000000000000000000000000000000000000000\n"
	if out, runErr := runPrePushWithStubBin(bashPath, binDir, dir, prePushPath, env, pushLine, "origin", originRemote); runErr == nil {
		t.Fatalf("向尚未拥有 c1 的 origin 推新分支时必须校验并拦截 c1，实际放行: %s", out)
	}
	calls, _ := os.ReadFile(logFile)
	if !strings.Contains(string(calls), c1) {
		t.Fatalf("pre-push 向 origin 推新分支不得被 other 远端排除漏验 %s，实际调用:\n%s", c1, calls)
	}
}

func TestG03UninstallDoesNotOverwriteUserUpdatedHookWithOldBackup(t *testing.T) {
	dir := setupIsolatedGitRepo(t)
	origWd, _ := os.Getwd()
	_ = os.Chdir(dir)
	defer os.Chdir(origWd)

	hookDir := filepath.Join(dir, ".git", "custom-hooks")
	if err := os.MkdirAll(hookDir, 0755); err != nil {
		t.Fatal(err)
	}
	// 先安装含用户 v1 钩子的旧目录，令 InstallHooks 备份 v1 至 pre-commit.agate.bak
	_ = exec.Command("git", "config", "--local", "core.hooksPath", hookDir).Run()
	preCommitPath := filepath.Join(hookDir, "pre-commit")
	v1Hook := []byte("#!/usr/bin/env bash\necho user-hook-v1\n")
	if err := os.WriteFile(preCommitPath, v1Hook, 0755); err != nil {
		t.Fatal(err)
	}
	if err := InstallHooks(); err != nil {
		t.Fatalf("InstallHooks 失败: %v", err)
	}
	bakPath := preCommitPath + ".agate.bak"
	if _, err := os.Stat(bakPath); err != nil {
		t.Fatalf("InstallHooks 应创建早期备份 %s: %v", bakPath, err)
	}

	// 用户后续主动将 pre-commit 替换为新的自定义脚本 v2（不再带 agate 标识）
	v2Hook := []byte("#!/usr/bin/env bash\necho user-hook-v2\n")
	if err := os.WriteFile(preCommitPath, v2Hook, 0755); err != nil {
		t.Fatal(err)
	}

	if err := UninstallHooks(); err != nil {
		t.Fatalf("UninstallHooks 失败: %v", err)
	}

	gotHook, err := os.ReadFile(preCommitPath)
	if err != nil {
		t.Fatalf("读取卸载后 pre-commit 失败: %v", err)
	}
	if string(gotHook) != string(v2Hook) {
		t.Fatalf("卸载时不得用早期备份覆盖用户后来更新的 Hook：got=%q want=%q", gotHook, v2Hook)
	}
	gotBak, err := os.ReadFile(bakPath)
	if err != nil {
		t.Fatalf("跳过还原时应保留原备份文件 %s: %v", bakPath, err)
	}
	if string(gotBak) != string(v1Hook) {
		t.Fatalf("保留的早期备份内容被破坏: got=%q want=%q", gotBak, v1Hook)
	}
}

func TestHookReinstallRefreshesStaleGlobalHooksPath(t *testing.T) {
	// 场景 1：仅存在全局 core.hooksPath 时首次安装，撤销全局配置后不卸载直接重装，应刷新元数据与代理并去除过期链式引用
	dir := setupIsolatedGitRepo(t)
	origWd, _ := os.Getwd()
	_ = os.Chdir(dir)
	defer os.Chdir(origWd)

	globalHooksDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(globalHooksDir, "pre-commit"), []byte("#!/usr/bin/env bash\nagent-verify\n"), 0755)
	_ = os.WriteFile(filepath.Join(globalHooksDir, "commit-msg"), []byte("#!/usr/bin/env bash\necho global-commit-msg\n"), 0755)

	if out, err := exec.Command("git", "config", "--global", "core.hooksPath", globalHooksDir).CombinedOutput(); err != nil {
		t.Fatalf("设置全局 core.hooksPath 失败: %v (%s)", err, out)
	}

	if err := InstallHooks(); err != nil {
		t.Fatalf("首次 InstallHooks 失败: %v", err)
	}

	customHooksDir := filepath.Join(dir, ".git", "custom-hooks")
	globalSlash := filepath.ToSlash(globalHooksDir)
	preCommit1, err := os.ReadFile(filepath.Join(customHooksDir, "pre-commit"))
	if err != nil {
		t.Fatal(err)
	}
	prePush1, err := os.ReadFile(filepath.Join(customHooksDir, "pre-push"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(preCommit1), globalSlash) || !strings.Contains(string(prePush1), globalSlash) {
		t.Fatalf("首次安装应链式引用全局钩子目录 %s", globalSlash)
	}
	commitMsgProxy, err := os.ReadFile(filepath.Join(customHooksDir, "commit-msg"))
	if err != nil || !strings.Contains(string(commitMsgProxy), agateHookProxyMarker) {
		t.Fatalf("首次安装应生成 commit-msg 代理脚本: err=%v content=%s", err, commitMsgProxy)
	}

	// 在 custom-hooks 中写入用户自定义脚本，重装刷新代理时必须保留
	userPostCheckout := []byte("#!/usr/bin/env bash\necho user-post-checkout\n")
	if err := os.WriteFile(filepath.Join(customHooksDir, "post-checkout"), userPostCheckout, 0755); err != nil {
		t.Fatal(err)
	}

	// 取消全局 core.hooksPath 后，不调用 UninstallHooks，直接重装 InstallHooks
	if out, err := exec.Command("git", "config", "--global", "--unset", "core.hooksPath").CombinedOutput(); err != nil {
		t.Fatalf("取消全局 core.hooksPath 失败: %v (%s)", err, out)
	}
	if err := InstallHooks(); err != nil {
		t.Fatalf("重装 InstallHooks 失败: %v", err)
	}

	preCommit2, err := os.ReadFile(filepath.Join(customHooksDir, "pre-commit"))
	if err != nil {
		t.Fatal(err)
	}
	prePush2, err := os.ReadFile(filepath.Join(customHooksDir, "pre-push"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(preCommit2), globalSlash) {
		t.Fatalf("重装后 pre-commit 不应仍链式引用已取消的全局目录 %s:\n%s", globalSlash, preCommit2)
	}
	if strings.Contains(string(prePush2), globalSlash) {
		t.Fatalf("重装后 pre-push 不应仍链式引用已取消的全局目录 %s:\n%s", globalSlash, prePush2)
	}
	if _, err := os.Stat(filepath.Join(customHooksDir, "commit-msg")); !os.IsNotExist(err) {
		t.Fatalf("重装后过期代理脚本 commit-msg 应已被清理，实际 err=%v", err)
	}
	gotUserHook, err := os.ReadFile(filepath.Join(customHooksDir, "post-checkout"))
	if err != nil || string(gotUserHook) != string(userPostCheckout) {
		t.Fatalf("重装不得误删用户自定义钩子 post-checkout: err=%v got=%q", err, gotUserHook)
	}

	metaBytes, err := os.ReadFile(filepath.Join(customHooksDir, hooksMetaFileName))
	if err != nil {
		t.Fatal(err)
	}
	var meta hooksInstallMeta
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		t.Fatal(err)
	}
	if meta.HadLocalConfig {
		t.Fatalf("预期 had_local_config 为 false，实际为 true: %+v", meta)
	}
	expectedDefaultHooks := filepath.Join(dir, ".git", "hooks")
	if !samePhysicalPath(meta.OrigEffective, expectedDefaultHooks) {
		t.Fatalf("预期 orig_effective_dir 刷新为 %s，实际 %q", expectedDefaultHooks, meta.OrigEffective)
	}

	// 场景 2：已有本地第三方 core.hooksPath (HadLocalConfig == true) 时，取消全局配置再重装不得破坏本地链式与卸载还原
	dir2 := setupIsolatedGitRepo(t)
	_ = os.Chdir(dir2)

	localThirdPartyDir := filepath.Join(dir2, "local-third-party-hooks")
	if err := os.MkdirAll(localThirdPartyDir, 0755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(localThirdPartyDir, "pre-commit"), []byte("#!/usr/bin/env bash\necho local-third-party\n"), 0755)
	if out, err := exec.Command("git", "config", "--local", "core.hooksPath", localThirdPartyDir).CombinedOutput(); err != nil {
		t.Fatalf("设置本地 core.hooksPath 失败: %v (%s)", err, out)
	}
	if out, err := exec.Command("git", "config", "--global", "core.hooksPath", globalHooksDir).CombinedOutput(); err != nil {
		t.Fatalf("设置全局 core.hooksPath 失败: %v (%s)", err, out)
	}

	if err := InstallHooks(); err != nil {
		t.Fatalf("场景 2 首次 InstallHooks 失败: %v", err)
	}
	if out, err := exec.Command("git", "config", "--global", "--unset", "core.hooksPath").CombinedOutput(); err != nil {
		t.Fatalf("场景 2 取消全局 core.hooksPath 失败: %v (%s)", err, out)
	}
	if err := InstallHooks(); err != nil {
		t.Fatalf("场景 2 重装 InstallHooks 失败: %v", err)
	}

	localSlash := filepath.ToSlash(localThirdPartyDir)
	preCommitLocal, err := os.ReadFile(filepath.Join(dir2, ".git", "custom-hooks", "pre-commit"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(preCommitLocal), localSlash+"/pre-commit") {
		t.Fatalf("重装后仍应保留本地第三方钩子链式调用 %s/pre-commit:\n%s", localSlash, preCommitLocal)
	}

	if err := UninstallHooks(); err != nil {
		t.Fatalf("场景 2 UninstallHooks 失败: %v", err)
	}
	restoredVal, present, err := resolveGitConfigValue(dir2, true, "core.hooksPath")
	if err != nil || !present || restoredVal != localThirdPartyDir {
		t.Fatalf("场景 2 卸载后应还原本地 core.hooksPath=%q，实际 err=%v present=%v val=%q", localThirdPartyDir, err, present, restoredVal)
	}
}
