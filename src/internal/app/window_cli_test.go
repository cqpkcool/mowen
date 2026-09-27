package app

// --window 接线的用例（组合根这一侧）。
//
// 形状照 tray_cli_test.go：整族跑在 windowEnv 那两个假口上，因为真开窗动的是操作系统状态
// （一个 WebView2 窗口、一条登录项写入），而默认构建里那两句压根是桩。这里钉的是**接线**：
// 地址是不是真监听那个、菜单现值是不是与托盘同源、开不出窗口时会不会连累服务、
// 停止信号有没有既关掉窗口又留在队列里。窗口自己长什么样、那三行菜单说什么，
// 在 desktop 与 tray 两个包里另有纯函数用例。

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/autostart"
	"github.com/mowen/mowen-go/src/internal/desktop"
	"github.com/mowen/mowen-go/src/internal/tray"
)

// ── 假口与夹具 ──────────────────────────────────────────────────────

type fakeShell struct {
	mu    sync.Mutex
	specs []desktop.Spec
	quitN int
	hideN int
	errOf func(desktop.Spec) error
	hideE error
	// openUrls 记的是「降级时把哪个地址交给了默认浏览器」。真实现会**真的起一个浏览器进程**，
	// 所以这一族与 hide 一样只能跑在计数器上（口径同上一族的硬规矩：测试不许弹真浏览器）。
	openUrls []string
	openE    error
}

func (f *fakeShell) run(spec desktop.Spec) error {
	f.mu.Lock()
	f.specs = append(f.specs, spec)
	errOf := f.errOf
	f.mu.Unlock()
	if errOf != nil {
		return errOf(spec)
	}
	return nil
}

func (f *fakeShell) quit() {
	f.mu.Lock()
	f.quitN++
	f.mu.Unlock()
}

// hide 冒充「把控制台那张黑窗收掉」。它计的是次数，而次数只在回执那一刻才该增加 ——
// 真调 tray.HideConsole 会把跑测试的人的终端窗口弄没（口径同 tray 包那两条静态围栏）。
func (f *fakeShell) hide() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hideN++
	return f.hideE
}

func (f *fakeShell) hidden() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hideN
}

func (f *fakeShell) snapshot() (specs []desktop.Spec, quitN int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]desktop.Spec(nil), f.specs...), f.quitN
}

// open 冒充「把地址交给系统默认浏览器」。真调那一句会在跑测试的人的机器上弹出一扇浏览器。
func (f *fakeShell) open(url string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openUrls = append(f.openUrls, url)
	return f.openE
}

func (f *fakeShell) browserCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.openUrls...)
}

func windowFixture() (windowEnv, *fakeShell) {
	sh := &fakeShell{}
	return windowEnv{run: sh.run, quit: sh.quit, hide: sh.hide, open: sh.open}, sh
}

func readyAuto() *fakeAuto {
	return &fakeAuto{v: autostart.Verdict{
		Platform: "windows", Supported: true, Registered: true, Matches: true,
		CanEnable: true, CanDisable: true, Port: 8446, RootDir: `D:\.mowen`,
		Location: `HKCU\...\Run`, Summary: "已登记",
	}}
}

func windowOpts(auto autostartFace) windowOptions {
	return windowOptions{
		URL:         "http://127.0.0.1:8446",
		HideOnClose: true,
		Auto:        auto,
		Status:      func() (bool, string) { return true, "http://127.0.0.1:8446" },
	}
}

// ── 开关本身 ────────────────────────────────────────────────────────

func TestWindowRequestParsing(t *testing.T) {
	for _, tc := range []struct {
		name     string
		args     []string
		wantOn   bool
		wantRest []string
		wantErr  string
	}{
		{"没给", []string{"--port=9000"}, false, []string{"--port=9000"}, ""},
		{"只给开关", []string{"--window"}, true, []string{}, ""},
		{"显式要窗口", []string{"--window=true", "--port=9"}, true, []string{"--port=9"}, ""},
		{"命令行推翻登录项里的 --window", []string{"--window=false"}, false, []string{}, ""},
		{"两个开关都给", []string{"--tray", "--window", "--port=9"}, true, []string{"--tray", "--port=9"}, ""},
		{"取值不是布尔", []string{"--window=maybe"}, false, nil, "只能是 true 或 false"},
	} {
		on, rest, err := windowRequest(tc.args)
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("%s：expected err %q, got %v", tc.name, tc.wantErr, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s：unexpected error %v", tc.name, err)
		}
		if on != tc.wantOn {
			t.Errorf("%s：on=%v", tc.name, on)
		}
		if strings.Join(rest, ",") != strings.Join(tc.wantRest, ",") {
			t.Errorf("%s：rest=%v want %v", tc.name, rest, tc.wantRest)
		}
	}
}

// TestDesktopSwitchesShareOneParser --tray 与 --window 必须是同一套开关语法。
//
// 两份解析器会从中间分叉：哪天给其中一个加了 --window=panel 这种取值，另一个仍只认真或假，
// 用户在命令行上学到的就是「看运气」。判据取**函数体**而不是整份文件：入口必须只剩一句转交，
// 谁把循环抄回自己那份，共用那条改动就不生效在这一族上 —— 而文件里另一处 "rest = make("
// 是共用解析器自己的，按文件比会把它也算成抄回去的那一份。
func TestDesktopSwitchesShareOneParser(t *testing.T) {
	src := map[string]string{"trayRequest": codeOf(t, "tray_cli.go"), "windowRequest": codeOf(t, "window_cli.go")}
	want := map[string]string{"trayRequest": "boolFlagRequest(args, trayFlag)", "windowRequest": "boolFlagRequest(args, windowFlag)"}
	for name, file := range src {
		body := funcBody(t, file, name)
		if !strings.Contains(body, want[name]) {
			t.Errorf("%s 不再转交共用解析器：%s", name, want[name])
		}
		if strings.Contains(body, "rest = make(") {
			t.Errorf("%s 自己重新起了一份循环：以后 boolFlagRequest 改了不生效在这里", name)
		}
	}
}

