package nodes

// B4：stdin 那一次写进预算之后的行为判据与形状围栏。
//
// 要防的真形态：内核正在跑上一段死循环（Python 内核没有脚本级超时），它根本不读 stdin，
// 管道缓冲一满，那一次 Write 就永久停在那里。旧形状是「裸写 + 写完才武装 deadline」，
// 于是 k.mu 被一场没有上限的 I/O 占着：超时分支进不去，close()/MarkDead()（run 收尾那条链）
// 排在同一把锁后面一起钉死。现在持锁时长有上限，且放弃之后的句柄归那条写协程。

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// stuckStdinPipe 一个「写进去就停在管道里」的 stdin。
//
// Close 相当于读端被关掉：Windows 上同步管道句柄正是这样让堵在 WriteFile 里的写带错误回来的
// （os.Pipe 建的两端不进 netpoll，internal/poll 里 isBlocking=true，没有 OVERLAPPED，
// 所以 CancelIoEx 取消不掉它 —— 收口顺序反过来那条注释就在 kernel.go 的 closeLocked）。
type stuckStdinPipe struct {
	release chan struct{}
	once    sync.Once
	closes  atomic.Int32
}

func newStuckStdinPipe() *stuckStdinPipe {
	return &stuckStdinPipe{release: make(chan struct{})}
}

func (p *stuckStdinPipe) Write([]byte) (int, error) {
	<-p.release
	return 0, errors.New("broken pipe")
}

func (p *stuckStdinPipe) Close() error {
	p.closes.Add(1)
	p.once.Do(func() { close(p.release) })
	return nil
}

// hungKernel 造一个「进程在、但 stdin 写不进去」的常驻内核。cmd 留 nil：
// 本文件只验 Go 侧的收口（预算、句柄移交、锁的持有时长），不真起解释器，
// 真起进程那几条在 kernel_exec_test.go 里已经覆盖到了。
func hungKernel() (*Kernel, *stuckStdinPipe) {
	pipe := newStuckStdinPipe()
	k := &Kernel{kind: KernelNode, stdin: pipe, lines: make(chan string, 1),
		stderr: &syncBuffer{}, pid: -1, quit: make(chan struct{}), waited: make(chan struct{})}
	return k, pipe
}

// execAnswered 在预算之外再给一段观察余量，把 Exec 放到协程上跑并等它答回来。
//
// 时间断言只写「必须在 D 内答回来」，绝不写「至少花了 D」：后者在快机器上是假红，
// 而且这里要防的正是「永不返回」，那一种形状只有上界才量得出。
func execAnswered(t *testing.T, k *Kernel, code string, timeoutMs int, budget time.Duration) (KernelResult, error) {
	t.Helper()
	type answer struct {
		res KernelResult
		err error
	}
	ch := make(chan answer, 1)
	go func() {
		res, err := k.Exec(code, timeoutMs)
		ch <- answer{res, err}
	}()
	select {
	case a := <-ch:
		return a.res, a.err
	case <-time.After(budget):
		t.Fatalf("Exec 在 %v 内没答回来：写 stdin 仍在一场没有上限的 I/O 上", budget)
		return KernelResult{}, nil
	}
}

// TestExecStdinWriteIsInsideTheBudget 写不进去的提交必须按时回来，并老实说出「内核被强制重启」。
func TestExecStdinWriteIsInsideTheBudget(t *testing.T) {
	k, pipe := hungKernel()
	t.Cleanup(func() { pipe.Close() }) // 放掉那条还堵着的写，别把协程留到下一个用例

	// timeoutMs=1：预算 = 1+kernelGraceMs(2000) ≈ 2s，观察余量给到 8s（本用例要防的是「永不返回」）。
	res, err := execAnswered(t, k, "while(true){}", 1, 8*time.Second)
	if err != nil {
		t.Fatalf("超时应对内返回观察而不是抛错：%v", err)
	}
	if res.OK || !strings.Contains(res.Error, "强制重启") {
		t.Fatalf("写超时应给出「内核已被强制重启」的观察，实际 %+v", res)
	}
	if !k.dead {
		t.Fatal("写不进去的内核必须判死，否则下一轮回环会继续往僵尸里提交")
	}
	if k.stdin != nil {
		t.Fatal("放弃的那次写还没收尾，句柄不该留在 Kernel 手里（留下来就等于让 close() 替它等）")
	}
}

