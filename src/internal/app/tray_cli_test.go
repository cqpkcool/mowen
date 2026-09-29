package app

// 托盘接线的用例（组合根这一侧）。
//
// 整族都跑在 trayEnv 这个假口上：真桌面上的一次点击动的是操作系统的状态
// （登录项、剪贴板、一个真的浏览器进程），而开发机上只有一个 HKCU\...\Run，
// CI 里也不该弹出窗口。所以这里钉的是**接线**：现值有没有和界面同源、
// 那几件事有没有各就各位、退出顺序对不对、起不来时会不会连累服务。
// 「菜单长什么样」「那一次点击该写 on 还是 off」在 tray 包里另有纯函数用例。

import (
	"context"
	"errors"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/autostart"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/desktop"
	"github.com/mowen/mowen-go/src/internal/tray"
)

// ── 假口与夹具 ───────────────────────────────────────────────────────

type fakeAuto struct {
	mu      sync.Mutex
	v       autostart.Verdict
	err     error
	verdict int
	toggles []bool
	togErr  error
}

func (f *fakeAuto) Verdict() (autostart.Verdict, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.verdict++
	return f.v, f.err
}

func (f *fakeAuto) Toggle(on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.toggles = append(f.toggles, on)
	return f.togErr
}

func (f *fakeAuto) snapshot() (int, []bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.verdict, append([]bool(nil), f.toggles...)
}

type fakeProc struct {
	pid    int
	closed int
	dead   bool
}

func (p *fakeProc) Pid() int    { return p.pid }
func (p *fakeProc) Alive() bool { return !p.dead }
func (p *fakeProc) Close() error {
	p.closed++
	p.dead = true
	return nil
}

type spawnBook struct {
	mu     sync.Mutex
	launch []string // 每次 spawn 记成 "exe | 参数…"
	procs  []*fakeProc
	err    error
}

func (b *spawnBook) launcher(exe string, args []string) (tray.Proc, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.err != nil {
		return nil, b.err
	}
	p := &fakeProc{pid: 4000 + len(b.procs)}
	b.procs = append(b.procs, p)
	b.launch = append(b.launch, exe+" | "+strings.Join(args, " "))
	return p, nil
}

func (b *spawnBook) lines() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.launch...)
}

func (b *spawnBook) killed() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, p := range b.procs {
		n += p.closed
	}
	return n
}

type fixture struct {
	env     trayEnv
	auto    *fakeAuto
	book    *spawnBook
	hideN   int
	clipped []string
	fgPids  []int
	hideR   error
	deps    tray.Deps
	config  cfg.ConfigService
	got     chan tray.Deps
	// reveal 是「此刻有没有一张原生窗口可带回前台」的那次问答，revealN 记着它被问过几次。
	// 默认答「没有」——那正是没开 --window 时的形状，也让老用例不必为一行新接线改动自己。
	reveal  func() bool
	revealN int
	// revealFG 是回执的第二格（有没有真的抢到前台）。默认假 —— 那是真机上最常见的一档，
	// 而托盘这一行**不读**它：读到也不该因此去叫浏览器（见下面那一格的用例）。
	revealFG bool
}

// newFixture 交出一套「什么都不真动」的托盘环境。
// env.run 不真起消息循环，只把收到的 Deps 交出来 —— 后面每个用例都是对着这份 Deps 提问。
func newFixture(t *testing.T) *fixture {
	t.Helper()
	fx := &fixture{auto: &fakeAuto{v: sampleVerdict()}, book: &spawnBook{}, got: make(chan tray.Deps, 1), config: cfg.NewAiManagementConfig(t.TempDir())}
	fx.env = trayEnv{
		run:    fx.capture,
		hide:   func() error { fx.hideN++; return fx.hideR },
		finder: func() tray.BrowserFinder { return edgeOnDisk() },
		spawn:  fx.book.launcher,
		clip:   func(s string) error { fx.clipped = append(fx.clipped, s); return nil },
		fg:     func(pid int) error { fx.fgPids = append(fx.fgPids, pid); return nil },
	}
	fx.reveal = func() bool { fx.revealN++; return false }
	return fx
}

// capture 把 Deps 交给用例后立刻返回 —— 真消息循环会常驻，测试里不常驻。
// 交接走通道而不是直接赋值：run 跑在自己的 goroutine 里，直接读 fx.deps 是在读另一条线程的内存。
func (f *fixture) capture(_ context.Context, d tray.Deps) error {
	select {
	case f.got <- d:
	default:
	}
	return nil
}

func edgeOnDisk() tray.BrowserFinder {
	exe := `C:\Program Files\Microsoft\Edge\Application\msedge.exe`
	return tray.BrowserFinder{
		GOOS:     "windows", // 三平台候选目录要在任何主机上都可测，见 browser_test.go
		Env:      map[string]string{},
		LookPath: func(string) (string, error) { return exe, nil },
		Exists:   func(p string) bool { return p == exe },
	}
}

