package impl

import (
	"database/sql"
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// 本文件守护压缩审计表（context_compactions，schema v8）的落库口径。
//
// 这条链路的红线有两条，都值得单独钉住：
//  1. messages 表全量不动——压缩只改内存里的会话消息，审计表记录的是「压缩这个动作」的现场，
//     所以它必须自带前后两份数据，而不是指望回 messages 里拼（拼不出来：压掉的那份从没落过库）。
//  2. fail-open——审计写不进去绝不能让压缩停下来。否则「日志表满了」会变成
//     「长任务因为没记上账而把窗口憋爆」，主次颠倒。

// compactionRowCount 某会话的审计行数。
func compactionRowCount(t *testing.T, ds *DataStore, sessionID string) int {
	t.Helper()
	var n int
	if e := ds.Exec(func(db *sql.DB) error {
		return db.QueryRow("SELECT COUNT(*) FROM context_compactions WHERE session_id=?", sessionID).Scan(&n)
	}); e != nil {
		t.Fatalf("统计审计行失败: %v", e)
	}
	return n
}

// TestConversationDao_AppendCompactionRoundTrip 压缩审计行的完整往返：写入 → 逐列读回。
func TestConversationDao_AppendCompactionRoundTrip(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)

	conv.AppendCompaction(&services.ContextCompactionRow{
		WorkerID:   "w-test",
		SessionID:  "s-test",
		RunID:      "run-1",
		NodeID:     "n-compact",
		Round:      7,
		Target:     services.CompactTargetHistory,
		Mode:       "auto",
		ParamsJSON: `{"contextTokenBudget":68000}`,
		BeforeJSON: `[{"role":"user","content":"前文"}]`,
		AfterJSON:  `[{"role":"system","content":"摘要"}]`,
		LenBefore:  1000,
		LenAfter:   250,
		EstBefore:  89178,
		EstAfter:   12000,
		Threshold:  57800,
		Acted:      true,
		Reason:     "overBudget",
	})

	var (
		id                               string
		workerID, runID, nodeID          string
		target, mode, params, before     string
		after, reason, blocked           string
		round, estB, estA, threshold     int
		lenB, lenA, acted                int
		ratio                            float64
		createdAt                        int64
	)
	e := ds.Exec(func(db *sql.DB) error {
		return db.QueryRow(
			"SELECT id,worker_id,run_id,node_id,round,target,mode,params_json,before_json,after_json,"+
				"len_before,len_after,ratio,est_before,est_after,threshold,acted,blocked,reason,created_at "+
				"FROM context_compactions WHERE session_id='s-test'",
		).Scan(&id, &workerID, &runID, &nodeID, &round, &target, &mode, &params, &before, &after,
			&lenB, &lenA, &ratio, &estB, &estA, &threshold, &acted, &blocked, &reason, &createdAt)
	})
	if e != nil {
		t.Fatalf("读回审计行失败: %v", e)
	}
	if id == "" {
		t.Fatal("id 应由落库层补齐（前缀 cmp-）")
	}
	if workerID != "w-test" || runID != "run-1" || nodeID != "n-compact" {
		t.Fatalf("归属三列原样落库才对，got worker=%s run=%s node=%s", workerID, runID, nodeID)
	}
	if round != 7 || target != services.CompactTargetHistory || mode != "auto" {
		t.Fatalf("轮次/归属/模式落错：round=%d target=%s mode=%s", round, target, mode)
	}
	if params != `{"contextTokenBudget":68000}` || before == "" || after == "" {
		t.Fatalf("参数快照与前后数据必须原样可查，got params=%s before=%q after=%q", params, before, after)
	}
	// ratio 由落库层按 len 算出（0.25）：调用方漏填也不算错，两处口径不会各写一遍。
	if ratio < 0.249 || ratio > 0.251 {
		t.Fatalf("ratio 应为 len_after/len_before=0.25，got %v", ratio)
	}
	if lenB != 1000 || lenA != 250 {
		t.Fatalf("前后长度应原样落库（压缩百分比的可核对来源），got %d→%d", lenB, lenA)
	}
	if estB != 89178 || estA != 12000 || threshold != 57800 {
		t.Fatalf("token 口径三列落错：%d/%d/%d", estB, estA, threshold)
	}
	if acted != 1 || blocked != "" || reason != "overBudget" {
		t.Fatalf("acted/blocked/reason 落错：acted=%d blocked=%q reason=%q", acted, blocked, reason)
	}
	if createdAt <= 0 {
		t.Fatalf("created_at 应自动补当前毫秒时间戳，got %d", createdAt)
	}
}

// TestConversationDao_CompactionDefaults 缺省口径：target 空按 history，ratio 在 len_before=0 时不除零。
//
// 「未动手」的记录（blocked 那几条路径）确实会带 0 长度：那条不能把整次落库变成 panic。
func TestConversationDao_CompactionDefaults(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)

	conv.AppendCompaction(&services.ContextCompactionRow{
		SessionID: "s-test",
		Mode:      "force",
		Blocked:   "would_grow",
	})

	var target string
	var ratio float64
	e := ds.Exec(func(db *sql.DB) error {
		return db.QueryRow(
			"SELECT target, ratio FROM context_compactions WHERE session_id='s-test'").Scan(&target, &ratio)
	})
	if e != nil {
		t.Fatalf("读回缺省行失败: %v", e)
	}
	if target != services.CompactTargetHistory {
		t.Fatalf("target 缺省应为 history，got %q", target)
	}
	if ratio != 0 {
		t.Fatalf("len_before=0 时 ratio 应为 0（不得除零），got %v", ratio)
	}
}

// TestConversationDao_AppendCompactionFailOpen 两条 fail-open：会话父行不存在 / 行指针为 nil。
//
// 父行不存在是常态而非异常（会话可能在长任务中途被删）。这里的契约是「不写、不 panic、
// 不把错误冒泡给压缩主流程」——AppendCompaction 无返回值本身就是这条契约的声明。
func TestConversationDao_AppendCompactionFailOpen(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)

	conv.AppendCompaction(&services.ContextCompactionRow{SessionID: "s-gone", LenBefore: 10, LenAfter: 1})
	conv.AppendCompaction(nil)
	conv.AppendCompaction(&services.ContextCompactionRow{}) // 会话为空：直接返回，不落库

	if n := compactionRowCount(t, ds, "s-gone"); n != 0 {
		t.Fatalf("父行不存在时应零写入，got %d 行", n)
	}
	var total int
	if e := ds.Exec(func(db *sql.DB) error {
		return db.QueryRow("SELECT COUNT(*) FROM context_compactions").Scan(&total)
	}); e != nil {
		t.Fatalf("统计失败: %v", e)
	}
	if total != 0 {
		t.Fatalf("nil 行与空会话都不应落库，got %d 行", total)
	}
}
