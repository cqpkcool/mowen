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
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// ChatHandler worker 对话路由：同步 /chat、流式 /chat/stream（SSE）。
// 对应 Java com.mowen.chatroom.web.handler.ChatHandler。
type ChatHandler struct {
	owner *WorkerHandler
}

func NewChatHandler(owner *WorkerHandler) *ChatHandler { return &ChatHandler{owner: owner} }

// sseFlushOnClose 连接收尾时最多花这么久把队列里已排好的帧写完，超时则继续等写出协程退出
// （不能让协程在 handler 返回之后还往 ResponseWriter 里写字节）。
const sseFlushOnClose = 3 * time.Second

func (h *ChatHandler) register(r *services.Router) {
	for _, p := range PREFIXES {
		r.Post(p+"/:id/chat", h.chat)
		r.Post(p+"/:id/chat/stream", h.chatStream)
		r.Post(p+"/:id/chat/interject", h.interject)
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

// runSyncChat 在 producing 窗口内直接跑 agent，结束后返回最新一页历史（信封，非整段）。
func (h *ChatHandler) runSyncChat(w *daosvc.Worker, req *agentsvc.AgentRequest) jsonx.Object {
	sid := req.SessionID()
	h.persistSyncUserMessage(req)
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
	data.Put("history", h.owner.historyPageFrame(sid))
	if !r.Success {
		log.Warn("同步对话未成功 session=" + r.SessionID + " error=" + r.Error)
	}
	return data
}

// persistSyncUserMessage 同步 /chat 的用户消息落库，与排队路径 ChatSessionManager.runOne 同口径：
// 先落库再调模型，模型那一轮挂了也不丢用户输入。
//
// 为什么这一句必须由 handler 来做：全仓写「用户消息行」的只有两处 —— runOne（排队/流式）
// 与 interject（插话）。agent 与画布节点都不落库（NewLoopSession 的注释即如此约定），
// 它们只把 req.UserText 追加进内存上下文。所以同步路径不落库的后果是用户看得见的：
// 本轮照常回答，刷新后自己那句气泡凭空消失，下一轮建上下文时也看不到上一轮说过什么。
//
// 置 UserPersisted 是这半边契约的下半段：history 里已经有这句话了，model 节点必须不再注入
// （nodes/model.go 据此把 ctx.Task 传空串），否则模型会收到重复的用户消息。
//
// 空串＝这句真的没写进去（AppendUser 现在把 DAO 的错误回传，不再回自己生成的行 id），
// 此时保持 false，由会话侧的 historyCarriesUserTurn 把它补回上下文 —— 宁可重复也别缺话。
// 补之前这条承诺是假的：判据恒真，而 agent 侧那道防线只问「历史里有没有 user 消息」，
// 老会话里上一轮那句就会替它答「有」。
func (h *ChatHandler) persistSyncUserMessage(req *agentsvc.AgentRequest) {
	if req == nil || strings.TrimSpace(req.UserText) == "" {
		return
	}
	if h.owner.AppendUserMessage(req.SessionID(), req.UserText, req.Images, req.Attachments) != "" {
		req.UserPersisted = true
	}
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
	// P0-2：本连接的写出交给专属协程 + 有界队列。总线是在跑 agent loop 的 goroutine 里内联回调
	// 订阅者的，一个不再读 socket 的客户端原先会把那个 goroutine 卡在半个节点里（引擎中止只在节点
	// 之间检查，于是 run 永远 running、producing 窗口不关）。注册订阅之前起泵，之后所有帧（含
	// reset/history 与 DONE）都只入队；泵停止的 defer 注册在最前 → 运行在最后，保证 DONE 已落盘。
	sse.StartPump()
	defer func() { sse.StopPump(sseFlushOnClose) }()
	if h.owner.bus.IsProducing(w.ID, sid) {
		sse.Send("reset", jsonx.NewObject())
		hist := jsonx.NewObject()
		hist.Put("history", h.owner.historyForReconnect(sid))
		sse.Send("history", hist)
	}
	// P1-1 修 R-1：热重连只重放「未 finalized 任务」的事件，跳过历史帧已含的已完成任务 delta，
	// 避免「历史已展示 + 缓冲重放又流一遍」造成的重复气泡。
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
			done.Put("history", h.owner.historyPageFrame(sid))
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
	result, taskID := h.owner.dispatcher.Submit(w, req)
	if result == chat.SubmitFull {
		c.Fail(409, "QUEUE_FULL", "会话排队过多，请稍后再发")
		return
	}
	// worker 忙（已有任务在跑）时用户发来的消息已进入待处理队列——下发一条排队提示，
	// 明确告知"上一条处理完会接着处理本条"，避免用户误以为没发出去而反复重试。
	// 排队语义下每条提交都是独立任务，不会取消在飞流，因此不会触发 SSE 断流/重连/重放，气泡不会被反复重画。
	if busyAtSubmit {
		notice := jsonx.NewObject()
		notice.Put("text", "已收到你的信息，当前有任务正在执行，结束后会立即处理你的提交。")
		// noticeId：客户端按 data-notice-id 去重，避免同一条提示在重连重放时重复插入。
		notice.Put("noticeId", "queued:"+taskID)
		// taskId：给帧打任务标记。本条 NOTICE 属于「本次提交」的确认，而本次提交的任务
		// 一旦 finalize，SubscribeAndReplayFrom 会按 finalized 集合跳过它——
		// 否则刷新/重连时这条陈旧 ack 会被重放，插到正在流式输出的答案中间，把气泡切成两半。
		notice.Put("taskId", taskID)
		// keepLive：提示帧不是终态帧，客户端收到后不得清空 S.live，否则在飞的流式气泡会失去落点。
		notice.Put("keepLive", true)
		ev := agentsvc.NewAgentEvent(agentsvc.NOTICE, notice)
		ev.TaskID = taskID
		h.owner.bus.Publish(w.ID, runSid, ev)
	}
	data := jsonx.NewObject()
	data.Put("queued", true)
	data.Put("sessionId", runSid)
	data.Put("taskId", taskID)
	data.Put("pending", h.owner.dispatcher.PendingCount(w.ID, runSid))
	data.Put("busy", busyAtSubmit)
	c.Ok(data)
}

// interject 「插话」：把一句话投进该会话**正在执行**的那轮 agent loop，
// 模型在下一次生成时就会看到它（投递细节见 Engine.Interject 与 runGraph 的 model 分支）。
//
// 与 /chat/stream 的分别是**语义**而不是通道：/chat 是「新任务」（服务端排队、当前任务结束后处理），
// 插话是「改变正在跑的这一轮」。所以这里刻意不建任务、不进服务端 FIFO ——
// 没有在飞 run（还没起来 / 已经收尾）时直接 409 回绝，让前端回落成普通发送；
// 绝不「顺手入队」：用户点的是插话，得到的却是排队，比报错更难察觉。
func (h *ChatHandler) interject(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	sid := h.owner.sessionIdOf(c, w)
	text := strings.TrimSpace(c.Str("message", "content", "text"))
	if text == "" {
		c.Fail(400, "BAD_REQUEST", "插话内容不能为空")
		return nil
	}
	if h.owner.loopEngine == nil {
		c.Fail(503, "NO_ENGINE", "agent loop 引擎不可用，无法插话")
		return nil
	}
	if !h.owner.loopEngine.Interject(loopsvc.CancelKey(w.ID, sid), text) {
		c.Fail(409, "NOT_RUNNING", "该会话当前没有正在执行的任务")
		return nil
	}
	// 落库：引擎信箱只活在 run 期间，run 一收尾就随 runState 一起消失。写进会话消息才有两件事——
	// ① 刷新/重连时这条气泡能从 history 重建；② 下一轮 run 建上下文时看得到用户中途说过什么。
	h.owner.AppendUserMessage(sid, text, nil, nil)
	// 实时下发一条 user_msg 帧：正在流式输出的助手回复被打断处正是插话该出现的位置。
	// taskId 用一次性 id（同 NotifyTask 的做法），避免与本轮任务的 taskId 撞上去重键。
	msg := jsonx.NewObject()
	msg.Put("role", "user")
	msg.Put("content", text)
	msg.Put("createdAt", time.Now().UnixMilli())
	msg.Put("kind", "submit")
	msg.Put("taskId", common.IDOf("ij"))
	data := jsonx.NewObject()
	data.Put("message", msg)
	h.owner.bus.Publish(w.ID, sid, agentsvc.NewAgentEvent(agentsvc.USER_MSG, data))
	out := jsonx.NewObject()
	out.Put("injected", true)
	out.Put("sessionId", sid)
	c.Ok(out)
	return nil
}

// emit agent 事件 → SSE 帧。
func (h *ChatHandler) emit(sse *services.Sse, e agentsvc.AgentEvent) {
	switch e.Name {
	case agentsvc.DELTA, agentsvc.REASONING, agentsvc.ERROR:
		sse.Send(e.Name, e.Data)
	case agentsvc.DONE:
		// 浅拷贝后再写键：e.Data 是总线上的共享对象（同一份还在重放缓冲里、也被别的订阅者
		// 排进了各自连接的泵队列，在那儿被序列化）。原地 Put 与泵侧读同一张 map，
		// 撞上就是 fatal error: concurrent map read and map write，recover 拦不住。
		data := e.Data.Copy()
		sid := data.Str("sessionId")
		history, err := safeHistory(h.owner, sid)
		if err == nil {
			data.Put("history", history)
		}
		sse.Send(agentsvc.DONE, data)
	default:
		// 同 DONE 那一支：先浅拷贝再写键，否则与泵侧的序列化并发读写同一张 map。
		data := e.Data.Copy()
		data.Put("event", e.Name)
		if e.Name == agentsvc.TOOL_END {
			data.Put("ms", data.Get("durationMs"))
			data.Put("result", data.Get("output"))
		}
		sse.Send("event", data)
	}
}

// safeHistory 加载会话历史的尾页信封；historyJsonPage 万一 panic 时不返回 (nil,nil) 静默吞错，
// 而是置 err 使调用方跳过 history 注入，由泵结束后的 loadHistory() 兜底对账。
func safeHistory(owner *WorkerHandler, sid string) (frame jsonx.Object, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = common.ErrInternal("加载历史异常", nil)
			frame = nil
		}
	}()
	frame = owner.historyPageFrame(sid)
	return
}
