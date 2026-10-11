package impl

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

const archiveCols = "id,session_id,seq,kind,tool_call_id,tool_name,args_brief,content,entities,is_error,size,created_at"

// errArchiveSeqClash 是「(session_id, seq) 撞号」的内部哨兵。
//
// 为什么要单独认出来：seq 现在是唯一索引的一列（见 schema 的 uq_context_archives_session_id_seq），
// 撞号会被 SQLite 直接拒绝。而 ds.Exec 会把这类错误翻译成人畜无害的「资源名称已存在」并且
// **不包装原始错误**，调用方拿 errors.Is 认不出来——于是副仓那一行会静默消失。
// 撞号在这里是可恢复的（重新取号即可），所以本方法走 ds.ExecTx：它的错误不做翻译，哨兵原样返回。
var errArchiveSeqClash = errors.New("context_archives seq clash")

// archiveSeqRetries 取号冲突后的重试次数。3 次是刻意的小数：单进程内 ds.mu 已把
// 「取号 → 插入」串成一次临界区，撞号只可能来自另一个进程/外部写者，真到那一步重试几次都不够，
// 反过来重试太多会把工具主流程拖住——副仓是增强能力，不是主链路依赖（fail-open 红线）。
const archiveSeqRetries = 3

// AppendArchive 落一份工具输出原文**到无损副仓**（防失忆 C1）。
//
// 并发契约（与 AppendMessage 同源教训）：「父行校验 → 取 MAX(seq) → INSERT」必须在
// **同一次临界区**内完成，ds.mu 只保证单个 Exec/ExecTx 原子，三次独立 Exec 会因
// 「读-算-写」非原子而产出重复 seq。今天重复 seq 不再只是难看：它会让 ListArchiveAfter 的
// 增量窗口吞掉后写的那一行，所以 (session_id, seq) 已升为唯一索引，撞号在此重试取号。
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
	// clashes 记「撞了几次号」：最后一次仍撞就要报错，绝不能走到 return 静默结束。
	clashes := 0
	for attempt := 0; attempt < archiveSeqRetries; attempt++ {
		err := d.appendArchiveOnce(r, kind)
		switch {
		case err == nil:
			if clashes > 0 {
				d.log.Warn("副仓取号重试 " + strconv.Itoa(clashes) + " 次后落库 sessionId=" + r.SessionID)
			}
			return
		case errors.Is(err, errSkipNoParent):
			d.log.Warn("跳过副仓落库：会话父行不存在 sessionId=" + r.SessionID)
			return
		case errors.Is(err, errArchiveSeqClash):
			clashes++
			r.Seq = 0 // 让下一次临界区重新取 MAX+1
			continue
		default:
			d.log.Error("副仓落库失败 sessionId=" + r.SessionID + " tool=" + r.ToolName + ": " + err.Error())
			return
		}
	}
	d.log.Error("副仓落库失败 sessionId=" + r.SessionID + " tool=" + r.ToolName +
		": 取号连续冲突 " + strconv.Itoa(clashes) + " 次，本条原文未入库")
}

func (d *ConversationDao) appendArchiveOnce(r *services.ContextArchiveRow, kind string) error {
	return d.ds.ExecTx(func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRow(
			"SELECT 1 FROM worker_sessions WHERE id=? LIMIT 1", r.SessionID).Scan(&exists); err != nil {
			if err == sql.ErrNoRows {
				return errSkipNoParent
			}
			return fmt.Errorf("校验会话父行失败: %w", err)
		}
		if r.Seq <= 0 {
			var mx int
			if err := tx.QueryRow(
				"SELECT COALESCE(MAX(seq),0) FROM context_archives WHERE session_id=?", r.SessionID).Scan(&mx); err != nil {
				return fmt.Errorf("读取副仓最大 seq 失败: %w", err)
			}
			r.Seq = mx + 1
		}
		_, e := tx.Exec(
			"INSERT INTO context_archives("+archiveCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?)",
			r.ID, r.SessionID, r.Seq, kind, orEmpty(r.ToolCallID), orEmpty(r.ToolName), orEmpty(r.ArgsBrief),
			r.Content, orEmpty(r.Entities), boolToInt(r.IsError), r.Size, r.CreatedAt)
		if e != nil && isArchiveSeqClash(e) {
			return errArchiveSeqClash
		}
		return e
	})
}

