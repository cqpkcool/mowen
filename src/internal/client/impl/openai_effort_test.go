package impl

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/config"
)

// TestNormalizeReasoningEffortOpenAI 锁定 openai 兼容端 reasoning_effort 归一化行为：
// maximum/max 必须收敛为 xhigh（MLX/Qwen 最高档），避免原样下发触发 HTTP 400。
func TestNormalizeReasoningEffortOpenAI(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"maximum", "xhigh"},     // 复现 worker 配置导致 400 的现场
		{"Maximum", "xhigh"},     // 大小写不敏感
		{"max", "xhigh"},         // 等价最高档
		{"xhigh", "xhigh"},       // 合法保持
		{"high", "high"},         // OpenAI 官方档保持
		{"medium", "medium"},     // 保持
		{"low", "low"},           // 保持
		{"none", "none"},         // 保持
		{"minimal", "minimal"},   // 保持
		{"ultra", "medium"},      // 未识别 → 安全降级
		{"", ""},                 // 空串不处理（留给 applyDefaults 继承默认）
	}
	for _, c := range cases {
		req := &model.ChatRequest{ReasoningEffort: c.in}
		normalizeReasoningEffortOpenAI(req)
		if req.ReasoningEffort != c.want {
			t.Errorf("normalizeReasoningEffortOpenAI(%q) = %q, want %q", c.in, req.ReasoningEffort, c.want)
		}
	}
}

// TestNewOpenAiClient_HasEffortHook 确保 openai 注册走带归一化钩子的构造器，
// 而非裸 NewOpenAiCompatClient（旧实现缺钩子导致 maximum 直达服务端 400）。
func TestNewOpenAiClient_HasEffortHook(t *testing.T) {
	c := NewOpenAiClient(config.ModelConfig{Provider: "openai", BaseURL: "http://example/v1", Model: "x"})
	if c.reqHook == nil {
		t.Fatalf("NewOpenAiClient 必须装配 reqHook")
	}
	req := &model.ChatRequest{ReasoningEffort: "maximum"}
	c.reqHook(req)
	if req.ReasoningEffort != "xhigh" {
		t.Fatalf("openai 钩子未把 maximum→xhigh: got %q", req.ReasoningEffort)
	}
}
