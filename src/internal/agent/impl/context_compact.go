package impl

import (
	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/compression"
	cfg "github.com/mowen/mowen-go/src/internal/config"
)

// compactState 运行期压缩的可复用状态与配置（loop 会话与 Agent.Run 主循环共用，消除路径不一致，见评估文档 F2）。
//
// 此前 maybeCompactContext 只存在于 loopSessionState，Agent.Run 主循环（runAgentLoop）每次请求只压缩一次、
// 循环内不重压——与当初 loop 路径「只在会话启动压缩一次」同源的 bug。把状态与逻辑抽成本结构 + DefaultAgent 级方法，
// 两条路径共用同一套触发器/冷却/最小节省护栏。
type compactState struct {
	cfg cfg.ConfigService
	// compactEvery 每 N 轮模型调用强制重跑一次上下文压缩（0 = 仅按预算触发）；解析自 cfg。
	compactEvery int
	// lastCompactRound 上次压缩发生的轮次（避免同一轮反复压缩）。
	lastCompactRound int
	// compactFutileRound 上次「省不足阈值」的轮次；用于冷却，避免预算过小/必保项过多时每轮空转 BuildContext。
	compactFutileRound int
	// compactCount 本次运行（会话/请求）内「运行期压缩」次数（不含启动时的首次 BuildContext），可观测用。
	compactCount int
	// lastCompactTokens 上次压缩时的估算 token 数（P1-2：用于判断「距上次以来新增了多少」）。
	lastCompactTokens int
	// minNewTokensForPeriodic 周期性压缩的前置门槛：距上次压缩以来新增 token 不足该值则不压
	// （0/负 = 不启用）。让「每 N 轮压一次」与「是否真的需要压」解耦。
	minNewTokensForPeriodic int
	// reasons 本次运行内压缩触发原因分布（overBudget / periodic / overBudget+periodic），可观测用（P5）。
	reasons map[string]int
	// compactMode 压缩模式（fullreplace / headtail），对齐 grok-build IntraCompactionMode。
	compactMode string
	// minCompactableTokens token 下限：整段估算 token 不足该值视为无需压缩（grok-build min_compactable_tokens）。
	minCompactableTokens int
	// maxReductionRatio 收缩护栏（0-1）：压缩后 token > 压缩前 × 该比例即视为「没压够」而放弃（grok-build max_reduction_ratio）。
	maxReductionRatio float64
}

// newCompactState 由生效配置构造压缩状态。cfg 为 nil 时等效于关闭（所有预算查询返回 0）。
func newCompactState(c cfg.ConfigService) *compactState {
	return &compactState{
		cfg:                     c,
		compactEvery:            resolveCompactEvery(c),
		compactMode:             resolveCompactMode(c),
		minCompactableTokens:    resolveMinCompactableTokens(c),
		maxReductionRatio:       resolveMaxReductionRatio(c),
		minNewTokensForPeriodic: resolveMinNewTokensForPeriodic(c),
		reasons:                 map[string]int{},
	}
}

// resolveMinNewTokensForPeriodic 解析周期性压缩的新增 token 门槛（默认 4000；0/负 = 不启用）。
func resolveMinNewTokensForPeriodic(c cfg.ConfigService) int {
	if c == nil {
		return 4000
	}
	return c.ContextCompactMinNewTokens()
}

func (cs *compactState) contextTokenBudget() int {
	if cs == nil || cs.cfg == nil {
		return 0
	}
	if b := cs.cfg.ContextTokenBudget(); b > 0 {
		return b
	}
	if c := cs.cfg.ContextCharBudget(); c > 0 {
		return c / 4
	}
	return 0
}

func (cs *compactState) contextCharBudget() int {
	if cs == nil || cs.cfg == nil {
		return 0
	}
	return cs.cfg.ContextCharBudget()
}

// compactTriggerPercent 运行期压缩的百分比触发阈值（0-1）。默认 0.85。
func (cs *compactState) compactTriggerPercent() float64 {
	if cs == nil || cs.cfg == nil {
		return 0.85
	}
	return cs.cfg.ContextCompactTriggerPercent()
}

// compactMinSavedTokens 最小节省阈值（token）。默认 2000（保留为辅助诊断，主护栏为比例收缩，见 maybeCompactContext）。
func (cs *compactState) compactMinSavedTokens() int {
	if cs == nil || cs.cfg == nil {
		return 0
	}
	return cs.cfg.ContextCompactMinSavedTokens()
}

