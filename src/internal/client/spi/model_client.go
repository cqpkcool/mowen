// Package spi 模型层：模型客户端接口（OpenAI 兼容实现 / DeepSeek 实现 / 本地模拟实现）。
package spi

import (
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// StreamListener 流式增量回调。
type StreamListener interface {
	// OnContent 文本增量。
	OnContent(delta string)
	// OnReasoning 思维链增量。
	OnReasoning(delta string)
	// OnToolCallDelta 某 index 处工具调用的当前快照（累积中）。
	OnToolCallDelta(index int, snapshot model.ToolCall)
	// Cancelled 是否被取消（由调用方驱动，读流时实时检查）。
	Cancelled() bool
}

// NopStreamListener 空实现，可直接嵌入使用（等价于 Java 的 default 方法）。
type NopStreamListener struct{}

func (NopStreamListener) OnContent(string)                      {}
func (NopStreamListener) OnReasoning(string)                    {}
func (NopStreamListener) OnToolCallDelta(int, model.ToolCall)   {}
func (NopStreamListener) Cancelled() bool                      { return false }

// ModelClient 模型客户端接口（OpenAI 兼容 / DeepSeek / 本地模拟）。
type ModelClient interface {
	// Kind 供应商标识（openai / deepseek / mock）。
	Kind() string
	// Model 当前使用的模型名。
	Model() string
	// Chat 非流式调用。
	Chat(req *model.ChatRequest) (*model.ChatResponse, error)
	// ChatStream 流式调用。
	ChatStream(req *model.ChatRequest, listener StreamListener) (*model.ChatResponse, error)
	// ListModels 探活 / 模型列表。
	ListModels() (jsonx.Object, error)
}
