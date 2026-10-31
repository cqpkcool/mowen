package qdrant

// 本机向量库进程管理器的用例。
//
// 这一族失败全发生在「按下按钮之后」，而最贵的两条在真机上根本量不到：
//   - 「端口上已经有人应答时绝不拉起第二个」——一个进程占不住两个端口，拿真 exe 试一次的
//     代价是把用户那份库盖住（本机实测：一份 0.0.0.0:6333 在听时，第二实例仍能把回环地址抢走）。
//   - 「只停自己起的那一个」——试错的代价是别人的程序没了。
// 所以进程那一步换成假句柄、HTTP 那一路换成假服务端，**判据本身照跑**：端口是真空着/真空着，
// 起与停的时序、等就绪途中发现孩子退了、集合那一趟 N+1，全是产品码在走。
//
// 两格刻意数「有没有走到产品码」而不是只看回包，因为回包会替错误的实现说话：
//   - newProc 被调了几次：端口闸如果挪到 exec 之后，那句「已经有进程在监听」照样说得出口，
//     而第二个实例已经起来了。
//   - 单个集合详情请求的次数：面板每开一次把每发重试三遍，说的还是同一句话，但用户多等十几秒。

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/kb"
)

// procSpec 假进程的行为：一次 Start 该做什么、被 Kill 之后端口还应不应答。
type procSpec struct {
	pid      int
	startErr error
	waitErr  error // Wait 的返回值：真进程非零退出就是这个形状，落成 ExitReason
	// serve 起来就把假服务端开在那个端口上——这是「真的应答了 /readyz」唯一的诚实画法，
	// 而不是让测试自己假装就绪（那样等就绪那一段就没被走过）。
	serve       bool
	exitOnStart bool // 起来就退（config.yaml 被改坏就是这个形状）
	keepsPort   bool // 被杀掉之后端口仍在应答（还有第二个实例的形状）
	// waitDelay 是「孩子已经退了，但父侧那次 Wait 还没回来」的窗口长度。真进程就是这么一段：
	// Wait 没返回之前 ProcessState 恒为 nil，手里那句「还在跑」判据也照旧说是。
	// 不设这一格，Start 失败时读动手前那份快照也能蒙对（本例的快照恰好同为 Owned=false）。
	waitDelay time.Duration
}

// fakeProc procHandle 的替身。Start/Kill 都跑在调用方那一只 goroutine 上（产品码如此），
// 只有 Wait 被产品码放进 goroutine，所以计数器仍要上锁。
type fakeProc struct {
	env  *localEnv
	spec procSpec

	mu        sync.Mutex
	starts    int
	kills     int
	gotExe    string
	gotDir    string
	closePort func()
	exited    chan struct{}
	reap      sync.Once
}

func (p *fakeProc) Start() error {
	p.mu.Lock()
	p.starts++
	p.mu.Unlock()
	if p.spec.startErr != nil {
		return p.spec.startErr
	}
	if p.spec.serve {
		p.setPort(serveFakeQdrant(p.env.t, p.env.f, p.env.port))
	}
	if p.spec.exitOnStart {
		p.exit()
	}
	return nil
}

func (p *fakeProc) Pid() int { return p.spec.pid }

func (p *fakeProc) Kill() error {
	p.mu.Lock()
	p.kills++
	p.mu.Unlock()
	if !p.spec.keepsPort {
		p.closeAndForget()
	}
	p.exit()
	return nil
}

// Wait 阻塞到孩子真的结束（Kill 或 exitOnStart），照抄真进程的形状。
//
// waitDelay 是这段形状的另一半：真进程退了不等于父侧的 Wait 立刻回来，那中间「手里还说它在跑」
// 是 Start 的失败回包最容易写错的一态。没有这一格，回旧快照的变异体也能蒙对读数。
func (p *fakeProc) Wait() error {
	<-p.exited
	if p.spec.waitDelay > 0 {
		time.Sleep(p.spec.waitDelay)
	}
	return p.spec.waitErr
}

func (p *fakeProc) exit() { p.reap.Do(func() { close(p.exited) }) }

func (p *fakeProc) Kills() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.kills
}

func (p *fakeProc) Starts() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.starts
}

func (p *fakeProc) setPort(closeFn func()) {
	p.mu.Lock()
	p.closePort = closeFn
	p.mu.Unlock()
}

func (p *fakeProc) closeAndForget() {
	p.mu.Lock()
	c := p.closePort
	p.closePort = nil
	p.mu.Unlock()
	if c != nil {
		c()
	}
}

// localEnv 一份「数据根在临时目录、地址指向一个可控端口」的实现类实例。
type localEnv struct {
	t       *testing.T
	dir     string
	f       *fakeQdrant
	port    int // 0 ＝ 用假服务端那个已经在应答的端口（端口占用用例的前提）
	baseURL string
	spec    procSpec
	l       *Local

	mu    sync.Mutex
	procs []*fakeProc
}

