package impl

import (
	"database/sql"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// ---------------- studio_review_cycles（已无 studios 表，周期直接按 worker_id 归属） ----------------

const cyclesCols = "id,task_id,session_id,worker_id,cycle_no,status,round,reviewer_idx,reviewer_round,created_at,finished_at,updated_at"

// ReviewCycleDao 持久化层实现：studio_review_cycles 表。
type ReviewCycleDao struct{ ds *DataStore }

var _ services.IReviewCycleDao = (*ReviewCycleDao)(nil)

// NewReviewCycleDao 构造。
func NewReviewCycleDao(ds *DataStore) *ReviewCycleDao { return &ReviewCycleDao{ds: ds} }

// Create 插入。
func (d *ReviewCycleDao) Create(c *services.ReviewCycle) (*services.ReviewCycle, error) {
	now := time.Now().UnixMilli()
	if c.ID == "" {
		c.ID = common.IDWorker()
	}
	c.CreatedAt = now
	c.UpdatedAt = now
	if c.Status == "" {
		c.Status = "reviewing"
	}
	err := d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec("INSERT INTO studio_review_cycles("+cyclesCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?)",
			c.ID, c.TaskID, c.SessionID, c.WorkerID, c.CycleNo, c.Status, c.Round,
			c.ReviewerIdx, c.ReviewerRound, c.CreatedAt, c.FinishedAt, c.UpdatedAt)
		return e
	})
	if err != nil {
		return nil, err
	}
	return c, nil
}

// FindByID 不存在返回 nil。
func (d *ReviewCycleDao) FindByID(id string) (*services.ReviewCycle, error) {
	if id == "" {
		return nil, nil
	}
	return d.queryOne("SELECT " + cyclesCols + " FROM studio_review_cycles WHERE id=?", id)
}

// FindByTask 幂等：同一 task 已存在周期则返回最新一条（避免重复评审）。
func (d *ReviewCycleDao) FindByTask(taskID string) (*services.ReviewCycle, error) {
	if taskID == "" {
		return nil, nil
	}
	return d.queryOne(
		"SELECT "+cyclesCols+" FROM studio_review_cycles WHERE task_id=? ORDER BY created_at DESC LIMIT 1", taskID)
}

// Update 全量更新。
func (d *ReviewCycleDao) Update(c *services.ReviewCycle) (*services.ReviewCycle, error) {
	var affected int64
	err := d.ds.Exec(func(db *sql.DB) error {
		res, e := db.Exec(
			"UPDATE studio_review_cycles SET task_id=?,session_id=?,worker_id=?,cycle_no=?,status=?,round=?,reviewer_idx=?,reviewer_round=?,finished_at=? WHERE id=?",
			c.TaskID, c.SessionID, c.WorkerID, c.CycleNo, c.Status, c.Round,
			c.ReviewerIdx, c.ReviewerRound, c.FinishedAt, c.ID)
		if e != nil {
			return e
		}
		affected, _ = res.RowsAffected()
		return nil
	})
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		return nil, common.ErrNotFound("review cycle 不存在: " + c.ID)
	}
	return c, nil
}

// UpdateStatus 更新状态与结束时间；同时把 updated_at 写为同一时间戳（最后活动时间，供启动扫描滞留周期）。
func (d *ReviewCycleDao) UpdateStatus(id, status string, finishedAt int64) error {
	return d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec("UPDATE studio_review_cycles SET status=?,finished_at=?,updated_at=? WHERE id=?",
			status, finishedAt, finishedAt, id)
		return e
	})
}

// UpdateStage 持久化串行阶段式进度（P1-5，R-7）：当前评审员下标 + 其内部已审轮次。
func (d *ReviewCycleDao) UpdateStage(id string, reviewerIdx, reviewerRound int) error {
	return d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec("UPDATE studio_review_cycles SET reviewer_idx=?,reviewer_round=? WHERE id=?",
			reviewerIdx, reviewerRound, id)
		return e
	})
}