// funcBody 取 codeOf 打印结果里那一个顶层函数的体。
//
// 只按「行首的 }」收尾：go/printer 出来的顶层函数闭合括号一律不缩进，比数花括号可靠，
// 也不会因为函数里出现字符串字面量里的花括号而切错。
func funcBody(t *testing.T, src, name string) string {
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

// ── 递给壳的那份描述 ───────────────────────────────────────────────

func TestWindowSpecCarriesTheLiveAddress(t *testing.T) {
	spec := windowSpec(windowOpts(readyAuto()))
	if spec.URL != "http://127.0.0.1:8446" {
		t.Errorf("窗口地址不是那个真监听：%q", spec.URL)
	}
	if spec.Title == "" || spec.Width < 640 || spec.Height < 480 {
		t.Errorf("窗口形状不可用：%+v", spec)
	}
	// 壳自己会再校验一次（无壳构建的 Run 里也校验），接线错了必须在这里就红，
	// 而不是等到某天带上 -tags desktop 构建时才红 —— 那时红的是另一个人。
	if err := spec.Validate(); err != nil {
		t.Errorf("递给壳的描述自检没过，开窗那一刻才会报：%v", err)
	}
}

// TestWindowShipsFramelessAndCarriesTheCloseVerdict 递给壳的形状是无边框的那种，
// 而「关窗是藏起来还是退进程」由同一条 HideOnClose 递下去。
//
// 两格各有后果，而且都不是「报错」型的：
//   - Frameless 被翻回假：前端那条自绘标题条永远不画（它只认地址上的壳标记），于是
//     「自定义边框 + 三枚窗口钮」整族静默消失 —— 全仓没有第二处会红，因为两边都对得上，
//     只是没有一边在长东西。
//   - HideOnClose 递错：只 `--window` 不 `--tray` 的机器上点关闭钮是把窗口藏了、进程还在，
//     用户手里再没有任何把手（壳据此决定那枚钮投 hide 还是 quit，见 desktop.shellMarker）。
func TestWindowShipsFramelessAndCarriesTheCloseVerdict(t *testing.T) {
	o := windowOpts(readyAuto())
	if !windowSpec(o).Frameless {
		t.Error("递给壳的形状不是无边框：页面的自绘标题条因此不画，边框与三枚钮整族落空")
	}
	o.HideOnClose = true
	if !windowSpec(o).HideOnClose {
		t.Error("起了托盘却没把 HideOnClose 递下去：关窗会变成退整个服务")
	}
	o.HideOnClose = false
	if windowSpec(o).HideOnClose {
		t.Error("没有托盘也把 HideOnClose 递成真：窗口一关，用户手里一张脸都不剩")
	}
}

// TestWindowSpecPutsTheGeometryFileInTheDataRoot 窗口形状那本账落在数据根里。
//
// 两条各有后果：
//   - 不递（或递成临时目录）：每次开机都回到默认居中位，而这件事坏的时候没有任何一处报错；
//   - 数据根为空时拼出 `/desktop-window.json`：那份文件会落在**当前盘符的根**上 ——
//     多半写不进去（权限），而且下次换个目录启动就读不到了。宁可不记，也别记到一个
//     只有碰巧同 cwd 时才找得回的地方。
func TestWindowSpecPutsTheGeometryFileInTheDataRoot(t *testing.T) {
	o := windowOpts(readyAuto())
	o.RootDir = `D:\dev\.mowen`
	got := windowSpec(o).GeometryFile
	if want := desktop.GeometryFileOf(`D:\dev\.mowen`); got != want {
		t.Errorf("形状文件不在数据根里：%q want %q", got, want)
	}
	if !strings.HasPrefix(got, `D:\dev\.mowen`) || !strings.HasSuffix(got, "desktop-window.json") {
		t.Errorf("形状文件看着不像在数据根里：%q", got)
	}
	o.RootDir = ""
	if got := windowSpec(o).GeometryFile; got != "" {
		t.Errorf("没有数据根时递出了 %q：那一族应当整条不启用，而不是写到盘根", got)
	}
}

func TestWindowMenuRowReadsTheSameVerdictAsTray(t *testing.T) {
	auto := readyAuto()
	auto.v.Reason = "指向的是另一个 exe"
	auto.v.Matches = false
	auto.v.CanEnable = false
	spec := windowSpec(windowOpts(auto))

	st, err := spec.State()
	if err != nil {
		t.Fatalf("取现值失败：%v", err)
	}
	if !st.Serving || st.BaseURL != "http://127.0.0.1:8446" || st.Port != 8446 {
		t.Errorf("服务与宿主身份没接上：%+v", st)
	}
	if st.Autostart.Reason != auto.v.Reason || st.Autostart.Matches {
		t.Errorf("登录项现值不是同一份读数：%+v", st.Autostart)
	}
	// 不止传到结构体里就完事：窗口菜单上那一行说的正是这件事，而且与托盘同一句。
	wl, tl := "", ""
	for _, it := range desktop.MenuRows(st) {
		if it.ID == tray.IDAutostart {
			wl = it.Label
		}
	}
	for _, it := range tray.BuildMenu(st) {
		if it.ID == tray.IDAutostart {
			tl = it.Label
		}
	}
	if wl == "" || wl != tl {
		t.Errorf("两张脸说的话不一样：窗口=%q 托盘=%q", wl, tl)
	}
	if _, toggles := auto.snapshot(); len(toggles) != 0 {
		t.Errorf("只是取一次现值就写了登录项：%v", toggles)
	}
}

func TestWindowSetAutostartWritesThroughTheSameFace(t *testing.T) {
	auto := readyAuto()
	spec := windowSpec(windowOpts(auto))
	if spec.Actions.SetAutostart == nil {
		t.Fatal("没接 SetAutostart：那一行按下去不会有任何事")
	}
	if err := spec.Actions.SetAutostart(true); err != nil {
		t.Fatalf("写登录项失败：%v", err)
	}
	_, toggles := auto.snapshot()
	if len(toggles) != 1 || !toggles[0] {
		t.Errorf("没写到那一族唯一的写入口上：%v", toggles)
	}
	// 写失败必须交出去：壳那边据此弹原生错误框，静默回 nil 的意思是「勾打上了但注册表没动」。
	auto.togErr = errors.New("注册表被拒绝")
	if err := spec.Actions.SetAutostart(false); err == nil || !strings.Contains(err.Error(), "注册表被拒绝") {
		t.Errorf("写失败被吞掉了：%v", err)
	}
}

// TestWindowTitleIsTheInstalledAppName 窗口标题与 PWA 安装名必须同一句话。
//
// 装成应用的那次和开原生窗口的那次会在任务栏上各留一枚，名字分叉没有任何功能后果，
// 只有「这是同一个东西吗」的困惑 —— 所以它恰恰是最容易各改一处的地方。
func TestWindowTitleIsTheInstalledAppName(t *testing.T) {
	raw, err := os.ReadFile("../web/static/manifest.webmanifest")
	if err != nil {
		t.Fatalf("读 manifest 失败：%v", err)
	}
	var m struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("manifest 解析失败：%v", err)
	}
	if m.Name == "" {
		t.Fatal("manifest 里没有 name 这一项")
	}
	if windowTitle != m.Name {
		t.Errorf("窗口标题与安装名分叉了：窗口=%q 安装=%q", windowTitle, m.Name)
	}
}

