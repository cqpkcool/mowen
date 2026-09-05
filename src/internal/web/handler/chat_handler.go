package handler

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/chat"
	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	reflectsvc "github.com/mowen/mowen-go/src/internal/reflect/services"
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
	// R-61（v2）：人的消息一律先交给 worker 按自身配置干活，干完再由反思接力钩子
	// 按默认反思图逐站切换 worker 配置继续优化（见 ReflectAfterTask）。这里不再「发消息即跑图」。
	data := h.runSyncChat(w, req)
	// 同步路径没有 drain 收尾钩子，接力在这里补：worker 已回复，按图继续优化，摘要随本响应返回。
	if sum := h.reflectAfterTask(w.ID, req.SessionID()); sum != nil {
		data.Put("reflection", reflectionSummaryJSON(sum))
	}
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
		publish: func(e agentsvc.AgentEvent) { h.owner.bus.Publish(w.ID, sid, e) },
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
	// R-61（v2）：这里不再判默认图、不再「发消息即开跑反思图」。消息一律入 worker 的任务队列，
	// 由 worker 按自身配置先干活；跑完再由调度器收尾钩子触发反思接力（见 ReflectAfterTask）。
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

// ReflectAfterTask worker 跑完人的消息之后的反思接力入口（R-61）。
//
// 由调度器（ChatSessionManager.runReviewChain）在本轮任务（含评审修订子任务）全部跑完、
// 用户主任务 DONE 下发之前同步调用：把 worker 的配置按默认反思图的流程逐站切换，
// 在继承 worker 上下文的会话里继续优化它刚产出的结果 —— 干的还是同一个 worker 的活（X-1）。
//
// 时序保证：worker 先按人给的消息干活，干完才接力；接力跑完才下发 DONE，前端全程可见、可停止。
func (h *ChatHandler) ReflectAfterTask(workerID, sessionID, taskID string) {
	h.reflectAfterTask(workerID, sessionID)
}

// reflectAfterTask 执行一次反思接力，返回本次运行的摘要（未接力则 nil）。
// 无反思引擎 / 无默认图 / 图关闭或校验不通过 / 拼不出任务文本时静默跳过，worker 原有回复不动。
func (h *ChatHandler) reflectAfterTask(workerID, sessionID string) *reflectsvc.RunSummary {
	re := h.owner.ReflectEngine()
	if re == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	if g, err := re.DefaultGraphForChat(workerID); err != nil || g == nil {
		return nil
	}
	task := h.reflectTaskText(sessionID)
	if strings.TrimSpace(task) == "" {
		return nil
	}
	return h.runReflectRelay(workerID, sessionID, task)
}

// reflectTaskText 反思接力的任务文本：人这一轮的要求 + worker 刚产出的结果（R-61）。
// 反思优化的是 worker 的上游输出，两样缺一就无从下手 —— 缺任一半都不接力。
func (h *ChatHandler) reflectTaskText(sessionID string) string {
	hist := h.owner.historyJson(sessionID, 0, 0)
	userText, answer := "", ""
	for i := hist.Size() - 1; i >= 0; i-- {
		row := hist.Obj(i)
		role := row.Str("role")
		if role == "assistant" && answer == "" {
			answer = row.Str("content")
		}
		if role == "user" && userText == "" {
			userText = row.Str("content")
		}
		if userText != "" && answer != "" {
			break
		}
	}
	if strings.TrimSpace(userText) == "" || strings.TrimSpace(answer) == "" {
		return ""
	}
	return "人的要求：\n" + userText +
		"\n\n已产出的结果（worker 按自身配置跑完的上一版）：\n" + answer +
		"\n\n请针对上面这份已产出的结果继续优化，满足人的要求。"
}

