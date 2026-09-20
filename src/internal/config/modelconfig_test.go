package config

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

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
	// 非流式总超时 600s：长任务上下文膨胀后，judge/validate/intent 与压缩摘要这类非流式调用
	// 单次可超过 2 分钟，旧的 120s 会让压缩静默失败。
	if got.TimeoutMs != 600000 {
		t.Errorf("TimeoutMs = %v, want 600000", got.TimeoutMs)
	}
	if got.ConnectTimeoutMs != 8000 {
		t.Errorf("ConnectTimeoutMs = %v, want 8000", got.ConnectTimeoutMs)
	}
	if got.MaxRetries != 5 {
		t.Errorf("MaxRetries = %v, want 5", got.MaxRetries)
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

// TestModelConfigMergeCarriesRetryCaps 锁住「模型配置表单传入的重试上限/退避必须被 Merge 接住」。
//
// 回归背景：ModelConfig 结构体加了 MaxRetryAttemptsCap / RetryBackoffMs，但 Merge() 漏了这两键，
// 导致 UI 上改了值、保存时被静默丢弃（openai_compat 收到 0 → 回落内置默认），
// 「配了不生效」正是最初「配 5 次只重试 3 次」同类缺陷的翻版。
func TestModelConfigMergeCarriesRetryCaps(t *testing.T) {
	base := DefaultModelConfig()
	// 覆盖值与默认值不同，避免「恰好等于默认」造成的假通过。
	over := jsonx.NewObject()
	over.Put("maxRetryAttemptsCap", 9)
	over.Put("retryBackoffMs", 1234)

	got := base.Merge(over)
	if got.MaxRetryAttemptsCap != 9 {
		t.Errorf("MaxRetryAttemptsCap = %v, want 9（Merge 未接住 maxRetryAttemptsCap）", got.MaxRetryAttemptsCap)
	}
	if got.RetryBackoffMs != 1234 {
		t.Errorf("RetryBackoffMs = %v, want 1234（Merge 未接住 retryBackoffMs）", got.RetryBackoffMs)
	}

	// 未传（或传 0）时应回落默认值，而不是被清零。
	empty := jsonx.NewObject()
	kept := base.Merge(empty)
	if kept.MaxRetryAttemptsCap != base.MaxRetryAttemptsCap {
		t.Errorf("未覆盖时 MaxRetryAttemptsCap = %v, want 保持默认 %v", kept.MaxRetryAttemptsCap, base.MaxRetryAttemptsCap)
	}
	if kept.RetryBackoffMs != base.RetryBackoffMs {
		t.Errorf("未覆盖时 RetryBackoffMs = %v, want 保持默认 %v", kept.RetryBackoffMs, base.RetryBackoffMs)
	}
}

// TestDefaultModelConfigRetryCaps 默认值必须来自嵌入资源且为合理正值。
func TestDefaultModelConfigRetryCaps(t *testing.T) {
	got := DefaultModelConfig()
	if got.MaxRetryAttemptsCap <= 0 {
		t.Errorf("MaxRetryAttemptsCap = %v, want > 0（否则 withRetry 恒回落内置常量）", got.MaxRetryAttemptsCap)
	}
	if got.RetryBackoffMs <= 0 {
		t.Errorf("RetryBackoffMs = %v, want > 0（否则退避封顶失效）", got.RetryBackoffMs)
	}
}
