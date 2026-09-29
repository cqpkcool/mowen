package config

import (
	"embed"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

//go:embed resources/ai-default-specs.properties
var resourceFS embed.FS

// Version 展示用版本号（与打包版本保持一致，手动维护）。
const Version = "0.1.0"

const userFileName = "config.properties"

var log = common.LogOf("AiManagementConfig")

// defaultSpecText 内置默认配置原文（含注释），用于首启 seed 生成 config.properties。
var defaultSpecText string

// defaults 默认值的唯一权威来源：嵌入资源 ai-default-specs.properties。
// 内置加载、首启 seed、前端 schema 全部由此派生，避免默认值在多处重复维护导致漂移。
var defaults = func() props {
	p := newProps()
	b, err := resourceFS.ReadFile("resources/ai-default-specs.properties")
	if err != nil {
		log.Warn("内置默认配置资源 ai-default-specs.properties 未找到")
		return p
	}
	defaultSpecText = string(b)
	p.load(defaultSpecText)
	return p
}()

// defaultOf 取某 key 的内置默认值；未定义返回空串。
func defaultOf(key string) string { return defaults.get(key) }

// ------------------------------------------------------------ 系统属性（等价 Java -D）

var (
	sysPropsMu sync.RWMutex
	sysProps   = map[string]string{}
)

// SetSysProp 设置系统属性（由 CLI 参数解析写入，等价 Java System.setProperty）。
func SetSysProp(k, v string) {
	sysPropsMu.Lock()
	defer sysPropsMu.Unlock()
	sysProps[k] = v
}

// SysProp 读取系统属性。
func SysProp(k string) string {
	sysPropsMu.RLock()
	defer sysPropsMu.RUnlock()
	return sysProps[k]
}

// ------------------------------------------------------------ 实现

// aiManagementConfig 配置层实现：基于 properties 的配置读写。
//
// 加载顺序（后者覆盖前者）：
//  1. ai-default-specs.properties 内置默认（嵌入二进制）
//  2. <rootDir>/config.properties（本机数据目录，首次启动自动生成）
//  3. 环境变量 / 系统属性（MOWEN_PORT 等）
type aiManagementConfig struct {
	rootDir  string
	userFile string

	mu    sync.RWMutex
	props props
}

// NewAiManagementConfig 构造配置实现并完成加载。
func NewAiManagementConfig(rootDir string) ConfigService {
	root := common.AbsNorm(rootDir)
	c := &aiManagementConfig{
		rootDir:  root,
		userFile: filepath.Join(root, userFileName),
		props:    newProps(),
	}
	c.loadDefaults()
	rootErr := c.ensureDirs()
	c.seedUserFileIfAbsent()
	c.loadUserFile()
	c.backfillMissingDefaults()
	c.applyEnvOverrides()
	level, msg := readyLine(c.rootDir, rootErr)
	if level == "error" {
		log.Error(msg)
	} else {
		log.Info(msg)
	}
	return c
}

// readyLine 定「配置加载完了」这一句到底怎么说。
//
// 收成一份纯函数为的是能测：日志走的是全局异步通道，在测试里抓不到（抓 stdout 会与本族
// 其它用例抢句柄），而这一句的对错恰恰只有一件事 —— **数据根本来就建不出来时不许说「就绪」**。
// 之前它就是那么写的：实测 drive52 的 B/C/D 三组日志里，四行「创建目录失败」之后紧跟的
// 一句是「配置就绪」，再下一行才是「启动失败」。三句话里中间那句是假话，而它恰好是唯一
// 一句在说「走到哪一步了」的话，读日志的人会被它带偏成「配置没问题，是后面别的东西坏了」。
func readyLine(rootDir string, rootErr error) (level, msg string) {
	if rootErr != nil {
		return "error", "配置没有就绪：数据根目录不可用 rootDir=" + rootDir + ": " + rootErr.Error()
	}
	return "info", "配置就绪 rootDir=" + rootDir
}

// ensureDirs 建出数据根与它的三个子目录，交出**数据根自己**那一条失败（子目录的失败只 WARN：
// 它们各自的使用方在用到时会再报，而数据根建不出来是「这一轮启动必死」的那种）。
func (c *aiManagementConfig) ensureDirs() error {
	var rootErr error
	for _, p := range []string{c.rootDir, c.McpDir(), c.SkillsDir(), c.Workspace()} {
		if err := common.EnsureDir(p); err != nil {
			log.Warn("创建目录失败 " + p + ": " + err.Error())
			if p == c.rootDir {
				rootErr = err
			}
		}
	}
	return rootErr
}

func (c *aiManagementConfig) loadDefaults() {
	c.props.putAll(defaults)
}

// seedUserFileIfAbsent 首次启动在数据目录生成 config.properties。
// 内容由内置默认配置原样派生（含注释），已存在则原样保留，绝不覆盖用户改动。
func (c *aiManagementConfig) seedUserFileIfAbsent() {
	if common.Exists(c.userFile) {
		return
	}
	var sb strings.Builder
	sb.WriteString("# mowen-worker 本机配置（数据目录，勿提交到仓库）\n")
	sb.WriteString("# 由内置默认配置生成；修改后重启服务生效。\n")
	sb.WriteString("# 模型相关配置已迁移至数据库 model_configs 表，请在前端「模型设置」中维护。\n\n")
	sb.WriteString(defaultSpecText)
	if err := os.WriteFile(c.userFile, []byte(sb.String()), 0o644); err != nil {
		log.Warn("生成配置模板失败: " + err.Error())
		return
	}
	log.Info("已生成本机配置模板: " + c.userFile)
}

func (c *aiManagementConfig) loadUserFile() {
	b, err := os.ReadFile(c.userFile)
	if err != nil {
		return
	}
	p := newProps()
	p.load(string(b))
	c.props.putAll(p)
}

// backfillMissingDefaults 启动自愈：老版本 seed 出来的 config.properties 缺少新键时，
// 用当前合并值（用户值优先、缺失取内置默认）回写磁盘，避免「新配置项改了不生效/重启丢失」。
// 注意：不能检查内存 props（loadDefaults 已预填全部默认值），必须检查磁盘文件实际含有的键。
func (c *aiManagementConfig) backfillMissingDefaults() {
	b, err := os.ReadFile(c.userFile)
	if err != nil {
		return
	}
	disk := newProps()
	disk.load(string(b))
	missing := 0
	for _, k := range userFileKeys {
		if _, ok := disk[k]; !ok {
			missing++
		}
	}
	if missing == 0 {
		return
	}
	log.Info("配置自愈：磁盘缺失键 " + strconv.Itoa(missing) + " 项，已按当前值回写")
	if body := c.renderUserFile(); body != "" {
		if err := os.WriteFile(c.userFile, []byte(body), 0o644); err != nil {
			log.Warn("配置自愈回写失败: " + err.Error())
		}
	}
}

func (c *aiManagementConfig) applyEnvOverrides() {
	c.put("ai.server.port", pick("MOWEN_PORT", "ai.server.port"))
	c.put("ai.debug.log", pick("MOWEN_DEBUG_LOG", "ai.debug.log"))
}

// pick 环境变量优先，其次系统属性；均空返回空串。
func pick(env, sysProp string) string {
	if v := strings.TrimSpace(os.Getenv(env)); v != "" {
		return v
	}
	return strings.TrimSpace(SysProp(sysProp))
}

func (c *aiManagementConfig) put(key, value string) {
	if strings.TrimSpace(value) != "" {
		c.props.set(key, strings.TrimSpace(value))
	}
}

// ------------------------------------------------------------ 取值助手（加读锁）

func (c *aiManagementConfig) str(key, def string) string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.props.str(key, def)
}

