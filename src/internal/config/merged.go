package config

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// mergedConfig 合并配置：以全局 ConfigService 为基底，叠加某 worker 的局部覆盖（workers.config）。
//
// 只读字段（路径 / 端口 / 版本）始终取自基底；可编辑运行期参数若覆盖中存在则优先，
// 否则回落全局默认。用于「员工运行参数」在运行时真正生效（入站队列上限、SSE 保活、上下文预算等）。
//
// 注意：override 的键是「前端 getter 名」（如 queueMaxPerSession），不是 properties 键。
type mergedConfig struct {
	base     ConfigService
	override jsonx.Object
}

// NewMergedConfig 以 base 为基底叠加 worker 局部覆盖。override 为 nil 时等价于 base。
func NewMergedConfig(base ConfigService, override jsonx.Object) ConfigService {
	if override == nil {
		override = jsonx.NewObject()
	}
	return &mergedConfig{base: base, override: override}
}

func (m *mergedConfig) oi(name string, d int) int {
	v := m.override.Get(name)
	if v == nil {
		return d
	}
	n, ok := jsonx.TryInt(v)
	if !ok {
		return d
	}
	return n
}

func (m *mergedConfig) ol(name string, d int64) int64 {
	v := m.override.Get(name)
	if v == nil {
		return d
	}
	n, ok := jsonx.TryLong(v)
	if !ok {
		return d
	}
	return n
}

func (m *mergedConfig) os(name, d string) string {
	v := m.override.Get(name)
	if v == nil {
		return d
	}
	return jsonx.ToString(v)
}

func (m *mergedConfig) ob(name string, d bool) bool {
	v := m.override.Get(name)
	if v == nil {
		return d
	}
	b, ok := jsonx.TryBool(v)
	if !ok {
		return d
	}
	return b
}

// of 浮点取值助手（用于秒为单位的亚秒级字段，如 resumePollMs）。
func (m *mergedConfig) of(name string, d float64) float64 {
	v := m.override.Get(name)
	if v == nil {
		return d
	}
	n, ok := jsonx.TryFloat(v)
	if !ok {
		return d
	}
	return n
}

// ------------------------------------------------------------ 只读字段（始终取基底）

func (m *mergedConfig) RootDir() string   { return m.base.RootDir() }
func (m *mergedConfig) DBPath() string    { return m.base.DBPath() }
func (m *mergedConfig) McpDir() string    { return m.base.McpDir() }
func (m *mergedConfig) SkillsDir() string { return m.base.SkillsDir() }
func (m *mergedConfig) Workspace() string { return m.base.Workspace() }

// WorkDir / UploadsDir 与 RootDir 同一只手（都从 base 的数据根推出来）：
// 这里若自己拼一遍，覆盖层与全局层就会解出两棵不同的 uploads —— 上传看得见、读附件读不到。
func (m *mergedConfig) WorkDir() string { return m.base.WorkDir() }

func (m *mergedConfig) UploadsDir() string { return m.base.UploadsDir() }
func (m *mergedConfig) Host() string       { return m.base.Host() }
func (m *mergedConfig) Port() int          { return m.base.Port() }

func (m *mergedConfig) DebugLogEnabled() bool { return m.base.DebugLogEnabled() }

// ------------------------------------------------------------ 可编辑运行期参数（覆盖优先）

func (m *mergedConfig) MaxLoopRounds() int {
	return m.oi("maxLoopRounds", m.base.MaxLoopRounds())
}

func (m *mergedConfig) ModelRetryCount() int {
	return m.oi("modelRetryCount", m.base.ModelRetryCount())
}

// ModelRetryBackoffMs 模型重试退避间隔（毫秒），worker 经 modelRetryBackoffMs 局部覆盖，否则回落全局。
func (m *mergedConfig) ModelRetryBackoffMs() int {
	return m.oi("modelRetryBackoffMs", m.base.ModelRetryBackoffMs())
}

func (m *mergedConfig) LoopThreshold() int {
	return m.oi("loopThreshold", m.base.LoopThreshold())
}

func (m *mergedConfig) StagnationThreshold() int {
	return m.oi("stagnationThreshold", m.base.StagnationThreshold())
}

