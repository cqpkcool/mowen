package impl

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// convLog 包级日志（避免各处重复 LogOf）。
var convLog = common.LogOf("SqliteConversationDao")

const messageCols = "id,session_id,task_id,role,source,source_name,content,images,attachments,tool_calls,tool_call_id,name,reasoning,trace,tokens,in_context,seq,created_at"

// chatLogCols chat_log 列列表（含执行轨迹行字段 name/guid/parent_id/status/round）。
const chatLogCols = "id,session_id,task_id,role,content,rendered,seq,created_at,name,guid,parent_id,status,reasoning,round"

// traceRoleExclusion 聊天记录查询排除「执行轨迹行」的 SQL 片段。
// chat_log 同时承载两类数据：聊天展示副本 + 执行轨迹行（trace_node/trace_output/trace_edge）。
// 任何面向「聊天内容」的消费方（历史兜底、评审上下文等）都必须过滤轨迹行，否则轨迹会混进消息流。
const traceRoleExclusion = " AND role NOT IN ('trace_node','trace_output','trace_edge')"

// traceTraceRoleFilter 只取「执行轨迹行」的 SQL 片段（与 traceRoleExclusion 互补）。
const traceTraceRoleFilter = " AND role IN ('trace_node','trace_output','trace_edge')"

// ConversationDao 持久化层实现：会话子表（messages / chat_log / todos / call_trace / sampling）。
//
// 所有写入都做「父行存在性」前置校验：会话可能在对话进行中被删除，
// 此时静默跳过而不是抛外键异常——对话主链路的健壮性优先于这条落库记录。
type ConversationDao struct {
	ds  *DataStore
	log *common.Log
}

var _ services.IConversationDao = (*ConversationDao)(nil)

// NewConversationDao 构造。
func NewConversationDao(ds *DataStore) *ConversationDao {
	return &ConversationDao{ds: ds, log: common.LogOf("SqliteConversationDao")}
}

// sessionExists 会话父行是否存在（含已软删——软删保留父行，写入仍安全）。
func (d *ConversationDao) sessionExists(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	exists := false
	_ = d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow(
			"SELECT 1 FROM worker_sessions WHERE id=? LIMIT 1", sessionID).Scan(&exists)
	})
	return exists
}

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
			"INSERT INTO messages("+messageCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			m.ID, m.SessionID, orEmpty(m.TaskID), m.Role, src, name, m.Content, orEmpty(m.Images), orEmpty(m.Attachments), orEmpty(m.ToolCalls),
			orEmpty(m.ToolCallID), orEmpty(m.Name), orEmpty(m.Reasoning), orEmpty(m.Trace), m.Tokens,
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

// MaxSeq 当前会话最大 seq，空会话返回 0。
func (d *ConversationDao) MaxSeq(sessionID string) int {
	var n int
	_ = d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow(
			"SELECT COALESCE(MAX(seq),0) FROM messages WHERE session_id=?", sessionID).Scan(&n)
	})
	return n
}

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

// AppendChatLog 展示用聊天记录（含 notice 等不入上下文的消息）。
// 聊天记录行恒为「已完成的普通消息」：轨迹字段留空、status=0（完成）。
//
// seq 不由调用方传入：chat_log 同时承载执行轨迹行，两类行必须共用同一序号空间，
// 若聊天行继续沿用 messages.seq，后插入的轨迹行会排到旧序号之前、ORDER BY seq 失效。
// 统一由 AppendChatLogRow 在插入的同一临界区内分配「会话内单调递增」序。
func (d *ConversationDao) AppendChatLog(sessionID, taskID, role, content, rendered string) {
	d.AppendChatLogRow(&services.MessageRow{
		SessionID: sessionID, TaskID: taskID, Role: role,
		Content: content, Rendered: rendered,
		Status: services.TraceDone,
	})
}