func (c *aiManagementConfig) num(key string, def int) int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.props.num(key, def)
}

func (c *aiManagementConfig) numLong(key string, def int64) int64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.props.numLong(key, def)
}

func (c *aiManagementConfig) numFloat(key string, def float64) float64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.props.float(key, def)
}

func (c *aiManagementConfig) boolean(key string, def bool) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.props.boolean(key, def)
}

// ------------------------------------------------------------ ConfigService 实现

func (c *aiManagementConfig) RootDir() string { return c.rootDir }

func (c *aiManagementConfig) DBPath() string { return filepath.Join(c.rootDir, "worker.db") }

func (c *aiManagementConfig) McpDir() string { return filepath.Join(c.rootDir, "mcp") }

func (c *aiManagementConfig) SkillsDir() string { return filepath.Join(c.rootDir, "skills") }

func (c *aiManagementConfig) Workspace() string { return filepath.Join(c.rootDir, "workspace") }

func (c *aiManagementConfig) Host() string {
	return c.str("ai.server.host", defaultOf("ai.server.host"))
}

func (c *aiManagementConfig) Port() int {
	if sys := strings.TrimSpace(SysProp("ai.server.port")); sys != "" {
		if n, err := strconv.Atoi(sys); err == nil {
			return n
		}
	}
	return c.num("ai.server.port", parseInt(defaultOf("ai.server.port")))
}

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

// ReviewerTimeoutMs 评审级独立超时（毫秒）：非流式评审调用 client.Chat 的总耗时上限，默认 120s。
// 与 worker 的 model.timeoutMs 解耦——评审员端点挂起（内网网关偶发 blink）时按此上限放弃评审，
// 走「评审调用失败」红线分支（Decision=error），绝不给 worker 回灌任何内容（R-6）。
func (c *aiManagementConfig) ReviewerTimeoutMs() int {
	return c.num("reviewer.timeoutMs", 120000)
}

// ReviewerMaxLoopRounds 评审员内部 agent loop 最大轮数，默认 8。
// 不复用 worker 的 ai.agent.maxLoopRounds（默认 300），否则模型不吐 VERDICT 时会空转到 300 轮（R-5/③）。
func (c *aiManagementConfig) ReviewerMaxLoopRounds() int {
	return c.num("reviewer.maxLoopRounds", 8)
}