// LoopTimeLimitMs / LoopMaxModelCalls：agent loop 引擎时长与调用次数上限，
// 回落基类（aiManagementConfig）的 48h / 20000 默认，支持 worker 局部覆盖。
func (m *mergedConfig) LoopTimeLimitMs() int64 {
	return m.ol("loopTimeLimitMs", m.base.LoopTimeLimitMs())
}

func (m *mergedConfig) LoopMaxModelCalls() int {
	return m.oi("loopMaxModelCalls", m.base.LoopMaxModelCalls())
}

// LoopMaxNodeExecs 节点执行次数熔断：worker 级 loopMaxNodeExecs 覆盖，0 = 交给引擎按画布宽度推导。
func (m *mergedConfig) LoopMaxNodeExecs() int {
	return m.oi("loopMaxNodeExecs", m.base.LoopMaxNodeExecs())
}

// E2EMaxIterations E2E 测试节点迭代上限：worker 经 e2eMaxIterations 局部覆盖，否则回落全局（默认 12）。
// 节点级还可经 WorkConfigJSON.maxIterations 单独覆盖（优先级最高，见 loop/nodes/e2e.go）。
func (m *mergedConfig) E2EMaxIterations() int {
	return m.oi("e2eMaxIterations", m.base.E2EMaxIterations())
}

func (m *mergedConfig) ToolOutputLimit() int {
	return m.oi("toolOutputLimit", m.base.ToolOutputLimit())
}

// ToolOutputMiddleRatio P0-1 中段截断头部占比：worker 经 toolOutputMiddleRatio 局部覆盖。
func (m *mergedConfig) ToolOutputMiddleRatio() int {
	return m.oi("toolOutputMiddleRatio", m.base.ToolOutputMiddleRatio())
}

// DoomLoopThreshold / DoomLoopAction P0-4 打转检测：worker 可局部覆盖。
func (m *mergedConfig) DoomLoopThreshold() int {
	return m.oi("doomLoopThreshold", m.base.DoomLoopThreshold())
}

func (m *mergedConfig) DoomLoopAction() string {
	return m.os("doomLoopAction", m.base.DoomLoopAction())
}

// ContextPrune* P0-2 旧工具输出 prune：worker 可局部覆盖。
func (m *mergedConfig) ContextPruneProtectTurns() int {
	return m.oi("pruneProtectTurns", m.base.ContextPruneProtectTurns())
}

func (m *mergedConfig) ContextPruneMinChars() int {
	return m.oi("pruneMinChars", m.base.ContextPruneMinChars())
}

func (m *mergedConfig) ContextPruneMinGainTokens() int {
	return m.oi("pruneMinGainTokens", m.base.ContextPruneMinGainTokens())
}

// ContextSummaryMinKeepRate P0-3 摘要验收下限：worker 可局部覆盖。
func (m *mergedConfig) ContextSummaryMinKeepRate() float64 {
	return m.of("summaryMinKeepRate", m.base.ContextSummaryMinKeepRate())
}

func (m *mergedConfig) EventOutputLimit() int {
	return m.oi("eventOutputLimit", m.base.EventOutputLimit())
}

func (m *mergedConfig) AttachTextCap() int {
	return m.oi("attachTextCap", m.base.AttachTextCap())
}

func (m *mergedConfig) StagnationFeedback() bool {
	return m.ob("stagnationFeedback", m.base.StagnationFeedback())
}

func (m *mergedConfig) StagnationFeedbackAt() int {
	v := m.oi("stagnationFeedbackAt", m.base.StagnationFeedbackAt())
	t := m.StagnationThreshold()
	if v < 1 {
		v = 1
	}
	if v >= t {
		v = max(1, t-1)
	}
	return v
}

func (m *mergedConfig) DefaultMode() string {
	return m.os("defaultMode", m.base.DefaultMode())
}

// ---------------------------------------------------- 微信 1:1 自动回复（worker 可在「运行参数」局部覆盖；覆盖键=前端 getter 名）
//
// 「启动」语义：worker 弹窗勾选 weChatEnabled + 点「启动微信监听」后，该 worker 以自己的
// merged 配置（本方法组）驱动监听；targetWorkerId 留空时回落到启动它的 worker 自身。

func (m *mergedConfig) WeChatEnabled() bool {
	return m.ob("weChatEnabled", m.base.WeChatEnabled())
}

func (m *mergedConfig) WeChatMode() string {
	return m.os("weChatMode", m.base.WeChatMode())
}

