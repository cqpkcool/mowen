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
	// CompactMode 压缩模式（对齐 grok-build IntraCompactionMode）：
	//   - CompactModeFullReplace（默认）：整段对话一次性 LLM 摘要为单条，替换全部历史；
	//   - CompactModeHeadTail：保留 head/tail 原样、仅摘要中段（旧结构算法，摘要器不可用时的 fallback）。
	CompactMode string
	// SummarizerInputBudget 摘要器输入预算（token）：喂给 LLM 摘要的对话片段上限；
	// 0 = 由压缩器按 ContextMaxTokens 自动推导。fullreplace 前先经 fit ladder 裁到此预算内。
	SummarizerInputBudget int
	// SummaryMinKeepRate 摘要验收下限（0–1）：原文里「丢了会翻转语义」的 token
	//（否定/情态词 + 硬实体）在摘要中的保留率低于该值 → 先重试一次，仍不足则补确定性 [关键约束] 块。
	// <=0 表示关闭验收（P0-3）。对应 ai.context.summaryMinKeepRate。
	SummaryMinKeepRate float64
}

// 压缩模式常量（对齐 grok-build IntraCompactionMode）。
const (
	// CompactModeFullReplace 整段对话一次性 LLM 摘要为单条并替换全部历史（grok-build 默认）。
	CompactModeFullReplace = "fullreplace"
	// CompactModeHeadTail 保留 head/tail 原样、仅摘要中段（旧结构算法；摘要器不可用时的 fallback）。
	CompactModeHeadTail = "headtail"
)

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
	// LedgerFiles 本次压缩注入的「工作台账」中已产出文件数（0=无台账注入）。
	// 用于观测「压缩后模型是否仍能看到已产出文件」这一防重复劳动的关键信号。
	LedgerFiles int
	// ReadFiles 本次压缩注入的「已读文件」清单条目数（0=无清单注入）。
	ReadFiles int
	// TodoItems 本次压缩注入的「任务进度」快照条目数（0=无 TODO 注入）。
	// TODO 是确定性进度：模型看到它才知道「已完成 7/10，下一步是第 8 项」，
	// 否则压缩后会重推计划、重做已完成步骤。
	TodoItems int
	// UserQueriesKept 本次压缩保留的原始用户意图条数（P0-5，<user_queries> 独立消息块）。
	UserQueriesKept int
	// ------------------------------------------------ P2-2 压缩审计（回答「这次压缩丢了什么」）
	// SummaryInputTrimmed fit ladder 实际裁掉的 token 数（0=未裁剪）。
	SummaryInputTrimmed int
	// SummaryChars 摘要文本长度（字符）。
	SummaryChars int
	// LedgerFilesBefore 压缩前既有台账中的文件条数（用于判断台账是否真的在跨压缩累积）。
	LedgerFilesBefore int
	// RepeatSuspects 疑似「被从零重复重建」的文件数（P2-1，仅观测）。
	RepeatSuspects int

	// ------------------------------------------------ P0-3 摘要验收（must-keep）
	// MustKeepRate 摘要对「关键约束 token」的保留率（0–1）；1 = 全部保留。
	MustKeepRate float64
	// MustKeepMissing 缺失的 token 数（>0 说明摘要丢了不该丢的东西）。
	MustKeepMissing int
	// MustKeepRetried 是否因验收不通过而重试过一次摘要。
	MustKeepRetried bool
	// MustKeepPatched 是否最终用确定性的 [关键约束] 块补齐。
	MustKeepPatched bool
}

// Summarizer 摘要钩子：把中段消息折叠为摘要文本（可选）。
type Summarizer interface {
	// Summarize 待摘要的中段消息（不含 head/tail）；返回摘要文本，或空串表示放弃摘要。
	Summarize(middle []model.ChatMessage) string
}
