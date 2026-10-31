package dao

import "strings"

// 节点接口声明（输入/输出接口变量）与连线兼容判据的唯一事实出处。
//
// 为什么要这份表：画布上每类节点只有一枚无名输入端口与一枚无名输出端口（LoopEdge 只有
// from_node/to_node 两列，见 entities.go），节点之间的数据靠一份 run 级共享通道传递
// （NodeContext，src/internal/loop/nodes/context.go:87-101，装配点 services/runstate.go:71-76）。
// 所以「输出接口是否与输入接口兼容」在这一版里是**类型级**判据，不是端口级判据：
// 目标节点声明它必须从上游拿到哪几条通道，源节点声明它产出哪些通道。
//
// 三条口径，改动前先读：
//  1. 透传（Passthrough）：判定/闸门/E2E/分支/意图分流不改写它们不拥有的载荷通道，上游写进
//     通道的内容原样留给下游（见 nodes/branch.go:13-14 与 nodes/judge.go:21 的「读取后不改写」）。
//     「模板渲染」同在这一族：它只产出文件，那份简历 JSON 必须原样递给下游的文档转换节点
//     （Word/PPT 两路要的是数据，不是排版结果，见 nodes/template_render.go 顶部口径 1）。
//     因此它们的产出 = 写入集 ∪ 载荷通道全集。出厂画布上「分流→执行工具」这类连法正是靠这一条
//     成立（templates.go 的 standard/reflection/planexec/e2etest/wechat-reply 与 templates_ps.go 都有）。
//  2. 只拦新建连线：本表刻意**不进** ValidateForRun（services/validate.go）。那条校验一红，
//     引擎会删掉整张用户画布重新播种，判据不该带这种后果；存量不兼容连线改由前端侧栏列出提醒。
//  3. 判据与中文理由都出自本文件：前端拖线只查矩阵、不重算一遍规则，后端 createEdge 调
//     EdgeVerdict 兜底——两边走同一段代码，不可能分叉。

// 通道名（接口变量的名字）。取值域只有下面这九枚常量；sigOrder 决定它们在页签里的呈现次序。
const (
	SigTask       = "task"        // 本轮用户任务原文：由引擎带进 run，不由任何节点产出，恒可读
	SigLastOutput = "last_output" // 内容通道：上游交付物文本（NodeContext.LastOutput）
	SigInject     = "inject"      // 投递通道：交给下一次模型生成的话（NodeContext.PendingInject）
	SigToolCalls  = "tool_calls"  // 工具调用请求：模型（或 E2E 的 ask 阶段）请求的调用列表
	SigJudge      = "judge"       // 判定结论：pass/fail/skipped + score + issues + intent
	SigArtifacts  = "artifacts"   // 产出文件清单：本轮真实写盘的路径（NodeContext.Artifacts）
	SigPlanSteps  = "plan_steps"  // 步骤队列与游标（Plan-and-Execute 的进度事实）
	SigRoute      = "route"       // 路由结论：分流节点选中了哪条出边
	SigFinal      = "final"       // 最终答案：出口节点写进 NodeRun.Output 的那一份
)

// sigOrder 通道的规范次序：页签里输入表与输出表都按这个顺序排。
// 不靠 map 遍历——Go 的 map 序随机，同一张画布两次打开会看到两份不同的表。
var sigOrder = []string{
	SigTask, SigLastOutput, SigInject, SigToolCalls, SigJudge,
	SigArtifacts, SigPlanSteps, SigRoute, SigFinal,
}

// sigLabels 通道的中文名（页签表头与拒绝理由共用）。
var sigLabels = map[string]string{
	SigTask:       "任务原文",
	SigLastOutput: "上游产出文本",
	SigInject:     "待投递的话",
	SigToolCalls:  "工具调用请求",
	SigJudge:      "判定结论",
	SigArtifacts:  "产出文件清单",
	SigPlanSteps:  "步骤队列",
	SigRoute:      "路由结论",
	SigFinal:      "最终答案",
}

// sigKinds 通道的类型（页签「类型」那一列的取值域）。
var sigKinds = map[string]string{
	SigTask:       "文本",
	SigLastOutput: "文本",
	SigInject:     "文本",
	SigToolCalls:  "调用列表",
	SigJudge:      "判定对象",
	SigArtifacts:  "路径清单",
	SigPlanSteps:  "步骤队列",
	SigRoute:      "控制",
	SigFinal:      "文本",
}

// payloadSignals 载荷通道全集：透传类节点把这一组里不属于自己写入集的通道原样递给下游。
// 不含 task（引擎恒有，不经节点传递）、inject（一次性，被模型取走即清空）与 route/final（终端语义）。
var payloadSignals = []string{SigLastOutput, SigToolCalls, SigJudge, SigArtifacts, SigPlanSteps}

// IfaceSignal 页签里的一行接口变量声明。
type IfaceSignal struct {
	Name      string   `json:"name"`                // 通道名，取值见上面九枚常量
	Label     string   `json:"label"`               // 中文名，取自 sigLabels
	Kind      string   `json:"kind"`                // 类型，取自 sigKinds
	Mode      string   `json:"mode"`                // 输入侧：必需 / 可选；输出侧：写入 / 透传
	Note      string   `json:"note"`                // 这一格在本节点里怎么用（可空）
	CodeRef   string   `json:"codeRef"`             // 真实读写点
	Producers []string `json:"producers,omitempty"` // 输入侧：哪些节点类型**写入**这条通道（透传者不列）
}

