//go:build windows

package tray

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 这一层是本包唯一直接碰 Win32 的地方。绑定方式沿用仓库既有惯例
// （见 tool/nuphus/winapi_windows.go）：x/sys/windows 的 LazySystemDLL + NewProc 自己点名要哪些函数。
//
// 【这一层曾经有什么，以及为什么现在没有】
// 曾经这里是托盘本身：RegisterClassEx + CreateWindowEx 造一张隐藏消息窗口、
// Shell_NotifyIcon 挂图标、自定义回调消息派发左键/双击/右键、TrackPopupMenu 弹菜单、
// SetTimer 去歧义单击与双击、CreateDIBSection + CreateIconIndirect 现画 HICON。
// 约六百行，2026-09-28 整批退场，换成 fyne.io/systray（见 tray_fyne_windows.go）。
//
// 退场的理由不是「手写不好」，是两件事同时成立：
//   - systray 的 Windows 实现只有 syscall、没有 cgo，于是 CGO_ENABLED=0 与
//     windows/amd64、windows/arm64、linux 三档交叉编译一条都不丢；
//   - 它做了我们没做的一条：explorer 重启（wmTaskbarCreated）之后重新登记图标。
//     旧实现缺这一条的现场是「任务栏进程重启一次，图标就地消失」——服务还在跑，
//     用户手里那个唯一的常驻把手没了，而他什么也看不见。
//
// 留下来的这些函数与托盘无关，服务的是另外三件事：控制台那张黑窗归谁、
// 把已有窗口带回前台（面板与第二个实例的唤醒）、剪贴板（菜单里「点击复制」那行）。
// 把它们一起留着是因为它们本来就是同一个包里的桌面接线，而不是因为它们连着托盘。

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procShowWindow               = user32.NewProc("ShowWindow")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procAllowSetForegroundWindow = user32.NewProc("AllowSetForegroundWindow")
	procGetWindowThreadProcID    = user32.NewProc("GetWindowThreadProcessId")
	procEnumWindows              = user32.NewProc("EnumWindows")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procIsIconic                 = user32.NewProc("IsIconic")
	procOpenClipboard            = user32.NewProc("OpenClipboard")
	procEmptyClipboard           = user32.NewProc("EmptyClipboard")
	procSetClipboardData         = user32.NewProc("SetClipboardData")
	procCloseClipboard           = user32.NewProc("CloseClipboard")

	procGetConsoleWindow = kernel32.NewProc("GetConsoleWindow")
	// GetConsoleProcessList 交出挂在这个控制台上的进程 PID 名单 —— 「那张黑窗是不是我们自己的」
	// 只有这一句答得了，而它答错的代价是把开发者的终端藏掉。
	procGetConsolePIDList = kernel32.NewProc("GetConsoleProcessList")
	procGlobalAlloc       = kernel32.NewProc("GlobalAlloc")
	procMoveMemory        = kernel32.NewProc("RtlMoveMemory")
	procGlobalLock        = kernel32.NewProc("GlobalLock")
	procGlobalFree        = kernel32.NewProc("GlobalFree")
)

// ───────────────────────── Win32 常量 ─────────────────────────

const (
	swHide    int32 = 0
	swRestore int32 = 9

	cfUnicodeText uint32 = 13
	gmemMoveable  uint32 = 0x0002
)

// ───────────────────────── 调用helper ─────────────────────────

func showWindow(h windows.Handle, cmd int32) bool {
	r1, _, _ := procShowWindow.Call(uintptr(h), uintptr(cmd))
	return r1 != 0
}

func setForegroundWindow(h windows.Handle) bool {
	r1, _, _ := procSetForegroundWindow.Call(uintptr(h))
	return r1 != 0
}

func getWindowThreadProcessID(h windows.Handle) (uint32, uint32) {
	var pid uint32
	r1, _, _ := procGetWindowThreadProcID.Call(uintptr(h), uintptr(unsafe.Pointer(&pid)))
	return uint32(r1), pid
}

func getConsoleWindow() windows.Handle {
	r1, _, _ := procGetConsoleWindow.Call()
	return windows.Handle(r1)
}

// consoleProcessIDs 交出挂在前台控制台上的进程 PID。回假 = 一次都没读到。
//
// 不能用「先传 (nil, 0) 探长度、再传数组」那条惯例：这个 API 对空数组直接失败并返回 0，
// 于是判据永远读到「一个人也没有」，把「这是用户的终端」精确地读成「这是我们的黑窗」。
// 所以一次给足一个固定缓冲（一个控制台挂几十个子进程的系统不在本产品的交付面上），
// 且读回 0 个时按**失败**算 —— 失败时不藏。
func consoleProcessIDs() ([]uint32, bool) {
	const room = 64
	var buf [room]uint32
	r, _, _ := procGetConsolePIDList.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(room))
	n := int(r)
	if n <= 0 {
		return nil, false
	}
	if n > room {
		n = room
	}
	return append([]uint32(nil), buf[:n]...), true
}

// ───────────────────────── 前台窗口 / 剪贴板 / 枚举 ─────────────────────────

// enumWindows 同步枚举顶层窗口；cb 返回 false 提前结束。
//
// 回调闭包必须在调用期间一直可达：NewCallback 造的函数指针一旦被 GC，
// 系统线程跳进去就是随机地址 —— 这类崩溃的现场和「托盘偶发死掉」长得一模一样。
func enumWindows(cb func(hwnd windows.Handle) bool) {
	fn := windows.NewCallback(func(hwnd, _ uintptr) uintptr {
		if !cb(windows.Handle(hwnd)) {
			return 0 // FALSE = 停止枚举
		}
		return 1
	})
	procEnumWindows.Call(fn, 0)
	runtime.KeepAlive(fn)
}

func isWindowVisible(h windows.Handle) bool {
	r1, _, _ := procIsWindowVisible.Call(uintptr(h))
	return r1 != 0
}

func isIconic(h windows.Handle) bool {
	r1, _, _ := procIsIconic.Call(uintptr(h))
	return r1 != 0
}

func openClipboard(h windows.Handle) bool {
	r1, _, _ := procOpenClipboard.Call(uintptr(h))
	return r1 != 0
}

func emptyClipboard() bool {
	r1, _, _ := procEmptyClipboard.Call()
	return r1 != 0
}

func closeClipboard() { procCloseClipboard.Call() }

func globalAlloc(flags, bytes uintptr) windows.Handle {
	r1, _, _ := procGlobalAlloc.Call(flags, bytes)
	return windows.Handle(r1)
}

// globalLock 交回**uintptr**而不是 unsafe.Pointer：这块内存是 GlobalAlloc 的，
// 不属于 Go 堆（GC 从不移动它），而我们唯一对它做的事是再拿它当 RtlMoveMemory 的
// 目标地址 —— 全程不造出 Go 指针，也就不需要说服 vet 的 unsafeptr 检查。
func globalLock(h windows.Handle) uintptr {
	r1, _, _ := procGlobalLock.Call(uintptr(h))
	return r1
}

func moveMemory(dst, src uintptr, bytes uintptr) {
	procMoveMemory.Call(dst, src, bytes)
}

func globalFree(h windows.Handle) { procGlobalFree.Call(uintptr(h)) }

func setClipboardData(format uint32, mem windows.Handle) windows.Handle {
	r1, _, _ := procSetClipboardData.Call(uintptr(format), uintptr(mem))
	return windows.Handle(r1)
}
