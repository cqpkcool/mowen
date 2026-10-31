// Package dao worker agent loop 画布持久化层：实体（值对象）+ 接口契约 + sqlite 实现。
//
// 刻意与反思图（src/internal/reflect/dao）同构：节点/连线实体语义一致，便于前端画布复用。
// 但 agent loop 画布是 worker 的「一对一属性」——没有「图列表」、没有 is_default、没有复制图：
// 一张 agentloop_graphs 行 + 其下的 nodes / edges，全部以 worker_id 关联。
package dao

import (
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// LoopStatus agent loop 画布/运行状态常量（与反思图同义，单图维度）。
const (
	LoopStatusIdle    = "idle"
	LoopStatusRunning = "running"
	LoopStatusDone    = "done"
	LoopStatusAborted = "aborted"
	LoopStatusError   = "error"
	LoopStatusLimit   = "limit"
	// 零引用但不删：6 个状态常量里 4 个都零引用，只删这一条是假清理。
	// 真缺陷是「运行状态词汇没有单一出处」，见 docs/project-function-map.md 的 T-3b 登记。
	LoopStatusExhausted = "exhausted"
)

// LoopMode 运行模式。
const (
	LoopModeStrict = "strict" // 严格：按画布原样驱动
	LoopModeClosed = "closed" // 关闭：不启用、聊天回退内置 loop
)

// LoopNodeType 节点类型。
const (
	LoopNodeStart     = "start"     // 循环入口：建会话、注入用户消息
	LoopNodeModel     = "model"     // 调 LLM 生成回复（复用 worker 的 agent loop）
	LoopNodeTools     = "tools"     // 执行工具（复用 worker 的 agent loop，继续/重跑工具步骤）
	LoopNodeJudge     = "judge"     // 判断节点：对上一步产出做质量判定，产出 pass/score/issues
	LoopNodeBranch    = "branch"    // 分支节点：按 branch_cond_json 选一条出边（自身不执行）
	LoopNodeIntent    = "intent"    // 意图分流节点：单次 LLM 意图分类，按 branch_cond_json 的 intent 规则把不同意图路由到不同下游流程（Router 架构）
	LoopNodePlan      = "plan"      // 计划节点：产出/推进结构化步骤队列与游标（Plan-and-Execute 架构）
	LoopNodeSummarize = "summarize" // 观察摘要节点：把上游产出压成要点再入上下文（ReAct 工具返回压缩 / Peer 讨论滚动摘要）
	// LoopNodeCompress 分层压缩节点：切段 → 逐段抽要点 → 一次归并。与 summarize 的分界是输入规模——
	// 那份产出长过一次调用的窗口时，单发的摘要压不动，本节点按条目边界把它切成若干段分别抽取。
	// 键名刻意用 compress 而不是旧的 compact：那是 v10 摘掉的独立压缩节点留下的退役名，只服务迁移与防复活围栏。
	LoopNodeCompress = "compress"
	// LoopNodeCompact 旧的独立「上下文压缩」节点类型（2026-09-24 用户裁定撤除）：压缩入口已并入
	// model 节点（见 nodes/compress_config.go），画布上不再新建、引擎也不再执行它。
	// 这个常量只为 v10 迁移与「不得复活」围栏保留名字——存量画布里的该类型节点由迁移摘掉并把参数搬到下游模型节点。
	LoopNodeCompact  = "compact"
	LoopNodeRepl     = "repl"     // 代码执行节点：常驻内核跑模型写出的代码，变量跨轮保留（CodeAct 架构）
	LoopNodeValidate = "validate" // 校验闸门：等价于 judge + 通过/不通过语义，供 branch 路由
	LoopNodeE2E      = "e2e"      // E2E 浏览器自动化测试：调 LLM 生成测试脚本并执行，产出 pass/fail + issues
	// LoopNodeKnowledge 知识库检索节点：把用户原话（或上游产出）拿去向量库召回片段，
	// 带编号引用注入下一次模型生成。与 tools/repl/branch 同族——**自身一次 LLM 都不调**，
	// 因此既不进「七类调 LLM」名单（nodes/compress_config.go），也不进前端 AL_COMPACT_TYPES。
	LoopNodeKnowledge = "knowledge"
	// LoopNodeWordTemplate Word 样式加载节点（第 15 类）：把这份 .docx 的命名样式读成一张表，
	// 连同文档默认值注入下一次模型生成，交付件因此按模板的样式排版。与 knowledge 同族——
	// **自身一次 LLM 都不调**，因此既不进「七类调 LLM」名单（nodes/compress_config.go），也不进前端 AL_COMPACT_TYPES。
	// 键名刻意用 word-template 而不是 word：画布上另有一枚 word_typeset 工具，两者不是一回事，
	// 而面板、连线判定与功能地图都按这个键名认，同名就会同貌。
	LoopNodeWordTemplate = "word-template"
	// LoopNodeModelConstraint 模型调用约束节点（第 16 类）：自己跑那一次受约束的生成（单次调用 +
	// 按简历数据契约校验 + 不合规就带着结论重问），把**校验过的 JSON** 与它所对应的 HTML 模板
	// 一起交给下游。它调 LLM，因此进「调 LLM 那几类」名单（nodes/compress_config.go）与前端
	// AL_COMPACT_TYPES——与 knowledge / word-template 两类的「自身不调模型」正好相反。
	LoopNodeModelConstraint = "model-constraint"
	// LoopNodeTemplateRender 渲染并导出节点（第 17 类）：拿上游那份 JSON + 一份 HTML 模板跑
	// stdlib html/template 落盘网页简历，**并就地**把它转成 pdf / docx / pptx
	// （2026-10-21 用户裁定：与「文档转换」合并成一枚节点，两者吃同一份数据、落在同一个目录）。
	// **自身一次 LLM 都不调**（同 knowledge 族）。
	LoopNodeTemplateRender = "template-render"
	LoopNodeEnd            = "end" // 循环出口：产出最终答案并停止
)

// AgentLoop worker agent loop 画布实体，对应 agentloop_graphs 表（1:1，worker_id 主键）。
type AgentLoop struct {
	WorkerID      string `json:"workerId"`
	Enabled       bool   `json:"enabled"`
	Mode          string `json:"mode"`
	MaxIterations int    `json:"maxIterations"`
	Status        string `json:"status"`
	LayoutVersion int    `json:"layoutVersion"`
	LoopType      string `json:"loopType"`
	UpdatedAt     int64  `json:"updatedAt"`

	// 组装用（非表字段）：取画布时一并带出节点与连线。
	Nodes []*LoopNode `json:"nodes,omitempty"`
	Edges []*LoopEdge `json:"edges,omitempty"`
}

// ToJSON 对外 JSON。
func (g *AgentLoop) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("workerId", g.WorkerID)
	o.Put("worker_id", g.WorkerID)
	o.Put("enabled", g.Enabled)
	o.Put("mode", g.Mode)
	o.Put("maxIterations", g.MaxIterations)
	o.Put("max_iterations", g.MaxIterations)
	o.Put("status", g.Status)
	o.Put("layoutVersion", g.LayoutVersion)
	o.Put("layout_version", g.LayoutVersion)
	o.Put("loopType", g.LoopType)
	o.Put("loop_type", g.LoopType)
	o.Put("updatedAt", g.UpdatedAt)
	o.Put("updated_at", g.UpdatedAt)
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

// LoopNode agent loop 节点实体，对应 agentloop_nodes 表。
type LoopNode struct {
	ID                   string `json:"id"`
	WorkerID             string `json:"workerId"`
	Type                 string `json:"type"`
	OrderNo              int    `json:"orderNo"`
	TaskDesc             string `json:"taskDesc"`
	WorkModelJSON        string `json:"workModelJson"`
	WorkRole             string `json:"workRole"`
	WorkSystemPrompt     string `json:"workSystemPrompt"`
	WorkMode             string `json:"workMode"`
	WorkMemoryConfigJSON string `json:"workMemoryConfigJson"`
	WorkConfigJSON       string `json:"workConfigJson"`
	WorkUserMemory       string `json:"workUserMemory"`
	WorkClientConfig     string `json:"workClientConfig"`
	EnableReflect        bool   `json:"enableReflect"`
	ReflectRole          string `json:"reflectRole"`
	ReflectPrompt        string `json:"reflectPrompt"`
	ReflectModelJSON     string `json:"reflectModelJson"`
	PassScore            int    `json:"passScore"`
	BranchCondJSON       string `json:"branchCondJson"`
	PosX                 int    `json:"posX"`
	PosY                 int    `json:"posY"`
	CreatedAt            int64  `json:"createdAt"`
	UpdatedAt            int64  `json:"updatedAt"`
}

// WorkModel 解析干活阶段模型覆盖 JSON（失败返回空对象）。
func (n *LoopNode) WorkModel() jsonx.Object { return jsonx.ParseObject(n.WorkModelJSON) }

// ReflectModel 解析判断阶段模型覆盖 JSON（失败返回空对象）。
func (n *LoopNode) ReflectModel() jsonx.Object { return jsonx.ParseObject(n.ReflectModelJSON) }

// BranchCond 解析分支条件 JSON（失败返回空对象）。
func (n *LoopNode) BranchCond() jsonx.Object { return jsonx.ParseObject(n.BranchCondJSON) }

// WorkConfig 解析干活阶段运行参数覆盖 JSON（失败返回空对象）。
func (n *LoopNode) WorkConfig() jsonx.Object { return jsonx.ParseObject(n.WorkConfigJSON) }

// ToJSON 对外 JSON（模型 JSON 脱敏 apiKey，符合安全红线）。
func (n *LoopNode) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", n.ID)
	o.Put("workerId", n.WorkerID)
	o.Put("worker_id", n.WorkerID)
	o.Put("type", n.Type)
	o.Put("orderNo", n.OrderNo)
	o.Put("order_no", n.OrderNo)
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
	o.Put("enableReflect", n.EnableReflect)
	o.Put("enable_reflect", n.EnableReflect)
	o.Put("reflectRole", n.ReflectRole)
	o.Put("reflect_role", n.ReflectRole)
	o.Put("reflectPrompt", n.ReflectPrompt)
	o.Put("reflect_prompt", n.ReflectPrompt)
	o.Put("reflectModel", config.MaskModelConfigJSON(n.ReflectModel().Copy()))
	o.Put("reflect_model", config.MaskModelConfigJSON(n.ReflectModel().Copy()))
	o.Put("passScore", n.PassScore)
	o.Put("pass_score", n.PassScore)
	o.Put("branchCond", n.BranchCond().Copy())
	o.Put("branch_cond", n.BranchCond().Copy())
	o.Put("posX", n.PosX)
	o.Put("pos_x", n.PosX)
	o.Put("posY", n.PosY)
	o.Put("pos_y", n.PosY)
	o.Put("createdAt", n.CreatedAt)
	o.Put("created_at", n.CreatedAt)
	o.Put("updatedAt", n.UpdatedAt)
	o.Put("updated_at", n.UpdatedAt)
	return o
}

