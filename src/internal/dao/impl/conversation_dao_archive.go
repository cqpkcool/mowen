package impl

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

const archiveCols = "id,session_id,seq,kind,tool_call_id,tool_name,args_brief,content,entities,is_error,size,created_at"

// AppendArchive 落一份工具输出原文**到无损副仓**（防失忆 C1）。
//
// 并发契约（与 AppendMessage 同源教训）：「父行校验 → 取 MAX(seq) → INSERT」必须在
// **同一次** ds.Exec 内完成。ds.mu 只保证单个 Exec 原子，三次独立 Exec 会因
// 「读-算-写」非原子而在并发下产出重复 seq（context_archives.seq 无唯一约束）。
//
// 失败语义（红线：fail-open）：父行不存在静默跳过；其余 DB 故障记 Error 并返回，
// 调用方（agent 主循环）不得因副仓写失败而中断工具执行。
func (d *ConversationDao) AppendArchive(r *services.ContextArchiveRow) {
	if r == nil || r.SessionID == "" {
		return
	}
	if r.ID == "" {
		r.ID = common.IDMessage()
	}
	if r.CreatedAt == 0 {
		r.CreatedAt = time.Now().UnixMilli()
	}
	kind := r.Kind
	if kind == "" {
		kind = services.ArchiveKindTool
	}
	err := d.ds.Exec(func(db *sql.DB) error {
		var exists int
		if err := db.QueryRow(
			"SELECT 1 FROM worker_sessions WHERE id=? LIMIT 1", r.SessionID).Scan(&exists); err != nil {
			if err == sql.ErrNoRows {
				return errSkipNoParent
			}
			return fmt.Errorf("校验会话父行失败: %w", err)
		}
		if r.Seq <= 0 {
			var mx int
			if err := db.QueryRow(
				"SELECT COALESCE(MAX(seq),0) FROM context_archives WHERE session_id=?", r.SessionID).Scan(&mx); err != nil {
				return fmt.Errorf("读取副仓最大 seq 失败: %w", err)
			}
			r.Seq = mx + 1
		}
		_, e := db.Exec(
			"INSERT INTO context_archives("+archiveCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?)",
			r.ID, r.SessionID, r.Seq, kind, orEmpty(r.ToolCallID), orEmpty(r.ToolName), orEmpty(r.ArgsBrief),
			r.Content, orEmpty(r.Entities), boolToInt(r.IsError), r.Size, r.CreatedAt)
		return e
	})
	switch {
	case err == nil:
		return
	case errors.Is(err, errSkipNoParent):
		d.log.Warn("跳过副仓落库：会话父行不存在 sessionId=" + r.SessionID)
	default:
		d.log.Error("副仓落库失败 sessionId=" + r.SessionID + " tool=" + r.ToolName + ": " + err.Error())
	}
}

// ListArchive 某会话的副仓条目（按 seq 升序）。limit<=0 表示不限。
// 注意：调用方（意向召回）应对结果规模负责——本方法不做隐式截断。
func (d *ConversationDao) ListArchive(sessionID string, limit int) ([]*services.ContextArchiveRow, error) {
	if sessionID == "" {
		return nil, nil
	}
	var out []*services.ContextArchiveRow
	err := d.ds.Exec(func(db *sql.DB) error {
		q := "SELECT " + archiveCols + " FROM context_archives WHERE session_id=? ORDER BY seq ASC"
		args := []any{sessionID}
		if limit > 0 {
			q += " LIMIT ?"
			args = append(args, limit)
		}
		rows, e := db.Query(q, args...)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var (
				r     services.ContextArchiveRow
				isErr int
			)
			if e2 := rows.Scan(&r.ID, &r.SessionID, &r.Seq, &r.Kind, &r.ToolCallID, &r.ToolName,
				&r.ArgsBrief, &r.Content, &r.Entities, &isErr, &r.Size, &r.CreatedAt); e2 != nil {
				return e2
			}
			r.IsError = isErr != 0
			out = append(out, &r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// MaxArchiveSeq 某会话副仓最大 seq，空会话返回 0。
func (d *ConversationDao) MaxArchiveSeq(sessionID string) int {
	if sessionID == "" {
		return 0
	}
	var n int
	_ = d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow(
			"SELECT COALESCE(MAX(seq),0) FROM context_archives WHERE session_id=?", sessionID).Scan(&n)
	})
	return n
}
