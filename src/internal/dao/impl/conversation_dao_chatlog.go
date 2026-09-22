package impl

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// AppendChatLog 展示用聊天记录（含 notice 等不入上下文的消息）。
// 聊天记录行恒为「已完成的普通消息」：轨迹字段留空、status=0（完成）。
//
// seq 不由调用方传入：chat_events 同时承载执行轨迹行，两类行必须共用同一序号空间，
// 若聊天行继续沿用 messages.seq，后插入的轨迹行会排到旧序号之前、ORDER BY seq 失效。
// 统一由 AppendChatLogRow 在插入的同一临界区内分配「会话内单调递增」序。
func (d *ConversationDao) AppendChatLog(sessionID, taskID, role, content, rendered string) {
	d.AppendChatLogRow(&services.MessageRow{
		SessionID: sessionID, TaskID: taskID, Role: role,
		Content: content, Rendered: rendered,
		Status: services.TraceDone,
	})
}

// AppendChatLogRow 追加一条 chat_events 行（含执行轨迹行的节点名 / 执行 guid / 父 guid / 状态），返回行 id。
//
// 执行轨迹行（role=trace_node/trace_output/trace_edge）由 agent loop 运行期增量写入：
//   - 节点开始执行 → trace_node 行，status=1（正在执行）
//   - 节点完成     → 该行 status=0，并追加 trace_output 子行（parent_id=节点 guid）承载输出内容
//
// seq 语义（2026-09-16 统一）：chat_events.seq 是**会话内单调递增的展示序**，聊天行与轨迹行共用
// 同一序号空间——ORDER BY seq 即真实先后，不再依赖 rowid 这一实现细节。
// 调用方传 r.Seq<=0 时在此分配（MAX(seq)+1），且「分配 + INSERT」必须在同一个 ds.Exec 内完成：
// ds.mu 只保证单个 Exec 原子，跨 Exec 的「读-算-写」在并发追加下会算出重复 seq。
//
// 【红线】不可让聊天行沿用 messages.seq：两套序号交错时，后插入的轨迹行会因 messages.seq
// 增长慢而排到已有聊天行之前，ORDER BY seq 得到的先后与真实先后不一致。
func (d *ConversationDao) AppendChatLogRow(r *services.MessageRow) string {
	if r == nil || r.SessionID == "" {
		return ""
	}
	if !d.sessionExists(r.SessionID) {
		d.log.Warn("跳过 chat_events 落库：会话父行不存在 sessionId=" + r.SessionID)
		return ""
	}
	if r.ID == "" {
		r.ID = common.IDOf("cl")
	}
	if r.CreatedAt == 0 {
		r.CreatedAt = time.Now().UnixMilli()
	}
	_ = d.ds.Exec(func(db *sql.DB) error {
		// seq 分配与 INSERT 同处一个 Exec（见方法注释）：若分配失败则整行不落库，
		// 免得出现「有行但 seq=0」破坏展示序。
		if r.Seq <= 0 {
			var mx int
			if e := db.QueryRow(
				"SELECT COALESCE(MAX(seq),0) FROM chat_events WHERE session_id=?", r.SessionID).Scan(&mx); e != nil {
				return fmt.Errorf("读取 chat_events 最大 seq 失败: %w", e)
			}
			r.Seq = mx + 1
		}
		_, e := db.Exec(
			"INSERT INTO chat_events("+chatLogCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			r.ID, r.SessionID, orEmpty(r.TaskID), r.Role, orEmpty(r.Content), orEmpty(r.Rendered),
			r.Seq, r.CreatedAt, orEmpty(r.Name), orEmpty(r.Guid), orEmpty(r.ParentID), r.Status, orEmpty(r.Reasoning), r.Round)
		return e
	})
	return r.ID
}

// UpdateChatLogRow 按行 id 更新状态与内容（轨迹行：执行中 → 完成时回填输出内容），
// 返回是否命中该行。内容为空串时只更新状态，不清空既有内容（流式节流落库时避免半句覆盖整句）。
func (d *ConversationDao) UpdateChatLogRow(id string, status int, content string) bool {
	if id == "" {
		return false
	}
	var updated bool
	_ = d.ds.Exec(func(db *sql.DB) error {
		var (
			res sql.Result
			err error
		)
		if content != "" {
			res, err = db.Exec("UPDATE chat_events SET status=?, content=? WHERE id=?", status, content, id)
		} else {
			res, err = db.Exec("UPDATE chat_events SET status=? WHERE id=?", status, id)
		}
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			updated = true
		}
		return nil
	})
	return updated
}

// UpdateChatLogRowReasoning 按行 id 回填模型节点的思维链（reasoning 事件增量累积后落库）。
// 与 UpdateChatLogRow 解耦：reasoning 只写 trace_node 行，不触碰 status/content，避免与流式输出落库相互覆盖。
func (d *ConversationDao) UpdateChatLogRowReasoning(id string, reasoning string) bool {
	if id == "" {
		return false
	}
	var updated bool
	_ = d.ds.Exec(func(db *sql.DB) error {
		res, err := db.Exec("UPDATE chat_events SET reasoning=? WHERE id=?", reasoning, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			updated = true
		}
		return nil
	})
	return updated
}

