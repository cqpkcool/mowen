package impl

import (
	"bufio"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/mcp"
	"github.com/mowen/mowen-go/src/internal/mcp/model"
	"github.com/mowen/mowen-go/src/internal/subproc"
)

// stdioCloseWait 是 Close 等读取协程收尾的上限。声明成 var 只为测试可临时调小，生产不改。
//
// 这条上限是规矩而不是优化：收尾路径上任何一处没有上限的等待，都会把「退出进程」这件事
// 交到子进程手里（chat 的 shutdownWaitBudget、托盘的 trayHandle.Shutdown 都是同一条）。
var stdioCloseWait = 2 * time.Second

// stdioExitTryWait 是 Close 为那句礼貌的 exit 通知愿意等写锁的上限，同样写成 var 只为测试可调小。
// 生产取 300ms：Close 本来就是要杀进程，为一封未必有人收的信多等不划算。
var stdioExitTryWait = 300 * time.Millisecond

// StdioTransport 基于本地子进程的 stdio 传输（JSON-RPC 行协议），对应 Java StdioTransport。
//
// 启动由 McpServerDef 描述的命令，通过进程标准输入写请求、标准输出读响应；
// 每条消息为一行 JSON。后台读取协程把「带 id 的响应」按 id 关联到对应 channel，
// 「不带 id 的通知」仅做记录（如服务端日志），实现请求/响应关联与并发安全。
type StdioTransport struct {
	def    *model.McpServerDef
	cmd    *exec.Cmd
	writer *bufio.Writer
	reader *bufio.Reader

	// stateMu 只护状态字段（closed / pending / lastLog），**绝不**在持它期间做管道 I/O。
	// 子进程不读 stdin 时那一次写会一直堵着，而唯一能把它解开的只有 Close 里的那次 Kill；
	// 旧接线一把 mu 同时管状态与写，于是「一根满管道」就能把三件事一起吞掉：
	// Close 取不到锁（记不了 closed、也走不到 Kill）、pump 派发响应取不到锁、EOF 时 failAll 取不到锁
	// —— 父进程等子进程把 stdin 读空，子进程等父进程放行收尾，整条退出链死锁在半个写请求上。
	stateMu sync.Mutex
	// writeMu 只保证「一行 JSON 不被劈开」，持它的范围就是那一次写本身（见 writeFrame）。
	writeMu sync.Mutex

	closed     bool
	idGen      atomic.Int64
	pending    map[int64]chan jsonx.Object
	lastLog    string
	readerDone chan struct{}
}

// NewStdioTransport 构造。
func NewStdioTransport(def *model.McpServerDef) *StdioTransport {
	t := &StdioTransport{
		def:     def,
		pending: map[int64]chan jsonx.Object{},
	}
	t.idGen.Store(1)
	return t
}

// Open 启动子进程并启动后台读取协程。
func (t *StdioTransport) Open() error {
	if t.def.Command() == "" {
		return mcp.NewMcpError("MCP(stdio) 缺少启动命令: " + t.def.ID())
	}
	cmd := exec.Command(t.def.Command(), t.def.Args()...)
	subproc.NoConsole(cmd)
	// 合并环境变量（对齐 Java pb.environment() 写回）
	env := os.Environ()
	for k, v := range t.def.Env() {
		env = append(env, k+"="+v)
	}
	cmd.Env = env

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return mcp.NewMcpError("MCP(stdio) 创建 stdin 失败: " + err.Error())
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return mcp.NewMcpError("MCP(stdio) 创建 stdout 失败: " + err.Error())
	}
	// 对齐 Java redirectErrorStream(false)：stderr 不合并，默认流向父进程 stderr
	if err := cmd.Start(); err != nil {
		return mcp.NewMcpError("MCP(stdio) 启动进程失败: " + err.Error())
	}

	t.cmd = cmd
	t.writer = bufio.NewWriter(stdin)
	t.reader = bufio.NewReader(stdout)
	t.readerDone = make(chan struct{})
	go t.pump()
	return nil
}

