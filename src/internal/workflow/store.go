package workflow

import (
	"database/sql"
	"encoding/json"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
)

// 工作流画布节点类型（与 agentloop 默认画布 + applypilot 子 Agent 共用同一套词表）。
const (
	NodeStart    = "wf_start"
	NodeModel    = "wf_model"
	NodeClassify = "wf_classify"
	NodeDiscover = "wf_discover"
	NodeMatch    = "wf_match"
	NodeTailor   = "wf_tailor"
	NodeReview   = "wf_review"
	NodeApply    = "wf_apply"
	NodeFollowUp = "wf_followup"
	NodeEnd      = "wf_end"
	// 投递画布的两枚实体节点（第 18 轮）：简历与招聘源各一枚，招聘源右侧那枚输出接口挂
	// 「生成工作流」——一个招聘源适配一份在该站上真跑通过的操作序列（见 applypilot.SiteFlow）。
	NodeResume = "wf_resume"
	NodeSource = "wf_source"
	// NodeInput 「聊天录入」节点：工作流的可复用入口。它存一段默认录入内容，
	// 立即运行时可以改成任何新需求；不改就按默认内容执行（＝重放原任务）。
	// 它不是 workloop 节点，回放时 ReplaySnapshotFromWorkflow 会自然跳过它，
	// 只有「入口文本」这一格参与执行。
	NodeInput = "wf_input"
)

// 触发方式。
const (
	TriggerManual = "manual" // 仅手动触发
	TriggerAuto   = "auto"   // 按 IntervalSec 周期无任值守运行
)

// 运行结果状态。
//
// 2026-11-07 语义收敛：workflow_runs 从「派发日志」升级为「执行台账」。
// RunDispatched 是**在飞**态——派发成功那一刻只写它，agentloop 跑完由 OnComplete 回写终态；
// 过去异步派发一返回就写 RunOK，模型失败/被终止/超限在运行记录里照样是绿色「成功」。
// RunAborted / RunLimit / RunInterrupted 分别对应引擎的 aborted / limit 与服务重启时的滞留行。
const (
	RunOK          = "ok"
	RunFailed      = "failed"
	RunSkipped     = "skipped"
	RunDispatched  = "dispatched"
	RunAborted     = "aborted"
	RunLimit       = "limit"
	RunInterrupted = "interrupted"
)

// 执行台账的阶段：在飞 / 已收尾。与 Status 分开是为了「这一行还会不会再变」有一个
// 不依赖状态枚举的判据（新增终态时不用回头改调度器的判断）。
const (
	PhaseDispatched = "dispatched"
	PhaseFinal      = "final"
)

// GraphNode 工作流画布的一个节点。
type GraphNode struct {
	ID     string         `json:"id"`
	Type   string         `json:"type"`
	Name   string         `json:"name"`
	X      int            `json:"x"`
	Y      int            `json:"y"`
	Config map[string]any `json:"config"`
}

// GraphEdge 节点间有向边。
// Seq 是同一源节点上多条出边的求值顺序：workloop 的 branch / intent 选边靠它，
// 固化一张回放画布时若丢掉，多分支画布的走向就会被重排。普通画布不写，默认 0。
type GraphEdge struct {
	ID   string `json:"id"`
	From string `json:"from"`
	To   string `json:"to"`
	Seq  int    `json:"seq,omitempty"`
}

// WorkflowGraph 工作流画布的完整图（节点 + 边）。与 agentloop / 定时任务画布同表达范式。
type WorkflowGraph struct {
	Nodes []GraphNode `json:"nodes"`
	Edges []GraphEdge `json:"edges"`
}