func noBrowserOnDisk() tray.BrowserFinder {
	return tray.BrowserFinder{GOOS: "windows", Env: map[string]string{}, Exists: func(string) bool { return false }}
}

// start 起托盘并交出 Deps。run 传 nil 表示「消息循环一进就返回」（用例只关心接线）；
// 传非 nil 时由它决定循环怎么走（报错、卡住、被取消），用来演退出与降级。
func (f *fixture) start(t *testing.T, quit func(), run func(context.Context, tray.Deps) error) *trayHandle {
	t.Helper()
	if quit == nil {
		quit = func() {}
	}
	env := f.env
	env.run = func(ctx context.Context, d tray.Deps) error {
		f.capture(ctx, d)
		if run == nil {
			return nil
		}
		return run(ctx, d)
	}
	h := startTray(env, trayOptions{
		Config: f.config,
		Auto:   f.auto,
		Status: func() (bool, string) { return true, "http://127.0.0.1:8446" },
		Quit:   quit,
		// 转一道而不是直接 f.reveal：用例常在 start 之后才改这个答案，接成值的话改了不生效，
		// 表现是「测试写着 true，产品代码收到 false」那种查半天的假绿。
		Reveal: func() desktop.RevealResult {
			return desktop.RevealResult{Shown: f.reveal(), Foreground: f.revealFG}
		},
	})
	select {
	case f.deps = <-f.got:
	case <-time.After(3 * time.Second):
		t.Fatal("tray.Run 没被调到，或调它时 Deps 是空的")
	}
	return h
}

func (f *fixture) state(t *testing.T) tray.State {
	t.Helper()
	st, err := f.deps.State()
	if err != nil {
		t.Fatalf("State 出错：%v", err)
	}
	return st
}

func sampleVerdict() autostart.Verdict {
	return autostart.Verdict{
		Platform:   "windows",
		Supported:  true,
		Registered: true,
		Matches:    false,
		StaleExe:   true,
		CanEnable:  false,
		CanDisable: true,
		Reason:     autostart.RandomPortReason,
		Location:   `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`,
		Display:    `"C:\mowen\server.exe" --rootDir=D:\data --port=8080`,
		Hint:       "改了端口要重新开一次",
		Summary:    "已登记：与当前配置不一致",
		ExePath:    `C:\mowen\server.exe`,
		RootDir:    `D:\mowen\data`,
		Port:       0,
	}
}

// ── --tray 参数 ──────────────────────────────────────────────────────

func TestTrayRequestParsing(t *testing.T) {
	cases := []struct {
		args    []string
		written bool
		on      bool
		rest    []string
	}{
		// 什么都没写 = written 为假：托盘现在是不写就开着的，这一格与「写了 false」必须分得开。
		{args: nil, rest: []string{}},
		{args: []string{"--rootDir=D:\\data"}, rest: []string{"--rootDir=D:\\data"}},
		{args: []string{"--tray"}, written: true, on: true, rest: []string{}},
		{args: []string{"--port=8080", "--tray", "--rootDir=D:\\data"}, written: true, on: true, rest: []string{"--port=8080", "--rootDir=D:\\data"}},
		{args: []string{"--tray=false"}, written: true, rest: []string{}},
		{args: []string{"--tray=true"}, written: true, on: true, rest: []string{}},
		{args: []string{"--no-tray"}, written: true, rest: []string{}},
		{args: []string{"--port=8080", "--no-tray"}, written: true, rest: []string{"--port=8080"}},
		// 后写的算：登录项里带着 --tray 之后，命令行上 --tray=false / --no-tray 是唯一的推翻手段。
		{args: []string{"--tray", "--tray=false"}, written: true, rest: []string{}},
		{args: []string{"--tray=false", "--tray"}, written: true, on: true, rest: []string{}},
		{args: []string{"--tray", "--no-tray"}, written: true, rest: []string{}},
		{args: []string{"--no-tray", "--tray"}, written: true, on: true, rest: []string{}},
		{args: []string{"--TRAY"}, rest: []string{"--TRAY"}}, // 大小写不认，原样交给配置层去报错
		{args: []string{"--NO-TRAY"}, rest: []string{"--NO-TRAY"}},
		{args: []string{"--tray", "yes"}, written: true, on: true, rest: []string{"yes"}},
	}
	for _, tc := range cases {
		got, rest, err := trayRequest(tc.args)
		if err != nil {
			t.Errorf("%v 应当被接受，得到 %v", tc.args, err)
			continue
		}
		want := flagValue{written: tc.written, on: tc.on}
		if got != want || strings.Join(rest, ",") != strings.Join(tc.rest, ",") {
			t.Errorf("%v → %+v rest=%v，期望 %+v rest=%v", tc.args, got, rest, want, tc.rest)
		}
	}
}

