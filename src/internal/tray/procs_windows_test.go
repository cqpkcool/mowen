//go:build windows

package tray

import (
	"slices"
	"testing"

	"golang.org/x/sys/windows"
)

// procsByDLL 是本包点名的每一个 Win32 入口点，按它**应当**所在的 DLL 分组。
//
// 这张表的用途只有一个：把「挂错 DLL」从一次运行时 panic 变成一次测试失败。
// LazyProc 是惰性的 —— NewProc 写错 DLL 时什么都不会发生，直到第一次 Call 才
// mustFind → panic。对本包而言那一刻通常是「用户刚点了菜单里的一行」，而宿主是个常驻服务，
// 于是表现成「服务起来几秒后自己没了」，日志里只有一行 panic。
//
// 表里现在只剩前台窗口、剪贴板、窗口枚举与自绘弹层这几族：托盘那六百行（含曾经最容易挂错的
// 三条 —— GetDC/ReleaseDC 在 user32 而声明在 wingdi.h、CreateIconIndirect 在 user32 而非常见的
// gdi32、Shell_NotifyIcon 在 shell32）2026-09-28 整批交给 fyne.io/systray，见 tray_fyne_windows.go；
// 控制台那两条（GetConsoleWindow / GetConsoleProcessList）随「藏黑窗」整族在 2026-10-07 退场，
// 理由记在 winapi_windows.go 顶上那一段。
// 那三条知识没有丢：它们记在台账的等价变异那一格里，不是记在代码里 ——
// 代码里的注释只在代码活着时才有人读。
//
// 【这张表必须跟着 winapi_windows.go 走】少列一个 = 那一格无人看守；多列一个 = 指向已经不存在的
// 符号，测试包直接编译不过。2026-09-28 换实现时两侧同时改，TestAllWin32ProcsAreListed 就是
// 专门用来撞「改了 winapi 忘了改这张表」的那一格。
var procsByDLL = []struct {
	dll   string
	procs []*windows.LazyProc
}{
	{"user32.dll", []*windows.LazyProc{
		procShowWindow, procSetForegroundWindow, procAllowSetForegroundWindow,
		procGetWindowThreadProcID, procEnumWindows, procIsWindowVisible, procIsIconic,
		procOpenClipboard, procEmptyClipboard, procSetClipboardData, procCloseClipboard,
		// 弹层：窗口与消息循环。GetDC/ReleaseDC 归这一组，尽管它们声明在 wingdi.h。
		procGetDC, procReleaseDC, procGetCursorPos, procMonitorFromPoint, procGetMonitorInfo,
		procRegisterClassEx, procCreateWindowEx, procDefWindowProc, procDestroyWindow,
		procSetWindowPos, procSetWindowRgn, procInvalidateRect,
		procGetMessage, procTranslateMessage, procDispatchMessage, procPostQuitMessage,
		procPostMessage,
		procSetCapture, procReleaseCapture, procBeginPaint, procEndPaint, procDrawText,
		procGetSystemMetrics,
		// 弹层的光标两条与上面同一组（WM_SETCURSOR 那一格要用）。
		procLoadCursor, procSetCursor,
	}},
	{"gdi32.dll", []*windows.LazyProc{
		procGetDeviceCaps, procCreateSolidBrush, procCreatePen, procSelectObject,
		procDeleteObject, procGetStockObject, procRoundRect, procRectangle,
		procCreateRoundRectRgn, procMoveToEx, procLineTo, procSetTextColor,
		procSetBkMode, procCreateFont, procGetTextExtentPoint,
	}},
	{"kernel32.dll", []*windows.LazyProc{
		procGlobalAlloc, procMoveMemory,
		procGlobalLock, procGlobalFree, procGetModuleHandle,
	}},
}

func TestEveryWin32ProcResolves(t *testing.T) {
	seen := map[*windows.LazyProc]string{}
	for _, g := range procsByDLL {
		if len(g.procs) == 0 {
			t.Fatalf("%s 一组是空的：这道围栏等于没有", g.dll)
		}
		for _, p := range g.procs {
			if prior, dup := seen[p]; dup {
				t.Errorf("%s!%s 在表里出现了一次以上", prior, p.Name)
			}
			seen[p] = g.dll
			// Find() 会去真的模块里取入口点：挂错 DLL 或名字写错都在这里现形，
			// 而不是等到第一次 Call。
			if err := p.Find(); err != nil {
				t.Errorf("%s 声称在 %s，实际解析不出来：%v", p.Name, g.dll, err)
			}
		}
	}
}

