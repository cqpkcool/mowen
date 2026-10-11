package tray

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeProc 是面板进程的记录版：它把「在不在」「关没关」变成两个可以被测试随意扳动的开关。
//
// 面板的三条核心规矩（只起一个 / 活着只带前台 / 死了才重起）全都要靠「一个进程结束」这个
// 事件才能观察到，而真进程的结束时机我们说了不算，所以这里做成字段。
type fakeProc struct {
	pid     int
	alive   bool
	killed  int
	dyingOn error
}

func (f *fakeProc) Pid() int     { return f.pid }
func (f *fakeProc) Alive() bool  { return f.alive }
func (f *fakeProc) Close() error { f.killed++; f.alive = false; return f.dyingOn }

// spawnBook 是一次测试里的启动器：记下每次 spawn 的命令行，按需返回进程或错误。
type spawnBook struct {
	calls  []string
	procs  []*fakeProc
	errs   []error
	next   int
	fgPids []int
}

func (b *spawnBook) launcher() ProcessLauncher {
	return func(exe string, args []string) (Proc, error) {
		b.calls = append(b.calls, exe+" "+strings.Join(args, " "))
		i := b.next
		b.next++
		if i < len(b.errs) && b.errs[i] != nil {
			return nil, b.errs[i]
		}
		var p *fakeProc
		if i < len(b.procs) {
			p = b.procs[i]
		} else {
			p = &fakeProc{pid: 1000 + i, alive: true}
		}
		b.procs = append(b.procs, p)
		return p, nil
	}
}

func (b *spawnBook) foreground() func(int) error {
	return func(pid int) error {
		b.fgPids = append(b.fgPids, pid)
		return nil
	}
}

func goodSpec() PanelSpec {
	return PanelSpec{Exe: `C:\Edge\msedge.exe`, URL: "http://127.0.0.1:8420/", ProfileDir: `D:\data\tray-profile`}
}

// TestPanelShowSpawnsExactlyOnce 钉住桌面应用的那条常识：连点托盘不许攒出一排窗口。
func TestPanelShowSpawnsExactlyOnce(t *testing.T) {
	book := &spawnBook{}
	p := NewMainWindow(book.launcher(), book.foreground())
	for i := 0; i < 5; i++ {
		if err := p.Show(goodSpec()); err != nil {
			t.Fatalf("第 %d 次 Show 失败: %v", i+1, err)
		}
	}
	if len(book.calls) != 1 {
		t.Fatalf("五次点击起了 %d 个进程，应为 1：%v", len(book.calls), book.calls)
	}
	if len(book.fgPids) != 4 {
		t.Fatalf("后四次应各自把窗口带到前台，实际 %d 次", len(book.fgPids))
	}
	for _, pid := range book.fgPids {
		if pid != book.procs[0].pid {
			t.Fatalf("带到前台的 pid = %d，不是当前那个窗口的 %d", pid, book.procs[0].pid)
		}
	}
}

// TestPanelRespawnsAfterTheWindowDies 用户自己关掉面板之后必须还能再召回来。
//
// 反向的缺陷（留着死 pid 当成还活着）表现是「点托盘再也没反应，但也没报错」——
// 正是本族最难查的那一类，所以这一格要单独钉。
func TestPanelRespawnsAfterTheWindowDies(t *testing.T) {
	book := &spawnBook{}
	p := NewMainWindow(book.launcher(), book.foreground())
	if err := p.Show(goodSpec()); err != nil {
		t.Fatal(err)
	}
	book.procs[0].alive = false
	if p.Visible() {
		t.Fatal("进程已经死了，Visible 还说在")
	}
	if err := p.Show(goodSpec()); err != nil {
		t.Fatal(err)
	}
	if len(book.calls) != 2 {
		t.Fatalf("窗口死后再 Show 应重起一个，实际 spawn 次数 = %d", len(book.calls))
	}
	if !p.Visible() {
		t.Fatal("重起之后 Visible 应为真")
	}
}

