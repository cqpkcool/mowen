package compaction

import (
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	cfg "github.com/mowen/mowen-go/src/internal/config"
)

// 本文件是方案 §2.3 的**四级阶梯**：一次动手从第 1 级往上走，每级自带触发线，达标即停。
//
// 为什么要阶梯（这是本次重构的主要收益）：此前只有「整段 LLM 摘要」这一把锤子——水位一超就
// 直接做本项目失忆风险最高的动作，而多数超限其实是「几条旧工具结果太长」，一次确定性折叠就能
// 带回预算内。阶梯把「先便宜后贵」变成代码顺序，于是多数轮次停在第 1~2 级，一次模型调用都不烧。
//
// 前三级**全是确定性动作**（不调模型），且都不拆工具组（拆散 assistant.tool_calls 与其结果会让
// OpenAI 兼容端 400）：第 1、2 级一条消息都不删，只改写 role=tool 的内容；第 3、4 级由引擎按
// head/中段/tail 整组搬运。

// 第 1~3 级的名字。第 4 级 StageSummarizeAll 留在 submit.go（它是用量表的历史取值出处）。
const (
	StageClipTool  = "clip_tool"
	StagePruneTool = "prune_tool"
	StageDropMid   = "drop_mid"
)

// ladderStep 一级：名称 + **本级自己的触发线**（乘阈值）+ 它是不是「重写整段」的那一类。
type ladderStep struct {
	stage string
	line  float64
	// rewritesAll true = 这一级产出的是**对整段历史的一次重写**（head/中段/tail 重新搬运），
	// 不是在前一级的产物上就地改写。见 run 里那句「引擎那两级都吃 base」。
	rewritesAll bool
}

// ladderSteps 顺序即优先级：越靠前越便宜。
//
// 线取 0.5 / 0.7 / 1.0 / 1.0（方案 §2.3 那张表）。这里有一条必须写清的读法：**线是升级闸，
// 不是「已经达标却还要接着压」**——第 1 级跑完后若水位落回 0.7×阈值以下，第 2 级就不跑，
// 哪怕它落在 0.9×阈值（仍在预算内）。理由：阈值是「越线就动手」的那条线，而停在阈值边缘意味着
// 下一轮必然又越线，于是每一轮都要重新动一次手；便宜那两级要做的不是「刚好回到预算内」而是
// 「带回足够余量」。这条闸只管**本阶梯**这两级：会话在进模型前还有一次不看水位的 prune
// （agent/impl/loop_session.go 的 pruneToolOutputs），它没随 P2 变，两个调用点并存的后果记在方案文档 §9 第 20 条。
var ladderSteps = []ladderStep{
	{StageClipTool, 0.5, false},
	{StagePruneTool, 0.7, false},
	{StageDropMid, 1.0, true},
	{StageSummarizeAll, 1.0, true},
}

// gateOf 第 i 级的触发线（阈值 × 比例）。
func gateOf(threshold int, line float64) int {
	return int(float64(threshold) * line)
}

// clipMark 折叠标记（同时充当「这条已经折过了」的识别前缀，避免下一轮重复折叠同一条）。
const clipMark = "[工具结果已折叠，原文 "

// clipToolResults 第 1 级：把**受保护区之外**的超长工具结果截断到 maxChars。
//
// 与第 2 级 prune 的分工不是「程度不同」而是**留不留内容**：这一级保住开头 maxChars 个字符
// （模型往往就靠开头那几行判断结果长什么样），只把超出部分换成一句自述；prune 那一级整条换占位符、
// 附带取回原文的指引。所以顺序只能是先折叠后清理。
//
// 为什么不是复用 compactor.go 的 shrinkToolResults（§2.3 表里那一格写的是它）：那个函数整条换成
// 一句「结果已折叠」，开头一个字都不留，而且只在**已经决定丢中段**的路径上跑、无保护区概念。
// 提到独立一级需要的是「截断」而不是「抹除」。
//
// 保护区取法与 prune 同源（pruneProtectedStart）：正在用的那几轮工具结果谁都不该碰。
// 写时复制：不改动调用方那份数组（那份还要用于压缩前评估与落库）。
func clipToolResults(ms []model.ChatMessage, maxChars, protectTurns int) ([]model.ChatMessage, int) {
	if maxChars <= 0 {
		maxChars = defaultToolResultMaxChar
	}
	start := pruneProtectedStart(ms, protectTurns)
	if start <= 0 {
		return ms, 0
	}
	hit := 0
	var out []model.ChatMessage
	for i := 0; i < start; i++ {
		m := ms[i]
		if m.Role != model.RoleTool {
			continue
		}
		rc := []rune(m.Content)
		if len(rc) <= maxChars || strings.Contains(m.Content, clipMark) {
			continue
		}
		if out == nil {
			out = append([]model.ChatMessage(nil), ms...)
		}
		out[i] = model.ToolMessage(m.ToolCallID, m.Name,
			string(rc[:maxChars])+"…"+clipMark+strconv.Itoa(len(rc))+" 字符，需要原文可整条重取]")
		hit++
	}
	if out == nil {
		return ms, 0
	}
	return out, hit
}

