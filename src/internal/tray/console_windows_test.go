//go:build windows

package tray

// 控制台那一扇窗口的两条围栏。
//
// 为什么不写成行为测试：HideConsole 动的是**当前进程**的控制台。在 `go test` 里调它，
// 要么把开发机那个终端窗口藏掉（跑测试的人亲眼看着自己的窗口消失），要么把 CI 的 stdout
// 一起弄没（Windows 上 ShowWindow 对重定向的句柄仍然会动宿主窗口）。所以这一侧只能钉形状：
// 判据全是「哪一行在哪个函数里、按什么顺序」，一次字符串比对就够，且改代码必撞。
//
// 另一层理由记在 Deps.OnReady 的注释里：藏窗口是不可逆动作里最像可逆的那个 ——
// 图标没挂上就把窗口藏了，用户得到的是一个既没图标也没输出的服务进程。

import (
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"strings"
	"testing"
)

// codeTextOf 交出剥掉注释的代码文本。判据要读的是语句，而这一族每一条「不要那样做」
// 都在邻近的注释里被解释过一遍（console_windows.go 的函数文档就写着 FreeConsole 三个字）。
func codeTextOf(t *testing.T, path string) string {
	t.Helper()
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 %s 失败：%v", path, err)
	}
	f, err := parser.ParseFile(token.NewFileSet(), path, src, 0)
	if err != nil {
		t.Fatalf("解析 %s 失败：%v", path, err)
	}
	f.Comments = nil
	var sb strings.Builder
	if err := printer.Fprint(&sb, token.NewFileSet(), f); err != nil {
		t.Fatalf("打印 %s 失败：%v", path, err)
	}
	return sb.String()
}

