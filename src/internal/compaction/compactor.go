package compaction

import (
	"unicode/utf8"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
)

// Compactor 压缩引擎接口（provider 无关，对齐 grok-build xai-grok-compaction 的独立 crate 思路）。
//
// 职责：对「不含系统提示的对话历史」做有损但语义安全的压缩——
//   - Head 保护：开头若干条永远原样保留。
//   - Tail 保护：按预算从最新往前保留最近窗口原样。
//   - 工具组原子：任何裁剪绝不把 assistant 的 tool_calls 与对应 tool 结果拆散（OpenAI 400）。
//   - 工具结果瘦身/去重、可再摘要链、预算兜底丢弃。
//
// 预算单位：TokenBudget>0 时以 token 估算（对齐 grok-build/hermes 的 token 预算语义），
// 否则回退 CharBudget 字符预算（向后兼容）。token 估算经可插拔 TokenEstimator（默认 len/4 启发式）。
//
// 与 MessageBuilder 解耦：压缩是「重」操作，仅在 BuildContext 调用一次；可被工厂替换为别的实现。
type Compactor interface {
	// Compact 压缩对话历史（不含系统提示），返回压缩后的对话消息与诊断。
	Compact(history []model.ChatMessage, req buildmessage.Request) ([]model.ChatMessage, *buildmessage.Report)
}

// DefaultCompactor 默认压缩引擎（从 memory.BuildDetailed 移植为独立、provider 无关实现，
// 并补齐 grok-build 最优压缩的两块：token 预算 + 可再摘要链）。
type DefaultCompactor struct {
	tokenEstimator func(string) int
}

// NewDefaultCompactor 构造默认压缩引擎。可选传入 token 估算器（缺省用 len/4 启发式）。
func NewDefaultCompactor(est ...func(string) int) *DefaultCompactor {
	e := buildmessage.EstimateTokens
	if len(est) > 0 && est[0] != nil {
		e = est[0]
	}
	return &DefaultCompactor{tokenEstimator: e}
}

const (
	defaultCharBudget        = 48_000
	defaultToolResultMaxChar = 4_000
	// fullReplace 工作窗口（对齐 grok-build code_compaction 的 recent_messages）：
	// 整段历史摘要为单条后，额外原样保留「从最后一条 user 起的整个当前轮」——即最近一轮的
	// assistant/tool 结果。grok-build 实证：仅保留尾部 user 查询会让模型丢失「刚创建了哪些文件/
	// 做到哪一步」，从摘要重启后重做同一工作（如重复写同一 solar-system.html）；保留当前轮则可无缝续干。
	// 为防止当前轮本身就撑爆预算（长轮 = 海量工具结果），再按整体规模的百分比给窗口封顶（超出丢最旧、留最新）。
	defaultFullReplaceTailBudgetPct = 0.5
	// recentWorkTailFirstUserRescueTokens 首条 user 的补回上限（token）。
	//
	// 只在「首条 user 足够短」时补回：它是任务说明（短小但关键），
	// 若它本身是一篇长文，补回会挤掉整个工作窗口，那就得不偿失——此时交给摘要与 [原始需求] 块。
	recentWorkTailFirstUserRescueTokens = 2000
)

// Compact 实现 Compactor：按模式分流。
//
//   - buildmessage.CompactModeFullReplace（默认，对齐 grok-build）：摘要器可用时把整段对话一次性 LLM 摘要为单条、
//     替换全部历史；摘要器不可用则退化为 head/tail 结构压缩（fullReplace 内部自动 fallback）。
//   - buildmessage.CompactModeHeadTail / 其他：保留 head/tail 原样、仅摘要中段（旧结构算法）。
func (c *DefaultCompactor) Compact(history []model.ChatMessage, req buildmessage.Request) ([]model.ChatMessage, *buildmessage.Report) {
	// 1) 过滤空与 NOTICE
	src := filterCompactable(history)
	n := len(src)
	r := &buildmessage.Report{}
	if n == 0 {
		r.Kept = 0
		r.EstimatedChars = 0
		return src, r
	}

	// 预算：token 模式（TokenBudget>0）vs 字符模式（回退 CharBudget）
	tokenMode := req.TokenBudget > 0
	budget := req.TokenBudget
	if !tokenMode {
		budget = req.CharBudget
		if budget <= 0 {
			budget = defaultCharBudget
		}
	}
	size := c.sizeList

	// 远在预算内：原样返回，无需压缩（两种模式一致）。
	if size(src) <= budget {
		r.Kept = n
		r.EstimatedChars = size(src)
		return src, r
	}

	if req.CompactMode == buildmessage.CompactModeFullReplace && req.Summarizer != nil {
		return c.fullReplace(src, req, r)
	}
	return c.structuralCompact(src, req, budget, r)
}

// filterCompactable 进压缩引擎前的第一段过滤：空 role 与 NOTICE 消息。
//
// NOTICE 是给用户看的播报，从不进模型上下文，所以压缩不该为它腾地方、也不该把它摘要进历史。
// 单独成函数是因为阶梯的第 3 级（dropMid）要绕过 Compact 的模式分流直接走结构压缩，
// 那段前置过滤必须有一个出处——两处各写一遍，漏掉一处就会把播报消息摘要进模型输入。
func filterCompactable(history []model.ChatMessage) []model.ChatMessage {
	src := make([]model.ChatMessage, 0, len(history))
	for _, m := range history {
		if m.Role == "" || m.Role == model.RoleNotice {
			continue
		}
		src = append(src, m)
	}
	return src
}

// resolveBudget 解析压缩预算：TokenBudget>0 用 token，否则回退 CharBudget，再回退默认字符预算。
//
// 它曾经多返回一个 tokenMode，唯一用途是喂给 sizer 那个「按模式选单位」的闭包——而那个闭包
// 两个分支算的是同一个数（尺寸口径早就统一在 sizeOfMessage 一处）。既然模式不影响任何计算，
// 就不该留在签名里当诱饵（评审 D-33）。
func resolveBudget(req buildmessage.Request) int {
	if req.TokenBudget > 0 {
		return req.TokenBudget
	}
	if req.CharBudget > 0 {
		return req.CharBudget
	}
	return defaultCharBudget
}

