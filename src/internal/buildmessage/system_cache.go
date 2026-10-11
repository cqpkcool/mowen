package buildmessage

import "github.com/mowen/mowen-go/src/internal/client/model"

// SystemPromptCache hermes 式「会话级系统提示缓存」：同一 builder 实例（=一次会话）内，
// 相同系统提示复用同一个 ChatMessage 对象，使其位置与内容恒定，最大化 prompt-cache 前缀命中。
//
// 关键约束（来自 hermes 调研）：system 前缀越恒定，prompt-cache 前缀命中越多。
//
// 本项目对这条约束的落地和调研原文有一处出入，写在这里免得下一个人以为代码错了：
// hermes 把动态上下文（记忆/环境）放进 user，好让 system 段只有角色提示词一条；本项目的
// 记忆块（recall.go 的 userMemoryBlock/anchorBlock/recallBlock）和压缩块（compaction 各
// attach*）都走 model.SystemMessage，即同样是 role=system。
//
// 于是本缓存保住的只有「conv[0] 那一条对象恒定」，不是「整个 system 段恒定」：
// EnsureSystemPrefix 把缓存那条放到 conv[0]，但压缩侧的 attach* 随后还会往头部插块——
// attachWorkLedger 的插入点只跳过开头的 [历史摘要] / [原始需求]，不认角色提示词，
// 而 compactor.go 的兜底路径在 pos 越界时干脆把 pos 改回 0。实测同一节点相邻轮次里，
// 台账族能排在 persona 之前（persona 退到 #4），也能排在它之后——位置在两态之间摆。
// 正因位置不可靠，面板那条「谁造了这条消息」的判据（MessageSource）只看头部字面量、不看位置。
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