// resolveCompactMode 解析压缩模式；非法值回落 fullreplace（grok-build 默认）。
func resolveCompactMode(c cfg.ConfigService) string {
	if c == nil {
		return buildmessage.CompactModeFullReplace
	}
	m := c.ContextCompactMode()
	if m != buildmessage.CompactModeFullReplace && m != buildmessage.CompactModeHeadTail {
		return buildmessage.CompactModeFullReplace
	}
	return m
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

// maybeCompactContext 运行期按需重跑一次压缩（详见评估文档：历史上 loop 路径只在会话启动压缩一次，
// 长任务上下文无上限增长；本方法把「压缩」提升为「每会话/请求一次 + 运行期按需多次」）。
//
// 触发条件（满足任一即压，避免只靠估算触发而估算口径本身有偏差）：
//  1. 定期：compactEvery>0 且距上次压缩已过 N 轮（默认 8）；
//  2. 超阈值：当前消息估算 token 数 > 预算 × 触发阈值（默认 0.85，留出 ~15% reserve 余量）。
//
// 两道护栏：
//   - 冷却：上次压缩「省不足阈值」视为无意义，冷却一个周期再试，避免每轮空转 BuildContext；
//   - 最小节省阈值：压缩后节省 token 不足 minSavedTokens（默认 2000）即放弃本次压缩，不写 DB、不扰动消息。
//
// 安全性：压缩点在「上一轮工具结果已回喂、本轮模型调用尚未发出」这一安全边界上；只改内存中的 messages，
// 不动已落库历史；任何失败（builder 报错 / 压完为空）一律放弃并维持原消息，绝不打断主流程。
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
	if a == nil || a.builder == nil || cs == nil || messages == nil {
		return
	}
	budget := cs.contextTokenBudget()
	if budget <= 0 {
		return
	}
	// 冷却：上次压缩「省不足」视为无意义，冷却一个周期再试，避免每轮空转 BuildContext。
	if cs.compactEvery > 0 && cs.compactFutileRound > 0 && round-cs.compactFutileRound < cs.compactEvery {
		return
	}
	est := buildmessage.EstimateMessagesTokens(*messages)
	threshold := int(float64(budget) * cs.compactTriggerPercent())
	over := est > threshold
	// P1-2：周期性压缩额外要求「距上次压缩以来确实新增了足够 token」。
	// 旧逻辑是「每 compactEvery 轮无条件压一次」，于是短任务（上下文才 2000 token）也要被摘要——
	// 既白烧一次 LLM 调用，又凭空制造一次失忆机会（每次压缩都是「压缩→失忆→重做」死循环的潜在扳机）。
	// 注意 lastCompactTokens 记录的是**上次压缩后的**规模，故 est-lastCompactTokens 即「净新增」。
	due := cs.compactEvery > 0 &&
		round-cs.lastCompactRound >= cs.compactEvery &&
		(cs.minNewTokensForPeriodic <= 0 || est-cs.lastCompactTokens >= cs.minNewTokensForPeriodic)
	if !over && !due {
		return
	}
	// token 下限：整段估算 token 不足 minCompactableTokens（默认 5000）视为无需压缩（替代旧的「条数<4」弱判定，
	// 对齐 grok-build min_compactable_tokens），仅记账避免重复计算。
	if est < cs.minCompactableTokens {
		cs.lastCompactRound = round
		return
	}
	before := len(*messages)
	msgs, rpt, err := a.builder.BuildContext(a.contextBuildRequest(cs.cfg, systemPrompt, *messages, req, summarizer))
	if err != nil || len(msgs) == 0 {
		cs.lastCompactRound = round
		return
	}
	cs.lastCompactRound = round
	if len(msgs) >= before && (rpt == nil || !rpt.Truncated) {
		return // 没有可压内容（仍在预算内），不扰动消息
	}
	// 收缩护栏（对齐 grok-build max_reduction_ratio）：压缩后 token 数 > 压缩前 × 该比例即视为「没压够」，
	// 放弃本次压缩并进入冷却，根治「绝对 minSaved 阈值过弱导致长任务上下文无界增长」。
	after := buildmessage.EstimateMessagesTokens(msgs)
	if ratio := cs.maxReductionRatio; after > int(float64(est)*ratio) {
		cs.compactFutileRound = round
		a.dbg.Event(sessionID, "context_compact_skipped",
			"round", round, "reason", "below_min_reduction",
			"estTokensBefore", est, "estTokensAfter", after,
			"ratio", ratio)
		return
	}
	*messages = msgs
	cs.compactCount++
	// 记录本次压缩后的规模，作为下次周期性压缩判断「净新增」的基线（P1-2）。
	cs.lastCompactTokens = after
	// 本次运行内压缩触发原因分布（P5 可观测）：overBudget / periodic / overBudget+periodic。
	if r := reasonOfCompact(over, due); r != "" {
		cs.reasons[r]++
	}
	// preLoopCount 用于逐轮 trace 区分「会话历史 / 循环内生成」；压缩移除了若干历史条目，同步下调，避免标注错位。
	if delta := before - len(msgs); delta > 0 && preLoopCount != nil && *preLoopCount > 0 {
		*preLoopCount = maxIntLocal(0, *preLoopCount-delta)
	}
	if rpt != nil {
		// 回写会话级压缩快照，使 /context-usage 面板能反映运行期压缩（含触发原因分布，P5）。
		compression.Record(sessionID, rpt, cs.contextCharBudget(), reasonOfCompact(over, due))
		a.dbg.Event(sessionID, "context_compact",
			"round", round, "reason", reasonOfCompact(over, due),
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
			"estTokensBefore", est, "estTokensAfter", after,
			"budget", budget, "threshold", threshold)
		a.noticeCompact(out, sessionID, cs.compactCount, before, len(msgs), rpt)
	}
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
