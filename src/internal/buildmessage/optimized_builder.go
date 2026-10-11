package buildmessage

import "github.com/mowen/mowen-go/src/internal/client/model"

// OptimizedBuilder MessageBuilder 的最优实现（对齐调研 §8 最优选型 = grok-build）。
//
// 组合三家之长：
//   - grok-build：归一化为纯函数，工具对用 repairOrphanToolPairs 保证不拆散（snap_to_safe_boundary）；
//   - hermes：会话级系统提示缓存（SystemPromptCache），保住 conv[0] 那条角色提示词的恒定；
//     记忆块与压缩块在本项目仍是 system 角色（见 SystemPromptCache 的注释），别照抄 hermes 口径；
//   - codex：共享引用 + 惰性归一化（组装不压缩，只做轻量 repair + 拼装）。
//
// 「压缩 + 归一化」的 BuildContext 已迁到 internal/compaction（Service.BuildContext）：
// 压缩是重操作、只在安全边界上跑一次，组装是每轮模型调用前都要跑的轻操作，两者不再共用一个对象。
type OptimizedBuilder struct {
	sysCache *SystemPromptCache
}

// NewOptimizedBuilder 构造组装底座。
func NewOptimizedBuilder() *OptimizedBuilder {
	return &OptimizedBuilder{sysCache: NewSystemPromptCache()}
}

// BuildRequest 对当前（含循环内生成）消息做轻量归一化并组装为模型请求（无压缩）。
func (b *OptimizedBuilder) BuildRequest(messages []model.ChatMessage, req Request) (*model.ChatRequest, error) {
	// 轻量归一化（不压缩）
	normalized, _ := Normalize(messages, "", req.Model.SupportsImages)
	// 系统提示：会话级缓存单例（hermes）
	sysMsg := b.sysCache.Get(req.SystemPrompt)
	// 前置注入（去重/替换已有 system）
	out := EnsureSystemPrefix(normalized, sysMsg)
	return &model.ChatRequest{
		Model:           req.Model.Model,
		Messages:        out,
		Tools:           req.ToolSpecs,
		ToolChoice:      req.ToolChoice,
		Temperature:     req.Model.Temperature,
		MaxTokens:       req.Model.MaxTokens,
		Thinking:        req.Model.Thinking,
		ReasoningEffort: req.Model.ReasoningEffort,
		Stream:          req.Model.Stream,
	}, nil
}
