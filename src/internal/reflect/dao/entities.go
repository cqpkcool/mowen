// Package dao 反思模块持久化层：实体（值对象）+ 接口契约 + sqlite 实现。
//
// 刻意与 impl（JDBC 行映射）分离：实体只承载数据与对外 JSON 形态，不得携带 sql 依赖。
// 反思图挂在员工下（X-5），数据独立存储（R-71），绝不混入 workers / reviewer_* 表。
package dao

import (
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// GraphStatus 图运行状态。
const (
	GraphStatusIdle     = "idle"
	GraphStatusRunning  = "running"
	GraphStatusDone     = "done"
	GraphStatusAborted  = "aborted"
	GraphStatusError    = "error"
	GraphStatusExhausted = "exhausted" // 某节点用尽且配置整图停止
	GraphStatusLimit    = "limit"      // 运行超限停止（E6）
	GraphStatusSkipped  = "skipped"    // 智能模式整图跳过
	GraphStatusRejected = "rejected"   // 校验未过，拒绝运行（E1）
)

// GraphMode 运行模式（R-37）。
const (
	GraphModeStrict = "strict" // 严格：按图原样
	GraphModeSmart  = "smart"  // 智能：开工前裁剪
	GraphModeClosed = "closed" // 关闭：不可运行、不自动挂载
)

// NodeType 节点类型（R-3）。
const (
	NodeTypeStart  = "start"
	NodeTypeMiddle = "middle"
	NodeTypeEnd    = "end"
)

// NodeRunStatus 节点运行态（R-21）。
const (
	NodeRunPending   = "pending"
	NodeRunWorking   = "working"
	NodeRunReflecting = "reflecting" // 旧：审视中（保留兼容）
	NodeRunFixing    = "fixing"     // 旧：修改中（v6 不再使用，保留常量）
	NodeRunRevising  = "revising"   // 修订中（主行动，节点配置）
	NodeRunJudging   = "judging"    // 判定中（可选闸门，节点配置）
	NodeRunPassed    = "passed"
	NodeRunExhausted = "exhausted" // 带病交付
	NodeRunSkipped   = "skipped"
	NodeRunError     = "error"
)

// Graph 反思图实体，对应 reflect_graphs 表。
type Graph struct {
	ID            string `json:"id"`
	WorkerID      string `json:"workerId"`
	Name          string `json:"name"`
	Enabled       bool   `json:"enabled"`
	Mode          string `json:"mode"`
	IsDefault     bool   `json:"isDefault"`
	Status        string `json:"status"`
	LastRunStatus string `json:"lastRunStatus"`
	CreatedAt     int64  `json:"createdAt"`
	UpdatedAt     int64  `json:"updatedAt"`

	// 组装用（非表字段）：列表/详情时一并带出节点与连线。
	Nodes []*Node `json:"nodes,omitempty"`
	Edges []*Edge `json:"edges,omitempty"`
}

// ToJSON 对外 JSON。
func (g *Graph) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", g.ID)
	o.Put("workerId", g.WorkerID)
	o.Put("worker_id", g.WorkerID)
	o.Put("name", g.Name)
	o.Put("enabled", g.Enabled)
	o.Put("mode", g.Mode)
	o.Put("isDefault", g.IsDefault)
	o.Put("is_default", g.IsDefault)
	o.Put("status", g.Status)
	o.Put("lastRunStatus", g.LastRunStatus)
	o.Put("last_run_status", g.LastRunStatus)
	o.Put("createdAt", g.CreatedAt)
	o.Put("updatedAt", g.UpdatedAt)
	if g.Nodes != nil {
		arr := jsonx.NewArray()
		for _, n := range g.Nodes {
			arr.Add(n.ToJSON())
		}
		o.Put("nodes", arr)
	}
	if g.Edges != nil {
		arr := jsonx.NewArray()
		for _, e := range g.Edges {
			arr.Add(e.ToJSON())
		}
		o.Put("edges", arr)
	}
	return o
}