// TestAllWin32ProcsAreListed 反着查一遍：winapi_windows.go 里每一个 NewProc 都必须在这张表里。
//
// 为什么两面都要钉：上面那格只保证「表里列出的都能解析」，它读不到源码，于是
// 新加一个 proc 而忘记进表 —— 恰好是这道围栏唯一真正的失效方式 —— 它一声不响。
// 这一格按源码扫，漏一个就点名。扫之前先剥注释：注释里写的 `Shell_NotifyIcon` 这类
// 历史名字不算声明（CRLF 围栏那批踩过同一坑）。
func TestAllWin32ProcsAreListed(t *testing.T) {
	src := stripLineComments(readWinapiSource(t))
	var want []string
	for _, line := range splitLines(src) {
		// 声明形状固定：procXxx = someDLL.NewProc("RealName")
		name, dll, ok := procDecl(line)
		if !ok {
			continue
		}
		want = append(want, dll+"!"+name)
	}
	if len(want) < 10 {
		t.Fatalf("从 winapi_windows.go 里只认出 %d 条 proc 声明，少得不像话：这道围栏自己失效了", len(want))
	}
	listed := map[string]bool{}
	for _, g := range procsByDLL {
		for _, p := range g.procs {
			listed[g.dll+"!"+p.Name] = true
		}
	}
	for _, w := range want {
		if !listed[w] {
			t.Errorf("%s 在源码里声明了却没进 procsByDLL：它没有 DLL 归属的看守", w)
		}
	}
}

// TestEasilyConfusedProcsAreInRightGroup 钉住「名字对但 DLL 容易记错」的归属。
//
// 【这一格与上面那格的分工，是 #101 的 D2 那一格变异实测出来的】表上的组名只是**账本**：
// LazyProc 自己带着声明处绑好的那份 DLL，所以把 procLoadCursor 在表里挪进 gdi32 一组，
// 上面那格照样全绿（实跑得出来的，不是推测），只有这一格会红。真正会咬人的挂错发生在
// **winapi_windows.go 的声明**那侧（写成 `gdi32.NewProc("LoadCursorW")`），那一格归上面那格抓
// （Find 解析不出来）。两边各有一格：这里保「读代码的人对归属的模型」，那里保运行时。
//
// 留下来的这一族最早全是剪贴板：它的内存操作在 kernel32（GlobalAlloc/GlobalLock/RtlMoveMemory），
// 而剪贴板本身在 user32 —— 一次复制跨两个 DLL，写的时候顺着「这是 GDI/内存的事」的直觉
// 就把整组挂错了。
func TestEasilyConfusedProcsAreInRightGroup(t *testing.T) {
	group := func(p *windows.LazyProc) string {
		for _, g := range procsByDLL {
			if slices.Contains(g.procs, p) {
				return g.dll
			}
		}
		return "不在表里"
	}
	for _, c := range []struct {
		p   *windows.LazyProc
		dll string
		why string
	}{
		{procSetClipboardData, "user32.dll", "剪贴板本体在 user32"},
		{procOpenClipboard, "user32.dll", "同上，别跟着内存操作跑到 kernel32"},
		{procGlobalAlloc, "kernel32.dll", "全局堆在 kernel32"},
		{procMoveMemory, "kernel32.dll", "真名是 RtlMoveMemory，不在 user32 也不在 gdi32"},
		// #99 弹层把 2026-09-28 记在台账里的那条老坑又捡回来一次：这三条的名字全都像 GDI 的，
		// 其中两条真的不是。挂错的现场不是编译失败，是用户第一次右键时 panic。
		{procGetDC, "user32.dll", "wingdi.h 里声明、user32.dll 里实现 —— 本族历史上栽过一次"},
		{procReleaseDC, "user32.dll", "同上，成对的两条不会分家到两个 DLL"},
		{procGetDeviceCaps, "gdi32.dll", "这一条真的在 gdi32，别跟着上面两条跑到 user32"},
		// #101 光标那两条：系统光标（IDC_*）整套都在 user32，与绘制无关 —— 而 SetWindowRgn、
		// RoundRect 那些就在 gdi32，弹层这一族两头都碰，一次改动里顺手把光标归给「画的那一侧」
		// 是很自然的读法，那正是这里要说不自然的地方。
		{procLoadCursor, "user32.dll", "IDC_* 那套系统光标在 user32（winuser.h）"},
		{procSetCursor, "user32.dll", "与上面那条成对，同一次 WM_SETCURSOR 不会跨两个 DLL"},
		// 投递与取文本那两条：名字像 GDI/像内核的都无妨，要紧的是**另一条同族消息函数**
		// （SendMessage）根本不该出现在这里 —— 它同步等待，从 systray 的消息循环线程发给弹层
		// 那条线程，就是把「一次右键」变成两条线程互相等待，现场是托盘整体冻住。
		{procPostMessage, "user32.dll", "窗口消息在 user32；本族只用异步的那一条，没有 SendMessage"},
	} {
		if got := group(c.p); got != c.dll {
			t.Errorf("%s 归在 %s，应为 %s（%s）", c.p.Name, got, c.dll, c.why)
		}
	}
}