// AppendChatLogRow 追加一条 chat_log 行（含执行轨迹行的节点名 / 执行 guid / 父 guid / 状态），返回行 id。
//
// 执行轨迹行（role=trace_node/trace_output/trace_edge）由 agent loop 运行期增量写入：
//   - 节点开始执行 → trace_node 行，status=1（正在执行）
//   - 节点完成     → 该行 status=0，并追加 trace_output 子行（parent_id=节点 guid）承载输出内容
//
// seq 语义（2026-09-16 统一）：chat_log.seq 是**会话内单调递增的展示序**，聊天行与轨迹行共用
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
		d.log.Warn("跳过 chat_log 落库：会话父行不存在 sessionId=" + r.SessionID)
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
				"SELECT COALESCE(MAX(seq),0) FROM chat_log WHERE session_id=?", r.SessionID).Scan(&mx); e != nil {
				return fmt.Errorf("读取 chat_log 最大 seq 失败: %w", e)
			}
			r.Seq = mx + 1
		}
		_, e := db.Exec(
			"INSERT INTO chat_log("+chatLogCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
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
			res, err = db.Exec("UPDATE chat_log SET status=?, content=? WHERE id=?", status, content, id)
		} else {
			res, err = db.Exec("UPDATE chat_log SET status=? WHERE id=?", status, id)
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
		res, err := db.Exec("UPDATE chat_log SET reasoning=? WHERE id=?", reasoning, id)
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
			"SELECT "+chatLogCols+" FROM chat_log WHERE session_id=?"+traceTraceRoleFilter+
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
			"SELECT "+chatLogCols+" FROM chat_log WHERE session_id=?"+traceTraceRoleFilter+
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
			"SELECT "+chatLogCols+" FROM chat_log "+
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
			"SELECT "+chatLogCols+" FROM chat_log "+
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
// 注意：chat_log 表没有 source 列——消息来源由**所属 task** 决定（tasks.source / source_name），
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
			"SELECT "+chatLogCols+" FROM chat_log "+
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

//
// 注意两点历史缺陷：
//  1. 表清单里曾有 `call_trace`（该表已在 v56 移除），DELETE 报 no such table 后直接 return，
//     导致其后的 sampling / round_trace 永远清不掉，且外层 `_ =` 又把错误吞掉，问题完全不可见。
//  2. 因此改为「逐表删除、记录错误、继续下一张」，单表失败不影响其余表清理。
func (d *ConversationDao) ClearSession(sessionID string) {
	_ = d.ds.Exec(func(db *sql.DB) error {
		for _, t := range []string{"messages", "chat_log", "todos", "sampling", "round_trace", "context_archive"} {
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

// DeleteByTaskID 按 task_id 删除 messages 和 chat_log 中关联记录。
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
		if res, e := db.Exec("DELETE FROM chat_log WHERE task_id=?", taskID); e == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				cDel = int(n)
			}
		}
		return nil
	})
	return mDel, cDel
}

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
			"INSERT INTO todos(id,session_id,title,description,status,active_form,metadata,seq," +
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
			"SELECT id,session_id,title,description,status,active_form,metadata,seq,created_at,updated_at "+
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

// AppendSampling 追加一条 LLM 采样记录。
func (d *ConversationDao) AppendSampling(s *services.SamplingLog) {
	if !d.sessionExists(s.SessionID) {
		d.log.Warn("跳过 sampling 落库：会话父行不存在 sessionId=" + s.SessionID)
		return
	}
	if s.ID == "" {
		s.ID = common.IDOf("sm")
	}
	if s.CreatedAt == 0 {
		s.CreatedAt = time.Now().UnixMilli()
	}
	if s.Seq <= 0 {
		s.Seq = d.MaxSamplingSeq(s.SessionID) + 1
	}
	_ = d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec(
			"INSERT INTO sampling(id,session_id,seq,created_at,provider,model,base_url,kind,"+
				"prompt_tokens,completion_tokens,total_tokens,first_token_ms,latency_ms,"+
				"finish_reason,success,error,request,response) "+
				"VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			s.ID, s.SessionID, s.Seq, s.CreatedAt, orEmpty(s.Provider), orEmpty(s.Model),
			orEmpty(s.BaseURL), orEmpty(s.Kind), s.PromptTokens, s.CompletionTokens, s.TotalTokens,
			s.FirstTokenMs, s.LatencyMs, orEmpty(s.FinishReason), boolToInt(s.Success),
			orEmpty(s.Error), orEmpty(s.Request), orEmpty(s.Response))
		return e
	})
}