// pump 后台读取协程：逐行解析 JSON-RPC 消息并分发。
func (t *StdioTransport) pump() {
	defer close(t.readerDone)
	for {
		line, err := t.reader.ReadString('\n')
		if err != nil {
			// EOF / 读取错误：让所有挂起的请求失败（对齐 Java finally 块）
			t.failAll()
			return
		}
		line = strings.TrimRight(line, "\r\n")
		if strings.TrimSpace(line) == "" {
			continue
		}
		msg := jsonx.ParseObject(line)
		if msg == nil {
			continue
		}
		if msg.Has("id") {
			id, ok := jsonx.TryLong(msg.Get("id"))
			if !ok {
				continue
			}
			t.stateMu.Lock()
			ch, exists := t.pending[id]
			if exists {
				delete(t.pending, id)
			}
			t.stateMu.Unlock()
			if exists {
				ch <- msg
			}
		} else if msg.Has("method") {
			// 通知（如 notifications/message）：记录日志，不关联
			t.stateMu.Lock()
			t.lastLog = msg.JSON()
			t.stateMu.Unlock()
		}
	}
}

// failAll EOF 时让所有挂起请求失败：关闭其 channel，request 端据此判定连接已关闭。
func (t *StdioTransport) failAll() {
	t.stateMu.Lock()
	pending := t.pending
	t.pending = map[int64]chan jsonx.Object{}
	t.stateMu.Unlock()
	for _, ch := range pending {
		close(ch)
	}
}

// Request 发送一条 JSON-RPC 请求并阻塞等待对应 id 的响应。
func (t *StdioTransport) Request(req jsonx.Object, timeoutMs int64) (jsonx.Object, error) {
	id := t.idGen.Add(1)
	req.Put("jsonrpc", "2.0")
	req.Put("id", id)

	ch := make(chan jsonx.Object, 1)
	t.stateMu.Lock()
	if t.closed {
		t.stateMu.Unlock()
		return nil, mcp.NewMcpError("MCP 连接已关闭: " + t.def.ID())
	}
	t.pending[id] = ch
	t.stateMu.Unlock()

	// 写请求：写锁只护住这一帧，状态锁此刻是放开着的（见结构体上那两条注释）。
	if werr := t.writeFrame(req.JSON() + "\n"); werr != nil {
		t.removePending(id)
		return nil, mcp.NewMcpError("MCP 写入请求失败: " + t.def.ID() + ": " + werr.Error())
	}

	select {
	case msg := <-ch:
		if msg == nil {
			// channel 被关闭（连接已关闭）
			return nil, mcp.NewMcpError("MCP 连接已关闭: " + t.def.ID())
		}
		return msg, nil
	case <-time.After(time.Duration(timeoutMs) * time.Millisecond):
		t.removePending(id)
		return nil, mcp.NewMcpError("MCP 请求超时: " + t.def.ID() + " method=" + req.Str("method"))
	}
}

// Notify 发送一条通知（无 id，不等待响应）。
func (t *StdioTransport) Notify(note jsonx.Object) error {
	note.Put("jsonrpc", "2.0")
	if !note.Has("id") {
		note.Remove("id")
	}
	if err := t.writeFrame(note.JSON() + "\n"); err != nil {
		return mcp.NewMcpError("MCP(stdio) 写入通知失败: " + err.Error())
	}
	return nil
}