// Workflow 一个工作流定义（= 一张带触发策略的工作流画布）。
//
// 工作流画布只编排「工作流」本身，不复刻 agentloop 的内部节点——agentloop 是员工（worker）
// 名下那张画布，已经在那边设计好了，这里只引用它：Workflow.WorkerID 决定跑哪一张。
// （曾经的第二格「AgentLoop 类型」已于 2026-11-05 整族删除：RunOptions 没有这一维，
// 引擎按 worker 取他自己那张画布，选了也不改变任何事。）
type Workflow struct {
	ID          string
	Name        string
	Enabled     bool   // 是否启用（auto 触发时是否有效）
	Trigger     string // TriggerManual / TriggerAuto
	Cron        string // 兼容 cron（可选）
	IntervalSec int    // auto 触发间隔（秒）
	WorkerID    string // 绑定的员工；决定执行时调哪张 agentloop 画布、文件参数按谁的工作目录解析
	FolderID    string // 所属文件夹 id（空 = 根层）；文件夹层次见 workflow_folders 表
	Graph       WorkflowGraph
	// GraphUnreadable / GraphErr / GraphRaw 只在**读侧**存在：库里那份 graph_json 解析不出来时，
	// 空画布与坏画布在界面上长得一样（都是没有节点），病因却不同——前者是用户没画，
	// 后者是盘上的字节读不出来。不标记就会把「读不出来」报成「缺少开始节点」，
	// 而用户随手一次保存（改间隔、启停）会把还能捞回来的原文覆盖成 {}。
	GraphUnreadable bool
	GraphErr        string
	GraphRaw        string
	CreatedAt       int64
	UpdatedAt       int64
	LastRunAt       int64
	LastStatus      string
	LastSummary     string
	NextRunAt       int64
}

// Run 一次触发的执行记录（= 执行台账的一行）。
//
// LoopRunID 是这一轮真正跑模型的 agentloop_runs.id：过去两表之间没有任何可 join 的字段，
// 事后想补账都补不上；终止按钮也只能按员工扫全部在飞 run，容易误伤同员工别的工作流。
// FinishedAt 为 0 = 还没收尾；Phase 为 dispatched 的行会被启动清扫收成 interrupted。
type Run struct {
	ID            string
	WorkflowID    string
	TriggerAt     int64
	TriggerReason string
	Status        string
	Summary       string
	DurationMs    int64
	LoopRunID     string
	Phase         string
	FinishedAt    int64
}

// Folder 工作流左栏的一个目录节点（用户自建的任意分类层级）。
// ParentID 为空 = 根层；同一层里可有任意多个目录与工作流。目录本身独立于工作流存在，
// 所以空目录也必须落库（否则「先建一个分类、再把工作流拖进去」这一步做不成）。
type Folder struct {
	ID        string
	Name      string
	ParentID  string // 父目录 id；空 = 根层
	CreatedAt int64
	UpdatedAt int64
}

// Store 工作流持久化层（两张表：workflow_defs / workflow_runs）。红线同 schedule：复用全局单连接 *sql.DB。
type Store struct{ db *sql.DB }

// NewStore 构造。
func NewStore(db *sql.DB) *Store { return &Store{db: db} }

// wfDefCols 需幂等补齐的列（键=列名，值=DDL 类型）。
//
// CREATE TABLE IF NOT EXISTS 对「已存在的表」什么都不做，升级上来的老库必须靠 ALTER 补列。
// 漏掉这一步的症状很阴：保存不报错、读回来是空串（SELECT 不认识列名才会报错，ADD 漏了不会）。
var wfDefCols = []struct{ col, ddl string }{
	{"worker_id", "TEXT NOT NULL DEFAULT ''"},
	{"folder_id", "TEXT NOT NULL DEFAULT ''"},
}

// wfRunCols 执行台账升级要补的三列。老库 CREATE TABLE IF NOT EXISTS 不会动已存在的表，
// 缺一列就是「派发成功写进去、读回来恒为空」，且不报错——这条迁移是承重件。
var wfRunCols = []struct{ col, ddl string }{
	{"loop_run_id", "TEXT NOT NULL DEFAULT ''"},
	{"phase", "TEXT NOT NULL DEFAULT 'final'"},
	{"finished_at", "INTEGER NOT NULL DEFAULT 0"},
}

// wfDefDropCols 需幂等删除的列（2026-11-05 用户裁定：界面与代码都不再读的旋钮不留库上）。
//
// loop_type 的读者只有当年的绑定行第二枚下拉；引擎的 RunOptions 没有这一维，选了不改变任何事。
var wfDefDropCols = []string{"loop_type"}

