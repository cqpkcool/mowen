package app

// 托盘菜单上那几件事里，「打开」这一类的三条出口。
//
// 从 tray_cli_test.go 拆出来只因为它越过了那 1,000 行的体量围栏，而拆点是天然的：那份文件管的是
// 整条接线的**通不通**（现值同源、退出顺序、起不来会不会连累服务），这一份管的是一件更窄的事 ——
// 屏幕上究竟出现哪一张脸。假口与夹具（newFixture / spawnBook / edgeOnDisk）仍在 tray_cli_test.go，
// 同包可见，这里不重复造一份：两份夹具迟早分家，而「哪张脸」的判据全在它们记的那条命令行上。
//
// 三条出口必须各归一处，这一格钉的就是用户报的那个缺陷本身：
//   - 原生窗口活着   -> 只把它带回前台，一张新脸都不建；
//   - 没有原生窗口   -> 起**应用自己的** app 模式窗（独立配置目录 + 与原生壳同源的尺寸 + 只一扇）；
//   - 连浏览器都没有 -> 退到系统默认打开方式，且不许把上面那两档连累成一句报错。
// 「在浏览器中打开」那一行则**永远**走第三条，不许被接到第二档上（下面那条静态围栏钉的就是它）。

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/tray"
)

// ── 三条出口各接向哪里 ────────────────────────────────────────


func TestTrayActionsWired(t *testing.T) {
	fx := newFixture(t)
	quitCalls := 0
	fx.start(t, func() { quitCalls++ }, nil)
	deps := fx.deps

	if err := deps.Validate(); err != nil {
		t.Fatalf("接线不齐：%v", err)
	}
	// 菜单上每一行都要有对应的动作。漏一行的表现不是报错，是「那一项按下去没反应」。
	st := fx.state(t)
	for _, id := range []string{tray.IDOpenMain, tray.IDOpenBrowser, tray.IDAutostart, tray.IDQuit} {
		a := deps.Actions
		if err := tray.Dispatch(id, st, a); err != nil && strings.Contains(err.Error(), "没有接线") {
			t.Errorf("菜单项 %s 没有接线：%v", id, err)
		}
	}

	// 上面那四次 Dispatch 各自该留下什么：主界面起一张自己的 app 模式窗（命令行见下面
	// 那一格）、「在浏览器中打开」走真启动器那条默认口（本包看不见那一次，所以它只被
	// 静态围栏钉住）、退出行发一次信号。
	// 自启那一行此刻被 ToggleTarget 判成「不能对齐」，所以它**一次都不该写** ——
	// 那一格写错的代价是「用户点掉了一个灰着的菜单项，登录项却变了」。
	lines := fx.book.lines()
	opened := ""
	for _, l := range lines {
		if strings.Contains(l, "tray-profile-main") {
			opened = l
		}
	}
	if !strings.HasPrefix(opened, edgeExe+" | ") {
		t.Errorf("打开主界面该起一张自己的 app 模式窗（那个可记账的浏览器），得到 %q（全部=%v）", opened, lines)
	}
	if !strings.Contains(opened, "--app=http://127.0.0.1:8446/") {
		t.Errorf("主界面那条命令行该带上应用地址且补成带路径的，得到 %q", opened)
	}
	if strings.Contains(opened, "cmd /c start") {
		t.Error("不该退回 cmd /c start：带引号的地址会被 start 当成窗口标题")
	}
	if _, toggles := fx.auto.snapshot(); len(toggles) != 0 {
		t.Errorf("判成「此刻不能登记」的那一行写了登录项：%v", toggles)
	}
	if quitCalls != 1 {
		t.Errorf("退出那一行该发一次宿主信号，得到 %d 次", quitCalls)
	}

	// 菜单那一行的 on/off 由 ToggleTarget 定（tray 包里已测）；这里只钉「写这条路接没接上」，
	// 以及「点哪一行就写哪一边」—— 反过来（永远写真）的接线编译与冒烟都发现不了。
	if err := deps.Actions.SetAutostart(false); err != nil {
		t.Fatalf("撤销失败：%v", err)
	}
	if err := deps.Actions.SetAutostart(true); err != nil {
		t.Fatalf("登记失败：%v", err)
	}
	if _, toggles := fx.auto.snapshot(); strings.Join(bools(toggles), ",") != "false,true" {
		t.Errorf("SetAutostart 没把那两次决定原样转给登录项那条路：%v", toggles)
	}
}