// NodeInterface 一类节点的接口声明 + 由它推出的机器判据集合。
type NodeInterface struct {
	Type         string        `json:"type"`
	Label        string        `json:"label"`
	Summary      string        `json:"summary"`
	Requires     []string      `json:"requires"`     // 必须从上游拿到的通道（判据用）
	Writes       []string      `json:"writes"`       // 本节点写入的通道
	Passthrough  bool          `json:"passthrough"`  // 是否把载荷通道原样透传给下游
	Inputs       []IfaceSignal `json:"inputs"`       // 输入接口表（页签渲染）
	Outputs      []IfaceSignal `json:"outputs"`      // 输出接口表（页签渲染）
	UpstreamOK   []string      `json:"upstreamOk"`   // 可接在哪些节点类型之后
	DownstreamOK []string      `json:"downstreamOk"` // 可接哪些节点类型
}

// EdgeVerdict 一对节点类型之间的连线判定结果；前端拖线时按 (源类型, 目标类型) 直接查这个。
type EdgeVerdict struct {
	OK     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"` // 不兼容时的中文理由
}

// NodeInterfaceDoc 一次 HTTP 交付的完整份：逐类声明 + 全对矩阵。
//
// 矩阵是**预计算**的（18×18 格，理由只写在被拒的格子上）：前端拿到就查表，
// 不在 JS 里再实现一遍 requires⊆provides 的算式——那会造出第二份判据，迟早分叉。
type NodeInterfaceDoc struct {
	Types  []NodeInterface                   `json:"types"`
	Matrix map[string]map[string]EdgeVerdict `json:"matrix"`
}

// ifaceSpec 逐类节点的接口声明原始形态（私有；对外形状由 buildNodeInterfaces 展开）。
// 类型键不在这里，而在同序的 ifaceTypeKeys——两份必须一一对应，由 dao 侧用例守住。
type ifaceSpec struct {
	label       string            // 中文名（与前端 alNodeLabel 同值，跨语言围栏比对）
	summary     string            // 接口小结，页签顶部那句话
	requires    []string          // 必需输入通道（必须是 reads 的键子集）
	writes      []string          // 本节点写入的通道
	passthrough bool              // 是否透传载荷通道
	reads       map[string]string // 通道 → 输入侧说明（含可选读取的通道）
	writeNotes  map[string]string // 通道 → 输出侧说明
	readRefs    map[string]string // 通道 → 真实**读取**点（输入表专用）
	codeRefs    map[string]string // 通道 → 真实**写入**点（输出表专用；读点与写点同一格时可省 readRefs）
}

// readRefOf 取输入侧的代码出处：优先 readRefs，缺省回落到 codeRefs（读点与写点是同一处的节点不必写两遍）。
func (s ifaceSpec) readRefOf(ch string) string {
	if v := strings.TrimSpace(s.readRefs[ch]); v != "" {
		return v
	}
	return strings.TrimSpace(s.codeRefs[ch])
}

// ifaceTypeKeys 与 ifaceSpecs 同序的类型键，顺序即前端 AL_PALETTE 的顺序。
//
// 两枚简历环新节点的落位是有意的：model-constraint 紧跟 word-template（同属「往模型那边递东西」
// 那一族，前端分类都是 chat），而 template-render（渲染并导出）挂在 e2e 之后、end 之前
// （只产文件的出口，调色板里排在最末一组）。改次序必须同时改前端那张表。
var ifaceTypeKeys = []string{
	LoopNodeStart, LoopNodeModel, LoopNodeTools, LoopNodePlan, LoopNodeSummarize,
	LoopNodeCompress, LoopNodeKnowledge, LoopNodeWordTemplate, LoopNodeModelConstraint,
	LoopNodeRepl, LoopNodeJudge, LoopNodeBranch, LoopNodeIntent, LoopNodeValidate, LoopNodeE2E,
	LoopNodeTemplateRender, LoopNodeEnd,
}

