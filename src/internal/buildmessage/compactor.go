package buildmessage

import (
	"fmt"
	"strings"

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
	Compact(history []model.ChatMessage, req Request) ([]model.ChatMessage, *Report)
}

// EstimateTokens 统一 token 估算（全项目唯一口径，面板与压缩器共用，2026-09-07 起）。
//
// 此前三套系数并存：面板 rune/2.5、压缩器字节/4、sizeOfMessage 退化分支裸 len()——数字互相对不上。
// 现统一为分字符估算（P2，2026-09-09 优化）：ASCII≈0.25 token/字、CJK（中日韩表意/音节/全角）≈1.0 token/字、
// 其他 Unicode（标点/emoji/全角符号等）≈0.5 token/字。
//
// 为何改字节/4 启发式：len/4 把 3 字节/汉字算成 0.75 token，而真实 tokenizer 约 1 token/字——
// 长任务中文占比高时估算系统性低估约 33%，导致压缩触发点滞后、真实占用更早逼近窗口上限
// （2026-09-09 事故同源的「估算偏差」类风险）。分字符估算与 tiktoken 量级一致，且不引入外部依赖。
// 契约保持：ASCII 200 字→50 token、3 汉字→3 token（见 TestEstimateTokensSingleSource）。
func EstimateTokens(s string) int {
	if s == "" {
		return 0
	}
	var t float64
	for _, r := range s {
		switch {
		case r < 0x80: // ASCII：4 字≈1 token
			t += 0.25
		case isCJK(r): // 中日韩等：约 1 token/字
			t += 1.0
		default: // 其他 Unicode（标点/emoji/全角符号）：约 0.5 token
			t += 0.5
		}
	}
	return int(t)
}

// isCJK 判断是否为中日韩等表意/音节/全角文字（真实 tokenizer 约 1 token/字）。
// 覆盖：CJK 符号/标点/统一表意文字/扩展 A、朝鲜文音节、日文平假名/片假名、全角字符。
func isCJK(r rune) bool {
	return r >= 0x3000 && r <= 0x9FFF ||
		r >= 0xAC00 && r <= 0xD7AF ||
		r >= 0x3040 && r <= 0x30FF ||
		r >= 0xFF00 && r <= 0xFFEF
}

// defaultTokenEstimator 默认 token 估算：统一口径见 EstimateTokens。
func defaultTokenEstimator(s string) int { return EstimateTokens(s) }

// estimateMessageTokens 单条消息的 token 估算（全项目唯一口径，供压缩器与 loop 长任务护栏共用）。
//
// 计入三块实际进入 prompt 的载荷：正文 Content、工具调用参数 ToolCalls.Arguments（+ 固定开销）、
// 以及原生推理链 Reasoning。
//
// Reasoning 此前被完全漏算（2026-09-09 修复）：thinking/reasoning 模型在长任务里思维链可达十万字符量级，
// 且 DeepSeek 系要求原样回传。漏算导致「估算 9k < 预算 48k」而实际 prompt 已近 97k tokens，
// 压缩永远不触发——这正是长任务上下文无上限增长的直接成因。
func estimateMessageTokens(m model.ChatMessage) int {
	s := EstimateTokens(m.Content) + EstimateTokens(m.Reasoning)
	for _, tc := range m.ToolCalls {
		s += EstimateTokens(tc.Arguments) + 32
	}
	return s
}

// EstimateMessagesTokens 消息列表 token 估算（estimateMessageTokens 求和）。
// loop 引擎用它判断「当前上下文是否已超预算」，与压缩器内部口径完全一致。
func EstimateMessagesTokens(ms []model.ChatMessage) int {
	s := 0
	for _, m := range ms {
		s += estimateMessageTokens(m)
	}
	return s
}

// DefaultCompactor 默认压缩引擎（从 memory.BuildDetailed 移植为独立、provider 无关实现，
// 并补齐 grok-build 最优压缩的两块：token 预算 + 可再摘要链）。
type DefaultCompactor struct {
	tokenEstimator func(string) int
}

// NewDefaultCompactor 构造默认压缩引擎。可选传入 token 估算器（缺省用 len/4 启发式）。
func NewDefaultCompactor(est ...func(string) int) *DefaultCompactor {
	e := defaultTokenEstimator
	if len(est) > 0 && est[0] != nil {
		e = est[0]
	}
	return &DefaultCompactor{tokenEstimator: e}
}

