package services

import (
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// Sse SSE 输出通道：帧格式固定为 event: <name>\ndata: <json>\n\n。
// 对应 Java com.mowen.chatroom.web.services.Sse。
//
// 写失败（客户端关掉页面）只置 broken 标记，不抛异常——对话主循环必须能正常跑完并落库。
//
// 两种写出模式：
//   - 同步（默认，状态流等自用连接）：Send/Comment 在调用方 goroutine 里直接落盘，持 mu 保证一帧不被劈开。
//   - 泵（StartPump 之后，对话流用）：Send/Comment 只把帧塞进有界队列，由一个专属协程串行落盘。
//     加这条通道是为了消灭「一个读不动 socket 的客户端把引擎 goroutine 卡在半个节点里」这个 wedge，
//     不要在此处退回内联写。泵停过之后连接进入终态：新帧只丢不写（见 route 的 stopped）。
type Sse struct {
	w      http.ResponseWriter
	f      http.Flusher
	mu     sync.Mutex // B1：Send/Comment/Broken 并发保护，消除发布者 goroutine 与请求 goroutine 并发写同一 ResponseWriter
	broken bool

	// 泵态：q/quit/done 只在 pumping==true 时有效；dropped 记录因队列满而被丢弃的帧数。
	q       chan sseFrame
	quit    chan struct{}
	done    chan struct{}
	pumping bool
	stopped bool // StopPump 彻底收尾后置真：此后新帧一律丢弃，绝不再内联写（见 route）
	dropped int64
}

// sseFrame 一帧待写出的 SSE 文本（event 与 data 已成型；comment 为 true 时写出 ": text\n\n"）。
type sseFrame struct {
	event   string
	data    jsonx.Object
	comment bool
	text    string
}

// sseQueueDepth 泵队列深度：够一次 DONE 携带的全量 history 之外还有余量。
// 超过它说明客户端已经落后几百帧，此时丢最旧、保最新（最新那帧带全量 history，前端据此对账），
// 也**绝不**回压发布者。
const sseQueueDepth = 512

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

// StartPump 起一个专属写出协程：此后 Send/Comment 只入队（非阻塞），由该协程串行落盘。
//
// 为什么必须有这条通道（P0-2 修的 wedge）：出站总线是在**发布者自己的 goroutine** 里内联回调
// 订阅者的（chat.SessionOutputBus.Publish），而订阅者最终走到下面的 Fprint+Flush。服务器刻意不设
// WriteTimeout，于是一个「静默消失」的客户端（笔记本睡眠、中间设备断链而没发 RST）会让 Fprint
// 堵在满 TCP 窗口上 —— 卡住的就是正在跑 agent loop 的那个 goroutine，它停在半个节点里，
// 引擎只在节点之间检查中止，于是 run 永远 running、producing 窗口不关、调度槽不返。
// 入队不阻塞发布者，这个 wedge 就不存在了。
//
// 未调本方法的连接（状态流等）保持改造前的同步写语义，一字未变。
func (s *Sse) StartPump() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pumping || s.broken {
		return
	}
	s.q = make(chan sseFrame, sseQueueDepth)
	s.quit = make(chan struct{})
	s.done = make(chan struct{})
	s.pumping = true
	s.stopped = false // 允许起停后重起（生产里每连接只起一次，这里只是不给自己留终态死锁）
	go s.pumpLoop(s.q, s.quit, s.done)
}

// StopPump 停止泵并把已排队的尾部尽力写完，返回时保证不再有本连接的写出协程在跑
// （否则 handler 返回后还有协程往 ResponseWriter 里写字节，是 net/http 明确禁止的用法）。
// within 内没排空只记一条 Warn 并继续等：卡住的写终会因连接被回收而报错，协程随即退出。
// 返回 false 表示这次收尾花了超过 within（客户端太慢或已死），供调用方记指标。
// 收尾后连接进入终态 stopped：此后的 Send/Comment 一律丢帧，不再交还给同步内联写（见 route）。
func (s *Sse) StopPump(within time.Duration) bool {
	s.mu.Lock()
	if !s.pumping {
		s.mu.Unlock()
		return true
	}
	quit, done, dropped := s.quit, s.done, s.dropped
	s.pumping = false
	s.mu.Unlock()

	close(quit)
	clean := true
	select {
	case <-done:
	case <-time.After(within):
		clean = false
		webLog.Warnf("SSE 写出协程 %s 内未收尾（客户端过慢或已断开），继续等待以免 handler 返回后仍有协程写连接 dropped=%d", within, dropped)
		<-done
	}
	// 协程确实退出后才交还写出权：此后 q==nil 且 stopped=true，route 只会丢帧，
	// 不会再交还给同步内联路径（见 route）。
	// 若在等 done 之前就把 q 清掉，一个仍在总线回调里的发布者会切到同步路径，
	// 与泵协程「双双写同一个 ResponseWriter」把帧劈开。
	s.mu.Lock()
	s.q, s.quit, s.done = nil, nil, nil
	s.stopped = true
	s.mu.Unlock()
	return clean
}

