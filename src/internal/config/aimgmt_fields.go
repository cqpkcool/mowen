package config

// 本文件是「可编辑字段元信息」的唯一声明处：
// field 结构体、fields 全表、fieldVisibility 依赖显隐表、optionLabels 档位文案表。
//
// 与 aimgmt.go 的分工：那边负责读写三件套（AllConfig / UpdateConfig / current，
// 它们读这两张表）；全仓有一条「单文件不得超千行」的体量围栏
// （internal/web/repo_size_fence_test.go），表和读写放同一个文件就会撑爆那道栏。

// ------------------------------------------------------------ 可编辑字段元信息

// field 可编辑字段元信息：prop=properties 键，name=前端 getter 键，
// typ=int/long/float/bool/enum（数值与开关）/ string（单行文本）/ text（多行长文本，如 OCR 提示词）
// / modelConfig（值仍是字符串，存 model_configs 那一行的 id；前端画成下拉，不落明文密钥）。
// min/max 表示「展示/存储单位」下的取值范围（与前端 input.min/max 对齐），单位见 unit。
// 默认值来自 ai-default-specs.properties，不在此重复。
//
// 约定：配置在磁盘与运行期均以「展示单位」存放（例如秒），需要毫秒时由消费侧 ×1000 换算。
type field struct {
	prop, name, typ string
	min, max        float64
	group, label    string
	unit            string
	opts            []string
}

