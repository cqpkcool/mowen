package nodes

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"embed"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/subproc"
)

//go:embed kernel_harness.mjs kernel_harness.py
var kernelFS embed.FS

// CodeAct 持久内核（架构 8）。
//
// 与 run_terminal_cmd 的区别是本质的：终端工具是「一次调用一个进程」，变量、已加载的
// 数据帧、打开的连接在两次调用之间全部丢失——文档 §8 明说「维持持久化 REPL 会话，
// 否则优势丢一半」。这里每个 repl 节点在**一次 run 内**持有同一个内核进程，
// 跨画布回环复用同一命名空间，大数据留在内核里、只有摘要进上下文。
//
// 隔离边界（诚实声明）：Node 内核跑在 vm 沙箱（无 require/process/fetch），Python 内核
// 是普通解释器进程。这只能挡误操作与越界 import 的便利路径，**不是安全沙箱**；
// 真正的强隔离要容器/gVisor 级，见 docs/8种ai agent架构.md §8 工程要点。

const (
	// KernelNode 使用内置 Node 解释器（项目已依赖 node 跑 e2e runner，默认可用面最大）。
	KernelNode = "node"
	// KernelPython 使用本机 python3/python。
	KernelPython = "python"

	// DefaultKernelTimeoutMs 单次代码执行上限。
	DefaultKernelTimeoutMs = 30000
	// kernelGraceMs 请求-响应往返的额外宽限：超过即判内核失忆并重启。
	kernelGraceMs = 2000
	// kernelOutputCap 单次执行回喂上下文的字符上限（stdout/stderr/值合计前各自截断）。
	kernelOutputCap = 8000
	// kernelWaitDelay 子进程已退出、但它留下的管道还没 EOF 时的收尸上限（见 startKernel）。
	kernelWaitDelay = 3 * time.Second
)

// KernelResult 一次代码执行的结构化结果。
type KernelResult struct {
	OK         bool   `json:"ok"`
	Logs       string `json:"logs"`
	Value      string `json:"value"`
	Error      string `json:"error"`
	DurationMs int64  `json:"durationMs"`
	// Restarted 本次执行前内核是否因超时/崩溃被重启（true = 之前的变量已丢失，必须让模型知道）。
	Restarted bool `json:"restarted,omitempty"`
}

// Render 把结果渲染成回喂模型的观察文本（stdout / 返回值 / 异常栈三段，按需出现）。
func (r KernelResult) Render() string {
	var sb strings.Builder
	if r.Restarted {
		sb.WriteString("（注意：上一次执行卡死或崩溃，内核已重启，此前定义的变量全部丢失，需要重新准备数据。）\n")
	}
	if strings.TrimSpace(r.Logs) != "" {
		sb.WriteString("stdout:\n" + clip(r.Logs, kernelOutputCap) + "\n")
	}
	if strings.TrimSpace(r.Value) != "" && r.Value != "undefined" && r.Value != "None" {
		sb.WriteString("=> " + clip(r.Value, kernelOutputCap) + "\n")
	}
	if strings.TrimSpace(r.Error) != "" {
		sb.WriteString("异常:\n" + clip(r.Error, kernelOutputCap) + "\n")
	}
	if sb.Len() == 0 {
		return "（执行成功，无输出）"
	}
	return sb.String()
}

// KernelState run 级内核池：按节点 ID 持有常驻进程，run 结束统一 CloseAll。
type KernelState struct {
	mu     sync.Mutex
	procs  map[string]*Kernel
	dir    string
	dirErr error
}

// NewKernelState 构造空内核池（惰性建临时目录）。
func NewKernelState() *KernelState { return &KernelState{procs: map[string]*Kernel{}} }