// ifaceSpecs 17 类节点的接口声明。
var ifaceSpecs = []ifaceSpec{
	{
		label:      "开始",
		summary:    "执行起点：只写自己的节点记录，不往任何一条通道里放东西，所以它后面只能接「不读上游产出」的节点。",
		reads:      map[string]string{},
		writeNotes: map[string]string{},
		codeRefs:   map[string]string{},
	},
	{
		label:   "模型",
		summary: "内容通道的主要生产者，也是工具调用请求的常规来源；它不要求上游给出任何东西。",
		writes:  []string{SigLastOutput, SigToolCalls},
		reads: map[string]string{
			SigTask:   "首个模型节点把本轮任务原文作为 userText 提交（首轮之后为空）。",
			SigInject: "取走上游「投递」的话——规划步骤、失败归因、观察摘要、检索资料块、讨论轮次；只写内容通道的东西本节点一个字都收不到。",
		},
		writeNotes: map[string]string{
			SigLastOutput: "模型返回文本，作为下游判定 / 摘要 / 结束节点读到的那份产出。",
			SigToolCalls:  "模型请求的工具调用列表；没有请求时为空。紧随其后的「工具」节点吃的正是这一格。",
		},
		readRefs: map[string]string{
			SigTask:   "src/internal/loop/nodes/model.go:54 首轮取 ctx.Task 作 userText",
			SigInject: "src/internal/loop/nodes/model.go:61 TakeInject",
		},
		codeRefs: map[string]string{
			SigLastOutput: "src/internal/loop/nodes/model.go:120 SetLastOutput",
			SigToolCalls:  "src/internal/loop/nodes/model.go:121 SetLastToolCalls",
		},
	},
	{
		label:    "工具",
		requires: []string{SigToolCalls},
		writes:   []string{SigLastOutput, SigArtifacts},
		summary:  "本节点不生成任何东西，只执行上游刚刚请求的工具调用，因此必须接在「模型」或「E2E 测试」之后（或它们的透传下游）。",
		reads: map[string]string{
			SigToolCalls:  "必需：上一枚模型节点（或 E2E 的写 spec 阶段）请求的调用列表。为空时本节点不调用任何工具、把上游产出原样透传——看起来像「跑了但什么都没干」。",
			SigLastOutput: "读不到调用时用它做透传基准，并作为「无工具调用」分支的判定材料。",
		},
		writeNotes: map[string]string{
			SigLastOutput: "工具执行后的「观察原文」（stdout / 返回值，截 8000 字）覆盖内容通道，模型自述不再残留。",
			SigArtifacts:  "写文件 / 浏览器类工具把真实落盘路径追加进清单，供 E2E 测试节点定位被测对象。",
		},
		readRefs: map[string]string{
			SigToolCalls:  "src/internal/loop/nodes/tools.go:113 LastToolCallsVal",
			SigLastOutput: "src/internal/loop/nodes/tools.go:157 LastOutputVal",
		},
		codeRefs: map[string]string{
			SigLastOutput: "src/internal/loop/nodes/tools.go:171 SetLastOutput",
			SigArtifacts:  "src/internal/loop/nodes/context.go:234 AppendArtifact",
		},
	},
	{
		label:   "规划",
		writes:  []string{SigLastOutput, SigInject, SigPlanSteps},
		summary: "队列驱动器：结账 → 取步 → 投递。没有上游产出也能起步（首轮直接生成清单）。",
		reads: map[string]string{
			SigLastOutput: "非空且队列里有「进行中」步骤时，把它记为该步结果并推进游标。",
			SigPlanSteps:  "读写同一份 run 级队列与游标；replan 模式把已完成步骤及其产出写进重规划提示词。",
			SigTask:       "队列尚未建立时以任务原文生成第一份清单。",
		},
		writeNotes: map[string]string{
			SigLastOutput: "「现在执行第 N/M 步 + 完整清单」的渲染文本。",
			SigInject:     "同一份渲染文本投递给下游模型——只有这一格真的进模型上下文。",
			SigPlanSteps:  "步骤队列与游标，供下游分支的 steps 规则判「还有没有待办」。",
		},
		codeRefs: map[string]string{
			SigLastOutput: "src/internal/loop/nodes/plan.go:93 SetLastOutput",
			SigInject:     "src/internal/loop/nodes/context.go:183 Inject",
			SigPlanSteps:  "src/internal/loop/nodes/state.go PlanState",
		},
		readRefs: map[string]string{
			SigLastOutput: "src/internal/loop/nodes/plan.go:61 LastOutputVal",
			SigPlanSteps:  "src/internal/loop/nodes/plan.go:62 ctx.Plan（读写同一份 run 级队列与游标）",
			SigTask:       "src/internal/loop/nodes/plan.go:143 planPrompt 收下 ctx.Task",
		},
	},
	{
		label:      "观察摘要",
		requires:   []string{SigLastOutput},
		writes:     []string{SigLastOutput, SigInject},
		summary:    "一次调用把上游那份长产出压成短结论；手上没有产出就无事可做。",
		reads:      map[string]string{SigLastOutput: "必需：待压缩的那份产出。产出本来不长时零成本透传，不发调用。"},
		writeNotes: map[string]string{SigLastOutput: "摘要替换内容通道，原文不再往下传。", SigInject: "同一份摘要投递给下游模型。"},
		codeRefs: map[string]string{
			SigLastOutput: "src/internal/loop/nodes/summarize.go:104 SetLastOutput",
			SigInject:     "src/internal/loop/nodes/context.go:183 Inject",
		},
		readRefs: map[string]string{
			SigLastOutput: "src/internal/loop/nodes/summarize.go:56 LastOutputVal",
		},
	},
	{
		label:      "分层压缩",
		requires:   []string{SigLastOutput},
		writes:     []string{SigLastOutput, SigInject},
		summary:    "为「长到一次调用压不动」的那份产出准备：切段 → 逐段抽要点 → 一次归并。手上没有产出就无事可做。",
		reads:      map[string]string{SigLastOutput: "必需：待蒸馏的那份流程数据。本节点不读会话历史，也不读投递通道。"},
		writeNotes: map[string]string{SigLastOutput: "归并后的蒸馏记录替换内容通道；归并失败或压完反而变大就退回原文并如实登记原因。", SigInject: "同一份蒸馏记录投递给下游模型。"},
		codeRefs: map[string]string{
			SigLastOutput: "src/internal/loop/nodes/compress.go:160 SetLastOutput",
			SigInject:     "src/internal/loop/nodes/context.go:183 Inject",
		},
		readRefs: map[string]string{
			SigLastOutput: "src/internal/loop/nodes/compress.go:83 LastOutputVal",
		},
	},
	{
		label:   "知识库检索",
		writes:  []string{SigLastOutput, SigInject},
		summary: "把资料块拼成带 [#编号] 的上下文块递下去；自身一个字都不生成，也不调模型。",
		reads: map[string]string{
			SigTask:       "queryFrom=task（出厂默认）时以任务原文做检索词。",
			SigLastOutput: "queryFrom=last 时以上游产出做检索词；本节点从不读投递通道。",
		},
		writeNotes: map[string]string{
			SigLastOutput: "带 [#编号] 的资料块（按注入字数上限逐条装箱，未进条数如实写在产出里）。",
			SigInject:     "同一份资料块投递给下游模型；召回为空时投递的是那句「本轮未召回到任何片段」。",
		},
		codeRefs: map[string]string{
			SigLastOutput: "src/internal/loop/nodes/knowledge.go:107 SetLastOutput",
			SigInject:     "src/internal/loop/nodes/context.go:183 Inject",
		},
		readRefs: map[string]string{
			SigTask:       "src/internal/loop/nodes/knowledge.go:214 queryFrom=task 取 ctx.Task",
			SigLastOutput: "src/internal/loop/nodes/knowledge.go:212 queryFrom=last 取 LastOutputVal",
		},
	},
	{
		label:   "Word 样式加载",
		writes:  []string{SigLastOutput, SigInject},
		summary: "把上传的 .docx 读出的命名样式（段落/字符族）连同文档默认值递给下游模型；自身不生成文字、也不调模型。",
		reads:   map[string]string{},
		writeNotes: map[string]string{
			SigLastOutput: "给人看的账面（哪份模板、几条样式、逐条属性）+ 同一份样式清单。",
			SigInject: "可直接发给 word_typeset 的那两份 JSON（styles 数组按「被继承的在前」排好）+ 四条硬口径；" +
				"搬不走的属性逐条点名。一条都没收进来时投的是那句如实告知，不是什么都不投；" +
				"还没有内嵌模板、且这一格配成跳过时，投的是「本轮没有模板」那句（同样不静默，但整轮不判死）。",
		},
		codeRefs: map[string]string{
			// 两条出口各钉一处：正常那一档与「缺模板时＝跳过」那一档都真的往模型那边递东西，
			// 行号写成完整引用是让跨语言围栏逐条核存活（写成「见 :85」那种散文出处会安静地漂掉）。
			SigLastOutput: "src/internal/loop/nodes/word_template.go:130 SetLastOutput（跳过那一档 src/internal/loop/nodes/word_template.go:81 SetLastOutput）",
			SigInject:     "src/internal/loop/nodes/word_template.go:127 Inject（跳过那一档 src/internal/loop/nodes/word_template.go:79 Inject）",
		},
	},
	{
		label:   "模型调用约束",
		writes:  []string{SigLastOutput, SigInject, SigJudge, SigArtifacts},
		summary: "受约束的一次生成：只准交出一份合模板的简历 JSON，合格才写内容通道，并把那份 JSON 与它对得上的 HTML 模板同批落盘。",
		reads: map[string]string{
			// 两格都是「原料」，与意图节点同一把尺：本节点常挂在开始节点后面，那时内容通道天生是空的。
			SigLastOutput: "待整理的上游产出（简历素材）；本节点不读投递通道。",
			SigTask:       "内容通道为空时的回落原料，所以「开始 → 本节点」是合法连法。",
		},
		writeNotes: map[string]string{
			SigLastOutput: "校验通过的那份简历 JSON（扶正后的字节）。判不通过时**不写这一格**，上游产出原样留给下游——" +
				"把判死的 JSON 塞进去，下游只会渲染出一份缺栏目的空白页而账面全绿。",
			SigInject:    "数据文件路径 + 模板文件路径 + 本轮收下的栏目，投给下一次模型生成（只写内容通道等于下游模型一个字都收不到）。",
			SigJudge:     "Judgment{pass=是否合模板, score=100/0, issues=逐条不合格点}，供分支按 judge 决定回炉还是收口。",
			SigArtifacts: "两条路径同批记进清单：那份 .json 数据 + 与之对应主题的 .html 模板（下游渲染节点按清单挑模板，不扫目录）。",
		},
		codeRefs: map[string]string{
			SigLastOutput: "src/internal/loop/nodes/model_constraint.go:166 SetLastOutput（判不通过那一档不写这一格）",
			SigInject:     "src/internal/loop/nodes/context.go:183 Inject",
			SigJudge:      "src/internal/loop/nodes/model_constraint.go:168 SetLastJudge（判不通过那一档 src/internal/loop/nodes/model_constraint.go:133 SetLastJudge）",
			SigArtifacts:  "src/internal/loop/nodes/workspace.go:142 AppendArtifact（数据 src/internal/loop/nodes/model_constraint.go:161 与模板 :162 各记一条）",
		},
		readRefs: map[string]string{
			SigLastOutput: "src/internal/loop/nodes/model_constraint.go:92 intentSource(ctx) → src/internal/loop/nodes/intent.go:120 LastOutputVal",
			SigTask:       "src/internal/loop/nodes/intent.go:122 内容通道为空时回落 ctx.Task",
		},
	},
	{
		label:    "代码执行",
		requires: []string{SigLastOutput},
		writes:   []string{SigLastOutput, SigInject, SigJudge},
		summary:  "把上游写的代码投进常驻内核跑；要的是「含 ```js / ```python 围栏」的那份产出。",
		reads: map[string]string{
			SigLastOutput: "必需：按围栏挑内核并取出代码。挑不出可执行代码则跳过，上游交付物原样留在内容通道。",
		},
		writeNotes: map[string]string{
			SigLastOutput: "渲染后的观察文本（stdout / 返回值 / 异常栈）。",
			SigInject:     "同一份观察，或跳过说明（含实际收到的围栏语言清单），递回下游模型。",
			SigJudge:      "Judgment{pass=执行是否成功, issues=首行报错}，供分支按 judge / count 回环修复。",
		},
		codeRefs: map[string]string{
			SigLastOutput: "src/internal/loop/nodes/repl.go:210 SetLastOutput",
			SigJudge:      "src/internal/loop/nodes/repl.go SetLastJudge",
			SigInject:     "src/internal/loop/nodes/context.go:183 Inject",
		},
		readRefs: map[string]string{
			SigLastOutput: "src/internal/loop/nodes/repl.go:154 LastOutputVal（按围栏取代码）",
		},
	},
	{
		label:       "判定",
		requires:    []string{SigLastOutput},
		writes:      []string{SigJudge},
		passthrough: true,
		summary:     "在独立临时会话上评审上游产出；结论写判定通道，被评审的那份产出原样留给下游。",
		reads:       map[string]string{SigLastOutput: "必需：被评审对象。"},
		writeNotes:  map[string]string{SigJudge: "Judgment{pass, score, issues}，过 passScore 阈值后写入；供分支的 judge / score / count 规则路由。"},
		codeRefs:    map[string]string{SigJudge: "src/internal/loop/nodes/judge.go:87 SetLastJudge"},
		readRefs:    map[string]string{SigLastOutput: "src/internal/loop/nodes/judge.go:21 LastOutputVal（被评审对象）"},
	},
	{
		label:       "分支",
		writes:      []string{SigRoute},
		passthrough: true,
		summary:     "纯控制流：按规则从多条出边里选一条，自身不产出数据，把上游信号原样透传。",
		reads: map[string]string{
			SigLastOutput: "output 规则的匹配材料，同时原样透传给选中的那条边。",
			SigJudge:      "judge / score 规则。",
			SigToolCalls:  "toolcalls 规则（有无调用）。",
			SigPlanSteps:  "steps 规则（还有没有待办）。",
		},
		writeNotes: map[string]string{
			SigRoute: "引擎据规则从多条出边里选一条作为 nextNode；这一格不落进共享通道，只决定走向。",
		},
		codeRefs: map[string]string{SigRoute: "src/internal/loop/services/engine_branch.go:97 matchRule"},
		readRefs: map[string]string{
			SigLastOutput: "src/internal/loop/nodes/branch.go:13 LastOutputVal（原样透传）",
			SigJudge:      "src/internal/loop/services/runstate.go:126 ruleEnv 快照 lastJudge",
			SigToolCalls:  "src/internal/loop/services/runstate.go:128 ruleEnv 快照 lastToolCalls",
			SigPlanSteps:  "src/internal/loop/services/runstate.go:129 ruleEnv 快照 plan",
		},
	},
	{
		label:       "意图",
		writes:      []string{SigJudge, SigRoute},
		passthrough: true,
		summary:     "先一次轻量分类再按 intent 规则选边；分类结论只用于路由，绝不改写内容通道。",
		reads: map[string]string{
			SigLastOutput: "待分类文本；为空（例如直接挂在开始节点后面）回落任务原文。",
			SigTask:       "上游没写产出时的回落输入。",
		},
		writeNotes: map[string]string{
			SigJudge: "Judgment{intent, pass:true, score:100}，同时保留模型原始返回 raw。",
			SigRoute: "按 intent 规则选中一条出边。",
		},
		codeRefs: map[string]string{
			SigJudge: "src/internal/loop/nodes/intent.go:205 SetLastJudge",
			SigRoute: "src/internal/loop/services/engine_branch.go:97 matchRule（intent 分支）",
		},
		readRefs: map[string]string{
			SigLastOutput: "src/internal/loop/nodes/intent.go:120 LastOutputVal（待分类文本）",
			SigTask:       "src/internal/loop/nodes/intent.go:122 内容通道为空时回落 ctx.Task",
		},
	},
	{
		label:       "闸门",
		requires:    []string{SigLastOutput},
		writes:      []string{SigJudge},
		passthrough: true,
		summary:     "等价于判定，语义强调「通过则继续、不通过则拦回重做」；被校验的那份产出照旧透传。",
		reads:       map[string]string{SigLastOutput: "必需：被校验对象。"},
		writeNotes:  map[string]string{SigJudge: "同判定：Judgment 写入，供分支的 judge / fail 规则路由。"},
		codeRefs:    map[string]string{SigJudge: "src/internal/loop/nodes/validate.go runEval"},
		readRefs:    map[string]string{SigLastOutput: "src/internal/loop/nodes/validate.go:14 复用 runEval，实际读取 src/internal/loop/nodes/judge.go:21"},
	},
	{
		label:       "E2E测试",
		requires:    []string{SigLastOutput},
		writes:      []string{SigJudge, SigToolCalls, SigInject},
		passthrough: true,
		summary:     "两阶段：spec 没落盘时向模型要「写 spec」的工具调用（自己不执行工具），落盘后零模型调用真跑浏览器。",
		reads: map[string]string{
			SigLastOutput: "必需：被测对象。本节点从不写内容通道，所以测试对象恒指上游原文。",
			SigArtifacts:  "本轮产物清单：零可测产物时走「不适用」闸门，不烧迭代次数。",
		},
		writeNotes: map[string]string{
			SigJudge:     "Judgment{pass, skipped, issues}，过 passScore 阈值后写入；三道闸门给的是 skipped。",
			SigToolCalls: "ask 阶段把写 spec 的工具调用交出去，必须由画布上的「工具」节点接住。",
			SigInject:    "run 阶段不通过时把失败归因投递给修复回环里的模型。",
		},
		codeRefs: map[string]string{
			SigJudge:     "src/internal/loop/nodes/e2e.go:281 SetLastJudge",
			SigToolCalls: "src/internal/loop/nodes/e2e.go:282 SetLastToolCalls",
			SigInject:    "src/internal/loop/nodes/context.go:183 Inject",
		},
		readRefs: map[string]string{
			SigLastOutput: "src/internal/loop/nodes/e2e.go:78 LastOutputVal（读取后不改写）",
			SigArtifacts:  "src/internal/loop/nodes/e2e.go:419 prepareArtifacts 由清单推导待测对象",
		},
	},
	{
		label:    "渲染并导出",
		requires: []string{SigLastOutput},
		writes:   []string{SigLastOutput, SigInject, SigJudge, SigArtifacts},
		summary: "stdlib html/template 把上游那份简历 JSON 渲成网页简历并落盘，**就地**再把同一份数据转成 pdf / docx / pptx" +
			"（2026-10-21 与「文档转换」合并：两者吃同一份数据、落在同一个目录，中间那条边上只传一条绝对路径）。" +
			"递给下游的那份文本是逐格式收据，不是上游的 JSON。",
		reads: map[string]string{
			SigLastOutput: "必需：那一份简历 JSON 正文。上游「模型调用约束」判不合格时不写这一格，本节点据此报错而不是渲染空白页；三种格式也从这一格现搭 Markdown。",
			SigArtifacts:  "模板来源=upstream（出厂默认）时从清单挑最后一条 .html 当模板，并排掉本节点自己的输出（防自环重跑套娃）。",
		},
		writeNotes: map[string]string{
			SigLastOutput: "逐条收据（页面 + 三种格式：成功点名路径与字节数、失败点名原因），覆盖内容通道——出口节点交的最终答案读这一格。",
			SigInject:     "同一份收据投递给下游模型。",
			SigJudge:      "Judgment{pass=是否条条格式都产出, issues=没产出的那几条各差什么 + 这份页面用哪套模板渲的}；部分成功也照常产出，不汇总成「转换失败」。",
			SigArtifacts:  "网页简历 .html 与每条成功回执（.pdf / .docx / .pptx）的绝对路径追加进清单；四种交付同目录、同主干。",
		},
		codeRefs: map[string]string{
			SigLastOutput: "src/internal/loop/nodes/template_render.go:186 SetLastOutput",
			SigInject:     "src/internal/loop/nodes/context.go:183 Inject",
			SigJudge:      "src/internal/loop/nodes/template_render.go:185 SetLastJudge",
			SigArtifacts:  "src/internal/loop/nodes/workspace.go AppendArtifact（页面由 src/internal/loop/nodes/template_render.go:120 recordArtifact 记入，逐格式回执 :176）",
		},
		readRefs: map[string]string{
			SigLastOutput: "src/internal/loop/nodes/template_render.go:64 LastOutputVal",
			SigArtifacts:  "src/internal/loop/nodes/workspace.go lastHTMLArtifact 读 ArtifactsVal（挑上游模板）",
		},
	},
	{
		label:    "结束",
		requires: []string{SigLastOutput},
		writes:   []string{SigFinal},
		summary:  "循环出口：把上游那份产出交作最终答案并停止整轮；它不能作为任何连线的源。",
		reads:    map[string]string{SigLastOutput: "必需：作为最终答案交付的那份文本。手上只有开始节点时，交付的是空白。"},
		writeNotes: map[string]string{
			SigFinal: "写入 NodeRun.Output，引擎抵达本节点后结束 loop。",
		},
		codeRefs: map[string]string{
			SigFinal: "src/internal/loop/nodes/end.go:12 MarkDone（写进 NodeRun.Output）",
		},
		readRefs: map[string]string{
			SigLastOutput: "src/internal/loop/nodes/end.go:11 LastOutputVal 读取",
		},
	},
}

