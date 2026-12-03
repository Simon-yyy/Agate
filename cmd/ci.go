package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"agate/pkg/git"

	"github.com/spf13/cobra"
)

var (
	flagCIBase string
	flagCIHead string
)

func resolveCIDiffRange(workDir, baseFlag, headFlag string) (base, head, source string) {
	base = strings.TrimSpace(baseFlag)
	head = strings.TrimSpace(headFlag)
	if base != "" && head != "" {
		return base, head, fmt.Sprintf("CI 显式范围 (%s..%s)", base, head)
	}

	if head == "" {
		head = strings.TrimSpace(os.Getenv("CI_COMMIT_SHA"))
	}
	if head == "" {
		head = strings.TrimSpace(os.Getenv("GITHUB_SHA"))
	}
	if head == "" {
		head = "HEAD"
	}

	zeroSHA := "0000000000000000000000000000000000000000"
	// 1. GitHub Actions PR / Push
	if base == "" {
		if ref := strings.TrimSpace(os.Getenv("GITHUB_BASE_REF")); ref != "" {
			for _, candidate := range []string{"origin/" + ref, ref} {
				if commitExists(workDir, candidate) {
					return candidate, head, fmt.Sprintf("GitHub PR 基线 (%s..%s)", candidate, head)
				}
			}
		}
		if before := strings.TrimSpace(os.Getenv("GITHUB_EVENT_BEFORE")); before != "" && before != zeroSHA && commitExists(workDir, before) {
			return before, head, fmt.Sprintf("GitHub Push 范围 (%s..%s)", before, head)
		}
	}

	// 2. GitLab CI MR / Push
	if base == "" {
		if mrBase := strings.TrimSpace(os.Getenv("CI_MERGE_REQUEST_DIFF_BASE_SHA")); mrBase != "" && mrBase != zeroSHA && commitExists(workDir, mrBase) {
			return mrBase, head, fmt.Sprintf("GitLab MR 基线 (%s..%s)", mrBase, head)
		}
		if before := strings.TrimSpace(os.Getenv("CI_COMMIT_BEFORE_SHA")); before != "" && before != zeroSHA && commitExists(workDir, before) {
			return before, head, fmt.Sprintf("GitLab Push 范围 (%s..%s)", before, head)
		}
	}

	// 3. 回退到当前提交的父提交 HEAD~1..HEAD（若存在父提交）
	if base == "" && commitExists(workDir, head+"~1") && commitExists(workDir, head) {
		return head + "~1", head, fmt.Sprintf("CI 提交基线 (%s~1..%s)", head, head)
	}

	return base, head, "CI 工作区"
}

func commitExists(workDir, ref string) bool {
	if strings.TrimSpace(ref) == "" || strings.HasPrefix(ref, "-") {
		return false
	}
	cmd := exec.Command("git", "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	cmd.Dir = workDir
	return cmd.Run() == nil
}

// ciVerifyCmd 提供面向 CI 的稳定入口，固定启用严格验证、可分享脱敏模式与基于变更基线的审查报告。
var ciVerifyCmd = &cobra.Command{
	Use:   "verify",
	Short: "在 CI 环境执行严格验证并生成审查报告",
	RunE: func(cmd *cobra.Command, args []string) error {
		oldStrict, oldReport, oldStaged, oldSkipGuard, oldCommit := flagStrict, flagReport, flagStaged, flagSkipGuard, flagVerifyCommit
		oldShareable, oldBase, oldHead, oldSrc := flagVerifyShareable, flagVerifyDiffBase, flagVerifyDiffHead, flagVerifyDiffSource
		defer func() {
			flagStrict, flagReport, flagStaged, flagSkipGuard, flagVerifyCommit = oldStrict, oldReport, oldStaged, oldSkipGuard, oldCommit
			flagVerifyShareable, flagVerifyDiffBase, flagVerifyDiffHead, flagVerifyDiffSource = oldShareable, oldBase, oldHead, oldSrc
		}()

		workDir := "."
		if repoRoot, err := git.GetRepoRoot("."); err == nil && repoRoot != "" {
			workDir = repoRoot
		}
		base, head, src := resolveCIDiffRange(workDir, flagCIBase, flagCIHead)
		if strings.TrimSpace(flagCIBase) != "" && (!commitExists(workDir, base) || !commitExists(workDir, head)) {
			return fmt.Errorf("无法校验 CI Diff 范围: base=%q head=%q 不存在或不是有效提交", base, head)
		}
		if strings.TrimSpace(flagCIHead) != "" && !commitExists(workDir, head) {
			return fmt.Errorf("无法校验 CI 目标提交: head=%q 不存在或不是有效提交", head)
		}

		flagStrict = true
		flagReport = true
		flagStaged = false
		flagSkipGuard = false
		flagVerifyShareable = true
		flagVerifyDiffBase = base
		flagVerifyDiffHead = head
		flagVerifyDiffSource = src
		if strings.TrimSpace(flagCIHead) != "" {
			flagVerifyCommit = head
		} else {
			flagVerifyCommit = ""
		}
		return verifyCmd.RunE(verifyCmd, args)
	},
}

var ciCmd = &cobra.Command{
	Use:   "ci",
	Short: "CI 环境专用门禁命令",
	Args: func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			return nil
		}
		return &UsageError{Err: fmt.Errorf("unknown command %q for %q", args[0], cmd.CommandPath())}
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmd.Help()
	},
}

func init() {
	ciVerifyCmd.Flags().StringVar(&flagCIBase, "base", "", "CI 对比基线提交或分支")
	ciVerifyCmd.Flags().StringVar(&flagCIHead, "head", "", "CI 待校验目标提交（默认 HEAD）")
	ciCmd.AddCommand(ciVerifyCmd)
	rootCmd.AddCommand(ciCmd)
}
