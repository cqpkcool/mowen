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

// Insert 插入并返回落库结果。
//
// 这一步是整条会话链上**唯一**能发现「父 workers 行不存在」的地方，所以它的错误必须上抛：
// 早期这里写的是 `_ = d.ds.Exec(...)`，于是外键失败被吞成成功，调用方拿到一个库里根本没有的
// 会话 id，随后每一条消息都在 AppendMessageTx 里命中 errSkipNoParent → 只记一条 Warn 就跳过
// ——「新建会话失败」一路翻译成「这个会话的消息不用存」。
func (d *WorkerSessionDao) Insert(s *services.WorkerSession) error {
	now := time.Now().UnixMilli()
	if s.ID == "" {
		s.ID = common.IDSession()
	}
	if s.CreatedAt == 0 {
		s.CreatedAt = now
	}
	s.UpdatedAt = now
	err := d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec(
			"INSERT INTO worker_sessions("+sessionCols+") VALUES(?,?,?,?,?,?,?,?)",
			s.ID, s.WorkerID, s.Title, s.Mode, s.Status, s.MessageCount, s.CreatedAt, s.UpdatedAt)
		return e
	})
	if err == nil {
		return nil
	}
	// worker_sessions 只有一个外键（worker_id → workers，见 schema-unified.sql），所以这里的
	// 约束失败只有一个含义：父行没了。translateErr 的通用口径是「资源仍被引用，无法删除」(409)，
	// 那是给 DELETE 用的 —— 拿它报「新建会话」会把病因说反，故在源头按本表的语义重翻。
	if common.ErrCode(err) == common.CodeWorkerInUse {
		return common.ErrNotFound("workers 行不存在: " + s.WorkerID)
	}
	return err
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
//
// 返回的 `*WorkerSession` 只有两种来源：查到的既有行，或确认已插入的新行。插入失败一律上抛错误，
// 否则调用方无法分辨「没插进去」与「插好了」。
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
	if e := d.Insert(s); e != nil {
		return nil, e
	}
	return s, nil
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
	return d.ds.Exec(func(db *sql.DB) error { return touchSessionOn(db, sessionID, messageCount) })
}

// touchSessionOn 在 x 上触碰会话行。x 可为 *sql.DB 或 *sql.Tx，理由同 appendMessageOn。
func touchSessionOn(x execer, sessionID string, messageCount int) error {
	_, e := x.Exec("UPDATE worker_sessions SET message_count=?, updated_at=? WHERE id=?",
		maxInt(0, messageCount), time.Now().UnixMilli(), sessionID)
	return e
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
