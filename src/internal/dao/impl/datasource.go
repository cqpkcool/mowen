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
// v9：新增会话级用量表 messages_compactions（见 migrate_v9.go 的原地接管）。
// v10：不改表，只改数据——摘掉存量画布上的独立压缩节点（见 migrate_v10.go）。
// v11：round_traces 加 compaction_json 一列（逐轮的压缩读数，见 migrate 的补列与评审 D-6）。
// v12：删两张无人读写的表 todos / compression_snapshots（见 migrate_v12.go 的顺序约束）。
// v13：role_presets 加 default_tools 一列（角色预设的默认工具白名单，空串 = 不限制）。
// v14：messages 加 snap_from / snap_to 两列（本轮开工与收尾两张影子快照的 tree 哈希），
// 供「点开本轮改过的某个文件看它改了哪几行」定位到那一轮那一对 tree。
// v15：context_archives 的 (session_id, seq) 从「加速器」升格为「唯一约束」（见 migrate_v15.go：
// 先零删除地重编号存量重复，schema 才建得出那个唯一索引）。
// v16：context_compactions 加 folded_ids_json 一列（手动压缩这一次软移出了哪些 messages 行），
// 走 .sql 声明 + 下面 ensureColumn 补列，没有独立迁移文件——只加列，不改名也不搬数据。
// v17：新增知识库台账两表 knowledge_bases / knowledge_docs（见 schema-unified.sql 的 kb 域段）。
// 同样没有独立迁移文件：两张全新表由 ensureSchema 的 CREATE TABLE IF NOT EXISTS 在存量库上直接建出，
// 无旧名可改、无数据可搬。存量库升级后这两张表是空的（用户还没建过库），这是事实而非缺陷。
// v18：role_presets 加 loop_type 一列（这张角色卡建议跑哪种默认画布，空串 = 不表态）。
// 补列走 .sql 声明 + 下面 ensureColumn，与 v13/v16 同形。
// 唯一的数据动作是把两张**非内置**存量预设按名字对齐到它们本来就该配的类型（见 migrate_v18.go）——
// 内置那三张不走这里，由 RolePresetDao.EnsureBuiltIns 的对齐式播种补，两条路不能混。
// v19：出厂画布「简历模板助手」换形（交付那一串改成 模型调用约束 → 模板渲染 → 文档转换 三枚工程侧节点）。
// 同样没有 DDL：三张 agentloop 表早就在了，这一轮只换数据。
// 唯一的数据动作是把**签名仍是旧出厂形状**的那几张重播种成新形状（见 migrate_v19.go）——
// 判据是节点多重集 + 边数逐条相同，用户动过一个字节（改名/加节点/删节点）就原样留着：
// 播种不变量不许删用户画布，这条比「让存量库立刻用上新节点」优先。
// v20：删评审委员会六张表（reviewers / reviewer_runs / reviewer_messages / reviewer_decisions /
// task_review_cycles / task_review_verdicts）。评审功能整体退役，这些表已无任何读者与写者；
// 存量库由 migrate_v20.go 按「先子后父」逐个 DROP（见该文件里的顺序理由）。
const schemaVersion = "20"

// metaLegacyPassScoreZeroed 是「死字段时代留下的 pass_score 已经回填过一次」的记号，
// 落在 schema_meta 里（见 backfillAgentLoopPassScore 为什么必须只跑一次）。
const metaLegacyPassScoreZeroed = "legacy_pass_score_zeroed"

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
	// v15 清 context_archives 的重复 seq，必须排在 ensureSchema **之前**：schema 那一步要建
	// (session_id, seq) 的唯一索引，存量重复没清就直接建不出来，而 ensureSchema 的失败是
	// 「整个库打不开」这种量级——比慢一点严重得多。
	ds.migrateV15()
	if err = ds.ensureSchema(); err != nil {
		_ = db.Close()
		return nil, err
	}
	// v9 只新增表 + 搬数据（无改名、无删表），所以它必须排在 ensureSchema **之后**：
	// 接管的目标表由 .sql 声明来建，排在前面会先撞上「no such table」。
	ds.migrateV9()
	// v10 同样排在 ensureSchema 之后：它一行 DDL 都不做，只改存量画布的数据，
	// 而读写的 agentloop_nodes / agentloop_edges 由 .sql 建出。
	ds.migrateV10()
	// v12 删表，必须排在 v9 之后：v9 是 compression_snapshots 最后一个读者，先删就跑不掉历史。
	ds.migrateV12()
	// v18 补数据，必须排在 ensureSchema 之后：它写的 loop_type 列由 .sql 声明 + ensureColumn 补出，
	// 两步没跑完就 UPDATE 会撞「no such column」。
	ds.migrateV18()
	// v19 换数据，同样排在 ensureSchema 之后：它读写的 agentloop_graphs / _nodes / _edges 由 .sql 建出，
	// 且新形状里那三枚节点类型必须由此刻已经编译进包的执行器注册表认得（否则播种出一条画布上跑不了的节点）。
	ds.migrateV19()
	// v20 删评审委员会六张表，排在 ensureSchema 之后：新库由 .sql 不再建它们（DROP IF EXISTS 零操作），
	// 存量库在这里按「先子后父」逐个删；migrate() 里的补列步骤也不再碰这些表。
	ds.migrateV20()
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

