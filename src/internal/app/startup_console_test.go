package app

import (
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"
)

// 「双击起来、启动失败、黑窗一闪就没」这一族的可测部分。
//
// 为什么判据要收成一张表（consolePauseEnv）而不是直接在 holdFailedConsole 里调系统：
// 这一段代码只在「真的双击 + 真的启动失败」那一格里跑，而 `go test` 既没有控制台，
// 也绝不能等一次按键（表现是测试卡住，CI 上是超时）。所以四个入口都能换，闸门本身
// 用真值表钉，接线用静态围栏钉。
//
// 实测前提记在 startup_console.go 顶上：那条失败路径原本只活 77ms，日志一字不差地打完了
// 却没人看得见。

type pauseRecorder struct {
	ours, console bool
	waitErr       error
	lines         []string
	waits         int
	slept         []time.Duration
}

func (r *pauseRecorder) env() consolePauseEnv {
	return consolePauseEnv{
		consoleOurs:    func() bool { return r.ours },
		stdinIsConsole: func() bool { return r.console },
		waitForEnter: func() error {
			r.waits++
			return r.waitErr
		},
		sleep: func(d time.Duration) { r.slept = append(r.slept, d) },
		log:   func(s string) { r.lines = append(r.lines, s) },
	}
}

// TestShouldHoldConsoleNeedsAllFour 闸门真值表：四条成立条件各断一次都必须不再留窗。
//
// 四条里最容易被当成冗余的是 stdinIsConsole —— 它挡住的是整族脚本与 e2e：它们用新控制台
// 拉起进程、把 stdout 收进日志文件，形状与双击几乎一样（控制台确实只归我们），区别只在
// 没有人能按键。少了那一条，探针里「启动失败」那一格就从 77ms 变成永久等待。
//
// 第一条真值从 #82 起读的是 wantsFace（这一趟是不是来要界面，判据在 desktop_flags.go 的
// faceWanted）而不是 windowOn。这张表**判不出**上游递错——它只吃四个 bool ——所以那条
// 接线交给 TestFaceWantedIsReadFromOnePlace 与真机那一跑（drive82.py）；这一格留着的作用是
// 「四条缺一就不留」这条形状本身不许松。
func TestShouldHoldConsoleNeedsAllFour(t *testing.T) {
	if !shouldHoldConsole(true, true, true, true) {
		t.Error("四条都成立时不留窗口：双击失败的人什么也看不见")
	}
	for _, c := range [][4]bool{
		{false, true, true, true}, // 无头的服务与登录项：本来就不该往桌面上放东西
		{true, false, true, true}, // 命令行上带了参数：那是自己敲命令的人
		{true, true, false, true}, // 继承的是用户自己的终端：不许卡住别人的 shell
		{true, true, true, false}, // stdin 被重定向：没人能按键，等了也是白等
	} {
		if shouldHoldConsole(c[0], c[1], c[2], c[3]) {
			t.Errorf("缺一条件 %+v 仍然留窗", c)
		}
	}
}

// TestHoldFailedConsoleSpeaksThenWaits 成立那一路要留下一句话并且真的等一次回车。
func TestHoldFailedConsoleSpeaksThenWaits(t *testing.T) {
	rec := &pauseRecorder{ours: true, console: true}
	holdFailedConsole(rec.env(), true, true)
	if rec.waits != 1 {
		t.Fatalf("等回车跑了 %d 次（应为 1）", rec.waits)
	}
	if len(rec.lines) != 1 || !strings.Contains(rec.lines[0], "按回车") {
		t.Fatalf("给用户的那句话没了或不对：%+v", rec.lines)
	}
	// 读得进来就**不许**再走定时那一路：两条留住窗口的手段是「等人按键」与「没人按键时
	// 兜一段时间」，同时生效的话，一个还在读的手会被 15 秒后突然关掉的窗口打断。
	if len(rec.slept) != 0 {
		t.Errorf("键盘读得进来却还是定时留窗了：%+v", rec.slept)
	}
}

