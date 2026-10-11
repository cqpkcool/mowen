package impl

import (
	"database/sql"
	"time"

	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// 本文件是 messages_compactions 的读写：一行一个会话，唯一读者是 /context-usage 面板。
//
// 两组列、两个写口，这个分界就是这张表的全部规矩：
//   - 读数那组（window_tokens / est_before / threshold / segments_json / truncated / updated_at）
//     每次提交都覆盖；
//   - 压缩那五列（compress_count / last_stage / est_after / before_json / after_json）
//     只在真的压过时才动。
//   - sent_tokens 不走上面两条语句，它单独有两个写口：SetContextUsageSentTokens 由 provider
//     回传写真数（<=0 不覆盖），ClearContextUsageSentTokens 只在上下文内容被手动改掉之后归零 ——
//     旧发送量不再描述当前这份请求，留着就是拿旧读数冒充新的。
// 合在一个方法里、靠调用方传零值表示「别动」是不行的：零值与「真的是 0」分不开，
// 一次没压的提交就会把「这个会话压过 3 次」抹成 0。所以分成两条 SQL，各组写死自己那几列。

// 两条语句、两组列，各自写全（不做字符串拼接）：读 SQL 就能看到「哪几列被覆盖」这条边界，
// 不需要先理解一个 bool 再猜它影响哪些列。
const (
	// usageReadingsSQL 只覆盖读数那组（每次提交都走这条）。
	usageReadingsSQL = "INSERT INTO messages_compactions" +
		"(session_id,window_tokens,est_before,threshold,segments_json,truncated,updated_at) " +
		"VALUES(?,?,?,?,?,?,?) " +
		"ON CONFLICT(session_id) DO UPDATE SET " +
		"window_tokens=excluded.window_tokens,est_before=excluded.est_before," +
		"threshold=excluded.threshold,segments_json=excluded.segments_json," +
		"truncated=excluded.truncated,updated_at=excluded.updated_at"
	// usageCompactedSQL 读数 + 压缩那五列（真压过才走这条）。
	// compress_count 在 SQL 里自增：读改写要两条语句，中间插进另一次提交就会互相吞计数。
	usageCompactedSQL = "INSERT INTO messages_compactions" +
		"(session_id,window_tokens,est_before,threshold,segments_json,truncated,updated_at," +
		"last_stage,est_after,before_json,after_json,compress_count) " +
		"VALUES(?,?,?,?,?,?,?,?,?,?,?,1) " +
		"ON CONFLICT(session_id) DO UPDATE SET " +
		"window_tokens=excluded.window_tokens,est_before=excluded.est_before," +
		"threshold=excluded.threshold,segments_json=excluded.segments_json," +
		"truncated=excluded.truncated,updated_at=excluded.updated_at," +
		"last_stage=excluded.last_stage,est_after=excluded.est_after," +
		"before_json=excluded.before_json,after_json=excluded.after_json," +
		"compress_count=messages_compactions.compress_count+1"
)

// UpsertContextUsage 覆盖写读数；acted=true 时改走那条顺带写压缩五列并自增次数的语句。
func (d *ConversationDao) UpsertContextUsage(u *services.ContextUsageRow, acted bool) {
	if u == nil || u.SessionID == "" {
		return
	}
	if !d.sessionExists(u.SessionID) {
		d.log.Warn("跳过 messages_compactions 落库：会话父行不存在 sessionId=" + u.SessionID)
		return
	}
	now := u.UpdatedAt
	if now == 0 {
		now = time.Now().UnixMilli()
	}
	segments := u.SegmentsJSON
	if segments == "" {
		segments = "[]"
	}
	stmt := usageReadingsSQL
	args := []any{u.SessionID, u.WindowTokens, u.EstBefore, u.Threshold, segments, boolToInt(u.Truncated), now}
	if acted {
		before, after := u.BeforeJSON, u.AfterJSON
		if before == "" {
			before = "{}"
		}
		if after == "" {
			after = "{}"
		}
		stmt = usageCompactedSQL
		args = []any{u.SessionID, u.WindowTokens, u.EstBefore, u.Threshold, segments, boolToInt(u.Truncated), now,
			u.LastStage, u.EstAfter, before, after}
	}
	_ = d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec(stmt, args...)
		return e
	})
}

// SetContextUsageSentTokens 回写 provider 报回来的真实 promptTokens（面板顶部读数与下一轮判据锚点）。
//
// 行数可能为 0：这一次提交前没能建出读数行（例如读数列写失败），此时锚点等下一次提交补齐，
// 不在这里补一行半成品——半行会让面板读出「有真实用量、没有任何水位」。
func (d *ConversationDao) SetContextUsageSentTokens(sessionID string, tokens int) {
	if sessionID == "" || tokens <= 0 {
		return
	}
	_ = d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec("UPDATE messages_compactions SET sent_tokens=? WHERE session_id=?", tokens, sessionID)
		return e
	})
}

// ClearContextUsageSentTokens 把 sent_tokens 归零（手动压缩把若干条消息移出上下文之后调用）。
//
// 为什么必须归零而不是留着：那一列量的是**上一次真发出去的那份请求**，而手动压缩改了这条请求的
// 内容。留着旧值，面板顶部那枚百分比就还是按压之前的发送量算的 —— 用户按了按钮、数字一动不动，
// 看到的不是「没压」就是「面板坏了」，两种都是假信息。归零后面板显示「— · 尚无回传」，
// 它说的是实情：这一份上下文还没有属于它自己的真实发送量，等下一轮 provider 回传再填。
//
// 不复用上面那个写口：它的 `tokens<=0` 守卫表达的是「provider 没报 usage 就别拿 0 覆盖上一轮真数」，
// 与这里要的「就是要写 0」正好相反，合在一个方法里两条语义会互相抵消。
// 行不存在时改 0 行、不补半成品行，与 SetContextUsageSentTokens 同一口径。
func (d *ConversationDao) ClearContextUsageSentTokens(sessionID string) {
	if sessionID == "" {
		return
	}
	_ = d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec("UPDATE messages_compactions SET sent_tokens=0 WHERE session_id=?", sessionID)
		return e
	})
}

// GetContextUsage 读取会话级用量行，无记录时返回 nil（还没提交过一次就是没有读数）。
func (d *ConversationDao) GetContextUsage(sessionID string) *services.ContextUsageRow {
	if sessionID == "" {
		return nil
	}
	var (
		u         services.ContextUsageRow
		truncated int
		found     bool
	)
	_ = d.ds.Exec(func(db *sql.DB) error {
		e := db.QueryRow(
			"SELECT session_id,compress_count,last_stage,sent_tokens,window_tokens,"+
				"est_before,est_after,threshold,segments_json,before_json,after_json,truncated,updated_at "+
				"FROM messages_compactions WHERE session_id=?", sessionID).
			Scan(&u.SessionID, &u.CompressCount, &u.LastStage, &u.SentTokens, &u.WindowTokens,
				&u.EstBefore, &u.EstAfter, &u.Threshold, &u.SegmentsJSON, &u.BeforeJSON, &u.AfterJSON,
				&truncated, &u.UpdatedAt)
		if e == nil {
			found = true
		}
		return nil
	})
	if !found {
		return nil
	}
	u.Truncated = truncated != 0
	return &u
}
