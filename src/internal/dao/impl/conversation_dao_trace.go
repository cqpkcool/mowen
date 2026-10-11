package impl

import (
	"database/sql"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// AppendRoundTrace 追加一条逐轮调用追踪记录（始终记录，不受采样日志开关控制）。
func (d *ConversationDao) AppendRoundTrace(t *services.RoundTrace) {
	if !d.sessionExists(t.SessionID) {
		d.log.Warn("跳过 round_traces 落库：会话父行不存在 sessionId=" + t.SessionID)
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
			"INSERT INTO round_traces(id,session_id,trace_id,task_id,round,seq,submitted_messages,submitted_config,submitted_tools,"+
				"returned_content,returned_reasoning,returned_tool_calls,returned_finish_reason,returned_tokens,"+
				"loop_detected,loop_streak,loop_prev_content,loop_cur_content,tools_executed,duration_ms,compaction_json,created_at) "+
				"VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			t.ID, t.SessionID, orEmpty(t.TraceID), orEmpty(t.TaskID), t.Round, t.Seq, orEmpty(t.SubmittedMessages),
			orEmpty(t.SubmittedConfig), orEmpty2(t.SubmittedTools, "[]"), orEmpty(t.ReturnedContent), orEmpty(t.ReturnedReasoning),
			orEmpty2(t.ReturnedToolCalls, "[]"), orEmpty(t.ReturnedFinishReason), orEmpty(t.ReturnedTokens),
			boolToInt(t.LoopDetected), t.LoopStreak, orEmpty(t.LoopPrevContent), orEmpty(t.LoopCurContent),
			orEmpty2(t.ToolsExecuted, "[]"), t.DurationMs, orEmpty(t.CompactionJSON), t.CreatedAt)
		return e
	})
}

const roundTraceCols = "id,session_id,trace_id,task_id,round,seq,submitted_messages,submitted_config,submitted_tools,returned_content," +
	"returned_reasoning,returned_tool_calls,returned_finish_reason,returned_tokens,loop_detected,loop_streak," +
	"loop_prev_content,loop_cur_content,tools_executed,duration_ms,compaction_json,created_at"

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
			"SELECT "+roundTraceCols+" FROM round_traces WHERE "+where+" ORDER BY seq ASC, round ASC LIMIT ?",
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
			"SELECT "+roundTraceCols+" FROM round_traces WHERE "+where+" ORDER BY seq ASC, round ASC LIMIT ?",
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
			"SELECT COALESCE(MAX(seq),0) FROM round_traces WHERE session_id=?", sessionID).Scan(&n)
	})
	return n
}