// ListTraceRows 某会话全部执行轨迹行（trace_node/trace_output/trace_edge），按插入顺序升序。
// 前端据此重建轨迹树：节点行按 name/guid/status 成行，输出行按 parent_id 挂到所属节点名下。
func (d *ConversationDao) ListTraceRows(sessionID string) ([]*services.MessageRow, error) {
	if sessionID == "" {
		return nil, nil
	}
	var out []*services.MessageRow
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(
			"SELECT "+chatLogCols+" FROM chat_events WHERE session_id=?"+traceTraceRoleFilter+
				" ORDER BY seq ASC", sessionID)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			m, e2 := mapChatLogRow(rows)
			if e2 != nil {
				return e2
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListTraceRowsByTasks 按 session + 任务链过滤执行轨迹行（与 ListTraceRows 同序，按 seq 升序）。
// 用于任务行「明细」按 root_task_id 展开整链查看。
func (d *ConversationDao) ListTraceRowsByTasks(sessionID string, taskIDs []string) ([]*services.MessageRow, error) {
	if sessionID == "" || len(taskIDs) == 0 {
		return nil, nil
	}
	var out []*services.MessageRow
	for i := 0; i < len(taskIDs); i += deleteBatchSize {
		end := i + deleteBatchSize
		if end > len(taskIDs) {
			end = len(taskIDs)
		}
		batch, err := d.listTraceRowsByTaskBatch(sessionID, taskIDs[i:end])
		if err != nil {
			return nil, err
		}
		out = append(out, batch...)
	}
	return out, nil
}

// listTraceRowsByTaskBatch 单批查询，供 ListTraceRowsByTasks 分批调用。
func (d *ConversationDao) listTraceRowsByTaskBatch(sessionID string, taskIDs []string) ([]*services.MessageRow, error) {
	ph := make([]string, len(taskIDs))
	args := make([]interface{}, 0, len(taskIDs)+1)
	args = append(args, sessionID)
	for i, id := range taskIDs {
		ph[i] = "?"
		args = append(args, id)
	}
	var out []*services.MessageRow
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(
			"SELECT "+chatLogCols+" FROM chat_events WHERE session_id=?"+traceTraceRoleFilter+
				" AND task_id IN ("+strings.Join(ph, ",")+") ORDER BY seq ASC",
			args...)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			m, e2 := mapChatLogRow(rows)
			if e2 != nil {
				return e2
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListChatLog 展示用聊天记录（不含执行轨迹行）。
func (d *ConversationDao) ListChatLog(sessionID string) ([]*services.MessageRow, error) {
	var out []*services.MessageRow
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(
			"SELECT "+chatLogCols+" FROM chat_events "+
				"WHERE session_id=?"+traceRoleExclusion+" ORDER BY seq ASC", sessionID)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			m, e2 := mapChatLogRow(rows)
			if e2 != nil {
				return e2
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListChatLogByTask 按 session + task 过滤的聊天记录（评审员严格读取 worker 当前 task 的 messages）。
func (d *ConversationDao) ListChatLogByTask(sessionID, taskID string) ([]*services.MessageRow, error) {
	var out []*services.MessageRow
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(
			"SELECT "+chatLogCols+" FROM chat_events "+
				"WHERE session_id=? AND task_id=?"+traceRoleExclusion+" ORDER BY seq ASC", sessionID, taskID)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			m, e2 := mapChatLogRow(rows)
			if e2 != nil {
				return e2
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListChatLogByTasks 按 session + 多个 task 过滤的聊天记录，按 seq 升序。
// 用于评审上下文按任务链聚合（根任务原始请求 + 各轮修订反馈与产出，需求第八节 8.4）。
//
// 任务 id 数量可能较多（多轮修订），分批查询后合并，规避 SQLite 变量数上限（默认 999）。
// 注意：chat_events 表没有 source 列——消息来源由**所属 task** 决定（tasks.source / source_name），
// 调用方按返回的 TaskID 分组后自行标注角色名，不需要在这里读消息级来源。
func (d *ConversationDao) ListChatLogByTasks(sessionID string, taskIDs []string) ([]*services.MessageRow, error) {
	out := make([]*services.MessageRow, 0)
	if len(taskIDs) == 0 {
		return out, nil
	}
	for i := 0; i < len(taskIDs); i += deleteBatchSize {
		end := i + deleteBatchSize
		if end > len(taskIDs) {
			end = len(taskIDs)
		}
		batch, err := d.listChatLogByTaskBatch(sessionID, taskIDs[i:end])
		if err != nil {
			return nil, err
		}
		out = append(out, batch...)
	}
	return out, nil
}

// listChatLogByTaskBatch 单批（≤deleteBatchSize 个 task）查询，供 ListChatLogByTasks 分批调用。
func (d *ConversationDao) listChatLogByTaskBatch(sessionID string, taskIDs []string) ([]*services.MessageRow, error) {
	out := make([]*services.MessageRow, 0)
	ph := make([]string, len(taskIDs))
	args := make([]any, len(taskIDs)+1)
	args[0] = sessionID
	for i, id := range taskIDs {
		ph[i] = "?"
		args[i+1] = id
	}
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(
			"SELECT "+chatLogCols+" FROM chat_events "+
				"WHERE session_id=? AND task_id IN ("+strings.Join(ph, ",")+")"+traceRoleExclusion+" ORDER BY seq ASC", args...)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			m, e2 := mapChatLogRow(rows)
			if e2 != nil {
				return e2
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