// fullReplace 整段对话一次性摘要（对齐 grok-build FullReplace）：
// 先经 fit ladder 把整段对话裁到摘要器输入预算内（避免长对话撑爆摘要 prompt），再 LLM 摘要为单条，
// 替换全部历史。任何失败（摘要器 nil / 返回空 / 退化）一律退化为 head/tail 结构压缩，绝不丢消息。
func (c *DefaultCompactor) fullReplace(src []model.ChatMessage, req buildmessage.Request, r *buildmessage.Report) ([]model.ChatMessage, *buildmessage.Report) {
	n := len(src)
	budget := req.SummarizerInputBudget
	if budget <= 0 {
		budget = defaultSummarizerBudget(req)
	}
	// D-29：确定性块一律不进摘要器。它们由本次压缩末尾的 attach* / renderConstraintPatch 原样重建，
	// 喂进去只会让模型把「必须遵守」的原句改写成一句转述——而「块即存储」的约定会在下一次
	// 压缩时把那句转述当作数据读回来，改写一次就永久失真。
	// 摘要块是例外：fullReplace 只产出一条摘要，旧摘要必须回喂，否则它承载的内容直接消失。
	feedSrc, _, carriedPatch := splitBlocks(src, false)
	// P2-2 审计：记录 fit ladder 实际裁掉了多少 token（0 表示未裁剪）。
	sizeBeforeFit := c.sizeList(feedSrc)
	fitted := c.fitForSummarizer(feedSrc, budget)
	if r != nil {
		if trimmed := sizeBeforeFit - c.sizeList(fitted); trimmed > 0 {
			r.SummaryInputTrimmed = trimmed
		}
	}
	if len(fitted) == 0 {
		return c.structuralCompact(src, req, resolveBudget(req), r)
	}
	var patchLines []string
	summary := req.Summarizer.Summarize(fitted)
	if summary != "" && r != nil {
		r.SummaryChars = len(summary)
	}
	// P0-3：摘要验收闸门。摘要把「不要修改 X」压成「可调整 X」这类事故无法靠提示词 100% 杜绝，
	// 故在**事后再做一次确定性校验**；留不住关键约束就重试一次，仍不足则补确定性原句块。
	if summary != "" {
		summary, patchLines = c.guardSummary(fitted, summary, req, r)
	}
	if summary == "" {
		// 摘要失败/退化：退化为结构压缩（仍受预算约束，保底不丢消息）。
		return c.structuralCompact(src, req, resolveBudget(req), r)
	}
	// 保留尾部「工作窗口」：最近若干轮（含其 tool 结果）+ 当前 user 查询。
	// 仅留 user 查询会让模型丢失「刚创建了哪些文件/做到哪一步」，从摘要重启后重做同一工作
	//（重复写同一文件）。保留最近工作成果即可让模型接着干，而非另起炉灶。
	// D-29：窗口里混进的既有块先剔掉——它们下面统一重建，留着就是同一份内容出现两遍
	//（补块尤其致命：一份是被摘要过的转述、一份是原句，模型无法分辨该信谁）。
	kept := stripDeterministicBlocks(c.recentWorkTail(src, defaultFullReplaceTailBudgetPct))
	summaryMsg := model.SystemMessage(summaryPrefix + "\n" + summary)
	r.Compacted = n - (1 + len(kept))
	if r.Compacted < 0 {
		r.Compacted = 0
	}
	out := make([]model.ChatMessage, 0, 3+len(kept))
	out = append(out, summaryMsg)
	// P0-6(a)：提醒块紧随摘要（而非整个上下文的末尾）——末尾必须留给「最近的工作成果」，
	// 模型读到最新工具结果时注意力最强；把提醒塞到最后会挤掉这个位置。
	out = append(out, compactReminder())
	// 工作流「应用到当前会话」的指引：已在 splitBlocks 里从 feed 剔出，
	// 这里逐字搬回，别让 fullReplace 把 marker 摘要成一句转述（撤销会变成空操作）。
	out = attachExperienceGuidance(out, src, 2)
	// P0-3：验收仍不足时把缺失约束的**原句**贴回上下文（确定性补块）。
	// D-30：本轮新补在前、上一轮携带的在后，整句去重后封顶——原块已从 feed 与 kept 里剔除，
	// 这里是它唯一的出处，所以「约束活不过第二次压缩」和「块每轮长一截」两个缺陷在同一条上收口。
	out = append(out, renderConstraintPatch(mergeConstraintPatchLines(patchLines, carriedPatch))...)
	out = append(out, kept...)
	// 注入确定性「工作台账」：让模型在摘要后仍看得到本会话已产出的文件，
	// 避免失忆后把整个交付物从头重做（对齐 grok-build「不重复做同一任务」的根因修复）。
	// P0-5：原始需求独立成块硬保留——摘要器常把原始请求压成一句「用户要求做 X」而丢掉具体约束。
	out = c.attachUserQueries(out, src, r)
	out = c.attachWorkLedger(out, src, r)
	// P0-4：注入确定性「任务进度」快照。TODO 是确定性进度，压缩后模型看到它才知道
	// 「已完成 7/10，下一步是第 8 项」，否则只能从模糊摘要重推计划、重做已完成步骤。
	out = c.attachTodoSnapshot(out, src, r)
	r.Kept = len(out)
	r.EstimatedChars = c.sizeList(out)
	r.Truncated = true
	return out, r
}

