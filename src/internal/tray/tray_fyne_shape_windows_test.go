//go:build windows

package tray

// 壳那一层的形状围栏（fyne.io/systray 接线的六条规矩）。
//
// 为什么这一族只能按形状钉、不能写成行为测试：每一条都要一个真桌面会话才暴露 ——
// 图标挂没挂上、右键菜单弹不弹得出、点了以后 channel 有没有人收、shell 重排没重排。
// `go test` 里真起一次托盘的话，跑测试的人屏幕上会多出一枚图标、并且它要到进程结束才没掉，
// 而那些正是本仓库所有测试一律不碰的东西（见 Deps 顶上那段「真桌面会话一个都不能碰」）。
//
// 所以每条判据都指着「哪一句在哪个函数里、按什么顺序」，改错必撞。
// 真机那几格（图标是我们那枚 M、八行都在、角标随登录项变）留给 drive66 那一族。

import (
	"strings"
	"testing"
)

const fyneShellFile = "tray_fyne_windows.go"

// shellFuncBody 取剥完注释之后那一个函数（或方法）的体。
func shellFuncBody(t *testing.T, code, name string) string {
	t.Helper()
	i := strings.Index(code, "func "+name+"(")
	if i < 0 {
		t.Fatalf("%s 里找不到 %s：接线换了名字，判据要一起改", fyneShellFile, name)
	}
	rest := code[i:]
	j := strings.Index(rest, "\n}")
	if j < 0 {
		t.Fatalf("%s 认不出收尾", name)
	}
	return rest[:j]
}

// TestShellNeverRebuildsAfterTheFirstMenu 钉住「运行期不重建」。
//
// 后果说得明白一点：systray 的 MenuItem.Remove 会 close 它的 ClickedCh，而它的 wndProc
// 在另一个线程上往那个 channel **非阻塞发送**。用户正好点着一行时来了重建，
// 就是消息循环线程上的 send on closed channel —— panic，整个服务跟着没掉。
// 首次那一格是例外：那时候还没有任何 goroutine 在收，也就没有竞态。
func TestShellNeverRebuildsAfterTheFirstMenu(t *testing.T) {
	code := codeTextOf(t, fyneShellFile)
	apply := shellFuncBody(t, code, "(t *fyneTray) apply")

	first := strings.Index(apply, "case plan.Rebuild && len(t.applied) == 0:")
	late := strings.Index(apply, "case plan.Rebuild:")
	if first < 0 || late < 0 || first > late {
		t.Fatalf("两个 Rebuild 分支的形状认不出（首次=%d 之后=%d）：判据分不出哪一格该重建", first, late)
	}
	if !strings.Contains(apply[first:late], "t.rebuild(next)") {
		t.Error("首次那一格没有真的建表：屏幕上会是一张空菜单")
	}
	if strings.Contains(apply[late:], "t.rebuild(") {
		t.Error("第二格也在重建：那会与点击撞进同一个 closed channel，panic 在消息循环线程上")
	}
	// 拒绝重建不等于静默：必须报出来，否则「菜单停在旧现值」这件事没人知道。
	if !strings.Contains(apply[late:], ".report(") {
		t.Error("形状对不上时没有 report：用户看到的是菜单永远不更新，而日志里一个字都没有")
	}
	// 锁的归属只有一处：apply 开头 Lock，收尾 Unlock；拒绝重建那一格想提前 return，
	// 就必须先自己放锁 —— 少那一句的表现是「下一次点击与下一个 tick 一起冻死」。
	if n := strings.Count(apply, "t.mu.Lock()"); n != 1 {
		t.Errorf("apply 里上锁 %d 次（应为 1）：锁的归属一旦分叉，放锁那一侧就没人说得清", n)
	}
	if !strings.HasSuffix(strings.TrimSpace(apply), "t.mu.Unlock()") {
		t.Error("apply 不是以 Unlock 收尾：中间某条路径会把锁带出函数")
	}
	lateSeg := apply[late:]
	unlockLate := strings.Index(lateSeg, "t.mu.Unlock()")
	reportAt := strings.Index(lateSeg, ".report(")
	if unlockLate < 0 || reportAt < 0 {
		t.Fatalf("拒绝那一格的形状认不出（放锁=%d 上报=%d）", unlockLate, reportAt)
	}
	if unlockLate > reportAt {
		t.Error("report 排在放锁之前：为了报一行而把屏幕上的菜单锁在宿主闭包里")
	}
}

