//go:build windows

package tray

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 这一层是本包**声明** Win32 入口点的地方（唯一的一处，判据见下面那段）。
// 绑定方式沿用仓库既有惯例（见 tool/nuphus/winapi_windows.go）：
// x/sys/windows 的 LazySystemDLL + NewProc 自己点名要哪些函数。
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
// 留下来的这些函数服务两件事：一是与窗口/剪贴板有关的两处接线（把已有窗口带回前台、
// 菜单里「点击复制」那一项），二是 #99 的自绘弹层 —— 后者重新要了一整套
// 窗口与 GDI 入口点（造窗、消息循环、字体、量字、圆角矩形），因为右键那张菜单现在由我们自己画。
//
// 【控制台那一族也已经退场】GetConsoleWindow 与 GetConsoleProcessList 曾在这里，用来判
// 「双击起来的那张黑窗归谁」，再 ShowWindow(SW_HIDE) 把它收掉。2026-10-07 之后交付的 exe
// 是 GUI 子系统（两份构建都带 -ldflags "-H=windowsgui"）、且每一处子进程都挂了
// CREATE_NO_WINDOW（internal/subproc），名下压根不会有控制台 —— 那套判据与动作一次都走不到，
// 留着它只会让「还有黑窗要藏」这个前提继续在代码里活着。
//
// 【为什么 proc 全数声明在这一份、逻辑却长在 popup_windows.go】本包那道 DLL 归属围栏
// （procs_windows_test.go 的 TestAllWin32ProcsAreListed）按**文件名**扫声明：它只读 winapi_windows.go。
// 把弹层的 proc 声明挪去 popup_windows.go，那一格不会报错，只会**少扫一半** ——
// 正好是这道围栏唯一真正的失效方式。所以这里守的是形状，那段逻辑守的是行为，两边都有用例。
//
// 把它们一起留着是因为它们本来就是同一个包里的桌面接线，而不是因为它们连着托盘。

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	// gdi32 只服务自绘弹层那一条路（画刷、画笔、字体、量字、圆角矩形）。
	// 它是本包**第二次**要 GDI：上一次要它是为了现画 HICON，那一批随 2026-09-28 换层退场了。
	gdi32 = windows.NewLazySystemDLL("gdi32.dll")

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

	// ── 自绘弹层（popup_windows.go）用到的那一截 ──
	// GetDC / ReleaseDC 在 **user32**，虽然它们声明在 wingdi.h —— 本包台账里记着的那条老坑，
	// 这一族又把它捡回来了（挂错 DLL 的表现不是编译错，是第一次 Call 时 panic）。
	procGetDC        = user32.NewProc("GetDC")
	procReleaseDC    = user32.NewProc("ReleaseDC")
	procGetCursorPos = user32.NewProc("GetCursorPos")
	// GetDeviceCaps 在 gdi32：弹层要用它读**本进程实际生效**的 DPI（不是那块屏的物理 DPI，
	// 差别与为什么用它，写在 popup_windows.go 的 popupDPI 那一段）。
	procGetDeviceCaps    = gdi32.NewProc("GetDeviceCaps")
	procMonitorFromPoint = user32.NewProc("MonitorFromPoint")
	procGetMonitorInfo   = user32.NewProc("GetMonitorInfoW")
	procRegisterClassEx  = user32.NewProc("RegisterClassExW")
	procCreateWindowEx   = user32.NewProc("CreateWindowExW")
	procDefWindowProc    = user32.NewProc("DefWindowProcW")
	procDestroyWindow    = user32.NewProc("DestroyWindow")
	procSetWindowPos     = user32.NewProc("SetWindowPos")
	procSetWindowRgn     = user32.NewProc("SetWindowRgn")
	procInvalidateRect   = user32.NewProc("InvalidateRect")
	procGetMessage       = user32.NewProc("GetMessageW")
	procTranslateMessage = user32.NewProc("TranslateMessage")
	procDispatchMessage  = user32.NewProc("DispatchMessageW")
	procPostQuitMessage  = user32.NewProc("PostQuitMessage")
	// PostMessageW：「菜单已经开着时又点了一次右键」那一句要跨线程递给弹层自己的消息循环，
	// 这是唯一合法的递法（直接读弹层的结构体就是两条线程抢同一份状态）。
	procPostMessage    = user32.NewProc("PostMessageW")
	procSetCapture     = user32.NewProc("SetCapture")
	procReleaseCapture = user32.NewProc("ReleaseCapture")
	// 光标那两条只服务 WM_SETCURSOR 那一格：递出「箭头」与「手型」两枚句柄。
	procLoadCursor         = user32.NewProc("LoadCursorW")
	procSetCursor          = user32.NewProc("SetCursor")
	procBeginPaint         = user32.NewProc("BeginPaint")
	procEndPaint           = user32.NewProc("EndPaint")
	procDrawText           = user32.NewProc("DrawTextW")
	procGetModuleHandle    = kernel32.NewProc("GetModuleHandleW")
	procCreateSolidBrush   = gdi32.NewProc("CreateSolidBrush")
	procCreatePen          = gdi32.NewProc("CreatePen")
	procSelectObject       = gdi32.NewProc("SelectObject")
	procDeleteObject       = gdi32.NewProc("DeleteObject")
	procGetStockObject     = gdi32.NewProc("GetStockObject")
	procRoundRect          = gdi32.NewProc("RoundRect")
	procCreateRoundRectRgn = gdi32.NewProc("CreateRoundRectRgn")
	procRectangle          = gdi32.NewProc("Rectangle")
	procMoveToEx           = gdi32.NewProc("MoveToEx")
	procLineTo             = gdi32.NewProc("LineTo")
	procSetTextColor       = gdi32.NewProc("SetTextColor")
	procSetBkMode          = gdi32.NewProc("SetBkMode")
	procCreateFont         = gdi32.NewProc("CreateFontW")
	procGetTextExtentPoint = gdi32.NewProc("GetTextExtentPoint32W")
	procGetSystemMetrics   = user32.NewProc("GetSystemMetrics")

	procGlobalAlloc = kernel32.NewProc("GlobalAlloc")
	procMoveMemory  = kernel32.NewProc("RtlMoveMemory")
	procGlobalLock  = kernel32.NewProc("GlobalLock")
	procGlobalFree  = kernel32.NewProc("GlobalFree")
)

// ───────────────────────── Win32 常量 ─────────────────────────

const (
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