// ReviewAsync 评审调度是否异步剥离 drain（P1-4）。默认 false（同步，与历史行为一致）；
// true 时评审链交给独立评审池、drain 立即释放 worker 调度槽，评审池持有 producing 窗口跑完评审链（渲染等价）。
func (c *aiManagementConfig) ReviewAsync() bool {
	return c.boolean("review.async", false)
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

func (c *aiManagementConfig) ContextCharBudget() int {
	return c.num("ai.context.charBudget", parseInt(defaultOf("ai.context.charBudget")))
}

// SummaryPolicy 语义摘要器（压缩）运行期策略：全部字段可经 ai.context.summary* 全局配置。
func (c *aiManagementConfig) SummaryPolicy() SummaryPolicy {
	return SummaryPolicy{
		MaxTokens:      c.num("ai.context.summaryMaxTokens", 4000),
		MaxAttempts:    c.num("ai.context.summaryMaxAttempts", 2),
		RetryDelaySecs: c.num("ai.context.summaryRetryDelaySecs", 3),
		MinChars:       c.num("ai.context.summaryMinChars", 200),
		FailThreshold:  c.num("ai.context.summaryFailThreshold", 3),
		CooldownMs:     c.numLong("ai.context.summaryCooldownMs", 60000),
	}
}

// contextTokenBudgetWindowRatio 未显式配置 token 预算时，按模型上下文窗口的该比例推导压缩预算。
// 留 15% 给模型输出与提示词固有开销（与 ContextCompactTriggerPercent 的 0.85 语义互补：
// 预算已是窗口的 85%，再乘触发阈值 0.85 得到实际触发点 ≈ 窗口的 72%，仍有充足 reserve）。
const contextTokenBudgetWindowRatio = 0.85

// ContextTokenBudget 上下文 token 预算（对齐 grok-build/hermes 的 token 预算语义）。
//
// 回退链（P0-1，2026-09-11 修正）：
//  1. 显式 ai.context.tokenBudget（>0 时最优先，供运维/单测钉死）；
//  2. ai.context.maxTokens × contextTokenBudgetWindowRatio（**按模型窗口推导**，推荐默认）；
//  3. ai.context.charBudget / 4（末位启发式，仅在完全没有窗口信息时兜底）。
//
// ⚠️ 关键修正说明：旧实现为 `tokenBudget ?? charBudget/4 = 48000/4 = 12000`，仅为 128k 窗口的
// **8%**。后果是长任务每隔 compactEvery(8) 轮就必然越过阈值被压缩一次，而压缩正是
// 「模型失忆 → 把刚产出的交付物从头重建 → 上下文暴涨 → 再次压缩」死循环的扳机。
// 压缩预算必须与**模型窗口**挂钩，而非与字符预算挂钩——两者是不同维度的量。
// 同时，按窗口推导（而非把 108800 硬编码进 properties）能让 worker 级 maxTokens 覆盖
// 自动生效（如 32k 窗口模型自动得到 27200 预算），避免小窗口模型被大预算撑爆。
func (c *aiManagementConfig) ContextTokenBudget() int {
	if v := c.num("ai.context.tokenBudget", 0); v > 0 {
		return v
	}
	if m := c.ContextMaxTokens(); m > 0 {
		return int(float64(m) * contextTokenBudgetWindowRatio)
	}
	if b := c.ContextCharBudget(); b > 0 {
		return b / 4
	}
	return 0
}

// ---------------------------------------------------- 防失忆（无损副仓 + 意图召回 + 长期锚点）
//
// 这一组开关对应 docs/anti-amnesia-recall-design.md。一句话背景：
// 压缩机制回答的是「上下文装不下怎么办」（答案是丢掉一部分），
// 召回机制回答的是「用户现在问的东西已经被丢了怎么办」（答案是按当前提问取回来）。
// 只做前者，做得再精致也只是「丢得更优雅」。

// ContextArchiveEnabled 是否把工具输出**原文**写入 context_archives（默认开）。
//
// 写入时机红线：必须在 default_agent.execTool 里 clip/truncateOutput **之前**写。
// 用截断后的版本入库，本表就退化成 messages 的副本，失去全部意义。
func (c *aiManagementConfig) ContextArchiveEnabled() bool {
	return c.boolean("ai.context.archiveEnabled", parseBool(defaultOf("ai.context.archiveEnabled")))
}

// ContextRecallEnabled 是否启用「按用户本轮提问检索历史原文并回填」（默认开）。
func (c *aiManagementConfig) ContextRecallEnabled() bool {
	return c.boolean("ai.context.recallEnabled", parseBool(defaultOf("ai.context.recallEnabled")))
}

// ContextRecallMaxItems 单次召回最多回填的文档条数（默认 6）。
func (c *aiManagementConfig) ContextRecallMaxItems() int {
	return c.num("ai.context.recallMaxItems", parseInt(defaultOf("ai.context.recallMaxItems")))
}

// ContextRecallMaxTokens 召回块的 token 预算（默认 4000）。
func (c *aiManagementConfig) ContextRecallMaxTokens() int {
	return c.num("ai.context.recallMaxTokens", parseInt(defaultOf("ai.context.recallMaxTokens")))
}

// ContextRecallSnippetChars 单个片段窗口的字符数（默认 900）。
func (c *aiManagementConfig) ContextRecallSnippetChars() int {
	return c.num("ai.context.recallSnippetChars", parseInt(defaultOf("ai.context.recallSnippetChars")))
}

// ---------------------------------------------------- P0-2 旧工具输出 prune（每轮渐进瘦身）
//
// prune 与压缩的关系：压缩是「整段摘要」这种高失忆动作，prune 只抹掉「最近 N 轮之外、
// 已不太可能被用到的工具结果原文」。prune 先跑，常常能把上下文压回阈值内，从而避免一次整段摘要。

// ContextPruneProtectTurns prune 跳过最近 N 个模型轮次（默认 2）。
func (c *aiManagementConfig) ContextPruneProtectTurns() int {
	return c.num("ai.context.pruneProtectTurns", parseInt(defaultOf("ai.context.pruneProtectTurns")))
}

// ContextPruneMinChars 单条工具结果小于该字符数不清理（默认 1500）。
func (c *aiManagementConfig) ContextPruneMinChars() int {
	return c.num("ai.context.pruneMinChars", parseInt(defaultOf("ai.context.pruneMinChars")))
}

// ContextPruneMinGainTokens 累计收益低于该 token 数则整体不动手（默认 20000，防抖动）。
func (c *aiManagementConfig) ContextPruneMinGainTokens() int {
	return c.num("ai.context.pruneMinGainTokens", parseInt(defaultOf("ai.context.pruneMinGainTokens")))
}

// ContextSummaryMinKeepRate P0-3：摘要验收下限（0–1，默认 0.7）。
// 原文里「丢了会翻转语义」的 token（否定/情态词 + 硬实体）在摘要中的保留率低于该值 →
// 先重试一次摘要，仍不足则用确定性的 [关键约束] 原句块补齐。0 = 关闭验收。
func (c *aiManagementConfig) ContextSummaryMinKeepRate() float64 {
	return c.numFloat("ai.context.summaryMinKeepRate", parseFloat(defaultOf("ai.context.summaryMinKeepRate")))
}

// ContextAnchorEnabled 是否每次模型调用都注入 [长期记忆] 锚点块（默认开）。
//
// 与压缩期注入的 [原始需求]/[工作台账]/[任务进度] 的区别：
// 那些只在**压缩发生时**注入（上下文没超预算时模型反而看不到），且是名字级（文件名清单）；
// 锚点块每次都注入，且包含用户明确说过的约束原句（「不要修改 package.json」这类一旦被
// 摘要改写就会反向错误的内容）。
func (c *aiManagementConfig) ContextAnchorEnabled() bool {
	return c.boolean("ai.context.anchorEnabled", parseBool(defaultOf("ai.context.anchorEnabled")))
}

func (c *aiManagementConfig) ContextMaxTokens() int {
	return c.num("ai.context.maxTokens", parseInt(defaultOf("ai.context.maxTokens")))
}

func (c *aiManagementConfig) ContextHeadProtect() int {
	return c.num("ai.context.headProtect", parseInt(defaultOf("ai.context.headProtect")))
}

func (c *aiManagementConfig) ContextTailRatio() int {
	return c.num("ai.context.tailRatio", parseInt(defaultOf("ai.context.tailRatio")))
}

func (c *aiManagementConfig) ContextToolResultMaxChars() int {
	return c.num("ai.context.toolResultMaxChars", parseInt(defaultOf("ai.context.toolResultMaxChars")))
}

// ContextCompactEvery agent loop 长任务上下文压缩节奏：每 N 轮模型调用强制重跑一次压缩
// （0 或负 = 关闭，仅按预算触发）。默认 8。
func (c *aiManagementConfig) ContextCompactEvery() int {
	return c.num("ai.context.compactEvery", parseInt(defaultOf("ai.context.compactEvery")))
}

// ContextCompactTriggerPercent 运行期压缩触发阈值（百分比 0-1）。默认 0.85。
// 估算 token 超过「预算 × 该阈值」即触发，显式留出 ~15% reserve 余量，避免逼近窗口上限才压。
func (c *aiManagementConfig) ContextCompactTriggerPercent() float64 {
	return c.numFloat("ai.context.compactTriggerPercent", parseFloat(defaultOf("ai.context.compactTriggerPercent")))
}

// ContextCompactMinSavedTokens 最小节省阈值（token）。默认 2000。
// 压缩后节省 token 不足该值视为「压了等于没压」，放弃本次压缩并维持原消息，
// 防止抖动与无谓扰动（对齐 grok-build min_compactable_tokens 思想）。
func (c *aiManagementConfig) ContextCompactMinSavedTokens() int {
	return c.num("ai.context.compactMinSavedTokens", parseInt(defaultOf("ai.context.compactMinSavedTokens")))
}

// ContextCompactMinNewTokens 周期性压缩的前置门槛（P1-2）：距上次压缩以来新增 token 不足该值时，
// 即使轮数到了也跳过。默认 4000。
//
// 背景：compactEvery=8 是「每 8 轮无条件压一次」。短任务里上下文可能只有 2000 token 也被摘要一遍——
// 既浪费一次 LLM 调用，又凭空制造一次失忆机会（每次压缩都是「压缩→失忆→重做」死循环的潜在扳机）。
func (c *aiManagementConfig) ContextCompactMinNewTokens() int {
	return c.num("ai.context.compactMinNewTokens", parseInt(defaultOf("ai.context.compactMinNewTokens")))
}

// ContextCompactMode 压缩模式（对齐 grok-build IntraCompactionMode）。默认 "fullreplace"。
func (c *aiManagementConfig) ContextCompactMode() string {
	return c.str("ai.context.compactMode", defaultOf("ai.context.compactMode"))
}

// ContextCompactMaxReductionRatio 收缩护栏（0-1）。默认 0.8（至少缩 20%）。
func (c *aiManagementConfig) ContextCompactMaxReductionRatio() float64 {
	return c.numFloat("ai.context.compactMaxReductionRatio", parseFloat(defaultOf("ai.context.compactMaxReductionRatio")))
}

// ContextCompactMinCompactableTokens token 下限。默认 5000。
func (c *aiManagementConfig) ContextCompactMinCompactableTokens() int {
	return c.num("ai.context.compactMinCompactableTokens", parseInt(defaultOf("ai.context.compactMinCompactableTokens")))
}

// ContextCompactSummarizerBudget 摘要器输入预算（token）。0 = 自动。
func (c *aiManagementConfig) ContextCompactSummarizerBudget() int {
	v := c.num("ai.context.compactSummarizerBudget", parseInt(defaultOf("ai.context.compactSummarizerBudget")))
	if v > 0 {
		return v
	}
	// 自动：模型上下文窗口 − 摘要输出上限 − 提示词/开销预留，且不超硬上限保护。
	auto := c.ContextMaxTokens() - 2000 - 2048
	if auto < 8000 {
		auto = 8000
	}
	if auto > 120_000 {
		auto = 120_000
	}
	return auto
}

func (c *aiManagementConfig) ToolReadFileMaxLines() int {
	return c.num("ai.tool.readFile.maxLines", parseInt(defaultOf("ai.tool.readFile.maxLines")))
}

func (c *aiManagementConfig) ToolReadFileMaxLineLen() int {
	return c.num("ai.tool.readFile.maxLineLen", parseInt(defaultOf("ai.tool.readFile.maxLineLen")))
}

func (c *aiManagementConfig) SkillMaxNameLen() int {
	return c.num("ai.skill.maxNameLen", parseInt(defaultOf("ai.skill.maxNameLen")))
}

func (c *aiManagementConfig) SkillMaxDescLen() int {
	return c.num("ai.skill.maxDescLen", parseInt(defaultOf("ai.skill.maxDescLen")))
}

func (c *aiManagementConfig) DebugLogEnabled() bool {
	return c.boolean("ai.debug.log", parseBool(defaultOf("ai.debug.log")))
}

// WorkerDefaults 全局 worker 默认配置（记忆 + 能力开关），作为每个 worker 的基座。
func (c *aiManagementConfig) WorkerDefaults() jsonx.Object {
	c.mu.RLock()
	raw := c.props.get("ai.worker.defaults")
	c.mu.RUnlock()
	return normalizeWorkerDefaults(raw)
}

// normalizeWorkerDefaults 解析并补齐 worker 默认配置结构（不涉及锁，便于持锁场景复用）。
func normalizeWorkerDefaults(raw string) jsonx.Object {
	o := jsonx.ParseObject(raw)
	if o == nil {
		o = jsonx.NewObject()
	}
	// 补齐缺失键，保证前端拿到的结构稳定
	for _, k := range []string{"userMemory", "clientConfig", "nonEmployeeInfo"} {
		if !o.Has(k) {
			o.Put(k, "")
		}
	}
	for _, key := range []string{"tools", "skills", "mcp"} {
		cap := o.Obj(key)
		if cap == nil {
			cap = jsonx.NewObject()
		}
		if !cap.Has("enabled") {
			cap.Put("enabled", true)
		}
		if !cap.Has("disabled") {
			cap.Put("disabled", jsonx.NewArray())
		}
		o.Put(key, cap)
	}
	return o
}

// ------------------------------------------------------------ 可编辑字段元信息

// field 可编辑字段元信息：prop=properties 键，name=前端 getter 键，typ=int/long/float/bool/enum。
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
	{"ai.context.compactEvery", "contextCompactEvery", "int", 0, 500, "上下文与工具", "长任务上下文压缩间隔", "轮", nil},
	{"ai.context.compactTriggerPercent", "contextCompactTriggerPercent", "float", 0.1, 1.0, "上下文与工具", "压缩触发阈值（预算占比）", "", nil},
	{"ai.context.compactMinSavedTokens", "contextCompactMinSavedTokens", "int", 0, 100000, "上下文与工具", "最小节省阈值", "token", nil},
	{"ai.context.compactMinNewTokens", "contextCompactMinNewTokens", "int", 0, 100000, "上下文与工具", "周期压缩新增门槛", "token", nil},
	{"ai.context.compactMode", "contextCompactMode", "enum", 0, 0, "上下文与工具", "压缩模式", "", []string{"fullreplace", "headtail"}},
	{"ai.context.compactMaxReductionRatio", "contextCompactMaxReductionRatio", "float", 0.1, 1.0, "上下文与工具", "收缩护栏比例", "", nil},
	{"ai.context.compactMinCompactableTokens", "contextCompactMinCompactableTokens", "int", 0, 100000, "上下文与工具", "最小可压 token 下限", "token", nil},
	{"ai.context.compactSummarizerBudget", "contextCompactSummarizerBudget", "int", 0, 200000, "上下文与工具", "摘要器输入预算", "token", nil},
	// ── 防失忆：无损副仓 / 意图召回 / 长期锚点 ──
	{"ai.context.archiveEnabled", "contextArchiveEnabled", "bool", 0, 0, "防失忆", "工具原文写入无损副仓", "", nil},
	{"ai.context.recallEnabled", "contextRecallEnabled", "bool", 0, 0, "防失忆", "按意图召回历史原文片段", "", nil},
	{"ai.context.recallMaxItems", "contextRecallMaxItems", "int", 1, 30, "防失忆", "单次召回最多回填条数", "条", nil},
	{"ai.context.recallMaxTokens", "contextRecallMaxTokens", "int", 500, 40000, "防失忆", "召回块 token 预算", "token", nil},
	{"ai.context.recallSnippetChars", "contextRecallSnippetChars", "int", 200, 8000, "防失忆", "单个片段窗口字符数", "字符", nil},
	{"ai.context.anchorEnabled", "contextAnchorEnabled", "bool", 0, 0, "防失忆", "长期记忆锚点常驻注入", "", nil},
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
	{"reviewer.timeoutMs", "reviewerTimeoutMs", "int", 1000, 600000, "评审", "评审调用超时", "毫秒", nil},
	{"reviewer.maxLoopRounds", "reviewerMaxLoopRounds", "int", 1, 100, "评审", "评审最大空转轮数", "轮", nil},
	{"review.async", "reviewAsync", "bool", 0, 0, "评审", "评审异步剥离 drain", "", nil},
}

