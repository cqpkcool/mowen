// Package dao 评审员独立数据层（深抽：独立包 + 独立表）。
//
// 4 个 DAO 各自对应一张独立表：reviewers / reviewer_runs /
// reviewer_messages / reviewer_decisions。全部实现 SQLite，构造时注入 *sql.DB。
//
// 【无工作室化】评审员直接归属员工（reviewers.worker_id），不再经 reviewer_assignments
// 中间表（需求第十一节）。reviewer_runs / reviewer_decisions 同样改以 worker_id 为归属维度，
// studio_id 降为遗留列（旧库保留，新代码不读）。
package dao

import (
	"database/sql"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/reviewer/model"
)

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ---------------- ReviewerDao：评审员本体（直接归属员工） ----------------

// reviewerCols reviewers 表全列（含无工作室化新增的 worker_id / order_no / max_revisions）。
const reviewerCols = "id,worker_id,name,role,system_prompt,model_config_json,tool_config_json,working_dir,enabled,order_no,max_revisions,created_at,updated_at"

// ReviewerDao 评审员本体 CRUD + 按员工列举。
type ReviewerDao interface {
	Create(r *model.Reviewer) (*model.Reviewer, error)
	FindByID(id string) (*model.Reviewer, error)
	Update(r *model.Reviewer) (*model.Reviewer, error)
	Delete(id string) error
	// ListByWorker 列出某员工的全部评审员（按 order_no 升序，order_no 相同则按 created_at）。
	ListByWorker(workerID string) ([]*model.Reviewer, error)
	// DeleteByWorker 删除某员工的全部评审员（切换/清理评审团队时用）。
	DeleteByWorker(workerID string) (int64, error)
}

type sqliteReviewerDao struct{ db *sql.DB }

var _ ReviewerDao = (*sqliteReviewerDao)(nil)

func (d *sqliteReviewerDao) Create(r *model.Reviewer) (*model.Reviewer, error) {
	now := time.Now().UnixMilli()
	if r.ID == "" {
		r.ID = common.IDOf("rev")
	}
	r.CreatedAt, r.UpdatedAt = now, now
	if r.ModelConfig == "" {
		r.ModelConfig = "{}"
	}
	if r.ToolConfig == "" {
		r.ToolConfig = "{}"
	}
	if _, e := d.db.Exec(
		"INSERT INTO reviewers(id,worker_id,name,role,system_prompt,model_config_json,tool_config_json,working_dir,enabled,order_no,max_revisions,created_at,updated_at) "+
			"VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)",
		r.ID, r.WorkerID, r.Name, r.Role, r.SystemPrompt, r.ModelConfig, r.ToolConfig, r.WorkingDir,
		boolToInt(r.Enabled), r.OrderNo, r.EffectiveMaxRevisions(), r.CreatedAt, r.UpdatedAt); e != nil {
		return nil, e
	}
	return r, nil
}