// sigLabelOf 取通道中文名；未登记的通道名原样返回，让新增通道在测试里显形而不是变成空串。
func sigLabelOf(name string) string {
	if s, ok := sigLabels[name]; ok {
		return s
	}
	return name
}

// sortSignals 按 sigOrder 排通道名，保证页签与矩阵生成次序稳定。
// 不在 sigOrder 里的名字被丢掉——那是「登记了通道却没写进次序」的形状，由 dao 侧用例判红。
func sortSignals(names []string) []string {
	out := make([]string, 0, len(names))
	for _, want := range sigOrder {
		for _, n := range names {
			if n == want {
				out = append(out, n)
			}
		}
	}
	return out
}

// hasSignal 切片是否含某个通道名。
func hasSignal(list []string, name string) bool {
	for _, n := range list {
		if n == name {
			return true
		}
	}
	return false
}

// mapKeys map 的键集合（调用方负责排序：Go 的 map 遍历序随机）。
func mapKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// providesOf 一类节点递给下游的通道全集 = 写入集 ∪（透传时）载荷通道全集。
// 透传语义是本判据成立的关键：判定 / 闸门 / E2E / 分流不拥有那份产出，但绝不丢掉它。
func providesOf(s ifaceSpec) []string {
	set := append([]string{}, s.writes...)
	if s.passthrough {
		for _, p := range payloadSignals {
			if !hasSignal(set, p) {
				set = append(set, p)
			}
		}
	}
	return sortSignals(set)
}

