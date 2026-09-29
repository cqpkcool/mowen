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
// 表里现在只剩控制台、前台窗口、剪贴板、窗口枚举这四族：托盘那六百行（含曾经最容易挂错的
// 三条 —— GetDC/ReleaseDC 在 user32 而声明在 wingdi.h、CreateIconIndirect 在 user32 而非常见的
// gdi32、Shell_NotifyIcon 在 shell32）2026-09-28 整批交给 fyne.io/systray，见 tray_fyne_windows.go。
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
	}},
	{"kernel32.dll", []*windows.LazyProc{
		procGetConsoleWindow, procGetConsolePIDList,
		procGlobalAlloc, procMoveMemory,
		procGlobalLock, procGlobalFree,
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
// 分组写错时上面那格也会红，但报的是「解析不出来」；这一格直接说出该在哪。
//
// 留下来的这一族全是剪贴板：它的内存操作在 kernel32（GlobalAlloc/GlobalLock/RtlMoveMemory），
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
		{procGetConsolePIDList, "kernel32.dll", "控制台归 kernel32，不是那个更常见的 user32"},
	} {
		if got := group(c.p); got != c.dll {
			t.Errorf("%s 归在 %s，应为 %s（%s）", c.p.Name, got, c.dll, c.why)
		}
	}
}
