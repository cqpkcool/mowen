package impl

import (
	"database/sql"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

const workersCols = "id,name,role,system_prompt,enabled,model_config,config_dir,working_dir,mode," +
	"memory_config,default_session_id,config,user_memory,client_config,created_at,updated_at"

// WorkersDao 持久化层实现：workers 表。
type WorkersDao struct {
	ds *DataStore
}

var _ services.IWorkersDao = (*WorkersDao)(nil)

// NewWorkersDao 构造。
func NewWorkersDao(ds *DataStore) *WorkersDao { return &WorkersDao{ds: ds} }

// Create 插入；name 重复时返回 DUPLICATE_NAME。
func (d *WorkersDao) Create(w *services.Worker) (*services.Worker, error) {
	now := time.Now().UnixMilli()
	if w.ID == "" {
		w.ID = common.IDWorker()
	}
	w.CreatedAt = now
	w.UpdatedAt = now
	w.Normalize()
	err := d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec(
			"INSERT INTO workers("+workersCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			w.ID, w.Name, w.Role, w.SystemPrompt, boolToInt(w.Enabled), w.ModelConfig,
			w.ConfigDir, w.WorkingDir, w.Mode, w.MemoryConfig, w.DefaultSessionID, w.Config,
			w.UserMemory, w.ClientConfig, w.CreatedAt, w.UpdatedAt)
		return e
	})
	if err != nil {
		return nil, err
	}
	return w, nil
}

// FindByID 不存在返回 nil。
func (d *WorkersDao) FindByID(id string) (*services.Worker, error) {
	if id == "" {
		return nil, nil
	}
	return d.queryOne("SELECT "+workersCols+" FROM workers WHERE id=?", id)
}

// FindByName 不存在返回 nil。
func (d *WorkersDao) FindByName(name string) (*services.Worker, error) {
	if name == "" {
		return nil, nil
	}
	return d.queryOne("SELECT "+workersCols+" FROM workers WHERE name=?", name)
}

func (d *WorkersDao) queryOne(query string, args ...any) (*services.Worker, error) {
	var out *services.Worker
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(query, args...)
		if e != nil {
			return e
		}
		defer rows.Close()
		if rows.Next() {
			w, e2 := mapWorker(rows)
			if e2 != nil {
				return e2
			}
			out = w
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// List 列出全部 worker（按 created_at 倒序）。
func (d *WorkersDao) List() ([]*services.Worker, error) {
	var out []*services.Worker
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query("SELECT " + workersCols + " FROM workers ORDER BY created_at DESC")
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			w, e2 := mapWorker(rows)
			if e2 != nil {
				return e2
			}
			out = append(out, w)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Update 全量更新（除 id / created_at）；name 重复时返回 DUPLICATE_NAME；不存在返回 NOT_FOUND。
func (d *WorkersDao) Update(w *services.Worker) (*services.Worker, error) {
	w.UpdatedAt = time.Now().UnixMilli()
	w.Normalize()
	var affected int64
	err := d.ds.Exec(func(db *sql.DB) error {
		res, e := db.Exec(
			"UPDATE workers SET name=?,role=?,system_prompt=?,enabled=?,model_config=?,"+
				"config_dir=?,working_dir=?,mode=?,memory_config=?,default_session_id=?,config=?,user_memory=?,client_config=?,updated_at=? "+
				"WHERE id=?",
			w.Name, w.Role, w.SystemPrompt, boolToInt(w.Enabled), w.ModelConfig,
			w.ConfigDir, w.WorkingDir, w.Mode, w.MemoryConfig, w.DefaultSessionID, w.Config,
			w.UserMemory, w.ClientConfig, w.UpdatedAt, w.ID)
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
		return nil, common.ErrNotFound("worker 不存在: " + w.ID)
	}
	return w, nil
}

// Delete 物理删除；仍被外键引用时返回 WORKER_IN_USE；不存在返回 NOT_FOUND。
func (d *WorkersDao) Delete(id string) error {
	var affected int64
	err := d.ds.Exec(func(db *sql.DB) error {
		res, e := db.Exec("DELETE FROM workers WHERE id=?", id)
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
		return common.ErrNotFound("worker 不存在: " + id)
	}
	return nil
}

// Toggle 切换启停，返回切换后的值。
func (d *WorkersDao) Toggle(id string) (bool, error) {
	w, err := d.FindByID(id)
	if err != nil {
		return false, err
	}
	if w == nil {
		return false, common.ErrNotFound("worker 不存在: " + id)
	}
	target := !w.Enabled
	err = d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec("UPDATE workers SET enabled=?, updated_at=? WHERE id=?",
			boolToInt(target), time.Now().UnixMilli(), id)
		return e
	})
	if err != nil {
		return false, err
	}
	return target, nil
}

// UpdateDefaultSession 回写默认会话 id（首次对话惰性生成）。
func (d *WorkersDao) UpdateDefaultSession(workerID, sessionID string) error {
	return d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec("UPDATE workers SET default_session_id=?, updated_at=? WHERE id=?",
			sessionID, time.Now().UnixMilli(), workerID)
		return e
	})
}

// boolToInt SQLite 布尔存储。
func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