// specOf 按类型键取原始声明；第二个返回值表示该类型是否在本表里登记过。
func specOf(typ string) (ifaceSpec, bool) {
	for i, s := range ifaceSpecs {
		if ifaceTypeKeys[i] == typ {
			return s, true
		}
	}
	return ifaceSpec{}, false
}

// isRouter 分流类节点（分支 / 意图分流）：它们的产出是「选了哪条边」，不是新数据。
func isRouter(typ string) bool { return typ == LoopNodeBranch || typ == LoopNodeIntent }

// missingSignals 目标节点还缺哪几条必需输入通道。
func missingSignals(to ifaceSpec, provided []string) []string {
	var out []string
	for _, r := range to.requires {
		if !hasSignal(provided, r) {
			out = append(out, r)
		}
	}
	return out
}

// writersOf 哪些节点类型**写入**这条通道（透传者不列，否则页签上「谁能给出」会被分流节点淹没）。
func writersOf(sig string) []string {
	var out []string
	for i, s := range ifaceSpecs {
		if hasSignal(s.writes, sig) {
			out = append(out, ifaceTypeKeys[i])
		}
	}
	return out
}

// joinCN 中文顿号连接。
func joinCN(items []string) string {
	out := ""
	for i, it := range items {
		if i > 0 {
			out += "、"
		}
		out += it
	}
	return out
}

