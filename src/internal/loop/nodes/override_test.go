package nodes

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/config"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// emptyWorkerModel 返回一个空的 worker 模型配置（用于测试）。
func emptyWorkerModel() config.ModelConfig {
	return config.ModelConfig{}
}

// TestNodeModelOverride 验证 model/tools 节点的配置正确映射为逐节点覆盖。
// 核心约定：模型字段（o.Model）永远不设置——model/tools 节点始终跟随 worker 当前生效模型，
// WorkModelJSON 仅是创建时的信息拷贝，不做运行时覆盖。
func TestNodeModelOverride(t *testing.T) {
	n := &loopdao.LoopNode{
		WorkSystemPrompt: "NODE-SYS",
		WorkMode:         "plan",
		WorkModelJSON:    `{"provider":"p","model":"m-x","baseUrl":"http://x"}`,
		WorkConfigJSON:   `{"tools":{"disabled":["a"]}}`,
	}
	o := NodeModelOverride(n, emptyWorkerModel())
	if o.SystemPrompt != "NODE-SYS" {
		t.Fatalf("SystemPrompt 应为 NODE-SYS，实际 %q", o.SystemPrompt)
	}
	if o.Mode != "plan" {
		t.Fatalf("Mode 应为 plan，实际 %q", o.Mode)
	}
	// 【核心断言】模型永不覆盖——无论节点 WorkModelJSON 写了什么。
	if o.Model.Model != "" {
		t.Fatalf("Model 应始终为空（不覆盖），实际 %+v", o.Model)
	}
	if o.Config == nil || o.Config.Obj("tools").Arr("disabled").Str(0) != "a" {
		t.Fatalf("Config 未正确解析 tools.disabled，实际 %v", o.Config)
	}

	// 空节点 → 回落（所有覆盖项为空）。
	o2 := NodeModelOverride(&loopdao.LoopNode{}, emptyWorkerModel())
	if o2.SystemPrompt != "" || o2.Mode != "" || o2.Model.Model != "" || o2.Config != nil {
		t.Fatalf("空节点应产生全空覆盖，实际 %+v", o2)
	}
}

// TestNodeModelOverride_NeverOverridesModel 验证无论节点 WorkModelJSON 与 worker 模型是否相同，
// 模型字段永远不被覆盖（这是修复「改 worker 模型不生效」的核心行为）。
func TestNodeModelOverride_NeverOverridesModel(t *testing.T) {
	workerCfg := config.ModelConfig{
		Provider: "openai",
		Model:    "Qwen3.8-Flash-Next",
		BaseURL:  "http://localhost:8080/v1",
	}

	// 场景 1：节点模型与 worker 完全一致 → 不覆盖（之前的行为，仍然正确）。
	n1 := &loopdao.LoopNode{
		WorkModelJSON: `{"provider":"openai","model":"Qwen3.8-Flash-Next","baseUrl":"http://localhost:8080/v1"}`,
	}
	o1 := NodeModelOverride(n1, workerCfg)
	if o1.Model.Model != "" {
		t.Fatalf("场景1 失败：不应覆盖 Model，实际 %+v", o1.Model)
	}

	// 场景 2：节点模型与 worker 不同（陈旧快照）→ 仍不覆盖（修复核心：不再用旧值覆盖 worker 新配置）。
	n2 := &loopdao.LoopNode{
		WorkModelJSON: `{"provider":"openai","model":"Qwen3.6-35B-A3B","baseUrl":"http://localhost:8080/v1"}`,
	}
	o2 := NodeModelOverride(n2, workerCfg)
	if o2.Model.Model != "" {
		t.Fatalf("场景2 失败：陈旧快照不应覆盖 Model，实际 %+v", o2.Model)
	}

	// 场景 3：节点 WorkModelJSON 为空 → 自然不覆盖。
	n3 := &loopdao.LoopNode{}
	o3 := NodeModelOverride(n3, workerCfg)
	if o3.Model.Model != "" {
		t.Fatalf("场景3 失败：空 WorkModelJSON 不应产生 Model，实际 %+v", o3.Model)
	}
}

// TestNodeReflectOverride 验证 judge/validate 节点的判定配置正确映射为覆盖（且不设置模式）。
// 配置源由 enableReflect 决定：true 用反思配置，false 用干活配置。
// 注意：NodeReflectOverride 的模型覆盖逻辑保留原行为（reflect 模型是独立意图字段）。
func TestNodeReflectOverride(t *testing.T) {
	// 启用独立反思：取 reflectPrompt / reflectModel。
	n := &loopdao.LoopNode{
		EnableReflect:    true,
		ReflectPrompt:    "JUDGE-SYS",
		ReflectModelJSON: `{"model":"judge-m"}`,
		WorkSystemPrompt: "WORK-SYS",
		WorkModelJSON:    `{"model":"work-m"}`,
	}
	o := NodeReflectOverride(n, emptyWorkerModel())
	if o.SystemPrompt != "JUDGE-SYS" {
		t.Fatalf("启用反思时 SystemPrompt 应为 JUDGE-SYS，实际 %q", o.SystemPrompt)
	}
	if o.Model.Model != "judge-m" {
		t.Fatalf("启用反思时 Model 应为 judge-m，实际 %+v", o.Model)
	}
	if o.Mode != "" {
		t.Fatalf("reflect 覆盖不应设置 Mode，实际 %q", o.Mode)
	}

	// 未启用独立反思：回落干活配置（即便传了反思配置也忽略）。
	n2 := &loopdao.LoopNode{
		EnableReflect:    false,
		ReflectPrompt:    "JUDGE-SYS",
		ReflectModelJSON: `{"model":"judge-m"}`,
		WorkSystemPrompt: "WORK-SYS",
		WorkModelJSON:    `{"model":"work-m"}`,
	}
	o2 := NodeReflectOverride(n2, emptyWorkerModel())
	if o2.SystemPrompt != "WORK-SYS" {
		t.Fatalf("未启用反思时 SystemPrompt 应为 WORK-SYS，实际 %q", o2.SystemPrompt)
	}
	if o2.Model.Model != "work-m" {
		t.Fatalf("未启用反思时 Model 应为 work-m，实际 %+v", o2.Model)
	}

	// 空节点 → 全空覆盖。
	if ro := NodeReflectOverride(&loopdao.LoopNode{}, emptyWorkerModel()); ro.SystemPrompt != "" || ro.Model.Model != "" {
		t.Fatalf("空判定节点应产生全空覆盖，实际 %+v", ro)
	}
}

// TestModelsEqual 验证模型身份比较逻辑（仍被 NodeReflectOverride 使用）。
func TestModelsEqual(t *testing.T) {
	a := config.ModelConfig{Provider: "openai", Model: "gpt-4", BaseURL: "http://x/v1"}
	b := config.ModelConfig{Provider: "openai", Model: "gpt-4", BaseURL: "http://x/v1"}
	if !modelsEqual(a, b) {
		t.Fatal("相同模型应相等")
	}
	b.Model = "gpt-3.5"
	if modelsEqual(a, b) {
		t.Fatal("不同 model 应不相等")
	}
	b.Model = "gpt-4"
	b.Provider = "anthropic"
	if modelsEqual(a, b) {
		t.Fatal("不同 provider 应不相等")
	}
}
