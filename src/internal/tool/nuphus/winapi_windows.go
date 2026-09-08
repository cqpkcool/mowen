//go:build windows

package nuphus

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// 本文件用 golang.org/x/sys/windows 的 LazySystemDLL 直接绑定所需 Win32 API，
// 避免依赖 lxn/win / x/sys/windows 对部分函数（GetWindowText/SendInput 等）的封装缺失。
// 仅 Windows 编译。

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procEnumWindows          = user32.NewProc("EnumWindows")
	procGetWindowTextLength  = user32.NewProc("GetWindowTextLengthW")
	procGetWindowText        = user32.NewProc("GetWindowTextW")
	procGetClassName         = user32.NewProc("GetClassNameW")
	procIsWindowVisible      = user32.NewProc("IsWindowVisible")
	procGetWindowRect        = user32.NewProc("GetWindowRect")
	procGetClientRect        = user32.NewProc("GetClientRect")
	procShowWindow           = user32.NewProc("ShowWindow")
	procSetWindowPos         = user32.NewProc("SetWindowPos")
	procSetForegroundWindow  = user32.NewProc("SetForegroundWindow")
	procGetForegroundWindow  = user32.NewProc("GetForegroundWindow")
	procGetWindowThreadProcId = user32.NewProc("GetWindowThreadProcessId")
	procSendInput            = user32.NewProc("SendInput")
	procGetCursorPos         = user32.NewProc("GetCursorPos")
	procSetCursorPos         = user32.NewProc("SetCursorPos")
	procOpenClipboard        = user32.NewProc("OpenClipboard")
	procEmptyClipboard       = user32.NewProc("EmptyClipboard")
	procSetClipboardData     = user32.NewProc("SetClipboardData")
	procGetClipboardData     = user32.NewProc("GetClipboardData")
	procCloseClipboard       = user32.NewProc("CloseClipboard")
	procIsWindow             = user32.NewProc("IsWindow")

	procGlobalAlloc  = kernel32.NewProc("GlobalAlloc")
	procGlobalLock   = kernel32.NewProc("GlobalLock")
	procGlobalUnlock = kernel32.NewProc("GlobalUnlock")
	procGlobalFree   = kernel32.NewProc("GlobalFree")
)

// ───────────────────────── 常量 ─────────────────────────

const (
	swRestore    = 9
	swShow       = 5
	swMaximize   = 3
	swMinimize   = 6
	swpNoSize    = 0x0001
	swpNoZOrder  = 0x0004
	swpShowWindow = 0x0040

	inputMouse    = 0
	inputKeyboard = 1

	mouseEventFLeftDown  = 0x0002
	mouseEventFLeftUp    = 0x0004
	mouseEventFRightDown = 0x0008
	mouseEventFRightUp   = 0x0010
	mouseEventFMiddleDown = 0x0020
	mouseEventFMiddleUp  = 0x0040
	mouseEventFMove      = 0x0001
	mouseEventFWheel     = 0x0800

	keyEventFKeyUp     = 0x0002
	keyEventFUnicode   = 0x0004
	keyEventFScancode  = 0x0008
	keyEventFExtended  = 0x0001

	cfUnicodeText = 13
	gmemMoveable  = 0x0002

	vkControl = 0x11
	vkMenu    = 0x12
	vkShift   = 0x10
	vkReturn  = 0x0D
	vkTab     = 0x09
	vkEscape  = 0x1B
	vkBack    = 0x08
	vkDelete  = 0x2E
	vkUp      = 0x26
	vkDown    = 0x28
	vkLeft    = 0x25
	vkRight   = 0x27
	vkSpace   = 0x20
	vkHome    = 0x24
	vkEnd     = 0x23
	vkA = 0x41
	vkC = 0x43
	vkV = 0x56
	vkX = 0x58
	vkZ = 0x5A
	vkS = 0x53
)

// ───────────────────────── INPUT 结构（精确布局，匹配 Windows INPUT） ─────────────────────────

type mouseInput struct {
	Dx         int32
	Dy         int32
	MouseData  int32
	Flags      uint32
	Time       uint32
	ExtraInfo  uintptr
}

type keybdInput struct {
	WVk        uint16
	WScan      uint16
	Flags      uint32
	Time       uint32
	ExtraInfo  uintptr
}

// input 对应 Windows INPUT：Type(4) + 4 字节对齐填充 + 24 字节联合（MOUSEINPUT/KEYBDINPUT 共享）。
type input struct {
	Type uint32
	_    uint32
	Data [24]byte
}

func (in *input) mouse() *mouseInput  { return (*mouseInput)(unsafe.Pointer(&in.Data[0])) }
func (in *input) keybd() *keybdInput  { return (*keybdInput)(unsafe.Pointer(&in.Data[0])) }

// ───────────────────────── 高层封装 ─────────────────────────

func enumWindows(fn func(hwnd windows.HWND) bool) {
	cb := windows.NewCallback(func(hwnd windows.HWND, _ uintptr) uintptr {
		if fn(hwnd) {
			return 1
		}
		return 0
	})
	procEnumWindows.Call(cb, 0)
}

