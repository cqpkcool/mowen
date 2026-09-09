package impl

import (
	"database/sql"
	"strconv"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

const teamRunCols = "id,team_id,session_id,manager_worker_id,user_text,status,summary,error,created_at,updated_at"

const teamRunItemCols = "id,run_id,worker_id,seq,title,instruction,output,status,error,started_at,finished_at"

// OrchestrationDao 持久化层实现：team_runs / team_run_items 表（团队编排派发记录）。
type OrchestrationDao struct {
	ds *DataStore
}

var _ services.IOrchestrationDao = (*OrchestrationDao)(nil)

// NewOrchestrationDao 构造。
func NewOrchestrationDao(ds *DataStore) *OrchestrationDao { return &OrchestrationDao{ds: ds} }

// log 本 DAO 的日志前缀。
func (d *OrchestrationDao) log() *common.Log { return common.LogOf("OrchestrationDao") }

// ------------------------------------------------------------------ runs

// CreateRun 插入一条运行记录，补齐 id 与时间戳。
func (d *OrchestrationDao) CreateRun(r *services.TeamRun) (*services.TeamRun, error) {
	now := time.Now().UnixMilli()
	if r.ID == "" {
		r.ID = common.IDWorker()
	}
	r.CreatedAt = now
	r.UpdatedAt = now
	err := d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec(
			"INSERT INTO team_runs("+teamRunCols+") VALUES(?,?,?,?,?,?,?,?,?,?)",
			r.ID, r.TeamID, r.SessionID, r.ManagerWorkerID, r.UserText, r.Status,
			r.Summary, r.Error, r.CreatedAt, r.UpdatedAt)
		return e
	})
	if err != nil {
		return nil, err
	}
	return r, nil
}

// UpdateRun 更新运行状态 / 汇总 / 错误与 updated_at。
func (d *OrchestrationDao) UpdateRun(r *services.TeamRun) error {
	r.UpdatedAt = time.Now().UnixMilli()
	return d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec(
			"UPDATE team_runs SET session_id=?,manager_worker_id=?,status=?,summary=?,error=?,updated_at=? WHERE id=?",
			r.SessionID, r.ManagerWorkerID, r.Status, r.Summary, r.Error, r.UpdatedAt, r.ID)
		return e
	})
}

// FindRun 不存在返回 nil。
func (d *OrchestrationDao) FindRun(id string) *services.TeamRun {
	if id == "" {
		return nil
	}
	var out *services.TeamRun
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query("SELECT "+teamRunCols+" FROM team_runs WHERE id=?", id)
		if e != nil {
			return e
		}
		defer rows.Close()
		if rows.Next() {
			r, e2 := mapTeamRun(rows)
			if e2 != nil {
				return e2
			}
			out = r
		}
		return rows.Err()
	})
	if err != nil {
		d.log().Warnf("查询团队运行失败: %v", err)
		return nil
	}
	return out
}

// ListRuns 列出团队最近的运行（created_at 倒序）。limit<=0 时不限制。
func (d *OrchestrationDao) ListRuns(teamID string, limit int) []*services.TeamRun {
	var out []*services.TeamRun
	q := "SELECT " + teamRunCols + " FROM team_runs WHERE team_id=? ORDER BY created_at DESC"
	if limit > 0 {
		q += " LIMIT " + strconv.Itoa(limit)
	}
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(q, teamID)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			r, e2 := mapTeamRun(rows)
			if e2 != nil {
				return e2
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		d.log().Warnf("列出团队运行失败: %v", err)
		return nil
	}
	return out
}

// DeleteRun 删除运行（team_run_items 经 FK CASCADE 级联清理）。
func (d *OrchestrationDao) DeleteRun(id string) error {
	return d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec("DELETE FROM team_runs WHERE id=?", id)
		return e
	})
}

// ------------------------------------------------------------------ items

// CreateItem 插入一条派发项，补齐 id。
func (d *OrchestrationDao) CreateItem(it *services.TeamRunItem) (*services.TeamRunItem, error) {
	if it.ID == "" {
		it.ID = common.IDWorker()
	}
	err := d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec(
			"INSERT INTO team_run_items("+teamRunItemCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?)",
			it.ID, it.RunID, it.WorkerID, it.Seq, it.Title, it.Instruction, it.Output,
			it.Status, it.Error, it.StartedAt, it.FinishedAt)
		return e
	})
	if err != nil {
		return nil, err
	}
	return it, nil
}

// UpdateItem 更新派发项的产出 / 状态 / 错误与时间。
func (d *OrchestrationDao) UpdateItem(it *services.TeamRunItem) error {
	return d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec(
			"UPDATE team_run_items SET title=?,instruction=?,output=?,status=?,error=?,started_at=?,finished_at=? WHERE id=?",
			it.Title, it.Instruction, it.Output, it.Status, it.Error, it.StartedAt, it.FinishedAt, it.ID)
		return e
	})
}

// ListItems 列出一次运行的全部派发项（按 seq 升序）。
func (d *OrchestrationDao) ListItems(runID string) []*services.TeamRunItem {
	return d.queryItems("SELECT "+teamRunItemCols+" FROM team_run_items WHERE run_id=? ORDER BY seq ASC", runID)
}

// CountItems 一次运行的派发项数量。
func (d *OrchestrationDao) CountItems(runID string) int {
	var n int
	_ = d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow("SELECT COUNT(*) FROM team_run_items WHERE run_id=?", runID).Scan(&n)
	})
	return n
}

// ListItemsByWorker 某 worker 参与过的全部派发项（worker 删除前的 RESTRICT 预检用）。
func (d *OrchestrationDao) ListItemsByWorker(workerID string) []*services.TeamRunItem {
	return d.queryItems("SELECT "+teamRunItemCols+" FROM team_run_items WHERE worker_id=?", workerID)
}

func (d *OrchestrationDao) queryItems(query string, args ...any) []*services.TeamRunItem {
	var out []*services.TeamRunItem
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(query, args...)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			it, e2 := mapTeamRunItem(rows)
			if e2 != nil {
				return e2
			}
			out = append(out, it)
		}
		return rows.Err()
	})
	if err != nil {
		d.log().Warnf("查询派发项失败: %v", err)
		return nil
	}
	return out
}

func mapTeamRun(rows *sql.Rows) (*services.TeamRun, error) {
	var r services.TeamRun
	var sessionID, managerID, summary, runErr sql.NullString
	err := rows.Scan(&r.ID, &r.TeamID, &sessionID, &managerID, &r.UserText, &r.Status,
		&summary, &runErr, &r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		return nil, err
	}
	r.SessionID = sessionID.String
	r.ManagerWorkerID = managerID.String
	r.Summary = summary.String
	r.Error = runErr.String
	return &r, nil
}

func mapTeamRunItem(rows *sql.Rows) (*services.TeamRunItem, error) {
	var it services.TeamRunItem
	var title, output, itemErr sql.NullString
	var startedAt, finishedAt sql.NullInt64
	err := rows.Scan(&it.ID, &it.RunID, &it.WorkerID, &it.Seq, &title, &it.Instruction,
		&output, &it.Status, &itemErr, &startedAt, &finishedAt)
	if err != nil {
		return nil, err
	}
	it.Title = title.String
	it.Output = output.String
	it.Error = itemErr.String
	it.StartedAt = startedAt.Int64
	it.FinishedAt = finishedAt.Int64
	return &it, nil
}
