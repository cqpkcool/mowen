//go:build windows

package impl

import "syscall"

// sysProcAttrNewPGrp Windows 上不需要进程组（taskkill /T 递归结束整棵树）。
func sysProcAttrNewPGrp() *syscall.SysProcAttr {
	return nil
}
