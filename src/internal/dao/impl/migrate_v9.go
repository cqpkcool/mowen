package impl

import (
	"github.com/mowen/mowen-go/src/internal/common"
)

// v9 就地迁移：把老快照表 compression_snapshots 的**历史累计**原地搬进新表 messages_compactions。
//
// 为什么必须搬而不是新建空表：面板上「自动压缩 N 次」是会话整个生命周期的累计值。
// 不搬就等于把所有老会话的计数清零——用户看到的不是「换了一张表」，而是「压缩突然不发生了」。
//
// 三步（本文件只做前两步，逐条审计表的停用与三张旧表的 DROP 排在后续阶段，见方案 §3.3）：
//  1. 建表由 schema-unified.sql 声明、ensureSchema 幂等完成，这里不再重复 CREATE；
//  2. 从 compression_snapshots 接管（同形状：一会话一行）；
//  3. 再从 context_compactions 补漏：那些从未记进快照的会话，按 session_id 聚合出累计次数，
//     **只补第 2 步没覆盖到的会话**（快照是权威，不覆盖已有值）。
//
// 幂等与不干扰真实读数：两条 INSERT 都带「该行不存在」的守卫（ON CONFLICT DO NOTHING / NOT EXISTS），
// 所以重复启动不会把真实提交写进去的读数换成搬迁值，已经压过的会话也不会被补第二遍。
//
// 已知口径瑕疵（有意不做换算）：last_estimated_chars 是老快照里的**估算体量**——名字带 chars，
// 但按现有注释在 token 模式下它就是 token 数，单位与新列不完全同源。它只会显示一次，
// 第一次真实提交即被覆盖，为它做换算反而更容易错得难看。
func (ds *DataStore) migrateV9() {
	log := common.LogOf("SqliteDataSource")
	if !ds.hasTable("messages_compactions") {
		// 新表没建出来（ensureSchema 失败已被上层报错），这里什么都不做，绝不半途写坏。
		return
	}

	// ── 第 2 步：compression_snapshots → messages_compactions ─────────────────
	// 老表没有外键，历史里可能留着会话已被删掉的孤儿行；新表带 ON DELETE CASCADE，
	// 因此只搬 worker_sessions 里还在的那些（否则整条 INSERT 被外键拦下，一条都进不去）。
	if ds.hasTable("compression_snapshots") {
		res, err := ds.db.Exec(
			"INSERT INTO messages_compactions(session_id,compress_count,est_after,threshold,updated_at) " +
				"SELECT s.session_id, s.count, s.last_estimated_chars, s.last_budget_chars, s.last_compressed_at " +
				"FROM compression_snapshots s " +
				"JOIN worker_sessions w ON w.id = s.session_id " +
				"ON CONFLICT(session_id) DO NOTHING")
		if err != nil {
			log.Errorf("迁移 v9 接管 compression_snapshots 失败: %v", err)
			return
		}
		// 第二次启动影响 0 行（行已在）：日志因此只在真正搬迁的那一次出现。
		if n, e := res.RowsAffected(); e == nil && n > 0 {
			log.Infof("迁移 v9：compression_snapshots 已就地接管为会话级用量行（%d 个会话）", n)
		}
	}

	// ── 第 3 步：context_compactions 补漏 ────────────────────────────────────
	// 只给「第 2 步没覆盖到的会话」补累计次数：逐条审计是压缩发生的证据，但它从无到有那批
	// 会话当时并没有写快照。逐条行的 run/node/round 与前后两份消息一律不搬——新表按裁定
	// 没有画布坐标，而逐条形状与整份请求形状不同，硬搬会污染面板的读法。
	if ds.hasTable("context_compactions") {
		res, err := ds.db.Exec(
			"INSERT INTO messages_compactions(session_id,compress_count,updated_at) " +
				"SELECT c.session_id, COUNT(CASE WHEN c.acted = 1 THEN 1 END), MAX(c.created_at) " +
				"FROM context_compactions c " +
				"JOIN worker_sessions w ON w.id = c.session_id " +
				"WHERE NOT EXISTS (SELECT 1 FROM messages_compactions m WHERE m.session_id = c.session_id) " +
				"GROUP BY c.session_id")
		if err != nil {
			log.Errorf("迁移 v9 从 context_compactions 补漏失败: %v", err)
			return
		}
		if n, e := res.RowsAffected(); e == nil && n > 0 {
			log.Infof("迁移 v9：已按逐条审计为 %d 个缺失会话补上累计压缩次数", n)
		}
	}
}
