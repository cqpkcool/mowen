package schedule

import (
	"database/sql"
	"encoding/json"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
)

// 任务画布三类节点类型（与文档 N1..N3 对齐）。
const (
	NodeTypeTrigger    = "cron_trigger"
	NodeTypeWechatRead = "wechat_read"
	NodeTypeNotify     = "notify"
)

// 任务执行状态（写入 scheduled_task_runs.status 与 task.last_status）。
const (
	RunStatusOK      = "ok"
	RunStatusFailed  = "failed"
	RunStatusSkipped = "skipped"
)

// 会话策略：每次新会话 / 复用固定会话。
const (
	StrategyNew   = "new"
	StrategyReuse = "reuse"
)

// GraphNode 任务画布的一个节点（触发器 / 微信读取 / 通知）。
type GraphNode struct {
	ID     string         `json:"id"`
	Type   string         `json:"type"`
	Name   string         `json:"name"`
	X      int            `json:"x"`
	Y      int            `json:"y"`
	Config map[string]any `json:"config"`
}

// GraphEdge 节点间有向边（从触发器向下游流动）。
type GraphEdge struct {
	ID   string `json:"id"`
	From string `json:"from"`
	To   string `json:"to"`
}

// TaskGraph 任务画布的完整图（节点 + 边）。与 agentloop 画布同表达范式，只是 owner 是任务而非 worker。
type TaskGraph struct {
	Nodes []GraphNode `json:"nodes"`
	Edges []GraphEdge `json:"edges"`
}

// Task 一个通用定时任务（= 一张带 cron 触发器的工作流画布）。
type Task struct {
	ID              string
	Name            string
	Enabled         bool
	Cron            string
	Timezone        string
	SessionStrategy string // StrategyNew / StrategyReuse
	Graph           TaskGraph
	SinceTS         int64 // 微信读取游标（wechat_read 节点复用，避免重复读同一条消息）
	CreatedAt       int64
	UpdatedAt       int64
	LastRunAt       int64
	LastStatus      string
	LastSummary     string
	NextRunAt       int64 // 下一次预计触发（毫秒），0=无/已停
}

// Run 一次触发的执行记录。
type Run struct {
	ID            string
	TaskID        string
	TriggerAt     int64
	TriggerReason string // "schedule" 周期触发 / "manual" 手动立即运行
	Status        string
	Summary       string
	DurationMs    int64
}

// Store 定时任务的持久化层（两张表：scheduled_tasks / scheduled_task_runs）。
//
// 红线：复用全局单连接 *sql.DB；在 rows.Next 循环内禁止再 Exec/QueryRow（与本项目 SQLite 约束一致）。
type Store struct{ db *sql.DB }

// NewStore 构造。表的建表由 EnsureSchema 在进程启动时执行（IF NOT EXISTS，存量库安全）。
func NewStore(db *sql.DB) *Store { return &Store{db: db} }

