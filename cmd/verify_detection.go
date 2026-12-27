package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func hasCustomScriptFile(dir string) bool {
	base := "."
	if dir != "" {
		base = dir
	}
	if runtime.GOOS == "windows" {
		for _, name := range []string{"verify.cmd", "verify.bat"} {
			if _, err := os.Stat(filepath.Join(base, name)); err == nil {
				return true
			}
		}
	}
	if _, err := os.Stat(filepath.Join(base, "verify.sh")); err == nil {
		return true
	}
	return false
}

func detectCustomScript(dir ...string) (script, shell string, args []string) {
	base := "."
	if len(dir) > 0 && dir[0] != "" {
		base = dir[0]
	}
	if runtime.GOOS == "windows" {
		if _, err := os.Stat(filepath.Join(base, "verify.cmd")); err == nil {
			return "verify.cmd", "cmd.exe", []string{"/c", "verify.cmd"}
		}
		if _, err := os.Stat(filepath.Join(base, "verify.bat")); err == nil {
			return "verify.bat", "cmd.exe", []string{"/c", "verify.bat"}
		}
	}

	if _, err := os.Stat(filepath.Join(base, "verify.sh")); err == nil {
		if runtime.GOOS == "windows" {
			if bashUsable() {
				return "verify.sh", "bash", []string{"verify.sh"}
			}
			fmt.Fprintln(rootCmd.OutOrStdout(), "\033[93m[提示] 检测到 verify.sh，但当前 Windows Bash/WSL 不可用，平滑回退至框架测试探测\033[0m")
			return "", "", nil
		}
		return "verify.sh", "./verify.sh", nil
	}

	return "", "", nil
}

func bashUsable() bool {
	if _, err := exec.LookPath("bash"); err != nil {
		return false
	}
	return exec.Command("bash", "--version").Run() == nil
}

type frameworkTestCandidate struct {
	invalid    string
	additional [][]string
	name       string
	command    string
	args       []string
	fallbacks  []frameworkTestCandidate
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func hasTestsPyFiles(dir string) bool {
	testsDir := filepath.Join(dir, "tests")
	entries, err := os.ReadDir(testsDir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		lower := strings.ToLower(entry.Name())
		if strings.HasSuffix(lower, ".py") && (strings.HasPrefix(lower, "test_") || strings.HasSuffix(lower, "_test.py")) {
			return true
		}
	}
	return false
}

func hasPythonTestSuite(dir string) (detected bool, hasTestsDir bool) {
	hasTestsDir = hasTestsPyFiles(dir)
	if fileExists(filepath.Join(dir, "pytest.ini")) {
		return true, hasTestsDir
	}
	if data, err := os.ReadFile(filepath.Join(dir, "pyproject.toml")); err == nil {
		if strings.Contains(strings.ToLower(string(data)), "[tool.pytest") {
			return true, hasTestsDir
		}
	}
	if data, err := os.ReadFile(filepath.Join(dir, "setup.cfg")); err == nil {
		if strings.Contains(strings.ToLower(string(data)), "[tool:pytest]") {
			return true, hasTestsDir
		}
	}
	return hasTestsDir, hasTestsDir
}

func dotnetTestProjects(dir string) []string {
	isTestProj := func(path string) bool {
		data, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		lower := strings.ToLower(string(data))
		for _, marker := range []string{
			"microsoft.net.test.sdk",
			"xunit",
			"nunit",
			"mstest.testframework",
			"mstest.testadapter",
		} {
			if strings.Contains(lower, marker) {
				return true
			}
		}
		return false
	}

	var projects []string
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() {
			ext := strings.ToLower(filepath.Ext(name))
			if (ext == ".csproj" || ext == ".fsproj") && isTestProj(filepath.Join(dir, name)) {
				projects = append(projects, filepath.Join(".", name))
			}
			continue
		}
		if strings.HasPrefix(name, ".") || name == "bin" || name == "obj" || name == "node_modules" || name == "vendor" {
			continue
		}
		subEntries, subErr := os.ReadDir(filepath.Join(dir, name))
		if subErr != nil {
			continue
		}
		for _, sub := range subEntries {
			if sub.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(sub.Name()))
			if (ext == ".csproj" || ext == ".fsproj") && isTestProj(filepath.Join(dir, name, sub.Name())) {
				projects = append(projects, filepath.Join(name, sub.Name()))
			}
		}
	}
	return projects
}

