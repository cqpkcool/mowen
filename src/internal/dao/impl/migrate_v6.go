package impl

import (
	"github.com/mowen/mowen-go/src/internal/common"
)

// v6 就地迁移：删除团队模块的两张表。
//
// 为什么删：团队编排实为「同一句需求群发给每个成员 + manager 汇总一遍」，
// 与画布（agentloop）的多节点编排重复，且不具备画布的任何可见性
// （运行态不落库、无进度、无轨迹、无工具接入）。整个模块连同前端弹窗一并移除，
// 表随之删除——留着两张无人读写的表就是「声明与实态漂移」的起点。
//
// 顺序：先子表 team_members（它对 teams / workers 各有一个外键），再父表 teams。
// 索引 idx_team_members_worker_id 随表一起消失，无需单独 DROP。
//
// 幂等：每一步都有 hasTable 守卫，二次执行与全新库均为零操作。
func (ds *DataStore) migrateV6() {
	log := common.LogOf("SqliteDataSource")

	// 删父表会临时打破 team_members 的外键引用，迁移期间关闭外键（与 v5 同法）。
	if _, err := ds.db.Exec("PRAGMA foreign_keys=OFF"); err != nil {
		log.Errorf("迁移 v6 关闭外键失败: %v", err)
		return
	}
	defer func() {
		if _, err := ds.db.Exec("PRAGMA foreign_keys=ON"); err != nil {
			log.Errorf("迁移 v6 恢复外键失败: %v", err)
		}
	}()

	for _, t := range []string{"team_members", "teams"} {
		if !ds.hasTable(t) {
			continue
		}
		if _, err := ds.db.Exec("DROP TABLE IF EXISTS " + t); err != nil {
			log.Errorf("迁移 v6 删表失败 %s: %v", t, err)
			return
		}
		log.Infof("迁移 v6：已删除团队模块的表 %s", t)
	}
}
