package workflow

import (
	"database/sql"
	"encoding/json"
	"time"

	"github.com/mowen/mowen-go/src/internal/applypilot"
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
)

// 触发方式。
const (
	TriggerManual = "manual" // 仅手动触发
	TriggerAuto   = "auto"   // 按 IntervalSec 周期无任值守运行
)

// 运行结果状态。
const (
	RunOK      = "ok"
	RunFailed  = "failed"
	RunSkipped = "skipped"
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
type GraphEdge struct {
	ID   string `json:"id"`
	From string `json:"from"`
	To   string `json:"to"`
}

// WorkflowGraph 工作流画布的完整图（节点 + 边）。与 agentloop / 定时任务画布同表达范式。
type WorkflowGraph struct {
	Nodes []GraphNode `json:"nodes"`
	Edges []GraphEdge `json:"edges"`
}

// Workflow 一个工作流定义（= 一张带触发策略的工作流画布）。
//
// 工作流画布只编排「工作流」本身，不复刻 agentloop 的内部节点——agentloop 是员工（worker）
// 名下那张画布，已经在那边设计好了，这里只引用。引用分两层：
//   - Workflow.WorkerID + Workflow.LoopType：整条工作流默认用哪个员工的哪个 agentloop；
//   - 节点 config["loopType"]：单个节点可覆盖工作流默认值（空 = 跟随工作流）。
type Workflow struct {
	ID          string
	Name        string
	Builtin     bool   // 内置工作流（默认工作流 / 自动投简历），不可删除
	Enabled     bool   // 是否启用（auto 触发时是否有效）
	Trigger     string // TriggerManual / TriggerAuto
	Cron        string // 兼容 cron（可选）
	IntervalSec int    // auto 触发间隔（秒）
	WorkerID    string // 绑定的员工；决定 LoopType 下拉的候选与执行时调哪张 agentloop 画布
	LoopType    string // 工作流级默认 agentloop 类型（空 = 跟随该员工画布当前类型）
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

// Run 一次触发的执行记录。
type Run struct {
	ID            string
	WorkflowID    string
	TriggerAt     int64
	TriggerReason string
	Status        string
	Summary       string
	DurationMs    int64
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
	{"loop_type", "TEXT NOT NULL DEFAULT ''"},
}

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

// EnsureSchema 建表。
func (s *Store) EnsureSchema() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS workflow_defs (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL DEFAULT '',
			builtin INTEGER NOT NULL DEFAULT 0,
			enabled INTEGER NOT NULL DEFAULT 0,
			trigger TEXT NOT NULL DEFAULT 'manual',
			cron TEXT NOT NULL DEFAULT '',
			interval_sec INTEGER NOT NULL DEFAULT 0,
			worker_id TEXT NOT NULL DEFAULT '',
			loop_type TEXT NOT NULL DEFAULT '',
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
			duration_ms INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_workflow_runs_wf ON workflow_runs(workflow_id, trigger_at)`,
		// 老版本 Save 漏写 created_at（新行落 0），列表按创建顺序排时会全部挤到最前；用 updated_at 回填一次。
		`UPDATE workflow_defs SET created_at=updated_at WHERE created_at=0`,
	}
	for _, st := range stmts {
		if _, err := s.db.Exec(st); err != nil {
			return common.ErrInternal("建工作流表失败: "+st, err)
		}
	}
	for _, c := range wfDefCols {
		s.ensureColumn(c.col, c.ddl)
	}
	return nil
}

// wfDefSelectCols SELECT 列清单（与 wfScanWorkflow 的 Scan 顺序一一对应）。
//
// ⚠ 加列必须同时改这里和 Scan：漏改 SELECT 是静默杀伤——保存写进去了、读回来恒为空串，且不报错。
const wfDefSelectCols = `id,name,builtin,enabled,trigger,cron,interval_sec,worker_id,loop_type,graph_json,created_at,updated_at,last_run_at,last_status,last_summary,next_run_at`

// wfScanWorkflow 按 wfDefSelectCols 的顺序扫一行。
func wfScanWorkflow(sc func(dest ...any) error) (Workflow, error) {
	var w Workflow
	var builtin, enabled, createdAt, updatedAt, lastRunAt, nextRunAt int64
	var gj string
	if err := sc(&w.ID, &w.Name, &builtin, &enabled, &w.Trigger, &w.Cron, &w.IntervalSec,
		&w.WorkerID, &w.LoopType, &gj, &createdAt, &updatedAt, &lastRunAt, &w.LastStatus, &w.LastSummary, &nextRunAt); err != nil {
		return w, err
	}
	w.Builtin = builtin != 0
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
		(id,name,builtin,enabled,trigger,cron,interval_sec,worker_id,loop_type,graph_json,created_at,updated_at,last_run_at,last_status,last_summary,next_run_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
		name=excluded.name, builtin=excluded.builtin, enabled=excluded.enabled, trigger=excluded.trigger,
		cron=excluded.cron, interval_sec=excluded.interval_sec,
		worker_id=excluded.worker_id, loop_type=excluded.loop_type,
		graph_json=excluded.graph_json,
		updated_at=excluded.updated_at, next_run_at=excluded.next_run_at`
	_, err = s.db.Exec(upsert, w.ID, w.Name, b2i(w.Builtin), b2i(w.Enabled), w.Trigger, w.Cron, w.IntervalSec,
		w.WorkerID, w.LoopType, string(gj), w.CreatedAt, now, w.LastRunAt, w.LastStatus, w.LastSummary, w.NextRunAt)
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

// AddRun 写入一条执行记录。
func (s *Store) AddRun(r *Run) error {
	if r.ID == "" {
		r.ID = common.IDOf("wr")
	}
	if r.TriggerAt == 0 {
		r.TriggerAt = time.Now().UnixMilli()
	}
	_, err := s.db.Exec(`INSERT INTO workflow_runs (id,workflow_id,trigger_at,trigger_reason,status,summary,duration_ms) VALUES (?,?,?,?,?,?,?)`,
		r.ID, r.WorkflowID, r.TriggerAt, r.TriggerReason, r.Status, r.Summary, r.DurationMs)
	if err != nil {
		return common.ErrInternal("写入工作流执行记录失败", err)
	}
	return nil
}

// ListRuns 取某工作流最近 limit 条执行记录（倒序）。
func (s *Store) ListRuns(workflowID string, limit int) ([]Run, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT id,workflow_id,trigger_at,trigger_reason,status,summary,duration_ms FROM workflow_runs WHERE workflow_id=? ORDER BY trigger_at DESC LIMIT ?`, workflowID, limit)
	if err != nil {
		return nil, common.ErrInternal("列举工作流执行记录失败", err)
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		var r Run
		if err := rows.Scan(&r.ID, &r.WorkflowID, &r.TriggerAt, &r.TriggerReason, &r.Status, &r.Summary, &r.DurationMs); err != nil {
			return nil, common.ErrInternal("扫描工作流执行记录失败", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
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

// SeedBuiltins 首次启动时写入内置工作流（默认工作流 / 自动投简历）。已存在（同 id）则跳过。
func (s *Store) SeedBuiltins() error {
	def := defaultWorkflowDef()
	app := autoApplyWorkflowDef()
	for _, w := range []Workflow{def, app} {
		existing, err := s.Get(w.ID)
		if err != nil {
			return err
		}
		if existing != nil {
			continue
		}
		if w.CreatedAt == 0 {
			w.CreatedAt = time.Now().UnixMilli()
		}
		if err := s.Save(&w); err != nil {
			return err
		}
	}
	return nil
}

// BuiltinDefaultID / BuiltinAutoApplyID 内置工作流固定 id（前端据此禁用删除）。
const (
	BuiltinDefaultID   = "wf_builtin_default"
	BuiltinAutoApplyID = "wf_builtin_auto_apply"
)

// DefaultWorkflowTemplate 返回「默认工作流」的出厂画布（新建/预设加载用：不带内置 id、标为非内置）。
func DefaultWorkflowTemplate() Workflow { return asTemplate(defaultWorkflowDef()) }

// AutoApplyWorkflowTemplate 返回「自动投简历」的出厂画布（同上，但保留 auto 触发与默认间隔）。
func AutoApplyWorkflowTemplate() Workflow { return asTemplate(autoApplyWorkflowDef()) }

// asTemplate 把内置定义转成可另存的新工作流（id 由 Store.Save 生成）。
func asTemplate(w Workflow) Workflow {
	w.ID = ""
	w.Builtin = false
	w.CreatedAt = 0
	return w
}

// defaultWorkflowDef 通用「默认工作流」画布：开始 → 模型 → 分类 → 工具 → 结束（对齐 agentloop 默认画布）。
func defaultWorkflowDef() Workflow {
	return Workflow{
		ID:      BuiltinDefaultID,
		Name:    "默认工作流",
		Builtin: true,
		Enabled: true,
		Trigger: TriggerManual,
		Graph: WorkflowGraph{
			Nodes: []GraphNode{
				{ID: "n_start", Type: NodeStart, Name: "开始", X: 60, Y: 140, Config: map[string]any{}},
				{ID: "n_model", Type: NodeModel, Name: "模型思考", X: 260, Y: 140, Config: map[string]any{}},
				{ID: "n_classify", Type: NodeClassify, Name: "是否调用工具", X: 460, Y: 140, Config: map[string]any{}},
				{ID: "n_tool", Type: NodeDiscover, Name: "执行工具", X: 680, Y: 140, Config: map[string]any{}},
				{ID: "n_end", Type: NodeEnd, Name: "结束", X: 900, Y: 140, Config: map[string]any{}},
			},
			Edges: []GraphEdge{
				{ID: "e1", From: "n_start", To: "n_model"},
				{ID: "e2", From: "n_model", To: "n_classify"},
				{ID: "e3", From: "n_classify", To: "n_tool"},
				{ID: "e4", From: "n_tool", To: "n_end"},
			},
		},
	}
}

// autoApplyWorkflowDef 「自动投简历」画布：开始 → 模型 → 分类 → 发现/匹配/定制/审核/投递/跟进 → 结束。
//
// 节点类型与 applypilot.AutoApplySubAgents() 的 Stage 一致，边按 DependsOn 串联——单一事实来源。
func autoApplyWorkflowDef() Workflow {
	// 入口三元：开始 / 模型 / 分类。
	entry := []GraphNode{
		{ID: "n_start", Type: NodeStart, Name: "开始", X: 40, Y: 160, Config: map[string]any{}},
		{ID: "n_model", Type: NodeModel, Name: "模型思考", X: 220, Y: 160, Config: map[string]any{}},
		{ID: "n_classify", Type: NodeClassify, Name: "是否调用工具", X: 400, Y: 160, Config: map[string]any{}},
	}
	var nodes []GraphNode
	nodes = append(nodes, entry...)
	var edges []GraphEdge
	edges = append(edges,
		GraphEdge{ID: "e_s", From: "n_start", To: "n_model"},
		GraphEdge{ID: "e_m", From: "n_model", To: "n_classify"},
	)

	// 工具链子 Agent（applypilot 提供语义，这里落到画布坐标）。
	agents := applypilot.AutoApplySubAgents()
	x := 580
	for i, a := range agents {
		nid := "n_" + a.Stage
		nodes = append(nodes, GraphNode{
			ID:   nid,
			Type: a.Stage,
			Name: a.Name,
			X:    x,
			Y:    160 + (i%2)*0, // 同一行横向排列（横向空间更宽）
			Config: map[string]any{
				"role":   a.Role,
				"prompt": a.Prompt,
				"tools":  a.Tools,
			},
		})
		// 入口分类 → 第一个子 Agent；其余按 DependsOn 连边。
		if i == 0 {
			edges = append(edges, GraphEdge{ID: "e_c_" + a.Stage, From: "n_classify", To: nid})
		} else {
			edges = append(edges, GraphEdge{ID: "e_" + agents[i-1].Stage + "_" + a.Stage, From: "n_" + agents[i-1].Stage, To: nid})
		}
		x += 200
	}

	// 末端：最后一个子 Agent → 结束。
	end := GraphNode{ID: "n_end", Type: NodeEnd, Name: "结束", X: x, Y: 160, Config: map[string]any{}}
	nodes = append(nodes, end)
	if len(agents) > 0 {
		edges = append(edges, GraphEdge{ID: "e_last_end", From: "n_" + agents[len(agents)-1].Stage, To: "n_end"})
	}

	return Workflow{
		ID:          BuiltinAutoApplyID,
		Name:        "自动投简历",
		Builtin:     true,
		Enabled:     true,
		Trigger:     TriggerAuto,
		IntervalSec: 3600, // 默认每小时无任值守跑一轮
		Graph:       WorkflowGraph{Nodes: nodes, Edges: edges},
	}
}

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
