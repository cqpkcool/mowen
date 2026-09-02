package impl

import (
	"database/sql"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

const sessionCols = "id,worker_id,title,mode,status,message_count,created_at,updated_at"

// WorkerSessionDao 持久化层实现：worker_sessions 表。
//
// 删除一律走软删（status='deleted'）。硬删会把父行抹掉，而对话线程可能正在异步 appendMessage，
// 从而触发 FOREIGN KEY constraint failed；保留父行即可让在途写入安全落地，随后被列表查询过滤掉。
type WorkerSessionDao struct {
	ds *DataStore
}

var _ services.IWorkerSessionDao = (*WorkerSessionDao)(nil)

// NewWorkerSessionDao 构造。
func NewWorkerSessionDao(ds *DataStore) *WorkerSessionDao { return &WorkerSessionDao{ds: ds} }

// Insert 插入。
func (d *WorkerSessionDao) Insert(s *services.WorkerSession) *services.WorkerSession {
	now := time.Now().UnixMilli()
	if s.ID == "" {
		s.ID = common.IDSession()
	}
	if s.CreatedAt == 0 {
		s.CreatedAt = now
	}
	s.UpdatedAt = now
	_ = d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec(
			"INSERT INTO worker_sessions("+sessionCols+") VALUES(?,?,?,?,?,?,?,?)",
			s.ID, s.WorkerID, s.Title, s.Mode, s.Status, s.MessageCount, s.CreatedAt, s.UpdatedAt)
		return e
	})
	return s
}

// FindByID 不存在返回 nil；已软删的会话仍可被查到（供在途落库使用）。
func (d *WorkerSessionDao) FindByID(id string) (*services.WorkerSession, error) {
	if id == "" {
		return nil, nil
	}
	var out *services.WorkerSession
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query("SELECT "+sessionCols+" FROM worker_sessions WHERE id=?", id)
		if e != nil {
			return e
		}
		defer rows.Close()
		if rows.Next() {
			s, e2 := mapSession(rows)
			if e2 != nil {
				return e2
			}
			out = s
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListByWorker 有效会话列表（已过滤软删），按 updated_at 倒序。
func (d *WorkerSessionDao) ListByWorker(workerID string) ([]*services.WorkerSession, error) {
	var out []*services.WorkerSession
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(
			"SELECT "+sessionCols+" FROM worker_sessions WHERE worker_id=? AND status<>? "+
				"ORDER BY updated_at DESC", workerID, services.SessionStatusDeleted)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			s, e2 := mapSession(rows)
			if e2 != nil {
				return e2
			}
			out = append(out, s)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// CountByWorker 有效会话数量（已过滤软删）。
func (d *WorkerSessionDao) CountByWorker(workerID string) int {
	var n int
	_ = d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow(
			"SELECT COUNT(*) FROM worker_sessions WHERE worker_id=? AND status<>?",
			workerID, services.SessionStatusDeleted).Scan(&n)
	})
	return n
}

// Ensure 幂等确保会话存在（用于默认会话惰性创建）；已存在则原样返回。
func (d *WorkerSessionDao) Ensure(sessionID, workerID, title, mode string) (*services.WorkerSession, error) {
	exist, err := d.FindByID(sessionID)
	if err != nil {
		return nil, err
	}
	if exist != nil {
		// 曾被软删的默认会话需复活，否则 worker 会永久失去默认会话
		if exist.Deleted() {
			err = d.ds.Exec(func(db *sql.DB) error {
				_, e := db.Exec("UPDATE worker_sessions SET status=?, updated_at=? WHERE id=?",
					services.SessionStatusActive, time.Now().UnixMilli(), sessionID)
				return e
			})
			if err != nil {
				return nil, err
			}
			exist.Status = services.SessionStatusActive
		}
		return exist, nil
	}
	s := &services.WorkerSession{
		ID:       sessionID,
		WorkerID: workerID,
		Title:    orEmpty(title),
		Mode:     orEmptyDefault(mode, "assistant"),
		Status:   services.SessionStatusActive,
	}
	return d.Insert(s), nil
}

// Rename 重命名会话。
func (d *WorkerSessionDao) Rename(sessionID, title string) error {
	var affected int64
	err := d.ds.Exec(func(db *sql.DB) error {
		res, e := db.Exec("UPDATE worker_sessions SET title=?, updated_at=? WHERE id=?",
			orEmpty(title), time.Now().UnixMilli(), sessionID)
		if e != nil {
			return e
		}
		affected, _ = res.RowsAffected()
		return nil
	})
	if err != nil {
		return err
	}
	if affected == 0 {
		return common.ErrNotFound("会话不存在: " + sessionID)
	}
	return nil
}

// Delete 软删除：二次删除返回 NOT_FOUND。
func (d *WorkerSessionDao) Delete(sessionID string) error {
	s, err := d.FindByID(sessionID)
	if err != nil {
		return err
	}
	if s == nil || s.Deleted() {
		return common.ErrNotFound("会话不存在: " + sessionID)
	}
	return d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec("UPDATE worker_sessions SET status=?, updated_at=? WHERE id=?",
			services.SessionStatusDeleted, time.Now().UnixMilli(), sessionID)
		return e
	})
}

// Touch 触碰 updated_at 并同步 message_count。
func (d *WorkerSessionDao) Touch(sessionID string, messageCount int) error {
	return d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec("UPDATE worker_sessions SET message_count=?, updated_at=? WHERE id=?",
			maxInt(0, messageCount), time.Now().UnixMilli(), sessionID)
		return e
	})
}

func orEmpty(s string) string {
	if s == "" {
		return ""
	}
	return s
}

func orEmptyDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
