// Package services 记忆层契约：会话上下文的读写。
//
// 把「消息落库」与「模型上下文组装」隔离在这一层，agent 主循环只面对 model.ChatMessage，
// 不直接碰 DAO 与表结构。
//
// 所有写入方法都必须能容忍会话已被并发软删——底层 DAO 会静默跳过，本层不得因此抛异常。
package services

import (
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// MemoryStore 记忆层契约：会话上下文的读写。
type MemoryStore interface {
	// LoadContext 读取进入模型上下文的历史消息（按 seq 升序）。
	LoadContext(sessionID string) []model.ChatMessage
	// LoadContextRows 与 LoadContext 同一条查询、同一顺序，但**同时交出对应的 messages 行 id**。
	//
	// 为什么不让调用方自己再读一次 ListContext 去配 id：那会变成「两次读同一张表、假设第 i 条
	// 对第 i 行」，中间任何一条落库或改动都会让配对整体错位，而错位的后果是把还在上下文里的消息
	// 置成 in_context=0 —— 一次静默的失忆。手动压缩需要 id，就让它一次读全。
	LoadContextRows(sessionID string) ([]model.ChatMessage, []string)
	// LoadChatLog 展示用完整聊天记录（含 notice）。
	LoadChatLog(sessionID string) []model.ChatMessage
	// AppendUser 落库用户消息，返回该消息的行 id（供调用方做幂等关联，如绑定到任务记录）。
	// 返回空串仅当底层因会话不存在而静默跳过。
	AppendUser(sessionID, content string, images []model.ImageRef, attachments []jsonx.Object) string
	// AppendAssistant 落库 assistant 回复；含 reasoning 与 tool_calls，供 thinking 模式回传。
	AppendAssistant(sessionID string, resp *model.ChatResponse)
	// AppendTool 落库工具结果消息。
	AppendTool(sessionID, toolCallID, toolName, content string)
	// AppendNotice 仅展示、不进模型上下文的系统提示（如「已达最大轮数」）。
	AppendNotice(sessionID, content string)
	// AppendError 仅展示、不进模型上下文的异常终止信息（模型调用失败等），前端以红色 error 气泡呈现。
	AppendError(sessionID, content string)
	// Clear 清空会话的全部消息与追踪，保留会话本身。
	// 同时撤销该会话的任务登记（数据都没了，登记留着只会指向已删任务）。
	Clear(sessionID string)
	// ContextSize 当前上下文消息条数。
	ContextSize(sessionID string) int
	// SetTaskID 登记「该会话当前正在跑的任务」，本会话后续的 Append* 落库时自动关联到该任务。
	//
	// 为什么带 sessionID：记忆层是进程级单例，多个会话的运行会并发读写同一个实例。
	// 早期只有一个全局槽位，A 会话的消息会被挂到 B 的任务上（串号），且是 data race。
	// 闸门只到 worker 一级（同 worker 串行、跨 worker 并发），所以这个键**必须**保留。
	//
	// taskID 传空串 = 撤销登记（run 收尾时必须调用，否则登记表只增不减，
	// 且下一次「未及登记就落库」的写入会挂到上一轮那个已经终结的任务上）。
	SetTaskID(sessionID, taskID string)
	// TaskIDFor 返回该会话当前登记的任务 id；未登记返回空串。
	TaskIDFor(sessionID string) string
	// UpdateLastAssistantContent 原地替换该会话最后一条 assistant 消息的内容（不新增行）。
	// 用于反思接力：worker 的产出经反思图优化后，用优化版覆盖上一版，而非追加新消息导致刷新重复。
	// 无 assistant 消息时静默跳过（不插入）。
	UpdateLastAssistantContent(sessionID, content string)
}