// EnsureSchema 建表。
func (s *Store) EnsureSchema() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS scheduled_tasks (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL DEFAULT '',
			enabled INTEGER NOT NULL DEFAULT 0,
			cron TEXT NOT NULL DEFAULT '',
			timezone TEXT NOT NULL DEFAULT '',
			session_strategy TEXT NOT NULL DEFAULT 'new',
			graph_json TEXT NOT NULL DEFAULT '{}',
			since_ts INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			last_run_at INTEGER NOT NULL DEFAULT 0,
			last_status TEXT NOT NULL DEFAULT '',
			last_summary TEXT NOT NULL DEFAULT '',
			next_run_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS scheduled_task_runs (
			id TEXT PRIMARY KEY,
			task_id TEXT NOT NULL,
			trigger_at INTEGER NOT NULL,
			trigger_reason TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT '',
			summary TEXT NOT NULL DEFAULT '',
			duration_ms INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_scheduled_task_runs_task ON scheduled_task_runs(task_id, trigger_at)`,
	}
	for _, st := range stmts {
		if _, err := s.db.Exec(st); err != nil {
			return common.ErrInternal("建定时任务表失败: "+st, err)
		}
	}
	return nil
}

func (s *Store) List() ([]Task, error) {
	rows, err := s.db.Query(`SELECT id,name,enabled,cron,timezone,session_strategy,graph_json,since_ts,created_at,updated_at,last_run_at,last_status,last_summary,next_run_at FROM scheduled_tasks ORDER BY created_at ASC`)
	if err != nil {
		return nil, common.ErrInternal("列举定时任务失败", err)
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		var t Task
		var enabled, sinceTS, createdAt, updatedAt, lastRunAt, nextRunAt int64
		var gj string
		if err := rows.Scan(&t.ID, &t.Name, &enabled, &t.Cron, &t.Timezone, &t.SessionStrategy, &gj, &sinceTS, &createdAt, &updatedAt, &lastRunAt, &t.LastStatus, &t.LastSummary, &nextRunAt); err != nil {
			return nil, common.ErrInternal("扫描定时任务失败", err)
		}
		t.Enabled = enabled != 0
		t.SinceTS = sinceTS
		t.CreatedAt = createdAt
		t.UpdatedAt = updatedAt
		t.LastRunAt = lastRunAt
		t.NextRunAt = nextRunAt
		if gj != "" {
			var g TaskGraph
			if err := json.Unmarshal([]byte(gj), &g); err == nil {
				t.Graph = g
			}
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Get 按 id 取任务；不存在返回 (nil, nil)。
func (s *Store) Get(id string) (*Task, error) {
	rows, err := s.db.Query(`SELECT id,name,enabled,cron,timezone,session_strategy,graph_json,since_ts,created_at,updated_at,last_run_at,last_status,last_summary,next_run_at FROM scheduled_tasks WHERE id=?`, id)
	if err != nil {
		return nil, common.ErrInternal("查询定时任务失败", err)
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, nil
	}
	var t Task
	var enabled, sinceTS, createdAt, updatedAt, lastRunAt, nextRunAt int64
	var gj string
	if err := rows.Scan(&t.ID, &t.Name, &enabled, &t.Cron, &t.Timezone, &t.SessionStrategy, &gj, &sinceTS, &createdAt, &updatedAt, &lastRunAt, &t.LastStatus, &t.LastSummary, &nextRunAt); err != nil {
		return nil, common.ErrInternal("扫描定时任务失败", err)
	}
	t.Enabled = enabled != 0
	t.SinceTS = sinceTS
	t.CreatedAt = createdAt
	t.UpdatedAt = updatedAt
	t.LastRunAt = lastRunAt
	t.NextRunAt = nextRunAt
	if gj != "" {
		_ = json.Unmarshal([]byte(gj), &t.Graph)
	}
	return &t, nil
}

// Save 新建或更新（id 为主键）。nextRunAt 一并写入（与列表展示的下次触发一致）。
func (s *Store) Save(t *Task) error {
	if t.ID == "" {
		t.ID = common.IDOf("st")
	}
	if t.SessionStrategy == "" {
		t.SessionStrategy = StrategyNew
	}
	now := time.Now().UnixMilli()
	gj, err := json.Marshal(t.Graph)
	if err != nil {
		gj = []byte("{}")
	}
	const upsert = `INSERT INTO scheduled_tasks
		(id,name,enabled,cron,timezone,session_strategy,graph_json,since_ts,created_at,updated_at,last_run_at,last_status,last_summary,next_run_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
		name=excluded.name, enabled=excluded.enabled, cron=excluded.cron, timezone=excluded.timezone,
		session_strategy=excluded.session_strategy, graph_json=excluded.graph_json, since_ts=excluded.since_ts,
		updated_at=excluded.updated_at, next_run_at=excluded.next_run_at`
	_, err = s.db.Exec(upsert, t.ID, t.Name, boolToInt(t.Enabled), t.Cron, t.Timezone, t.SessionStrategy, string(gj), t.SinceTS, t.CreatedAt, now, t.LastRunAt, t.LastStatus, t.LastSummary, t.NextRunAt)
	if err != nil {
		return common.ErrInternal("保存定时任务失败", err)
	}
	t.UpdatedAt = now
	return nil
}

func (s *Store) Delete(id string) error {
	// 先删执行记录再删任务本体（外键未强约束，手动保证引用完整）。
	if _, err := s.db.Exec(`DELETE FROM scheduled_task_runs WHERE task_id=?`, id); err != nil {
		return common.ErrInternal("删除定时任务执行记录失败", err)
	}
	if _, err := s.db.Exec(`DELETE FROM scheduled_tasks WHERE id=?`, id); err != nil {
		return common.ErrInternal("删除定时任务失败", err)
	}
	return nil
}

// AddRun 写入一条执行记录。
func (s *Store) AddRun(r *Run) error {
	if r.ID == "" {
		r.ID = common.IDOf("sr")
	}
	if r.TriggerAt == 0 {
		r.TriggerAt = time.Now().UnixMilli()
	}
	_, err := s.db.Exec(`INSERT INTO scheduled_task_runs (id,task_id,trigger_at,trigger_reason,status,summary,duration_ms) VALUES (?,?,?,?,?,?,?)`,
		r.ID, r.TaskID, r.TriggerAt, r.TriggerReason, r.Status, r.Summary, r.DurationMs)
	if err != nil {
		return common.ErrInternal("写入执行记录失败", err)
	}
	return nil
}

// ListRuns 取某任务最近 limit 条执行记录（按触发时间倒序）。
func (s *Store) ListRuns(taskID string, limit int) ([]Run, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT id,task_id,trigger_at,trigger_reason,status,summary,duration_ms FROM scheduled_task_runs WHERE task_id=? ORDER BY trigger_at DESC LIMIT ?`, taskID, limit)
	if err != nil {
		return nil, common.ErrInternal("列举执行记录失败", err)
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		var r Run
		if err := rows.Scan(&r.ID, &r.TaskID, &r.TriggerAt, &r.TriggerReason, &r.Status, &r.Summary, &r.DurationMs); err != nil {
			return nil, common.ErrInternal("扫描执行记录失败", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpdateAfterRun 一次触发收尾：回填 last_* 与下一个 next_run_at（调度器据此决定是否再次触发），并推进微信游标。
//
// 注意：本方法只写本任务自己所需的列，不动其它字段（与本项目「加列五处联动、SELECT 漏列是静默杀伤」的红线一致）。
func (s *Store) UpdateAfterRun(taskID string, nextRunAt, sinceTS int64, status, summary string) error {
	lastRunAt := time.Now().UnixMilli()
	_, err := s.db.Exec(`UPDATE scheduled_tasks SET last_run_at=?,last_status=?,last_summary=?,next_run_at=?,since_ts=? WHERE id=?`,
		lastRunAt, status, summary, nextRunAt, sinceTS, taskID)
	if err != nil {
		return common.ErrInternal("更新定时任务执行情况失败", err)
	}
	return nil
}

func boolToInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// SetNextRunAt 仅更新下次触发时刻（调度器每轮扫描用于刷新面板展示，不改动其它字段）。
func (s *Store) SetNextRunAt(taskID string, nextRunAt int64) error {
	if _, err := s.db.Exec(`UPDATE scheduled_tasks SET next_run_at=? WHERE id=?`, nextRunAt, taskID); err != nil {
		return common.ErrInternal("更新下次触发时刻失败", err)
	}
	return nil
}