// TestPanelRespawnsWhenTheProcessLingersWithoutAWindow 钉住真机 2026-10-08 那三个 WARN：
// 浏览器进程 lingering（Alive 仍真）但名下没有可见窗口时，Show 不许只报错 —— 留着这个 pid，
// 此后每一次点击都落到同一次失败上，菜单上那一行永久变灰（字面上是亮的，点下去永远没反应）。
// 正确动作是忘掉它、收掉它、重起一张。
func TestPanelRespawnsWhenTheProcessLingersWithoutAWindow(t *testing.T) {
	book := &spawnBook{}
	fgCalls := 0
	fg := func(pid int) error {
		fgCalls++
		if fgCalls == 1 {
			// 第一次复用：进程 lingering，名下无窗 —— 这正是 ForegroundByPID 在真机上交回的那一句。
			return fmt.Errorf("进程 %d 没有可见窗口，面板可能已经被关掉: %w", pid, ErrNoVisibleWindow)
		}
		return nil
	}
	p := NewMainWindow(book.launcher(), fg)
	if err := p.Show(goodSpec()); err != nil {
		t.Fatal(err)
	}
	if len(book.calls) != 1 {
		t.Fatalf("第一次 Show 应起一个进程，实际 %d", len(book.calls))
	}
	// 第二次：Alive 仍真，带回前台报没有可见窗口 —— 必须重起，而不是报错。
	if err := p.Show(goodSpec()); err != nil {
		t.Fatalf("僵尸进程那一次 Show 该重起一张而不是报错，得到 %v", err)
	}
	if len(book.calls) != 2 {
		t.Fatalf("应重起一个进程，实际 spawn = %d", len(book.calls))
	}
	if got := book.procs[0].killed; got != 1 {
		t.Fatalf("旧的无窗进程该被收掉，实际杀了 %d 次（不收就是每点一次漏一个进程）", got)
	}
	if !p.Visible() {
		t.Fatal("重起之后 Visible 应为真")
	}
	// 第三次：新进程活着且带回前台成功 → 复用，不重起。
	if err := p.Show(goodSpec()); err != nil {
		t.Fatal(err)
	}
	if len(book.calls) != 2 {
		t.Fatalf("复用时不许重起，实际 spawn = %d", len(book.calls))
	}
	if fgCalls != 2 {
		t.Fatalf("第三次 Show 该走带到前台（共问 %d 次，应为 2）", fgCalls)
	}
}

// TestPanelKeepsTheWindowWhenForegroundIsOnlyDenied 前台锁拒绝（窗口还在、任务栏在闪）时，
// Show 必须原样报错、不许重起：杀掉一扇好窗再起一扇，用户会看到窗口闪一下没了又多一扇，
// 而那一扇本来点一下任务栏就回来了。
func TestPanelKeepsTheWindowWhenForegroundIsOnlyDenied(t *testing.T) {
	book := &spawnBook{}
	denied := errors.New("SetForegroundWindow 被拒绝（前台锁）：窗口 1000")
	p := NewMainWindow(book.launcher(), func(pid int) error { return denied })
	if err := p.Show(goodSpec()); err != nil {
		t.Fatal(err)
	}
	err := p.Show(goodSpec())
	if err == nil || !strings.Contains(err.Error(), "前台锁") {
		t.Fatalf("前台锁拒绝要原样报出来，得到 %v", err)
	}
	if len(book.calls) != 1 {
		t.Fatalf("窗口还在时不许重起，实际 spawn = %d", len(book.calls))
	}
	if got := book.procs[0].killed; got != 0 {
		t.Fatalf("好端端的进程被杀了 %d 次", got)
	}
	if !p.Visible() {
		t.Fatal("报错之后记账不能丢：那个进程还活着，Visible 应为真")
	}
}

// TestPanelWithoutForegroundToolNeverReopens 本平台带不了前台时，**什么也不做**，
// 而不是「既然带不了那就开一个新的」。
func TestPanelWithoutForegroundToolNeverReopens(t *testing.T) {
	book := &spawnBook{}
	p := NewMainWindow(book.launcher(), nil)
	if err := p.Show(goodSpec()); err != nil {
		t.Fatal(err)
	}
	if err := p.Show(goodSpec()); err != nil {
		t.Fatalf("没有前台手段时第二次 Show 不该报错，却得到 %v", err)
	}
	if len(book.calls) != 1 {
		t.Fatalf("第二次 Show 起了第二个窗口（spawn=%d），应为复用", len(book.calls))
	}
}

func TestPanelCloseKillsOnlyAnAliveProcess(t *testing.T) {
	book := &spawnBook{}
	p := NewMainWindow(book.launcher(), book.foreground())
	if err := p.Close(); err != nil {
		t.Fatalf("没有窗口时 Close 不该报错: %v", err)
	}
	if err := p.Show(goodSpec()); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if got := book.procs[0].killed; got != 1 {
		t.Fatalf("Close 应杀掉那一个进程，实际杀了 %d 次", got)
	}
	if p.Visible() {
		t.Fatal("Close 之后 Visible 应为假")
	}
	// 再关一次：托盘退出路径上可能连着走两次（显式 Close + defer），不能杀空气。
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if len(book.calls) != 1 {
		t.Fatalf("Close 不该顺手起窗口，spawn = %d", len(book.calls))
	}
}

