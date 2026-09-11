package impl

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/config"
)

// NewOpenAiClient 构造 OpenAI 兼容客户端，并挂接 reasoning_effort 归一化钩子。
//
// 与 DeepSeek 类似，通用 OpenAI 兼容服务端（Qwen / MLX / vLLM 等本地推理服务）
// 对 reasoning_effort 取值有各自白名单：例如 MLX 部署的 Qwen 仅接受
// {xhigh, medium, low}，而 UI 统一以 "maximum" 表示「最高强度」。
// 若不归一化，"maximum" 会原样下发 → 服务端返回 HTTP 400 → 整轮 agent loop 判 error → 任务 failed。
// 这里在发送前把 UI 口径映射到目标服务端接受的取值，从根上消除该 400。
func NewOpenAiClient(cfg config.ModelConfig) *OpenAiCompatClient {
	c := NewOpenAiCompatClient(cfg)
	c.kindValue = "openai"
	c.reqHook = normalizeReasoningEffortOpenAI
	return c
}

// normalizeReasoningEffortOpenAI 通用 OpenAI 兼容服务端的 reasoning_effort 归一化：
//   - maximum / max → xhigh（MLX/Qwen 最高档，对齐 UI「最高强度」语义）
//   - low / medium / high / xhigh / none / minimal 保持原值
//   - 其他未识别值 → medium（最安全的通用档，几乎所有服务端都接受）
//
// 注：未知提供方（provider 不在注册表）会回落到默认 openai 实现，
// 因此该钩子同样覆盖一切「自定义 baseUrl 的 OpenAI 兼容服务」。
func normalizeReasoningEffortOpenAI(req *model.ChatRequest) {
	if req == nil || req.ReasoningEffort == "" {
		return
	}
	e := strings.ToLower(strings.TrimSpace(req.ReasoningEffort))
	switch e {
	case "maximum", "max":
		req.ReasoningEffort = "xhigh"
	case "none", "minimal", "low", "medium", "high", "xhigh":
		// 合法，保持
	default:
		req.ReasoningEffort = "medium"
	}
}
