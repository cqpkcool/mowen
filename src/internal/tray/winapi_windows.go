//go:build windows

package tray

import (
	"errors"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 这一层是本包唯一直接碰 Win32 的地方。绑定方式沿用仓库既有惯例
// （见 tool/nuphus/winapi_windows.go）：x/sys/windows 的 LazySystemDLL + NewProc 自己点名要哪些函数。
//
// 为什么不用现成的 systray 库、也不引 lxn/win：x/sys/windows **根本不导出** Shell_NotifyIcon 这一族，
// 现成库要么带 cgo（mac/linux 侧），要么把整个窗口体系拖进来。手写这一小截的代价，
// 换来的是 CGO_ENABLED=0 的三平台交叉编译不被打破 —— 那条不变量是桌面路线的地基。

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")

	procRegisterClassEx       = user32.NewProc("RegisterClassExW")
	procCreateWindowEx        = user32.NewProc("CreateWindowExW")
	procDefWindowProc         = user32.NewProc("DefWindowProcW")
	procGetMessage            = user32.NewProc("GetMessageW")
	procTranslateMessage      = user32.NewProc("TranslateMessage")
	procDispatchMessage       = user32.NewProc("DispatchMessageW")
	procPostQuitMessage       = user32.NewProc("PostQuitMessage")
	procPostMessage           = user32.NewProc("PostMessageW")
	procDestroyWindow         = user32.NewProc("DestroyWindow")
	procIsWindow              = user32.NewProc("IsWindow")
	procRegisterWindowMessage = user32.NewProc("RegisterWindowMessageW")
	procGetDoubleClickTime    = user32.NewProc("GetDoubleClickTime")
	procSetTimer              = user32.NewProc("SetTimer")
	procKillTimer             = user32.NewProc("KillTimer")
	procCreatePopupMenu       = user32.NewProc("CreatePopupMenu")
	procAppendMenu            = user32.NewProc("AppendMenuW")
	procTrackPopupMenu        = user32.NewProc("TrackPopupMenu")
	procDestroyMenu           = user32.NewProc("DestroyMenu")
	procGetCursorPos          = user32.NewProc("GetCursorPos")
	procSetForegroundWindow   = user32.NewProc("SetForegroundWindow")
	procShowWindow            = user32.NewProc("ShowWindow")
	procGetSystemMetrics      = user32.NewProc("GetSystemMetrics")
	procLoadCursor            = user32.NewProc("LoadCursorW")
	procDestroyIcon           = user32.NewProc("DestroyIcon")
	procGetWindowThreadProcID = user32.NewProc("GetWindowThreadProcessId")
	procEnumWindows           = user32.NewProc("EnumWindows")
	procIsWindowVisible       = user32.NewProc("IsWindowVisible")
	procIsIconic              = user32.NewProc("IsIconic")
	procOpenClipboard         = user32.NewProc("OpenClipboard")
	procEmptyClipboard        = user32.NewProc("EmptyClipboard")
	procSetClipboardData      = user32.NewProc("SetClipboardData")
	procCloseClipboard        = user32.NewProc("CloseClipboard")

	procGetModuleHandle  = kernel32.NewProc("GetModuleHandleW")
	procGetConsoleWindow = kernel32.NewProc("GetConsoleWindow")
	// GetConsoleProcessList 交出挂在这个控制台上的进程 PID 名单 —— 「那张黑窗是不是我们自己的」
	// 只有这一句答得了，而它答错的代价是把开发者的终端藏掉。
	procGetConsolePIDList = kernel32.NewProc("GetConsoleProcessList")
	procGlobalAlloc      = kernel32.NewProc("GlobalAlloc")
	procMoveMemory       = kernel32.NewProc("RtlMoveMemory")
	procGlobalLock       = kernel32.NewProc("GlobalLock")
	procGlobalFree       = kernel32.NewProc("GlobalFree")

	procCreateDIBSection = gdi32.NewProc("CreateDIBSection")
	procCreateBitmap     = gdi32.NewProc("CreateBitmap")
	procDeleteObject     = gdi32.NewProc("DeleteObject")

	// GetDC / ReleaseDC 在 USER32 而不是 GDI32（函数声明在 wingdi.h，导入库却是 user32）。
	// 挂错 DLL 的代价不在编译期、也不在启动期，而在**第一次 Call**：LazyProc 找不到入口点
	// 直接 panic —— 也就是托盘画图标的那一刻把整个服务带下去。
	procGetDC     = user32.NewProc("GetDC")
	procReleaseDC = user32.NewProc("ReleaseDC")

	// CreateIconIndirect 在 USER32 而不是 GDI32 —— 记错了就是「找不到入口点」，
	// 而 LazyProc 的第一次 Call 才炸，所以这一条写在声明处。
	procCreateIconIndirect = user32.NewProc("CreateIconIndirect")

	procShellNotifyIcon = shell32.NewProc("Shell_NotifyIconW")
)