// Node 反思节点实体，对应 reflect_nodes 表。
// 节点 = 一次 worker 配置切换 + 一段执行（R-10），不是独立实体、不落员工表（R-22/A-22）。
type Node struct {
	ID                      string `json:"id"`
	GraphID                 string `json:"graphId"`
	Type                    string `json:"type"`
	OrderNo                 int    `json:"orderNo"`
	TaskDesc                string `json:"taskDesc"`
	WorkModelJSON           string `json:"workModelJson"` // 干活阶段模型覆盖（部分 JSON；空 {} 表示继承）
	WorkRole                string `json:"workRole"`
	WorkSystemPrompt        string `json:"workSystemPrompt"`
	WorkMode                string `json:"workMode"`
	WorkMemoryConfigJSON    string `json:"workMemoryConfigJson"`
	WorkConfigJSON          string `json:"workConfigJson"`
	WorkUserMemory          string `json:"workUserMemory"`
	WorkClientConfig        string `json:"workClientConfig"`
	ReflectRole             string `json:"reflectRole"`
	ReflectPrompt           string `json:"reflectPrompt"`
	ReflectModelJSON        string `json:"reflectModelJson"`
	MaxReviews              int    `json:"maxReviews"`
	PassScore               int    `json:"passScore"`
	ExhaustAction           string `json:"exhaustAction"`
	EnableReflect           bool   `json:"enableReflect"`
	BorrowWorkerID          string `json:"borrowWorkerId"`
	PosX                    int    `json:"posX"`
	PosY                    int    `json:"posY"`
	CreatedAt               int64  `json:"createdAt"`
	UpdatedAt               int64  `json:"updatedAt"`
}

// WorkModel 解析干活阶段模型覆盖 JSON（失败返回空对象）。
func (n *Node) WorkModel() jsonx.Object { return jsonx.ParseObject(n.WorkModelJSON) }

// ReflectModel 解析反思阶段模型覆盖 JSON（失败返回空对象）。
func (n *Node) ReflectModel() jsonx.Object { return jsonx.ParseObject(n.ReflectModelJSON) }

// ToJSON 对外 JSON（模型 JSON 脱敏 apiKey，符合安全红线）。
func (n *Node) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", n.ID)
	o.Put("graphId", n.GraphID)
	o.Put("graph_id", n.GraphID)
	o.Put("type", n.Type)
	o.Put("orderNo", n.OrderNo)
	o.Put("taskDesc", n.TaskDesc)
	o.Put("task_desc", n.TaskDesc)
	o.Put("workModel", config.MaskModelConfigJSON(n.WorkModel().Copy()))
	o.Put("work_model", config.MaskModelConfigJSON(n.WorkModel().Copy()))
	o.Put("workRole", n.WorkRole)
	o.Put("work_role", n.WorkRole)
	o.Put("workSystemPrompt", n.WorkSystemPrompt)
	o.Put("work_system_prompt", n.WorkSystemPrompt)
	o.Put("workMode", n.WorkMode)
	o.Put("work_mode", n.WorkMode)
	o.Put("workMemoryConfig", jsonx.ParseObject(n.WorkMemoryConfigJSON))
	o.Put("workConfig", jsonx.ParseObject(n.WorkConfigJSON))
	o.Put("workUserMemory", n.WorkUserMemory)
	o.Put("work_user_memory", n.WorkUserMemory)
	o.Put("workClientConfig", n.WorkClientConfig)
	o.Put("work_client_config", n.WorkClientConfig)
	o.Put("reflectRole", n.ReflectRole)
	o.Put("reflect_role", n.ReflectRole)
	o.Put("reflectPrompt", n.ReflectPrompt)
	o.Put("reflect_prompt", n.ReflectPrompt)
	o.Put("reflectModel", config.MaskModelConfigJSON(n.ReflectModel().Copy()))
	o.Put("reflect_model", config.MaskModelConfigJSON(n.ReflectModel().Copy()))
	o.Put("maxReviews", n.MaxReviews)
	o.Put("max_reviews", n.MaxReviews)
	o.Put("passScore", n.PassScore)
	o.Put("pass_score", n.PassScore)
	o.Put("exhaustAction", n.ExhaustAction)
	o.Put("exhaust_action", n.ExhaustAction)
	o.Put("enableReflect", n.EnableReflect)
	o.Put("enable_reflect", n.EnableReflect)
	o.Put("borrowWorkerId", n.BorrowWorkerID)
	o.Put("borrow_worker_id", n.BorrowWorkerID)
	o.Put("posX", n.PosX)
	o.Put("pos_x", n.PosX)
	o.Put("posY", n.PosY)
	o.Put("pos_y", n.PosY)
	o.Put("createdAt", n.CreatedAt)
	o.Put("updatedAt", n.UpdatedAt)
	return o
}

