//go:build windows

package tray

// 前台锁那半的**授权**口。本文件只有一件事，与 console_windows.go 同一种理由：
// 判定与平台无关的部分住在别处，真正碰 Win32 的那一句单独钉在带平台名的文件里。

import (
	"errors"
	"fmt"
	"syscall"
)

// AllowForeground 把「抢前台」这项权限交给 pid 那个进程。
//
// 为什么必须有这一句：Windows 的前台锁规定 SetForegroundWindow 只有**此刻的前台进程**
// （以及被它明确授权过的进程）调得动，别人调的返回 FALSE，系统只让任务栏图标闪一下。
// 于是「第二个实例请第一个把窗口带回前台」这条路上，真正有权做这件事的是刚被用户双击起来的
// 那一个 —— 它是那一刻的前台进程，而被叫醒的那个不是。文档化的握手就是这一句：
// 前台进程调 AllowSetForegroundWindow(对方 pid)，之后对方的 SetForegroundWindow 才被放行。
//
// 报错不是故障而是事实：调它的进程此刻不是前台（用户已经切到别的窗口去了），那种情况下
// 这一句本来就无从授权。调用方不该把它当成失败去补救 —— 对面会如实回「没抢到前台」并闪
// 任务栏，那一句就是给用户的交代（见 internal/app/wake_cli.go）。
func AllowForeground(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("没有可授权的进程 id（收到 %d）", pid)
	}
	// ASFW_ANY（-1）是「授权给任何进程」，那一档等于把前台锁整个关掉，这里不用：
	// 我们明确知道要授权给谁（锁的身份文件里写着对方的 pid）。
	r1, _, e := procAllowSetForegroundWindow.Call(uintptr(pid))
	if r1 == 0 {
		return fmt.Errorf("AllowSetForegroundWindow 被拒绝（进程 %d）：%v", pid, errOrAccessDenied(e))
	}
	return nil
}

// errOrAccessDenied 把「没有 last error」这一档补成人话。
//
// 这个 API 失败时的 last error 通常是 ERROR_ACCESS_DENIED(5) —— 意思就是「你不是前台进程」。
// 但 x/sys 的 Call 在无错时也会给一个值为 0 的 syscall.Errno（见 callErr 那段），
// 原样打出来是「Access is denied. (0)」这类读不出所以然的串，所以零值单独说清楚。
func errOrAccessDenied(e error) error {
	var en syscall.Errno
	if e == nil || (errors.As(e, &en) && en == 0) {
		return errors.New("系统没有给出原因（通常意味着调用方不是此刻的前台进程）")
	}
	return e
}
