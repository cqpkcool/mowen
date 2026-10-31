package dao

import (
	"database/sql"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
)

func loopNowMs() int64 { return time.Now().UnixMilli() }

// ----------------------------------------------------------- AgentLoop（1:1）

type sqliteAgentLoopDao struct{ db *sql.DB }

func (d *sqliteAgentLoopDao) GetByWorker(workerID string) (*AgentLoop, error) {
	row := d.db.QueryRow(`SELECT worker_id, enabled, mode, max_iterations, status, layout_version, loop_type, updated_at
		FROM agentloop_graphs WHERE worker_id=?`, workerID)
	return scanAgentLoop(row)
}

func (d *sqliteAgentLoopDao) Upsert(g *AgentLoop) (*AgentLoop, error) {
	if g.Mode == "" {
		g.Mode = LoopModeStrict
	}
	g.UpdatedAt = loopNowMs()
	// 存在则更新、不存在则插入（worker_id 为主键）。
	exist, _ := d.GetByWorker(g.WorkerID)
	if exist == nil {
		if g.Status == "" {
			g.Status = LoopStatusIdle
		}
		_, err := d.db.Exec(`INSERT INTO agentloop_graphs
			(worker_id, enabled, mode, max_iterations, status, layout_version, loop_type, updated_at)
			VALUES (?,?,?,?,?,?,?,?)`,
			g.WorkerID, b2iLoop(g.Enabled), g.Mode, g.MaxIterations, g.Status, g.LayoutVersion, NormalizeLoopType(g.LoopType), g.UpdatedAt)
		if err != nil {
			return nil, err
		}
		return g, nil
	}
	_, err := d.db.Exec(`UPDATE agentloop_graphs SET enabled=?, mode=?, max_iterations=?, status=?, layout_version=?, loop_type=?, updated_at=? WHERE worker_id=?`,
		b2iLoop(g.Enabled), g.Mode, g.MaxIterations, g.Status, g.LayoutVersion, NormalizeLoopType(g.LoopType), g.UpdatedAt, g.WorkerID)
	if err != nil {
		return nil, err
	}
	return g, nil
}

func (d *sqliteAgentLoopDao) Update(g *AgentLoop) (*AgentLoop, error) {
	g.UpdatedAt = loopNowMs()
	_, err := d.db.Exec(`UPDATE agentloop_graphs SET enabled=?, mode=?, max_iterations=?, status=?, layout_version=?, loop_type=?, updated_at=? WHERE worker_id=?`,
		b2iLoop(g.Enabled), g.Mode, g.MaxIterations, g.Status, g.LayoutVersion, NormalizeLoopType(g.LoopType), g.UpdatedAt, g.WorkerID)
	if err != nil {
		return nil, err
	}
	return g, nil
}

func (d *sqliteAgentLoopDao) DeleteByWorker(workerID string) error {
	_, err := d.db.Exec(`DELETE FROM agentloop_graphs WHERE worker_id=?`, workerID)
	return err
}

// ResetRunningToIdle 重启对账：把残留的 running 画布收回 idle，返回被改的行数。
//
// status 是「该 worker 有在飞 run」的派生展示态，只由引擎在 run 起止时书写。进程在 run 中途
// 消失（panic / kill / 断电）就没有人再写它，该 worker 的画布会永久显示
// 「运行中：只读，结构不可编辑」并锁死编辑入口。开机时进程内必然没有在飞 run，
// 所以此刻任何 running 都是孤儿。
func (d *sqliteAgentLoopDao) ResetRunningToIdle() (int, error) {
	res, err := d.db.Exec(`UPDATE agentloop_graphs SET status=?, updated_at=? WHERE status=?`,
		LoopStatusIdle, loopNowMs(), LoopStatusRunning)
	if err != nil {
		return 0, err
	}
	n, e := res.RowsAffected()
	return int(n), e
}

