package services

import "github.com/mowen/mowen-go/src/internal/jsonx"

// 团队编排运行与派发项的状态常量（docs/team-module-tech-design.md §9.3）。
const (
	// TeamRun 状态。
	RunStatusRunning   = "running"
	RunStatusDone      = "done"
	RunStatusFailed    = "failed"
	RunStatusCancelled = "cancelled"

	// TeamRunItem 状态。
	ItemStatusPending   = "pending"
	ItemStatusRunning   = "running"
	ItemStatusDone      = "done"
	ItemStatusFailed    = "failed"
	ItemStatusCancelled = "cancelled"
)

// TeamRun 持久化层实体：一次团队编排运行，对应 team_runs 表。
//
// 一次「与团队对话」= 一条 team_run：manager 接住需求 → 派发给成员 → 汇总。
// 删除团队经 FK CASCADE 连带清理。
type TeamRun struct {
	ID              string `json:"id"`
	TeamID          string `json:"teamId"`
	SessionID       string `json:"sessionId"`
	ManagerWorkerID string `json:"managerWorkerId"`
	UserText        string `json:"userText"`
	Status          string `json:"status"`
	Summary         string `json:"summary"`
	Error           string `json:"error"`
	CreatedAt       int64  `json:"createdAt"`
	UpdatedAt       int64  `json:"updatedAt"`
}

// ToJSON 对外 JSON（驼峰 + 下划线双键兼容）。
func (r *TeamRun) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", r.ID)
	o.Put("teamId", r.TeamID)
	o.Put("team_id", r.TeamID)
	o.Put("sessionId", r.SessionID)
	o.Put("session_id", r.SessionID)
	o.Put("managerWorkerId", r.ManagerWorkerID)
	o.Put("manager_worker_id", r.ManagerWorkerID)
	o.Put("userText", r.UserText)
	o.Put("user_text", r.UserText)
	o.Put("status", r.Status)
	o.Put("summary", r.Summary)
	o.Put("error", r.Error)
	o.Put("createdAt", r.CreatedAt)
	o.Put("updatedAt", r.UpdatedAt)
	return o
}

// TeamRunItem 持久化层实体：派发给单个成员的子执行，对应 team_run_items 表。
//
// worker_id 对 workers(id) 是 ON DELETE RESTRICT：成员 worker 被删时拒绝，避免历史派发记录悬空。
type TeamRunItem struct {
	ID          string `json:"id"`
	RunID       string `json:"runId"`
	WorkerID    string `json:"workerId"`
	Seq         int    `json:"seq"`
	Title       string `json:"title"`
	Instruction string `json:"instruction"`
	Output      string `json:"output"`
	Status      string `json:"status"`
	Error       string `json:"error"`
	StartedAt   int64  `json:"startedAt"`
	FinishedAt  int64  `json:"finishedAt"`
}

// ToJSON 对外 JSON（驼峰 + 下划线双键兼容）。
func (i *TeamRunItem) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", i.ID)
	o.Put("runId", i.RunID)
	o.Put("run_id", i.RunID)
	o.Put("workerId", i.WorkerID)
	o.Put("worker_id", i.WorkerID)
	o.Put("seq", i.Seq)
	o.Put("title", i.Title)
	o.Put("instruction", i.Instruction)
	o.Put("output", i.Output)
	o.Put("status", i.Status)
	o.Put("error", i.Error)
	o.Put("startedAt", i.StartedAt)
	o.Put("finishedAt", i.FinishedAt)
	return o
}

// IOrchestrationDao 持久化层契约：团队编排派发记录（team_runs / team_run_items）。
//
// 命名对齐既有约定（Create / Update / Find / List）。Update 均为全量覆盖可变字段，
// 由调用方保证传入的是最新值（编排引擎持有内存态，落库串行化，无并发写冲突）。
type IOrchestrationDao interface {
	// ---- runs ----
	CreateRun(r *TeamRun) (*TeamRun, error)
	UpdateRun(r *TeamRun) error
	FindRun(id string) *TeamRun
	ListRuns(teamID string, limit int) []*TeamRun
	DeleteRun(id string) error

	// ---- items ----
	CreateItem(it *TeamRunItem) (*TeamRunItem, error)
	UpdateItem(it *TeamRunItem) error
	ListItems(runID string) []*TeamRunItem
	CountItems(runID string) int
	// ListItemsByWorker 某 worker 参与过的全部派发项，用于 worker 删除前的 RESTRICT 预检。
	ListItemsByWorker(workerID string) []*TeamRunItem
}
