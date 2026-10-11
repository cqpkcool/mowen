package impl

import (
	"github.com/mowen/mowen-go/src/internal/common"
)

// v15 就地迁移：把 context_archives 里重复的 (session_id, seq) 重新编号，为唯一索引让路。
//
// 为什么必须先renumber而不是删重复行：这张表存的是**未被截断的工具输出原文**（防失忆 C1），
// 删一行就等于永久失去那段原文——而这正是它相对 messages 表唯一的存在理由。
// 重复 seq 是历史形状的产物（早期 AppendArchive 把「取 MAX(seq) → INSERT」拆成三次独立 Exec，
// 临界区只锁住每一次，读-算-写整体并不原子；另有一些行直接落到了 DEFAULT 0 上）。
// 重编号保留每一行，只把它们排回「按 created_at、插入顺序」的单调序。
//
// 为什么必须在 ensureSchema **之前**：紧随其后的 schema 会 CREATE UNIQUE INDEX（同名跳过救不了我们，
// 那个历史非唯一索引早被 migrateV5 按白名单外即删清掉了）。存量重复没清干净时，
// 建索引会直接报错、NewDataStore 整个失败——库打不开比慢一点严重得多。
//
// 幂等 + 常态零成本：判据是「有没有会话存在重复 seq」，那一条 GROUP BY 完全由
// (session_id, seq) 索引覆盖（不回表、不碰 content）。没有重复的库（含全新库）一次 UPDATE 都不发。
//
// 代价（说清楚）：被重编号的会话，其 seq 与旧的「第 N 次工具输出」读数会整体后移。
// seq 只在进程内的召回缓存里被当作增量窗口用（重启即清空），且相对顺序按 created_at 保持，
// 所以除了「召回块里显示的序号数字」以外没有别的读者。
func (ds *DataStore) migrateV15() {
	log := common.LogOf("SqliteDataSource")

	if !ds.hasTable("context_archives") {
		return // 全新库：表还没被 ensureSchema 建出来，无事可做
	}
	dupSessions, err := ds.sessionsWithDuplicateArchiveSeq()
	if err != nil {
		// 不往下走：重复还在，唯一索引建不出来，此刻重编号只会把故障推迟到 ensureSchema。
		log.Errorf("迁移 v15 查重失败，副仓唯一索引本轮无法建立: %v", err)
		return
	}
	if len(dupSessions) == 0 {
		return
	}
	renumbered := 0
	for _, sid := range dupSessions {
		n, err := ds.renumberArchiveSeq(sid)
		if err != nil {
			log.Errorf("迁移 v15 重编号失败 sessionId=%s: %v", sid, err)
			continue
		}
		renumbered += n
	}
	if renumbered > 0 {
		log.Infof("迁移 v15：%d 个会话存在重复副仓 seq，已按时间序重编号 %d 行（零删除）", len(dupSessions), renumbered)
	}
}

// sessionsWithDuplicateArchiveSeq 列出「同一会话里某个 seq 出现了两次以上」的会话 id。
// 这条查询的三列（session_id / seq）全在索引里，SQLite 不必回表。
func (ds *DataStore) sessionsWithDuplicateArchiveSeq() ([]string, error) {
	rows, err := ds.db.Query(
		"SELECT session_id FROM context_archives GROUP BY session_id, seq HAVING COUNT(*)>1")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var sid string
		if err := rows.Scan(&sid); err != nil {
			return nil, err
		}
		out = append(out, sid)
	}
	return out, rows.Err()
}

// renumberArchiveSeq 把某会话的副仓按 (created_at, rowid) 顺序重排成 1..n，返回改写了几行。
//
// 只在「该会话确实有重复」时被调用，所以读全量行是可接受的例外（不是热路径）。
// 读的时候只取 rowid + created_at 两列：rowid 是更新句柄，created_at 决定新序；
// content 一次都不进内存——存量库里那可能是一整段被截断前的终端输出。
func (ds *DataStore) renumberArchiveSeq(sessionID string) (int, error) {
	rows, err := ds.db.Query(
		"SELECT rowid FROM context_archives WHERE session_id=? ORDER BY created_at ASC, rowid ASC", sessionID)
	if err != nil {
		return 0, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	changed := 0
	for i, id := range ids {
		want := i + 1
		var cur int
		if err := ds.db.QueryRow("SELECT seq FROM context_archives WHERE rowid=?", id).Scan(&cur); err != nil {
			return changed, err
		}
		if cur == want {
			continue // 已经在这个位子上：不动它，二次执行因此是零操作
		}
		if _, err := ds.db.Exec("UPDATE context_archives SET seq=? WHERE rowid=?", want, id); err != nil {
			return changed, err
		}
		changed++
	}
	return changed, nil
}