// TestConsoleProcessIDsNeverProbesWithNil 钉住 GetConsoleProcessList 的调用形状。
//
// 「先传 (nil, 0) 问长度、再分配、再问一次」是 Win32 里最常见的那条惯例（GetUserName、
// ConvertStringSecurityDescriptor...都这样），照抄到这里恰好是错的：这个 API 对空数组
// 直接失败并返回 0，于是名单恒为空 ⇒ 闸门恒判「不是我们的控制台」⇒ 黑窗永远留着，
// 而**没有任何一条在开发机上跑的测试会红**（HideConsole 不参与包测试）。
// 所以这里点名列调用那一句，并要它带上缓冲本身。
//
// 同一格里再钉「读到 0 个按失败算」：把 `n <= 0` 写成 `n < 0` 会让失败路径走进「名单为空」，
// 而 consoleIsOwn 对空名单回假 —— 两条防线叠着放才分不清是谁在守，故两条都要在。
func TestConsoleProcessIDsNeverProbesWithNil(t *testing.T) {
	code := codeTextOf(t, "winapi_windows.go")
	var stmt string
	for _, ln := range strings.Split(code, "\n") {
		if strings.Contains(ln, "procGetConsolePIDList.Call(") {
			stmt = strings.TrimSpace(ln)
			break
		}
	}
	if stmt == "" {
		t.Fatal("找不到 GetConsoleProcessList 的调用点：这条围栏在空集上恒真")
	}
	if !strings.Contains(stmt, "unsafe.Pointer(&buf[0])") {
		t.Errorf("名单调用没带缓冲（%s）：传 NULL 会让它恒返回 0，闸门就此变成常关", stmt)
	}
	if strings.Contains(stmt, "Call(0,") || strings.Contains(stmt, "Call(0)") {
		t.Errorf("名单调用改成了「先探长度」那条例程（%s）：这个 API 对空数组是失败，不是给长度", stmt)
	}
	if !strings.Contains(code, "if n <= 0 {") {
		t.Error("读到 0 个 PID 没有按失败处理：把 API 失败当成了「只有我们一个」")
	}
}
// TestConsoleHiddenOnlyAfterTheIconIsUp 钉住那句承诺：藏控制台只发生在图标真的挂上之后。
//
// 把 OnReady 提到挂图标之前也能编译、也过不了任何端到端测试 —— 只有在没有桌面会话的
// 机器上（服务会话、断开的远程桌面）才暴露：shell 拒绝登记图标，而控制台已经藏了。
//
// 换掉 Win32 那一层之后，这一格里「图标挂上了」的证据从 NIM_ADD 的返回值变成了两件事：
// 一是 onReady 里 SetIcon 排在 OnReady 之前（库真的把图标递进 shell 了），
// 二是 Run 那个等待上限的分支 —— 库把初始化失败咽进 stdlib log 且不回执，
// 于是「没来」就是唯一的可见证据，而那一侧**必须**不动 OnReady（它一被调用，宿主就把窗口藏了）。
// 两条都是形状判据：在 `go test` 里真起托盘会把跑测试的人的图标挂上去。
func TestConsoleHiddenOnlyAfterTheIconIsUp(t *testing.T) {
	shell := codeTextOf(t, "tray_fyne_windows.go")
	body := trayFuncBody(t, shell, "(t *fyneTray) onReady")
	setIcon := strings.Index(body, "systray.SetIcon(t.icons[iconSlotNormal])")
	apply := strings.Index(body, "t.apply(t.deps.snapshotOrZero())")
	guard := strings.Index(body, "if t.deps.OnReady != nil {")
	call := strings.Index(body, "t.deps.OnReady()")
	ready := strings.Index(body, "close(t.ready)")
	if setIcon < 0 || apply < 0 || guard < 0 || call < 0 || ready < 0 {
		t.Fatalf("接线形状变了：图标=%d 首张菜单=%d 守卫=%d 调用=%d 放行=%d", setIcon, apply, guard, call, ready)
	}
	if !(setIcon < guard && guard < call) {
		t.Errorf("OnReady 不再排在 SetIcon 之后（%d/%d）：控制台会在图标挂不上时也被藏掉", setIcon, guard)
	}
	// 菜单也要排在藏窗口之前：反过来的现场是「黑窗没了，右键只有一张空菜单」。
	if !(apply < guard) {
		t.Errorf("第一张菜单排在 OnReady 之后（%d/%d）：宿主藏窗口时屏幕上还没有菜单", apply, guard)
	}
	// 放行循环（close(t.ready)）在通知宿主之后：顺序倒了的话，OnReady 里出错会先把
	// Run 推进轮询循环，宿主那一侧的失败就没人收了。
	if !(call < ready) {
		t.Errorf("close(t.ready) 抢在了 OnReady 之前（%d/%d）", call, ready)
	}
	// 全文件只许这一处调用：多一处就多一条不经过图标的路径。
	if n := strings.Count(shell, "t.deps.OnReady()"); n != 1 {
		t.Errorf("OnReady 的调用点有 %d 处（应为 1）：挂图标之外的那条路也会把窗口藏掉", n)
	}

	// 等不到回执那一格：要停循环、要报错，而且不许碰到 OnReady。
	run := trayFuncBody(t, shell, "Run")
	at := strings.Index(run, "case <-time.After(trayReadyWait):")
	if at < 0 {
		t.Fatal("找不到等待上限那个分支：库把失败咽了，这一格就是「没挂上」的唯一判据")
	}
	branch := run[at:]
	if next := strings.Index(branch[len("case <-time.After(trayReadyWait):"):], "case "); next >= 0 {
		branch = branch[:len("case <-time.After(trayReadyWait):")+next]
	}
	if !strings.Contains(branch, "t.stop()") {
		t.Error("超时分支没有 stop()：等不到图标就把那个半死的循环留在系统里")
	}
	if !strings.Contains(branch, "return errors.New(") {
		t.Error("超时分支没有返回错误：宿主的日志里读不到「这次托盘没起来」")
	}
	if strings.Contains(branch, "OnReady") {
		t.Error("超时分支调了 OnReady：没挂上图标也把控制台藏掉了")
	}
	if strings.Contains(branch, "close(t.ready)") {
		t.Error("超时分支放行了 ready：Run 会当成就绪并开始轮询一张不存在的菜单")
	}
}

