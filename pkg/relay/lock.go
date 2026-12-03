package relay

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"agate/pkg/harness"
)

// DefaultLeaseDuration 默认任务租约超时时间（2 小时防死锁）
const DefaultLeaseDuration = 2 * time.Hour

const lockTransitionTimeout = 5 * time.Second
const lockTransitionStaleAfter = 30 * time.Second

var transitionSeq uint64

// 测试钩子：允许测试注入自定义重命名逻辑以模拟持久回收失败
var renameTransitionFile = os.Rename

// TaskLock 任务互斥软租约锁结构
type TaskLock struct {
	TaskId     string    `json:"task_id"`
	OwnerAgent string    `json:"owner_agent"`
	Role       string    `json:"role,omitempty"`
	SessionId  string    `json:"session_id,omitempty"`
	Generation uint64    `json:"generation,omitempty"`
	AcquiredAt time.Time `json:"acquired_at"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// DetectCurrentSessionId 探测当前终端或 Agent 会话唯一标识，用于同工具多会话并发隔离
func DetectCurrentSessionId() string {
	for _, key := range []string{
		"AGATE_SESSION_ID",
		"CODEX_SESSION_ID",
		"CODEX_THREAD_ID",
		"TERM_SESSION_ID",
		"WT_SESSION",
	} {
		if val := strings.TrimSpace(os.Getenv(key)); val != "" {
			return val
		}
	}
	return ""
}

// IsExpired 检查租约是否已过期
func (l *TaskLock) IsExpired() bool {
	return time.Now().After(l.ExpiresAt)
}

// GetLockPath 获取锁文件物理路径
func GetLockPath(rootDir string) string {
	if rootDir == "" {
		rootDir = "."
	}
	return filepath.Join(rootDir, ".ai-memory", "locks", "task.lock")
}

func getLockTransitionPath(rootDir string) string {
	return GetLockPath(rootDir) + ".transition"
}

// acquireLockTransitionGuard 在检查与写入任务锁及看板之间建立跨进程互斥。
// 借助操作系统内核文件锁串行化过渡文件创建、陈旧回收与令牌核验删除，彻底消除检查-删除 TOCTOU；
// 陈旧重命名失败时同样遵循统一等待退避与截止时间，防止忙等。
func acquireLockTransitionGuard(rootDir string) (func(), error) {
	guardPath := getLockTransitionPath(rootDir)
	mutexPath := GetLockPath(rootDir) + ".oslock"
	if err := os.MkdirAll(filepath.Dir(guardPath), 0755); err != nil {
		return nil, fmt.Errorf("创建任务锁目录失败: %w", err)
	}

	seq := atomic.AddUint64(&transitionSeq, 1)
	token := fmt.Sprintf("%d-%d-%d", os.Getpid(), time.Now().UnixNano(), seq)
	deadline := time.Now().Add(lockTransitionTimeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, fmt.Errorf("等待任务锁过渡互斥超时，请稍后重试")
		}
		releaseOS, osErr := acquireOSFileMutex(mutexPath, remaining)
		if osErr != nil {
			return nil, fmt.Errorf("等待任务锁过渡互斥超时，请稍后重试")
		}

		guard, err := os.OpenFile(guardPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err == nil {
			_, writeErr := guard.WriteString(token)
			closeErr := guard.Close()
			if writeErr != nil || closeErr != nil {
				_ = os.Remove(guardPath)
				releaseOS()
				if writeErr != nil {
					return nil, fmt.Errorf("写入任务锁过渡标识失败: %w", writeErr)
				}
				return nil, fmt.Errorf("关闭任务锁过渡文件失败: %w", closeErr)
			}
			releaseOS()
			return func() {
				// 在系统级互斥锁保护下核验令牌并移除，杜绝判断代次与删除之间误删继任者锁
				relOS, relErr := acquireOSFileMutex(mutexPath, lockTransitionTimeout)
				if relErr == nil {
					defer relOS()
				}
				if cur, readErr := os.ReadFile(guardPath); readErr == nil && string(cur) == token {
					_ = os.Remove(guardPath)
				}
			}, nil
		}
		if !os.IsExist(err) {
			releaseOS()
			return nil, fmt.Errorf("创建任务锁过渡文件失败: %w", err)
		}

		recovered := false
		if info, statErr := os.Stat(guardPath); statErr == nil && time.Since(info.ModTime()) > lockTransitionStaleAfter {
			stalePath := fmt.Sprintf("%s.stale.%d.%d", guardPath, time.Now().UnixNano(), seq)
			if renameErr := renameTransitionFile(guardPath, stalePath); renameErr == nil {
				_ = os.Remove(stalePath)
				recovered = true
			}
		}
		releaseOS()
		if recovered && !time.Now().After(deadline) {
			continue
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("等待任务锁过渡互斥超时，请稍后重试")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// ReadLock 读取当前存在的锁信息
func ReadLock(rootDir string) (*TaskLock, error) {
	path := GetLockPath(rootDir)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil // 锁不存在
		}
		return nil, fmt.Errorf("读取任务锁失败 [%s]: %w", path, err)
	}

	var lock TaskLock
	if err := json.Unmarshal(data, &lock); err != nil {
		// 损坏的锁视为无效
		return nil, nil
	}

	return &lock, nil
}

func acquireLockLocked(rootDir string, taskId, agent, role string, lease time.Duration, force bool) (*TaskLock, error) {
	if strings.TrimSpace(agent) == "" {
		return nil, fmt.Errorf("抢占任务锁失败: agent 身份不能为空白字符")
	}
	if lease == 0 {
		lease = DefaultLeaseDuration
	}

	currentLock, err := ReadLock(rootDir)
	if err != nil {
		return nil, err
	}

	currentSessionId := DetectCurrentSessionId()
	now := time.Now()
	var nextGen uint64 = 1
	if currentLock != nil {
		nextGen = currentLock.Generation + 1
		if !currentLock.IsExpired() && !force {
			if currentLock.TaskId != "" && taskId != "" && currentLock.TaskId != taskId {
				return nil, fmt.Errorf("任务锁当前绑定在任务 [%s] 上，与当前任务 [%s] 不一致（请使用 --force 强制覆盖）",
					currentLock.TaskId, taskId)
			}
			if currentLock.OwnerAgent != agent {
				return nil, fmt.Errorf("任务当前正被 [%s] 锁定施工 (租约至 %s)。请等待其交接或使用 --force 强制认领",
					currentLock.OwnerAgent, currentLock.ExpiresAt.Format("15:04:05"))
			}
			if currentLock.SessionId != "" && currentSessionId != "" && currentLock.SessionId != currentSessionId {
				return nil, fmt.Errorf("任务当前正被同一工具 [%s] 的另一会话 (%s) 锁定施工，请等待其交接或使用 --force",
					currentLock.OwnerAgent, currentLock.SessionId)
			}
		}
	}

	effectiveRole := strings.TrimSpace(role)
	if effectiveRole == "" && currentLock != nil && currentLock.OwnerAgent == agent {
		effectiveRole = currentLock.Role
	}

	newLock := &TaskLock{
		TaskId:     taskId,
		OwnerAgent: agent,
		Role:       effectiveRole,
		SessionId:  currentSessionId,
		Generation: nextGen,
		AcquiredAt: now,
		ExpiresAt:  now.Add(lease),
	}

	data, err := json.MarshalIndent(newLock, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("序列化任务锁失败: %w", err)
	}

	lockPath := GetLockPath(rootDir)
	if err := os.MkdirAll(filepath.Dir(lockPath), 0755); err != nil {
		return nil, fmt.Errorf("创建锁目录失败: %w", err)
	}

	if err := harness.WriteFileAtomic(lockPath, data, 0644); err != nil {
		return nil, fmt.Errorf("写入任务锁失败: %w", err)
	}

	return newLock, nil
}

func releaseLockLocked(rootDir string, agent string, force bool) error {
	if !force && strings.TrimSpace(agent) == "" {
		return fmt.Errorf("释放任务锁失败: 非强制释放时 agent 身份不能为空白字符")
	}

	lock, err := ReadLock(rootDir)
	if err != nil {
		return err
	}
	if lock == nil {
		return nil // 无锁可释
	}

	if !force && !lock.IsExpired() {
		if lock.OwnerAgent != agent {
			return fmt.Errorf("无权释放由 [%s] 持有的任务锁 (请使用 --force 强制释放)", lock.OwnerAgent)
		}
		currentSessionId := DetectCurrentSessionId()
		if lock.SessionId != "" && currentSessionId != "" && lock.SessionId != currentSessionId {
			return fmt.Errorf("任务当前正被同一工具 [%s] 的另一会话 (%s) 锁定施工，请等待其交接或使用 --force",
				lock.OwnerAgent, lock.SessionId)
		}
	}

	lockPath := GetLockPath(rootDir)
	if err := os.Remove(lockPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("删除任务锁文件失败 [%s]: %w", lockPath, err)
	}

	return nil
}

// AcquireLock 抢占或续约任务租约锁
func AcquireLock(rootDir string, taskId, agent string, lease time.Duration, force bool) (*TaskLock, error) {
	return AcquireLockWithRole(rootDir, taskId, agent, "", lease, force)
}

// AcquireLockWithRole 抢占或续约带角色标识的任务租约锁
func AcquireLockWithRole(rootDir string, taskId, agent, role string, lease time.Duration, force bool) (*TaskLock, error) {
	if strings.TrimSpace(agent) == "" {
		return nil, fmt.Errorf("抢占任务锁失败: agent 身份不能为空白字符")
	}
	releaseGuard, err := acquireLockTransitionGuard(rootDir)
	if err != nil {
		return nil, err
	}
	defer releaseGuard()
	return acquireLockLocked(rootDir, taskId, agent, role, lease, force)
}

// ReleaseLock 释放任务租约锁
func ReleaseLock(rootDir string, agent string, force bool) error {
	if !force && strings.TrimSpace(agent) == "" {
		return fmt.Errorf("释放任务锁失败: 非强制释放时 agent 身份不能为空白字符")
	}
	releaseGuard, err := acquireLockTransitionGuard(rootDir)
	if err != nil {
		return err
	}
	defer releaseGuard()
	return releaseLockLocked(rootDir, agent, force)
}
