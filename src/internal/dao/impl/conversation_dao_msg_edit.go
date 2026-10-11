package impl

import (
	"database/sql"
	"fmt"

	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// 本文件是「上下文消息管理」那一族（用量面板 → 上下文消息弹窗）的三个写读口：
// 清单（轻列）、编辑原文、彻底删除。与 FoldOutOfContext / RestoreIntoContext 那两个软移出口
// 分家的理由：
//   - 编辑改的是 **content 与 tokens 两列**——那是「模型看到什么」的本体，不是 in_context 一列能表达的；
//   - 硬删是真 DELETE，与「行不删」的压缩族红线分属两种用户明确选择过的语义（弹窗里二次确认）；
//   - 三条都要在同一份会话范围 + in_context=1 内动手：这个弹窗管理的对象是「现在在上下文里的行」，
//     已移出的行走压缩前后对比那一族，两族各管各的清单，越界改到对方就是静默串台。
//
// 展示副本（chat_events）的同步口径：messages 行与 chat_events 行 id 不同（cl 前缀 vs 消息 id），
// 没有外键互指；能配对上的最稳签名是 (session_id, role, created_at)——AppendMessageTx 落展示行时
// 原样带了消息行的 CreatedAt。按这个签名 best-effort 同步一条；配不上（历史行 / 签名碰撞）时
// 宁可展示副本保持原样，也不按 content 模糊匹配误伤同文的另一条气泡。

// contextMsgCols 「上下文消息管理」清单那一读的列集。
//
// 与 outOfContextCols 同一组名字（mapMessage 按列名取值，少 SELECT 的列落零值不落错位）：
// 弹窗要的是原文（content）加身份与体积，六坨 JSON 列一个格子都不显示。
const contextMsgCols = "id,session_id,task_id,role,source,source_name,content,name,tool_call_id,tokens,in_context,seq,created_at"

// ListInContextRows 列出这个会话当前**在上下文里**的行（in_context=1），按 seq 升序，带未截断原文。
//
// 与 ListContext 的分工：那一支服务组装请求（要整行，含 images/tool_calls/reasoning），
// 这一支只服务弹窗展示与逐条编辑——轻列清单，长会话不为六份没人看的 JSON 买单。
// 刻意不设条数上限：清单列不全，后面的「编辑/删除」就是对着半份名单操作。
func (d *ConversationDao) ListInContextRows(sessionID string) ([]*services.MessageRow, error) {
	if sessionID == "" {
		return nil, nil
	}
	return d.queryMessages(
		"SELECT "+contextMsgCols+" FROM messages WHERE session_id=? AND in_context=1 ORDER BY seq ASC",
		sessionID)
}

// UpdateMessageContent 编辑某条**在上下文里**的消息原文，并按新原文重算该行 tokens 估算。
// 调用方传入 tokens（统一口径 buildmessage.EstimateTokens，由 agent 层算——DAO 不引第二个估算器）。
//
// 范围三重限定：session_id（id 是客户端给的，必须圈死归属）+ id + in_context=1。
// 改不到（不存在 / 属别的会话 / 已被移出）返回 0，由调用方报「这条不在上下文里」而不是当成成功。
//
// 同一次 Exec 内 best-effort 同步 chat_events 展示副本（见文件头注释的配对签名）：
// 展示副本不同步，下一轮刷新后「模型看到的是新文、气泡还是旧文」，两份数据静默分叉——
// 这正是 AppendMessageTx 注释里点名要防的那类毛病。配不上不算失败：messages 是本体。
func (d *ConversationDao) UpdateMessageContent(sessionID, id, content string, tokens int) (int64, error) {
	if sessionID == "" || id == "" {
		return 0, nil
	}
	var changed int64
	err := d.ds.Exec(func(db *sql.DB) error {
		res, e := db.Exec(
			"UPDATE messages SET content=?, tokens=? WHERE session_id=? AND id=? AND in_context=1",
			content, tokens, sessionID, id)
		if e != nil {
			return e
		}
		n, _ := res.RowsAffected()
		changed = n
		if n == 0 {
			return nil // 没改到行：没有可同步的展示副本，也不报错
		}
		// 展示副本 best-effort：签名 (session_id, role, created_at) 取子查询限定一条，
		// 与 UpdateLastAssistantContent 同一个「子查询定位、命中几条算几条」的形态。
		if _, e := db.Exec(
			"UPDATE chat_events SET content=? WHERE id=("+
				"SELECT id FROM chat_events WHERE session_id=? AND role=("+
				"SELECT role FROM messages WHERE id=?) AND created_at=("+
				"SELECT created_at FROM messages WHERE id=?) ORDER BY seq ASC LIMIT 1)",
			content, sessionID, id, id); e != nil {
			// messages 是本体：副本同步失败只记后果不回滚，回滚会让「改了又像没改」。
			d.log.Error("同步 chat_events 展示副本失败 session=" + sessionID + " msg=" + id + ": " + e.Error())
		}
		return nil
	})
	if err != nil {
		return changed, err
	}
	return changed, nil
}

// DeleteMessagesHard 彻底删除点名的那些**在上下文里**的消息行（真 DELETE，不可逆），
// 并在同一 Exec 内尽力清掉它们的 chat_events 展示副本（同一配对签名，见文件头注释）。
// 返回真正删到的行数（点名了但不在上下文里的不计）；调用方负责把「不可逆」在界面侧做成二次确认。
//
// 单条与批量共用这一个口子：多选删除不是新语义，只是把同一件事做 N 次。因此它也必须在
// **一次** ds.Exec 里做完 —— 连接池只有一条连接、ds.Exec 本身不可重入，在 for 里再调单条版本
// 就是必然自锁（见 ds 的锁纪律）。逐条 DELETE 而不是拼 IN：免去 SQLite 变量上限的算术，
// 也让「删到几条」天然是逐条累计的精确值。
//
// 范围限定与 UpdateMessageContent 同三条：session_id + id + in_context=1——
// 这个入口删的是「上下文消息管理」清单里看得见的行；已移出的行连上下文都不进，
// 要清就整会话 ClearSession，不在这条路上半遮半掩地删。
func (d *ConversationDao) DeleteMessagesHard(sessionID string, ids []string) (int, error) {
	if sessionID == "" || len(ids) == 0 {
		return 0, nil
	}
	deleted := 0
	err := d.ds.Exec(func(db *sql.DB) error {
		for _, id := range ids {
			if id == "" {
				continue
			}
			// 先把配对签名读出来（role / created_at），删完主行就查不到了。
			var role string
			var createdAt int64
			if e := db.QueryRow(
				"SELECT role, created_at FROM messages WHERE session_id=? AND id=? AND in_context=1",
				sessionID, id).Scan(&role, &createdAt); e != nil {
				if e == sql.ErrNoRows {
					continue // 不存在 / 已移出：按「没删到」跳过，不是错误
				}
				return fmt.Errorf("查询待删消息失败 session=%s msg=%s: %w", sessionID, id, e)
			}
			res, e := db.Exec("DELETE FROM messages WHERE session_id=? AND id=? AND in_context=1", sessionID, id)
			if e != nil {
				return e
			}
			n, _ := res.RowsAffected()
			if n == 0 {
				continue
			}
			deleted += int(n)
			// 展示副本 best-effort 清理：签名碰撞（同一毫秒同角色两条）只清 seq 最小的一条，
			// 宁可少清一条也不误删同签名的另一条真气泡。
			if _, e := db.Exec(
				"DELETE FROM chat_events WHERE id=("+
					"SELECT id FROM chat_events WHERE session_id=? AND role=? AND created_at=? "+
					"ORDER BY seq ASC LIMIT 1)", sessionID, role, createdAt); e != nil {
				// 主行已删，副本清不掉只记后果不回滚：回滚会让「删了又没删」，比多留一条气泡糟。
				d.log.Error("清理 chat_events 展示副本失败 session=" + sessionID + " msg=" + id + ": " + e.Error())
			}
		}
		return nil
	})
	if err != nil {
		return deleted, err
	}
	return deleted, nil
}
