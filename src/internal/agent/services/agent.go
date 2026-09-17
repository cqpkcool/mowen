// Package services agent 层契约：一次对话请求的执行入口。
//
// 对应 Java com.mowen.chatroom.agent.services。
package services

import "github.com/mowen/mowen-go/src/internal/client/model"

// Agent 执行一轮对话（可能包含多轮工具调用）。
//
// 不抛异常：任何失败都转成 success=false 的 *ChatResult，并通过 AgentEvent ERROR 事件告知前端。
// 对话主链路必须始终有明确终态。
//
// 单一执行路径（2026-09-12 重构）：内置 Run 主循环（DefaultAgent.runAgentLoop）已彻底删除，
// 所有对话（聊天主链路 / 团队编排 / 评审 / 手动运行）统一由 agentloop 画布引擎驱动，
// 底层能力只通过 NewLoopSession 暴露。
//
// 这条约束的价值：此前「内置 loop」与「画布 loop」两套实现并存，工具注册/能力配置/运行参数等
// 改动必须同时改两处，漏改一侧就表现为「配置没生效」（如 worker 未勾选的工具仍被全量注册）。
// 现在只剩一条路径，改一处即全局生效。
//
// 配套保障：画布缺失 / 未启用 / 关闭 / 校验不通过时，引擎会自动 seeds 一份内置默认图并置为启用
// （见 loop/services/engine.go 的 ensureRunnableGraph），因此不存在「没有画布就跑不了」的死角。
type Agent interface {
	// NewLoopSession 开启一次「画布可控」的 agent 运行会话，由 worker agent loop 画布引擎按节点逐步驱动。
	// 引擎通过 ModelStep（单轮模型调用）与 ToolStep（执行工具）拼出任意流程——
	// 这正是「每个 worker 按自己的画布流程执行」的落点。
	NewLoopSession(req *AgentRequest, listener AgentListener, sessionID string) (LoopSession, error)
}

// LoopSession 一次画布可控的 agent 运行会话。由 worker agent loop 引擎创建并按画布节点逐步驱动。
//
// 约定：
//   - ModelStep 调用模型一次并落库 assistant，返回响应（可能携带工具调用）；userText 非空时先追加为用户消息。
//   - ToolStep 执行给定工具调用并落库结果；返回 (stop, reason, err)：stop=true 表示应终止本轮
	//     （停滞/取消），reason 为终止原因常量（EXIT_*，见 chat_result.go），供上层日志判定中断原因。
	//   - 引擎用 ModelStep 返回的 tool calls 决定向 tools 节点还是 end 节点路由，从而把「模型↔工具」循环交给画布。
type LoopSession interface {
	// ModelStep 单轮模型调用（不执行工具）。userText 非空时先作为用户消息追加进会话。
	ModelStep(userText string) (*model.ChatResponse, error)
	// ToolStep 执行给定工具调用（通常来自上一次 ModelStep 的响应），落库工具结果。
	// 返回 (stop, reason, err)：stop=true 表示应终止本轮（停滞/取消）；reason 为终止原因常量
	// （EXIT_LOOP_DETECTED / EXIT_STAGNATION / EXIT_CANCELLED / ""），供上层日志判定中断原因。
	ToolStep(calls []model.ToolCall) (stop bool, reason string, err error)
	// SessionID 底层会话 id。
	SessionID() string
	// Close 释放资源（客户端、工具上下文等）。
	Close()
}

// NodeTaggingSession 可选能力：会话能感知「当前正在执行的画布节点」，
// 从而把流式 delta / reasoning 帧打上 nodeType/nodeId/step 标签，供前端把模型输出归位到对应轨迹节点。
// step 为该节点本次执行的轮次（引擎 execCount），同一节点多次执行时 step 不同 —— 前端据此按
// 「节点ID + 执行轮数」唯一定位本次产出，避免多轮反射循环里产出错挂到别的轮次。
// 仅 loopSessionState 实现；测试桩未实现时类型断言失败、自动跳过打标（行为不变）。
type NodeTaggingSession interface {
	SetCurNode(nodeID, nodeType string, step int)
	ClearCurNode()
}