// ── 开不出来时不连累服务 ───────────────────────────────────────────

func TestWindowFailureNeverStopsServing(t *testing.T) {
	for _, tc := range []struct {
		name        string
		errOf       func(desktop.Spec) error
		wantServing bool
	}{
		{"窗口正常收掉", nil, false},
		{"本次构建没带壳", func(desktop.Spec) error { return desktop.ErrUnsupported }, true},
		{"本机没有 WebView2 Runtime", func(desktop.Spec) error { return fmt.Errorf("包装过的：%w", desktop.ErrNoWebView2) }, true},
		{"壳半路坏了", func(desktop.Spec) error { return errors.New("CreateWindow 失败") }, true},
		// 接线错了（标题空、地址不对）也要留住服务：那句是 Run 进去第一件校验的事，
		// 无壳构建里桩同样会报，所以红的是测试而不是用户的命令行。
		{"接线本身错了", func(s desktop.Spec) error { s.Title = ""; return s.Validate() }, true},
	} {
		sh := &fakeShell{errOf: tc.errOf}
		env := windowEnv{run: sh.run, quit: sh.quit}
		sig := make(chan os.Signal, 1)
		if got := openWindow(env, windowOpts(readyAuto()), sig); got != tc.wantServing {
			t.Errorf("%s：keepServing=%v want %v", tc.name, got, tc.wantServing)
		}
	}
}

// TestWindowDegradationBranchesStayDistinct 三种「没有窗口」的说法各走各的分支。
//
// 判据用静态形状而不是抓日志，理由与托盘那一族同一条：日志异步落笔，单测里抓它要么靠 sleep、
// 要么靠 sync.Once 的 FlushLog（别的用例先跑过就永久失效）。并分支的两种后果各有其真实难查：
// 把「构建没带壳」说成 Warn，用户会去查自己是不是装坏了；把真故障说成 Info，
// 那条 CreateWindow 失败就永远进不了日志的注意范围。
func TestWindowDegradationBranchesStayDistinct(t *testing.T) {
	cli := codeOf(t, "window_cli.go")
	for _, want := range []string{
		"case errors.Is(err, desktop.ErrUnsupported):",
		"case errors.Is(err, desktop.ErrNoWebView2):",
		"default:",
	} {
		if !strings.Contains(cli, want) {
			t.Errorf("降级分支少了 %s（三种情况必须各说各的）", want)
		}
	}
	if strings.Contains(cli, "desktop.ErrUnsupported) || errors.Is(err, desktop.ErrNoWebView2") {
		t.Error("「构建没带壳」与「本机没有 Runtime」并成了同一条分支：前者是构建形状、后者要装组件")
	}
}

// ── 开不出窗口时屏幕上要说得清 ─────────────────────────────────────
//
// #48 的缺陷形状不是「没写解释」，而是「解释只进了日志文件」：那三句降级话各走 log.Info/Warn/
// Error，屏幕上看见的是一张控制台黑窗在滚动没人读的中文。写在这里的用例判的都是
// 「屏幕上现在到底有没有东西」，而它必须由**宿主事实**（有没有托盘、有没有地址）决定 ——
// 这两条决定错一次的后果分别是「凭空弹出一扇浏览器」和「弹出一张连不上的页面」。

// TestDegradationFallsBackToTheBrowser 没托盘、有地址时把主界面交给默认浏览器，而且只叫一次。
//
// 三条降级分支都要走到这一句：漏一条（比如只在 ErrNoWebView2 那一条里叫）的写法编译得过、
// 上面那条「各说各的分支」围栏也照样绿，红的是壳半路坏了那台机器上的用户 —— 他什么窗口都没有。
func TestDegradationFallsBackToTheBrowser(t *testing.T) {
	for _, tc := range []struct {
		name  string
		errOf func(desktop.Spec) error
	}{
		{"本次构建没带壳", func(desktop.Spec) error { return desktop.ErrUnsupported }},
		{"本机没有 WebView2 Runtime", func(desktop.Spec) error { return fmt.Errorf("包了一层：%w", desktop.ErrNoWebView2) }},
		{"壳半路坏了", func(desktop.Spec) error { return errors.New("CreateWindow 失败") }},
	} {
		env, sh := windowFixture()
		sh.errOf = tc.errOf
		o := windowOpts(readyAuto())
		o.HasTray = false // 只有窗口那一张脸：关窗/开窗都失败时用户手里没有任何把手
		if !openWindow(env, o, make(chan os.Signal, 1)) {
			t.Errorf("%s：没退回无窗口的驻留", tc.name)
		}
		if got := sh.browserCalls(); len(got) != 1 || got[0] != o.URL {
			t.Errorf("%s：交给默认浏览器的地址=%v，应正好一次且为 %s", tc.name, got, o.URL)
		}
	}
}

