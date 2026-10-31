package services

import (
	"fmt"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// AgentEvent agent 层值对象：一次流式事件。
//
// Name 直接作为 SSE 的 event: 字段，前端按名分发，因此名称一旦发布就不能随意改动。
// 对应 Java AgentEvent。
type AgentEvent struct {
	// Name 事件名（SSE event 字段）。
	Name string
	// TaskID 事件归属的任务 id（仅 agent 产出帧携带，用于重连重放时按任务对齐去重，见 P1-1）。
	TaskID string
	// Data 事件载荷（jsonx 对象）。
	Data jsonx.Object
}

// NewAgentEvent 构造事件。
func NewAgentEvent(name string, data jsonx.Object) AgentEvent {
	if data == nil {
		data = jsonx.NewObject()
	}
	return AgentEvent{Name: name, Data: data}
}

// Of 以键值对构造事件（kv 须为偶数长度）。
func Of(name string, kv ...any) AgentEvent {
	o := jsonx.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.Put(fmt.Sprint(kv[i]), kv[i+1])
	}
	return NewAgentEvent(name, o)
}

// Delta 文本增量帧。
func Delta(text string) AgentEvent { return Of(DELTA, "text", text) }

// Reasoning 思维链增量帧。
func Reasoning(text string) AgentEvent { return Of(REASONING, "text", text) }

// 事件名常量。
const (
	DELTA    = "delta"
	REASONING = "reasoning"
	TOOL_START = "tool_start"
	TOOL_DELTA = "tool_delta"
	TOOL_END   = "tool_end"
	ROUND      = "round"
	NOTICE     = "notice"
	DONE       = "done"
	ERROR      = "error"
	// USER_MSG 服务端下发的「用户提交信息」渲染帧。
	USER_MSG = "user_msg"
	// STAGNATION_WARNING 停滞护栏：未达硬阈值但已连续重复，注入提前反馈让 LLM 自愈时发出。
	STAGNATION_WARNING = "stagnation_warning"
	// STAGNATION_ABORT 停滞护栏：连续相同达硬阈值，判定停滞并终止时发出。
	STAGNATION_ABORT = "stagnation_abort"
	// STAGNATION_PAUSED 停滞护栏（温和终止）：达阈值时先暂停该工具并给模型一次换路机会时发出。
	STAGNATION_PAUSED = "stagnation_paused"
	// ROUND_READY 逐轮调用追踪（round_traces 表）已落库后发出，前端订阅后刷新「逐轮追踪」面板。
	// 触发时机：default_agent.recordRoundTrace 落库成功（每轮模型调用结束），供 scheduleRtRefresh 即时刷新。
	ROUND_READY = "round_ready"
	// NODE_RUN agent loop 节点执行轨迹帧：节点进入/结束时下发，供前端实时渲染执行轨迹
	// （当前节点名、节点产出、状态、条件分支选择）。[开始] 节点不下发（规则 R1）。
	NODE_RUN = "node_run"
	// EDGE_TAKEN 条件分支命中帧：branch 节点按运行时条件选中某条出边后下发，
	// 承载选中边的标签与判定理由（需求 FR-4 / §3）。
	EDGE_TAKEN = "edge_taken"
)
