package nodes

import (
	"strings"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/compaction"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// 本文件是「画布节点上的压缩入口」那一格的配置层：把 workConfig 里的压缩键翻成会话口径，
// 压「即将进本节点那一次模型调用」的那份流程数据，以及把审计行与读数交给会话/ node_run 去落。
//
// 为什么没有独立的压缩节点（2026-09-24 用户裁定）：压缩只对「紧接着的那一次模型调用」有意义，
// 而独立节点把它变成了一个可以被放在任意位置、却仍然自称在压上下文的东西——它压完到下一次模型调用
// 之间还可能插入别的节点，画布形状能轻易表达出「压了一份没人要看的现场」。入口长在调 LLM 的节点上，
// 口径与作用对象天然对齐，也不存在「忘了在 model 前挂一个 compact」这种画布写法。
//
// 哪些节点算「调 LLM」由前端那张能力表（app.js 的 nodePowerInfo）与本文件的使用点共同界定：
// model / e2e / intent / judge / validate / plan / summarize 七类；
// tools / repl / branch / start / end 五类压根不调模型，配了也没人读，因此画布上不给它们这个入口。

// compressModeKey 模型节点 workConfig 里那个模式键的键名。
//
// 刻意不叫 mode：model 节点的 workConfig 是一个共享的包（speaker、工具白名单等键都在里面），
// 而顶层已经另有 work_mode 一列表达「工作模式」。同名两个含义是必然踩的坑。
const compressModeKey = "compressMode"

// compactOverrideKeys 节点可覆盖的压缩参数白名单。
//
// 键名刻意与「配置 getter 名 / worker 面板键名」三方同名：同一份参数在面板、worker.config、
// 画布节点上长得一样，用户不需要学第二套词汇，也让「填了是不是真生效」可直接对答案。
// 白名单同时是「哪些参数真的接到了线上」的声明：前端面板只渲染这张表里的键，
// 于是「面板上有、代码里没有」的假旋钮在这一侧就出不来（跨语言对齐由 web 包的契约测试钉住）。
//
// 判据收敛为纯阈值后（2026-09-23），间隔 / 新增门槛 / 最小可压 / 收缩护栏四项退出判据，
// 因此也从白名单移除——留着就是假旋钮：填了会被接受，但代码里没人读。
var compactOverrideKeys = []string{
	// —— 决定「要不要压」：阈值 = 预算 × 触发比例，预算默认由窗口 ×0.85 推导 ——
	// contextMaxTokens 是窗口分母本身（用量条百分比、historyBudget 反推都吃它）：
	// 不收进白名单，画布上填的窗口就下不去，判据、快照与面板读数会各拿一份货币（§8 G3）。
	"contextMaxTokens",
	"contextTokenBudget",
	"contextCharBudget",
	"contextCompactTriggerPercent",
	// —— 决定「压成什么样」（只影响压缩口径，不影响是否动手） ——
	"contextHeadProtect",
	"contextTailRatio",
	"contextToolResultMaxChars",
}

// compressModeDefault 画布上没配过时的模式：与合并前那条自动路径逐字相同，存量画布零行为变化。
const compressModeDefault = compaction.ModeAuto

// nodeCompaction 调 LLM 节点这一个入口的压缩配置。
type nodeCompaction struct {
	// Mode compressModeKey 的取值，恒为 compaction.Mode* 之一（缺省 auto）。
	Mode string
	// Overrides 白名单里真填了的那几项；空对象 = 全部继承全局/worker 口径。
	Overrides jsonx.Object
}

// reads 本节点这一次的入口是否仍然要「看一眼水位」：只有 off 连读数都不给。
// detect 要（它就是为「先看清楚再决定」存在的），off 不要（这里压根没接线）。
//
// 「动不动手」不在这里判断：那由会话那侧按同一个模式决定（loopSessionState.compactActs /
// CompactPass 的 off 分支），节点只决定要不要问。
func (c nodeCompaction) reads() bool { return c.Mode != compaction.ModeOff }

// compressCfgOf 解析模型节点的压缩配置。
//
// 非法模式值不报错、不改画布运行：回落 auto 并让面板显示原始字符串由前端负责——
// 一个手打的错值把整轮任务打挂，代价和收益完全不成比例（模式选项本来就是下拉框）。
func compressCfgOf(n *loopdao.LoopNode) nodeCompaction {
	c := nodeCompaction{Mode: compressModeDefault, Overrides: jsonx.NewObject()}
	if n == nil {
		return c
	}
	src := n.WorkConfig()
	if src == nil {
		return c
	}
	if m := strings.TrimSpace(src.Str(compressModeKey)); m != "" {
		switch m {
		case compaction.ModeAuto, compaction.ModeForce, compaction.ModeDetect, compaction.ModeOff:
			c.Mode = m
		}
	}
	for _, k := range compactOverrideKeys {
		v := src.Get(k)
		if v == nil {
			continue
		}
		// 留空 = 继承全局：空串 / null 都不下覆盖，避免把「没填」当成「填了 0」而把预算关掉。
		if s, ok := v.(string); ok && strings.TrimSpace(s) == "" {
			continue
		}
		c.Overrides.Put(k, v)
	}
	return c
}

// appendInputCompaction 把「压了一份文本」的归属与两份读数交给会话去落（context_compactions，target=input）。
//
// 每次尝试都落一行，包括没动手的那些：acted=0 + blocked 就是「看清了水位、试了但没提交」的现场，
// 与历史那侧（pass.go 的 defer 无条件落行）同一口径。唯一不落的是本轮根本没有上游投递（无报告可落）。
// 行本身由压缩包组装（两种 target 共用一份归属口径）；会话不支持审计（测试桩、未注入 DAO）时静默跳过
// ——审计是增强能力，不能反过来让节点失败。
func appendInputCompaction(ctx *NodeContext, mode string, eff compaction.Effective, in compaction.InputReport, before, after string) {
	auditor, ok := ctx.LS.(compaction.AuditReporter)
	if !ok {
		return
	}
	workerID := ""
	if ctx.Req != nil {
		workerID = ctx.Req.WorkerID()
	}
	// target 只有报告一个出处（InputAuditRow 读的是 r.Target，不是 scope 里的）：
	// 在 scope 里再写一遍是第二份口径，它会让人以为改这里能改到落库的 target（实测改它没人读）。
	auditor.AppendCompactionAudit(compaction.InputAuditRow(compaction.AuditOf{
		Scope:     compaction.Scope{RunID: ctx.Run.ID, NodeID: ctx.Node.ID},
		WorkerID:  workerID,
		SessionID: ctx.LS.SessionID(),
		Round:     ctx.Step,
		Mode:      mode,
		Effective: eff,
	}, in, before, after))
}

// setCompactionOn 把一份压缩口径交给**指定**会话。
//
// 为什么要传会话而不是固定用 ctx.LS：调 LLM 的节点里有一半（intent/judge/validate/plan/summarize）
// 压根不走主会话，它们在一次性 eval 会话上跑那一次调用。口径交给主会话等于把配置写进了一个
// 本节点根本没用上的通道，而真正的那一次调用仍按 worker 全局口径跑。
//
// 不支持的会话（测试桩）静默跳过、回显零值：那几条腿会各自回落到 worker 口径与 auto，
// 也就是合并前画布上根本没有压缩入口时的行为——桩不必为了断言而存在。
func setCompactionOn(ls agentsvc.LoopSession, cc nodeCompaction, runID, nodeID string) compaction.Effective {
	setter, ok := ls.(compaction.Configurer)
	if !ok {
		return compaction.Effective{}
	}
	setter.SetNodeCompaction(compaction.NodeConfig{
		Mode:      cc.Mode,
		Overrides: cc.Overrides,
		Scope:     compaction.Scope{RunID: runID, NodeID: nodeID},
	})
	return setter.CompactionEffective()
}

// nodeCompactionTrace 本节点这一次执行的压缩读数，落到 node_run.response_json 的 compaction 键下。
//
// 为什么要落库而不是只发实时帧：节点执行明细弹窗要在事后回答「这一轮这个节点有没有看水位、
// 压了哪份数据、压完多少」，而这三格现在除了内存里没人看得见（audit 表按 run 汇总，
// 逐节点的水位从来没有一个落点）。
//
// 两份读数是两件不同的事，刻意不合并：
//   - Input 压「即将进这一次模型调用」的那条流程数据（节点自己看得见）；
//   - History 压会话里累积的消息（只有会话看得见，报告由 TakeLastCompaction 取回）。
type nodeCompactionTrace struct {
	cc     nodeCompaction
	runID  string
	nodeID string
	// text 压完的那份文本（未动手时恒等于原文），由 compressWith 写、flow / injectAtOnce 读。
	text string

	Mode      string                  `json:"mode"`
	Effective compaction.Effective    `json:"effective"`
	Input     *compaction.InputReport `json:"input,omitempty"`
	History   *compaction.Report      `json:"history,omitempty"`
}

// newNodeCompactionTrace 读出本节点的压缩配置，并登记「这次执行的压缩读数要在结束时落库」。
//
// 每个调 LLM 的节点执行器都照同一段三步走：
//
//	tr := newNodeCompactionTrace(ctx)
//	defer tr.record(ctx)         // 结束时把读数并进 node_run.response_json
//	eff := tr.attach(evalLS)     // 口径交给本节点真正用来调模型的那条会话
//	text = tr.flow(ctx, "judge", text) // 压即将进 prompt 的那份流程数据
func newNodeCompactionTrace(ctx *NodeContext) *nodeCompactionTrace {
	t := &nodeCompactionTrace{Mode: compressModeDefault}
	if ctx == nil {
		return t
	}
	t.cc = compressCfgOf(ctx.Node)
	t.Mode = t.cc.Mode
	if ctx.Run != nil {
		t.runID = ctx.Run.ID
	}
	if ctx.Node != nil {
		t.nodeID = ctx.Node.ID
	}
	return t
}

// attach 把口径交给本节点用来调模型的那条会话，并回显生效参数。
func (t *nodeCompactionTrace) attach(ls agentsvc.LoopSession) compaction.Effective {
	eff := setCompactionOn(ls, t.cc, t.runID, t.nodeID)
	t.setEffective(eff)
	return eff
}

// setEffective 只在还没有读数时记下生效参数：会话桩不实现 Configurer 时 attach 给回的是零值，
// 那时由 flow 那一侧的压缩会话补上，两个来源都是同一个配置层算出来的同一份数。
func (t *nodeCompactionTrace) setEffective(eff compaction.Effective) {
	if t.Effective == (compaction.Effective{}) {
		t.Effective = eff
	}
}

// flow 压「即将进本节点那一次模型调用的那条流程数据」，读数记进本 trace，返回压完的文本。
//
// 与 model 节点的 injectAtOnce 差别只在作用对象：model 要压的是那条一次性投递通道
// （pendingInject，取出来压完必须放回去），其余六类节点要压的是它们自己拼进 prompt 的那份上游产出。
// 判据、审计、失败回退三份逻辑因此共用这一手，不允许哪个节点各抄一遍。
//
// 建会话失败时原样返回：压缩是护栏，护栏自己搭不起来不能把整轮任务判死。
func (t *nodeCompactionTrace) flow(ctx *NodeContext, phase, text string) string {
	if !t.cc.reads() || strings.TrimSpace(text) == "" {
		return text
	}
	ls, err := newNodeEvalSession(ctx, "cmp-"+t.runID+"-"+t.nodeID)
	if err != nil {
		return text
	}
	defer ls.Close()
	t.compressWith(ctx, ls, phase, text)
	return t.text
}

// compressWith 用 ls 这条会话压一份文本：读数记进本 trace，审计行交给 ctx.LS 落。
//
// 阈值不在这手算：把会话回显的生效参数还原成判据参数（ParamsFromEffective），由压缩包里的判据算阈值。
// 手抄一次「预算 × 触发比例」就是第二份判据，它和 judge.go 那句「唯一实现」立刻打架。
func (t *nodeCompactionTrace) compressWith(ctx *NodeContext, ls agentsvc.LoopSession, phase, text string) {
	eff := setCompactionOn(ls, t.cc, t.runID, t.nodeID)
	t.setEffective(eff)
	in, compressed := compaction.CompactText(compaction.TextInput{
		Text:   text,
		Params: compaction.ParamsFromEffective(eff),
		Mode:   t.cc.Mode,
		// 这一次模型调用挂在节点的评估会话上（模型覆盖与 run 级调用计数都在节点那一侧），
		// 所以判据留在压缩包里、执行器由节点注入。
		Compress: func(prompt string) (string, bool, error) {
			// false = 这一次不占 node_run.request_json（见 promptOnce 那句「本节点提交的那一次」）。
			return promptOnce(ctx, ls, phase, prompt, "", false)
		},
	})
	if strings.TrimSpace(compressed) == "" {
		compressed = text // 兜底：压缩器没给出东西时不能把这份数据整段吞掉
	}
	t.text = compressed
	t.Input = in
	if in != nil {
		appendInputCompaction(ctx, t.cc.Mode, eff, *in, text, compressed)
	}
}

// injectAtOnce 压 model 节点本轮那份上游投递，压完原样放回同一条通道。
//
// 为什么 model 单独一手而不是复用内容通道（lastOutput）：模型节点只把 pendingInject 拼进本轮输入，
// lastOutput 从不进上下文（见 model.go 那句注释），而本节点结束时又会用模型回复把 lastOutput 覆盖掉。
// 在那里压 lastOutput 等于压一份没人再读的东西——审计行还会记下「压过了」，而模型看到的仍是原文。
//
// 先取出来再压：pendingInject 是一次性通道，TakeInject 之后就没人的东西，压完（无论压没压）
// 必须放回同一份或它压缩后的版本，否则本轮模型什么都收不到。
//
// 摘要器那一次跑在独立评估会话上而不是 ctx.LS：挂在主会话上会把「把下面的内容压缩到 N 字以内…」
// 这条元指令连同它的答案写进本轮真实上下文，模型于是看到自己刚回答过一遍压缩请求，
// 而紧接着又是那份摘要——同一份内容占两处，水位不降反升。其余六类节点本来就在这种一次性会话上调模型。
func (t *nodeCompactionTrace) injectAtOnce(ctx *NodeContext) {
	if !t.cc.reads() {
		return
	}
	before := ctx.TakeInject()
	if strings.TrimSpace(before) == "" {
		return
	}
	ls, err := newNodeEvalSession(ctx, "cmp-"+t.runID+"-"+t.nodeID)
	if err != nil {
		ctx.Inject(before)
		return
	}
	defer ls.Close()
	t.compressWith(ctx, ls, "compact", before)
	ctx.Inject(t.text)
}

// takeHistory 取走「最近一次压历史」的报告：记进本 trace，并把它烧掉的摘要调用计入 run 级上限。
//
// 为什么是 Take 而不是读最后一次：计数的正确语义是「每次执行只计自己那一次」，而报告活过一次执行。
// 留着不清零，下一个节点会把上一轮的钱再报一遍。
func (t *nodeCompactionTrace) takeHistory(ctx *NodeContext, ls agentsvc.LoopSession) {
	taker, ok := ls.(compaction.Configurer)
	if !ok {
		return
	}
	rep := taker.TakeLastCompaction()
	if rep == nil {
		return
	}
	t.History = rep
	t.setEffective(rep.Effective)
	if ctx != nil && ctx.Calls != nil {
		*ctx.Calls += rep.SummaryCallCount
	}
}

// record 把读数并进 node_run.response_json 的 compaction 键。
//
// 刻意是「解析后合并」而不是整段覆盖：同一个 node_run 上这一格已经写了别的东西
// （model 节点写模型返回的 content/tool_calls/token，judge 写判定，summarize 写压缩前后长度），
// 覆盖它们等于为了让面板多一节而把原有数据弄丢。engine_run.go 那侧同样是合并，
// 所以这个键能在路由决策落库之后仍然活着。
func (t *nodeCompactionTrace) record(ctx *NodeContext) {
	if t == nil {
		return
	}
	mergeNodeRunResponse(ctx, jsonx.NewObject().Put("compaction", *t))
}

// mergeNodeRunResponse 把若干键并进本节点那一次执行的 response_json。
//
// 已有的那份不是对象时（数组 / 裸字符串 / 坏 JSON）整格放弃：这不是「我的读数没地方放」，
// 而是「这一格的产出本来就长得奇怪」，抹掉它换几个键是本末倒置。
func mergeNodeRunResponse(ctx *NodeContext, kv jsonx.Object) {
	if ctx == nil || ctx.NodeRun == nil || kv == nil {
		return
	}
	obj := jsonx.NewObject()
	if cur := strings.TrimSpace(ctx.NodeRun.ResponseJSON); cur != "" {
		parsed := jsonx.ParseObject(cur)
		if parsed == nil {
			return
		}
		obj = parsed
	}
	ctx.NodeRun.ResponseJSON = obj.PutAll(kv).JSON()
}