// AllConfig 完整配置快照：{ values, schema }。
// values 与 schema 中的数值均以「展示单位」（如秒）透出，浏览器侧零感知换算；
// 需要毫秒时由后端消费侧 ×1000 换算。
func (c *aiManagementConfig) AllConfig() jsonx.Object {
	v := jsonx.NewObject()
	v.Put("host", c.Host())
	v.Put("port", c.Port())
	v.Put("rootDir", c.rootDir)
	v.Put("dbPath", c.DBPath())
	v.Put("workspace", c.Workspace())
	v.Put("mcpDir", c.McpDir())
	v.Put("skillsDir", c.SkillsDir())
	v.Put("version", Version)
	v.Put("workerDefaults", c.WorkerDefaults())
	for _, f := range fields {
		v.Put(f.name, c.current(f))
	}

	schema := jsonx.NewArray()
	for _, f := range fields {
		s := jsonx.NewObject()
		s.Put("name", f.name)
		s.Put("prop", f.prop)
		s.Put("type", f.typ)
		s.Put("min", f.min)
		s.Put("max", f.max)
		// def 按字段类型解析为数值/布尔，与 values 的类型对齐（前端据此渲染默认值/占位符）。
		switch f.typ {
		case "int":
			s.Put("def", parseInt(defaultOf(f.prop)))
		case "long":
			s.Put("def", parseLong(defaultOf(f.prop)))
		case "float":
			s.Put("def", parseFloat(defaultOf(f.prop)))
		case "bool":
			s.Put("def", parseBool(defaultOf(f.prop)))
		default:
			s.Put("def", defaultOf(f.prop))
		}
		s.Put("group", f.group)
		s.Put("label", f.label)
		s.Put("unit", f.unit)
		if len(f.opts) > 0 {
			s.Put("options", jsonx.StrArray(f.opts))
		}
		schema.Add(s)
	}
	o := jsonx.NewObject()
	o.Put("values", v)
	o.Put("schema", schema)
	return o
}

