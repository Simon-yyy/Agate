package scripts

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestBashArchiveAndMacSync(t *testing.T) {
	bash := "bash"
	if runtime.GOOS == "windows" {
		git, err := exec.LookPath("git.exe")
		if err != nil {
			t.Skip("缺少 Git Bash")
		}
		bash = filepath.Join(filepath.Dir(filepath.Dir(git)), "bin", "bash.exe")
	}
	if output, err := exec.Command(bash, "-c", "true").CombinedOutput(); err != nil {
		t.Skipf("Bash 不可用：%v %s", err, output)
	}
	root := t.TempDir()
	copyScript(t, root, "scripts/archive.sh")
	copyScript(t, root, "scripts/bump.sh")
	fixtureFile(t, root, ".go-version", "1.25.6\n")
	fixtureFile(t, root, "stubs/git", `#!/usr/bin/env bash
case "$1" in
    status) if [[ -n "$DIRTY" ]]; then echo "$DIRTY"; fi ;;
    rev-parse) echo 1122334455667788990011223344556677889900 ;;
    show) cat cmd/root.go ;;
    hash-object) if [[ "$2" == --stdin ]]; then cat >/dev/null; fi; echo mock-blob ;;
    archive)
        [[ "$3" == 1122334455667788990011223344556677889900 ]] || exit 71
        tar -cf - -C "$PWD/frozen" cmd/root.go .go-version
        ;;
    *) exit 70 ;;
esac
`)
	fixtureFile(t, root, "stubs/go", `#!/usr/bin/env bash
if [[ "$1 $2" == "env GOVERSION" ]]; then
    echo "${REPORTED_GO:-$GOTOOLCHAIN}"
    exit 0
fi
while [[ $# -gt 1 && "$1" != -o ]]; do shift; done
[[ "$1" == -o ]] || exit 2
printf '#!/usr/bin/env bash\necho "agate version 1.2.4"\n# %s-%s %s\n' "$GOOS" "$GOARCH" "$GOTOOLCHAIN" > "$2"
`)
	fixtureFile(t, root, "stubs/uname", "#!/usr/bin/env bash\necho \"$ARCH\"\n")
	// 在 GNU sed 上回放 BSD sed 的空备份后缀。
	fixtureFile(t, root, "stubs/sed", `#!/usr/bin/env bash
if [[ "$2" == -i && -z "$3" ]] && /usr/bin/sed --version >/dev/null 2>&1; then
    exec /usr/bin/sed -E -i "$4" "$5"
fi
exec /usr/bin/sed "$@"
`)
	run := func(arch, dirty string, ok bool) {
		t.Helper()
		fixtureFile(t, root, "cmd/root.go", "var version = \"1.2.3\"\n")
		cmd := exec.Command(bash, "-c", `export PATH="$PWD/stubs:$PATH" HOME="$PWD/fake-home" TMPDIR="$PWD/tmp"
mkdir -p "$TMPDIR"
OSTYPE=darwin
source scripts/bump.sh`)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "ARCH="+arch, "DIRTY="+dirty, "BASH_ENV=", "REPORTED_GO=")
		if b, err := cmd.CombinedOutput(); (err == nil) != ok {
			t.Fatalf("架构 %s 返回错误：%v %s", arch, err, b)
		}
	}
	run("arm64", "?? extra.go", false)
	if b, _ := os.ReadFile(filepath.Join(root, "cmd", "root.go")); !strings.Contains(string(b), "1.2.3") {
		t.Fatal("未跟踪文件存在时发生了版本修改")
	}
	for _, tc := range []struct{ arch, want string }{{"x86_64", "amd64"}, {"arm64", "arm64"}} {
		run(tc.arch, "", true)
		b, err := os.ReadFile(filepath.Join(root, "fake-home", ".local", "bin", "agate"))
		if err != nil || !strings.Contains(string(b), "darwin-"+tc.want+" go1.25.6") {
			t.Fatalf("本地同步架构错误：%v %s", err, b)
		}
	}
	// 归档直接入口必须从指定提交构建。工作区版本是 1.2.4，固定快照是 3.2.1。
	fixtureFile(t, root, "frozen/cmd/root.go", "var version = \"3.2.1\"\n")
	fixtureFile(t, root, "frozen/.go-version", "1.25.7\n")
	runFrozen := func(reportedGo string) ([]byte, error) {
		cmd := exec.Command(bash, "-c", `export PATH="$PWD/stubs:$PATH" HOME="$PWD/fake-home" TMPDIR="$PWD/tmp"
bash scripts/archive.sh "$1"`, "archive", archiveTestCommit)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "DIRTY=", "BASH_ENV=", "REPORTED_GO="+reportedGo)
		return cmd.CombinedOutput()
	}
	if b, err := runFrozen("go1.25.6"); err == nil {
		t.Fatalf("实际工具链与固定提交要求不符时仍成功归档：%s", b)
	}
	if _, err := os.Stat(filepath.Join(root, "bin", "v3.2.1")); !os.IsNotExist(err) {
		t.Fatalf("错误工具链生成了归档：%v", err)
	}
	if b, err := runFrozen(""); err != nil {
		t.Fatalf("固定提交归档失败：%v %s", err, b)
	}
	b, err := os.ReadFile(filepath.Join(root, "bin", "v3.2.1", "BUILD-INFO"))
	if err != nil || !strings.Contains(string(b), "commit="+archiveTestCommit) || !strings.Contains(string(b), "source=commit") || !strings.Contains(string(b), "go_version=1.25.7") {
		t.Fatalf("固定提交归档记录错误：%v %s", err, b)
	}
	// 即使遗留了 darwin/agate，也不能把缺失的新架构产物当作同步成功。
	fixtureFile(t, root, "scripts/archive.sh", "#!/usr/bin/env bash\nexit 0\n")
	fixtureFile(t, root, "bin/v1.2.4/darwin/agate", "#!/usr/bin/env bash\necho 'agate version 1.2.4'\n")
	dir := filepath.Join(root, "bin", "v1.2.4", "darwin")
	if err := os.Rename(filepath.Join(dir, "agate_arm64"), filepath.Join(dir, "disabled")); err != nil {
		t.Fatal(err)
	}
	run("arm64", "", false)
}