const samplingCols = "id,session_id,seq,created_at,provider,model,base_url,kind,prompt_tokens," +
	"completion_tokens,total_tokens,first_token_ms,latency_ms,finish_reason,success,error,request,response"

// ListSampling 按会话倒序回看采样记录（默认 20，上限 200）。
func (d *ConversationDao) ListSampling(sessionID string, limit int) ([]*services.SamplingLog, error) {
	lim := limit
	if lim <= 0 {
		lim = 20
	} else if lim > 200 {
		lim = 200
	}
	var out []*services.SamplingLog
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(
			"SELECT "+samplingCols+" FROM sampling WHERE session_id=? ORDER BY seq DESC LIMIT ?",
			sessionID, lim)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			s, e2 := mapSampling(rows)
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

// MaxSamplingSeq 当前会话最大采样 seq，空会话返回 0。
func (d *ConversationDao) MaxSamplingSeq(sessionID string) int {
	var n int
	_ = d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow(
			"SELECT COALESCE(MAX(seq),0) FROM sampling WHERE session_id=?", sessionID).Scan(&n)
	})
	return n
}

// UpsertCompression 写入/更新会话级上下文压缩快照。会话父行不存在时静默跳过（对话主链路健壮性优先）。
func (d *ConversationDao) UpsertCompression(c *services.ContextCompression) {
	if c == nil || c.SessionID == "" {
		return
	}
	if !d.sessionExists(c.SessionID) {
		d.log.Warn("跳过 context_compression 落库：会话父行不存在 sessionId=" + c.SessionID)
		return
	}
	if c.LastAt == 0 {
		c.LastAt = time.Now().UnixMilli()
	}
	_ = d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec(
			"INSERT INTO context_compression(session_id,compressed,count,last_dropped,last_shrunk,"+
				"last_compacted,last_estimated_chars,last_budget_chars,last_at) "+
				"VALUES(?,?,?,?,?,?,?,?,?) "+
				"ON CONFLICT(session_id) DO UPDATE SET "+
				"compressed=excluded.compressed,count=excluded.count,last_dropped=excluded.last_dropped,"+
				"last_shrunk=excluded.last_shrunk,last_compacted=excluded.last_compacted,"+
				"last_estimated_chars=excluded.last_estimated_chars,last_budget_chars=excluded.last_budget_chars,"+
				"last_at=excluded.last_at",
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
				"last_estimated_chars,last_budget_chars,last_at FROM context_compression WHERE session_id=?",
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

// AppendRoundTrace 追加一条逐轮调用追踪记录（始终记录，不受采样日志开关控制）。
func (d *ConversationDao) AppendRoundTrace(t *services.RoundTrace) {
	if !d.sessionExists(t.SessionID) {
		d.log.Warn("跳过 round_trace 落库：会话父行不存在 sessionId=" + t.SessionID)
		return
	}
	if t.ID == "" {
		t.ID = common.IDOf("rt")
	}
	if t.CreatedAt == 0 {
		t.CreatedAt = time.Now().UnixMilli()
	}
	if t.Seq <= 0 {
		t.Seq = d.MaxRoundTraceSeq(t.SessionID) + 1
	}
	_ = d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec(
			"INSERT INTO round_trace(id,session_id,trace_id,task_id,round,seq,submitted_messages,submitted_config,submitted_tools,"+
				"returned_content,returned_reasoning,returned_tool_calls,returned_finish_reason,returned_tokens,"+
				"loop_detected,loop_streak,loop_prev_content,loop_cur_content,tools_executed,duration_ms,created_at) "+
				"VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			t.ID, t.SessionID, orEmpty(t.TraceID), orEmpty(t.TaskID), t.Round, t.Seq, orEmpty(t.SubmittedMessages),
			orEmpty(t.SubmittedConfig), orEmpty2(t.SubmittedTools, "[]"), orEmpty(t.ReturnedContent), orEmpty(t.ReturnedReasoning),
			orEmpty2(t.ReturnedToolCalls, "[]"), orEmpty(t.ReturnedFinishReason), orEmpty(t.ReturnedTokens),
			boolToInt(t.LoopDetected), t.LoopStreak, orEmpty(t.LoopPrevContent), orEmpty(t.LoopCurContent),
			orEmpty2(t.ToolsExecuted, "[]"), t.DurationMs, t.CreatedAt)
		return e
	})
}