// newLocalEnv 造 env 并把进程那一步换成假的。端口留给调用方决定：
// 「端口空着」与「端口上已经有人」是这条链上两种必须分开判的前提。
func newLocalEnv(t *testing.T, port int) *localEnv {
	t.Helper()
	dir := t.TempDir()
	f := newFakeQdrant(t)
	base := f.url()
	if port != 0 {
		base = "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	}
	got := NewLocal(kb.Config{QdrantBaseURL: base, Collection: "mowen_kb", DataRoot: dir})
	l, ok := got.(*Local)
	if !ok {
		t.Fatalf("NewLocal 返回的是 %T，期望 *Local（构造器注册表把这一份换掉了？）", got)
	}
	env := &localEnv{t: t, dir: dir, f: f, port: port, baseURL: base, l: l}
	l.newProc = func(exe, wd string, logFile *os.File) procHandle {
		env.mu.Lock()
		defer env.mu.Unlock()
		p := &fakeProc{env: env, spec: env.spec, exited: make(chan struct{}), gotExe: exe, gotDir: wd}
		env.procs = append(env.procs, p)
		return p
	}
	t.Cleanup(func() {
		env.mu.Lock()
		procs := append([]*fakeProc(nil), env.procs...)
		env.mu.Unlock()
		for _, p := range procs {
			p.exit() // 解开那一只还在等孩子的 goroutine
			p.closeAndForget()
		}
	})
	return env
}

// freePort 取一个此刻空着的端口，并立刻还给内核。
// 这里要的不是「拿到一个不会被抢的端口」（做不到），而是「Status 探测与端口闸打到的
// 是同一个空端口」——所以假服务端只能由假进程在 Start 里开起来。
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", "0"))
	if err != nil {
		t.Fatalf("取空闲端口失败: %v", err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().(*net.TCPAddr).Port
}

// serveFakeQdrant 把假服务端开在指定端口上，返回一句「关掉它」。
func serveFakeQdrant(t *testing.T, f *fakeQdrant, port int) func() {
	t.Helper()
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatalf("在端口 %d 上开假服务端失败: %v", port, err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(f.handle)}
	go func() { _ = srv.Serve(ln) }()
	return func() { _ = srv.Close() }
}

// placeExe 在数据根下摆出那一份「本机程序」，内容无所谓——产品码只看它在不在盘上。
func (e *localEnv) placeExe() string {
	e.t.Helper()
	p := e.l.ExePath()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatalf("建 %s 失败: %v", filepath.Dir(p), err)
	}
	if err := os.WriteFile(p, []byte("not a real qdrant"), 0o755); err != nil {
		e.t.Fatalf("写假程序 %s 失败: %v", p, err)
	}
	return p
}

// lastProc 最近一次 newProc 造出来的那只（没有则 Fatalf：那说明产品码压根没走到 exec）。
func (e *localEnv) lastProc() *fakeProc {
	e.t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.procs) == 0 {
		e.t.Fatalf("newProc 一次都没被调用（期望产品码已经走到拉起那一步）")
	}
	return e.procs[len(e.procs)-1]
}

func (e *localEnv) procCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.procs)
}

// status 读一次状态并判「没有 error」——这条面的坏消息一律以字段形式说话。
func (e *localEnv) status(ctx context.Context) kb.LocalReading {
	e.t.Helper()
	st, err := e.l.Status(ctx)
	if err != nil {
		e.t.Fatalf("Status 返回了 error: %v（口径是坏消息走字段，不走 error）", err)
	}
	return st
}

func waitUntil(t *testing.T, d time.Duration, why string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("等了 %s，%s 仍不成立", d, why)
}