// TestHoldFailedConsoleStaysSilentWhenGated 四条不成立时：不开口、更不等待。
//
// 「不开口」与「不等待」要分开数：只数 waits 的话，把那句话提到守卫之前（对谁都喊一嗓子
// 「按回车」然后立刻走掉）在测试里照样绿，而真机上用户看到一句没有下文的话。
func TestHoldFailedConsoleStaysSilentWhenGated(t *testing.T) {
	for _, c := range [][2]bool{{false, true}, {true, false}} {
		for _, oc := range [][2]bool{{false, false}, {false, true}, {true, false}} {
			rec := &pauseRecorder{ours: oc[0], console: oc[1]}
			holdFailedConsole(rec.env(), c[0], c[1])
			if rec.waits != 0 || len(rec.lines) != 0 {
				t.Errorf("wantsFace=%v bare=%v consoleOurs=%v stdin=%v 却开口 %d 句、等待 %d 次",
					c[0], c[1], oc[0], oc[1], len(rec.lines), rec.waits)
			}
		}
	}
}

// TestReadFailureStillLeavesTheOriginalExitCode 等回车读不进来不能变成第二次失败。
//
// holdFailedConsole 没有返回值，退出码由调用方交出，所以这条只能在「会不会多喊一句
// 像是失败的话」上判：读失败要变成一条说明，而不是让进程在退出前又打一段栈。
func TestReadFailureStillLeavesTheOriginalExitCode(t *testing.T) {
	rec := &pauseRecorder{ours: true, console: true, waitErr: errors.New("读stdin失败: pipe closed")}
	holdFailedConsole(rec.env(), true, true)
	if rec.waits != 1 {
		t.Fatalf("等待没跑：waits=%d", rec.waits)
	}
	if len(rec.lines) != 2 || !strings.Contains(rec.lines[1], "不影响退出码") {
		t.Fatalf("读失败没有落到一句说明上：%+v", rec.lines)
	}
	// 读不进来时必须改走「定时兜一会儿」那一路 —— 真机 A 组实测过这一格：一个「是字符设备、
	// 一读就错」的 stdin 句柄会让等回车当场失效，不兜的话黑窗又回到一闪就没（缺陷原样复发）。
	if len(rec.slept) != 1 || rec.slept[0] != holdWithoutKeyboard {
		t.Errorf("读失败后没有兜住窗口，slept=%+v（应为一条 %v）", rec.slept, holdWithoutKeyboard)
	}
	if !strings.Contains(rec.lines[1], "接不到键盘") {
		t.Errorf("兜住的那句话没说明「为什么按回车没用」：%q", rec.lines[1])
	}
}

// TestKeyboardFallbackDoesNotFireOnASuccessfulWait 读得进来时不许再叠一次定时留窗。
func TestKeyboardFallbackDoesNotFireOnASuccessfulWait(t *testing.T) {
	rec := &pauseRecorder{ours: true, console: true}
	holdFailedConsole(rec.env(), true, true)
	if len(rec.slept) != 0 {
		t.Errorf("键盘读得进来还是定时留窗：%+v（用户正按着回车，窗口不该自己关掉）", rec.slept)
	}
	if len(rec.lines) != 1 {
		t.Errorf("读得进来时多喊了一句：%+v", rec.lines)
	}
}

func collapseWS(s string) string { return strings.Join(strings.Fields(s), "") }