// TestShellDoesNotCallHostClosuresUnderLock 钉住那把锁的边界。
//
// mu 之内只许调 systray 自己的建表/改属性。走进 State（读注册表 + 探端口）或 ShowPanel
// （spawn 一个浏览器进程）的话，另两条线程（点击的 goroutine、刷新的 tick）就排在一次
// 外部调用后面 —— 现场正是「图标点不动」。
func TestShellDoesNotCallHostClosuresUnderLock(t *testing.T) {
	code := codeTextOf(t, fyneShellFile)
	apply := shellFuncBody(t, code, "(t *fyneTray) apply")
	for _, banned := range []string{"t.deps.State(", "t.deps.Actions", "d.ShowPanel", "t.deps.ShowPanel("} {
		if strings.Contains(apply, banned) {
			t.Errorf("apply 里出现了 %s：这一段整块在 mu 之内（宿主闭包不许抱着锁调）", banned)
		}
	}
	// 现值必须由调用方取好再递进来：签名带 State 而不是自己读。
	if !strings.Contains(apply, "func (t *fyneTray) apply(st State)") {
		t.Error("apply 不再收现值：它开始自己读 State，而那是锁内调用")
	}
	// refresh 那一侧读现值、且在 apply 之外（那里没有锁）。
	refresh := shellFuncBody(t, code, "(t *fyneTray) refresh")
	if !strings.Contains(refresh, "t.deps.State()") || !strings.Contains(refresh, "t.apply(st)") {
		t.Error("refresh 不再「先读现值、再交给 apply」：这两步一旦并进锁内，读取失败也没地方报")
	}
	if strings.Contains(refresh, "t.mu.Lock()") {
		t.Error("refresh 自己上锁了：锁的归属该只在 apply 一处")
	}
}

// TestShellPumpsEachRowItsOwnClick 钉住每行一条常驻收点击的 goroutine。
//
// systray 的 wndProc 是非阻塞投递：那一刻没人收，事件就丢了。所以「点了没反应」的成因
// 通常不是接线错，而是收的一端没常驻 —— 或者用了 `for id := range ch` 这种把 id 抄进
// 局部变量的写法，重建之后旧 goroutine 读到的是旧 id（这一族不重建，但写法要钉住）。
func TestShellPumpsEachRowItsOwnClick(t *testing.T) {
	code := codeTextOf(t, fyneShellFile)
	rebuild := shellFuncBody(t, code, "(t *fyneTray) rebuild")
	for _, want := range []string{
		"go func(id string, ch chan struct{}) {",
		"for range ch {",
		"t.perform(id)",
		"}(it.ID, mi.ClickedCh)",
	} {
		if !strings.Contains(rebuild, want) {
			t.Errorf("rebuild 少了 %s：菜单行建了却没人收它的点击", want)
		}
	}
	if strings.Contains(rebuild, "for id := range") {
		t.Error("收点击改成了 `for id := range`：range 的值是那一刻的 struct 副本，id 与 channel 的对应关系会随重建漂移")
	}
	// 每行都要登记进 tracked，否则下一 tick 的 edits 找不到对象（改属性会静默跳过）。
	if !strings.Contains(rebuild, "t.tracked[i] = mi") {
		t.Error("建出来的菜单项没进 tracked：edits 那一侧会对着 nil 什么都不做")
	}
}

