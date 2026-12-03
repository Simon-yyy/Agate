package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"agate/pkg/git"
	"agate/pkg/relay"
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

func initFixesGitRepo(t *testing.T) (string, func()) {
	t.Helper()
	isolateGlobalGitConfig(t)
	dir, err := os.MkdirTemp("", "agate-cmd-fixes-*")
	if err != nil {
		t.Fatalf("创建临时仓库失败: %v", err)
	}
	wd, err := os.Getwd()
	if err != nil {
		_ = os.RemoveAll(dir)
		t.Fatal(err)
	}
	cmds := [][]string{
		{"git", "init"},
		{"git", "config", "user.email", "test@example.com"},
		{"git", "config", "user.name", "Tester"},
	}
	for _, args := range cmds {
		c := exec.Command(args[0], args[1:]...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			_ = os.RemoveAll(dir)
			t.Fatalf("%v 失败: %v (%s)", args, err, string(out))
		}
	}
	if err := os.Chdir(dir); err != nil {
		_ = os.RemoveAll(dir)
		t.Fatal(err)
	}
	cleanup := func() {
		_ = os.Chdir(wd)
		_ = os.RemoveAll(dir)
	}
	t.Cleanup(cleanup)
	return dir, cleanup
}

func runFixesGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v 失败: %v (%s)", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestVerifyG01CommitSnapshotIsolation(t *testing.T) {
	dir, _ := initFixesGitRepo(t)
	writeVerifyFixture(t, dir, true)
	if err := os.WriteFile(filepath.Join(dir, "app.js"), []byte("const ok = 1;\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runFixesGit(t, dir, "add", ".")
	runFixesGit(t, dir, "commit", "-m", "clean-commit")
	cleanCommit := runFixesGit(t, dir, "rev-parse", "HEAD")

	// Dirty commit with debugger
	if err := os.WriteFile(filepath.Join(dir, "app.js"), []byte("debugger;\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runFixesGit(t, dir, "add", "app.js")
	runFixesGit(t, dir, "commit", "-m", "dirty-commit")
	dirtyCommit := runFixesGit(t, dir, "rev-parse", "HEAD")

	// Make worktree clean, then verify cleanCommit passes and dirtyCommit fails
	if err := os.WriteFile(filepath.Join(dir, "app.js"), []byte("const ok = 2;\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Verify cleanCommit passes even if worktree has debugger
	if err := os.WriteFile(filepath.Join(dir, "app.js"), []byte("debugger;\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Use snapshot helper directly + runDynamicTestsWithOutcome & guard audit
	snapClean, cleanupClean, err := prepareCommitSnapshot(dir, cleanCommit)
	if err != nil {
		t.Fatalf("prepareCommitSnapshot(clean) 失败: %v", err)
	}
	outClean := runDynamicTestsWithOutcome(snapClean, false)
	cleanupClean()
	if !outClean.Passed {
		t.Fatalf("干净提交动态验证应通过，实际: %+v", outClean)
	}

	// Invalid commit must error
	if _, _, err := prepareCommitSnapshot(dir, "0000000000000000000000000000000000000000"); err == nil {
		t.Fatalf("不存在的 commit SHA 应返回错误")
	}

	// Verify command end-to-end against dirtyCommit fails
	oldCommit := flagVerifyCommit
	oldStaged := flagStaged
	oldStrict := flagStrict
	oldSkipGuard := flagSkipGuard
	oldReport := flagReport
	defer func() {
		flagVerifyCommit = oldCommit
		flagStaged = oldStaged
		flagStrict = oldStrict
		flagSkipGuard = oldSkipGuard
		flagReport = oldReport
	}()

	flagVerifyCommit = dirtyCommit
	flagStaged = false
	flagStrict = false
	flagSkipGuard = false
	flagReport = false
	if err := verifyCmd.RunE(verifyCmd, nil); err == nil {
		t.Fatalf("包含 debugger 的 dirtyCommit 验证应失败")
	}

	flagVerifyCommit = cleanCommit
	if err := verifyCmd.RunE(verifyCmd, nil); err != nil {
		t.Fatalf("工作区有 debugger 但目标 cleanCommit 干净时，verify --commit 应通过，实际 err=%v", err)
	}
}

func TestVerifyG02StagedUsesIndexDynamicTests(t *testing.T) {
	dir, _ := initFixesGitRepo(t)
	_ = os.MkdirAll(filepath.Join(dir, ".agate"), 0755)
	_ = os.WriteFile(filepath.Join(dir, ".agate", "config.toml"), []byte("[guard]\ntodo = \"off\"\n"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\nfunc v() int { return 1 }\n"), 0644)
	writeVerifyFixture(t, dir, true)
	runFixesGit(t, dir, "add", ".")
	runFixesGit(t, dir, "commit", "-m", "base")

	// 1. 真正暂存 app.go 的有效变更（非空索引），但把工作树的 verify 脚本改坏并写入工作树 debugger
	_ = os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\nfunc v() int { return 2 }\n"), 0644)
	runFixesGit(t, dir, "add", "app.go")
	writeVerifyFixture(t, dir, false)
	_ = os.WriteFile(filepath.Join(dir, "dirty_worktree.js"), []byte("debugger;\n"), 0644)

	oldCommit := flagVerifyCommit
	oldStaged := flagStaged
	oldStrict := flagStrict
	oldSkipGuard := flagSkipGuard
	oldReport := flagReport
	defer func() {
		flagVerifyCommit = oldCommit
		flagStaged = oldStaged
		flagStrict = oldStrict
		flagSkipGuard = oldSkipGuard
		flagReport = oldReport
	}()

	flagVerifyCommit = ""
	flagStaged = true
	flagStrict = false
	flagSkipGuard = false
	flagReport = false
	if err := verifyCmd.RunE(verifyCmd, nil); err != nil {
		t.Fatalf("暂存区 app.go 与脚本干净而工作树污染失败时，--staged 应基于索引快照通过，实际 err=%v", err)
	}

	// 2. 暂存配置收紧（todo="error"）与含 TODO 的代码，而工作树仍为 todo="off" 且代码干净 -> 必须按暂存区配置拦截
	_ = os.WriteFile(filepath.Join(dir, ".agate", "config.toml"), []byte("[guard]\ntodo = \"error\"\n"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\n// TODO: staged policy check\nfunc v() int { return 3 }\n"), 0644)
	runFixesGit(t, dir, "add", ".agate/config.toml", "app.go")
	_ = os.WriteFile(filepath.Join(dir, ".agate", "config.toml"), []byte("[guard]\ntodo = \"off\"\n"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\nfunc v() int { return 3 }\n"), 0644)
	writeVerifyFixture(t, dir, true)

	if err := verifyCmd.RunE(verifyCmd, nil); err == nil {
		t.Fatalf("暂存区 .agate/config.toml 设置 todo=error 且暂存了 TODO 时，必须拦截（不得使用工作树 config）")
	}

	// 恢复两振计数避免影响第 3 步
	_ = recordVerifySuccessE(dir)

	// 3. 暂存失败的 verify 脚本而工作树脚本通过 -> 必须按暂存区失败，且生成的报告状态必须为 FAIL
	_ = os.WriteFile(filepath.Join(dir, ".agate", "config.toml"), []byte("[guard]\ntodo = \"off\"\n"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\nfunc v() int { return 4 }\n"), 0644)
	verifyScriptName := filepath.Base(writeVerifyFixture(t, dir, false))
	runFixesGit(t, dir, "add", ".agate/config.toml", "app.go", verifyScriptName)
	writeVerifyFixture(t, dir, true)

	flagReport = true
	if err := verifyCmd.RunE(verifyCmd, nil); err == nil {
		t.Fatalf("暂存区动态自检脚本失败时 --staged 必须返回错误，即使工作树脚本已改绿")
	}
	entries, _ := os.ReadDir(filepath.Join(dir, ".ai-memory", "reviews"))
	foundFail := false
	for _, ent := range entries {
		if strings.HasSuffix(ent.Name(), ".html") {
			raw, _ := os.ReadFile(filepath.Join(dir, ".ai-memory", "reviews", ent.Name()))
			if strings.Contains(string(raw), "PASS 准予交付") {
				t.Fatalf("失败的 --staged 验证不得产出 PASS 报告: %s", ent.Name())
			}
			if strings.Contains(string(raw), "FAIL 阻断拦截") {
				foundFail = true
			}
		}
	}
	if !foundFail {
		t.Fatalf("失败的 --staged --report 应生成包含 FAIL 阻断拦截 的审查报告")
	}
}

func TestVerifyG05G06G08StreakLockToolchainAndSyncBuffer(t *testing.T) {
	dir := t.TempDir()
	memDir := filepath.Join(dir, ".ai-memory")
	if err := os.MkdirAll(memDir, 0755); err != nil {
		t.Fatal(err)
	}

	// G05: corrupt streak file must fail explicitly instead of silently returning 0
	if err := os.WriteFile(filepath.Join(memDir, ".verify_streak"), []byte("not-an-int\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := verifyFailureStreakE(dir); err == nil {
		t.Fatalf("损坏的 .verify_streak 应返回错误")
	}
	_ = os.Remove(filepath.Join(memDir, ".verify_streak"))

	// G05: concurrent failure increments must not lose updates
	const n = 8
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := recordVerifyFailureE(dir); err != nil {
				t.Errorf("并发 recordVerifyFailureE 失败: %v", err)
			}
		}()
	}
	wg.Wait()
	streak, err := verifyFailureStreakE(dir)
	if err != nil {
		t.Fatalf("读取并发累计 streak 失败: %v", err)
	}
	if streak != n {
		t.Fatalf("并发累加丢失更新: 期望 %d，实际 %d", n, streak)
	}
	if err := recordVerifySuccessE(dir); err != nil {
		t.Fatalf("recordVerifySuccessE 失败: %v", err)
	}

	// G06: script exit code 3 marks skipped in default mode and failed in --strict
	skipDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(skipDir, "verify.cmd"), []byte("@echo off\r\necho [SKIP:NO_TOOLCHAIN]\r\nexit /b 3\r\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skipDir, "verify.sh"), []byte("#!/bin/sh\necho '[SKIP:NO_TOOLCHAIN]'\nexit 3\n"), 0755); err != nil {
		t.Fatal(err)
	}
	outDefault := runDynamicTestsWithOutcome(skipDir, false)
	if !outDefault.Skipped || !outDefault.Passed {
		t.Fatalf("非 strict 模式下退出码 3 应标记为 Skipped+Passed，实际 %+v", outDefault)
	}
	outStrict := runDynamicTestsWithOutcome(skipDir, true)
	if outStrict.Passed {
		t.Fatalf("--strict 模式下退出码 3 必须判定失败，实际 %+v", outStrict)
	}

	// G08: syncBuffer concurrent writes are thread-safe
	var sb syncBuffer
	var wgBuf sync.WaitGroup
	for i := 0; i < 20; i++ {
		wgBuf.Add(1)
		go func(idx int) {
			defer wgBuf.Done()
			_, _ = fmt.Fprintf(&sb, "line-%d\n", idx)
		}(i)
	}
	wgBuf.Wait()
	if len(strings.Split(strings.TrimSpace(sb.String()), "\n")) != 20 {
		t.Fatalf("syncBuffer 并发写入内容不完整: %q", sb.String())
	}
}

func TestProfileAddLocalG07PropagatesExcludeError(t *testing.T) {
	dir, _ := initFixesGitRepo(t)
	clearAgentEnvForTest(t)
	// Make .git/info/exclude a directory so ApplyPrivateExclusions fails
	excludePath := filepath.Join(dir, ".git", "info", "exclude")
	_ = os.Remove(excludePath)
	if err := os.MkdirAll(excludePath, 0755); err != nil {
		t.Fatal(err)
	}

	pCmd := newProfileCommand()
	pCmd.SetArgs([]string{"add", "mycodex", "--path", ".mycodex.md", "--source", "test", "--version", "1.0", "--local"})
	if err := pCmd.Execute(); err == nil {
		t.Fatalf(".git/info/exclude 不可写时 profile add --local 应返回错误")
	}
}

func TestTaskR03PreflightStopsBeforeRunningDynamicTests(t *testing.T) {
	dir, cleanup := initTaskTestRepo(t)
	defer cleanup()

	// Failing verify fixture should NEVER run if handover preflight fails first
	writeVerifyFixture(t, dir, false)

	// Claim task as antigravity
	rootCmd.SetArgs([]string{"task", "claim", "--agent=antigravity"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("task claim 失败: %v", err)
	}

	// Handover attempted by wrong agent "cursor" must fail at preflight WITHOUT touching verify_streak
	if err := relay.PreflightHandover(relay.HandoverOptions{
		RootDir:      dir,
		CurrentAgent: "cursor",
	}); err == nil {
		t.Fatalf("错误 agent 发起 PreflightHandover 应失败")
	}

	rootCmd.SetArgs([]string{"task", "handover", "--agent=cursor", "--to=codex", "--note=wrong-owner"})
	if err := rootCmd.Execute(); err == nil {
		t.Fatalf("task handover --agent=cursor 应返回错误")
	}
	streak, serr := verifyFailureStreakE(dir)
	if serr != nil || streak != 0 {
		t.Fatalf("预检拦截时不应执行动态测试或累加 verify_streak，实际 streak=%d err=%v", streak, serr)
	}
}

func TestCICommandE03RejectsInvalidCommitRange(t *testing.T) {
	dir, _ := initFixesGitRepo(t)
	writeVerifyFixture(t, dir, true)
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runFixesGit(t, dir, "add", ".")
	runFixesGit(t, dir, "commit", "-m", "init")

	oldBase, oldHead := flagCIBase, flagCIHead
	defer func() {
		flagCIBase = oldBase
		flagCIHead = oldHead
	}()
	flagCIBase = "no-such-base"
	flagCIHead = "HEAD"
	if err := ciVerifyCmd.RunE(ciVerifyCmd, nil); err == nil {
		t.Fatalf("无效 base commit 时 ciVerifyCmd.RunE 应返回错误")
	}
}

func TestScanS01StrictPortRegexAndUnreadableWarnings(t *testing.T) {
	dir := t.TempDir()
	ymlPath := filepath.Join(dir, "application.yml")
	content := strings.Join([]string{
		"transport: 99999",
		"report: 0",
		"server:",
		"  port: 8080",
		"\"port\": 9090",
	}, "\n")
	if err := os.WriteFile(ymlPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	ports, err := extractPortsFromFile(ymlPath, scanPortRegex)
	if err != nil {
		t.Fatalf("extractPortsFromFile 失败: %v", err)
	}
	joined := strings.Join(ports, ",")
	if strings.Contains(joined, "99999") || strings.Contains(joined, ",0") || joined == "0" {
		t.Fatalf("不应误匹配 transport/report 或越界端口: %v", ports)
	}
	if !strings.Contains(joined, "8080") || !strings.Contains(joined, "9090") {
		t.Fatalf("应提取多个有效端口 8080 和 9090，实际: %v", ports)
	}

	// Place a directory named application.yml so os.Open/Scan fails and triggers Topology.Warnings
	badDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(badDir, "application.yml"), 0755); err != nil {
		t.Fatal(err)
	}
	wd, _ := os.Getwd()
	if err := os.Chdir(badDir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(wd) }()

	topo := scanProject()
	if len(topo.Warnings) == 0 {
		t.Fatalf("读取目录型配置文件失败时应在 ProjectTopology.Warnings 记录告警")
	}
}

func TestGitInitI01RejectsSymlinkToProtectedHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		t.Skip("无法获取用户主目录")
	}
	parent := t.TempDir()
	linkPath := filepath.Join(parent, "home-link")
	if err := os.Symlink(home, linkPath); err != nil {
		// Windows without Developer Mode / SeCreateSymbolicLinkPrivilege skips cleanly
		t.Skipf("当前环境无创建 symlink 权限: %v", err)
	}
	if reason := git.AutoGitInitBlockReason(linkPath); reason == "" {
		t.Fatalf("指向受保护主目录的 symlink 应被 AutoGitInitBlockReason 拦截")
	}
}

func TestG05G06G07E03S01RemainingFixes(t *testing.T) {
	// G05: 非目录 .ai-memory 必须报错，且跨进程并发写 .verify_streak 不丢更新
	badMemDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(badMemDir, ".ai-memory"), []byte("not-a-dir"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := verifyFailureStreakE(badMemDir); err == nil {
		t.Fatalf(".ai-memory 为普通文件时 verifyFailureStreakE 必须报错")
	}
	if err := recordVerifySuccessE(badMemDir); err == nil {
		t.Fatalf(".ai-memory 为普通文件时 recordVerifySuccessE 必须报错")
	}

	// G05 跨进程验证：启动 4 个独立子进程各自累加一次失败计数，最终应为 4
	crossDir := t.TempDir()
	const procs = 4
	var wg sync.WaitGroup
	errs := make(chan error, procs)
	exePath, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < procs; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := exec.Command(exePath, "-test.run=^TestVerifyStreakHelperProcess$")
			c.Env = append(os.Environ(), "AGATE_TEST_STREAK_HELPER=1", "AGATE_TEST_STREAK_DIR="+crossDir)
			if out, runErr := c.CombinedOutput(); runErr != nil {
				errs <- fmt.Errorf("子进程失败: %v (%s)", runErr, out)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for runErr := range errs {
		t.Fatal(runErr)
	}
	gotStreak, err := verifyFailureStreakE(crossDir)
	if err != nil || gotStreak != procs {
		t.Fatalf("跨进程并发写入 .verify_streak 期望 %d，实际 got=%d err=%v", procs, gotStreak, err)
	}

	// G06: 无 [SKIP:NO_TOOLCHAIN] 标记且退出码为 3 的自定义脚本在非严格模式下必须判失败
	exit3Dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(exit3Dir, "verify.cmd"), []byte("@echo off\r\necho normal failure exit 3\r\nexit /b 3\r\n"), 0755)
	_ = os.WriteFile(filepath.Join(exit3Dir, "verify.sh"), []byte("#!/bin/sh\necho 'normal failure exit 3'\nexit 3\n"), 0755)
	exit3Outcome := runDynamicTestsWithOutcome(exit3Dir, false)
	if exit3Outcome.Passed || exit3Outcome.Skipped || exit3Outcome.Err == nil {
		t.Fatalf("无 [SKIP:NO_TOOLCHAIN] 标记且退出码 3 应判定失败而非跳过: %+v", exit3Outcome)
	}

	// G07: exclude 不可写时 profile add --local 返回错误且绝不在磁盘留下未隔离的 config.local.toml
	g07Dir, _ := initFixesGitRepo(t)
	clearAgentEnvForTest(t)
	excl := filepath.Join(g07Dir, ".git", "info", "exclude")
	_ = os.Remove(excl)
	_ = os.MkdirAll(excl, 0755)
	pCmd := newProfileCommand()
	pCmd.SetArgs([]string{"add", "mydev", "--path", ".mydev.md", "--source", "test", "--version", "1.0", "--local"})
	if err := pCmd.Execute(); err == nil {
		t.Fatalf("exclude 不可写时 profile add --local 应失败")
	}
	if _, statErr := os.Stat(filepath.Join(g07Dir, ".agate", "config.local.toml")); !os.IsNotExist(statErr) {
		t.Fatalf("隔离失败时不得在磁盘残留未隔离的 .agate/config.local.toml")
	}

	// E03 (export --staged): 非 Git 仓库执行 export --staged 应返回错误
	nonGitDir := t.TempDir()
	oldWd, _ := os.Getwd()
	_ = os.Chdir(nonGitDir)
	oldExportStaged, oldExportOut := flagExportStaged, flagExportOutput
	flagExportStaged = true
	flagExportOutput = filepath.Join(nonGitDir, "out.html")
	exportErr := exportCmd.RunE(exportCmd, nil)
	flagExportStaged = oldExportStaged
	flagExportOutput = oldExportOut
	_ = os.Chdir(oldWd)
	if exportErr == nil {
		t.Fatalf("非 Git 目录执行 export --staged 采集失败时应报错")
	}

	// E03 (ci verify --head): --head 指向脏提交而工作区/HEAD 干净时，ci verify 必须校验该提交并失败
	ciDir, _ := initFixesGitRepo(t)
	writeVerifyFixture(t, ciDir, true)
	_ = os.WriteFile(filepath.Join(ciDir, "app.js"), []byte("debugger;\n"), 0644)
	runFixesGit(t, ciDir, "add", ".")
	runFixesGit(t, ciDir, "commit", "-m", "dirty-target")
	dirtyHead := runFixesGit(t, ciDir, "rev-parse", "HEAD")

	_ = os.WriteFile(filepath.Join(ciDir, "app.js"), []byte("const clean = 1;\n"), 0644)
	runFixesGit(t, ciDir, "add", "app.js")
	runFixesGit(t, ciDir, "commit", "-m", "clean-head")
	cleanHead := runFixesGit(t, ciDir, "rev-parse", "HEAD")

	oldCIBase, oldCIHead := flagCIBase, flagCIHead
	flagCIBase = cleanHead
	flagCIHead = dirtyHead
	ciErr := ciVerifyCmd.RunE(ciVerifyCmd, nil)
	flagCIBase, flagCIHead = oldCIBase, oldCIHead
	if ciErr == nil {
		t.Fatalf("ci verify --head 指向包含 debugger 的提交 %s 时必须阻断失败", dirtyHead)
	}

	// S01: 行尾 # / // 注释中的端口描述不得误采集进端口矩阵
	s01Dir := t.TempDir()
	s01Yml := filepath.Join(s01Dir, "application.yml")
	_ = os.WriteFile(s01Yml, []byte("timeout: 30 # port: 8080\nfoo: bar // port: 9090\nserver:\n  port: 8443 # https\n"), 0644)
	ports, err := extractPortsFromFile(s01Yml, scanPortRegex)
	if err != nil {
		t.Fatal(err)
	}
	if len(ports) != 1 || ports[0] != "8443" {
		t.Fatalf("应忽略行尾注释中的伪端口并仅提取 [8443]，实际: %v", ports)
	}
}

func TestVerifyStreakHelperProcess(t *testing.T) {
	if os.Getenv("AGATE_TEST_STREAK_HELPER") != "1" {
		return
	}
	dir := os.Getenv("AGATE_TEST_STREAK_DIR")
	rounds := 1
	if raw := strings.TrimSpace(os.Getenv("AGATE_TEST_STREAK_ROUNDS")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			rounds = parsed
		}
	}
	for i := 0; i < rounds; i++ {
		if _, err := recordVerifyFailureE(dir); err != nil {
			t.Fatalf("helper recordVerifyFailureE 失败: %v", err)
		}
	}
}

func TestVerifyStreakLockCrossProcessContention(t *testing.T) {
	dir := t.TempDir()
	const procs = 6
	const rounds = 5

	exePath, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, procs)
	for i := 0; i < procs; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := exec.Command(exePath, "-test.run=^TestVerifyStreakHelperProcess$")
			c.Env = append(os.Environ(),
				"AGATE_TEST_STREAK_HELPER=1",
				"AGATE_TEST_STREAK_DIR="+dir,
				"AGATE_TEST_STREAK_ROUNDS="+strconv.Itoa(rounds),
			)
			if out, runErr := c.CombinedOutput(); runErr != nil {
				errs <- fmt.Errorf("子进程并发抢锁失败: %v (%s)", runErr, out)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for runErr := range errs {
		t.Fatal(runErr)
	}
	gotStreak, err := verifyFailureStreakE(dir)
	if err != nil || gotStreak != procs*rounds {
		t.Fatalf("跨进程高频并发写入 .verify_streak 期望 %d，实际 got=%d err=%v", procs*rounds, gotStreak, err)
	}
}

func TestVerifyCmdPropagatesFailureExitCode(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅在 Windows 下验证 verify.cmd 退出码传播")
	}
	rawVerify, err := os.ReadFile(filepath.Join("..", "verify.cmd"))
	if err != nil {
		t.Fatalf("读取根目录 verify.cmd 失败: %v", err)
	}
	tmpDir := t.TempDir()
	files := map[string]string{
		"verify.cmd":          string(rawVerify),
		"main.go":             "package main\nfunc main() {}\n",
		"go.mod":              "module dummyverify\n\ngo 1.21\n",
		"vendor/modules.txt":  "# vendor\n",
		"MAP.md":              "# MAP\n",
		"contexts/context.md": "# CONTEXT\n",
		"fail_test.go":        "package main\nimport \"testing\"\nfunc TestBoom(t *testing.T) { t.Fatal(\"boom\") }\n",
	}
	for rel, content := range files {
		full := filepath.Join(tmpDir, filepath.FromSlash(rel))
		if mkErr := os.MkdirAll(filepath.Dir(full), 0755); mkErr != nil {
			t.Fatal(mkErr)
		}
		if wErr := os.WriteFile(full, []byte(content), 0644); wErr != nil {
			t.Fatal(wErr)
		}
	}

	c := exec.Command("cmd.exe", "/c", "verify.cmd")
	c.Dir = tmpDir
	out, runErr := c.CombinedOutput()
	if runErr == nil {
		t.Fatalf("verify.cmd 单测失败时必须返回非 0 退出码，实际成功退出，输出:\n%s", out)
	}
	if !strings.Contains(string(out), "[FAIL] 单元测试执行失败") {
		t.Fatalf("verify.cmd 应输出失败标识，实际输出:\n%s", out)
	}
}