func (c *aiManagementConfig) current(f field) any {
	def := defaultOf(f.prop)
	switch f.typ {
	case "int":
		return c.num(f.prop, parseInt(def))
	case "long":
		return c.numLong(f.prop, parseLong(def))
	case "float":
		return c.numFloat(f.prop, parseFloat(def))
	case "bool":
		return c.boolean(f.prop, parseBool(def))
	default:
		return c.str(f.prop, def)
	}
}

// UpdateConfig 全量更新可编辑运行期参数：越界自动夹取，写回 config.properties 并热更新。
//
// 输入按「展示单位」（如秒）透传，直接落盘（磁盘即展示单位）；clamp 边界与 AllConfig 的 min/max 一致。
// 消费侧需毫秒时自行 ×1000 换算。
func (c *aiManagementConfig) UpdateConfig(patch jsonx.Object) {
	if patch == nil {
		return
	}
	c.mu.Lock()
	for _, f := range fields {
		if !patch.Has(f.name) {
			continue
		}
		switch f.typ {
		case "enum":
			val := strings.TrimSpace(patch.Str(f.name))
			for _, o := range f.opts {
				if o == val {
					c.props.set(f.prop, val)
					break
				}
			}
		case "int":
			storage := clamp(patch.Long(f.name), int64(f.min), int64(f.max))
			c.props.set(f.prop, strconv.FormatInt(storage, 10))
		case "long":
			storage := clamp(patch.Long(f.name), int64(f.min), int64(f.max))
			c.props.set(f.prop, strconv.FormatInt(storage, 10))
		case "float":
			v := clampFloat(patch.Float(f.name), f.min, f.max)
			c.props.set(f.prop, strconv.FormatFloat(v, 'f', -1, 64))
		case "bool":
			c.props.set(f.prop, strconv.FormatBool(patch.Bool(f.name)))
		default: // str
			c.props.set(f.prop, strings.TrimSpace(patch.Str(f.name)))
		}
	}
	// 全局 worker 默认配置（记忆 + 能力开关）：整体覆盖式保存
	if patch.Has("workerDefaults") {
		if wd := patch.Obj("workerDefaults"); wd != nil {
			merged := normalizeWorkerDefaults(c.props.get("ai.worker.defaults"))
			for k, val := range wd {
				merged.Put(k, val)
			}
			c.props.set("ai.worker.defaults", merged.JSON())
		}
	}
	// 一致性校正：提前反馈触发点必须 < 停滞硬阈值，否则退化为硬阈值前一步
	t := c.props.num("ai.agent.stagnationThreshold", parseInt(defaultOf("ai.agent.stagnationThreshold")))
	fa := c.props.num("ai.agent.stagnationFeedbackAt", parseInt(defaultOf("ai.agent.stagnationFeedbackAt")))
	if fa >= t {
		fa = max(1, t-1)
		c.props.set("ai.agent.stagnationFeedbackAt", strconv.Itoa(fa))
	}
	body := c.renderUserFile()
	// B7：写盘纳入锁内，避免两个并发 UpdateConfig 交叉落盘导致磁盘配置丢失（后落盘者覆盖先改动的 body）
	if err := os.WriteFile(c.userFile, []byte(body), 0o644); err != nil {
		c.mu.Unlock()
		log.Warn("持久化基础信息失败: " + err.Error())
		return
	}
	c.mu.Unlock()
	log.Info("运行参数已全量更新并持久化")
}

