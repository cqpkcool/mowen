package impl

import (
	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/compression"
	cfg "github.com/mowen/mowen-go/src/internal/config"
)

// compactState 运行期压缩的**纯状态**（loop 会话与画布压缩节点共用，消除路径不一致，见评估文档 F2）。
//
// 刻意只存状态、不缓存参数：参数一律由 compactView 从「当次生效的 ConfigService」现算。
// 缓存参数就是当初「节点面板填了压缩参数却不生效」的根源——ApplyNodeOverride 只刷新模型/系统提示，
// 不会重建这里，于是新阈值永远读不到。判据与执行都从传入的配置取数之后，覆盖链路天然生效。
type compactState struct {
	cfg cfg.ConfigService
	// lastCompactRound 上次压缩发生的轮次（避免同一轮反复压缩）。
	lastCompactRound int
	// compactFutileRound 上次「省不足阈值」的轮次；用于冷却，避免预算过小/必保项过多时每轮空转 BuildContext。
	compactFutileRound int
	// compactCount 本次运行（会话/请求）内「运行期压缩」次数（不含启动时的首次 BuildContext），可观测用。
	compactCount int
	// lastCompactTokens 上次压缩后的估算 token 数（P1-2：用于判断「距上次以来新增了多少」）。
	lastCompactTokens int
	// reasons 本次运行内压缩触发原因分布（overBudget / periodic / overBudget+periodic），可观测用（P5）。
	reasons map[string]int
}

// newCompactState 构造压缩状态。cfg 仅作兜底记录（判据取数走 compactView），cfg 为 nil 等效于关闭。
func newCompactState(c cfg.ConfigService) *compactState {
	return &compactState{cfg: c, reasons: map[string]int{}}
}

// compactView 一次「压缩判定 + 执行」所需的全部参数快照，从任意生效 ConfigService 解析。
//
// 节点级覆盖与全局默认走同一个结构：调用方只需把合并后的 ConfigService 传进来（见 CompactContext），
// 不存在「面板上的旋钮和代码读的旋钮是两套」的可能。
type compactView struct {
	tokenBudget       int
	charBudget        int
	triggerPercent    float64
	compactEvery      int
	minNewTokens      int
	minCompactable    int
	maxReductionRatio float64
	// 以下三项不参与「要不要压」的判据，只进 BuildContext 的压缩口径；一并快照是为了让节点能回显真值。
	headProtect       int
	tailRatio         int
	toolResultMaxChar int
}

// viewOf 从生效配置解析参数快照；c 为 nil 时与旧行为逐项等价（阈值 0.85 / 下限 5000 / 比例 0.8 / 新增 4000 / 定期关闭）。
func viewOf(c cfg.ConfigService) compactView {
	if c == nil {
		return compactView{triggerPercent: 0.85, minNewTokens: 4000, minCompactable: 5000, maxReductionRatio: 0.8}
	}
	v := compactView{
		charBudget:        c.ContextCharBudget(),
		triggerPercent:    c.ContextCompactTriggerPercent(),
		compactEvery:      resolveCompactEvery(c),
		minNewTokens:      resolveMinNewTokensForPeriodic(c),
		minCompactable:    resolveMinCompactableTokens(c),
		maxReductionRatio: resolveMaxReductionRatio(c),
		headProtect:       c.ContextHeadProtect(),
		tailRatio:         c.ContextTailRatio(),
		toolResultMaxChar: c.ContextToolResultMaxChars(),
	}
	if b := c.ContextTokenBudget(); b > 0 {
		v.tokenBudget = b
	} else if v.charBudget > 0 {
		// 与旧 contextTokenBudget 同一口径：只配了字符预算时按 4 字符 ≈ 1 token 折算。
		v.tokenBudget = v.charBudget / 4
	}
	return v
}

func (v compactView) effective() agentsvc.CompactEffective {
	return agentsvc.CompactEffective{
		ContextTokenBudget:              v.tokenBudget,
		ContextCharBudget:               v.charBudget,
		ContextCompactTriggerPercent:    v.triggerPercent,
		ContextCompactEvery:             v.compactEvery,
		ContextCompactMinNewTokens:      v.minNewTokens,
		ContextCompactMinCompactable:    v.minCompactable,
		ContextCompactMaxReductionRatio: v.maxReductionRatio,
		ContextHeadProtect:              v.headProtect,
		ContextTailRatio:                v.tailRatio,
		ContextToolResultMaxChars:       v.toolResultMaxChar,
	}
}