// guardSummary 摘要 must-keep 验收（P0-3 事后防线）。
//
// 流程：verifySummary → Pass 则原样放行；不通过则把缺失 token 明列进补充指令**重试一次**；
// 重试仍不足则用确定性的「原句补块」兜底（不再无限重试——摘要是纯成本，补块既便宜又 100% 保真）。
//
// 返回 (最终摘要, 需要贴进补块的原句)。req.SummaryMinKeepRate <= 0 时整体关闭（零开销）。
// 返回的是**句子而不是整条消息**（D-30）：句子才谈得上跨压缩去重与封顶，
// 一整块文本做不到——上一轮的块只能整份留着，于是每轮加一截。
func (c *DefaultCompactor) guardSummary(fitted []model.ChatMessage, summary string, req buildmessage.Request, r *buildmessage.Report) (string, []string) {
	if req.Summarizer == nil || req.SummaryMinKeepRate <= 0 {
		return summary, nil
	}
	v := verifySummary(fitted, summary, req.SummaryMinKeepRate)
	if r != nil {
		r.MustKeepRate = v.Rate
		r.MustKeepMissing = len(v.Missing)
	}
	if v.Pass {
		return summary, nil
	}
	// 重试一次：把缺失 token 明列为「必须逐字保留」的补充指令。
	if r != nil {
		r.MustKeepRetried = true
	}
	retry := append(append([]model.ChatMessage(nil), fitted...), model.SystemMessage(mustKeepSupplement(v.Missing)))
	if s2 := req.Summarizer.Summarize(retry); s2 != "" {
		v2 := verifySummary(fitted, s2, req.SummaryMinKeepRate)
		if r != nil {
			r.MustKeepRate = v2.Rate
			r.MustKeepMissing = len(v2.Missing)
		}
		if v2.Pass {
			return s2, nil
		}
		v = v2
		summary = s2
	}
	// 仍不足：确定性补块（贴原句，绝不改写）。
	lines := constraintPatchLines(v.Missing, fitted)
	if len(lines) == 0 {
		return summary, nil
	}
	if r != nil {
		r.MustKeepPatched = true
	}
	return summary, lines
}

// 从最后一条 user 消息起到末尾的整段（含该 user 及其后所有 assistant/tool 结果）原样保留。
//
// 语义来源：grok-build 的 FullReplace 把更早的历史摘要成单条，但把「最后一条真实用户查询之后」的
// 消息原样保留（assemble.rs:37 "retained verbatim from after the last real user turn"）。这样模型
// 永远看得到「刚创建了哪些文件 / 做到哪一步」，从摘要续跑而非重做同一工作（重复写同一文件）。
//
// 安全护栏：若当前轮本身已接近整体预算（长轮 = 海量工具结果），按整体规模的 budgetPct 封顶——
// 超出时从最旧一端丢弃、保留最新部分，但至少留最后一条 user 查询（聊天模板要求上下文中存在 user，
// 否则模型端 400 "No user query found"）。
func (c *DefaultCompactor) recentWorkTail(src []model.ChatMessage, budgetPct float64) []model.ChatMessage {
	if len(src) == 0 {
		return nil
	}
	// 定位最后一条 user 消息：窗口从它开始（覆盖整个当前轮）。无 user 时退回末尾单条。
	lastUser := -1
	for i := len(src) - 1; i >= 0; i-- {
		if src[i].Role == model.RoleUser {
			lastUser = i
			break
		}
	}
	start := 0
	if lastUser >= 0 {
		start = lastUser
	}
	tail := append([]model.ChatMessage(nil), src[start:]...)

	// 预算封顶：当前轮超过整体规模 budgetPct 时，丢弃最旧部分、保留最新。
	total := c.sizeList(src)
	budget := int(float64(total) * budgetPct)
	if budget <= 0 {
		budget = 1 << 40
	}
	if c.sizeList(tail) > budget {
		// 先逆序收集、再一次成序写出：`out = append([]model.ChatMessage{x}, out...)` 每轮重建整个
		// 切片，工作窗口大时（单轮几千条工具结果）这是二次方的拷贝，而它就在每次全量摘要的必经路上。
		rev := make([]model.ChatMessage, 0, len(tail))
		acc := 0
		for i := len(tail) - 1; i >= 0; i-- {
			sz := c.sizeOfMessage(tail[i])
			if acc > 0 && acc+sz > budget {
				break
			}
			acc += sz
			rev = append(rev, tail[i])
		}
		out := make([]model.ChatMessage, len(rev))
		for i, m := range rev {
			out[len(rev)-1-i] = m
		}
		tail = out
	}

	// P0-5：保住首条 user（单轮长任务的唯一任务说明）。
	//
	// 单轮长任务里 lastUser=0 → start=0 → tail 覆盖全部历史，随后被 budgetPct 封顶
	// 从最旧一端裁掉——而最旧的正是首条 user。对这类任务而言它就是唯一的需求说明，
	// 丢掉后模型只能从摘要里猜任务目标，于是重推计划、重做已完成步骤。
	// 首条 user 通常很短（< 1k token），补回的代价相对收益可忽略。
	if fu := indexOfFirstUser(src); fu >= 0 && !containsSameUser(tail, src[fu]) {
		if c.sizeOfMessage(src[fu]) <= recentWorkTailFirstUserRescueTokens {
			tail = append([]model.ChatMessage{src[fu]}, tail...)
		}
	}

	// 兜底保证含 user 角色（极端情形：窗口内恰好无 user，如起始就是 tool 结果）。
	if len(tail) == 0 {
		tail = []model.ChatMessage{src[len(src)-1]}
	}
	hasUser := false
	for _, m := range tail {
		if m.Role == model.RoleUser {
			hasUser = true
			break
		}
	}
	if !hasUser {
		for j := len(src) - 1; j >= 0; j-- {
			if src[j].Role == model.RoleUser {
				tail = append([]model.ChatMessage{src[j]}, tail...)
				break
			}
		}
	}
	return tail
}

// defaultSummarizerBudget 自动推导摘要器输入预算（token）：模型上下文窗口 − 摘要输出上限 − 预留，
// 并夹在 [8000, 120000] 安全区间（对齐 grok-build summarizer_input_budget 思想）。
func defaultSummarizerBudget(req buildmessage.Request) int {
	auto := req.TokenBudget
	if auto <= 0 {
		auto = req.CharBudget
	}
	if auto <= 0 {
		auto = defaultCharBudget
	}
	auto = auto - 2000 - 2048
	if auto < 8000 {
		auto = 8000
	}
	if auto > 120_000 {
		auto = 120_000
	}
	return auto
}

