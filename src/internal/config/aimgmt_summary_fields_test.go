package config

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// TestVerifySummaryFieldsConfigurable 护栏：本批次把原写死的「模型重试退避 / 语义摘要策略」
// 收口为可配置项（ai.agent.modelRetryBackoffMs + ai.context.summary*）。
// 此测试保证它们既出现在前端 schema/values（UI 可编辑），又能经 UpdateConfig 回环生效并落盘，
// 防止回归：曾出现字段只加了 getter、却漏加进 fields 表与 renderUserFile 的 keys 列表，
// 导致 UI 不渲染、修改不持久化。
func TestVerifySummaryFieldsConfigurable(t *testing.T) {
	c := NewAiManagementConfig(t.TempDir())
	all := c.AllConfig()
	vals := all.Obj("values")
	schema := all.Arr("schema")

	have := map[string]bool{}
	for _, it := range schema.Objects() {
		have[it.Str("name")] = true
	}

	want := []string{
		"modelRetryBackoffMs",
		"summaryMaxTokens", "summaryMaxAttempts", "summaryRetryDelaySecs",
		"summaryMinChars", "summaryFailThreshold", "summaryCooldownMs",
	}
	for _, w := range want {
		if !have[w] {
			t.Fatalf("前端 schema 缺失字段 %s（fields 表漏登记）", w)
		}
		if !vals.Has(w) {
			t.Fatalf("前端 values 缺失字段 %s", w)
		}
	}

	// 回环：UpdateConfig 写入后，SummaryPolicy / ModelRetryBackoffMs 立即生效。
	patch := jsonx.NewObject()
	patch.Put("summaryMaxTokens", 8000)
	patch.Put("summaryCooldownMs", 120000)
	patch.Put("modelRetryBackoffMs", 5000)
	c.UpdateConfig(patch)

	p := c.SummaryPolicy()
	if p.MaxTokens != 8000 {
		t.Fatalf("SummaryPolicy.MaxTokens 回环失败，got %d", p.MaxTokens)
	}
	if p.CooldownMs != 120000 {
		t.Fatalf("SummaryPolicy.CooldownMs 回环失败，got %d", p.CooldownMs)
	}
	if c.ModelRetryBackoffMs() != 5000 {
		t.Fatalf("ModelRetryBackoffMs 回环失败，got %d", c.ModelRetryBackoffMs())
	}
}