// TestHideConsoleOnlyHidesTheWindow 钉住 HideConsole 的承诺：只 ShowWindow(SW_HIDE)，
// 绝不 FreeConsole。
//
// FreeConsole 会一并断开 stdout/stderr：本项目的日志是「文件 + stdout 双写」，断开之后
// 文件仍在但排查时少一半线索，而且 e2e 是靠 stdout 取结果的。这一条写在函数文档里，
// 文档不算判据（注释怎么改都行），所以按代码判。
func TestHideConsoleOnlyHidesTheWindow(t *testing.T) {
	for _, path := range []string{"console_windows.go", "winapi_windows.go"} {
		code := codeTextOf(t, path)
		if strings.Contains(code, "FreeConsole") {
			t.Errorf("%s 的代码里出现了 FreeConsole：藏窗口不许把 stdout 一起断开", path)
		}
	}
	con := codeTextOf(t, "console_windows.go")
	for _, want := range []string{"showWindow(h, swHide)", "if h == 0 {", "if isWindowVisible(h) {"} {
		if !strings.Contains(con, want) {
			t.Errorf("HideConsole 少了 %s（没有控制台时它必须是「没什么可藏的」，不是报错）", want)
		}
	}
	// 归谁那句必须排在动手**之前**：先藏了再问名单，用户的终端已经消失了，问出来也还不回去。
	//
	// #52 之后那道闸门住在 ConsoleIsOwn 里（同一个问题有两个动作要用：藏起来、以及启动
	// 失败时反过来留住），所以按**函数体**判两遍，而不是按整份文件的先后判一遍 —— 文件级的
	// 先后会被「把 ConsoleIsOwn 挪到 HideConsole 后面」这种无害的重排打断，也不会挡住
	// 「HideConsole 自己又读了一遍名单」那种分叉。
	hide := trayFuncBody(t, con, "HideConsole")
	own := trayFuncBody(t, con, "ConsoleIsOwn")
	guard := strings.Index(hide, "if !ConsoleIsOwn() {")
	do := strings.Index(hide, "showWindow(h, swHide)")
	if guard < 0 || do < 0 {
		t.Fatalf("HideConsole 的形状认不出：闸门=%d 动手=%d", guard, do)
	}
	if guard > do {
		t.Errorf("闸门排在 ShowWindow 之后（%d/%d）：先藏再说，藏错的代价收不回来", guard, do)
	}
	if strings.Contains(hide, "consoleProcessIDs()") {
		t.Error("HideConsole 里自己读了一遍 PID 名单：那份判据应当只有 ConsoleIsOwn 一处")
	}
	// 闸门里面那三句一个都不能少：读名单、读不到就不动、名单里还有别人就不动。
	ask := strings.Index(own, "ids, ok := consoleProcessIDs()")
	if ask < 0 {
		t.Fatalf("ConsoleIsOwn 里没有读名单那一句（%d）", ask)
	}
	if strings.Index(own, "if !ok {") < 0 {
		t.Error("ConsoleIsOwn 没把「名单读不到」按不归我们处理：猜的时候该朝保守那边猜")
	}
	if !strings.Contains(own, "consoleIsOwn(uint32(os.Getpid()), ids)") {
		t.Error("ConsoleIsOwn 没问纯函数 consoleIsOwn：判据在别处又抄了一遍")
	}
	// 判归谁的函数**一处都不许动手**，不是「读名单之后不动手」：台账 J9 那一格把 showWindow
	// 插在 ConsoleIsOwn 读名单**之前**，旧判据（只查 ask 之后）照样绿，而后果是「还没问就把
	// 窗口藏了」—— 藏错了没有撤销这一步。整句按整个函数体判。
	if strings.Contains(own, "showWindow(") {
		t.Error("ConsoleIsOwn 里出现了 showWindow：判归谁的函数不许动手")
	}
	// 读不到名单时同样不动：那句 `if !ok {` 就是「猜的时候就别猜」，上面已经按体判过一遍。
	// ShowWindow 的返回值是窗口**之前**的可见性，不是成功码 —— 拿它当错误码会让
	// 第二次隐藏看起来失败了，这是 Win32 里最经典的一处误读，故用真凭据复查。
	if strings.Contains(con, "if !showWindow(") {
		t.Error("把 ShowWindow 的返回值当成成功与否了：已隐藏的窗口会返回 FALSE")
	}
}

// trayFuncBody 取剥完注释的代码文本里那一个顶层函数的体（按行首的 `}` 收尾）。
//
// 为什么要按体切：同一份文件里现在有两个函数在回答同一个问题（判归谁 / 照着判断动手），
// 整份文件的先后顺序判不出「谁调用谁」，而那条顺序才是这条围栏真正要守的东西。
func trayFuncBody(t *testing.T, src, name string) string {
	t.Helper()
	i := strings.Index(src, "func "+name+"(")
	if i < 0 {
		t.Fatalf("找不到函数 %s（接线换了名字，判据要一起改）", name)
	}
	body := src[i:]
	j := strings.Index(body, "\n}")
	if j < 0 {
		t.Fatalf("%s 认不出收尾", name)
	}
	return body[:j]
}
