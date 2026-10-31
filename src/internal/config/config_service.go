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
	// WorkDir 公共工作目录 <数据根>/work —— 暂存(temp) / 模板库(template) / 上传附件(uploads)
	// 三棵树的共同父目录，2026-10-27 用户裁定合并收成一处。它同时是文件工具沙箱的**第二圈**
	// （除员工工作目录外，模型 function calling 只在这一圈内可自由读写），所以圈必须是这一枚
	// 而不是数据根本身：根下还躺着 worker.db 与 config.properties（里面有模型 API Key）。
	WorkDir() string
	// UploadsDir 上传附件目录 <数据根>/work/uploads。旧状是八个调用点各拼一次字面量 "uploads"，
	// 漏改任何一处的症状是「附件写进去了、读不出来」，看着像业务 bug，没人会怀疑到路径拼接。
	UploadsDir() string

	// ---------------------------------------------------- 服务监听
	Host() string
	Port() int

	// ---------------------------------------------------- 调试
	DebugLogEnabled() bool

	// ---------------------------------------------------- 循环 / 护栏
	MaxLoopRounds() int
	ModelRetryCount() int
	// ModelRetryBackoffMs 模型调用失败重试之间的退避间隔（毫秒）：重试间隙等待该时长再重试，
	// 给「模型被强制卸载 / 后端瞬时抖动」一点恢复时间。默认 2000ms。支持 worker 局部覆盖（modelRetryBackoffMs）。
	ModelRetryBackoffMs() int
	LoopThreshold() int
	StagnationThreshold() int
	// LoopTimeLimitMs agent loop 引擎总时长上限（毫秒）：单任务运行超过该时长即被引擎终止（limit 状态），
	// 对应 engine.Params.TimeLimitMs。默认 172800000（48h），支持超长任务（对齐「48 小时长任务」默认配置）。
	LoopTimeLimitMs() int64
	// LoopMaxModelCalls agent loop 模型调用次数上限（兜底防死循环）：单任务模型调用累计达到该值即终止，
	// 对应 engine.Params.CallLimit。默认 20000，避免 24h+ 长任务被调用次数提前卡死。
	LoopMaxModelCalls() int
	// LoopMaxNodeExecs agent loop 节点执行次数熔断上限，对应 engine.Params.ExecLimit：
	// 引擎每执行一个节点（含不消耗模型调用的 branch/start）计数 +1，用于切断「不含模型调用的
	// 画布死循环」。默认 0 = 由引擎按「调用上限 × 每轮节点数」自动推导，> 0 才作为显式上限。
	LoopMaxNodeExecs() int
	// E2EMaxIterations 单个 E2E 测试节点（e2e-test 画布）的测试迭代上限：浏览器 E2E「测试↔修复」
	// 自环达到该轮数后强制收敛走结束节点，防测试自环空转烧调用。默认 12 轮。
	// 对应 ai.agent.e2eMaxIterations，支持 worker 局部覆盖（e2eMaxIterations）；节点级还可用
	// WorkConfigJSON.maxIterations 单独覆盖（优先级最高）。
	E2EMaxIterations() int
	ToolOutputLimit() int
	// ToolOutputMiddleRatio P0-1：工具输出中段截断时「头部占比」（0–100，默认 60）。
	// 终端/日志类输出保头 + 保尾（尾部是失败原因），代码/文档类保头。0 = 退回纯头部截断。
	ToolOutputMiddleRatio() int
	// DoomLoopThreshold P0-4：同工具 + 同参数连续调用 N 次即判定为打转（默认 3，只告警不终止）。
	// 与 StagnationThreshold（签名含输出、阈值大、可终止）职责分离。
	DoomLoopThreshold() int
	// DoomLoopAction P0-4：打转触发后的动作，warn（注入告警）/ pause（暂停该工具）。
	DoomLoopAction() string
	EventOutputLimit() int
	AttachTextCap() int
	StagnationFeedback() bool
	StagnationFeedbackAt() int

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
	// ContextCompactTriggerPercent 运行期压缩的**唯一**触发判据（0-1）：估算 token 超过「预算×阈值」即压缩。
	// 2026-09-23 用户裁定：冷却 / 定期 / 最小可压 / 收缩护栏四道闸全部退出判据，此旋钮不再是「阈值之外
	// 还要满足的条件」，而是「要不要动手」的全部答案。默认 0.85，显式留出 reserve headroom，
	// 避免临门一脚才压（对齐 grok-build 85% + pi/opencode reserve 思想）。
	ContextCompactTriggerPercent() float64
	// ContextCompactMode 压缩模式（对齐 grok-build IntraCompactionMode）：
	//   - "fullreplace"（默认）：整段对话一次性 LLM 摘要为单条，替换全部历史（grok-build 默认）；
	//   - "headtail"：保留 head/tail 原样、仅摘要中段（旧结构算法，作为摘要器不可用时的 fallback）。
	ContextCompactMode() string
	// ContextEnforcement 阶梯压不到位时的保底动作（ai.context.enforcement，默认 clip）：
	//   - "observe"：只报读数，原样提交超限请求（旧行为）；
	//   - "clip"：再做一次确定性硬裁（非 must-Keep 整组丢弃），直到判据落回阈值或候选耗尽。
	ContextEnforcement() string
	// ContextCompactSummarizerBudget 摘要器输入预算（token）：喂给 LLM 摘要的对话片段上限；
	// 0 = 自动 = min(ContextMaxTokens - summaryMaxTokens - 2048, 上限保护)。fullreplace 前先经 fit ladder 裁到此预算内，
	// 避免长对话撑爆摘要 prompt（对齐 grok-build summarizer_input_budget）。
	ContextCompactSummarizerBudget() int

	// ---------------------------------------------------- 防失忆（无损副仓 + 意图召回 + 长期锚点）
	// 详见 docs/anti-amnesia-recall-design.md：
	// 压缩负责「装得下」，召回负责「记得住」，二者缺一不可。
	//
	// ContextArchiveEnabled 是否在工具输出截断**之前**把原文写入 context_archives（C1 无损副仓）。
	ContextArchiveEnabled() bool
	// ContextArchiveMaxRows 每会话副仓最多留多少条工具原文（条数上限，在写入处执法；<=0 不执法）。
	ContextArchiveMaxRows() int
	// ContextArchiveMaxBytes 每会话副仓最多留多少字符（size 之和，在召回缓存处执法；<=0 不执法）。
	// 两个读数缺一不可：条数管不住「几条几万行的日志」，字符管不住「几万条短输出」。
	ContextArchiveMaxBytes() int
	// ContextRecallEnabled 是否按用户本轮提问检索副仓并回填片段（C2/C3 召回）。
	ContextRecallEnabled() bool
	// ContextRecallMaxItems 单次召回最多回填多少条文档。
	ContextRecallMaxItems() int
	// ContextRecallMaxTokens 召回块的 token 预算上限。
	ContextRecallMaxTokens() int
	// ContextRecallSnippetChars 单个片段窗口的字符数。
	ContextRecallSnippetChars() int
	// ContextAnchorEnabled 是否每次模型调用都注入 [长期记忆] 锚点块（C4 锚点常驻）。
	ContextAnchorEnabled() bool
	// ContextUserMemoryEnabled 是否每次模型调用都注入 [用户记忆] 块（workers.user_memory，
	// 留空则继承全局默认记忆 ai.worker.defaults.userMemory）。
	//
	// 它存在的意义：user_memory 这一栏有 UI、有列、有 CRUD，但**没有读者就等于没有功能**；
	// 这个开关是「真注入」与「退回纯备注」的唯一分界，所以必须显式可关。
	ContextUserMemoryEnabled() bool

	// ---------------------------------------------------- P0-2 旧工具输出 prune（每轮渐进瘦身）
	// ContextPruneProtectTurns prune 跳过最近 N 个模型轮次（默认 2）。
	ContextPruneProtectTurns() int
	// ContextPruneMinChars 单条工具结果小于该字符数不清理（默认 1500）。
	ContextPruneMinChars() int
	// ContextPruneMinGainTokens 累计收益低于该 token 数则整体不动手（默认 20000）。
	ContextPruneMinGainTokens() int
	// ---------------------------------------------------- P0-3 摘要验收
	// ContextSummaryMinKeepRate 摘要 must-keep 保留率下限（0–1，默认 0.7；0 = 关闭验收）。
	ContextSummaryMinKeepRate() float64

	ToolReadFileMaxLines() int
	ToolReadFileMaxLineLen() int
	SkillMaxNameLen() int
	SkillMaxDescLen() int

	// ---------------------------------------------------- 上下文摘要（压缩）策略
	// SummaryPolicy 语义摘要器（压缩）的运行期策略参数集合；全部可经 ai.context.summary* 全局配置，
	// 并支持 worker 局部覆盖（summaryMaxTokens / summaryMaxAttempts / summaryRetryDelaySecs /
	// summaryMinChars / summaryFailThreshold / summaryCooldownMs）。
	SummaryPolicy() SummaryPolicy

	// ---------------------------------------------------- 微信 1:1 自动回复（companion 进程内 Go 包，仅 Windows 桌面机）
	WeChatEnabled() bool
	WeChatMode() string        // windows / mock
	WeChatPollIntervalMs() int // 轮询间隔（毫秒），即周期截屏频率
	WeChatDryRun() bool        // 灰度护栏：true=只填输入框不真正按发送键
	WeChatMaxHistory() int     // 单客户会话上下文条数
	WeChatAutoSend() bool      // false=只生成回复不发送
	WeChatTargetWorkerId() string

	// ---------------------------------------------------- 开发者环境（全局默认，客户端本机工具链路径）
	// DevEnvPaths 返回开发者环境配置的工具链路径（mavenPath / goPath / pythonPath / javaPath /
	// nodePath / envDesc → 用户配置的原始路径，未配置为空串）。终端工具据此把 bin 目录前置注入 PATH。
	DevEnvPaths() map[string]string

	// ---------------------------------------------------- 图像与 OCR（全局选型，三处 OCR 消费者共用）
	// OcrEngineKind OCR 引擎档位：local（本地 PP-OCRv4 链，缺省即现状）/ v6（本地 PP-OCRv6 那一本，
	// 起不来就报错、不降级）/ windows（系统自带 OCR）/ model（远程视觉模型）/ off（停用）。
	OcrEngineKind() string
	// OcrModelConfigId model 档位要用的 model_configs 行 id；空 = 未选。
	// 只存 id 不存 baseUrl/apiKey：密钥留在 model_configs 那一行，既不外泄进 AllConfig 的 values，
	// 也复用现成的脱敏与「留空不修改」纪律。
	OcrModelConfigId() string
	// OcrTaskPrompt model 档的任务提示词（要求回带 rect 的 JSON 数组）；空 = 用缺省那份。
	OcrTaskPrompt() string

	// ---------------------------------------------------- 配置读写
	WorkerDefaults() jsonx.Object
	AllConfig() jsonx.Object
	UpdateConfig(patch jsonx.Object)
}

// SummaryPolicy 上下文语义摘要（压缩）的运行期策略参数（详见 ai.context.summary* 配置项）。
//
// 这些参数此前散落为 context_summarizer.go 内的写死常量；统一收口到配置后，
// 「摘要重试次数 / 退化地板 / 冷却窗口」等均可经 AI 配置面板或 worker 覆盖调整，不再硬编码。
type SummaryPolicy struct {
	// MaxTokens 摘要本身的最大 token 数（默认 4000）。
	MaxTokens int
	// MaxAttempts 退化（清洗后过短）最多重试次数（默认 2）。
	MaxAttempts int
	// RetryDelaySecs 退化重试间隔（秒，默认 3）。
	RetryDelaySecs int
	// MinChars 清洗后字符数低于此值视为「退化摘要」（默认 200）。
	MinChars int
	// FailThreshold 连续失败达此次数才进入冷却窗口（默认 3，容忍偶发抖动）。
	FailThreshold int
	// CooldownMs 冷却窗口时长（毫秒，默认 60000）；期间跳过摘要、窗口过后自动重试。
	CooldownMs int64
}
