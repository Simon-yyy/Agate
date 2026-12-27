package scripts

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const archiveTestCommit = "1122334455667788990011223344556677889900"

func archiveFixture(t *testing.T, goBody string) (*exec.Cmd, string) {
	t.Helper()
	root := t.TempDir()
	copyScript(t, root, "scripts/archive.ps1")
	fixtureFile(t, root, "cmd/root.go", "var version = \"1.2.3\"\n")
	fixtureFile(t, root, ".go-version", "1.25.6\n")
	fixtureFile(t, root, "git.cmd", "@echo off\r\nif \"%1\"==\"rev-parse\" echo "+archiveTestCommit+"\r\nexit /b 0\r\n")
	probe := `@echo off
if "%~1 %~2"=="env GOVERSION" (
    echo go1.25.6
    exit /b 0
)
`
	fakeGo := fixtureFile(t, root, "fake-go.cmd", strings.ReplaceAll(probe+goBody, "\n", "\r\n"))
	cmd := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", "scripts/archive.ps1")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PATH="+root+";"+os.Getenv("PATH"), "GO_BIN="+fakeGo)
	return cmd, root
}

func TestArchiveRejectsUnpinnedCompilerBeforeBuild(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅验证 Windows PowerShell 归档脚本")
	}
	for _, pin := range []string{"1.25", "1.25.7"} {
		t.Run(pin, func(t *testing.T) {
			cmd, root := archiveFixture(t, "echo attempted>go-attempted\nexit /b 1\n")
			fixtureFile(t, root, ".go-version", pin+"\n")
			if b, err := cmd.CombinedOutput(); err == nil {
				t.Fatalf("版本 %s 不应允许归档：%s", pin, b)
			}
			if _, err := os.Stat(filepath.Join(root, "go-attempted")); !os.IsNotExist(err) {
				t.Fatalf("版本 %s 未通过校验就开始构建：%v", pin, err)
			}
		})
	}
}

func TestArchiveStopsWhenGoBuildFails(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅验证 Windows PowerShell 归档脚本")
	}

	cmd, root := archiveFixture(t, "echo build>go-attempted\nexit /b 1\n")
	output, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("Go 构建失败时归档脚本必须返回非零退出码，输出: %s", output)
	}
	if strings.Contains(string(output), "归档完成") {
		t.Fatalf("Go 构建失败时不得报告归档完成，输出: %s", output)
	}
	if _, err := os.Stat(filepath.Join(root, "go-attempted")); err != nil {
		t.Fatalf("未到达模拟构建：%v, %s", err, output)
	}
}

func TestArchiveRecordsCommitAndHashes(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅验证 Windows PowerShell 归档脚本")
	}
	cmd, root := archiveFixture(t, `:next
if "%~1"=="" exit /b 2
if "%~1"=="-o" goto :write
shift
goto :next
:write
echo %GOOS%-%GOARCH%-%GOTOOLCHAIN%>"%~2"
exit /b 0
`)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("模拟归档失败：%v, %s", err, b)
	}
	dir := filepath.Join(root, "bin", "v1.2.3")
	info, err := os.ReadFile(filepath.Join(dir, "BUILD-INFO"))
	if err != nil || !strings.Contains(string(info), "commit="+archiveTestCommit) || !strings.Contains(string(info), "source=worktree") || !strings.Contains(string(info), "go_version=1.25.6") {
		t.Fatalf("构建记录错误：%v %s", err, info)
	}
	sums, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"windows/agate.exe", "linux/agate", "darwin/agate_amd64", "darwin/agate_arm64"} {
		b, err := os.ReadFile(filepath.Join(dir, file))
		if !strings.Contains(string(b), "go1.25.6") {
			t.Errorf("%s 未使用归档指定的工具链：%s", file, b)
		}
		if err != nil || !strings.Contains(string(sums), fmt.Sprintf("%x  %s", sha256.Sum256(b), file)) {
			t.Errorf("摘要不符：%s %v", file, err)
		}
	}
}
