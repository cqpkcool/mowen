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
// mustFind → panic。对本包而言那一刻通常是「托盘正在画图标」，而宿主是个常驻服务，
// 于是表现成「服务起来几秒后自己没了」，日志里只有一行 panic。
//
// 真实的第一个受害者就是 GetDC：声明在 wingdi.h，导入库却在 user32，
// 顺手写进 gdi32 那一组完全自然 —— 所以这一格必须存在。
var procsByDLL = []struct {
	dll   string
	procs []*windows.LazyProc
}{
	{"user32.dll", []*windows.LazyProc{
		procRegisterClassEx, procCreateWindowEx, procDefWindowProc, procGetMessage,
		procTranslateMessage, procDispatchMessage, procPostQuitMessage, procPostMessage,
		procDestroyWindow, procIsWindow, procRegisterWindowMessage, procGetDoubleClickTime,
		procSetTimer, procKillTimer, procCreatePopupMenu, procAppendMenu, procTrackPopupMenu,
		procDestroyMenu, procGetCursorPos, procSetForegroundWindow, procShowWindow,
		procGetSystemMetrics, procLoadCursor, procDestroyIcon, procGetWindowThreadProcID,
		procEnumWindows, procIsWindowVisible, procIsIconic, procOpenClipboard,
		procEmptyClipboard, procSetClipboardData, procCloseClipboard,
		procGetDC, procReleaseDC, procCreateIconIndirect,
	}},
	{"kernel32.dll", []*windows.LazyProc{
		procGetModuleHandle, procGetConsoleWindow, procGetConsolePIDList,
		procGlobalAlloc, procMoveMemory,
		procGlobalLock, procGlobalFree,
	}},
	{"gdi32.dll", []*windows.LazyProc{
		procCreateDIBSection, procCreateBitmap, procDeleteObject,
	}},
	{"shell32.dll", []*windows.LazyProc{procShellNotifyIcon}},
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

// TestEasilyConfusedProcsAreInRightGroup 钉住四条「名字对但 DLL 容易记错」的归属。
// 分组写错时上面那格也会红，但报的是「解析不出来」；这一格直接说出该在哪。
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
		{procGetDC, "user32.dll", "声明在 wingdi.h，导入库在 user32"},
		{procReleaseDC, "user32.dll", "同上"},
		{procCreateIconIndirect, "user32.dll", "图标族里唯一不在 gdi32 的那个"},
		{procShellNotifyIcon, "shell32.dll", "托盘入口点在 shell32"},
		{procCreateDIBSection, "gdi32.dll", "位图创建确实在 gdi32"},
	} {
		if got := group(c.p); got != c.dll {
			t.Errorf("%s 归在 %s，应为 %s（%s）", c.p.Name, got, c.dll, c.why)
		}
	}
}