// TestDesktopFlagSpellingIsOnePass 「写没写过」与「摘干净」必须来自**同一趟**遍历。
//
// 为什么单列：#49 那一批用的是两次遍历（boolFlagNamed 看 args、boolFlagRequest 看 rest），
// 而那种写法有一个静默的坏法 —— 第二次遍历拿的是已经被摘空的切片，于是「写过」永远为假，
// 用户显式写的 --window=false 推翻不了默认。现在一趟遍历把两格一起给出，这个坏法**没有对应的
// 代码形状**；这一格钉的就是它没有形状：写一份带 --no-tray 的参数，两格都要对。
func TestDesktopFlagSpellingIsOnePass(t *testing.T) {
	v, rest, err := readFlag([]string{"--rootDir=D:\\data", "--no-tray", "--window=false"}, trayFlag, noTrayFlag)
	if err != nil {
		t.Fatal(err)
	}
	if !v.written || v.on {
		t.Errorf("--no-tray 该被读成「写过、且为假」，得到 %+v", v)
	}
	if strings.Join(rest, ",") != `--rootDir=D:\data,--window=false` {
		t.Errorf("rest 里该只剩别人的参数：%v", rest)
	}
}

// TestTrayRequestRejectsNonsense 非法取值当场拒，而不是静默当成没写：静默的版本是
// 「用户以为自己开了托盘，其实没有」。空值也拒：--tray= 多半是被脚本拼断的，那种情况要响。
//
// 反过来，跟在后面的独立参数**不**归这个开关管（`--tray yes` 里的是配置层的参数）——
// Go 的布尔开关从不吞下一个 token，在这里发明一套只会让登录项里的命令行和手敲的不一样。
func TestTrayRequestRejectsNonsense(t *testing.T) {
	for _, tc := range []struct {
		args []string
		noun string // 报错里要点名的那个开关
	}{
		{args: []string{"--tray=maybe"}, noun: "--tray"},
		{args: []string{"--tray="}, noun: "--tray"},
		{args: []string{"--tray=1=0"}, noun: "--tray"},
		// 否定拼法不接取值：放过去它还会留在 rest 里往下走，而「一个开关带取值」在这里没有第二种解释。
		{args: []string{"--no-tray=false"}, noun: "--no-tray 是开关"},
		{args: []string{"--no-tray=1"}, noun: "--no-tray 是开关"},
	} {
		got, rest, err := trayRequest(tc.args)
		if err == nil {
			t.Errorf("%v 应当报错，实际 %+v rest=%v", tc.args, got, rest)
			continue
		}
		if !strings.Contains(err.Error(), tc.noun) {
			t.Errorf("报错里要点名是哪个开关（期望含 %q）：%v", tc.noun, err)
		}
		if len(rest) != 0 {
			t.Errorf("报错时不该交回一份半成品参数：%v", rest)
		}
	}
}

// ── 现值与界面同源 ───────────────────────────────────────────────────

// TestTrayStateIsTheSameVerdictTheUIReads 这一条是「判定收成一份」的另一半：
// 菜单那一行和界面开关读同一份 Verdict，字段逐个照抄。
// 分叉的表现是三块屏幕上同一件事三种说法，而用户无从知道该信谁。
func TestTrayStateIsTheSameVerdictTheUIReads(t *testing.T) {
	fx := newFixture(t)
	fx.start(t, nil, nil)
	v := fx.auto.v
	st := fx.state(t)

	if st.GOOS != v.Platform || st.Port != v.Port || st.RootDir != v.RootDir {
		t.Errorf("宿主身份没照抄：%+v vs %+v", st, v)
	}
	if !st.Serving || st.BaseURL != "http://127.0.0.1:8446" {
		t.Errorf("服务现值没接上：%+v", st)
	}
	a := st.Autostart
	if a.Supported != v.Supported || a.Registered != v.Registered || a.Matches != v.Matches ||
		a.StaleExe != v.StaleExe || a.CanEnable != v.CanEnable || a.CanDisable != v.CanDisable {
		t.Errorf("六面旗子串了位：%+v vs %+v", a, v)
	}
	if a.Reason != v.Reason || a.Location != v.Location || a.Summary != v.Summary {
		t.Errorf("给人看的三句没原样带过去：%+v", a)
	}
	// 不止传到结构体里就完事：菜单上那一行说的确实就是这件事，而**现值不同、说法就得不同**。
	// 下面三格是同一条链上最容易互相顶掉的三种现值：登记里的程序整个不在了 / 只是换了端口 /
	// 漂移但此刻就能对齐。合成一句「不一致」是这一族此前的形状 —— 界面那句
	// 「指向的程序已不在」（12c-desktop-autostart.js）在托盘上被说轻了。
	label := func(s tray.State) string {
		for _, it := range tray.BuildMenu(s) {
			if it.ID == tray.IDAutostart {
				return it.Label
			}
		}
		t.Fatal("菜单里没有开机自启那一行：这一格是空集真")
		return ""
	}
	for _, c := range []struct {
		name  string
		tweak func(a *tray.AutostartState)
		want  []string
	}{
		{name: "登记里的程序已不在且改不回", tweak: func(*tray.AutostartState) {}, want: []string{"已不在", "改不回"}},
		{name: "只是端口换了", tweak: func(a *tray.AutostartState) { a.StaleExe = false }, want: []string{"不一致", "无法对齐"}},
		{name: "漂移而且此刻能对齐", tweak: func(a *tray.AutostartState) {
			a.StaleExe = false
			a.CanEnable = true
			a.Reason = ""
		}, want: []string{"点一下对齐"}},
	} {
		one := st
		c.tweak(&one.Autostart)
		got := label(one)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%q 这一格菜单上说的不是 %q：%q", c.name, w, got)
			}
		}
		if strings.Contains(got, "已开启") {
			t.Errorf("%q：这是一条指向别处的登记，菜单不许写成「已开启」：%q", c.name, got)
		}
	}
	if _, toggles := fx.auto.snapshot(); len(toggles) != 0 {
		t.Errorf("只是取一次现值就写了登录项：%v", toggles)
	}
}

