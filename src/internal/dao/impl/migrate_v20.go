package impl

import (
	"github.com/mowen/mowen-go/src/internal/common"
)

// migrateV20 删除评审委员会遗留的六张表。
//
// 评审功能（评审员 / 评审周期 / 裁决）已整体退役：src/internal/reviewer 整包删除，
// web 侧委员会面板与 15 条路由同批摘除，schema-unified.sql 也不再声明这些表。
// 存量库里它们还在，所以这里按「先子后父」逐个 DROP：
//
//	reviewer_messages    → 引用 reviewer_runs / reviewers
//	reviewer_decisions   → 引用 reviewer_runs / reviewers
//	reviewer_runs        → 引用 reviewers
//	task_review_verdicts → 引用 task_review_cycles
//	task_review_cycles
//	reviewers
//
// 顺序硬要求：子表先删。反过来在开外键的库上会撞 FOREIGN KEY constraint（或被级联删掉父行后
// 子表悬空），而这里的每一步都是 DROP TABLE —— 没有「删错了还能回滚」的余地。
//
// 幂等：每张表都过 hasTable 守卫，二次执行与全新库均为零操作（新库由 .sql 不再建它们）。
// 外键：与 v12 同做法，迁移期间 PRAGMA foreign_keys=OFF，避免 DROP 触发整库检查并报无关违约。
func (ds *DataStore) migrateV20() {
	log := common.LogOf("SqliteDataSource")

	if _, err := ds.db.Exec("PRAGMA foreign_keys=OFF"); err != nil {
		log.Errorf("迁移 v20 关闭外键失败: %v", err)
		return
	}
	defer func() {
		if _, err := ds.db.Exec("PRAGMA foreign_keys=ON"); err != nil {
			log.Errorf("迁移 v20 恢复外键失败: %v", err)
		}
	}()

	for _, t := range []string{
		"reviewer_messages", "reviewer_decisions", "reviewer_runs",
		"task_review_verdicts", "task_review_cycles", "reviewers",
	} {
		if !ds.hasTable(t) {
			continue
		}
		if _, err := ds.db.Exec("DROP TABLE IF EXISTS " + t); err != nil {
			log.Errorf("迁移 v20 删表失败 %s: %v", t, err)
			return
		}
		log.Infof("迁移 v20：已删除退役表 %s", t)
	}
}