// isArchiveSeqClash 判定驱动层错误是不是「副仓那一列的同号冲突」，而不是主键 id 冲突。
// 两者都得区分开：id 冲突是真的写坏了（重试只会再撞一次），seq 冲突是有人在同一号上抢先。
func isArchiveSeqClash(err error) bool {
	msg := strings.ToLower(err.Error())
	if !strings.Contains(msg, "unique constraint failed") {
		return false
	}
	return strings.Contains(msg, "session_id") && strings.Contains(msg, "seq")
}

// ListArchive 某会话的副仓条目（按 seq 升序）。limit<=0 表示不限。
// 注意：调用方（按需回捞工具）应对结果规模负责——本方法不做隐式截断。
//
// 每轮注入那条路不要用它：用 ListArchiveAfter 只要新行，见那里的说明。
func (d *ConversationDao) ListArchive(sessionID string, limit int) ([]*services.ContextArchiveRow, error) {
	return d.listArchive(sessionID, 0, limit)
}

// ListArchiveAfter 只取 seq > sinceSeq 的条目（召回缓存的增量口）。
//
// sinceSeq<=0 时等价于「全档」——重建路径刻意也走这里，而不是回头调无窗口的 ListArchive：
// 两条路共用同一条 SQL 与同一次扫描，差别只在有没有 `seq > ?` 这一句，
// 少一处「换个方法名就把上限弄丢了」的漂移空间。
func (d *ConversationDao) ListArchiveAfter(sessionID string, sinceSeq int) ([]*services.ContextArchiveRow, error) {
	return d.listArchive(sessionID, sinceSeq, 0)
}