const roundTraceCols = "id,session_id,trace_id,task_id,round,seq,submitted_messages,submitted_config,submitted_tools,returned_content," +
	"returned_reasoning,returned_tool_calls,returned_finish_reason,returned_tokens,loop_detected,loop_streak," +
	"loop_prev_content,loop_cur_content,tools_executed,duration_ms,created_at"

// ListRoundTraces 按会话（可选 traceId / taskId）正序回看逐轮追踪（默认 200，上限 500）。
// 三个过滤条件可自由组合：traceID 限定单次 Run，taskID 限定单条任务（一次任务对应一次 Run）。
func (d *ConversationDao) ListRoundTraces(sessionID, traceID, taskID string, limit int) ([]*services.RoundTrace, error) {
	lim := limit
	if lim <= 0 {
		lim = 200
	} else if lim > 500 {
		lim = 500
	}
	var out []*services.RoundTrace
	err := d.ds.Exec(func(db *sql.DB) error {
		// 按 seq（会话内单调递增）正序，保证跨 Run 混合查询时仍是真实时间顺序；
		// 单 Run（带 traceId）内 seq 与 round 同向递增，结果等价。
		where := "session_id=?"
		args := []interface{}{sessionID}
		if traceID != "" {
			where += " AND trace_id=?"
			args = append(args, traceID)
		}
		if taskID != "" {
			where += " AND task_id=?"
			args = append(args, taskID)
		}
		rows, e := db.Query(
			"SELECT "+roundTraceCols+" FROM round_trace WHERE "+where+" ORDER BY seq ASC, round ASC LIMIT ?",
			append(args, lim)...)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			t, e2 := mapRoundTrace(rows)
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

// ListRoundTracesByTasks 按 session + 任务链（多个 task_id）过滤逐轮追踪（默认 200，上限 500）。
// seq 会话内单调递增，按 seq 正序即真实时间顺序（跨任务链混合查询依然成立）。
func (d *ConversationDao) ListRoundTracesByTasks(sessionID, traceID string, taskIDs []string, limit int) ([]*services.RoundTrace, error) {
	lim := limit
	if lim <= 0 {
		lim = 200
	} else if lim > 500 {
		lim = 500
	}
	if sessionID == "" || len(taskIDs) == 0 {
		return nil, nil
	}
	var out []*services.RoundTrace
	for i := 0; i < len(taskIDs); i += deleteBatchSize {
		end := i + deleteBatchSize
		if end > len(taskIDs) {
			end = len(taskIDs)
		}
		batch, err := d.listRoundTracesByTaskBatch(sessionID, traceID, taskIDs[i:end], lim)
		if err != nil {
			return nil, err
		}
		out = append(out, batch...)
	}
	return out, nil
}

// listRoundTracesByTaskBatch 单批（≤deleteBatchSize 个 task）查询，供 ListRoundTracesByTasks 分批调用。
func (d *ConversationDao) listRoundTracesByTaskBatch(sessionID, traceID string, taskIDs []string, lim int) ([]*services.RoundTrace, error) {
	ph := make([]string, len(taskIDs))
	args := make([]interface{}, 0, len(taskIDs)+3)
	args = append(args, sessionID)
	where := "session_id=?"
	if traceID != "" {
		where += " AND trace_id=?"
		args = append(args, traceID)
	}
	for i, id := range taskIDs {
		ph[i] = "?"
		args = append(args, id)
	}
	where += " AND task_id IN (" + strings.Join(ph, ",") + ")"
	var out []*services.RoundTrace
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(
			"SELECT "+roundTraceCols+" FROM round_trace WHERE "+where+" ORDER BY seq ASC, round ASC LIMIT ?",
			append(args, lim)...)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			t, e2 := mapRoundTrace(rows)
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

// MaxRoundTraceSeq 当前会话最大逐轮追踪 seq，空会话返回 0。
func (d *ConversationDao) MaxRoundTraceSeq(sessionID string) int {
	var n int
	_ = d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow(
			"SELECT COALESCE(MAX(seq),0) FROM round_trace WHERE session_id=?", sessionID).Scan(&n)
	})
	return n
}

// prefixCols 给列列表加表前缀（用于 JOIN 查询）。
func prefixCols(prefix, cols string) string {
	var out []string
	for _, c := range splitColumnList(cols) {
		out = append(out, prefix+"."+c)
	}
	r := ""
	for i, c := range out {
		if i > 0 {
			r += ","
		}
		r += c
	}
	return r
}

func splitColumnList(cols string) []string {
	var out []string
	start := 0
	for i := 0; i < len(cols); i++ {
		if cols[i] == ',' {
			out = append(out, cols[start:i])
			start = i + 1
		}
	}
	out = append(out, cols[start:])
	return out
}

// orEmpty2 若空串则使用默认值（用于 tools_called 等需默认 "[]" 的字段）。
func orEmpty2(s, def string) string {
	if s == "" {
		return def
	}
	return s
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
		// 同步更新 chat_log 展示副本（chat_log.content 供 LoadChatLog / history API 使用）。
		// 限定 role='assistant'：chat_log 里同时有 error/notice/轨迹行，不加角色过滤会误改最后一条非 assistant 行。
		// 【红线：2026-09-16】必须用 chat_log 自身的序定位最后一条 assistant，绝不能再用 messages.seq——
		// chat_log.seq 已改为「会话内统一连续序」（聊天行与轨迹行共用），与 messages.seq 不再相等，
		// 沿用旧写法会按 messages 的 seq 命中错误行甚至命中轨迹行。
		db.Exec("UPDATE chat_log SET content=?, rendered=? WHERE id=(SELECT id FROM chat_log WHERE session_id=? AND role='assistant' ORDER BY seq DESC LIMIT 1)",
			content, content, sessionID)
		return nil
	})
	return updated
}