func TestTrayStatePropagatesReadError(t *testing.T) {
	fx := newFixture(t)
	fx.auto.err = errors.New("注册表读不了")
	fx.start(t, nil, nil)
	if _, err := fx.deps.State(); err == nil || !strings.Contains(err.Error(), "注册表读不了") {
		t.Fatalf("读不到现值要把底层原因交出去（托盘那边会把它显示成气泡），实际 %v", err)
	}
}

// ── 那几件事的接线 ───────────────────────────────────────────────────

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
	for _, id := range []string{tray.IDOpenMain, tray.IDPanel, tray.IDAddressLine, tray.IDAutostart, tray.IDQuit} {
		a := deps.Actions
		if id == tray.IDPanel {
			// 真机上 perform 会把 ShowPanel 换成 deps.ShowPanel，这里照做。
			a.ShowPanel = func() error { return deps.ShowPanel(st) }
		}
		if err := tray.Dispatch(id, st, a); err != nil && strings.Contains(err.Error(), "没有接线") {
			t.Errorf("菜单项 %s 没有接线：%v", id, err)
		}
	}

	// 上面那五次 Dispatch 各自该留下什么：主界面起一个默认浏览器命令行、面板起一个 app 窗口、
	// 地址行写一次剪贴板、退出行发一次信号。自启那一行此刻被 ToggleTarget 判成「不能对齐」，
	// 所以它**一次都不该写** —— 那一格写错的代价是「用户点掉了一个灰着的菜单项，登录项却变了」。
	lines := fx.book.lines()
	opened := ""
	for _, l := range lines {
		if strings.HasPrefix(l, "rundll32.exe |") {
			opened = l
		}
	}
	if !strings.HasSuffix(opened, "http://127.0.0.1:8446") {
		t.Errorf("打开主界面该走默认浏览器那条命令行并带上地址，得到 %q（全部=%v）", opened, lines)
	}
	if strings.Contains(opened, "cmd /c start") {
		t.Error("不该退回 cmd /c start：带引号的地址会被 start 当成窗口标题")
	}
	if strings.Join(fx.clipped, ",") != "http://127.0.0.1:8446" {
		t.Errorf("剪贴板里该只有那一个地址，得到 %v", fx.clipped)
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
	if want := tray.PanelProfileDir(fx.config.RootDir()); deps.PanelProfile != want {
		t.Errorf("面板配置目录该在数据根里：%q != %q", deps.PanelProfile, want)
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

	// 反向那一半：答「没有窗口」时照旧去叫浏览器。没开 --window、没带壳的构建、窗口已经关掉 ——
	// 三种情况都走这一条，少一格的话「修好窗口反而弄丢浏览器」就是下一次的重构事故。
	fx2 := newFixture(t)
	fx2.start(t, nil, nil) // 夹具默认那份恒回 false
	if err := fx2.deps.Actions.OpenMain("http://127.0.0.1:8446"); err != nil {
		t.Fatalf("没有窗口时该退回默认浏览器：%v", err)
	}
	if fx2.revealN != 1 {
		t.Errorf("没有窗口时也该问过一回，问到 %d 次", fx2.revealN)
	}
	var opened []string
	for _, l := range fx2.book.lines() {
		if strings.HasPrefix(l, "rundll32.exe |") {
			opened = append(opened, l)
		}
	}
	if len(opened) != 1 || !strings.HasSuffix(opened[0], "http://127.0.0.1:8446") {
		t.Errorf("没有窗口时该起一条默认浏览器命令并带上地址，得到 %v", opened)
	}
}

// SetAutostart 的失败必须原样冒出去：静默的版本是「明天开机才发现它根本没开」。
func TestTraySetAutostartPropagatesWriteError(t *testing.T) {
	fx := newFixture(t)
	fx.auto.togErr = errors.New("注册表被拒绝访问")
	fx.start(t, nil, nil)
	err := fx.deps.Actions.SetAutostart(true)
	if err == nil || !strings.Contains(err.Error(), "注册表被拒绝访问") {
		t.Fatalf("写失败要带出底层原因，实际 %v", err)
	}
}

func bools(bs []bool) []string {
	out := make([]string, 0, len(bs))
	for _, b := range bs {
		out = append(out, map[bool]string{true: "true", false: "false"}[b])
	}
	return out
}

// TestTrayPanelWithoutBrowser 找不到浏览器时，那一次点击得到的是「为什么按不动」，
// 不是一个空白窗口、也不是静默。
func TestTrayPanelWithoutBrowser(t *testing.T) {
	fx := newFixture(t)
	fx.env.finder = func() tray.BrowserFinder { return noBrowserOnDisk() }
	fx.start(t, nil, nil)
	if fx.deps.PanelExe != "" {
		t.Fatalf("本机没有浏览器，PanelExe 该留空：%q", fx.deps.PanelExe)
	}
	if err := fx.deps.ShowPanel(fx.state(t)); !errors.Is(err, tray.ErrNoBrowser) {
		t.Errorf("面板那一行该报「找不到浏览器」，实际 %v", err)
	}
	// 主界面不依赖这次查找（走系统默认打开方式），不能被连累。
	if err := fx.deps.Actions.OpenMain("http://x"); err != nil {
		t.Errorf("找不到浏览器不该连累「打开主界面」：%v", err)
	}
}

// TestTrayPanelReusesOneWindow 连点三次是一扇窗口，不是三扇。
// 面板是一个完整的浏览器进程（几百 MB），这条规矩漏掉的代价用户看得见。
func TestTrayPanelReusesOneWindow(t *testing.T) {
	fx := newFixture(t)
	fx.start(t, nil, nil)
	st := tray.State{Serving: true, BaseURL: "http://127.0.0.1:8446/"}
	for i := 0; i < 3; i++ {
		if err := fx.deps.ShowPanel(st); err != nil {
			t.Fatalf("第 %d 次显示面板失败：%v", i+1, err)
		}
	}
	lines := fx.book.lines()
	if len(lines) != 1 {
		t.Fatalf("三次点击起了 %d 个面板进程：%v", len(lines), lines)
	}
	if !strings.Contains(lines[0], "--app=http://127.0.0.1:8446/tray.html") {
		t.Errorf("面板该开在我们自己那页小面板上：%q", lines[0])
	}
	// 独立配置目录是「窗口属于本进程、于是 pid 当数」的前提；写成 rootDir 本身（复用用户配置）
	// 会让 spawn 出去的命令被已有浏览器进程接管并立刻退出，第二次点击就再开一扇。
	if want := "--user-data-dir=" + tray.PanelProfileDir(fx.config.RootDir()); !strings.Contains(lines[0], want) {
		t.Errorf("面板配置目录该是数据根下那个独立目录，得到 %q（期望含 %q）", lines[0], want)
	}
	// 第二次、第三次点击不该再起进程，而该把那一扇带到前台。
	if n := len(fx.fgPids); n != 2 {
		t.Errorf("复用该走「带到前台」这条路，调了 %d 次（pids=%v）", n, fx.fgPids)
	}
}

// ── 生命周期 ─────────────────────────────────────────────────────────

// TestTrayHidesConsoleOnlyAfterIconIsUp 藏控制台是唯一一件「托盘没起来就做会很糟」的动作：
// 没有桌面会话的机器上（服务会话、断开的远程桌面）shell 会拒绝登记，
// 那一刻先把窗口藏掉，用户得到的是一个既没图标也没输出的服务进程。
func TestTrayHidesConsoleOnlyAfterIconIsUp(t *testing.T) {
	fx := newFixture(t)
	fx.start(t, nil, nil)
	if fx.hideN != 0 {
		t.Fatalf("图标还没挂上就藏了控制台（%d 次）", fx.hideN)
	}
	if fx.deps.OnReady == nil {
		t.Fatal("没接 OnReady：控制台永远不会被藏起来，--tray 等于没起作用")
	}
	fx.deps.OnReady()
	if fx.hideN != 1 {
		t.Errorf("图标挂上后该藏一次控制台，得到 %d", fx.hideN)
	}
}

// 藏不住只是难看（窗口留着），不该把托盘或服务弄停。
func TestTrayHideConsoleFailureIsContained(t *testing.T) {
	fx := newFixture(t)
	fx.hideR = errors.New("窗口藏不住")
	fx.start(t, nil, nil)
	fx.deps.OnReady() // 不该 panic，也不该有第二次
	if fx.hideN != 1 {
		t.Errorf("该只试过一次的：%d", fx.hideN)
	}
}

// TestTrayFailureNeverStopsServing 托盘这一层的任何失败都只能是降级：
// 服务才是被装起来的那个东西，一层壳没资格让它退出。
func TestTrayFailureNeverStopsServing(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(context.Context, tray.Deps) error
	}{
		{"本平台无托盘形态", func(context.Context, tray.Deps) error { return tray.ErrUnsupported }},
		{"没有桌面会话", func(context.Context, tray.Deps) error {
			return errors.New("等不到托盘就绪（5s 内没有回执）——这个会话里可能没有通知区域")
		}},
		{"消息循环提前结束", func(context.Context, tray.Deps) error {
			return errors.New("托盘的消息循环提前结束（shell 注销或图标被系统摘掉），服务本身不受影响")
		}},
		{"接线漏项", func(context.Context, tray.Deps) error { return errors.New("tray: 没接线 Quit") }},
		{"正常收尾", func(ctx context.Context, _ tray.Deps) error { <-ctx.Done(); return ctx.Err() }},
	} {
		fx := newFixture(t)
		h := fx.start(t, func() {}, tc.run)
		done := make(chan struct{})
		go func() { h.Shutdown(time.Second); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s：Shutdown 卡住了", tc.name)
		}
	}
}

