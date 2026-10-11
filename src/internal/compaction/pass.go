package compaction

import (
	"strconv"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// State 一次运行（会话/请求）内的压缩**计数状态**。
//
// 刻意只存状态、不缓存参数：参数一律由 ParamsFromConfig 从「当次生效的 ConfigService」现算。
// 缓存参数就是当初「节点面板填了压缩参数却不生效」的根源——ApplyNodeOverride 只刷新模型/系统提示，
// 不会重建这里，于是新阈值永远读不到。判据与执行都从传入的配置取数之后，覆盖链路天然生效。
type State struct {
	// Cfg 会话级兜底配置：PassInput.Cfg 为 nil 时取它（nil 等效于该能力未配置）。
	Cfg cfg.ConfigService
	// CompactCount 本次运行内「运行期压缩」次数（不含启动时的首次 BuildContext），可观测用。
	CompactCount int
	// Reasons 本次运行内压缩触发原因分布（overBudget / manual），可观测用。
	Reasons map[string]int
}

// NewState 构造压缩状态。cfg 仅作兜底记录（判据取数走 Params），cfg 为 nil 等效于关闭。
func NewState(c cfg.ConfigService) *State {
	return &State{Cfg: c, Reasons: map[string]int{}}
}

// PassInput 一次「检测 + （可能）压缩」的全部输入与**出口**。
//
// 三个出口（Audit / Event / Notice）由调用方逐次传入而不是构造期注入，有两个真实原因：
//   - 试跑路径（loop/services.tracingSession）包的是另一个真会话，出口必须跟着这一次调用走；
//   - 测试桩在会话创建**之后**才换上记录用 DAO（见 agent/impl 的压缩审计用例），
//     构造期捕获的闭包会永远看不到那个桩。
type PassInput struct {
	// State 计数状态（压过几次 / 原因分布）。nil 时本次压缩不记账（也不执行）。
	State *State
	// Cfg 当次生效的上下文配置（节点覆盖时传合并后的 ConfigService）；nil 回落到 State.Cfg。
	Cfg cfg.ConfigService
	// Params 调用方已经算好的生效参数；nil = 按 Cfg 现算（会话与画布路径的现状）。
	//
	// 提交前压缩必须走这一条：它的参数取自模型节点的覆盖配置，而覆盖后的 Effective 还要原样
	// 进审计行与用量行。让调用方传了参数、引擎再从 Cfg 推一遍，就是「传参只是装饰」的假接线。
	Params *Params
	// Anchor 上一条**真实提交**的 promptTokens（provider 回传），0 = 无锚点（首轮 / 新会话）。
	Anchor int
	// AnchorBase 与 Anchor **同一轮**的那份纯估算（messages_compactions 同一行的 est_before）。
	//
	// 两个数必须成对，而且必须是**同一轮**的一对：锚点补的是「估算偏差」，不是「上下文的自然增长」。
	// 取 est_after 就是取错轮次——那一列只在压过时才动，于是「上一条真实用量」是第 N 轮的、
	// 「当时的估算」是第 N−k 轮压完那份，差值里混进了这 k 轮的增长，判据被抬高到远超阈值 ⇒
	// 每次提交都动手（每轮白烧一次摘要调用）。而 est_before 每轮都覆盖写，
	// 且没压的那一轮它就是**真的被发出去的那份**的估算——正是偏差该项的定义。
	// 压过的那一轮 est_before 是压缩前的（比真实发出去的大），差值为负：anchorTo 只取非负增量，
	// 于是那一轮退回纯估算，宁可晚一轮也不倒扣。
	AnchorBase int
	// Mode ModeAuto / ModeForce / ModeDetect / ModeOff；空串按 auto。
	// off = 这个入口根本没接线：只回一份带阈值读数的报告，不动消息、不落审计。
	Mode  string
	Round int
	// Messages 待压缩的那份会话消息（就地替换）。
	Messages     *[]model.ChatMessage
	SystemPrompt string
	// Tools 本次提交要带的全量工具声明，**只进判据、永不进压缩**。
	//
	// 判据此前看不见它（也看不见 SystemPrompt 之外的那半份系统块）：一次真实提交里工具声明可有
	// 4.8 万字符，每次都被完整发出去却从不计进水位于是真实用量 76.7K 而判据以为 47.9K，
	// 低估约 38% —— 压缩永远晚一步，最坏的形状是撞上游网关才压。
	Tools jsonx.Array
	// Model 组装本次压缩请求要用的模型规格（与自动路径的每次模型调用同源）。
	Model      buildmessage.ModelSpec
	Summarizer buildmessage.Summarizer
	SessionID  string
	WorkerID   string
	// Build 「压一遍历史」那一步的出口；nil = 用本门面自己（生产路径）。
	// 只有测试需要注入：判据与副作用仍走真实实现，替掉的只是「压完剩下什么」。
	Build ContextBuilder
	// PreLoopCount 逐轮 trace 用来区分「会话历史 / 循环内生成」的条数；压缩移除条目后同步下调。
	PreLoopCount *int
	// Scope 审计归属（run / node / 动的是哪份数据）。零值 = 自动路径压会话历史。
	Scope Scope
	// Audit 落一行压缩审计（context_compactions）。nil = 不记（DAO 未注入）。
	Audit func(row *daosvc.ContextCompactionRow)
	// Event 诊断事件出口（context_compact / context_compact_skipped）。nil 时静默。
	Event func(kind string, kv ...any)
	// Notice 用户可见提示出口（🧹 那条）。nil 时不播报。
	Notice func(text string)
}

// params 本次压缩的生效参数：调用方给的优先，否则从当次生效配置现算。
func (in PassInput) params(c cfg.ConfigService) Params {
	if in.Params != nil {
		return *in.Params
	}
	return ParamsFromConfig(c)
}

// anchorTo 把纯估算按真实锚点校正（方案 §2.2）：
//
//	本轮判据 = 本轮估算 + max(0, 上一条真实 promptTokens − 上一条当时的估算)
//
// 括号里那一项是上一次暴露出的估算偏差（启发式恒偏低：ASCII 0.25 / CJK 1.0 就是会低估），
// 补到本轮头上即「锚点 + 本轮新增部分的估算」——与 §2.2 写的是同一个式子。
// 缺任一读数（首轮、老会话没有那一行、provider 没报 usage）一律退回纯估算：
// 拿 0 去补会把水位归零，那是比低估更坏的失效形态（压缩永远不触发）。
//
// 补的那一项**只取非负**（不是把结果 clamp 到 0）：锚点两数不配对时差值会为负，
// 而负的增量会把判据压到 0 以下 ⇒ 压缩从此再不触发。启发式只会偏低，所以「这次没有增量」
// 永远是比「倒扣」更安全的失效方向。基线取错列的成因见 PassInput.AnchorBase。
//
// 注意只有**判据**用这个数。落库的 est_before / est_after 仍是纯估算，与 sent_tokens 的差
// 就是面板上那个「估算误差」——把它们混成一个数，误差那一格就永远显示 0。
func anchorTo(est, anchor, anchorBase int) int {
	if anchor <= 0 || anchorBase <= 0 {
		return est
	}
	if anchor <= anchorBase {
		return est
	}
	return est + anchor - anchorBase
}

// effConfig 当次生效配置：PassInput.Cfg 优先，回落 State.Cfg。
func (in PassInput) effConfig() cfg.ConfigService {
	if in.Cfg != nil {
		return in.Cfg
	}
	if in.State != nil {
		return in.State.Cfg
	}
	return nil
}

func (in PassInput) event(kind string, kv ...any) {
	if in.Event != nil {
		in.Event(kind, kv...)
	}
}

func (in PassInput) notice(text string) {
	if in.Notice != nil {
		in.Notice(text)
	}
}

// load 判据用的整份请求口径：系统块 + 工具声明 + 这一份消息。
//
// 压缩动作只换掉最后一段（tools/system 是能力声明与身份边界，裁定不压），所以压缩前后都过这一个
// 函数——两处各算一遍的话，「压完有没有变小」就会拿两个不同口径的数相比。
func (in PassInput) load(msgs []model.ChatMessage) buildmessage.RequestLoad {
	return buildmessage.RequestLoad{System: in.SystemPrompt, Tools: in.Tools, Messages: msgs}
}

// CompactPass 执行一次「检测 + （可能）压缩」，返回可直接落库/展示的报告。
//
// 画布模型节点的压缩入口与提交前护栏都走这里，判据与副作用不存在两套口径。
//
// 副作用边界（两条路径一致）：只改内存里的 *Messages，不动已落库历史；任何失败（组装报错 /
// 压完为空 / 没压够）一律放弃并维持原消息，绝不打断主流程。detect 模式零副作用。
//
// 安全性：压缩点在「上一轮工具结果已回喂、本轮模型调用尚未发出」这一安全边界上，不存在悬空的
// assistant tool_calls；压缩引擎亦保证工具组原子（不拆散 call/result）。
func (s *Service) CompactPass(in PassInput) Report {
	mode := in.Mode
	if mode == "" {
		mode = ModeAuto
	}
	effCfg := in.effConfig()
	p := in.params(effCfg)
	rep := Report{Mode: mode, Budget: p.TokenBudget(), Effective: p.Effective()}
	if s == nil || in.State == nil || in.Messages == nil {
		return rep
	}
	rep.MessagesBefore = len(*in.Messages)
	rep.EstBefore = buildmessage.EstimateRequestTokens(in.load(*in.Messages))
	// 判据用的读数：整份请求的估算，再按上一条真实用量补一次增量（见 anchorTo）。
	est := anchorTo(rep.EstBefore, in.Anchor, in.AnchorBase)

	// 关着：三个动作（修剪 / 压历史 / 提交前压缩）都不做，只把水位算出来给面板一个诚实的读数。
	// 判据仍按 auto 问一次，为的是 threshold 那一格有数（与 detect 同一手法）；
	// off 不是「判据没过」而是「这里不压」，所以它不进 decide、单独返回。
	if mode == ModeOff {
		d := decide(p, est, ModeAuto)
		rep.Threshold = d.Threshold
		rep.EstAfter = rep.EstBefore
		rep.MessagesAfter = rep.MessagesBefore
		rep.Blocked = BlockedDisabled
		return rep
	}

	// 纯检测：只报水位。判据按 auto 口径算（detect 是「若动手会是哪个原因」的只读问法），
	// force 的语义是「明确要压」，放在 detect 上会让水位面板永远显示「该压」。
	if mode == ModeDetect {
		d := decide(p, est, ModeAuto)
		rep.Threshold = d.Threshold
		rep.EstAfter = rep.EstBefore
		rep.MessagesAfter = rep.MessagesBefore
		rep.WouldAct = d.Actionable
		rep.Blocked = d.Blocked
		if d.Actionable {
			rep.Reason = reasonOf(d.Over)
		}
		return rep
	}

	d := decide(p, est, mode)
	rep.Threshold = d.Threshold
	if !d.Actionable {
		rep.Blocked = d.Blocked
		rep.EstAfter = rep.EstBefore
		rep.MessagesAfter = rep.MessagesBefore
		return rep
	}
	rep.WouldAct = true

	// 单一落库点：只记「动手尝试过」的压缩——纯检测与未达阈值两道 return 都在此之前，
	// 审计表里不会有空转行；此后两条 return（阶梯全级都没提交 / 提交成功）各留一行，
	// 后者还带 stage 说明停在哪一级。「水位超了却没压下去」正是这张表要回答的问题。
	beforeMsgs := *in.Messages
	defer func() {
		if in.Audit == nil || in.SessionID == "" {
			return
		}
		in.Audit(historyAuditRow(in, rep, beforeMsgs, *in.Messages))
	}()

	before := len(beforeMsgs)
	// 摘要调用计数：一次压缩可能烧掉 1~2 次 LLM（P0-3 验收失败会重试），节点必须把真实消耗
	// 报给前端的「调LLM」标记——否则一个自称没调模型的节点其实每轮都在花钱。
	// 计数器挂在 Summarizer 上，而阶梯里只有第 4 级会带摘要器（第 3 级刻意传 nil），
	// 所以停在前三级时这个数就是 0，不是「没数到」。
	summaryCalls := 0
	ladderIn := in
	if ladderIn.Summarizer != nil {
		ladderIn.Summarizer = countingSummarizer{inner: ladderIn.Summarizer, n: &summaryCalls}
	}
	var build ContextBuilder = s
	if in.Build != nil {
		build = in.Build
	}
	estOf := func(ms []model.ChatMessage) int {
		return anchorTo(buildmessage.EstimateRequestTokens(in.load(ms)), in.Anchor, in.AnchorBase)
	}
	rep.Reason = reasonOf(d.Over)
	lr := ladderRun{
		in:        ladderIn,
		rep:       &rep,
		params:    p,
		threshold: d.Threshold,
		force:     mode == ModeForce,
		estOf:     estOf,
		effCfg:    effCfg,
		build:     build,
	}
	rpt := lr.run()
	rep.SummaryCallCount = summaryCalls
	// §4.4 enforcement=clip：阶梯到头、判据读数仍在阈值之上时，补一次确定性硬裁（rescueClip）。
	//
	// 这条保底存在的原因是 §8 G1 实测到的形状——est 92,710 vs 阈值 92,480（差 230）：
	// 四级各自「不值就不做」，合起来就是原样交出一份占真实窗口 91.5% 的请求。
	// would_grow 判的是「整份摘要结果值不值」，它拦不住「什么都不做必然超限」这一边。
	//
	// 只在真裁动消息时才改报告；候选耗尽仍超线（met=false）时把两份读数发一条诊断事件，
	// est_after > threshold 本身留在审计行里就是诚实的交代，不再另造 blocked 词汇。
	if normalizeEnforcement(p.enforcement) == EnforceClip {
		estNow := est
		if rep.Acted {
			estNow = estOf(*in.Messages)
		}
		if estNow > d.Threshold {
			out, dropped, estAfter, met := rescueClip(*in.Messages, p, d.Threshold, estOf)
			if dropped > 0 {
				*in.Messages = out
				rep.Stage = StageEnforceClip
				rep.Acted = true
				rep.Blocked = ""
				rep.Dropped += dropped
				rep.MessagesAfter = len(out)
				rep.EstAfter = buildmessage.EstimateRequestTokens(in.load(out))
				if !met {
					in.event("context_compact_skipped",
						"round", in.Round, "stage", StageEnforceClip, "reason", "clip_exhausted",
						"estTokensAfter", estAfter, "threshold", d.Threshold)
				}
			}
		}
	}
	if !rep.Acted {
		// 四级都没动手（白跑 / 引擎不支持 / 压完变大被回滚）：消息数组维持原样，
		// rep.Blocked 是最后一级给出的原因——「水位超了却没压下去」必须在审计行里答得出来。
		return rep
	}

	in.State.CompactCount++
	if r := rep.Reason; r != "" {
		in.State.Reasons[r]++
	}
	// preLoopCount 用于逐轮 trace 区分「会话历史 / 循环内生成」；压缩移除了若干历史条目，同步下调，避免标注错位。
	if delta := before - rep.MessagesAfter; delta > 0 && in.PreLoopCount != nil && *in.PreLoopCount > 0 {
		*in.PreLoopCount = max(0, *in.PreLoopCount-delta)
	}
	// 这里过去还有一行 compression.Record(...)，往一份与表并存的进程内 map 写「会话压缩快照」，
	// 面板再读那份 map —— 两份真相（内存 map / messages_compactions）必然漂移，且那份 map
	// 只记条数与字符，说不出「压的是哪一份数据」。快照整包退场后，压缩次数的唯一出处是
	// messages_compactions.compress_count（由提交侧 CompressForSubmit 覆盖写；逐条明细仍在
	// context_compactions 与 round_traces 里）。
	kv := []any{
		"round", in.Round, "reason", rep.Reason, "stage", rep.Stage,
		"before", before, "after", rep.MessagesAfter,
		"dropped", rep.Dropped, "compacted", rep.Compacted,
		"shrunk", rep.Shrunk, "clipped", rep.Clipped, "pruned", rep.Pruned,
		"summaryChars", rep.SummaryChars,
		"summaryCalls", summaryCalls,
		"estTokensBefore", rep.EstBefore, "estTokensAfter", rep.EstAfter,
		"budget", p.TokenBudget(), "threshold", d.Threshold,
	}
	if rpt != nil {
		// 台账/进度/原始需求这几格只有引擎知道，且只随**被采纳那一级**的报告带出来
		// （见 ladderRun.run 的 lastRpt）——停在第 1~2 级时整段缺席，比填一排 0 诚实。
		kv = append(kv,
			"ledgerFiles", rpt.LedgerFiles,
			"ledgerFilesBefore", rpt.LedgerFilesBefore, // 压缩前台账条数（观察是否真在跨压缩累积）
			"readFiles", rpt.ReadFiles,
			"todoItems", rpt.TodoItems,
			"userQueriesKept", rpt.UserQueriesKept,
			"summaryInputTrimmed", rpt.SummaryInputTrimmed, // fit ladder 裁掉的 token（>0 说明段 1 已激活）
			"repeatSuspects", rpt.RepeatSuspects, // 疑似从零重复重建的文件数（P2-1，仅观测）
		)
	}
	in.event("context_compact", kv...)
	in.notice(compactNoticeText(in.State.CompactCount, before, rep))
	return rep
}

// compactNoticeText 压缩提交成功后给用户看的那一行（🧹 那条）。
//
// 只负责措辞，不负责送达——投递是调用方的事（落库 + SSE 事件都在 agent 侧），
// 否则本包就要拖着 memory/listener 一起走。
//
// 条数不变也要播报：阶梯的第 1、2 级按设计就不删消息（只改写 role=tool 的内容），
// 所以这一行必须报出「折叠/清理了几条」，不能只报「N 条 → N 条」。
func compactNoticeText(count, before int, rep Report) string {
	text := "🧹 长任务上下文已压缩（第 " + strconv.Itoa(count) + " 次）：" +
		stageLabel(rep.Stage) + "，" + strconv.Itoa(before) + " 条 → " + strconv.Itoa(rep.MessagesAfter) + " 条"
	if rep.Pruned > 0 {
		text += "，清理 " + strconv.Itoa(rep.Pruned) + " 条旧工具结果"
	}
	if rep.Clipped > 0 {
		text += "，折叠 " + strconv.Itoa(rep.Clipped) + " 条超长工具结果"
	}
	if rep.Shrunk > 0 {
		text += "，中段工具结果瘦身 " + strconv.Itoa(rep.Shrunk) + " 条"
	}
	if rep.Dropped > 0 {
		text += "，丢弃 " + strconv.Itoa(rep.Dropped) + " 条"
	}
	if rep.Compacted > 0 {
		text += "，摘要 " + strconv.Itoa(rep.Compacted) + " 条"
	}
	return text
}

// stageLabels 阶梯各级的中文说法（播报用；键序与 ladderSteps 一致）。
var stageLabels = map[string]string{
	StageClipTool:     "折叠超长工具结果",
	StagePruneTool:    "清理旧工具结果",
	StageDropMid:      "丢弃中段历史",
	StageSummarizeAll: "整段历史摘要",
	StageEnforceClip:  "保底硬裁",
}

// stageLabel 一级的人话名字（未知/空 → 「压缩」，播报不能因为少一个映射就断句）。
func stageLabel(stage string) string {
	if s := stageLabels[stage]; s != "" {
		return s
	}
	return "压缩"
}

// ContextRequest 组装一次「运行期压缩」所需的 buildmessage 请求，
// 预算参数全部取传入的生效配置，与首次 BuildContext 同口径；summarizer 为可选语义压缩钩子。
//
// 会话启动那一次（agent/impl 建会话）与运行期每一次都走本函数：两处各自写一遍的话，
// 「加了新旋钮只接了一处」是必然结果——而它在面板上的表现就是那个旋钮填了没反应。
func ContextRequest(c cfg.ConfigService, spec buildmessage.ModelSpec, systemPrompt string, history []model.ChatMessage, summarizer buildmessage.Summarizer) buildmessage.Request {
	r := buildmessage.Request{
		SystemPrompt:  systemPrompt,
		History:       history,
		Model:         spec,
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
