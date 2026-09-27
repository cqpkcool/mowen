//go:build windows

package tray

import (
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 这些数字不是「编译器说了算」的记录，而是 Win32 头文件在 x64 上的布局。
// 结构体是按 cbSize 交给 shell 的：字段顺序或宽度错一点，Shell_NotifyIcon 要么返回 FALSE
// （图标根本不出现），要么返回 TRUE 但把隔壁内存当提示文字读 —— 两种都没有栈可查。
// 所以这里逐字段钉偏移，改结构必先撞这一格。
//
// 参考值同时对照过模块缓存里 github.com/lxn/win 的 NOTIFYICONDATAW / WNDCLASSEXW 定义。

func TestNotifyIconDataLayout(t *testing.T) {
	var n notifyIconData
	for _, c := range []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"CbSize", unsafe.Offsetof(n.CbSize), 0},
		{"HWnd", unsafe.Offsetof(n.HWnd), 8},
		{"UID", unsafe.Offsetof(n.UID), 16},
		{"UFlags", unsafe.Offsetof(n.UFlags), 20},
		{"UCallbackMessage", unsafe.Offsetof(n.UCallbackMessage), 24},
		{"HIcon", unsafe.Offsetof(n.HIcon), 32},
		{"SzTip", unsafe.Offsetof(n.SzTip), 40},
		{"DwState", unsafe.Offsetof(n.DwState), 296},
		{"DwStateMask", unsafe.Offsetof(n.DwStateMask), 300},
		{"SzInfo", unsafe.Offsetof(n.SzInfo), 304},
		{"UVersion", unsafe.Offsetof(n.UVersion), 816},
		{"SzInfoTitle", unsafe.Offsetof(n.SzInfoTitle), 820},
		{"DwInfoFlags", unsafe.Offsetof(n.DwInfoFlags), 948},
		{"GuidItem", unsafe.Offsetof(n.GuidItem), 952},
		{"HBalloonIcon", unsafe.Offsetof(n.HBalloonIcon), 968},
	} {
		if c.got != c.want {
			t.Errorf("NOTIFYICONDATAW.%s 偏移 = %d，头文件是 %d", c.name, c.got, c.want)
		}
	}
	// shell 按 cbSize 决定它读多少：这个数错了，轻则忽略新字段，重则整次调用失败。
	if got := unsafe.Sizeof(n); got != 976 {
		t.Errorf("sizeof(NOTIFYICONDATAW) = %d，x64 头文件是 976", got)
	}
	// 三个字符串数组的容量直接决定能写多长的提示：宽度一变，上面一串偏移连锁漂移。
	if unsafe.Sizeof(n.SzTip) != 256 || unsafe.Sizeof(n.SzInfo) != 512 || unsafe.Sizeof(n.SzInfoTitle) != 128 {
		t.Error("szTip/szInfo/szInfoTitle 的字节容量与头文件不符")
	}
}

func TestOtherWin32Layouts(t *testing.T) {
	var wcx wndClassEx
	if unsafe.Sizeof(wcx) != 80 {
		t.Errorf("sizeof(WNDCLASSEXW) = %d，x64 是 80", unsafe.Sizeof(wcx))
	}
	for _, c := range []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"LpfnWndProc", unsafe.Offsetof(wcx.LpfnWndProc), 8},
		{"HInstance", unsafe.Offsetof(wcx.HInstance), 24},
		{"LpszClassName", unsafe.Offsetof(wcx.LpszClassName), 64},
		{"HIconSm", unsafe.Offsetof(wcx.HIconSm), 72},
	} {
		if c.got != c.want {
			t.Errorf("WNDCLASSEXW.%s 偏移 = %d，应为 %d", c.name, c.got, c.want)
		}
	}

	var m msg
	if unsafe.Sizeof(m) != 48 {
		t.Errorf("sizeof(MSG) = %d，x64 是 48", unsafe.Sizeof(m))
	}
	if unsafe.Offsetof(m.WParam) != 16 || unsafe.Offsetof(m.Pt) != 36 {
		t.Errorf("MSG 的 WParam/Pt 偏移漂移：%d / %d（应为 16 / 36）",
			unsafe.Offsetof(m.WParam), unsafe.Offsetof(m.Pt))
	}

	var ii iconInfo
	if unsafe.Sizeof(ii) != 32 || unsafe.Offsetof(ii.HbmColor) != 16 || unsafe.Offsetof(ii.HbmMask) != 24 {
		t.Errorf("sizeof(ICONINFO) = %d（应为 32），位图句柄偏移 %d/%d（应为 16/24）",
			unsafe.Sizeof(ii), unsafe.Offsetof(ii.HbmColor), unsafe.Offsetof(ii.HbmMask))
	}

	// BITMAPINFOHEADER 必须是 40 字节：CreateDIBSection 拿 biSize 判版本，
	// 不是 40 直接返回 NULL，结果是「图标位置一片空白」。
	if unsafe.Sizeof(bitmapInfoHeader{}) != 40 {
		t.Errorf("sizeof(BITMAPINFOHEADER) = %d，应为 40", unsafe.Sizeof(bitmapInfoHeader{}))
	}
	if unsafe.Sizeof(bitmapInfo{}) != 44 {
		t.Error("bitmapInfo 只该比头部多一个调色板槽位")
	}
}