// TestOpenInBrowserWiringPointsAtTheRealLauncher 钉「在浏览器中打开」那一条接线指向真实现。
//
// 为什么只能静态钉：这一行与 OpenMain 一样要起一个**真浏览器进程**，包测试里真跑一次就是给
// 开发机弹一扇窗，所以夹具把 Actions 整批换成假的（tray 包那侧的 invoke 表测的就是假口）。
// 于是这一族的缺陷形状是「编译过、两侧测试全绿、按下去什么都不发生」—— 只有读源码看得见。
//
// 钉两件，方向相反：
//   - 必须调 `openInDefaultBrowser(`：那句是 window_cli.go 里那个**具名**函数，与窗口开不出来
//     时的降级共用一条命令行。写成一个新的字面闭包（哪怕内容一字不差）就把那份共用拆了，
//     而这一族已经登记过两次「第二套命令行迟早与第一套分叉」。
//   - 不许退化成一个空体：`return nil` 这种接线在屏幕上与「没有这一行」几乎同形，
//     而它比没有这一行更坏 —— 菜单上明明写着，按下去连一句报错都没有。
func TestOpenInBrowserWiringPointsAtTheRealLauncher(t *testing.T) {
	cli := collapseWS(codeOf(t, "tray_cli.go"))
	i := strings.Index(cli, collapseWS("OpenInBrowser: func(url string) error {"))
	if i < 0 {
		t.Fatal("认不出 OpenInBrowser 那一条接线：换了写法要连同这条判据一起改")
	}
	body := cli[i:]
	if j := strings.Index(body, collapseWS("WindowVisible:")); j > 0 {
		body = body[:j]
	}
	if n := strings.Count(body, "openInDefaultBrowser("); n != 1 {
		t.Errorf("OpenInBrowser 里对 openInDefaultBrowser 的调用是 %d 次（应为 1）：这一行该复用窗口降级那一条命令行", n)
	}
	if strings.Contains(body, collapseWS("return nil")) {
		t.Error("OpenInBrowser 里出现了裸 return nil：那一行按下去什么都不做，而屏幕上看不出来")
	}
	// 反向那一半，也是方案 1 的另一半：这一行**不许**去开那张 app 模式窗。
	//
	// 为什么只能静态判：它走的是真启动器，行为判据要么看不见（记不进夹具的账），
	// 要么要在开发机上真弹一扇窗。而「两行并成一张脸」这个缺陷今天恰好可以从另一侧回来 ——
	// 把浏览器那一行也接到 mainWin 上，屏幕上仍然是两扇不同的窗，用户却再也叫不出「一个标签页」。
	for _, ban := range []string{"mainWin.Show(", "tray.MainCommand(", "AppWindowCommand("} {
		if strings.Contains(body, collapseWS(ban)) {
			t.Errorf("OpenInBrowser 里出现了 %s：那一行该交默认浏览器，不该开应用自己的窗", ban)
		}
	}
}

