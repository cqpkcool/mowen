package impl

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/config"
)

// DeepSeek 官方客户端（独立构造器）。
//
// DeepSeek 的 /chat/completions 与 /models 接口与 OpenAI 协议兼容，
// 因此直接复用 OpenAiCompatClient 的通用协议处理
// （reasoning_content thinking 模式、tool_calls 增量合并、XML 兜底解析）。
//
// 独立成构造器（而非在注册表里直接复用 OpenAiCompatClient）是为了：
//   - kind 恒为 deepseek，保证状态栏 / 调用追踪中的 provider 字段准确；
//   - 为 DeepSeek 特有行为（默认端点、reasoner 系列）预留独立扩展点。
func NewDeepSeekClient(cfg config.ModelConfig) *OpenAiCompatClient {
	c := NewOpenAiCompatClient(cfg)
	c.kindValue = "deepseek"
	c.reqHook = normalizeReasoningEffort
	return c
}

// DeepSeek 官方默认端点（仅作兜底展示，真实调用始终以配置 baseUrl 为准）。
const DeepSeekDefaultBaseURL = "https://api.deepseek.com"

// validEffort DeepSeek 的 reasoning_effort 合法取值集合。
var validEffort = map[string]bool{
	"none": true, "minimal": true, "low": true, "medium": true,
	"high": true, "xhigh": true, "max": true,
}

// normalizeReasoningEffort DeepSeek 对 reasoning_effort 取值校验比 OpenAI 严格：
// 它不接受 maximum（OpenAI o-series 的命名），只接受 max。
// 配置界面统一以 "maximum" 表示「最高强度」，这里在发送前归一化为 DeepSeek 接受的 "max"。
func normalizeReasoningEffort(req *model.ChatRequest) {
	if req == nil || req.ReasoningEffort == "" {
		return
	}
	e := strings.ToLower(strings.TrimSpace(req.ReasoningEffort))
	switch e {
	case "maximum":
		req.ReasoningEffort = "max" // maximum → max（DeepSeek 等价最高档）
	case "none", "minimal", "low", "medium", "high", "xhigh", "max":
		// 合法，保持
	default:
		req.ReasoningEffort = "medium" // 其他未识别值降级，避免再次 400
	}
}