// ───────────────────────── Win32 常量 ─────────────────────────

const (
	wmDestroy       uint32 = 0x0002
	wmClose         uint32 = 0x0010
	wmLButtonUp     uint32 = 0x0202
	wmLButtonDblClk uint32 = 0x0203
	wmRButtonUp     uint32 = 0x0205
	wmContextMenu   uint32 = 0x007B
	wmTimer         uint32 = 0x0113
	wmUser          uint32 = 0x0400

	nimAdd    uint32 = 0x00000000
	nimModify uint32 = 0x00000001
	nimDelete uint32 = 0x00000002

	nifMessage uint32 = 0x00000001
	nifIcon    uint32 = 0x00000002
	nifTip     uint32 = 0x00000004
	nifState   uint32 = 0x00000008
	nifInfo    uint32 = 0x00000010
	nisHidden  uint32 = 0x00000001

	mfString    uint32 = 0x00000000
	mfGrayed    uint32 = 0x00000001
	mfChecked   uint32 = 0x00000008
	mfSeparator uint32 = 0x00001000

	tpmRightButton uint32 = 0x00000002
	tpmBottomAlign uint32 = 0x00000008
	tpmReturnCmd   uint32 = 0x00000100

	swHide int32 = 0

	smCxSmIcon int32 = 49 // 小图标宽度（托盘用的就是这一档，随 DPI 变）

	biRGB        uint32  = 0
	dibRGBColors int32   = 0
	idcArrow     uintptr = 32512
)

// 托盘回调消息的默认落点。真机上用 RegisterWindowMessage 换一个全系统唯一的 id，
// 换失败（返回 0）才退到这里 —— 同一个进程里若已有别的窗口在 WM_USER+1 上有用途，
// 复用同一号会得到「菜单弹在半空、什么也没点」这类查不出来源的怪事。
const trayCallbackMessage uint32 = wmUser + 1

// ───────────────────────── Win32 结构 ─────────────────────────
//
// 字段顺序与宽度必须和 Windows 头文件**逐字节**一致：这些结构是按 cbSize 交给 shell 的，
// 错一个字段的结果不是编译失败，而是 Shell_NotifyIcon 返回 FALSE（图标压根不出现）、
// 或者更糟 —— 返回 TRUE 但提示文字读到隔壁内存。所以下面每一个结构都有
// layout_windows_test.go 里的偏移量断言钉着，改结构必然撞围栏。

type wndClassEx struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     windows.Handle
	HIcon         windows.Handle
	HCursor       windows.Handle
	HbrBackground windows.Handle
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       windows.Handle
}

type point struct {
	X int32
	Y int32
}

type msg struct {
	Hwnd    windows.Handle
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

type notifyIconData struct {
	CbSize           uint32
	HWnd             windows.Handle
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            windows.Handle
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         windows.GUID
	HBalloonIcon     windows.Handle
}

type iconInfo struct {
	FIcon    int32
	FMask    int32
	Cx       uint32
	Cy       uint32
	HbmColor windows.Handle
	HbmMask  windows.Handle
}

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

type bitmapInfo struct {
	Header bitmapInfoHeader
	Colors [1]uint32
}

// ───────────────────────── 调用helper ─────────────────────────

// registerClassEx 交出 GetLastError：注册失败最常见的原因是**同一个类名被注册了第二次**
// （1410），而那和「这台机器没有窗口站」在界面上长得一模一样 —— 只有错误码分得开。
func registerClassEx(wcx *wndClassEx) (uint16, error) {
	r1, _, e := procRegisterClassEx.Call(uintptr(unsafe.Pointer(wcx)))
	if r1 == 0 {
		return 0, callErr(e)
	}
	return uint16(r1), nil
}

func createWindowEx(exStyle uint32, class, title *uint16, style uint32, x, y, w, h int32, parent windows.Handle, inst windows.Handle) (windows.Handle, error) {
	r1, _, e := procCreateWindowEx.Call(uintptr(exStyle), uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)),
		uintptr(style), uintptr(x), uintptr(y), uintptr(w), uintptr(h), uintptr(parent), 0, uintptr(inst), 0)
	if r1 == 0 {
		return 0, callErr(e)
	}
	return windows.Handle(r1), nil
}