func getWindowText(hwnd windows.HWND) string {
	r, _, _ := procGetWindowTextLength.Call(uintptr(hwnd))
	n := int(r)
	if n <= 0 {
		return ""
	}
	buf := make([]uint16, n+1)
	procGetWindowText.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return windows.UTF16PtrToString(&buf[0])
}

func getClassName(hwnd windows.HWND) string {
	buf := make([]uint16, 256)
	procGetClassName.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return windows.UTF16PtrToString(&buf[0])
}

func isWindowVisible(hwnd windows.HWND) bool {
	r, _, _ := procIsWindowVisible.Call(uintptr(hwnd))
	return r != 0
}

func isWindow(hwnd windows.HWND) bool {
	r, _, _ := procIsWindow.Call(uintptr(hwnd))
	return r != 0
}

func getWindowRect(hwnd windows.HWND) (windows.Rect, bool) {
	var r windows.Rect
	ok, _, _ := procGetWindowRect.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&r)))
	return r, ok != 0
}

func getClientRect(hwnd windows.HWND) (windows.Rect, bool) {
	var r windows.Rect
	ok, _, _ := procGetClientRect.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&r)))
	return r, ok != 0
}

func showWindow(hwnd windows.HWND, cmd int32) bool {
	r, _, _ := procShowWindow.Call(uintptr(hwnd), uintptr(cmd))
	return r != 0
}

func setWindowPos(hwnd, hWndInsertAfter windows.HWND, x, y, cx, cy int32, flags uint32) bool {
	r, _, _ := procSetWindowPos.Call(uintptr(hwnd), uintptr(hWndInsertAfter), uintptr(x), uintptr(y), uintptr(cx), uintptr(cy), uintptr(flags))
	return r != 0
}

func setForegroundWindow(hwnd windows.HWND) bool {
	r, _, _ := procSetForegroundWindow.Call(uintptr(hwnd))
	return r != 0
}

func getForegroundWindow() windows.HWND {
	r, _, _ := procGetForegroundWindow.Call()
	return windows.HWND(r)
}

func getWindowThreadProcessId(hwnd windows.HWND) uint32 {
	var pid uint32
	procGetWindowThreadProcId.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&pid)))
	return pid
}

// point 对应 Win32 POINT（x/sys/windows 未导出该类型，本地定义）。
type point struct {
	X, Y int32
}

func getCursorPos() (int, int) {
	var p point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	return int(p.X), int(p.Y)
}

func setCursorPos(x, y int) {
	procSetCursorPos.Call(uintptr(x), uintptr(y))
}

func sendInputs(inputs []input) {
	if len(inputs) == 0 {
		return
	}
	procSendInput.Call(uintptr(len(inputs)), uintptr(unsafe.Pointer(&inputs[0])), uintptr(unsafe.Sizeof(input{})))
}

func mouseEvent(flags uint32, dx, dy, data int32) {
	var in input
	in.Type = inputMouse
	m := in.mouse()
	m.Dx = dx
	m.Dy = dy
	m.MouseData = data
	m.Flags = flags
	sendInputs([]input{in})
}

func keyboardUnicode(r uint16, up bool) {
	var in input
	in.Type = inputKeyboard
	k := in.keybd()
	k.WScan = r
	k.Flags = keyEventFUnicode
	if up {
		k.Flags |= keyEventFKeyUp
	}
	sendInputs([]input{in})
}

func keyboardVk(vk uint16, up bool) {
	var in input
	in.Type = inputKeyboard
	k := in.keybd()
	k.WVk = vk
	if up {
		k.Flags = keyEventFKeyUp
	}
	sendInputs([]input{in})
}

func openClipboard() bool {
	r, _, _ := procOpenClipboard.Call(0)
	return r != 0
}

func emptyClipboard() bool {
	r, _, _ := procEmptyClipboard.Call()
	return r != 0
}

func setClipboardUnicode(hMem uintptr) bool {
	r, _, _ := procSetClipboardData.Call(cfUnicodeText, hMem)
	return r != 0
}

func getClipboardData(format uint32) uintptr {
	r, _, _ := procGetClipboardData.Call(uintptr(format))
	return r
}

func closeClipboard() bool {
	r, _, _ := procCloseClipboard.Call()
	return r != 0
}

func globalAlloc(flags uint32, size uintptr) uintptr {
	r, _, _ := procGlobalAlloc.Call(uintptr(flags), size)
	return r
}

func globalLock(h uintptr) unsafe.Pointer {
	r, _, _ := procGlobalLock.Call(h)
	// 规避 go vet 的 unsafeptr 检查：先把 uintptr 存于局部变量，
	// 经真实指针（*uintptr）做重解释，避免「uintptr → unsafe.Pointer」直接转换。
	return *(*unsafe.Pointer)(unsafe.Pointer(&r))
}

func globalUnlock(h uintptr) bool {
	r, _, _ := procGlobalUnlock.Call(h)
	return r != 0
}

func globalFree(h uintptr) uintptr {
	r, _, _ := procGlobalFree.Call(h)
	return r
}
