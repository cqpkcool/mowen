// Package services 评审（委员会）编排层契约与值对象。
//
// 刻意与 impl（编排实现）分离：接口与请求/结果值对象放本包，
// 具体编排逻辑放 impl，所有对象只允许在 factory.go 一个装配入口创建。
//
// 设计硬约束（见 docs/auto-loop-reviewer-requirements.md）：
//   - 评审直接归属员工（worker_id），不复制任何会话/文件/任务/上下文能力；
//   - 评审委员以「独立会话」私密审查，其过程数据绝不进入员工的数据（messages/tasks）；
//   - 员工只收到「简明结论 + 最多 3 条意见（文件:行号）」，以普通用户消息续跑原 task；
//   - 串行逐个审查，按 gate 策略判定整体通过（默认 all-pass，可选 majority-pass 多数通过）。
package services

import (
	"github.com/mowen/mowen-go/src/internal/chat"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 委员会 gate 策略。
const (
	// GateAllPass 全过才过：任一委员判 fail 即整体不通过。
	GateAllPass = "all_pass"
	// GateMajorityPass 多数通过：通过人数严格过半（pass*2 > total）即整体通过。
	GateMajorityPass = "majority_pass"
)

// 评审委员裁决结果（解析自委员的 LLM 输出）。
const (
	VerdictPass      = "pass"
	VerdictFail      = "fail"
	VerdictUndecided = "undecided"
	// VerdictError 评审委员因「模型配置 / 基础设施」调用失败而无法给出裁决（区别于真实 FAIL）。
	// 真实 FAIL 由委员 LLM 正常返回 VERDICT:FAIL 产生；本值代表「评审根本没有跑起来」，
	// 例如模型端点 4xx/5xx、连接被拒、鉴权失败、未配置可用模型。这类错误员工无法修复，
	// 绝不可伪装成修订反馈回写员工，而应由人在委员会面板查看真实错误后处理（见 CycleError）。
	VerdictError = "error"
)

// 评审周期状态（ReviewCycle.Status）。
const (
	CycleReviewing = "reviewing" // 审查中
	CycleApproved  = "approved"  // 全体通过
	CycleRevising  = "revising"  // 有人不通过，已发回员工修订
	CycleExhausted = "exhausted" // 改到上限仍未通过，交由人收尾
	// CycleError 因模型/基础设施调用失败而终止的终态：评审跑不起来，员工改代码也无济于事，
	// 交由人修复模型配置（评审员 baseUrl/model/apiKey）或基础设施后再手动重审。
	CycleError = "errored"
)

// ReviewTrigger 一次评审触发请求（worker 完成任务时由引擎钩子投递）。
type ReviewTrigger struct {
	WorkerID  string
	SessionID string
	TaskID    string
}

// CommitteeView 委员会监控面板聚合视图（前端委员会面板用，不进员工数据）。
type CommitteeView struct {
	Worker *CommitteeSnapshot `json:"worker"`
	Cycle  *CycleLite         `json:"cycle"`  // 当前/最近周期
	Rounds []*RoundView       `json:"rounds"` // 历次周期（含各委员裁决）
}

// CycleLite 周期精简视图。
type CycleLite struct {
	ID        string `json:"id"`
	CycleNo   int    `json:"cycleNo"`
	Round     int    `json:"round"`
	Status    string `json:"status"`
	TaskID    string `json:"taskId"`
	SessionID string `json:"sessionId"`
	CreatedAt int64  `json:"createdAt"`
	FinishedAt int64 `json:"finishedAt"`
}

// RoundView 单轮（周期）视图：含该轮每个委员的裁决。
type RoundView struct {
	CycleID   string         `json:"cycleId"`
	Round     int            `json:"round"`
	Status    string         `json:"status"`
	CreatedAt int64          `json:"createdAt"` // 周期创建时间（毫秒），前端显示「子集 <时间>」
	Verdicts  []*VerdictLite `json:"verdicts"`
}

// VerdictLite 裁决精简视图。
type VerdictLite struct {
	PersonaID   string `json:"personaId"`
	PersonaName string `json:"personaName"`
	Verdict     string `json:"verdict"`
	Findings    string `json:"findings"` // 多行文本，每行一条「文件:行号 问题」
	OpinionText string `json:"opinionText"`
}

// IReviewService 评审编排层契约。
type IReviewService interface {
	// ReviewAfterTask 引擎钩子：绑定本员工的 worker 完成任务、且本轮 drain 已收尾后由调度器同步调用。
	//
	// 嵌 agent loop 的「串行阶段式评审」入口（取代旧版「独立异步评审 / 补审队列」）：
	//   - 评审是 worker agent loop 在「本轮任务干完、drain 收尾前」同步插入的一段串行步骤；
	//   - 评审员按 order_no 串行上场，每人独占一整个闭环阶段（A 整轮 → B 整轮 → C 整轮）；
	//   - 某评审员 FAIL 时把反馈发回员工续改（ContinueTask 的新子任务由 postDrain 自动触发新 drain）；
	//   - 调用失败 → 整个周期 errored 终态，绝不给 worker 发任何内容。
	//
	// 内部做幂等（FindByTask）、串行派发各评审员、按 gate 决策、必要时 ContinueTask 续跑。
	// 调用方（ChatSessionManager.postDrain）已在本轮 drain 收尾时同步调用，本方法内不得再起长耗时 goroutine。
	// 返回 *chat.ReviewOutcome（阶段级评审结论摘要），nil 表示本轮未发起评审（如该员工无启用评审员）。
	ReviewAfterTask(workerID, sessionID, taskID string) *chat.ReviewOutcome

	// CommitteeByWorker 取某员工的委员会面板（含评审员数、当前周期、历次裁决）。
	//
	// 【无工作室化】员工名下无论有没有评审记录都返回非空 view：
	// 没有时返回仅带 executorWorkerId 的空态，前端据此渲染「还没有评审员」，
	// 不再依赖「必须先建工作室」这一前提。
	CommitteeByWorker(workerID string) (*CommitteeView, error)

	// ManualTriggerByWorker 手动触发一次评审（按员工寻址，即使未走引擎钩子也可主动发起）。
	ManualTriggerByWorker(workerID, taskID, sessionID string) error

	// DeleteCycleByWorker 删除整条评审周期（级联删其裁决与产物），仅当该周期属于指定员工。
	DeleteCycleByWorker(workerID, cycleID string) error

	// DeleteRoundByWorker 精准删除某条评审周期下的指定 round（含该 round 的全部裁决）。
	// 若删后该周期下已无任何 round 残留，则级联删除整条周期；
	// 否则把周期行的 round 字段回退到 MAX(verdict.round)，保持「最新一轮」与残留 round 一致。
	DeleteRoundByWorker(workerID, cycleID string, round int) error

	// DeleteAllCyclesByWorker 清空某员工的全部评审周期（委员会「诊断记录」tab 一键清空）。
	DeleteAllCyclesByWorker(workerID string) error

	// ClearReviewerRuns 清空某员工的评审跑次与决策明细（委员会「历史」tab 一键清空）。
	ClearReviewerRuns(workerID string) error
}

// ---------------------------------------------------------- 视图 ToJSON

// ToJSON 委员会面板聚合视图。
func (v *CommitteeView) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	if v.Worker != nil {
		o.Put("worker", v.Worker.ToJSON())
	}
	if v.Cycle != nil {
		o.Put("cycle", v.Cycle.ToJSON())
	}
	arr := jsonx.NewArray()
	for _, r := range v.Rounds {
		if r != nil {
			arr.Add(r.ToJSON())
		}
	}
	o.Put("rounds", arr)
	return o
}

