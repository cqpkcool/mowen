package model

import "github.com/mowen/mowen-go/src/internal/jsonx"

// ChatRequest 模型层值对象：/chat/completions 请求。
type ChatRequest struct {
	Model           string
	Messages        []ChatMessage
	Tools           jsonx.Array // 原生工具声明 JSON 数组
	ToolChoice      string
	Temperature     float64
	MaxTokens       int
	Stream          bool
	Thinking        bool
	ReasoningEffort string
}

// ToJSON 序列化请求体。notice 消息只用于前端展示，绝不能进入模型上下文。
func (r ChatRequest) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("model", r.Model)
	arr := jsonx.NewArray()
	for _, m := range r.Messages {
		if m.Role == RoleNotice {
			continue
		}
		arr.Add(m.ToAPIForRequest(r.Thinking))
	}
	o.Put("messages", arr)
	if r.Tools != nil && len(r.Tools) > 0 {
		o.Put("tools", r.Tools)
		tc := r.ToolChoice
		if tc == "" {
			tc = "auto"
		}
		o.Put("tool_choice", tc)
	}
	o.Put("temperature", r.Temperature)
	if r.MaxTokens > 0 {
		o.Put("max_tokens", r.MaxTokens)
	}
	o.Put("stream", r.Stream)
	if r.Thinking {
		think := jsonx.NewObject()
		think.Put("type", "enabled")
		o.Put("thinking", think)
	}
	// 推理强度分级：仅在不指定时跳过；空串视为「不指定」。
	if r.ReasoningEffort != "" {
		o.Put("reasoning_effort", r.ReasoningEffort)
	}
	if r.Stream {
		opt := jsonx.NewObject()
		opt.Put("include_usage", true)
		o.Put("stream_options", opt)
	}
	return o
}