// TestAbandonedStdinDoesNotBlockTeardown 这条是 B4 真正要买的东西：
// run 收尾（CloseAll → close()）不能被一次还堵在管道里的写钉住。
func TestAbandonedStdinDoesNotBlockTeardown(t *testing.T) {
	k, pipe := hungKernel()
	t.Cleanup(func() { pipe.Close() })

	if _, err := execAnswered(t, k, "1+1", 1, 8*time.Second); err != nil {
		t.Fatalf("期望对内返回观察，实际 err=%v", err)
	}
	// 移交之后，Kernel 这一侧一次都不该碰句柄（碰了就是去等那次写）。
	if n := pipe.closes.Load(); n != 0 {
		t.Fatalf("放弃那一步不该自己关 stdin（它会等在飞 I/O 上），实际已关 %d 次", n)
	}

	returned := make(chan struct{})
	go func() {
		k.close()
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("close() 卡在 stdin 句柄上：收尾那条链会被一次写不进去的提交钉死")
	}

	// 句柄最终仍要有人放掉：那条写一返回，接管它的协程就得关。
	// 这里由测试代子进程关掉读端（真机上是 Kill 关掉的那一端）。
	pipe.Close()
	if !waitFor(t, 5*time.Second, func() bool { return pipe.closes.Load() >= 2 }) {
		t.Fatalf("接管句柄的那条协程没关它：每个放弃的内核会留一对活句柄，实际关 %d 次", pipe.closes.Load())
	}
}

// TestFence_StdinWriteSharesTheDeadlineWithResponse 形状围栏：行为用例抓不到
// 「有人把 deadline 挪回写之后」这种改法（在没有卡死内核的机器上照样全绿），所以源码层面钉住。
func TestFence_StdinWriteSharesTheDeadlineWithResponse(t *testing.T) {
	src := readNodesSource(t, "kernel.go")
	body := funcBodyOf(t, src, "func (k *Kernel) Exec(")

	arm := strings.Index(body, "deadline := time.NewTimer(")
	write := strings.Index(body, "stdin.Write(append(req")
	if arm < 0 || write < 0 {
		t.Fatalf("定位失效：arm=%d write=%d（Exec 里既要武装预算也要写 stdin）", arm, write)
	}
	if arm > write {
		t.Fatal("deadline 又回到写之后才武装：写不进 stdin 时这一次提交没有上限")
	}
	if !strings.Contains(body, "go func() { _, err := stdin.Write(") {
		t.Fatal("写没交给协程：主路一等到预算就会连着 k.mu 一起钉住")
	}
	if strings.Contains(body, "k.stdin.Write(") {
		t.Fatal("写协程还在读 k.stdin：放弃那一步会把它置空，那是无锁读")
	}
	if strings.Count(body, "k.abandonLocked(writeDone)") != 1 {
		t.Fatal("Exec 的写超时出口不是唯一一处收口")
	}

	ab := funcBodyOf(t, src, "func (k *Kernel) abandonLocked(")
	kill, hand := strings.Index(ab, "Process.Kill()"), strings.Index(ab, "k.stdin = nil")
	if kill < 0 || hand < 0 || kill > hand {
		t.Fatalf("abandonLocked 必须先杀进程再移交句柄（Kill 关掉读端，那条写才回得来）：kill=%d hand=%d", kill, hand)
	}
	if strings.Contains(ab, "k.stdin.Close()") {
		t.Fatal("abandonLocked 直接关 k.stdin：Close 要等在飞 I/O 放出引用，等于自己等自己")
	}
	for _, want := range []string{"<-writeDone", "stdin.Close()"} {
		if !strings.Contains(ab, want) {
			t.Fatalf("abandonLocked 缺少 %s：移交出去的句柄要有明确的收尸方", want)
		}
	}

	// 放弃那一路（closeLocked 的 abandoned 分支）只剩 Kill，不许出现关句柄那一步。
	cl := funcBodyOf(t, src, "func (k *Kernel) closeLocked() {")
	i := strings.Index(cl, "if k.abandoned {")
	if i < 0 {
		t.Fatal("closeLocked 不再区分「有一条写还堵着」那一路：反向收口被抹平了")
	}
	head := cl[i:]
	if j := strings.Index(head, "\n\t\treturn\n"); j < 0 {
		t.Fatal("abandoned 分支没有自己的 return：它不该继续走到关 stdin 那一步")
	} else if strings.Contains(head[:j], "Close(") {
		t.Fatal("abandoned 分支还在关 stdin：那一步会替堵死的写等句柄，收尾路径就被钉住了")
	}
}

// TestFence_KernelWaitDelayArmed 常驻内核也要有收尸上限（口径同解释器探活那一条）。
func TestFence_KernelWaitDelayArmed(t *testing.T) {
	src := readNodesSource(t, "kernel.go")
	sk := funcBodyOf(t, src, "func startKernel(dir, kind string, env []string) (*Kernel, error) {")
	if !strings.Contains(sk, "cmd.WaitDelay = kernelWaitDelay") {
		t.Fatal("startKernel 没给 cmd.WaitDelay：孙进程握着 stderr 写端时 cmd.Wait 永久停在那里，" +
			"每次判死泄漏一条拷贝协程加一对句柄")
	}
	if strings.Contains(sk, "exec.CommandContext(") {
		t.Fatal("startKernel 换成了带上下文的命令：WaitDelay 的表会在上下文到期时先杀进程，" +
			"常驻内核的存活周期归 Exec 的预算管，不是这里")
	}
}
