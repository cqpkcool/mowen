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
	// TaskID 触发本次运行的任务 id（由调度器 RequestFromTask 注入），透传至 agent loop 引擎写入
	// LoopRun.TaskID，使「删除任务 / 清空会话」能精确级联清理运行记录。手动运行无任务，留空。
	TaskID string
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

// NodeModelOverride 画布节点对底层 AgentRequest 的逐节点覆盖，使「节点改了配置后真正影响运行」。
//
// 引擎在每个 model / tools / judge / validate 节点执行 ModelStep 前，由节点执行器按该节点自身配置注入。
// 字段为空表示「不覆盖」——回落到 worker 基线（而非上一个节点的覆盖），保证每个节点配置相互独立：
// 例如某 model 节点改了系统提示词与模型，下一个 tools 节点若字段为空则回落 worker 默认，不会继承上一个节点的改写。
//
// 对应到节点字段：
//   - model / tools 节点：SystemPrompt←workSystemPrompt，Model←workModelJSON（合并后），Mode←workMode，Config←workConfigJSON。
//   - judge / validate 节点：SystemPrompt←reflectPrompt，Model←reflectModelJSON（合并后）。
type NodeModelOverride struct {
	// SystemPrompt 覆盖系统提示词。
	SystemPrompt string
	// Model 覆盖后的完整模型配置（已由节点 workModel/reflectModel 合并 worker 默认得到）。空表示回落 worker 模型。
	Model config.ModelConfig
	// Mode 覆盖工作模式（assistant/ask/plan）。空表示回落 worker 模式。
	Mode string
	// Config 覆盖 worker 运行参数（workConfigJSON），用于收窄工具集（tools/skills/mcp.disabled）。空表示回落 worker 配置。
	Config jsonx.Object
}

// ReadOnlyTools 只读模式：ask / plan 下不允许模型动文件与命令行。
func (r *AgentRequest) ReadOnlyTools() bool {
	return r.Mode == "ask" || r.Mode == "plan"
}