func fixtureFile(t *testing.T, root, name, data string) string {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func copyScript(t *testing.T, root, name string) {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("..", name))
	if err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, root, name, string(src))
}

func TestVerifyUsesExclusiveOutput(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅 Windows 执行 verify.cmd")
	}
	root := t.TempDir()
	copyScript(t, root, "verify.cmd")
	for _, name := range []string{"main.go", "go.mod", "vendor/modules.txt", "MAP.md", "contexts/context.md"} {
		fixtureFile(t, root, name, "test")
	}
	old := fixtureFile(t, root, "agate_verify_test.exe", "sentinel")
	goBin := fixtureFile(t, root, "test-go.cmd", strings.ReplaceAll(`@echo off
if "%1"=="test" exit /b 0
if not "%1"=="build" exit /b 2
:next
if "%~1"=="" exit /b 2
if "%~1"=="-o" goto :write
shift
goto :next
:write
echo %~2>"%OUT_LOG%"
echo test>"%~2"
exit /b %RESULT%
`, "\n", "\r\n"))
	var jobs []*exec.Cmd
	for i := 0; i < 2; i++ {
		c := exec.Command("cmd.exe", "/d", "/c", "verify.cmd")
		c.Dir = root
		c.Env = append(os.Environ(), "GO_BIN="+goBin, "TEMP="+root, fmt.Sprintf("RESULT=%d", i), "OUT_LOG="+filepath.Join(root, fmt.Sprintf("out%d", i)))
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		jobs = append(jobs, c)
	}
	seen := map[string]bool{}
	for i, c := range jobs {
		err := c.Wait()
		if (err != nil) != (i == 1) {
			t.Errorf("验证退出码错误：%v", err)
		}
		b, err := os.ReadFile(filepath.Join(root, fmt.Sprintf("out%d", i)))
		if err != nil {
			t.Error(err)
			continue
		}
		out := strings.TrimSpace(string(b))
		if seen[out] || filepath.Dir(filepath.Dir(out)) != root {
			t.Errorf("临时输出不独占：%s", out)
		}
		seen[out] = true
		if _, err := os.Stat(filepath.Dir(out)); !os.IsNotExist(err) {
			files, _ := os.ReadDir(filepath.Dir(out))
			t.Errorf("临时目录未清理：%s，残留 %v", out, files)
		}
	}
	if b, err := os.ReadFile(old); err != nil || string(b) != "sentinel" {
		t.Error("未知文件被修改")
	}
}

func TestBumpRefusesDirtyTreeBeforeVersionChange(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅 Windows 执行 PowerShell")
	}
	root := t.TempDir()
	copyScript(t, root, "scripts/bump.ps1")
	const original = "var version = \"1.2.3\"\n"
	version := fixtureFile(t, root, "cmd/root.go", original)
	fixtureFile(t, root, "scripts/archive.ps1", "throw 'archive must not run'")
	fixtureFile(t, root, "git.cmd", "@echo off\r\nif \"%1\"==\"status\" echo %DIRTY%\r\nexit /b 0\r\n")
	for _, dirty := range []string{" M cmd/root.go", " M main.go", "?? extra.go", "M  cmd/root.go"} {
		cmd := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", "scripts/bump.ps1")
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "PATH="+root+";"+os.Getenv("PATH"), "DIRTY="+dirty)
		output, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(output), "uncommitted") {
			t.Errorf("工作树状态 %q 未在修改前阻断：%s", dirty, output)
		}
		if data, _ := os.ReadFile(version); string(data) != original {
			t.Fatalf("工作树状态 %q 导致原版本文件被改写", dirty)
		}
	}
}