// TestShellWritesOnlyWhatChanged 钉住「变了才写」。
//
// SetIcon / SetTooltip 每次都是 NIM_MODIFY：shell 重登记一次，通知区域跟着重排 ——
// 图标在别家之间跳位置是用户看得见的那一类毛病，而它恰恰是每秒一次的 tick 最容易造成的。
// 菜单属性同理：改一次 DrawMenuBar 一次，正开着的菜单会闪。
func TestShellWritesOnlyWhatChanged(t *testing.T) {
	code := codeTextOf(t, fyneShellFile)
	apply := shellFuncBody(t, code, "(t *fyneTray) apply")
	for _, want := range []string{
		"if tip := Tooltip(st); tip != t.tooltip {",
		"if want := AutostartNeedsAlert(st.Autostart); want != t.alert {",
	} {
		if !strings.Contains(apply, want) {
			t.Errorf("apply 少了 %s：提示文字或角标改成每 tick 必写，通知区域会跟着重排", want)
		}
	}
	// 两枚 ICO 必须在 onReady 里一次画好；每个 tick 重画八档（128/256 还走 PNG）是白吃一次编码。
	onReady := shellFuncBody(t, code, "(t *fyneTray) onReady")
	if !strings.Contains(onReady, "t.icons = [][]byte{brandmark.EncodeICO(), brandmark.EncodeICOAlert()}") {
		t.Error("两枚 ICO 不再是在 onReady 一次画好：告警态从此要现画")
	}
	if strings.Contains(apply, "brandmark.Encode") {
		t.Error("apply 里现画图标：每秒一次八档 PNG 编码，而它要的只是「换一串字节」")
	}
}

// TestShellKeepsTheLoopThreadLocked 钉住 LockOSThread 与 systray.Run 在同一个 goroutine 里。
//
// systray 包 init() 里那句 LockOSThread 锁的是跑包初始化的主 goroutine，与我们这个无关。
// 少这一句不是报错，而是「图标在、右键菜单弹不出来」：窗口建在 A 线程，GetMessage
// 在 B 线程那个空队列上转圈 —— Go 调度器会在系统调用之间把 goroutine 挪走。
func TestShellKeepsTheLoopThreadLocked(t *testing.T) {
	code := codeTextOf(t, fyneShellFile)
	run := shellFuncBody(t, code, "Run")
	lock := strings.Index(run, "runtime.LockOSThread()")
	spawn := strings.Index(run, "systray.Run(")
	if lock < 0 || spawn < 0 {
		t.Fatalf("找不到 LockOSThread（%d）或 systray.Run（%d）", lock, spawn)
	}
	if lock > spawn {
		t.Errorf("LockOSThread 排在 systray.Run 之后（%d/%d）：窗口已经建在别的线程上了", lock, spawn)
	}
	// 必须是同一个 go func 块里：锁错 goroutine 等于没锁。
	block := run[:spawn]
	if strings.LastIndex(block, "go func() {") < 0 {
		t.Error("LockOSThread 不在起循环的那一个 goroutine 里：锁的是调用方，循环照旧会被挪线程")
	}
	if !strings.Contains(block[strings.LastIndex(block, "go func() {"):], "runtime.LockOSThread()") {
		t.Error("起循环的那个 goroutine 自己没有 LockOSThread")
	}
}

// TestShellAlwaysWaitsForTheLoopToEnd 钉住两条退出路径都等消息循环收尾。
//
// 不等的表现是「托盘图标在进程退出后还留在通知区域」—— 那是 shell 里的幽灵句柄，
// 用户鼠标移上去只得到「该应用已停止」，而重启之后屏幕上出现两枚一样的图标。
// 摘图标（systray.Quit）与循环真正结束之间有一段路，这段必须由 Run 等完再返回。
func TestShellAlwaysWaitsForTheLoopToEnd(t *testing.T) {
	code := codeTextOf(t, fyneShellFile)
	run := shellFuncBody(t, code, "Run")
	n := strings.Count(run, "t.stop()")
	wait := strings.Count(run, "<-t.loopDone")
	if n < 2 {
		t.Fatalf("Run 里只有 %d 处 t.stop()（就绪超时与 ctx 取消两格都要摘图标）：这条围栏退化成了抽查", n)
	}
	if wait < n {
		t.Errorf("有 %d 格调了 stop 而只有 %d 处等循环收尾：有一格会在循环还在跑时返回", n, wait)
	}
	for _, ln := range strings.Split(run, "\n") {
		if strings.Contains(ln, "t.stop()") && strings.Contains(ln, "<-t.loopDone") {
			t.Errorf("stop 与等收尾并成了同一行（%s）：读不出先后，下一位改的人会只留一句", strings.TrimSpace(ln))
		}
	}
}
