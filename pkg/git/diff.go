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

// GetGitDiffBetweenTrees 获取两棵已锁定 Git 树快照 OID 之间的完整 Diff 文本
func GetGitDiffBetweenTrees(baseTreeOID, targetTreeOID string, dir ...string) (string, error) {
	root, err := GetRepoRoot(dir...)
	if err != nil {
		return "", err
	}
	baseTreeOID = strings.TrimSpace(baseTreeOID)
	targetTreeOID = strings.TrimSpace(targetTreeOID)
	if baseTreeOID == "" || strings.HasPrefix(baseTreeOID, "-") || targetTreeOID == "" || strings.HasPrefix(targetTreeOID, "-") {
		return "", fmt.Errorf("非法的 Git 树快照标识: base=%q target=%q", baseTreeOID, targetTreeOID)
	}
	for _, treeOID := range []string{baseTreeOID, targetTreeOID} {
		chk := exec.Command("git", "rev-parse", "--verify", "--quiet", treeOID+"^{tree}")
		chk.Dir = root
		if err := chk.Run(); err != nil {
			return "", fmt.Errorf("无法解析树快照 %q: %w", treeOID, err)
		}
	}

	cmd := exec.Command("git", "-c", "core.quotepath=false", "diff-tree", "-p", "-r", "-M", "--no-commit-id", baseTreeOID, targetTreeOID)
	cmd.Dir = root
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git diff-tree %s..%s 失败: %s: %w", baseTreeOID, targetTreeOID, strings.TrimSpace(stderr.String()), err)
	}
	return stdout.String(), nil
}

// GetGitDiffToTree 获取 HEAD^{tree}（空仓库时为空树）到指定树快照 OID 之间的完整 Diff 文本
func GetGitDiffToTree(treeOID string, dir ...string) (string, error) {
	root, err := GetRepoRoot(dir...)
	if err != nil {
		return "", err
	}
	baseRef := ""
	headCmd := exec.Command("git", "rev-parse", "--verify", "--quiet", "HEAD^{tree}")
	headCmd.Dir = root
	if out, err := headCmd.Output(); err == nil && strings.TrimSpace(string(out)) != "" {
		baseRef = strings.TrimSpace(string(out))
	} else {
		emptyCmd := exec.Command("git", "hash-object", "-t", "tree", "--stdin")
		emptyCmd.Dir = root
		emptyCmd.Stdin = strings.NewReader("")
		emptyOut, emptyErr := emptyCmd.Output()
		if emptyErr != nil {
			return "", fmt.Errorf("计算 Git 空树基准失败: %w", emptyErr)
		}
		baseRef = strings.TrimSpace(string(emptyOut))
	}
	return GetGitDiffBetweenTrees(baseRef, treeOID, root)
}

// GetGitCommitDiff 获取单个提交（支持首个 root 提交）的完整 Diff 与短 Hash
func GetGitCommitDiff(commitSpec string, dir ...string) (string, string, error) {
	root, err := GetRepoRoot(dir...)
	if err != nil {
		return "", "", err
	}
	commitSpec = strings.TrimSpace(commitSpec)
	if commitSpec == "" || strings.HasPrefix(commitSpec, "-") {
		return "", "", fmt.Errorf("非法的提交引用: %q", commitSpec)
	}
	revCmd := exec.Command("git", "rev-parse", "--verify", "--quiet", commitSpec+"^{commit}")
	revCmd.Dir = root
	fullOut, err := revCmd.Output()
	if err != nil {
		return "", "", fmt.Errorf("无法解析提交快照 %q: %w", commitSpec, err)
	}
	fullSHA := strings.TrimSpace(string(fullOut))

	shortSHA := fullSHA
	if len(shortSHA) > 7 {
		shortSHA = shortSHA[:7]
	}
	shortCmd := exec.Command("git", "rev-parse", "--short", fullSHA)
	shortCmd.Dir = root
	if shortOut, sErr := shortCmd.Output(); sErr == nil && strings.TrimSpace(string(shortOut)) != "" {
		shortSHA = strings.TrimSpace(string(shortOut))
	}

	cmd := exec.Command("git", "-c", "core.quotepath=false", "diff-tree", "-p", "-r", "-M", "--root", "--no-commit-id", fullSHA)
	cmd.Dir = root
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", shortSHA, fmt.Errorf("git diff-tree %s 失败: %s: %w", fullSHA, strings.TrimSpace(stderr.String()), err)
	}
	return stdout.String(), shortSHA, nil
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