// Acquire 取该节点的内核；不存在或已死则重启一个。
// 返回的 Kernel 并发不安全，但画布是顺序单路径漫游，同一时刻只有一个节点在跑。
func (s *KernelState) Acquire(nodeID, kind string, env []string) (*Kernel, bool, error) {
	if s == nil {
		return nil, false, fmt.Errorf("内核状态未初始化")
	}
	if kind == "" {
		kind = KernelNode
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if k := s.procs[nodeID]; k != nil && !k.dead && k.kind == kind {
		return k, false, nil
	}
	restarted := s.procs[nodeID] != nil
	dir, err := s.workDirLocked()
	if err != nil {
		return nil, restarted, err
	}
	k, err := startKernel(dir, kind, env)
	if err != nil {
		delete(s.procs, nodeID)
		return nil, restarted, err
	}
	if old := s.procs[nodeID]; old != nil {
		old.close()
	}
	s.procs[nodeID] = k
	return k, restarted, nil
}

// workDirLocked 内核脚本的落盘目录（go:embed 的内容需写成真实文件才能被解释器执行）。
func (s *KernelState) workDirLocked() (string, error) {
	if s.dirErr != nil {
		return "", s.dirErr
	}
	if s.dir != "" {
		return s.dir, nil
	}
	d, err := common.MkdirTemp("mowen-kernel-")
	if err != nil {
		s.dirErr = err
		return "", err
	}
	s.dir = d
	return d, nil
}

// CloseAll 关闭全部内核并清理临时目录（引擎在 run 收尾时调用；幂等）。
func (s *KernelState) CloseAll() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, k := range s.procs {
		k.close()
		delete(s.procs, id)
	}
	if s.dir != "" {
		_ = os.RemoveAll(s.dir)
		s.dir = ""
	}
}

// Kernel 一个常驻内核进程（JSON-line 协议）。
type Kernel struct {
	kind   string
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	lines  chan string
	stderr *syncBuffer
	pid    int

	// quit 在 closeLocked 里关闭：判死之后没有人再读 lines，
	// reader 协程必须能从「往 lines 发送」这一步脱身（见 readStdout）。
	quit     chan struct{}
	quitOnce sync.Once
	// waited 由 cmd.Wait 那条协程关闭，供用例断言子进程真的被收尸。
	waited chan struct{}
	// abandoned 有一次 stdin 写被预算掐掉、此刻还堵在管道里（收口顺序见 closeLocked）。
	abandoned bool

	seq  int
	dead bool
	mu   sync.Mutex
}

func startKernel(dir, kind string, env []string) (*Kernel, error) {
	var exe string
	switch kind {
	case KernelPython:
		exe = firstWorkingInterpreter("python3", "python")
	default:
		exe = firstWorkingInterpreter("node")
	}
	if exe == "" {
		return nil, fmt.Errorf("内核解释器不可用（kind=%s）：本机未找到可执行文件", kind)
	}
	name := "kernel_harness.mjs"
	if kind == KernelPython {
		name = "kernel_harness.py"
	}
	data, err := kernelFS.ReadFile(name)
	if err != nil {
		return nil, err
	}
	path := dir + string(os.PathSeparator) + name
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return nil, err
	}

	cmd := exec.Command(exe, path)
	subproc.NoConsole(cmd)
	// cmd.Stderr 交出去的是一个 io.Writer（syncBuffer），exec 因此自己造一根管道、
	// 再起一条拷贝协程去读它：那条协程要读到 EOF 才收摊，而 EOF 要等**所有**握着写端的人放手
	// （nvm/nvmd 那类 shim 的孙进程就握着）。没有上限时 cmd.Wait 就永久停在那里，
	// 每次判死泄漏一条协程加一对句柄。WaitDelay 给这一步封顶：表只在**直接子进程已退出**之后才起，
	// 所以它不会去抢杀一个还在跑代码的热内核。
	cmd.WaitDelay = kernelWaitDelay
	if len(env) > 0 {
		cmd.Env = env
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	k := &Kernel{kind: kind, cmd: cmd, stdin: stdin, lines: make(chan string, 1),
		stderr: &syncBuffer{}, pid: -1, quit: make(chan struct{}), waited: make(chan struct{})}
	cmd.Stderr = k.stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	k.pid = cmd.Process.Pid
	go k.readStdout(stdout)
	go func() { _ = cmd.Wait(); close(k.waited) }()
	return k, nil
}