func scanAgentLoop(s scanner) (*AgentLoop, error) {
	g := &AgentLoop{}
	var enabled int
	var loopType string
	err := s.Scan(&g.WorkerID, &enabled, &g.Mode, &g.MaxIterations, &g.Status, &g.LayoutVersion, &loopType, &g.UpdatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	g.Enabled = enabled != 0
	g.LoopType = NormalizeLoopType(loopType)
	return g, nil
}

// ----------------------------------------------------------- LoopNode

type sqliteLoopNodeDao struct{ db *sql.DB }

func (d *sqliteLoopNodeDao) Create(n *LoopNode) (*LoopNode, error) {
	if n.WorkerID == "" {
		return nil, common.ErrBadRequest("节点必须归属一个 worker 的画布")
	}
	if n.Type == "" {
		n.Type = LoopNodeModel
	}
	if n.OrderNo == 0 {
		if list, e := d.ListByWorker(n.WorkerID); e == nil {
			n.OrderNo = len(list) + 1
		} else {
			n.OrderNo = 1
		}
	}
	if n.ID == "" {
		n.ID = common.IDOf("ln")
	}
	n.CreatedAt = loopNowMs()
	n.UpdatedAt = n.CreatedAt
	_, err := d.db.Exec(`INSERT INTO agentloop_nodes
		(id, worker_id, type, order_no, task_desc, work_model_json, work_role, work_system_prompt, work_mode,
		 work_memory_config_json, work_config_json, work_user_memory, work_client_config,
		 enable_reflect, reflect_role, reflect_prompt, reflect_model_json, pass_score, branch_cond_json, pos_x, pos_y, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		n.ID, n.WorkerID, n.Type, n.OrderNo, n.TaskDesc, n.WorkModelJSON, n.WorkRole, n.WorkSystemPrompt, n.WorkMode,
		n.WorkMemoryConfigJSON, n.WorkConfigJSON, n.WorkUserMemory, n.WorkClientConfig,
		b2iLoop(n.EnableReflect), n.ReflectRole, n.ReflectPrompt, n.ReflectModelJSON, n.PassScore, n.BranchCondJSON, n.PosX, n.PosY, n.CreatedAt, n.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return n, nil
}

func (d *sqliteLoopNodeDao) FindByID(id string) (*LoopNode, error) {
	row := d.db.QueryRow(`SELECT id, worker_id, type, order_no, task_desc, work_model_json, work_role, work_system_prompt, work_mode,
		work_memory_config_json, work_config_json, work_user_memory, work_client_config,
		enable_reflect, reflect_role, reflect_prompt, reflect_model_json, pass_score, branch_cond_json, pos_x, pos_y, created_at, updated_at
		FROM agentloop_nodes WHERE id=?`, id)
	return scanLoopNode(row)
}

func (d *sqliteLoopNodeDao) ListByWorker(workerID string) ([]*LoopNode, error) {
	rows, err := d.db.Query(`SELECT id, worker_id, type, order_no, task_desc, work_model_json, work_role, work_system_prompt, work_mode,
		work_memory_config_json, work_config_json, work_user_memory, work_client_config,
		enable_reflect, reflect_role, reflect_prompt, reflect_model_json, pass_score, branch_cond_json, pos_x, pos_y, created_at, updated_at
		FROM agentloop_nodes WHERE worker_id=? ORDER BY order_no ASC, created_at ASC`, workerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*LoopNode
	for rows.Next() {
		n, err := scanLoopNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

func (d *sqliteLoopNodeDao) Update(n *LoopNode) (*LoopNode, error) {
	n.UpdatedAt = loopNowMs()
	_, err := d.db.Exec(`UPDATE agentloop_nodes SET
		type=?, order_no=?, task_desc=?, work_model_json=?, work_role=?, work_system_prompt=?, work_mode=?,
		work_memory_config_json=?, work_config_json=?, work_user_memory=?, work_client_config=?,
		enable_reflect=?, reflect_role=?, reflect_prompt=?, reflect_model_json=?, pass_score=?, branch_cond_json=?, pos_x=?, pos_y=?, updated_at=?
		WHERE id=?`,
		n.Type, n.OrderNo, n.TaskDesc, n.WorkModelJSON, n.WorkRole, n.WorkSystemPrompt, n.WorkMode,
		n.WorkMemoryConfigJSON, n.WorkConfigJSON, n.WorkUserMemory, n.WorkClientConfig,
		b2iLoop(n.EnableReflect), n.ReflectRole, n.ReflectPrompt, n.ReflectModelJSON, n.PassScore, n.BranchCondJSON, n.PosX, n.PosY, n.UpdatedAt, n.ID)
	if err != nil {
		return nil, err
	}
	return n, nil
}

// dedupeLastWins 丢掉空 id 与重复 id；重复时保留**最后一条**出现的位置。
// 保留原相对顺序：语句里的 CASE 分支顺序不影响结果，但固定顺序能让测试量到确定的形状。
func dedupeLastWins(positions []NodePos) []NodePos {
	last := map[string]int{}
	for i, p := range positions {
		if p.ID == "" {
			continue
		}
		last[p.ID] = i
	}
	if len(last) == 0 {
		return nil
	}
	keep := make(map[int]bool, len(last))
	for _, i := range last {
		keep[i] = true
	}
	out := make([]NodePos, 0, len(last))
	for i, p := range positions {
		if keep[i] {
			out = append(out, p)
		}
	}
	return out
}

// UpdatePositions 一条 CASE UPDATE 写完一批坐标。
//
// 为什么不逐条 FindByID + Update：那是每节点两次**串行**往返（SQLite 只有单连接），
// 拖 10 个节点就是 20 次往返，期间别的写全排在后面；而且整条 Update 会把 21 列一起覆盖，
// 拖拽期间别人改过的提示词会被坐标那一次写抹掉。
// 归属改在 WHERE worker_id=? 上判，语义与旧形状的 `n.WorkerID != wid { continue }` 一致。
//
// 两条 CASE 都不写 ELSE 原列，这是刻意的：WHERE 的 IN 列表与 CASE 的分支同源于 items，
// 所以正常路径上永远命中分支。写了 ELSE 反而会把「WHERE 被改松」这种回归盖成一次无害的 no-op
// —— 不写时那种改松会把别人的坐标写成 NULL，而这两列是 NOT NULL，当场报约束错，界面上立刻看得见。
func (d *sqliteLoopNodeDao) UpdatePositions(workerID string, positions []NodePos) (int, error) {
	items := dedupeLastWins(positions)
	if len(items) == 0 || workerID == "" {
		return 0, nil
	}
	var sb strings.Builder
	args := make([]any, 0, len(items)*5+2)
	sb.WriteString("UPDATE agentloop_nodes SET pos_x = CASE id")
	for _, p := range items {
		sb.WriteString(" WHEN ? THEN ?")
		args = append(args, p.ID, p.PosX)
	}
	sb.WriteString(" END, pos_y = CASE id")
	for _, p := range items {
		sb.WriteString(" WHEN ? THEN ?")
		args = append(args, p.ID, p.PosY)
	}
	sb.WriteString(" END, updated_at = ? WHERE worker_id = ? AND id IN (")
	args = append(args, loopNowMs(), workerID)
	for i, p := range items {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString("?")
		args = append(args, p.ID)
	}
	sb.WriteString(")")
	res, err := d.db.Exec(sb.String(), args...)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

func (d *sqliteLoopNodeDao) Delete(id string) error {
	_, err := d.db.Exec(`DELETE FROM agentloop_nodes WHERE id=?`, id)
	return err
}

func (d *sqliteLoopNodeDao) DeleteByWorker(workerID string) error {
	_, err := d.db.Exec(`DELETE FROM agentloop_nodes WHERE worker_id=?`, workerID)
	return err
}

func scanLoopNode(s scanner) (*LoopNode, error) {
	n := &LoopNode{}
	var enable int
	err := s.Scan(&n.ID, &n.WorkerID, &n.Type, &n.OrderNo, &n.TaskDesc, &n.WorkModelJSON, &n.WorkRole, &n.WorkSystemPrompt, &n.WorkMode,
		&n.WorkMemoryConfigJSON, &n.WorkConfigJSON, &n.WorkUserMemory, &n.WorkClientConfig,
		&enable, &n.ReflectRole, &n.ReflectPrompt, &n.ReflectModelJSON, &n.PassScore, &n.BranchCondJSON, &n.PosX, &n.PosY, &n.CreatedAt, &n.UpdatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	n.EnableReflect = enable != 0
	return n, nil
}

// ----------------------------------------------------------- LoopEdge

type sqliteLoopEdgeDao struct{ db *sql.DB }

func (d *sqliteLoopEdgeDao) Create(e *LoopEdge) (*LoopEdge, error) {
	if e.WorkerID == "" || e.FromNode == "" || e.ToNode == "" {
		return nil, common.ErrBadRequest("连线必须包含 worker/起点/终点")
	}
	if e.Seq == 0 {
		mx, _ := d.MaxSeq(e.WorkerID, e.FromNode)
		e.Seq = mx + 1
	}
	e.ID = common.IDOf("le")
	e.CreatedAt = loopNowMs()
	_, err := d.db.Exec(`INSERT INTO agentloop_edges (id, worker_id, from_node, to_node, seq, created_at) VALUES (?,?,?,?,?,?)`,
		e.ID, e.WorkerID, e.FromNode, e.ToNode, e.Seq, e.CreatedAt)
	if err != nil {
		return nil, err
	}
	return e, nil
}

func (d *sqliteLoopEdgeDao) FindByID(id string) (*LoopEdge, error) {
	row := d.db.QueryRow(`SELECT id, worker_id, from_node, to_node, seq, created_at FROM agentloop_edges WHERE id=?`, id)
	return scanLoopEdge(row)
}

func (d *sqliteLoopEdgeDao) ListByWorker(workerID string) ([]*LoopEdge, error) {
	rows, err := d.db.Query(`SELECT id, worker_id, from_node, to_node, seq, created_at FROM agentloop_edges WHERE worker_id=? ORDER BY from_node, seq ASC`, workerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*LoopEdge
	for rows.Next() {
		e, err := scanLoopEdge(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

func (d *sqliteLoopEdgeDao) Update(e *LoopEdge) (*LoopEdge, error) {
	_, err := d.db.Exec(`UPDATE agentloop_edges SET seq=? WHERE id=?`, e.Seq, e.ID)
	if err != nil {
		return nil, err
	}
	return e, nil
}

func (d *sqliteLoopEdgeDao) Delete(id string) error {
	_, err := d.db.Exec(`DELETE FROM agentloop_edges WHERE id=?`, id)
	return err
}

func (d *sqliteLoopEdgeDao) DeleteByWorker(workerID string) error {
	_, err := d.db.Exec(`DELETE FROM agentloop_edges WHERE worker_id=?`, workerID)
	return err
}

func (d *sqliteLoopEdgeDao) CountBetween(workerID, from, to string) (int, error) {
	var n int
	err := d.db.QueryRow(`SELECT COUNT(*) FROM agentloop_edges WHERE worker_id=? AND from_node=? AND to_node=?`, workerID, from, to).Scan(&n)
	return n, err
}

func (d *sqliteLoopEdgeDao) MaxSeq(workerID, fromNode string) (int, error) {
	var n int
	err := d.db.QueryRow(`SELECT COALESCE(MAX(seq),0) FROM agentloop_edges WHERE worker_id=? AND from_node=?`, workerID, fromNode).Scan(&n)
	return n, err
}

func scanLoopEdge(s scanner) (*LoopEdge, error) {
	e := &LoopEdge{}
	err := s.Scan(&e.ID, &e.WorkerID, &e.FromNode, &e.ToNode, &e.Seq, &e.CreatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return e, nil
}

// ----------------------------------------------------------- LoopRun

type sqliteLoopRunDao struct{ db *sql.DB }

func (d *sqliteLoopRunDao) Create(r *LoopRun) (*LoopRun, error) {
	r.ID = common.IDOf("lr")
	if r.Status == "" {
		r.Status = LoopStatusRunning
	}
	r.CreatedAt = loopNowMs()
	_, err := d.db.Exec(`INSERT INTO agentloop_runs
		(id, worker_id, task, mode, status, started_at, ended_at, total_calls, last_output, error_msg, created_at, task_id)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.ID, r.WorkerID, r.Task, r.Mode, r.Status, r.StartedAt, r.EndedAt, r.TotalCalls, r.LastOutput, r.ErrorMsg, r.CreatedAt, r.TaskID)
	if err != nil {
		return nil, err
	}
	return r, nil
}

func (d *sqliteLoopRunDao) FindByID(id string) (*LoopRun, error) {
	row := d.db.QueryRow(`SELECT id, worker_id, task, mode, status, started_at, ended_at, total_calls, last_output, error_msg, created_at, task_id
		FROM agentloop_runs WHERE id=?`, id)
	return scanLoopRun(row)
}

func (d *sqliteLoopRunDao) ListByWorker(workerID string) ([]*LoopRun, error) {
	rows, err := d.db.Query(`SELECT id, worker_id, task, mode, status, started_at, ended_at, total_calls, last_output, error_msg, created_at, task_id
		FROM agentloop_runs WHERE worker_id=? ORDER BY created_at DESC`, workerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*LoopRun
	for rows.Next() {
		r, err := scanLoopRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// ListByTaskID 按任务 id 查运行记录，started_at 降序（最新在前）。
func (d *sqliteLoopRunDao) ListByTaskID(taskID string) ([]*LoopRun, error) {
	rows, err := d.db.Query(`SELECT id, worker_id, task, mode, status, started_at, ended_at, total_calls, last_output, error_msg, created_at, task_id
		FROM agentloop_runs WHERE task_id=? ORDER BY started_at DESC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*LoopRun
	for rows.Next() {
		r, err := scanLoopRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

func (d *sqliteLoopRunDao) Update(r *LoopRun) (*LoopRun, error) {
	_, err := d.db.Exec(`UPDATE agentloop_runs SET worker_id=?, task=?, mode=?, status=?, started_at=?, ended_at=?, total_calls=?, last_output=?, error_msg=?
		WHERE id=?`,
		r.WorkerID, r.Task, r.Mode, r.Status, r.StartedAt, r.EndedAt, r.TotalCalls, r.LastOutput, r.ErrorMsg, r.ID)
	if err != nil {
		return nil, err
	}
	return r, nil
}

func (d *sqliteLoopRunDao) Delete(id string) error {
	_, err := d.db.Exec(`DELETE FROM agentloop_runs WHERE id=?`, id)
	return err
}

// DeleteByTaskID 级联清理某任务关联的运行记录（节点运行随外键 ON DELETE CASCADE 自动删除）。
func (d *sqliteLoopRunDao) DeleteByTaskID(taskID string) (int, error) {
	res, err := d.db.Exec(`DELETE FROM agentloop_runs WHERE task_id=?`, taskID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// DeleteBySessionID 级联清理某会话关联的运行记录：按 node_runs.session_id 反查 run_id 后删除
// （节点运行随外键级联删除）。覆盖「清空会话」中手动运行产生的 run（其 task_id 为空）。
func (d *sqliteLoopRunDao) DeleteBySessionID(sessionID string) (int, error) {
	res, err := d.db.Exec(`DELETE FROM agentloop_runs WHERE id IN
		(SELECT DISTINCT run_id FROM agentloop_node_runs WHERE session_id=?)`, sessionID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// DeleteByWorker 删除某 worker 关联的全部运行记录（节点运行随外键级联删除）。
// 供「删除员工」整 worker 级联清理使用：worker 下会话可能早已被清，逐会话删会漏掉
// 那些指向已删会话的孤儿 run，按 worker_id 整批删最干净。
func (d *sqliteLoopRunDao) DeleteByWorker(workerID string) (int, error) {
	res, err := d.db.Exec(`DELETE FROM agentloop_runs WHERE worker_id=?`, workerID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (d *sqliteLoopRunDao) Prune(workerID string, keep int) (int, error) {
	if keep < 0 {
		keep = 0
	}
	res, err := d.db.Exec(`DELETE FROM agentloop_runs WHERE worker_id=? AND id NOT IN
		(SELECT id FROM agentloop_runs WHERE worker_id=? ORDER BY created_at DESC LIMIT ?)`, workerID, workerID, keep)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func scanLoopRun(s scanner) (*LoopRun, error) {
	r := &LoopRun{}
	err := s.Scan(&r.ID, &r.WorkerID, &r.Task, &r.Mode, &r.Status, &r.StartedAt, &r.EndedAt, &r.TotalCalls, &r.LastOutput, &r.ErrorMsg, &r.CreatedAt, &r.TaskID)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return r, nil
}

// ----------------------------------------------------------- LoopNodeRun

type sqliteLoopNodeRunDao struct{ db *sql.DB }

func (d *sqliteLoopNodeRunDao) Create(nr *LoopNodeRun) (*LoopNodeRun, error) {
	nr.ID = common.IDOf("lnr")
	_, err := d.db.Exec(`INSERT INTO agentloop_node_runs
		(id, run_id, node_id, node_type, session_id, status, round, started_at, ended_at, output, judge_json, error_msg, request_json, response_json)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		nr.ID, nr.RunID, nr.NodeID, nr.NodeType, nr.SessionID, nr.Status, nr.Round, nr.StartedAt, nr.EndedAt, nr.Output, nr.JudgeJSON, nr.ErrorMsg, nr.RequestJSON, nr.ResponseJSON)
	if err != nil {
		return nil, err
	}
	return nr, nil
}

func (d *sqliteLoopNodeRunDao) FindByID(id string) (*LoopNodeRun, error) {
	row := d.db.QueryRow(`SELECT id, run_id, node_id, node_type, session_id, status, round, started_at, ended_at, output, judge_json, error_msg, request_json, response_json
		FROM agentloop_node_runs WHERE id=?`, id)
	return scanLoopNodeRun(row)
}

func (d *sqliteLoopNodeRunDao) ListByRun(runID string) ([]*LoopNodeRun, error) {
	rows, err := d.db.Query(`SELECT id, run_id, node_id, node_type, session_id, status, round, started_at, ended_at, output, judge_json, error_msg, request_json, response_json
		FROM agentloop_node_runs WHERE run_id=? ORDER BY started_at ASC`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*LoopNodeRun
	for rows.Next() {
		nr, err := scanLoopNodeRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, nr)
	}
	return out, nil
}

// ListBySessionID 按会话 ID 查询所有节点运行记录，按开始时间正序。
func (d *sqliteLoopNodeRunDao) ListBySessionID(sessionID string) ([]*LoopNodeRun, error) {
	rows, err := d.db.Query(`SELECT id, run_id, node_id, node_type, session_id, status, round, started_at, ended_at, output, judge_json, error_msg, request_json, response_json
		FROM agentloop_node_runs WHERE session_id=? ORDER BY started_at ASC`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*LoopNodeRun
	for rows.Next() {
		nr, err := scanLoopNodeRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, nr)
	}
	return out, nil
}

func (d *sqliteLoopNodeRunDao) Update(nr *LoopNodeRun) (*LoopNodeRun, error) {
	_, err := d.db.Exec(`UPDATE agentloop_node_runs SET
		node_type=?, session_id=?, status=?, round=?, started_at=?, ended_at=?, output=?, judge_json=?, error_msg=?, request_json=?, response_json=?
		WHERE id=?`,
		nr.NodeType, nr.SessionID, nr.Status, nr.Round, nr.StartedAt, nr.EndedAt, nr.Output, nr.JudgeJSON, nr.ErrorMsg, nr.RequestJSON, nr.ResponseJSON, nr.ID)
	if err != nil {
		return nil, err
	}
	return nr, nil
}

func scanLoopNodeRun(s scanner) (*LoopNodeRun, error) {
	nr := &LoopNodeRun{}
	err := s.Scan(&nr.ID, &nr.RunID, &nr.NodeID, &nr.NodeType, &nr.SessionID, &nr.Status, &nr.Round, &nr.StartedAt, &nr.EndedAt, &nr.Output, &nr.JudgeJSON, &nr.ErrorMsg, &nr.RequestJSON, &nr.ResponseJSON)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return nr, nil
}

// ----------------------------------------------------------- 通用助手

type scanner interface {
	Scan(dest ...interface{}) error
}

func b2iLoop(b bool) int {
	if b {
		return 1
	}
	return 0
}
