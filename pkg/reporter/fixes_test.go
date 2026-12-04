package reporter

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agate/pkg/guard"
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

func initReporterTestGitRepo(t *testing.T) string {
	t.Helper()
	isolateGlobalGitConfig(t)
	dir, err := os.MkdirTemp("", "agate-reporter-git-*")
	if err != nil {
		t.Fatalf("创建临时目录失败: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	cmds := [][]string{
		{"git", "init"},
		{"git", "config", "user.email", "test@example.com"},
		{"git", "config", "user.name", "Tester"},
	}
	for _, args := range cmds {
		c := exec.Command(args[0], args[1:]...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("执行 %v 失败: %v (%s)", args, err, string(out))
		}
	}
	return dir
}

func runGitForReporterTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v 失败: %v (%s)", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestBuildReportE01CentralRedactionAndShareableMode(t *testing.T) {
	dir := initReporterTestGitRepo(t)

	secretAPIKey := "sk-1234567890abcdefghijklmnop"
	secretGHP := "ghp_1234567890abcdef1234567890abcdef1234"
	secretBearer := "Bearer my-super-secret-jwt-token-value"
	secretPEM := "-----BEGIN PRIVATE KEY-----\nMIIBVQIBADANBgkqhkiG9w0BAQEFAASCAT8=\n-----END PRIVATE KEY-----"

	if err := os.MkdirAll(filepath.Join(dir, "contexts"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".agate"), 0755); err != nil {
		t.Fatal(err)
	}

	taskBody := "# Secret Task\nPRIVATE_NOTE_DO_NOT_SHARE\ntoken=" + secretAPIKey + "\n"
	if err := os.WriteFile(filepath.Join(dir, "TASK.md"), []byte(taskBody), 0644); err != nil {
		t.Fatal(err)
	}
	ctxBody := "# Context\n" + secretPEM + "\n"
	if err := os.WriteFile(filepath.Join(dir, "contexts", "context.md"), []byte(ctxBody), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("DB_PASS=initial\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".agate", "config.local.toml"), []byte("local_secret = \"abc\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\nvar x = \"init\"\n"), 0644); err != nil {
		t.Fatal(err)
	}

	runGitForReporterTest(t, dir, "add", "app.go", "contexts/context.md", ".env", ".agate/config.local.toml")
	runGitForReporterTest(t, dir, "commit", "-m", "init")

	// Modify both normal and sensitive files to produce working-tree diff
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\nvar x = \""+secretGHP+"\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("DB_PASS=changed-secret-value\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".agate", "config.local.toml"), []byte("local_secret = \"changed\"\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Non-shareable report still redacts secrets in Task/Context/TestOutput/Diff
	outFull := filepath.Join(dir, ".ai-memory", "reviews", "full.html")
	htmlPath, data, err := BuildReport(ReportOptions{
		RootDir:       dir,
		OutputFile:    outFull,
		SkipGuard:     true,
		TestExecuted:  true,
		TestPassed:    true,
		StaticStatus:  CheckSkipped,
		DynamicStatus: CheckPassed,
		TestOutput:    "Authorization: " + secretBearer + "\n",
		Duration:      "10ms",
	})
	if err != nil {
		t.Fatalf("BuildReport(full) 失败: %v", err)
	}
	contentBytes, err := os.ReadFile(htmlPath)
	if err != nil {
		t.Fatal(err)
	}
	html := string(contentBytes)
	for _, secret := range []string{secretAPIKey, secretGHP, "my-super-secret-jwt-token-value", "MIIBVQIBADANBgkqhkiG9w0BAQEFAASCAT8=", "changed-secret-value"} {
		if strings.Contains(html, secret) {
			t.Fatalf("报告 HTML 泄露敏感明文: %s", secret)
		}
	}
	if strings.Contains(data.ContextContent, "MIIBVQIBADANBgkqhkiG9w0BAQEFAASCAT8=") {
		t.Fatalf("ReportData.ContextContent 未脱敏")
	}

	// Shareable report omits private TASK.md body
	outShare := filepath.Join(dir, ".ai-memory", "reviews", "share.html")
	sharePath, shareData, err := BuildReport(ReportOptions{
		RootDir:       dir,
		OutputFile:    outShare,
		SkipGuard:     true,
		Shareable:     true,
		TestExecuted:  true,
		TestPassed:    true,
		StaticStatus:  CheckSkipped,
		DynamicStatus: CheckPassed,
		Duration:      "10ms",
	})
	if err != nil {
		t.Fatalf("BuildReport(shareable) 失败: %v", err)
	}
	shareBytes, err := os.ReadFile(sharePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(shareBytes), "PRIVATE_NOTE_DO_NOT_SHARE") || strings.Contains(shareData.TaskContent, "PRIVATE_NOTE_DO_NOT_SHARE") {
		t.Fatalf("Shareable 模式不应包含私有 TASK.md 正文")
	}
}

