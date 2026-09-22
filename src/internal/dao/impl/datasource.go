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

// schemaPath 标记当前 schema 版本（落到 schema_meta 的 version 行，并打印在启动日志）。
const schemaVersion = "7"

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
	// 顺序不可调换：v5 改名必须在 ensureSchema 之前，否则新名空表先被建出来、RENAME 无处落点。
	ds.migrateV5()
	// v6 只删表（无改名），放在 ensureSchema 之前同样安全：.sql 已不再声明这两张表。
	ds.migrateV6()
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

// migrate 极老库的补列兜底 + 历史数据回填。所有变更都必须幂等，可在任意版本的库上重复执行。
//
// v5 起 schema-unified.sql 已声明全部列（含历史上靠 ensureColumn 补的那些），所以这里的补列
// 只在「库比当前 schema 还老」时才真正动手；正常启动全部命中「列已存在」分支。
// 建索引不再属于本函数职责：索引全部由 schema 声明，紧随 ensureSchema 幂等创建。
func (ds *DataStore) migrate() error {
	// workers：运行参数覆盖 / 用户记忆 / 客户配置（v5 / v7 列，现由 schema 声明）
	ds.ensureColumn("workers", "default_session_id", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("workers", "config_json", "TEXT NOT NULL DEFAULT '{}'")
	ds.ensureColumn("workers", "user_memory", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("workers", "client_config", "TEXT NOT NULL DEFAULT ''")
	// messages：DeepSeek thinking 需把 reasoning_content 原样回传（v4）；图片/附件/轨迹列（v6/v11/v18）
	ds.ensureColumn("messages", "reasoning", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("messages", "images_json", "TEXT NOT NULL DEFAULT '[]'")
	ds.ensureColumn("messages", "attachments_json", "TEXT NOT NULL DEFAULT '[]'")
	ds.ensureColumn("messages", "trace_json", "TEXT NOT NULL DEFAULT ''")
	// v7：本轮工作区净改动清单（影子快照 diff 的结果），供聊天里的「N 个文件已修改」芯片回看。
	ds.ensureColumn("messages", "files_json", "TEXT NOT NULL DEFAULT '[]'")
	// model_configs：推理强度分级，空串表示不指定（v8）；v9 的 is_default 下线见下
	ds.ensureColumn("model_configs", "reasoning_effort", "TEXT NOT NULL DEFAULT ''")
	ds.migrateModelConfigDefault()
	// 任务关联（v10 / v12 / v25）：删除任务时级联清理消息；逐轮追踪绑定任务与工具定义
	ds.ensureColumn("messages", "task_id", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("chat_events", "task_id", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("round_traces", "task_id", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("round_traces", "submitted_tools", "TEXT NOT NULL DEFAULT '[]'")
	// 裁决所属轮次（v13）：委员会面板按轮次独立展示
	ds.ensureColumn("task_review_verdicts", "round", "INTEGER NOT NULL DEFAULT 0")
	// 画布「默认类型」（v-agentloop-type）：切换类型即重 seeds 对应流程，引擎只读图、不读类型
	ds.ensureColumn("agentloop_graphs", "loop_type", "TEXT NOT NULL DEFAULT 'standard'")
	// 评审员逐轮明细（v16 / v22）：模型配置 / 工具规格 / token 用量 / 请求端点 URL
	ds.ensureColumn("reviewer_runs", "model_config_json", "TEXT NOT NULL DEFAULT '{}'")
	ds.ensureColumn("reviewer_runs", "tool_specs_json", "TEXT NOT NULL DEFAULT '[]'")
	ds.ensureColumn("reviewer_runs", "token_usage_json", "TEXT NOT NULL DEFAULT '{}'")
	ds.ensureColumn("reviewer_runs", "request_url", "TEXT NOT NULL DEFAULT ''")
	// agentloop_runs.task_id（v23）：使「删除任务 / 清空会话」能精确级联清理运行记录
	ds.ensureColumn("agentloop_runs", "task_id", "TEXT NOT NULL DEFAULT ''")
	// 需求第八节「评审内容模型」（v17 / v18）：任务链 + 来源区分
	ds.ensureColumn("tasks", "parent_task_id", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("tasks", "root_task_id", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("tasks", "source", "TEXT NOT NULL DEFAULT 'user'")
	ds.ensureColumn("tasks", "source_name", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("messages", "source", "TEXT NOT NULL DEFAULT 'user'")
	ds.ensureColumn("messages", "source_name", "TEXT NOT NULL DEFAULT ''")
	// 历史数据回填：v18 之前建的任务没有 root_task_id，统一回填为「自身 id」（即把自己当作链头）。
	// 这些任务本身就是用户原始提交（评审子任务是 v17 才有的），把自己当根在语义上是正确的。
	ds.backfillTaskRootID()
	// 无工作室化（v19）：评审员与评审记录直接按 worker_id 归属
	ds.ensureColumn("reviewers", "worker_id", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("reviewers", "order_no", "INTEGER NOT NULL DEFAULT 0")
	ds.ensureColumn("reviewers", "max_revisions", "INTEGER NOT NULL DEFAULT 3")
	ds.ensureColumn("reviewer_runs", "worker_id", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("reviewer_decisions", "worker_id", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("task_review_cycles", "worker_id", "TEXT NOT NULL DEFAULT ''")
	// 评审周期进度持久化（P1-5，R-7）：reviewer_idx / reviewer_round 为串行阶段式进度（DB 为真相源，
	// sync.Map 仅作热缓存）；updated_at 为最后活动时间戳，供启动时扫描「滞留周期」置 errored。
	ds.ensureColumn("task_review_cycles", "reviewer_idx", "INTEGER NOT NULL DEFAULT 0")
	ds.ensureColumn("task_review_cycles", "reviewer_round", "INTEGER NOT NULL DEFAULT 0")
	ds.ensureColumn("task_review_cycles", "updated_at", "INTEGER NOT NULL DEFAULT 0")
	// agentloop 判定节点的 pass_score 语义落地（v23）、请求/响应留档（v26 / v28）
	ds.ensureColumn("agentloop_node_runs", "request_json", "TEXT NOT NULL DEFAULT '{}'")
	ds.ensureColumn("agentloop_node_runs", "response_json", "TEXT NOT NULL DEFAULT '{}'")
	ds.backfillAgentLoopPassScore()
	// chat_events 承载「执行轨迹」行（v27）—— 每次节点执行一行（role=trace_node），
	// 其输出内容作为子行（role=trace_output，parent_id=执行节点 guid）落库。
	//   name       执行节点名        guid      执行 guid（runId:nodeId:step）
	//   parent_id  父 guid（输出行→执行节点）  status 1 正在执行 / 0 执行完成
	//   reasoning  模型节点思维链（reasoning 事件增量累积），刷新/切会话后据此重建「推理」折叠行
	//   round      该次执行所属轮次（前端分轮渲染的事实来源）
	// 既有聊天消费方按 role 过滤，不受影响。
	ds.ensureColumn("chat_events", "name", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("chat_events", "guid", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("chat_events", "parent_id", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("chat_events", "status", "INTEGER NOT NULL DEFAULT 0")
	ds.ensureColumn("chat_events", "reasoning", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("chat_events", "round", "INTEGER NOT NULL DEFAULT 0")
	// v27b：chat_events.seq 统一为「会话内单调递增展示序」——聊天行与执行轨迹行共用同一序号空间，
	// ORDER BY seq 即真实先后（不再依赖 rowid 这一实现细节，也不再与 messages.seq 混用）。
	// 幂等：仅当仍存在 seq<=0 的旧行时才执行；重编号后每行 seq>0，后续启动直接跳过。
	ds.backfillChatEventSeq()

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

// backfillAgentLoopPassScore 把存量 agentloop_nodes 的 pass_score 回填为 0（禁用阈值）。
//
// 该列历史默认 80，但引擎此前从不读取（死字段），真实行为即「无阈值判定」。
// 如今 pass_score 已接入引擎（judge/validate 节点按分数是否达标判定通过），
// 且语义约定 pass_score<=0 = 不启用阈值，故把存量值统一回退为 0，保留原行为。
// 幂等：第二次执行影响 0 行。
func (ds *DataStore) backfillAgentLoopPassScore() {
	res, err := ds.db.Exec("UPDATE agentloop_nodes SET pass_score=0 WHERE pass_score<>0")
	if err != nil {
		common.LogOf("SqliteDataSource").Errorf("回填 agentloop_nodes.pass_score 失败: %v", err)
		return
	}
	if n, e := res.RowsAffected(); e == nil && n > 0 {
		common.LogOf("SqliteDataSource").Infof("迁移：回填 %d 个 agentloop 节点的 pass_score 为 0（禁用阈值）", n)
	}
}

// backfillChatEventSeq 把 chat_events.seq 重编号为「会话内 1..N 连续序」（v27b）。
//
// 历史库里轨迹行 seq 恒为 0、聊天行沿用 messages.seq，二者交错 → ORDER BY seq 排序错乱。
// 按 rowid 顺序（=插入/执行先后）给每个会话的 chat_events 重编号，使 ORDER BY seq 即真实先后。
//
// 幂等 + 廉价：仅当存在 seq<=0 的旧行时执行全表重编号；重编号后所有行 seq>0，后续启动直接跳过，
// 不对已正确的新数据做任何写操作。
//
// 关联性说明：遗留数据兼容清理（task_store.DeleteByID 第 5 步，按 session_id+seq 删 task_id='' 的旧行）
// 依赖 chat_events.seq==messages.seq。对于「无 task_id 的遗留会话」，其 chat_events 只有聊天行、与 messages
// 一一对应且同序插入，重编号后 chat_events 的 1..N 恰等于该会话 messages.seq 的 1..N，故关联仍然成立，
// 无需改动 task_store。
func (ds *DataStore) backfillChatEventSeq() {
	var hasZero int
	if err := ds.db.QueryRow("SELECT 1 FROM chat_events WHERE seq<=0 LIMIT 1").Scan(&hasZero); err != nil {
		if err == sql.ErrNoRows {
			return // 表为空，无需处理
		}
		common.LogOf("SqliteDataSource").Errorf("迁移：探测 chat_events.seq<=0 失败: %v", err)
		return
	}
	if hasZero == 0 {
		return // 已无旧行，跳过（幂等：新数据 seq 恒 >0）
	}
	res, err := ds.db.Exec(
		"UPDATE chat_events SET seq = (" +
			"SELECT COUNT(*) FROM chat_events AS c2 " +
			"WHERE c2.session_id = chat_events.session_id AND c2.rowid <= chat_events.rowid)")
	if err != nil {
		common.LogOf("SqliteDataSource").Errorf("迁移：重编号 chat_events.seq 失败: %v", err)
		return
	}
	if n, e := res.RowsAffected(); e == nil && n > 0 {
		common.LogOf("SqliteDataSource").Infof("迁移：重编号 %d 条 chat_events 行为会话内连续序", n)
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
// model_defaults 表。所有步骤幂等，可在任意版本库上重复执行。
func (ds *DataStore) migrateModelConfigDefault() {
	hasIsDefault := ds.hasColumn("model_configs", "is_default")
	// 1. 老库升级：把 is_default=1 行的数据迁移到 model_defaults（仅当目标为空且列存在）
	if hasIsDefault && ds.countRows("SELECT COUNT(*) FROM model_defaults") == 0 {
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
		"INSERT INTO model_defaults(id,provider,model,base_url,api_key,temperature,"+
			"max_tokens,timeout_ms,connect_timeout_ms,max_retries,thinking,"+
			"image_url_enabled,reasoning_effort) "+
			"VALUES('global',?,?,?,?,?,?,?,?,?,?,?,?)",
		provider, model, baseURL, apiKey, temperature, maxTokens, timeoutMs,
		connectTimeoutMs, maxRetries, thinking, imageURLEnabled, reasoningEffort)
	if err != nil {
		common.LogOf("SqliteDataSource").Errorf("迁移写入 model_defaults 失败: %v", err)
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