// readStdout 把内核的 JSON-line 响应搬进 lines，进程退出后关闭 channel（Exec 据此判「内核已退出」）。
//
// 发送必须在 select 里带上 quit：closeLocked 之后没有任何人再读 lines，
// 而 lines 只有 1 格缓冲 —— 裸发送会把这条协程永久钉死，连带它手里那份最大 8MB 的
// scanner 缓冲（nvm shim 那类「Kill 只打到包装进程、孙进程照样往 stdout 喷」的环境里，
// 判死后仍会有成串响应涌进来，第二次发送就是钉死点）。
// 退出时照样 close(lines)：让可能还在 select 的消费者立刻拿到 EOF，而不是干等到 deadline。
func (k *Kernel) readStdout(stdout io.Reader) {
	defer close(k.lines)
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		// quit 为 nil（手工构造的 Kernel）时这一支永不就绪，等价于裸发送。
		select {
		case k.lines <- line:
		case <-k.quit:
			return
		}
	}
}

var (
	interpMu    sync.Mutex
	interpCache = map[string]string{}
)

// interpProbeBudget 单个解释器探活的时间上限（包级 var：测试要把它调小才能构造出「探活卡死」）。
//
// 为什么必须有上限：Windows 的 `python3` 应用执行别名会真的弹一个商店占位程序，它可以在
// 前台对话框上无限期挂住；没有预算就等于一次挂起停掉全机所有 worker 的所有 repl 节点。
var interpProbeBudget = 8 * time.Second

// interpProbeWaitDelay 杀掉探活进程后再给多久收尸；超过就不再等（见 probeInterpreter）。
var interpProbeWaitDelay = 2 * time.Second

// firstWorkingInterpreter 返回首个**真能启动**的解释器路径（全不可用返回空串）。
//
// 为什么不能只看 PATH：Windows 自带的 `python3` 常是「应用执行别名」占位程序，
// LookPath 命中但进程一启动就退出（9009），CodeAct 的 Python 内核于是永远起不来。
// 这里对每个候选跑一次 --version 探活，结果按候选串缓存（探活要起子进程，不该每次提交都做）。
//
// 锁的口径（本次修复的全部要点）：interpMu 只护缓存，**绝不护探活过程**。
// 早先的写法是 `Lock(); defer Unlock()` 罩住整段，于是探活挂住 = 包级锁永不释放 =
// 所有 worker 的所有 repl 节点一起卡死（每个新 run 都要 Acquire 内核 → 都要探活）。
// 现在读缓存/写缓存各自一次短临界区，中间那段不持锁：宁可两个 goroutine 重复探同一组候选
// （幂等、最多浪费一次 --version），也不能把它们串在一把会被挂起的锁上。
func firstWorkingInterpreter(names ...string) string {
	key := strings.Join(names, "\x00")
	interpMu.Lock()
	p, ok := interpCache[key]
	interpMu.Unlock()
	if ok {
		return p
	}
	found := probeInterpreters(names)
	interpMu.Lock()
	interpCache[key] = found
	interpMu.Unlock()
	return found
}

// probeInterpreters 按候选顺序探活，返回首个可用者（全不可用返回空串）。
// 整组候选共用一份预算：第三个候选不该在第一个挂满 8s 之后再白等。
func probeInterpreters(names []string) string {
	ctx, cancel := context.WithTimeout(context.Background(), interpProbeBudget)
	defer cancel()
	for _, n := range names {
		p, err := exec.LookPath(n)
		if err != nil {
			continue
		}
		if probeInterpreter(ctx, p) {
			return p
		}
	}
	return ""
}

// probeInterpreter 跑一次 `<exe> --version`，超时/起不来/非零退出都算不可用。
func probeInterpreter(ctx context.Context, exe string) bool {
	cmd := exec.CommandContext(ctx, exe, "--version")
	subproc.NoConsole(cmd)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	// 光有 CommandContext 不够：Kill 之后 Wait 还要等描述符关闭，而孙进程（别名 shim 起的真解释器、
	// 或继承了同一个 stdout 句柄的任何东西）能让它继续挂。WaitDelay 是给这一步兜底的。
	cmd.WaitDelay = interpProbeWaitDelay
	return cmd.Run() == nil
}