func TestPanelCloseReportsKillFailure(t *testing.T) {
	book := &spawnBook{procs: []*fakeProc{{pid: 7, alive: true, dyingOn: errors.New("拒绝访问")}}}
	p := NewMainWindow(book.launcher(), book.foreground())
	if err := p.Show(goodSpec()); err != nil {
		t.Fatal(err)
	}
	err := p.Close()
	if err == nil || !strings.Contains(err.Error(), "拒绝访问") {
		t.Fatalf("杀不掉进程必须把系统的话带出来，得到 %v", err)
	}
}

// TestPanelShowRefusesIncompleteSpec 三条输入缺任何一条都不能 spawn。
//
// 特别是空的 ProfileDir：那会起一个「属于用户默认浏览器配置」的进程，
// 我们的 pid 立刻失效（命令被已有实例接管），记账从此失真，窗口一路堆下去。
func TestPanelShowRefusesIncompleteSpec(t *testing.T) {
	cases := []struct{ name, exe, url, dir string }{
		{"缺可执行文件", "", goodSpec().URL, goodSpec().ProfileDir},
		{"缺地址", goodSpec().Exe, "", goodSpec().ProfileDir},
		{"缺配置目录", goodSpec().Exe, goodSpec().URL, "   "},
	}
	for _, c := range cases {
		book := &spawnBook{}
		p := NewMainWindow(book.launcher(), book.foreground())
		err := p.Show(PanelSpec{Exe: c.exe, URL: c.url, ProfileDir: c.dir})
		if err == nil {
			t.Fatalf("%s：规格不全也返回了成功", c.name)
		}
		if len(book.calls) != 0 {
			t.Fatalf("%s：规格不全却 spawn 了进程 %v", c.name, book.calls)
		}
	}
}

func TestPanelShowWithoutLauncherFailsLoudly(t *testing.T) {
	p := NewMainWindow(nil, nil)
	err := p.Show(goodSpec())
	if err == nil || !strings.Contains(err.Error(), "启动器") {
		t.Fatalf("没接启动器要说出原因，得到 %v", err)
	}
}

func TestPanelShowPropagatesSpawnFailure(t *testing.T) {
	book := &spawnBook{errs: []error{errors.New("找不到文件")}}
	p := NewMainWindow(book.launcher(), book.foreground())
	err := p.Show(goodSpec())
	if err == nil || !strings.Contains(err.Error(), "找不到文件") {
		t.Fatalf("spawn 失败要原样报出来，得到 %v", err)
	}
	if p.Visible() {
		t.Fatal("spawn 失败了却记账说有窗口")
	}
	// 上一次失败不能把面板永久钉死：下一次 Show 还要再试。
	if err := p.Show(goodSpec()); err != nil {
		t.Fatalf("第二次 Show 应重新尝试，得到 %v", err)
	}
	if len(book.calls) != 2 {
		t.Fatalf("spawn 次数 = %d，应为 2", len(book.calls))
	}
}

// TestShowCarriesURLAndProfileDir 钉住「spawn 用的命令行确实来自 spec」。
// 记账假启动器只吃字符串，命令行拼错在这层是看不见的 —— 所以这里显式比对。
func TestShowCarriesURLAndProfileDir(t *testing.T) {
	book := &spawnBook{}
	p := NewMainWindow(book.launcher(), book.foreground())
	if err := p.Show(goodSpec()); err != nil {
		t.Fatal(err)
	}
	got := book.calls[0]
	for _, want := range []string{"--app=" + goodSpec().URL, "--user-data-dir=" + goodSpec().ProfileDir, "--window-size=1280x860"} {
		if !strings.Contains(got, want) {
			t.Fatalf("命令行缺少 %s：\n%s", want, got)
		}
	}
	if !strings.HasPrefix(got, goodSpec().Exe+" --app=") {
		t.Fatalf("--app 必须是第一个参数，否则浏览器会先开一个默认标签页：\n%s", got)
	}
}

// TestMainWindowUsesItsOwnCommandLine 主界面那一张管理器拼出去的是 MainCommand 那条。
//
// 「打开主界面」得到的是一扇与原生壳同尺寸的窗，而且加载的是调用方递来的地址 ——
// 尺寸或地址那一格写错的话，一切看起来都对，除了大小或页面。所以判据吃这两格。
func TestMainWindowUsesItsOwnCommandLine(t *testing.T) {
	book := &spawnBook{}
	w := NewMainWindow(book.launcher(), book.foreground())
	spec := PanelSpec{Exe: `C:\Edge\msedge.exe`, URL: "http://127.0.0.1:8446/", ProfileDir: `D:\data\tray-profile-main`}
	if err := w.Show(spec); err != nil {
		t.Fatal(err)
	}
	got := book.calls[0]
	for _, want := range []string{"--app=http://127.0.0.1:8446/", "--user-data-dir=D:\\data\\tray-profile-main", "--window-size=1280x860"} {
		if !strings.Contains(got, want) {
			t.Fatalf("主界面命令行缺少 %s：\n%s", want, got)
		}
	}
	if strings.Contains(got, "392x560") {
		t.Fatalf("主界面走成了那条旧的窄窗命令行：%s", got)
	}
}

