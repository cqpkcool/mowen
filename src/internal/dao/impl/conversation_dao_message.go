package impl

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// AppendMessage 追加一条模型上下文消息。
//
// 并发契约（重要）：「父行校验 → 取 MAX(seq) → INSERT」必须在**同一次** ds.Exec 内完成。
// 早期实现是三次独立 ds.Exec，而 ds.mu 只保证单个 Exec 原子、不覆盖「读-算-写」整体，
// 并发追加会算出相同 seq（messages.seq 无唯一约束）→ 静默产生乱序消息。
func (d *ConversationDao) AppendMessage(m *services.MessageRow) {
	if m.ID == "" {
		m.ID = common.IDMessage()
	}
	if m.CreatedAt == 0 {
		m.CreatedAt = time.Now().UnixMilli()
	}
	appendErr := d.ds.Exec(func(db *sql.DB) error {
		// 1. 父行存在性校验（软删保留父行，写入仍安全）
		var exists int
		if err := db.QueryRow(
			"SELECT 1 FROM worker_sessions WHERE id=? LIMIT 1", m.SessionID).Scan(&exists); err != nil {
			if err == sql.ErrNoRows {
				return errSkipNoParent
			}
			// 非「不存在」的 DB 故障不得被当成「父行不存在」——否则会静默丢弃消息
			return fmt.Errorf("校验会话父行失败: %w", err)
		}
		// 2. seq 分配（同一临界区内，杜绝并发重复 seq）
		if m.Seq <= 0 {
			var mx int
			if err := db.QueryRow(
				"SELECT COALESCE(MAX(seq),0) FROM messages WHERE session_id=?", m.SessionID).Scan(&mx); err != nil {
				return fmt.Errorf("读取最大 seq 失败: %w", err)
			}
			m.Seq = mx + 1
		}
		// 3. 插入
		src := m.Source
		if src == "" {
			src = "user" // 默认 user；评审反馈子任务的消息由调用方置 'reviewer'
		}
		// 角色名兜底（需求 8.2）：user 恒记「我」，reviewer 未给名时记「评审委员会」。
		name := m.SourceName
		if name == "" {
			if src == "reviewer" {
				name = "评审委员会"
			} else {
				name = "我"
			}
		}
		_, e := db.Exec(
			"INSERT INTO messages("+messageCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			m.ID, m.SessionID, orEmpty(m.TaskID), m.Role, src, name, m.Content, orEmpty(m.Images), orEmpty(m.Attachments), orEmpty(m.ToolCalls),
			orEmpty(m.ToolCallID), orEmpty(m.Name), orEmpty(m.Reasoning), orEmpty(m.Trace), orEmptyDefault(m.Files, "[]"), m.Tokens,
			boolToInt(m.InContext), m.Seq, m.CreatedAt)
		return e
	})
	switch {
	case appendErr == nil:
		return
	case errors.Is(appendErr, errSkipNoParent):
		d.log.Warn("跳过消息落库：会话父行不存在 sessionId=" + m.SessionID)
	default:
		d.log.Error("消息落库失败 sessionId=" + m.SessionID + " role=" + m.Role + ": " + appendErr.Error())
	}
}

// errSkipNoParent 内部哨兵：父行不存在，跳过本次写入（不是故障，不记 Error）。
var errSkipNoParent = errors.New("session parent row not found")

