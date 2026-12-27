package cmd

import (
	"agate/pkg/harness"
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var verifyStreakMu sync.Mutex
var verifyStreakSeq uint64

func checkAIStateDir(workDir string) error {
	aiDir := filepath.Join(workDir, ".ai-memory")
	for _, p := range []string{"locks/verify-streak.lock", ".verify_streak", ".verify_generation"} {
		if err := harness.CheckProjectPath(workDir, filepath.Join(".ai-memory", p)); err != nil {
			return err
		}
	}
	if info, err := os.Lstat(aiDir); err == nil && !info.IsDir() {
		return fmt.Errorf("状态目录异常（%s 存在但不是目录）", aiDir)
	}
	return nil
}

func acquireVerifyStreakLock(workDir string) (func(), error) {
	if err := checkAIStateDir(workDir); err != nil {
		return nil, err
	}
	verifyStreakMu.Lock()
	lockDir := filepath.Join(workDir, ".ai-memory", "locks")
	if err := os.MkdirAll(lockDir, 0755); err != nil {
		verifyStreakMu.Unlock()
		return nil, fmt.Errorf("创建熔断锁目录失败: %w", err)
	}
	lockPath := filepath.Join(lockDir, "verify-streak.lock")
	seq := atomic.AddUint64(&verifyStreakSeq, 1)
	token := fmt.Sprintf("%d-%d-%d\n", os.Getpid(), time.Now().UnixNano(), seq)
	deadline := time.Now().Add(5 * time.Second)
	for {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if err == nil {
			_, wErr := f.WriteString(token)
			cErr := f.Close()
			if wErr != nil || cErr != nil {
				_ = os.Remove(lockPath)
				verifyStreakMu.Unlock()
				return nil, fmt.Errorf("写入熔断状态锁失败: %v / %v", wErr, cErr)
			}
			return func() {
				if cur, rErr := os.ReadFile(lockPath); rErr == nil && string(cur) == token {
					_ = os.Remove(lockPath)
				}
				verifyStreakMu.Unlock()
			}, nil
		}
		if !os.IsExist(err) {
			// Windows 下并发删除刚关闭的锁文件时，短暂 DELETE_PENDING 会返回 Access is denied
			if runtime.GOOS == "windows" && os.IsPermission(err) && time.Now().Before(deadline) {
				time.Sleep(15 * time.Millisecond)
				continue
			}
			verifyStreakMu.Unlock()
			return nil, fmt.Errorf("创建熔断状态锁失败: %w", err)
		}
		if info, statErr := os.Stat(lockPath); statErr == nil && time.Since(info.ModTime()) > 30*time.Second {
			stalePath := fmt.Sprintf("%s.stale.%d", lockPath, time.Now().UnixNano())
			if os.Rename(lockPath, stalePath) == nil {
				_ = os.Remove(stalePath)
				continue
			}
		}
		if time.Now().After(deadline) {
			verifyStreakMu.Unlock()
			return nil, fmt.Errorf("获取两振熔断状态锁超时: %s", lockPath)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func readVerifyStreakUnlocked(workDir string) (int, error) {
	if err := checkAIStateDir(workDir); err != nil {
		return 0, err
	}
	streakFile := filepath.Join(workDir, ".ai-memory", ".verify_streak")
	data, err := os.ReadFile(streakFile)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("读取两振熔断计数失败 (%s): %w", streakFile, err)
	}
	raw := strings.TrimSpace(string(data))
	count, convErr := strconv.Atoi(raw)
	if convErr != nil || count < 0 {
		return 0, fmt.Errorf("两振熔断计数文件损坏 (%s): 非法计数 %q", streakFile, raw)
	}
	return count, nil
}

// beginVerification 与计数共用同一把锁读取代次。保留原十进制计数文件以兼容旧版。
func beginVerification(workDir string) (int, string, error) {
	unlock, err := acquireVerifyStreakLock(workDir)
	if err != nil {
		return 0, "", err
	}
	defer unlock()
	count, err := readVerifyStreakUnlocked(workDir)
	if err != nil {
		return 0, "", err
	}
	generation, err := readGenerationUnlocked(workDir)
	return count, generation, err
}

func readGenerationUnlocked(workDir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(workDir, ".ai-memory", ".verify_generation"))
	if os.IsNotExist(err) {
		return "", nil
	}
	return string(data), err
}

func verifyFailureStreakE(workDir string) (int, error) {
	unlock, err := acquireVerifyStreakLock(workDir)
	if err != nil {
		return 0, err
	}
	defer unlock()
	return readVerifyStreakUnlocked(workDir)
}

func verifyFailureStreak(workDir string) int {
	count, err := verifyFailureStreakE(workDir)
	if err != nil {
		return 0
	}
	return count
}

func recordVerifySuccessE(workDir string) error {
	_, gen, err := beginVerification(workDir)
	if err != nil {
		return err
	}
	return recordCurrentSuccessE(workDir, gen)
}

func recordCurrentSuccessE(workDir, generation string) error {
	unlock, err := acquireVerifyStreakLock(workDir)
	if err != nil {
		return err
	}
	defer unlock()
	current, err := readGenerationUnlocked(workDir)
	if err != nil {
		return err
	}
	if current != generation {
		return fmt.Errorf("验证期间发生了新的失败，保留最新熔断状态，请重新验证")
	}
	streakFile := filepath.Join(workDir, ".ai-memory", ".verify_streak")
	if err := os.Remove(streakFile); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("清理两振熔断计数文件失败 (%s): %w", streakFile, err)
	}
	return nil
}

func recordVerifySuccess(workDir string) {
	_ = recordVerifySuccessE(workDir)
}

func recordVerifyFailureE(workDir string) (int, error) {
	unlock, err := acquireVerifyStreakLock(workDir)
	if err != nil {
		return 0, err
	}
	defer unlock()

	streakDir := filepath.Join(workDir, ".ai-memory")
	if err := os.MkdirAll(streakDir, 0755); err != nil {
		return 0, fmt.Errorf("创建两振熔断状态目录失败: %w", err)
	}
	current, err := readVerifyStreakUnlocked(workDir)
	if err != nil {
		return 0, err
	}
	// 先更新代次。即使计数写入异常，较早启动的成功验证也不能清掉较新的失败。
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return 0, err
	}
	if err := harness.WriteFileAtomic(filepath.Join(streakDir, ".verify_generation"), []byte(fmt.Sprintf("%x", token)), 0600); err != nil {
		return 0, fmt.Errorf("更新验证代次失败: %w", err)
	}
	next := current + 1
	streakFile := filepath.Join(streakDir, ".verify_streak")
	if err := harness.WriteFileAtomic(streakFile, []byte(fmt.Sprintf("%d", next)), 0644); err != nil {
		return 0, fmt.Errorf("持久化两振熔断计数失败: %w", err)
	}
	return next, nil
}

