package nodes

// T-25：内核被判死之后，搬 stdout 的那条协程必须能收场。
//
// 泄漏点不在「进程没杀掉」，而在**发送**：lines 只有 1 格缓冲，Exec 超时离开后没有消费者，
// 判死的内核如果还在往外吐行（nvm shim 那类环境 Kill 只打到包装进程，孙进程照写不误），
// 第二条就永远停在 `k.lines <- line` 上 —— 协程连同它手里那份最大 8MB 的 scanner 缓冲一起留下，
// 而 `close(k.lines)` 也就永远到不了：任何还在 select 的消费者只能干等到自己的 deadline。
//
// 为什么用假 reader：真内核要凑齐「≥2 行无人消费 + 进程还活着」需要特定的 shim 环境，
// 用例里造不出来；假 reader 直接把协程摆在发送那一步，判据才是可重复的。

import (
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// twoThenBlockReader 第一口给出两行（scanner 因此要做两次发送），之后停在读上。
//
// 第二次的 Read 只有在两行**都送出去之后**才会发生 —— 用例正是靠这一点判断协程的位置。
type twoThenBlockReader struct {
	hold chan struct{}
	read bool
}

func (r *twoThenBlockReader) Read(p []byte) (int, error) {
	if !r.read {
		r.read = true
		return copy(p, "第一行\n第二行\n"), nil
	}
	<-r.hold
	return 0, io.EOF
}

// waitLinesClosed 把 lines 抽干直到看到关闭；看到不了就判红。
func waitLinesClosed(t *testing.T, k *Kernel, budget time.Duration, why string) {
	t.Helper()
	deadline := time.After(budget)
	for {
		select {
		case _, ok := <-k.lines:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatalf("%s：%s 内没看到 lines 关闭", why, budget)
		}
	}
}

// TestReaderLeavesWhenKernelIsJudgedDead 判据①：协程卡在发送上时，判死要把它放回来。
func TestReaderLeavesWhenKernelIsJudgedDead(t *testing.T) {
	k := &Kernel{kind: KernelNode, lines: make(chan string, 1),
		stderr: &syncBuffer{}, quit: make(chan struct{}), waited: make(chan struct{})}
	rd := &twoThenBlockReader{hold: make(chan struct{})}
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		k.readStdout(rd)
	}()

	// 等到第一行进了缓冲：此刻协程要么卡在第二行的发送上（旧形状 / 没 quit），
	// 要么已经在 select 里等这两件事。len==1 保证了后面那次发送不会「两格都就绪」被随机挑中。
	if !waitFor(t, 2*time.Second, func() bool { return len(k.lines) == 1 }) {
		close(rd.hold)
		t.Fatal("第一行没进 lines 缓冲：夹具形状变了")
	}

	close(k.quit) // 模拟 Exec 超时 → closeLocked 喊停
	select {
	case <-exited:
	case <-time.After(2 * time.Second):
		close(rd.hold)
		t.Fatal("判死之后 reader 协程还卡在发送上：每次超时泄一条协程 + 它的 scanner 缓冲")
	}
	close(rd.hold)

	// 退出时必须把 lines 关掉：还在 select 的消费者才能立刻拿到「内核已退出」，而不是干等 deadline。
	waitLinesClosed(t, k, 2*time.Second, "判死后 reader 没关 lines")
}

// TestReaderClosesLinesOnEOF 判据②：进程自然退出（EOF）时照旧关 lines —— 别把旧语义改掉。
func TestReaderClosesLinesOnEOF(t *testing.T) {
	k := &Kernel{kind: KernelNode, lines: make(chan string, 1),
		stderr: &syncBuffer{}, quit: make(chan struct{}), waited: make(chan struct{})}
	go k.readStdout(strings.NewReader("只剩这一行\n"))

	var got []string
	deadline := time.After(2 * time.Second)
	for {
		select {
		case line, ok := <-k.lines:
			if !ok {
				if len(got) != 1 || got[0] != "只剩这一行" {
					t.Fatalf("EOF 前应把行搬完，实际 %q", got)
				}
				return
			}
			got = append(got, line)
		case <-deadline:
			t.Fatalf("EOF 后 lines 没关闭，实际读到 %q", got)
		}
	}
}