func defWindowProc(h windows.Handle, msgID uint32, wp, lp uintptr) uintptr {
	r1, _, _ := procDefWindowProc.Call(uintptr(h), uintptr(msgID), wp, lp)
	return r1
}

// getMessage 返回 false 表示循环该退了（WM_QUIT 或读取出错）。
func getMessage(m *msg) bool {
	r1, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(m)), 0, 0, 0)
	return int32(r1) != 0
}

func translateMessage(m *msg) bool {
	r1, _, _ := procTranslateMessage.Call(uintptr(unsafe.Pointer(m)))
	return r1 != 0
}

func dispatchMessage(m *msg) uintptr {
	r1, _, _ := procDispatchMessage.Call(uintptr(unsafe.Pointer(m)))
	return r1
}

func postQuitMessage(code int32) { procPostQuitMessage.Call(uintptr(code)) }

func postMessage(h windows.Handle, msgID uint32, wp, lp uintptr) bool {
	r1, _, _ := procPostMessage.Call(uintptr(h), uintptr(msgID), wp, lp)
	return r1 != 0
}

func isWindow(h windows.Handle) bool {
	r1, _, _ := procIsWindow.Call(uintptr(h))
	return r1 != 0
}

func destroyWindow(h windows.Handle) bool {
	r1, _, _ := procDestroyWindow.Call(uintptr(h))
	return r1 != 0
}

func registerWindowMessage(name string) uint32 {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0
	}
	r1, _, _ := procRegisterWindowMessage.Call(uintptr(unsafe.Pointer(p)))
	return uint32(r1)
}

func getDoubleClickTime() uint32 {
	r1, _, _ := procGetDoubleClickTime.Call()
	if r1 == 0 {
		return 500 // 拿不到就把「双击」窗口定在常见的 500ms
	}
	return uint32(r1)
}

func setTimer(h windows.Handle, id uintptr, elapsed uint32) uintptr {
	r1, _, _ := procSetTimer.Call(uintptr(h), id, uintptr(elapsed), 0)
	return r1
}

func killTimer(h windows.Handle, id uintptr) bool {
	r1, _, _ := procKillTimer.Call(uintptr(h), id)
	return r1 != 0
}

func createPopupMenu() (windows.Handle, bool) {
	r1, _, _ := procCreatePopupMenu.Call()
	return windows.Handle(r1), r1 != 0
}

// appendMenu 追加一项。text 为空且 flags 为分隔线时按 MF_SEPARATOR 走。
func appendMenu(m windows.Handle, flags uint32, id uintptr, text *uint16) bool {
	r1, _, _ := procAppendMenu.Call(uintptr(m), uintptr(flags), id, uintptr(unsafe.Pointer(text)))
	return r1 != 0
}

// callErr 把 LazyProc 带回的 last error 折成 Go error。
//
// 不能直接 `if e != nil`：x/sys 的 Call 在无错时也会给一个 **非 nil 的** syscall.Errno(0)
// （值等于 ERROR_SUCCESS），于是「成功」会被读成失败 —— 托盘就会在每台机器上都报
// 「Shell_NotifyIcon 被拒绝」。必须按**值**判零。
func callErr(e error) error {
	var en syscall.Errno
	if errors.As(e, &en) && en == 0 {
		return nil
	}
	return e
}

// errnoClassReused 是 ERROR_CLASS_ALREADY_EXISTS：类名已经注册过。
const errnoClassReused = windows.Errno(1410)

func trackPopupMenu(m windows.Handle, flags uint32, x, y int32, h windows.Handle) int32 {
	r1, _, _ := procTrackPopupMenu.Call(uintptr(m), uintptr(flags), uintptr(x), uintptr(y), 0, uintptr(h), 0)
	return int32(r1)
}

func destroyMenu(m windows.Handle) bool {
	r1, _, _ := procDestroyMenu.Call(uintptr(m))
	return r1 != 0
}

func getCursorPos() (point, bool) {
	var p point
	r1, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	return p, r1 != 0
}

func setForegroundWindow(h windows.Handle) bool {
	r1, _, _ := procSetForegroundWindow.Call(uintptr(h))
	return r1 != 0
}

func showWindow(h windows.Handle, cmd int32) bool {
	r1, _, _ := procShowWindow.Call(uintptr(h), uintptr(cmd))
	return r1 != 0
}

func getSystemMetrics(index int32) int32 {
	r1, _, _ := procGetSystemMetrics.Call(uintptr(index))
	return int32(r1)
}

func loadCursor(id uintptr) windows.Handle {
	r1, _, _ := procLoadCursor.Call(0, id)
	return windows.Handle(r1)
}

