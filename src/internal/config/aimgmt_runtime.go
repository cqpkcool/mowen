package config

// 运行期数值访问器：循环上限与超时、重试、停滞反馈、待发队列、两条空闲看门狗。
//
// 从 aimgmt.go 拆出来只为了体量——全仓「单文件 ≤1000 行」由 web 包的 TestNoOversizedSourceFiles 执法，
// 它登记的档位是「同包分文件、不改行为」。这一批一条判据都没动：访问器照旧只读 c.props 里那一份键，
// 默认值照旧来自 ai-default-specs.properties（个别刻意写死字面量的行内另有说明）。
//
// 切边界按「读者是谁」，不按行数凑：这里的读者是 loop / 队列 / SSE 三条运行路径；
// 留在 aimgmt.go 的是装载那一半（loadDefaults、ensureDirs、readyLine、UpdateConfig）
// 与上下文/防失忆那一族——后者互相引用密集，拆开会把一个内聚域切成两半。

func (c *aiManagementConfig) MaxLoopRounds() int {
	return c.num("ai.agent.maxLoopRounds", parseInt(defaultOf("ai.agent.maxLoopRounds")))
}

func (c *aiManagementConfig) ModelRetryCount() int {
	return c.num("ai.agent.modelRetryCount", parseInt(defaultOf("ai.agent.modelRetryCount")))
}

// ModelRetryBackoffMs 模型调用失败重试之间的退避间隔（毫秒）。默认 2000ms。
// 取代原先写死的「每 200ms 探一次取消、连等 10 次 = 固定 2s」，改为可经
// ai.agent.modelRetryBackoffMs 全局配置、worker 经 modelRetryBackoffMs 局部覆盖。
func (c *aiManagementConfig) ModelRetryBackoffMs() int {
	return c.num("ai.agent.modelRetryBackoffMs", 2000)
}

func (c *aiManagementConfig) LoopThreshold() int {
	return c.num("ai.agent.loopThreshold", parseInt(defaultOf("ai.agent.loopThreshold")))
}

func (c *aiManagementConfig) StagnationThreshold() int {
	return c.num("ai.agent.stagnationThreshold", parseInt(defaultOf("ai.agent.stagnationThreshold")))
}

// LoopTimeLimitMs agent loop 引擎总时长上限（毫秒）：单任务超过该时长被引擎终止（limit 状态）。
// 默认 48h（172800000ms），支持超长任务；对应 engine.Params.TimeLimitMs。
func (c *aiManagementConfig) LoopTimeLimitMs() int64 {
	return c.numLong("ai.loop.timeLimitMs", parseLong(defaultOf("ai.loop.timeLimitMs")))
}

// LoopMaxModelCalls agent loop 模型调用次数上限（兜底防死循环）：单任务模型调用累计达到该值即终止。
// 默认 20000，避免 24h+ 连续任务被调用次数提前卡死；对应 engine.Params.CallLimit。
func (c *aiManagementConfig) LoopMaxModelCalls() int {
	return c.num("ai.loop.maxModelCalls", parseInt(defaultOf("ai.loop.maxModelCalls")))
}

// LoopMaxNodeExecs agent loop 节点执行次数熔断上限（对应 engine.Params.ExecLimit）。
// 引擎每执行一个节点计数 +1（含 branch/start 这类不消耗模型调用的节点），用于切断
// 「不含模型调用的画布死循环」——那种循环 calls 永远不增长，只有这道熔断拦得住。
// 默认 0 = 不显式设限，由 runGraph 按「调用上限 × 每轮节点数」推导 nodeCap；> 0 才生效。
func (c *aiManagementConfig) LoopMaxNodeExecs() int {
	return c.num("ai.loop.maxNodeExecs", parseInt(defaultOf("ai.loop.maxNodeExecs")))
}