// fitForSummarizer 在喂给 LLM 摘要前，把整段对话裁到 budget（token）以内（对齐 grok-build fit ladder）。
// 有序四段梯子（前一段不足则进入下一段）：
//  0. 原样：size <= budget 直接返回；
//  1. 丢旧：从最旧（开头）逐条丢弃，直到 budget 内（snap 过孤儿 tool 结果，不切 tool 组）；
//  2. 截工具：仍超则把超长工具结果压进 budget/4（按工具语义保头或保头+保尾）；
//  3. 紧急：仍超（单条巨型消息）则逐条压进 budget，正文 / 推理链 / 工具调用参数三路都缩。
//
// budget 全程是 **token**（`sizeList` 走 token 估算器，`defaultSummarizerBudget` 也是 token）。
// 历史上的写法把 token 数直接当字节上限用（`m.Content[:budget]`），中文偏小 3 倍、ASCII 偏小 4 倍；
// 现在统一经 clipToTokenBudget 换算（评审 D-14）。
//
// 不变量：返回的拟合片段永不为空（梯子清空时回退到最新一条，避免把空内容喂给摘要器产生幻觉）。
func (c *DefaultCompactor) fitForSummarizer(hist []model.ChatMessage, budget int) []model.ChatMessage {
	if budget <= 0 || len(hist) == 0 {
		return hist
	}
	total := c.sizeList(hist)
	if total <= budget {
		return hist
	}
	// 段 1：倒序递减一次求出 start（O(n)）。
	// 旧实现是 `for start < len(hist) && c.sizeList(hist[start:]) > budget { start++ }`——
	// 循环体内每次都全量重算 sizeList，千条消息级会话是 O(n²) 卡顿源（G8）。
	// 改为：先算一次 total，再从头逐条扣除，等价但线性。
	start := 0
	acc := total
	for start < len(hist)-1 && acc > budget {
		acc -= c.sizeOfMessage(hist[start])
		start++
	}
	// snap 过孤儿 tool 结果（assistant 已被丢弃，其 tool 结果不应单独留下）。
	for start < len(hist) && hist[start].Role == model.RoleTool {
		start++
	}
	fitted := append([]model.ChatMessage(nil), hist[start:]...)

	// P1-3：强制保留原始用户请求。
	// 段 1「丢最旧」砍掉的第一条往往就是原始 user 请求——对单轮长任务而言它就是唯一的任务说明。
	// 丢掉后摘要器无从知晓任务目标，产出必然是「无目标的流水账」，模型据此重推计划、
	// 重做已完成步骤（这正是「压缩后重复执行」的一环）。原始请求通常很短，代价极小而收益关键。
	// 守卫 firstUser < start 保证不会与 fitted 中已有的消息重复。
	if start > 0 {
		if fu := indexOfFirstUser(hist); fu >= 0 && fu < start {
			fitted = append([]model.ChatMessage{hist[fu]}, fitted...)
		}
	}
	if len(fitted) == 0 {
		fitted = append([]model.ChatMessage(nil), hist[len(hist)-1])
	}
	if c.sizeList(fitted) <= budget {
		return fitted
	}
	// 段 2：截超长工具结果（预算单位是 token，见 clipToTokenBudget 的换算）。
	fitted = truncateOversizedToolResults(fitted, budget/4)
	if c.sizeList(fitted) <= budget {
		return fitted
	}
	// 段 3（紧急）：硬缩最旧一条内容。
	fitted = c.emergencyShrink(fitted, budget)
	if len(fitted) == 0 {
		fitted = append([]model.ChatMessage(nil), hist[len(hist)-1])
	}
	return fitted
}

// clipFloorChars 折半收敛的下界：再小就只剩截断说明本身，裁不出可读内容。
const clipFloorChars = 200

// clipToTokenBudget 把一段文本压进 maxTokens 的 token 预算，裁剪形态沿用全项目唯一口径
// （buildmessage.TruncateToolOutput：代码类保头、日志类保头+保尾）。
//
// 为什么要折半迭代而不是一次换算：token→字符没有精确的反函数——ASCII≈4 字/token、
// 汉字≈1 字/token，同一个 token 数对应的字符数差 4 倍。先按宽松档给上限、再用真实估算收敛，
// 与 recall_context_tool 的 fitBudget 同一手法；两处各写一套就是两个口径（D-14 的成因）。
func clipToTokenBudget(s string, maxTokens int, mode buildmessage.TruncateMode) string {
	if maxTokens <= 0 || s == "" {
		return s
	}
	limit := len([]rune(s))
	for limit > clipFloorChars && buildmessage.EstimateTokens(buildmessage.TruncateToolOutput(s, limit, mode, 60)) > maxTokens {
		limit /= 2
	}
	return buildmessage.TruncateToolOutput(s, limit, mode, 60)
}

// truncateOversizedToolResults 把超过 maxTokens 的单个工具结果压进预算。
//
// 刻意不自己掐头（此前的写法）：截断口径全项目只有一份，理由写在 buildmessage/truncate.go
// 文件头——终端与构建日志的**失败原因在尾部**，纯头部截断会让模型永远看不到它为什么失败。
// 压缩器把这一步自己做一遍，等于把那个已根治的失效模式从「摘要器输入」这条路重新漏回来：
// 错误尾部被裁掉 ⇒ 摘要里没有「这条命令会失败」⇒ 模型按摘要重跑同一条命令。
// 现在按工具名分形态：read_file 保头，run_terminal_cmd 保头 + 保尾。
func truncateOversizedToolResults(ms []model.ChatMessage, maxTokens int) []model.ChatMessage {
	out := make([]model.ChatMessage, len(ms))
	for i, m := range ms {
		out[i] = m
		if m.Role != model.RoleTool || buildmessage.EstimateTokens(m.Content) <= maxTokens {
			continue
		}
		out[i].Content = clipToTokenBudget(m.Content, maxTokens, buildmessage.ToolTruncateMode(m.Name))
	}
	return out
}