// TestTrayDegradationMessagesStayDistinct 三种「没有图标」的说法必须各走各的分支。
//
// 为什么用静态形状而不是抓日志：日志是异步落笔的（emit 只投递给写线程），在单测里抓住它
// 要么靠 sleep、要么靠全局 FlushLog —— FlushLog 从 #86 起按状态判、可重复冲（旧接线是
// sync.Once，别的用例先跑过就永久失效），但它冲的是**全进程那一份** writer：单测里冲它
// 就等于替别的用例一起排空，三条分支各说各的话时仍然分不出哪一行是谁那一支说的。
// 两条判据各有其真实后果：把「被宿主取消」说成「本平台没有托盘形态」，是让人在关闭日志里
// 找一个不存在的故障；把真故障说成正常收尾，是只在别人机器上暴露的那一种。
// （日志**文本**的判据留给 e2e 那一族：服务端把同一行镜像进 <rootDir>/log/server.log，读它没有竞态。）
func TestTrayDegradationMessagesStayDistinct(t *testing.T) {
	cli := codeOf(t, "tray_cli.go")
	for _, want := range []string{"case errors.Is(err, tray.ErrUnsupported):", "case errors.Is(err, context.Canceled):", "default:"} {
		if !strings.Contains(cli, want) {
			t.Errorf("降级分支少了 %s（三种情况必须各说各的）", want)
		}
	}
	// 被取消与「本平台无托盘形态」若被并回同一条 ||，上面那两种后果就会同时发生。
	if strings.Contains(cli, "errors.Is(err, tray.ErrUnsupported) || errors.Is(err, context.Canceled)") {
		t.Error("取消与「无托盘形态」并成了同一条分支：正常退出会在日志里被说成平台不支持")
	}
}