var fields = []field{
	{"ai.queue.maxPerSession", "queueMaxPerSession", "int", 1, 10000, "调度与连接", "单会话入站队列上限", "条", nil},
	{"ai.queue.evictIdleMs", "queueEvictIdleMs", "long", 1, 3600, "调度与连接", "空闲回收阈值", "秒", nil},
	{"ai.sse.idleMs", "sseIdleMs", "long", 1, 3600, "调度与连接", "SSE 空闲保活时长", "秒", nil},
	{"ai.sse.wireIdleMs", "wireIdleMs", "long", 60000, 3600000, "调度与连接", "上游流式线路静默看门狗超时", "毫秒", nil},
	{"ai.agent.loopThreshold", "loopThreshold", "int", 2, 100, "护栏与安全", "重复调用打转阈值", "次", nil},
	{"ai.agent.stagnationThreshold", "stagnationThreshold", "int", 2, 100, "护栏与安全", "停滞检测阈值", "次", nil},
	{"ai.agent.toolOutputLimit", "toolOutputLimit", "int", 200, 500000, "护栏与安全", "工具结果回喂上限", "字符", nil},
	// ── P0-1：工具输出分类型截断（终端/日志保头+保尾，尾部是失败原因）──
	{"ai.agent.toolOutputMiddleRatio", "toolOutputMiddleRatio", "int", 0, 100, "护栏与安全", "中段截断头部占比（0=纯保头）", "%", nil},
	// ── P0-4：doom-loop（同工具+同参数打转，与停滞分离）──
	{"ai.agent.doomLoopThreshold", "doomLoopThreshold", "int", 2, 50, "护栏与安全", "同参数打转告警阈值", "次", nil},
	{"ai.agent.doomLoopAction", "doomLoopAction", "enum", 0, 0, "护栏与安全", "打转触发动作", "", []string{"warn", "pause"}},
	{"ai.agent.eventOutputLimit", "eventOutputLimit", "int", 200, 100000, "护栏与安全", "事件输出回传上限", "字符", nil},
	{"ai.agent.attachTextCap", "attachTextCap", "int", 2000, 1000000, "护栏与安全", "附件文本注入上限", "字符", nil},
	{"ai.agent.defaultMode", "defaultMode", "enum", 0, 0, "对话模式", "默认工作模式", "", []string{"assistant", "ask", "plan", "agent"}},
	{"ai.agent.modelRetryCount", "modelRetryCount", "int", 0, 10, "对话模式", "模型调用失败重试次数", "次", nil},
	{"ai.agent.modelRetryBackoffMs", "modelRetryBackoffMs", "int", 0, 60000, "对话模式", "模型重试退避间隔", "ms", nil},
	{"ai.agent.maxLoopRounds", "maxLoopRounds", "int", 1, 5000, "对话模式", "最大工具循环轮数", "轮", nil},
	{"ai.loop.timeLimitMs", "loopTimeLimitMs", "long", 0, 7 * 24 * 60 * 60 * 1000, "对话模式", "agent loop 总时长上限", "ms", nil},
	{"ai.loop.maxModelCalls", "loopMaxModelCalls", "int", 0, 100000, "对话模式", "agent loop 模型调用上限", "次", nil},
	{"ai.loop.maxNodeExecs", "loopMaxNodeExecs", "int", 0, 2000000, "对话模式", "agent loop 节点执行熔断上限（0=按画布宽度自动推导）", "次", nil},
	{"ai.agent.e2eMaxIterations", "e2eMaxIterations", "int", 1, 100, "对话模式", "E2E 测试节点迭代上限", "轮", nil},
	{"ai.agent.resumeMaxWaitMs", "resumeMaxWaitMs", "int", 10, 604800, "对话模式", "连续等待上限", "秒", nil},
	{"ai.agent.resumePollMs", "resumePollMs", "float", 0, 5, "对话模式", "连续轮询间隔", "秒", nil},
	{"ai.context.charBudget", "contextCharBudget", "int", 2000, 500000, "上下文与工具", "上下文字符预算", "字符", nil},
	{"ai.context.tokenBudget", "contextTokenBudget", "int", 0, 1000000, "上下文与工具", "上下文压缩触发预算（0=按窗口推导）", "tokens", nil},
	{"ai.context.maxTokens", "contextMaxTokens", "int", 4000, 1000000, "上下文与工具", "上下文 Token 上限", "tokens", nil},
	{"ai.context.headProtect", "contextHeadProtect", "int", 0, 50, "上下文与工具", "头部保护条数", "条", nil},
	{"ai.context.tailRatio", "contextTailRatio", "int", 0, 60, "上下文与工具", "尾部窗口占比", "%", nil},
	{"ai.context.toolResultMaxChars", "contextToolResultMaxChars", "int", 0, 50000, "上下文与工具", "工具结果折叠阈值", "字符", nil},
	{"ai.context.compactTriggerPercent", "contextCompactTriggerPercent", "float", 0.1, 1.0, "上下文与工具", "压缩触发阈值（预算占比）", "", nil},
	{"ai.context.enforcement", "contextEnforcement", "enum", 0, 0, "上下文与工具", "压不到位时的保底", "", []string{"observe", "clip"}},
	{"ai.context.compactMode", "contextCompactMode", "enum", 0, 0, "上下文与工具", "压缩模式", "", []string{"fullreplace", "headtail"}},
	{"ai.context.compactSummarizerBudget", "contextCompactSummarizerBudget", "int", 0, 200000, "上下文与工具", "摘要器输入预算", "token", nil},
	// ── 防失忆：无损副仓 / 意图召回 / 长期锚点 ──
	{"ai.context.archiveEnabled", "contextArchiveEnabled", "bool", 0, 0, "防失忆", "工具原文写入无损副仓", "", nil},
	{"ai.context.archiveMaxRows", "contextArchiveMaxRows", "int", 50, 200000, "防失忆", "每会话副仓条数上限", "条", nil},
	{"ai.context.archiveMaxBytes", "contextArchiveMaxBytes", "int", 50000, 50000000, "防失忆", "每会话副仓字符上限", "字符", nil},
	{"ai.context.recallEnabled", "contextRecallEnabled", "bool", 0, 0, "防失忆", "按意图召回历史原文片段", "", nil},
	{"ai.context.recallMaxItems", "contextRecallMaxItems", "int", 1, 30, "防失忆", "单次召回最多回填条数", "条", nil},
	{"ai.context.recallMaxTokens", "contextRecallMaxTokens", "int", 500, 40000, "防失忆", "召回块 token 预算", "token", nil},
	{"ai.context.recallSnippetChars", "contextRecallSnippetChars", "int", 200, 8000, "防失忆", "单个片段窗口字符数", "字符", nil},
	{"ai.context.anchorEnabled", "contextAnchorEnabled", "bool", 0, 0, "防失忆", "长期记忆锚点常驻注入", "", nil},
	{"ai.context.userMemoryEnabled", "contextUserMemoryEnabled", "bool", 0, 0, "防失忆", "用户记忆常驻注入", "", nil},
	// ── P0-2：旧工具输出 prune（每轮渐进瘦身，先于压缩执行）──
	{"ai.context.pruneProtectTurns", "pruneProtectTurns", "int", 0, 20, "上下文与工具", "prune 保护最近轮数", "轮", nil},
	{"ai.context.pruneMinChars", "pruneMinChars", "int", 0, 100000, "上下文与工具", "prune 单条最小字符", "字符", nil},
	{"ai.context.pruneMinGainTokens", "pruneMinGainTokens", "int", 0, 200000, "上下文与工具", "prune 收益门槛", "token", nil},
	// ── P0-3：摘要 must-keep 验收 ──
	{"ai.context.summaryMinKeepRate", "summaryMinKeepRate", "float", 0, 1.0, "上下文与工具", "摘要约束保留率下限（0=关闭）", "", nil},
	{"ai.tool.readFile.maxLines", "toolReadFileMaxLines", "int", 1, 100000, "上下文与工具", "read_file 行数上限", "行", nil},
	{"ai.tool.readFile.maxLineLen", "toolReadFileMaxLineLen", "int", 1, 20000, "上下文与工具", "read_file 单行上限", "字符", nil},
	{"ai.skill.maxNameLen", "skillMaxNameLen", "int", 8, 256, "上下文与工具", "skill 名称最大长度", "字符", nil},
	{"ai.skill.maxDescLen", "skillMaxDescLen", "int", 32, 8192, "上下文与工具", "skill 描述最大长度", "字符", nil},
	{"ai.context.summaryMaxTokens", "summaryMaxTokens", "int", 256, 16000, "上下文与工具", "语义摘要最大 Token 数", "tokens", nil},
	{"ai.context.summaryMaxAttempts", "summaryMaxAttempts", "int", 0, 10, "上下文与工具", "摘要退化重试次数", "次", nil},
	{"ai.context.summaryRetryDelaySecs", "summaryRetryDelaySecs", "int", 0, 60, "上下文与工具", "摘要退化重试间隔", "秒", nil},
	{"ai.context.summaryMinChars", "summaryMinChars", "int", 0, 4000, "上下文与工具", "摘要退化判定字符下限", "字符", nil},
	{"ai.context.summaryFailThreshold", "summaryFailThreshold", "int", 1, 20, "上下文与工具", "进入冷却的连续失败阈值", "次", nil},
	{"ai.context.summaryCooldownMs", "summaryCooldownMs", "long", 0, 3600000, "上下文与工具", "摘要冷却窗口时长", "毫秒", nil},
	// ── 微信 1:1 自动回复（companion 进程内 Go 包，仅 Windows 桌面机）──
	{"ai.wechat.enabled", "weChatEnabled", "bool", 0, 0, "微信自动回复", "启用微信 1:1 自动回复", "", nil},
	{"ai.wechat.mode", "weChatMode", "enum", 0, 0, "微信自动回复", "接入模式", "", []string{"windows", "mock"}},
	{"ai.wechat.pollIntervalMs", "weChatPollIntervalMs", "int", 500, 60000, "微信自动回复", "轮询间隔（截屏频率）", "毫秒", nil},
	{"ai.wechat.dryRun", "weChatDryRun", "bool", 0, 0, "微信自动回复", "灰度：只填框不发送", "", nil},
	{"ai.wechat.maxHistory", "weChatMaxHistory", "int", 1, 50, "微信自动回复", "单客户上下文条数", "条", nil},
	{"ai.wechat.autoSend", "weChatAutoSend", "bool", 0, 0, "微信自动回复", "自动发送（否则只生成）", "", nil},
	{"ai.wechat.targetWorkerId", "weChatTargetWorkerId", "string", 0, 0, "微信自动回复", "承接回复的 worker", "", nil},
	// ── 开发者环境（全局默认，客户端本机工具链路径；纯存储/编辑，经通用 fields/AllConfig/UpdateConfig 通道）──
	{"ai.dev.mavenPath", "mavenPath", "string", 0, 0, "开发环境", "Maven 路径", "", nil},
	{"ai.dev.goPath", "goPath", "string", 0, 0, "开发环境", "Go 路径", "", nil},
	{"ai.dev.pythonPath", "pythonPath", "string", 0, 0, "开发环境", "Python 路径", "", nil},
	{"ai.dev.javaPath", "javaPath", "string", 0, 0, "开发环境", "Java 路径", "", nil},
	{"ai.dev.nodePath", "nodePath", "string", 0, 0, "开发环境", "Node.js 路径", "", nil},
	{"ai.dev.envDesc", "envDesc", "string", 0, 0, "开发环境", "开发环境说明（按「参数→角色」描述本机：developer 配置本体、agent 系统开发环境、操作系统）", "", nil},
	// ── 图像与 OCR（三处 OCR 消费者 image_ocr / desktop_ocr / desktop_perceive 的引擎选择，见 engine/ocr_factory.go）──
	// 缺省 local = 现状（本地 PP-OCRv4 → BYOK → 桩），改成 model 才走远程视觉模型。
	// v6 = PP-OCRv6 官方 ONNX 那一本（走 engine.NewOcrEngineFor 的点名档，不参与 local 的降级链）。
	// 这张清单是**面板与落盘白名单的唯一出处**：名单外的值整条静默丢弃（见 TestOcrEngineRejectsUnknownValue），
	// 加一档必须同时在 engine 工厂里加一条 case，否则面板上选中它却仍跑 local ——
	// 那一路由 TestOcrEngineTierListRoutesSomewhere 判（它现读这张表再逐档问工厂）。
	{"ai.ocr.engine", "ocrEngine", "enum", 0, 0, "图像与 OCR", "OCR 引擎", "", []string{"local", "v6", "windows", "model", "off"}},
	// typ=modelConfig：后端按字符串存取，前端画成「模型配置」下拉（选项来自 /api/ai/config/models），
	// 目的是不让用户手抄 mc-* 那种 id；apiKey 因此只存在于 model_configs 行里，绝不经 values 外泄。
	{"ai.ocr.modelConfigId", "ocrModelConfigId", "modelConfig", 0, 0, "图像与 OCR", "远程 OCR 用的模型配置", "", nil},
	{"ai.ocr.taskPrompt", "ocrTaskPrompt", "text", 0, 0, "图像与 OCR", "远程 OCR 任务提示词（要求回带 rect 的 JSON 数组）", "", nil},
}

