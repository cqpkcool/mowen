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
	// SerialToolExecution 向模型声明「本仓一次只执行一枚工具调用」，序列化时发
	// parallel_tool_calls=false。这一位只由共同漏斗 buildChatRequest 置，执行侧真改成并行时必须一并撤掉。
	//
	// 为什么非发不可：OpenAI 兼容协议把这个开关的缺省定成允许并行，而执行侧
	// （DefaultAgent.handleToolCalls 的那个 for range toolCalls）是逐条串行、每条跑完才回喂一次结果。
	// 两边各说一遍话时的代价不是报错，是顺序：模型以为这组调用同时在发生，于是把「先看再点」
	// 写成同一轮里的两枚调用，而实际执行时后一枚看到的是前一枚动作之前的画面——
	// 桌面那一路（移动→点击、截图→判坐标）正是这个形状。
	SerialToolExecution bool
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
		// 只在带工具时发这一位：无工具的请求带上它，严格的端点会当成无效参数。
		if r.SerialToolExecution {
			o.Put("parallel_tool_calls", false)
		}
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