func TestBuildReportE02ExplicitStatusesNoMisleadingInference(t *testing.T) {
	dir := initReporterTestGitRepo(t)
	// Create a file that would fail static guard audit if SkipGuard were ignored
	if err := os.WriteFile(filepath.Join(dir, "bad.js"), []byte("debugger;\n"), 0644); err != nil {
		t.Fatal(err)
	}
	outFile := filepath.Join(dir, ".ai-memory", "reviews", "e02.html")
	htmlPath, data, err := BuildReport(ReportOptions{
		RootDir:       dir,
		OutputFile:    outFile,
		SkipGuard:     true,
		StaticStatus:  CheckSkipped,
		StaticReason:  "用户跳过静态检查",
		TestExecuted:  false,
		TestPassed:    false,
		DynamicStatus: CheckSkipped,
		DynamicReason: "未找到可用 Go 工具链",
		TestOutput:    "[SKIP:NO_TOOLCHAIN] no go compiler",
	})
	if err != nil {
		t.Fatalf("BuildReport 失败: %v", err)
	}
	if data.StaticStatus != CheckSkipped {
		t.Fatalf("预期 StaticStatus=%s，实际 %s", CheckSkipped, data.StaticStatus)
	}
	if data.AuditResult != nil && data.AuditResult.HasErrors() {
		t.Fatalf("SkipGuard=true 时不应重新运行并失败静态审计")
	}
	if data.DynamicStatus != CheckSkipped || data.TestExecuted {
		t.Fatalf("存在 TestOutput 但 TestExecuted=false 时不应推断为已执行，实际 DynamicStatus=%s TestExecuted=%v", data.DynamicStatus, data.TestExecuted)
	}
	if data.Status != "PARTIAL" {
		t.Fatalf("未执行动态测试且存在跳过检查时 Status 必须为 PARTIAL，实际 %q", data.Status)
	}
	raw, err := os.ReadFile(htmlPath)
	if err != nil {
		t.Fatal(err)
	}
	htmlStr := string(raw)
	if !strings.Contains(htmlStr, "未执行动态测试") || !strings.Contains(htmlStr, "PARTIAL") {
		t.Fatalf("DynamicStatus=skipped 时 HTML 应明确显示 PARTIAL 与“未执行动态测试”")
	}
	if strings.Contains(htmlStr, "PASS 准予交付") {
		t.Fatalf("未执行动态测试时 HTML 严禁显示“PASS 准予交付”")
	}
	_ = guard.AuditResult{}
}