// visibleWhen 一条「依赖显隐」规则：本字段仅在 field=Name 的取值落在 Equals 里时可见。
type visibleWhen struct {
	// Name 控制字段的 getter 名（如 ocrEngine）。
	Name string
	// Equals 控制字段取这些值时本字段才可见。
	Equals []string
}

// fieldVisibility 依赖显隐表。
//
// 单独一张表而不是给 field 加两列：fields 用的是位置化字面量（九个值），
// 加一列就要改全表 80 行，改动范围远超这件事本身的价值。
var fieldVisibility = map[string]visibleWhen{
	"ocrModelConfigId": {"ocrEngine", []string{"model"}},
	"ocrTaskPrompt":    {"ocrEngine", []string{"model"}},
}

// optionLabels 下拉档位的显示文案，键 = 「字段 getter 名.落盘取值」。
//
// 为什么单独一张表（同 fieldVisibility 的理由）：fields 用的是位置化字面量（九个值），
// 加一列要改全表 80 行，改动范围远超这件事本身的价值。
//
// 为什么文案必须由后端出：opts 同时是**落盘白名单**，那些取值是内部标识。前端原先只给
// defaultMode 一族备了对照表，其余五族（含 OCR 引擎）把 token 直接当标签画——
// 「local」到底是哪本模型、走不走降级，用户只能靠猜（2026-10-29 用户实报）。
//
// 每一档的文案都要点名它真的跑到哪：模型名或流程名。config 包的
// TestOptionLabelsCoverEveryEnumValue 按 opts 逐档点名，漏一行直接红。
var optionLabels = map[string]string{
	// ── 图像与 OCR：local 是唯一「一档三条退路」的那条链，必须写清次序；v6 刻意不降级。
	"ocrEngine.local":   "本地 PP-OCRv4（不在盘上则依次退远程 BYOK、空结果桩）",
	"ocrEngine.v6":      "本地 PP-OCRv6 官方 ONNX（只跑这一本，起不来就报错、不退回 v4）",
	"ocrEngine.windows": "Windows 系统自带 OCR（零模型文件；非 Windows 或本机无识别器时报错）",
	"ocrEngine.model":   "远程视觉模型（在「远程 OCR 用的模型配置」里选一行，凭证只存 id）",
	"ocrEngine.off":     "停用 OCR（任何图片都返回空结果）",
	// ── 对话模式：这四档的文案沿用前端旧表（那张表本轮删掉）。
	"defaultMode.assistant": "助理（直接干）",
	"defaultMode.ask":       "问答（只回答）",
	"defaultMode.plan":      "计划（先规划）",
	"defaultMode.agent":     "智能体模式",
	// ── 护栏与安全：warn/pause 的区别是「工具还跑不跑」。
	"doomLoopAction.warn":  "只注入告警（工具继续跑）",
	"doomLoopAction.pause": "暂停该工具（判定打转后不再执行它）",
	// ── 上下文与工具：压不到位的保底，与压缩模式各两档。
	"contextEnforcement.observe":     "只报读数（超限照样发给模型）",
	"contextEnforcement.clip":        "确定性硬裁（整组丢弃最旧，直到落回阈值）",
	"contextCompactMode.fullreplace": "整段一次性摘要（摘要器不可用时自动退为只摘要中段）",
	"contextCompactMode.headtail":    "只摘要中段（head/tail 原样保留，旧结构算法）",
	// ── 微信自动回复：接入模式两档，差别在碰不碰真微信。
	"weChatMode.windows": "真机截屏 + OCR + UI 自动化（只能跑在微信桌面机上）",
	"weChatMode.mock":    "内存假数据（不碰真微信，测试与非 Windows 缺省）",
}