// dropMid 第 3 级：head/tail 保留、中段丢弃 + 台账块补回，**一次模型调用都不烧**。
//
// 就是 structuralCompact 去掉摘要那一步（req.Summarizer 置空即走到该分支），与第 4 级共用的
// 正是同一个引擎出口，所以两条路径的不变量一致：工具组原子、[原始需求] 与台账块照注、
// 退化时注入块不顶掉末条。
func (c *DefaultCompactor) dropMid(history []model.ChatMessage, req buildmessage.Request, r *buildmessage.Report) ([]model.ChatMessage, *buildmessage.Report) {
	src := filterCompactable(history)
	if r == nil {
		r = &buildmessage.Report{}
	}
	if len(src) == 0 {
		r.Kept = 0
		return src, r
	}
	return c.structuralCompact(src, req, resolveBudget(req), r)
}

// middleDropper 由「能只丢中段、不摘要」的实现满足：生产路径上是压缩门面（*Service），
// 它再把动作转给内置引擎的 structuralCompact（不带摘要器那一条分支）。
//
// 为什么探测的是**注入点** r.build 而不是引擎：PassInput.Build 的契约是「判据与副作用走真实现，
// 替掉的只是压完剩下什么」（见 PassInput.Build 的注释）。第 3 级改的正是「剩下什么」，
// 绕过这个缝去调真引擎，测试桩就会变成「第 4 级被替掉、第 3 级还在跑真算法」——用例测的不再是线上路径。
//
// 不用给 Compactor 加接口方法也是同一理由：WithEngine 换进去的替身会被逼着实现它。
// 探测不到则该级跳过并继续往上走——阶梯少一级不是错误，是那一层不提供这种动作。
type middleDropper interface {
	dropMid(history []model.ChatMessage, req buildmessage.Request, r *buildmessage.Report) ([]model.ChatMessage, *buildmessage.Report)
}

// historyBudget 把「整份请求的阈值」换算成「历史那一段的预算」：固定段（系统提示 + 工具声明）
// 不参与压缩，所以它们占掉的额度必须先从阈值里扣掉，否则第 3、4 级压完仍然超线，
// 阶梯会一路走到第 4 级白烧一次调用。固定段估算走与判据同一个口径（load(nil)）。
//
// anchorDelta 是**判据那一边**加了多少锚点增量（estOf = 纯估算 + 锚点增量，见 pass.go 的 anchorTo）。
// 它必须一起扣：判据加多少、预算就得减多少，否则两者用的是两套货币，阶梯**在定义上不可能**
// 达到自己的停止条件 —— 2026-09-25 实测到的那个稳态就是这个形状：启发式恒偏低 25%（ASCII 0.25），
// 锚点增量 ~23K，于是第 3 级把历史压到裸阈值 92.5K 就再压不动（丢 7 条只省 314），
// 判据读数却仍是 116K > 92.5K，每轮一路走到第 4 级、烧 2 次摘要调用、被 would_grow 退回，
// 最后交出一份占真实窗口 91.5% 的请求。面板上「都到 90% 了怎么还在压」问的就是这条。
//
// 方向要选对：这里减的是**上一轮暴露出的那个常数**，不是按比例折算。判据加的是常数
// （anchorTo 的式子），预算若按比例的减，两者永远碰不到头，只是把错配换个大小而已。
// 代价如实记在这里：载荷压小之后真实偏差也会同比变小，所以这一条会**略微多压一点**
// （宁可少留一段旧历史，也不要交出一份必然超限的请求 —— 后者的形状是上游直接截断）。
func historyBudget(threshold, fixedEst, anchorDelta int) int {
	return threshold - fixedEst - anchorDelta
}

