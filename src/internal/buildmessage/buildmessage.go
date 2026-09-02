// Package buildmessage 实现「最优 buildmessage 算法」：把持久化对话历史 + 系统提示 + 工具上下文
// 装配成发送给 LLM 的 model.ChatRequest。
//
// 设计对齐调研结论（docs/buildmessage-algorithm-research.md §8 最优选型 = grok-build）：
//   - grok-build：build_messages_request 为纯函数（无 I/O、无截断），工具对用「延迟聚合」思路保证不拆散；
//     压缩抽成独立、provider 无关的引擎（xai-grok-compaction）。
//   - hermes：系统提示做「会话级缓存单例」以最大化 prompt-cache 前缀命中；动态上下文注入 user 而非 system。
//   - codex：共享引用 + 惰性归一化，避免每轮深拷贝。
//
// 代码规范：独立包 + 接口(MessageBuilder) + 实现类(OptimizedBuilder) + 工厂类(BuilderFactory)。
//
// 两条主路径（对应 grok-build 的「压缩」与「组装」分离）：
//   - BuildContext：对持久历史做「压缩 + 归一化」，每轮对话只调一次（重）。
//   - BuildRequest：对循环内增长的消息做「轻量归一化 + 组装」，每轮模型调用前调（轻，无压缩）。
package buildmessage

import (
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// ModelSpec 模型配置（从 config.ModelConfig 映射而来，剥离 I/O / 持久化字段）。
type ModelSpec struct {
	Model           string
	Temperature     float64
	MaxTokens       int
	Thinking        bool
	ReasoningEffort string
	// ImageURLEnabled 视觉：是否把图片读成 data URL 发送（由调用方在 BuildRequest 前完成填充）。
	ImageURLEnabled bool
	// SupportsImages 模型是否具备视觉输入能力；false 时本包在 BuildRequest 中降级剥离图片。
	SupportsImages bool
	Stream         bool
}

// Request 一次 build 的全部输入。
type Request struct {
	// SystemPrompt 静态系统提示（worker.SystemPrompt）。
	SystemPrompt string
	// History 持久化历史（不含系统提示；可能含本轮已落库的用户消息）。
	History []model.ChatMessage
	// UserText 可选：本轮用户输入，追加为 user 消息（仅 BuildContext 使用）。
	UserText string
	// Model 模型规格。
	Model ModelSpec
	// ToolSpecs 原生工具声明（仅 BuildRequest 使用）。
	ToolSpecs jsonx.Array
	// ToolChoice 工具选择策略（"auto"/"required"/"none"）；空串表示不指定（下游序列化默认 auto）。
	ToolChoice string
	// CharBudget 压缩字符预算。
	CharBudget int
	// HeadProtect head 保护条数（系统提示之后的开场上下文）。
	HeadProtect int
	// TailRatio tail 保护占比（%）。
	TailRatio int
	// ToolResultMax 单条工具结果折叠阈值（字符）。
	ToolResultMax int
	// TokenBudget token 预算（对齐 grok-build/hermes 的 token 预算语义）。
	// >0 时压缩以 token 估算尺寸（经 TokenEstimator），否则回退 CharBudget 字符预算（向后兼容）。
	TokenBudget int
	// Summarizer 可选摘要钩子（nil=关闭）。
	Summarizer Summarizer
}

// Report 构建诊断：保留/丢弃/瘦身/孤儿修复计数与估算字符。
type Report struct {
	Kept                 int
	Dropped              int
	ToolResultsShrunk    int
	ToolResultsDeduped   int
	Compacted            int
	OrphanToolPairsFixed int
	EstimatedChars       int
	Truncated            bool
}

// Summarizer 摘要钩子：把中段消息折叠为摘要文本（可选）。
type Summarizer interface {
	// Summarize 待摘要的中段消息（不含 head/tail）；返回摘要文本，或空串表示放弃摘要。
	Summarize(middle []model.ChatMessage) string
}
