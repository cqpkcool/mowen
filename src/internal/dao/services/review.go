// Package services 持久化层契约与实体（值对象）。
//
// 评审（委员会）相关实体与 DAO 契约：评审周期直接按 worker_id 归属（已无工作室概念）。
// 刻意与 impl（JDBC 行映射）分离：实体只承载数据与对外 JSON 形态，不得携带 sql 依赖。
package services

import (
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// ReviewCycle 评审周期：一次「执行 → 审查 → 修订」的完整闭环生命体。
//
// 【无工作室化】评审周期直接按 worker_id 归属，不再有 studios 容器实体（studios 表已删）。
type ReviewCycle struct {
	ID         string `json:"id"`
	TaskID     string `json:"taskId"`   // 关联 executor 的 task
	SessionID  string `json:"sessionId"` // executor 的 session
	WorkerID   string `json:"workerId"`  // executor worker id
	CycleNo    int    `json:"cycleNo"`
	Status     string `json:"status"` // reviewing / approved / revising / exhausted
	Round      int    `json:"round"`
	// ReviewerIdx / ReviewerRound 串行阶段式进度（P1-5，R-7）：当前评审员下标 + 其内部已审轮次，DB 为真相源。
	ReviewerIdx   int `json:"reviewerIdx"`
	ReviewerRound int `json:"reviewerRound"`
	CreatedAt  int64 `json:"createdAt"`
	FinishedAt int64 `json:"finishedAt"`
	// UpdatedAt 最后活动时间戳（每次状态变更写入），启动扫描据此判定「滞留周期」。
	UpdatedAt  int64 `json:"updatedAt"`
}

// ToJSON 对外 JSON。
func (c *ReviewCycle) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", c.ID)
	o.Put("taskId", c.TaskID)
	o.Put("sessionId", c.SessionID)
	o.Put("workerId", c.WorkerID)
	o.Put("cycleNo", c.CycleNo)
	o.Put("status", c.Status)
	o.Put("round", c.Round)
	o.Put("reviewerIdx", c.ReviewerIdx)
	o.Put("reviewerRound", c.ReviewerRound)
	o.Put("createdAt", c.CreatedAt)
	o.Put("finishedAt", c.FinishedAt)
	o.Put("updatedAt", c.UpdatedAt)
	return o
}

// ReviewVerdict 单个委员对一次周期的裁决（评审数据，独立落库，不污染 worker）。
type ReviewVerdict struct {
	ID           string `json:"id"`
	CycleID      string `json:"cycleId"`
	PersonaID    string `json:"personaId"`
	PersonaName  string `json:"personaName"`
	Verdict      string `json:"verdict"` // pass / fail / undecided
	FindingsJSON string `json:"findings"` // JSON 数组：[{file,line,issue}]
	OpinionText  string `json:"opinionText"` // 委员意见全文（仅监控面板展示，不进 worker）
	Round        int    `json:"round"`       // 该裁决所属评审轮次（委员会面板按轮次分组展示）
	CreatedAt    int64  `json:"createdAt"`
}

// FindingsArray 解析 findings（失败返回空数组）。
func (v *ReviewVerdict) FindingsArray() jsonx.Array {
	if a := jsonx.ParseArray(v.FindingsJSON); a != nil {
		return a
	}
	return jsonx.NewArray()
}

// ToJSON 对外 JSON。
func (v *ReviewVerdict) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", v.ID)
	o.Put("cycleId", v.CycleID)
	o.Put("personaId", v.PersonaID)
	o.Put("personaName", v.PersonaName)
	o.Put("verdict", v.Verdict)
	o.Put("round", v.Round)
	o.Put("findings", v.FindingsArray())
	o.Put("opinionText", v.OpinionText)
	o.Put("createdAt", v.CreatedAt)
	return o
}

// ReviewArtifact 周期内产物快照（用于「真测」观察）。
type ReviewArtifact struct {
	ID           string `json:"id"`
	CycleID      string `json:"cycleId"`
	PersonaID    string `json:"personaId"`
	ArtifactPath string `json:"artifactPath"`
	ChangeKind   string `json:"changeKind"` // added / modified / deleted
	Fingerprint  string `json:"fingerprint"`
	CreatedAt    int64  `json:"createdAt"`
}

// ToJSON 对外 JSON。
func (a *ReviewArtifact) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", a.ID)
	o.Put("cycleId", a.CycleID)
	o.Put("personaId", a.PersonaID)
	o.Put("artifactPath", a.ArtifactPath)
	o.Put("changeKind", a.ChangeKind)
	o.Put("fingerprint", a.Fingerprint)
	o.Put("createdAt", a.CreatedAt)
	return o
}

// ---------------- 接口契约 ----------------

// IReviewCycleDao 评审周期 CRUD。
type IReviewCycleDao interface {
	Create(c *ReviewCycle) (*ReviewCycle, error)
	FindByID(id string) (*ReviewCycle, error)
	// FindByTask 幂等：同一 task 已存在周期则返回之，避免重复评审。
	FindByTask(taskID string) (*ReviewCycle, error)
	Update(c *ReviewCycle) (*ReviewCycle, error)
	UpdateStatus(id, status string, finishedAt int64) error
	// UpdateStage 持久化串行阶段式进度（P1-5，R-7）：当前评审员下标 + 其内部已审轮次（DB 为真相源）。
	UpdateStage(id string, reviewerIdx, reviewerRound int) error
	// ListStale 列出最后活动时间（updated_at）早于 cutoffMs 且处于给定状态之一的滞留周期（P1-5 启动扫描用）。
	ListStale(cutoffMs int64, statuses ...string) ([]*ReviewCycle, error)
	// ListByWorker 列出某员工全部周期（按 created_at 倒序）。
	ListByWorker(workerID string) ([]*ReviewCycle, error)
	// HasActiveCycle 该员工是否存在「进行中」的评审周期（reviewing/revising 视为活跃），
	// 用于全局状态流把「busy」细分为「审核中」（评审同步跑完时 reviewer_runs 瞬时无活跃行，需看周期态）。
	HasActiveCycle(workerID string) (bool, error)
	// DeleteByID 级联删除：先删 studio_review_verdicts / studio_review_artifacts，再删周期本身。
	DeleteByID(id string) error
	// DeleteRound 精准删某 round 的裁决；剩余裁决若为空则级联删 cycle，否则把 cycle.round 回退到 MAX(verdict.round)。
	DeleteRound(id string, round int) error
	// DeleteByWorker 清空某员工的全部评审周期（级联删裁决/产物）。
	DeleteByWorker(workerID string) error
}

// IReviewVerdictDao 裁决 CRUD。
type IReviewVerdictDao interface {
	Create(v *ReviewVerdict) (*ReviewVerdict, error)
	ListByCycle(cycleID string) ([]*ReviewVerdict, error)
	// ListByCycles 批量列出多个周期的裁决（一次性取数，避免面板逐周期查的 N+1）。
	ListByCycles(cycleIDs []string) ([]*ReviewVerdict, error)
	// DeleteByCycleAndRound 精准删除某 cycle 下一 round 的全部裁决（不影响其他 round）。
	DeleteByCycleAndRound(cycleID string, round int) error
}

// IReviewArtifactDao 产物快照 CRUD。
type IReviewArtifactDao interface {
	Create(a *ReviewArtifact) (*ReviewArtifact, error)
	ListByCycle(cycleID string) ([]*ReviewArtifact, error)
}
