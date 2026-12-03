package git

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
)

// GetGitDiff 获取当前仓库的 Git Diff 文本（支持 staged 模式）
func GetGitDiff(staged bool, dir ...string) (string, error) {
	root, err := GetRepoRoot(dir...)
	if err != nil {
		return "", err
	}

	args := []string{"-c", "core.quotepath=false", "diff"}
	if staged {
		args = append(args, "--cached")
	}

	cmd := exec.Command("git", args...)
	cmd.Dir = root
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git diff 失败: %s: %w", strings.TrimSpace(stderr.String()), err)
	}

	return stdout.String(), nil
}

// GetGitDiffRange 获取两个 Git 提交/引用范围之间的 Diff 文本（用于 CI PR 与推送基线对比）。
func GetGitDiffRange(base, head string, dir ...string) (string, error) {
	root, err := GetRepoRoot(dir...)
	if err != nil {
		return "", err
	}
	base = strings.TrimSpace(base)
	head = strings.TrimSpace(head)
	if base == "" || head == "" || strings.HasPrefix(base, "-") || strings.HasPrefix(head, "-") {
		return "", fmt.Errorf("非法的 Diff 提交范围: base=%q head=%q", base, head)
	}
	for _, ref := range []string{base, head} {
		chk := exec.Command("git", "rev-parse", "--verify", "--quiet", ref+"^{commit}")
		chk.Dir = root
		if err := chk.Run(); err != nil {
			return "", fmt.Errorf("无法解析 Diff 基线提交 %q: %w", ref, err)
		}
	}

	cmd := exec.Command("git", "-c", "core.quotepath=false", "diff", base+".."+head)
	cmd.Dir = root
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git diff %s..%s 失败: %s: %w", base, head, strings.TrimSpace(stderr.String()), err)
	}
	return stdout.String(), nil
}

// GetGitMetadata 获取当前 Git 分支名与最近一次 Commit 的短 Hash
func GetGitMetadata(dir ...string) (branch string, commit string, err error) {
	root, err := GetRepoRoot(dir...)
	if err != nil {
		return "", "", err
	}

	// 1. 获取分支名
	cmdBranch := exec.Command("git", "rev-parse", "--abbrev-ref", "HEAD")
	cmdBranch.Dir = root
	var outBranch bytes.Buffer
	cmdBranch.Stdout = &outBranch
	if err := cmdBranch.Run(); err == nil {
		branch = strings.TrimSpace(outBranch.String())
	} else {
		// 空仓库尚无 Commit 时，回退通过 symbolic-ref 获取当前分支名
		cmdSym := exec.Command("git", "symbolic-ref", "--short", "-q", "HEAD")
		cmdSym.Dir = root
		var outSym bytes.Buffer
		cmdSym.Stdout = &outSym
		if symErr := cmdSym.Run(); symErr == nil {
			branch = strings.TrimSpace(outSym.String())
		}
	}

	// 2. 获取 Commit 短 Hash
	cmdCommit := exec.Command("git", "rev-parse", "--short", "HEAD")
	cmdCommit.Dir = root
	var outCommit bytes.Buffer
	cmdCommit.Stdout = &outCommit
	if err := cmdCommit.Run(); err == nil {
		commit = strings.TrimSpace(outCommit.String())
	}

	return branch, commit, nil
}
