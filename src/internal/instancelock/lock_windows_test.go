//go:build windows

package instancelock

import (
	"errors"
	"testing"
)

// TestLockFileAccessErrorIsNotBusy 钉住 Windows 侧的错误分类：只有 ERROR_LOCK_VIOLATION
// 才算「别人在持锁」，其它失败必须原样上报。
//
// 不分开的话，一次环境故障会被报成「已有实例在跑」，用户被告知去开一个根本不存在的服务地址。
// 这里用「句柄已关闭」造一个确定性的非持锁失败（实测 LockFileEx 报 ERROR_INVALID_HANDLE，
// 不是 33）。顺带记下实测反例：只读句柄申请排他锁在 Windows 上**会成功**，
// 所以 LOCKFILE_EXCLUSIVE_LOCK 并不像文档暗示的那样要求写权限 —— 拿它当探针是错的。
func TestLockFileAccessErrorIsNotBusy(t *testing.T) {
	dir := t.TempDir()
	l, err := Acquire(dir)
	if err != nil {
		t.Fatalf("准备环境时加锁失败: %v", err)
	}
	f := l.file
	l.file = nil // 亲手拿走句柄：Release 不该再关它
	if err := f.Close(); err != nil {
		t.Fatalf("关闭句柄失败: %v", err)
	}

	err = lockFile(f)
	if err == nil {
		t.Fatal("对已关闭的句柄加锁竟然成功：本用例的前提（区分错误种类）不成立")
	}
	if errors.Is(err, errBusy) {
		t.Fatalf("环境故障被误分类成「他人持锁」: %v", err)
	}
}