// TestBrowserFallbackStaysSilentWhenAnotherHandleExists 三种「不该叫浏览器」的情况一次都不叫。
//
// 每一格都不是保守起见，各有一个具体的坏后果：
//   - 挂着托盘时叫：屏幕上凭空多出一扇浏览器（「不要弹额外窗体」那条裁定），而托盘那一行
//     「打开主界面」本来就会先问窗口、再叫浏览器 —— 同一件事做了两遍；
//   - 窗口其实开出来了还叫：正常用户每次开机都多一扇浏览器；
//   - 地址为空时叫：那是随机端口那一格，编一个 http://127.0.0.1:0/ 出去给用户的是
//     一张「连不上此网站」的页面，比黑窗更误导。
//
// env.open 为 nil（漏接线）那一格判的是「不许炸」：这一句跑在退出路径上，
// panic 的代价是整个服务，而漏接线的代价只是屏幕上照旧没东西。
func TestBrowserFallbackStaysSilentWhenAnotherHandleExists(t *testing.T) {
	for _, tc := range []struct {
		name     string
		hasTray  bool
		windowOK bool
		noURL    bool
		noOpen   bool
	}{
		{name: "托盘那张脸还在", hasTray: true},
		{name: "窗口正常收掉了", windowOK: true},
		{name: "这一刻还没有地址", noURL: true},
		{name: "漏接 open 接线", noOpen: true},
	} {
		sh := &fakeShell{}
		if !tc.windowOK {
			sh.errOf = func(desktop.Spec) error { return desktop.ErrUnsupported }
		}
		env := windowEnv{run: sh.run, quit: sh.quit, hide: sh.hide}
		if !tc.noOpen {
			env.open = sh.open
		}
		o := windowOpts(readyAuto())
		o.HasTray = tc.hasTray
		if tc.noURL {
			o.URL = ""
		}
		if got := openWindow(env, o, make(chan os.Signal, 1)); got != !tc.windowOK {
			t.Errorf("%s：keepServing=%v want %v", tc.name, got, !tc.windowOK)
		}
		if n := len(sh.browserCalls()); n != 0 {
			t.Errorf("%s：叫了 %d 次默认浏览器，应为 0（%v）", tc.name, n, sh.browserCalls())
		}
	}
}

// TestBrowserFailureKeepsServing 叫浏览器本身失败不改结果，也不 panic。
//
// 这一格要分清的是两件不同的事：窗口开不出来（上面已经各说过一句）与默认浏览器起不来。
// 少了后者那句，用户看到的全部线索是「什么都没发生」，而日志里连一条相关的都没有；
// 把两者混成一条，就会有人去重装 WebView2 —— 而那一次坏的是 rundll32。
// 无论哪种，服务都还在监听，所以驻留照旧。
func TestBrowserFailureKeepsServing(t *testing.T) {
	env, sh := windowFixture()
	sh.errOf = func(desktop.Spec) error { return desktop.ErrUnsupported }
	sh.openE = errors.New("rundll32.exe 起不来")
	o := windowOpts(readyAuto())
	if !openWindow(env, o, make(chan os.Signal, 1)) {
		t.Error("默认浏览器起不来被当成了「不用驻留」：服务会退出")
	}
	if n := len(sh.browserCalls()); n != 1 {
		t.Errorf("叫浏览器的次数=%d，应恰好试过那一次", n)
	}
}

// TestBrowserFallbackExplainsOnConsole 叫浏览器成与不成，黑窗上都要留下一句人读得懂的话。
//
// 这一格只能静态钉，理由是这一族自己写下的那条：日志异步落笔，单测里抓它要么靠 sleep、
// 要么靠别的用例先跑过的 FlushLog（见 TestWindowDegradationBranchesStayDistinct 的说明）。
// 而这两句话恰恰是本族存在的理由（浏览器起不来时屏幕上仍然什么都没有，日志是唯一的交代），
// 只能钉代码。两条各钉一层：整条 if 语句原文（吞掉的写法 `_ = env.open(...)` 编译得过、
// 行为用例也全绿 —— 它照样叫了一次浏览器，只是不说为什么没叫成），以及成功那句播报在场。
func TestBrowserFallbackExplainsOnConsole(t *testing.T) {
	body := funcBody(t, codeOf(t, "window_cli.go"), "degradeToBrowser")
	for _, want := range []string{
		`if err := env.open(o.URL); err != nil { log.Warnf("[desktop] 也没能在默认浏览器里打开主界面（服务照常运行）：%v", err) return }`,
		`log.Infof("[desktop] 已在默认浏览器里打开 %s，原生窗口这次开不出来（服务照常运行）", o.URL)`,
	} {
		if !strings.Contains(tightCode(body), tightCode(want)) {
			t.Errorf("degradeToBrowser 少了这句：%s\n现在是：%s", want, body)
		}
	}
}

// tightCode 把一段代码压成「空白只有一个空格」的形状。判据要吃的是**相邻成对的整条语句**，
// 而 gofmt 按对齐挪列、加一个字段就整块位移（本族 HideOnClose 那条同此），按字面比会红得
// 毫无信息量。压缩只用于判据，被钉的仍是语句原文与先后。
func tightCode(s string) string { return strings.Join(strings.Fields(s), " ") }

// TestDegradationBranchesAllReachTheBrowser 那条「三条降级都要走到叫浏览器」的静态判据。
//
// 为什么行为用例不够（上一条已经把三条都跑过了）：把 degradeToBrowser 的调用只留在
// default 那一条分支里，三条分支各自的行为测试仍有两条会红，而**这一条静态判据照样绿**
// （函数里确实调用了一次，也确实排在 run 之后、return true 之前）。台账 P5/P6 两格就是
// 这一对的实测：形状格抓不到的那一层由行为格兜住，反过来也一样。所以两处都要有。
func TestDegradationBranchesAllReachTheBrowser(t *testing.T) {
	cli := codeOf(t, "window_cli.go")
	body := funcBody(t, cli, "openWindow")
	calls := strings.Count(body, "degradeToBrowser(log, env, o)")
	if calls != 1 {
		t.Fatalf("openWindow 里叫浏览器的次数=%d，应为 1：%q", calls, body)
	}
	sw := strings.Index(body, "err := env.run(spec)")
	at := strings.Index(body, "degradeToBrowser(log, env, o)")
	last := strings.LastIndex(body, "return true")
	if sw < 0 || at < 0 || last < 0 {
		t.Fatalf("openWindow 的形状认不出：run=%d 叫浏览器=%d return true=%d", sw, at, last)
	}
	if at < sw {
		t.Errorf("窗口还没试就叫浏览器（%d/%d）：正常开机每次都会多一扇", sw, at)
	}
	if last < at {
		t.Errorf("叫浏览器排在 return true 之后（%d/%d）：那条分支根本走不到", at, last)
	}
}

// ── 控制台那张黑窗 ─────────────────────────────────────────────────

