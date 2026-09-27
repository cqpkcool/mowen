//go:build unix

package instancelock

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// errBusy 是「确有他人在持锁」这一种失败，Acquire 据此才包装成 BusyError。
var errBusy = errors.New("another instance holds the lock")

func lockFile(f *os.File) error {
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		// flock 的非阻塞失败在 unix 上就是 EWOULDBLOCK（它与 EAGAIN 在本机同值）。
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return errBusy
		}
		return fmt.Errorf("flock %s: %w", f.Name(), err)
	}
	return nil
}

func unlockFile(f *os.File) {
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