// runReflectRelay 跑一次接力：开始 / 结束各下发一帧，接力产出原地覆盖 worker 的上一条 assistant
// 消息（不新增行），期间可被「停止」中断（R-65）。
//
// 核心纪律（对齐用户模型：反思 = worker 在同一 agent loop 内自检打磨自己刚写好的卷子）：
// 反思接力与 worker **共用同一个 producing 窗口**，绝不另开一个。
//   - 异步 /chat/stream 路径：窗口由 drain 打开、runReviewChain 在接力结束后才关闭，
//     因此这里检测到窗口已开，必须复用、绝不可自行 EndProducing —— 否则会在 runReviewChain
//     的 flushHeldDone(DONE) 之前把总线关掉，导致用户的 DONE 帧被静默丢弃（session_output.go:190），
//     表现为「一刷新就出问题 / 卡在 producing」。
//   - 同步 /chat 路径：worker 已先关闭窗口，这里才自行开一个，处理完即关。
// 会话层面：反思在「继承 worker 上下文的克隆会话」里跑各节点的 revise/judge 轮次（仅作私有草稿，
// 不污染人的聊天记录），最终答案通过 UpdateLastAssistantContent 写回 worker 自己的会话 —— 对人而言，
// 就是 worker 把上一版答案自己检查、改好、原地覆盖，全程同一个 worker-id、同一个 producing 窗口。
func (h *ChatHandler) runReflectRelay(workerID, sessionID, task string) *reflectsvc.RunSummary {
	re := h.owner.ReflectEngine()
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
				if h.owner.cancels.Cancelled(workerID, sessionID) {
					close(cancelCh)
					return
				}
			}
		}
	}()
	// 仅当当前没有任何 producing 窗口时才自行开一个（同步 /chat 路径）；异步流路径下复用 worker 的窗口。
	ownWindow := !h.owner.bus.IsProducing(workerID, sessionID)
	if ownWindow {
		h.owner.bus.StartProducing(workerID, sessionID)
		defer h.owner.bus.EndProducing(workerID, sessionID)
	}

	start := jsonx.NewObject()
	start.Put("text", "正在自检优化：worker 切换配置复核并打磨上一版产出（同一 agent loop 内）")
	h.owner.bus.Publish(workerID, sessionID, agentsvc.NewAgentEvent(agentsvc.REFLECT_START, start))

	// 构建进度回调：反思执行过程中每个关键节点（开始/修订/判定/结束）都发布事件到主会话总线，
	// 前端聊天窗体能实时展示自检过程内容（而非只显示 start/done 两帧的静默期）。
	progressCb := func(eventType string, data jsonx.Object) {
		h.owner.bus.Publish(workerID, sessionID, agentsvc.NewAgentEvent("reflect_"+eventType, data))
	}

	// 流式输出目标：反思 agent loop 的 content/reasoning/tool_call 等帧直接发布到原始会话 SSE 总线，
	// 前端复用现有帧渲染管线（onContentFrame/onToolCallFrame/onReasoningFrame 等）实时展示完整自检过程。
	streamTarget := func(ev agentsvc.AgentEvent) {
		h.owner.bus.Publish(workerID, sessionID, ev)
	}

	run, mounted, err := re.ExecuteAfterWorker(workerID, sessionID, task, cancelCh,
		reflectsvc.WithProgressCallback(progressCb),
		reflectsvc.WithStreamTarget(streamTarget))
	close(doneCh)

	done := jsonx.NewObject()
	if err != nil || !mounted || run == nil {
		done.Put("status", "skipped")
		done.Put("text", "本次未做反思接力（无默认图 / 图不可用 / 整图跳过）")
		h.owner.bus.Publish(workerID, sessionID, agentsvc.NewAgentEvent(agentsvc.REFLECT_DONE, done))
		return nil
	}
	sum, _ := re.Summarize(run.ID)
	content := run.LastOutput
	if content == "" && sum != nil {
		content = sum.Summary
	}
	done.Put("status", run.Status)
	done.Put("runId", run.ID)
	done.Put("content", content)
	if sum != nil {
		done.Put("reflection", reflectionSummaryJSON(sum))
		done.Put("text", "自检优化完成：" + sum.Summary)
		// 出错时把首个节点错误原因带给前端，让聊天框可点击展开查看（避免「点了出错却看不到原因」）。
		if sum.Errored > 0 && sum.Error != "" {
			done.Put("error", sum.Error)
		}
	}
	// 接力产出原地覆盖 worker 的上一条 assistant 消息（不新增行，避免刷新后重复气泡）。
	if strings.TrimSpace(content) != "" {
		h.owner.Memory().UpdateLastAssistantContent(sessionID, content)
	}
	h.owner.bus.Publish(workerID, sessionID, agentsvc.NewAgentEvent(agentsvc.REFLECT_DONE, done))
	return sum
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
