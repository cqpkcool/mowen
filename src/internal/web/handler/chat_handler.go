package handler

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/chat"
	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	reflectdao "github.com/mowen/mowen-go/src/internal/reflect/dao"
	reflectsvc "github.com/mowen/mowen-go/src/internal/reflect/services"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// ChatHandler worker 对话路由：同步 /chat、流式 /chat/stream（SSE）。
// 对应 Java com.mowen.chatroom.web.handler.ChatHandler。
type ChatHandler struct {
	owner *WorkerHandler

	// pendingReflect 聊天自动挂载的排队缓冲（R-64）：深度 1，新消息替换尚未开跑的旧排队消息。
	// 以 workerID 为键（同一员工同一时刻只跑一张反思图，P-12）。
	mu             sync.Mutex
	pendingReflect map[string]string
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
	// 反思自动挂载（R-61）：员工有默认图则走反思图，回复取图产出；图不可用则退化为普通对话。
	if re := h.owner.ReflectEngine(); re != nil {
		if g, _ := re.DefaultGraphForChat(w.ID); g != nil {
			// 先把用户消息落进聊天会话，保持对话线程连贯（反思图的产出写在它自己的会话里）。
			h.owner.AppendUserMessage(req.SessionID(), req.UserText, nil, nil)
			if run, mounted := h.runReflectSync(w, req.SessionID(), req.UserText); mounted {
				h.replyReflection(c, w, req.SessionID(), run)
				return nil
			}
		}
	}
	h.runSyncChat(w, req, c)
	return nil
}

// runSyncChat 在 producing 窗口内直接跑 agent，结束后返回完整 history。
func (h *ChatHandler) runSyncChat(w *daosvc.Worker, req *agentsvc.AgentRequest, c *services.Ctx) {
	sid := req.SessionID()
	h.owner.bus.StartProducing(w.ID, sid)
	h.owner.cancels.MarkRunning(w.ID, sid)
	defer func() {
		h.owner.bus.EndProducing(w.ID, sid)
		h.owner.cancels.MarkDone(w.ID, sid)
	}()
	listener := &syncListener{
		publish: func(e agentsvc.AgentEvent) { h.owner.bus.Publish(w.ID, sid, e) },
		cancelled: func() bool { return h.owner.cancels.Cancelled(w.ID, sid) },
	}
	r := h.owner.agent.Run(req, listener)
	data := r.ToJSON()
	data.Put("history", h.owner.historyJson(sid, 0, 0))
	if !r.Success {
		log.Warn("同步对话未成功 session=" + r.SessionID + " error=" + r.Error)
	}
	c.Ok(data)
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
	// 反思自动挂载（R-61）：非智能模式的默认图走反思图。智能模式整图裁减成本高，
	// 且其「整图跳过」语义与聊天即时回复预期冲突，故退化为普通对话（由 dispatcher 跑 agent）。
	if re := h.owner.ReflectEngine(); re != nil {
		if g, _ := re.DefaultGraphForChat(w.ID); g != nil && g.Mode != reflectdao.GraphModeSmart {
			h.produceReflection(c, w, runSid, req.UserText)
			return
		}
	}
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
	if busyAtSubmit {
		notice := jsonx.NewObject()
		notice.Put("text", "已收到你的信息，当前有任务正在执行，结束后会立即处理你的提交。")
		h.owner.bus.Publish(w.ID, runSid, agentsvc.NewAgentEvent(agentsvc.NOTICE, notice))
	}
	data := jsonx.NewObject()
	data.Put("queued", true)
	data.Put("sessionId", runSid)
	data.Put("pending", h.owner.dispatcher.PendingCount(w.ID, runSid))
	data.Put("busy", busyAtSubmit)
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

// ----------------------------------------------------------- 反思自动挂载（接聊天 R-61/R-62/R-64/R-65/R-66）

// runReflectSync 同步跑默认反思图（在聊天 producing 窗口内），返回 run 与是否真的挂载。
// 取消监听：聊天停止（StopSession）置 session 取消标记后，关掉 cancelCh 中止整图（R-65）。
func (h *ChatHandler) runReflectSync(w *daosvc.Worker, sid, task string) (*reflectdao.Run, bool) {
	re := h.owner.ReflectEngine()
	// 打开 producing/running 窗口，使 R-65 取消监视（与异步路径一致）且 SSE 消费者可订阅。
	h.owner.bus.StartProducing(w.ID, sid)
	h.owner.cancels.MarkRunning(w.ID, sid)
	defer func() {
		h.owner.bus.EndProducing(w.ID, sid)
		h.owner.cancels.MarkDone(w.ID, sid)
	}()
	cancelCh := make(chan struct{})
	doneCh := make(chan struct{})
	go func() {
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-doneCh:
				return
			case <-ticker.C:
				if h.owner.cancels.Cancelled(w.ID, sid) {
					close(cancelCh)
					return
				}
			}
		}
	}()
	run, mounted, _ := re.ExecuteForChat(w.ID, "", task, cancelCh)
	close(doneCh)
	if !mounted || run == nil {
		return nil, false
	}
	return run, true
}