// TestLocalOwnedFollowsTheHandle 是「只停自己起的」那条判据的执行者。
//
// 关键的一格是后半段：孩子自己退了以后，句柄还在手里，但 done 已经关了——那时 Owned 必须落回
// false，Stop 也必须一次都不杀。判据若写成「proc != nil」或「ProcessState == nil」，
// 一个刚死还没被收尸的进程会被继续判成我们的，于是下一次 Stop 对着别人的端口动手。
func TestLocalOwnedFollowsTheHandle(t *testing.T) {
	port := freePort(t)
	env := newLocalEnv(t, port)
	env.placeExe()
	ctx := context.Background()

	before := env.status(ctx)
	if before.Reachable {
		t.Fatalf("端口 %d 上没人听，Status 却报可达（读数与端口闸就不同源了）", port)
	}
	if !before.ExePresent {
		t.Errorf("exe 已摆在盘上，ExePresent 却是 false: %+v", before)
	}
	if before.Owned || before.Pid != 0 {
		t.Errorf("没起过时 Owned/Pid = %v/%d，期望 false/0", before.Owned, before.Pid)
	}
	if before.Collections != nil {
		t.Errorf("地址不通时 Collections = %v，期望 nil（面板据此才不会出现空表＋一句可达）", before.Collections)
	}

	env.spec = procSpec{pid: 4242, serve: true}
	st, err := env.l.Start(ctx)
	if err != nil {
		t.Fatalf("Start = %v，期望假进程就绪后无错", err)
	}
	if !st.Owned || st.Pid != 4242 || st.StartedAtMs <= 0 {
		t.Errorf("Start 的回包 Owned/Pid/StartedAtMs = %v/%d/%d，期望 true/4242/>0", st.Owned, st.Pid, st.StartedAtMs)
	}
	if !st.Reachable || st.ExitReason != "" {
		t.Errorf("就绪后的 Reachable/ExitReason = %v/%q，期望 true/空", st.Reachable, st.ExitReason)
	}
	if pid, ours := env.l.Owned(); !ours || pid != 4242 {
		t.Errorf("Owned() = %d/%v，期望 4242/true（handler 的 409 全靠这一句）", pid, ours)
	}

	// 孩子自己退了：Wait 回来 → exitWhy 落定 → done 关闭。
	p := env.lastProc()
	p.spec.waitErr = errors.New("exit status 1")
	p.exit()
	waitUntil(t, 3*time.Second, "Owned 落回 false", func() bool {
		_, ours := env.l.Owned()
		return !ours
	})
	after := env.status(ctx)
	if after.ExitReason != "exit status 1" {
		t.Errorf("ExitReason = %q，期望原样带出 Wait 的错误", after.ExitReason)
	}
	if after.Owned {
		t.Errorf("进程已退，Status().Owned 仍为 true")
	}

	// 已经不是我起的了，Stop 就不该再动手杀（那是别人的端口的由来）。
	if _, err := env.l.Stop(ctx); err != nil {
		t.Fatalf("对已退出的孩子 Stop = %v，期望静默无错", err)
	}
	if got := p.Kills(); got != 0 {
		t.Errorf("Stop 在未运行时调了 Kill %d 次，期望 0（「不是我的就静默不动」）", got)
	}
}

// TestLocalRefusesToStartOnAnsweredPort 钉住第二条口径：端口上已经有人应答时，exec 那一步
// 一次都不许发生。回包那句话由 handler 原样递出去，所以这里判的是「有没有真的没起」。
func TestLocalRefusesToStartOnAnsweredPort(t *testing.T) {
	env := newLocalEnv(t, 0) // port 0：假 httptest 服务端正在应答这个地址
	env.placeExe()
	env.spec = procSpec{pid: 1, serve: true}

	st, err := env.l.Start(context.Background())
	if err == nil {
		t.Fatalf("端口已被占用却 Start 成功，读数 %+v", st)
	}
	if !strings.Contains(err.Error(), "已经有进程在监听") || !strings.Contains(err.Error(), "不再拉起第二个") {
		t.Errorf("Start 的错误 = %q，期望同时点名「已有人在监听」和「不再拉起第二个」", err)
	}
	if !strings.Contains(err.Error(), strings.TrimPrefix(env.baseURL, "http://")) {
		t.Errorf("Start 的错误没带那个地址: %q（用户要知道是哪一处冲突）", err)
	}
	if n := env.procCount(); n != 0 {
		t.Fatalf("端口占用时 newProc 被调了 %d 次，期望 0 —— 端口闸必须在 exec 之前", n)
	}
	if st.Owned {
		t.Errorf("被拒之后读数 Owned 仍为 true: %+v", st)
	}
}

// TestLocalStartWithoutExeSaysWhereItLooked 钉住「绝不猜 cwd」那一条：
// 路径必须逐项落在这个进程的数据根下，而且那句原因要把路径一起说出去。
func TestLocalStartWithoutExeSaysWhereItLooked(t *testing.T) {
	port := freePort(t)
	env := newLocalEnv(t, port) // 刻意不 placeExe
	env.spec = procSpec{pid: 1, serve: true}

	st, err := env.l.Start(context.Background())
	if err == nil {
		t.Fatalf("盘上没有 qdrant.exe 却 Start 成功: %+v", st)
	}
	msg := err.Error()
	if !strings.Contains(msg, "找不到本机 Qdrant 程序") {
		t.Errorf("错误 = %q，期望那句「找不到本机 Qdrant 程序」", err)
	}
	if !strings.HasPrefix(st.ExePath, env.dir) {
		t.Errorf("ExePath = %q，不在数据根 %q 之下（相对 cwd 猜出来的路径就是这个症状）", st.ExePath, env.dir)
	}
	if filepath.Base(filepath.Dir(st.ExePath)) != localSubdir {
		t.Errorf("ExePath 的父目录 = %q，期望 %q —— 目录名与 docs 里教的那条 cd 同源", filepath.Dir(st.ExePath), localSubdir)
	}
	if !strings.Contains(msg, st.ExePath) {
		t.Errorf("错误里没有那句路径: %q", err)
	}
	if st.ExePresent {
		t.Errorf("exe 不在盘上，ExePresent 却为 true: %+v", st)
	}
	// 没在跑时那句可达性探测的坏消息，必须把「程序也不在」并进同一句话——
	// 面板再自己拼一遍就会出现「这里说没装、启动按钮却说已经有人在应答」。
	if !strings.Contains(st.Reason, "本机程序也不在") {
		t.Errorf("Reason = %q，期望并进「本机程序也不在」", st.Reason)
	}
	if n := env.procCount(); n != 0 {
		t.Errorf("exe 缺席时 newProc 被调了 %d 次，期望 0", n)
	}
}