// 有原生窗口的时候，托盘那一行「打开主界面」把窗口带回前台，而不是另起一张浏览器的脸。
//
// 这一格只在 `--window --tray` 那个组合上要紧，而它恰恰是要交付的那个形状：X 掉窗口只是把它
// **藏起来**（HideOnClose 严格取自 trayOn），而菜单画在窗口上 —— 窗口一藏，那三行跟着不见了，
// 用户手里只剩托盘这一行。它若去叫浏览器，藏起来的那张脸再也回不来，屏幕上还多出一张假脸。
func TestOpenMainRevealsTheNativeWindowInsteadOfABrowser(t *testing.T) {
	fx := newFixture(t)
	asked := 0
	fx.reveal = func() bool { asked++; return true }
	fx.start(t, nil, nil)

	if err := fx.deps.Actions.OpenMain("http://127.0.0.1:8446"); err != nil {
		t.Fatalf("带回窗口那一次不该报错：%v", err)
	}
	if asked != 1 {
		t.Errorf("那一行问了 %d 次「有没有窗口」，应为恰好 1 次", asked)
	}
	if lines := fx.book.lines(); len(lines) != 0 {
		t.Errorf("窗口已经在前台了还起了 %d 个进程：%v", len(lines), lines)
	}

	// 中间那一档：窗口显示出来了，但 Windows 没把前台交给它（前台锁）。这一格**仍然不许**
	// 去叫浏览器 —— 回执的第二格是给唤醒那条路（另一个进程，只能靠回执说话）用的，
	// 而托盘这一行的用户刚刚亲手点过菜单，窗口就在他眼前。把 Foreground 读成 Shown 的话，
	// 每一次抢前台失败都会多开一扇浏览器页面，而藏起来的那张脸仍然在原地。
	fx.revealFG = false
	fx.reveal = func() bool { asked++; return true }
	if err := fx.deps.Actions.OpenMain("http://127.0.0.1:8446"); err != nil {
		t.Fatalf("没抢到前台也不算失败：%v", err)
	}
	if lines := fx.book.lines(); len(lines) != 0 {
		t.Errorf("没抢到前台就去叫浏览器了（多出一张脸）：%v", lines)
	}
	if asked != 2 {
		t.Errorf("第二次点击没有再问一遍窗口（asked=%d）：菜单活得比任何一次点击久", asked)
	}

	// 反向那一半：答「没有窗口」时**也不能什么都不做**。没开 --window、没带壳的构建、窗口已经
	// 关掉 —— 三种情况都走这一条，而这一条今天给的是自己那一张 app 模式窗（不再是一扇浏览器页，
	// 见下面 TestTheTwoMenuRowsOpenTwoDifferentFaces）。少这一格的话「修好窗口反而弄丢界面」
	// 就是下一次的重构事故。
	fx2 := newFixture(t)
	fx2.start(t, nil, nil) // 夹具默认那份恒回 false
	if err := fx2.deps.Actions.OpenMain("http://127.0.0.1:8446"); err != nil {
		t.Fatalf("没有窗口时该起自己的那张 app 模式窗：%v", err)
	}
	if fx2.revealN != 1 {
		t.Errorf("没有窗口时也该问过一回，问到 %d 次", fx2.revealN)
	}
	var opened []string
	for _, l := range fx2.book.lines() {
		if strings.Contains(l, "tray-profile-main") {
			opened = append(opened, l)
		}
	}
	if len(opened) != 1 || !strings.Contains(opened[0], "--app=http://127.0.0.1:8446/") {
		t.Errorf("没有窗口时该起一条带应用地址的 app 窗命令行，得到 %v", opened)
	}
}

// TestTheTwoMenuRowsOpenTwoDifferentFaces 这一格就是用户报的那个缺陷本身：
// 「打开主界面」与「在浏览器中打开」在屏幕上长得一模一样。
//
// 判据只能拿**命令行**来做，不能拿标签或 Enabled 做 —— 那一族此前的形状是两行菜单各有一份
// 正确的文字，然后各自叫系统默认打开方式：菜单没错，屏幕上有错，而两份判据（BuildMenu 的形状、
// Dispatch 的分派）都还是绿的。
//
// 这里只真跑 OpenMain 那一条（夹具能记到它的账）。「在浏览器中打开」走的是真启动器，
// 记不进账 —— 本用例**不**去 Dispatch 它，因为那一下会在开发机上真的弹出一扇浏览器窗
// （只有跑测试的人看得见的那类副作用）。它的分工由上面那条静态围栏钉：必须指向
// openInDefaultBrowser，且不许改成开 app 窗那一条。
func TestTheTwoMenuRowsOpenTwoDifferentFaces(t *testing.T) {
	fx := newFixture(t)
	fx.start(t, nil, nil)
	st := fx.state(t)
	if err := tray.Dispatch(tray.IDOpenMain, st, fx.deps.Actions); err != nil {
		t.Fatalf("打开主界面失败：%v", err)
	}
	lines := fx.book.lines()
	var appWindow int
	for _, l := range lines {
		if strings.Contains(l, "tray-profile-main") {
			appWindow++
			// 尺寸那一格也在这里问：只有「两张脸」而不问「两张脸各多大」，
			// 换成 392x560 的窄窗照样通过这一格，而用户看到的仍然是一扇不像主界面的主界面。
			if !strings.Contains(l, mainWinSizeFlag) {
				t.Errorf("主界面那张窗的尺寸与原生壳不同源：%q", l)
			}
			// 2026-10-19 起这张窗还要居中在主屏工作区（弹出主窗体 = 桌面中间）。
			// 参数在非 Windows 的测试机上读不到工作区、本来就不带，所以这一格只在那边问。
			if runtime.GOOS == "windows" && !strings.Contains(l, "--window-position=") {
				t.Errorf("主界面那张窗没带居中参数（应该在桌面中间弹出）：%q", l)
			}
		}
	}
	if appWindow != 1 {
		t.Fatalf("点击「打开主界面」起了 %d 张 app 模式窗，应为恰好 1 —— "+
			"0 次说明那一行又并回默认打开方式（与「在浏览器中打开」同一条命令行），2 次说明它没走复用", appWindow)
	}
}

