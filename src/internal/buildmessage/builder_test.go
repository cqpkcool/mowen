package buildmessage

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// ---- 归一化：孤儿工具对修复 ----

func TestRepairOrphanToolPairs_StubMissing(t *testing.T) {
	in := []model.ChatMessage{
		model.UserMessage("hi"),
		model.AssistantMessage("let me call", []model.ToolCall{{ID: "c1", Name: "ls", Arguments: "{}"}}),
		model.UserMessage("next"),
	}
	out, fixed := repairOrphanToolPairs(in)
	if fixed != 1 {
		t.Fatalf("期望补 1 个缺失工具结果，实际 fixed=%d", fixed)
	}
	// assistant 之后应紧跟一条 tool 结果（stub）
	if out[1].Role != model.RoleAssistant {
		t.Fatalf("out[1] 应为 assistant")
	}
	if out[2].Role != model.RoleTool || out[2].ToolCallID != "c1" {
		t.Fatalf("out[2] 应为 c1 的 stub tool 结果，实际 %+v", out[2])
	}
}

func TestRepairOrphanToolPairs_DropOrphanResult(t *testing.T) {
	in := []model.ChatMessage{
		model.UserMessage("hi"),
		model.ToolMessage("ghost", "x", "orphan result"),
	}
	out, fixed := repairOrphanToolPairs(in)
	if fixed != 1 {
		t.Fatalf("期望丢弃 1 个孤儿结果，实际 fixed=%d", fixed)
	}
	for _, m := range out {
		if m.Role == model.RoleTool {
			t.Fatalf("不应保留孤儿 tool 结果: %+v", m)
		}
	}
}

// ---- 归一化：合并相邻 user ----

func TestMergeConsecutiveUsers(t *testing.T) {
	in := []model.ChatMessage{
		model.UserMessage("a"),
		model.UserMessage("b"),
		model.AssistantMessage("ok", nil),
		model.UserMessage("c"),
	}
	out := mergeConsecutiveUsers(in)
	if len(out) != 3 {
		t.Fatalf("期望 3 条，实际 %d", len(out))
	}
	if out[0].Content != "a\n\nb" {
		t.Fatalf("前两条 user 应合并，实际 %q", out[0].Content)
	}
}

// ---- 归一化：多模态降级 ----

func TestMultimodalDowngrade(t *testing.T) {
	in := []model.ChatMessage{
		model.UserMessage("see"),
	}
	in[0].Images = []model.ImageRef{{URL: "http://x/y.png"}}
	out := multimodalDowngrade(in)
	if len(out[0].Images) != 0 {
		t.Fatalf("图片应被剥离")
	}
	if !strings.Contains(out[0].Content, "已移除 1 张图片") {
		t.Fatalf("应有降级说明，实际 %q", out[0].Content)
	}
}

func TestOptimizedBuilder_BuildRequestInjectsSystemOnce(t *testing.T) {
	b := NewOptimizedBuilder()
	conv := []model.ChatMessage{
		model.UserMessage("q1"),
		model.AssistantMessage("a1", nil),
	}
	req := Request{SystemPrompt: "SYS", Model: ModelSpec{Model: "m", SupportsImages: true}}
	cr1, err := b.BuildRequest(conv, req)
	if err != nil {
		t.Fatal(err)
	}
	cr2, err := b.BuildRequest(conv, req)
	if err != nil {
		t.Fatal(err)
	}
	for _, cr := range []*model.ChatRequest{cr1, cr2} {
		if len(cr.Messages) == 0 || cr.Messages[0].Role != model.RoleSystem {
			t.Fatalf("首条应为 system")
		}
		if cr.Messages[0].Content != "SYS" {
			t.Fatalf("系统提示内容应为 SYS")
		}
		// system 只出现一次
		cnt := 0
		for _, m := range cr.Messages {
			if m.Role == model.RoleSystem {
				cnt++
			}
		}
		if cnt != 1 {
			t.Fatalf("系统提示应只出现一次，实际 %d", cnt)
		}
	}
	// 缓存命中：两次系统消息对象内容一致（hermes 式稳定前缀）
	if cr1.Messages[0].Content != cr2.Messages[0].Content {
		t.Fatalf("系统提示应在多次调用间保持稳定")
	}
}

func TestOptimizedBuilder_BuildRequestRepairsOrphans(t *testing.T) {
	b := NewOptimizedBuilder()
	// 带一个无结果的 tool_call（模拟刚生成的 assistant 尚未补结果前的脏数据）
	conv := []model.ChatMessage{
		model.UserMessage("q"),
		model.AssistantMessage("let me", []model.ToolCall{{ID: "z1", Name: "f", Arguments: "{}"}}),
	}
	cr, err := b.BuildRequest(conv, Request{SystemPrompt: "S", Model: ModelSpec{SupportsImages: true}})
	if err != nil {
		t.Fatal(err)
	}
	// assistant 之后应紧跟补的 stub tool 结果（保证不破 OpenAI 约束）
	hasStub := false
	for i, m := range cr.Messages {
		if m.Role == model.RoleAssistant && m.HasToolCalls() {
			if i+1 < len(cr.Messages) && cr.Messages[i+1].Role == model.RoleTool {
				hasStub = true
			}
		}
	}
	if !hasStub {
		t.Fatalf("BuildRequest 应为缺失工具结果补 stub")
	}
}

// TestToolChoicePassthrough 验证 Request.ToolChoice 透传到 ChatRequest（强制 function calling 用 "required"）。
func TestToolChoicePassthrough(t *testing.T) {
	b := NewBuilder()
	cr, err := b.BuildRequest(
		[]model.ChatMessage{model.UserMessage("hi")},
		Request{
			Model:      ModelSpec{Model: "gpt", MaxTokens: 8192},
			ToolChoice: "required",
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if cr.ToolChoice != "required" {
		t.Fatalf("ToolChoice 应透传 required，实际=%q", cr.ToolChoice)
	}
	if cr.Model != "gpt" || cr.MaxTokens != 8192 {
		t.Fatalf("模型规格应透传")
	}
	// 空 ToolChoice 不设置（下游序列化默认 auto），保证 worker 路径行为不变
	cr2, _ := b.BuildRequest([]model.ChatMessage{model.UserMessage("hi")}, Request{Model: ModelSpec{Model: "gpt"}})
	if cr2.ToolChoice != "" {
		t.Fatalf("空 ToolChoice 应保持空串，实际=%q", cr2.ToolChoice)
	}
}

// TestToolChoicePassthrough2 验证带工具的 request 正常携带 tool specs。
func TestToolChoicePassthrough2(t *testing.T) {
	b := NewBuilder()
	toolSpecs := jsonx.NewArray()
	toolSpecs.Add(jsonx.NewObject().Put("type", "function"))
	cr, err := b.BuildRequest(
		[]model.ChatMessage{model.UserMessage("hi")},
		Request{Model: ModelSpec{Model: "gpt", MaxTokens: 8192}, ToolSpecs: toolSpecs, ToolChoice: "required"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if cr.ToolChoice != "required" || cr.Tools == nil || cr.Tools.Size() != 1 {
		t.Fatalf("ToolChoice 与 ToolSpecs 应同时透传")
	}
}