// TestLocalStartReportsImmediateExit 钉住 waitReady 里那一眼「孩子已经退了」。
//
// 没有这一格的话，一个 config.yaml 被改坏的实例会让面板转满 20 秒才说一句「没就绪」。
// 所以时间上限本身就是判据：等就绪那段循环被改成只盯 /readyz 时，用例会红在耗时上。
func TestLocalStartReportsImmediateExit(t *testing.T) {
	port := freePort(t)
	env := newLocalEnv(t, port)
	exe := env.placeExe()
	env.spec = procSpec{pid: 7, exitOnStart: true, waitErr: errors.New("exit status 1"), waitDelay: 300 * time.Millisecond}

	t0 := time.Now()
	st, err := env.l.Start(context.Background())
	elapsed := time.Since(t0)
	if err == nil {
		t.Fatalf("起来就退却 Start 报成功: %+v", st)
	}
	if !strings.Contains(err.Error(), "起来就退出了") || !strings.Contains(err.Error(), "exit status 1") {
		t.Errorf("错误 = %q，期望同时给出「起来就退出了」和退出原因", err)
	}
	if !strings.Contains(err.Error(), "qdrant.log") {
		t.Errorf("错误没指到启动日志: %q", err)
	}
	if elapsed > 5*time.Second {
		t.Errorf("等了 %s —— 期望一眼看出孩子退了，而不是把 %s 的预算转满", elapsed, startWait)
	}
	if env.lastProc().Starts() != 1 {
		t.Errorf("假进程 Start 被调 %d 次，期望 1", env.lastProc().Starts())
	}
	// 日志文件是产品码在 exec 之前自己开的：那句「启动日志见 …」必须真指得到东西。
	if _, err := os.Stat(filepath.Join(filepath.Dir(exe), localLogFile)); err != nil {
		t.Errorf("启动日志没落在 %s: %v", localSubdir, err)
	}
	// 失败回包里那份读数必须与这句错同源：等就绪之前那一眼还写着「运行中 PID 7」，
	// 拿它回给面板就是同一屏一句「起来就退出了」加一枚亮着的运行状态。
	if st.Owned {
		t.Errorf("已经退出的进程被 Start 的回包判成还在跑: %+v", st)
	}
	if st.ExitReason != "exit status 1" {
		t.Errorf("Start 的回包 ExitReason = %q，期望已经带上了退出原因", st.ExitReason)
	}
}

// TestLocalStopClearsOwnershipAndIsIdempotent 走一次完整的起—停—再停。
func TestLocalStopClearsOwnershipAndIsIdempotent(t *testing.T) {
	port := freePort(t)
	env := newLocalEnv(t, port)
	env.placeExe()
	env.spec = procSpec{pid: 99, serve: true}
	ctx := context.Background()

	if _, err := env.l.Start(ctx); err != nil {
		t.Fatalf("Start = %v", err)
	}
	p := env.lastProc()
	// 起的是那一个程序、在那个目录里起：写错成 cwd 时数据会落到别处，而面板看不见。
	if p.gotExe != env.l.ExePath() {
		t.Errorf("exec 的 exe = %q，期望 %q", p.gotExe, env.l.ExePath())
	}
	if p.gotDir != filepath.Join(env.dir, localSubdir) {
		t.Errorf("exec 的工作目录 = %q，期望 %q", p.gotDir, filepath.Join(env.dir, localSubdir))
	}

	st, err := env.l.Stop(ctx)
	if err != nil {
		t.Fatalf("Stop = %v，期望无错", err)
	}
	if got := p.Kills(); got != 1 {
		t.Errorf("Kill 被调 %d 次，期望 1", got)
	}
	if st.Owned || st.Pid != 0 {
		t.Errorf("停完读数 Owned/Pid = %v/%d，期望 false/0", st.Owned, st.Pid)
	}
	if st.Reachable {
		t.Errorf("端口已随孩子一起关掉，Status 却报可达: %+v", st)
	}

	// 幂等：退出路径上 Service.Close() 与用户按下的那一次可能重叠，第二次必须是空操作。
	if _, err := env.l.Stop(ctx); err != nil {
		t.Fatalf("第二次 Stop = %v，期望幂等无错", err)
	}
	if got := p.Kills(); got != 1 {
		t.Errorf("第二次 Stop 又杀了一次（Kill 计数 %d），期望仍是 1", got)
	}
}