// emergencyShrink 硬缩最旧一条消息的正文 / 推理链 / 工具调用参数到预算内（仅作最后兜底）。
//
// 「工具调用参数」这一路此前只写在注释里、代码没有做（评审 D-20）：一条 assistant 的 write_file
// 调用可以把整份文件正文塞在 arguments 里（实测事故里是 38 KB），而它的 Content 是空的。
// 段 2 只认 role=tool、旧的段 3 只改 Content/Reasoning，于是这种消息**两级都裁不动**，
// fitForSummarizer 交回一份仍然超预算的片段——函数名里的「兜底」在最需要它的那一种输入上失效。
//
// 写时复制：这一段在旧实现里就地改调用方给的切片，现在不必赌上游一定交过一份拷贝。
func (c *DefaultCompactor) emergencyShrink(ms []model.ChatMessage, maxTokens int) []model.ChatMessage {
	if maxTokens <= 0 {
		return ms
	}
	out := make([]model.ChatMessage, len(ms))
	copy(out, ms)
	for i := range out {
		m := out[i]
		// 最多三轮：缩正文会给推理链腾出额度，反之亦然。一次到位要预先算清三者怎么分，
		// 不如让每轮都按「此刻的余额」重算，第三轮还缩不进就是到了 clipFloorChars 的下界。
		for pass := 0; pass < 3 && c.sizeOfMessage(m) > maxTokens; pass++ {
			m = c.shrinkOneMessage(m, maxTokens)
		}
		out[i] = m
		if c.sizeOfMessage(out[i]) <= maxTokens {
			return out
		}
	}
	return out
}

// shrinkOneMessage 把单条消息的三个载荷各压进「整条留在预算内」所允许的额度。
//
// 额度是**减掉另外两个载荷之后的余额**，不是整份预算：三条各按整份预算缩一遍，合起来仍然超线。
// 旧的段 3 正是这个形状（一次只改一个载荷，改完就直接交回），所以它对巨型 write_file 无效。
func (c *DefaultCompactor) shrinkOneMessage(m model.ChatMessage, maxTokens int) model.ChatMessage {
	// 正文 / 推理链：各自按「整条减去本载荷」之后的余额缩。
	roomOf := func(total, carrier int) int { return maxTokens - (total - carrier) }
	if t := c.est(m.Content); t > 0 {
		if room := roomOf(c.sizeOfMessage(m), t); t > room {
			m.Content = clipToTokenBudget(m.Content, max(1, room), buildmessage.ToolTruncateMode(m.Name))
		}
	}
	if t := c.est(m.Reasoning); t > 0 {
		if room := roomOf(c.sizeOfMessage(m), t); t > room {
			// 推理链不是工具输出，没有「尾部是结果」的语义，按默认形态保头 + 保尾即可。
			m.Reasoning = clipToTokenBudget(m.Reasoning, max(1, room), buildmessage.TruncateMiddle)
		}
	}
	// 工具调用参数：逐条算余额（前一条缩过之后，后一条的额度会变大），所以走同一个 roomOf。
	for j := range m.ToolCalls {
		// 写时复制：绝不改调用方那份底层数组里的 ToolCall。
		calls := append([]model.ToolCall(nil), m.ToolCalls...)
		t := c.est(calls[j].Arguments)
		room := roomOf(c.sizeOfMessage(m), t)
		if t > 0 && t > room {
			calls[j].Arguments = clipToTokenBudget(calls[j].Arguments, max(1, room), buildmessage.TruncateHead)
			m.ToolCalls = calls
		}
	}
	return m
}

// est 一段文本的 token 估算——与 sizeOfMessage 用**同一个**估算器。
// 两处口径不同就会算出两个余额，段 3 的「压进预算」随即失真。
func (c *DefaultCompactor) est(s string) int {
	if c.tokenEstimator != nil {
		return c.tokenEstimator(s)
	}
	return buildmessage.EstimateTokens(s)
}

// containsSameUser 判断 tail 中是否已含同内容的 user 消息（避免 P0-5 补回时重复叠加）。
// 按「角色 + 正文」判等——消息是值类型且可能被拷贝，不能用指针比较。
func containsSameUser(tail []model.ChatMessage, m model.ChatMessage) bool {
	for _, x := range tail {
		if x.Role == model.RoleUser && x.Content == m.Content {
			return true
		}
	}
	return false
}

// indexOfFirstUser 返回首条 user 消息的下标（无则 -1）。
// 供 fitForSummarizer 在「丢最旧」后把原始请求补回拟合片段头部（P1-3）。
func indexOfFirstUser(ms []model.ChatMessage) int {
	for i, m := range ms {
		if m.Role == model.RoleUser {
			return i
		}
	}
	return -1
}

// sizeList 消息列表尺寸（token 估算，与压缩器口径一致）。
func (c *DefaultCompactor) sizeList(ms []model.ChatMessage) int {
	s := 0
	for _, m := range ms {
		s += c.sizeOfMessage(m)
	}
	return s
}

// ------------------------------------------------------------ 结构压缩（head/tail/middle）

