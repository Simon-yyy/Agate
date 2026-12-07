package cmd

import (
	"os"
	"testing"
)

func clearCIEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"GITHUB_SHA",
		"GITHUB_BASE_REF",
		"GITHUB_EVENT_BEFORE",
		"GITHUB_PR_BASE_SHA",
		"GITHUB_PR_HEAD_SHA",
		"GITHUB_EVENT_PATH",
		"CI_COMMIT_SHA",
		"CI_MERGE_REQUEST_DIFF_BASE_SHA",
		"CI_COMMIT_BEFORE_SHA",
	} {
		t.Setenv(key, "")
	}
}

func TestCIVerifyForcesStrictReportMode(t *testing.T) {
	clearCIEnv(t)
	tempDir, cleanup := initTestGitRepo(t)
	defer cleanup()
	writeVerifyFixture(t, tempDir, true)

	rootCmd.SetArgs([]string{"ci", "verify"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("ci verify 执行失败: %v", err)
	}
	if _, err := os.Stat(".ai-memory/reviews"); err != nil {
		t.Fatalf("ci verify 未创建审查报告目录: %v", err)
	}
}