// ensureColumn 幂等补一列：已存在则跳过。
func (s *Store) ensureColumn(col, ddl string) {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM pragma_table_info('workflow_defs') WHERE name=?`, col).Scan(&n); err != nil || n > 0 {
		return
	}
	if _, err := s.db.Exec(`ALTER TABLE workflow_defs ADD COLUMN ` + col + ` ` + ddl); err != nil {
		common.LogOf("workflow").Errorf("迁移补列失败 workflow_defs.%s: %v", col, err)
		return
	}
	common.LogOf("workflow").Infof("迁移：为 workflow_defs 补列 %s", col)
}

// ensureRunColumn 与 ensureColumn 同形，只是目标是 workflow_runs。
func (s *Store) ensureRunColumn(col, ddl string) {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM pragma_table_info('workflow_runs') WHERE name=?`, col).Scan(&n); err != nil || n > 0 {
		return
	}
	if _, err := s.db.Exec(`ALTER TABLE workflow_runs ADD COLUMN ` + col + ` ` + ddl); err != nil {
		common.LogOf("workflow").Errorf("迁移补列失败 workflow_runs.%s: %v", col, err)
		return
	}
	common.LogOf("workflow").Infof("迁移：为 workflow_runs 补列 %s", col)
}

// dropColumn 幂等删一列：不存在则跳过。
//
// 报错只打日志不拦启动：SQLite 低于 3.35 不认 DROP COLUMN，那种库留着这一列无害
// （没人读它），而把整模块的启动带走会让用户连列表都打不开。
func (s *Store) dropColumn(col string) {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM pragma_table_info('workflow_defs') WHERE name=?`, col).Scan(&n); err != nil || n == 0 {
		return
	}
	if _, err := s.db.Exec(`ALTER TABLE workflow_defs DROP COLUMN ` + col); err != nil {
		common.LogOf("workflow").Errorf("迁移删列失败 workflow_defs.%s: %v", col, err)
		return
	}
	common.LogOf("workflow").Infof("迁移：删除 workflow_defs 的列 %s", col)
}

// EnsureSchema 建表。
func (s *Store) EnsureSchema() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS workflow_defs (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL DEFAULT '',
			enabled INTEGER NOT NULL DEFAULT 0,
			trigger TEXT NOT NULL DEFAULT 'manual',
			cron TEXT NOT NULL DEFAULT '',
			interval_sec INTEGER NOT NULL DEFAULT 0,
			worker_id TEXT NOT NULL DEFAULT '',
			folder_id TEXT NOT NULL DEFAULT '',
			graph_json TEXT NOT NULL DEFAULT '{}',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			last_run_at INTEGER NOT NULL DEFAULT 0,
			last_status TEXT NOT NULL DEFAULT '',
			last_summary TEXT NOT NULL DEFAULT '',
			next_run_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS workflow_runs (
			id TEXT PRIMARY KEY,
			workflow_id TEXT NOT NULL,
			trigger_at INTEGER NOT NULL,
			trigger_reason TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT '',
			summary TEXT NOT NULL DEFAULT '',
			duration_ms INTEGER NOT NULL DEFAULT 0,
			loop_run_id TEXT NOT NULL DEFAULT '',
			phase TEXT NOT NULL DEFAULT 'final',
			finished_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_workflow_runs_wf ON workflow_runs(workflow_id, trigger_at)`,
		// ⚠ phase 索引不在这张表里建：老库 CREATE TABLE IF NOT EXISTS 不会动已有表，
		// phase 是下面 wfRunCols 的 ALTER 补出来的。把索引排在补列之前，SQLite 会报
		// "no such column: phase"，EnsureSchema 整体失败 ⇒ factory 不 SetWorkflow ⇒
		// 工作流与经验提炼一起降级「未装配」（2026-11-07 线上事故，见
		// TestStore_EnsureSchemaMigratesLegacyRunsTable）。
		// 左栏目录：用户自建的任意分类层级，父节点用 parent_id 指回另一行（空 = 根层）。
		`CREATE TABLE IF NOT EXISTS workflow_folders (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL DEFAULT '',
			parent_id TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		// 老版本 Save 漏写 created_at（新行落 0），列表按创建顺序排时会全部挤到最前；用 updated_at 回填一次。
		`UPDATE workflow_defs SET created_at=updated_at WHERE created_at=0`,
		// 老版本预置的两条内置工作流（「默认工作流」/「自动投简历」）已整族删除（2026-11-04 用户裁定：
		// 「一点用也没有」）。但更早版本种进库的那两行不会自己消失，启动时按固定 id 清扫——
		// 新库已没有 builtin 列，按列删会报错；这两个 id 是当年写死的常量、用户自建工作流拿不到，按 id 删两库通吃。
		// 先 run 后 defs，顺序与 Delete 同（外键开启时反过来会当场违反约束）。
		`DELETE FROM workflow_runs WHERE workflow_id IN ('wf_builtin_default','wf_builtin_auto_apply')`,
		`DELETE FROM workflow_defs WHERE id IN ('wf_builtin_default','wf_builtin_auto_apply')`,
	}
	for _, st := range stmts {
		if _, err := s.db.Exec(st); err != nil {
			return common.ErrInternal("建工作流表失败: "+st, err)
		}
	}
	for _, c := range wfDefCols {
		s.ensureColumn(c.col, c.ddl)
	}
	for _, c := range wfRunCols {
		s.ensureRunColumn(c.col, c.ddl)
	}
	for _, col := range wfDefDropCols {
		s.dropColumn(col)
	}
	// 在飞行按阶段检索：启动清扫与调度器每圈的滞留检查都按这两列过滤，没有这个索引时
	// 工作流跑久了每 15s 要全表扫一次执行历史。必须排在 wfRunCols 补列**之后**（phase 是补出来的）。
	// 索引只是性能、不是正确性前提：建不上只记日志，绝不把整个工作流模块带走。
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_workflow_runs_phase ON workflow_runs(phase, trigger_at)`); err != nil {
		common.LogOf("workflow").Warnf("执行台账阶段索引没建成（不阻断启动，查询退化为全表扫）：%v", err)
	}
	// 进程重启时，上一进程派发出去却没收到 OnComplete 的台账行不可能再有结果了。
	// 不收成 interrupted 就会永远挂着「派发中」，而真实情况是那一轮随进程一起没了。
	// cutoff=0 = 所有在飞行（启动时刻还没有本进程的在飞 run）。
	if stale, err := s.MarkStaleDispatched(0); err != nil {
		common.LogOf("workflow").Warnf("启动清扫滞留执行台账失败：%v", err)
	} else if len(stale) > 0 {
		common.LogOf("workflow").Infof("启动清扫：%d 条上一进程没跑完的执行台账已标为中断", len(stale))
	}
	return nil
}