// ToJSON 周期精简视图。
func (v *CycleLite) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", v.ID)
	o.Put("cycleNo", v.CycleNo)
	o.Put("round", v.Round)
	o.Put("status", v.Status)
	o.Put("taskId", v.TaskID)
	o.Put("sessionId", v.SessionID)
	o.Put("createdAt", v.CreatedAt)
	o.Put("finishedAt", v.FinishedAt)
	return o
}

// ToJSON 单轮视图。
func (v *RoundView) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("cycleId", v.CycleID)
	o.Put("round", v.Round)
	o.Put("status", v.Status)
	o.Put("createdAt", v.CreatedAt)
	arr := jsonx.NewArray()
	for _, x := range v.Verdicts {
		if x != nil {
			arr.Add(x.ToJSON())
		}
	}
	o.Put("verdicts", arr)
	return o
}

// ToJSON 裁决精简视图。
func (v *VerdictLite) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("personaId", v.PersonaID)
	o.Put("personaName", v.PersonaName)
	o.Put("verdict", v.Verdict)
	o.Put("findings", v.Findings)
	o.Put("opinionText", v.OpinionText)
	return o
}

// CommitteeSnapshot 委员会面板头部快照（按员工寻址，无工作室容器概念）。
type CommitteeSnapshot struct {
	ExecutorWorkerID string `json:"executorWorkerId"`
	ReviewerCount    int    `json:"reviewerCount"` // 本员工名下活跃评审员数（与委员 tab 的「N 名评审员」一致）
}

// ToJSON 对外 JSON。
func (s *CommitteeSnapshot) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("executorWorkerId", s.ExecutorWorkerID)
	o.Put("reviewerCount", s.ReviewerCount)
	return o
}