// TestLocalStopComplainsWhenPortKeepsAnswering 钉住那条「杀完端口还在应答」的尾巴。
//
// 这一格要付 portGoneWait（3s）的墙钟：它换到的是一句「可能还有第二个实例在跑」——
// 没有它，用户看见的是「已停止」而库里还在写，那是这块最难查的症状。
func TestLocalStopComplainsWhenPortKeepsAnswering(t *testing.T) {
	port := freePort(t)
	env := newLocalEnv(t, port)
	env.placeExe()
	env.spec = procSpec{pid: 5, serve: true, keepsPort: true}
	ctx := context.Background()

	if _, err := env.l.Start(ctx); err != nil {
		t.Fatalf("Start = %v", err)
	}
	st, err := env.l.Stop(ctx)
	if err == nil {
		t.Fatalf("端口仍在应答却 Stop 报成功: %+v", st)
	}
	if !strings.Contains(err.Error(), "还在应答") {
		t.Errorf("错误 = %q，期望那句「端口还在应答」", err)
	}
	if got := env.lastProc().Kills(); got != 1 {
		t.Errorf("Kill 被调 %d 次，期望 1（该杀的还是要杀，只是不能假装停干净了）", got)
	}
	if _, ours := env.l.Owned(); ours {
		t.Errorf("孩子已被杀掉，Owned 仍为 true")
	}
}

// —— StopAny（2026-10-11 用户裁定「面板按下去就要真的停」）的那一族。
// 真去进程表里找一个名叫 qdrant.exe 的替身是做不到的，所以三步接缝（netstat/tasklist/taskkill）
// 全部换成假格；**映像名这道闸本身必须照跑**——它是这一族里唯一挡着「杀掉别人程序」的东西。

// stopAnyExternalEnv 造一份「端口上有一个不是我们起的外部实例」的环境：
// 假服务端直接开在 env 指定端口上（不经过假进程的 Start），三步接缝由各用例自己填。
func stopAnyExternalEnv(t *testing.T, port int) (*localEnv, func()) {
	t.Helper()
	env := newLocalEnv(t, port)
	closeFake := serveFakeQdrant(t, env.f, port)
	return env, closeFake
}

// TestLocalStopAnyKillsExternalQdrant 端口上是 Qdrant（映像名闸放行）→ 代停成功，
// 读数落到「已不在应答」。自己的孩子没有、句柄一步都不该碰。
func TestLocalStopAnyKillsExternalQdrant(t *testing.T) {
	port := freePort(t)
	env, closeFake := stopAnyExternalEnv(t, port)
	ctx := context.Background()

	var killed []int
	env.l.listenPids = func(hp string) ([]int, error) {
		if hp == "127.0.0.1:"+strconv.Itoa(port) {
			return []int{7777}, nil
		}
		return nil, nil
	}
	env.l.procImage = func(pid int) (string, error) {
		if pid == 7777 {
			return "qdrant.exe", nil
		}
		return "other.exe", nil
	}
	env.l.killTree = func(pid int) error {
		killed = append(killed, pid)
		closeFake() // 替身杀法：把那个端口真的关掉，waitForPortGone 才走得完
		return nil
	}

	st, err := env.l.StopAny(ctx)
	if err != nil {
		t.Fatalf("StopAny = %v，期望代停成功", err)
	}
	if st.Reachable {
		t.Errorf("代停之后 Reachable 仍为 true: %+v", st)
	}
	if len(killed) != 1 || killed[0] != 7777 {
		t.Errorf("killTree 调用记录 = %v，期望 [7777]", killed)
	}
	if env.procCount() != 0 {
		t.Errorf("newProc 被调了 %d 次，期望 0（外部实例不走句柄那条路）", env.procCount())
	}
}

// TestLocalStopAnyRefusesForeignProcess 端口上应答的不是 Qdrant（映像名闸拦下）→
// 如实拒绝、一次都不动手、端口原样留着。
func TestLocalStopAnyRefusesForeignProcess(t *testing.T) {
	port := freePort(t)
	env, closeFake := stopAnyExternalEnv(t, port)
	defer closeFake()
	ctx := context.Background()

	env.l.listenPids = func(string) ([]int, error) { return []int{4242}, nil }
	env.l.procImage = func(int) (string, error) { return "chrome.exe", nil }
	env.l.killTree = func(int) error {
		t.Errorf("映像名不是 qdrant 也动了 taskkill —— 闸没拦住")
		return nil
	}

	_, err := env.l.StopAny(ctx)
	if err == nil {
		t.Fatalf("别人的进程竟报成功")
	}
	if !strings.Contains(err.Error(), "chrome.exe") || !strings.Contains(err.Error(), "不代停") {
		t.Errorf("错误 = %q，期望点名进程并说出「不代停」", err)
	}
}

// TestLocalStopAnyRefusesWhenUnidentifiable 认不出进程名（权限/刚退出/tasklist 形状变了）
// 时必须停在原地——「认不准就不动手」是这条纪律的另一半。
func TestLocalStopAnyRefusesWhenUnidentifiable(t *testing.T) {
	port := freePort(t)
	env, closeFake := stopAnyExternalEnv(t, port)
	defer closeFake()
	ctx := context.Background()

	env.l.listenPids = func(string) ([]int, error) { return []int{4242}, nil }
	env.l.procImage = func(int) (string, error) { return "", errors.New("拒绝访问") }
	env.l.killTree = func(int) error {
		t.Errorf("认不出进程名也动了 taskkill")
		return nil
	}

	_, err := env.l.StopAny(ctx)
	if err == nil || !strings.Contains(err.Error(), "不代停") {
		t.Fatalf("错误 = %v，期望一句「不代停」", err)
	}
}