// compactSignal 一次压缩判定的结论（纯计算，无副作用）。
type compactSignal struct {
	threshold int
	est       int
	over      bool
	due       bool
	// actionable 判据是否成立、且规模够大到值得动手（false 时 blocked 说明卡在哪一道）。
	actionable bool
	blocked    string
}

// detectCompact 压缩判据的**唯一实现**：ModelStep 自动路径、画布压缩节点、纯检测模式都走这里。
//
// 判据（auto 模式，顺序即旧实现顺序，一字不改）：
//  1. 预算 <=0 → 压缩整体关闭；
//  2. 冷却：上次压缩「省不足」视为无意义，冷却一个周期再试，避免每轮空转 BuildContext；
//  3. 超阈值：est > 预算 × triggerPercent（默认 0.85，留出 ~15% reserve 余量）；
//  4. 定期：距上次压缩 >= compactEvery 轮，**且**距上次以来净新增 >= minNewTokens
//     （旧实现是「每 N 轮无条件压一次」，短任务也要被摘要，白烧调用又凭空造失忆）；
//  5. 规模下限：est < minCompactable（对齐 grok-build min_compactable_tokens）。
//
// force 模式只跳过 2/3/4（画布上明确要压一次），保留 1 与 5：几十条消息的会话没有可压内容。
func detectCompact(v compactView, cs *compactState, round int, est int, mode string) compactSignal {
	sig := compactSignal{est: est, threshold: int(float64(v.tokenBudget) * v.triggerPercent)}
	if v.tokenBudget <= 0 {
		sig.blocked = agentsvc.CompactBlockedBudgetOff
		return sig
	}
	if mode == agentsvc.CompactModeForce {
		if est < v.minCompactable {
			sig.blocked = agentsvc.CompactBlockedBelowMinCompactable
			return sig
		}
		sig.over = est > sig.threshold
		sig.actionable = true
		return sig
	}
	// 冷却：上次压缩「省不足」视为无意义，冷却一个周期再试，避免每轮空转 BuildContext。
	if v.compactEvery > 0 && cs.compactFutileRound > 0 && round-cs.compactFutileRound < v.compactEvery {
		sig.blocked = agentsvc.CompactBlockedCooldown
		return sig
	}
	sig.over = est > sig.threshold
	sig.due = v.compactEvery > 0 &&
		round-cs.lastCompactRound >= v.compactEvery &&
		(v.minNewTokens <= 0 || est-cs.lastCompactTokens >= v.minNewTokens)
	if !sig.over && !sig.due {
		sig.blocked = agentsvc.CompactBlockedNotDue
		return sig
	}
	if est < v.minCompactable {
		sig.blocked = agentsvc.CompactBlockedBelowMinCompactable
		return sig
	}
	sig.actionable = true
	return sig
}

// compactArgs 一次压缩所需的绑定：待压缩的消息、会话上下文、当次生效配置与模式。
type compactArgs struct {
	cs           *compactState
	round        int
	messages     *[]model.ChatMessage
	systemPrompt string
	req          *agentsvc.AgentRequest
	out          agentsvc.AgentListener
	sessionID    string
	preLoopCount *int
	summarizer   buildmessage.Summarizer
	// cfg 当次生效的上下文配置（节点覆盖时传合并后的 ConfigService）；nil 回落到 cs.cfg。
	cfg  cfg.ConfigService
	mode string
}