// spewJS 每 20ms 往（继承来的）stdout 写一行，最多 400 行后自己退。
// 400 行是刻意留的上界：用例判红时也不该在机器上留一个永不结束的 node。
const spewJS = `let n=0;const t=setInterval(()=>{require('fs').writeSync(1,'junk\n');if(++n>=400)clearInterval(t)},20)`

// TestReaderLeakOnRealSpewingProcess 判据②：真进程上复现这条泄漏。
//
// 复现的是产品里最难归因的那种形态：消费者已经离开（Exec 超时/协议错乱），
// 而 stdout 还在被写 —— 内核被 nvm 一类 shim 包着时 Kill 只打到包装进程，孙进程
// 继续往同一个管道句柄吐行。判据①用假 reader 摆出这个位置，这里用真 OS 证明它真会发生。
func TestReaderLeakOnRealSpewingProcess(t *testing.T) {
	exe := firstWorkingInterpreter("node")
	if exe == "" {
		t.Skip("本机没有可用的 node，跳过真进程复现")
	}
	cmd := exec.Command(exe, "-e", spewJS)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe 失败：%v", err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("StdinPipe 失败：%v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("启动喷行进程失败：%v", err)
	}
	k := &Kernel{kind: KernelNode, cmd: cmd, stdin: stdin, lines: make(chan string, 1),
		stderr: &syncBuffer{}, pid: cmd.Process.Pid, quit: make(chan struct{}), waited: make(chan struct{})}
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		k.readStdout(stdout)
	}()
	go func() { _ = cmd.Wait(); close(k.waited) }()

	// 让至少两行落在「无人消费」的管道里（1 格缓冲 + 一条卡在发送），然后判死。
	time.Sleep(400 * time.Millisecond)
	k.MarkDead()

	// 这里**不能靠抽干 lines 来判断收场**：抽干本身就把用例变成了消费者，
	// 那条卡住的发送会被它救活 —— 旧形状照样「通过」，是一条假绿的正控制。
	// 所以等协程自己退出，退出之后才去确认 lines 已关。
	select {
	case <-exited:
	case <-time.After(20 * time.Second):
		t.Fatal("判死之后 reader 仍卡在发送上：每次这种超时泄一条协程 + 它手里最大 8MB 的 scanner 缓冲")
	}
	waitLinesClosed(t, k, 5*time.Second, "reader 退出了但没关 lines")
	select {
	case <-k.waited:
	case <-time.After(20 * time.Second):
		t.Fatal("cmd.Wait 没返回：子进程没被收尸")
	}
}

// TestReaderLeavesWhileSpewerStillAlive 判据②b：Kill 打不到真解释器时，判死信号也要放协程走。
//
// 上一条靠 MarkDead 把子进程杀掉，于是 stdin/stdout 关掉、reader 迟早撞到 EOF —— 这个位置对
// 「只是不再消费、但进程还在吐行」那条真实路径（node 被 nvm 的 shim 包着，Kill 只终结包装进程）
// 是**假绿**的：把 quit 分支写成 break 也照样能靠 EOF 收摊。所以这里只关 quit、先不动进程：
// 数据一直在来，协程唯一的出路就是那条 return。
func TestReaderLeavesWhileSpewerStillAlive(t *testing.T) {
	exe := firstWorkingInterpreter("node")
	if exe == "" {
		t.Skip("本机没有可用的 node，跳过真进程复现")
	}
	cmd := exec.Command(exe, "-e", spewJS)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe 失败：%v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("启动喷行进程失败：%v", err)
	}
	k := &Kernel{kind: KernelNode, cmd: cmd, lines: make(chan string, 1),
		stderr: &syncBuffer{}, pid: cmd.Process.Pid, quit: make(chan struct{})}
	// 判红也要把 node 收掉，不然机器上留一个写满 400 行的孤儿。
	t.Cleanup(func() {
		k.MarkDead()
		_ = cmd.Wait()
	})

	exited := make(chan struct{})
	go func() {
		defer close(exited)
		k.readStdout(stdout)
	}()
	if !waitFor(t, 2*time.Second, func() bool { return len(k.lines) == 1 }) {
		t.Fatal("第一行没进 lines 缓冲：夹具形状变了，后面的等待没有意义")
	}

	// 喊停要走和 closeLocked 同一条 quitOnce：直接 close 会让 cleanup 里的 MarkDead 二次关闭而 panic，
	// 而「只能喊一次」正是内核收尾时要守的那条性质（close/closeLocked 会被撞上好几次）。
	k.quitOnce.Do(func() { close(k.quit) })
	select {
	case <-exited:
	case <-time.After(3 * time.Second):
		t.Fatal("进程还在吐行时 reader 没走：判死信号只在能撞到 EOF 时才管用")
	}
	waitLinesClosed(t, k, 2*time.Second, "reader 退出了但没关 lines")
}

