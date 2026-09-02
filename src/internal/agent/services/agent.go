// Package services agent 层契约：一次对话请求的执行入口。
//
// 对应 Java com.mowen.chatroom.agent.services。
package services

// Agent 执行一轮对话（可能包含多轮工具调用）。
//
// 不抛异常：任何失败都转成 success=false 的 *ChatResult，并通过 AgentEvent ERROR 事件告知前端。
// 对话主链路必须始终有明确终态。
type Agent interface {
	// Run 执行对话，返回完整结果（绝不返回 nil）。
	Run(req *AgentRequest, listener AgentListener) *ChatResult
}