// compactPass 执行一次「检测 + （可能）压缩」，返回可直接落库/展示的报告。
//
// 副作用边界（两条路径一致）：只改内存里的 *messages，不动已落库历史；任何失败（builder 报错 /
// 压完为空 / 没压够）一律放弃并维持原消息，绝不打断主流程。detect 模式零副作用。
//
// 安全性：压缩点在「上一轮工具结果已回喂、本轮模型调用尚未发出」这一安全边界上，不存在悬空的
// assistant tool_calls；compactor 亦保证工具组原子（不拆散 call/result）。
func (a *DefaultAgent) compactPass(t compactArgs) agentsvc.CompactReport {
	mode := t.mode
	if mode == "" {
		mode = agentsvc.CompactModeAuto
	}
	effCfg := t.cfg
	if effCfg == nil && t.cs != nil {
		effCfg = t.cs.cfg
	}
	v := viewOf(effCfg)
	rep := agentsvc.CompactReport{Mode: mode, Budget: v.tokenBudget, Effective: v.effective()}
	if a == nil || a.builder == nil || t.cs == nil || t.messages == nil {
		return rep
	}
	rep.MessagesBefore = len(*t.messages)
	if v.tokenBudget <= 0 {
		rep.Blocked = agentsvc.CompactBlockedBudgetOff
		return rep
	}
	rep.EstBefore = buildmessage.EstimateMessagesTokens(*t.messages)

	// 纯检测：只报水位，连 lastCompactRound 这类记账都不能写——探针节点跑过之后，
	// 自动压缩的节奏必须和没跑过探针时一模一样。
	if mode == agentsvc.CompactModeDetect {
		sig := detectCompact(v, t.cs, t.round, rep.EstBefore, agentsvc.CompactModeAuto)
		rep.Threshold = sig.threshold
		rep.EstAfter = rep.EstBefore
		rep.MessagesAfter = rep.MessagesBefore
		rep.WouldAct = sig.actionable
		rep.Blocked = sig.blocked
		if sig.actionable {
			rep.Reason = reasonOfCompact(sig.over, sig.due)
		}
		return rep
	}

	sig := detectCompact(v, t.cs, t.round, rep.EstBefore, mode)
	rep.Threshold = sig.threshold
	if !sig.actionable {
		rep.Blocked = sig.blocked
		rep.EstAfter = rep.EstBefore
		rep.MessagesAfter = rep.MessagesBefore
		// 旧实现：规模不足时也记一次 lastCompactRound，避免下一轮重复计算同一判定。
		if sig.blocked == agentsvc.CompactBlockedBelowMinCompactable {
			t.cs.lastCompactRound = t.round
		}
		return rep
	}
	rep.WouldAct = true

	before := len(*t.messages)
	// 摘要调用计数：一次压缩可能烧掉 1~2 次 LLM（P0-3 验收失败会重试），节点必须把真实消耗
	// 报给前端的「调LLM」标记——否则一个自称没调模型的节点其实每轮都在花钱。
	summaryCalls := 0
	summ := t.summarizer
	if summ != nil {
		summ = countingSummarizer{inner: summ, n: &summaryCalls}
	}
	msgs, rpt, err := a.builder.BuildContext(a.contextBuildRequest(effCfg, t.systemPrompt, *t.messages, t.req, summ))
	rep.SummaryCallCount = summaryCalls
	if err != nil || len(msgs) == 0 {
		t.cs.lastCompactRound = t.round
		rep.Blocked = agentsvc.CompactBlockedBuildFailed
		rep.EstAfter = rep.EstBefore
		rep.MessagesAfter = before
		return rep
	}
	t.cs.lastCompactRound = t.round
	if len(msgs) >= before && (rpt == nil || !rpt.Truncated) {
		rep.Blocked = agentsvc.CompactBlockedNothingToCompact
		rep.EstAfter = rep.EstBefore
		rep.MessagesAfter = before
		return rep
	}
	// 收缩护栏（对齐 grok-build max_reduction_ratio）：压缩后 token 数 > 压缩前 × 该比例即视为「没压够」，
	// 放弃本次压缩并进入冷却，根治「绝对 minSaved 阈值过弱导致长任务上下文无界增长」。
	after := buildmessage.EstimateMessagesTokens(msgs)
	if after > int(float64(rep.EstBefore)*v.maxReductionRatio) {
		t.cs.compactFutileRound = t.round
		rep.Blocked = agentsvc.CompactBlockedBelowMinReduction
		rep.EstAfter = after
		rep.MessagesAfter = before
		a.dbg.Event(t.sessionID, "context_compact_skipped",
			"round", t.round, "reason", "below_min_reduction",
			"estTokensBefore", rep.EstBefore, "estTokensAfter", after,
			"ratio", v.maxReductionRatio)
		return rep
	}

	reason := reasonOfCompact(sig.over, sig.due)
	if !sig.over && !sig.due {
		// 只有 force 能到这里：判据本不成立，是画布明确要压。
		reason = "manual"
	}
	*t.messages = msgs
	rep.Acted = true
	rep.Reason = reason
	rep.EstAfter = after
	rep.MessagesAfter = len(msgs)
	t.cs.compactCount++
	// 记录本次压缩后的规模，作为下次周期性压缩判断「净新增」的基线（P1-2）。
	t.cs.lastCompactTokens = after
	if r := reason; r != "" {
		t.cs.reasons[r]++
	}
	// preLoopCount 用于逐轮 trace 区分「会话历史 / 循环内生成」；压缩移除了若干历史条目，同步下调，避免标注错位。
	if delta := before - len(msgs); delta > 0 && t.preLoopCount != nil && *t.preLoopCount > 0 {
		*t.preLoopCount = maxIntLocal(0, *t.preLoopCount-delta)
	}
	if rpt != nil {
		rep.Dropped = rpt.Dropped
		rep.Compacted = rpt.Compacted
		rep.Shrunk = rpt.ToolResultsShrunk
		rep.SummaryChars = rpt.SummaryChars
		// 回写会话级压缩快照，使 /context-usage 面板能反映运行期压缩（含触发原因分布，P5）。
		compression.Record(t.sessionID, rpt, v.charBudget, reason)
		a.dbg.Event(t.sessionID, "context_compact",
			"round", t.round, "reason", reason,
			"before", before, "after", len(msgs),
			"dropped", rpt.Dropped, "compacted", rpt.Compacted,
			"shrunk", rpt.ToolResultsShrunk,
			"ledgerFiles", rpt.LedgerFiles,
			// ---- P2-2 压缩审计：让日志能直接回答「这次压缩丢了什么 / 留住了什么」 ----
			"ledgerFilesBefore", rpt.LedgerFilesBefore, // 压缩前台账条数（观察是否真在跨压缩累积）
			"readFiles", rpt.ReadFiles,
			"todoItems", rpt.TodoItems,
			"userQueriesKept", rpt.UserQueriesKept,
			"summaryChars", rpt.SummaryChars,
			"summaryInputTrimmed", rpt.SummaryInputTrimmed, // fit ladder 裁掉的 token（>0 说明段 1 已激活）
			"repeatSuspects", rpt.RepeatSuspects, // 疑似从零重复重建的文件数（P2-1，仅观测）
			"summaryCalls", summaryCalls,
			"estTokensBefore", rep.EstBefore, "estTokensAfter", after,
			"budget", v.tokenBudget, "threshold", sig.threshold)
		a.noticeCompact(t.out, t.sessionID, t.cs.compactCount, before, len(msgs), rpt)
	}
	return rep
}

