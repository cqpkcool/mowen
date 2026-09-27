package tray

import (
	"errors"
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
	return PanelSpec{Exe: `C:\Edge\msedge.exe`, URL: "http://127.0.0.1:8420/tray.html", ProfileDir: `D:\data\tray-profile`}
}

// TestPanelShowSpawnsExactlyOnce 钉住桌面应用的那条常识：连点托盘不许攒出一排窗口。
func TestPanelShowSpawnsExactlyOnce(t *testing.T) {
	book := &spawnBook{}
	p := NewPanel(book.launcher(), book.foreground())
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
	p := NewPanel(book.launcher(), book.foreground())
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

// TestPanelWithoutForegroundToolNeverReopens 本平台带不了前台时，**什么也不做**，
// 而不是「既然带不了那就开一个新的」。
func TestPanelWithoutForegroundToolNeverReopens(t *testing.T) {
	book := &spawnBook{}
	p := NewPanel(book.launcher(), nil)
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
	p := NewPanel(book.launcher(), book.foreground())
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
	p := NewPanel(book.launcher(), book.foreground())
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
		p := NewPanel(book.launcher(), book.foreground())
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
	p := NewPanel(nil, nil)
	err := p.Show(goodSpec())
	if err == nil || !strings.Contains(err.Error(), "启动器") {
		t.Fatalf("没接启动器要说出原因，得到 %v", err)
	}
}

func TestPanelShowPropagatesSpawnFailure(t *testing.T) {
	book := &spawnBook{errs: []error{errors.New("找不到文件")}}
	p := NewPanel(book.launcher(), book.foreground())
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

// TestPanelCommandCarriesURLAndProfileDir 钉住「spawn 用的命令行确实来自 spec」。
// 记账假启动器只吃字符串，命令行拼错在这层是看不见的 —— 所以这里显式比对。
func TestPanelCommandCarriesURLAndProfileDir(t *testing.T) {
	book := &spawnBook{}
	p := NewPanel(book.launcher(), book.foreground())
	if err := p.Show(goodSpec()); err != nil {
		t.Fatal(err)
	}
	got := book.calls[0]
	for _, want := range []string{"--app=" + goodSpec().URL, "--user-data-dir=" + goodSpec().ProfileDir, "--window-size=392x560"} {
		if !strings.Contains(got, want) {
			t.Fatalf("命令行缺少 %s：\n%s", want, got)
		}
	}
	if !strings.HasPrefix(got, goodSpec().Exe+" --app=") {
		t.Fatalf("--app 必须是第一个参数，否则浏览器会先开一个默认标签页：\n%s", got)
	}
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