// TestCallErrTreatsZeroErrnoAsSuccess 钉住那条「每台机器都会踩」的判断：
// LazyProc.Call 成功时返回的 error 是**非 nil 的 syscall.Errno(0)**。
// 写成 `if err != nil { return err }` 的代码在开发机上一律失败，且失败原因写着「成功」。
func TestCallErrTreatsZeroErrnoAsSuccess(t *testing.T) {
	if err := callErr(windows.Errno(0)); err != nil {
		t.Fatalf("Errno(0) 是成功，callErr 却判成失败: %v", err)
	}
	err := callErr(windows.Errno(5)) // ERROR_ACCESS_DENIED
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "denied") {
		t.Fatalf("非零 Errno 要原样带出系统的话，得到 %v", err)
	}
	if callErr(nil) != nil {
		t.Error("nil 当然还是 nil")
	}
}

// TestCopyUTF16TruncatesWithoutOverflowing 钉住写进定长数组的那一手。
// 越过边界不是报错，是写进隔壁字段 —— 表现成「图标提示变成一串乱码」。
func TestCopyUTF16TruncatesWithoutOverflowing(t *testing.T) {
	buf := make([]uint16, 8)
	copyUTF16(buf, "mowen-local-host-that-is-quite-long")
	if buf[len(buf)-1] != 0 {
		t.Fatal("截断后必须以 NUL 结尾：shell 会一路读到隔壁字段")
	}
	if got := utf16Len(buf); got != 7 {
		t.Errorf("8 格缓冲该收下 7 个单元 + 结尾 NUL，实际 %d", got)
	}
	copyUTF16(buf, "短")
	if utf16Len(buf) != 1 {
		t.Errorf("放得下时不该多写：长度 %d", utf16Len(buf))
	}
	// 中文目录名 / 长路径安装：整条提示很容易越过 128 单元的上限。
	copyUTF16(buf, "开机自启已指向与当前配置不一致的旧地址")
	if utf16Len(buf) != 7 || buf[7] != 0 {
		t.Errorf("非 ASCII 同样要截住，实际长度 %d", utf16Len(buf))
	}
}

// gotCallback 证明 NewCallback 装上去的 wndProc 真的被调到了，而不是只有 DefWindowProc 在兜底。
var gotCallback atomic.Bool

// TestMessageWindowLifecycle 真机走一遍消息窗口：注册类 → 建窗 → 投递 → 取回 → 销毁。
//
// 刻意不碰 Shell_NotifyIcon、也不画图标：那需要交互会话，而这条路径（NewCallback 的
// wndProc、类名字符串、createWindowEx 的参数顺序）错一位的表现恰恰是「托盘根本不出现」，
// 只有在这里才拦得住。
func TestMessageWindowLifecycle(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	const className = "MowenTrayTestWindow"
	wcx := wndClassEx{
		CbSize:        uint32(unsafe.Sizeof(wndClassEx{})),
		LpfnWndProc:   windows.NewCallback(testWndProc),
		HInstance:     getModuleHandle(),
		HCursor:       loadCursor(idcArrow),
		LpszClassName: utf16Ptr(className),
	}
	// 与生产同一口径：1410（类名已注册）不算失败。同一进程里第二次跑到这里
	// （-count=5 就会）复用同一个类才是对的，当致命错误反而会把托盘挂不上去。
	if _, err := registerClassEx(&wcx); err != nil && err != errnoClassReused {
		t.Fatalf("注册窗口类失败: %v", err)
	}

	hwnd, err := createWindowEx(0, utf16Ptr(className), utf16Ptr("Mowen 托盘测试窗口"), 0,
		0, 0, 0, 0, 0, wcx.HInstance)
	if err != nil {
		t.Fatalf("建隐藏消息窗口失败: %v", err)
	}
	if !isWindow(hwnd) {
		t.Fatal("createWindowEx 返回的句柄不是窗口")
	}
	// 托盘的消息窗口一旦可见，桌面上就凭空多出一个空白矩形。
	if isWindowVisible(hwnd) {
		t.Error("消息窗口不该可见")
	}

	gotCallback.Store(false)
	if !postMessage(hwnd, wmUser+1, 0, 0) {
		t.Fatal("PostMessage 失败：消息窗口收不到东西，托盘回调也一定收不到")
	}
	// 循环取到那条为止：线程队列里本来就会有别的消息（会话切换、shell 通知…），
	// 断言「第一条就是我刚投的」在这种机器上会假红。
	// 能停下来的依据是 wndProc 里那个标记，而不是消息序号 —— 这才是在验的东西。
	var m msg
	for i := 0; i < 256 && !gotCallback.Load(); i++ {
		if !getMessage(&m) {
			t.Fatal("GetMessage 说该退循环 —— 刚投进去的那条消息没拿到")
		}
		translateMessage(&m)
		dispatchMessage(&m)
	}
	if !gotCallback.Load() {
		t.Fatal("DispatchMessage 之后 wndProc 没被调到：NewCallback 那条接线是断的，托盘点了不会有反应")
	}

	if !destroyWindow(hwnd) {
		t.Fatal("DestroyWindow 失败")
	}
	if isWindow(hwnd) {
		t.Error("销毁后 IsWindow 仍为真")
	}
}

func testWndProc(h windows.Handle, message uint32, wp, lp uintptr) uintptr {
	if message == wmUser+1 {
		gotCallback.Store(true)
		return 0
	}
	return defWindowProc(h, message, wp, lp)
}

func utf16Slice(u []uint16) []uint16 {
	for i, r := range u {
		if r == 0 {
			return u[:i]
		}
	}
	return u
}

func utf16Len(u []uint16) int { return len(utf16Slice(u)) }