// ladderRun 一次阶梯的现场（把 CompactPass 已有的输入传齐，避免八个位置参数）。
type ladderRun struct {
	in        PassInput
	rep       *Report
	params    Params
	threshold int
	force     bool
	// estOf 判据读数（整份请求估算 + 锚点增量）：各级前后都用它，否则「这一级有没有变小」
	// 就成了拿两个不同口径的数相比。
	estOf func([]model.ChatMessage) int
	// fixedEst 固定段（系统提示 + 工具声明）的估算，run 开头算一次：它不随压缩变化。
	fixedEst int
	// anchorDelta 本轮判据里那份锚点增量（= estOf(某份消息) − 它的纯估算），run 开头算一次。
	// 引擎那两级的历史预算要减掉它，理由见 historyBudget。
	anchorDelta int
	effCfg      cfg.ConfigService
	build       ContextBuilder
	// lastRpt 最后一次走到引擎（第 3、4 级）的诊断报告：台账/进度/原始需求这些「留住 vs 丢掉」
	// 的读数只有引擎知道，而事件与播报归 CompactPass 出口。run 把它返回给调用方。
	lastRpt *buildmessage.Report
}

// run 从第 1 级往上走，把最终那份消息写回 *in.Messages，并返回引擎那两级的诊断报告
// （一次都没走到引擎时为 nil）。
//
// **两级基线**（本文件最容易写错的一处，也是探针实测出来的那条真坑）：
//   - 第 1~2 级就地改写 role=tool 的内容，前一级产物就是后一级的输入（折叠完再清理，叠加是对的）；
//   - 第 3~4 级各自「重写整段历史」，所以它们都吃**同一份 base**（第 1~2 级的产物），
//     谁被采纳谁就是最终那份，**不把第 3 级的产物再喂给第 4 级**。
//
// 级联那两种重写的后果实测过：引擎在「已经压过一次」的数组上再压一遍，会把
// [上下文已压缩] 提醒块叠成两条、把 [原始需求] 顶到第 0 条，并且在预算很紧时把 head/tail
// 保护区算成空——最后交出去的四条全是 system，一条 user 都不剩（上游对这种请求直接 400
// "No user query found in messages."，而这正是本仓库既有测试钉过的形状）。
//
// 每一级的采纳条件都一样：**必须真的动了数据**、**压完不能比它自己的输入大**（wouldGrow 是这条路径
// 的定义性底线，与阈值无关），且**比当前冠军更小**（第 3、4 级互为备选时，贵那一级至少要更省才值得）。
// 不满足就丢掉这一级的结果、继续往上走，绝不停在原地把它交出去——那才是「压了等于没压」。
// 全部四级都没动手时 rep.Blocked 是最后跑过那一级给出的原因。
//
// rep.Stage 是最后被采纳的那一级，也是 messages_compactions.last_stage 的唯一出处（lastStageOf）。
func (r *ladderRun) run() *buildmessage.Report {
	// 固定段只算一次：各级之后它都不变（工具与系统提示永不进压缩），所以历史预算是个常数。
	r.fixedEst = buildmessage.EstimateRequestTokens(r.in.load(nil))

	base := *r.in.Messages
	estBase := r.estOf(base)
	// 判据比纯估算多出来的那一份就是锚点增量。它必须是**本轮一个常数**：estOf 加的也是这一个
	// （Anchor/AnchorBase 整轮不变），所以各级前后比对判据时用它、换算历史预算时也用它，
	// 两处各算各的就会让「达标」与「预算」再次分家。
	r.anchorDelta = maxInt(0, estBase-buildmessage.EstimateRequestTokens(r.in.load(base)))
	cur, estCur := base, estBase
	for _, lv := range ladderSteps {
		if !r.force && estCur <= gateOf(r.threshold, lv.line) {
			// 上一级已经把水位带回本级的线以下：阶梯到此为止。
			break
		}
		inMs, estIn := cur, estCur
		if lv.rewritesAll {
			inMs, estIn = base, estBase
		}
		next, estNext, adopted, blocked := r.applyLevel(lv.stage, inMs, estIn, estCur)
		if blocked != "" {
			r.rep.Blocked = blocked
		}
		if !adopted {
			continue
		}
		cur, estCur = next, estNext
		r.rep.Stage = lv.stage
		if !lv.rewritesAll {
			// 就地改写的这一级同时给引擎那两级换好基线：折叠 + 清理完的那一份才是「还剩下什么」，
			// 让引擎去重压没折叠过的原文等于把便宜两级的成果扔掉重来。
			base, estBase = next, estNext
		}
	}

	r.rep.EstAfter = buildmessage.EstimateRequestTokens(r.in.load(cur))
	r.rep.MessagesAfter = len(cur)
	if r.rep.Stage != "" {
		r.rep.Acted = true
		// Blocked 的口径是「未动手的原因」（见 Report.Blocked 的注释）：动手了就必须为空，
		// 否则第 1 级压成功、第 2 级白跑，面板会显示一个「没压」的原因。
		r.rep.Blocked = ""
		*r.in.Messages = cur
	}
	return r.lastRpt
}