// TestFailStartupPinsHoldOnEveryStartupFailure 三条启动失败路径必须走同一句收尾。
//
// 这是「分层修法每层都要有自己的判据」在这一族上的样子：光测 holdFailedConsole 的闸门
// 证不了它在失败路径上被调用过，而只少接一处（比如只接 Bind 失败那条）的表现是
// 「端口被占用时依旧一闪就没」—— 那恰好是双击最常见的一种失败。
//
// 反向对照也留在这一格里：failStartup 函数体里把 holdFailedConsole 整句删掉照样编译、
// 上面的闸门测试照样绿，所以判据必须钉到那一句本身，并且钉成紧邻的两行（中间只许注释）。
func TestFailStartupPinsHoldOnEveryStartupFailure(t *testing.T) {
	implCode := codeOf(t, "impl.go")
	impl := collapseWS(implCode)
	// 这里不能用同族的 funcBody：它按行首的 `func 名字(` 定位，而 runServe 与 failStartup
	// 都是方法，打印出来是 `func (s *serverApp) runServe(`。判据找不到函数必须当场红，
	// 不许在空集上恒真。
	body := collapseWS(methodBody(t, implCode, "runServe"))
	if n := strings.Count(body, "s.failStartup(err,wantsFace,bare)"); n != 3 {
		t.Errorf("runServe 里 failStartup 被调用 %d 次（应为 3：抢锁、装配、监听）", n)
	}
	// 反向的那半边要按函数体判，不能按整份文件判：Run 里那两处开关解析失败仍然自己打日志
	// 就 return 1 —— 它们要求命令行上写过参数，于是永远不是双击那一种，够不着这条判据。
	if strings.Contains(body, `Errorf("启动失败:%v",err)`) {
		t.Error("runServe 还留着自己打日志就 return 1 的那一条：它绕过了留窗口这一步")
	}
	if !strings.Contains(impl, "bare:=len(args)==0") {
		t.Error("bare 不再是摘掉开关之后那份 args 的长度：两条判据会从中间分叉")
	}
	self := collapseWS(codeOf(t, "startup_console.go"))
	failBody := collapseWS(methodBody(t, codeOf(t, "startup_console.go"), "failStartup"))
	ask := strings.Index(failBody, `common.LogOf("Server").Errorf("启动失败:%v",err)`)
	do := strings.Index(failBody, "holdFailedConsole(defaultConsolePauseEnv(),wantsFace,bare)")
	if ask < 0 || do < 0 {
		t.Fatalf("failStartup 本体形状变了：说原因=%d 留窗口=%d", ask, do)
	}
	if ask > do {
		t.Errorf("留窗口排在了说原因之前（%d/%d）：用户读到的是「按回车」，而原因还没打出来", ask, do)
	}
	if !strings.Contains(failBody, "return1") {
		t.Error("failStartup 没交出退出码 1")
	}
	if !strings.Contains(self, "consoleOurs:tray.ConsoleIsOwn") ||
		!strings.Contains(self, "stdinIsConsole:stdinIsConsole") ||
		!strings.Contains(self, "waitForEnter:waitForEnter") ||
		!strings.Contains(self, "sleep:time.Sleep") ||
		!strings.Contains(self, "log:serverInfoLine") {
		t.Error("默认口没全指向真实现：这一段在测试里永远走假口，填错了没人会知道")
	}
	// 读不进来那一路的接线也要钉到语句上：只测 holdFailedConsole（假口给的是「一读就错」）
	// 证不了默认口真的会睡 —— `sleep` 那一格填成 `func(time.Duration) {}` 照样编译、
	// 照样过全部包测试，而真机 A 组（键盘句柄一读就错那一格）表现回退成一闪就没。
	hold := collapseWS(funcBody(t, codeOf(t, "startup_console.go"), "holdFailedConsole"))
	if !strings.Contains(hold, "e.sleep(holdWithoutKeyboard)") {
		t.Error("holdFailedConsole 没走 e.sleep(holdWithoutKeyboard)：兜住窗口那一步只活在测试里")
	}
	if !strings.Contains(self, "constholdWithoutKeyboard=15*time.Second") {
		t.Error("兜底时长不再是 15 秒：请连同真机那一格（drive52 A 组）一起改")
	}
}

// TestConsoleIsOwnExportedOnEveryPlatform 桩与实现必须同名同形。
//
// 两个文件被互斥标签隔开，任何一次构建只编到一份：非 Windows 侧少一个 ConsoleIsOwn 时，
// app 包在那台机器上编译不过，而本机 go test 是全绿的。这里按名字点名两份文件，
// 与同族那条「桩与实现导出口同源」的围栏同一个理由。
func TestConsoleIsOwnExportedOnEveryPlatform(t *testing.T) {
	winCode := codeOf(t, "../tray/console_windows.go")
	windows := collapseWS(winCode)
	other := collapseWS(codeOf(t, "../tray/tray_other.go"))
	if !strings.Contains(windows, "funcConsoleIsOwn()bool{") {
		t.Error("console_windows.go 没有导出的 ConsoleIsOwn() bool")
	}
	if !strings.Contains(other, "funcConsoleIsOwn()bool{") {
		t.Error("tray_other.go 没有 ConsoleIsOwn 的桩：非 Windows 构建会在 app 包红")
	}
	// 收成一份：HideConsole 不许自己再问一遍名单，否则「藏的时候认为归我们、
	// 留的时候认为不归我们」是改一处漏一处就能得到的状态。
	hide := collapseWS(funcBody(t, winCode, "HideConsole"))
	if !strings.Contains(hide, "if!ConsoleIsOwn()") {
		t.Error("HideConsole 不再复用 ConsoleIsOwn：两张黑窗判据分叉了")
	}
	if strings.Contains(hide, "consoleProcessIDs()") {
		t.Error("HideConsole 里自己读了一遍 PID 名单：那份判据应当只有 ConsoleIsOwn 一处")
	}
}

