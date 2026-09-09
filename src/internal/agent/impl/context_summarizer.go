package impl

import (
	"strings"
	"sync"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/impl"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/client/spi"
)

// summarizationSystemPrompt 语义压缩提示词：把中段对话凝练为「事实/决策/约束/待办」摘要，
// 丢弃冗余过程，保留可继续任务所需的关键信息（对应 grok-build separate_prior_user_queries 思想）。
const summarizationSystemPrompt = `You are a context-compression engine. Condense the provided conversation middle (between the preserved head and tail) into a concise summary in the same language as the conversation (prefer Chinese). Preserve: key facts discovered, decisions made, user constraints/requirements (verbatim if critical), tool results that changed state, and any pending tasks / next steps. Drop: redundant chatter, raw tool outputs already covered, duplicate content. Output ONLY the summary text, with no preamble or markdown fences.`

// summaryMaxTokens 摘要本身的最大长度：收紧以控成本与延迟，且不影响主任务配置。
const summaryMaxTokens = 2000

// llmSummarizer 用模型自身（或等价模型）对中段做语义摘要，实现「压缩 = 凝练而非丢旧」（P0）。
//
// 关键护栏（不变量：绝不因摘要失败打断主流程）：
//   - 任何错误 / 空结果一律返回 ""，压缩器据此保持中段原样（enforceBudget 再兜底丢旧）；
//   - 单次失败后本会话熔断（disabled），避免每轮空转一次失败的模型调用（与 maybeCompactContext 的冷却互补）；
//   - 摘要请求收紧 maxTokens、关闭 thinking、不发送图片，独立成一次轻量同步调用。
type llmSummarizer struct {
	agent    *DefaultAgent
	req      *agentsvc.AgentRequest
	client   spi.ModelClient
	mu       sync.Mutex
	disabled bool // 单次失败后本会话禁用，避免反复空转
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
	return &llmSummarizer{agent: agent, req: req, client: client}
}

// Summarize 对中段消息做语义摘要；失败 / 空 / 已熔断则返 ""（调用方放弃摘要、保持原样）。
func (s *llmSummarizer) Summarize(middle []model.ChatMessage) string {
	if s == nil || s.agent == nil || len(middle) == 0 {
		return ""
	}
	s.mu.Lock()
	if s.disabled {
		s.mu.Unlock()
		return ""
	}
	s.mu.Unlock()

	// 收紧模型规格：小 maxTokens、关闭 thinking、不发送图片（图片对摘要价值低且费 token），提速并控成本。
	sumModel := s.req.Model
	sumModel.MaxTokens = summaryMaxTokens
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
	resp, err := s.client.Chat(cr)
	if err != nil {
		s.mu.Lock()
		s.disabled = true
		s.mu.Unlock()
		s.agent.dbg.Event("", "context_summarize_failed", "err", err.Error())
		return ""
	}
	summary := strings.TrimSpace(resp.Content)
	if summary == "" {
		return ""
	}
	return summary
}