// LoopEdge agent loop 连线实体，对应 agentloop_edges 表（可成环）。
type LoopEdge struct {
	ID        string `json:"id"`
	WorkerID  string `json:"workerId"`
	FromNode  string `json:"fromNode"`
	ToNode    string `json:"toNode"`
	Seq       int    `json:"seq"`
	CreatedAt int64  `json:"createdAt"`
}

// ToJSON 对外 JSON。
func (e *LoopEdge) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", e.ID)
	o.Put("workerId", e.WorkerID)
	o.Put("worker_id", e.WorkerID)
	o.Put("from", e.FromNode)
	o.Put("fromNode", e.FromNode)
	o.Put("to", e.ToNode)
	o.Put("toNode", e.ToNode)
	o.Put("seq", e.Seq)
	o.Put("createdAt", e.CreatedAt)
	o.Put("created_at", e.CreatedAt)
	return o
}

// LoopRun agent loop 运行实体，对应 agentloop_runs 表（维度为「一次用户消息触发的整轮 loop」）。
type LoopRun struct {
	ID         string `json:"id"`
	WorkerID   string `json:"workerId"`
	Task       string `json:"task"`
	TaskID     string `json:"taskId"`
	Mode       string `json:"mode"`
	Status     string `json:"status"`
	StartedAt  int64  `json:"startedAt"`
	EndedAt    int64  `json:"endedAt"`
	TotalCalls int    `json:"totalCalls"`
	LastOutput string `json:"lastOutput"`
	ErrorMsg   string `json:"errorMsg"`
	CreatedAt  int64  `json:"createdAt"`
}

