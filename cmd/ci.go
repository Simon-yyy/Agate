package cmd

import (
	"encoding/json"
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

func shortCommitLabel(sha string) string {
	sha = strings.TrimSpace(sha)
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func resolveCommitSHA(workDir, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.HasPrefix(ref, "-") {
		return ""
	}
	cmd := exec.Command("git", "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	cmd.Dir = workDir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func resolveMergeBase(workDir, baseRef, headRef string) string {
	baseRef = strings.TrimSpace(baseRef)
	headRef = strings.TrimSpace(headRef)
	if baseRef == "" || headRef == "" || strings.HasPrefix(baseRef, "-") || strings.HasPrefix(headRef, "-") {
		return ""
	}
	cmd := exec.Command("git", "merge-base", baseRef, headRef)
	cmd.Dir = workDir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func readGitHubEventPRSHAs() (baseSHA, headSHA string) {
	eventPath := strings.TrimSpace(os.Getenv("GITHUB_EVENT_PATH"))
	if eventPath == "" {
		return "", ""
	}
	raw, err := os.ReadFile(eventPath)
	if err != nil {
		return "", ""
	}
	var payload struct {
		PullRequest struct {
			Base struct {
				SHA string `json:"sha"`
			} `json:"base"`
			Head struct {
				SHA string `json:"sha"`
			} `json:"head"`
		} `json:"pull_request"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return "", ""
	}
	return strings.TrimSpace(payload.PullRequest.Base.SHA), strings.TrimSpace(payload.PullRequest.Head.SHA)
}

func resolveCIExplicitHead(headFlag string) string {
	_, eventPRHead := readGitHubEventPRSHAs()
	return firstNonEmptyCI(
		headFlag,
		os.Getenv("CI_COMMIT_SHA"),
		os.Getenv("GITHUB_SHA"),
		os.Getenv("GITHUB_PR_HEAD_SHA"),
		eventPRHead,
	)
}

func resolveCIDiffRange(workDir, baseFlag, headFlag string) (base, head, source string) {
	eventPRBase, eventPRHead := readGitHubEventPRSHAs()
	prBaseSHA := firstNonEmptyCI(os.Getenv("GITHUB_PR_BASE_SHA"), eventPRBase)
	prHeadSHA := firstNonEmptyCI(os.Getenv("GITHUB_PR_HEAD_SHA"), eventPRHead)

	base = strings.TrimSpace(baseFlag)
	head = strings.TrimSpace(headFlag)
	if base != "" && head != "" {
		resolvedBase := resolveCommitSHA(workDir, base)
		if resolvedBase != "" {
			base = resolvedBase
		}
		resolvedHead := resolveCommitSHA(workDir, head)
		if resolvedHead != "" {
			head = resolvedHead
		}
		return base, head, fmt.Sprintf("CI 显式范围 (%s..%s)", shortCommitLabel(base), shortCommitLabel(head))
	}

	if head == "" {
		head = firstNonEmptyCI(os.Getenv("CI_COMMIT_SHA"), os.Getenv("GITHUB_SHA"), prHeadSHA)
	}
	if head == "" {
		head = "HEAD"
	}
	if resolvedHead := resolveCommitSHA(workDir, head); resolvedHead != "" {
		head = resolvedHead
	}

	if base != "" {
		if resolvedBase := resolveCommitSHA(workDir, base); resolvedBase != "" {
			base = resolvedBase
		}
		return base, head, fmt.Sprintf("CI 显式范围 (%s..%s)", shortCommitLabel(base), shortCommitLabel(head))
	}

	zeroSHA := "0000000000000000000000000000000000000000"
	// 1. GitHub Actions PR / Push（优先使用不可变 PR 事件基线 SHA / 合并提交双父基线，绝不优先依赖可漂移分支）
	if prBaseSHA != "" && prBaseSHA != zeroSHA && commitExists(workDir, prBaseSHA) {
		if resolvedPRBase := resolveCommitSHA(workDir, prBaseSHA); resolvedPRBase != "" {
			if mb := resolveMergeBase(workDir, resolvedPRBase, head); mb != "" {
				return mb, head, fmt.Sprintf("GitHub PR 不可变基线 (%s..%s)", shortCommitLabel(mb), shortCommitLabel(head))
			}
			return resolvedPRBase, head, fmt.Sprintf("GitHub PR 基线 (%s..%s)", shortCommitLabel(resolvedPRBase), shortCommitLabel(head))
		}
	}
	if os.Getenv("GITHUB_BASE_REF") != "" && commitExists(workDir, head+"^2") {
		if firstParent := resolveCommitSHA(workDir, head+"^1"); firstParent != "" {
			return firstParent, head, fmt.Sprintf("GitHub PR 合并提交基线 (%s..%s)", shortCommitLabel(firstParent), shortCommitLabel(head))
		}
	}
	if ref := strings.TrimSpace(os.Getenv("GITHUB_BASE_REF")); ref != "" {
		for _, candidate := range []string{"origin/" + ref, ref} {
			if commitExists(workDir, candidate) {
				if mb := resolveMergeBase(workDir, candidate, head); mb != "" {
					return mb, head, fmt.Sprintf("GitHub PR 合并基线 (%s -> %s..%s)", candidate, shortCommitLabel(mb), shortCommitLabel(head))
				}
				if candSHA := resolveCommitSHA(workDir, candidate); candSHA != "" {
					return candSHA, head, fmt.Sprintf("GitHub PR 基线 (%s -> %s..%s)", candidate, shortCommitLabel(candSHA), shortCommitLabel(head))
				}
			}
		}
	}
	if before := strings.TrimSpace(os.Getenv("GITHUB_EVENT_BEFORE")); before != "" && before != zeroSHA && commitExists(workDir, before) {
		if beforeSHA := resolveCommitSHA(workDir, before); beforeSHA != "" {
			return beforeSHA, head, fmt.Sprintf("GitHub Push 范围 (%s..%s)", shortCommitLabel(beforeSHA), shortCommitLabel(head))
		}
	}

	// 2. GitLab CI MR / Push
	if mrBase := strings.TrimSpace(os.Getenv("CI_MERGE_REQUEST_DIFF_BASE_SHA")); mrBase != "" && mrBase != zeroSHA && commitExists(workDir, mrBase) {
		if mrSHA := resolveCommitSHA(workDir, mrBase); mrSHA != "" {
			return mrSHA, head, fmt.Sprintf("GitLab MR 基线 (%s..%s)", shortCommitLabel(mrSHA), shortCommitLabel(head))
		}
	}
	if before := strings.TrimSpace(os.Getenv("CI_COMMIT_BEFORE_SHA")); before != "" && before != zeroSHA && commitExists(workDir, before) {
		if beforeSHA := resolveCommitSHA(workDir, before); beforeSHA != "" {
			return beforeSHA, head, fmt.Sprintf("GitLab Push 范围 (%s..%s)", shortCommitLabel(beforeSHA), shortCommitLabel(head))
		}
	}

	// 3. 回退到当前提交的父提交 HEAD~1..HEAD（锚定不可变 SHA）
	if parentSHA := resolveCommitSHA(workDir, head+"~1"); parentSHA != "" && commitExists(workDir, head) {
		return parentSHA, head, fmt.Sprintf("CI 提交基线 (%s..%s)", shortCommitLabel(parentSHA), shortCommitLabel(head))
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
		oldStrict, oldReport, oldStaged, oldSkipGuard, oldStaticOnly, oldCommit := flagStrict, flagReport, flagStaged, flagSkipGuard, flagStaticOnly, flagVerifyCommit
		oldShareable, oldBase, oldHead, oldSrc := flagVerifyShareable, flagVerifyDiffBase, flagVerifyDiffHead, flagVerifyDiffSource
		defer func() {
			flagStrict, flagReport, flagStaged, flagSkipGuard, flagStaticOnly, flagVerifyCommit = oldStrict, oldReport, oldStaged, oldSkipGuard, oldStaticOnly, oldCommit
			flagVerifyShareable, flagVerifyDiffBase, flagVerifyDiffHead, flagVerifyDiffSource = oldShareable, oldBase, oldHead, oldSrc
		}()

		workDir := "."
		if repoRoot, err := git.GetRepoRoot("."); err == nil && repoRoot != "" {
			workDir = repoRoot
		}
		base, head, src := resolveCIDiffRange(workDir, flagCIBase, flagCIHead)
		explicitHead := resolveCIExplicitHead(flagCIHead)
		if strings.TrimSpace(flagCIBase) != "" && (!commitExists(workDir, base) || !commitExists(workDir, head)) {
			return fmt.Errorf("无法校验 CI Diff 范围: base=%q head=%q 不存在或不是有效提交", base, head)
		}
		if explicitHead != "" && !commitExists(workDir, head) {
			return fmt.Errorf("无法校验 CI 目标提交: head=%q 不存在或不是有效提交，拒绝回退至当前工作树", head)
		}

		flagStrict = true
		flagReport = true
		flagStaged = false
		flagSkipGuard = false
		flagStaticOnly = false
		flagVerifyShareable = true
		flagVerifyDiffBase = base
		flagVerifyDiffHead = head
		flagVerifyDiffSource = src
		if head != "" && commitExists(workDir, head) {
			flagVerifyCommit = head
		} else {
			flagVerifyCommit = ""
		}
		return verifyCmd.RunE(verifyCmd, args)
	},
}

func firstNonEmptyCI(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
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