func (m *mergedConfig) WeChatPollIntervalMs() int {
	return m.oi("weChatPollIntervalMs", m.base.WeChatPollIntervalMs())
}

func (m *mergedConfig) WeChatDryRun() bool {
	return m.ob("weChatDryRun", m.base.WeChatDryRun())
}

func (m *mergedConfig) WeChatMaxHistory() int {
	return m.oi("weChatMaxHistory", m.base.WeChatMaxHistory())
}

func (m *mergedConfig) WeChatAutoSend() bool {
	return m.ob("weChatAutoSend", m.base.WeChatAutoSend())
}

func (m *mergedConfig) WeChatTargetWorkerId() string {
	v := strings.TrimSpace(m.os("weChatTargetWorkerId", m.base.WeChatTargetWorkerId()))
	// 兼容历史误存：早期前端把 string 类型字段当数字框处理，空值经 Number("") 变成 0
	// 落库；"0"/"false" 一律视作未配置（回落「启动它的 worker 自身」）。
	if v == "0" || v == "false" {
		return ""
	}
	return v
}

// DevEnvPaths 开发者环境工具链路径：全局默认，不随 worker 覆盖，直接回落基底。
func (m *mergedConfig) DevEnvPaths() map[string]string {
	return m.base.DevEnvPaths()
}

// OCR 三格（引擎档位 / 远程模型配置 id / 任务提示词）是机器级选择：这台机器有没有本地 ONNX、
// 连的是哪台推理服务，都跟具体员工无关，故一律回落基底，不开 worker 覆盖口。
func (m *mergedConfig) OcrEngineKind() string     { return m.base.OcrEngineKind() }
func (m *mergedConfig) OcrModelConfigId() string  { return m.base.OcrModelConfigId() }
func (m *mergedConfig) OcrTaskPrompt() string     { return m.base.OcrTaskPrompt() }

func (m *mergedConfig) ResumeMaxWaitMs() int {
	return m.oi("resumeMaxWaitMs", m.base.ResumeMaxWaitMs())
}

func (m *mergedConfig) ResumePollMs() float64 {
	return m.of("resumePollMs", m.base.ResumePollMs())
}

func (m *mergedConfig) QueueMaxPerSession() int {
	return m.oi("queueMaxPerSession", m.base.QueueMaxPerSession())
}

func (m *mergedConfig) QueueEvictIdleMs() int64 {
	return m.ol("queueEvictIdleMs", m.base.QueueEvictIdleMs())
}

func (m *mergedConfig) SseIdleMs() int64 {
	return m.ol("sseIdleMs", m.base.SseIdleMs())
}

func (m *mergedConfig) WireIdleMs() int64 {
	return m.ol("wireIdleMs", m.base.WireIdleMs())
}

func (m *mergedConfig) ContextCharBudget() int {
	return m.oi("contextCharBudget", m.base.ContextCharBudget())
}

// SummaryPolicy 语义摘要器策略：各字段 worker 经 summary* 键局部覆盖，否则回落全局 ai.context.summary*。
func (m *mergedConfig) SummaryPolicy() SummaryPolicy {
	base := m.base.SummaryPolicy()
	return SummaryPolicy{
		MaxTokens:      m.oi("summaryMaxTokens", base.MaxTokens),
		MaxAttempts:    m.oi("summaryMaxAttempts", base.MaxAttempts),
		RetryDelaySecs: m.oi("summaryRetryDelaySecs", base.RetryDelaySecs),
		MinChars:       m.oi("summaryMinChars", base.MinChars),
		FailThreshold:  m.oi("summaryFailThreshold", base.FailThreshold),
		CooldownMs:     m.ol("summaryCooldownMs", base.CooldownMs),
	}
}

func (m *mergedConfig) ContextTokenBudget() int {
	// worker 显式设 contextTokenBudget 时优先。
	// 否则按「worker 生效的 contextMaxTokens × 0.85」推导（P0-1），使 worker 级 maxTokens 覆盖
	// 直接决定压缩预算——小窗口模型自动得到小预算，不会被 128k 的默认撑爆。
	// 注意不可回退 m.base.ContextTokenBudget() —— 那会忽略 worker 覆盖，使 worker 预算形同虚设。
	if v := m.oi("contextTokenBudget", -1); v > 0 {
		return v
	}
	if w := m.ContextMaxTokens(); w > 0 {
		return int(float64(w) * contextTokenBudgetWindowRatio)
	}
	// 末位兜底：完全没有窗口信息时退回字符启发式。
	return m.ContextCharBudget() / 4
}