// userFileKeys 持久化到本机 config.properties 的键列表（renderUserFile 与单测共用同一份权威）。
// 新增可配置项时**必须**在此登记，否则用户修改不会落盘（历史上多次漏登记导致「改了不生效」）。
var userFileKeys = []string{
	"ai.server.host", "ai.server.port",
	"ai.agent.maxLoopRounds", "ai.agent.defaultMode",
	"ai.loop.timeLimitMs", "ai.loop.maxModelCalls", "ai.loop.maxNodeExecs",
	"ai.agent.e2eMaxIterations",
	"ai.agent.loopThreshold", "ai.agent.stagnationThreshold",
	"ai.agent.toolOutputLimit", "ai.agent.eventOutputLimit", "ai.agent.attachTextCap",
	// P0-1 分类型截断 / P0-4 打转检测
	"ai.agent.toolOutputMiddleRatio", "ai.agent.doomLoopThreshold", "ai.agent.doomLoopAction",
	// P0-2 prune / P0-3 摘要验收
	"ai.context.pruneProtectTurns", "ai.context.pruneMinChars", "ai.context.pruneMinGainTokens",
	"ai.context.summaryMinKeepRate",
	"ai.agent.stagnationFeedback", "ai.agent.stagnationFeedbackAt",
	"ai.agent.modelRetryCount", "ai.agent.modelRetryBackoffMs", "ai.agent.resumeMaxWaitMs", "ai.agent.resumePollMs",
	"ai.queue.maxPerSession", "ai.queue.evictIdleMs",
	"ai.sse.idleMs", "ai.sse.wireIdleMs", "ai.context.charBudget", "ai.context.maxTokens", "ai.context.tokenBudget",
	"ai.context.headProtect", "ai.context.tailRatio", "ai.context.toolResultMaxChars",
	"ai.context.compactEvery", "ai.context.compactTriggerPercent", "ai.context.compactMinSavedTokens", "ai.context.compactMinNewTokens",
	"ai.context.compactMode", "ai.context.compactMaxReductionRatio", "ai.context.compactMinCompactableTokens", "ai.context.compactSummarizerBudget",
	// 防失忆（无损副仓 + 意图召回 + 长期锚点）
	"ai.context.archiveEnabled", "ai.context.recallEnabled", "ai.context.recallMaxItems",
	"ai.context.recallMaxTokens", "ai.context.recallSnippetChars", "ai.context.anchorEnabled",
	"ai.context.summaryMaxTokens", "ai.context.summaryMaxAttempts", "ai.context.summaryRetryDelaySecs",
	"ai.context.summaryMinChars", "ai.context.summaryFailThreshold", "ai.context.summaryCooldownMs",
	"reviewer.timeoutMs", "reviewer.maxLoopRounds", "review.async",
	"ai.tool.readFile.maxLines", "ai.tool.readFile.maxLineLen",
	"ai.skill.maxNameLen", "ai.skill.maxDescLen",
	"ai.debug.log",
	"ai.worker.defaults",
}