// ToJSON 对外 JSON。
func (r *LoopRun) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", r.ID)
	o.Put("workerId", r.WorkerID)
	o.Put("worker_id", r.WorkerID)
	o.Put("task", r.Task)
	o.Put("mode", r.Mode)
	o.Put("status", r.Status)
	o.Put("startedAt", r.StartedAt)
	o.Put("started_at", r.StartedAt)
	o.Put("endedAt", r.EndedAt)
	o.Put("ended_at", r.EndedAt)
	o.Put("totalCalls", r.TotalCalls)
	o.Put("total_calls", r.TotalCalls)
	o.Put("lastOutput", r.LastOutput)
	o.Put("last_output", r.LastOutput)
	o.Put("errorMsg", r.ErrorMsg)
	o.Put("error_msg", r.ErrorMsg)
	o.Put("taskId", r.TaskID)
	o.Put("task_id", r.TaskID)
	o.Put("createdAt", r.CreatedAt)
	o.Put("created_at", r.CreatedAt)
	return o
}

// LoopNodeRun agent loop 节点运行实体，对应 agentloop_node_runs 表。
type LoopNodeRun struct {
	ID           string `json:"id"`
	RunID        string `json:"runId"`
	NodeID       string `json:"nodeId"`
	NodeType     string `json:"nodeType"`
	SessionID    string `json:"sessionId"`
	Status       string `json:"status"`
	Round        int    `json:"round"`
	StartedAt    int64  `json:"startedAt"`
	EndedAt      int64  `json:"endedAt"`
	Output       string `json:"output"`
	JudgeJSON    string `json:"judgeJson"`
	ErrorMsg     string `json:"errorMsg"`
	RequestJSON  string `json:"requestJson"`
	ResponseJSON string `json:"responseJson"` // 模型返回的 content/tool_calls/token 等
}

