//go:build windows

package tray

// 右键那一次的**接线形状**（#99：库的 HMENU 菜单换成了自绘弹层）。
//
// 这一族为什么只能是静态格（口径同 tray_fyne_shape_windows_test.go 顶上那一段）：每一条都要
// 一个真桌面会话才暴露 —— 菜单弹没弹、在不在光标上、点中行没有、抢没抢到前台，而本仓库
// 所有测试一律不碰真通知区域。更要紧的是这几条的失败表现全都不是报错：编译、包测试、启动
// 三关都绿，屏幕上却「右键没反应」。
//
// 【与 #98 那一族的差别，写在最显眼的地方】这里不再禁止 SetOnSecondaryTapped，而是把它当成
// 机制本身来钉：库里 systrayRightClick 是「先问 tappedRight，没有回调才 wt.showMenu()」，
// 挂上钩子 = 顶掉原生那张 HMENU 菜单（私有函数，从外面调不回来）。单向门一旦走过去，
// **屏幕上唯一的菜单就是我们画的那一张**，所以判据从「绝对不许注册」换成
// 「注册了就必须自己弹、必须把失败报出来、而且不许在库的消息循环线程上就地弹」。
// 把这一格改回「扫到就判红」等于把 #99 整轮删掉。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// popupShellFile 是被钉的那一份接线。
const popupShellFile = fyneShellFile

// secondaryHookCalls 数「注册右键钩子」的调用点，按剥掉注释之后的代码文本算。
// 注释里那个名字到处都是（每一处都在解释这门单向门），拿原文扫会把围栏变成抽查。
func secondaryHookCalls(t *testing.T) map[string]int {
	t.Helper()
	hits := map[string]int{}
	err := filepath.Walk(".", func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		n := strings.Count(codeTextOf(t, p), "systray.SetOnSecondaryTapped(")
		if n > 0 {
			hits[p] = n
		}
		return nil
	})
	if err != nil {
		t.Fatalf("扫本包失败：%v", err)
	}
	return hits
}

// TestSecondaryHookIsRegisteredOnceAndOnlyInTheShell 钉住注册点：整包一处、就在那条起了
// 消息循环的协程里、且在 systray.Run 之前。
//
// 三种坏法各不一样：
//   - 两处注册：后一次覆盖库里那个全局函数指针，前一条路（自绘弹层）就地断掉，表现是右键没反应；
//   - 注册在别的文件：同一个指针有了两个主人，读代码的人只看得到接线的一半；
//   - 排在 systray.Run 之后：消息循环已经在读 tappedRight，与注册方无同步地读写同一个指针
//     （-race 在本机不可用，量不到，见项目记忆「Go 侧测试与变异验证的坑」）。
func TestSecondaryHookIsRegisteredOnceAndOnlyInTheShell(t *testing.T) {
	hits := secondaryHookCalls(t)
	if len(hits) != 1 {
		t.Fatalf("整包有 %d 个 SetOnSecondaryTapped 注册点（应为 1，且在 %s）：%v", len(hits), popupShellFile, hits)
	}
	if n := hits[popupShellFile]; n != 1 {
		t.Fatalf("%s 里注册了 %d 次（应为 1）", popupShellFile, n)
	}
	code := codeTextOf(t, popupShellFile)
	if !strings.Contains(code, "systray.SetOnSecondaryTapped(t.queuePopupMenu)") {
		t.Error("右键钩的不是 queuePopupMenu：那个回调跑在库的消息循环线程上，就地弹菜单会把整个托盘冻住")
	}
	run := shellFuncBody(t, code, "Run")
	hook := strings.Index(run, "systray.SetOnSecondaryTapped(")
	spawn := strings.Index(run, "systray.Run(")
	lock := strings.Index(run, "runtime.LockOSThread()")
	if hook < 0 || spawn < 0 || lock < 0 {
		t.Fatalf("Run 的形状认不出（钩=%d 循环=%d 锁线程=%d）", hook, spawn, lock)
	}
	if hook > spawn {
		t.Errorf("SetOnSecondaryTapped 排在 systray.Run 之后（%d/%d）：库的消息循环已经在读那一个全局指针了", hook, spawn)
	}
	block := run[strings.LastIndex(run[:hook], "go func() {"):hook]
	if !strings.Contains(block, "runtime.LockOSThread()") {
		t.Error("SetOnSecondaryTapped 与 LockOSThread 不在同一个 goroutine 块里")
	}
}

