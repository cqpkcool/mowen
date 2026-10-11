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

	mu         sync.Mutex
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
			t.mu.Lock()
			ch, exists := t.pending[id]
			if exists {
				delete(t.pending, id)
			}
			t.mu.Unlock()
			if exists {
				ch <- msg
			}
		} else if msg.Has("method") {
			// 通知（如 notifications/message）：记录日志，不关联
			t.mu.Lock()
			t.lastLog = msg.JSON()
			t.mu.Unlock()
		}
	}
}

// failAll EOF 时让所有挂起请求失败：关闭其 channel，request 端据此判定连接已关闭。
func (t *StdioTransport) failAll() {
	t.mu.Lock()
	pending := t.pending
	t.pending = map[int64]chan jsonx.Object{}
	t.mu.Unlock()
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
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil, mcp.NewMcpError("MCP 连接已关闭: " + t.def.ID())
	}
	t.pending[id] = ch
	t.mu.Unlock()

	// 写请求（对齐 Java synchronized(writer)）
	t.mu.Lock()
	if t.writer != nil {
		if _, werr := t.writer.WriteString(req.JSON() + "\n"); werr != nil {
			t.mu.Unlock()
			t.removePending(id)
			return nil, mcp.NewMcpError("MCP 写入请求失败: " + t.def.ID() + ": " + werr.Error())
		}
		if werr := t.writer.Flush(); werr != nil {
			t.mu.Unlock()
			t.removePending(id)
			return nil, mcp.NewMcpError("MCP 写入请求失败: " + t.def.ID() + ": " + werr.Error())
		}
	}
	t.mu.Unlock()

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
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.writer == nil {
		return nil
	}
	if _, err := t.writer.WriteString(note.JSON() + "\n"); err != nil {
		return mcp.NewMcpError("MCP(stdio) 写入通知失败: " + err.Error())
	}
	return t.writer.Flush()
}

// Close 发送 exit 通知、强杀进程并等待读取协程退出。
func (t *StdioTransport) Close() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	t.mu.Unlock()

	// 尽力发送 exit 通知
	t.mu.Lock()
	if t.writer != nil {
		_, _ = t.writer.WriteString(jsonx.NewObject().
			Put("jsonrpc", "2.0").
			Put("method", "exit").JSON() + "\n")
		_ = t.writer.Flush()
	}
	t.mu.Unlock()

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

func (t *StdioTransport) removePending(id int64) {
	t.mu.Lock()
	delete(t.pending, id)
	t.mu.Unlock()
}