func destroyIcon(h windows.Handle) bool {
	r1, _, _ := procDestroyIcon.Call(uintptr(h))
	return r1 != 0
}

func getWindowThreadProcessID(h windows.Handle) (uint32, uint32) {
	var pid uint32
	r1, _, _ := procGetWindowThreadProcID.Call(uintptr(h), uintptr(unsafe.Pointer(&pid)))
	return uint32(r1), pid
}

func getModuleHandle() windows.Handle {
	r1, _, _ := procGetModuleHandle.Call(0)
	return windows.Handle(r1)
}

func getConsoleWindow() windows.Handle {
	r1, _, _ := procGetConsoleWindow.Call()
	return windows.Handle(r1)
}

// consoleProcessIDs 交出挂在当前控制台上的进程 PID。回假 = 一次都没读到。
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

// shellNotifyIcon 的三个消息里 NIM_ADD 是唯一可能失败的（结构尺寸不对、窗口句柄无效、
// 会话里没有通知区域）。失败必须带上错误码：不带的话它只是「图标没出现」。
func shellNotifyIcon(dword uint32, nid *notifyIconData) error {
	r1, _, e := procShellNotifyIcon.Call(uintptr(dword), uintptr(unsafe.Pointer(nid)))
	if r1 == 0 {
		return callErr(e)
	}
	return nil
}

func getDC(h windows.Handle) windows.Handle {
	r1, _, _ := procGetDC.Call(uintptr(h))
	return windows.Handle(r1)
}

func releaseDC(h, dc windows.Handle) int32 {
	r1, _, _ := procReleaseDC.Call(uintptr(h), uintptr(dc))
	return int32(r1)
}

func deleteObject(h windows.Handle) bool {
	r1, _, _ := procDeleteObject.Call(uintptr(h))
	return r1 != 0
}

// createDIBSection 交出像素缓冲的**指针**而不是 uintptr：让内核把地址直接写进一个
// unsafe.Pointer 变量里，就不存在 uintptr→Pointer 的转换，vet 的 unsafeptr 检查也不会有意见。
func createDIBSection(dc windows.Handle, bmi *bitmapInfo) (windows.Handle, unsafe.Pointer, bool) {
	var bits unsafe.Pointer
	r1, _, _ := procCreateDIBSection.Call(uintptr(dc), uintptr(unsafe.Pointer(bmi)), uintptr(dibRGBColors),
		uintptr(unsafe.Pointer(&bits)), 0, 0)
	return windows.Handle(r1), bits, r1 != 0 && bits != nil
}

func createBitmap(w, h int32, planes, bitCount uint16, bits []byte) (windows.Handle, bool) {
	r1, _, _ := procCreateBitmap.Call(uintptr(w), uintptr(h), uintptr(planes), uintptr(bitCount), uintptr(unsafe.Pointer(&bits[0])))
	return windows.Handle(r1), r1 != 0
}

func createIconIndirect(ii *iconInfo) (windows.Handle, bool) {
	r1, _, _ := procCreateIconIndirect.Call(uintptr(unsafe.Pointer(ii)))
	return windows.Handle(r1), r1 != 0
}

func utf16Ptr(s string) *uint16 {
	p, err := windows.UTF16PtrFromString(s)
	if err != nil {
		// 只有内嵌字符串会走到这里（类名、窗口标题、消息名），而它们都不含 NUL。
		return nil
	}
	return p
}

// copyUTF16 把 s 截断写入固定长度的 Win32 字符数组，并清掉剩下的尾巴。
//
// 截断是必须的，不是省事：SzTip/SzInfo 各有 128/256 个 UTF-16 单元的硬上限，
// 地址 + 数据根拼起来超过它的机器完全存在（长路径安装、中文目录名），
// 不截断就会越过数组边界写进隔壁字段 —— 那是「图标提示变成一串乱码」级别的错。
// 清尾巴同样是必须的：同一个 nid.SzTip 会被反复覆写（服务停了提示会变短），
// 只 copy 不清零的话，短句尾下还留着长句的残字，shell 读到 NUL 之前那段就是脏的。
func copyUTF16(dst []uint16, s string) {
	u, err := windows.UTF16FromString(s)
	if err != nil {
		u = nil
	}
	if len(u) > len(dst) {
		u = u[:len(dst)-1] // 留一格给结尾的 NUL
	}
	copy(dst, u)
	for i := len(u); i < len(dst); i++ {
		dst[i] = 0
	}
}

// ───────────────────────── 前台窗口 / 剪贴板 / 枚举 ─────────────────────────

const (
	swRestore     int32  = 9
	cfUnicodeText uint32 = 13
	gmemMoveable  uint32 = 0x0002
)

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
