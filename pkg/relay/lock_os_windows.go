//go:build windows

package relay

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"
)

var (
	kernel32DLL      = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx   = kernel32DLL.NewProc("LockFileEx")
	procUnlockFileEx = kernel32DLL.NewProc("UnlockFileEx")
)

const (
	lockfileFailImmediately = 0x00000001
	lockfileExclusiveLock   = 0x00000002
	errLockViolation        = syscall.Errno(33)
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
		var overlapped syscall.Overlapped
		r1, _, callErr := procLockFileEx.Call(
			uintptr(f.Fd()),
			uintptr(lockfileExclusiveLock|lockfileFailImmediately),
			0,
			1,
			0,
			uintptr(unsafe.Pointer(&overlapped)),
		)
		if r1 != 0 {
			return func() {
				var ul syscall.Overlapped
				_, _, _ = procUnlockFileEx.Call(uintptr(f.Fd()), 0, 1, 0, uintptr(unsafe.Pointer(&ul)))
				_ = f.Close()
			}, nil
		}
		if callErr != errLockViolation && callErr != syscall.ERROR_IO_PENDING {
			_ = f.Close()
			return nil, fmt.Errorf("获取系统级文件锁失败: %w", callErr)
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("等待系统级文件互斥锁超时: %s", mutexPath)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