// Edge 反思连线实体，对应 reflect_edges 表。
type Edge struct {
	ID        string `json:"id"`
	GraphID   string `json:"graphId"`
	FromNode  string `json:"fromNode"`
	ToNode    string `json:"toNode"`
	Seq       int    `json:"seq"`
	CreatedAt int64  `json:"createdAt"`
}

// ToJSON 对外 JSON。
func (e *Edge) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", e.ID)
	o.Put("graphId", e.GraphID)
	o.Put("graph_id", e.GraphID)
	o.Put("from", e.FromNode)
	o.Put("fromNode", e.FromNode)
	o.Put("to", e.ToNode)
	o.Put("toNode", e.ToNode)
	o.Put("seq", e.Seq)
	return o
}

// Run 反思运行实体，对应 reflect_runs 表。
type Run struct {
	ID            string `json:"id"`
	WorkerID      string `json:"workerId"`
	GraphID       string `json:"graphId"`
	GraphDeleted  bool   `json:"graphDeleted"`
	Task          string `json:"task"`
	Mode          string `json:"mode"`
	Status        string `json:"status"`
	StartedAt     int64  `json:"startedAt"`
	EndedAt       int64  `json:"endedAt"`
	TotalCalls    int    `json:"totalCalls"`
	LastOutput    string `json:"lastOutput"`
	ErrorMsg      string `json:"errorMsg"`
	MarkerBad     bool   `json:"markerBad"`
	MarkerSkip    bool   `json:"markerSkip"`
	MarkerNovision bool  `json:"markerNovision"`
	MarkerCrossdir bool  `json:"markerCrossdir"`
	MarkerLimit   bool   `json:"markerLimit"`
	// Feedback 人工反馈（M-5 赞/踩）："" 未评 / "up" 有价值 / "down" 无价值。仅轻量采纳率统计，不影响运行结果与其它字段。
	Feedback      string `json:"feedback"`
	// ChosenBranch 分支人工择优（R-79）："" 未指定 / 否则为被选中的结束分支 NodeRun 的 id，last_output 同步取该分支产出。
	ChosenBranch  string `json:"chosenBranch"`
	// DynamicSkips 运行中途动态调跳过（R-80）：JSON 对象 {nodeId:reason}，存运行途中人工指定跳过的节点（仅未开始、非开始/结束节点）。
	DynamicSkips  string `json:"dynamicSkips"`
	CreatedAt     int64  `json:"createdAt"`
}

// ToJSON 对外 JSON。
func (r *Run) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", r.ID)
	o.Put("workerId", r.WorkerID)
	o.Put("graphId", r.GraphID)
	o.Put("graphDeleted", r.GraphDeleted)
	o.Put("graph_deleted", r.GraphDeleted)
	o.Put("task", r.Task)
	o.Put("mode", r.Mode)
	o.Put("status", r.Status)
	o.Put("startedAt", r.StartedAt)
	o.Put("endedAt", r.EndedAt)
	o.Put("totalCalls", r.TotalCalls)
	o.Put("lastOutput", r.LastOutput)
	o.Put("errorMsg", r.ErrorMsg)
	o.Put("error_msg", r.ErrorMsg)
	o.Put("markers", jsonx.NewObject().
		Put("bad", r.MarkerBad).
		Put("skip", r.MarkerSkip).
		Put("novision", r.MarkerNovision).
		Put("crossdir", r.MarkerCrossdir).
		Put("limit", r.MarkerLimit))
	o.Put("feedback", r.Feedback)
	o.Put("chosenBranch", r.ChosenBranch)
	o.Put("dynamicSkips", r.DynamicSkips)
	o.Put("createdAt", r.CreatedAt)
	return o
}

