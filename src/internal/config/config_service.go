// Package config 提供配置层：运行期路径、服务监听参数、护栏阈值、上下文预算。
//
// 模型配置（默认模型 / 可选 provider）已迁移至数据库 model_configs 表，
// 经由 modelconfig 模块访问，不由本包提供。
package config

import "github.com/mowen/mowen-go/src/internal/jsonx"

// ConfigService 配置服务契约（对齐 Java ConfigService）。
//
// 既被工具层（read_file 行数上限、默认模式）使用，也作为全局配置入口供 web / agent 层取用。
// mergedConfig 与 aiManagementConfig 均满足本接口。
type ConfigService interface {
	// ---------------------------------------------------- 运行期路径
	RootDir() string
	DBPath() string
	McpDir() string
	SkillsDir() string
	Workspace() string

	// ---------------------------------------------------- 服务监听
	Host() string
	Port() int

	// ---------------------------------------------------- 调试 / 采样
	DebugLogEnabled() bool
	SamplingLogEnabled() bool

	// ---------------------------------------------------- 循环 / 护栏
	MaxLoopRounds() int
	ModelRetryCount() int
	LoopThreshold() int
	StagnationThreshold() int
	// LoopTimeLimitMs agent loop 引擎总时长上限（毫秒）：单任务运行超过该时长即被引擎终止（limit 状态），
	// 对应 engine.Params.TimeLimitMs。默认 172800000（48h），支持超长任务（对齐「48 小时长任务」默认配置）。
	LoopTimeLimitMs() int64
	// LoopMaxModelCalls agent loop 模型调用次数上限（兜底防死循环）：单任务模型调用累计达到该值即终止，
	// 对应 engine.Params.CallLimit。默认 5000，避免 48h 长任务被调用次数提前卡死。
	LoopMaxModelCalls() int
	ToolOutputLimit() int
	EventOutputLimit() int
	AttachTextCap() int
	StagnationFeedback() bool
	StagnationFeedbackAt() int

	// ---------------------------------------------------- 评审员（独立 agent loop，与 worker 解耦）
	// 评审级独立超时（毫秒）：非流式评审调用（client.Chat）的总耗时上限，默认 120s。
	// 与 worker 的 model.timeoutMs 解耦，避免内网模型网关偶发挂起把整条评审链无限拖长（R-6）。
	ReviewerTimeoutMs() int
	// 评审员内部 agent loop 最大轮数（每轮=一次模型调用），默认 8。
	// 不复用 worker 的 ai.agent.maxLoopRounds（默认 300），否则模型不吐 VERDICT 时会空转到 300 轮（R-5/③）。
	ReviewerMaxLoopRounds() int
	// 评审调度是否异步剥离 drain（P1-4，★架构级）。默认 false（同步，与历史行为一致）。
	// true 时 postDrain 把评审链交给独立评审池、drain goroutine 立即释放调度槽（不再占 worker 槽跑评审，部分修复 R-0），
	// 评审池持有 producing 窗口跑完评审链（渲染与原同步路径等价）。需跑通全部现有 e2e 后再默认打开。
	ReviewAsync() bool

	// ---------------------------------------------------- 对话模式
	DefaultMode() string

	// ---------------------------------------------------- 续连
	ResumeMaxWaitMs() int
	ResumePollMs() float64

	// ---------------------------------------------------- 队列 / 调度
	QueueMaxPerSession() int
	QueueEvictIdleMs() int64

	// ---------------------------------------------------- SSE
	SseIdleMs() int64
	WireIdleMs() int64

	// ---------------------------------------------------- 上下文 / 工具 / 技能
	ContextCharBudget() int
	ContextTokenBudget() int
	ContextMaxTokens() int
	ContextHeadProtect() int
	ContextTailRatio() int
	ContextToolResultMaxChars() int
	// ContextCompactEvery agent loop 长任务上下文压缩间隔（每 N 轮强制压缩一次；0=仅按预算触发）。
	ContextCompactEvery() int
	// ContextCompactTriggerPercent 运行期压缩的百分比触发阈值（0-1）：估算 token 超过「预算×阈值」即触发，
	// 显式留出 reserve headroom，避免临门一脚才压（对齐 grok-build 85% + pi/opencode reserve 思想）。
	ContextCompactTriggerPercent() float64
	// ContextCompactMinSavedTokens 最小节省阈值：压缩后节省 token 不足该值视为无意义压缩，放弃本次压缩，
	// 防抖动与无谓扰动（对齐 grok-build min_compactable_tokens 思想）。
	ContextCompactMinSavedTokens() int
	// ContextCompactMinNewTokens 周期性压缩（compactEvery）的前置门槛：距上次压缩以来
	// 新增 token 不足该值时，即使轮数到了也不压缩。默认 4000；0/负 = 不启用该门槛（回到纯周期行为）。
	// 用途：让「每 N 轮压一次」与「是否真的需要压」解耦——小上下文被周期性摘要纯属浪费，
	// 且每次摘要都是一次失忆机会（P1-2）。
	ContextCompactMinNewTokens() int
	// ContextCompactMode 压缩模式（对齐 grok-build IntraCompactionMode）：
	//   - "fullreplace"（默认）：整段对话一次性 LLM 摘要为单条，替换全部历史（grok-build 默认）；
	//   - "headtail"：保留 head/tail 原样、仅摘要中段（旧结构算法，作为摘要器不可用时的 fallback）。
	ContextCompactMode() string
	// ContextCompactMaxReductionRatio 收缩护栏（0-1）：压缩后 token 数 > 压缩前 × 该比例即视为「没压够」而放弃，
	// 强制压缩必须至少收缩 (1-比例) 的比例（grok-build max_reduction_ratio，默认 0.8 = 至少缩 20%）。
	// 直接根治「绝对 minSaved 阈值过弱导致长任务上下文无界增长」。
	ContextCompactMaxReductionRatio() float64
	// ContextCompactMinCompactableTokens token 下限：整段估算 token 不足该值视为无需压缩（grok-build min_compactable_tokens，默认 5000）。
	// 替代旧的「条数 < 4」弱判定，统一为 token 口径。
	ContextCompactMinCompactableTokens() int
	// ContextCompactSummarizerBudget 摘要器输入预算（token）：喂给 LLM 摘要的对话片段上限；
	// 0 = 自动 = min(ContextMaxTokens - summaryMaxTokens - 2048, 上限保护)。fullreplace 前先经 fit ladder 裁到此预算内，
	// 避免长对话撑爆摘要 prompt（对齐 grok-build summarizer_input_budget）。
	ContextCompactSummarizerBudget() int
	ToolReadFileMaxLines() int
	ToolReadFileMaxLineLen() int
	SkillMaxNameLen() int
	SkillMaxDescLen() int

	// ---------------------------------------------------- 配置读写
	WorkerDefaults() jsonx.Object
	AllConfig() jsonx.Object
	UpdateConfig(patch jsonx.Object)
}
