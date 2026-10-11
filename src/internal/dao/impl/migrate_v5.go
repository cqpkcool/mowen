package impl

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
)

// v5 就地迁移：删冗余表 + 表/列改名 + 索引规范化。在 ensureSchema 之前执行。
//
// 为什么必须在 ensureSchema 之前：ensureSchema 会 CREATE TABLE IF NOT EXISTS 建出全部 v5 新名的空表，
// 之后 ALTER TABLE … RENAME TO 就无处落点（目标名已被占用）。故本迁移必须是打开库后的第一步。
//
// 幂等：每一步都有 hasTable / hasColumn 守卫，改名完成后再次执行为零操作；
// 全新库（没有任何表）执行本迁移同样为零操作。
//
// 有意保留的例外：
//   - 外键约束名（fk_ws_worker / fk_srv_cycle / …）不改。约束名不参与任何查询与界面，
//     改名却要重建全表，且会让「就地迁移来的库」与 schema-unified.sql 的声明不再一致，收益为零、风险极高。
//     SQLite 在 RENAME TO 时会自动改写子表 REFERENCES 子句里的表名（已实测），外键仍然生效。
//   - v21 之前的遗留表（studios / studio_personas / reviewer_assignments）不做 DROP，
//     理由与 call_trace 相同：残留表无害，而 DROP 会让仍带 studio_id 外键的子表在写入时
//     报 "no such table" ——把可选的清理变成必然的故障。
//     代价：v21 之前、且 studio_id（NOT NULL 无默认值）尚未删除的极老库，迁移后写评审周期会因
//     该列缺值报错。本机库早已过了 v21（实测三张表均无 studio_id），故不再为此保留一段重建逻辑；
//     真遇到这种库，按报错列名 ALTER 掉那一列即可。
func (ds *DataStore) migrateV5() {
	log := common.LogOf("SqliteDataSource")

	// 迁移期间关闭外键：改名/删表会临时打破引用完整性，结束再恢复并自检。
	if _, err := ds.db.Exec("PRAGMA foreign_keys=OFF"); err != nil {
		log.Errorf("迁移 v5 关闭外键失败: %v", err)
		return
	}
	defer func() {
		if _, err := ds.db.Exec("PRAGMA foreign_keys=ON"); err != nil {
			log.Errorf("迁移 v5 恢复外键失败: %v", err)
		}
	}()

	// ---- 1. 删冗余表（子表先删，避免留下指向已删父表的外键）----
	for _, t := range []string{"team_run_items", "team_runs", "studio_review_artifacts", "sampling"} {
		if !ds.hasTable(t) {
			continue
		}
		if _, err := ds.db.Exec("DROP TABLE IF EXISTS " + t); err != nil {
			log.Errorf("迁移 v5 删表失败 %s: %v", t, err)
			return
		}
		log.Infof("迁移 v5：已删除零消费方的表 %s", t)
	}

	// ---- 2. 表改名（先父后子；SQLite 会自动改写子表 REFERENCES 里的表名）----
	renames := []struct{ old, new string }{
		{"chat_log", "chat_events"},                        // 既装聊天行也装轨迹行：log 名不副实
		{"round_trace", "round_traces"},                    // 复数
		{"context_archive", "context_archives"},            // 复数
		{"context_compression", "compression_snapshots"},   // 它存的是快照，不是压缩流
		{"global_default_model", "model_defaults"},         // 去 global_ 前缀，与 model_configs 成对
		{"studio_review_cycles", "task_review_cycles"},     // 去 studio 品牌：v21 起评审按 task/worker 归属
		{"studio_review_verdicts", "task_review_verdicts"}, // 同上
		{"worker_agentloop", "agentloop_graphs"},           // 它是「一张图」实体，不是 workers 的属性附表
	}
	for _, r := range renames {
		if !ds.hasTable(r.old) || ds.hasTable(r.new) {
			continue // 已迁移 / 老库里本就没有
		}
		if _, err := ds.db.Exec("ALTER TABLE " + r.old + " RENAME TO " + r.new); err != nil {
			log.Errorf("迁移 v5 表改名失败 %s→%s: %v", r.old, r.new, err)
			return
		}
		log.Infof("迁移 v5：表 %s → %s", r.old, r.new)
	}

	// ---- 3. 列改名（_json 后缀补齐 + 时间戳统一 ended_at / last_compressed_at）----
	// 前提：被改名的列都不在任何索引里（v5 已核对），否则 SQLite 会拒绝或留下悬空索引。
	colRenames := []struct {
		table, old, new string
	}{
		{"workers", "model_config", "model_config_json"},
		{"workers", "memory_config", "memory_config_json"},
		{"workers", "config", "config_json"},
		{"messages", "images", "images_json"},
		{"messages", "attachments", "attachments_json"},
		{"messages", "trace", "trace_json"},
		{"todos", "metadata", "metadata_json"},
		{"tasks", "finished_at", "ended_at"},
		{"task_review_cycles", "finished_at", "ended_at"},
		{"compression_snapshots", "last_at", "last_compressed_at"},
	}
	for _, c := range colRenames {
		if !ds.hasTable(c.table) || ds.hasColumn(c.table, c.new) || !ds.hasColumn(c.table, c.old) {
			continue
		}
		stmt := "ALTER TABLE " + c.table + " RENAME COLUMN " + c.old + " TO " + c.new
		if _, err := ds.db.Exec(stmt); err != nil {
			log.Errorf("迁移 v5 列改名失败 %s.%s→%s: %v", c.table, c.old, c.new, err)
			return
		}
		log.Infof("迁移 v5：列 %s.%s → %s", c.table, c.old, c.new)
	}

	// ---- 4. 索引规范化：删掉所有不在 v5 索引集内的显式索引 ----
	// 表/列改名不会改索引名，故历史简称（idx_ws_* / idx_src_task / idx_rr_* / …）会一直留着。
	// 这里按「白名单外即删」一次性收口：v5 的建索引动作交给紧随其后的 ensureSchema（幂等重建）。
	dropped := 0
	for _, name := range ds.legacyIndexNames() {
		if _, err := ds.db.Exec("DROP INDEX IF EXISTS " + name); err != nil {
			log.Errorf("迁移 v5 删索引失败 %s: %v", name, err)
			continue
		}
		dropped++
	}
	if dropped > 0 {
		log.Infof("迁移 v5：已清理 %d 个历史命名索引（由 schema 按 idx_<表>_<列> 重建）", dropped)
	}

	// ---- 5. 引用完整性自检（只报告，不改数据）----
	var bad int
	if err := ds.db.QueryRow("SELECT COUNT(*) FROM pragma_foreign_key_check").Scan(&bad); err != nil {
		log.Errorf("迁移 v5 外键自检失败: %v", err)
	} else if bad > 0 {
		log.Errorf("迁移 v5 后存在 %d 条外键违约行，请用 PRAGMA foreign_key_check 排查", bad)
	}
}