// TestConsoleHiddenOnlyWhenTheShellSaysTheWindowIsUp 藏控制台必须等壳给的回执，而且一次就够。
//
// 缺陷形状是「在 openWindow 里进函数就先藏一下」：编译得过、包测试也照样绿（假口从来不会
// 走到真藏窗口那一步），只有真机能看见后果 —— 一台没有 WebView2 Runtime 的机器上，
// 窗口压根开不出来，而那句「窗口开不了，服务照常运行」正印在被藏掉的黑窗上。
// 于是用户得到的是「双击了没反应」，与这一族当初要消灭的那个症状一模一样。
//
// 通知由假壳在 run 里当场发出（那就是 OnStartup 的时刻），所以判据是「发通知之前次数为 0、
// 之后为 1」，而不是「那个字段在场」—— 字段在场而没人调，正是 #37 那一格留下的教训。
func TestConsoleHiddenOnlyWhenTheShellSaysTheWindowIsUp(t *testing.T) {
	sh := &fakeShell{}
	env := windowEnv{run: sh.run, quit: sh.quit, hide: sh.hide}
	sh.errOf = func(spec desktop.Spec) error {
		if spec.OnReady == nil {
			t.Fatal("宿主没给回执：黑窗会一直留在主界面后面")
		}
		if n := sh.hidden(); n != 0 {
			t.Errorf("窗口还没建起来就已经藏过 %d 次：开不出窗口时连那句降级日志都看不见", n)
		}
		spec.OnReady()
		if n := sh.hidden(); n != 1 {
			t.Errorf("回执之后藏了 %d 次，应为 1", n)
		}
		return nil
	}
	if openWindow(env, windowOpts(readyAuto()), make(chan os.Signal, 1)) {
		t.Error("窗口正常收掉却被判成开不出窗口")
	}
}

// TestHideConsoleFailureKeepsTheWindow 藏失败只是窗口还留着，不该连累已经开好的窗口。
//
// 这条路径的另一种写法是 `panic` 或者 return true（退回无窗口的驻留）：后者会把一张
// 好好显示着的窗口当成故障，用户下一秒看见的是「窗口没了、服务还在」，比黑窗难查得多。
func TestHideConsoleFailureKeepsTheWindow(t *testing.T) {
	sh := &fakeShell{hideE: errors.New("SW_HIDE 之后仍然可见")}
	env := windowEnv{run: sh.run, quit: sh.quit, hide: sh.hide}
	sh.errOf = func(spec desktop.Spec) error {
		spec.OnReady() // 藏失败：这一句不该炸、也不该改变开窗口的结果
		return nil
	}
	if openWindow(env, windowOpts(readyAuto()), make(chan os.Signal, 1)) {
		t.Error("藏控制台失败被当成「开不出窗口」：服务会退回无窗口驻留")
	}
	if n := sh.hidden(); n != 1 {
		t.Errorf("藏窗口次数=%d", n)
	}
}

// TestNoHideWiringNeverPanics 漏接 hide 的代价只能是一张留下的黑窗，不能是整个服务。
//
// OnReady 跑在 Wails 的启动回调里：那一句 panic 会把宿主进程一起带下去，而这一族的口径
// 是「壳是一层壳，服务才是被装起来的那个东西」。
func TestNoHideWiringNeverPanics(t *testing.T) {
	sh := &fakeShell{}
	env := windowEnv{run: sh.run, quit: sh.quit} // 故意不给 hide
	sh.errOf = func(spec desktop.Spec) error { spec.OnReady(); return nil }
	if openWindow(env, windowOpts(readyAuto()), make(chan os.Signal, 1)) {
		t.Error("没接 hide 被当成了窗口故障")
	}
}

// ── 停止信号与驻留位置 ─────────────────────────────────────────────

func TestStopSignalClosesWindowAndStaysInTheQueue(t *testing.T) {
	env, sh := windowFixture()
	sig := make(chan os.Signal, 1)
	stop := forwardStopSignal(sig, env.quit)

	sig <- syscall.SIGTERM
	waitUntil(t, "信号没被转成「请窗口收掉自己」", func() bool {
		_, n := sh.snapshot()
		return n == 1
	})
	// 放回队列那一笔是本用例的重点：窗口没能收掉时（信号落在建窗口之前），宿主退回
	// 无窗口的驻留，靠的就是通道里还剩这一次。
	if drainOne(sig) == nil {
		t.Error("信号被转发协程吃掉后再没放回通道：开不出窗口时宿主会永久等一次不会再来的信号")
	}
	stop()
}

// TestWindowClosingOnItsOwnNeverAsksTheShellToQuit 窗口正常收掉这条路上不该有一次「请窗口收掉自己」。
//
// 反过来说清楚边界：信号恰好与关窗同一微秒到达时，转发协程可能还是叫了一次 RequestQuit ——
// 那一次是无害的，因为壳那边在 Run 返回时就把「当前那个窗口」清空了，之后谁来按都找不到
// 一个已经没有消息循环的壳（desktop_windows.go 里 setActiveShell(nil) 那一句）。
// 这条无害性由实现自己保证，测试不去追那个竞态：追到的红是随机的，不是缺陷。
func TestWindowClosingOnItsOwnNeverAsksTheShellToQuit(t *testing.T) {
	env, sh := windowFixture()
	sig := make(chan os.Signal, 1)
	if openWindow(env, windowOpts(readyAuto()), sig) {
		t.Fatal("窗口正常关闭却被判成「开不出窗口」：服务不会收尾，进程留在驻留里")
	}
	if specs, n := sh.snapshot(); n != 0 || len(specs) != 1 {
		t.Errorf("开窗次数或退出请求次数不对：开窗 %d 次、退出 %d 次", len(specs), n)
	}
	drain := func() int {
		select {
		case <-sig:
			return 1
		default:
			return 0
		}
	}
	if drain() != 0 {
		t.Error("没有信号却被塞进了一次：驻留路径会被凭空唤醒")
	}
}

func drainOne(sig chan os.Signal) os.Signal {
	select {
	case s := <-sig:
		return s
	default:
		return nil
	}
}

func waitUntil(t *testing.T, msg string, ok func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal(msg)
}

// ── impl.go 里的四处顺序（静态围栏）───────────────────────────────