// structuralCompact 保留 head/tail 原样、仅摘要中段（旧结构算法，亦作 fullReplace 失败时的 fallback）。
func (c *DefaultCompactor) structuralCompact(history []model.ChatMessage, req buildmessage.Request, budget int, r *buildmessage.Report) ([]model.ChatMessage, *buildmessage.Report) {
	src := history
	n := len(src)
	size := c.sizeList
	if budget <= 0 {
		budget = defaultCharBudget
	}

	hp := clampHeadProtect(req.HeadProtect, n)
	tailBudget := req.TailRatio * budget / 100
	if tailBudget < 0 {
		tailBudget = 0
	}

	// 2) head 区 [0, headEnd)
	headEnd := minInt(hp, n)

	// 3) 从最新往回累计 tail 区 [tailStart, n)
	tailStart := n
	acc := 0
	for i := n - 1; i >= headEnd; i-- {
		sz := c.sizeOfMessage(src[i])
		if acc > 0 && tailBudget > 0 && acc+sz > tailBudget {
			break
		}
		acc += sz
		tailStart = i
	}
	// 安全边界：tail 不能从孤儿 tool 结果开始 → 回退到其 assistant opener
	for tailStart < n && src[tailStart].Role == model.RoleTool {
		tailStart++
	}
	if tailStart < headEnd {
		tailStart = headEnd // 中段为空
	}

	// 4) head 末尾若落在 tool 结果上 → 向前并入其 opener（避免切到 tool 组）
	for headEnd < tailStart && src[headEnd].Role == model.RoleTool {
		headEnd++
	}

	// 5) 中段处理：工具结果瘦身 + 去重 + 可再摘要链
	middle := append([]model.ChatMessage(nil), src[headEnd:tailStart]...)

	// D-36：head 区也要走同一套拆分。注入块插在 head 之后（attach* 的 pos），于是下一轮只要
	// HeadProtect ≥ 2，它们就落进 head 区——而 head 原本不过 splitBlocks，两处都会漏：
	//   · 旧摘要卡在那里，keepPriorSummaries 数不到它，[历史摘要] 条数会越过 D-31 的上限；
	//   · 补块卡在那里，本轮 carriedPatch 抽不到它，重建出来的块与 head 里那份并存（同一约束两遍）。
	// fullReplace 从一开始就拆整段 src（splitBlocks(src,false)），这里补齐两条路径的对称性。
	head, headPrior, headPatch := splitBlocks(append([]model.ChatMessage(nil), src[0:headEnd]...), true)
	feed, prior, carriedPatch := splitBlocks(middle, true)
	// head 里的内容必然比中段的更旧：摘要按「旧在前」并到 prior 前面；补块按「本轮新补在前」
	// 的既有约定排在携带句之后（mergeConstraintPatchLines 会再去一次重）。
	prior = append(headPrior, prior...)
	carriedPatch = append(carriedPatch, headPatch...)
	if req.ToolResultMax > 0 {
		shrinkToolResults(feed, req.ToolResultMax, r)
	}

	var summaryMsg []model.ChatMessage
	// reminderAdded 提醒块是否已随摘要一起挂上（无摘要时需另行插入）。
	reminderAdded := false
	if req.Summarizer != nil && len(feed) >= 1 {
		// D-31：旧摘要只原样保留最近 summaryPriorKeepMax 轮，更早的**降级回喂**进本轮摘要。
		// 「原样保留」本身没有上界——每压一次就往同一个块里多抄一段，块自己就成了
		// 上下文里最大的常驻项。降级而不是删除：更早的内容仍在，只是从逐字变成被凝练。
		keep, foldOlder := keepPriorSummaries(prior)
		summFeed := feed
		if len(foldOlder) > 0 {
			summFeed = make([]model.ChatMessage, 0, len(feed)+len(foldOlder))
			for _, s := range foldOlder {
				summFeed = append(summFeed, model.SystemMessage(summaryPrefix+"\n"+s))
			}
			summFeed = append(summFeed, feed...)
		}
		// P3：仅把「原始中段 feed + 超额的老摘要」送摘要器，留下的旧摘要原样保留——
		// 避免「摘要的摘要」链式退化（摘要癌），且每次只凝练本轮新增内容，质量稳定。
		summary := req.Summarizer.Summarize(summFeed)
		var patchLines []string
		// P0-3：与 fullReplace 同构的验收闸门（两条路径会交替发生，防护必须对称）。
		if summary != "" {
			summary, patchLines = c.guardSummary(summFeed, summary, req, r)
		}
		if summary != "" {
			// 每轮摘要**各自成一条消息**（不再往同一个字符串后面追加）：
			// 拼接式保留既数不出「现在有几轮」，也无法按轮做上限——上限要的是可数的单位。
			for _, s := range keep {
				summaryMsg = append(summaryMsg, model.SystemMessage(summaryPrefix+"\n"+s))
			}
			summaryMsg = append(summaryMsg, model.SystemMessage(summaryPrefix+"\n"+summary))
			// P0-3 + D-30：缺失约束的原句贴回，并把上一轮携带的句子并进同一块（去重、封顶）。
			summaryMsg = append(summaryMsg, renderConstraintPatch(mergeConstraintPatchLines(patchLines, carriedPatch))...)
			// P0-6(a)：提醒块紧跟摘要，同样不占用「尾部最近工作成果」的位置。
			summaryMsg = append(summaryMsg, compactReminder())
			reminderAdded = true
			r.Compacted = len(middle)
			middle = []model.ChatMessage{} // 中段已被摘要折叠
		}
		// summary==""（摘要器未产出/失败）→ 不摘要，middle 保持原样（含 user/prior，assembly 照常使用）
	}

	// 6) 组装 head + 摘要 + 中段 + tail
	// head 已被拆分（D-36），其中抽出的块不再随 head 原样出现：摘要器这一轮没产出时，
	// 它们必须原样放回——否则「没被摘要」会悄悄变成「被删掉」。
	// 中段抽出的那些不需要放回：`middle` 本身在下面原样带上，块还在原处。
	if len(summaryMsg) == 0 && (len(headPrior) > 0 || len(headPatch) > 0) {
		for _, s := range headPrior {
			summaryMsg = append(summaryMsg, model.SystemMessage(summaryPrefix+"\n"+s))
		}
		summaryMsg = append(summaryMsg, renderConstraintPatch(headPatch)...)
	}
	tail := append([]model.ChatMessage(nil), src[tailStart:n]...)
	assembled := make([]model.ChatMessage, 0, len(head)+len(middle)+len(summaryMsg)+len(tail))
	assembled = append(assembled, head...)
	assembled = append(assembled, summaryMsg...)
	assembled = append(assembled, middle...)
	assembled = append(assembled, tail...)

	// 7) 预算兜底：仍超预算则从中段/最旧 tail 侧丢弃（tool 组原子；最新那条 user 永不丢，见 enforceBudget）
	assembled = enforceBudget(assembled, len(head)+len(summaryMsg), budget, size)
	// ⚠️ Dropped 的恒等式必须在**注入块之前**取快照：
	// 台账/进度/需求/提醒这些块是压缩新造出来的，不是「保留下来的历史」，
	// 把它们算进 base 会让 Dropped 变成 0，进而使 Truncated=false（压缩明明发生了却报没发生）。
	base := len(assembled)
	if r.Compacted > 0 {
		base = n - r.Compacted
	}
	r.Dropped = maxInt(0, n-base)
	truncated := r.Dropped > 0 || r.Compacted > 0 || r.ToolResultsShrunk > 0 || r.ToolResultsDeduped > 0

	// 注入块的位置：紧随 head + 摘要之后（保持「head 在最前」这一既有不变量）。
	// 退化场景（head 之外的内容已被预算兜底全部丢弃）下 pos 会越界到末尾，
	// 此时改插最前——否则注入块会顶掉「末条 = 最近工作成果」这个位置，
	// 而模型对末条消息的注意力最强，那正是防失忆最该留给工具结果的地方。
	pos := len(head) + len(summaryMsg)
	if pos >= len(assembled) {
		pos = 0
	}

	// P0-6(b)：回退路径也必须带 [原始需求] 独立块。两条压缩路径会交替发生
	// （摘要器冷却/失败时回退），只有一条带、另一条不带，就会在下一次回退时丢掉需求。
	// D-31 之后这个块是用户需求的**唯一**载体——曾经同时存在的「摘要文本内嵌 <user_queries>
	// 副本」已删（那份没有上界，每压一次长一截）；内嵌副本会被下一次摘要改写，独立块不会。
	assembled = c.attachUserQueriesAt(assembled, history, r, pos)
	// P0-6(a)：无摘要（摘要器不可用的纯丢弃路径）时补上一次性「重述计划」提醒——
	// 这条路径丢掉的是原文，比摘要更需要「先重述再动手」的提醒。
	if !reminderAdded && truncated {
		at := minInt(pos+1, len(assembled))
		assembled = insertAt(assembled, at, compactReminder())
	}
	// 注入确定性「工作台账」（同 fullReplace：跨压缩保留已产出文件，避免失忆重做整个交付物）。
	assembled = c.attachWorkLedger(assembled, history, r)
	// P0-4：任务进度快照（同 fullReplace 路径，两条压缩路径必须同构，否则回退路径会丢失进度防护）。
	assembled = c.attachTodoSnapshot(assembled, history, r)
	// 与 fullReplace 同构：回退路径也必须把经验指引原样带回来，否则两条路径交替发生时
	// 指引会在某一次回退里悄悄消失。
	assembled = attachExperienceGuidance(assembled, history, pos)

	r.Kept = len(assembled)
	r.EstimatedChars = size(assembled)
	r.Truncated = truncated
	return assembled, r
}

