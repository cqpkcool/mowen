package buildmessage

import "github.com/mowen/mowen-go/src/internal/client/model"

// MessageBuilder buildmessage 算法核心接口：**只做组装，不压缩**。
//
// 压缩（重、只在安全边界上跑一次）已迁到 internal/compaction；本包留下的是每轮模型调用前都要跑的
// 轻量部分：归一化 + 系统提示注入 + ChatRequest 组装。
type MessageBuilder interface {
	// BuildRequest 对当前（含循环内生成）消息做轻量归一化并组装为模型请求。
	BuildRequest(messages []model.ChatMessage, req Request) (*model.ChatRequest, error)
}