// legacyIndexNames 列出当前库中「不属于 v5 规范集」的显式索引名。
// 隐式索引（主键 / UNIQUE 的 sqlite_autoindex_*）的 sql 为 NULL，天然不在结果里、也不可 DROP。
func (ds *DataStore) legacyIndexNames() []string {
	rows, err := ds.db.Query("SELECT name FROM sqlite_master WHERE type='index' AND sql IS NOT NULL")
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			continue
		}
		if _, canonical := v5IndexSet[strings.ToLower(name)]; !canonical {
			out = append(out, name)
		}
	}
	return out
}

// v5IndexSet schema-unified.sql 声明的全部索引名（单一事实来源的镜像，二者由契约测试互校）。
var v5IndexSet = func() map[string]struct{} {
	names := []string{
		"idx_worker_sessions_worker_id_updated_at",
		"idx_messages_session_id_seq",
		"idx_messages_session_id_in_context",
		"idx_chat_events_session_id_seq",
		"idx_chat_events_session_id_guid",
		"idx_chat_events_task_id",
		"idx_round_traces_session_id",
		"idx_round_traces_trace_id",
		"idx_round_traces_task_id",
		"idx_role_presets_sort_order",
		"idx_model_configs_sort_order",
		"idx_tasks_worker_id_session_id_status_seq",
		"idx_tasks_status",
		"idx_tasks_root_task_id",
		"idx_task_review_cycles_task_id",
		"idx_task_review_cycles_worker_id",
		"idx_task_review_verdicts_cycle_id",
		"idx_reviewers_worker_id",
		"idx_reviewer_runs_worker_id",
		"idx_reviewer_runs_task_id",
		"idx_reviewer_messages_run_id",
		"idx_reviewer_decisions_run_id",
		"idx_reviewer_decisions_worker_id",
		"idx_agentloop_nodes_worker_id",
		"idx_agentloop_edges_worker_id",
		"idx_agentloop_edges_from_node",
		"idx_agentloop_runs_worker_id",
		"idx_agentloop_node_runs_run_id",
		"uq_context_archives_session_id_seq",
		"idx_context_compactions_session_id",
		"idx_knowledge_bases_worker_id_name",
		"idx_knowledge_docs_kb_id_source_path",
	}
	m := make(map[string]struct{}, len(names))
	for _, n := range names {
		m[strings.ToLower(n)] = struct{}{}
	}
	return m
}()