// TestLocalStopAnyPrefersOwnHandle 手里有活孩子时，StopAny 必须走句柄那条路，
// 一次都不去问进程表——两条纪律共用一段杀法，但判据只有「手里的句柄」这一份。
func TestLocalStopAnyPrefersOwnHandle(t *testing.T) {
	port := freePort(t)
	env := newLocalEnv(t, port)
	env.placeExe()
	env.spec = procSpec{pid: 9, serve: true}
	ctx := context.Background()

	if _, err := env.l.Start(ctx); err != nil {
		t.Fatalf("Start = %v", err)
	}
	env.l.listenPids = func(string) ([]int, error) {
		t.Errorf("自己的孩子还在跑，StopAny 却去反查了进程表")
		return nil, nil
	}
	env.l.killTree = func(int) error {
		t.Errorf("自己的孩子还在跑，StopAny 却去调了 taskkill")
		return nil
	}

	if _, err := env.l.StopAny(ctx); err != nil {
		t.Fatalf("StopAny = %v，期望走句柄那条路无错", err)
	}
	if got := env.lastProc().Kills(); got != 1 {
		t.Errorf("Kill 被调 %d 次，期望 1", got)
	}
}

// TestLocalStopAnyOnQuietPortIsNoop 端口本来就空着时是幂等空操作（与 Stop 同一口径），
// 连进程表都不用问。
func TestLocalStopAnyOnQuietPortIsNoop(t *testing.T) {
	port := freePort(t)
	env := newLocalEnv(t, port) // 不开假服务端：端口空着
	ctx := context.Background()

	env.l.listenPids = func(string) ([]int, error) {
		t.Errorf("端口空着还去反查了进程表")
		return nil, nil
	}

	st, err := env.l.StopAny(ctx)
	if err != nil {
		t.Fatalf("StopAny = %v，期望幂等无错", err)
	}
	if st.Reachable || st.Owned {
		t.Errorf("空端口上的读数 Reachable/Owned = %v/%v，期望 false/false", st.Reachable, st.Owned)
	}
}

// TestIsQdrantImageGate 映像名闸本身的形状：认 qdrant（.exe 可有可无、大小写不敏感），
// 相近的名字一个都不放行——闸要是能被 qdrant2.exe / qdrant_x64.exe 蒙过去，前面那两条都白钉。
func TestIsQdrantImageGate(t *testing.T) {
	yes := []string{"qdrant.exe", "QDRANT.EXE", "qdrant", " qdrant.exe "}
	no := []string{"qdrant2.exe", "qdrant_x64.exe", "notqdrant.exe", "qdrant.exe.bak", "chrome.exe", ""}
	for _, n := range yes {
		if !isQdrantImage(n) {
			t.Errorf("isQdrantImage(%q) = false，期望 true", n)
		}
	}
	for _, n := range no {
		if isQdrantImage(n) {
			t.Errorf("isQdrantImage(%q) = true，期望 false", n)
		}
	}
}

// TestLocalCollectionsRead 钉住状态面那一趟 N+1：先列名字，再逐个取点数与维度。
func TestLocalCollectionsRead(t *testing.T) {
	f := newFakeQdrant(t)
	f.script("GET /", fakeReply{code: 200, body: `{"title":"qdrant - vector search engine","version":"1.12.4"}`})
	f.script("GET /collections", fakeReply{code: 200, body: `{"result":{"collections":[` +
		`{"name":"mowen_kb","status":"green"},` +
		`{"name":"ghost","status":"green"},` +
		`{"name":"third","status":"yellow"}]}}`})
	f.script("GET /collections/mowen_kb", fakeReply{code: 200, body: `{"result":{"status":"green","points_count":137,"config":{"params":{"vectors":{"size":768}}}}}`})
	// 单行读不出（被并发删了、回包形状不是认的那一种）时这一行必须留在表上：
	// 整张表因为一行消失，用户分不清「库里没集合」和「名字有但取不到」。
	f.script("GET /collections/ghost", fakeReply{code: 500, body: `{"status":"error","time":0}`})
	// 详情没回 status 时沿用清单那一个（yellow 是这一格的靶子）。
	f.script("GET /collections/third", fakeReply{code: 200, body: `{"result":{"points_count":1,"config":{"params":{"vectors":{"size":4}}}}}`})

	// 这一格只需要「地址有人在应答」，不动进程，所以直接用 env 之外的一份 Local。
	l, ok := NewLocal(kb.Config{QdrantBaseURL: f.url(), Collection: "mowen_kb", DataRoot: t.TempDir()}).(*Local)
	if !ok {
		t.Fatalf("NewLocal 没给出 *Local")
	}
	st, err := l.Status(context.Background())
	if err != nil {
		t.Fatalf("Status = %v", err)
	}
	if st.Version != "1.12.4" {
		t.Errorf("Version = %q，期望根信息里那一个", st.Version)
	}
	if len(st.Collections) != 3 {
		t.Fatalf("集合行数 = %d，期望 3（%+v）", len(st.Collections), st.Collections)
	}
	first := st.Collections[0]
	if first.Name != "mowen_kb" || first.PointsCount != 137 || first.VectorSize != 768 || !first.Active {
		t.Errorf("第一行 = %+v，期望 mowen_kb/137/768/active（维度路径少写一层 config 时这里静默得 0 维）", first)
	}
	if first.Status != "green" {
		t.Errorf("第一行 Status = %q，期望详情里那句 green", first.Status)
	}
	ghost := st.Collections[1]
	if ghost.Name != "ghost" || ghost.Status != "green" || ghost.PointsCount != 0 || ghost.VectorSize != 0 {
		t.Errorf("读不出详情的那一行被改写了: %+v，期望名字与清单状态保留、点数与维度留 0", ghost)
	}
	if ghost.Active {
		t.Errorf("非当前配置的集合被标成 active: %+v", ghost)
	}
	third := st.Collections[2]
	if third.Status != "yellow" {
		t.Errorf("详情没回 status 时应当沿用清单值: got %q，期望 yellow", third.Status)
	}
	if third.PointsCount != 1 || third.VectorSize != 4 {
		t.Errorf("第三行 = %+v，期望详情里的 1 点 / 4 维", third)
	}
	// N+1 的形状 + 一发都不重试：每发走 getOnce，一次面板多问三遍就是十几秒转圈。
	for _, p := range []string{"GET /collections", "GET /collections/mowen_kb", "GET /collections/ghost", "GET /collections/third"} {
		if n := f.n(p); n != 1 {
			t.Errorf("%s 打了 %d 次，期望恰好 1 次", p, n)
		}
	}
}