// wfDefSelectCols SELECT 列清单（与 wfScanWorkflow 的 Scan 顺序一一对应）。
//
// ⚠ 加列必须同时改这里和 Scan：漏改 SELECT 是静默杀伤——保存写进去了、读回来恒为空串，且不报错。
const wfDefSelectCols = `id,name,enabled,trigger,cron,interval_sec,worker_id,folder_id,graph_json,created_at,updated_at,last_run_at,last_status,last_summary,next_run_at`

// wfScanWorkflow 按 wfDefSelectCols 的顺序扫一行。
func wfScanWorkflow(sc func(dest ...any) error) (Workflow, error) {
	var w Workflow
	var enabled, createdAt, updatedAt, lastRunAt, nextRunAt int64
	var gj string
	if err := sc(&w.ID, &w.Name, &enabled, &w.Trigger, &w.Cron, &w.IntervalSec,
		&w.WorkerID, &w.FolderID, &gj, &createdAt, &updatedAt, &lastRunAt, &w.LastStatus, &w.LastSummary, &nextRunAt); err != nil {
		return w, err
	}
	w.Enabled = enabled != 0
	w.CreatedAt = createdAt
	w.UpdatedAt = updatedAt
	w.LastRunAt = lastRunAt
	w.NextRunAt = nextRunAt
	if gj != "" {
		w.GraphRaw = gj
		if err := json.Unmarshal([]byte(gj), &w.Graph); err != nil {
			// 不整表失败（一条坏了不许拖垮列表），但这**一条**必须标记并留下原文：
			// 半解析出来的画布比空画布更危险，读数一律作废，只当「读不出来」处理。
			w.Graph = WorkflowGraph{}
			w.GraphUnreadable = true
			w.GraphErr = err.Error()
		}
	}
	return w, nil
}

