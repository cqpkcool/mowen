//go:build windows

package subproc

import (
	"os/exec"
	"syscall"
)

// createNoWindow 是 winbase.h 里的 CREATE_NO_WINDOW。
const createNoWindow = 0x08000000

// NoConsole 让 cmd 起子进程时不新建控制台窗口。必须在 Start/Run **之前**调。
//
// 为什么需要它：本产品的 exe 是 GUI 子系统（构建带 -ldflags "-H=windowsgui"，否则双击先闪一张
// 黑控制台），父进程名下因此没有控制台可继承 —— 每一个 console 子系统的子进程（git、rg、node、
// cmd、powershell）都会被 Windows 单独配一张控制台窗口。任务跑起来就是满屏一闪一闪，
// 而闪的那一下不写日志、不报错，只有屏幕上看得见。
//
// 为什么用 CreationFlags 而不是 SysProcAttr.HideWindow：HideWindow 会往 STARTUPINFO 里写
// SW_HIDE，那是**所有**子进程都读的初始显示状态 —— 面板那一条起的是要给人看的浏览器，
// 顺手就把它藏了。CREATE_NO_WINDOW 只回答「要不要给这个子进程配控制台」，对 GUI 子进程是空操作。
//
// 为什么是 |= 而不是整份赋值：调用方可能已经挂了一份 SysProcAttr（后台 shell 那一条自己拼 CmdLine）。
// 也因此调用顺序有讲究 —— 先赋 SysProcAttr、再调本函数；反过来会被下一行整份换掉。
func NoConsole(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= createNoWindow
}