func (d *ConversationDao) listArchive(sessionID string, sinceSeq, limit int) ([]*services.ContextArchiveRow, error) {
	if sessionID == "" {
		return nil, nil
	}
	var out []*services.ContextArchiveRow
	err := d.ds.Exec(func(db *sql.DB) error {
		q := "SELECT " + archiveCols + " FROM context_archives WHERE session_id=?"
		args := []any{sessionID}
		if sinceSeq > 0 {
			q += " AND seq>?"
			args = append(args, sinceSeq)
		}
		q += " ORDER BY seq ASC"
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

// ArchiveStat 副仓的三个廉价读数：最小 seq、最大 seq、行数；取不到时**回错误**。
//
// 三条都走 (session_id, seq) 那个唯一索引，不碰 content。为什么必须是**三个**：
//   - 只看 MAX(seq) 判断不了「一个字没动」——中间删掉一行（清理副仓、复用同一个会话 id）
//     既不改变最大值、也不影响下一轮的追加，缓存就会永久留着已经消失的原文；
//   - 没有 MIN(seq) 就分不清「掉的是头」还是「掉的是中间」：只能一律整档重读，
//     而头部淘汰正是每会话上限生效后的常态动作（见 PruneArchiveBefore）。
//     有了它，缓存可以只丢掉 seq < minSeq 的那几条，不重建。
//
// 为什么第四个返回值必须有，而不是「出错就把三个数留成 0」：这三颗数是调用方的**判据**，
// 不是给人看的读数。全 0 在库里是一个合法状态（这个会话确实一条归档都没有），于是
// 「读不出来」会伪装成「副仓为空」——而调用方那句「副仓一个字没动」的短路恰好在缓存也为空时
// 成立，那一轮就一次行都不读、整块 [召回记忆] 缺席，日志里一个字都没有。
// 失败必须和空档在返回值上就可分，调用方才有资格决定「这一轮我什么都不知道，缓存原样留着」。
//
// 这里只回错误、不重复记日志，与本文件那两支读口同一口径（回了错误的由承担后果的一方出声；
// 只有返回 void 的 AppendArchive 才必须自己记——否则失败根本无处可寻）。
func (d *ConversationDao) ArchiveStat(sessionID string) (minSeq, maxSeq, count int, err error) {
	if sessionID == "" {
		return 0, 0, 0, nil
	}
	err = d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow(
			"SELECT COALESCE(MIN(seq),0), COALESCE(MAX(seq),0), COUNT(*) FROM context_archives WHERE session_id=?",
			sessionID).Scan(&minSeq, &maxSeq, &count)
	})
	if err != nil {
		// 三个数一律回 0：半途 Scan 写过哪几个不算数，别把半截读数递给判据。
		return 0, 0, 0, err
	}
	return minSeq, maxSeq, count, nil
}

// DropArchiveSession 清掉某会话的**全部**副仓行，返回删掉的行数。
//
// 为什么单开一支，而不是让调用方用 ClearSession：ClearSession 连 messages / 用量行一起清，
// 那是「原地清空会话」的口径；「删除会话」这一侧目前只被授权清副仓（messages 归谁还没裁定，
// 见 docs/memory-system-analysis.md 第十四节 D-9）。把两者合在一支里就等于替别人做了那个决定。
//
// 为什么非有这一支不可：会话删除走的是**软删**（保留父行，避免与在途落库并发触发外键错误），
// 而默认会话 id 是确定性的（common.DefaultSession = "default-"+workerID），
// WorkerSessionDao.Ensure 又会把软删的行复活——于是删掉的会话的原始工具输出会被下一次聊天
// 原样召回进 [召回记忆]。用户看到的是「我删了那个会话，模型还在引用它里面的东西」。
//
// 空 sessionID 一律不动手：那条 SQL 少了 WHERE 就是全表 DELETE，不能由一个缺失的参数触发。
func (d *ConversationDao) DropArchiveSession(sessionID string) (int, error) {
	if sessionID == "" {
		return 0, nil
	}
	var n int
	err := d.ds.Exec(func(db *sql.DB) error {
		res, e := db.Exec("DELETE FROM context_archives WHERE session_id=?", sessionID)
		if e != nil {
			return e
		}
		affected, e2 := res.RowsAffected()
		if e2 != nil {
			return e2
		}
		n = int(affected)
		return nil
	})
	if err != nil {
		return 0, err
	}
	if n > 0 {
		d.log.Info("副仓随会话删除 sessionId=" + sessionID + " 删 " + strconv.Itoa(n) + " 行")
	}
	return n, nil
}

// PruneArchiveBefore 按 seq 从旧到新淘汰该会话副仓的**连续头部**（seq < cutSeq 的行），
// 返回实际删掉的行数。
//
// 只删连续头部这一刀切法是刻意的，不是偷懒：增量加载的判据（loadArchive）建立在
// 「被清掉的只能是最新 n 条之外的前缀」之上。跳过中间某条（比如「保留所有 is_error 行」）
// 会让缓存里留下一个已经消失的 seq，判据算不出差额，每一轮都得整档重读——
// 那正是本条治理要消灭的形状。
//
// cutSeq<=1 一律不动手：seq 从 1 起，那个值意味着「全清」，而这种规模的一次性蒸发
// 只应该来自 ClearSession（连带会话一起删），不应该来自配额淘汰。
func (d *ConversationDao) PruneArchiveBefore(sessionID string, cutSeq int) (int, error) {
	if sessionID == "" || cutSeq <= 1 {
		return 0, nil
	}
	var n int
	err := d.ds.Exec(func(db *sql.DB) error {
		res, e := db.Exec("DELETE FROM context_archives WHERE session_id=? AND seq<?", sessionID, cutSeq)
		if e != nil {
			return e
		}
		affected, e2 := res.RowsAffected()
		if e2 != nil {
			return e2
		}
		n = int(affected)
		return nil
	})
	if err != nil {
		return 0, err
	}
	if n > 0 {
		d.log.Info("副仓配额淘汰 sessionId=" + sessionID + " 删 seq<" + strconv.Itoa(cutSeq) +
			" 共 " + strconv.Itoa(n) + " 行")
	}
	return n, nil
}
