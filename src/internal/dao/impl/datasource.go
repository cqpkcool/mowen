// Package impl 持久化层实现：SQLite 连接 / schema 管理 / 行映射器 / 各 DAO 实现。
package impl

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao/embed"

	_ "modernc.org/sqlite"
)

// schemaPath 标记当前 schema 版本（仅用于日志提示）。
const schemaVersion = "4"

// DataStore 持久化层：SQLite 连接与 schema 管理。
//
// 并发策略：SQLite 是单写者。本类持有单一共享连接池（MaxOpenConns=1）并对所有访问加锁串行化，
// 换来「绝不 SQLITE_BUSY / database is locked」的确定性；本地单用户场景下吞吐足够。
// 同时开启 WAL 与 busy_timeout 兜底外部进程（如 sqlite3 CLI）的并发访问。
type DataStore struct {
	dbPath string
	db     *sql.DB
	mu     sync.Mutex
}

// NewDataStore 打开（或创建）SQLite 库，执行 schema 与迁移。
func NewDataStore(dbPath string) (*DataStore, error) {
	abs, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, common.ErrInternal("解析数据库路径失败: "+dbPath, err)
	}
	abs = filepath.Clean(abs)
	if parent := filepath.Dir(abs); parent != "" {
		if mkErr := os.MkdirAll(parent, 0o755); mkErr != nil {
			return nil, common.ErrInternal("创建数据库目录失败: "+parent, mkErr)
		}
	}
	dsn := "file:" + abs + "?_pragma=busy_timeout(8000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, common.ErrInternal("打开 SQLite 失败: "+abs, err)
	}
	db.SetMaxOpenConns(1)
	ds := &DataStore{dbPath: abs, db: db}
	if err = ds.ensureSchema(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err = ds.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	common.LogOf("SqliteDataSource").Infof("SQLite 就绪: %s (schema v%s)", abs, schemaVersion)
	return ds, nil
}

// DBPath 返回数据库绝对路径。
func (ds *DataStore) DBPath() string { return ds.dbPath }

// Close 关闭连接池。
func (ds *DataStore) Close() error {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	if ds.db != nil {
		return ds.db.Close()
	}
	return nil
}

// Exec 在共享连接上串行执行一段数据库操作。
func (ds *DataStore) Exec(fn func(*sql.DB) error) error {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	if err := fn(ds.db); err != nil {
		return translateErr(err)
	}
	return nil
}

// ------------------------------------------------------------ schema

func (ds *DataStore) ensureSchema() error {
	for _, stmt := range splitStatements(embed.SchemaSQL) {
		if _, err := ds.db.Exec(stmt); err != nil {
			return common.ErrInternal("执行 schema 失败: "+stmt, err)
		}
	}
	return nil
}

func splitStatements(sql string) []string {
	var out []string
	var cur strings.Builder
	for _, raw := range strings.Split(sql, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "--") {
			continue
		}
		cur.WriteString(line)
		cur.WriteString(" ")
		if strings.HasSuffix(line, ";") {
			s := strings.TrimSpace(cur.String())
			s = strings.TrimSuffix(s, ";")
			s = strings.TrimSpace(s)
			if s != "" {
				out = append(out, s)
			}
			cur.Reset()
		}
	}
	if tail := strings.TrimSpace(cur.String()); tail != "" {
		out = append(out, tail)
	}
	return out
}

// ------------------------------------------------------------ 迁移

