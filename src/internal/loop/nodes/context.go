package nodes

import (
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

	// 计数/取消/时间（Engine 负责检查上限，Executor 负责在产生模型调用时自增 Calls）
	Calls     *int
	StartTime time.Time
	CancelCh  chan struct{}

	// 聊天主链路透传项
	UserPersisted bool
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
}

// SetLastOutput 更新上一节点输出。
func (c *NodeContext) SetLastOutput(v string) {
	if c.LastOutput != nil {
		*c.LastOutput = v
	}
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
