package impl

import (
	"github.com/mowen/mowen-go/src/internal/common"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// v18PresetLoopTypeBackfill 一次性把两张**非内置**存量预设对齐到它们本来就该配的画布类型。
//
// 为什么只有这两条、为什么不走 EnsureBuiltIns：
//   - 内置那三张（工作助手 / 开发员 / 智能体管理）的类型写在 BuiltInRolePresets() 里，
//     由 RolePresetDao.EnsureBuiltIns 的对齐式播种补。这张表碰它们就是两个写者抢同一列，
//     谁后跑谁赢，账面说不清。
//   - 这两张是用户自建行（built_in=0）。EnsureBuiltIns 有条铁律「只碰 built_in=1 的行」，
//     为补两行去开「按名字改用户自建行」的口子，等于把那条铁律作废——它会连带保护用户
//     自建的其它每一个预设。所以一次性数据对齐留在迁移里，播种的边界一个字不动。
//
// 为什么是「按名字」这种看起来不严谨的身份：这两行没有固定 ID 可认（自建行走随机 ID），
// 名字是库里唯一能认出它们的列，而 name 上有 UNIQUE 约束，所以一个名字至多命中一行。
var v18PresetLoopTypeBackfill = []struct{ name, loopType string }{
	{"前端开发", loopdao.LoopTypeE2ETest},
	{"文档管理", loopdao.LoopTypeWordDoc},
}

// migrateV18 就地补写 role_presets.loop_type 的存量值。
//
// 必须排在 ensureSchema **之后**：loop_type 这一列由 .sql 声明、由 ensureColumn 在存量库上补出来，
// 两者都跑完才有列可写；排在前面会直接撞上「no such column」。
//
// 幂等 + 常态零成本：UPDATE 的 WHERE 带着「这一列仍为空」那条条件，所以只有「这一列从来没被填过」的行会被写。
// 用户后来在「编辑」里自己选过类型的行（包括把类型改回不表态又存成非空值的行）一律不动，
// 二次启动是零操作。命中 0 行不报错——全新库里这两张预设根本不存在。
func (ds *DataStore) migrateV18() {
	logger := common.LogOf("SqliteDataSource")
	if !ds.hasTable("role_presets") {
		return // 全新库：表还没被 ensureSchema 建出来，无事可做
	}
	backfilled := 0
	for _, e := range v18PresetLoopTypeBackfill {
		res, err := ds.db.Exec(
			"UPDATE role_presets SET loop_type=? WHERE name=? AND built_in=0 AND loop_type=''",
			e.loopType, e.name)
		if err != nil {
			logger.Errorf("迁移 v18 回填预设画布类型失败 name=%s: %v", e.name, err)
			continue
		}
		if n, _ := res.RowsAffected(); n > 0 {
			backfilled += int(n)
		}
	}
	if backfilled > 0 {
		logger.Infof("迁移 v18：%d 张存量自建预设已按名字补上建议画布类型（内置那三张走播种，不经此处）", backfilled)
	}
}
