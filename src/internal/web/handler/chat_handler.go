package handler

import (
	"context"
	"sync/atomic"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/chat"
	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// ChatHandler worker 对话路由：同步 /chat、流式 /chat/stream（SSE）。
// 对应 Java com.mowen.chatroom.web.handler.ChatHandler。
type ChatHandler struct {
	owner *WorkerHandler
}

func NewChatHandler(owner *WorkerHandler) *ChatHandler { return &ChatHandler{owner: owner} }

func (h *ChatHandler) register(r *services.Router) {
	for _, p := range PREFIXES {
		r.Post(p+"/:id/chat", h.chat)
		r.Post(p+"/:id/chat/stream", h.chatStream)
	}
}

// ------------------------------------------------------------ 对话

func (h *ChatHandler) chat(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	req := h.owner.buildRequest(c, w, false)
	if h.owner.bus.IsProducing(w.ID, req.SessionID()) {
		c.Fail(409, "BUSY", "会话正在处理上一条消息，请稍后再发")
		return nil
	}
	data := h.runSyncChat(w, req)
	c.Ok(data)
	return nil
}

// runSyncChat 在 producing 窗口内直接跑 agent，结束后返回完整 history。
func (h *ChatHandler) runSyncChat(w *daosvc.Worker, req *agentsvc.AgentRequest) jsonx.Object {
	sid := req.SessionID()
	h.owner.bus.StartProducing(w.ID, sid)
	h.owner.cancels.MarkRunning(w.ID, sid)
	defer func() {
		h.owner.bus.EndProducing(w.ID, sid)
		h.owner.cancels.MarkDone(w.ID, sid)
	}()
	listener := &syncListener{
		publish:   func(e agentsvc.AgentEvent) { h.owner.bus.Publish(w.ID, sid, e) },
		cancelled: func() bool { return h.owner.cancels.Cancelled(w.ID, sid) },
	}
	r := h.owner.RunChat(w.ID, sid, req, listener)
	data := r.ToJSON()
	data.Put("history", h.owner.historyJson(sid, 0, 0))
	if !r.Success {
		log.Warn("同步对话未成功 session=" + r.SessionID + " error=" + r.Error)
	}
	return data
}

type syncListener struct {
	publish   func(agentsvc.AgentEvent)
	cancelled func() bool
}

func (l *syncListener) OnEvent(e agentsvc.AgentEvent) { l.publish(e) }
func (l *syncListener) Cancelled() bool               { return l.cancelled() }

func (h *ChatHandler) chatStream(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	text := c.Str("message", "content", "text", "task")
	if isBlank(text) {
		h.consumeStream(c, w) // 消费端：仅订阅续看
	} else {
		h.produceStream(c, w) // 生产者：入队后返回
	}
	return nil
}

// consumeStream 消费端：打开 SSE 订阅出站总线续看 / 接收正在生产的任务输出。
func (h *ChatHandler) consumeStream(c *services.Ctx, w *daosvc.Worker) {
	sid := h.owner.sessionIdOf(c, w)
	sse, err := services.OpenSse(c)
	if err != nil {
		c.Fail(500, common.CodeInternal, "无法开启 SSE 流: "+err.Error())
		return
	}
	var doneReceived atomic.Bool // B2：原子读写，消除发布者 goroutine 写与 defer 读的数据竞争
	if h.owner.bus.IsProducing(w.ID, sid) {
		sse.Send("reset", jsonx.NewObject())
		hist := jsonx.NewObject()
		hist.Put("history", h.owner.historyForReconnect(sid))
		sse.Send("history", hist)
	}
	// P1-1 修 R-1：热重连只重放「未 finalized 任务」的事件，跳过历史帧已含的已完成任务 delta，
	// 避免「历史已展示 + 缓冲重放又流一遍」造成的重复气泡（评审子任务窗口内主任务已 done 但仍 producing）。
	sub := h.owner.bus.SubscribeAndReplayFrom(w.ID, sid, func(e agentsvc.AgentEvent) {
		if e.Name == agentsvc.DONE {
			doneReceived.Store(true)
		}
		h.emit(sse, e)
	})
	defer func() {
		sub()
		if !sse.Broken() && !h.owner.bus.IsProducing(w.ID, sid) && !doneReceived.Load() {
			done := jsonx.NewObject()
			done.Put("sessionId", sid)
			done.Put("history", h.owner.historyJson(sid, 0, 0))
			sse.Send(agentsvc.DONE, done)
		}
	}()
	h.awaitTailEnd(sse, w.ID, sid, c.R.Context())
}

// awaitTailEnd 在 producing / 空闲保活窗口内阻塞等待，周期发送 keepalive 注释帧。
// ctx 为客户端请求上下文：客户端断开（ctx.Done）时即时退出，取代原先只能靠写失败探测回收的延迟窗口。
func (h *ChatHandler) awaitTailEnd(sse *services.Sse, workerID, sid string, ctx context.Context) {
	// 配置以「秒」存放，消费侧 ×1000 换算成毫秒
	idleDeadline := time.Now().Add(time.Duration(h.owner.config.SseIdleMs()*1000) * time.Millisecond)
	deadline := time.Now().Add(time.Duration(h.owner.config.ResumeMaxWaitMs()*1000) * time.Millisecond)
	poll := maxInt(1, int(h.owner.config.ResumePollMs()*1000))
	lastPing := int64(0)
	for {
		if sse.Broken() ||
			h.owner.cancels.Cancelled(workerID, sid) ||
			time.Now().After(deadline) ||
			(!h.owner.bus.IsProducing(workerID, sid) && time.Now().After(idleDeadline)) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(poll) * time.Millisecond):
			now := time.Now().UnixMilli()
			if now-lastPing > 5000 {
				sse.Comment("keepalive")
				lastPing = now
			}
		}
	}
}