// TestTheTwoWindowManagersDoNotShareState 两个管理器实例各记各的那一张窗。
//
// 这是「一个管理器只记一张窗」那条承诺的取证方式：如果哪天把记账挪到包级变量
// （看起来只是省了一次构造），第二个实例的第二次 Show 会把第一个实例起的那张当成
// 「已经在显示了」，于是点「打开主界面」得到的是上一张窗的前台，而不是一张新窗 ——
// 复用逻辑完全正常，只是复用错了对象。
// 判据因此不是「有没有第二个进程」那么弱：两边各自 Show 两次，spawn 必须是 2 而不是 1，
// 且每一边第二次都走「带到前台」而不是重起。
func TestTheTwoWindowManagersDoNotShareState(t *testing.T) {
	book := &spawnBook{}
	first, second := NewMainWindow(book.launcher(), book.foreground()), NewMainWindow(book.launcher(), book.foreground())
	for i := 0; i < 2; i++ {
		if err := first.Show(goodSpec()); err != nil {
			t.Fatal(err)
		}
	}
	if !first.Visible() {
		t.Fatal("第一张窗该是活的")
	}
	for i := 0; i < 2; i++ {
		if err := second.Show(mainSpec()); err != nil {
			t.Fatal(err)
		}
	}
	if !second.Visible() {
		t.Fatal("第二张窗该是活的")
	}
	if len(book.calls) != 2 {
		t.Fatalf("两扇窗各 Show 两次应有 2 个进程，实际 %d：%v", len(book.calls), book.calls)
	}
	if n := len(book.fgPids); n != 2 {
		t.Fatalf("每边第二次该复用而不是重起（带到前台 2 次），实际 %d 次：%v", n, book.fgPids)
	}
	// 各自收各自的：Close 第一张不许把第二张一起杀掉。
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if first.Visible() || !second.Visible() {
		t.Errorf("Close 只该收自己那一张：first=%v second=%v", first.Visible(), second.Visible())
	}
	if got := book.procs[1].killed; got != 0 {
		t.Errorf("收第一张时把第二个进程也杀了（killed=%d）：两个实例共用了一份记账", got)
	}
}

func mainSpec() PanelSpec {
	return PanelSpec{Exe: `C:\Edge\msedge.exe`, URL: "http://127.0.0.1:8420/", ProfileDir: `D:\data\tray-profile-main`}
}

// TestSpawnLauncherNoticesRealProcessExit 用真进程验证 Alive 的读法。
//
// 这一格是那条「绝不在 Alive 里 Wait」的规矩唯一的守门人：如果哪天有人改回
// cmd.Wait() 直调，测试线程会一直挂到进程结束 —— 而在生产里挂住的是托盘消息循环，
// 整个托盘连同图标一起冻死，且不带一行日志。
func TestSpawnLauncherNoticesRealProcessExit(t *testing.T) {
	exe, args := shortLivedCommand()
	proc, err := SpawnLauncher(exe, args)
	if err != nil {
		t.Fatalf("起一个只活一下的进程都失败（%s %v）: %v", exe, args, err)
	}
	if proc.Pid() <= 0 {
		t.Fatalf("Pid 应为正整数，得到 %d", proc.Pid())
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if !proc.Alive() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("进程早就退出了，Alive 仍然返回真 —— Wait 的记账没起作用")
}

// shortLivedCommand 挑一条「起来就自己结束」的系统命令，三个平台各给一种。
func shortLivedCommand() (string, []string) {
	if runtime.GOOS == "windows" {
		return "cmd.exe", []string{"/d", "/c", "exit"}
	}
	return "/bin/sh", []string{"-c", "exit"}
}

// TestOSProcCloseAfterExitIsNil 进程已经退出后再 Close 必须是 nil 而不是「杀一个不存在的 pid」。
//
// 托盘退出路径上 Close 一定会走到（甚至走两次），若它对已退出的窗口报错，
// 用户看到的最后一条信息就是一句没意义的失败。
func TestOSProcCloseAfterExitIsNil(t *testing.T) {
	exe, args := shortLivedCommand()
	proc, err := SpawnLauncher(exe, args)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for proc.Alive() {
		if time.Now().After(deadline) {
			t.Fatal("进程没在时限内退出，无法验证退出后的 Close")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := proc.Close(); err != nil {
		t.Fatalf("对已退出的进程 Close 报错: %v", err)
	}
}