// TestWindowOpensOnlyAfterTheListenerIsUp 钉住「先监听、后开窗」与「两种驻留只等一种」。
//
// 顺序倒了的话窗口停在「连不上」那一页上，而服务其实几百毫秒后就起来了 —— 用户看到的是
// 一个白窗口。驻留写成两段（窗口路径之外还留一条无条件 `<-sig`）更坏：主线程已经被
// 消息循环占住，那一句永远等不到，于是关窗之后服务不收尾，进程留在那儿什么都不做。
func TestWindowOpensOnlyAfterTheListenerIsUp(t *testing.T) {
	src := codeOf(t, "impl.go")
	start := strings.Index(src, "a.Server.Start()")
	call := strings.Index(src, "openWindow(defaultWindowEnv(), windowOptions{")
	gate := strings.Index(src, "if !windowOn || openWindow(")
	if start < 0 || call < 0 || gate < 0 {
		t.Fatalf("开窗接线认不出：Start=%d call=%d 守卫=%d", start, call, gate)
	}
	if start > call {
		t.Errorf("窗口开在监听之前（%d/%d）：那一刻还没有地址可去", start, call)
	}
	// 守卫与调用要**相邻成对**地钉：单钉调用，守卫被人挪到另一条 if 里也不会响。
	if gate > call || call-gate > len("if !windowOn || ") {
		t.Errorf("守卫与调用不相邻（%d/%d）：驻留二选一那条判断可能已经不管这一处", gate, call)
	}
	if n := strings.Count(src, "<-sig"); n != 1 {
		t.Errorf("等信号的地方不止一处（%d）：窗口路径会多等一次不会再来的信号", n)
	}
}

// TestWindowHidesOnCloseOnlyWithTray 关窗即隐藏必须只在挂了托盘时才生效。
//
// 这一条是「同一个 exe」那条裁定唯一会咬人的地方：窗口和托盘是同一个进程的两张脸，
// 只开窗不接托盘时把 X 做成隐藏，用户手里就再也没有任何把手 —— 服务还在跑，
// 却没人能把它带回屏幕上。
//
// 判据按正则取，不写死空格：composite literal 里键值的对齐由 gofmt 按最长键算，
// 加一个字段就会整块挪位，按字面比会红得毫无信息量。
func TestWindowHidesOnCloseOnlyWithTray(t *testing.T) {
	src := codeOf(t, "impl.go")
	if !regexp.MustCompile(`HideOnClose:\s*trayOn,`).MatchString(src) {
		t.Error("HideOnClose 不再取自 trayOn：关窗即隐藏可能与「有没有托盘」脱钩")
	}
	if regexp.MustCompile(`HideOnClose:\s*(true|windowOn),`).MatchString(src) {
		t.Error("HideOnClose 写成了无条件：没有托盘时关窗就没有把手了")
	}
	// 同一个 trayOn 还作为**事实**递给降级那一步（要不要叫默认浏览器）。它必须与 HideOnClose
	// 同值、同出处：两张嘴说同一件事，而其中一张被改成 windowOn 的后果是「只开窗的人每次
	// 窗口开不出来都凭空多一扇浏览器」。
	if !regexp.MustCompile(`HasTray:\s*trayOn,`).MatchString(src) {
		t.Error("HasTray 不再取自 trayOn：降级叫浏览器的判据与「有没有托盘」脱钩")
	}
	if regexp.MustCompile(`HasTray:\s*(true|windowOn),`).MatchString(src) {
		t.Error("HasTray 写成了无条件：没有托盘时它恒真，降级就永远不叫浏览器，等于这一格白做")
	}
}

// TestTwoFacesShareOneAutostartHandler 托盘与窗口必须用同一份登录项读数。
//
// 各建一份 handler 此刻看不出差别（它无状态），差别在未来某天给它加缓存：同一台机器上
// 「开机自启现在能不能改」出现两个读数，而两张脸同时摆在屏幕上。
func TestTwoFacesShareOneAutostartHandler(t *testing.T) {
	src := codeOf(t, "impl.go")
	if n := strings.Count(src, "NewDesktopAutostartHandler(config, listenPort, desktopFlags...)"); n != 1 {
		t.Errorf("服务模式里的 handler 份数是 %d，应为 1（两张脸共用一份读数）", n)
	}
	if n := regexp.MustCompile(`Auto:\s*auto,`).FindAllString(src, -1); len(n) != 2 {
		t.Errorf("接到共用那份读数的脸数是 %d，应为 2（托盘 + 窗口）：%v", len(n), n)
	}
}

// TestTrayOpensTheNativeWindowWhenOneIsAlive 托盘那一行「打开主界面」必须先问窗口。
//
// 缺陷形状只在 `--window --tray` 同时开时出现，而那正是要交付的那个形状：X 掉窗口是**藏起来**
// （HideOnClose 取自 trayOn），菜单又画在窗口上 —— 窗口一藏，那三行跟着不见了，用户手里只剩
// 托盘这一行。而它当时做的事是叫默认浏览器：屏幕上多出一张浏览器的脸，本该带回前台的那张仍在
// 原地藏着，此后没有任何入口能带回来。
//
// 三条判据各管一个失效方向：
//   - impl.go 把那份口递给托盘 —— 漏了这条，测试全绿而真机一点没变（夹具自己造了一份答案）；
//   - 问窗口那一句排在叫浏览器之前 —— 反了就是「先弹出一扇假脸，再把真脸带回来」；
//   - 问到就立刻收口 —— 漏了这条，两件事都做，浏览器那一扇照样弹出来。
//
// 判据吃的是 codeOf() 打出来的那份**无注释 AST 重排**：composite literal 被打成一行、尾逗号也没了。
// 所以这里用 \b 而不是 `,` 收尾（本族另一条 HideOnClose 的判据同理），并且整行匹配的字面量
// 只能用来认「语句在场」，不能用来认格式。
func TestTrayOpensTheNativeWindowWhenOneIsAlive(t *testing.T) {
	if !regexp.MustCompile(`Reveal:\s*defaultWindowEnv\(\)\.reveal\b`).MatchString(codeOf(t, "impl.go")) {
		t.Error("托盘没接到「有没有窗口」那份口：那一行会永远去叫浏览器，而本包的测试照样全绿")
	}

	body := funcBody(t, codeOf(t, "tray_cli.go"), "startTray")
	ask := strings.Index(body, "if reveal() {")
	open := strings.Index(body, "tray.DefaultBrowserCommand(")
	if ask < 0 || open < 0 {
		t.Fatalf("OpenMain 的接线认不出：问窗口=%d 叫浏览器=%d", ask, open)
	}
	if ask > open {
		t.Errorf("先叫浏览器再问窗口（%d/%d）：藏起来的那张脸回不来，屏幕上还多出一扇", ask, open)
	}
	if gap := body[ask+len("if reveal() {") : open]; !strings.Contains(gap, "return nil") {
		t.Errorf("带回窗口之后没有立刻收口，浏览器那条命令还会被执行：%q", gap)
	}
	if !strings.Contains(body, "reveal := o.Reveal") {
		t.Error("reveal 不再来自宿主事实 o.Reveal：那份答案换了出处，上面的接线判据就只是字面在场")
	}
}

