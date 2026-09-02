//go:build !windows

package impl

import "syscall"

// sysProcAttrNewPGrp 在 POSIX 上让子进程进入独立进程组，便于 kill 整棵树。
func sysProcAttrNewPGrp() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}
