//go:build windows

package instancelock

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

const (
	lockfileFailImmediately = 0x00000001
	lockfileExclusiveLock   = 0x00000002
	// 整个文件加锁：low/high 都取 0xFFFFFFFF 表示从 0 开始的 2^64-1 字节。
	lockAllBytes = ^uint32(0)
)

// errBusy 是「确有他人在持锁」这一种失败，Acquire 据此才包装成 BusyError。
var errBusy = errors.New("another instance holds the lock")

func lockFile(f *os.File) error {
	// lpOverlapped 不能传 nil：LockFileEx 会直接解引用它（实测 0xc0000005 崩在读地址 0x10）。
	// 同步句柄下它的 Offset/OffsetHigh 就是加锁区间的起点，零值 = 从第 0 字节起锁满整个文件。
	var ov windows.Overlapped
	err := windows.LockFileEx(windows.Handle(f.Fd()), lockfileExclusiveLock|lockfileFailImmediately,
		0, lockAllBytes, lockAllBytes, &ov)
	if err == nil {
		return nil
	}
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return errBusy
	}
	return fmt.Errorf("LockFileEx 失败: %w", err)
}

func unlockFile(f *os.File) {
	var ov windows.Overlapped
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, lockAllBytes, lockAllBytes, &ov)
}