// incompatReason 组装中文拒绝理由：点名缺的是哪条通道、点名谁能写进这一格。
// 「谁能写」从表里现算，不手写第二份清单——通道改了生产者而理由没跟着改，
// 正是这一族一直在拆的那种分叉。
func incompatReason(fromType string, to ifaceSpec, missing []string) string {
	parts := make([]string, 0, len(missing))
	for _, m := range missing {
		givers := make([]string, 0, 4)
		for _, w := range writersOf(m) {
			givers = append(givers, "「"+LoopNodeLabel(w)+"」")
		}
		who := "没有任何节点写入"
		if len(givers) > 0 {
			who = "只有 " + joinCN(givers)
		}
		parts = append(parts, "「"+sigLabelOf(m)+"」"+who)
	}
	return "「" + to.label + "」需要上游给出 " + joinCN(parts) +
		"，而「" + LoopNodeLabel(fromType) + "」给不出这些通道，接上去它无事可做。"
}

// EdgeVerdictOf 判定「源类型的一条出边能否接到目标类型的入边」，并给出中文理由。
//
// 判据顺序就是理由的出现顺序：
//  1. 结束节点不能作为连线源（与 handler 既有那句告警同义，收进矩阵让前端只查表）；
//  2. 开始节点不能作为连线目标；
//  3. 目标的必需输入通道 ⊆ 源的产出集（含透传）；
//  4. 分流节点后面不许再接一枚分流节点：它只透传上游信号，第二枚读到的是同一份判定，
//     两条分流必然选同一条边，等于白接；
//  5. 其余一律放行——环、回喂、多条入边都是合法形状（引擎按出边 seq 求值，见 engine_branch.go）。
//
// 任一类型未在本表登记（例如 v10 摘掉的 compact 残留在存量画布里）时**放行**：
// 这份判据只服务「新建连线」，不许把没登记的类型变成连线障碍。
func EdgeVerdictOf(fromType, toType string) (bool, string) {
	if fromType == LoopNodeEnd || toType == LoopNodeStart {
		// 这两条不依赖本表登记，先判，保证未登记类型也拦得住。
		if fromType == LoopNodeEnd {
			return false, "「结束」节点是循环出口，不能再往下连线。"
		}
		return false, "「开始」节点是执行起点，不能有入边。"
	}
	from, ok := specOf(fromType)
	if !ok {
		return true, ""
	}
	to, ok := specOf(toType)
	if !ok {
		return true, ""
	}
	if missing := missingSignals(to, providesOf(from)); len(missing) > 0 {
		return false, incompatReason(fromType, to, missing)
	}
	if isRouter(fromType) && isRouter(toType) {
		return false, "「" + to.label + "」只把上游信号原样透传：再接一枚分流节点读到的是同一份判定，" +
			"两条分流必然选同一条边。请把这一枚接在真正产出结果的节点（模型 / 工具 / 摘要）之后。"
	}
	return true, ""
}