// execer 收口 *sql.DB 与 *sql.Tx 的公共方法面：写体只依赖这两个方法，
// 于是同一份「读 MAX(seq) → INSERT」能原样跑在一次 Exec 里，也能跑在一次事务里 ——
// 不必维护两份 SQL（两份必分叉）。
type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
	QueryRow(query string, args ...any) *sql.Row
}

// ExecTx 在一把 ds.mu 之内开一个事务：fn 返回错误就整体回滚，成功才提交。
//
// 两条自锁红线（与 task_store.go 里点过名的是同一件事）：
//   - fn 里绝不能再进 ds.Exec / ds.ExecTx —— 单连接 + 同一把 mutex，重入即死锁；
//   - fn 里不许开着 rows 再执行下一条。
//
// fn 的错误**不做翻译**原样返回：调用方要靠 errors.Is 认自己的哨兵错误
// （比如「会话父行不存在，跳过」这种不是故障的情况），translateErr 会把它糊成内部错误。
func (ds *DataStore) ExecTx(fn func(*sql.Tx) error) error {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	tx, err := ds.db.Begin()
	if err != nil {
		return translateErr(err)
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback() // 回滚失败不改写返回值：病因在 fn 里那条，这里只是收尾噪声
		return err
	}
	if err := tx.Commit(); err != nil {
		_ = tx.Rollback()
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
	// v14：那一轮的两张影子快照（tree 哈希）。芯片上的 +A −M 只说「改了多少」，要点开看
	// 「改了哪几行」必须能定位回**那一轮**那一对 tree —— 只存 files_json 的话，事后重算出来的是
	// 「相对现在」，会被后续轮次的写入混进来。
	ds.ensureColumn("messages", "snap_from", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("messages", "snap_to", "TEXT NOT NULL DEFAULT ''")
	// model_configs：推理强度分级，空串表示不指定（v8）；v9 的 is_default 下线见下
	ds.ensureColumn("model_configs", "reasoning_effort", "TEXT NOT NULL DEFAULT ''")
	ds.migrateModelConfigDefault()
	// 任务关联（v10 / v12 / v25）：删除任务时级联清理消息；逐轮追踪绑定任务与工具定义
	ds.ensureColumn("messages", "task_id", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("chat_events", "task_id", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("round_traces", "task_id", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("round_traces", "submitted_tools", "TEXT NOT NULL DEFAULT '[]'")
	// 逐轮的压缩读数（v11）：本轮动没动手、停在哪一级、省了多少。只存读数，前后两份全量
	// 仍只在 context_compactions 一处（方案 §1.4 / 评审 D-6）。
	ds.ensureColumn("round_traces", "compaction_json", "TEXT NOT NULL DEFAULT ''")
	// 手动压缩这一次移出了哪几行（v16）：CompactSessionNow 配对出来的 id 名单。
	// 没有它，「撤销这一次压缩」无从谈起——名单算完就扔，库里只剩一份按内容截断的前后快照。
	ds.ensureColumn("context_compactions", "folded_ids_json", "TEXT NOT NULL DEFAULT ''")
	// 角色预设的默认工具白名单（v13）：JSON 字符串数组；空串 = 该预设不表态，
	// worker 保持原有勾选。注意与 "[]"（限制但零工具）不同，两者不能合并。
	ds.ensureColumn("role_presets", "default_tools", "TEXT NOT NULL DEFAULT ''")
	// 角色预设建议的默认画布类型（v18）：13 选 1 的字面值，空串 = 不表态（员工沿用当前画布）。
	// 缺省必须是空串而不是 'standard'：那张卡没表达过的意思，不能被读成「把这张画布重铺一遍」。
	ds.ensureColumn("role_presets", "loop_type", "TEXT NOT NULL DEFAULT ''")
	// 画布「默认类型」（v-agentloop-type）：切换类型即重 seeds 对应流程，引擎只读图、不读类型
	ds.ensureColumn("agentloop_graphs", "loop_type", "TEXT NOT NULL DEFAULT 'standard'")
	// agentloop_runs.task_id（v23）：使「删除任务 / 清空会话」能精确级联清理运行记录
	ds.ensureColumn("agentloop_runs", "task_id", "TEXT NOT NULL DEFAULT ''")
	// 需求第八节（v17 / v18）：任务链 + 来源区分（任务行与链聚合都按这四列）
	ds.ensureColumn("tasks", "parent_task_id", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("tasks", "root_task_id", "TEXT NOT NULL DEFAULT ''")
	ds.ensureColumn("tasks", "source", "TEXT NOT NULL DEFAULT 'user'")
	ds.ensureColumn("tasks", "source_name", "TEXT NOT NULL DEFAULT ''")
	// 附件随任务走（v26）：请求在 claim 之后由任务行重建，落不到这一列就等于附件在排队时丢了。
	ds.ensureColumn("tasks", "attachments_json", "TEXT NOT NULL DEFAULT '[]'")
	ds.ensureColumn("messages", "source", "TEXT NOT NULL DEFAULT 'user'")
	ds.ensureColumn("messages", "source_name", "TEXT NOT NULL DEFAULT ''")
	// 历史数据回填：v18 之前建的任务没有 root_task_id，统一回填为「自身 id」（即把自己当作链头）。
	// 这些任务本身就是用户原始提交，把自己当根在语义上是正确的。
	ds.backfillTaskRootID()
	// agentloop 判定节点的 pass_score 语义落地（v23）、请求/响应留档（v26 / v28）
	ds.ensureColumn("agentloop_node_runs", "request_json", "TEXT NOT NULL DEFAULT '{}'")
	ds.ensureColumn("agentloop_node_runs", "response_json", "TEXT NOT NULL DEFAULT '{}'")
	// 一次性回填：把死字段时代留下的 pass_score 清成 0（schema_meta 记号封口，重启不再重跑）。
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
	// 进程被杀留下的「正在执行」轨迹行收尾（前端据此画呼吸态；旧运行早已不存在，呼吸是撒谎）。
	ds.settleStaleTraceRunning()

	// 知识域（v17）：库行记下「这台库的向量此刻落在哪台 server 上」。画布节点上那一格地址可以留空
	// （＝用全机默认 ai.kb.qdrantBaseUrl），也可以指向另一台实例，而「上次入库在 A、这次生效的是 B」
	// 这件事只有这一列说得出——向量在 A、这次打到 B 的结果是 0 条命中，与「资料库里确实没有」在输出上
	// 一模一样，不记就没人分辨得出。它的读取者是懒索引那条判据（`nodes.knowledgeEnsureIndexed`：台账 ready
	// 且地址对得上才跳过入库），不是检索完之后另发一句告警。存量库里这两张表已经建好（v17 已经跑过），
	// 所以靠补列而不是只改声明。
	ds.ensureColumn("knowledge_bases", "server_url", "TEXT NOT NULL DEFAULT ''")

	// 知识域（v17 续）：文档行记「这一篇是不是面板直接建出来的（磁盘上没有对应源文件）」。
	// 唯一的读者是整目录扫描的剪枝那一步（kb.ingest.go 的 prune）——扫描把「台账有、这轮没扫到文件」的篇目
	// 当成已消失而删；面板「新增文档块」建出来的那些篇天生就没有文件，不豁免的话下一次扫描会静默抹掉。
	// 与 server_url 同一补法：存量库里这张表已建好（v17 已跑过），靠补列而不是只改声明。
	ds.ensureColumn("knowledge_docs", "manual", "INTEGER NOT NULL DEFAULT 0")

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
// 规则：空 root_task_id 的行一律把「自身 id」当作链头。这是安全的——v17 之前不存在派生子任务，
// 所有任务都是用户原始提交，本就是各自链的根。派生子任务自 v18 起由 insertTask 在插入时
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
// 如今 pass_score 已接入引擎（judge/validate 按分数是否达标判通过，e2e 的分数线同一列），
// 且语义约定 pass_score<=0 = 不启用阈值，故把存量值统一回退为 0，保留升级前的行为。
//
// 一次性守卫（缺了它就是删用户数据）：`pass_score<>0` 这个条件区分不出「死字段时代留下的 80」和
// 「用户在面板上刚填的 90」——两者都是非零。没有守卫时每次启动都会把用户设的分数线清零，
// 表现是「填了、存了、重启回到 0」，同时回环重生成行为静默改变。回填只需要在「本改动上线那一刻」
// 的老库上跑一次，所以用 schema_meta 记号封口；新库第一次启动即写入记号，此后零操作。
// 更新失败时不写记号（下次启动重试），成功才写，记号值记下当时清掉了几行。
func (ds *DataStore) backfillAgentLoopPassScore() {
	if ds.hasMeta(metaLegacyPassScoreZeroed) {
		return
	}
	res, err := ds.db.Exec("UPDATE agentloop_nodes SET pass_score=0 WHERE pass_score<>0")
	if err != nil {
		common.LogOf("SqliteDataSource").Errorf("回填 agentloop_nodes.pass_score 失败: %v", err)
		return
	}
	n, e := res.RowsAffected()
	if e != nil {
		common.LogOf("SqliteDataSource").Errorf("回填 agentloop_nodes.pass_score 计数失败: %v", e)
		n = -1
	} else if n > 0 {
		common.LogOf("SqliteDataSource").Infof("迁移：回填 %d 个 agentloop 节点的 pass_score 为 0（禁用阈值）", n)
	}
	if _, err := ds.db.Exec(
		"INSERT INTO schema_meta(key,value) VALUES(?,?) "+
			"ON CONFLICT(key) DO UPDATE SET value=excluded.value",
		metaLegacyPassScoreZeroed, fmt.Sprintf("%d", n)); err != nil {
		common.LogOf("SqliteDataSource").Errorf("写入 %s 记号失败: %v", metaLegacyPassScoreZeroed, err)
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
// 关联性说明：遗留数据兼容清理（task_store.DeleteByID 第 5 步，按 session_id+seq 删 task_id=” 的旧行）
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

// settleStaleTraceRunning 启动时把库里残留的 status=1（正在执行）轨迹行统一置为完成。
//
// 正常收尾由 traceRecorder.Finish 负责（RunChat 的 defer + 队列排空屏障）；唯一漏下
// status=1 的途径是进程被杀/崩溃 —— defer 根本没机会跑。前端刷新重建（trace.js buildFromRows）
// 会让最后一条 status=1 节点画呼吸动效，于是「任务早停了节点还在呼吸」。
// 启动临界点没有任何在飞的运行（HTTP 服务尚未开始接请求），整批置完成绝对安全。
// 幂等：扫过一次后不再有 status=1 的旧行；新写入由录制器自己的状态机管理。
func (ds *DataStore) settleStaleTraceRunning() {
	res, err := ds.db.Exec(
		"UPDATE chat_events SET status=0 WHERE role IN ('trace_node','trace_output') AND status=1")
	if err != nil {
		common.LogOf("SqliteDataSource").Errorf("迁移：清扫残留 running 轨迹行失败: %v", err)
		return
	}
	if n, e := res.RowsAffected(); e == nil && n > 0 {
		common.LogOf("SqliteDataSource").Infof("迁移：清扫 %d 条残留「正在执行」轨迹行为完成态", n)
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

// hasMeta 查 schema_meta 里是否存在某个键（一次性数据迁移的守卫；表还不存在时按「没有」处理）。
func (ds *DataStore) hasMeta(key string) bool {
	var v string
	if err := ds.db.QueryRow("SELECT value FROM schema_meta WHERE key=?", key).Scan(&v); err != nil {
		return false
	}
	return true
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

// DB 暴露底层连接，供独立数据层包（如 src/internal/loop/dao）注入使用。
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
