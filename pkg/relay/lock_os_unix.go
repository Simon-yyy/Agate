//go:build !windows

package relay

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

func acquireOSFileMutex(mutexPath string, timeout time.Duration) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(mutexPath), 0755); err != nil {
		return nil, fmt.Errorf("创建系统级互斥锁目录失败: %w", err)
	}
	f, err := os.OpenFile(mutexPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("打开系统级互斥锁文件失败: %w", err)
	}

	deadline := time.Now().Add(timeout)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				_ = f.Close()
			}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			_ = f.Close()
			return nil, fmt.Errorf("获取系统级文件锁失败: %w", err)
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("等待系统级文件互斥锁超时: %s", mutexPath)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
