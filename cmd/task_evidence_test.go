package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agate/pkg/relay"
)

func TestTaskFailedDiffKeepsLeaseAndStreak(t *testing.T) {
	for _, command := range []string{"handover", "done"} {
		t.Run(command, func(t *testing.T) {
			t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
			t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "empty.gitconfig"))
			t.Setenv("AGATE_GLOBAL_CONFIG", filepath.Join(t.TempDir(), "empty.toml"))
			dir, cleanup := initTaskTestRepo(t)
			defer cleanup()
			writeVerifyFixture(t, dir, true)
			if _, _, err := relay.ClaimTaskWithRole(dir, "cursor", relay.RoleTest, false); err != nil {
				t.Fatal(err)
			}
			if _, err := recordVerifyFailureE(dir); err != nil {
				t.Fatal(err)
			}
			// 仅使 Git 的 diff 读取失败，其余版本库查询与自检脚本仍成功。
			t.Setenv("GIT_CONFIG_COUNT", "1")
			t.Setenv("GIT_CONFIG_KEY_0", "diff.algorithm")
			t.Setenv("GIT_CONFIG_VALUE_0", "invalid-choice")
			board := filepath.Join(dir, "TASK.md")
			before, err := os.ReadFile(board)
			if err != nil {
				t.Fatal(err)
			}
			out := new(bytes.Buffer)
			rootCmd.SetOut(out)
			rootCmd.SetErr(out)
			rootCmd.SetArgs([]string{"task", command, "--agent=cursor", "--role=test"})
			if err := rootCmd.Execute(); err == nil || !strings.Contains(err.Error(), "报告为 FAIL") {
				t.Fatalf("Diff 采集失败必须阻断状态流转，实际 %v", err)
			}
			after, err := os.ReadFile(board)
			if err != nil || !bytes.Equal(before, after) {
				t.Errorf("任务看板被改写 %v", err)
			}
			if lease, err := relay.ReadLock(dir); err != nil || lease == nil || lease.OwnerAgent != "cursor" {
				t.Errorf("任务锁不应被释放 %v", err)
			}
			if count, err := verifyFailureStreakE(dir); err != nil || count != 1 {
				t.Errorf("采集错误不应清零或累加自检计数，实际 %d %v", count, err)
			}
			entries, err := os.ReadDir(filepath.Join(dir, ".ai-memory", "reviews"))
			if err != nil || len(entries) != 0 {
				t.Errorf("失败报告不应被发布或残留 %v %v", entries, err)
			}
		})
	}
}