// ToJSON 对外 JSON。
func (nr *LoopNodeRun) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", nr.ID)
	o.Put("runId", nr.RunID)
	o.Put("nodeId", nr.NodeID)
	o.Put("nodeType", nr.NodeType)
	o.Put("node_type", nr.NodeType)
	o.Put("sessionId", nr.SessionID)
	o.Put("session_id", nr.SessionID)
	o.Put("status", nr.Status)
	o.Put("round", nr.Round)
	o.Put("startedAt", nr.StartedAt)
	o.Put("started_at", nr.StartedAt)
	o.Put("endedAt", nr.EndedAt)
	o.Put("ended_at", nr.EndedAt)
	o.Put("output", nr.Output)
	o.Put("judge", jsonx.ParseObject(nr.JudgeJSON))
	o.Put("errorMsg", nr.ErrorMsg)
	o.Put("error_msg", nr.ErrorMsg)
	o.Put("requestJson", jsonx.ParseObject(nr.RequestJSON))
	o.Put("request_json", jsonx.ParseObject(nr.RequestJSON))
	o.Put("responseJson", jsonx.ParseObject(nr.ResponseJSON))
	o.Put("response_json", jsonx.ParseObject(nr.ResponseJSON))
	return o
}

// ----------------------------------------------------------- 接口契约

// AgentLoopDao agentloop_graphs 表契约（1:1）。
type AgentLoopDao interface {
	// GetByWorker 取该 worker 的画布元信息（不含节点/连线）。无则 nil。
	GetByWorker(workerID string) (*AgentLoop, error)
	// Upsert 插入或更新（按 worker_id 主键）；用于创建 worker 时 seeds 与整体保存。
	Upsert(g *AgentLoop) (*AgentLoop, error)
	// Update 仅更新 enabled/mode/max_iterations/status/layout_version/updated_at。
	Update(g *AgentLoop) (*AgentLoop, error)
	// DeleteByWorker 删除画布元信息与级联的节点/连线/运行（ON DELETE CASCADE）。
	DeleteByWorker(workerID string) error
	// ResetRunningToIdle 重启对账：把上次进程残留的 running 画布收回 idle，返回行数。
	// status 由引擎在 run 起止时维护，进程中途消失就会留下永不再转的 running（前端据此把画布锁成只读）。
	ResetRunningToIdle() (int, error)
}

