package guard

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
		t.Fatalf("创建隔离全局 gitconfig 失败: %v", err)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", emptyCfg)
}

func initGuardFixesTempDir(t *testing.T) string {
	t.Helper()
	isolateGlobalGitConfig(t)
	dir, err := os.MkdirTemp("", "agate-guard-fixes-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestStagedAuditStrictIndexAndDeleteMapBreak(t *testing.T) {
	dir := initGuardFixesTempDir(t)
	gitRun := func(args ...string) {
		c := exec.Command("git", args...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v 失败: %v\n%s", args, err, out)
		}
	}
	gitRun("init")
	gitRun("config", "user.name", "Test")
	gitRun("config", "user.email", "test@test.com")

	// 1. 只在工作树写文件不 git add -> 严格读取索引，绝不回退工作树
	_ = os.WriteFile(filepath.Join(dir, "untracked.go"), []byte("package main\nfunc ok() {}\n"), 0644)
	resMissing := RunStagedAudit(dir, []string{"untracked.go"})
	foundIdxErr := false
	for _, v := range resMissing.Violations {
		if v.Category == "暂存区索引读取失败" {
			foundIdxErr = true
			break
		}
	}
	if !foundIdxErr {
		t.Fatalf("索引中不存在时必须报错而非回退读工作树: %+v", resMissing.Violations)
	}

	// 2. 提交完整双地图，随后在暂存区仅删除 contexts/context.md，工作树仍保留它
	_ = os.WriteFile(filepath.Join(dir, "MAP.md"), []byte("# MAP"), 0644)
	_ = os.MkdirAll(filepath.Join(dir, "contexts"), 0755)
	_ = os.WriteFile(filepath.Join(dir, "contexts", "context.md"), []byte("# CTX"), 0644)
	gitRun("add", "MAP.md", "contexts/context.md")
	gitRun("commit", "-m", "add maps")

	gitRun("rm", "--cached", "contexts/context.md")
	resDel := RunStagedChangesAudit(dir, []StagedEntry{{Status: "D", Path: "contexts/context.md"}})
	if !resDel.HasErrors() {
		t.Fatalf("暂存区删除 contexts/context.md 导致双地图断链必须拦截，即使工作树仍有文件")
	}
}

func TestConfigLocalTomlBlockedWhenUntrackedOrStaged(t *testing.T) {
	dir := initGuardFixesTempDir(t)
	gitRun := func(args ...string) {
		c := exec.Command("git", args...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v 失败: %v\n%s", args, err, out)
		}
	}
	gitRun("init")
	_ = os.MkdirAll(filepath.Join(dir, ".agate"), 0755)
	localCfg := filepath.Join(dir, ".agate", "config.local.toml")
	_ = os.WriteFile(localCfg, []byte("[guard]\nstrict = true\n"), 0644)

	res := RunPreflightAudit(dir)
	found := false
	for _, v := range res.Violations {
		if v.Category == "私有文件泄露" && v.File == ".agate/config.local.toml" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("未隔离的 .agate/config.local.toml 应被全量审计拦截: %+v", res.Violations)
	}

	stagedRes := RunStagedAudit(dir, []string{".agate/config.local.toml"})
	if !stagedRes.HasErrors() {
		t.Fatalf("暂存的 .agate/config.local.toml 应被拦截")
	}
}

func TestMaskSensitiveTextCoversDiffDeleteAndPEM(t *testing.T) {
	secret := "super-secret-value-123"
	pem := "-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA\n-----END RSA PRIVATE KEY-----"
	raw := "-password = \"" + secret + "\"\n+Authorization: Bearer my-jwt-token-99999\n" + pem
	masked := MaskSensitiveText(raw)
	if strings.Contains(masked, secret) {
		t.Errorf("Diff 删除行敏感值未脱敏: %s", masked)
	}
	if strings.Contains(masked, "my-jwt-token-99999") {
		t.Errorf("Bearer token 未脱敏: %s", masked)
	}
	if strings.Contains(masked, "MIIEowIBAAKCAQEA") {
		t.Errorf("PEM 私钥体未脱敏: %s", masked)
	}
}

func TestE01MaskSensitiveTextQuotedKeysAndTruncatedPEM(t *testing.T) {
	// 1. 带引号结构化配置键与截断多行 PEM 私钥（仅 BEGIN / 仅 END / Diff 前缀）
	input := strings.Join([]string{
		`+  "api_key": "sk-json-raw-secret-key-999999",`,
		`+  'client_secret': 'yaml-raw-secret-abcdef12',`,
		`-  x-api-key: header-secret-token-value`,
		`+-----BEGIN EC PRIVATE KEY-----`,
		`+MHcCAQEEIPartialTopSecretKeyBody1234567890`,
		`+MIIETruncatedTailLine==`,
		`@@ -20,3 +20,3 @@`,
		` MIIEBottomTruncatedSecretBodyLine1234567890`,
		` AAAAEndChunk==`,
		` -----END RSA PRIVATE KEY-----`,
	}, "\n")

	masked := MaskSensitiveText(input)
	for _, secret := range []string{
		"sk-json-raw-secret-key-999999",
		"yaml-raw-secret-abcdef12",
		"header-secret-token-value",
		"MHcCAQEEIPartialTopSecretKeyBody1234567890",
		"MIIETruncatedTailLine==",
		"MIIEBottomTruncatedSecretBodyLine1234567890",
		"AAAAEndChunk==",
	} {
		if strings.Contains(masked, secret) {
			t.Fatalf("结构化引号配置键或截断 PEM 私钥泄露明文 %q:\n%s", secret, masked)
		}
	}
}

func TestG02StagedAuditUsesSnapshotConfigRootAndTreeRef(t *testing.T) {
	dir := initGuardFixesTempDir(t)
	gitRun := func(args ...string) string {
		c := exec.Command("git", args...)
		c.Dir = dir
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v 失败: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	gitRun("init")
	gitRun("config", "user.name", "Test")
	gitRun("config", "user.email", "test@test.com")

	// 工作树 .agate/config.toml 为 todo="off"，暂存快照配置目录则为 todo="error"
	_ = os.MkdirAll(filepath.Join(dir, ".agate"), 0755)
	_ = os.WriteFile(filepath.Join(dir, ".agate", "config.toml"), []byte("[guard]\ntodo = \"off\"\n"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "todo.go"), []byte("package main\n// TODO: staged check\nfunc f() {}\n"), 0644)
	gitRun("add", "todo.go")
	treeOID := gitRun("write-tree")

	// 随后把工作树 todo.go 改成无 TODO，模拟工作树漂移
	_ = os.WriteFile(filepath.Join(dir, "todo.go"), []byte("package main\nfunc f() {}\n"), 0644)

	snapCfgDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(snapCfgDir, ".agate"), 0755)
	_ = os.WriteFile(filepath.Join(snapCfgDir, ".agate", "config.toml"), []byte("[guard]\ntodo = \"error\"\n"), 0644)

	res := RunStagedChangesAuditWithSnapshot(dir, snapCfgDir, treeOID, []StagedEntry{{Status: "A", Path: "todo.go"}})
	if !res.HasErrors() {
		t.Fatalf("面向不可变 treeOID 与快照配置目录 (todo=error) 必须拦截暂存 TODO，实际: %+v", res.Violations)
	}
}
