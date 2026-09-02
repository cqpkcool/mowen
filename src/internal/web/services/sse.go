package services

import (
	"fmt"
	"net/http"
	"sync"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// Sse SSE 输出通道：帧格式固定为 event: <name>\ndata: <json>\n\n。
// 对应 Java com.mowen.chatroom.web.services.Sse。
//
// 写失败（客户端关掉页面）只置 broken 标记，不抛异常——对话主循环必须能正常跑完并落库。
type Sse struct {
	w      http.ResponseWriter
	f      http.Flusher
	mu     sync.Mutex // B1：Send/Comment/Broken 并发保护，消除发布者 goroutine 与请求 goroutine 并发写同一 ResponseWriter
	broken bool
}

// OpenSse 发送响应头并接管连接。
//
// 成功后会立即把 Ctx 标记为已提交（committed）：本函数已经写出了 200 响应头，
// 此后路由层的错误 / panic 兜底不得再写一次包络——否则既触发 net/http 的
// "superfluous response.WriteHeader call" 告警，又会把错误 JSON 混进 SSE 事件流。
// （router.dispatch 里 "recovered panic after response committed" 分支正是为此设计。）
func OpenSse(c *Ctx) (*Sse, error) {
	w := c.W
	f, ok := w.(http.Flusher)
	if !ok {
		return nil, fmt.Errorf("streaming unsupported by http server")
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-store")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	// 与 JSON 响应同一套 CORS 判定
	ApplyCors(w, c.R)
	w.WriteHeader(200)
	c.markCommitted()
	return &Sse{w: w, f: f}, nil
}

// Broken 连接是否已断开。
func (s *Sse) Broken() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.broken
}

// Send 发送一帧：event: <name>\ndata: <json>\n\n。
func (s *Sse) Send(event string, data jsonx.Object) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken {
		return
	}
	if data == nil {
		data = jsonx.NewObject()
	}
	frame := "event: " + event + "\ndata: " + data.JSON() + "\n\n"
	_, err := fmt.Fprint(s.w, frame)
	if err != nil {
		s.broken = true
		return
	}
	s.f.Flush()
}

// Comment 注释帧：保活，不触发前端事件。
func (s *Sse) Comment(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken {
		return
	}
	_, err := fmt.Fprint(s.w, ": "+text+"\n\n")
	if err != nil {
		s.broken = true
		return
	}
	s.f.Flush()
}