// methodBody 取 codeOf 打印结果里那一个**方法**的体（同族的 funcBody 只认顶层函数）。
//
// 定位串里带接收者，所以改名、改接收者都会红；收尾仍按行首的 `}` 判 —— go/printer 打出来
// 的顶层闭合括号一律不缩进，函数体内嵌套的那些都带缩进。
func methodBody(t *testing.T, src, name string) string {
	t.Helper()
	i := strings.Index(src, "func (s *serverApp) "+name+"(")
	if i < 0 {
		t.Fatalf("找不到方法 %s（接线换了名字，判据要一起改）", name)
	}
	body := src[i:]
	j := strings.Index(body, "\n}")
	if j < 0 {
		t.Fatalf("%s 认不出收尾", name)
	}
	return body[:j]
}

// TestHoldFailedConsoleWordingNamesTheCause 那句话说的是「上面几行是原因」+ 怎么关掉窗口。
//
// 这句话本身不是判据，但删掉它的变异体要让上面那条静默测试红：两格合起来才既钉住接线、
// 又钉住接线上传递的内容。
func TestHoldFailedConsoleWordingNamesTheCause(t *testing.T) {
	rec := &pauseRecorder{ours: true, console: true}
	holdFailedConsole(rec.env(), true, true)
	if len(rec.lines) != 1 {
		t.Fatalf("句数变了：%+v", rec.lines)
	}
	if !strings.Contains(rec.lines[0], "上面几行") || !strings.Contains(rec.lines[0], "按回车") {
		t.Errorf("那句话没同时说清「原因在上面」与「怎么关掉」：%q", rec.lines[0])
	}
}

// TestWaitForEnterReportsFailedReadButNotASignal 真等按键那两句必须分得清「读不进来」与「按过了」。
//
// 两条分支在真机上的后果完全相反：读不进来（A 组实测：字符设备一读就报 handle is invalid）要
// 让调用方去走 15 秒兜底，而 Ctrl+C / 关窗口是「用户已经看见了」，不该再多兜 15 秒。
// 麻烦在于这个区分**只在带控制台的真机上看得见** —— 包测试里 os.Stdin 不是控制台，
// 读一句立刻 EOF，所以两条分支在测试二进制里长得一模一样。因此只能静态钉到语句本身，
// 并且钉成「谁带着错误返回」：把读失败那一路也 return nil（看着最像「反正都是要退」）
// 编译过、全部包测试绿，而真机上那句兜底说明与 15 秒一起消失，缺陷原样复发。
func TestWaitForEnterReportsFailedReadButNotASignal(t *testing.T) {
	body := funcBody(t, codeOf(t, "startup_console.go"), "waitForEnter")
	collapsed := strings.Join(strings.Fields(body), "")
	// 两条 case 各钉「整条语句」（含它冒号后的那一句）：只数片段的话，「两条分支互换返回」
	// 这种坏法仍然保留 `case err := <-seen:` 与 `return err` 两个片段各自在场，照样绿。
	if !strings.Contains(collapsed, "caseerr:=<-seen:returnerr") {
		t.Error(`读那一条 case 不再带着读的结果返回（要见到 ` + "`case err := <-seen:`" + `紧跟` + "`return err`" + `）：15 秒兜底从此永远不会触发`)
	}
	if !strings.Contains(collapsed, "case<-stop:returnnil") {
		t.Error("信号那一路不再算「已经看见了」：Ctrl+C 关掉窗口的人会再被按住 15 秒")
	}
	// 反向对照的边界：把两条 case 的返回整个换面（读→nil、信号→err）同样编译、同样全部包测试绿，
	// 上面两条按整条语句判，此时都会红 —— 不需要额外的顺序判据。
}

// TestWaitForEnterIsNotTheUntaggedPath 真等按键那一句必须只活在有控制台的平台上被调到。
//
// waitForEnter 自己在本机可以安全调用（stdin 不是控制台时立刻 EOF），所以这里只钉住
// 「默认口指过去」这一点，其余交给真机复验（scratch/wailsdep/drive8.py）。
func TestWaitForEnterIsNotTheUntaggedPath(t *testing.T) {
	body := funcBody(t, codeOf(t, "startup_console.go"), "defaultConsolePauseEnv")
	re := regexp.MustCompile(`waitForEnter:\s+waitForEnter\b`)
	if !re.MatchString(body) {
		t.Error(`默认口的 waitForEnter 不再指向 waitForEnter`)
	}
	if strings.Contains(body, "func(") {
		t.Error("默认口里出现了字面闭包：那种写法在两条判据上都与真实现长得一样")
	}
}
