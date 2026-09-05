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
	// 评审生命周期事件（review_start/done/error）TaskID 为空，重连时始终重放。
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
	// TEXT_LOOP_WARNING 纯文本空转：未达硬阈值但模型已连续多轮输出相同文本无工具调用，注入提前反馈时发出。
	TEXT_LOOP_WARNING = "text_loop_warning"
	// TEXT_LOOP_ABORT 纯文本空转：连续相同文本达硬阈值，判定空转并终止时发出。
	TEXT_LOOP_ABORT = "text_loop_abort"
	// ROUND_READY 逐轮调用追踪（round_trace 表）已落库后发出，前端订阅后刷新「逐轮追踪」面板。
	// 触发时机：default_agent.recordRoundTrace 落库成功（每轮模型调用结束），供 scheduleRtRefresh 即时刷新。
	ROUND_READY = "round_ready"
	// REVIEW_START 评审阶段开始（阶段级可见）：由评审服务在「评审员 LLM 调用阻塞前」下发
	// （ReviewServiceImpl.emitReviewStart），承载 taskId。与 REVIEW_DONE 配套，让「正在审查」气泡
	// 在审查进行期间即出现（需求：评审「阶段级可见」）。
	REVIEW_START = "review_start"
	// REVIEW_DONE 评审阶段给出结论（approved / exhausted）：承载 taskId + decision + reviewerName。
	// 评审员只要一次通过或达上限仍未过都会下发本事件；PASS 时也是「结论可见」的一部分。
	REVIEW_DONE = "review_done"
	// REVIEW_ERROR 评审因模型/基础设施调用失败而终止：周期 errored 终态，绝不给 worker 发内容，
	// 仅以本事件在聊天区留下一条「评审调用失败」系统提示（真实错误在委员会面板审批记录红字展示）。
	REVIEW_ERROR = "review_error"
	// REFLECT_START 反思接力开始（R-61）：worker 已按人给的消息干完活，接下来按反思图流程
	// 逐站切换 worker 配置继续优化它刚产出的结果。承载 graphName，让「反思接力中」在聊天里可见。
	REFLECT_START = "reflect_start"
	// REFLECT_DONE 反思接力结束：承载 runId + status + 摘要 + 接力后的产出（content）。
	// 未跑（无默认图 / 图不可用 / 整图跳过）时 status=skipped，聊天里如实说明。
	REFLECT_DONE = "reflect_done"
)