// insertAt 在下标 i 处插入一条消息（写时复制，不改动入参底层数组）。
func insertAt(ms []model.ChatMessage, i int, m model.ChatMessage) []model.ChatMessage {
	if i < 0 {
		i = 0
	}
	if i > len(ms) {
		i = len(ms)
	}
	out := make([]model.ChatMessage, 0, len(ms)+1)
	out = append(out, ms[:i]...)
	out = append(out, m)
	out = append(out, ms[i:]...)
	return out
}

// sizeOfMessage 单条消息尺寸：有自定义估算器时用它（含 tool 参数 + 推理链 + 固定开销），
// 否则用统一口径 buildmessage.EstimateMessageTokens。二者口径一致，仅估算器可替换（测试注入）。
func (c *DefaultCompactor) sizeOfMessage(m model.ChatMessage) int {
	if c.tokenEstimator != nil {
		s := c.tokenEstimator(m.Content) + c.tokenEstimator(m.Reasoning)
		for _, tc := range m.ToolCalls {
			s += c.tokenEstimator(tc.Arguments) + 32
		}
		return s
	}
	return buildmessage.EstimateMessageTokens(m)
}

func shrinkToolResults(middle []model.ChatMessage, maxChars int, r *buildmessage.Report) {
	// P4：去重由「全局 set」改为「仅与上一条工具结果比较」的近邻去重。
	// 全局去重在「不同意图但结果恰好相同」时会误删（如两次返回同一文件全文），近邻去重只合并连续重复，
	// 更贴合真实场景（同一次轮询连续返回相同数据），不会误伤跨段的不同结果。
	var prevKey string
	have := false
	for i := range middle {
		m := middle[i]
		if m.Role != model.RoleTool {
			continue
		}
		content := m.Content
		key := safeName(m.Name) + "\x00" + content
		if have && key == prevKey {
			middle[i] = model.ToolMessage(m.ToolCallID, m.Name, "[tool="+safeName(m.Name)+"] 与上文重复，已省略")
			r.ToolResultsDeduped++
			continue
		}
		prevKey = key
		have = true
		// 长度按**字符**判：maxChars 一路来自配置里单位为「字符」的 toolResultMaxChars。
		// 此前判的是 len(content)（字节），一条 1200 字的中文结果在「保留 1500 字」的配置下
		// 会被整条抹掉，而它自报的「原始 3600 字符」填的也是字节（评审 D-22）。
		if utf8.RuneCountInString(content) <= maxChars {
			continue
		}
		// 折叠走全项目唯一的那份截断口径：按工具语义决定保头还是保头+保尾，且自带
		// 「原始共 N 字符 / M 行」的正确自述。旧写法整条换成一句说明，把 D-13 说过的
		// 「失败原因在尾部」这条根因链在中段路径上又制造了一遍——而且这一条是**真提交路径**。
		middle[i] = model.ToolMessage(m.ToolCallID, m.Name,
			buildmessage.TruncateToolOutput(content, maxChars, buildmessage.ToolTruncateMode(m.Name), 60))
		r.ToolResultsShrunk++
	}
}

func safeName(name string) string {
	if name == "" {
		return "tool"
	}
	return name
}

// ------------------------------------------------------------ 预算兜底丢弃