// countingSummarizer 只数次数、不改任何行为：把摘要 LLM 的真实消耗带回报告。
type countingSummarizer struct {
	inner buildmessage.Summarizer
	n     *int
}

func (c countingSummarizer) Summarize(middle []model.ChatMessage) string {
	if c.n != nil {
		*c.n++
	}
	if c.inner == nil {
		return ""
	}
	return c.inner.Summarize(middle)
}

// maybeCompactContext ModelStep 每轮模型调用前的自动压缩护栏（判据与副作用全部委托 compactPass）。
//
// 背景（2026-09-09 事故复盘）：loop 路径此前只在会话启动时 BuildContext 一次，之后每轮仅 append 消息 +
// BuildRequest（BuildRequest 按设计「无压缩」）。一次 62 步的长任务跑下来上下文涨到单请求约 97k tokens，
// 最终上游网关报错、整轮失败；短任务无感，长任务必踩。本方法把「压缩」从「每会话一次」提升为
// 「每会话一次 + 运行期按需多次」。
func (a *DefaultAgent) maybeCompactContext(
	cs *compactState,
	round int,
	messages *[]model.ChatMessage,
	systemPrompt string,
	req *agentsvc.AgentRequest,
	out agentsvc.AgentListener,
	sessionID string,
	preLoopCount *int,
	summarizer buildmessage.Summarizer,
) {
	a.compactPass(compactArgs{
		cs:           cs,
		round:        round,
		messages:     messages,
		systemPrompt: systemPrompt,
		req:          req,
		out:          out,
		sessionID:    sessionID,
		preLoopCount: preLoopCount,
		summarizer:   summarizer,
		cfg:          cs.cfg,
		mode:         agentsvc.CompactModeAuto,
	})
}

