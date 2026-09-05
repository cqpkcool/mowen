package nodes

import (
	"testing"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// TestNodeModelOverride 验证 model/tools 节点的配置正确映射为逐节点覆盖。
func TestNodeModelOverride(t *testing.T) {
	n := &loopdao.LoopNode{
		WorkSystemPrompt: "NODE-SYS",
		WorkMode:         "plan",
		WorkModelJSON:    `{"provider":"p","model":"m-x","baseUrl":"http://x"}`,
		WorkConfigJSON:   `{"tools":{"disabled":["a"]}}`,
	}
	o := NodeModelOverride(n)
	if o.SystemPrompt != "NODE-SYS" {
		t.Fatalf("SystemPrompt 应为 NODE-SYS，实际 %q", o.SystemPrompt)
	}
	if o.Mode != "plan" {
		t.Fatalf("Mode 应为 plan，实际 %q", o.Mode)
	}
	if o.Model.Model != "m-x" || o.Model.BaseURL != "http://x" {
		t.Fatalf("Model 应为 m-x/http://x，实际 %+v", o.Model)
	}
	if o.Config == nil || o.Config.Obj("tools").Arr("disabled").Str(0) != "a" {
		t.Fatalf("Config 未正确解析 tools.disabled，实际 %v", o.Config)
	}

	// 空节点 → 回落（所有覆盖项为空）。
	o2 := NodeModelOverride(&loopdao.LoopNode{})
	if o2.SystemPrompt != "" || o2.Mode != "" || o2.Model.Model != "" || o2.Config != nil {
		t.Fatalf("空节点应产生全空覆盖，实际 %+v", o2)
	}
}

// TestNodeReflectOverride 验证 judge/validate 节点的判定配置正确映射为覆盖（且不设置模式）。
// 配置源由 enableReflect 决定：true 用反思配置，false 用干活配置。
func TestNodeReflectOverride(t *testing.T) {
	// 启用独立反思：取 reflectPrompt / reflectModel。
	n := &loopdao.LoopNode{
		EnableReflect:    true,
		ReflectPrompt:    "JUDGE-SYS",
		ReflectModelJSON: `{"model":"judge-m"}`,
		WorkSystemPrompt: "WORK-SYS",
		WorkModelJSON:    `{"model":"work-m"}`,
	}
	o := NodeReflectOverride(n)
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
	o2 := NodeReflectOverride(n2)
	if o2.SystemPrompt != "WORK-SYS" {
		t.Fatalf("未启用反思时 SystemPrompt 应为 WORK-SYS，实际 %q", o2.SystemPrompt)
	}
	if o2.Model.Model != "work-m" {
		t.Fatalf("未启用反思时 Model 应为 work-m，实际 %+v", o2.Model)
	}

	// 空节点 → 全空覆盖。
	if ro := NodeReflectOverride(&loopdao.LoopNode{}); ro.SystemPrompt != "" || ro.Model.Model != "" {
		t.Fatalf("空判定节点应产生全空覆盖，实际 %+v", ro)
	}
}