// Exec 提交一段代码并等结构化响应；超时即判死并重启（下次调用会新建进程）。
func (k *Kernel) Exec(code string, timeoutMs int) (KernelResult, error) {
	if k == nil {
		return KernelResult{}, fmt.Errorf("内核未启动")
	}
	if timeoutMs <= 0 {
		timeoutMs = DefaultKernelTimeoutMs
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	// 已关闭/已判死的内核不能再提交：closeLocked 会置空 stdin，直接写会 nil 解引用 panic
	// （run 收尾与仍在途的节点执行撞上时，宁可回一个错误让上层重建）。
	if k.dead || k.stdin == nil {
		return KernelResult{}, fmt.Errorf("内核已关闭，需重建")
	}
	k.seq++
	id := k.seq
	req, _ := json.Marshal(map[string]any{"id": id, "code": code, "timeoutMs": timeoutMs})
	// 预算在写之前就武装：这一次写和那一次等响应共用一个上限。
	deadline := time.NewTimer(time.Duration(timeoutMs+kernelGraceMs) * time.Millisecond)
	defer deadline.Stop()
	// 为什么写也要进预算：内核跑着上一段死循环时**根本不读 stdin**，管道缓冲一满，
	// 这一次 Write 就永久停在那里（Python 内核没有脚本级超时，全靠 Go 侧这一层）。
	// 旧的形状是裸写 + 写完之后才武装 deadline，于是 k.mu 被一场没有上限的 I/O 占着：
	// 超时分支进不去，close()/MarkDead()（run 收尾那条链）排在同一把锁后面一起钉死。
	// 写交给一条协程做，主路只等预算 —— 持锁时长从「没有上限」变成「不超过 timeoutMs+宽限」。
	writeDone := make(chan error, 1) // 上限 1：放弃之后写协程也总能收摊，不会停在发送上
	// 句柄先捕获一份：放弃那一步会把 k.stdin 置空，写协程若再读那个字段就是无锁读（数据竞争）。
	stdin := k.stdin
	go func() { _, err := stdin.Write(append(req, '\n')); writeDone <- err }()
	var werr error
	select {
	case werr = <-writeDone:
	case <-deadline.C:
		k.abandonLocked(writeDone)
		return KernelResult{
			Error: fmt.Sprintf("执行超过 %dms，内核已被强制重启（此前定义的变量全部丢失）", timeoutMs),
		}, nil
	}
	if werr != nil {
		k.dead = true
		return KernelResult{}, fmt.Errorf("内核写入失败: %w", werr)
	}
	select {
	case line, ok := <-k.lines:
		if !ok {
			k.dead = true
			// stderr 只能取一次（Drain 会清空），否则错误消息里就没了故障线索。
			trail := firstLine(k.stderr.Drain())
			return KernelResult{Error: trail}, fmt.Errorf("内核已退出: %s", trail)
		}
		var resp KernelResult
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			k.dead = true
			return KernelResult{}, fmt.Errorf("内核响应解析失败: %v; 原文=%s", err, clip(line, 400))
		}
		resp.Logs = strings.TrimSpace(resp.Logs)
		resp.Error = strings.TrimSpace(resp.Error)
		return resp, nil
	case <-deadline.C:
		// 卡死的代码没法中途打断解释器主循环，只能整进程杀掉——命名空间随之丢失。
		k.dead = true
		k.closeLocked()
		return KernelResult{
			Error: fmt.Sprintf("执行超过 %dms，内核已被强制重启（此前定义的变量全部丢失）", timeoutMs),
		}, nil
	}
}

// MarkDead 显式标记内核不可用（协议错乱时由调用方置位）。
func (k *Kernel) MarkDead() {
	if k == nil {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.dead = true
	k.closeLocked()
}

func (k *Kernel) close() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.closeLocked()
}

