// Package services 评审员业务契约（深抽：独立 agent 层）。
//
// 三个核心契约：
//   - ReviewerAgent：评审员 agent，自带独立 agent loop（不复用 worker 的 Agent.Run）。
//   - ReviewerFactory：按评审员元信息构造 ReviewerAgent（工厂类）。
//   - ReviewerRunService：评审调度服务，worker 完成 task 后由引擎钩子触发，按 studio 串行调度。
package services

import (
	"errors"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/reviewer/model"
)

// ErrReviewerCancelled 评审被用户取消（点「停止」）时由 Review 返回，供调度层识别并放弃整个评审周期。
// 与「评审调用失败（error）」区分：cancel 是用户主动中止，不应伪装成模型/基础设施错误回写员工。
var ErrReviewerCancelled = errors.New("reviewer cancelled by user")

// ChainTask 任务链上的一环（需求第八节）。
//
// 一次「用户原始提交 → 评审反馈 → 员工修订 → 再评审」的完整闭环会串成一条单链：
// task#1（我）← task#2（评审员 性能官）← task#3（评审员 体验官）…
// 每一环都要能说清「是谁发起的」，评审员据此区分「用户最初要什么」与「某位委员提过什么」。
type ChainTask struct {
	ID         string // 任务 id
	Source     string // user=用户原始提交；reviewer=评审员反馈子任务
	SourceName string // 角色名：user→「我」；reviewer→具体评审员名（多委员合并时用「、」连接）
}

// ReviewerContext 单次评审上下文：绑定 worker 传入的 session + task 链。
//
// 评审内容 = 整条任务链（需求 8.4），而不是单个 task：
// 评审员要看到「原始需求 → 各轮修订反馈与回答 → 本轮待验收」，才能判断「之前提的毛病改没改对」。
type ReviewerContext struct {
	RunID         string // 由 ReviewerRunService 生成并透传，供落 reviewer_messages 关联
	ReviewerID    string
	SessionID     string // worker 的 session（消息源）
	TaskID        string // worker 当前 task（本轮被验收的那一环）
	CycleID       string
	Round         int
	// RootTaskID 本条任务链的根任务 id（用户原始提交）。冗余自 tasks.root_task_id，便于一次查全链。
	RootTaskID string
	// Chain 从根任务到当前任务的完整链（按发生顺序）。为空表示「未提供链信息」，
	// 此时评审内容退化为只读当前 task（兼容老调用 / 单测）。
	Chain []ChainTask
	ExecutorSummary string // executor 最近产出摘要（可选辅助上下文）
	// ArtifactFiles 本次评审可读取的产物文件清单（相对工作目录的路径），为**整条链各环产物的并集**。
	// 来源：worker 执行 task 时 write_file / search_replace 落盘记录，由评审调度从 chat_events 解析得出。
	// 语义：
	//   - 非空 → 评审员可细读本清单内的文件（read_file 白名单），且 prompt 显式列出；
	//   - 空   → 本次 task 为纯对话（如问候），无任何文件产物，评审员不给任何文件工具（PolicyNone），
	//           只评上方会话中的回复文本，杜绝「遍历工作目录误判」。
	//
	// 取「链上并集」而非「仅当前 task」的理由（需求 8.4/8.8）：评审员需要打开上一轮产出的文件来核对
	// 「改没改对」，只给本轮产物会让历史修订无从查证；但范围仍严格限定在这条链之内，链外文件一律不可读。
	ArtifactFiles []string
	// ArtifactsByTask 产物文件按环分组（taskID → 该环产出的文件列表），与 ArtifactFiles 同源。
	// 用于评审 prompt 里说明「哪一环动了哪些文件」，让评审员看得出修订轨迹（需求 8.4）。
	ArtifactsByTask map[string][]string
	// ExecutorWorkingDir 绑定执行员工 (executor_worker_id) 的 workingDir。
	// 评审员评审的固定工作目录 = 此值（reviewer.WorkingDir 缺省时回退），由 OnReviewerCompleted
	// 从 workerDao 解析注入，确保评审员工作目录 ≠ 全局默认，而是跟随 binding employee。
	ExecutorWorkingDir string
	// OnMessage 逐条落库回调（P1-2 修 R-8）：评审员 agent loop 每产出一条 assistant/tool 消息即调用，
	// 由 ReviewerRunService 注入实现「即时落库 reviewer_messages」，替代「整次跑完再批量落库」。
	// 未设置（nil）时仅累积进 result.Messages（单测路径），不落库。
	OnMessage func(msg *model.ReviewerMessage)
	// Cancel 取消探针（P1-3 修 R-5）：返回 true 表示用户已点「停止」（经 owner.Cancels().Cancelled 透传）。
	// 评审 loop 每轮开头与每次工具调用前都会轮询；为 true 时 Review 立即返回 ErrReviewerCancelled，
	// 终止评审并释放调度槽。未设置（nil）时视为永不取消（单测路径）。
	Cancel func() bool
}