func (d *sqliteReviewerDao) FindByID(id string) (*model.Reviewer, error) {
	rows, e := d.db.Query("SELECT "+reviewerCols+" FROM reviewers WHERE id=?", id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	if rows.Next() {
		return scanReviewer(rows)
	}
	return nil, nil
}

func (d *sqliteReviewerDao) Update(r *model.Reviewer) (*model.Reviewer, error) {
	r.UpdatedAt = time.Now().UnixMilli()
	if r.ModelConfig == "" {
		r.ModelConfig = "{}"
	}
	if r.ToolConfig == "" {
		r.ToolConfig = "{}"
	}
	res, e := d.db.Exec(
		"UPDATE reviewers SET worker_id=?,name=?,role=?,system_prompt=?,model_config_json=?,tool_config_json=?,"+
			"working_dir=?,enabled=?,order_no=?,max_revisions=?,updated_at=? WHERE id=?",
		r.WorkerID, r.Name, r.Role, r.SystemPrompt, r.ModelConfig, r.ToolConfig, r.WorkingDir,
		boolToInt(r.Enabled), r.OrderNo, r.EffectiveMaxRevisions(), r.UpdatedAt, r.ID)
	if e != nil {
		return nil, e
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, common.ErrNotFound("reviewer 不存在: " + r.ID)
	}
	return r, nil
}

func (d *sqliteReviewerDao) Delete(id string) error {
	res, e := d.db.Exec("DELETE FROM reviewers WHERE id=?", id)
	if e != nil {
		return e
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return common.ErrNotFound("reviewer 不存在: " + id)
	}
	return nil
}

// ListByWorker 列出某员工的全部评审员（按 order_no 升序）。
func (d *sqliteReviewerDao) ListByWorker(workerID string) ([]*model.Reviewer, error) {
	rows, e := d.db.Query(
		"SELECT "+reviewerCols+" FROM reviewers WHERE worker_id=? ORDER BY order_no ASC, created_at ASC", workerID)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []*model.Reviewer
	for rows.Next() {
		r, e2 := scanReviewer(rows)
		if e2 != nil {
			return nil, e2
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (d *sqliteReviewerDao) DeleteByWorker(workerID string) (int64, error) {
	res, e := d.db.Exec("DELETE FROM reviewers WHERE worker_id=?", workerID)
	if e != nil {
		return 0, e
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func scanReviewer(rows *sql.Rows) (*model.Reviewer, error) {
	r := &model.Reviewer{}
	var enabled int
	if e := rows.Scan(&r.ID, &r.WorkerID, &r.Name, &r.Role, &r.SystemPrompt, &r.ModelConfig, &r.ToolConfig,
		&r.WorkingDir, &enabled, &r.OrderNo, &r.MaxRevisions, &r.CreatedAt, &r.UpdatedAt); e != nil {
		return nil, e
	}
	r.Enabled = enabled != 0
	return r, nil
}

// ---------------- ReviewerRunDao：跑次快照 ----------------

// ReviewerRunDao 评审员每次跑次的 CRUD + 按 task/worker 列举。
type ReviewerRunDao interface {
	Create(r *model.ReviewerRun) (*model.ReviewerRun, error)
	FindByID(id string) (*model.ReviewerRun, error)
	Update(r *model.ReviewerRun) error
	// SetMeta 评审跑次完成后回填节点执行明细（实际模型配置 / 工具规格 / token 用量 / 请求端点 URL）。
	SetMeta(runID, modelConfigJSON, toolSpecsJSON, tokenUsageJSON, requestURL string) error
	ListByTask(taskID string) ([]*model.ReviewerRun, error)
	ListByWorker(workerID string) ([]*model.ReviewerRun, error)
	// HasActiveRun 该员工是否存在「进行中」的评审跑次（pending/running 视为活跃，done/error/cancelled 视为终态）。
	// 用于全局状态流区分 worker 是「生成中」还是「审核中」。
	HasActiveRun(workerID string) (bool, error)
	// ClearByWorker 清空某员工的全部评审跑次（历史面板一键清空）。
	ClearByWorker(workerID string) error
	// ClearBySession 清空某员工某会话下的全部评审跑次。
	ClearBySession(workerID, sessionID string) error
}

type sqliteReviewerRunDao struct{ db *sql.DB }

var _ ReviewerRunDao = (*sqliteReviewerRunDao)(nil)

const runCols = "id,worker_id,reviewer_id,session_id,task_id,cycle_id,round,status,started_at,ended_at,model_config_json,tool_specs_json,token_usage_json,request_url"

func (d *sqliteReviewerRunDao) Create(r *model.ReviewerRun) (*model.ReviewerRun, error) {
	if r.ID == "" {
		r.ID = common.IDOf("rr")
	}
	if r.Status == "" {
		r.Status = "pending"
	}
	if r.StartedAt == 0 {
		r.StartedAt = time.Now().UnixMilli()
	}
	if r.ModelConfigJSON == "" {
		r.ModelConfigJSON = "{}"
	}
	if r.ToolSpecsJSON == "" {
		r.ToolSpecsJSON = "[]"
	}
	if r.TokenUsageJSON == "" {
		r.TokenUsageJSON = "{}"
	}
	if _, e := d.db.Exec(
		"INSERT INTO reviewer_runs(id,worker_id,reviewer_id,session_id,task_id,cycle_id,round,status,started_at,ended_at,model_config_json,tool_specs_json,token_usage_json,request_url) "+
			"VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
		r.ID, r.WorkerID, r.ReviewerID, r.SessionID, r.TaskID, r.CycleID, r.Round, r.Status, r.StartedAt, r.EndedAt,
		r.ModelConfigJSON, r.ToolSpecsJSON, r.TokenUsageJSON, r.RequestURL); e != nil {
		return nil, e
	}
	return r, nil
}

func (d *sqliteReviewerRunDao) FindByID(id string) (*model.ReviewerRun, error) {
	rows, e := d.db.Query("SELECT "+runCols+" FROM reviewer_runs WHERE id=?", id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	if rows.Next() {
		return scanRun(rows)
	}
	return nil, nil
}

func (d *sqliteReviewerRunDao) Update(r *model.ReviewerRun) error {
	if r.EndedAt == 0 && r.Status != "running" {
		r.EndedAt = time.Now().UnixMilli()
	}
	// 仅更新状态与结束时间：避免整行覆盖把 studio_id / reviewer_id 等外键列写成空（会触发 FK 冲突）。
	_, e := d.db.Exec(
		"UPDATE reviewer_runs SET status=?, ended_at=? WHERE id=?",
		r.Status, r.EndedAt, r.ID)
	return e
}

// SetMeta 评审跑次完成后回填节点执行明细（实际模型配置 / 工具规格 / token 用量 / 请求端点 URL）。
func (d *sqliteReviewerRunDao) SetMeta(runID, modelConfigJSON, toolSpecsJSON, tokenUsageJSON, requestURL string) error {
	if modelConfigJSON == "" {
		modelConfigJSON = "{}"
	}
	if toolSpecsJSON == "" {
		toolSpecsJSON = "[]"
	}
	if tokenUsageJSON == "" {
		tokenUsageJSON = "{}"
	}
	_, e := d.db.Exec(
		"UPDATE reviewer_runs SET model_config_json=?, tool_specs_json=?, token_usage_json=?, request_url=? WHERE id=?",
		modelConfigJSON, toolSpecsJSON, tokenUsageJSON, requestURL, runID)
	return e
}

func (d *sqliteReviewerRunDao) ListByTask(taskID string) ([]*model.ReviewerRun, error) {
	return d.listBy("task_id=?", taskID)
}

func (d *sqliteReviewerRunDao) ListByWorker(workerID string) ([]*model.ReviewerRun, error) {
	return d.listBy("worker_id=?", workerID)
}

// HasActiveRun 该员工是否有进行中的评审跑次（pending/running 视为活跃）。
// 单聚合 COUNT 查询，避免把全部历史跑次拉回内存；status 终态集合固定，IN 列表安全。
func (d *sqliteReviewerRunDao) HasActiveRun(workerID string) (bool, error) {
	var n int
	e := d.db.QueryRow(
		"SELECT COUNT(1) FROM reviewer_runs WHERE worker_id=? AND status IN ('pending','running')",
		workerID).Scan(&n)
	if e != nil {
		return false, e
	}
	return n > 0, nil
}

func (d *sqliteReviewerRunDao) listBy(cond string, arg string) ([]*model.ReviewerRun, error) {
	rows, e := d.db.Query("SELECT "+runCols+" FROM reviewer_runs WHERE "+cond+" ORDER BY started_at ASC", arg)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []*model.ReviewerRun
	for rows.Next() {
		r, e2 := scanRun(rows)
		if e2 != nil {
			return nil, e2
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ClearByWorker 清空某员工的全部评审跑次（级联删决策由上层 service 负责）。
func (d *sqliteReviewerRunDao) ClearByWorker(workerID string) error {
	_, e := d.db.Exec("DELETE FROM reviewer_runs WHERE worker_id=?", workerID)
	return e
}

// ClearBySession 清空某员工某会话下的全部评审跑次。
func (d *sqliteReviewerRunDao) ClearBySession(workerID, sessionID string) error {
	_, e := d.db.Exec("DELETE FROM reviewer_runs WHERE worker_id=? AND session_id=?", workerID, sessionID)
	return e
}

func scanRun(rows *sql.Rows) (*model.ReviewerRun, error) {
	r := &model.ReviewerRun{}
	if e := rows.Scan(&r.ID, &r.WorkerID, &r.ReviewerID, &r.SessionID, &r.TaskID, &r.CycleID,
		&r.Round, &r.Status, &r.StartedAt, &r.EndedAt, &r.ModelConfigJSON, &r.ToolSpecsJSON, &r.TokenUsageJSON, &r.RequestURL); e != nil {
		return nil, e
	}
	return r, nil
}

// ---------------- ReviewerMessageDao：独立对话流 ----------------

// ReviewerMessageDao 评审员跑次内的对话消息（不混入 worker message 表）。
type ReviewerMessageDao interface {
	Append(m *model.ReviewerMessage) error
	ListByRun(runID string) ([]*model.ReviewerMessage, error)
}

type sqliteReviewerMessageDao struct{ db *sql.DB }

var _ ReviewerMessageDao = (*sqliteReviewerMessageDao)(nil)

const msgCols = "id,run_id,reviewer_id,role,content,reasoning,tool_calls,seq,created_at"

func (d *sqliteReviewerMessageDao) Append(m *model.ReviewerMessage) error {
	if m.ID == "" {
		m.ID = common.IDOf("rm")
	}
	if m.CreatedAt == 0 {
		m.CreatedAt = time.Now().UnixMilli()
	}
	if m.ToolCalls == "" {
		m.ToolCalls = "[]"
	}
	_, e := d.db.Exec(
		"INSERT INTO reviewer_messages(id,run_id,reviewer_id,role,content,reasoning,tool_calls,seq,created_at) "+
			"VALUES(?,?,?,?,?,?,?,?,?)",
		m.ID, m.RunID, m.ReviewerID, m.Role, m.Content, m.Reasoning, m.ToolCalls, m.Seq, m.CreatedAt)
	return e
}

func (d *sqliteReviewerMessageDao) ListByRun(runID string) ([]*model.ReviewerMessage, error) {
	rows, e := d.db.Query("SELECT "+msgCols+" FROM reviewer_messages WHERE run_id=? ORDER BY seq ASC", runID)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []*model.ReviewerMessage
	for rows.Next() {
		m := &model.ReviewerMessage{}
		if e2 := rows.Scan(&m.ID, &m.RunID, &m.ReviewerID, &m.Role, &m.Content, &m.Reasoning,
			&m.ToolCalls, &m.Seq, &m.CreatedAt); e2 != nil {
			return nil, e2
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ---------------- ReviewerDecisionDao：最终决策 ----------------

// ReviewerDecisionDao 评审员每次跑次的最终决策（pass/fail/revise_request）。
type ReviewerDecisionDao interface {
	Create(d *model.ReviewerDecision) (*model.ReviewerDecision, error)
	FindByRun(runID string) (*model.ReviewerDecision, error)
	ListByWorker(workerID string) ([]*model.ReviewerDecision, error)
	// ClearByWorker 清空某员工的全部评审决策（历史面板一键清空）。
	ClearByWorker(workerID string) error
	// DeleteByRunIDs 删除指定跑次的决策。
	DeleteByRunIDs(runIDs []string) error
}

type sqliteReviewerDecisionDao struct{ db *sql.DB }

var _ ReviewerDecisionDao = (*sqliteReviewerDecisionDao)(nil)

const decisionCols = "id,run_id,reviewer_id,worker_id,cycle_id,task_id,decision,score,comments,evidence_json,created_at"

func (d *sqliteReviewerDecisionDao) Create(dec *model.ReviewerDecision) (*model.ReviewerDecision, error) {
	if dec.ID == "" {
		dec.ID = common.IDOf("rd")
	}
	if dec.CreatedAt == 0 {
		dec.CreatedAt = time.Now().UnixMilli()
	}
	if dec.EvidenceJSON == "" {
		dec.EvidenceJSON = "[]"
	}
	if _, e := d.db.Exec(
		"INSERT INTO reviewer_decisions(id,run_id,reviewer_id,worker_id,cycle_id,task_id,decision,score,comments,evidence_json,created_at) "+
			"VALUES(?,?,?,?,?,?,?,?,?,?,?)",
		dec.ID, dec.RunID, dec.ReviewerID, dec.WorkerID, dec.CycleID, dec.TaskID, dec.Decision,
		dec.Score, dec.Comments, dec.EvidenceJSON, dec.CreatedAt); e != nil {
		return nil, e
	}
	return dec, nil
}

func (d *sqliteReviewerDecisionDao) FindByRun(runID string) (*model.ReviewerDecision, error) {
	rows, e := d.db.Query("SELECT "+decisionCols+" FROM reviewer_decisions WHERE run_id=?", runID)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	if rows.Next() {
		return scanDecision(rows)
	}
	return nil, nil
}

func (d *sqliteReviewerDecisionDao) ListByWorker(workerID string) ([]*model.ReviewerDecision, error) {
	rows, e := d.db.Query("SELECT "+decisionCols+" FROM reviewer_decisions WHERE worker_id=? ORDER BY created_at ASC", workerID)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []*model.ReviewerDecision
	for rows.Next() {
		dec, e2 := scanDecision(rows)
		if e2 != nil {
			return nil, e2
		}
		out = append(out, dec)
	}
	return out, rows.Err()
}

func scanDecision(rows *sql.Rows) (*model.ReviewerDecision, error) {
	dec := &model.ReviewerDecision{}
	if e := rows.Scan(&dec.ID, &dec.RunID, &dec.ReviewerID, &dec.WorkerID, &dec.CycleID, &dec.TaskID,
		&dec.Decision, &dec.Score, &dec.Comments, &dec.EvidenceJSON, &dec.CreatedAt); e != nil {
		return nil, e
	}
	return dec, nil
}

// ClearByWorker 清空某员工的全部评审决策。
func (d *sqliteReviewerDecisionDao) ClearByWorker(workerID string) error {
	_, e := d.db.Exec("DELETE FROM reviewer_decisions WHERE worker_id=?", workerID)
	return e
}

// DeleteByRunIDs 删除指定跑次的决策。
func (d *sqliteReviewerDecisionDao) DeleteByRunIDs(runIDs []string) error {
	if len(runIDs) == 0 {
		return nil
	}
	placeholders := make([]string, len(runIDs))
	args := make([]interface{}, len(runIDs))
	for i, id := range runIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	_, e := d.db.Exec("DELETE FROM reviewer_decisions WHERE run_id IN ("+strings.Join(placeholders, ",")+")", args...)
	return e
}
