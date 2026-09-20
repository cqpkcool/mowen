package services

import (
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