// E2EMaxIterations 单个 E2E 测试节点的测试迭代上限（默认 12 轮）。
// 对应 ai.agent.e2eMaxIterations；worker 级可经 e2eMaxIterations 覆盖（见 mergedConfig）。
func (c *aiManagementConfig) E2EMaxIterations() int {
	return c.num("ai.agent.e2eMaxIterations", 12)
}

func (c *aiManagementConfig) ToolOutputLimit() int {
	return c.num("ai.agent.toolOutputLimit", parseInt(defaultOf("ai.agent.toolOutputLimit")))
}

// ToolOutputMiddleRatio P0-1：中段截断时「头部占比」（0–100，默认 60）。
// 0 = 退回纯头部截断（等价旧的 clip 行为，作为回退开关保留）。
func (c *aiManagementConfig) ToolOutputMiddleRatio() int {
	return c.num("ai.agent.toolOutputMiddleRatio", parseInt(defaultOf("ai.agent.toolOutputMiddleRatio")))
}

// DoomLoopThreshold P0-4：同工具 + 同参数连续调用多少次即判定为打转（默认 3）。
// 与 stagnationThreshold（含输出、阈值大）职责分离：这条专抓「参数一动没动」的真打转。
func (c *aiManagementConfig) DoomLoopThreshold() int {
	return c.num("ai.agent.doomLoopThreshold", parseInt(defaultOf("ai.agent.doomLoopThreshold")))
}

// DoomLoopAction P0-4：触发后的动作（warn = 仅注入告警；pause = 暂停该工具）。
func (c *aiManagementConfig) DoomLoopAction() string {
	return c.str("ai.agent.doomLoopAction", defaultOf("ai.agent.doomLoopAction"))
}

func (c *aiManagementConfig) EventOutputLimit() int {
	return c.num("ai.agent.eventOutputLimit", parseInt(defaultOf("ai.agent.eventOutputLimit")))
}

func (c *aiManagementConfig) AttachTextCap() int {
	return c.num("ai.agent.attachTextCap", parseInt(defaultOf("ai.agent.attachTextCap")))
}

// 停滞提前反馈：写死默认开启，不再暴露为用户可配置项
func (c *aiManagementConfig) StagnationFeedback() bool {
	return true
}

// 停滞提前反馈触发点：写死默认 3，不再暴露为用户可配置项
func (c *aiManagementConfig) StagnationFeedbackAt() int {
	v := 3
	// 防御：反馈点必须 < 停滞硬阈值，否则退化为硬阈值前一步，避免永不触发
	t := c.StagnationThreshold()
	if v >= t {
		v = max(1, t-1)
	}
	return v
}

func (c *aiManagementConfig) DefaultMode() string {
	return c.str("ai.agent.defaultMode", defaultOf("ai.agent.defaultMode"))
}

// ---------------------------------------------------- 微信 1:1 自动回复（companion 进程内 Go 包）

func (c *aiManagementConfig) WeChatEnabled() bool {
	return c.boolean("ai.wechat.enabled", false)
}

func (c *aiManagementConfig) WeChatMode() string {
	return c.str("ai.wechat.mode", defaultOf("ai.wechat.mode"))
}

func (c *aiManagementConfig) WeChatPollIntervalMs() int {
	return c.num("ai.wechat.pollIntervalMs", parseInt(defaultOf("ai.wechat.pollIntervalMs")))
}

func (c *aiManagementConfig) WeChatDryRun() bool {
	return c.boolean("ai.wechat.dryRun", false)
}

func (c *aiManagementConfig) WeChatMaxHistory() int {
	return c.num("ai.wechat.maxHistory", parseInt(defaultOf("ai.wechat.maxHistory")))
}

func (c *aiManagementConfig) WeChatAutoSend() bool {
	return c.boolean("ai.wechat.autoSend", true)
}

func (c *aiManagementConfig) WeChatTargetWorkerId() string {
	return c.str("ai.wechat.targetWorkerId", "")
}