// replyReflection 同步聊天回复：取图产出（或 R-66 兜底文案）+ 折叠摘要（R-62）。
func (h *ChatHandler) replyReflection(c *services.Ctx, w *daosvc.Worker, sid string, run *reflectdao.Run) {
	re := h.owner.ReflectEngine()
	content := run.LastOutput
	if run.Status != reflectdao.GraphStatusDone || content == "" {
		if s, err := re.Summarize(run.ID); err == nil {
			content = s.Summary
		}
	}
	data := jsonx.NewObject()
	data.Put("content", content)
	data.Put("sessionId", sid)
	if s, err := re.Summarize(run.ID); err == nil {
		data.Put("reflection", reflectionSummaryJSON(s))
	}
	data.Put("history", h.owner.historyJson(sid, 0, 0))
	c.Ok(data)
}

// produceReflection 异步（SSE）路径的反思自动挂载：立即返回 queued，后台跑图并直播进度。
// 已在跑则按 R-64 把本条记为最新待处理消息（替换旧排队消息）。
func (h *ChatHandler) produceReflection(c *services.Ctx, w *daosvc.Worker, sid, task string) {
	if h.owner.bus.IsProducing(w.ID, sid) {
		h.setPendingReflect(w.ID, task)
		notice := jsonx.NewObject()
		notice.Put("text", "上一张反思图还在跑，已用最新这条消息替换排队中的上一条。")
		h.owner.bus.Publish(w.ID, sid, agentsvc.NewAgentEvent(agentsvc.NOTICE, notice))
		data := jsonx.NewObject()
		data.Put("queued", true)
		data.Put("sessionId", sid)
		data.Put("pending", 1)
		data.Put("busy", true)
		c.Ok(data)
		return
	}
	data := jsonx.NewObject()
	data.Put("queued", true)
	data.Put("sessionId", sid)
	data.Put("pending", 0)
	data.Put("busy", false)
	c.Ok(data)
	go h.runReflectGoroutine(w, sid, task)
}

// runReflectGoroutine 后台跑反思图并经 SSE 总线直播：开始通知、结束 DONE（含摘要，R-62/R-66）。
// 收尾时若有被替换的最新待处理消息（R-64），递归续跑。
func (h *ChatHandler) runReflectGoroutine(w *daosvc.Worker, sid, task string) {
	re := h.owner.ReflectEngine()
	h.owner.bus.StartProducing(w.ID, sid)
	h.owner.cancels.MarkRunning(w.ID, sid)
	defer func() {
		h.owner.bus.EndProducing(w.ID, sid)
		h.owner.cancels.MarkDone(w.ID, sid)
		if pt := h.takePendingReflect(w.ID); pt != "" {
			go h.runReflectGoroutine(w, sid, pt)
		}
	}()
	cancelCh := make(chan struct{})
	doneCh := make(chan struct{})
	go func() {
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-doneCh:
				return
			case <-ticker.C:
				if h.owner.cancels.Cancelled(w.ID, sid) {
					close(cancelCh)
					return
				}
			}
		}
	}()
	run, mounted, _ := re.ExecuteForChat(w.ID, "", task, cancelCh)
	close(doneCh)
	if !mounted || run == nil {
		notice := jsonx.NewObject()
		notice.Put("text", "默认反思图本次未运行，已按普通对话处理。")
		h.owner.bus.Publish(w.ID, sid, agentsvc.NewAgentEvent(agentsvc.NOTICE, notice))
		return
	}
	content := run.LastOutput
	if run.Status != reflectdao.GraphStatusDone || content == "" {
		if s, err := re.Summarize(run.ID); err == nil {
			content = s.Summary
		}
	}
	if s, err := re.Summarize(run.ID); err == nil {
		notice := jsonx.NewObject()
		notice.Put("text", "反思图运行完成：" + s.Summary)
		h.owner.bus.Publish(w.ID, sid, agentsvc.NewAgentEvent(agentsvc.NOTICE, notice))
	}
	done := jsonx.NewObject()
	done.Put("sessionId", sid)
	done.Put("content", content)
	if s, err := re.Summarize(run.ID); err == nil {
		done.Put("reflection", reflectionSummaryJSON(s))
	}
	done.Put("history", h.owner.historyJson(sid, 0, 0))
	h.owner.bus.Publish(w.ID, sid, agentsvc.NewAgentEvent(agentsvc.DONE, done))
}

func (h *ChatHandler) setPendingReflect(workerID, task string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.pendingReflect == nil {
		h.pendingReflect = map[string]string{}
	}
	h.pendingReflect[workerID] = task
}

func (h *ChatHandler) takePendingReflect(workerID string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.pendingReflect == nil {
		return ""
	}
	t := h.pendingReflect[workerID]
	delete(h.pendingReflect, workerID)
	return t
}

// reflectionSummaryJSON 把运行摘要转成对外 JSON（R-62 折叠摘要 / R-66 兜底文案共用）。
func reflectionSummaryJSON(s *reflectsvc.RunSummary) jsonx.Object {
	if s == nil {
		return jsonx.NewObject()
	}
	o := jsonx.NewObject()
	o.Put("runId", s.RunID)
	o.Put("status", s.Status)
	o.Put("passed", s.Passed)
	o.Put("skipped", s.Skipped)
	o.Put("exhausted", s.Exhausted)
	o.Put("errored", s.Errored)
	o.Put("summary", s.Summary)
	markers := jsonx.NewObject()
	for k, v := range s.Markers {
		markers.Put(k, v)
	}
	o.Put("markers", markers)
	return o
}