// TestTrayShutdownStopsLoopThenClosesPanel 退出序列：先取消消息循环（图标在那里摘掉），
// 再收面板窗口。反过来的话 shell 手里会留下一条指向死窗口的登记 —— 一枚关不掉的幽灵图标。
func TestTrayShutdownStopsLoopThenClosesPanel(t *testing.T) {
	fx := newFixture(t)
	var order []string
	h := fx.start(t, nil, func(ctx context.Context, d tray.Deps) error {
		order = append(order, "loop")
		<-ctx.Done()
		order = append(order, "loop-ended")
		return ctx.Err()
	})
	st := tray.State{Serving: true, BaseURL: "http://127.0.0.1:8446"}
	if err := fx.deps.ShowPanel(st); err != nil {
		t.Fatal(err)
	}
	if n := len(fx.book.lines()); n != 1 {
		t.Fatalf("面板窗口没起来：%v", fx.book.lines())
	}
	h.Shutdown(time.Second)
	if got := fx.book.killed(); got != 1 {
		t.Errorf("面板进程没被收掉（Close 调了 %d 次）", got)
	}
	if strings.Join(order, ",") != "loop,loop-ended" {
		t.Errorf("消息循环不是被取消后自己收尾的：%v", order)
	}
}

// 托盘卡住时不能把整条关闭流程挂死：右键菜单正开在屏幕上时，
// shell 要等那段菜单轨道结束才让循环退出 —— 那是等不到的。
func TestTrayShutdownGivesUpAfterWait(t *testing.T) {
	fx := newFixture(t)
	env := fx.env
	env.run = func(context.Context, tray.Deps) error { select {} } // 永不收尾
	h := startTray(env, trayOptions{
		Config: fx.config,
		Auto:   fx.auto,
		Status: func() (bool, string) { return true, "http://x" },
		Quit:   func() {},
	})
	start := time.Now()
	h.Shutdown(30 * time.Millisecond)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("没有按上限放手（耗时 %v）", elapsed)
	}
}

