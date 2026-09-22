package nodes

import (
	"strings"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// StepRecorder 节点测试探针：捕获每个节点对下游 LLM 的调用（提交的数据 / 返回的数据）。
// 由 agent loop 引擎在「测试单个节点」时注入；生产运行留空，不影响任何行为。
type StepRecorder interface {
	// SetNode 标记接下来由哪个节点产生的调用（用于把调用归属到具体节点）。
	SetNode(nodeID string)
	// AddModel 记录一次 ModelStep：userText=本次注入的用户消息，req=组装出的请求，resp=模型响应。
	AddModel(userText string, req *model.ChatRequest, resp *model.ChatResponse, err error)
	// AddTool 记录一次 ToolStep：calls=提交执行的工具调用，stop=是否触发停滞/取消，err=执行错误。
	AddTool(calls []model.ToolCall, stop bool, err error)
}

// EvalSessionFactory 创建独立 eval LoopSession 的工厂（judge/validate 节点用）。
// 默认等于 Agent.NewLoopSession；测试探针可包裹一层以捕获 eval 调用。
type EvalSessionFactory func(req *agentsvc.AgentRequest, l agentsvc.AgentListener, sessionID string) (agentsvc.LoopSession, error)

// E2EState e2e 测试节点 run 级共享状态：引擎每次 Run 分配一个，跨 e2e 自环迭代保持。
// e2e 节点据此统计「本节点已执行的测试迭代次数」（按 nodeID 维度），达到上限时强制收敛，
// 避免测试自环（e2e→branch→e2e）无限空转烧 LLM 调用。
type E2EState struct {
	Iterations map[string]int // nodeID → 已执行的测试迭代次数（每次真实 eval 计 1）
	// MaxIterations 本轮运行的 E2E 迭代上限：来自配置（ai.agent.e2eMaxIterations，默认 12，
	// worker 级 e2eMaxIterations 可覆盖）；节点 WorkConfigJSON.maxIterations 优先级更高。
	MaxIterations int
	// LastSummary 每个 e2e 节点最近一次的测试结果摘要（nodeID → 摘要文本）。
	// 用于把「上一轮测出来失败在哪」注入下一轮提示词，让模型针对问题修复而非从头重测
	// （脚本化验证循环：确定性测试反馈驱动模型修复，而非模型主观判断）。
	LastSummary map[string]string
	// NoArtifactStrikes nodeID → A 闸门（本轮零可测产物）连续命中次数。
	// 首次命中不再零成本跳过而是置 fail 回炉（见 E2EExecutor 的 A 闸门注释），
	// 第二次起才放行 skip —— 这一格计数就是「一次回炉、二次放行」的配额。
	NoArtifactStrikes map[string]int
}

// NewE2EState 构造 run 级 E2E 共享状态（引擎每次 Run 调用一次）。
// maxIter<=0 时回落 nodes 包内置兜底值 defaultMaxE2EIterations。
func NewE2EState(maxIter int) *E2EState {
	if maxIter <= 0 {
		maxIter = defaultMaxE2EIterations
	}
	return &E2EState{Iterations: map[string]int{}, MaxIterations: maxIter, LastSummary: map[string]string{},
		NoArtifactStrikes: map[string]int{}}
}

// Iteration 只读探测本节点已进入 E2E 测试的次数（nil 安全，不计数）。
// 「要不要向模型要一份 spec」的判据用它：只有首访（0 次）才问一次，
// 问过仍拿不到 spec 就按「模型未产出可测 spec」收尾，不反复催（见 E2EExecutor 的 ask 阶段）。
func (s *E2EState) Iteration(nodeID string) int {
	if s == nil {
		return 0
	}
	return s.Iterations[nodeID]
}

// BumpE2EIteration 迭代计数 +1 并返回当前次数；E2EState 为 nil 时恒返回 1（节点测试路径）。
func (s *E2EState) BumpE2EIteration(nodeID string) int {
	if s == nil {
		return 1
	}
	if s.Iterations == nil {
		s.Iterations = map[string]int{}
	}
	s.Iterations[nodeID]++
	return s.Iterations[nodeID]
}

// BumpNoArtifact A 闸门（本轮零可测产物）命中计数 +1 并返回当前次数；
// E2EState 为 nil 时恒返回 1（节点测试路径）。返回 1 表示「第一次撞上无产物」，
// e2e 执行器据此决定回炉（fail 喂回 model）还是放行（skipped 结束）。
func (s *E2EState) BumpNoArtifact(nodeID string) int {
	if s == nil {
		return 1
	}
	if s.NoArtifactStrikes == nil {
		s.NoArtifactStrikes = map[string]int{}
	}
	s.NoArtifactStrikes[nodeID]++
	return s.NoArtifactStrikes[nodeID]
}

// Max 读取生效的迭代上限（nil 安全；未配置时回落内置兜底值 defaultMaxE2EIterations）。
func (s *E2EState) Max() int {
	if s == nil || s.MaxIterations <= 0 {
		return defaultMaxE2EIterations
	}
	return s.MaxIterations
}

// NodeContext 单个节点执行时的上下文：包含节点自身状态 + 运行期共享可变状态。
// 所有 NodeExecutor 实现都通过此上下文读写数据，彼此不可见对方的私有状态。
type NodeContext struct {
	// 当前节点与运行记录（Executor 可修改 NodeRun 的 Output/ErrorMsg/JudgeJSON/Status）
	Node    *loopdao.LoopNode
	NodeRun *loopdao.LoopNodeRun
	Run     *loopdao.LoopRun
	Loop    *loopdao.AgentLoop
	Host    *daosvc.Worker

	// 底层 agent 会话（由 Engine 构造，model/tools 节点直接复用）
	LS  agentsvc.LoopSession
	Req *agentsvc.AgentRequest

	// 用户任务与注入控制
	Task         string
	TaskInjected *bool

	// 运行期共享可变状态（Executor 按职责更新）
	LastOutput    *string
	LastJudge     **Judgment
	LastToolCalls *[]model.ToolCall

	// ArtifactsProduced 运行期共享标志：tools 节点执行「写文件 / 浏览器」类工具时置位，
	// 供 e2e 节点判断本轮是否产出过可测产物——无产物则零成本跳过 E2E（R-18·A 闸门）。
	ArtifactsProduced *bool

	// Artifacts 运行期共享产出清单：tools 节点执行「写文件 / 浏览器」类工具时，把实际写入的
	// 文件绝对路径追加进来（P0+P1：让 E2E 测试对象从「上游输出文本」升级为「真实文件清单」）。
	// 与 ArtifactsProduced 同指针、跨节点共享；e2e 节点据此构造待测清单 + 解析 baseURL。
	Artifacts *[]string

	// E2EState e2e 测试节点 run 级共享状态（引擎分配，跨自环迭代保持；节点测试路径为 nil，内部 nil 安全）。
	E2EState *E2EState

	// Plan plan 节点 run 级共享状态：结构化步骤队列 + 游标（架构 2 Plan-and-Execute）。
	Plan *PlanState
	// Reflect 判定节点的失败归因记忆（架构 3 Reflexion）+ 共识计数，run 级共享。
	Reflect *ReflectState
	// Dialog 多角色讨论的轮次与上一位发言者（架构 6 Peer Multi-Agent），run 级共享。
	Dialog *DialogState
	// Counts 节点执行次数统计，供 count 分支规则做「按节点限轮 → 走降级边」的收敛语义。
	Counts *CountState
	// Kernel CodeAct 持久内核（repl 节点用）：同一 run 内跨轮复用同一进程，变量得以保留。
	Kernel *KernelState

	// PendingInject 「待交给下一次模型生成的话」。
	//
	// 为什么需要：model 节点此前只在首轮注入 task，之后一律传空串——于是 plan/summarize/
	// judge 这些上游节点写进 lastOutput 的新信息**从来没有到达生成方**（工具结果例外，
	// 它由 ToolStep 直接落进会话历史）。各节点通过 Inject() 投递，model 节点消费后清空。
	// 用显式投递而不是「自动把 lastOutput 当 userText」，是为了不给工具回环重复喂一遍
	// 已经在历史里的内容。
	PendingInject *string

	// 计数/取消/时间（Engine 负责检查上限，Executor 负责在产生模型调用时自增 Calls）
	Calls     *int
	StartTime time.Time
	CancelCh  chan struct{}

	// Step 该节点本次执行的轮次（引擎 execCount）：同一节点多次执行时各不相同。
	// 供 NodeTaggingSession.SetCurNode 带入流式帧，前端按「节点ID + 执行轮数」唯一关联本次产出。
	Step int

	// 聊天主链路透传项
	UserPersisted bool
	// SessionReused 当前会话是否复用既有工作区会话（chatSessionID 非空）而非新建。
	// 开始节点据此在调试面板展示「会话复用」而非「会话创建」。
	SessionReused bool
	Images        []model.ImageRef
	Attachments   []jsonx.Object

	// 工厂依赖：judge/validate 节点需创建独立 eval LoopSession
	Agent agentsvc.Agent

	// 工具函数（便于测试替换）
	NowMs func() int64

	// 节点测试探针（生产运行留空）：捕获本节点对下游 LLM 的调用。
	Tracer StepRecorder

	// 创建独立 eval LoopSession 的工厂（judge/validate 节点用）。默认等于 Agent.NewLoopSession。
	NewEvalSession EvalSessionFactory

	// Persist 是否把节点运行记录落库。生产运行=true；节点测试=false（不污染真实运行历史）。
	Persist bool

	// PersistNodeRun 把节点运行记录立即落库（由引擎注入 NodeRuns.Update）。
	// 供 model 节点在「提交前」即时保存下游请求（request_json）——见 NodeContext.PersistNow。
	PersistNodeRun func(*loopdao.LoopNodeRun)
}

// SetLastOutput 更新上一节点输出。
func (c *NodeContext) SetLastOutput(v string) {
	if c.LastOutput != nil {
		*c.LastOutput = v
	}
}

// AppendInject 把 text 追加到待注入文本（空文本忽略，多段按顺序以空行拼接）。
// 供 NodeContext.Inject 与引擎侧（runState）共用同一套拼接语义，避免两处各写一遍。
func AppendInject(dst *string, text string) {
	if dst == nil {
		return
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if *dst == "" {
		*dst = text
		return
	}
	*dst += "\n\n" + text
}

// Inject 投递一段文本给「下一次模型生成」（见 NodeContext.PendingInject 文档）。
// 多次投递按顺序拼接；nil 指针安全。
func (c *NodeContext) Inject(text string) {
	if c == nil {
		return
	}
	AppendInject(c.PendingInject, text)
}

// TakeInject 取走并清空待注入文本（model 节点消费时调用）。
func (c *NodeContext) TakeInject() string {
	if c == nil || c.PendingInject == nil {
		return ""
	}
	v := *c.PendingInject
	*c.PendingInject = ""
	return v
}

// BumpCount 本节点执行次数 +1 并返回新值（nil 安全，节点测试路径返回 1）。
func (c *NodeContext) BumpCount(nodeID string) int {
	if c == nil {
		return 1
	}
	return c.Counts.Bump(nodeID)
}

// LastOutputVal 读取上一节点输出（可能为空）。
func (c *NodeContext) LastOutputVal() string {
	if c.LastOutput == nil {
		return ""
	}
	return *c.LastOutput
}

// SetLastToolCalls 更新上一 model 节点产出的工具调用。
func (c *NodeContext) SetLastToolCalls(v []model.ToolCall) {
	if c.LastToolCalls != nil {
		*c.LastToolCalls = v
	}
}

// LastToolCallsVal 读取上一 model 节点产出的工具调用。
func (c *NodeContext) LastToolCallsVal() []model.ToolCall {
	if c.LastToolCalls == nil {
		return nil
	}
	return *c.LastToolCalls
}

// MarkArtifactProduced 标记本轮已产出可测产物（写文件 / 浏览器类工具）。nil 指针安全。
// 由 ToolsExecutor 在扫描到 artifact 类工具调用时调用（R-18·A 闸门）。
func (c *NodeContext) MarkArtifactProduced() {
	if c != nil && c.ArtifactsProduced != nil {
		*c.ArtifactsProduced = true
	}
}

// ArtifactsProducedVal 读取是否已产出可测产物（nil 指针 / 未置位均返回 false）。
func (c *NodeContext) ArtifactsProducedVal() bool {
	if c == nil || c.ArtifactsProduced == nil {
		return false
	}
	return *c.ArtifactsProduced
}

// AppendArtifact 把一条产出文件绝对路径追加进 run 级产物清单（nil 指针安全）。
// 由 ToolsExecutor 在写文件 / 浏览器类工具执行后调用，供 E2E 节点构造真实待测清单。
// 重复路径去重，避免同一文件被多次工具调用反复计入。
func (c *NodeContext) AppendArtifact(path string) {
	if c == nil || c.Artifacts == nil || path == "" {
		return
	}
	for _, p := range *c.Artifacts {
		if p == path {
			return
		}
	}
	*c.Artifacts = append(*c.Artifacts, path)
}

// ArtifactsVal 读取产出清单（nil 指针返回 nil）。
func (c *NodeContext) ArtifactsVal() []string {
	if c == nil || c.Artifacts == nil {
		return nil
	}
	return *c.Artifacts
}

// SetLastJudge 更新最近一次的判定结果。
func (c *NodeContext) SetLastJudge(j *Judgment) {
	if c.LastJudge != nil {
		*c.LastJudge = j
	}
}

// LastJudgeVal 读取最近一次判定结果（可能为空）。
func (c *NodeContext) LastJudgeVal() *Judgment {
	if c.LastJudge == nil {
		return nil
	}
	return *c.LastJudge
}

// MarkDone 将 NodeRun 标记为完成（绝大多数 Executor 的默认收尾）。
func (c *NodeContext) MarkDone(output string) {
	c.NodeRun.Output = output
	c.NodeRun.Status = loopdao.LoopStatusDone
	if c.NowMs != nil {
		c.NodeRun.EndedAt = c.NowMs()
	}
}

// PersistNow 立即把当前 NodeRun 落库（不改变任何状态字段）。
//
// 用途：model 节点在「模型请求已组装、尚未提交下游」时调用，把 request_json 即时写入
// agentloop_node_runs，使调试面板在模型生成期间（乃至任务被中途停止时）即可查到本次提交，
// 而不是等模型返回、节点结束时才可见。
//
// Persist=false（节点测试）或未注入 PersistNodeRun 时为安全空操作。
func (c *NodeContext) PersistNow() {
	if c == nil || !c.Persist || c.NodeRun == nil || c.PersistNodeRun == nil {
		return
	}
	c.PersistNodeRun(c.NodeRun)
}

// MarkError 将 NodeRun 标记为错误。
func (c *NodeContext) MarkError(errMsg string) {
	c.NodeRun.Status = loopdao.LoopStatusError
	c.NodeRun.ErrorMsg = errMsg
	if c.NowMs != nil {
		c.NodeRun.EndedAt = c.NowMs()
	}
}

// MarkStopped 将 NodeRun 标记为「被护栏/取消干净终止」：这是正常停止，不是运行错误。
// 用于工具执行触发停滞/取消（stop）时，让引擎以 aborted 收尾而非以 error 判死整轮 agent loop。
func (c *NodeContext) MarkStopped(reason string) {
	c.NodeRun.Status = loopdao.LoopStatusAborted
	c.NodeRun.ErrorMsg = reason
	if c.NowMs != nil {
		c.NodeRun.EndedAt = c.NowMs()
	}
}

// IsCancelled 非阻塞检查是否收到取消信号。
func (c *NodeContext) IsCancelled() bool {
	select {
	case <-c.CancelCh:
		return true
	default:
		return false
	}
}
