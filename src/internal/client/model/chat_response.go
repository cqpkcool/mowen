package model

import "github.com/mowen/mowen-go/src/internal/jsonx"

// FinishToolCalls 结束原因「模型声明它这轮就在调工具」。取值是 OpenAI 兼容协议
// 那一份字面量，DeepSeek 与局域网网关实测都回这个词。
// 读它的是下面那条判据，这里单独成名是为了让协议字面量只有一处出处。
const FinishToolCalls = "tool_calls"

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
func (r ChatResponse) Truncated() bool { return equalFold(r.FinishReason, FinishLength) }

// AnnouncedToolCalls 模型自报了「这轮在调工具」，却没有交出任何一枚可执行的调用。
//
// 判据取「结束原因说了 tool_calls」AND「可执行调用为空」这两件同时成立，缺一条都不算：
//   - 只看结束原因：残缺 arguments 已被 DropCorruptToolCalls 摘掉，那种调用是真发出去了、
//     只是被截断，另有那条提示负责（见 loop_session 里 dropped>0 那一支）。
//   - 只看调用为空：模型答完就停时同样为空，那是正常收尾。
//
// 为什么这条不能继续没人读：finish_reason 此前在本仓只进追踪存档与文案，路由一律看
// len(ToolCalls)。于是「声明要调工具、实际没交」在每一层都长得像「答完了」——这一轮直接
// 结束、画布节点拿到空文本，用户看到的是一句话都不差的假完成。
func (r ChatResponse) AnnouncedToolCalls() bool {
	return equalFold(r.FinishReason, FinishToolCalls) && !r.HasToolCalls()
}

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

// FinishLength 结束原因「撞到 max_tokens 被截断」。
const FinishLength = "length"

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
