package cmd

import (
	"agate/pkg/config"
	"agate/pkg/verification"
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestReviewMixedFramework(t *testing.T) {
	d := t.TempDir()
	for file, body := range map[string]string{"package.json": "{}", "go.mod": "module sample"} {
		if err := os.WriteFile(filepath.Join(d, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if c, ok := inspectFrameworkTest(d); !ok || c.name != "Go" {
		t.Errorf("无 npm 测试不应遮蔽 Go: %+v", c)
	}
	if err := os.WriteFile(filepath.Join(d, "package.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if out := runDynamicTestsWithOutcome(d, false); out.Passed || out.Err == nil || out.Skipped || out.Executed || out.Status != verification.TestInvalidConfig {
		t.Error("清单损坏时不能按无测试处理")
	}
}

func TestReviewConfigOutput(t *testing.T) {
	out := runDynamicTestsWithConfig(t.TempDir(), false, config.VerifyConfig{Commands: []string{"exit 2 ignored-private-argument"}})
	if out.Err == nil || strings.Contains(out.Summary+out.Err.Error(), "ignored-private-argument") {
		t.Error("失败日志中不应出现完整命令参数")
	}
	if text := safeTestOutput("private-placeholder", "sample --token private-placeholder"); strings.Contains(text, "private-placeholder") {
		t.Error("带敏感选项的命令不得透传参数值")
	}
	var log syncBuffer
	_, _ = log.Write([]byte(strings.Repeat("a", 1<<20) + "\nend"))
	if text := log.String(); len(text) > 128<<10 || !strings.HasSuffix(text, "end") {
		t.Error("日志尾部必须有限且保留最新内容")
	}
}
func TestReviewBuildInputs(t *testing.T) {
	for _, p := range []string{"cmake/CMakeLists.txt", "requirements-dev.txt", "constraints.txt", "requirements/base.txt", "meson_options.txt"} {
		if isPureDocPath(p) {
			t.Errorf("构建输入不得仅跑静态检查 %s", p)
		}
	}
}

func TestReviewConcurrentRecovery(t *testing.T) {
	d := t.TempDir()
	if recordVerifyFailure(d) != 1 {
		t.Fatal("第一次失败未记录")
	}
	_, gen, err := beginVerification(d)
	if err != nil {
		t.Fatal(err)
	}
	if recordVerifyFailure(d) != 2 {
		t.Fatal("第二次失败未记录")
	}
	if err := recordCurrentSuccessE(d, gen); err == nil || verifyFailureStreak(d) != 2 {
		t.Error("过期成功不得清除后来失败")
	}
	_, newGen, err := beginVerification(d)
	if err != nil {
		t.Fatal(err)
	}
	if err := recordCurrentSuccessE(d, newGen); err != nil || verifyFailureStreak(d) != 0 {
		t.Errorf("当前代次可解除熔断 %v", err)
	}
}

func TestReviewNoSuiteCannotClearOneFailure(t *testing.T) {
	root, cleanup := initTestGitRepo(t)
	defer cleanup()
	if recordVerifyFailure(root) != 1 {
		t.Fatal("计数未创建")
	}
	rootCmd.SetArgs([]string{"verify"})
	if err := rootCmd.Execute(); err != nil || verifyFailureStreak(root) != 1 {
		t.Fatalf("一般无套件验证应保留计数 %v", err)
	}
}
func TestReviewFailedDiffBlocksSuccess(t *testing.T) {
	root, cleanup := initTestGitRepo(t)
	defer cleanup()
	writeVerifyFixture(t, root, true)
	prevBase, prevHead := flagVerifyDiffBase, flagVerifyDiffHead
	oldOut := rootCmd.OutOrStdout()
	defer func() { flagVerifyDiffBase, flagVerifyDiffHead = prevBase, prevHead; rootCmd.SetOut(oldOut) }()
	flagVerifyDiffBase, flagVerifyDiffHead = "missing-base", "missing-head"
	var buf bytes.Buffer
	rootCmd.SetOut(&buf)
	if recordVerifyFailure(root) != 1 {
		t.Fatal("计数未创建")
	}
	rootCmd.SetArgs([]string{"verify", "--report", "--strict"})
	if err := rootCmd.Execute(); err == nil || strings.Contains(buf.String(), "[PASS]") || verifyFailureStreak(root) != 1 {
		t.Fatalf("报告采集失败应阻止 PASS 和计数清零 %v", err)
	}
}
func TestReviewFrameworkRunners(t *testing.T) {
	makeRunner := func(dir, name, body string) {
		t.Helper()
		if runtime.GOOS == "windows" {
			name += ".cmd"
			body = "@echo off\r\n" + strings.ReplaceAll(body, "\n", "\r\n")
		} else {
			body = "#!/bin/sh\n" + body
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	bin := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("PATH", bin+";"+filepath.Join(os.Getenv("SystemRoot"), "System32"))
	} else {
		t.Setenv("PATH", bin)
	}
	if err := os.WriteFile(filepath.Join(dir, "pytest.ini"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	makeRunner(bin, "python", "exit 1\n")
	if out := runDynamicTestsWithOutcome(dir, true); out.Status != verification.TestNoToolchain {
		t.Errorf("无 pytest 模块不得用 unittest 代替 %+v", out)
	}
	makeRunner(bin, "pytest", "exit 5\n")
	if out := runDynamicTestsWithOutcome(dir, false); out.Status != verification.TestNoCases || out.Err == nil {
		t.Errorf("没有用例必须失败 %+v", out)
	}
	dotnet := t.TempDir()
	for _, name := range []string{"A", "B"} {
		if err := os.Mkdir(filepath.Join(dotnet, name), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dotnet, name, name+".csproj"), []byte("<PackageReference Include=\"xunit\"/>"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	script := "echo \"$2\" >> called.log\nif [ \"$2\" = B/B.csproj ]; then exit 7; fi\n"
	if runtime.GOOS == "windows" {
		script = "echo %2 >>called.log\nif \"%2\"==\"B\\B.csproj\" exit /b 7\nexit /b 0\n"
	}
	makeRunner(bin, "dotnet", script)
	r := runDynamicTestsWithOutcome(dotnet, true)
	log, err := os.ReadFile(filepath.Join(dotnet, "called.log"))
	if err != nil || !r.Executed || r.Status != verification.TestFailed || strings.Join(strings.Fields(filepath.ToSlash(string(log))), " ") != "A/A.csproj B/B.csproj" {
		t.Errorf("子项目必须按路径逐个验证 %+v %v %q", r, err, log)
	}
}

func TestReviewSplitMarker(t *testing.T) {
	var buf syncBuffer
	_, _ = buf.Write([]byte("[SKIP:NO_"))
	_, _ = buf.Write([]byte("TOOLCHAIN]\n" + strings.Repeat("line\n", 20000)))
	if !buf.marked || strings.Contains(buf.String(), skipMarker) {
		t.Error("跳过标记识别不能依赖尾部截断")
	}
	if s := safeTestOutput("args --token sample-private-value", ""); strings.Contains(s, "sample-private-value") {
		t.Error("参数未脱敏")
	}
}
