package git

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// EnsureRepository 在目录还不属于任何 Git 仓库时执行一次 git init。
// 已有仓库、worktree 或 submodule 返回 created=false，不重复初始化。
// 不写用户身份，不提交，不指定分支，默认分支沿用本机 Git 的 init.defaultBranch。
func EnsureRepository(dir string) (bool, error) {
	physical, err := resolvePhysicalDir(dir)
	if err != nil {
		return false, err
	}
	if _, err := GetGitCommonDir(physical); err == nil {
		return false, nil
	}
	if reason := AutoGitInitBlockReason(physical); reason != "" {
		return false, fmt.Errorf("%s", reason)
	}
	cmd := exec.Command("git", "init")
	cmd.Dir = physical
	out, err := cmd.CombinedOutput()
	if err != nil {
		detail := strings.TrimSpace(string(out))
		if detail == "" {
			return false, fmt.Errorf("git init 失败: %w", err)
		}
		return false, fmt.Errorf("git init 失败: %s: %w", detail, err)
	}
	return true, nil
}

// AutoGitInitBlockReason 在当前目录还不是仓库，且物理位置是家目录或文件系统根目录时返回拒绝原因。
// 已有仓库返回空字符串，调用方应继续使用现有仓库。
func AutoGitInitBlockReason(dir string) string {
	physical, err := resolvePhysicalDir(dir)
	if err != nil {
		return "无法解析目录，拒绝自动初始化 Git 仓库"
	}
	if _, err := GetGitCommonDir(physical); err == nil {
		return ""
	}
	return gitInitPathRefusal(physical)
}

// ResolvePhysicalDir 解析目录的绝对物理路径（穿透符号链接与 Windows 目录联接）。
func ResolvePhysicalDir(dir string) (string, error) {
	return resolvePhysicalDir(dir)
}

func resolvePhysicalDir(dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		dir = "."
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("无法解析目录: %w", err)
	}
	abs = filepath.Clean(abs)
	if realPath, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(realPath), nil
	}

	// 若目标或其末尾几层尚不存在，尽量对存在的最深父目录解析软链接再拼回
	cur := abs
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		if realParent, err := filepath.EvalSymlinks(cur); err == nil {
			parts := append([]string{realParent}, tail...)
			return filepath.Clean(filepath.Join(parts...)), nil
		}
	}
	return abs, nil
}

func samePhysicalDirPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	if errA == nil && errB == nil && os.SameFile(infoA, infoB) {
		return true
	}
	cleanA := filepath.Clean(a)
	cleanB := filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(cleanA, cleanB)
	}
	return cleanA == cleanB
}

func gitInitPathRefusal(physical string) string {
	cleaned := filepath.Clean(physical)
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		homePhysical, hErr := resolvePhysicalDir(home)
		if hErr != nil {
			homePhysical = filepath.Clean(home)
		}
		if samePhysicalDirPath(cleaned, homePhysical) {
			return "拒绝在家目录初始化 Git 仓库，请换到具体工程目录"
		}
	}
	if strings.EqualFold(filepath.Dir(cleaned), cleaned) {
		return "拒绝在文件系统根目录初始化 Git 仓库，请换到具体工程目录"
	}
	return ""
}
