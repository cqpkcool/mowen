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
	ToolReadFileMaxLines() int
	ToolReadFileMaxLineLen() int
	SkillMaxNameLen() int
	SkillMaxDescLen() int

	// ---------------------------------------------------- 配置读写
	WorkerDefaults() jsonx.Object
	AllConfig() jsonx.Object
	UpdateConfig(patch jsonx.Object)
}