// LoopNodeLabel 取节点类型中文名；未登记的类型原样返回键。
func LoopNodeLabel(typ string) string {
	if s, ok := specOf(typ); ok {
		return s.label
	}
	return typ
}

// buildNodeInterfaces 把原始声明展开成对外形状：输入表、输出表、可接的上游 / 下游清单。
// 只在包初始化时算一次，之后每次 HTTP 请求复用同一份。
func buildNodeInterfaces() []NodeInterface {
	out := make([]NodeInterface, 0, len(ifaceSpecs))
	for i, s := range ifaceSpecs {
		inputs := make([]IfaceSignal, 0, len(s.reads))
		for _, ch := range sortSignals(mapKeys(s.reads)) {
			mode := "可选"
			if hasSignal(s.requires, ch) {
				mode = "必需"
			}
			inputs = append(inputs, IfaceSignal{
				Name: ch, Label: sigLabelOf(ch), Kind: sigKinds[ch], Mode: mode,
				Note: s.reads[ch], CodeRef: s.readRefOf(ch), Producers: writersOf(ch),
			})
		}
		outputs := make([]IfaceSignal, 0, len(s.writes)+len(payloadSignals))
		for _, ch := range sortSignals(s.writes) {
			outputs = append(outputs, IfaceSignal{
				Name: ch, Label: sigLabelOf(ch), Kind: sigKinds[ch], Mode: "写入",
				Note: s.writeNotes[ch], CodeRef: s.codeRefs[ch],
			})
		}
		if s.passthrough {
			for _, ch := range sortSignals(payloadSignals) {
				if hasSignal(s.writes, ch) {
					continue
				}
				code := s.codeRefs[ch]
				if code == "" {
					code = "src/internal/loop/nodes/context.go:87-101（本节点不写这一格，原样留给下游）"
				}
				outputs = append(outputs, IfaceSignal{
					Name: ch, Label: sigLabelOf(ch), Kind: sigKinds[ch], Mode: "透传",
					Note: "上游写进这一格的内容本节点不改写，下游按原样读到。", CodeRef: code,
				})
			}
		}
		out = append(out, NodeInterface{
			Type:        ifaceTypeKeys[i],
			Label:       s.label,
			Summary:     s.summary,
			Requires:    append([]string{}, s.requires...),
			Writes:      append([]string{}, s.writes...),
			Passthrough: s.passthrough,
			Inputs:      inputs,
			Outputs:     outputs,
		})
	}
	// 上下游兼容清单要在整表成形后才能算，故分第二遍。
	for i := range out {
		for j := range out {
			if ok, _ := EdgeVerdictOf(out[j].Type, out[i].Type); ok {
				out[i].UpstreamOK = append(out[i].UpstreamOK, out[j].Type)
			}
			if ok, _ := EdgeVerdictOf(out[i].Type, out[j].Type); ok {
				out[i].DownstreamOK = append(out[i].DownstreamOK, out[j].Type)
			}
		}
	}
	return out
}

