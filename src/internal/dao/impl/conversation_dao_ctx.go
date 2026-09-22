package impl

import (
	"database/sql"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// ReplaceTodos 整表替换某会话的任务清单（todo_write 语义是「提交完整清单」）。
func (d *ConversationDao) ReplaceTodos(sessionID string, todos []*services.TodoRow) {
	if !d.sessionExists(sessionID) {
		d.log.Warn("跳过 todos 落库：会话父行不存在 sessionId=" + sessionID)
		return
	}
	now := time.Now().UnixMilli()
	_ = d.ds.Exec(func(db *sql.DB) error {
		if _, e := db.Exec("DELETE FROM todos WHERE session_id=?", sessionID); e != nil {
			return e
		}
		if len(todos) == 0 {
			return nil
		}
		stmt, e := db.Prepare(
			"INSERT INTO todos(id,session_id,title,description,status,active_form,metadata_json,seq," +
				"created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)")
		if e != nil {
			return e
		}
		defer stmt.Close()
		seq := 0
		for _, t := range todos {
			seq++
			id := t.ID
			if id == "" {
				id = common.IDOf("td")
			}
			status := t.Status
			if status == "" {
				status = services.TodoPending
			}
			metadata := t.Metadata
			if metadata == "" {
				metadata = "{}"
			}
			tSeq := t.Seq
			if tSeq <= 0 {
				tSeq = seq
			}
			tCreated := t.CreatedAt
			if tCreated <= 0 {
				tCreated = now
			}
			if _, e2 := stmt.Exec(id, sessionID, t.Title, t.Description, status, t.ActiveForm,
				metadata, tSeq, tCreated, now); e2 != nil {
				return e2
			}
		}
		return nil
	})
}

// ListTodos 列出某会话全部 todo（按 seq 升序）。
func (d *ConversationDao) ListTodos(sessionID string) ([]*services.TodoRow, error) {
	var out []*services.TodoRow
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(
			"SELECT id,session_id,title,description,status,active_form,metadata_json,seq,created_at,updated_at "+
				"FROM todos WHERE session_id=? ORDER BY seq ASC", sessionID)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			t, e2 := mapTodo(rows)
			if e2 != nil {
				return e2
			}
			out = append(out, t)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// LatestRoundTokens 取会话最近一次模型调用上报的 token 用量 JSON（round_traces.returned_tokens），
// 无记录返回空串。逐轮追踪始终落库，因此不需要额外的采样表即可拿到与 provider 计费一致的 promptTokens。
func (d *ConversationDao) LatestRoundTokens(sessionID string) string {
	var raw string
	_ = d.ds.Exec(func(db *sql.DB) error {
		_ = db.QueryRow(
			"SELECT returned_tokens FROM round_traces WHERE session_id=? ORDER BY seq DESC LIMIT 1",
			sessionID).Scan(&raw)
		return nil
	})
	return raw
}

// UpsertCompression 写入/更新会话级上下文压缩快照。会话父行不存在时静默跳过（对话主链路健壮性优先）。
func (d *ConversationDao) UpsertCompression(c *services.ContextCompression) {
	if c == nil || c.SessionID == "" {
		return
	}
	if !d.sessionExists(c.SessionID) {
		d.log.Warn("跳过 compression_snapshots 落库：会话父行不存在 sessionId=" + c.SessionID)
		return
	}
	if c.LastAt == 0 {
		c.LastAt = time.Now().UnixMilli()
	}
	_ = d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec(
			"INSERT INTO compression_snapshots(session_id,compressed,count,last_dropped,last_shrunk,"+
				"last_compacted,last_estimated_chars,last_budget_chars,last_compressed_at) "+
				"VALUES(?,?,?,?,?,?,?,?,?) "+
				"ON CONFLICT(session_id) DO UPDATE SET "+
				"compressed=excluded.compressed,count=excluded.count,last_dropped=excluded.last_dropped,"+
				"last_shrunk=excluded.last_shrunk,last_compacted=excluded.last_compacted,"+
				"last_estimated_chars=excluded.last_estimated_chars,last_budget_chars=excluded.last_budget_chars,"+
				"last_compressed_at=excluded.last_compressed_at",
			c.SessionID, boolToInt(c.Compressed), c.Count, c.LastDropped, c.LastShrunk,
			c.LastCompacted, c.LastEstimatedChars, c.LastBudgetChars, c.LastAt)
		return e
	})
}

// GetCompression 读取会话级上下文压缩快照，无记录时返回 nil。
func (d *ConversationDao) GetCompression(sessionID string) *services.ContextCompression {
	if sessionID == "" {
		return nil
	}
	var c services.ContextCompression
	c.SessionID = sessionID
	found := false
	_ = d.ds.Exec(func(db *sql.DB) error {
		e := db.QueryRow(
			"SELECT compressed,count,last_dropped,last_shrunk,last_compacted,"+
				"last_estimated_chars,last_budget_chars,last_compressed_at FROM compression_snapshots WHERE session_id=?",
			sessionID).Scan(&c.Compressed, &c.Count, &c.LastDropped, &c.LastShrunk,
			&c.LastCompacted, &c.LastEstimatedChars, &c.LastBudgetChars, &c.LastAt)
		if e == nil {
			found = true
		}
		return nil
	})
	if !found {
		return nil
	}
	return &c
}