// DevEnvPaths 开发者环境工具链路径（全局默认，客户端本机工具链）。
// 返回各工具名（=前端 getter 名）→ 用户配置的原始路径；未配置为空串。
// 消费方（终端工具）应经 config.ResolveDevEnvBinDirs 解析为可注入 PATH 的 bin 目录。
func (c *aiManagementConfig) DevEnvPaths() map[string]string {
	return map[string]string{
		"mavenPath":   c.str("ai.dev.mavenPath", ""),
		"goPath":      c.str("ai.dev.goPath", ""),
		"pythonPath":  c.str("ai.dev.pythonPath", ""),
		"javaPath":    c.str("ai.dev.javaPath", ""),
		"nodePath":    c.str("ai.dev.nodePath", ""),
		"envDesc": c.str("ai.dev.envDesc", ""),
	}
}

// ---------------------------------------------------- 图像与 OCR（全局选型，三处 OCR 消费者共用）

// OcrEngineKind 当前 OCR 引擎档位：local（本地 PP-OCRv4 链，缺省）/ v6（本地 PP-OCRv6 那一本）/
// windows（系统自带 OCR，仅 Windows）/ model（远程视觉模型）/ off（停用）。
// 取值域与 fields 里 ai.ocr.engine 的 opts 一致，消费方见 engine.NewOcrEngineFor。
func (c *aiManagementConfig) OcrEngineKind() string {
	return c.str("ai.ocr.engine", defaultOf("ai.ocr.engine"))
}

// OcrModelConfigId 「远程视觉模型」档位要用的 model_configs 行 id；空 = 未选。
// 这里刻意只存 id：baseUrl/apiKey/model 全在那一行里，密钥不走 config.properties 也不进 AllConfig 的 values。
func (c *aiManagementConfig) OcrModelConfigId() string {
	return c.str("ai.ocr.modelConfigId", "")
}

// OcrTaskPrompt 远程 OCR 档的任务提示词（要求回带 rect 的 JSON 数组）；空 = 用缺省那份。
func (c *aiManagementConfig) OcrTaskPrompt() string {
	return c.str("ai.ocr.taskPrompt", defaultOf("ai.ocr.taskPrompt"))
}

// ResumeMaxWaitMs 续连的最长等待上限（秒）。
func (c *aiManagementConfig) ResumeMaxWaitMs() int {
	return c.num("ai.agent.resumeMaxWaitMs", parseInt(defaultOf("ai.agent.resumeMaxWaitMs")))
}

// ResumePollMs 续连等待循环的轮询间隔（秒，可小数；消费侧 ×1000 得毫秒）。
func (c *aiManagementConfig) ResumePollMs() float64 {
	return c.numFloat("ai.agent.resumePollMs", parseFloat(defaultOf("ai.agent.resumePollMs")))
}

func (c *aiManagementConfig) QueueMaxPerSession() int {
	return c.num("ai.queue.maxPerSession", parseInt(defaultOf("ai.queue.maxPerSession")))
}

// QueueEvictIdleMs 入站队列空闲回收阈值（秒）。
func (c *aiManagementConfig) QueueEvictIdleMs() int64 {
	return c.numLong("ai.queue.evictIdleMs", parseLong(defaultOf("ai.queue.evictIdleMs")))
}

// SseIdleMs 消费端 SSE 在「无任务」时的最大保活时长（秒）。
func (c *aiManagementConfig) SseIdleMs() int64 {
	return c.numLong("ai.sse.idleMs", parseLong(defaultOf("ai.sse.idleMs")))
}

// WireIdleMs 上游 LLM 流式「线路静默」看门狗超时（毫秒）。独立于 SseIdleMs：
// 只关心「整条连接是否彻底无字节」，用于收尸真正死掉的连接（TCP 半开 / 代理卡死 /
// 对端崩溃但连接未断）——这类连接不发心跳，内容感知空闲超时也永远不触发。
// 默认 900000ms（15min），应 >= SseIdleMs 的 3 倍。
func (c *aiManagementConfig) WireIdleMs() int64 {
	return c.numLong("ai.sse.wireIdleMs", 900000)
}
