package impl

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

const compactionCols = "id,worker_id,session_id,run_id,node_id,round,target,mode,params_json,before_json,after_json," +
	"len_before,len_after,ratio,est_before,est_after,threshold,acted,blocked,reason,folded_ids_json,created_at"

// compactionLightCols 列表那一读用的列集：与 compactionCols 只差前后两份 JSON。
//
// 为什么必须差这两列：一份 92K token 阈值的历史约 37 万字符，前后两份各上限 1 MiB
// （compaction.usageJSONByteCap），而每压一次多一行。用量面板是按秒轮询的，
// 一次「列出这个会话压过哪几次」若把整表 JSON 捞回来，就是每刷一次搬几十 MiB 进内存 ——
// 而那些字节界面上一格都不显示（体积走 len_before/len_after 那两列，本来就是为这个存的）。
const compactionLightCols = "id,worker_id,session_id,run_id,node_id,round,target,mode,params_json," +
	"len_before,len_after,ratio,est_before,est_after,threshold,acted,blocked,reason,folded_ids_json,created_at"

// AppendCompaction 落一条压缩审计（context_compactions）。
//
// 与 AppendArchive 同一条 fail-open 红线：审计表是「事后能查」的增强能力，不是压缩的前置条件。
// 会话父行不存在时静默跳过（试跑/临时会话），其余 DB 故障只记日志——绝不因为记不下而不压缩，
// 那等于让可观测性反过来把长任务憋爆窗口。
//
// run_id / node_id 刻意不建外键：ModelStep 自动路径本来就不属于任何节点执行，两列留空是常态；
// 若加 FK，空串会先撞约束。
func (d *ConversationDao) AppendCompaction(r *services.ContextCompactionRow) {
	if r == nil || r.SessionID == "" {
		return
	}
	if r.ID == "" {
		r.ID = common.IDOf("cmp")
	}
	if r.CreatedAt == 0 {
		r.CreatedAt = time.Now().UnixMilli()
	}
	if r.Target == "" {
		r.Target = services.CompactTargetHistory
	}
	if r.LenBefore > 0 {
		r.Ratio = float64(r.LenAfter) / float64(r.LenBefore)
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
		_, e := db.Exec(
			"INSERT INTO context_compactions("+compactionCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			r.ID, r.WorkerID, r.SessionID, r.RunID, r.NodeID, r.Round, r.Target, r.Mode,
			r.ParamsJSON, r.BeforeJSON, r.AfterJSON,
			r.LenBefore, r.LenAfter, r.Ratio, r.EstBefore, r.EstAfter, r.Threshold,
			boolToInt(r.Acted), r.Blocked, r.Reason, r.FoldedIDsJSON, r.CreatedAt)
		return e
	})
	switch {
	case err == nil:
		return
	case errors.Is(err, errSkipNoParent):
		d.log.Warn("跳过压缩审计落库：会话父行不存在 sessionId=" + r.SessionID)
	default:
		d.log.Error("压缩审计落库失败 sessionId=" + r.SessionID + " target=" + r.Target + ": " + err.Error())
	}
}

// compactionListMax 一次最多列几次压缩。面板要的是「最近压过哪几次」，不是全量流水；
// 长会话每轮都可能落一行，不设上限就是让一个下拉框去捞整张表。
const compactionListMax = 100

// CountCompactions 某会话落过几条压缩审计（只 COUNT，不碰前后那两份 JSON）。
//
// 用量弹层那一行「要不要露出压缩记录这个入口」用的就是它：一个会话可能压过很多次而当前
// 一条都没移出（全被放回了），只看 in_context=0 的条数就会把这份历史彻底摸不到入口。
func (d *ConversationDao) CountCompactions(sessionID string) int {
	if sessionID == "" {
		return 0
	}
	var n int
	_ = d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow(
			"SELECT COUNT(*) FROM context_compactions WHERE session_id=?", sessionID).Scan(&n)
	})
	return n
}

// ListCompactions 列出一个会话压过哪几次（新→旧），带每一次的前后读数与移出名单。
//
// 这是 context_compactions 的**第一个生产读方**：此前它只写不读，是设计（审计流，
// 见 schema-unified.sql 那张表的头注）。它现在有了读者，读的是「这次到底压了什么」这一族事实，
// 与 messages_compactions（唯一读者 /context-usage，只存最新一眼的水位）不重叠。
//
// 走 compactionLightCols：前后两份 JSON 一律不捞，界面上那两个体积数字取自 len_before/len_after。
func (d *ConversationDao) ListCompactions(sessionID string, limit int) ([]*services.ContextCompactionRow, error) {
	if sessionID == "" {
		return nil, nil
	}
	lim := limit
	if lim <= 0 || lim > compactionListMax {
		lim = compactionListMax
	}
	var out []*services.ContextCompactionRow
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(
			"SELECT "+compactionLightCols+" FROM context_compactions WHERE session_id=? "+
				"ORDER BY created_at DESC, id DESC LIMIT ?", sessionID, lim)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var (
				r     services.ContextCompactionRow
				acted int
			)
			if e2 := rows.Scan(&r.ID, &r.WorkerID, &r.SessionID, &r.RunID, &r.NodeID, &r.Round,
				&r.Target, &r.Mode, &r.ParamsJSON, &r.LenBefore, &r.LenAfter, &r.Ratio,
				&r.EstBefore, &r.EstAfter, &r.Threshold, &acted, &r.Blocked, &r.Reason,
				&r.FoldedIDsJSON, &r.CreatedAt); e2 != nil {
				return e2
			}
			r.Acted = acted != 0
			out = append(out, &r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
