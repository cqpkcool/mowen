package services

import (
	"strings"
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/client/model"
	loopnodes "github.com/mowen/mowen-go/src/internal/loop/nodes"
)

// runState 一次 agent loop 运行的全部可变状态。
//
// 收拢前这些散成 runGraph 里的 6 个局部变量 + 5 个共享结构体指针，逐个以 & 传给 executeNode，
// 参数表已涨到 20 项——新增一块状态要改签名、调用点、上下文构造三处。
// 现在新节点要加运行期状态只需在此加一个字段，并在 bind 里挂到 NodeContext。
type runState struct {
	taskInjected bool
	calls        int

	lastOutput    string
	lastJudge     *loopnodes.Judgment
	lastToolCalls []model.ToolCall

	artifactsProduced bool
	artifacts         []string

	// pendingInject 「上游节点要交给下一次模型生成的话」（见 NodeContext.PendingInject）。
	pendingInject string

	// extMu/extInject 「run 之外的人（HTTP 插话）投进来的话」。
	//
	// 为什么不直接复用 pendingInject：那个字段是**裸字符串**，由 run 自己的 goroutine 通过
	// NodeContext 的 *string 读写（bind 把 &st.pendingInject 交了出去），全程无锁——
	// 它的安全性来自「单所有者执行」（inbox 单飞 + per-worker LLM 门 + bus producing 三层）。
	// 让 HTTP goroutine 也去 AppendInject 就是数据竞争：-race 下会炸，且 model 节点
	// TakeInject 的「读后清零」与外部写会交错，插话可能被静默吞掉。
	// 所以外部投递走这块独立信箱，由 run 自己在每个模型节点边界排空后转投 pendingInject
	// （见 Engine.Interject 与 runGraph 的 model 分支）。
	extMu     sync.Mutex
	extInject []string

	e2e     *loopnodes.E2EState
	plan    *loopnodes.PlanState
	reflect *loopnodes.ReflectState
	dialog  *loopnodes.DialogState
	counts  *loopnodes.CountState
	kernel  *loopnodes.KernelState
}

// newRunState 构造一轮运行的共享状态。e2eMaxIter<=0 时由 nodes 包回落内置兜底值。
//
// 内核池（kernel）只在 repl 节点真实起进程，其余画布零成本；run 结束必须 CloseAll，
// 否则常驻的解释器进程会随 run 泄漏。
func newRunState(e2eMaxIter int) *runState {
	return &runState{
		e2e:     loopnodes.NewE2EState(e2eMaxIter),
		plan:    loopnodes.NewPlanState(),
		reflect: loopnodes.NewReflectState(),
		dialog:  &loopnodes.DialogState{},
		counts:  loopnodes.NewCountState(),
		kernel:  loopnodes.NewKernelState(),
	}
}

// bind 把共享状态挂到节点上下文上（指针语义：节点写入即写入 runState）。
// 调用方负责填节点专属字段（Node/NodeRun/Step/LS/Req/Persist 等）。
func (st *runState) bind(ctx *loopnodes.NodeContext, startTime time.Time, cancelCh chan struct{}) {
	ctx.TaskInjected = &st.taskInjected
	ctx.Calls = &st.calls
	ctx.LastOutput = &st.lastOutput
	ctx.LastJudge = &st.lastJudge
	ctx.LastToolCalls = &st.lastToolCalls
	ctx.ArtifactsProduced = &st.artifactsProduced
	ctx.Artifacts = &st.artifacts
	ctx.PendingInject = &st.pendingInject
	ctx.E2EState = st.e2e
	ctx.Plan = st.plan
	ctx.Reflect = st.reflect
	ctx.Dialog = st.dialog
	ctx.Counts = st.counts
	ctx.Kernel = st.kernel
	ctx.StartTime = startTime
	ctx.CancelCh = cancelCh
}

// inject 引擎侧向「下一次模型生成」投递一段话（语义同 NodeContext.Inject，model 节点执行时一次性取走）。
// 用于节点之外的运行期提示，例如剩余模型调用预算告知。
func (st *runState) inject(text string) {
	loopnodes.AppendInject(&st.pendingInject, text)
}

// pushExternal 从 run 之外的 goroutine 投一句话进来（空白忽略，返回是否真的收下）。
// 「这轮还有没有人在跑」不由这里判断——run 收尾时 Engine 已把索引摘掉（见 runGraph 的 defer），
// 拿不到 st 就投不进来，所以调用方（Engine.Interject）看到的 false 就是「没有在飞 run」。
func (st *runState) pushExternal(text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	st.extMu.Lock()
	defer st.extMu.Unlock()
	if st.extInject == nil {
		st.extInject = []string{}
	}
	st.extInject = append(st.extInject, text)
	return true
}

// takeExternal 排空外部信箱，只能在 run 自己的 goroutine 里调用（模型节点边界）。
// 取出后返回原顺序的切片，投递方随后用 st.inject 转投 pendingInject。
func (st *runState) takeExternal() []string {
	st.extMu.Lock()
	defer st.extMu.Unlock()
	if len(st.extInject) == 0 {
		return nil
	}
	out := st.extInject
	st.extInject = nil
	return out
}

// ruleEnv 快照当前运行态，供分支规则求值（含新增的 steps / count 两类规则）。
func (st *runState) ruleEnv(nodeID string) *ruleEnv {
	return &ruleEnv{
		nodeID:    nodeID,
		judge:     st.lastJudge,
		output:    st.lastOutput,
		toolCalls: len(st.lastToolCalls),
		plan:      st.plan,
		reflect:   st.reflect,
		dialog:    st.dialog,
		counts:    st.counts,
	}
}

// ruleEnv 分支规则求值的输入。一次 run 的判定/输出/工具调用数 + 计划进度 + 反思与轮次计数。
// 全字段可为零值：matchRule 对 nil 指针逐一回落「不命中」。
type ruleEnv struct {
	nodeID    string
	judge     *loopnodes.Judgment
	output    string
	toolCalls int
	plan      *loopnodes.PlanState
	reflect   *loopnodes.ReflectState
	dialog    *loopnodes.DialogState
	counts    *loopnodes.CountState
}

// newRuleEnv 只填判定三要素的轻量构造（节点测试与单测用）。
func newRuleEnv(j *loopnodes.Judgment, output string, toolCalls int) *ruleEnv {
	return &ruleEnv{judge: j, output: output, toolCalls: toolCalls}
}
