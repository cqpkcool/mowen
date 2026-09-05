package chat

import (
	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	memsvc "github.com/mowen/mowen-go/src/internal/memory/services"
)

// ChatEngineOwner 会话级「生产-消费」引擎的回调契约。对应 Java chat.ChatEngineOwner。
//
// ChatSessionManager（消费线程池）只依赖这个接口暴露的能力，不反向依赖任何 web 层类型，
// 从而 chat 包可以独立存在、独立测试。实现方（web 层的 WorkerHandler）负责把引擎回调桥接到具体依赖：
// 落库、agent 执行、停止信号登记处。
type ChatEngineOwner interface {
	// AppendUserMessage 落库一条用户消息（与具体 DB 实现解耦），返回消息行 id。
	// 引擎在任务被 claim 时调用一次；返回的 id 由调用方关联到任务记录，以便重启续跑判定「用户消息是否已持久化」。
	AppendUserMessage(sessionID, text string, images []model.ImageRef, attachments []jsonx.Object) string

	// SetMessageSource 更新单条消息的来源与角色名（source=user/reviewer + 具体评审员名），
	// 用于把评审反馈子任务的用户消息标注为 reviewer（需求第八节 / 8.2）。
	SetMessageSource(id, source, sourceName string)

	// Agent 执行对话的 agent 实例。
	Agent() agentsvc.Agent

	// RunChat 执行一次 worker 对话。默认实现直接 agent.Run；
	// web 层覆写：若 worker 配置了启用的 agent loop 画布，则按画布驱动，否则回退内置 loop。
	// 这样「聊天主链路切到 agent loop 引擎」只在 web 层这一处接入，chat 包本身保持无感知。
	RunChat(workerID, sessionID string, req *agentsvc.AgentRequest, listener agentsvc.AgentListener) *agentsvc.ChatResult

	// Cancels 停止信号登记处。
	Cancels() *CancelRegistry

	// Tasks 任务表持久化存储（提交即写、调度器按序 claim、重启续跑）。
	Tasks() daosvc.ITaskDao

	// RequestFromTask 由持久化任务记录重建一次对话请求（含 worker / session / 模型配置 / 图片）。
	// 把「任务表 → AgentRequest」的解析逻辑留在 web 层，保持 chat 包不反向依赖 web 层。返回 nil 表示无法重建。
	RequestFromTask(task *daosvc.TaskRow) *agentsvc.AgentRequest

	// Config 全局配置（调度参数如入站队列上限 / 空闲回收阈值来源于此）。
	Config() cfg.ConfigService

	// EffectiveConfig 解析某 worker 生效配置：默认返回 Config()（全局默认）；
	// 若 worker 持有局部覆盖，则合并全局与覆盖后返回。web 层实现覆写以接入 per-worker 覆盖。
	EffectiveConfig(workerID string) cfg.ConfigService

	// Memory 记忆层存储（用于设置当前任务 id 等跨调用状态）。
	Memory() memsvc.MemoryStore
}

// PendingItem 待处理（排队中、尚未开始执行）任务的只读快照，供前端「待处理队列」展示。对应 Java PendingItem。
type PendingItem struct {
	ID          string
	WorkerID    string
	SessionID   string
	UserText    string
	SubmittedAt int64
	Seq         int
	Mode        string
}

// ToJSON 对外 JSON。
func (p *PendingItem) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", p.ID)
	o.Put("workerId", p.WorkerID)
	o.Put("sessionId", p.SessionID)
	o.Put("userText", p.UserText)
	o.Put("submittedAt", p.SubmittedAt)
	o.Put("seq", p.Seq)
	o.Put("mode", p.Mode)
	return o
}
