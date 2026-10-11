package impl

import (
	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/compaction"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// compactPass 会话侧的唯一压缩出口：把「这一次运行」的现场（待压消息、生效配置、审计归属、
// 日志与播报出口）组装成 compaction.PassInput，判据与副作用全部在压缩包里执行。
//
// 三个出口**逐次构造**而不是建会话时捕获：
//   - Audit 跟着 s.agent.conversationDao 现取——测试在会话建好之后才换记录用桩，捕获会永远看不到它；
//   - Notice 跟着本轮的 out 走（后台运行/试跑的监听器可以为空）；
//   - Event 只带 sessionId，其余由诊断器补。
//
// effCfg 为 nil 时回落到 State.Cfg（会话创建时解析好的 worker 生效上下文配置）。
func (s *loopSessionState) compactPass(mode string, effCfg cfg.ConfigService, scope compaction.Scope) compaction.Report {
	in := s.passInput(mode, effCfg, scope)
	in.Messages = &s.messages
	// 工具声明进判据（不进压缩）：不传它，水位就仍然只数 messages，整份口径白修。
	in.Tools = s.toolSpecs
	return s.agent.compactSvc.CompactPass(in)
}

// passInput 一次运行的**引擎出口与身份**：计数状态、摘要器、审计/事件/播报回调、会话归属。
//
// 会话侧（compactPass）与提交侧（submitPass）共用这一个组装点。分开写两份的话，
// 「新增一个出口只接了一条路」是必然结果——而它在面板上的表现就是那条路静默不记账。
// 待压消息、系统提示与工具声明**不在这里**：它们由两条路各自决定自己压哪一份数据
// （会话内存里的历史 / 真的会被发出去的那份请求）。
func (s *loopSessionState) passInput(mode string, effCfg cfg.ConfigService, scope compaction.Scope) compaction.PassInput {
	var audit func(row *daosvc.ContextCompactionRow)
	if dao := s.agent.conversationDao; dao != nil {
		audit = dao.AppendCompaction
	}
	sessionID := s.sessionID
	return compaction.PassInput{
		State:        s.cs,
		Cfg:          effCfg,
		Mode:         mode,
		Round:        s.round,
		SystemPrompt: s.effSystemPrompt,
		Model:        modelSpecOf(s.req.Model, s.req.Stream),
		Summarizer:   s.summarizer,
		SessionID:    sessionID,
		WorkerID:     s.req.WorkerID(),
		PreLoopCount: &s.preLoopCount,
		Scope:        scope,
		Build:        s.agent.contextBuilder(),
		Audit:        audit,
		Event:        func(kind string, kv ...any) { s.agent.dbg.Event(sessionID, kind, kv...) },
		Notice:       func(text string) { s.agent.noticeCompact(s.out, sessionID, text) },
	}
}

// submitPass 提交前压缩（方案 §2.1）：判据、快照与压缩动作都吃**真的会被发出去的那份请求**。
//
// 与 compactPass 的差别不是「多算了两段」，而是**作用对象**不同：compactPass 压的是会话内存里的
// 历史，而一次真实提交还带着系统提示、[召回记忆]/[长期记忆] 两块与全量工具声明——它们由
// buildChatRequest 在历史之外前置注入，从来不在 s.messages 里。于是那条路判的从来不是被提交的那份。
//
// 副作用边界：只换 cr.Messages（下一次调用会从 s.messages 重新组装），**不动 s.messages、不动 DB**。
// 落库只有 messages_compactions 那一行，它是面板的唯一读者。
//
// 锚点取自同一行的 sent_tokens / est_before（§2.2 的「一列两用」）：没有锚点就是首轮，退回纯估算。
//
// 基线刻意不是 est_after：那一列只在压过时才动，拿它配最新一次的真实用量会把「这几轮自然增长」
// 当成「估算偏差」补进判据 —— 表现是压完一次之后每次提交都动手。成因见 compaction.PassInput.AnchorBase。
func (s *loopSessionState) submitPass(cr *model.ChatRequest) compaction.Report {
	if s == nil || s.agent == nil || cr == nil {
		return compaction.Report{}
	}
	dao := s.agent.conversationDao
	var usage *daosvc.ContextUsageRow
	if dao != nil {
		usage = dao.GetContextUsage(s.sessionID)
	}
	anchor, anchorBase := 0, 0
	if usage != nil {
		anchor, anchorBase = usage.SentTokens, usage.EstBefore
	}
	// 口径与本轮压历史那一次**同一个对象**：节点覆盖过阈值就在这里一起生效，
	// 否则「历史按 400 压、提交按 8000 判」两条路会给出两个水位，面板上永远对不上答案。
	effCfg := s.nodeCfg()
	mode := s.compactModeForNode()
	if mode == compaction.ModeForce {
		// force 的语义是「这一轮明确压一次」，不是「每一条路都压一次」：历史那侧已经按命令压过了，
		// 提交侧再 force 等于对着一份摘要再摘要一次——白烧一次调用，还把上下文绞得更薄。
		mode = compaction.ModeAuto
	}
	in := s.passInput(mode, effCfg, s.ncScope)
	_, row, rep := s.agent.compactSvc.CompressForSubmit(compaction.SubmitInput{
		Req:          cr,
		Params:       compaction.ParamsFromConfig(effCfg),
		Mode:         mode,
		Anchor:       anchor,
		AnchorBase:   anchorBase,
		WindowTokens: windowTokensOf(effCfg),
		Pass:         in,
	})
	if dao != nil {
		dao.UpsertContextUsage(row, rep.Acted)
	}
	return rep
}

// windowTokensOf 当次生效的窗口分母（ai.context.maxTokens），供用量行的百分比读数。
// 与 ContextTokenBudget 是两个数：预算是「用到多少就该压」，窗口是「一共有多大」。
func windowTokensOf(c cfg.ConfigService) int {
	if c == nil {
		return 0
	}
	return c.ContextMaxTokens()
}

// contextBuilder 「压一遍历史」那一步的实际执行者：默认压缩门面，测试可注入桩（compactBuilder）。
//
// 会话启动的首次 BuildContext 与运行期每一次压缩都取这里：两处拿不同出口的话，
// 「桩替掉了运行期、启动期还在跑真引擎」会让用例测的已经不是线上那条路径。
func (a *DefaultAgent) contextBuilder() compaction.ContextBuilder {
	if a.compactBuilder != nil {
		return a.compactBuilder
	}
	return a.compactSvc
}

// roundCompactionReading 把本轮两条压缩路径的读数收成 round_traces.compaction_json 那一份。
//
// 一个键只在对应的路本轮真的跑过时才出现：history = maybeCompactContext（会话内存里那份历史），
// submit = submitPass（真的发出去那份请求）。两者都没有就是空对象，它表达的是「本轮没发生过压缩判定」，
// 与「判了但没动手」不是一件事——后者带 blocked，看得见是哪个原因拦住的。
//
// 刻意只存读数：前后两份全量住在 context_compactions，这里抄第二份就是第四个出处，
// 而逐轮视图真正缺的只是「这一轮动没动手、停在哪一级、省了多少」这三个答案（评审 D-6）。
func roundCompactionReading(history, submit *compaction.Report) string {
	o := jsonx.NewObject()
	put := func(key string, r *compaction.Report) {
		if r == nil {
			return
		}
		v := jsonx.NewObject()
		v.Put("mode", r.Mode)
		v.Put("acted", r.Acted)
		v.Put("stage", r.Stage)
		v.Put("reason", r.Reason)
		v.Put("blocked", r.Blocked)
		v.Put("estBefore", r.EstBefore)
		v.Put("estAfter", r.EstAfter)
		v.Put("threshold", r.Threshold)
		v.Put("dropped", r.Dropped)
		v.Put("messagesBefore", r.MessagesBefore)
		v.Put("messagesAfter", r.MessagesAfter)
		v.Put("summaryCalls", r.SummaryCallCount)
		// 只有报 would_grow 时才有值：它回答「水位超了却没压下去」的第二半——不是没试，是试出来更大。
		if r.WouldBeAfter > 0 {
			v.Put("wouldBeAfter", r.WouldBeAfter)
		}
		o.Put(key, v)
	}
	put("history", history)
	put("submit", submit)
	return o.JSON()
}

// noticeCompact 投递一条压缩提示：措辞由压缩包给出，送达是这里的事。
//
// 监听器可能为空（后台运行 / 试跑），且投递绝不能打断压缩主流程——所以保留 NOOP 兜底与 recover。
func (a *DefaultAgent) noticeCompact(out agentsvc.AgentListener, sessionID, text string) {
	o := out
	if o == nil {
		o = agentsvc.NOOP
	}
	func() {
		defer func() { _ = recover() }()
		a.notice(sessionID, o, text)
	}()
}

// modelSpecOf 请求里的模型规格 → 组装底座要用的 ModelSpec。
//
// 视觉能力此前在三处各自展开一遍（主循环、建会话、运行期压缩），于是「新增一个模型参数只接了一处」
// 是必然结果。SupportsImages 与 ImageURLEnabled 同源：本系统的图片开关就是模型能力开关。
func modelSpecOf(mc cfg.ModelConfig, stream bool) buildmessage.ModelSpec {
	return buildmessage.ModelSpec{
		Model:           mc.Model,
		Temperature:     mc.Temperature,
		MaxTokens:       mc.MaxTokens,
		Thinking:        mc.Thinking,
		ReasoningEffort: mc.ReasoningEffort,
		ImageURLEnabled: mc.ImageURLEnabled,
		SupportsImages:  mc.ImageURLEnabled,
		Stream:          stream,
	}
}