// mainWinSizeFlag 是「主界面那张窗该多大」的期望值，来源是原生壳那两个常量本身。
//
// 跨这一道而不是在 tray 包里写死 1280x860：那张窗与原生窗是同一个应用的两张脸，
// 换一次初始尺寸只会改 window_cli.go 那一处 —— 在这里现算，另一侧改了本格立刻红。
const mainWinSizeFlag = "--window-size=1280x860"

// TestMainWindowSizeMatchesTheNativeShell 把上面那个期望值对回原生壳的出处。
//
// 这一格与前一格是一对：前一格问「接线用的是 mainWinSizeFlag」，这一格问「那个值还等于壳的尺寸」。
// 只有前者的话，1280x860 那两个数字会被当成永远成立的常数。
func TestMainWindowSizeMatchesTheNativeShell(t *testing.T) {
	want := fmt.Sprintf("--window-size=%dx%d", windowWidth, windowHeight)
	if mainWinSizeFlag != want {
		t.Errorf("主界面 app 窗的尺寸与原生壳分叉了：期望 %q，判据里写的是 %q（两张脸轮换出现时不该有两种宽度）", want, mainWinSizeFlag)
	}
}

// TestOpenMainReusesOneMainWindow 连点三次「打开主界面」是一扇窗，不是三扇。
//
// 这一格唯一的作用是钉「走没走管理器」：接线如果图省事直接 tray.MainCommand + env.spawn，
// 每一次点击都会起一整个浏览器进程，而**屏幕上看不出来**（三次点击本来就是三次开窗），
// 只有任务管理器里那三行 msedge 说明发生过什么。所以判据是 spawn 次数，不是命令行内容。
func TestOpenMainReusesOneMainWindow(t *testing.T) {
	fx := newFixture(t)
	fx.start(t, nil, nil)
	for i := 0; i < 3; i++ {
		if err := fx.deps.Actions.OpenMain("http://127.0.0.1:8446"); err != nil {
			t.Fatalf("第 %d 次打开主界面失败：%v", i+1, err)
		}
	}
	lines := fx.book.lines()
	if len(lines) != 1 {
		t.Fatalf("三次点击起了 %d 个主界面进程：%v", len(lines), lines)
	}
	if n := len(fx.fgPids); n != 2 {
		t.Errorf("后两次该把那一扇带到前台，调了 %d 次（pids=%v）", n, fx.fgPids)
	}
}

// TestOpenMainWithoutBrowserFallsBackToDefault 找不到浏览器时，「打开主界面」那一次点击
// 得到的是系统默认打开方式，不是一个空白窗口、也不是静默。
//
// 这一格从 2026-10-07 起有了实际内容 —— 主界面改走 app 模式窗之后，「本机没有 Edge/Chrome」
// 是那张窗唯一摸不到的形状；少了这条退路，没装那两个浏览器的机器上菜单那一行就只剩一句报错，
// 而屏幕上明明写着它能打开界面。
func TestOpenMainWithoutBrowserFallsBackToDefault(t *testing.T) {
	fx := newFixture(t)
	fx.env.finder = func() tray.BrowserFinder { return noBrowserOnDisk() }
	fx.start(t, nil, nil)
	// 主界面不依赖这次查找（走系统默认打开方式）。
	if err := fx.deps.Actions.OpenMain("http://x"); err != nil {
		t.Errorf("找不到浏览器不该让「打开主界面」报错：%v", err)
	}
	var opened []string
	for _, l := range fx.book.lines() {
		if strings.HasPrefix(l, "rundll32.exe |") {
			opened = append(opened, l)
		}
	}
	if len(opened) != 1 || !strings.HasSuffix(opened[0], "http://x") {
		t.Errorf("没有可记账的浏览器时该起一条默认打开方式命令并带上地址，得到 %v", opened)
	}
	for _, l := range fx.book.lines() {
		if strings.Contains(l, "tray-profile-main") {
			t.Errorf("本机没有浏览器，那条 app 窗命令行不该被执行：%q", l)
		}
	}
}

// ── 小工具 ─────────────────────────────────────────────────────────
func bools(bs []bool) []string {
	out := make([]string, 0, len(bs))
	for _, b := range bs {
		out = append(out, map[bool]string{true: "true", false: "false"}[b])
	}
	return out
}