// ListStale 列出最后活动时间（updated_at）早于 cutoffMs 且处于给定状态之一的滞留周期（P1-5 启动扫描用）。
func (d *ReviewCycleDao) ListStale(cutoffMs int64, statuses ...string) ([]*services.ReviewCycle, error) {
	if len(statuses) == 0 {
		return nil, nil
	}
	ph := strings.Repeat("?,", len(statuses))
	ph = ph[:len(ph)-1] // 去掉末尾逗号
	query := "SELECT " + cyclesCols + " FROM studio_review_cycles WHERE status IN (" + ph + ") AND updated_at < ?"
	args := make([]any, 0, len(statuses)+1)
	for _, st := range statuses {
		args = append(args, st)
	}
	args = append(args, cutoffMs)
	var out []*services.ReviewCycle
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(query, args...)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			c, e2 := mapReviewCycle(rows)
			if e2 != nil {
				return e2
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListByWorker 列出某员工全部周期（按 created_at 倒序）。
func (d *ReviewCycleDao) ListByWorker(workerID string) ([]*services.ReviewCycle, error) {
	var out []*services.ReviewCycle
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query("SELECT "+cyclesCols+" FROM studio_review_cycles WHERE worker_id=? ORDER BY created_at DESC", workerID)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			c, e2 := mapReviewCycle(rows)
			if e2 != nil {
				return e2
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// HasActiveCycle 该员工是否有进行中的评审周期（reviewing/revising 视为活跃）。
// 单聚合 COUNT 查询；status 终态集合固定，IN 列表安全。
func (d *ReviewCycleDao) HasActiveCycle(workerID string) (bool, error) {
	var n int
	err := d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow(
			"SELECT COUNT(1) FROM studio_review_cycles WHERE worker_id=? AND status IN ('reviewing','revising')",
			workerID).Scan(&n)
	})
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// DeleteByID 级联删除：先删裁决与产物，再删周期本身。
func (d *ReviewCycleDao) DeleteByID(id string) error {
	return d.ds.Exec(func(db *sql.DB) error {
		if _, e := db.Exec("DELETE FROM studio_review_verdicts WHERE cycle_id=?", id); e != nil {
			return e
		}
		if _, e := db.Exec("DELETE FROM studio_review_artifacts WHERE cycle_id=?", id); e != nil {
			return e
		}
		if _, e := db.Exec("DELETE FROM studio_review_cycles WHERE id=?", id); e != nil {
			return e
		}
		return nil
	})
}

// DeleteRound 精准删某 round 的裁决（不影响同 cycle 其他 round）。
// 剩余裁决若为空，则级联删整 cycle；否则把 cycle.round 字段回退到 MAX(verdict.round)，
// 保证前端列表显示的「最新一轮」始终与残留 round 一致。
func (d *ReviewCycleDao) DeleteRound(id string, round int) error {
	if round <= 0 {
		return common.ErrBadRequest("round 必须 >= 1")
	}
	return d.ds.Exec(func(db *sql.DB) error {
		// 1) 删该 round 的全部裁决
		if _, e := db.Exec("DELETE FROM studio_review_verdicts WHERE cycle_id=? AND round=?", id, round); e != nil {
			return e
		}
		// 2) 查剩余 MAX(round)
		var maxRound sql.NullInt64
		if e := db.QueryRow("SELECT MAX(round) FROM studio_review_verdicts WHERE cycle_id=?", id).Scan(&maxRound); e != nil {
			return e
		}
		if !maxRound.Valid {
			// 3a) 无剩余裁决 → 级联删 cycle
			if _, e := db.Exec("DELETE FROM studio_review_artifacts WHERE cycle_id=?", id); e != nil {
				return e
			}
			if _, e := db.Exec("DELETE FROM studio_review_cycles WHERE id=?", id); e != nil {
				return e
			}
			return nil
		}
		// 3b) 仍有裁决 → 把 cycle.round 回退到最大剩余轮
		if _, e := db.Exec("UPDATE studio_review_cycles SET round=? WHERE id=?", maxRound.Int64, id); e != nil {
			return e
		}
		return nil
	})
}

// DeleteByWorker 清空某员工的全部评审周期：先按 worker 关联删裁决/产物，再删周期本身。
func (d *ReviewCycleDao) DeleteByWorker(workerID string) error {
	return d.ds.Exec(func(db *sql.DB) error {
		if _, e := db.Exec(
			"DELETE FROM studio_review_verdicts WHERE cycle_id IN (SELECT id FROM studio_review_cycles WHERE worker_id=?)",
			workerID); e != nil {
			return e
		}
		if _, e := db.Exec(
			"DELETE FROM studio_review_artifacts WHERE cycle_id IN (SELECT id FROM studio_review_cycles WHERE worker_id=?)",
			workerID); e != nil {
			return e
		}
		if _, e := db.Exec("DELETE FROM studio_review_cycles WHERE worker_id=?", workerID); e != nil {
			return e
		}
		return nil
	})
}

func (d *ReviewCycleDao) queryOne(query string, args ...any) (*services.ReviewCycle, error) {
	var out *services.ReviewCycle
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(query, args...)
		if e != nil {
			return e
		}
		defer rows.Close()
		if rows.Next() {
			c, e2 := mapReviewCycle(rows)
			if e2 != nil {
				return e2
			}
			out = c
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ---------------- studio_review_verdicts ----------------

const verdictsCols = "id,cycle_id,persona_id,persona_name,verdict,findings_json,opinion_text,round,created_at"

// ReviewVerdictDao 持久化层实现：studio_review_verdicts 表。
type ReviewVerdictDao struct{ ds *DataStore }

var _ services.IReviewVerdictDao = (*ReviewVerdictDao)(nil)

// NewReviewVerdictDao 构造。
func NewReviewVerdictDao(ds *DataStore) *ReviewVerdictDao { return &ReviewVerdictDao{ds: ds} }

// Create 插入。
func (d *ReviewVerdictDao) Create(v *services.ReviewVerdict) (*services.ReviewVerdict, error) {
	now := time.Now().UnixMilli()
	if v.ID == "" {
		v.ID = common.IDWorker()
	}
	v.CreatedAt = now
	if v.FindingsJSON == "" {
		v.FindingsJSON = "[]"
	}
	err := d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec("INSERT INTO studio_review_verdicts("+verdictsCols+") VALUES(?,?,?,?,?,?,?,?,?)",
			v.ID, v.CycleID, v.PersonaID, v.PersonaName, v.Verdict, v.FindingsJSON, v.OpinionText, v.Round, v.CreatedAt)
		return e
	})
	if err != nil {
		return nil, err
	}
	return v, nil
}

// ListByCycle 列出某周期全部裁决（按 created_at 升序）。
func (d *ReviewVerdictDao) ListByCycle(cycleID string) ([]*services.ReviewVerdict, error) {
	var out []*services.ReviewVerdict
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query("SELECT "+verdictsCols+" FROM studio_review_verdicts WHERE cycle_id=? ORDER BY created_at ASC", cycleID)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			v, e2 := mapReviewVerdict(rows)
			if e2 != nil {
				return e2
			}
			out = append(out, v)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListByCycles 批量列出多个周期的裁决（按 created_at 升序），用于委员会面板一次性取数，避免逐周期 N+1 查询。
func (d *ReviewVerdictDao) ListByCycles(cycleIDs []string) ([]*services.ReviewVerdict, error) {
	if len(cycleIDs) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(cycleIDs))
	args := make([]interface{}, len(cycleIDs))
	for i, id := range cycleIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	out := make([]*services.ReviewVerdict, 0, len(cycleIDs))
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query("SELECT "+verdictsCols+" FROM studio_review_verdicts WHERE cycle_id IN ("+
			strings.Join(placeholders, ",")+") ORDER BY created_at ASC", args...)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			v, e2 := mapReviewVerdict(rows)
			if e2 != nil {
				return e2
			}
			out = append(out, v)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteByCycleAndRound 精准删除某 cycle 下一 round 的全部裁决（不影响其他 round 与 cycle 自身）。
// 用于与 IReviewCycleDao.DeleteRound 协同：先精准删 verdicts，再由 cycle 层判定是否回退 round 或级联删 cycle。
func (d *ReviewVerdictDao) DeleteByCycleAndRound(cycleID string, round int) error {
	if round <= 0 {
		return common.ErrBadRequest("round 必须 >= 1")
	}
	return d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec("DELETE FROM studio_review_verdicts WHERE cycle_id=? AND round=?", cycleID, round)
		return e
	})
}

// ---------------- studio_review_artifacts ----------------

const artifactsCols = "id,cycle_id,persona_id,artifact_path,change_kind,fingerprint,created_at"

// ReviewArtifactDao 持久化层实现：studio_review_artifacts 表。
type ReviewArtifactDao struct{ ds *DataStore }

var _ services.IReviewArtifactDao = (*ReviewArtifactDao)(nil)

// NewReviewArtifactDao 构造。
func NewReviewArtifactDao(ds *DataStore) *ReviewArtifactDao { return &ReviewArtifactDao{ds: ds} }

// Create 插入。
func (d *ReviewArtifactDao) Create(a *services.ReviewArtifact) (*services.ReviewArtifact, error) {
	now := time.Now().UnixMilli()
	if a.ID == "" {
		a.ID = common.IDWorker()
	}
	a.CreatedAt = now
	err := d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec("INSERT INTO studio_review_artifacts("+artifactsCols+") VALUES(?,?,?,?,?,?,?)",
			a.ID, a.CycleID, a.PersonaID, a.ArtifactPath, a.ChangeKind, a.Fingerprint, a.CreatedAt)
		return e
	})
	if err != nil {
		return nil, err
	}
	return a, nil
}

// ListByCycle 列出某周期全部产物快照（按 created_at 升序）。
func (d *ReviewArtifactDao) ListByCycle(cycleID string) ([]*services.ReviewArtifact, error) {
	var out []*services.ReviewArtifact
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query("SELECT "+artifactsCols+" FROM studio_review_artifacts WHERE cycle_id=? ORDER BY created_at ASC", cycleID)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			a, e2 := mapReviewArtifact(rows)
			if e2 != nil {
				return e2
			}
			out = append(out, a)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