func inspectFrameworkTest(dir string) (frameworkTestCandidate, bool) {
	if fileExists(filepath.Join(dir, "pom.xml")) {
		return frameworkTestCandidate{name: "Maven", command: "mvn", args: []string{"test", "-q"}}, true
	}
	if runtime.GOOS == "windows" && fileExists(filepath.Join(dir, "gradlew.bat")) {
		return frameworkTestCandidate{
			name:    "Gradle",
			command: filepath.Join(dir, "gradlew.bat"),
			args:    []string{"test"},
			fallbacks: []frameworkTestCandidate{
				{name: "Gradle", command: "gradle", args: []string{"test"}},
			},
		}, true
	}
	if runtime.GOOS != "windows" && fileExists(filepath.Join(dir, "gradlew")) {
		return frameworkTestCandidate{
			name:    "Gradle",
			command: "./gradlew",
			args:    []string{"test"},
			fallbacks: []frameworkTestCandidate{
				{name: "Gradle", command: "gradle", args: []string{"test"}},
			},
		}, true
	}
	if fileExists(filepath.Join(dir, "build.gradle")) || fileExists(filepath.Join(dir, "build.gradle.kts")) {
		return frameworkTestCandidate{name: "Gradle", command: "gradle", args: []string{"test"}}, true
	}
	packagePath := filepath.Join(dir, "package.json")
	if data, err := os.ReadFile(packagePath); err == nil {
		var packageManifest struct {
			Scripts map[string]string `json:"scripts"`
		}
		if err := json.Unmarshal(data, &packageManifest); err != nil || !strings.HasPrefix(strings.TrimSpace(string(data)), "{") {
			return frameworkTestCandidate{invalid: "package.json 配置无效，无法判断测试入口"}, true
		}
		if strings.TrimSpace(packageManifest.Scripts["test"]) != "" {
			return frameworkTestCandidate{name: "npm", command: "npm", args: []string{"test"}}, true
		}
	} else if !os.IsNotExist(err) {
		return frameworkTestCandidate{invalid: "无法读取 package.json"}, true
	}
	if fileExists(filepath.Join(dir, "go.mod")) {
		goArgs := []string{"test", "-v", "./..."}
		if _, err := os.Stat(filepath.Join(dir, "vendor")); err == nil {
			goArgs = []string{"test", "-mod=vendor", "-v", "./..."}
		}
		return frameworkTestCandidate{name: "Go", command: "go", args: goArgs}, true
	}
	if fileExists(filepath.Join(dir, "Cargo.toml")) {
		return frameworkTestCandidate{name: "Rust", command: "cargo", args: []string{"test"}}, true
	}
	if pyDetected, _ := hasPythonTestSuite(dir); pyDetected {
		return frameworkTestCandidate{name: "Python", command: "pytest", fallbacks: []frameworkTestCandidate{
			{name: "Python", command: "python", args: []string{"-m", "pytest"}},
			{name: "Python", command: "python3", args: []string{"-m", "pytest"}},
		}}, true
	}
	if projects := dotnetTestProjects(dir); len(projects) > 0 {
		cand := frameworkTestCandidate{name: ".NET", command: "dotnet", args: []string{"test", projects[0]}}
		for _, project := range projects[1:] {
			cand.additional = append(cand.additional, []string{"test", project})
		}
		return cand, true
	}
	if fileExists(filepath.Join(dir, "phpunit.xml")) || fileExists(filepath.Join(dir, "phpunit.xml.dist")) {
		localPHPUnit := filepath.Join(dir, "vendor", "bin", "phpunit")
		if runtime.GOOS == "windows" {
			localPHPUnit = filepath.Join(dir, "vendor", "bin", "phpunit.bat")
		}
		if fileExists(localPHPUnit) {
			return frameworkTestCandidate{
				name:    "PHP",
				command: localPHPUnit,
				fallbacks: []frameworkTestCandidate{
					{name: "PHP", command: "phpunit"},
				},
			}, true
		}
		return frameworkTestCandidate{name: "PHP", command: "phpunit"}, true
	}
	return frameworkTestCandidate{}, false
}

func commandAvailable(dir, cmdName string) bool {
	if strings.ContainsAny(cmdName, `/\`) {
		target := cmdName
		if !filepath.IsAbs(target) {
			target = filepath.Join(dir, target)
		}
		info, err := os.Stat(target)
		if err != nil || info.IsDir() {
			return false
		}
		if runtime.GOOS != "windows" && info.Mode()&0111 == 0 {
			return false
		}
		return true
	}
	_, err := exec.LookPath(cmdName)
	return err == nil
}

func detectFrameworkTestsWithStatus(dir string) (ready bool, detected bool, name, command string, args []string) {
	base := "."
	if dir != "" {
		base = dir
	}
	candidate, ok := inspectFrameworkTest(base)
	if !ok {
		return false, false, "", "", nil
	}
	opt, ok := availableRunner(base, candidate)
	if !ok {
		return false, true, "", "", nil
	}
	return true, true, opt.name, opt.command, opt.args
}

// availableRunner 仅使用等价的回退入口。unittest 无法保证收集 pytest 的函数式用例。
func availableRunner(dir string, candidate frameworkTestCandidate) (frameworkTestCandidate, bool) {
	for _, opt := range append([]frameworkTestCandidate{candidate}, candidate.fallbacks...) {
		if !commandAvailable(dir, opt.command) {
			continue
		}
		if opt.name == "Python" && opt.command != "pytest" {
			probe := exec.Command(opt.command, "-c", "import importlib.util,sys;sys.exit(importlib.util.find_spec('pytest') is None)")
			probe.Dir = dir
			if probe.Run() != nil {
				continue
			}
		}
		return opt, true
	}
	return frameworkTestCandidate{}, false
}

func detectFrameworkTests(dir ...string) (bool, string, string, []string) {
	base := "."
	if len(dir) > 0 && dir[0] != "" {
		base = dir[0]
	}
	ready, _, name, command, args := detectFrameworkTestsWithStatus(base)
	return ready, name, command, args
}