func (m *mergedConfig) ContextMaxTokens() int {
	return m.oi("contextMaxTokens", m.base.ContextMaxTokens())
}

func (m *mergedConfig) ContextHeadProtect() int {
	return m.oi("contextHeadProtect", m.base.ContextHeadProtect())
}

func (m *mergedConfig) ContextTailRatio() int {
	return m.oi("contextTailRatio", m.base.ContextTailRatio())
}

func (m *mergedConfig) ContextToolResultMaxChars() int {
	return m.oi("contextToolResultMaxChars", m.base.ContextToolResultMaxChars())
}

func (m *mergedConfig) ContextCompactTriggerPercent() float64 {
	return m.of("contextCompactTriggerPercent", m.base.ContextCompactTriggerPercent())
}

func (m *mergedConfig) ContextCompactMode() string {
	return m.os("contextCompactMode", m.base.ContextCompactMode())
}

func (m *mergedConfig) ContextEnforcement() string {
	return m.os("contextEnforcement", m.base.ContextEnforcement())
}

func (m *mergedConfig) ContextCompactSummarizerBudget() int {
	return m.oi("contextCompactSummarizerBudget", m.base.ContextCompactSummarizerBudget())
}

// ---------------------------------------------------- 防失忆（副仓 / 召回 / 锚点）

func (m *mergedConfig) ContextArchiveEnabled() bool {
	return m.ob("contextArchiveEnabled", m.base.ContextArchiveEnabled())
}

// ContextArchiveMaxRows 副仓条数上限：worker 可用 contextArchiveMaxRows 局部覆盖（长会话的
// 员工给更大窗口），否则回落全局。
func (m *mergedConfig) ContextArchiveMaxRows() int {
	return m.oi("contextArchiveMaxRows", m.base.ContextArchiveMaxRows())
}

func (m *mergedConfig) ContextArchiveMaxBytes() int {
	return m.oi("contextArchiveMaxBytes", m.base.ContextArchiveMaxBytes())
}

func (m *mergedConfig) ContextRecallEnabled() bool {
	return m.ob("contextRecallEnabled", m.base.ContextRecallEnabled())
}

func (m *mergedConfig) ContextRecallMaxItems() int {
	return m.oi("contextRecallMaxItems", m.base.ContextRecallMaxItems())
}

func (m *mergedConfig) ContextRecallMaxTokens() int {
	return m.oi("contextRecallMaxTokens", m.base.ContextRecallMaxTokens())
}

func (m *mergedConfig) ContextRecallSnippetChars() int {
	return m.oi("contextRecallSnippetChars", m.base.ContextRecallSnippetChars())
}

func (m *mergedConfig) ContextAnchorEnabled() bool {
	return m.ob("contextAnchorEnabled", m.base.ContextAnchorEnabled())
}

// ContextUserMemoryEnabled 用户记忆注入开关：worker 经 contextUserMemoryEnabled 局部覆盖，否则回落全局。
func (m *mergedConfig) ContextUserMemoryEnabled() bool {
	return m.ob("contextUserMemoryEnabled", m.base.ContextUserMemoryEnabled())
}

func (m *mergedConfig) ToolReadFileMaxLines() int {
	return m.oi("toolReadFileMaxLines", m.base.ToolReadFileMaxLines())
}

func (m *mergedConfig) ToolReadFileMaxLineLen() int {
	return m.oi("toolReadFileMaxLineLen", m.base.ToolReadFileMaxLineLen())
}

func (m *mergedConfig) SkillMaxNameLen() int {
	return m.oi("skillMaxNameLen", m.base.SkillMaxNameLen())
}

func (m *mergedConfig) SkillMaxDescLen() int {
	return m.oi("skillMaxDescLen", m.base.SkillMaxDescLen())
}

// ------------------------------------------------------------ 快照 / 全局默认（员工级不编辑，回落基底）

func (m *mergedConfig) AllConfig() jsonx.Object { return m.base.AllConfig() }

func (m *mergedConfig) UpdateConfig(patch jsonx.Object) { m.base.UpdateConfig(patch) }

func (m *mergedConfig) WorkerDefaults() jsonx.Object { return m.base.WorkerDefaults() }