func TestBuildReportE03DiffSourceAndRange(t *testing.T) {
	// 1. Non-Git directory must surface DiffError explicitly
	nonGitDir, err := os.MkdirTemp("", "agate-nongit-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(nonGitDir)

	_, nonGitData, err := BuildReport(ReportOptions{
		RootDir:       nonGitDir,
		OutputFile:    filepath.Join(nonGitDir, "report.html"),
		SkipGuard:     true,
		StaticStatus:  CheckSkipped,
		DynamicStatus: CheckSkipped,
	})
	if err != nil {
		t.Fatalf("非 Git 目录 BuildReport 不应崩溃: %v", err)
	}
	if !strings.Contains(nonGitData.DiffSource, "非 Git 仓库") {
		t.Fatalf("非 Git 目录应在 DiffSource 明确标识，实际: %q", nonGitData.DiffSource)
	}

	// 1b. Non-Git directory even with static & dynamic PASSED must degrade to PARTIAL (never PASS)
	_, nonGitPassData, err := BuildReport(ReportOptions{
		RootDir:       nonGitDir,
		OutputFile:    filepath.Join(nonGitDir, "report-partial.html"),
		StaticStatus:  CheckPassed,
		TestExecuted:  true,
		TestPassed:    true,
		DynamicStatus: CheckPassed,
	})
	if err != nil {
		t.Fatalf("非 Git 目录 BuildReport 不应崩溃: %v", err)
	}
	if nonGitPassData.Status != "PARTIAL" {
		t.Fatalf("非 Git 目录缺失 Diff 时综合状态不得为 PASS，期望 PARTIAL，实际: %q", nonGitPassData.Status)
	}

	// 2. Git commit range Base..Head
	repoDir := initReporterTestGitRepo(t)
	if err := os.WriteFile(filepath.Join(repoDir, "main.go"), []byte("package main\nfunc v() int { return 1 }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGitForReporterTest(t, repoDir, "add", "main.go")
	runGitForReporterTest(t, repoDir, "commit", "-m", "c1")
	c1 := runGitForReporterTest(t, repoDir, "rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(repoDir, "main.go"), []byte("package main\nfunc v() int { return 2 }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGitForReporterTest(t, repoDir, "add", "main.go")
	runGitForReporterTest(t, repoDir, "commit", "-m", "c2")
	c2 := runGitForReporterTest(t, repoDir, "rev-parse", "HEAD")

	_, rangeData, err := BuildReport(ReportOptions{
		RootDir:       repoDir,
		OutputFile:    filepath.Join(repoDir, ".ai-memory", "reviews", "range.html"),
		SkipGuard:     true,
		StaticStatus:  CheckSkipped,
		DynamicStatus: CheckSkipped,
		DiffBase:      c1,
		DiffHead:      c2,
	})
	if err != nil {
		t.Fatalf("区间报告失败: %v", err)
	}
	if rangeData.DiffError != "" {
		t.Fatalf("有效 commit 区间不应有 DiffError: %s", rangeData.DiffError)
	}
	if len(rangeData.GitDiffLines) == 0 {
		t.Fatalf("有效 commit 区间应包含 GitDiffLines")
	}

	// 3. Invalid commit range sets DiffError and forces FAIL even when static & dynamic checks pass
	_, badRangeData, err := BuildReport(ReportOptions{
		RootDir:       repoDir,
		OutputFile:    filepath.Join(repoDir, ".ai-memory", "reviews", "bad.html"),
		StaticStatus:  CheckPassed,
		TestExecuted:  true,
		TestPassed:    true,
		DynamicStatus: CheckPassed,
		DiffBase:      "nonexistent-commit-sha",
		DiffHead:      c2,
	})
	if err != nil {
		t.Fatalf("无效区间 BuildReport 不应崩溃: %v", err)
	}
	if badRangeData.DiffError == "" {
		t.Fatalf("无效 commit 区间应记录 DiffError")
	}
	if badRangeData.Status != "FAIL" {
		t.Fatalf("Diff 采集失败时综合状态必须为 FAIL（严禁显示 PASS），实际: %q", badRangeData.Status)
	}
}

func TestBuildReportE01QuotedKeysAndMultiLinePEMInDiff(t *testing.T) {
	dir := initReporterTestGitRepo(t)
	_ = os.WriteFile(filepath.Join(dir, "config.json"), []byte("{\n  \"api_key\": \"placeholder\"\n}\n"), 0644)
	runGitForReporterTest(t, dir, "add", "config.json")
	runGitForReporterTest(t, dir, "commit", "-m", "init")

	multiLinePEM := strings.Join([]string{
		"{",
		`  "api_key": "sk-json-leaked-value-987654",`,
		`  "pem": "-----BEGIN PRIVATE KEY-----\nMIIEvAIBADANBgkqhkiG9w0LineOne\nMIIEvAIBADANBgkqhkiG9w0LineTwo\n-----END PRIVATE KEY-----"`,
		"}",
	}, "\n")
	// 直接写入真正跨多行的 PEM 与截断私钥，确保 git diff 跨行暴露场景被完全脱敏
	_ = os.WriteFile(filepath.Join(dir, "config.json"), []byte(multiLinePEM+"\n-----BEGIN RSA PRIVATE KEY-----\nTopTruncatedChunkLine1234567890\n"), 0644)

	outPath := filepath.Join(dir, ".ai-memory", "reviews", "e01-multiline.html")
	htmlPath, _, err := BuildReport(ReportOptions{
		RootDir:       dir,
		OutputFile:    outPath,
		SkipGuard:     true,
		Shareable:     true,
		StaticStatus:  CheckSkipped,
		DynamicStatus: CheckSkipped,
	})
	if err != nil {
		t.Fatalf("BuildReport 失败: %v", err)
	}
	raw, err := os.ReadFile(htmlPath)
	if err != nil {
		t.Fatal(err)
	}
	html := string(raw)
	for _, secret := range []string{"sk-json-leaked-value-987654", "MIIEvAIBADANBgkqhkiG9w0LineOne", "MIIEvAIBADANBgkqhkiG9w0LineTwo", "TopTruncatedChunkLine1234567890"} {
		if strings.Contains(html, secret) {
			t.Fatalf("HTML 审查报告未脱敏引号键或跨行/截断 PEM 明文: %s", secret)
		}
	}
}

func TestBuildReportE02ForceFailPreventsPassBanner(t *testing.T) {
	dir := initReporterTestGitRepo(t)
	outPath := filepath.Join(dir, ".ai-memory", "reviews", "e02-forcefail.html")
	htmlPath, data, err := BuildReport(ReportOptions{
		RootDir:       dir,
		OutputFile:    outPath,
		SkipGuard:     false,
		ForceFail:     true,
		AuditError:    "导出索引快照失败",
		StaticStatus:  CheckFailed,
		DynamicStatus: CheckSkipped,
	})
	if err != nil {
		t.Fatalf("BuildReport 失败: %v", err)
	}
	if data.Status != "FAIL" {
		t.Fatalf("ForceFail=true 时 Status 必须为 FAIL，实际 %q", data.Status)
	}
	raw, err := os.ReadFile(htmlPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "PASS 准予交付") || !strings.Contains(string(raw), "FAIL 阻断拦截") {
		t.Fatalf("ForceFail=true 时 HTML 必须渲染 FAIL 阻断拦截而非 PASS 准予交付")
	}
}

func TestParseDiffLinesE01TemplateRenameDoesNotBypassSensitiveMask(t *testing.T) {
	joinDiff := func(lines []DiffLine) string {
		var b strings.Builder
		for _, l := range lines {
			b.WriteString(l.Content)
			b.WriteByte('\n')
		}
		return b.String()
	}

	// 1. 样板重命名为真实敏感文件 (.env.example -> .env) 与反向重命名 (.env -> .env.example) 均必须整节抑制
	for _, rawDiff := range []string{
		strings.Join([]string{
			"diff --git a/.env.example b/.env",
			"similarity index 80%",
			"rename from .env.example",
			"rename to .env",
			"--- a/.env.example",
			"+++ b/.env",
			"@@ -1 +1 @@",
			"-TOKEN=placeholder",
			"+TOKEN=REAL_SECRET_XYZ_111",
		}, "\n"),
		strings.Join([]string{
			"diff --git a/.env b/.env.example",
			"similarity index 80%",
			"rename from .env",
			"rename to .env.example",
			"--- a/.env",
			"+++ b/.env.example",
			"@@ -1 +1 @@",
			"-TOKEN=REAL_SECRET_XYZ_222",
			"+TOKEN=placeholder",
		}, "\n"),
		strings.Join([]string{
			"diff --git a/.env.example/foo b/tls.key",
			"--- a/.env.example/foo",
			"+++ b/tls.key",
			"@@ -1 +1 @@",
			"+SECRET_KEY_MATERIAL_333",
		}, "\n"),
	} {
		out := joinDiff(ParseDiffLines(rawDiff))
		if !strings.Contains(out, "已抑制 Diff 详细行内容") {
			t.Fatalf("涉及敏感路径的 Diff 节必须被整节抑制，实际:\n%s", out)
		}
		for _, leaked := range []string{"REAL_SECRET_XYZ_111", "REAL_SECRET_XYZ_222", "SECRET_KEY_MATERIAL_333"} {
			if strings.Contains(out, leaked) {
				t.Fatalf("敏感 Diff 明文泄露 (%s):\n%s", leaked, out)
			}
		}
	}

	// 2. 纯样板文件自身修改 (.env.example -> .env.example) 不得误伤
	pureTemplateDiff := strings.Join([]string{
		"diff --git a/.env.example b/.env.example",
		"--- a/.env.example",
		"+++ b/.env.example",
		"@@ -1 +1 @@",
		"-SAMPLE_URL=http://localhost:3000",
		"+SAMPLE_URL=http://localhost:8080",
	}, "\n")
	out := joinDiff(ParseDiffLines(pureTemplateDiff))
	if strings.Contains(out, "已抑制 Diff 详细行内容") || !strings.Contains(out, "http://localhost:8080") {
		t.Fatalf("纯样板文件 .env.example 改动应正常保留 Diff 内容，实际:\n%s", out)
	}
}