// ReviewEventBus 评审事件广播通道（避免 reviewer 包直接依赖 chat 包，结构类型满足即可）。
// 评审过程（逐轮产出）已不再下发给前端，仅作为独立落库的 reviewer_messages 留存，供委员会面板/调试读取；
// 故本接口当前无可下发方法，保留类型便于后续若需回灌实时事件时直接扩展。
type ReviewEventBus interface {
}

// ReviewerResult 评审结果。
type ReviewerResult struct {
	Content  string          // 完整意见文本
	Decision string          // pass / fail / revise_request
	Score    int             // 评分（0-100）
	Comments string          // 简明结论（给 executor 的修订反馈）
	Evidence jsonx.Array     // 证据：[{file,line,issue}]
	Messages []*model.ReviewerMessage // 跑次内对话（供 RunService 落库 reviewer_messages）
	// 节点执行明细（v-latest）：本跑次实际解析出的模型配置 / 实际下发的工具规格 / 累计 token 用量（JSON 字符串）。
	ModelConfigJSON string
	ToolSpecsJSON   string
	TokenUsageJSON  string
	// RequestURL 本跑次实际提交给大模型的请求端点（<baseUrl>/chat/completions），供明细「url」维度展示。
	RequestURL string
}

// ReviewerAgent 评审员 agent：自带独立 agent loop。
//
// 与 worker 的差异：
//   - Mode 固定 ask（只读，禁止改员工产物）；
//   - 工具策略 = PolicyReadOnly 叠加本评审员 tool_config.disabled（硬约束 mask mutating）；
//   - 消息上下文来自 worker 的 session+task（ctx.SessionID/TaskID），不读其它 task；
//   - 跑次对话落独立 reviewer_messages 表，不混入 worker message。
type ReviewerAgent interface {
	Review(ctx *ReviewerContext) (*ReviewerResult, error)
}

// ReviewerFactory 按评审员元信息构造 ReviewerAgent（工厂类）。
type ReviewerFactory interface {
	New(reviewer *model.Reviewer) ReviewerAgent
}

// ReviewerRunService 评审调度服务：worker 完成 task 后由引擎钩子触发，按员工串行调度评审员。
//
// 本服务只负责「逐个跑评审员 + 落独立存储（reviewer_runs/messages/decisions）」，
// 返回本次跑出的决策列表；gate 汇总 / revise 触发等决策逻辑仍由评审业务层完成（避免循环依赖）。
type ReviewerRunService interface {
	// OnReviewerCompleted 只跑**单个**评审员（按 reviewerID），返回该评审员本轮决策。
	// 用于「串行阶段式评审」：评审编排层把各评审员按 order_no 串成一条流水线，每人独占一整个闭环阶段
	// （该评审员未 PASS 或达修订上限前，下一评审员不得上场），而非「所有评审员各跑一轮后统一 gate」。
	OnReviewerCompleted(reviewerID, workerID, sessionID, taskID string, round int) (*model.ReviewerDecision, error)
}
