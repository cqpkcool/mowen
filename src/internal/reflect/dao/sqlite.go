package dao

import (
	"database/sql"
	"encoding/json"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
)

func nowMs() int64 { return time.Now().UnixMilli() }

// ----------------------------------------------------------- Graph

type sqliteGraphDao struct{ db *sql.DB }

func (d *sqliteGraphDao) Create(g *Graph) (*Graph, error) {
	if g.Name == "" {
		return nil, common.ErrBadRequest("反思图名称不能为空")
	}
	if g.Mode == "" {
		g.Mode = GraphModeStrict
	}
	g.ID = common.IDOf("rg")
	g.Status = GraphStatusIdle
	g.CreatedAt = nowMs()
	g.UpdatedAt = g.CreatedAt
	_, err := d.db.Exec(`INSERT INTO reflect_graphs
		(id, worker_id, name, enabled, mode, is_default, status, last_run_status, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)`,
		g.ID, g.WorkerID, g.Name, b2i(g.Enabled), g.Mode, b2i(g.IsDefault), g.Status, g.LastRunStatus, g.CreatedAt, g.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return g, nil
}

func (d *sqliteGraphDao) FindByID(id string) (*Graph, error) {
	row := d.db.QueryRow(`SELECT id, worker_id, name, enabled, mode, is_default, status, last_run_status, created_at, updated_at
		FROM reflect_graphs WHERE id=?`, id)
	return scanGraph(row)
}

func (d *sqliteGraphDao) ListByWorker(workerID string) ([]*Graph, error) {
	rows, err := d.db.Query(`SELECT id, worker_id, name, enabled, mode, is_default, status, last_run_status, created_at, updated_at
		FROM reflect_graphs WHERE worker_id=? ORDER BY updated_at DESC`, workerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Graph
	for rows.Next() {
		g, err := scanGraph(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, nil
}

func (d *sqliteGraphDao) Update(g *Graph) (*Graph, error) {
	g.UpdatedAt = nowMs()
	_, err := d.db.Exec(`UPDATE reflect_graphs SET
		name=?, enabled=?, mode=?, is_default=?, status=?, last_run_status=?, updated_at=? WHERE id=?`,
		g.Name, b2i(g.Enabled), g.Mode, b2i(g.IsDefault), g.Status, g.LastRunStatus, g.UpdatedAt, g.ID)
	if err != nil {
		return nil, err
	}
	return g, nil
}

func (d *sqliteGraphDao) Delete(id string) error {
	// 级联：节点/连线/运行/节点运行/反思记录随外键 ON DELETE CASCADE 删除。
	_, err := d.db.Exec(`DELETE FROM reflect_graphs WHERE id=?`, id)
	return err
}

func (d *sqliteGraphDao) SetDefault(workerID, graphID string) error {
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE reflect_graphs SET is_default=0 WHERE worker_id=?`, workerID); err != nil {
		tx.Rollback()
		return err
	}
	if _, err = tx.Exec(`UPDATE reflect_graphs SET is_default=1 WHERE id=? AND worker_id=?`, graphID, workerID); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

func (d *sqliteGraphDao) FindDefault(workerID string) (*Graph, error) {
	row := d.db.QueryRow(`SELECT id, worker_id, name, enabled, mode, is_default, status, last_run_status, created_at, updated_at
		FROM reflect_graphs WHERE worker_id=? AND is_default=1 LIMIT 1`, workerID)
	g, err := scanGraph(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return g, err
}

func scanGraph(s scanner) (*Graph, error) {
	g := &Graph{}
	var enabled, isDefault int
	err := s.Scan(&g.ID, &g.WorkerID, &g.Name, &enabled, &g.Mode, &isDefault, &g.Status, &g.LastRunStatus, &g.CreatedAt, &g.UpdatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil // 未命中：按项目约定返回 (nil,nil)，由上层判定 404
		}
		return nil, err
	}
	g.Enabled = enabled != 0
	g.IsDefault = isDefault != 0
	return g, nil
}

// ----------------------------------------------------------- Node

type sqliteNodeDao struct{ db *sql.DB }

func (d *sqliteNodeDao) Create(n *Node) (*Node, error) {
	if n.GraphID == "" {
		return nil, common.ErrBadRequest("节点必须归属一张图")
	}
	if n.Type == "" {
		n.Type = NodeTypeMiddle
	}
	if n.MaxReviews <= 0 {
		n.MaxReviews = 3
	}
	if n.PassScore <= 0 {
		n.PassScore = 80
	}
	if n.ExhaustAction == "" {
		n.ExhaustAction = "continue"
	}
	if n.OrderNo == 0 {
		if list, e := d.ListByGraph(n.GraphID); e == nil {
			n.OrderNo = len(list) + 1
		} else {
			n.OrderNo = 1
		}
	}
	n.ID = common.IDOf("rn")
	n.CreatedAt = nowMs()
	n.UpdatedAt = n.CreatedAt
	_, err := d.db.Exec(`INSERT INTO reflect_nodes
		(id, graph_id, type, order_no, task_desc, work_model_json, work_role, work_system_prompt, work_mode,
		 work_memory_config_json, work_config_json, work_user_memory, work_client_config,
		 reflect_role, reflect_prompt, reflect_model_json, max_reviews, pass_score, exhaust_action, enable_reflect, borrow_worker_id, pos_x, pos_y, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		n.ID, n.GraphID, n.Type, n.OrderNo, n.TaskDesc, n.WorkModelJSON, n.WorkRole, n.WorkSystemPrompt, n.WorkMode,
		n.WorkMemoryConfigJSON, n.WorkConfigJSON, n.WorkUserMemory, n.WorkClientConfig,
		n.ReflectRole, n.ReflectPrompt, n.ReflectModelJSON, n.MaxReviews, n.PassScore, n.ExhaustAction, b2i(n.EnableReflect), n.BorrowWorkerID, n.PosX, n.PosY, n.CreatedAt, n.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return n, nil
}

func (d *sqliteNodeDao) FindByID(id string) (*Node, error) {
	row := d.db.QueryRow(`SELECT id, graph_id, type, order_no, task_desc, work_model_json, work_role, work_system_prompt, work_mode,
		work_memory_config_json, work_config_json, work_user_memory, work_client_config,
		reflect_role, reflect_prompt, reflect_model_json, max_reviews, pass_score, exhaust_action, enable_reflect, borrow_worker_id, pos_x, pos_y, created_at, updated_at
		FROM reflect_nodes WHERE id=?`, id)
	return scanNode(row)
}

func (d *sqliteNodeDao) ListByGraph(graphID string) ([]*Node, error) {
	rows, err := d.db.Query(`SELECT id, graph_id, type, order_no, task_desc, work_model_json, work_role, work_system_prompt, work_mode,
		work_memory_config_json, work_config_json, work_user_memory, work_client_config,
		reflect_role, reflect_prompt, reflect_model_json, max_reviews, pass_score, exhaust_action, enable_reflect, borrow_worker_id, pos_x, pos_y, created_at, updated_at
		FROM reflect_nodes WHERE graph_id=? ORDER BY order_no ASC, created_at ASC`, graphID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Node
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

func (d *sqliteNodeDao) Update(n *Node) (*Node, error) {
	n.UpdatedAt = nowMs()
	_, err := d.db.Exec(`UPDATE reflect_nodes SET
		type=?, order_no=?, task_desc=?, work_model_json=?, work_role=?, work_system_prompt=?, work_mode=?,
		work_memory_config_json=?, work_config_json=?, work_user_memory=?, work_client_config=?,
		reflect_role=?, reflect_prompt=?, reflect_model_json=?, max_reviews=?, pass_score=?, exhaust_action=?, enable_reflect=?, borrow_worker_id=?, pos_x=?, pos_y=?, updated_at=?
		WHERE id=?`,
		n.Type, n.OrderNo, n.TaskDesc, n.WorkModelJSON, n.WorkRole, n.WorkSystemPrompt, n.WorkMode,
		n.WorkMemoryConfigJSON, n.WorkConfigJSON, n.WorkUserMemory, n.WorkClientConfig,
		n.ReflectRole, n.ReflectPrompt, n.ReflectModelJSON, n.MaxReviews, n.PassScore, n.ExhaustAction, b2i(n.EnableReflect), n.BorrowWorkerID, n.PosX, n.PosY, n.UpdatedAt, n.ID)
	if err != nil {
		return nil, err
	}
	return n, nil
}

func (d *sqliteNodeDao) Delete(id string) error {
	_, err := d.db.Exec(`DELETE FROM reflect_nodes WHERE id=?`, id)
	return err
}

func (d *sqliteNodeDao) DeleteByGraph(graphID string) error {
	_, err := d.db.Exec(`DELETE FROM reflect_nodes WHERE graph_id=?`, graphID)
	return err
}

func scanNode(s scanner) (*Node, error) {
	n := &Node{}
	var enable int
	err := s.Scan(&n.ID, &n.GraphID, &n.Type, &n.OrderNo, &n.TaskDesc, &n.WorkModelJSON, &n.WorkRole, &n.WorkSystemPrompt, &n.WorkMode,
		&n.WorkMemoryConfigJSON, &n.WorkConfigJSON, &n.WorkUserMemory, &n.WorkClientConfig,
		&n.ReflectRole, &n.ReflectPrompt, &n.ReflectModelJSON, &n.MaxReviews, &n.PassScore, &n.ExhaustAction, &enable, &n.BorrowWorkerID, &n.PosX, &n.PosY, &n.CreatedAt, &n.UpdatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil // 未命中：按项目约定返回 (nil,nil)，由上层判定 404
		}
		return nil, err
	}
	n.EnableReflect = enable != 0
	return n, nil
}

// ----------------------------------------------------------- Edge

type sqliteEdgeDao struct{ db *sql.DB }

func (d *sqliteEdgeDao) Create(e *Edge) (*Edge, error) {
	if e.GraphID == "" || e.FromNode == "" || e.ToNode == "" {
		return nil, common.ErrBadRequest("连线必须包含图/起点/终点")
	}
	if e.Seq == 0 {
		mx, _ := d.MaxSeq(e.GraphID, e.FromNode)
		e.Seq = mx + 1
	}
	e.ID = common.IDOf("re")
	e.CreatedAt = nowMs()
	_, err := d.db.Exec(`INSERT INTO reflect_edges (id, graph_id, from_node, to_node, seq, created_at) VALUES (?,?,?,?,?,?)`,
		e.ID, e.GraphID, e.FromNode, e.ToNode, e.Seq, e.CreatedAt)
	if err != nil {
		return nil, err
	}
	return e, nil
}

func (d *sqliteEdgeDao) FindByID(id string) (*Edge, error) {
	row := d.db.QueryRow(`SELECT id, graph_id, from_node, to_node, seq, created_at FROM reflect_edges WHERE id=?`, id)
	e := &Edge{}
	if err := row.Scan(&e.ID, &e.GraphID, &e.FromNode, &e.ToNode, &e.Seq, &e.CreatedAt); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return e, nil
}

func (d *sqliteEdgeDao) ListByGraph(graphID string) ([]*Edge, error) {
	rows, err := d.db.Query(`SELECT id, graph_id, from_node, to_node, seq, created_at FROM reflect_edges WHERE graph_id=? ORDER BY from_node, seq ASC`, graphID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Edge
	for rows.Next() {
		e := &Edge{}
		if err := rows.Scan(&e.ID, &e.GraphID, &e.FromNode, &e.ToNode, &e.Seq, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

func (d *sqliteEdgeDao) Delete(id string) error {
	_, err := d.db.Exec(`DELETE FROM reflect_edges WHERE id=?`, id)
	return err
}

func (d *sqliteEdgeDao) DeleteByGraph(graphID string) error {
	_, err := d.db.Exec(`DELETE FROM reflect_edges WHERE graph_id=?`, graphID)
	return err
}

// Update 仅改 seq（重排分支顺序，R-30）。其余字段创建后不可变。
func (d *sqliteEdgeDao) Update(e *Edge) (*Edge, error) {
	_, err := d.db.Exec(`UPDATE reflect_edges SET seq=? WHERE id=?`, e.Seq, e.ID)
	if err != nil {
		return nil, err
	}
	return e, nil
}

func (d *sqliteEdgeDao) CountBetween(graphID, from, to string) (int, error) {
	var n int
	err := d.db.QueryRow(`SELECT COUNT(*) FROM reflect_edges WHERE graph_id=? AND from_node=? AND to_node=?`, graphID, from, to).Scan(&n)
	return n, err
}

func (d *sqliteEdgeDao) MaxSeq(graphID, fromNode string) (int, error) {
	var n int
	err := d.db.QueryRow(`SELECT COALESCE(MAX(seq),0) FROM reflect_edges WHERE graph_id=? AND from_node=?`, graphID, fromNode).Scan(&n)
	return n, err
}

// ----------------------------------------------------------- Run

type sqliteRunDao struct{ db *sql.DB }

func (d *sqliteRunDao) Create(r *Run) (*Run, error) {
	r.ID = common.IDOf("rr")
	if r.Status == "" {
		r.Status = "pending"
	}
	r.CreatedAt = nowMs()
	_, err := d.db.Exec(`INSERT INTO reflect_runs
		(id, worker_id, graph_id, graph_deleted, task, mode, status, started_at, ended_at, total_calls, last_output, error_msg,
		 marker_bad, marker_skip, marker_novision, marker_crossdir, marker_limit, feedback, chosen_branch, dynamic_skips, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.ID, r.WorkerID, r.GraphID, b2i(r.GraphDeleted), r.Task, r.Mode, r.Status, r.StartedAt, r.EndedAt, r.TotalCalls, r.LastOutput, r.ErrorMsg,
		b2i(r.MarkerBad), b2i(r.MarkerSkip), b2i(r.MarkerNovision), b2i(r.MarkerCrossdir), b2i(r.MarkerLimit), r.Feedback, r.ChosenBranch, r.DynamicSkips, r.CreatedAt)
	if err != nil {
		return nil, err
	}
	return r, nil
}

func (d *sqliteRunDao) FindByID(id string) (*Run, error) {
	row := d.db.QueryRow(`SELECT id, worker_id, graph_id, graph_deleted, task, mode, status, started_at, ended_at, total_calls, last_output, error_msg,
		marker_bad, marker_skip, marker_novision, marker_crossdir, marker_limit, feedback, chosen_branch, dynamic_skips, created_at
		FROM reflect_runs WHERE id=?`, id)
	return scanRun(row)
}

func (d *sqliteRunDao) ListByWorker(workerID string) ([]*Run, error) {
	rows, err := d.db.Query(`SELECT id, worker_id, graph_id, graph_deleted, task, mode, status, started_at, ended_at, total_calls, last_output, error_msg,
		marker_bad, marker_skip, marker_novision, marker_crossdir, marker_limit, feedback, chosen_branch, dynamic_skips, created_at
		FROM reflect_runs WHERE worker_id=? ORDER BY created_at DESC`, workerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

func (d *sqliteRunDao) ListByGraph(graphID string) ([]*Run, error) {
	rows, err := d.db.Query(`SELECT id, worker_id, graph_id, graph_deleted, task, mode, status, started_at, ended_at, total_calls, last_output, error_msg,
		marker_bad, marker_skip, marker_novision, marker_crossdir, marker_limit, feedback, chosen_branch, dynamic_skips, created_at
		FROM reflect_runs WHERE graph_id=? ORDER BY created_at DESC`, graphID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

func (d *sqliteRunDao) Update(r *Run) (*Run, error) {
	_, err := d.db.Exec(`UPDATE reflect_runs SET
		worker_id=?, graph_id=?, graph_deleted=?, task=?, mode=?, status=?, started_at=?, ended_at=?, total_calls=?, last_output=?, error_msg=?,
		marker_bad=?, marker_skip=?, marker_novision=?, marker_crossdir=?, marker_limit=?, feedback=?, chosen_branch=?, dynamic_skips=?
		WHERE id=?`,
		r.WorkerID, r.GraphID, b2i(r.GraphDeleted), r.Task, r.Mode, r.Status, r.StartedAt, r.EndedAt, r.TotalCalls, r.LastOutput, r.ErrorMsg,
		b2i(r.MarkerBad), b2i(r.MarkerSkip), b2i(r.MarkerNovision), b2i(r.MarkerCrossdir), b2i(r.MarkerLimit), r.Feedback, r.ChosenBranch, r.DynamicSkips, r.ID)
	if err != nil {
		return nil, err
	}
	return r, nil
}

func (d *sqliteRunDao) Delete(id string) error {
	_, err := d.db.Exec(`DELETE FROM reflect_runs WHERE id=?`, id)
	return err
}

func (d *sqliteRunDao) Prune(workerID string, keep int) (int, error) {
	if keep < 0 {
		keep = 0
	}
	res, err := d.db.Exec(`DELETE FROM reflect_runs WHERE worker_id=? AND id NOT IN
		(SELECT id FROM reflect_runs WHERE worker_id=? ORDER BY created_at DESC LIMIT ?)`, workerID, workerID, keep)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (d *sqliteRunDao) MarkGraphDeleted(graphID string) error {
	_, err := d.db.Exec(`UPDATE reflect_runs SET graph_deleted=1 WHERE graph_id=?`, graphID)
	return err
}

// CloneMessages 把 from 会话的全部消息原样拷贝到 to 会话（新 id、seq 保留、in_context 保留）。
// 用于分支上下文分叉（R-41）与多开始节点独立副本（R-43）。
func (d *sqliteRunDao) CloneMessages(from, to string) error {
	_, err := d.db.Exec(`INSERT INTO messages
		(id, session_id, task_id, role, source, content, tool_calls, tool_call_id, name, tokens, in_context, seq, created_at)
		SELECT lower(hex(randomblob(16))), ?, task_id, role, source, content, tool_calls, tool_call_id, name, tokens, in_context, seq, created_at
		FROM messages WHERE session_id=?`, to, from)
	return err
}

func scanRun(s scanner) (*Run, error) {
	r := &Run{}
	var gd, mb, ms, mn, mc, ml int
	var feedback, chosenBranch, dynamicSkips string
	err := s.Scan(&r.ID, &r.WorkerID, &r.GraphID, &gd, &r.Task, &r.Mode, &r.Status, &r.StartedAt, &r.EndedAt, &r.TotalCalls, &r.LastOutput, &r.ErrorMsg,
		&mb, &ms, &mn, &mc, &ml, &feedback, &chosenBranch, &dynamicSkips, &r.CreatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil // 未命中：按项目约定返回 (nil,nil)，由上层判定 404
		}
		return nil, err
	}
	r.GraphDeleted = gd != 0
	r.MarkerBad = mb != 0
	r.MarkerSkip = ms != 0
	r.MarkerNovision = mn != 0
	r.MarkerCrossdir = mc != 0
	r.MarkerLimit = ml != 0
	r.Feedback = feedback
	r.ChosenBranch = chosenBranch
	r.DynamicSkips = dynamicSkips
	return r, nil
}

// SetFeedback 提交运行的人工反馈（M-5 赞/踩），仅更新单字段，不触碰其它列。
func (d *sqliteRunDao) SetFeedback(runID, feedback string) error {
	_, err := d.db.Exec(`UPDATE reflect_runs SET feedback=? WHERE id=?`, feedback, runID)
	return err
}

// SetChosenBranch 指定某结束分支（其 NodeRun 的 id）产出为该运行的最终产出（R-79）。
// 仅更新单字段 chosen_branch，并同步把 last_output 重算为该分支产出；不触碰其它列、
// 不重跑、不改聊天回复。校验：branchNodeRunID 必须属于该 run、且其 node_type='end'、且其 output 非空。
func (d *sqliteRunDao) SetChosenBranch(runID, branchNodeRunID string) error {
	var output string
	var belongsToRun int
	err := d.db.QueryRow(`SELECT n.output, CASE WHEN n.run_id=? THEN 1 ELSE 0 END
		FROM reflect_node_runs n WHERE n.id=? AND n.node_type=?`, runID, branchNodeRunID, NodeTypeEnd).Scan(&output, &belongsToRun)
	if err != nil {
		if err == sql.ErrNoRows {
			return common.ErrBadRequest("指定的结束分支不存在或不属于该运行")
		}
		return err
	}
	if belongsToRun == 0 {
		return common.ErrBadRequest("指定的结束分支不属于该运行")
	}
	if output == "" {
		return common.ErrBadRequest("指定的结束分支产出为空，无法设为最终产出")
	}
	_, err = d.db.Exec(`UPDATE reflect_runs SET chosen_branch=?, last_output=? WHERE id=?`, branchNodeRunID, output, runID)
	return err
}

// AddDynamicSkip 追加一条运行中途人工指定跳过的节点（R-80）：仅更新 dynamic_skips 单字段（JSON 对象 {nodeId:reason}），
// 幂等覆盖（同节点重复指定以最新原因覆盖）；不影响其它列、不重跑、不改聊天回复。
// 调用方（engine.SkipNode）已校验：运行进行中 + 节点属于该 run 的图 + 非开始/结束节点 + 尚未开工。
func (d *sqliteRunDao) AddDynamicSkip(runID, nodeID, reason string) error {
	var raw string
	if err := d.db.QueryRow(`SELECT COALESCE(dynamic_skips,'') FROM reflect_runs WHERE id=?`, runID).Scan(&raw); err != nil {
		if err == sql.ErrNoRows {
			return common.ErrNotFound("运行不存在: " + runID)
		}
		return err
	}
	m := map[string]string{}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			m = map[string]string{} // 容错：旧数据损坏则重建
		}
	}
	m[nodeID] = reason
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	_, err = d.db.Exec(`UPDATE reflect_runs SET dynamic_skips=? WHERE id=?`, string(b), runID)
	return err
}

// ----------------------------------------------------------- NodeRun

type sqliteNodeRunDao struct{ db *sql.DB }

func (d *sqliteNodeRunDao) Create(nr *NodeRun) (*NodeRun, error) {
	nr.ID = common.IDOf("rnr")
	_, err := d.db.Exec(`INSERT INTO reflect_node_runs
		(id, run_id, node_id, node_type, session_id, branch_index, status, round, reflect_role, reflect_model, started_at, ended_at, output,
		 marker_bad, marker_skip, marker_novision, marker_crossdir, skip_reason, error_msg)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		nr.ID, nr.RunID, nr.NodeID, nr.NodeType, nr.SessionID, nr.BranchIndex, nr.Status, nr.Round, nr.ReflectRole, nr.ReflectModel, nr.StartedAt, nr.EndedAt, nr.Output,
		b2i(nr.MarkerBad), b2i(nr.MarkerSkip), b2i(nr.MarkerNovision), b2i(nr.MarkerCrossdir), nr.SkipReason, nr.ErrorMsg)
	if err != nil {
		return nil, err
	}
	return nr, nil
}

func (d *sqliteNodeRunDao) FindByID(id string) (*NodeRun, error) {
	row := d.db.QueryRow(`SELECT id, run_id, node_id, node_type, session_id, branch_index, status, round, reflect_role, reflect_model, started_at, ended_at, output,
		marker_bad, marker_skip, marker_novision, marker_crossdir, skip_reason, error_msg
		FROM reflect_node_runs WHERE id=?`, id)
	return scanNodeRun(row)
}

func (d *sqliteNodeRunDao) ListByRun(runID string) ([]*NodeRun, error) {
	rows, err := d.db.Query(`SELECT id, run_id, node_id, node_type, session_id, branch_index, status, round, reflect_role, reflect_model, started_at, ended_at, output,
		marker_bad, marker_skip, marker_novision, marker_crossdir, skip_reason, error_msg
		FROM reflect_node_runs WHERE run_id=? ORDER BY branch_index ASC, started_at ASC`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*NodeRun
	for rows.Next() {
		nr, err := scanNodeRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, nr)
	}
	return out, nil
}

// FindByRunNode 取某运行下某节点已生成的节点运行（用于 R-80 判断节点是否已开工）；未命中返回 (nil,nil)。
func (d *sqliteNodeRunDao) FindByRunNode(runID, nodeID string) (*NodeRun, error) {
	row := d.db.QueryRow(`SELECT id, run_id, node_id, node_type, session_id, branch_index, status, round, reflect_role, reflect_model, started_at, ended_at, output,
		marker_bad, marker_skip, marker_novision, marker_crossdir, skip_reason, error_msg
		FROM reflect_node_runs WHERE run_id=? AND node_id=? LIMIT 1`, runID, nodeID)
	return scanNodeRun(row)
}

func (d *sqliteNodeRunDao) Update(nr *NodeRun) (*NodeRun, error) {
	_, err := d.db.Exec(`UPDATE reflect_node_runs SET
		node_type=?, session_id=?, branch_index=?, status=?, round=?, reflect_role=?, reflect_model=?, started_at=?, ended_at=?, output=?,
		marker_bad=?, marker_skip=?, marker_novision=?, marker_crossdir=?, skip_reason=?, error_msg=?
		WHERE id=?`,
		nr.NodeType, nr.SessionID, nr.BranchIndex, nr.Status, nr.Round, nr.ReflectRole, nr.ReflectModel, nr.StartedAt, nr.EndedAt, nr.Output,
		b2i(nr.MarkerBad), b2i(nr.MarkerSkip), b2i(nr.MarkerNovision), b2i(nr.MarkerCrossdir), nr.SkipReason, nr.ErrorMsg, nr.ID)
	if err != nil {
		return nil, err
	}
	return nr, nil
}

func scanNodeRun(s scanner) (*NodeRun, error) {
	nr := &NodeRun{}
	var mb, ms, mn, mc int
	err := s.Scan(&nr.ID, &nr.RunID, &nr.NodeID, &nr.NodeType, &nr.SessionID, &nr.BranchIndex, &nr.Status, &nr.Round, &nr.ReflectRole, &nr.ReflectModel, &nr.StartedAt, &nr.EndedAt, &nr.Output,
		&mb, &ms, &mn, &mc, &nr.SkipReason, &nr.ErrorMsg)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil // 未命中：按项目约定返回 (nil,nil)，由上层判定 404
		}
		return nil, err
	}
	nr.MarkerBad = mb != 0
	nr.MarkerSkip = ms != 0
	nr.MarkerNovision = mn != 0
	nr.MarkerCrossdir = mc != 0
	return nr, nil
}

// ----------------------------------------------------------- Reflection

type sqliteReflectionDao struct{ db *sql.DB }

func (d *sqliteReflectionDao) Create(rf *Reflection) (*Reflection, error) {
	rf.ID = common.IDOf("rf")
	if rf.IssuesJSON == "" {
		if b, e := json.Marshal(rf.Issues); e == nil {
			rf.IssuesJSON = string(b)
		} else {
			rf.IssuesJSON = "[]"
		}
	}
	if rf.CreatedAt == 0 {
		rf.CreatedAt = nowMs()
	}
	_, err := d.db.Exec(`INSERT INTO reflect_reflections
		(id, run_id, node_run_id, node_id, session_id, round, role, model, pass, score, issues_json, content, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		rf.ID, rf.RunID, rf.NodeRunID, rf.NodeID, rf.SessionID, rf.Round, rf.Role, rf.Model, b2i(rf.Pass), rf.Score, rf.IssuesJSON, rf.Content, rf.CreatedAt)
	if err != nil {
		return nil, err
	}
	return rf, nil
}

func (d *sqliteReflectionDao) ListByRun(runID string) ([]*Reflection, error) {
	rows, err := d.db.Query(`SELECT id, run_id, node_run_id, node_id, session_id, round, role, model, pass, score, issues_json, content, created_at
		FROM reflect_reflections WHERE run_id=? ORDER BY round ASC, created_at ASC`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Reflection
	for rows.Next() {
		rf, err := scanReflection(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rf)
	}
	return out, nil
}

func (d *sqliteReflectionDao) ListByNodeRun(nodeRunID string) ([]*Reflection, error) {
	rows, err := d.db.Query(`SELECT id, run_id, node_run_id, node_id, session_id, round, role, model, pass, score, issues_json, content, created_at
		FROM reflect_reflections WHERE node_run_id=? ORDER BY round ASC, created_at ASC`, nodeRunID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Reflection
	for rows.Next() {
		rf, err := scanReflection(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rf)
	}
	return out, nil
}

func scanReflection(s scanner) (*Reflection, error) {
	rf := &Reflection{}
	var pass int
	err := s.Scan(&rf.ID, &rf.RunID, &rf.NodeRunID, &rf.NodeID, &rf.SessionID, &rf.Round, &rf.Role, &rf.Model, &pass, &rf.Score, &rf.IssuesJSON, &rf.Content, &rf.CreatedAt)
	if err != nil {
		return nil, err
	}
	rf.Pass = pass != 0
	rf.Issues = parseIssues(rf.IssuesJSON)
	return rf, nil
}

func parseIssues(s string) []string {
	if s == "" {
		return nil
	}
	var arr []string
	if err := json.Unmarshal([]byte(s), &arr); err != nil {
		return nil
	}
	return arr
}

// ----------------------------------------------------------- 通用助手

type scanner interface {
	Scan(dest ...interface{}) error
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
