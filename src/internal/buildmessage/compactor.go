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
// 现统一为「字节/4」单一启发式（len(string) 是字节数）：ASCII 下字节=字符 → 与历史 len/4 一致，
// 中文按 3 字节/字计（≈0.75 token/字，保守方向）；hermes 同样用 char/4 量级，保持一致。
// 这是压缩器既有口径，因而压缩触发行为完全不变；面板改为调用本函数即与压缩器对齐。
// 注：中文 token 数为近似（真实 tokenizer 约 1 token/字），但为保持 ASCII 既有契约（len/4=50@200字）
// 与压缩行为稳定，不单独放大中文系数——面板「实际发送」主指标已由真实 usage 驱动（见 worker_query_handler）。
func EstimateTokens(s string) int {
	return (len(s) + 3) / 4
}

// defaultTokenEstimator 默认 token 估算：统一口径见 EstimateTokens。
func defaultTokenEstimator(s string) int { return EstimateTokens(s) }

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
)

// Compact 实现 Compactor。
func (c *DefaultCompactor) Compact(history []model.ChatMessage, req Request) ([]model.ChatMessage, *Report) {
	r := &Report{}

	// 1) 过滤空与 NOTICE
	src := make([]model.ChatMessage, 0, len(history))
	for _, m := range history {
		if m.Role == "" || m.Role == model.RoleNotice {
			continue
		}
		src = append(src, m)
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
	n := len(src)
	if n == 0 {
		r.Kept = 0
		r.EstimatedChars = 0
		return src, r
	}

	// 远在预算内：原样返回，无需压缩
	if size(src) <= budget {
		r.Kept = n
		r.EstimatedChars = size(src)
		return src, r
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

	// 可再摘要链：抽取既有 [历史摘要] 回喂 LLM 再摘要；抽取 user 消息作为 <user_queries> 保留块。
	priorSummaries, userQueries, feed := splitForResummary(middle)
	if req.ToolResultMax > 0 {
		shrinkToolResults(feed, req.ToolResultMax, r)
	}

	var summaryMsg []model.ChatMessage
	if req.Summarizer != nil && (len(feed)+len(priorSummaries)) >= 2 {
		// 把旧摘要 + 当前中段一起回喂，得到「摘要的摘要」（可再摘要链）
		sumIn := make([]model.ChatMessage, 0, len(priorSummaries)+len(feed))
		for _, s := range priorSummaries {
			sumIn = append(sumIn, model.SystemMessage(s))
		}
		sumIn = append(sumIn, feed...)
		summary := req.Summarizer.Summarize(sumIn)
		if summary != "" {
			content := "[历史摘要]\n" + summary
			if len(userQueries) > 0 {
				content += "\n\n<user_queries>\n" + strings.Join(userQueries, "\n") + "\n</user_queries>"
			}
			summaryMsg = []model.ChatMessage{model.SystemMessage(content)}
			r.Compacted = len(middle)
			middle = []model.ChatMessage{} // 中段已被摘要折叠
		}
		// summary==""（摘要器未产出）→ 不摘要，middle 保持原样（含 user/prior，assembly 照常使用）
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

	r.Kept = len(assembled)
	base := len(assembled)
	if r.Compacted > 0 {
		base = n - r.Compacted
	}
	r.Dropped = maxInt(0, n-base)
	r.EstimatedChars = size(assembled)
	r.Truncated = r.Dropped > 0 || r.Compacted > 0 || r.ToolResultsShrunk > 0 || r.ToolResultsDeduped > 0
	return assembled, r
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

// sizeOfMessage 单条消息尺寸：token 模式用 TokenEstimator（含 tool 参数 + 固定开销），字符模式数字符。
func (c *DefaultCompactor) sizeOfMessage(m model.ChatMessage) int {
	if c.tokenEstimator != nil {
		s := c.tokenEstimator(m.Content)
		for _, tc := range m.ToolCalls {
			s += c.tokenEstimator(tc.Arguments) + 32
		}
		return s
	}
	s := EstimateTokens(m.Content)
	for _, tc := range m.ToolCalls {
		s += EstimateTokens(tc.Arguments) + 32
	}
	return s
}

// splitForResummary 抽取既有摘要与用户查询，返回 (旧摘要文本, 用户查询文本, 待摘要中段)。
// 对齐 grok-build：旧摘要回喂再摘要，user 查询保留为 <user_queries> 块防雪崩。
func splitForResummary(middle []model.ChatMessage) (prior []string, queries []string, feed []model.ChatMessage) {
	feed = make([]model.ChatMessage, 0, len(middle))
	for _, m := range middle {
		switch {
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
	seen := map[string]bool{}
	for i := range middle {
		m := middle[i]
		if m.Role != model.RoleTool {
			continue
		}
		content := m.Content
		key := safeName(m.Name) + "\x00" + content
		if content != "" && seen[key] {
			middle[i] = model.ToolMessage(m.ToolCallID, m.Name, "[tool="+safeName(m.Name)+"] 与上文重复，已省略")
			r.ToolResultsDeduped++
			continue
		}
		seen[key] = true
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