func (d *ConversationDao) queryMessages(query string, args ...any) ([]*services.MessageRow, error) {
	var out []*services.MessageRow
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(query, args...)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			msg, e2 := mapMessage(rows)
			if e2 != nil {
				return e2
			}
			out = append(out, msg)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListContext 模型上下文消息（in_context=1），按 seq 升序。
// limit<=0 返回全部（注入路径默认，保留 head-protect 所需最旧消息）；offset>=0 用于展示分页。
func (d *ConversationDao) ListContext(sessionID string, limit, offset int) ([]*services.MessageRow, error) {
	q := "SELECT " + messageCols + " FROM messages WHERE session_id=? AND in_context=1 ORDER BY seq ASC"
	args := []any{sessionID}
	if limit > 0 {
		q += " LIMIT ?"
		args = append(args, limit)
		if offset > 0 {
			q += " OFFSET ?"
			args = append(args, offset)
		}
	}
	return d.queryMessages(q, args...)
}

// ListHistory 全部消息（含 in_context=0），按 seq 升序。
// limit<=0 返回全部；offset>=0 用于展示分页。
func (d *ConversationDao) ListHistory(sessionID string, limit, offset int) ([]*services.MessageRow, error) {
	q := "SELECT " + messageCols + " FROM messages WHERE session_id=? ORDER BY seq ASC"
	args := []any{sessionID}
	if limit > 0 {
		q += " LIMIT ?"
		args = append(args, limit)
		if offset > 0 {
			q += " OFFSET ?"
			args = append(args, offset)
		}
	}
	return d.queryMessages(q, args...)
}

// CountBySession 某会话消息条数（SELECT COUNT(*)）。
func (d *ConversationDao) CountBySession(sessionID string) int {
	if sessionID == "" {
		return 0
	}
	var n int
	_ = d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow("SELECT COUNT(*) FROM messages WHERE session_id=?", sessionID).Scan(&n)
	})
	return n
}

// CountContext 某会话「进入模型上下文」的消息条数（in_context=1）。
// 仅 COUNT 不加载整表，供 ContextSize 拿条数时使用，避免为计数反序列化全部消息。
func (d *ConversationDao) CountContext(sessionID string) int {
	if sessionID == "" {
		return 0
	}
	var n int
	_ = d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow("SELECT COUNT(*) FROM messages WHERE session_id=? AND in_context=1", sessionID).Scan(&n)
	})
	return n
}

// ListByWorker 某 worker 全部会话的消息（跨会话历史）。
func (d *ConversationDao) ListByWorker(workerID string, limit int) ([]*services.MessageRow, error) {
	lim := limit
	if lim <= 0 {
		lim = 500
	}
	return d.queryMessages(
		"SELECT "+prefixCols("m", messageCols)+" FROM messages m "+
			"JOIN worker_sessions s ON s.id=m.session_id "+
			"WHERE s.worker_id=? AND s.status<>'deleted' "+
			"ORDER BY m.created_at ASC, m.seq ASC LIMIT ?", workerID, lim)
}

// SetMessageSource 更新单条消息的来源与角色名，用于把评审反馈子任务的用户消息标注为 reviewer（需求第八节 / 8.2）。
// sourceName 可为空（此时只更新 source，保留库中已有角色名）。
func (d *ConversationDao) SetMessageSource(id, source, sourceName string) {
	if id == "" || source == "" {
		return
	}
	_ = d.ds.Exec(func(db *sql.DB) error {
		if sourceName != "" {
			_, e := db.Exec("UPDATE messages SET source=?, source_name=? WHERE id=?", source, sourceName, id)
			return e
		}
		_, e := db.Exec("UPDATE messages SET source=? WHERE id=?", source, id)
		return e
	})
}

// ClearSession 清空某会话的全部子数据行，保留会话行本身。
//
// 注意历史缺陷：表清单里曾有 `call_trace`（该表已移除），DELETE 报 no such table 后直接 return，
// 导致其后的逐轮追踪 / 副仓永远清不掉，且外层 `_ =` 又把错误吞掉，问题完全不可见。
// 因此改为「逐表删除、记录错误、继续下一张」，单表失败不影响其余表清理。
func (d *ConversationDao) ClearSession(sessionID string) {
	_ = d.ds.Exec(func(db *sql.DB) error {
		for _, t := range []string{"messages", "chat_events", "todos", "round_traces", "context_archives"} {
			if _, e := db.Exec("DELETE FROM "+t+" WHERE session_id=?", sessionID); e != nil {
				convLog.Error("ClearSession 清理表失败 table=" + t + " session=" + sessionID + " err=" + e.Error())
			}
		}
		return nil
	})
}