// applyLevel 跑一级，返回（候选结果, 它的判据读数, 是否采纳, 未采纳的原因）。
//
// 单独拆出来是为了让「四级的采纳口径完全一致」这件事只有一处可以写错。
// estIn 是**这一级自己的输入**（第 3、4 级是 base，不是第 3 级的产物），estChampion 是当前
// 已采纳的那一份：前者判「这一级有没有把东西弄小」（弄大就是退化摘要，无论阈值都要报 would_grow），
// 后者判「这一级值不值得换掉现有结果」（贵的下一级至少要比便宜的现有结果更省才动手）。
func (r *ladderRun) applyLevel(stage string, inMs []model.ChatMessage, estIn, estChampion int) ([]model.ChatMessage, int, bool, string) {
	switch stage {
	case StageClipTool:
		out, hit := clipToolResults(inMs, r.params.clipMaxChars(), r.params.pruneOption().ProtectRecentTurns)
		if hit == 0 {
			return inMs, estIn, false, ""
		}
		// 计数只在**采纳后**才落：被 wouldGrow 退回的那一份结果没有进最终消息，
		// 提前记上会让播报说「折叠了 5 条」而实际一条都没省。
		next, estNext, adopted, blocked := r.finish(out, inMs, estIn, estChampion, stage)
		if adopted {
			r.rep.Clipped = hit
		}
		return next, estNext, adopted, blocked
	case StagePruneTool:
		out, pr := PruneToolOutputs(inMs, r.params.pruneOption())
		if !pr.Done {
			return inMs, estIn, false, ""
		}
		next, estNext, adopted, blocked := r.finish(out, inMs, estIn, estChampion, stage)
		if adopted {
			r.rep.Pruned = pr.Pruned
		}
		return next, estNext, adopted, blocked
	case StageDropMid:
		d, ok := r.build.(middleDropper)
		if !ok {
			return inMs, estIn, false, ""
		}
		budget := historyBudget(r.threshold, r.fixedEst, r.anchorDelta)
		if budget <= 0 {
			// 固定段 + 锚点增量本身就撑满阈值：中段再怎么丢也进不去。让第 4 级去试（它压的是固定段之外的一切）。
			return inMs, estIn, false, BlockedNothingToCompact
		}
		req := ContextRequest(r.effCfg, r.in.Model, r.in.SystemPrompt, inMs, nil)
		req.TokenBudget = budget
		req.CharBudget = 0
		req.CompactMode = buildmessage.CompactModeHeadTail
		out, rpt := d.dropMid(inMs, req, &buildmessage.Report{})
		return r.finishEngine(out, rpt, inMs, estIn, estChampion, stage)
	case StageSummarizeAll:
		// 摘要器已由 CompactPass 包上 countingSummarizer：四级里只有这一级会调它，
		// 所以 SummaryCallCount 就是「这一轮真烧了几次 LLM」，节点上那个「调LLM」标记才没说谎。
		req := ContextRequest(r.effCfg, r.in.Model, r.in.SystemPrompt, inMs, r.in.Summarizer)
		// 目标水位是**阈值减去锚点增量再减去固定段**而不是配置的整份预算：压完之后整份请求
		// 的判据读数（纯估算 + 锚点增量）要落回阈值以下。
		// 拿整份预算当目标是「每轮白烧一次摘要调用」的成因——压完的 history 加上永不压缩的
		// 工具声明仍然超线，下一轮判据又成立，于是每一轮都重压一次。
		// 工具声明按裁定不进压缩，所以这里若算出非正数就维持 ContextRequest 的默认预算——
		// 造一个「历史预算 0」的形状只会把整段历史清空，而超线的根因（固定段）一点没动。
		if budget := historyBudget(r.threshold, r.fixedEst, r.anchorDelta); budget > 0 {
			req.TokenBudget = budget
		}
		msgs, rpt, err := r.build.BuildContext(req)
		if err != nil || len(msgs) == 0 {
			return inMs, estIn, false, BlockedBuildFailed
		}
		return r.finishEngine(msgs, rpt, inMs, estIn, estChampion, stage)
	}
	return inMs, estIn, false, ""
}

