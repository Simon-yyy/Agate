package cmd

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"agate/pkg/config"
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
	snapClean, _, cleanupClean, err := prepareCommitSnapshot(dir, cleanCommit)
	if err != nil {
		t.Fatalf("prepareCommitSnapshot(clean) 失败: %v", err)
	}
	outClean := runDynamicTestsWithOutcome(snapClean, false)
	cleanupClean()
	if !outClean.Passed {
		t.Fatalf("干净提交动态验证应通过，实际: %+v", outClean)
	}

	// Invalid commit must error
	if _, _, _, err := prepareCommitSnapshot(dir, "0000000000000000000000000000000000000000"); err == nil {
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

func TestVerifyG02StagedReportUsesLockedTreeSnapshot(t *testing.T) {
	dir, _ := initFixesGitRepo(t)
	_ = os.WriteFile(filepath.Join(dir, "MAP.md"), []byte("# MAP\n"), 0644)
	_ = os.MkdirAll(filepath.Join(dir, "contexts"), 0755)
	_ = os.WriteFile(filepath.Join(dir, "contexts", "context.md"), []byte("# CONTEXT\n"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\nconst marker = \"BASE_V0\"\n"), 0644)

	if runtime.GOOS == "windows" {
		script := fmt.Sprintf("@echo off\r\necho package main> \"%s\"\r\necho const marker = \"LIVE_MUTATED_V2\">> \"%s\"\r\ngit -C \"%s\" add app.go\r\nexit /b 0\r\n",
			filepath.Join(dir, "app.go"),
			filepath.Join(dir, "app.go"),
			dir,
		)
		if err := os.WriteFile(filepath.Join(dir, "verify.cmd"), []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
	} else {
		script := fmt.Sprintf("#!/usr/bin/env bash\nset -e\ncat <<'EOF' > \"%s\"\npackage main\nconst marker = \"LIVE_MUTATED_V2\"\nEOF\ngit -C \"%s\" add app.go\nexit 0\n",
			filepath.Join(dir, "app.go"),
			dir,
		)
		if err := os.WriteFile(filepath.Join(dir, "verify.sh"), []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
	}

	runFixesGit(t, dir, "add", ".")
	runFixesGit(t, dir, "commit", "-m", "base")

	// 暂存包含 SNAP_V1 的快照改动
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\nconst marker = \"SNAP_V1\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runFixesGit(t, dir, "add", "app.go")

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
	flagReport = true
	if err := verifyCmd.RunE(verifyCmd, nil); err != nil {
		t.Fatalf("verify --staged --report 执行失败: %v", err)
	}

	reviewsDir := filepath.Join(dir, ".ai-memory", "reviews")
	entries, err := os.ReadDir(reviewsDir)
	if err != nil || len(entries) == 0 {
		t.Fatalf("预期生成审查报告，实际 err=%v count=%d", err, len(entries))
	}
	rawHTML, err := os.ReadFile(filepath.Join(reviewsDir, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	htmlStr := string(rawHTML)
	if !strings.Contains(htmlStr, "SNAP_V1") {
		t.Fatalf("暂存区报告必须绑定并包含锁定快照内的 SNAP_V1")
	}
	if strings.Contains(htmlStr, "LIVE_MUTATED_V2") {
		t.Fatalf("暂存区报告不应泄露自检执行期间被篡改的 LIVE_MUTATED_V2")
	}
}

func TestVerifyG05ResumeDoesNotClearBreakerOnSkippedBranches(t *testing.T) {
	dir, _ := initFixesGitRepo(t)
	_ = os.WriteFile(filepath.Join(dir, "MAP.md"), []byte("# MAP\n"), 0644)
	_ = os.MkdirAll(filepath.Join(dir, "contexts"), 0755)
	_ = os.WriteFile(filepath.Join(dir, "contexts", "context.md"), []byte("# CONTEXT\n"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\nfunc main() {}\n"), 0644)
	runFixesGit(t, dir, "add", ".")
	runFixesGit(t, dir, "commit", "-m", "base")

	if _, err := recordVerifyFailureE(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := recordVerifyFailureE(dir); err != nil {
		t.Fatal(err)
	}

	oldCommit := flagVerifyCommit
	oldStaged := flagStaged
	oldStrict := flagStrict
	oldSkipGuard := flagSkipGuard
	oldReport := flagReport
	oldResume := flagResumeAfterBreak
	defer func() {
		flagVerifyCommit = oldCommit
		flagStaged = oldStaged
		flagStrict = oldStrict
		flagSkipGuard = oldSkipGuard
		flagReport = oldReport
		flagResumeAfterBreak = oldResume
	}()

	// 1. 空暂存区加 --resume-after-break 不得清零熔断计数，且不得打印 PASS 或返回 0
	var outBuf bytes.Buffer
	verifyCmd.SetOut(&outBuf)
	defer verifyCmd.SetOut(nil)

	flagVerifyCommit = ""
	flagStaged = true
	flagStrict = false
	flagSkipGuard = false
	flagReport = false
	flagResumeAfterBreak = true
	if err := verifyCmd.RunE(verifyCmd, nil); err == nil {
		t.Fatalf("熔断恢复态下空暂存分支必须返回错误而非成功退出")
	}
	if strings.Contains(outBuf.String(), "[PASS]") {
		t.Fatalf("熔断未解除时不得输出 [PASS]，实际输出:\n%s", outBuf.String())
	}
	if st, err := verifyFailureStreakE(dir); err != nil || st != 2 {
		t.Fatalf("空暂存 --resume-after-break 后熔断计数必须仍为 2，实际 got=%d err=%v", st, err)
	}

	// 2. [SKIP:NO_TOOLCHAIN] 跳过动态测试加 --resume-after-break 不得清零熔断计数，且不得输出 [PASS]
	skipScriptName := "verify.sh"
	skipScriptBody := "#!/usr/bin/env sh\necho \"[SKIP:NO_TOOLCHAIN]\"\nexit 3\n"
	if runtime.GOOS == "windows" {
		skipScriptName = "verify.cmd"
		skipScriptBody = "@echo off\r\necho [SKIP:NO_TOOLCHAIN]\r\nexit /b 3\r\n"
	}
	if err := os.WriteFile(filepath.Join(dir, skipScriptName), []byte(skipScriptBody), 0755); err != nil {
		t.Fatal(err)
	}
	outBuf.Reset()
	flagStaged = false
	flagSkipGuard = false
	flagResumeAfterBreak = true
	if err := verifyCmd.RunE(verifyCmd, nil); err == nil {
		t.Fatalf("熔断恢复态下跳过动态测试分支必须返回错误而非成功退出")
	}
	if strings.Contains(outBuf.String(), "[PASS]") {
		t.Fatalf("熔断未解除时 [SKIP:NO_TOOLCHAIN] 分支不得输出 [PASS]，实际输出:\n%s", outBuf.String())
	}
	if st, err := verifyFailureStreakE(dir); err != nil || st != 2 {
		t.Fatalf("跳过动态测试 --resume-after-break 后熔断计数必须仍为 2，实际 got=%d err=%v", st, err)
	}

	// 3. --skip-guard 跳过静态审计加 --resume-after-break 不得清零熔断计数，且不得输出 [PASS]
	writeVerifyFixture(t, dir, true)
	outBuf.Reset()
	flagSkipGuard = true
	flagResumeAfterBreak = true
	if err := verifyCmd.RunE(verifyCmd, nil); err == nil {
		t.Fatalf("熔断恢复态下 --skip-guard 分支必须返回错误而非成功退出")
	}
	if strings.Contains(outBuf.String(), "[PASS]") {
		t.Fatalf("熔断未解除时 --skip-guard 分支不得输出 [PASS]，实际输出:\n%s", outBuf.String())
	}
	if st, err := verifyFailureStreakE(dir); err != nil || st != 2 {
		t.Fatalf("--skip-guard --resume-after-break 后熔断计数必须仍为 2，实际 got=%d err=%v", st, err)
	}

	// 4. 去掉 --resume-after-break 仍必须被熔断阻断
	outBuf.Reset()
	flagSkipGuard = false
	flagResumeAfterBreak = false
	if err := verifyCmd.RunE(verifyCmd, nil); err == nil || !strings.Contains(err.Error(), "两振熔断已开启") {
		t.Fatalf("未完成真实全量恢复前应保持熔断阻断，实际 err=%v", err)
	}

	// 5. 静态审计与动态测试全部实际执行通过后，--resume-after-break 才清零熔断计数
	outBuf.Reset()
	flagSkipGuard = false
	flagResumeAfterBreak = true
	if err := verifyCmd.RunE(verifyCmd, nil); err != nil {
		t.Fatalf("完整静态+动态恢复验证应通过，实际 err=%v", err)
	}
	if !strings.Contains(outBuf.String(), "[PASS]") {
		t.Fatalf("完整恢复通过后应输出 [PASS]，实际输出:\n%s", outBuf.String())
	}
	if st, err := verifyFailureStreakE(dir); err != nil || st != 0 {
		t.Fatalf("完整恢复验证通过后熔断计数必须清零，实际 got=%d err=%v", st, err)
	}
}

func TestCIE03ImmutableMergeBaseAndFrozenCommitReport(t *testing.T) {
	dir, _ := initFixesGitRepo(t)
	_ = os.WriteFile(filepath.Join(dir, "MAP.md"), []byte("# MAP\n"), 0644)
	_ = os.MkdirAll(filepath.Join(dir, "contexts"), 0755)
	_ = os.WriteFile(filepath.Join(dir, "contexts", "context.md"), []byte("# CONTEXT\n"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\nfunc v() int { return 1 }\n"), 0644)
	writeVerifyFixture(t, dir, true)
	runFixesGit(t, dir, "add", ".")
	runFixesGit(t, dir, "commit", "-m", "c1-base")
	c1 := runFixesGit(t, dir, "rev-parse", "HEAD")

	// 创建并推进 main 到 c3，使 feat 的 merge-base 仍固定在 c1
	runFixesGit(t, dir, "branch", "-M", "main")
	runFixesGit(t, dir, "checkout", "-b", "feat")
	_ = os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\nfunc v() int { return 2 }\n"), 0644)
	runFixesGit(t, dir, "add", "app.go")
	runFixesGit(t, dir, "commit", "-m", "c2-feat")
	c2 := runFixesGit(t, dir, "rev-parse", "HEAD")
	c2Short := runFixesGit(t, dir, "rev-parse", "--short", c2)

	runFixesGit(t, dir, "checkout", "main")
	_ = os.WriteFile(filepath.Join(dir, "main_only.go"), []byte("package main\nfunc m() int { return 3 }\n"), 0644)
	runFixesGit(t, dir, "add", "main_only.go")
	runFixesGit(t, dir, "commit", "-m", "c3-main-advance")

	runFixesGit(t, dir, "checkout", "feat")

	// 1. GITHUB_BASE_REF=main 必须锚定不可变 merge-base (c1) 与 head (c2)，不得使用会移动的 "main"
	clearCIEnv(t)
	t.Setenv("GITHUB_BASE_REF", "main")

	base, head, src := resolveCIDiffRange(dir, "", "")
	if base != c1 || head != c2 {
		t.Fatalf("PR CI 范围应锚定 merge-base=%s 与 head=%s，实际 base=%q head=%q src=%q", c1, c2, base, head, src)
	}

	// 2. 在 feat 前进到 c4 后，GITHUB_SHA 指向较早提交 c2 时，ciVerifyCmd 必须验证并报告 c2（而非当前 HEAD c4）
	_ = os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\nfunc v() int { return 4 }\n"), 0644)
	runFixesGit(t, dir, "add", "app.go")
	runFixesGit(t, dir, "commit", "-m", "c4-feat-later")
	c4Short := runFixesGit(t, dir, "rev-parse", "--short", "HEAD")

	t.Setenv("GITHUB_BASE_REF", "")
	t.Setenv("GITHUB_SHA", c2)

	oldBase := flagCIBase
	oldHead := flagCIHead
	defer func() {
		flagCIBase = oldBase
		flagCIHead = oldHead
	}()
	flagCIBase = ""
	flagCIHead = ""
	if err := ciVerifyCmd.RunE(ciVerifyCmd, nil); err != nil {
		t.Fatalf("GITHUB_SHA 指向历史提交时 ciVerifyCmd.RunE 不应失败: %v", err)
	}

	reviewsDir := filepath.Join(dir, ".ai-memory", "reviews")
	entries, err := os.ReadDir(reviewsDir)
	if err != nil || len(entries) == 0 {
		t.Fatalf("ciVerifyCmd 应生成审查报告，实际 err=%v", err)
	}
	rawHTML, err := os.ReadFile(filepath.Join(reviewsDir, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	htmlStr := string(rawHTML)
	if !strings.Contains(htmlStr, c2Short) {
		t.Fatalf("CI 报告应记录 GITHUB_SHA 对应的短 Hash %s", c2Short)
	}
	if c4Short != c2Short && strings.Contains(htmlStr, c4Short) {
		t.Fatalf("CI 报告不应误用漂移后的工作树 HEAD %s", c4Short)
	}
}

func TestVerifyG02FrozenBaseTreeAndImmutableCommitRef(t *testing.T) {
	// 1. --staged 验证期间如果 HEAD 被外部提交移动，报告 Diff 仍必须使用最初冻结的基线树
	dir1, _ := initFixesGitRepo(t)
	_ = os.WriteFile(filepath.Join(dir1, "MAP.md"), []byte("# MAP\n"), 0644)
	_ = os.MkdirAll(filepath.Join(dir1, "contexts"), 0755)
	_ = os.WriteFile(filepath.Join(dir1, "contexts", "context.md"), []byte("# CONTEXT\n"), 0644)
	_ = os.WriteFile(filepath.Join(dir1, "app.go"), []byte("package main\nconst ver = \"BASE_V0\"\n"), 0644)
	if runtime.GOOS == "windows" {
		script := fmt.Sprintf("@echo off\r\necho package main> \"%s\"\r\necho const ver = \"SNAP_V1\">> \"%s\"\r\ngit -C \"%s\" add app.go\r\ngit -C \"%s\" commit -m \"moved-head\"\r\nexit /b 0\r\n",
			filepath.Join(dir1, "app.go"),
			filepath.Join(dir1, "app.go"),
			dir1, dir1,
		)
		_ = os.WriteFile(filepath.Join(dir1, "verify.cmd"), []byte(script), 0755)
	} else {
		script := fmt.Sprintf("#!/usr/bin/env bash\nset -e\ncat <<'EOF' > \"%s\"\npackage main\nconst ver = \"SNAP_V1\"\nEOF\ngit -C \"%s\" add app.go\ngit -C \"%s\" commit -m \"moved-head\"\nexit 0\n",
			filepath.Join(dir1, "app.go"), dir1, dir1,
		)
		_ = os.WriteFile(filepath.Join(dir1, "verify.sh"), []byte(script), 0755)
	}
	runFixesGit(t, dir1, "add", ".")
	runFixesGit(t, dir1, "commit", "-m", "base")

	_ = os.WriteFile(filepath.Join(dir1, "app.go"), []byte("package main\nconst ver = \"SNAP_V1\"\n"), 0644)
	runFixesGit(t, dir1, "add", "app.go")

	oldCommit, oldStaged, oldStrict, oldSkipGuard, oldReport := flagVerifyCommit, flagStaged, flagStrict, flagSkipGuard, flagReport
	defer func() {
		flagVerifyCommit, flagStaged, flagStrict, flagSkipGuard, flagReport = oldCommit, oldStaged, oldStrict, oldSkipGuard, oldReport
	}()

	flagVerifyCommit, flagStaged, flagStrict, flagSkipGuard, flagReport = "", true, false, false, true
	if err := verifyCmd.RunE(verifyCmd, nil); err != nil {
		t.Fatalf("--staged --report 执行失败: %v", err)
	}
	reviewsDir1 := filepath.Join(dir1, ".ai-memory", "reviews")
	entries1, err := os.ReadDir(reviewsDir1)
	if err != nil || len(entries1) == 0 {
		t.Fatalf("未生成暂存报告: err=%v", err)
	}
	html1, _ := os.ReadFile(filepath.Join(reviewsDir1, entries1[0].Name()))
	if !strings.Contains(string(html1), "SNAP_V1") || !strings.Contains(string(html1), "BASE_V0") {
		t.Fatalf("HEAD 漂移后报告 Diff 仍应对比冻结的 BASE_V0 -> SNAP_V1，实际未包含预期差异")
	}

	// 2. --commit <branch> 验证期间如果分支引用被推进，报告仍必须对应原提交而非推进后的新提交
	dir2, _ := initFixesGitRepo(t)
	_ = os.WriteFile(filepath.Join(dir2, "MAP.md"), []byte("# MAP\n"), 0644)
	_ = os.MkdirAll(filepath.Join(dir2, "contexts"), 0755)
	_ = os.WriteFile(filepath.Join(dir2, "contexts", "context.md"), []byte("# CONTEXT\n"), 0644)
	_ = os.WriteFile(filepath.Join(dir2, "svc.go"), []byte("package main\nconst tag = \"COMMIT_V1\"\n"), 0644)
	// 创建后续将推进到的独立提交对象并重置分支回 c1
	runFixesGit(t, dir2, "add", ".")
	runFixesGit(t, dir2, "commit", "-m", "v1")
	runFixesGit(t, dir2, "branch", "-M", "main")
	c1Short := runFixesGit(t, dir2, "rev-parse", "--short", "main")

	_ = os.WriteFile(filepath.Join(dir2, "svc.go"), []byte("package main\nconst tag = \"MOVED_BRANCH_V2\"\n"), 0644)
	runFixesGit(t, dir2, "add", "svc.go")
	runFixesGit(t, dir2, "commit", "-m", "v2")
	c2Full := runFixesGit(t, dir2, "rev-parse", "HEAD")
	c2Short := runFixesGit(t, dir2, "rev-parse", "--short", c2Full)
	runFixesGit(t, dir2, "reset", "--hard", c1Short)

	// 在 c1 中通过环境变量读取主仓路径和目标 SHA 后推进 refs/heads/main 到 c2Full，避免脚本内硬编码绝对路径或 c2Full/c2Short
	t.Setenv("AGATE_TEST_MUTATE_REPO", dir2)
	t.Setenv("AGATE_TEST_MUTATE_SHA", c2Full)
	if runtime.GOOS == "windows" {
		script := "@echo off\r\ngit -C \"%AGATE_TEST_MUTATE_REPO%\" update-ref refs/heads/main %AGATE_TEST_MUTATE_SHA%\r\nexit /b 0\r\n"
		_ = os.WriteFile(filepath.Join(dir2, "verify.cmd"), []byte(script), 0755)
	} else {
		script := "#!/usr/bin/env bash\ngit -C \"$AGATE_TEST_MUTATE_REPO\" update-ref refs/heads/main \"$AGATE_TEST_MUTATE_SHA\"\n"
		_ = os.WriteFile(filepath.Join(dir2, "verify.sh"), []byte(script), 0755)
	}
	runFixesGit(t, dir2, "add", ".")
	runFixesGit(t, dir2, "commit", "--amend", "--no-edit")
	c1AmendedShort := runFixesGit(t, dir2, "rev-parse", "--short", "HEAD")

	flagVerifyCommit, flagStaged, flagStrict, flagSkipGuard, flagReport = "main", false, false, false, true
	if err := verifyCmd.RunE(verifyCmd, nil); err != nil {
		t.Fatalf("--commit main --report 执行失败: %v", err)
	}
	reviewsDir2 := filepath.Join(dir2, ".ai-memory", "reviews")
	entries2, err := os.ReadDir(reviewsDir2)
	if err != nil || len(entries2) == 0 {
		t.Fatalf("未生成提交报告: err=%v", err)
	}
	html2Bytes, _ := os.ReadFile(filepath.Join(reviewsDir2, entries2[0].Name()))
	html2 := string(html2Bytes)
	if !strings.Contains(html2, c1AmendedShort) || !strings.Contains(html2, "COMMIT_V1") {
		t.Fatalf("分支引用被推进后报告仍应绑定原提交 %s 与 COMMIT_V1", c1AmendedShort)
	}
	if strings.Contains(html2, "MOVED_BRANCH_V2") || (c2Short != c1AmendedShort && strings.Contains(html2, c2Short)) {
		t.Fatalf("分支引用被推进后报告不得切换到新提交 %s / MOVED_BRANCH_V2", c2Short)
	}
}

func TestCIE03PRBaseSHAAndHeadDirtyWorktreeIsolation(t *testing.T) {
	dir, _ := initFixesGitRepo(t)
	_ = os.WriteFile(filepath.Join(dir, "MAP.md"), []byte("# MAP\n"), 0644)
	_ = os.MkdirAll(filepath.Join(dir, "contexts"), 0755)
	_ = os.WriteFile(filepath.Join(dir, "contexts", "context.md"), []byte("# CONTEXT\n"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\nfunc v() int { return 1 }\n"), 0644)
	writeVerifyFixture(t, dir, true)
	runFixesGit(t, dir, "add", ".")
	runFixesGit(t, dir, "commit", "-m", "base-c1")
	c1 := runFixesGit(t, dir, "rev-parse", "HEAD")
	runFixesGit(t, dir, "branch", "-M", "main")

	// 新建 feat 提交 c2，然后让 main 前进到 c3
	runFixesGit(t, dir, "checkout", "-b", "feat")
	_ = os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\nfunc v() int { return 2 }\n"), 0644)
	runFixesGit(t, dir, "add", "app.go")
	runFixesGit(t, dir, "commit", "-m", "feat-c2")
	c2 := runFixesGit(t, dir, "rev-parse", "HEAD")

	// 将不可变 PR 基线写入 GITHUB_EVENT_PATH，同时清掉或污染 GITHUB_BASE_REF 验证优先使用事件 SHA
	clearCIEnv(t)
	eventPath := filepath.Join(t.TempDir(), "event.json")
	_ = os.WriteFile(eventPath, []byte(fmt.Sprintf(`{"pull_request":{"base":{"sha":%q},"head":{"sha":%q}}}`, c1, c2)), 0644)
	t.Setenv("GITHUB_EVENT_PATH", eventPath)
	t.Setenv("GITHUB_BASE_REF", "nonexistent-branch")

	base, head, _ := resolveCIDiffRange(dir, "", "")
	if base != c1 || head != c2 {
		t.Fatalf("应优先使用 GITHUB_EVENT_PATH 中的不可变 PR SHA: want=(%s,%s), got=(%s,%s)", c1, c2, base, head)
	}

	// 2. CI 目标恰好等于当前 HEAD，而工作树存在未提交脏文件（debugger;）时，必须隔离校验 HEAD 提交而非工作树
	t.Setenv("GITHUB_EVENT_PATH", "")
	t.Setenv("GITHUB_SHA", c2)
	_ = os.WriteFile(filepath.Join(dir, "dirty.js"), []byte("debugger;\n"), 0644)

	oldBase, oldHead := flagCIBase, flagCIHead
	defer func() { flagCIBase, flagCIHead = oldBase, oldHead }()
	flagCIBase, flagCIHead = "", ""
	if err := ciVerifyCmd.RunE(ciVerifyCmd, nil); err != nil {
		t.Fatalf("CI 目标等于 HEAD 时必须验证干净的 HEAD 提交快照而非未提交脏工作树，实际失败: %v", err)
	}

	// 3. 当 CI 环境变量给出不可解析的目标提交时，必须报错阻断，严禁回退验证工作树
	t.Setenv("GITHUB_SHA", "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef")
	if err := ciVerifyCmd.RunE(ciVerifyCmd, nil); err == nil || !strings.Contains(err.Error(), "拒绝回退至当前工作树") {
		t.Fatalf("GITHUB_SHA 指向不存在提交时应报错阻断并拒绝回退工作树，实际 err=%v", err)
	}
	t.Setenv("GITHUB_SHA", "")
	t.Setenv("CI_COMMIT_SHA", "cafebabecafebabecafebabecafebabecafebabe")
	if err := ciVerifyCmd.RunE(ciVerifyCmd, nil); err == nil || !strings.Contains(err.Error(), "拒绝回退至当前工作树") {
		t.Fatalf("CI_COMMIT_SHA 指向不存在提交时应报错阻断并拒绝回退工作树，实际 err=%v", err)
	}
}

func TestTaskDoneE02MessagesForPartialAndSkippedModes(t *testing.T) {
	t.Setenv("AGATE_SESSION_ID", "test-e02-session")
	// 1. --skip-verify 归档不得输出“具备正式上线/合并条件”
	dir1, _ := initFixesGitRepo(t)
	_ = os.MkdirAll(filepath.Join(dir1, ".git", "info"), 0755)
	_ = os.WriteFile(filepath.Join(dir1, ".git", "info", "exclude"), []byte("TASK.md\n.ai-memory/\n"), 0644)
	_ = os.WriteFile(filepath.Join(dir1, "MAP.md"), []byte("# MAP\n"), 0644)
	_ = os.MkdirAll(filepath.Join(dir1, "contexts"), 0755)
	_ = os.WriteFile(filepath.Join(dir1, "contexts", "context.md"), []byte("# CONTEXT\n"), 0644)
	if _, _, err := relay.ClaimTaskWithRole(dir1, "codex", relay.RoleDev, false); err != nil {
		t.Fatal(err)
	}
	var out1 bytes.Buffer
	taskDoneCmd.SetOut(&out1)
	defer taskDoneCmd.SetOut(nil)

	oldAgent, oldRole, oldNote, oldSkip, oldForce := flagTaskAgent, flagTaskRole, flagTaskNote, flagTaskSkipVerify, flagTaskForce
	defer func() {
		flagTaskAgent, flagTaskRole, flagTaskNote, flagTaskSkipVerify, flagTaskForce = oldAgent, oldRole, oldNote, oldSkip, oldForce
		if f := taskDoneCmd.Flags().Lookup("agent"); f != nil {
			f.Changed = false
		}
	}()

	_ = taskDoneCmd.Flags().Set("agent", "codex")
	flagTaskAgent, flagTaskRole, flagTaskNote, flagTaskSkipVerify, flagTaskForce = "codex", relay.RoleDev, "应急归档", true, false
	if err := taskDoneCmd.RunE(taskDoneCmd, nil); err != nil {
		t.Fatalf("task done --skip-verify 失败: %v", err)
	}
	msg1 := out1.String()
	if !strings.Contains(msg1, "SKIPPED") || !strings.Contains(msg1, "不具备正式上线/合并条件") {
		t.Fatalf("task done --skip-verify 输出应明确警示不具备上线/合并条件，实际:\n%s", msg1)
	}

	// 2. 无测试套件（static_only）归档不得输出“已具备正式上线/合并条件”
	dir2, _ := initFixesGitRepo(t)
	_ = os.MkdirAll(filepath.Join(dir2, ".git", "info"), 0755)
	_ = os.WriteFile(filepath.Join(dir2, ".git", "info", "exclude"), []byte("TASK.md\n.ai-memory/\n"), 0644)
	_ = os.WriteFile(filepath.Join(dir2, "MAP.md"), []byte("# MAP\n"), 0644)
	_ = os.MkdirAll(filepath.Join(dir2, "contexts"), 0755)
	_ = os.WriteFile(filepath.Join(dir2, "contexts", "context.md"), []byte("# CONTEXT\n"), 0644)
	if _, _, err := relay.ClaimTaskWithRole(dir2, "codex", relay.RoleDev, false); err != nil {
		t.Fatal(err)
	}
	var out2 bytes.Buffer
	taskDoneCmd.SetOut(&out2)
	flagTaskAgent, flagTaskRole, flagTaskNote, flagTaskSkipVerify, flagTaskForce = "codex", relay.RoleDev, "纯静态归档", false, false
	if err := taskDoneCmd.RunE(taskDoneCmd, nil); err != nil {
		t.Fatalf("task done static_only 失败: %v", err)
	}
	msg2 := out2.String()
	if !strings.Contains(msg2, "PARTIAL") || !strings.Contains(msg2, "不可仅凭本次归档判定具备正式上线/合并条件") {
		t.Fatalf("task done static_only 输出应明确标示 PARTIAL 且禁止宣称可上线，实际:\n%s", msg2)
	}
}

func TestVerifyConfigCommandsAndPriority(t *testing.T) {
	// 1. 配置 [verify] commands 串行执行通过
	dir1 := t.TempDir()
	cfg1 := config.VerifyConfig{Commands: []string{"echo step-one", "echo step-two"}}
	out1 := runDynamicTestsWithConfig(dir1, false, cfg1)
	if !out1.Passed || out1.Skipped || out1.Err != nil {
		t.Fatalf("[verify] 正常命令应执行通过: %+v", out1)
	}
	if !strings.Contains(out1.Summary, "step-one") || !strings.Contains(out1.Summary, "step-two") {
		t.Fatalf("[verify] 摘要应保留各条命令输出，实际:\n%s", out1.Summary)
	}

	// 2. 任一条命令非零退出必须失败
	cfgFail := config.VerifyConfig{Commands: []string{"echo step-ok", "exit 2"}}
	outFail := runDynamicTestsWithConfig(dir1, false, cfgFail)
	if outFail.Passed || outFail.Err == nil {
		t.Fatalf("[verify] 命令失败时必须阻断: %+v", outFail)
	}

	// 3. [verify] 命令输出 [SKIP:NO_TOOLCHAIN] 并退出 3 时，必须标记 dynamicSkipNoToolchain
	skipCmd := `echo [SKIP:NO_TOOLCHAIN] && exit 3`
	if runtime.GOOS != "windows" {
		skipCmd = `echo "[SKIP:NO_TOOLCHAIN]" && exit 3`
	}
	outSkip := runDynamicTestsWithConfig(dir1, false, config.VerifyConfig{Commands: []string{skipCmd}})
	if !outSkip.Passed || !outSkip.Skipped || outSkip.SkipReason != dynamicSkipNoToolchain {
		t.Fatalf("[verify] [SKIP:NO_TOOLCHAIN] 应标记 no_toolchain: %+v", outSkip)
	}
	outSkipStrict := runDynamicTestsWithConfig(dir1, true, config.VerifyConfig{Commands: []string{skipCmd}})
	if outSkipStrict.Passed || !outSkipStrict.Skipped || outSkipStrict.SkipReason != dynamicSkipNoToolchain || outSkipStrict.Err == nil {
		t.Fatalf("严格模式必须拦截 [verify] [SKIP:NO_TOOLCHAIN]: %+v", outSkipStrict)
	}

	// 4. 根目录 verify.cmd/verify.sh 优先于 [verify] 配置
	dir2 := t.TempDir()
	scriptName := "verify.sh"
	scriptBody := "#!/bin/sh\necho from-root-script\nexit 0\n"
	if runtime.GOOS == "windows" {
		scriptName = "verify.cmd"
		scriptBody = "@echo off\r\necho from-root-script\r\nexit /b 0\r\n"
	}
	if err := os.WriteFile(filepath.Join(dir2, scriptName), []byte(scriptBody), 0755); err != nil {
		t.Fatal(err)
	}
	outPri := runDynamicTestsWithConfig(dir2, false, config.VerifyConfig{Commands: []string{"echo from-config"}})
	if !outPri.Passed || !strings.Contains(outPri.Summary, "from-root-script") || strings.Contains(outPri.Summary, "from-config") {
		t.Fatalf("根目录脚本应优先于 [verify] 配置执行: %+v", outPri)
	}
}

func TestInspectFrameworkTestMultiLanguageMatrix(t *testing.T) {
	t.Run("supported_frameworks_detected", func(t *testing.T) {
		// Gradle
		gradleDir := t.TempDir()
		_ = os.WriteFile(filepath.Join(gradleDir, "build.gradle"), []byte("plugins { id 'java' }\n"), 0644)
		if cand, ok := inspectFrameworkTest(gradleDir); !ok || cand.name != "Gradle" || cand.command != "gradle" {
			t.Fatalf("Gradle 探测异常: ok=%v cand=%+v", ok, cand)
		}

		// Rust
		rustDir := t.TempDir()
		_ = os.WriteFile(filepath.Join(rustDir, "Cargo.toml"), []byte("[package]\nname=\"demo\"\n"), 0644)
		if cand, ok := inspectFrameworkTest(rustDir); !ok || cand.name != "Rust" || cand.command != "cargo" {
			t.Fatalf("Rust 探测异常: ok=%v cand=%+v", ok, cand)
		}

		// Python (pytest.ini / pyproject.toml / tests/test_*.py)
		pyIniDir := t.TempDir()
		_ = os.WriteFile(filepath.Join(pyIniDir, "pytest.ini"), []byte("[pytest]\n"), 0644)
		if cand, ok := inspectFrameworkTest(pyIniDir); !ok || cand.name != "Python" || cand.command != "pytest" {
			t.Fatalf("Python pytest.ini 探测异常: ok=%v cand=%+v", ok, cand)
		}
		pyTomlDir := t.TempDir()
		_ = os.WriteFile(filepath.Join(pyTomlDir, "pyproject.toml"), []byte("[tool.pytest.ini_options]\ntestpaths=[\"tests\"]\n"), 0644)
		if cand, ok := inspectFrameworkTest(pyTomlDir); !ok || cand.name != "Python" {
			t.Fatalf("Python pyproject.toml 探测异常: ok=%v cand=%+v", ok, cand)
		}
		pyTestsDir := t.TempDir()
		_ = os.MkdirAll(filepath.Join(pyTestsDir, "tests"), 0755)
		_ = os.WriteFile(filepath.Join(pyTestsDir, "tests", "test_sample.py"), []byte("def test_ok(): assert True\n"), 0644)
		candPy, ok := inspectFrameworkTest(pyTestsDir)
		if !ok || candPy.name != "Python" || len(candPy.fallbacks) == 0 {
			t.Fatalf("Python tests/test_*.py 应命中并带 Python 模块回退: ok=%v cand=%+v", ok, candPy)
		}

		// .NET SDK test project
		dotnetDir := t.TempDir()
		_ = os.MkdirAll(filepath.Join(dotnetDir, "MyApp.Tests"), 0755)
		_ = os.WriteFile(filepath.Join(dotnetDir, "MyApp.Tests", "MyApp.Tests.csproj"), []byte("<Project><ItemGroup><PackageReference Include=\"Microsoft.NET.Test.Sdk\" Version=\"17.0.0\" /></ItemGroup></Project>"), 0644)
		if cand, ok := inspectFrameworkTest(dotnetDir); !ok || cand.name != ".NET" || cand.command != "dotnet" {
			t.Fatalf(".NET 测试工程探测异常: ok=%v cand=%+v", ok, cand)
		}

		// PHP
		phpDir := t.TempDir()
		_ = os.WriteFile(filepath.Join(phpDir, "phpunit.xml"), []byte("<phpunit/>\n"), 0644)
		if cand, ok := inspectFrameworkTest(phpDir); !ok || cand.name != "PHP" || cand.command != "phpunit" {
			t.Fatalf("PHP 探测异常: ok=%v cand=%+v", ok, cand)
		}
	})

	t.Run("plain_scripts_and_non_test_dotnet_not_falsely_matched", func(t *testing.T) {
		// 仅含工具脚本的 Python 仓库不得误命中
		plainPyDir := t.TempDir()
		_ = os.MkdirAll(filepath.Join(plainPyDir, "tools"), 0755)
		_ = os.WriteFile(filepath.Join(plainPyDir, "tools", "helper.py"), []byte("print('hi')\n"), 0644)
		if cand, ok := inspectFrameworkTest(plainPyDir); ok {
			t.Fatalf("无测试入口的普通 Python 目录不应误命中框架测试: %+v", cand)
		}

		// 不含测试包的传统 .NET 工程不得误命中
		plainNetDir := t.TempDir()
		_ = os.WriteFile(filepath.Join(plainNetDir, "App.csproj"), []byte("<Project><PropertyGroup><TargetFramework>net48</TargetFramework></PropertyGroup></Project>"), 0644)
		if cand, ok := inspectFrameworkTest(plainNetDir); ok {
			t.Fatalf("不含测试依赖的 .NET 工程不应误命中 dotnet test: %+v", cand)
		}
	})
}

func TestVerifyResumeAfterBreakNoTestSuiteVsNoToolchain(t *testing.T) {
	// 场景 1：非严格无测试套件工程（如 .NET 4.x + 非标准 Python 脚本）触发熔断后，
	// Phase 0 静态合规通过时执行 --resume-after-break 应解除熔断并清零计数，且报告诚实标示未执行动态测试。
	dir, _ := initFixesGitRepo(t)
	_ = os.WriteFile(filepath.Join(dir, "MAP.md"), []byte("# MAP\n"), 0644)
	_ = os.MkdirAll(filepath.Join(dir, "contexts"), 0755)
	_ = os.WriteFile(filepath.Join(dir, "contexts", "context.md"), []byte("# CONTEXT\n"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "App.csproj"), []byte("<Project><PropertyGroup><TargetFramework>net48</TargetFramework></PropertyGroup></Project>"), 0644)
	_ = os.MkdirAll(filepath.Join(dir, "tools"), 0755)
	_ = os.WriteFile(filepath.Join(dir, "tools", "run.py"), []byte("print('ok')\n"), 0644)
	runFixesGit(t, dir, "add", ".")
	runFixesGit(t, dir, "commit", "-m", "base")

	setStreakTwo := func(targetDir string) {
		_ = recordVerifySuccessE(targetDir)
		if _, err := recordVerifyFailureE(targetDir); err != nil {
			t.Fatal(err)
		}
		if _, err := recordVerifyFailureE(targetDir); err != nil {
			t.Fatal(err)
		}
	}

	oldCommit := flagVerifyCommit
	oldStaged := flagStaged
	oldStrict := flagStrict
	oldSkipGuard := flagSkipGuard
	oldReport := flagReport
	oldResume := flagResumeAfterBreak
	oldStaticOnly := flagStaticOnly
	defer func() {
		flagVerifyCommit = oldCommit
		flagStaged = oldStaged
		flagStrict = oldStrict
		flagSkipGuard = oldSkipGuard
		flagReport = oldReport
		flagResumeAfterBreak = oldResume
		flagStaticOnly = oldStaticOnly
	}()

	var outBuf bytes.Buffer
	verifyCmd.SetOut(&outBuf)
	defer verifyCmd.SetOut(nil)

	// 场景 2（前置边界）：即使无测试套件，严格模式/空暂存/--skip-guard/--static-only 仍严禁解除熔断
	for _, tc := range []struct {
		name       string
		staged     bool
		strict     bool
		skipGuard  bool
		staticOnly bool
		wantStreak int
	}{
		{"strict", false, true, false, false, 3},
		{"empty_staged", true, false, false, false, 2},
		{"skip_guard", false, false, true, false, 2},
		{"static_only", false, false, false, true, 2},
	} {
		setStreakTwo(dir)
		outBuf.Reset()
		flagVerifyCommit = ""
		flagStaged = tc.staged
		flagStrict = tc.strict
		flagSkipGuard = tc.skipGuard
		flagStaticOnly = tc.staticOnly
		flagReport = false
		flagResumeAfterBreak = true
		if err := verifyCmd.RunE(verifyCmd, nil); err == nil {
			t.Fatalf("边界场景 %s 在 streak=2 时不得通过 --resume-after-break 解除熔断", tc.name)
		}
		if st, err := verifyFailureStreakE(dir); err != nil || st != tc.wantStreak {
			t.Fatalf("边界场景 %s 后熔断计数必须保持 %d，实际 got=%d err=%v", tc.name, tc.wantStreak, st, err)
		}
	}

	// 场景 1 验证：正常非严格 --resume-after-break --report 解除熔断
	setStreakTwo(dir)
	outBuf.Reset()
	flagVerifyCommit = ""
	flagStaged = false
	flagStrict = false
	flagSkipGuard = false
	flagStaticOnly = false
	flagReport = true
	flagResumeAfterBreak = true
	if err := verifyCmd.RunE(verifyCmd, nil); err != nil {
		t.Fatalf("非严格无测试套件工程在 Phase 0 通过后 --resume-after-break 应解除熔断，实际 err=%v", err)
	}
	if !strings.Contains(outBuf.String(), "[PASS]") || !strings.Contains(outBuf.String(), "已按人工指令解除两振熔断") {
		t.Fatalf("解除熔断应输出 [PASS] 与提示信息，实际:\n%s", outBuf.String())
	}
	if st, err := verifyFailureStreakE(dir); err != nil || st != 0 {
		t.Fatalf("解除熔断后计数必须清零，实际 got=%d err=%v", st, err)
	}
	reviews, err := os.ReadDir(filepath.Join(dir, ".ai-memory", "reviews"))
	if err != nil || len(reviews) == 0 {
		t.Fatalf("预期生成报告: err=%v count=%d", err, len(reviews))
	}
	reportHTML, err := os.ReadFile(filepath.Join(dir, ".ai-memory", "reviews", reviews[len(reviews)-1].Name()))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(reportHTML), "PARTIAL") || !strings.Contains(string(reportHTML), "未执行动态测试") {
		t.Fatalf("无测试套件解除熔断生成的报告必须诚实标示 PARTIAL 且未执行动态测试")
	}

	// 场景 3：项目明确有测试框架配置（如 Cargo.toml），但环境缺少工具链 (no_toolchain) 时仍严禁解除熔断
	dirNoTool, _ := initFixesGitRepo(t)
	_ = os.WriteFile(filepath.Join(dirNoTool, "MAP.md"), []byte("# MAP\n"), 0644)
	_ = os.MkdirAll(filepath.Join(dirNoTool, "contexts"), 0755)
	_ = os.WriteFile(filepath.Join(dirNoTool, "contexts", "context.md"), []byte("# CONTEXT\n"), 0644)
	_ = os.WriteFile(filepath.Join(dirNoTool, "Cargo.toml"), []byte("[package]\nname=\"demo\"\n"), 0644)
	runFixesGit(t, dirNoTool, "add", ".")
	runFixesGit(t, dirNoTool, "commit", "-m", "base")
	setStreakTwo(dirNoTool)

	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(gitBin))
	if _, lookErr := exec.LookPath("cargo"); lookErr == nil {
		t.Skip("当前测试 PATH 隔离目录下仍包含 cargo，跳过缺工具链模拟")
	}

	outBuf.Reset()
	flagVerifyCommit = ""
	flagStaged = false
	flagStrict = false
	flagSkipGuard = false
	flagStaticOnly = false
	flagReport = false
	flagResumeAfterBreak = true
	if err := verifyCmd.RunE(verifyCmd, nil); err == nil {
		t.Fatalf("命中 Cargo.toml 但缺少 cargo 工具链时，--resume-after-break 必须继续拦截")
	}
	if st, err := verifyFailureStreakE(dirNoTool); err != nil || st != 2 {
		t.Fatalf("缺工具链场景下熔断计数必须保持 2，实际 got=%d err=%v", st, err)
	}
}

func TestGitInitWindowsJunctionToProtectedHome(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅 Windows 支持目录联接")
	}
	isolateGlobalGitConfig(t)
	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := os.Mkdir(home, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("GIT_CEILING_DIRECTORIES", root)
	c := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", "alias", "home")
	c.Dir = root
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("建立测试联接失败 %v %s", err, out)
	}
	link := filepath.Join(root, "alias")
	physical, err := git.ResolvePhysicalDir(link)
	if err != nil || !strings.EqualFold(home, physical) {
		t.Fatalf("联接未解析到临时主目录 %q %v", physical, err)
	}
	if git.AutoGitInitBlockReason(link) == "" {
		t.Fatal("用户主目录联接必须阻止初始化")
	}
}