func TestSmokeModeTellsAboutWindow(t *testing.T) {
	src := codeOf(t, "impl.go")
	if !strings.Contains(src, "if windowOn {") ||
		!strings.Contains(src, `"[desktop] --window 在冒烟模式下不生效"`) {
		t.Error("--window 在冒烟模式下没有交代：说了不做比不说更坏")
	}
	// 摘开关必须排在冒烟分派之前，否则 RunSmoke 拿到一份含 --window 的脏参数。
	strip := strings.Index(src, "windowOn, rest, err := windowRequest(rest)")
	smoke := strings.Index(src, "if smoke {")
	if strip < 0 || smoke < 0 || strip > smoke {
		t.Errorf("--window 摘得比冒烟分派还晚（%d/%d）", strip, smoke)
	}
}

// TestDefaultEnvsPointAtTheRealShell 两张脸的默认口必须指向真壳，不能是不做事的闭包。
//
// 这是本族接线里唯一一处「填错也编译得过」的地方：windowEnv 的三个字段都是普通函数类型，
// 写成 `quit: func() {}` 或 `reveal: func() bool { return false }` 一声不响。后果分别是
// Ctrl+C 与托盘上的「退出」再也关不掉窗口（转发协程叫的是一个空函数，然后把信号放回通道，
// 可主线程还在消息循环里，谁都不会再来读它），以及托盘那一行永远去叫浏览器、藏起来的窗口
// 再也回不来。测试用的假口永远照不到这一处（它们自己就是 func(){...}），所以只能静态钉。
func TestDefaultEnvsPointAtTheRealShell(t *testing.T) {
	cases := []struct {
		file, fn string
		need     []*regexp.Regexp
	}{
		{"window_cli.go", "defaultWindowEnv", []*regexp.Regexp{
			regexp.MustCompile(`run:\s*desktop\.Run\b`),
			regexp.MustCompile(`quit:\s*desktop\.RequestQuit\b`),
			regexp.MustCompile(`reveal:\s*desktop\.Reveal\b`),
			// 藏控制台那一句与托盘共用同一个实现：两张脸写两遍的话，以后加「谁的终端不藏」
			// 那道闸门只会修好一边。
			regexp.MustCompile(`hide:\s*tray\.HideConsole\b`),
			// 交给默认浏览器那一句同样只能有一个具名实现（见 openInDefaultBrowser 的说明）。
			regexp.MustCompile(`open:\s*openInDefaultBrowser\b`),
		}},
		{"window_cli.go", "openInDefaultBrowser", []*regexp.Regexp{
			// 指向具名函数还不够：那函数本身若被改成什么都不做，上一条正则照样绿。
			// 两条各钉一层：构造器来自 tray（不许在这里写第二份命令行），进程真的起了。
			regexp.MustCompile(`tray\.DefaultBrowserCommand\(`),
			regexp.MustCompile(`tray\.SpawnLauncher\(`),
		}},
		{"tray_cli.go", "defaultTrayEnv", []*regexp.Regexp{
			regexp.MustCompile(`run:\s*tray\.Run\b`),
			regexp.MustCompile(`hide:\s*tray\.HideConsole\b`),
		}},
	}
	for _, c := range cases {
		body := funcBody(t, codeOf(t, c.file), c.fn)
		for _, need := range c.need {
			if !need.MatchString(body) {
				t.Errorf("%s 里没有 %s：调用方拿到的那一份口不再指向真壳", c.fn, need)
			}
		}
		if strings.Contains(body, "func(") {
			t.Errorf("%s 里出现了字面闭包：默认口应当只有「指向真实现」这一种写法", c.fn)
		}
	}
}

// ── #49：命令行上没写 --window 时的那个默认 ──────────────────────────

// TestBoolFlagNamedSeesEveryWrittenSpelling 「写没写过」那一格的四条边界。
//
// 吃错参数（拿摘之后的 rest）与吃错语义（把 boolFlagRequest 那份取值当「写过」）在真机上
// 是同一个表现：显式写了 `--window=false` 的人仍被开出窗口。所以「--window=false 算写过」
// 必须在这里就有正面用例，而不是只靠下面那条静态围栏。
func TestBoolFlagNamedSeesEveryWrittenSpelling(t *testing.T) {
	cases := []struct {
		args []string
		want bool
		name string
	}{
		{[]string{"--window"}, true, "只写开关"},
		{[]string{"--window=false"}, true, "显式写否（这一格是整个默认的命门）"},
		{[]string{"--window=", "--rootDir", "d:/x"}, true, "写了空值也算写过（取值由解析那边报错）"},
		{[]string{"--tray"}, false, "别的开关"},
		{[]string{"--windowx"}, false, "名字更长的开关不算"},
		{[]string{"--rootDir", "d:/--window"}, false, "取值里含这三个字不算"},
		{[]string{}, false, "什么都没带"},
	}
	for _, tc := range cases {
		if got := boolFlagNamed(tc.args, windowFlag); got != tc.want {
			t.Errorf("%s：boolFlagNamed(%q) = %v，期望 %v", tc.name, tc.args, got, tc.want)
		}
	}
}

// TestResolveWindowFlagShape 「没写」时到底开不开的那张表。
//
// 六格各有名字，因为它们各自的失效面不一样：带壳那两格管「无壳构建的裸启动会往登录项里
// 登记一条开机必然落空的窗口」，裸启动那两格管「`server.exe --rootDir …` 是有人在配置起进程，
// 不是双击图标要看界面的人」，最后两格管「用户显式写下的那句话推翻默认」—— 这一条是
// 「默认」这个词唯一还能成立的条件，掉了它，登录项里那份 `--window=false` 会在开机那天
// 凭空放出一个窗口。
func TestResolveWindowFlagShape(t *testing.T) {
	on := launchFacts{shellBuilt: true, bare: true}
	noShell := launchFacts{shellBuilt: false, bare: true}
	noBare := launchFacts{shellBuilt: true, bare: false}
	cases := []struct {
		name              string
		written, explicit bool
		f                 launchFacts
		want              bool
	}{
		{"显式要窗口（带参数）", true, true, noBare, true},
		{"显式要窗口（无壳构建也照写）", true, true, launchFacts{}, true},
		{"显式不要窗口 + 带壳裸启动", true, false, on, false},
		{"带壳 + 裸启动 → 开", false, false, on, true},
		{"带壳但带了参数 → 不开", false, false, noBare, false},
		{"裸启动但这次构建没壳 → 不开", false, false, noShell, false},
		{"两个都不满足 → 不开", false, false, launchFacts{}, false},
	}
	for _, tc := range cases {
		if got := resolveWindowFlag(tc.written, tc.explicit, tc.f); got != tc.want {
			t.Errorf("%s：resolveWindowFlag(%v, %v, %+v) = %v，期望 %v",
				tc.name, tc.written, tc.explicit, tc.f, got, tc.want)
		}
	}
}

