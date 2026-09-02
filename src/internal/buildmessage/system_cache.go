package buildmessage

import "github.com/mowen/mowen-go/src/internal/client/model"

// SystemPromptCache hermes 式「会话级系统提示缓存」：同一 builder 实例（=一次会话）内，
// 相同系统提示复用同一个 ChatMessage 对象，使其位置与内容恒定，最大化 prompt-cache 前缀命中。
//
// 关键约束（来自 hermes 调研）：动态上下文（skills/环境/记忆）注入 user 而非 system，
// 正是为了让 system 前缀恒定不被改写。本缓存保证 system 消息对象在整会话中完全一致。
type SystemPromptCache struct {
	cached map[string]model.ChatMessage
}

// NewSystemPromptCache 构造。
func NewSystemPromptCache() *SystemPromptCache {
	return &SystemPromptCache{cached: make(map[string]model.ChatMessage)}
}

// Get 取（或首次构建）系统提示消息。相同 prompt 始终返回同一对象。
// breakpoint 预留给支持 prompt-cache 断点的模型（如 Anthropic）；当前 OpenAI 路径下为 no-op。
func (c *SystemPromptCache) Get(prompt string) model.ChatMessage {
	if prompt == "" {
		return model.ChatMessage{}
	}
	if m, ok := c.cached[prompt]; ok {
		return m
	}
	m := model.SystemMessage(prompt)
	c.cached[prompt] = m
	return m
}