// NodeRun 反思节点运行实体，对应 reflect_node_runs 表。
type NodeRun struct {
	ID            string `json:"id"`
	RunID         string `json:"runId"`
	NodeID        string `json:"nodeId"`
	NodeType      string `json:"nodeType"`
	SessionID     string `json:"sessionId"`
	BranchIndex   int    `json:"branchIndex"`
	Status        string `json:"status"`
	Round         int    `json:"round"`
	ReflectRole   string `json:"reflectRole"`
	ReflectModel  string `json:"reflectModel"`
	StartedAt     int64  `json:"startedAt"`
	EndedAt       int64  `json:"endedAt"`
	Output        string `json:"output"`
	MarkerBad     bool   `json:"markerBad"`
	MarkerSkip    bool   `json:"markerSkip"`
	MarkerNovision bool `json:"markerNovision"`
	MarkerCrossdir bool `json:"markerCrossdir"`
	SkipReason    string `json:"skipReason"`
	ErrorMsg      string `json:"errorMsg"`
}

// ToJSON 对外 JSON。
func (nr *NodeRun) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", nr.ID)
	o.Put("runId", nr.RunID)
	o.Put("nodeId", nr.NodeID)
	o.Put("nodeType", nr.NodeType)
	o.Put("node_type", nr.NodeType)
	o.Put("sessionId", nr.SessionID)
	o.Put("branchIndex", nr.BranchIndex)
	o.Put("branch_index", nr.BranchIndex)
	o.Put("status", nr.Status)
	o.Put("round", nr.Round)
	o.Put("reflectRole", nr.ReflectRole)
	o.Put("reflectModel", nr.ReflectModel)
	o.Put("startedAt", nr.StartedAt)
	o.Put("endedAt", nr.EndedAt)
	o.Put("output", nr.Output)
	o.Put("markers", jsonx.NewObject().
		Put("bad", nr.MarkerBad).
		Put("skip", nr.MarkerSkip).
		Put("novision", nr.MarkerNovision).
		Put("crossdir", nr.MarkerCrossdir))
	o.Put("skipReason", nr.SkipReason)
	o.Put("skip_reason", nr.SkipReason)
	o.Put("errorMsg", nr.ErrorMsg)
	o.Put("error_msg", nr.ErrorMsg)
	return o
}

// Reflection 单轮反思记录实体，对应 reflect_reflections 表（R-70 留痕）。
type Reflection struct {
	ID          string   `json:"id"`
	RunID       string   `json:"runId"`
	NodeRunID   string   `json:"nodeRunId"`
	NodeID      string   `json:"nodeId"`
	SessionID   string   `json:"sessionId"`
	Round       int      `json:"round"`
	Role        string   `json:"role"`
	Model       string   `json:"model"`
	Pass        bool     `json:"pass"`
	Score       int      `json:"score"`
	Issues      []string `json:"issues"`
	IssuesJSON  string   `json:"-"`
	Content     string   `json:"content"`
	CreatedAt   int64    `json:"createdAt"`
}

// ToJSON 对外 JSON。
func (rf *Reflection) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", rf.ID)
	o.Put("runId", rf.RunID)
	o.Put("nodeRunId", rf.NodeRunID)
	o.Put("nodeId", rf.NodeID)
	o.Put("sessionId", rf.SessionID)
	o.Put("round", rf.Round)
	o.Put("role", rf.Role)
	o.Put("model", rf.Model)
	o.Put("pass", rf.Pass)
	o.Put("score", rf.Score)
	arr := jsonx.NewArray()
	for _, i := range rf.Issues {
		arr.Add(i)
	}
	o.Put("issues", arr)
	o.Put("content", rf.Content)
	o.Put("createdAt", rf.CreatedAt)
	return o
}

// ----------------------------------------------------------- 接口契约