// TestLocalNoConfiguredCollectionMarksNothingActive 钉住 active 那一条的空值守卫：
// ai.kb.collection 留空时，哪怕库里真有一枚空名集合，也不许标出「节点用的就是它」。
func TestLocalNoConfiguredCollectionMarksNothingActive(t *testing.T) {
	f := newFakeQdrant(t)
	f.script("GET /collections", fakeReply{code: 200, body: `{"result":{"collections":[{"name":"kb","status":"green"}]}}`})
	l := NewLocal(kb.Config{QdrantBaseURL: f.url(), Collection: "  ", DataRoot: t.TempDir()}).(*Local)
	st, err := l.Status(context.Background())
	if err != nil {
		t.Fatalf("Status = %v", err)
	}
	if len(st.Collections) != 1 || st.Collections[0].Active {
		t.Fatalf("配置留空时给出的行 = %+v，期望一行且不标 active", st.Collections)
	}
}

// TestCollectionDetailRefusesNamesThatWouldRedirect 钉住「名字来自服务端但路径仍是拼出来的」那道闸。
//
// 判据分两层，因为要防的是同一件事的两种来源：闸内的字符会把这一发打到别的端点上（返回 404，
// 报错文案却指着「集合不存在」）；控制字符不在闸内，但 stdlib 在建请求时就拒绝。
// 两种都必须一发不出——那才是这条防线的本体。
func TestCollectionDetailRefusesNamesThatWouldRedirect(t *testing.T) {
	f := newFakeQdrant(t)
	l := NewLocal(kb.Config{QdrantBaseURL: f.url(), DataRoot: t.TempDir()}).(*Local)
	for _, name := range []string{"a/b", "a?x=1", "a b", "a\tb", "a&b", "a#b"} {
		_, err := l.CollectionDetail(context.Background(), name)
		if err == nil {
			t.Errorf("集合名 %q 被放过去了，期望拒绝（这一发会打到别处去）", name)
			continue
		}
		if !strings.Contains(err.Error(), "非法字符") {
			t.Errorf("集合名 %q 的错误 = %q，期望那句「含非法字符」", name, err)
		}
	}
	for _, name := range []string{"a\nb", "a\rb"} {
		if _, err := l.CollectionDetail(context.Background(), name); err == nil {
			t.Errorf("集合名 %q 被放过去了，期望在建请求之前就不发", name)
		}
	}
	if _, err := l.CollectionDetail(context.Background(), "  "); err == nil || !strings.Contains(err.Error(), "为空") {
		t.Errorf("空集合名 = %v，期望那句「集合名为空」", err)
	}
	if n := f.total(); n != 0 {
		t.Errorf("非法名一共发出了 %d 发请求，期望 0（一次都不该发）", n)
	}
}

// TestHostPortOf 那张表是端口闸的输入面：少了补默认口那一步，
// `http://127.0.0.1` 这种写法每一次启动都会被判成「端口空着」——于是这一族要防的事故
// 恰好防不住。https 补的是 gRPC 之外那个 REST 口的对位（6334），不是随手 +1。
func TestHostPortOf(t *testing.T) {
	cases := []struct {
		base string
		want string
	}{
		{"http://127.0.0.1", "127.0.0.1:6333"},
		{"  http://localhost:6333/  ", "localhost:6333"},
		{"https://qdrant.example.com", "qdrant.example.com:6334"},
		{"http://[::1]:6333", "[::1]:6333"},
		{"not a url", ""},
		{"", ""},
	}
	for _, c := range cases {
		if got := hostPortOf(c.base); got != c.want {
			t.Errorf("hostPortOf(%q) = %q，期望 %q", c.base, got, c.want)
		}
	}
}

