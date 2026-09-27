//go:build windows

package tray

import (
	"errors"
	"os"
)

// HideConsole 把控制台窗口藏起来，但**不** FreeConsole，而且只藏我们自己的那一张。
//
// 为什么是 ShowWindow(SW_HIDE) 而不是 FreeConsole：
//   - FreeConsole 会把 stdout/stderr 一起断开。本项目的运行日志是「文件 + stdout 双写」，
//     断开之后日志文件仍在，但任何写 stdout 的地方都可能拿到错，排查时少一半线索；
//   - 而且 FreeConsole 之后想再 attach 回来（用户从终端重启）就没有抓手了。
//     藏窗口是可逆的：托盘菜单里那行「退出」走的仍是同一个进程的正常收尾。
//
// 为什么不藏「此刻挂着的这一张」：从 cmd / PowerShell 里敲 `server.exe --window --tray` 时，
// 进程继承的是**用户自己的终端窗口**，ShowWindow(SW_HIDE) 会让它当着开发者的面消失
// （他还得盲打才能把它召回来）。判据只有名单里是不是只剩我们一个 PID，见 console.go。
//
// 只有桌面形态才调它（--tray 或 --window）。命令行、e2e、冒烟、--autostart 的三种模式
// 一切照旧，否则会把 e2e 的输出管道和 CI 的日志一起弄没。
func HideConsole() error {
	// 归谁那句住在 ConsoleIsOwn 里（藏窗口与「失败时把窗口留住」问的是同一件事），
	// 而且排在动手**之前**：先藏了再问名单，用户的终端已经消失了，问出来也还不回去。
	if !ConsoleIsOwn() {
		return nil
	}
	h := getConsoleWindow()
	// ShowWindow 的返回值是**窗口之前的可见性**，不是成功与否 —— 已经隐藏的窗口会返回 FALSE。
	// 把它当错误码会让「第二次隐藏」变成失败，这是 Win32 里最经典的一处误读。
	showWindow(h, swHide)
	// 要读就读真凭据：窗口现在到底还可见吗。
	if isWindowVisible(h) {
		return errors.New("ShowWindow(SW_HIDE) 之后控制台仍然可见")
	}
	return nil
}

// ConsoleIsOwn 报告此刻挂着的那张控制台窗口是不是**只为这个进程**新建的。
//
// 三种「不是」：根本没有控制台（-H windowsgui、CREATE_NO_WINDOW、被无控制台的父进程拉起）、
// 名单里还挂着别人（cmd / PowerShell / 拉起我们的脚本 —— 那是用户自己的终端）、
// 名单读不到（宁可保守，见 console.go 顶上那段）。
//
// 为什么这是一个导出口而不是 HideConsole 的内部细节：调用方问的是相反的动作 ——
// 一个要把窗口藏起来，一个要在启动失败时把窗口**留住**给用户读。两条都只在
// 「这张黑窗是我们自己的」时才成立，而判据只有一份；各写一遍迟早分叉成
// 「藏的时候认为归我们、留的时候认为不归我们」。
func ConsoleIsOwn() bool {
	h := getConsoleWindow()
	if h == 0 {
		// 本来就没有控制台：没什么可藏的，也没什么可留的，也不是错误。
		return false
	}
	ids, ok := consoleProcessIDs()
	if !ok {
		return false
	}
	return consoleIsOwn(uint32(os.Getpid()), ids)
}