// GraphDao reflect_graphs 表契约。
type GraphDao interface {
	Create(g *Graph) (*Graph, error)
	FindByID(id string) (*Graph, error)
	ListByWorker(workerID string) ([]*Graph, error)
	Update(g *Graph) (*Graph, error)
	Delete(id string) error
	// SetDefault 把某图设为该员工的默认图，其余图 is_default 复位（R-61/P-16）。
	SetDefault(workerID, graphID string) error
	// FindDefault 取员工当前默认图（无则 nil）。
	FindDefault(workerID string) (*Graph, error)
}

// NodeDao reflect_nodes 表契约。
type NodeDao interface {
	Create(n *Node) (*Node, error)
	FindByID(id string) (*Node, error)
	ListByGraph(graphID string) ([]*Node, error)
	Update(n *Node) (*Node, error)
	Delete(id string) error
	DeleteByGraph(graphID string) error
}

// EdgeDao reflect_edges 表契约。
type EdgeDao interface {
	Create(e *Edge) (*Edge, error)
	FindByID(id string) (*Edge, error)
	ListByGraph(graphID string) ([]*Edge, error)
	Update(e *Edge) (*Edge, error)
	Delete(id string) error
	DeleteByGraph(graphID string) error
	// CountBetween 统计某图内 from→to 的连线数（去重连线 GV-7）。
	CountBetween(graphID, from, to string) (int, error)
	// MaxSeq 取某节点出线的最大 seq（新连线 seq = MaxSeq+1，默认按创建先后，P-14）。
	MaxSeq(graphID, fromNode string) (int, error)
}

// RunDao reflect_runs 表契约。
type RunDao interface {
	Create(r *Run) (*Run, error)
	FindByID(id string) (*Run, error)
	ListByWorker(workerID string) ([]*Run, error)
	ListByGraph(graphID string) ([]*Run, error)
	Update(r *Run) (*Run, error)
	Delete(id string) error
	// Prune 仅保留每员工最近 keep 次运行记录（R-70/P-9），超出的按时间淘汰；
	// 节点运行与反思记录随外键级联删除；不动工作目录里的文件。
	Prune(workerID string, keep int) (int, error)
	// MarkGraphDeleted 图被删除后，其历史运行记录标注 graph_deleted=1 继续保留（R-72）。
	MarkGraphDeleted(graphID string) error
	// SetFeedback 提交运行的人工反馈（M-5 赞/踩），仅更新单字段，不影响其它列。
	SetFeedback(runID, feedback string) error
	// SetChosenBranch 指定某结束分支（其 NodeRun 的 id）产出为该运行的最终产出（R-79）：
	// 仅更新单字段 chosen_branch，并同步把 last_output 重算为该分支产出；不影响其它列、不重跑、不改聊天回复。
	SetChosenBranch(runID, branchNodeRunID string) error
	// AddDynamicSkip 追加一条运行中途人工指定跳过的节点（R-80）：仅更新 dynamic_skips 单字段（JSON 对象 {nodeId:reason}），幂等覆盖；不影响其它列。
	AddDynamicSkip(runID, nodeID, reason string) error
	// CloneMessages 把 from 会话的全部消息（含 in_context 标志）整表拷贝到 to 会话，
	// 用于分支从分叉点各起一份上下文副本（R-41）与多开始节点独立副本（R-43）。
	// 调用方须先确保 to 会话已存在（外键约束）。新行 id 自动生成，seq 原样保留。
	CloneMessages(from, to string) error
}

// NodeRunDao reflect_node_runs 表契约。
type NodeRunDao interface {
	Create(nr *NodeRun) (*NodeRun, error)
	FindByID(id string) (*NodeRun, error)
	ListByRun(runID string) ([]*NodeRun, error)
	// FindByRunNode 取某运行下某节点已生成的节点运行（用于 R-80 判断节点是否已开工）；未命中返回 (nil,nil)。
	FindByRunNode(runID, nodeID string) (*NodeRun, error)
	Update(nr *NodeRun) (*NodeRun, error)
}

// ReflectionDao reflect_reflections 表契约。
type ReflectionDao interface {
	Create(rf *Reflection) (*Reflection, error)
	ListByRun(runID string) ([]*Reflection, error)
	ListByNodeRun(nodeRunID string) ([]*Reflection, error)
}