// TestNewLocalWithUnparsableAddressStillAnswers 钉住那条「地址配错也要把原因说出去」：
// 构造器返回 nil 会被注册表当成「这个候选不存在」而静默跳过，用户拿到的是与真因无关的一句话；
// 留 nil 的 http.Client 则会在第一次探测上 panic。两种都只能靠这一格拦住。
func TestNewLocalWithUnparsableAddressStillAnswers(t *testing.T) {
	dir := t.TempDir()
	raw := "127.0.0.1:6333" // 少写 http:// —— 用户最容易写错的那一种
	l, ok := NewLocal(kb.Config{QdrantBaseURL: raw, DataRoot: dir}).(*Local)
	if !ok {
		t.Fatalf("地址非法时 NewLocal 没给出实现类（nil 会被注册表静默跳过）")
	}
	st, err := l.Status(context.Background())
	if err != nil {
		t.Fatalf("Status = %v，期望坏消息走字段", err)
	}
	if st.Reachable {
		t.Errorf("地址解析不了却报可达: %+v", st)
	}
	if !strings.Contains(st.Reason, "向量库地址无法解析") {
		t.Errorf("Reason = %q，期望原样带出解析失败那句", st.Reason)
	}
	if !strings.Contains(st.Reason, "应形如 http://127.0.0.1:6333") {
		t.Errorf("Reason = %q，期望带上那句正确形状（用户看得懂的只有这一半）", st.Reason)
	}
	// 短路必须真的短路：走 transport 的话 Reason 会变成「连不上向量库（…）」，
	// 把上面那两半顶掉——这条面板承诺过的「一句人话」就没了。
	if strings.Contains(st.Reason, "连不上向量库") {
		t.Errorf("Reason = %q，期望不去拨那个根本解析不成的地址", st.Reason)
	}
	if st.BaseURL != raw {
		t.Errorf("BaseURL = %q，期望原样递出用户填的那一句（面板要展示现值）", st.BaseURL)
	}
	if !strings.HasPrefix(st.ExePath, dir) {
		t.Errorf("ExePath = %q，应仍落在数据根 %q 下", st.ExePath, dir)
	}
	if _, ours := l.Owned(); ours {
		t.Errorf("从未起过时 Owned 为 true")
	}
}

// TestLocalStartStopsWaitingWhenCallerCancels 钉住「用户点了停止就真的停下来」：
// 等就绪那段必须 select 在 ctx 上，否则一次取消要等满 startWait 才松手。
func TestLocalStartStopsWaitingWhenCallerCancels(t *testing.T) {
	port := freePort(t)
	env := newLocalEnv(t, port)
	env.placeExe()
	env.spec = procSpec{pid: 3, serve: false} // 永远不就绪的那一种：只能靠取消脱身

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	t0 := time.Now()
	_, err := env.l.Start(ctx)
	elapsed := time.Since(t0)
	if err == nil {
		t.Fatalf("调用方已取消却 Start 成功")
	}
	if !errors.Is(err, context.Canceled) && !strings.Contains(err.Error(), "context canceled") {
		t.Errorf("错误 = %q，期望就是那只被取消的 ctx", err)
	}
	if elapsed > 3*time.Second {
		t.Errorf("取消后仍等了 %s（startPoll=%s / startWait=%s 都不该让这一格等到天荒地老）", elapsed, startPoll, startWait)
	}
}

// TestOrDefaultKeepsRealReason 那条兜底句只在「退出原因确实是空」时出场。
func TestOrDefaultKeepsRealReason(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", "进程已结束"},
		{"   ", "进程已结束"},
		{"exit status 101", "exit status 101"},
	}
	for _, c := range cases {
		if got := orDefault(c.in, "进程已结束"); got != c.want {
			t.Errorf("orDefault(%q) = %q，期望 %q", c.in, got, c.want)
		}
	}
}

// TestStartWaitFitsInsideAutoStartBudget 实现类等就绪的上限必须短于核心层给启动那一次自动拉起的
// 墙钟预算（kb.AutoStartBudget，由装配点拿在手上）。
//
// 反过来的形状是一个真缺陷而不是保守取值：预算先到点会取消 ctx，正在等的 waitReady 于是报
// 「没就绪」而那个孩子其实起来了——日志说失败、端口却在应答，正是本族一路在消灭的对不上账。
// 这一格是这条关系的唯一见证：两个常量各住一个包，除了在这里比一次，没有别的尺子量得到。
func TestStartWaitFitsInsideAutoStartBudget(t *testing.T) {
	if startWait >= kb.AutoStartBudget {
		t.Errorf("startWait=%v 不小于 kb.AutoStartBudget=%v：启动那一次的 ctx 会先到点，"+
			"把一次本来会成功的拉起判成失败（改法只有两种：预算抬高，或这里的上限收窄）",
			startWait, kb.AutoStartBudget)
	}
}