// finishEngine 收尾引擎那两级（第 3、4 级）共用的前置检查：条数没减少且没有截断标记 = 白跑。
//
// 这一条只适用于引擎那两级：第 1、2 级按设计就不删消息（只改 role=tool 的内容），
// 拿同一个条件去卡它们会永远判成「白跑」。
func (r *ladderRun) finishEngine(out []model.ChatMessage, rpt *buildmessage.Report, inMs []model.ChatMessage, estIn, estChampion int, stage string) ([]model.ChatMessage, int, bool, string) {
	if len(out) >= len(inMs) && (rpt == nil || !rpt.Truncated) {
		return inMs, estIn, false, BlockedNothingToCompact
	}
	next, estNext, adopted, blocked := r.finish(out, inMs, estIn, estChampion, stage)
	if adopted && rpt != nil {
		// 诊断报告只跟**被采纳**那一级：它描述的就是最终提交出去的那份消息怎么来的。
		// 记在被回滚的那一级上，日志会拿着「丢弃 12 条」的明细解释一份一条没丢的结果。
		r.lastRpt = rpt
		// 覆盖写而不是累加：第 3、4 级吃的是同一份 base、互为备选，最终只有被采纳那一级真的生效。
		// 累加会把同一段被丢掉的中段数两遍（先按第 3 级数一次，再按第 4 级数一次）。
		r.rep.Dropped = rpt.Dropped
		r.rep.Compacted = rpt.Compacted
		r.rep.Shrunk = rpt.ToolResultsShrunk
		r.rep.SummaryChars = rpt.SummaryChars
	}
	return next, estNext, adopted, blocked
}

// finish 每级共用的两道检查：压完不得比自己的输入大（定义性底线），也不得比现有冠军大（白烧）。
//
// 后者不写 blocked：那不是「这一级失败了」，是「这一级不值」（现有冠军已经更好），
// 写成 would_grow 会让面板把一次成功的压缩解释成一次回滚。
func (r *ladderRun) finish(out []model.ChatMessage, inMs []model.ChatMessage, estIn, estChampion int, stage string) ([]model.ChatMessage, int, bool, string) {
	estNext := r.estOf(out)
	if wouldGrow(estIn, estNext) {
		r.in.event("context_compact_skipped",
			"round", r.in.Round, "stage", stage, "reason", BlockedWouldGrow,
			"estTokensBefore", estIn, "estTokensAfter", estNext)
		// 被回滚那一份的大小单独记（见 Report.WouldBeAfter）：EstAfter 的口径是「真的发出去那份」，
		// 回滚时发出去的就是原样，两个数挤在一个字段里就必然有一个是假的。
		r.rep.WouldBeAfter = estNext
		return inMs, estIn, false, BlockedWouldGrow
	}
	if wouldGrow(estChampion, estNext) {
		// 不比现有冠军更省 = 这一级白跑（第 3 级已经把水位带回更多时，第 4 级不该拿一次模型调用顶掉它）。
		// 不写 blocked：这不是「这一级失败了」，而是「这一级不值」，
		// 报成 would_grow 会让面板把一次成功的压缩解释成一次回滚。
		return inMs, estIn, false, ""
	}
	return out, estNext, true, ""
}