// UpdateLastAssistantTrace 把本轮 agent loop 执行轨迹（JSON）挂到某会话最后一条 assistant 消息上，
// 供刷新/切会话后前端回看（前端以折叠轨迹渲染，与运行期实时轨迹同构）。静默跳过无 assistant 消息的会话。
func (d *ConversationDao) UpdateLastAssistantTrace(sessionID, traceJSON string) bool {
	if sessionID == "" || traceJSON == "" {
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
		res, err := db.Exec("UPDATE messages SET trace=? WHERE id=?", traceJSON, id)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		updated = n > 0
		return nil
	})
	return updated
}

// ------------------------------------------------------------ 上下文无损副仓（context_archive）

const archiveCols = "id,session_id,seq,kind,tool_call_id,tool_name,args_brief,content,entities,is_error,size,created_at"

// AppendArchive 落一份工具输出原文**到无损副仓**（防失忆 C1）。
//
// 并发契约（与 AppendMessage 同源教训）：「父行校验 → 取 MAX(seq) → INSERT」必须在
// **同一次** ds.Exec 内完成。ds.mu 只保证单个 Exec 原子，三次独立 Exec 会因
// 「读-算-写」非原子而在并发下产出重复 seq（context_archive.seq 无唯一约束）。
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
				"SELECT COALESCE(MAX(seq),0) FROM context_archive WHERE session_id=?", r.SessionID).Scan(&mx); err != nil {
				return fmt.Errorf("读取副仓最大 seq 失败: %w", err)
			}
			r.Seq = mx + 1
		}
		_, e := db.Exec(
			"INSERT INTO context_archive("+archiveCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?)",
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
		q := "SELECT " + archiveCols + " FROM context_archive WHERE session_id=? ORDER BY seq ASC"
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
			"SELECT COALESCE(MAX(seq),0) FROM context_archive WHERE session_id=?", sessionID).Scan(&n)
	})
	return n
}
