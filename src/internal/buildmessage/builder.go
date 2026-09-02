package buildmessage

import "github.com/mowen/mowen-go/src/internal/client/model"

// MessageBuilder buildmessage 算法核心接口。
//
// 两个方法对应两类调用时机（对齐 grok-build 的「压缩」与「组装」分离）：
//   - BuildContext：压缩 + 归一化持久历史，每轮对话一次（重）。
//   - BuildRequest：轻量归一化 + 组装为 ChatRequest，每轮模型调用前（轻，无压缩）。
type MessageBuilder interface {
	// BuildContext 对持久历史做「压缩 + 归一化」，返回送入对话循环的消息列表（不含系统提示，系统提示在 BuildRequest 时由缓存注入）。
	BuildContext(req Request) ([]model.ChatMessage, *Report, error)
	// BuildRequest 对当前（含循环内生成）消息做轻量归一化并组装为模型请求。
	BuildRequest(messages []model.ChatMessage, req Request) (*model.ChatRequest, error)
}