// TestSecondaryHookReplacesTheNativeMenuAndReportsFailure 钉住顶掉原生菜单之后的那条责任链：
// 自己弹（一次且只弹一次）、弹失败必须报、选中的那一行必须交给 perform。
//
// 三格各自的后果：
//   - showPopup 里不调 showPopupMenu：屏幕上再也没有任何菜单，而库那一条我们已经永久失去了
//     （这是这一族最贵的单向门，所以「报了错」也算失职 —— 没报的现场是「右键没反应，日志干净」）；
//   - 失败不报：与上一条同一个表现，只是这次我们连「曾经失败过」都不知道；
//   - chosen 没交给 perform：菜单能弹、能点，但点什么都没发生 —— 比不弹更难归因，
//     因为屏幕上的一切看起来都正常。
func TestSecondaryHookReplacesTheNativeMenuAndReportsFailure(t *testing.T) {
	code := codeTextOf(t, popupShellFile)
	fn := shellFuncBody(t, code, "(t *fyneTray) showPopup")
	at := strings.Index(fn, "showPopupMenu(")
	if at < 0 {
		t.Fatal("showPopup 里根本没有 showPopupMenu：屏幕上再也没有任何菜单，而库那一条我们调不回来")
	}
	if n := strings.Count(fn, "showPopupMenu("); n != 1 {
		t.Errorf("showPopup 里调 showPopupMenu %d 次（应为 1）", n)
	}
	if !strings.Contains(fn, "BuildMenu(") {
		t.Error("弹层的内容不再出自 BuildMenu：菜单行有了第二个出处，九行那条不变式与页面文案就分叉了")
	}
	errBranch := fn[at:]
	if !strings.Contains(errBranch, ".report(") {
		t.Error("弹不出来时没有 report：原生菜单已经被我们顶掉了，这里再不说，右键就是一条谁也没听过的静默失败")
	}
	if !strings.Contains(fn, "t.perform(chosen)") {
		t.Error("选中的那一行没交给 perform：动作与菜单行分成了两条路，Dispatch 的判据管不到弹层这一侧")
	}
	// 投递那一句不许就地弹：那正是 queueIconClick 同一条罪，只是对象换成了右键。
	q := shellFuncBody(t, code, "(t *fyneTray) queuePopupMenu")
	if strings.Contains(q, "showPopupMenu(") {
		t.Error("queuePopupMenu 里就地弹菜单：那是库的消息循环线程，模态的弹层循环会把图标连同它自己的菜单一起冻住")
	}
}

// TestPopupMenuQueueIsNeverBlocking 钉住投递那一句的两条分支：开着就收起，没开着就非阻塞排队。
//
// 【default 那一格与左键族相反，是**故意静默**】这里不许加 report，也不许改成阻塞发送：
//   - 阻塞：卡住的是库的消息循环线程，整个托盘当场点不动 —— 与左键那一族同罪；
//   - 喊出来：挤不进队只发生在「队里已经有一句等着、菜单一定会出现」那一格，
//     报出去就是一行假话（而假话比静默更贵：它会把人往一个不存在故障的方向查）。
//
// 开着的那一条分支必须走 PostMessage 而不是直接改弹层状态：popupState 那几格只归弹层自己
// 那条线程读写，跨线程的正路就是消息队列。
func TestPopupMenuQueueIsNeverBlocking(t *testing.T) {
	code := codeTextOf(t, popupShellFile)
	fn := shellFuncBody(t, code, "(t *fyneTray) queuePopupMenu")
	for _, want := range []string{"popupHWND.Load()", "procPostMessage.Call(", "wmAppDismiss",
		"select {", "case t.popups <-", "default:"} {
		if !strings.Contains(fn, want) {
			t.Errorf("queuePopupMenu 里没有 %s：那条分支的形状变了（收起/排队两格少一格）", want)
		}
	}
	if strings.Contains(fn, "t.popups <- struct{}{}") && !strings.Contains(fn, "select {") {
		t.Error("投递退化成了裸发送（没有 select 兜着）：队满时它会在库的消息循环线程上阻塞")
	}
	def := fn[strings.Index(fn, "default:"):]
	if strings.Contains(def, ".report(") {
		t.Error("队满那一格在报话：那一刻队列里已经有一句等着，菜单一定会出现，这一行是假话")
	}
	// 收起那一条要在排队之前短路掉，否则连点两次右键会排进「等着再弹一次」。
	post := strings.Index(fn, "procPostMessage.Call(")
	send := strings.Index(fn, "case t.popups <-")
	if post > send {
		t.Errorf("收起那一句排在排队之后（%d/%d）：菜单开着时第二下右键先进了队", post, send)
	}
}