// contextBuildRequest 组装一次「运行期压缩」所需的 buildmessage 请求，
// 预算参数全部取传入的生效配置，与首次 BuildContext 同口径；summarizer 为可选语义压缩钩子。
func (a *DefaultAgent) contextBuildRequest(c cfg.ConfigService, systemPrompt string, history []model.ChatMessage, req *agentsvc.AgentRequest, summarizer buildmessage.Summarizer) buildmessage.Request {
	r := buildmessage.Request{
		SystemPrompt: systemPrompt,
		History:      history,
		Model: buildmessage.ModelSpec{
			Model:           req.Model.Model,
			Temperature:     req.Model.Temperature,
			MaxTokens:       req.Model.MaxTokens,
			Thinking:        req.Model.Thinking,
			ReasoningEffort: req.Model.ReasoningEffort,
			ImageURLEnabled: req.Model.ImageURLEnabled,
			SupportsImages:  req.Model.ImageURLEnabled,
			Stream:          req.Stream,
		},
		CharBudget:    0,
		TokenBudget:   0,
		ToolResultMax: 4000,
		HeadProtect:   3,
		TailRatio:     16,
		Summarizer:    summarizer,
	}
	if c != nil {
		r.CharBudget = c.ContextCharBudget()
		r.TokenBudget = c.ContextTokenBudget()
		r.HeadProtect = c.ContextHeadProtect()
		r.TailRatio = c.ContextTailRatio()
		r.ToolResultMax = c.ContextToolResultMaxChars()
		r.CompactMode = c.ContextCompactMode()
		r.SummarizerInputBudget = c.ContextCompactSummarizerBudget()
		// P0-3：摘要验收下限（0 = 关闭）。
		r.SummaryMinKeepRate = c.ContextSummaryMinKeepRate()
	}
	return r
}

// noticeCompact 向前端推送一条压缩提示。落库为可选动作：压缩路径不因落库失败而打断主流程。
func (a *DefaultAgent) noticeCompact(out agentsvc.AgentListener, sessionID string, count, before, after int, rpt *buildmessage.Report) {
	text := "🧹 长任务上下文已压缩（第 " + itoa(count) + " 次）：" +
		itoa(before) + " 条 → " + itoa(after) + " 条"
	if rpt.Dropped > 0 {
		text += "，丢弃 " + itoa(rpt.Dropped) + " 条"
	}
	if rpt.ToolResultsShrunk > 0 {
		text += "，折叠 " + itoa(rpt.ToolResultsShrunk) + " 条工具结果"
	}
	if rpt.Compacted > 0 {
		text += "，摘要 " + itoa(rpt.Compacted) + " 条"
	}
	o := out
	if o == nil {
		o = agentsvc.NOOP
	}
	func() {
		defer func() { _ = recover() }()
		if sessionID != "" {
			a.notice(sessionID, o, text)
		} else {
			a.notice("", o, text)
		}
	}()
}

// reasonOfCompact 压缩触发原因（调试/日志用）。over=超百分比阈值触发；due=定期触发。
func reasonOfCompact(over, due bool) string {
	if over && due {
		return "overBudget+periodic"
	}
	if over {
		return "overBudget"
	}
	return "periodic"
}

// resolveMinNewTokensForPeriodic 解析周期性压缩的新增 token 门槛（默认 4000；0/负 = 不启用）。
func resolveMinNewTokensForPeriodic(c cfg.ConfigService) int {
	if c == nil {
		return 4000
	}
	return c.ContextCompactMinNewTokens()
}

// resolveMinCompactableTokens 解析 token 下限（0/负回落默认 5000）。
func resolveMinCompactableTokens(c cfg.ConfigService) int {
	if c == nil {
		return 5000
	}
	n := c.ContextCompactMinCompactableTokens()
	if n <= 0 {
		return 5000
	}
	return n
}

// resolveMaxReductionRatio 解析收缩护栏（越界回落默认 0.8）。
func resolveMaxReductionRatio(c cfg.ConfigService) float64 {
	if c == nil {
		return 0.8
	}
	r := c.ContextCompactMaxReductionRatio()
	if r <= 0 || r >= 1 {
		return 0.8
	}
	return r
}
