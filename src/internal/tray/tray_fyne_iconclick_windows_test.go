//go:build windows

package tray

// 图标上那一次左键的**接线形状**：库的两个钩子各挂在什么位置、挂了之后那条协程怎么收。
//
// 这一族为什么只能是静态格（口径同 tray_fyne_shape_windows_test.go 顶上那一段）：
// 每一条都要一个真桌面会话才暴露，而本仓库所有测试一律不碰真通知区域。
// 更要紧的是这几条的失败表现全都不是报错：
//   - 在消息循环线程上就地干活 ⇒ 图标整个冻住，连「退出」都点不动；
//   - 队列满了静默丢 ⇒ 「按了没反应」，日志里一个字都没有。
//
// 【右键那一个钩子搬走了】#98 之前这里是「整包扫到 SetOnSecondaryTapped 就判红」，理由是它会
// 顶掉库自己弹菜单那一步、而那条路调不回来。#99 正是**要**顶掉那一步（HMENU 画不出主页面的
// 那张深色卡片），所以判据收窄成「可以注册，但注册了就必须自己把菜单画出来、并把失败报出来」，
// 住在 tray_fyne_popup_windows_test.go。别把这一格改回整删。

import (
	"strings"
	"testing"
)

// TestIconClickTakesTheLeftButtonHook 钉住左键钩子：一次、且只钩向那个投递入口。
func TestIconClickTakesTheLeftButtonHook(t *testing.T) {
	code := codeTextOf(t, fyneShellFile)
	if n := strings.Count(code, "systray.SetOnTapped("); n != 1 {
		t.Errorf("SetOnTapped 出现 %d 次（应为 1）：多一处就多一个读得到的左键答案", n)
	}
	if !strings.Contains(code, "systray.SetOnTapped(t.queueIconClick)") {
		t.Error("左键钩的不是 queueIconClick：见 iconClickQueue 那一段——回调跑在消息循环线程上，就地干活会冻住整个托盘")
	}
}

// TestIconClickHookIsRegisteredBeforeTheLoopStartsOnTheLockedThread 钉住注册的位置。
//
// 两条各有其坏法：
//   - 排在 systray.Run 之后：tappedLeft 是库里的一个全局函数指针，循环起来之后写它，
//     就是消息循环线程与注册方无同步地读写同一个指针（race 在 -race 不可用的本机构建里量不到，
//     见项目记忆「Go 侧测试与变异验证的坑」）。
//   - 不在 LockOSThread 那一个 goroutine 里：与形状围栏那条同源，但这一格关心的是
//     「注册与跑循环的是同一条线程」——挂在别处就是给另一条线程上的全局变量赋值。
func TestIconClickHookIsRegisteredBeforeTheLoopStartsOnTheLockedThread(t *testing.T) {
	code := codeTextOf(t, fyneShellFile)
	run := shellFuncBody(t, code, "Run")
	hook := strings.Index(run, "systray.SetOnTapped(")
	spawn := strings.Index(run, "systray.Run(")
	lock := strings.Index(run, "runtime.LockOSThread()")
	if hook < 0 || spawn < 0 || lock < 0 {
		t.Fatalf("Run 的形状认不出（钩=%d 循环=%d 锁线程=%d）", hook, spawn, lock)
	}
	if hook > spawn {
		t.Errorf("SetOnTapped 排在 systray.Run 之后（%d/%d）：库的消息循环已经在读那一个全局指针了", hook, spawn)
	}
	block := run[strings.LastIndex(run[:hook], "go func() {"):hook]
	if !strings.Contains(block, "runtime.LockOSThread()") {
		t.Error("SetOnTapped 与 LockOSThread 不在同一个 goroutine 块里：注册的线程与跑循环的线程不是同一条")
	}
}

// TestIconClickOpensTheMainWindowInsteadOfTheMenu 钉住左键的**去向**：它不再弹菜单
// （弹层只归右键），而是把那一次点击交给 IDIconClick 的分派（打开/隐藏主界面，判据本体在
// icon_click_test.go）。这里钉的是接线形状，两条各有其坏法：
//   - 必须异步 perform：回调跑在 systray 的消息循环线程上，就地干活（读注册表、起窗）
//     会冻住整个托盘，连「退出」都点不动；
//   - 菜单正开着时只收菜单、不开窗：那一下的两件事互相抢现场（收起还没走完窗就弹出来）。
func TestIconClickOpensTheMainWindowInsteadOfTheMenu(t *testing.T) {
	code := codeTextOf(t, fyneShellFile)
	fn := shellFuncBody(t, code, "(t *fyneTray) queueIconClick")
	if !strings.Contains(fn, "go t.perform(IDIconClick)") {
		t.Error("queueIconClick 没有把左键交给 IDIconClick 的分派：左键必须打开/隐藏主界面，而不是弹菜单")
	}
	if strings.Contains(fn, "t.queuePopupMenu()") {
		t.Error("queueIconClick 还在走弹层那条队：左键点图标不该弹出菜单（2026-10-19 起弹层只归右键）")
	}
	if !strings.Contains(fn, "wmAppDismiss") {
		t.Error("queueIconClick 没有先收起开着的菜单：菜单开着的那一下左键会既收菜单又开窗")
	}
}

// TestIconClickHasNoSeparateReceiver 钉住左键没有独立的常驻收件协程。
//
// 左键现在是异步 perform（见上一格），不需要通道；popups 那条通道与它的常驻协程只服务右键。
// 多一条 "for range t.clicks" 的协程不会立刻坏，但它意味着有人可能又偷偷把左键改回老路，
// 而「两张脸」的 bug 就回来了。
func TestIconClickHasNoSeparateReceiver(t *testing.T) {
	code := codeTextOf(t, fyneShellFile)
	run := shellFuncBody(t, code, "Run")
	if strings.Contains(run, "for range t.clicks {") {
		t.Error("Run 里还有收 t.clicks 的常驻协程：左键不再走这条路")
	}
	if strings.Contains(run, "clicks: make(chan struct{}, iconClickQueue)") {
		t.Error("Run 里还在初始化 t.clicks 通道：左键不需要通道，popups 只归右键")
	}
	if !strings.Contains(run, "popups: make(chan struct{}, popupQueue)") {
		t.Error("Run 里没有初始化 popups 通道：右键共享的投递路径丢了")
	}
}
