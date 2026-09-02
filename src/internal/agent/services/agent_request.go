package services

import (
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// AgentRequest agent 层值对象：一次对话请求的全部输入。
//
// 对应 Java AgentRequest。
type AgentRequest struct {
	// Worker 目标 worker（不可为空）。
	Worker *daosvc.Worker
	// Session 目标会话（不可为空）。
	Session *daosvc.WorkerSession
	// UserText 用户输入正文（不可为空或纯空白）。
	UserText string
	// Images 随消息上传的图片引用（仅视觉模型支持时携带）。
	Images []model.ImageRef
	// Attachments 随消息上传的通用文件附件（所有模型可用）。
	// 每项含 id/url/name/mime/size/kind，文本类文件另带 content（文件全文），由 agent 注入到用户消息正文交给模型。
	Attachments []jsonx.Object
	// Model 已合并 worker 局部覆盖后的最终模型配置。
	Model config.ModelConfig
	// Mode assistant / ask / plan；ask 与 plan 只放行只读工具。
	Mode string
	// ToolPolicy 显式工具策略：非空时 agent 直接采用，跳过 Mode 默认推导与 worker.config 收窄；
	// 用于评审委员（独立会话）等需自定义工具集的场景。为空则由 agent 按 Mode + worker.config 推断。
	ToolPolicy tsvc.ToolPolicy
	// Stream 是否流式。
	Stream bool
	// UserPersisted 用户消息是否已由调度器在提交时落库：为 true 时 agent 内不再重复 appendUser，避免重复。
	UserPersisted bool
	// Internal 内部评审 agent 标记：为 true 表示本次运行来自工作室评审委员会（模拟人），
	// 而非正常用户提交。agent 内部据此决定是否计入正常统计 / 状态快照，且评审数据独立落 studio_review_* 表。
	Internal bool

	// 仅用于调用追踪
	RequestURL  string
	HTTPMethod  string
	ReceivedRaw string
}

// SessionID 会话 id（惰性取值）。
func (r *AgentRequest) SessionID() string {
	if r.Session == nil {
		return ""
	}
	return r.Session.ID
}

// WorkerID worker id（惰性取值）。
func (r *AgentRequest) WorkerID() string {
	if r.Worker == nil {
		return ""
	}
	return r.Worker.ID
}

// ReadOnlyTools 只读模式：ask / plan 下不允许模型动文件与命令行。
func (r *AgentRequest) ReadOnlyTools() bool {
	return r.Mode == "ask" || r.Mode == "plan"
}