// TestPopupMenuWorkerIsResidentLockedAndSeparate 钉住收右键的那条协程：常驻、锁线程、
// 且**不是**跑 systray 循环的那一条。
//
// 三格各有各的坏法：
//   - 不常驻（每次右键现起一条）：弹层是模态的，起晚了那一下就没人来收；
//   - 不 LockOSThread：弹层要 RegisterClassEx + CreateWindowEx + 一段自己的 GetMessage 循环，
//     而窗归造它的那条线程 —— Go 调度器在系统调用之间把协程挪走，现场是
//     「菜单弹出来了但一次都点不中」（托盘那一族踩过同一条，见形状围栏）；
//   - 并进 systray 那条协程：showPopupMenu 里的循环不返回，库的消息循环跟着停摆，
//     整个托盘在菜单开着期间冻住，连左键切窗都没反应。
func TestPopupMenuWorkerIsResidentLockedAndSeparate(t *testing.T) {
	code := codeTextOf(t, popupShellFile)
	run := shellFuncBody(t, code, "Run")
	worker := strings.Index(run, "for range t.popups {")
	spawn := strings.Index(run, "systray.Run(")
	if worker < 0 {
		t.Fatal("Run 里没有收 t.popups 的那条常驻协程：右键每一下都投进一条没人读的通道")
	}
	if worker > spawn {
		t.Errorf("收右键的协程起在 systray.Run 之后（%d/%d）：起窗那一瞬的右键落空", worker, spawn)
	}
	if !strings.Contains(run[worker:worker+120], "t.showPopup()") {
		t.Error("那条协程收到了却没去弹：投递与弹两处隔开了，中间那一格没人负责")
	}
	block := run[strings.LastIndex(run[:worker], "go func() {"):worker]
	if !strings.Contains(block, "runtime.LockOSThread()") {
		t.Error("弹层协程没有 LockOSThread：窗口建在一条会被挪走的线程上，菜单点不中")
	}
	if strings.Contains(block, "systray.Run(") {
		t.Error("弹层与库的消息循环在同一条协程里：弹层那段循环一跑，整个托盘在菜单开着期间冻死")
	}
	if !strings.Contains(run, "popups: make(chan struct{}, popupQueue)") {
		t.Error("通道不再是带缓冲的那一种：无缓冲时连「投进去等人收」都做不到，default 分支会恒真")
	}
}

// TestStopDismissesAnOpenPopup 钉住收尾那一句：菜单还开着就要先把它收起，再摘图标。
//
// 不收起的现场是「一张点不动的菜单在屏幕上挂到进程结束」——宿主此刻在关服务、冲日志，
// 那几秒里 perform 已经没人接了。另一头的坏法是**直接 DestroyWindow**：那张窗归弹层自己
// 那条线程，从这条线程去销毁它，弹层那条 GetMessage 循环就永远等不到 WM_QUIT，
// 协程连同它锁住的那条 OS 线程一起留下。正路只有 PostMessage 这一条。
func TestStopDismissesAnOpenPopup(t *testing.T) {
	code := codeTextOf(t, popupShellFile)
	fn := shellFuncBody(t, code, "(t *fyneTray) stop")
	for _, need := range []string{"popupHWND.Load()", "procPostMessage.Call(", "wmAppDismiss", "systray.Quit()"} {
		if !strings.Contains(fn, need) {
			t.Errorf("stop 里没有 %s：收尾那一串少了一步（收起 / 摘图标各一步）", need)
		}
	}
	if strings.Contains(fn, "procDestroyWindow") {
		t.Error("stop 从这条线程去销毁弹层的窗：那张窗归弹层自己那条线程，它会在自己的循环里永远等不到收尾")
	}
	if strings.Index(fn, "procPostMessage.Call(") > strings.Index(fn, "systray.Quit()") {
		t.Error("收起排在摘图标之后：Quit 会让这条路径上的我们再也回不到那一句")
	}
}

// TestPopupQueueDepthIsOne 钉住队列长度这一格本身。
//
// 为什么数值也要钉：它是「右键是一次请求、不是一次决定」这个判断的唯一落点。改成 8 的话
// 连点八下右键会在菜单收起后再弹七次（每一条队列里的请求都会被那条常驻协程认真执行一遍），
// 而这不是任何行为测试能看到的——它看到的只有一张菜单。
func TestPopupQueueDepthIsOne(t *testing.T) {
	code := codeTextOf(t, popupShellFile)
	if !strings.Contains(code, "popupQueue = 1") {
		t.Error("popupQueue 不再是 1：右键是一次请求（要么马上开、要么已经开着），排几次就弹几次")
	}
}
