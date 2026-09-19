package impl

import (
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/impl"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/client/spi"
	"github.com/mowen/mowen-go/src/internal/config"
)

// summarizationSystemPrompt 语义压缩提示词（P0-2，2026-09-11 重构，对齐 grok-build 结构化摘要）。
//
// 旧版是一段无结构的自然语言要求，LLM 输出往往是一段「流水账」，读完仍不知道「做到第几步、
// 还剩什么、下一步做什么」——这正是压缩后模型重推计划、重做已完成步骤的直接原因。
// 现改为强制 9 段骨架，其中 §7 Pending Tasks / §8 Current Work / §9 Next Step 三段是
// 防重复执行的核心：它们把「进度状态」变成摘要里不可省略的必填项。
//
// §1 与 §6 分别强制保留原始需求与全部用户消息，与 P0-5 的 [原始需求] 独立消息块互补
// （摘要里的用于语义连贯，独立块用于跨压缩硬保留，二者不冲突）。
const summarizationSystemPrompt = `You are a context-compression engine. Produce a structured handoff summary in the same language as the conversation (prefer Chinese).

Output EXACTLY these sections, in order, using the given markdown headers:

## 1. Primary Request and Intent
(The user's original request, verbatim if critical. Preserve ALL explicit constraints.)

## 2. Key Technical Concepts
(Technologies, frameworks, file formats, APIs discovered/used.)

## 3. Files and Code Sections
(Every file created or modified, with a one-line description of what it contains NOW.
 Include absolute or workspace-relative paths.)

## 4. Errors and Fixes
(Errors hit and how they were resolved. Prevents repeating failed approaches.)

## 5. Problem Solving
(Ongoing troubleshooting, decisions made and WHY.)

## 6. All User Messages
(Verbatim list of every user message, especially constraint-bearing ones.)

## 7. Pending Tasks
(What has NOT been done yet.)

## 8. Current Work
(Immediately before this summary: what was being done, which files were touched,
 the exact state of the work. Be precise.)

## 9. Optional Next Step
(The single next action to take, quoting the most recent work.)

## 10. Constraints and Prohibitions
(List every explicit constraint, prohibition, and rejected approach VERBATIM.
 Include negative/modal wording exactly as stated: 不要/禁止/不得/必须/只能/除非/避免,
 not/never/don't/must/only/avoid/forbidden/unless.
 Also list approaches that were tried and FAILED, so they are not retried.)

Rules:
- Never drop a negation or modal word: "不要修改 X" must NOT become "可修改 X".
- Never omit hard facts that cannot be reconstructed: file paths, ports, error codes, versions.
- Never write "the user asked..." without stating WHAT they asked.
- Never omit a file path that was created or modified.
- Output ONLY the summary, no preamble, no markdown fences.`

// 摘要运行期策略（摘要最大 token / 退化重试 / 冷却窗口等）此前为文件顶部写死常量，
// 现统一收口到 config.SummaryPolicy（全局 ai.context.summary*，并支持 worker 局部覆盖 summary*），
// 由 newLLMSummarizer 构造时解析并存入 llmSummarizer.policy，不再此处硬编码。

// cleanSummary 清洗 LLM 原始摘要输出（对齐 grok-build format_compact_summary）：
//   - 去掉 ```lang … ``` markdown 围栏；
//   - 去掉 <analysis>…</analysis> 思考草稿；
//   - 折叠 3+ 连续空行；
//   - 首尾去空白。
func cleanSummary(raw string) string {
	s := strings.TrimSpace(raw)
	// 去掉首行 ``` 围栏
	if strings.HasPrefix(s, "```") {
		if idx := strings.IndexByte(s, '\n'); idx >= 0 {
			s = s[idx+1:]
		}
		if strings.HasSuffix(s, "```") {
			s = s[:len(s)-3]
		}
	}
	// 去掉 <analysis>…</analysis> 思考草稿
	s = stripBetween(s, "<analysis>", "</analysis>")
	// 折叠 3+ 空行
	for strings.Contains(s, "\n\n\n") {
		s = strings.ReplaceAll(s, "\n\n\n", "\n\n")
	}
	return strings.TrimSpace(s)
}

// stripBetween 删除 s 中所有 open…close 之间的片段（含边界）。
func stripBetween(s, open, close string) string {
	for {
		i := strings.Index(s, open)
		if i < 0 {
			return s
		}
		j := strings.Index(s[i:], close)
		if j < 0 {
			return s[:i]
		}
		s = s[:i] + s[i+j+len(close):]
	}
}

// llmSummarizer 用模型自身（或等价模型）对中段做语义摘要，实现「压缩 = 凝练而非丢旧」（P0）。
//
// 关键护栏（不变量：绝不因摘要失败打断主流程）：
//   - 任何错误 / 空结果一律返回 ""，压缩器据此保持中段原样（enforceBudget 再兜底丢旧）；
//   - **冷却替代永久熔断**（P1-1）：连续失败 N 次才进入冷却窗口，窗口过后自动重试；
//   - 摘要请求收紧 maxTokens、关闭 thinking、不发送图片，独立成一次轻量同步调用。
//
// ⚠️ P1-1 修正说明（2026-09-11）：旧实现「单次失败即 disabled=true 永久熔断」是**不可逆**的。
// 而摘要器不可用意味着 fullReplace 全程退化为 structuralCompact——那是一条**丢旧消息**的路径，
// 恰恰是压缩失忆的放大器。于是一次网络抖动就把整个会话钉死在高失忆模式上，
// 与「压缩 → 失忆 → 重建交付物」的死循环直接相关。改为「连续失败阈值 + 时间冷却」后，
// 瞬时错误可自愈，持续故障也只是每冷却窗口试一次（开销可忽略）。
type llmSummarizer struct {
	agent  *DefaultAgent
	req    *agentsvc.AgentRequest
	client spi.ModelClient
	// policy 语义摘要运行期策略（摘要 token 上限 / 退化重试 / 冷却等），来自全局 ai.context.summary* 配置，
	// 并叠加 worker 局部覆盖（summary*）；取代原本散落于文件顶部的写死常量。
	policy config.SummaryPolicy
	mu     sync.Mutex
	// consecutiveFails 连续失败计数（成功即清零）。
	consecutiveFails int
	// cooldownUntil 冷却截止时刻；期间 Summarize 直接返回 ""（跳过而非禁用）。
	cooldownUntil time.Time
	// failsTotal 累计失败次数（可观测用，不清零）。
	failsTotal int
}