// ifaceKeyOf 按声明指针反查类型键（ifaceSpecs 与 ifaceTypeKeys 同序）。
func ifaceKeyOf(s ifaceSpec) string {
	for i := range ifaceSpecs {
		if &ifaceSpecs[i] == &s {
			return ifaceTypeKeys[i]
		}
	}
	return ""
}

// nodeInterfacesOnce 缓存展开结果；判据与页签都读这一份。
var nodeInterfacesOnce = buildNodeInterfaces()

// NodeInterfaces 对外暴露逐类节点的接口声明（顺序＝前端 AL_PALETTE 顺序）。
func NodeInterfaces() []NodeInterface { return nodeInterfacesOnce }

// EdgeVerdictMatrix 全部 (源类型 → 目标类型) 组合的判定结果，含中文理由。
func EdgeVerdictMatrix() map[string]map[string]EdgeVerdict {
	out := make(map[string]map[string]EdgeVerdict, len(ifaceTypeKeys))
	for _, from := range ifaceTypeKeys {
		row := make(map[string]EdgeVerdict, len(ifaceTypeKeys))
		for _, to := range ifaceTypeKeys {
			ok, reason := EdgeVerdictOf(from, to)
			row[to] = EdgeVerdict{OK: ok, Reason: reason}
		}
		out[from] = row
	}
	return out
}

// NodeInterfaceDocOf 组装一次 HTTP 交付的完整份。
func NodeInterfaceDocOf() NodeInterfaceDoc {
	return NodeInterfaceDoc{Types: nodeInterfacesOnce, Matrix: EdgeVerdictMatrix()}
}