// renderUserFile 渲染当前合并后的 props 为 config.properties 文本（调用方须持有锁）。
func (c *aiManagementConfig) renderUserFile() string {
	var sb strings.Builder
	sb.WriteString("# mowen-worker 本机配置（数据目录，勿提交到仓库）\n")
	sb.WriteString("# 由「基础信息维护」界面写入；host / port 需重启服务生效，其余运行期参数即时生效。\n")
	sb.WriteString("# 模型相关配置已迁移至数据库 model_configs 表。\n\n")
	for _, k := range userFileKeys {
		if v, ok := c.props[k]; ok {
			sb.WriteString(k + "=" + v + "\n")
		}
	}
	return sb.String()
}

func clamp(n, lo, hi int64) int64 {
	if n < lo {
		return lo
	}
	if n > hi {
		return hi
	}
	return n
}

// clampFloat 与 clamp 等价，作用于浮点（用于秒为单位的亚秒级字段，如 resumePollMs）。
func clampFloat(n, lo, hi float64) float64 {
	if n < lo {
		return lo
	}
	if n > hi {
		return hi
	}
	return n
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// defaultRootName 是「命令行与系统属性都没写根」时那一份数据根的名字。
const defaultRootName = ".mowen"

// ResolveRootDir 解析 --rootDir 命令行参数：命令行 → 系统属性 ai.rootDir → 缺省根。
//
// 这一层只负责「把宿主事实递进去」，三条口径本身住在 defaultRootDir 里（那里能测）。
func ResolveRootDir(args []string) string {
	return resolveRootDir(args, os.Executable, os.TempDir)
}

func resolveRootDir(args []string, exePath func() (string, error), tempDir func() string) string {
	dir := ""
	for i := 0; i < len(args); i++ {
		if args[i] == "--rootDir" && i+1 < len(args) {
			dir = args[i+1]
			break
		}
		if strings.HasPrefix(args[i], "--rootDir=") {
			dir = strings.TrimPrefix(args[i], "--rootDir=")
			break
		}
	}
	if strings.TrimSpace(dir) == "" {
		dir = SysProp("ai.rootDir")
	}
	if strings.TrimSpace(dir) == "" {
		path, err := exePath()
		if err != nil {
			// 取不到 exe 位置时按「没有这份事实」处理：交给 defaultRootDir 回落 cwd。
			path = ""
		}
		dir = defaultRootDir(path, tempDir())
	}
	return common.AbsNorm(dir)
}

// defaultRootDir 定那份缺省数据根落在**哪里**。纯函数：两份宿主事实都从外面递进来
// （exePath = os.Executable 的结果，取不到传空；tempDir = os.TempDir），三条口径都能在测里构造。
//
// 为什么不能跟着当前工作目录（这就是改这一族的理由，真机量过的：drive63）：同一个 exe 从不同
// 地方被拉起来，cwd 是不一样的 —— 快捷方式把「起始位置」填成别处、从别的目录敲全路径、外壳拉起
// 登录项时给的工作目录由不得我们。而数据根跟着 cwd 走的后果不是「路径不好看」，是**同一份应用有
// 两套数据**：昨天在那里建的任务今天不见了，而用户手上没有任何线索把这两件事连起来。
//
// 为什么显式写出来的相对路径仍然按 cwd 解析（不归这里管）：那是调用方自己给的路径，
// 悄悄改写它等于推翻一条命令行。
//
// 为什么临时构建目录里那份 exe 不算「安装位置」：开发态的 `go run` 把可执行文件放在
// go-build 那一类目录里（%TEMP%\go-build…\，设了 GOTMPDIR 时是构建缓存 …\go-build\…），
// 按它定根会把开发者的数据根搬进一个会被回收的目录 —— 比跟着 cwd 更糟，而且那一格是这个人每天碰的。
// 「哪一类目录算被回收的」这条判据不在这里写：与登录项那一侧共用 common.ThrowawayBuildDir，
// 两边各写一份时口径会分叉（分叉的实测形状见那个包的开头）。
// 有了这条豁免，判不出来时一律退化成「照今天的形状」，
// 也就是说被这条放过的形状里没有一种是「今天能用、改完变坏」。
func defaultRootDir(exePath, tempDir string) string {
	if strings.TrimSpace(exePath) == "" || !filepath.IsAbs(exePath) {
		return defaultRootName
	}
	if common.ThrowawayBuildDir(exePath, tempDir) {
		return defaultRootName
	}
	return filepath.Join(filepath.Dir(exePath), defaultRootName)
}