// DeleteOldestMessages 删除某会话最旧的 N 条消息（按 seq 升序），返回实际删除条数。
func (d *ConversationDao) DeleteOldestMessages(sessionID string, count int) int {
	if count <= 0 {
		return 0
	}
	deleted := 0
	_ = d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(
			"SELECT id FROM messages WHERE session_id=? ORDER BY seq ASC LIMIT ?", sessionID, count)
		if e != nil {
			return e
		}
		var ids []string
		for rows.Next() {
			var id string
			if e2 := rows.Scan(&id); e2 != nil {
				_ = rows.Close()
				return e2
			}
			ids = append(ids, id)
		}
		_ = rows.Close()
		if len(ids) == 0 {
			return nil
		}
		for _, id := range ids {
			if res, e2 := db.Exec("DELETE FROM messages WHERE id=?", id); e2 == nil {
				if n, _ := res.RowsAffected(); n > 0 {
					deleted += int(n)
				}
			}
		}
		return nil
	})
	return deleted
}

// DeleteByTaskID 按 task_id 删除 messages 和 chat_events 中关联记录。
func (d *ConversationDao) DeleteByTaskID(taskID string) (int, int) {
	var mDel, cDel int
	if taskID == "" {
		return 0, 0
	}
	_ = d.ds.Exec(func(db *sql.DB) error {
		if res, e := db.Exec("DELETE FROM messages WHERE task_id=?", taskID); e == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				mDel = int(n)
			}
		}
		if res, e := db.Exec("DELETE FROM chat_events WHERE task_id=?", taskID); e == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				cDel = int(n)
			}
		}
		return nil
	})
	return mDel, cDel
}

// UpdateLastAssistantContent 原地替换某会话最后一条 assistant 消息的内容。
func (d *ConversationDao) UpdateLastAssistantContent(sessionID, content string) bool {
	var updated bool
	_ = d.ds.Exec(func(db *sql.DB) error {
		row := db.QueryRow(
			"SELECT id FROM messages WHERE session_id=? AND role='assistant' ORDER BY seq DESC LIMIT 1",
			sessionID,
		)
		var id string
		if err := row.Scan(&id); err != nil {
			return nil // 无 assistant 消息，静默跳过
		}
		res, err := db.Exec("UPDATE messages SET content=? WHERE id=?", content, id)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		updated = n > 0
		// 同步更新 chat_events 展示副本（chat_events.content 供 LoadChatLog / history API 使用）。
		// 限定 role='assistant'：chat_events 里同时有 error/notice/轨迹行，不加角色过滤会误改最后一条非 assistant 行。
		// 【红线：2026-09-16】必须用 chat_events 自身的序定位最后一条 assistant，绝不能再用 messages.seq——
		// chat_events.seq 已改为「会话内统一连续序」（聊天行与轨迹行共用），与 messages.seq 不再相等，
		// 沿用旧写法会按 messages 的 seq 命中错误行甚至命中轨迹行。
		db.Exec("UPDATE chat_events SET content=?, rendered=? WHERE id=(SELECT id FROM chat_events WHERE session_id=? AND role='assistant' ORDER BY seq DESC LIMIT 1)",
			content, content, sessionID)
		return nil
	})
	return updated
}

// UpdateLastAssistantTrace 把本轮 agent loop 执行轨迹（JSON）挂到某会话最后一条 assistant 消息上，
// 供刷新/切会话后前端回看（前端以折叠轨迹渲染，与运行期实时轨迹同构）。静默跳过无 assistant 消息的会话。
func (d *ConversationDao) UpdateLastAssistantTrace(sessionID, traceJSON string) bool {
	return d.setLastAssistantColumn(sessionID, "trace_json", traceJSON)
}