// 没开 --tray 时宿主手里那张收据是 nil，收尾那一步要能原样跳过。
func TestTrayHandleNilIsQuiet(t *testing.T) {
	var h *trayHandle
	h.Shutdown(time.Millisecond) // 不该 panic
}

// ── 退出走那一条唯一的序列 ──────────────────────────────────────────

// TestNonBlockingQuitUsesTheSignalPath 「托盘按退出」必须回到那一条唯一的退出序列
// （翻未就绪 → 收托盘 → 停服务 → 释放实例锁 → flush 日志）。
// 从别处另开一条 os.Exit 必漏步骤，而漏掉的那一步（比如没释放锁）只在别人的机器上暴露。
func TestNonBlockingQuitUsesTheSignalPath(t *testing.T) {
	sig := make(chan os.Signal, 1)
	nonBlockingQuit(sig)()
	select {
	case s := <-sig:
		if s != syscall.SIGTERM {
			t.Errorf("该发 SIGTERM，得到 %v", s)
		}
	default:
		t.Fatal("没有发出停止信号")
	}
}

// 通道此刻没人读（已经在关闭序列里了）时，发消息那一下不能把托盘冻住。
// 这一条最阴：症状是「图标还在，什么都按不动」，而日志里一行都没有。
func TestNonBlockingQuitNeverBlocks(t *testing.T) {
	sig := make(chan os.Signal) // 无缓冲、无人读
	quit := nonBlockingQuit(sig)
	done := make(chan struct{})
	go func() {
		for i := 0; i < 5; i++ {
			quit()
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Quit 阻塞在一个没人读的通道上：托盘消息循环会被冻在这里")
	}
}

// codeOf 交出「只剩代码」的一份文本：注释全部剥掉，位置按 go 自己的打印器规范化。
//
// 静态围栏必须读代码而不是读原文：这一族的每一条「不要那样写」都在邻近的注释里被解释过一遍，
// 按原文搜等于把自己的说明文本当成判据 —— impl.go 里那句「而不是 a.Server.Port()」就同时命中
// 正反两种写法，一条永远为真的围栏比没有围栏更糟（它还会挡住真正该改的那一次）。
func codeOf(t *testing.T, path string) string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatalf("解析 %s 失败：%v", path, err)
	}
	f.Comments = nil // 打印器按这张表插注释，清空即剥掉
	var sb strings.Builder
	if err := printer.Fprint(&sb, token.NewFileSet(), f); err != nil {
		t.Fatalf("打印 %s 失败：%v", path, err)
	}
	return sb.String()
}

// TestTrayWiringReadsTheRealListeningPort 静态围栏：托盘拿到的端口必须与注册那条路由、
// 装配服务时用的是**同一个值**。各取一次的写法（一次 listenPort、一次 a.Server.Port()）
// 在随机端口模式下会分叉：Server.Port() 给的是系统临时分配的口，
// 拿它去判「能不能登记」就把「随机端口不该登记」那道闸门绕过去了 —— 后果是明天开机起来一个
// 谁也对不上的地址，而界面上那个开关此刻还是绿的。
func TestTrayWiringReadsTheRealListeningPort(t *testing.T) {
	src := codeOf(t, "impl.go")
	i := strings.Index(src, "Build(config, config.DBPath(), listenPort, desktopOn, desktopFlags...)")
	j := strings.Index(src, "handler.NewDesktopAutostartHandler(config, listenPort, desktopFlags...)")
	k := strings.Index(src, "a.Server.Port()")
	if i < 0 || j < 0 {
		t.Fatalf("装配或托盘没再用同一个 listenPort：Build=%d Auto=%d", i, j)
	}
	if k >= 0 {
		t.Errorf("服务模式不该改用 a.Server.Port()（随机端口模式下它是临时分配的口）：%s", src[k:min(k+60, len(src))])
	}
	if j < i {
		t.Errorf("托盘的 handler 建在 Build 之前？此刻 listenPort 还没算出来")
	}
	// 另一头：注册路由用的必须是 Deps.Port，而 Deps.Port 用的必须是 Build 的 port 形参。
	web, err := os.ReadFile("../web/factory.go")
	if err != nil {
		t.Fatalf("读 web/factory.go 失败：%v", err)
	}
	if !strings.Contains(codeOf(t, "../web/factory.go"), "NewDesktopAutostartHandler(d.Config, d.Port, d.DesktopFlags...)") {
		t.Error("HTTP 面换端口来源了：这条围栏与 impl.go 的接线要同批改")
	}
	if !strings.Contains(string(web), "d.Port") {
		t.Error("web/factory.go 里没有 d.Port 这个来源了，上面的成对判据要一起改")
	}
}

