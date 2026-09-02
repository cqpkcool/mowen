package buildmessage

import "github.com/mowen/mowen-go/src/internal/client/model"

// OptimizedBuilder MessageBuilder 的最优实现（对齐调研 §8 最优选型 = grok-build）。
//
// 组合三家之长：
//   - grok-build：BuildContext/BuildRequest 分离（压缩重、组装轻），归一化为纯函数；
//     工具对用 repairOrphanToolPairs 保证不拆散（snap_to_safe_boundary）。
//   - hermes：会话级系统提示缓存（SystemPromptCache），动态上下文不入 system 以保前缀命中。
//   - codex：共享引用 + 惰性归一化（BuildRequest 不做压缩，仅轻量 repair + 组装）。
type OptimizedBuilder struct {
	compactor Compactor
	sysCache  *SystemPromptCache
}

// NewOptimizedBuilder 构造（compactor 为 nil 时回退默认压缩引擎）。
func NewOptimizedBuilder(compactor Compactor) *OptimizedBuilder {
	if compactor == nil {
		compactor = NewDefaultCompactor()
	}
	return &OptimizedBuilder{
		compactor: compactor,
		sysCache:  NewSystemPromptCache(),
	}
}

// BuildContext 对持久历史做「压缩 + 归一化」，返回送入对话循环的消息列表（不含系统提示）。
func (b *OptimizedBuilder) BuildContext(req Request) ([]model.ChatMessage, *Report, error) {
	hist := append([]model.ChatMessage(nil), req.History...)
	// 压缩（重，仅此处调用）
	compacted, compRpt := b.compactor.Compact(hist, req)
	// 轻量归一化（工具对修复 + 合并 user + 多模态降级）
	normalized, orphan := normalize(compacted, req.UserText, req.Model.SupportsImages)
	rpt := mergeReports(compRpt, orphan)
	return normalized, rpt, nil
}

// BuildRequest 对当前（含循环内生成）消息做轻量归一化并组装为模型请求（无压缩）。
func (b *OptimizedBuilder) BuildRequest(messages []model.ChatMessage, req Request) (*model.ChatRequest, error) {
	// 轻量归一化（不压缩）
	normalized, _ := normalize(messages, "", req.Model.SupportsImages)
	// 系统提示：会话级缓存单例（hermes）
	sysMsg := b.sysCache.Get(req.SystemPrompt)
	// 前置注入（去重/替换已有 system）
	out := ensureSystemPrefix(normalized, sysMsg)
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

// mergeReports 合并压缩诊断与归一化诊断。
func mergeReports(comp *Report, orphan int) *Report {
	if comp == nil {
		comp = &Report{}
	}
	comp.OrphanToolPairsFixed = orphan
	comp.Truncated = comp.Truncated || comp.Dropped > 0 || comp.Compacted > 0 ||
		comp.ToolResultsShrunk > 0 || comp.ToolResultsDeduped > 0
	return comp
}