// TestCloseAllReleasesReader 判据③：正常收尾也不许留下 reader 协程与子进程。
func TestCloseAllReleasesReader(t *testing.T) {
	ks := requireKernel(t, KernelNode)
	k, _, err := ks.Acquire("n-close-reader", KernelNode, nil)
	if err != nil {
		t.Fatalf("Acquire 出错：%v", err)
	}
	if _, err := k.Exec("1+1", DefaultKernelTimeoutMs); err != nil {
		t.Fatalf("首次执行应成功：%v", err)
	}
	ks.CloseAll()

	select {
	case <-k.waited:
	case <-time.After(20 * time.Second):
		t.Fatal("CloseAll 之后 cmd.Wait 没返回：常驻进程没被收尸")
	}
	waitLinesClosed(t, k, 20*time.Second, "CloseAll 之后 reader 没收场")
}

// TestFence_ReaderSendIsGuardedByQuit 判据④：形状围栏。
//
// 行为用例抓不到「有人把发送挪回锁外/把 quit 忘了」——在没有孙进程的机器上那样写照样全绿，
// 只在 nvm shim 那种环境泄。所以源码层面钉住这三处接线。
func TestFence_ReaderSendIsGuardedByQuit(t *testing.T) {
	src := readNodesSource(t, "kernel.go")

	body := funcBodyOf(t, src, "func (k *Kernel) readStdout(")
	for _, want := range []string{"case k.lines <- line:", "case <-k.quit:"} {
		if !strings.Contains(body, want) {
			t.Fatalf("readStdout 里缺少 %s：搬运行的出口必须和判死信号一起 select", want)
		}
	}
	if n := strings.Count(body, "close(k.lines)"); n != 1 {
		t.Fatalf("readStdout 里 close(k.lines) 出现 %d 次，期望 1（且必须是 defer 那一次）", n)
	}
	if !strings.Contains(body, "defer close(k.lines)") {
		t.Fatal("readStdout 没有 defer close(k.lines)：quit 那条路会让消费者等不到 EOF")
	}

	cl := funcBodyOf(t, src, "func (k *Kernel) closeLocked() {")
	if !strings.Contains(cl, "close(k.quit)") {
		t.Fatal("closeLocked 没有喊停 reader：判死信号接不到发送那一步")
	}
	sk := funcBodyOf(t, src, "func startKernel(dir, kind string, env []string) (*Kernel, error) {")
	if !strings.Contains(sk, "go k.readStdout(") {
		t.Fatal("startKernel 没有走 readStdout：扫描循环又回到不可测的内联协程")
	}
	if strings.Contains(sk, "bufio.NewScanner") {
		t.Fatal("startKernel 里还在直接建 scanner：那段必须留在 readStdout")
	}
}

// waitFor 轮询一个**正向**条件（不是「等它不发生」）。
func waitFor(t *testing.T, budget time.Duration, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(budget)
	for {
		if cond() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// readNodesSource 读同包源码并把行尾归一（工作树可能是 CRLF，裸 "\n}\n" 就找不到封口）。
func readNodesSource(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("读取 %s 失败：%v", name, err)
	}
	return strings.ReplaceAll(string(raw), "\r\n", "\n")
}

// funcBodyOf 从签名起截到第一列的收尾花括号。
func funcBodyOf(t *testing.T, src, sig string) string {
	t.Helper()
	i := strings.Index(src, sig)
	if i < 0 {
		t.Fatalf("源码里找不到 %s：本围栏的定位需要更新", sig)
	}
	rest := src[i:]
	j := strings.Index(rest, "\n}\n")
	if j < 0 {
		t.Fatalf("%s 的函数体没封口", sig)
	}
	return rest[:j]
}