// produceStream 生产者：封装为任务入队，立即返回 200（真实处理由调度器异步完成）。
func (h *ChatHandler) produceStream(c *services.Ctx, w *daosvc.Worker) {
	req := h.owner.buildRequest(c, w, true)
	runSid := req.SessionID()
	busyAtSubmit := h.owner.bus.IsProducing(w.ID, runSid)
	result := h.owner.dispatcher.Submit(w, req)
	if result == chat.SubmitDuplicate {
		c.Fail(409, "DUPLICATE", "该消息已在队列中，无需重复发送")
		return
	}
	if result == chat.SubmitFull {
		c.Fail(409, "QUEUE_FULL", "会话排队过多，请稍后再发")
		return
	}
	// 「已收到你的信息，当前有任务正在执行…」仅在「确实真排队」时下发。
	// SubmitReplaced（latest-wins 替换）：旧任务已取消、新任务立即被现有 drain 续消费，
	// 属于瞬时替换而非排队等待 —— 不发这条 notice，避免误导用户以为"上一条还没处理"而反复重试，
	// 进而导致 notice 气泡被反复渲染（被取代任务的 cancel 会触发 SSE 重连 + SubscribeAndReplayFrom
	// 重放缓冲里的 notice，每点一次发送就 +1 气泡，看起来像死循环）。
	if busyAtSubmit && result != chat.SubmitReplaced {
		notice := jsonx.NewObject()
		notice.Put("text", "已收到你的信息，当前有任务正在执行，结束后会立即处理你的提交。")
		h.owner.bus.Publish(w.ID, runSid, agentsvc.NewAgentEvent(agentsvc.NOTICE, notice))
	}
	data := jsonx.NewObject()
	data.Put("queued", true)
	data.Put("sessionId", runSid)
	data.Put("pending", h.owner.dispatcher.PendingCount(w.ID, runSid))
	data.Put("busy", busyAtSubmit)
	if result == chat.SubmitReplaced {
		data.Put("replaced", true)
	}
	c.Ok(data)
}

// emit agent 事件 → SSE 帧。
func (h *ChatHandler) emit(sse *services.Sse, e agentsvc.AgentEvent) {
	switch e.Name {
	case agentsvc.DELTA, agentsvc.REASONING, agentsvc.ERROR:
		sse.Send(e.Name, e.Data)
	case agentsvc.DONE:
		data := e.Data
		if data == nil {
			data = jsonx.NewObject()
		}
		sid := data.Str("sessionId")
		history, err := safeHistory(h.owner, sid)
		if err == nil {
			data.Put("history", history)
		}
		sse.Send(agentsvc.DONE, data)
	default:
		data := e.Data
		if data == nil {
			data = jsonx.NewObject()
		}
		data.Put("event", e.Name)
		if e.Name == agentsvc.TOOL_END {
			data.Put("ms", data.Get("durationMs"))
			data.Put("result", data.Get("output"))
		}
		sse.Send("event", data)
	}
}

// safeHistory 加载会话历史；historyJson 万一 panic 时不返回 (nil,nil) 静默吞错，
// 而是置 err 使调用方跳过 history 注入，由 pump 结束后的 loadHistory() 兜底对账。
func safeHistory(owner *WorkerHandler, sid string) (arr jsonx.Array, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = common.ErrInternal("加载历史异常", nil)
			arr = nil
		}
	}()
	arr = owner.historyJson(sid, 0, 0)
	return
}