// migrate 老库补列 / 补索引。所有变更都必须幂等，可在任意版本的库上重复执行。
func (ds *DataStore) migrate() error {
	// v3：workers.default_session_id（老库缺失）
	ds.ensureColumn("workers", "default_session_id", "TEXT NOT NULL DEFAULT ''")
	// v5：workers.config（员工运行参数覆盖，JSON）
	ds.ensureColumn("workers", "config", "TEXT NOT NULL DEFAULT '{}'")
	// v4：messages.reasoning —— DeepSeek thinking 模式要求带工具调用的
	// assistant 消息把 reasoning_content 原样回传，否则接口返回 400
	ds.ensureColumn("messages", "reasoning", "TEXT NOT NULL DEFAULT ''")
	// v6：messages.images —— 随用户消息上传的图片引用（视觉模型）
	ds.ensureColumn("messages", "images", "TEXT NOT NULL DEFAULT '[]'")
	// v11：messages.attachments —— 随用户消息上传的通用文件附件（文本类含 content，参照 grok-build <file_contents>）
	ds.ensureColumn("messages", "attachments", "TEXT NOT NULL DEFAULT '[]'")
	// v7：workers.user_memory / client_config —— 每个 worker 的用户记忆与客户配置（纯文本）
	ds.ensureColumn("workers", "user_memory", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("workers", "client_config", "TEXT NOT NULL DEFAULT ''")
	// v8：model_configs.reasoning_effort —— 推理强度分级，空串表示不指定
	ds.ensureColumn("model_configs", "reasoning_effort", "TEXT NOT NULL DEFAULT ''")
	// v9：移除 model_configs.is_default，全局默认配置独立到 global_default_model 表（拷贝语义）
	ds.migrateModelConfigDefault()
	// v10：messages.task_id / chat_log.task_id —— 任务关联外键，删除任务时级联清理消息
	ds.ensureColumn("messages", "task_id", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("chat_log", "task_id", "TEXT NOT NULL DEFAULT ''")
	// v12：round_trace.task_id —— 逐轮追踪绑定任务，前端按任务查看逐轮明细
	ds.ensureColumn("round_trace", "task_id", "TEXT NOT NULL DEFAULT ''")
	// v13：studio_review_verdicts.round —— 裁决所属轮次，委员会面板按轮次独立展示
	ds.ensureColumn("studio_review_verdicts", "round", "INTEGER NOT NULL DEFAULT 0")
	// v14：studio_personas.tool_config_json —— 评审委员独立工具/技能/MCP 配置（对齐 worker.config 范式）
	ds.ensureColumn("studio_personas", "tool_config_json", "TEXT NOT NULL DEFAULT '{}'")
	// v15：评审员独立存储（深抽：独立包 src/internal/reviewer + 独立表）。
	// 建 5 张表 + 幂等迁移现有 studio_personas 到 reviewers + reviewer_assignments。
	ds.ensureReviewerTables()
	ds.migrateReviewersFromPersonas()
	// v-reflect：反思模块独立存储（src/internal/reflect + 独立表，仅新增，不改动既有表）。
	ds.ensureReflectTables()
	// v-reflect-feedback：M-5 人工采纳率轻量反馈（赞/踩）列，运行详情页可提交，不影响运行结果。
	ds.ensureColumn("reflect_runs", "feedback", "TEXT NOT NULL DEFAULT ''")
	// v-reflect-branch：分支多版结果人工择优（R-79）列，运行结束后可指定某结束分支产出为最终产出。
	ds.ensureColumn("reflect_runs", "chosen_branch", "TEXT NOT NULL DEFAULT ''")
	// v-reflect-dynamicskip：运行中途动态调跳过（R-80）列，运行途中人可人工指定跳过未开始的节点。
	ds.ensureColumn("reflect_runs", "dynamic_skips", "TEXT NOT NULL DEFAULT ''")
	// v-reflect-canvas：画布视图坐标列（R-76/R-78）。存量节点 pos_x/pos_y 默认 0，
	// 由 GET 接口按拓扑自动布局；用户拖动后写入真实坐标。
	ds.ensureColumn("reflect_nodes", "pos_x", "INTEGER NOT NULL DEFAULT 0")
	ds.ensureColumn("reflect_nodes", "pos_y", "INTEGER NOT NULL DEFAULT 0")
	// v-agentloop-type：worker agentloop 画布「默认类型」列（standard/simple/reflection/plan-execute）。
	// 切换类型即重 seeds 对应流程，使不同类型 = 不同 agentloop（引擎只读图、不读类型，因此引擎零改动）。
	ds.ensureColumn("worker_agentloop", "loop_type", "TEXT NOT NULL DEFAULT 'standard'")
	// v16：评审员逐轮明细落库（model_config_json / tool_specs_json / token_usage_json）
	ds.ensureColumn("reviewer_runs", "model_config_json", "TEXT NOT NULL DEFAULT '{}'")
	ds.ensureColumn("reviewer_runs", "tool_specs_json", "TEXT NOT NULL DEFAULT '[]'")
	ds.ensureColumn("reviewer_runs", "token_usage_json", "TEXT NOT NULL DEFAULT '{}'")
	// v22：评审员逐轮明细补「请求端点 URL」（每次提交给大模型的 url = <baseUrl>/chat/completions），
	// 供委员会历史明细展示「提交给大模型的 url」维度（同一跑次各轮复用同一端点）。
	ds.ensureColumn("reviewer_runs", "request_url", "TEXT NOT NULL DEFAULT ''")
	// v17：tasks.parent_task_id / tasks.source —— 评审「反馈回写→员工修订」闭环的任务链与来源区分（需求第八节）。
	// parent_task_id 指向上一轮任务（根任务为空串）；source 区分 user(用户原始提交) 与 reviewer(评审反馈子任务)。
	ds.ensureColumn("tasks", "parent_task_id", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("tasks", "source", "TEXT NOT NULL DEFAULT 'user'")
	// v17：messages.source —— 区分「用户提问」与「评审员反馈」，评审上下文据此聚合任务链（需求第八节）。
	ds.ensureColumn("messages", "source", "TEXT NOT NULL DEFAULT 'user'")
	// v18：需求第八节「评审内容模型」三列：
	//   tasks.root_task_id   —— 冗余存本条任务链的根任务 id（我发的第一条）。有了它，查整条链只需一次
	//                           WHERE root_task_id=? 排序，不必从最后一环沿 parent_task_id 层层回溯。
	//   tasks.source_name    —— 本环发起者的角色名（user→「我」；reviewer→具体评审员名，如「性能官」）。
	//   messages.source_name —— 消息级角色名，与 messages.source 配套：source 只说「是评审员」，
	//                           source_name 才说清「是哪一个评审员」。界面与评审上下文据此区分。
	ds.ensureColumn("tasks", "root_task_id", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("tasks", "source_name", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("messages", "source_name", "TEXT NOT NULL DEFAULT ''")
	// 历史数据回填：v18 之前建的任务没有 root_task_id，统一回填为「自身 id」（即把自己当作链头）。
	// 这些任务本身就是用户原始提交（评审子任务是 v17 才有的），把自己当根在语义上是正确的。
	ds.backfillTaskRootID()
	// v19：无工作室化（需求第十一节）——评审员直接归属员工，不再经 reviewer_assignments。
	//   reviewers.worker_id / reviewers.order_no / reviewers.max_revisions(默认 3)
	//   review_cycles.worker_id / reviewer_runs.worker_id / reviewer_decisions.worker_id
	// studio_id 列保留不动（旧库兼容），但新代码一律按 worker_id 读写。
	ds.ensureColumn("reviewers", "worker_id", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("reviewers", "order_no", "INTEGER NOT NULL DEFAULT 0")
	ds.ensureColumn("reviewers", "max_revisions", "INTEGER NOT NULL DEFAULT 3")
	ds.ensureColumn("studio_review_cycles", "worker_id", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("reviewer_runs", "worker_id", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("reviewer_decisions", "worker_id", "TEXT NOT NULL DEFAULT ''")
	ds.migrateReviewersToWorker()
	// v20：评审周期进度持久化（P1-5，R-7）：reviewer_idx / reviewer_round 为串行阶段式进度（DB 为真相源，
	// sync.Map 仅作热缓存）；updated_at 为最后活动时间戳，供启动时扫描「滞留周期」置 errored。
	// 注意：真实表名为 studio_review_cycles（v19 的 review_cycles 拼写是错误的、素来 no-op，此处更正）。
	ds.ensureColumn("studio_review_cycles", "reviewer_idx", "INTEGER NOT NULL DEFAULT 0")
	ds.ensureColumn("studio_review_cycles", "reviewer_round", "INTEGER NOT NULL DEFAULT 0")
	ds.ensureColumn("studio_review_cycles", "updated_at", "INTEGER NOT NULL DEFAULT 0")

	// v21：全量去 studio 化（需求第十一节收口）——删除 studios 实体与 studio_id 列（见 migrateDropStudio）。
	ds.migrateDropStudio()

	// 依赖迁移列的索引，必须在补列之后创建
	ds.ensureIndex("idx_reviewers_worker", "reviewers(worker_id)")
	ds.ensureIndex("idx_reviewer_runs_worker", "reviewer_runs(worker_id)")
	ds.ensureIndex("idx_reviewer_decisions_worker", "reviewer_decisions(worker_id)")
	ds.ensureIndex("idx_review_cycles_worker", "studio_review_cycles(worker_id)")

	ds.ensureIndex("idx_workers_default_session", "workers(default_session_id)")
	ds.ensureIndex("idx_messages_task", "messages(task_id)")
	ds.ensureIndex("idx_chat_log_task", "chat_log(task_id)")
	ds.ensureIndex("idx_round_trace_task", "round_trace(task_id)")
	ds.ensureIndex("idx_tasks_parent", "tasks(parent_task_id)")
	ds.ensureIndex("idx_tasks_root", "tasks(root_task_id)")

	if _, err := ds.db.Exec(
		"INSERT INTO schema_meta(key,value) VALUES('version',?) "+
			"ON CONFLICT(key) DO UPDATE SET value=excluded.value", schemaVersion); err != nil {
		return common.ErrInternal("写入 schema 版本失败", err)
	}
	return nil
}

// ensureColumn 幂等补列：列已存在则跳过。
func (ds *DataStore) ensureColumn(table, column, ddlType string) {
	cols := ds.tableColumns(table)
	if len(cols) == 0 {
		return // 表不存在（正常流程不会发生）
	}
	if cols[strings.ToLower(column)] {
		return
	}
	stmt := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, ddlType)
	if _, err := ds.db.Exec(stmt); err != nil {
		common.LogOf("SqliteDataSource").Errorf("迁移补列失败 %s.%s: %v", table, column, err)
		return
	}
	common.LogOf("SqliteDataSource").Infof("迁移：为 %s 补列 %s", table, column)
}

// ensureIndex 幂等建索引。
func (ds *DataStore) ensureIndex(name, onClause string) {
	stmt := fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s", name, onClause)
	if _, err := ds.db.Exec(stmt); err != nil {
		common.LogOf("SqliteDataSource").Errorf("迁移建索引失败 %s: %v", name, err)
	}
}

// backfillTaskRootID 回填历史任务的 root_task_id（v18 新增列，存量行默认为空串）。
//
// 规则：空 root_task_id 的行一律把「自身 id」当作链头。这是安全的——v17 之前不存在评审子任务，
// 所有任务都是用户原始提交，本就是各自链的根。评审子任务自 v18 起由 insertTask 在插入时
// 直接算出正确的 root（父任务的 root，父任务无 root 则父任务自身），不会落到这里。
//
// 幂等：重复执行时「空」已被填过，第二次影响 0 行。
func (ds *DataStore) backfillTaskRootID() {
	var n int64
	if err := ds.Exec(func(db *sql.DB) error {
		res, e := db.Exec("UPDATE tasks SET root_task_id=id WHERE root_task_id=''")
		if e != nil {
			return e
		}
		n, e = res.RowsAffected()
		return e
	}); err != nil {
		common.LogOf("SqliteDataSource").Errorf("回填 tasks.root_task_id 失败: %v", err)
		return
	}
	if n > 0 {
		common.LogOf("SqliteDataSource").Infof("迁移：回填 %d 条历史任务的 root_task_id", n)
	}
}

// migrateReviewersToWorker v19 迁移（无工作室化，需求第十一节）：把旧「评审员经
// reviewer_assignments 归属 studio」的模型，回填为「评审员直接归属员工」。
//
// 四个动作，全部幂等（重复执行第二次影响 0 行）：
//  1. reviewers.worker_id  ← reviewer_assignments.studio_id → studios.executor_worker_id
//  2. reviewers.order_no   ← reviewer_assignments.order_no（归属内排序上移为本体内排序）
//  3. reviewer_runs / reviewer_decisions.worker_id ← 优先按 reviewer_id 反查 reviewers.worker_id，
//     查不到再按 studio_id → studios.executor_worker_id 兜底
//  4. review_cycles.worker_id ← studios.executor_worker_id（周期本来就带 worker_id 列，这里只兜底补空）
//
// 【SQLite 单连接铁律】全部用「单条 UPDATE + 标量子查询」完成，绝不在 rows.Next 内发 Exec/QueryRow，
// 否则外层游标占用唯一连接、内层取不到连接 → all goroutines asleep - deadlock。
func (ds *DataStore) migrateReviewersToWorker() {
	// 无工作室化后 studios 表已删除（v21）：本迁移仅对仍含 studios 的老库有意义，已迁移/新库直接跳过。
	if !ds.hasTable("studios") {
		return
	}
	stmts := []string{
		// 1. 评审员归属：assignment → studio → executor_worker_id
		`UPDATE reviewers SET worker_id = COALESCE((
			SELECT s.executor_worker_id FROM reviewer_assignments a
			JOIN studios s ON s.id = a.studio_id
			WHERE a.reviewer_id = reviewers.id LIMIT 1), '')
		 WHERE worker_id = ''`,
		// 2. 排序上移（order_no=0 时反复执行值不变，幂等）
		`UPDATE reviewers SET order_no = COALESCE((
			SELECT a.order_no FROM reviewer_assignments a
			WHERE a.reviewer_id = reviewers.id LIMIT 1), 0)
		 WHERE order_no = 0`,
		// 3a/3b. 跑次归属：先按 reviewer 反查，再按 studio 兜底
		`UPDATE reviewer_runs SET worker_id = COALESCE((
			SELECT r.worker_id FROM reviewers r WHERE r.id = reviewer_runs.reviewer_id), '')
		 WHERE worker_id = ''`,
		`UPDATE reviewer_runs SET worker_id = COALESCE((
			SELECT s.executor_worker_id FROM studios s WHERE s.id = reviewer_runs.studio_id), '')
		 WHERE worker_id = '' AND studio_id <> ''`,
		// 3c/3d. 决策归属（同上两条顺序）
		`UPDATE reviewer_decisions SET worker_id = COALESCE((
			SELECT r.worker_id FROM reviewers r WHERE r.id = reviewer_decisions.reviewer_id), '')
		 WHERE worker_id = ''`,
		`UPDATE reviewer_decisions SET worker_id = COALESCE((
			SELECT s.executor_worker_id FROM studios s WHERE s.id = reviewer_decisions.studio_id), '')
		 WHERE worker_id = '' AND studio_id <> ''`,
		// 4. 周期归属：studio → executor_worker_id
		`UPDATE studio_review_cycles SET worker_id = COALESCE((
			SELECT s.executor_worker_id FROM studios s WHERE s.id = studio_review_cycles.studio_id), '')
		 WHERE worker_id = '' AND studio_id <> ''`,
	}
	total := int64(0)
	for _, s := range stmts {
		if err := ds.Exec(func(db *sql.DB) error {
			res, e := db.Exec(s)
			if e != nil {
				return e
			}
			n, _ := res.RowsAffected()
			total += n
			return nil
		}); err != nil {
			common.LogOf("SqliteDataSource").Errorf("迁移 v19 无工作室化失败: %v", err)
			return
		}
	}
	if total > 0 {
		common.LogOf("SqliteDataSource").Infof("迁移 v19：无工作室化回填 %d 行（评审员直接归属员工）", total)
	}
}

// hasTable 判断表是否存在（用于幂等迁移：已迁移库跳过遗留迁移）。
func (ds *DataStore) hasTable(name string) bool {
	rows, err := ds.db.Query("SELECT name FROM sqlite_master WHERE type='table' AND name=?", name)
	if err != nil {
		return false
	}
	defer rows.Close()
	return rows.Next()
}

// migrateDropStudio v21 迁移（全量去 studio 化，需求第十一节收口）：彻底移除 studios /
// studio_personas / reviewer_assignments 三张遗留表，并把 studio_id 列（NOT NULL + 外键指向
// studios.id）从 studio_review_cycles / reviewer_runs / reviewer_decisions 三张表删除。
//
// 评审记录自此完全按 worker_id 归属，不再有「评审记录容器（studios 实体）」这一层。
//
// SQLite 单连接 + foreign_keys(ON) 下：带外键的表无法直接 DROP COLUMN，被外键引用的表也
// 无法直接 DROP，故这里对带 FK 指向 studios 的表（reviewer_runs / studio_review_cycles）走
// 「重建无 studio_id 表」的标准 workaround；reviewer_decisions.studio_id 无 FK，仅先删索引再
// ALTER DROP COLUMN；全程 PRAGMA foreign_keys=OFF 以解除 studios 的外键约束，结束再 ON。
// 幂等：仅当 studios 表仍存在时才执行；新库 / 已迁移库直接跳过（避免每次启动都跑一遍）。
func (ds *DataStore) migrateDropStudio() {
	if !ds.hasTable("studios") {
		return
	}
	stmts := []string{
		"PRAGMA foreign_keys=OFF",
		// ---- reviewer_runs：重建去掉 studio_id（含 fk_rr_studio / idx_rr_studio）----
		"DROP TABLE IF EXISTS reviewer_runs_new",
		`CREATE TABLE reviewer_runs_new (
			id TEXT PRIMARY KEY,
			worker_id TEXT NOT NULL DEFAULT '',
			reviewer_id TEXT NOT NULL,
			session_id TEXT NOT NULL DEFAULT '',
			task_id TEXT NOT NULL DEFAULT '',
			cycle_id TEXT NOT NULL DEFAULT '',
			round INTEGER NOT NULL DEFAULT 1,
			status TEXT NOT NULL DEFAULT 'pending',
			started_at INTEGER NOT NULL DEFAULT 0,
			ended_at INTEGER NOT NULL DEFAULT 0,
			model_config_json TEXT NOT NULL DEFAULT '{}',
			tool_specs_json TEXT NOT NULL DEFAULT '[]',
			token_usage_json TEXT NOT NULL DEFAULT '{}',
			CONSTRAINT fk_rr_reviewer FOREIGN KEY(reviewer_id) REFERENCES reviewers(id) ON DELETE CASCADE
		)`,
		`INSERT INTO reviewer_runs_new(id,worker_id,reviewer_id,session_id,task_id,cycle_id,round,status,started_at,ended_at,model_config_json,tool_specs_json,token_usage_json)
			SELECT id,worker_id,reviewer_id,session_id,task_id,cycle_id,round,status,started_at,ended_at,model_config_json,tool_specs_json,token_usage_json FROM reviewer_runs`,
		"DROP TABLE reviewer_runs",
		"ALTER TABLE reviewer_runs_new RENAME TO reviewer_runs",
		"CREATE INDEX IF NOT EXISTS idx_rr_task ON reviewer_runs(task_id)",
		"CREATE INDEX IF NOT EXISTS idx_rr_cycle ON reviewer_runs(cycle_id)",
		// ---- reviewer_decisions：studio_id 无 FK，先删索引再删列 ----
		"DROP INDEX IF EXISTS idx_rd_studio",
		"ALTER TABLE reviewer_decisions DROP COLUMN studio_id",
		// ---- studio_review_cycles：重建去掉 studio_id（含 fk_src_studio / idx_src_studio）----
		"DROP TABLE IF EXISTS studio_review_cycles_new",
		`CREATE TABLE studio_review_cycles_new (
			id TEXT PRIMARY KEY,
			task_id TEXT NOT NULL DEFAULT '',
			session_id TEXT NOT NULL DEFAULT '',
			worker_id TEXT NOT NULL DEFAULT '',
			cycle_no INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'reviewing',
			round INTEGER NOT NULL DEFAULT 0,
			reviewer_idx INTEGER NOT NULL DEFAULT 0,
			reviewer_round INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL,
			finished_at INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL DEFAULT 0
		)`,
		`INSERT INTO studio_review_cycles_new(id,task_id,session_id,worker_id,cycle_no,status,round,reviewer_idx,reviewer_round,created_at,finished_at,updated_at)
			SELECT id,task_id,session_id,worker_id,cycle_no,status,round,reviewer_idx,reviewer_round,created_at,finished_at,updated_at FROM studio_review_cycles`,
		"DROP TABLE studio_review_cycles",
		"ALTER TABLE studio_review_cycles_new RENAME TO studio_review_cycles",
		"CREATE INDEX IF NOT EXISTS idx_src_task ON studio_review_cycles(task_id)",
		// ---- 删除遗留表 ----
		"DROP TABLE IF EXISTS studio_personas",
		"DROP TABLE IF EXISTS reviewer_assignments",
		"DROP TABLE IF EXISTS studios",
		"PRAGMA foreign_keys=ON",
	}
	for _, s := range stmts {
		if err := ds.Exec(func(db *sql.DB) error {
			_, e := db.Exec(s)
			return e
		}); err != nil {
			common.LogOf("SqliteDataSource").Errorf("迁移 v21 去 studio 失败: %v (stmt: %s)", err, s)
			// 尽量恢复外键约束，避免后续操作在错乱状态下跑
			_ = ds.Exec(func(db *sql.DB) error {
				_, e := db.Exec("PRAGMA foreign_keys=ON")
				return e
			})
			return
		}
	}
	common.LogOf("SqliteDataSource").Infof("迁移 v21：已移除 studios 表与 studio_id 列（评审按 worker_id 归属）")
}

func (ds *DataStore) tableColumns(table string) map[string]bool {
	cols := map[string]bool{}
	rows, err := ds.db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return cols
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err = rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			continue
		}
		cols[strings.ToLower(name)] = true
	}
	return cols
}

// migrateModelConfigDefault v9 迁移：全局默认配置从 model_configs 的 is_default 行解耦到独立的
// global_default_model 表。所有步骤幂等，可在任意版本库上重复执行。
func (ds *DataStore) migrateModelConfigDefault() {
	hasIsDefault := ds.hasColumn("model_configs", "is_default")
	// 1. 老库升级：把 is_default=1 行的数据迁移到 global_default_model（仅当目标为空且列存在）
	if hasIsDefault && ds.countRows("SELECT COUNT(*) FROM global_default_model") == 0 {
		row := ds.db.QueryRow(
			"SELECT provider,model,base_url,api_key,temperature,max_tokens,timeout_ms," +
				"connect_timeout_ms,max_retries,thinking,image_url_enabled,reasoning_effort " +
				"FROM model_configs WHERE is_default=1 LIMIT 1")
		var provider, model, baseURL, apiKey, reasoningEffort string
		var temperature float64
		var maxTokens, timeoutMs, connectTimeoutMs, maxRetries, thinking, imageURLEnabled int
		if err := row.Scan(&provider, &model, &baseURL, &apiKey, &temperature, &maxTokens,
			&timeoutMs, &connectTimeoutMs, &maxRetries, &thinking, &imageURLEnabled, &reasoningEffort); err == nil {
			ds.insertGlobalDefaultFrom(provider, model, baseURL, apiKey, temperature, maxTokens,
				timeoutMs, connectTimeoutMs, maxRetries, thinking, imageURLEnabled, reasoningEffort)
		}
	}
	// 2. 删除依赖 is_default 的索引（DROP COLUMN 前必须先删）
	if _, err := ds.db.Exec("DROP INDEX IF EXISTS idx_model_configs_default"); err != nil {
		common.LogOf("SqliteDataSource").Errorf("迁移删除索引 idx_model_configs_default 失败: %v", err)
	}
	// 3. 删除 is_default 列（老库存在才删；新库 schema 已不含该列）
	if hasIsDefault {
		if _, err := ds.db.Exec("ALTER TABLE model_configs DROP COLUMN is_default"); err != nil {
			common.LogOf("SqliteDataSource").Errorf("迁移删除列 model_configs.is_default 失败: %v", err)
		} else {
			common.LogOf("SqliteDataSource").Infof("迁移：model_configs 删除列 is_default")
		}
	}
}

func (ds *DataStore) insertGlobalDefaultFrom(provider, model, baseURL, apiKey string,
	temperature float64, maxTokens, timeoutMs, connectTimeoutMs, maxRetries, thinking, imageURLEnabled int,
	reasoningEffort string) {
	_, err := ds.db.Exec(
		"INSERT INTO global_default_model(id,provider,model,base_url,api_key,temperature,"+
			"max_tokens,timeout_ms,connect_timeout_ms,max_retries,thinking,"+
			"image_url_enabled,reasoning_effort) "+
			"VALUES('global',?,?,?,?,?,?,?,?,?,?,?,?)",
		provider, model, baseURL, apiKey, temperature, maxTokens, timeoutMs,
		connectTimeoutMs, maxRetries, thinking, imageURLEnabled, reasoningEffort)
	if err != nil {
		common.LogOf("SqliteDataSource").Errorf("迁移写入 global_default_model 失败: %v", err)
	}
}

func (ds *DataStore) countRows(sql string) int64 {
	var n int64
	if err := ds.db.QueryRow(sql).Scan(&n); err != nil {
		return 0
	}
	return n
}

func (ds *DataStore) hasColumn(table, column string) bool {
	return ds.tableColumns(table)[strings.ToLower(column)]
}

// ensureReviewerTables 建表：评审员独立存储（幂等）。
//
// 无工作室化（需求第十一节）：reviewers 直接持 worker_id / order_no / max_revisions（评审员直挂员工）；
// reviewer_runs / reviewer_decisions 按 worker_id 归属。reviewer_assignments / studio_id 已在 v21 迁移中移除。
func (ds *DataStore) ensureReviewerTables() {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS reviewers (
  id                TEXT PRIMARY KEY,
  worker_id         TEXT NOT NULL DEFAULT '',
  name              TEXT NOT NULL,
  role              TEXT NOT NULL DEFAULT 'reviewer',
  system_prompt     TEXT NOT NULL DEFAULT '',
  model_config_json TEXT NOT NULL DEFAULT '{}',
  tool_config_json  TEXT NOT NULL DEFAULT '{}',
  working_dir       TEXT NOT NULL DEFAULT '',
  enabled           INTEGER NOT NULL DEFAULT 1,
  order_no          INTEGER NOT NULL DEFAULT 0,
  max_revisions     INTEGER NOT NULL DEFAULT 3,
  created_at        INTEGER NOT NULL,
  updated_at        INTEGER NOT NULL
)`,
		`CREATE TABLE IF NOT EXISTS reviewer_runs (
  id          TEXT PRIMARY KEY,
  worker_id   TEXT NOT NULL DEFAULT '',
  reviewer_id TEXT NOT NULL,
  session_id  TEXT NOT NULL DEFAULT '',
  task_id     TEXT NOT NULL DEFAULT '',
  cycle_id    TEXT NOT NULL DEFAULT '',
  round       INTEGER NOT NULL DEFAULT 1,
  status      TEXT NOT NULL DEFAULT 'pending',
  started_at  INTEGER NOT NULL DEFAULT 0,
  ended_at    INTEGER NOT NULL DEFAULT 0
)`,
		`CREATE TABLE IF NOT EXISTS reviewer_messages (
  id          TEXT PRIMARY KEY,
  run_id      TEXT NOT NULL,
  reviewer_id TEXT NOT NULL,
  role        TEXT NOT NULL,
  content     TEXT NOT NULL DEFAULT '',
  reasoning   TEXT NOT NULL DEFAULT '',
  tool_calls  TEXT NOT NULL DEFAULT '[]',
  seq         INTEGER NOT NULL DEFAULT 0,
  created_at  INTEGER NOT NULL DEFAULT 0
)`,
		`CREATE TABLE IF NOT EXISTS reviewer_decisions (
  id            TEXT PRIMARY KEY,
  run_id        TEXT NOT NULL,
  reviewer_id   TEXT NOT NULL,
  worker_id     TEXT NOT NULL DEFAULT '',
  cycle_id      TEXT NOT NULL DEFAULT '',
  task_id       TEXT NOT NULL DEFAULT '',
  decision      TEXT NOT NULL DEFAULT '',
  score         INTEGER NOT NULL DEFAULT 0,
  comments      TEXT NOT NULL DEFAULT '',
  evidence_json TEXT NOT NULL DEFAULT '[]',
  created_at    INTEGER NOT NULL DEFAULT 0
)`,
	}
	for _, s := range stmts {
		if _, err := ds.db.Exec(s); err != nil {
			common.LogOf("SqliteDataSource").Errorf("迁移建表失败 reviewers: %v", err)
		}
	}
}

// ensureReflectTables v-reflect：幂等创建反思模块的 6 张表（图/节点/连线/运行/节点运行/反思记录）。
// 仅新增，不改动任何既有表结构（向后兼容），独立存储（R-71）。
func (ds *DataStore) ensureReflectTables() {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS reflect_graphs (
  id              TEXT PRIMARY KEY,
  worker_id       TEXT NOT NULL DEFAULT '',
  name            TEXT NOT NULL,
  enabled         INTEGER NOT NULL DEFAULT 1,
  mode            TEXT NOT NULL DEFAULT 'strict',
  is_default      INTEGER NOT NULL DEFAULT 0,
  status          TEXT NOT NULL DEFAULT 'idle',
  last_run_status TEXT NOT NULL DEFAULT '',
  created_at      INTEGER NOT NULL,
  updated_at      INTEGER NOT NULL
)`,
		`CREATE TABLE IF NOT EXISTS reflect_nodes (
  id                      TEXT PRIMARY KEY,
  graph_id                TEXT NOT NULL,
  type                    TEXT NOT NULL DEFAULT 'middle',
  order_no                INTEGER NOT NULL DEFAULT 0,
  task_desc               TEXT NOT NULL DEFAULT '',
  work_model_json         TEXT NOT NULL DEFAULT '{}',
  work_role               TEXT NOT NULL DEFAULT '',
  work_system_prompt      TEXT NOT NULL DEFAULT '',
  work_mode               TEXT NOT NULL DEFAULT '',
  work_memory_config_json TEXT NOT NULL DEFAULT '{}',
  work_config_json        TEXT NOT NULL DEFAULT '{}',
  work_user_memory        TEXT NOT NULL DEFAULT '',
  work_client_config      TEXT NOT NULL DEFAULT '',
  reflect_role            TEXT NOT NULL DEFAULT '',
  reflect_prompt          TEXT NOT NULL DEFAULT '',
  reflect_model_json      TEXT NOT NULL DEFAULT '{}',
  max_reviews             INTEGER NOT NULL DEFAULT 3,
  pass_score              INTEGER NOT NULL DEFAULT 80,
  exhaust_action          TEXT NOT NULL DEFAULT 'continue',
  enable_reflect          INTEGER NOT NULL DEFAULT 1,
  borrow_worker_id        TEXT NOT NULL DEFAULT '',
  pos_x                   INTEGER NOT NULL DEFAULT 0,
  pos_y                   INTEGER NOT NULL DEFAULT 0,
  created_at              INTEGER NOT NULL,
  updated_at              INTEGER NOT NULL
)`,
		`CREATE TABLE IF NOT EXISTS reflect_edges (
  id          TEXT PRIMARY KEY,
  graph_id    TEXT NOT NULL,
  from_node   TEXT NOT NULL,
  to_node     TEXT NOT NULL,
  seq         INTEGER NOT NULL DEFAULT 0,
  created_at  INTEGER NOT NULL DEFAULT 0
)`,
		`CREATE TABLE IF NOT EXISTS reflect_runs (
  id              TEXT PRIMARY KEY,
  worker_id       TEXT NOT NULL DEFAULT '',
  graph_id        TEXT NOT NULL,
  graph_deleted   INTEGER NOT NULL DEFAULT 0,
  task            TEXT NOT NULL DEFAULT '',
  mode            TEXT NOT NULL DEFAULT 'strict',
  status          TEXT NOT NULL DEFAULT 'pending',
  started_at      INTEGER NOT NULL DEFAULT 0,
  ended_at        INTEGER NOT NULL DEFAULT 0,
  total_calls     INTEGER NOT NULL DEFAULT 0,
  last_output     TEXT NOT NULL DEFAULT '',
  error_msg       TEXT NOT NULL DEFAULT '',
  marker_bad      INTEGER NOT NULL DEFAULT 0,
  marker_skip     INTEGER NOT NULL DEFAULT 0,
  marker_novision INTEGER NOT NULL DEFAULT 0,
  marker_crossdir INTEGER NOT NULL DEFAULT 0,
  marker_limit    INTEGER NOT NULL DEFAULT 0,
  feedback        TEXT NOT NULL DEFAULT '',
  -- 分支人工择优（R-79）："" 未指定 / 否则存被选中的结束分支 NodeRun 的 id，last_output 同步取该分支产出。
  chosen_branch   TEXT NOT NULL DEFAULT '',
  -- 运行中途动态调跳过（R-80）：JSON 对象 {nodeId:reason}，存运行途中人工指定跳过的节点。
  dynamic_skips   TEXT NOT NULL DEFAULT '',
  created_at      INTEGER NOT NULL
)`,
		`CREATE TABLE IF NOT EXISTS reflect_node_runs (
  id              TEXT PRIMARY KEY,
  run_id          TEXT NOT NULL,
  node_id         TEXT NOT NULL,
  node_type       TEXT NOT NULL DEFAULT '',
  session_id      TEXT NOT NULL DEFAULT '',
  branch_index    INTEGER NOT NULL DEFAULT 0,
  status          TEXT NOT NULL DEFAULT 'pending',
  round           INTEGER NOT NULL DEFAULT 0,
  reflect_role    TEXT NOT NULL DEFAULT '',
  reflect_model   TEXT NOT NULL DEFAULT '',
  started_at      INTEGER NOT NULL DEFAULT 0,
  ended_at        INTEGER NOT NULL DEFAULT 0,
  output          TEXT NOT NULL DEFAULT '',
  marker_bad      INTEGER NOT NULL DEFAULT 0,
  marker_skip     INTEGER NOT NULL DEFAULT 0,
  marker_novision INTEGER NOT NULL DEFAULT 0,
  marker_crossdir INTEGER NOT NULL DEFAULT 0,
  skip_reason     TEXT NOT NULL DEFAULT '',
  error_msg       TEXT NOT NULL DEFAULT ''
)`,
		`CREATE TABLE IF NOT EXISTS reflect_reflections (
  id            TEXT PRIMARY KEY,
  run_id        TEXT NOT NULL,
  node_run_id   TEXT NOT NULL,
  node_id       TEXT NOT NULL,
  session_id    TEXT NOT NULL DEFAULT '',
  round         INTEGER NOT NULL DEFAULT 0,
  role          TEXT NOT NULL DEFAULT '',
  model         TEXT NOT NULL DEFAULT '',
  pass          INTEGER NOT NULL DEFAULT 0,
  score         INTEGER NOT NULL DEFAULT 0,
  issues_json   TEXT NOT NULL DEFAULT '[]',
  content       TEXT NOT NULL DEFAULT '',
  created_at    INTEGER NOT NULL DEFAULT 0
)`,
	}
	for _, s := range stmts {
		if _, err := ds.db.Exec(s); err != nil {
			common.LogOf("SqliteDataSource").Errorf("迁移建表失败 reflect: %v", err)
		}
	}
}

// migrateReviewersFromPersonas v15 幂等迁移：把现有 studio_personas 行拆到
// reviewers（本体）+ reviewer_assignments（归属）。已存在则跳过，可重复执行。
// migrateReviewersFromPersonas v15 幂等迁移：把现有 studio_personas 行拆到
// reviewers（本体）+ reviewer_assignments（归属）。已存在则跳过，可重复执行。
//
// 重要：先一次性把 persona 行读入内存并关闭游标，再执行内层 COUNT/INSERT。
// 否则「在 rows.Next 内再发 QueryRow」会在单连接 SQLite 连接池下死锁
// （外层游标占用唯一连接，内层取不到连接 → all goroutines asleep - deadlock）。
func (ds *DataStore) migrateReviewersFromPersonas() {
	// 无工作室化后 studios 表已删除（v21）：本迁移仅对仍含 studios 的老库有意义，已迁移/新库直接跳过。
	if !ds.hasTable("studios") {
		return
	}
	rows, err := ds.db.Query(
		"SELECT id, studio_id, name, role, system_prompt, model_config_json, tool_config_json, " +
			"working_dir, order_no, enabled, created_at, updated_at FROM studio_personas")
	if err != nil {
		return
	}
	type personaRow struct {
		id, studioID, name, role, systemPrompt, modelConfig, toolConfig, workingDir string
		orderNo, enabled, createdAt, updatedAt int
	}
	var all []personaRow
	for rows.Next() {
		var p personaRow
		if err := rows.Scan(&p.id, &p.studioID, &p.name, &p.role, &p.systemPrompt, &p.modelConfig,
			&p.toolConfig, &p.workingDir, &p.orderNo, &p.enabled, &p.createdAt, &p.updatedAt); err != nil {
			continue
		}
		all = append(all, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return
	}
	for _, p := range all {
		var exists int64
		if err := ds.db.QueryRow("SELECT COUNT(*) FROM reviewers WHERE id=?", p.id).Scan(&exists); err == nil && exists == 0 {
			if _, e := ds.db.Exec(
				"INSERT INTO reviewers(id,name,role,system_prompt,model_config_json,tool_config_json,working_dir,enabled,created_at,updated_at) "+
					"VALUES(?,?,?,?,?,?,?,?,?,?)",
				p.id, p.name, p.role, p.systemPrompt, p.modelConfig, p.toolConfig, p.workingDir, p.enabled, p.createdAt, p.updatedAt); e != nil {
				common.LogOf("SqliteDataSource").Errorf("迁移评审员失败 id=%s: %v", p.id, e)
			}
		}
		if err := ds.db.QueryRow("SELECT COUNT(*) FROM reviewer_assignments WHERE reviewer_id=? AND studio_id=?", p.id, p.studioID).Scan(&exists); err == nil && exists == 0 {
			if _, e := ds.db.Exec(
				"INSERT INTO reviewer_assignments(reviewer_id,studio_id,order_no,enabled,created_at) VALUES(?,?,?,?,?)",
				p.id, p.studioID, p.orderNo, p.enabled, p.createdAt); e != nil {
				common.LogOf("SqliteDataSource").Errorf("迁移评审员归属失败 id=%s studio=%s: %v", p.id, p.studioID, e)
			}
		}
	}
}

// DB 暴露底层连接，供独立数据层包（如 src/internal/reviewer/dao）注入使用。
func (ds *DataStore) DB() *sql.DB {
	return ds.db
}

// ------------------------------------------------------------ 错误翻译

// translateErr 把 SQLite 错误翻译为业务异常。
func translateErr(err error) error {
	if err == nil {
		return nil
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "unique constraint failed") {
		return common.ErrDuplicateName("资源名称已存在")
	}
	if strings.Contains(msg, "foreign key constraint failed") {
		return common.ErrInUse("资源仍被引用，无法删除")
	}
	return common.ErrInternal("数据库错误: "+err.Error(), err)
}
