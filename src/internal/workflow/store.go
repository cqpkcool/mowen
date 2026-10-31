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
type Workflow struct {
	ID           string
	Name         string
	Builtin      bool   // 内置工作流（默认工作流 / 自动投简历），不可删除
	Enabled      bool   // 是否启用（auto 触发时是否有效）
	Trigger      string // TriggerManual / TriggerAuto
	Cron         string // 兼容 cron（可选）
	IntervalSec  int    // auto 触发间隔（秒）
	Graph        WorkflowGraph
	CreatedAt    int64
	UpdatedAt    int64
	LastRunAt    int64
	LastStatus   string
	LastSummary  string
	NextRunAt    int64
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
	}
	for _, st := range stmts {
		if _, err := s.db.Exec(st); err != nil {
			return common.ErrInternal("建工作流表失败: "+st, err)
		}
	}
	return nil
}

// List 列举全部工作流（按创建顺序）。
func (s *Store) List() ([]Workflow, error) {
	rows, err := s.db.Query(`SELECT id,name,builtin,enabled,trigger,cron,interval_sec,graph_json,created_at,updated_at,last_run_at,last_status,last_summary,next_run_at FROM workflow_defs ORDER BY created_at ASC`)
	if err != nil {
		return nil, common.ErrInternal("列举工作流失败", err)
	}
	defer rows.Close()
	var out []Workflow
	for rows.Next() {
		var w Workflow
		var builtin, enabled, createdAt, updatedAt, lastRunAt, nextRunAt int64
		var gj string
		if err := rows.Scan(&w.ID, &w.Name, &builtin, &enabled, &w.Trigger, &w.Cron, &w.IntervalSec, &gj, &createdAt, &updatedAt, &lastRunAt, &w.LastStatus, &w.LastSummary, &nextRunAt); err != nil {
			return nil, common.ErrInternal("扫描工作流失败", err)
		}
		w.Builtin = builtin != 0
		w.Enabled = enabled != 0
		w.CreatedAt = createdAt
		w.UpdatedAt = updatedAt
		w.LastRunAt = lastRunAt
		w.NextRunAt = nextRunAt
		if gj != "" {
			var g WorkflowGraph
			if err := json.Unmarshal([]byte(gj), &g); err == nil {
				w.Graph = g
			}
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// Get 按 id 取；不存在返回 (nil, nil)。
func (s *Store) Get(id string) (*Workflow, error) {
	rows, err := s.db.Query(`SELECT id,name,builtin,enabled,trigger,cron,interval_sec,graph_json,created_at,updated_at,last_run_at,last_status,last_summary,next_run_at FROM workflow_defs WHERE id=?`, id)
	if err != nil {
		return nil, common.ErrInternal("查询工作流失败", err)
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, nil
	}
	var w Workflow
	var builtin, enabled, createdAt, updatedAt, lastRunAt, nextRunAt int64
	var gj string
	if err := rows.Scan(&w.ID, &w.Name, &builtin, &enabled, &w.Trigger, &w.Cron, &w.IntervalSec, &gj, &createdAt, &updatedAt, &lastRunAt, &w.LastStatus, &w.LastSummary, &nextRunAt); err != nil {
		return nil, common.ErrInternal("扫描工作流失败", err)
	}
	w.Builtin = builtin != 0
	w.Enabled = enabled != 0
	w.CreatedAt = createdAt
	w.UpdatedAt = updatedAt
	w.LastRunAt = lastRunAt
	w.NextRunAt = nextRunAt
	if gj != "" {
		_ = json.Unmarshal([]byte(gj), &w.Graph)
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
	gj, err := json.Marshal(w.Graph)
	if err != nil {
		gj = []byte("{}")
	}
	const upsert = `INSERT INTO workflow_defs
		(id,name,builtin,enabled,trigger,cron,interval_sec,graph_json,created_at,updated_at,last_run_at,last_status,last_summary,next_run_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
		name=excluded.name, builtin=excluded.builtin, enabled=excluded.enabled, trigger=excluded.trigger,
		cron=excluded.cron, interval_sec=excluded.interval_sec, graph_json=excluded.graph_json,
		updated_at=excluded.updated_at, next_run_at=excluded.next_run_at`
	_, err = s.db.Exec(upsert, w.ID, w.Name, b2i(w.Builtin), b2i(w.Enabled), w.Trigger, w.Cron, w.IntervalSec, string(gj), w.CreatedAt, now, w.LastRunAt, w.LastStatus, w.LastSummary, w.NextRunAt)
	if err != nil {
		return common.ErrInternal("保存工作流失败", err)
	}
	w.UpdatedAt = now
	return nil
}

// Delete 删除工作流（内置不可删，由调用方拦截）。
func (s *Store) Delete(id string) error {
	if _, err := s.db.Exec(`DELETE FROM workflow_runs WHERE workflow_id=?`, id); err != nil {
		return common.ErrInternal("删除工作流执行记录失败", err)
	}
	if _, err := s.db.Exec(`DELETE FROM workflow_defs WHERE id=?`, id); err != nil {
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
	if _, err := s.Get(BuiltinDefaultID); err == nil {
		// 已存在则不再重复播种（幂等）
	}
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
	BuiltinDefaultID    = "wf_builtin_default"
	BuiltinAutoApplyID  = "wf_builtin_auto_apply"
)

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
		Graph: WorkflowGraph{Nodes: nodes, Edges: edges},
	}
}

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