// NodePos 一个节点的新坐标，只服务批量存坐标那一条语句。
// 为什么不带别的字段：批量写只该动 pos_x/pos_y —— 拿整条 LoopNode 来写就会把
// 拖拽期间别人改过的提示词/模型配置一起覆盖掉（旧逐条 Update 正是这个形状）。
type NodePos struct {
	ID   string
	PosX int
	PosY int
}

// LoopNodeDao agentloop_nodes 表契约。
type LoopNodeDao interface {
	Create(n *LoopNode) (*LoopNode, error)
	FindByID(id string) (*LoopNode, error)
	ListByWorker(workerID string) ([]*LoopNode, error)
	Update(n *LoopNode) (*LoopNode, error)
	// UpdatePositions 一次写回多个节点的坐标：一条 CASE UPDATE，归属校验在 WHERE worker_id=? 上做。
	// 返回真正被改到的行数（批次里不属于这个 worker 的 id 会被 WHERE 挡掉，不计入）。
	// 入参里的空 id 与重复 id 由实现负责处理，重复时保留最后一条（与旧逐条写「后写的赢」一致）。
	UpdatePositions(workerID string, positions []NodePos) (int, error)
	Delete(id string) error
	DeleteByWorker(workerID string) error
}

// LoopEdgeDao agentloop_edges 表契约。
type LoopEdgeDao interface {
	Create(e *LoopEdge) (*LoopEdge, error)
	FindByID(id string) (*LoopEdge, error)
	ListByWorker(workerID string) ([]*LoopEdge, error)
	Update(e *LoopEdge) (*LoopEdge, error)
	Delete(id string) error
	DeleteByWorker(workerID string) error
	// CountBetween 统计某 worker 内 from→to 的连线数（去重连线）。
	CountBetween(workerID, from, to string) (int, error)
	// MaxSeq 取某节点出线的最大 seq（新连线 seq = MaxSeq+1，P-14 同义）。
	MaxSeq(workerID, fromNode string) (int, error)
}

// LoopRunDao agentloop_runs 表契约。
type LoopRunDao interface {
	Create(r *LoopRun) (*LoopRun, error)
	FindByID(id string) (*LoopRun, error)
	ListByWorker(workerID string) ([]*LoopRun, error)
	// ListByTaskID 按任务 id 查运行记录（started_at 降序，最新在前）。
	// 供任务列表「失败详情」用：取最新一条 run 的 error_msg 作为失败原因。
	ListByTaskID(taskID string) ([]*LoopRun, error)
	Update(r *LoopRun) (*LoopRun, error)
	Delete(id string) error
	// DeleteByTaskID 删除某任务关联的全部运行记录（节点运行随外键级联删除）。
	// 用于「删除任务 / 清空会话」时彻底清理 agentloop 运行记录，避免孤儿数据残留。
	DeleteByTaskID(taskID string) (int, error)
	// DeleteBySessionID 删除某会话关联的全部运行记录：按 node_runs.session_id 反查 run_id 后删除
	// （节点运行随外键级联删除）。可覆盖「清空会话」中手动运行产生的 run（其无 task_id）。
	DeleteBySessionID(sessionID string) (int, error)
	// DeleteByWorker 删除某 worker 关联的全部运行记录（节点运行随外键级联删除）。
	// 用于「删除员工」时彻底清理该 worker 的全部 agentloop 运行记录，避免孤儿数据残留。
	DeleteByWorker(workerID string) (int, error)
	// Prune 仅保留每 worker 最近 keep 次运行记录，超出按时间淘汰（节点运行随外键级联删除）。
	Prune(workerID string, keep int) (int, error)
}

// LoopNodeRunDao agentloop_node_runs 表契约。
type LoopNodeRunDao interface {
	Create(nr *LoopNodeRun) (*LoopNodeRun, error)
	FindByID(id string) (*LoopNodeRun, error)
	ListByRun(runID string) ([]*LoopNodeRun, error)
	ListBySessionID(sessionID string) ([]*LoopNodeRun, error) // 新增：按会话 ID 查询所有节点运行记录
	Update(nr *LoopNodeRun) (*LoopNodeRun, error)
}