// List 列举全部工作流（按创建顺序）。
func (s *Store) List() ([]Workflow, error) {
	rows, err := s.db.Query(`SELECT ` + wfDefSelectCols + ` FROM workflow_defs ORDER BY created_at ASC`)
	if err != nil {
		return nil, common.ErrInternal("列举工作流失败", err)
	}
	defer rows.Close()
	var out []Workflow
	for rows.Next() {
		w, err := wfScanWorkflow(rows.Scan)
		if err != nil {
			return nil, common.ErrInternal("扫描工作流失败", err)
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// Get 按 id 取；不存在返回 (nil, nil)。
func (s *Store) Get(id string) (*Workflow, error) {
	rows, err := s.db.Query(`SELECT `+wfDefSelectCols+` FROM workflow_defs WHERE id=?`, id)
	if err != nil {
		return nil, common.ErrInternal("查询工作流失败", err)
	}
	defer rows.Close()
	if !rows.Next() {
		// Next() 回 false 是两件事：库里真没这一行，或迭代中途读坏了。不分开的后果很具体——
		// handler 的 delete 拿着 w==nil 会直接跑 DELETE 并回 200，界面 toast「已删除」而那条工作流还挂在列表里；
		// 同文件的 List / ListRuns 都在循环后回问了 rows.Err()，只有这一处没有。
		if err := rows.Err(); err != nil {
			return nil, common.ErrInternal("读取工作流中断", err)
		}
		return nil, nil
	}
	w, err := wfScanWorkflow(rows.Scan)
	if err != nil {
		return nil, common.ErrInternal("扫描工作流失败", err)
	}
	return &w, nil
}

// Save 新建或更新。
func (s *Store) Save(w *Workflow) error {
	if w.ID == "" {
		w.ID = common.IDOf("wf")
	}
	if w.Trigger == "" {
		w.Trigger = TriggerManual
	}
	now := time.Now().UnixMilli()
	if w.CreatedAt == 0 {
		w.CreatedAt = now
	}
	gj, err := marshalWorkflowGraph(w)
	if err != nil {
		// 画布序列化不了就整条不存：旧写法退化成往库里写 "{}"，保存回 200、界面上画布还在，
		// 重开编辑器才发现节点全没了——而且那是唯一一次写库，已经无从恢复。
		return common.ErrInternal("工作流画布无法序列化", err)
	}
	const upsert = `INSERT INTO workflow_defs
		(id,name,enabled,trigger,cron,interval_sec,worker_id,folder_id,graph_json,created_at,updated_at,last_run_at,last_status,last_summary,next_run_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
		name=excluded.name, enabled=excluded.enabled, trigger=excluded.trigger,
		cron=excluded.cron, interval_sec=excluded.interval_sec,
		worker_id=excluded.worker_id, folder_id=excluded.folder_id,
		graph_json=excluded.graph_json,
		updated_at=excluded.updated_at, next_run_at=excluded.next_run_at`
	_, err = s.db.Exec(upsert, w.ID, w.Name, b2i(w.Enabled), w.Trigger, w.Cron, w.IntervalSec,
		w.WorkerID, w.FolderID, string(gj), w.CreatedAt, now, w.LastRunAt, w.LastStatus, w.LastSummary, w.NextRunAt)
	if err != nil {
		return common.ErrInternal("保存工作流失败", err)
	}
	w.UpdatedAt = now
	return nil
}

// marshalWorkflowGraph 出要写进 graph_json 的那一份字节。
//
// 读不出来的那一条（GraphUnreadable）若没被交回一份新画布，就**原样写回盘上那份原文**：
// 用户改个间隔、点一下启停，不该把还能靠外部修好的 JSON 覆盖成 {}；真在界面上重画了
// （节点或边有任一样）才落新画布，并就此丢掉坏标记。
func marshalWorkflowGraph(w *Workflow) ([]byte, error) {
	if w.GraphUnreadable && w.GraphRaw != "" && len(w.Graph.Nodes) == 0 && len(w.Graph.Edges) == 0 {
		return []byte(w.GraphRaw), nil
	}
	w.GraphUnreadable = false
	w.GraphErr = ""
	w.GraphRaw = ""
	return json.Marshal(w.Graph)
}

// Delete 删除工作流（内置不可删，由调用方拦截）：执行记录与定义在同一个事务里删。
//
// 两条 DELETE 必须同生共死：分开的话，第二条一失败就留下一些没有主人的 run 行——
// 列表按 workflow_defs 联接，那些记录在界面上再也看不见，但占用着库，
// 且「同名重建」时会把旧 run 一起显示出来（用户看到的「执行历史」是别的一轮）。
// 顺序仍是先 run 后定义：外键开启时反过来会当场违反约束。
func (s *Store) Delete(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return common.ErrInternal("删除工作流失败", err)
	}
	if _, err := tx.Exec(`DELETE FROM workflow_runs WHERE workflow_id=?`, id); err != nil {
		_ = tx.Rollback() // 回滚失败不改写返回值：病因在上一条 DELETE，这里只是收尾
		return common.ErrInternal("删除工作流执行记录失败", err)
	}
	if _, err := tx.Exec(`DELETE FROM workflow_defs WHERE id=?`, id); err != nil {
		_ = tx.Rollback()
		return common.ErrInternal("删除工作流失败", err)
	}
	if err := tx.Commit(); err != nil {
		return common.ErrInternal("删除工作流失败", err)
	}
	return nil
}

// wfRunSelectCols 执行台账的列序（与 wfScanRun 的 Scan 顺序一一对应）。
//
// ⚠ 加列六处联动：DDL / wfRunCols 迁移 / 这里 / wfScanRun / AddRun 的列清单与占位符 /
// AddRun 的 ON CONFLICT DO UPDATE SET。漏任何一处都是静默的（保存不报错、读回来是空）。
const wfRunSelectCols = `id,workflow_id,trigger_at,trigger_reason,status,summary,duration_ms,loop_run_id,phase,finished_at`

func wfScanRun(sc func(dest ...any) error) (Run, error) {
	var r Run
	if err := sc(&r.ID, &r.WorkflowID, &r.TriggerAt, &r.TriggerReason, &r.Status, &r.Summary,
		&r.DurationMs, &r.LoopRunID, &r.Phase, &r.FinishedAt); err != nil {
		return r, err
	}
	return r, nil
}

// AddRun 写入一条执行台账。Phase 空时按 Status 归一：dispatched 是唯一会在飞的状态。
//
// ON CONFLICT 是刻意的：调度器会预先生成 run id（同时作为 agentloop 的 TaskID 与会话后缀），
// 极端情况下（同一 id 被重复写）应当覆盖成最新读数，而不是让 INSERT 报错后整轮记录消失。
func (s *Store) AddRun(r *Run) error {
	if r.ID == "" {
		r.ID = common.IDOf("wr")
	}
	if r.TriggerAt == 0 {
		r.TriggerAt = time.Now().UnixMilli()
	}
	if r.Phase == "" {
		r.Phase = PhaseFinal
		if r.Status == RunDispatched {
			r.Phase = PhaseDispatched
		}
	}
	_, err := s.db.Exec(`INSERT INTO workflow_runs
		(id,workflow_id,trigger_at,trigger_reason,status,summary,duration_ms,loop_run_id,phase,finished_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
		status=excluded.status, summary=excluded.summary, duration_ms=excluded.duration_ms,
		loop_run_id=excluded.loop_run_id, phase=excluded.phase, finished_at=excluded.finished_at`,
		r.ID, r.WorkflowID, r.TriggerAt, r.TriggerReason, r.Status, r.Summary, r.DurationMs,
		r.LoopRunID, r.Phase, r.FinishedAt)
	if err != nil {
		return common.ErrInternal("写入工作流执行记录失败", err)
	}
	return nil
}

// FinishRun 把一条在飞台账收成终态。按 (id, workflow_id) 联合条件，避免跨工作流改错行。
// 只在 phase=dispatched 时生效：已经收尾的行不许被迟到的 OnComplete 再改一遍。
func (s *Store) FinishRun(workflowID, runID, status, summary string, durationMs, finishedAt int64) (bool, error) {
	res, err := s.db.Exec(`UPDATE workflow_runs SET status=?,summary=?,duration_ms=?,phase=?,finished_at=?
		WHERE id=? AND workflow_id=? AND phase=?`,
		status, summary, durationMs, PhaseFinal, finishedAt, runID, workflowID, PhaseDispatched)
	if err != nil {
		return false, common.ErrInternal("收尾工作流执行台账失败", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, common.ErrInternal("读取台账收尾结果失败", err)
	}
	return n > 0, nil
}

// MarkStaleDispatched 把滞留的「派发中」行收成 interrupted，返回受影响的工作流 id 列表
// （调度器据此释放对应的 inflight 位）。cutoff<=0 表示不限时间（启动清扫用）。
//
// 病因必须写进摘要：只改状态，用户看到「中断」却不知道是服务重启还是那一轮真跑挂了。
func (s *Store) MarkStaleDispatched(cutoffMs int64) ([]string, error) {
	rows, err := s.db.Query(`SELECT DISTINCT workflow_id FROM workflow_runs WHERE phase=? AND (?<=0 OR trigger_at<?)`,
		PhaseDispatched, cutoffMs, cutoffMs)
	if err != nil {
		return nil, common.ErrInternal("查询滞留执行台账失败", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, common.ErrInternal("扫描滞留执行台账失败", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, common.ErrInternal("读取滞留执行台账中断", err)
	}
	_ = rows.Close() // SQLite 单连接：rows.Next 期间禁 Exec，先关再做下面的 UPDATE。
	if len(ids) == 0 {
		return ids, nil
	}
	res, err := s.db.Exec(`UPDATE workflow_runs SET status=?, phase=?, finished_at=?,
		summary=summary || '（服务重启或执行超时，这一轮没有拿到执行结果）'
		WHERE phase=? AND (?<=0 OR trigger_at<?)`,
		RunInterrupted, PhaseFinal, time.Now().UnixMilli(), PhaseDispatched, cutoffMs, cutoffMs)
	if err != nil {
		return nil, common.ErrInternal("清扫滞留执行台账失败", err)
	}
	if _, err := res.RowsAffected(); err != nil {
		return nil, common.ErrInternal("读取清扫结果失败", err)
	}
	return ids, nil
}

// PruneRuns 每个工作流只留最近 keep 条执行台账。返回值是删掉的行数。
// 跑得久的自动工作流过去会无限增长 runs 表；ListRuns 有 LIMIT 却拦不住盘上的堆积。
func (s *Store) PruneRuns(workflowID string, keep int) (int64, error) {
	if keep <= 0 {
		keep = 200
	}
	res, err := s.db.Exec(`DELETE FROM workflow_runs WHERE workflow_id=? AND id NOT IN
		(SELECT id FROM workflow_runs WHERE workflow_id=? ORDER BY trigger_at DESC LIMIT ?)`,
		workflowID, workflowID, keep)
	if err != nil {
		return 0, common.ErrInternal("淘汰工作流执行记录失败", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, common.ErrInternal("读取淘汰结果失败", err)
	}
	return n, nil
}

// ListRuns 取某工作流最近 limit 条执行记录（倒序）。
func (s *Store) ListRuns(workflowID string, limit int) ([]Run, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT `+wfRunSelectCols+` FROM workflow_runs WHERE workflow_id=? ORDER BY trigger_at DESC LIMIT ?`, workflowID, limit)
	if err != nil {
		return nil, common.ErrInternal("列举工作流执行记录失败", err)
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		r, err := wfScanRun(rows.Scan)
		if err != nil {
			return nil, common.ErrInternal("扫描工作流执行记录失败", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteRun 删某工作流下的一条执行记录，返回是否真删掉一行。
//
// 归属必须一起判：run id 全局唯一，但接口路径里带着 workflow id，只按 id 删就成了
// 「拿 A 工作流的路径删掉 B 的记录」。删不到（id 不存在 / 不属于这条工作流）由 handler 回 404，
// 不静默报成功——用户会以为那条记录已经清掉了。
func (s *Store) DeleteRun(workflowID, runID string) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM workflow_runs WHERE id=? AND workflow_id=?`, runID, workflowID)
	if err != nil {
		return false, common.ErrInternal("删除工作流执行记录失败", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, common.ErrInternal("读取删除结果失败", err)
	}
	return n > 0, nil
}

// ClearRuns 清空某工作流全部执行记录。
//
// 刻意不动 workflow_defs 的 last_* / next_run_at：那几格是「上次运行」读数与调度器的下一次触发时间，
// 用户清的是运行记录列表，不是改调度结论。混在一起清会让自动触发的工作流凭空错过一轮。
func (s *Store) ClearRuns(workflowID string) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM workflow_runs WHERE workflow_id=?`, workflowID)
	if err != nil {
		return 0, common.ErrInternal("清空工作流执行记录失败", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, common.ErrInternal("读取清空结果失败", err)
	}
	return n, nil
}

// UpdateAfterRun 一次触发收尾：回填 last_* 与 next_run_at。
func (s *Store) UpdateAfterRun(workflowID string, nextRunAt int64, status, summary string) error {
	lastRunAt := time.Now().UnixMilli()
	_, err := s.db.Exec(`UPDATE workflow_defs SET last_run_at=?,last_status=?,last_summary=?,next_run_at=? WHERE id=?`,
		lastRunAt, status, summary, nextRunAt, workflowID)
	if err != nil {
		return common.ErrInternal("更新工作流执行情况失败", err)
	}
	return nil
}

// SetNextRunAt 仅更新下次触发时刻。
func (s *Store) SetNextRunAt(workflowID string, nextRunAt int64) error {
	if _, err := s.db.Exec(`UPDATE workflow_defs SET next_run_at=? WHERE id=?`, nextRunAt, workflowID); err != nil {
		return common.ErrInternal("更新工作流下次触发失败", err)
	}
	return nil
}

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// ListFolders 列举全部工作流目录（按创建顺序；树形结构由前端按 ParentID 组装）。
func (s *Store) ListFolders() ([]Folder, error) {
	rows, err := s.db.Query(`SELECT id,name,parent_id,created_at,updated_at FROM workflow_folders ORDER BY created_at ASC`)
	if err != nil {
		return nil, common.ErrInternal("列举工作流目录失败", err)
	}
	defer rows.Close()
	var out []Folder
	for rows.Next() {
		var f Folder
		if err := rows.Scan(&f.ID, &f.Name, &f.ParentID, &f.CreatedAt, &f.UpdatedAt); err != nil {
			return nil, common.ErrInternal("扫描工作流目录失败", err)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// GetFolder 按 id 取目录；不存在返回 (nil, nil)。
func (s *Store) GetFolder(id string) (*Folder, error) {
	rows, err := s.db.Query(`SELECT id,name,parent_id,created_at,updated_at FROM workflow_folders WHERE id=?`, id)
	if err != nil {
		return nil, common.ErrInternal("查询工作流目录失败", err)
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, common.ErrInternal("读取工作流目录中断", err)
		}
		return nil, nil
	}
	var f Folder
	if err := rows.Scan(&f.ID, &f.Name, &f.ParentID, &f.CreatedAt, &f.UpdatedAt); err != nil {
		return nil, common.ErrInternal("扫描工作流目录失败", err)
	}
	return &f, nil
}

// SaveFolder 新建或更新目录（name / parent_id 都可改）。
//
// 父目录不存在就拒：把目录挂到一根读不到的枝上，树里就再也看不见它（数据还在、界面找不到）。
func (s *Store) SaveFolder(f *Folder) error {
	if f.ID == "" {
		f.ID = common.IDOf("wfdir")
	}
	if f.ParentID != "" {
		p, err := s.GetFolder(f.ParentID)
		if err != nil {
			return err
		}
		if p == nil {
			return common.ErrBadRequest("父目录不存在")
		}
	}
	now := time.Now().UnixMilli()
	if f.CreatedAt == 0 {
		f.CreatedAt = now
	}
	const upsert = `INSERT INTO workflow_folders (id,name,parent_id,created_at,updated_at)
		VALUES (?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, parent_id=excluded.parent_id, updated_at=excluded.updated_at`
	if _, err := s.db.Exec(upsert, f.ID, f.Name, f.ParentID, f.CreatedAt, now); err != nil {
		return common.ErrInternal("保存工作流目录失败", err)
	}
	f.UpdatedAt = now
	return nil
}

// DeleteFolder 删除空目录（无子目录、无子工作流）。
//
// 非空时拦下并点名让用户先清空——级联删除会让一次误点抹掉一整棵分类，代价与「删一个目录」
// 这个动作不成比例。与工作流删除那一条同一口径（删除前必须知道自己删的是什么）。
func (s *Store) DeleteFolder(id string) error {
	var subs int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM workflow_folders WHERE parent_id=?`, id).Scan(&subs); err != nil {
		return common.ErrInternal("统计子目录失败", err)
	}
	if subs > 0 {
		return common.ErrBadRequest("该目录下还有子目录，请先清空后再删除")
	}
	var wfs int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM workflow_defs WHERE folder_id=?`, id).Scan(&wfs); err != nil {
		return common.ErrInternal("统计目录内工作流失败", err)
	}
	if wfs > 0 {
		return common.ErrBadRequest("该目录下还有工作流，请先移走或删除后再删目录")
	}
	if _, err := s.db.Exec(`DELETE FROM workflow_folders WHERE id=?`, id); err != nil {
		return common.ErrInternal("删除工作流目录失败", err)
	}
	return nil
}