// TestTrayServesOnlyWhenAskedAndStopsInOrder 静态围栏，钉住服务模式里的三处顺序。
//
// 三条各有一个「只在别人机器上暴露」的后果：--tray 没被摘在分派处（冒烟模式拿到一份脏参数）、
// 托盘没在 trayOn 之后才起（不带 --tray 的部署会多一个 goroutine 和一次浏览器查找）、
// 收尾顺序倒了（先停服务再收托盘 = 屏幕上留一枚还点得动的图标，指向一个没人听的端口；
// 先收托盘再把 serving 翻成假 = 中间那一次刷新会画出「已就绪 + 空地址」）。
func TestTrayServesOnlyWhenAskedAndStopsInOrder(t *testing.T) {
	run := codeOf(t, "impl.go")
	strip := "trayReq, rest, err := trayRequest(rest)"
	// 守卫与调用要**成对相邻**地钉：impl.go 里有两处 `if trayOn {`（冒烟那一处只是报「不生效」），
	// 单钉守卫会被另一处顶掉 —— 字符串在场不等于接线生效。
	gate := "if trayOn {\n\t\ttrayH = startTray(defaultTrayEnv(), trayOptions{"
	for _, want := range []string{strip, "s.runServe(rest, trayOn, windowOn)", gate, "trayH.Shutdown(trayShutdownWait)"} {
		if !strings.Contains(run, want) {
			t.Errorf("服务模式少了这一句接线：%s", want)
		}
	}
	i := strings.Index(run, "serving.Store(false)")
	j := strings.Index(run, "trayH.Shutdown(trayShutdownWait)")
	k := strings.Index(run, "a.Server.Stop()")
	if i < 0 || j < 0 || k < 0 {
		t.Fatalf("关闭序列少了某一步：serving=%d tray=%d stop=%d", i, j, k)
	}
	if !(i < j && j < k) {
		t.Errorf("关闭顺序倒了，应为 未就绪 → 收托盘 → 停服务，得到 %d/%d/%d", i, j, k)
	}
	// --tray 必须在分派到任何模式之前被摘掉：否则冒烟入口会拿到一份含 --tray 的参数，
	// 而 rest 不回写等于把开关原样留给配置层（同一族 --autostart 撞过，台账 AC4）。
	if strings.Index(run, strip) > strings.Index(run, "if smoke {") {
		t.Error("--tray 摘得比冒烟分派还晚，RunSmoke 会看到一个天外来客参数")
	}
}

// TestEntryPointFlushesLogBeforeExit 钉住「os.Exit 之前先 FlushLog」那一句。
//
// 为什么值得单独一格：日志是**异步**投给 writer 的，而 os.Exit 不跑 defer —— 少了这一句，
// 退出点之前那几条「启动失败: …」一个字都不会落在屏幕上，退出码却照旧是 1。
// 表现就是「双击没反应」，而这正是 --tray / --autostart 这一族最容易被报成「程序坏了」的
// 坏法：它没坏，只是把唯一一句解释丢了。（本格由 e2e/run_tray.sh 的参数段第一次抓出来。）
//
// 判据取相邻成对：单查 "common.FlushLog()" 在场撑不住 —— 那句在 impl.go 的收尾路径里好几处。
func TestEntryPointFlushesLogBeforeExit(t *testing.T) {
	main := codeOf(t, "../../cmd/server/main.go")
	code := strings.Index(main, "code := launcher.Run(")
	flush := strings.Index(main, "common.FlushLog()")
	exit := strings.Index(main, "os.Exit(code)")
	if code < 0 || flush < 0 || exit < 0 {
		t.Fatalf("入口形状认不出（取码=%d flush=%d 退出=%d）：退出点不再收在一处，日志何时落盘没人知道", code, flush, exit)
	}
	if !(code < flush && flush < exit) {
		t.Errorf("FlushLog 不在「取到退出码」与「os.Exit」之间（%d/%d/%d）—— 早退路径的日志会整批丢", code, flush, exit)
	}
	// 退出码一旦被内联回 os.Exit(launcher.Run(...))，就没有任何一处能 flush 了 —— 正是原来的形状
	if strings.Contains(main, "os.Exit(launcher.Run(") {
		t.Error("退出码又被内联进 os.Exit：那条路上没有 flush 的位置")
	}
}
