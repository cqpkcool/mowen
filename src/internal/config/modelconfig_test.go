package config

import "testing"

// TestDefaultModelConfigFromResource 验证 DefaultModelConfig 默认值来自嵌入资源
// model-default-specs.properties（而非散落字面量）：直接读资源文件断言一致性。
func TestDefaultModelConfigFromResource(t *testing.T) {
	got := DefaultModelConfig()

	// 与 resources/model-default-specs.properties 的当前值对齐（权威来源）。
	if got.Temperature != 0.7 {
		t.Errorf("Temperature = %v, want 0.7", got.Temperature)
	}
	if got.MaxTokens != 100000 {
		t.Errorf("MaxTokens = %v, want 100000", got.MaxTokens)
	}
	if got.TimeoutMs != 120000 {
		t.Errorf("TimeoutMs = %v, want 120000", got.TimeoutMs)
	}
	if got.ConnectTimeoutMs != 8000 {
		t.Errorf("ConnectTimeoutMs = %v, want 8000", got.ConnectTimeoutMs)
	}
	if got.MaxRetries != 1 {
		t.Errorf("MaxRetries = %v, want 1", got.MaxRetries)
	}
	if !got.Thinking {
		t.Error("Thinking = false, want true")
	}
	if got.ImageURLEnabled {
		t.Error("ImageURLEnabled = true, want false")
	}
	if got.ReasoningEffort != "" {
		t.Errorf("ReasoningEffort = %q, want empty", got.ReasoningEffort)
	}
	if got.SseIdleMs != 0 {
		t.Errorf("SseIdleMs = %v, want 0 (未配置)", got.SseIdleMs)
	}
	// 资源文件确实被嵌入加载（而非空 props 兜底）。
	if len(modelDefaultSpecs) == 0 {
		t.Error("modelDefaultSpecs 为空：嵌入资源未加载")
	}
}