// enforceBudget 仍超预算时从 assembled 中段（keepFrom 之后、tail 之前）最旧侧丢弃。
// 规则：tool 组原子（assistant opener 与 tool 结果整组移除）；**最后一条 user 永不移除**。
//
// user 那一条不是「内容重要」而是「角色重要」：本地网关的 chat template（Qwen 一类）对
// 「整份请求里没有 user」直接 400 "No user query found in messages."，那一轮 loop 当场判死。
// 而画布长任务通常**只有开头一条 user**（loop 不再新增 user），它按位置就坐在保护区边界后面
// 第一个——于是它成了最便宜的丢弃靶子。更要命的是回填：同一段被丢的 [工作台账]/[任务进度]/
// [原始需求]/[上下文已压缩] 由 structuralCompact 末尾的 attach* 原样重建，**user 没有任何重建路径**
// （提交路径的 userText 恒为空，Normalize 也不造 user）。
//
// 口径是「还有第二条才许丢第一条」，而不是「user 一律不碰」：丢弃按从旧到新走，
// 于是这条闸门自然保住**最新**那句 user——chat template 要的就是「当前用户提问」；
// 最早那条需求的逐字副本另有 [原始需求] 独立块承载，不必占用这个角色。
// 多轮聊天（几十条 user）因此照旧能把历史裁到预算内，不会因为「全是 user」而退化成去啃尾部工作窗口。
// 只剩一条 user 时宁可交出一份超预算的请求（§4.4 的 clip 级会把「裁完还超」报成可见读数），
// 也不交出一份发不出去的请求——与 TestCompact_SingleOversizedMessageKeepsAUser 同一条裁定。
// 同一条不变量在三处各自成立：这里、rescueDroppable（保底硬裁）、recentWorkTail（整段摘要的工作窗口）。
//
// 总量只算一次，此后随删除逐条扣除（与 fitForSummarizer 修掉的 G8 卡顿源同一理由）。
//
// D-32：改成「先标记、最后一次成型」，不再每删一条搬一次尾。旧写法是
// `assembled = removeAt(assembled, i)`——每删一条都把后半段整体前移，n 条里丢 k 条就是
// k 次 memmove，平均每次搬 n/2 个元素；上面那条注释只解决了「别再全量重扫」，
// 扫描变 O(1) 之后移动仍是 O(k·n)。顺带修掉一个更阴的副作用：removeAt 是就地改写
// 调用方那块底层数组，caller 手里的 head/tail 切片跟着变形。
// 签名里的 r 一并去掉：它从头到尾没被写过，只是让每条调用路径都误以为这里有记账。
func enforceBudget(assembled []model.ChatMessage, keepFrom, budget int, size func([]model.ChatMessage) int) []model.ChatMessage {
	cost := func(m model.ChatMessage) int { return size([]model.ChatMessage{m}) }
	total := size(assembled)
	if total <= budget {
		return assembled
	}
	n := len(assembled)
	drop := make([]bool, n)
	left := n
	// 尾部这一串（tool 链）不许整段消失；边界取它的起点，且至少留 1 条。
	midEnd := n - maxInt(1, countTail(assembled, keepFrom))

	// user 豁免见类型注释：usersLeft 是「还没被标记丢弃的 user 条数」，随丢弃递减。
	usersLeft := 0
	for _, m := range assembled {
		if m.Role == model.RoleUser {
			usersLeft++
		}
	}
	// 带 tool_calls 的组里绝不会有 user（toolGroupEnd 只吃连续的 tool 结果），所以「这一格
	// 能不能丢」按下标判就等价于「这一整组能不能丢」；不能丢时前进一格，第一段那个循环保得住推进。
	// 这是这条不变量**唯一**的出口，理由见第二段那段推导。
	droppable := func(i int) bool {
		return assembled[i].Role != model.RoleUser || usersLeft > 1
	}

	// 第一段：只丢中段最旧侧 [keepFrom, midEnd)。
	// midEnd 是**原始下标**，而这一段只从左边吃进去，所以它全程不需要调整——旧实现每丢一组
	// 就 `protectedEnd -= (j-i)`，那是因为它在一份不断缩短的数组上原地取索引。
	i := keepFrom
	for total > budget && i < midEnd {
		if !droppable(i) {
			i++
			continue
		}
		j := toolGroupEnd(assembled, i, midEnd)
		for k := i; k < j; k++ {
			drop[k] = true
			total -= cost(assembled[k])
			if assembled[k].Role == model.RoleUser {
				usersLeft--
			}
		}
		left -= j - i
		i = j
	}
	// 第二段：中段清空后仍超预算，才连尾部也从最旧侧丢，但永远保住 head 之后至少 1 条
	//（上下文里必须还有消息，否则模型端报错）。
	//
	// 这一格**不重复 droppable**，连 usersLeft 的账也不记（不是漏写）：
	//   - 第一段只能带着 `i >= midEnd` 出口（另一个出口是 total<=budget，此时本段的条件同样不成立），
	//     而 [midEnd, n) 按 countTail 的定义只可能是 tool / 带调用的 assistant——里面没有 user 格子；
	//   - 唯一能让 user 落进本段视野的形状是 countTail=0（末条不是工具链）⇒ midEnd=n-1 ⇒
	//     那条 user 是末条，而它让中段每一条 user 都被判成可丢（usersLeft 全程 >=2）
	//     ⇒ 第一段走完后 left 恰好等于 keepFrom+1 ⇒ 本段根本不进场。
	// 于是「保住最新那条 user」这件事**只有第一段一个出口**，删掉这里的重复守卫不减少任何覆盖面。
	for total > budget && left > keepFrom+1 {
		for i < n && drop[i] {
			i++
		}
		if i >= n {
			break
		}
		j := toolGroupEnd(assembled, i, n)
		cnt := 0
		for k := i; k < j; k++ {
			if drop[k] {
				continue
			}
			drop[k] = true
			total -= cost(assembled[k])
			cnt++
		}
		left -= cnt
		i = j
	}
	if left == n {
		return assembled
	}
	out := make([]model.ChatMessage, 0, left)
	for k := 0; k < n; k++ {
		if !drop[k] {
			out = append(out, assembled[k])
		}
	}
	return out
}

// toolGroupEnd 取从 i 开始的一个「工具组」右边界：带 tool_calls 的 opener 连同其后**连续**的
// tool 结果整组算（拆开会触发 OpenAI 400）；其余消息自成一组。limit 是本段允许吃到的上界。
func toolGroupEnd(ms []model.ChatMessage, i, limit int) int {
	if !ms[i].HasToolCalls() {
		return i + 1
	}
	j := i + 1
	for j < limit && ms[j].Role == model.RoleTool {
		j++
	}
	return j
}

// countTail tail 保护长度：从末尾回溯到首个「非 tool 且非 assistant-with-toolcalls」的交换边界。
func countTail(list []model.ChatMessage, keepFrom int) int {
	cnt := 0
	for i := len(list) - 1; i >= keepFrom; i-- {
		m := list[i]
		if m.Role == model.RoleTool || m.HasToolCalls() {
			cnt++
		} else {
			break
		}
	}
	return cnt
}

// ------------------------------------------------------------ 辅助

func clampHeadProtect(headProtect, n int) int {
	if headProtect < 0 {
		headProtect = 0
	}
	return minInt(headProtect, maxInt(0, n-1))
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