// newLLMSummarizer 构造语义摘要器；agent/req 缺失或模型客户端创建失败则返回 nil（压缩器退化为纯结构压缩）。
func newLLMSummarizer(agent *DefaultAgent, req *agentsvc.AgentRequest) buildmessage.Summarizer {
	if agent == nil || req == nil {
		return nil
	}
	client, err := impl.Create(req.Model)
	if err != nil {
		agent.dbg.Event("", "context_summarizer_unavailable", "err", err.Error())
		return nil
	}
	return &llmSummarizer{
		agent:  agent,
		req:    req,
		client: client,
		policy: config.NewMergedConfig(agent.config, req.Worker.ConfigJSON()).SummaryPolicy(),
	}
}

// Summarize 对中段消息做语义摘要（对齐 grok-build Shared 摘要核心：清洗 + 退化拒绝 + 重试）。
// 返回清洗后的摘要；失败 / 退化重试耗尽 / 冷却中则返 ""（调用方退化为结构压缩或保持原样，绝不打断主流程）。
func (s *llmSummarizer) Summarize(middle []model.ChatMessage) string {
	if s == nil || s.agent == nil || len(middle) == 0 {
		return ""
	}
	// 冷却中：本次跳过（不是永久禁用——窗口过后会自动重试）。
	s.mu.Lock()
	cooling := time.Now().Before(s.cooldownUntil)
	s.mu.Unlock()
	if cooling {
		return ""
	}

	// 收紧模型规格：小 maxTokens、关闭 thinking、不发送图片（图片对摘要价值低且费 token），提速并控成本。
	sumModel := s.req.Model
	sumModel.MaxTokens = s.policy.MaxTokens
	sumModel.Thinking = false
	sumModel.ReasoningEffort = ""
	sumModel.ImageURLEnabled = false

	sumReq := &agentsvc.AgentRequest{
		Worker: s.req.Worker,
		Model:  sumModel,
		Mode:   s.req.Mode,
	}
	cr, err := s.agent.buildChatRequest(sumReq, summarizationSystemPrompt, middle, nil)
	if err != nil {
		return ""
	}

	// 重试环：退化（清洗后过短）视为瞬时，重试至多 policy.MaxAttempts 次；确定性/瞬时限流错误直接熔断。
	var last string
	for attempt := 1; attempt <= s.policy.MaxAttempts; attempt++ {
		resp, err := s.client.Chat(cr)
		if err != nil {
			s.noteFailure(err.Error())
			// 绝不因摘要失败打断主流程（fullReplace 会退化为结构压缩）
			return ""
		}
		cleaned := cleanSummary(resp.Content)
		if utf8.RuneCountInString(cleaned) >= s.policy.MinChars {
			s.noteSuccess() // 成功即清零连续失败计数
			return cleaned
		}
		// 退化（过短）：记录并（非末次）重试。
		last = cleaned
		s.agent.dbg.Event("", "context_summarize_degenerate",
			"attempt", itoa(attempt), "len", itoa(utf8.RuneCountInString(cleaned)))
		if attempt < s.policy.MaxAttempts {
			time.Sleep(time.Duration(s.policy.RetryDelaySecs) * time.Second)
		}
	}
	// 重试耗尽仍退化：进入冷却窗口（而非永久禁用）——窗口过后仍会再试，
	// 因为模型输出过短往往与当次输入内容相关，换一段内容未必再退化。
	s.mu.Lock()
	s.cooldownUntil = time.Now().Add(time.Duration(s.policy.CooldownMs) * time.Millisecond)
	s.mu.Unlock()
	s.agent.dbg.Event("", "context_summarize_degenerate_exhausted", "len", itoa(utf8.RuneCountInString(last)))
	return ""
}

// noteFailure 记录一次失败：连续失败达阈值即进入冷却窗口（P1-1）。
func (s *llmSummarizer) noteFailure(errMsg string) {
	s.mu.Lock()
	s.consecutiveFails++
	s.failsTotal++
	entered := false
	if s.consecutiveFails >= s.policy.FailThreshold {
		s.cooldownUntil = time.Now().Add(time.Duration(s.policy.CooldownMs) * time.Millisecond)
		s.consecutiveFails = 0
		entered = true
	}
	consec, total := s.consecutiveFails, s.failsTotal
	s.mu.Unlock()
	s.agent.dbg.Event("", "context_summarize_failed",
		"err", errMsg, "consecutiveFails", itoa(consec),
		"failsTotal", itoa(total), "cooldownEntered", entered)
}

// noteSuccess 记录一次成功：清零连续失败计数（但不清 cooldownUntil，已在窗口内就等它自然过期）。
func (s *llmSummarizer) noteSuccess() {
	s.mu.Lock()
	s.consecutiveFails = 0
	s.mu.Unlock()
}