// PumpDropped 因队列满被丢弃的帧数（泵关闭后仍可读）。
func (s *Sse) PumpDropped() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dropped
}

// pumpLoop 泵协程：唯一写者。收到 quit 后把队列里剩下的写完再退（最后一帧通常是带全量
// history 的 DONE，不能丢）。写失败即置 broken 并退出——此后 route() 会直接丢弃新帧。
func (s *Sse) pumpLoop(q chan sseFrame, quit chan struct{}, done chan struct{}) {
	defer close(done)
	for {
		select {
		case fr := <-q:
			if !s.writeFromPump(fr) {
				return
			}
		case <-quit:
			for {
				select {
				case fr := <-q:
					if !s.writeFromPump(fr) {
						return
					}
				default:
					return
				}
			}
		}
	}
}

// writeFromPump 落盘一帧并刷缓冲。**不**持 mu 做 I/O：那会让 Broken() 被一个卡死的写挡住，
// 而这个正是 awaitTailEnd 用来判断「该不该退」的。一帧不被劈开由「本协程是唯一写者」保证。
func (s *Sse) writeFromPump(fr sseFrame) bool {
	if _, err := fmt.Fprint(s.w, fr.render()); err != nil {
		s.mu.Lock()
		s.broken = true
		s.mu.Unlock()
		return false
	}
	s.f.Flush()
	return true
}

// route 在锁内决定一帧的去向：true=已处理（入队或直接丢弃），false=请调用方同步落盘。
//
// 判据是 q 而非 pumping：StopPump 置 pumping=false 后泵协程还要把队列尾部写完，那段时间里
// q 仍非空，新帧继续走队列（可能被丢，但绝不会出现两个写者），直到 StopPump 等到协程退出
// 才把 q 置 nil 并置 stopped。
//
// stopped 是这道闸的**终态**：起停过泵的连接，其 handler 已经或即将返回，此后
// ResponseWriter 归 net/http 所有，再内联写一个字节都是未定义行为（串台/panic）。
// 而退订与 Publish 的遍历快照之间存在竞态窗口（chat_handler 的 defer 顺序无法消除：
// 发布者可能已取到订阅者列表、尚未回调），所以这一侧必须禁写——丢帧的代价只是尾巴上一帧
// 输出，内联写的代价是引擎协程重新被慢客户端 wedge（正是 StartPump 要消灭的东西）
// 加字节落进已复用的连接。从未起过泵的连接（状态流自用同步写）不在此列，语义不变。
func (s *Sse) route(fr sseFrame) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken || s.stopped {
		return true // 已断链 / 泵已彻底收尾：任何路径都不许再写
	}
	q := s.q
	if q == nil {
		return false
	}
	select {
	case q <- fr:
	default:
		// 队列满 = 客户端已落后 sseQueueDepth 帧。丢最旧、保最新（最新那帧通常才带全量 history），
		// 但无论哪种情况都绝不回压发布者。
		select {
		case <-q:
			s.dropped++
		default:
		}
		select {
		case q <- fr:
		default:
			s.dropped++
		}
	}
	return true
}

// render 帧文本。
func (f sseFrame) render() string {
	if f.comment {
		return ": " + f.text + "\n\n"
	}
	return "event: " + f.event + "\ndata: " + f.data.JSON() + "\n\n"
}

// Send 发送一帧：event: <name>\ndata: <json>\n\n。泵态下入队即返回。
func (s *Sse) Send(event string, data jsonx.Object) {
	if data == nil {
		data = jsonx.NewObject()
	}
	fr := sseFrame{event: event, data: data}
	if s.route(fr) {
		return
	}
	// 同步模式（未起泵）：与改造前逐字一致——持 mu 落盘，保证一帧不被并发写劈开。
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken {
		return
	}
	if _, err := fmt.Fprint(s.w, fr.render()); err != nil {
		s.broken = true
		return
	}
	s.f.Flush()
}

// Comment 注释帧：保活，不触发前端事件。泵态下入队即返回。
func (s *Sse) Comment(text string) {
	fr := sseFrame{comment: true, text: text}
	if s.route(fr) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken {
		return
	}
	if _, err := fmt.Fprint(s.w, fr.render()); err != nil {
		s.broken = true
		return
	}
	s.f.Flush()
}