const (
	defaultCharBudget        = 48_000
	defaultHeadProtect       = 3
	defaultTailBudgetRatio   = 0.16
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
//   - CompactModeFullReplace（默认，对齐 grok-build）：摘要器可用时把整段对话一次性 LLM 摘要为单条、
//     替换全部历史；摘要器不可用则退化为 head/tail 结构压缩（fullReplace 内部自动 fallback）。
//   - CompactModeHeadTail / 其他：保留 head/tail 原样、仅摘要中段（旧结构算法）。
func (c *DefaultCompactor) Compact(history []model.ChatMessage, req Request) ([]model.ChatMessage, *Report) {
	// 1) 过滤空与 NOTICE
	src := make([]model.ChatMessage, 0, len(history))
	for _, m := range history {
		if m.Role == "" || m.Role == model.RoleNotice {
			continue
		}
		src = append(src, m)
	}
	n := len(src)
	r := &Report{}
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
	size := c.sizer(tokenMode)

	// 远在预算内：原样返回，无需压缩（两种模式一致）。
	if size(src) <= budget {
		r.Kept = n
		r.EstimatedChars = size(src)
		return src, r
	}

	if req.CompactMode == CompactModeFullReplace && req.Summarizer != nil {
		return c.fullReplace(src, req, r)
	}
	return c.structuralCompact(src, req, budget, size, r)
}

// resolveBudget 解析压缩预算与模式（token 模式 TokenBudget>0，否则回退 CharBudget，再回退默认字符预算）。
func resolveBudget(req Request) (budget int, tokenMode bool) {
	tokenMode = req.TokenBudget > 0
	budget = req.TokenBudget
	if !tokenMode {
		budget = req.CharBudget
		if budget <= 0 {
			budget = defaultCharBudget
		}
	}
	return
}

// fullReplace 整段对话一次性摘要（对齐 grok-build FullReplace）：
// 先经 fit ladder 把整段对话裁到摘要器输入预算内（避免长对话撑爆摘要 prompt），再 LLM 摘要为单条，
// 替换全部历史。任何失败（摘要器 nil / 返回空 / 退化）一律退化为 head/tail 结构压缩，绝不丢消息。
func (c *DefaultCompactor) fullReplace(src []model.ChatMessage, req Request, r *Report) ([]model.ChatMessage, *Report) {
	n := len(src)
	budget := req.SummarizerInputBudget
	if budget <= 0 {
		budget = defaultSummarizerBudget(req)
	}
	// P2-2 审计：记录 fit ladder 实际裁掉了多少 token（0 表示未裁剪）。
	sizeBeforeFit := c.sizeList(src)
	fitted := c.fitForSummarizer(src, budget)
	if r != nil {
		if trimmed := sizeBeforeFit - c.sizeList(fitted); trimmed > 0 {
			r.SummaryInputTrimmed = trimmed
		}
	}
	if len(fitted) == 0 {
		b, tm := resolveBudget(req)
		return c.structuralCompact(src, req, b, c.sizer(tm), r)
	}
	var patch []model.ChatMessage
	summary := req.Summarizer.Summarize(fitted)
	if summary != "" && r != nil {
		r.SummaryChars = len(summary)
	}
	// P0-3：摘要验收闸门。摘要把「不要修改 X」压成「可调整 X」这类事故无法靠提示词 100% 杜绝，
	// 故在**事后再做一次确定性校验**；留不住关键约束就重试一次，仍不足则补确定性原句块。
	if summary != "" {
		summary, patch = c.guardSummary(fitted, summary, req, r)
	}
	if summary == "" {
		// 摘要失败/退化：退化为结构压缩（仍受预算约束，保底不丢消息）。
		b, tm := resolveBudget(req)
		return c.structuralCompact(src, req, b, c.sizer(tm), r)
	}
	// 保留尾部「工作窗口」：最近若干轮（含其 tool 结果）+ 当前 user 查询。
	// 仅留 user 查询会让模型丢失「刚创建了哪些文件/做到哪一步」，从摘要重启后重做同一工作
	//（重复写同一文件）。保留最近工作成果即可让模型接着干，而非另起炉灶。
	kept := c.recentWorkTail(src, defaultFullReplaceTailBudgetPct)
	summaryMsg := model.SystemMessage("[历史摘要]\n" + summary)
	r.Compacted = n - (1 + len(kept))
	if r.Compacted < 0 {
		r.Compacted = 0
	}
	out := make([]model.ChatMessage, 0, 3+len(kept))
	out = append(out, summaryMsg)
	// P0-6(a)：提醒块紧随摘要（而非整个上下文的末尾）——末尾必须留给「最近的工作成果」，
	// 模型读到最新工具结果时注意力最强；把提醒塞到最后会挤掉这个位置。
	out = append(out, compactReminder())
	// P0-3：验收仍不足时把缺失约束的**原句**贴回上下文（确定性补块）。
	out = append(out, patch...)
	out = append(out, kept...)
	// 注入确定性「工作台账」：让模型在摘要后仍看得到本会话已产出的文件，
	// 避免失忆后把整个交付物从头重做（对齐 grok-build「不重复做同一任务」的根因修复）。
	// P0-5：原始需求独立成块硬保留（fullReplace 此前完全没有 <user_queries> 保留，
	// 摘要器常把原始请求压缩成一句「用户要求做 X」而丢掉具体约束）。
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
// 流程：VerifySummary → Pass 则原样放行；不通过则把缺失 token 明列进补充指令**重试一次**；
// 重试仍不足则用确定性的「原句补块」兜底（不再无限重试——摘要是纯成本，补块既便宜又 100% 保真）。
//
// 返回 (最终摘要, 需要追加到上下文的补块)。req.SummaryMinKeepRate <= 0 时整体关闭（零开销）。
func (c *DefaultCompactor) guardSummary(fitted []model.ChatMessage, summary string, req Request, r *Report) (string, []model.ChatMessage) {
	if req.Summarizer == nil || req.SummaryMinKeepRate <= 0 {
		return summary, nil
	}
	v := VerifySummary(fitted, summary, req.SummaryMinKeepRate)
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
		v2 := VerifySummary(fitted, s2, req.SummaryMinKeepRate)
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
	block := ConstraintPatchBlock(v.Missing, fitted)
	if block == "" {
		return summary, nil
	}
	if r != nil {
		r.MustKeepPatched = true
	}
	return summary, []model.ChatMessage{model.SystemMessage(block)}
}

// compactReminderPrefix 压缩后提醒块的前缀（供识别与去重，勿改写文案前缀）。
const compactReminderPrefix = "[上下文已压缩]"

// compactReminder 构造压缩后的一次性提醒。
//
// 注入位置是**尾部**（不动 system 前缀，保 prompt cache）；生命周期为一次性：
// splitForResummary 会在下一次压缩时把它剔除，不会随摘要链累积。
//
// 三条明确出路（而不是泛化的「你重复了」）：重述已完成 / 剩余待办 / 下一步唯一动作。
func compactReminder() model.ChatMessage {
	return model.SystemMessage(compactReminderPrefix + ` 上面的对话历史刚刚被压缩为摘要。续做前请先用 3–5 条要点重述：
① 已完成（见 [工作台账] / [任务进度]）
② 剩余待办
③ 下一步唯一动作
⚠️ 已完成项请勿重复执行；修改已有文件前先 read_file 确认最新内容，只做最小增量修改。`)
}

// recentWorkTail 取「当前轮」工作窗口（对齐 grok-build recent_messages）：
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
		out := make([]model.ChatMessage, 0, len(tail))
		acc := 0
		for i := len(tail) - 1; i >= 0; i-- {
			sz := c.sizeOfMessage(tail[i])
			if acc > 0 && acc+sz > budget {
				break
			}
			acc += sz
			out = append([]model.ChatMessage{tail[i]}, out...)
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
func defaultSummarizerBudget(req Request) int {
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
//  2. 截工具：仍超则把超长工具结果截到 cap（默认 budget/4）；
//  3. 紧急：仍超（单条巨型消息）则硬缩最旧一条的内容到 budget。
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
	// 段 2：截超长工具结果。
	cap := budget / 4
	if cap < 200 {
		cap = 200
	}
	fitted = truncateOversizedToolResults(fitted, cap)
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

// truncateOversizedToolResults 把超过 maxChars 的单个工具结果截到 maxChars（保留前缀 + 省略标记）。
func truncateOversizedToolResults(ms []model.ChatMessage, maxChars int) []model.ChatMessage {
	out := make([]model.ChatMessage, len(ms))
	for i, m := range ms {
		out[i] = m
		if m.Role == model.RoleTool && len(m.Content) > maxChars {
			out[i].Content = m.Content[:maxChars] + fmt.Sprintf("\n…[tool=%s] 结果过长已截断（原始 %d 字符）]", safeName(m.Name), len(m.Content))
		}
	}
	return out
}

// emergencyShrink 硬缩最旧一条消息的内容/工具参数到 budget 内（仅作最后兜底）。
func (c *DefaultCompactor) emergencyShrink(ms []model.ChatMessage, budget int) []model.ChatMessage {
	for i := 0; i < len(ms); i++ {
		m := ms[i]
		if len(m.Content) == 0 && len(m.Reasoning) == 0 && len(m.ToolCalls) == 0 {
			continue
		}
		shrunk := m
		// 先缩内容，再缩推理链。
		if len(shrunk.Content) > budget {
			shrunk.Content = shrunk.Content[:budget] + "…[已紧急截断]"
		} else if len(shrunk.Reasoning) > budget {
			shrunk.Reasoning = shrunk.Reasoning[:budget] + "…[已紧急截断]"
		}
		ms[i] = shrunk
		if c.sizeOfMessage(ms[i]) <= budget {
			return ms
		}
	}
	return ms
}

// ------------------------------------------------------------ 结构压缩（head/tail/middle）

// structuralCompact 保留 head/tail 原样、仅摘要中段（旧结构算法，亦作 fullReplace 失败时的 fallback）。
func (c *DefaultCompactor) structuralCompact(history []model.ChatMessage, req Request, budget int, size func([]model.ChatMessage) int, r *Report) ([]model.ChatMessage, *Report) {
	src := history
	n := len(src)
	tokenMode := req.TokenBudget > 0
	if size == nil {
		size = c.sizer(tokenMode)
	}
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

	// 5) 中段处理：工具结果瘦身 + 去重 + 可再摘要链（grok-build separate_prior_user_queries）
	middle := append([]model.ChatMessage(nil), src[headEnd:tailStart]...)

	// 抽取既有 [历史摘要]（原样保留）、user 查询（保留为 <user_queries> 块）、以及待摘要的 feed（中段其余）。
	priorSummaries, userQueries, feed := splitForResummary(middle)
	if req.ToolResultMax > 0 {
		shrinkToolResults(feed, req.ToolResultMax, r)
	}

	var summaryMsg []model.ChatMessage
	var patch []model.ChatMessage
	// reminderAdded 提醒块是否已随摘要一起挂上（无摘要时需另行插入）。
	reminderAdded := false
	if req.Summarizer != nil && len(feed) >= 1 {
		// P3：仅把「原始中段 feed」送摘要器，旧摘要块原样保留、不参与二次摘要——
		// 避免「摘要的摘要」链式退化（摘要癌），且每次只凝练本轮新增内容，质量稳定。
		summary := req.Summarizer.Summarize(feed)
		// P0-3：与 fullReplace 同构的验收闸门（两条路径会交替发生，防护必须对称）。
		if summary != "" {
			summary, patch = c.guardSummary(feed, summary, req, r)
		}
		if summary != "" {
			// 旧摘要块按原样并入，新摘要追加其后；<user_queries> 单独保留防雪崩。
			parts := append([]string{}, priorSummaries...)
			parts = append(parts, summary)
			content := "[历史摘要]\n" + strings.Join(parts, "\n\n")
			if len(userQueries) > 0 {
				content += "\n\n<user_queries>\n" + strings.Join(userQueries, "\n") + "\n</user_queries>"
			}
			summaryMsg = []model.ChatMessage{model.SystemMessage(content)}
			// P0-3：验收不足时把缺失约束的原句贴在摘要之后（与 fullReplace 同构）。
			summaryMsg = append(summaryMsg, patch...)
			// P0-6(a)：提醒块紧跟摘要，同样不占用「尾部最近工作成果」的位置。
			summaryMsg = append(summaryMsg, compactReminder())
			reminderAdded = true
			r.Compacted = len(middle)
			middle = []model.ChatMessage{} // 中段已被摘要折叠
		}
		// summary==""（摘要器未产出/失败）→ 不摘要，middle 保持原样（含 user/prior，assembly 照常使用）
	}

	// 6) 组装 head + 摘要 + 中段 + tail
	head := append([]model.ChatMessage(nil), src[0:headEnd]...)
	tail := append([]model.ChatMessage(nil), src[tailStart:n]...)
	assembled := make([]model.ChatMessage, 0, len(head)+len(middle)+len(summaryMsg)+len(tail))
	assembled = append(assembled, head...)
	assembled = append(assembled, summaryMsg...)
	assembled = append(assembled, middle...)
	assembled = append(assembled, tail...)

	// 7) 预算兜底：仍超预算则从中段/最旧 tail 侧丢弃（tool 组原子、用户消息同权）
	assembled = enforceBudget(assembled, len(head)+len(summaryMsg), budget, r, size)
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

	// P0-6(b)：回退路径也必须带 [原始需求] 独立块。
	// 两条压缩路径会交替发生（摘要器冷却/失败时回退），此前 structuralCompact 只把它
	// 内嵌进摘要文本的 <user_queries>——那会被下一次摘要改写；补上独立块后两条路径同构。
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

// sizer 返回尺寸估算闭包：token 模式经 TokenEstimator，字符模式数字符；
// 具体单位由 sizeOfMessage 依据 tokenEstimator 是否存在决定。
func (c *DefaultCompactor) sizer(_ bool) func([]model.ChatMessage) int {
	return func(ms []model.ChatMessage) int {
		s := 0
		for _, m := range ms {
			s += c.sizeOfMessage(m)
		}
		return s
	}
}

// sizeOfMessage 单条消息尺寸：有自定义估算器时用它（含 tool 参数 + 推理链 + 固定开销），
// 否则用统一口径 estimateMessageTokens。二者口径一致，仅估算器可替换（测试注入）。
func (c *DefaultCompactor) sizeOfMessage(m model.ChatMessage) int {
	if c.tokenEstimator != nil {
		s := c.tokenEstimator(m.Content) + c.tokenEstimator(m.Reasoning)
		for _, tc := range m.ToolCalls {
			s += c.tokenEstimator(tc.Arguments) + 32
		}
		return s
	}
	return estimateMessageTokens(m)
}

// splitForResummary 抽取既有摘要与用户查询，返回 (旧摘要文本, 用户查询文本, 待摘要中段)。
// 对齐 grok-build：旧摘要回喂再摘要，user 查询保留为 <user_queries> 块防雪崩。
func splitForResummary(middle []model.ChatMessage) (prior []string, queries []string, feed []model.ChatMessage) {
	feed = make([]model.ChatMessage, 0, len(middle))
	for _, m := range middle {
		switch {
		case m.Role == model.RoleSystem && strings.HasPrefix(m.Content, ledgerPrefix):
			// 工作台账由 Compact 末尾统一重建，不参与中段摘要（避免被摘要器改写/丢弃）。
		case m.Role == model.RoleSystem && strings.HasPrefix(m.Content, compactReminderPrefix):
			// P0-6：压缩提醒是一次性的（只对紧随其后的那次模型调用有意义），
			// 不进摘要 feed——否则它会被写进摘要文本，随压缩链反复累积。
		case m.Role == model.RoleSystem && strings.HasPrefix(m.Content, "[历史摘要]"):
			prior = append(prior, strings.TrimPrefix(m.Content, "[历史摘要]\n"))
		case m.Role == model.RoleUser:
			queries = append(queries, m.Content)
		default:
			feed = append(feed, m)
		}
	}
	return prior, queries, feed
}

// ------------------------------------------------------------ 中段工具结果瘦身

func shrinkToolResults(middle []model.ChatMessage, maxChars int, r *Report) {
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
		if len(content) > maxChars {
			middle[i] = model.ToolMessage(m.ToolCallID, m.Name,
				fmt.Sprintf("[tool=%s] 结果已折叠（原始 %d 字符）", safeName(m.Name), len(content)))
			r.ToolResultsShrunk++
		}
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
// 规则：tool 组原子（assistant opener 与 tool 结果整组移除）；用户消息同权。size 为 token/字符估算闭包。
func enforceBudget(assembled []model.ChatMessage, keepFrom, budget int, r *Report, size func([]model.ChatMessage) int) []model.ChatMessage {
	if size(assembled) <= budget {
		return assembled
	}
	protectedEnd := len(assembled) - maxInt(1, countTail(assembled, keepFrom, size))

	// 先丢中段最旧侧（keepFrom .. protectedEnd）
	i := keepFrom
	for size(assembled) > budget && i < protectedEnd {
		m := assembled[i]
		if m.HasToolCalls() {
			j := i + 1
			for j < protectedEnd && assembled[j].Role == model.RoleTool {
				j++
			}
			for k := j - 1; k >= i; k-- {
				assembled = removeAt(assembled, k)
			}
			protectedEnd -= (j - i)
		} else {
			assembled = removeAt(assembled, i)
			protectedEnd--
		}
	}
	// 中段耗尽仍超预算：再丢 tail 最旧侧（至少保留最后 1 条）
	for size(assembled) > budget && len(assembled) > keepFrom+1 {
		m := assembled[keepFrom]
		if m.HasToolCalls() {
			j := keepFrom + 1
			for j < len(assembled) && assembled[j].Role == model.RoleTool {
				j++
			}
			for k := j - 1; k >= keepFrom; k-- {
				assembled = removeAt(assembled, k)
			}
		} else {
			assembled = removeAt(assembled, keepFrom)
		}
	}
	return assembled
}

// countTail tail 保护长度：从末尾回溯到首个「非 tool 且非 assistant-with-toolcalls」的交换边界。
func countTail(list []model.ChatMessage, keepFrom int, size func([]model.ChatMessage) int) int {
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

func removeAt(s []model.ChatMessage, i int) []model.ChatMessage {
	return append(s[:i], s[i+1:]...)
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