// Close 发送 exit 通知、强杀进程并等待读取协程退出。
func (t *StdioTransport) Close() {
	t.stateMu.Lock()
	if t.closed {
		t.stateMu.Unlock()
		return
	}
	t.closed = true
	t.stateMu.Unlock()

	// 尽力发送 exit 通知——但只给它 stdioExitTryWait：写锁被一次堵在满管道上的写占着时，
	// 死等这把锁就是把「退出进程」交到子进程手里（与下面 stdioCloseWait 同一个死法、同一族教训）。
	if !t.notifyExitWithin(stdioExitTryWait) {
		common.LogOf("Mcp").Warnf("[mcp] %s 的 stdin 已满且没人读（还有一个写堵在里头），exit 通知不等了，直接结束子进程", t.def.ID())
	}

	if t.cmd != nil && t.cmd.Process != nil {
		_ = t.cmd.Process.Kill()
	}
	// 等待读取协程退出，但**有上限**。
	//
	// 「进程被杀后 stdout 关闭，pump 会因 EOF 结束」这句前提在 Windows 上不总成立：
	// Kill 只杀直接子进程，而 npx / uvx 这类包装器自己起的孙子进程**继承了 stdout 的写端**，
	// 那根管道就此永不 EOF，pump 就永不回工（本机探针实测：杀掉 cmd.exe 之后 12 秒读不到 EOF）。
	// 没有上限时这一句会把整条收尾链一起卡住 —— McpRegistry.Stop → app 的 cleanup →
	// 而那时托盘和窗口都已经收掉了：屏幕上什么都没有，进程却死活不退出，还握着数据根的锁
	// 和监听端口，此后每一次双击都被判成「已有实例在跑」。卡住的原因必须说得出口：
	// 用户看到的是「等了很久还是没关」，那一行日志是唯一能指向子进程的证据。
	if t.readerDone != nil {
		select {
		case <-t.readerDone:
		case <-time.After(stdioCloseWait):
			common.LogOf("Mcp").Warnf("[mcp] %s 的子进程在 %s 内没让 stdout 收尾"+
				"（多半是它自己起的孙子进程还握着那根管道），先继续关闭", t.def.ID(), stdioCloseWait)
		}
	}
}

// writeFrame 把一整行 JSON 交给子进程 stdin：写锁只护住这一帧不被劈开。
//
// 子进程不读 stdin 时管道会满，这一步就一直堵着——那是子进程的事，可**状态锁必须放开**：
// Close 记 closed、pump 派发响应、EOF 时的 failAll 都不许排在这次写后面（见结构体字段注释）。
func (t *StdioTransport) writeFrame(line string) error {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	if t.writer == nil {
		return nil // 还没 Open：与改造前一致，当作这条没发出去，不报错
	}
	if _, err := t.writer.WriteString(line); err != nil {
		return err
	}
	return t.writer.Flush()
}

// notifyExitWithin 尽力把那句 exit 写出去，最多等 within，返回是否写完了。
//
// 为什么不直接在 Close 里拿写锁：正有一个写堵在满管道上时，那把锁要等 Kill 之后才放开，
// 而 Close 自己就走不到 Kill —— 父进程等子进程读空 stdin，子进程等父进程放行收尾，互等成死锁。
// 通知协程自己持有写锁并用 defer 归还（不把锁的归属交给调用方），所以弃权之后它什么时候写完
// 都不影响 Close 往下杀进程；写完发现进程已经没了也无所谓，那本来就是一封礼貌信。
func (t *StdioTransport) notifyExitWithin(within time.Duration) bool {
	done := make(chan struct{})
	go func() {
		defer close(done)
		t.writeMu.Lock()
		defer t.writeMu.Unlock()
		t.sendExitNotice()
	}()
	select {
	case <-done:
		return true
	case <-time.After(within):
		return false
	}
}

// sendExitNotice 写那句礼貌的 exit；调用方必须已持有 writeMu。失败不外传——Close 的正事是结束子进程。
func (t *StdioTransport) sendExitNotice() {
	if t.writer == nil {
		return
	}
	_, _ = t.writer.WriteString(jsonx.NewObject().
		Put("jsonrpc", "2.0").
		Put("method", "exit").JSON() + "\n")
	_ = t.writer.Flush()
}

func (t *StdioTransport) removePending(id int64) {
	t.stateMu.Lock()
	delete(t.pending, id)
	t.stateMu.Unlock()
}