// TestWindowDefaultWiringFeedsBothArgVectors 静态围栏：那条默认必须吃到**摘之前**与
// **摘之后**两份参数，而且要排在冒烟分派之前。
//
// 这一格是整个功能里唯一「填错也编译得过、单测也照样绿」的接线：resolveWindowFlag 是纯函数，
// 上面那张表怎么改它都能绿；只有 impl.go 把 args 与 rest 递反了，用户显式那句才会失效。
// 所以四条判据分别钉住四个失效方向：
//   - `boolFlagNamed(args, …)` —— 递 rest 则「写过」永远为假，`--window=false` 推翻不了默认；
//   - `bare: len(rest) == 0` —— 递 args 则桌面开关自己把自己挤成「带了参数」，
//     登录项拉起与只带 `--tray` 的那一种形状全都不会开窗；
//   - `shellBuilt: desktop.ShellBuilt()` —— 写成常量 true 时代码仍然编译，无壳构建的裸启动
//     会登记一条落空的登录项；
//   - `if !smoke {` 守卫 + 整段排在 `if smoke {` 之前 —— 冒烟跑完就退，没有窗口可等。
func TestWindowDefaultWiringFeedsBothArgVectors(t *testing.T) {
	src := codeOf(t, "impl.go")

	call := regexp.MustCompile(`windowOn\s*=\s*resolveWindowFlag\(`)
	if n := len(call.FindAllStringIndex(src, -1)); n != 1 {
		t.Fatalf("resolveWindowFlag 的调用点是 %d 处，应为 1（两处赋默认迟早分叉）", n)
	}
	at := call.FindStringIndex(src)[0]
	// 只取这一条语句本身：跨行赋值按右括号收口，免得把紧邻的冒烟分支也圈进来。
	stmt := src[at:]
	if cut := strings.Index(stmt, "\n\t}\n"); cut > 0 {
		stmt = stmt[:cut]
	}

	for _, need := range []*regexp.Regexp{
		regexp.MustCompile(`boolFlagNamed\(\s*args\s*,\s*windowFlag\s*\)`),
		// 三个判据都吃到**收尾那个符号**为止（`,`, `}`）。只钉到表达式本身的话，
		// `desktop.ShellBuilt() || true` 这一种「看着还在、实际恒真」的改写照样匹配 ——
		// 台账 N3 第一轮就是这么绿的：围栏抓不到，红的却是那条变异自己的编译。
		regexp.MustCompile(`bare:\s*len\(\s*rest\s*\)\s*==\s*0\s*\}`),
		regexp.MustCompile(`shellBuilt:\s*desktop\.ShellBuilt\(\),`),
	} {
		if !need.MatchString(stmt) {
			t.Errorf("那条默认里没有 %s：这一格错了，纯函数的用例全绿而真机行为相反", need)
		}
	}
	// 反向：两个向量不能给同一个变量（递反只错一半，正好好骗过逐条正面的判据）。
	if regexp.MustCompile(`boolFlagNamed\(\s*rest\b`).MatchString(src) {
		t.Error("「写没写过」读的是摘之后的 rest：那里已经没有 --window 了，用户那句 `--window=false` 再也推翻不了默认")
	}
	if regexp.MustCompile(`bare:\s*len\(\s*args\b`).MatchString(src) {
		t.Error("「裸不裸」读的是摘之前的 args：桌面开关自己会把自己挤成「带了参数」，双击以外的桌面形状全不开窗")
	}

	// 顺序三钉：摘开关 → 定默认 → 冒烟分派 → runServe。
	strip := strings.Index(src, "windowOn, rest, err := windowRequest(rest)")
	guard := strings.Index(src, "if !smoke {")
	smoke := strings.Index(src, "if smoke {")
	serve := strings.Index(src, "return s.runServe(rest, trayOn, windowOn)")
	if strip < 0 || guard < 0 || smoke < 0 || serve < 0 {
		t.Fatalf("接线认不出：摘=%d 守卫=%d 冒烟=%d runServe=%d", strip, guard, smoke, serve)
	}
	if strip > at {
		t.Errorf("定默认排在摘开关之前（%d/%d）：windowOn 此刻还没有值", at, strip)
	}
	if guard > at {
		t.Errorf("默认没有 !smoke 守卫：冒烟模式跑完就退，却会被算成要开窗，界面上多出一句谎")
	}
	if at > smoke {
		t.Errorf("定默认排在冒烟分派之后（%d/%d）：那条守卫已经不管这一处", at, smoke)
	}
	if at > serve {
		t.Errorf("定默认排在 runServe 之后：窗口开关早就被用掉了")
	}
}

// TestShellBuiltPortIsUsedOnlyForTheDefault 反向围栏：`desktop.ShellBuilt()` 在本包只有一处
// 调用点，而且不在降级那一段里。
//
// 「这次的构建带不带壳」与「这次能不能真开出窗口」是两件事：后者由 openWindow 按
// ErrUnsupported / ErrNoWebView2 现场回答，而那句话只有在**真的尝试过**之后才说得出。
// 拿前者去短路后者，用户看到的就变成「什么都不发生」—— 而那正是 #48 要消掉的那一种。
func TestShellBuiltPortIsUsedOnlyForTheDefault(t *testing.T) {
	if n := strings.Count(codeOf(t, "impl.go"), "desktop.ShellBuilt()"); n != 1 {
		t.Errorf("impl.go 里 desktop.ShellBuilt() 出现 %d 次，应为 1（只在默认那一格）", n)
	}
	cli := codeOf(t, "window_cli.go")
	if strings.Contains(cli, "ShellBuilt") {
		t.Error("开窗那条路自己查起构建形状：开不出来时该说的是现场那句解释，不是构建标签")
	}
}
