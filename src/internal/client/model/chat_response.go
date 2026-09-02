package model

import "github.com/mowen/mowen-go/src/internal/jsonx"

// ChatResponse 模型层值对象：模型一次回复的归一化结果。
type ChatResponse struct {
	Content          string
	Reasoning        string
	ToolCalls        []ToolCall
	FinishReason     string
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
	LatencyMs        int64
}

// HasToolCalls 是否携带工具调用。
func (r ChatResponse) HasToolCalls() bool { return len(r.ToolCalls) > 0 }

// Truncated 本次回复是否因达到 max_tokens 而被硬截断。
// 截断不等于任务完成：主循环必须据此提示模型续写，而不能当作正常结束。
func (r ChatResponse) Truncated() bool { return equalFold(r.FinishReason, "length") }

// DropCorruptToolCalls 移除参数被截断成非法 JSON 的工具调用，返回移除数量。
func (r *ChatResponse) DropCorruptToolCalls() int {
	before := len(r.ToolCalls)
	kept := r.ToolCalls[:0]
	for _, tc := range r.ToolCalls {
		if tc.ArgsValid() {
			kept = append(kept, tc)
		}
	}
	r.ToolCalls = kept
	return before - len(r.ToolCalls)
}

// ToAssistantMessage 转为一条 assistant ChatMessage。
func (r ChatResponse) ToAssistantMessage() ChatMessage {
	m := AssistantMessage(r.Content, r.ToolCalls)
	m.Reasoning = r.Reasoning
	return m
}

// UsageJSON 用量 JSON。
func (r ChatResponse) UsageJSON() jsonx.Object {
	u := jsonx.NewObject()
	u.Put("promptTokens", r.PromptTokens)
	u.Put("completionTokens", r.CompletionTokens)
	u.Put("totalTokens", r.TotalTokens)
	u.Put("latencyMs", r.LatencyMs)
	return u
}

// ToJSON 对外 JSON。
func (r ChatResponse) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("content", r.Content)
	o.Put("reasoning", r.Reasoning)
	tcs := jsonx.NewArray()
	for _, tc := range r.ToolCalls {
		tcs.Add(tc.ToJSON())
	}
	o.Put("toolCalls", tcs)
	o.Put("finishReason", r.FinishReason)
	o.Put("usage", r.UsageJSON())
	return o
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if 'A' <= ca && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if 'A' <= cb && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}