// UpdateLastAssistantFiles 把本轮工作区改动清单（filesnap 的 JSON 数组）挂到最后一条 assistant 消息。
func (d *ConversationDao) UpdateLastAssistantFiles(sessionID, filesJSON string) bool {
	return d.setLastAssistantColumn(sessionID, "files_json", filesJSON)
}

// setLastAssistantColumn 给会话最后一条 assistant 消息写一列。列名只接受本文件内的常量，
// 不来自调用方或用户输入（拼进 SQL 的东西不能有第三种来源）。
func (d *ConversationDao) setLastAssistantColumn(sessionID, column, value string) bool {
	if sessionID == "" || value == "" {
		return false
	}
	var updated bool
	_ = d.ds.Exec(func(db *sql.DB) error {
		row := db.QueryRow(
			"SELECT id FROM messages WHERE session_id=? AND role='assistant' ORDER BY seq DESC LIMIT 1",
			sessionID,
		)
		var id string
		if err := row.Scan(&id); err != nil {
			return nil // 无 assistant 消息，静默跳过
		}
		res, err := db.Exec("UPDATE messages SET "+column+"=? WHERE id=?", value, id)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		updated = n > 0
		return nil
	})
	return updated
}

// ------------------------------------------------------------ 上下文无损副仓（context_archives）

// MessageSnap 取某条消息那一轮的两张影子快照 tree 哈希，连同它所属会话（调用方要用会话核对归属，
// 不能信「消息 id 是客户端给的」）。
//
// ok=false 的三种情况合并成一种：行不存在、两列任一为空（那一轮没拍下快照）。它们对用户的答复
// 是同一句「这一轮的改动快照没记下来，看不了逐行差异」——**绝不回一份空 diff**，
// 空 diff 会被读成「这一轮这个文件什么都没改」，而那是个假结论。
func (d *ConversationDao) MessageSnap(messageID string) (sessionID, from, to string, ok bool) {
	if messageID == "" {
		return "", "", "", false
	}
	_ = d.ds.Exec(func(db *sql.DB) error {
		row := db.QueryRow("SELECT session_id, snap_from, snap_to FROM messages WHERE id=?", messageID)
		var s, f, t string
		if err := row.Scan(&s, &f, &t); err != nil {
			return nil // 行不存在：ok 保持 false
		}
		if f == "" || t == "" {
			return nil
		}
		sessionID, from, to, ok = s, f, t, true
		return nil
	})
	return
}

// ListRoundSnaps 一次取某会话全部「有回退原料」的轮次，按 seq 升序。
//
// 只读五列、只挑 snap_from 非空的行，两个条件各自挡掉一类假象：
//   - 不带 snap_from 过滤会把「清单有、快照没拍成」的轮次交给调用方，那条清单在回退时
//     既没有基准可比、又会被并进候选集 —— 结果是回退一个任务时把它前后几轮的文件也带上，
//     却对着一个不存在的 tree 报错。
//   - 不 SELECT content 是为了这条能放在列表接口的关键路径上跑（一个长会话几百轮正文，
//     读出来只为判「能不能回退」是纯浪费）。
//
// role='assistant'：清单与快照只挂在 assistant 行上（见 UpdateLastAssistantRound），
// user 行那两列恒空，加上这个条件只是让优化器少扫一半。
func (d *ConversationDao) ListRoundSnaps(sessionID string) []services.RoundSnap {
	if sessionID == "" {
		return nil
	}
	var out []services.RoundSnap
	_ = d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(
			"SELECT id, task_id, seq, snap_from, files_json FROM messages"+
				" WHERE session_id=? AND role='assistant' AND snap_from<>'' ORDER BY seq ASC",
			sessionID,
		)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var r services.RoundSnap
			if e2 := rows.Scan(&r.MessageID, &r.TaskID, &r.Seq, &r.SnapFrom, &r.FilesJSON); e2 != nil {
				return e2
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out
}