func (k *Kernel) closeLocked() {
	// 先喊停 reader：这条之后 lines 再没有人读（closeLocked 会把 dead 置上的调用方一路带到重建）。
	// Once 是因为 closeLocked 会被重复调用（超时判死 → 上层再 MarkDead / CloseAll）。
	k.quitOnce.Do(func() { close(k.quit) })
	if k.abandoned {
		// 有一条写还堵在管道里 —— 这一条**不能**先关 stdin，顺序反过来（先 Kill）。
		//
		// Windows 上 StdinPipe 给的是同步管道句柄（os.Pipe 建的两端不进 netpoll，
		// internal/poll 里 isBlocking=true）：WriteFile 没有 OVERLAPPED，CancelIoEx 取消不掉它，
		// 而 Close 要等在飞 I/O 放出引用（fdMutex + csema）才返回。于是「先 Close 再 Kill」
		// 在这里是自己等自己：Close 等那次写，那次写等读端关掉，读端要靠 Kill 才关。
		// 现在句柄已经交给那条写协程（它写完之后自己 Close），这里只剩 Kill。
		if k.cmd != nil && k.cmd.Process != nil {
			_ = k.cmd.Process.Kill()
		}
		return
	}
	// 顺序有讲究：先关 stdin，两个 harness 都是「stdin EOF 即自行退出」，
	// 这样即使 Kill 打不到真解释器（node 被 nvmd/nvm 的 shim 包装时，Kill 只终结包装进程，
	// 孙进程仍活着），内核也会自己收摊；Kill 只是兜底。
	if k.stdin != nil {
		_ = k.stdin.Close()
		k.stdin = nil
	}
	if k.cmd != nil && k.cmd.Process != nil {
		_ = k.cmd.Process.Kill()
	}
}

// abandonLocked 掐掉一次写不进去的提交：判死、先杀进程，并把 stdin 句柄移交给那条写协程。
//
// 只在 Exec 的写超时分支调用，调用时持有 k.mu。移交之后 k.stdin=nil，所以后续任何一次
// close()/MarkDead() 都不会替那次堵死的写等句柄 —— 这正是这次改动的目的：收尾路径不能被一次写不进去的提交钉住。
// 句柄最终仍会被关掉（那条写协程一返回就关），前提是 Kill 真的关掉了读端；
// shim 包一层、孙进程握着读端时这句柄会多活一阵，但不再有调用方被它钉住。
func (k *Kernel) abandonLocked(writeDone chan error) {
	k.dead = true
	k.abandoned = true
	if k.cmd != nil && k.cmd.Process != nil {
		_ = k.cmd.Process.Kill()
	}
	stdin := k.stdin
	k.stdin = nil
	go func() {
		<-writeDone
		_ = stdin.Close() // 句柄此刻只属于这条协程：写完就放掉，不等任何人
	}()
}

// syncBuffer 并发安全的 stderr 缓冲（内核进程的报错线索不能丢）。
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// Drain 取出并清空当前缓冲内容。
func (b *syncBuffer) Drain() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.buf.String()
	b.buf.Reset()
	return s
}

// firstLine 取多行文本首行（错误摘要用）。
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// errNameLine 异常栈里真正说明「错在哪」的行：ReferenceError: ... / NameError: ... / ZeroDivisionError: ...
var errNameLine = regexp.MustCompile(`^[A-Za-z_][\w.]*(?:Error|Exception|Warning)[:：]`)

// errorSummary 从异常栈里挑出可行动的那一行。
//
// 栈首行往往只是位置头（Node 的 `repl.js:1` + 源码行 + `^`，Python 的
// `Traceback (most recent call last):`），把它当 issue 回灌给模型等于什么都没回灌——
// 修复轮只会照着位置头瞎猜。这里优先取首个 `XxxError: 说明` 行，取不到才退回首行。
func errorSummary(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if errNameLine.MatchString(line) {
			return clip(line, 400)
		}
	}
	return clip(firstLine(s), 400)
}
