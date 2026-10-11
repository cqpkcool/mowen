package impl

import (
	"github.com/mowen/mowen-go/src/internal/common"
)

// v12 就地迁移：删除两张「声明还在、没人读写」的表。
//
//   - compression_snapshots：会话级压缩快照。internal/compression 包与它的读写适配器早已整体
//     删除，退场时它无读者也无写者；历史累计由 migrateV9 原地接管进 messages_compactions，
//     所以 /context-usage 面板读数不受影响。
//   - todos：待办清单。写方只有 todo_write 一处，而**读方为零** —— 待办的显示面与压缩链路
//     一律从 messages.tool_calls 现推（见 internal/compaction/todo_ledger.go）。
//     工具本身保留，只是清单的存储回归它本来的样子：那条 tool_call 消息。
//
// 顺序硬要求：本迁移必须排在 migrateV9 **之后**。v9 是这张老表的最后一个读者，
// 排在它前面等于把还没接管的历史直接删掉 —— 那是不可回滚的数据损失，不是清理。
//
// 幂等：每一步都有 hasTable 守卫，二次执行与全新库均为零操作。
// 外键：两张都是子表（各自引用 worker_sessions），删子表不会打破任何引用，
// 但仍按 v6 的做法在迁移期间关掉外键，避免 sqlite 在 DROP 时做整库检查而报无关的违约。
func (ds *DataStore) migrateV12() {
	log := common.LogOf("SqliteDataSource")

	if _, err := ds.db.Exec("PRAGMA foreign_keys=OFF"); err != nil {
		log.Errorf("迁移 v12 关闭外键失败: %v", err)
		return
	}
	defer func() {
		if _, err := ds.db.Exec("PRAGMA foreign_keys=ON"); err != nil {
			log.Errorf("迁移 v12 恢复外键失败: %v", err)
		}
	}()

	for _, t := range []string{"todos", "compression_snapshots"} {
		if !ds.hasTable(t) {
			continue
		}
		if _, err := ds.db.Exec("DROP TABLE IF EXISTS " + t); err != nil {
			log.Errorf("迁移 v12 删表失败 %s: %v", t, err)
			return
		}
		log.Infof("迁移 v12：已删除无人读写的表 %s", t)
	}
}