func recordVerifyFailure(workDir string) int {
	count, err := recordVerifyFailureE(workDir)
	if err != nil {
		return 0
	}
	return count
}

func printCircuitBreakerWarning(out io.Writer, count int) {
	if count >= 2 {
		if out == nil {
			out = os.Stdout
		}
		fmt.Fprintln(out)
		fmt.Fprintln(out, "\033[91m╔════════════════════════════════════════════════════════════════════════════╗\033[0m")
		fmt.Fprintf(out, "\033[91m║ 🛑 触发两振熔断警示 (Two-Strike Circuit Breaker: 连续失败第 %d 次)          ║\033[0m\n", count)
		fmt.Fprintln(out, "\033[91m║ ────────────────────────────────────────────────────────────────────────── ║\033[0m")
		fmt.Fprintln(out, "\033[91m║ 根据 AI 协同工程规约：连续 2 次自检未通过，严禁 Agent 继续盲目重试！       ║\033[0m")
		fmt.Fprintln(out, "\033[91m║ 请立即停止自动化尝试，主动向人类用户发起求助，或重新核对技术方案与契约。   ║\033[0m")
		fmt.Fprintln(out, "\033[91m╚════════════════════════════════════════════════════════════════════════════╝\033[0m")
		fmt.Fprintln(out)
	}
}
