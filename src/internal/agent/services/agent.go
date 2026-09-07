// Package services agent 层契约：一次对话请求的执行入口。
//
// 对应 Java com.mowen.chatroom.agent.services。
package services

import "github.com/mowen/mowen-go/src/internal/client/model"

// Agent 执行一轮对话（可能包含多轮工具调用）。
//
// 不抛异常：任何失败都转成 success=false 的 *ChatResult，并通过 AgentEvent ERROR 事件告知前端。
// 对话主链路必须始终有明确终态。
type Agent interface {
	// Run 执行对话，返回完整结果（绝不返回 nil）。
	Run(req *AgentRequest, listener AgentListener) *ChatResult

	// NewLoopSession 开启一次「画布可控」的 agent 运行会话，由 worker agent loop 画布引擎按节点逐步驱动。
	// 与 Run 的区别：Run 内部自己跑完整「模型→工具→回喂」循环；LoopSession 把每步控制权交给画布引擎，
	// 引擎通过 ModelStep（单轮模型调用）与 ToolStep（执行工具）拼出任意流程——这正是「每个 worker 按自己的
	// 画布流程执行」的落点。Run 路径保持不变（作为画布禁用时的回退）。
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
