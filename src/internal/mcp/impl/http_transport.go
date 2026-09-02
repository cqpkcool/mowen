package impl

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/mcp"
	"github.com/mowen/mowen-go/src/internal/mcp/model"
)

const (
	mimeJSON = "application/json"
	mimeSSE  = "text/event-stream"
)

// HttpTransport 基于 HTTP 的传输（Streamable HTTP MCP），对应 Java HttpTransport。
//
// 每个 JSON-RPC 请求以 POST 发送到服务器地址，Accept 声明 application/json 与 text/event-stream。
// 若服务器以 SSE 流式返回，则按 data: 行解析事件、取其中带匹配 id 的消息作为响应；
// 否则直接解析 JSON 响应体。HTTP 方式下服务器可能不回推通知，故不维护后台读取线程。
type HttpTransport struct {
	def   *model.McpServerDef
	idGen atomic.Int64
}

// NewHttpTransport 构造。
func NewHttpTransport(def *model.McpServerDef) *HttpTransport {
	t := &HttpTransport{def: def}
	t.idGen.Store(1)
	return t
}

// Open 校验 url 存在（对应 Java 的 open 仅做参数校验）。
func (t *HttpTransport) Open() error {
	if t.def.URL() == "" {
		return mcp.NewMcpError("MCP(http) 缺少 url: " + t.def.ID())
	}
	return nil
}

// Request 发送一条 JSON-RPC 请求并阻塞等待响应。
func (t *HttpTransport) Request(req jsonx.Object, timeoutMs int64) (jsonx.Object, error) {
	id := t.idGen.Add(1)
	req.Put("jsonrpc", "2.0")
	req.Put("id", id)

	client := &http.Client{Timeout: time.Duration(timeoutMs) * time.Millisecond}
	httpReq, err := http.NewRequest(http.MethodPost, t.def.URL(), strings.NewReader(req.JSON()))
	if err != nil {
		return nil, mcp.NewMcpError("MCP(http) 构造请求失败: " + err.Error())
	}
	httpReq.Header.Set("Content-Type", mimeJSON)
	httpReq.Header.Set("Accept", mimeJSON+", "+mimeSSE)
	for k, v := range t.def.Headers() {
		httpReq.Header.Set(k, v)
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, mcp.NewMcpError("MCP(http) 请求失败: " + err.Error())
	}
	defer resp.Body.Close()
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, mcp.NewMcpError("MCP(http) 读取响应失败: " + err.Error())
	}
	body := string(bodyBytes)
	ct := ""
	if v := resp.Header.Get("Content-Type"); v != "" {
		ct = strings.ToLower(v)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, mcp.NewMcpError("MCP(http) 请求失败，状态码 " + strconv.Itoa(resp.StatusCode) + ": " + truncate(body))
	}

	if strings.Contains(ct, "text/event-stream") {
		// SSE：data: {...} 行，取带匹配 id 的事件
		for _, raw := range strings.Split(body, "\n") {
			ln := strings.TrimSpace(raw)
			if !strings.HasPrefix(ln, "data:") {
				continue
			}
			data := strings.TrimSpace(strings.TrimPrefix(ln, "data:"))
			if data == "" || data == "[DONE]" {
				continue
			}
			msg := jsonx.ParseObject(data)
			if msg == nil {
				continue
			}
			if idMatches(msg, id) {
				return msg, nil
			}
		}
		return nil, mcp.NewMcpError("MCP(http) SSE 响应中未找到匹配 id 的回复: " + t.def.ID())
	}

	msg := jsonx.ParseObject(body)
	if msg == nil {
		return nil, mcp.NewMcpError("MCP(http) 响应无法解析: " + truncate(body))
	}
	if idMatches(msg, id) {
		return msg, nil
	}
	// 有些实现把结果直接放在顶层而不带 id，做兼容
	if !msg.Has("id") && (msg.Has("result") || msg.Has("error")) {
		return msg, nil
	}
	return nil, mcp.NewMcpError("MCP(http) 响应 id 不匹配: " + t.def.ID())
}

// notifyTimeoutMs Notify 的默认超时。
//
// 【可用性】早期实现用零值 http.Client（无 Timeout），而 DefaultMcpClient.Connect 在握手时
// 必调 Notify、McpRegistry.Start 又同步调用 Connect —— 任何不响应的 HTTP MCP 服务器
// 会永久挂住服务启动与 /api/mcp/reload。
const notifyTimeoutMs = 10000

// Notify 发送一条通知（无 id，不等待响应）。
func (t *HttpTransport) Notify(note jsonx.Object) error {
	note.Put("jsonrpc", "2.0")
	if !note.Has("id") {
		note.Remove("id")
	}
	client := &http.Client{Timeout: notifyTimeoutMs * time.Millisecond}
	httpReq, err := http.NewRequest(http.MethodPost, t.def.URL(), strings.NewReader(note.JSON()))
	if err != nil {
		return mcp.NewMcpError("MCP(http) 构造通知失败: " + err.Error())
	}
	httpReq.Header.Set("Content-Type", mimeJSON)
	httpReq.Header.Set("Accept", mimeJSON+", "+mimeSSE)
	for k, v := range t.def.Headers() {
		httpReq.Header.Set(k, v)
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return mcp.NewMcpError("MCP(http) 通知失败: " + err.Error())
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return nil
}

// Close HTTP 无状态，无需释放。
func (t *HttpTransport) Close() {}

// idMatches 判断响应 id 是否与请求 id 匹配（对齐 Java idMatches：数字按 long 比较，否则按字符串比较）。
func idMatches(msg jsonx.Object, id int64) bool {
	v := msg.Get("id")
	if v == nil {
		return false
	}
	if n, ok := jsonx.TryLong(v); ok {
		return n == id
	}
	return fmt.Sprint(v) == fmt.Sprint(id)
}

// truncate 截断过长响应体（按 rune 计，避免切断 UTF-8 字符）。
func truncate(s string) string {
	runes := []rune(s)
	if len(runes) > 500 {
		return string(runes[:500]) + "…"
	}
	return s
}
