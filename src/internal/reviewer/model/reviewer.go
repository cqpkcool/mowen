// Package model 评审员领域模型（独立存储，与 studio_personas / worker 解耦）。
//
// 评审员是独立实体：本体存 reviewers 表，**直接归属员工**（reviewers.worker_id），
// 不再经 reviewer_assignments 中间表（需求第十一节「无工作室化改造」）。
// 运行历史（跑次/对话/决策）分别存 reviewer_runs / reviewer_messages / reviewer_decisions。
package model

import (
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// DefaultMaxRevisions 评审员「最大评审次数」默认值（需求 11.2）。
// 语义：该评审员对同一次提交最多可让员工续改几轮；期间任意一轮 PASS 即结束该评审员的评审。
// 空值 / 0 / 负数一律按本默认值处理。
const DefaultMaxRevisions = 3

// Reviewer 评审员本体（独立于 studio_personas）。
type Reviewer struct {
	ID           string `json:"id"`
	WorkerID     string `json:"workerId"` // 所属执行员工（直接归属，取代 reviewer_assignments.studio_id）
	Name         string `json:"name"`
	Role         string `json:"role"`
	SystemPrompt string `json:"systemPrompt"`
	ModelConfig  string `json:"modelConfig"` // JSON：{provider,model,...}（对齐 worker.modelConfig）
	ToolConfig   string `json:"toolConfig"`  // JSON：{tools,skills,mcp:{enabled,disabled[]}}（对齐 worker.config）
	WorkingDir   string `json:"workingDir"`
	Enabled      bool   `json:"enabled"`
	OrderNo      int    `json:"orderNo"`      // 本员工名下的评审顺序（升序）
	MaxRevisions int    `json:"maxRevisions"` // 最大评审次数（默认 DefaultMaxRevisions=3）
	CreatedAt    int64  `json:"createdAt"`
	UpdatedAt    int64  `json:"updatedAt"`
}

// EffectiveMaxRevisions 取生效的最大评审次数：非法值（<=0）一律回退默认值。
// 旧库行在补列前读到 0，走本函数即等价于默认 3。
func (r *Reviewer) EffectiveMaxRevisions() int {
	if r == nil || r.MaxRevisions <= 0 {
		return DefaultMaxRevisions
	}
	return r.MaxRevisions
}

// ModelConfigJSON 模型配置 JSON（解析失败返回空对象）。
//
// 【安全】返回值含明文 apiKey，仅限内部使用；进 HTTP 响应必须改用 SafeModelConfigJSON()。
func (r *Reviewer) ModelConfigJSON() jsonx.Object {
	if o := jsonx.ParseObject(r.ModelConfig); o != nil {
		return o
	}
	return jsonx.NewObject()
}

// SafeModelConfigJSON 脱敏后的模型配置 JSON（apiKey 掩码 + apiKeySet 标志），供 HTTP 响应使用。
func (r *Reviewer) SafeModelConfigJSON() jsonx.Object {
	return config.MaskModelConfigJSON(r.ModelConfigJSON())
}

// ToolConfigJSON 工具配置 JSON（解析失败返回空对象）。
func (r *Reviewer) ToolConfigJSON() jsonx.Object {
	if o := jsonx.ParseObject(r.ToolConfig); o != nil {
		return o
	}
	return jsonx.NewObject()
}

// ToJSON 对外 JSON。
func (r *Reviewer) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", r.ID)
	o.Put("workerId", r.WorkerID)
	o.Put("worker_id", r.WorkerID)
	o.Put("name", r.Name)
	o.Put("role", r.Role)
	o.Put("systemPrompt", r.SystemPrompt)
	// 脱敏出口：不得把含明文 apiKey 的原始 modelConfig 吐给前端
	o.Put("modelConfig", r.SafeModelConfigJSON())
	o.Put("toolConfig", r.ToolConfigJSON())
	o.Put("tool_config", r.ToolConfigJSON())
	o.Put("workingDir", r.WorkingDir)
	o.Put("enabled", r.Enabled)
	o.Put("orderNo", r.OrderNo)
	// 对外一律吐「生效值」：旧行 / 未配置的 0 在前端也显示为 3，避免「看着是 0、实际按 3 跑」
	o.Put("maxRevisions", r.EffectiveMaxRevisions())
	o.Put("max_revisions", r.EffectiveMaxRevisions())
	o.Put("createdAt", r.CreatedAt)
	o.Put("updatedAt", r.UpdatedAt)
	return o
}

// ReviewerRun 评审员一次跑次快照（对应一个 task 的一次评审）。
type ReviewerRun struct {
	ID         string `json:"id"`
	WorkerID   string `json:"workerId"` // 所属执行员工（无工作室化后作为归属维度）
	ReviewerID string `json:"reviewerId"`
	SessionID  string `json:"sessionId"`
	TaskID     string `json:"taskId"`
	CycleID    string `json:"cycleId"`
	Round      int    `json:"round"`
	Status     string `json:"status"` // pending / running / done / failed
	StartedAt  int64  `json:"startedAt"`
	EndedAt    int64  `json:"endedAt"`
	// 节点执行明细（v-latest 落库，对应「比任务的逐轮模型调用明细更详细」）：
	// ModelConfigJSON 本跑次实际解析出的模型配置；ToolSpecsJSON 实际下发给模型的工具规格；
	// TokenUsageJSON 本跑次累计 token 用量。三者均为 JSON 字符串，空时分别为 '{}' / '[]' / '{}'。
	ModelConfigJSON string `json:"modelConfig"`
	ToolSpecsJSON   string `json:"toolSpecs"`
	TokenUsageJSON  string `json:"tokenUsage"`
	// RequestURL 本跑次实际提交给大模型的请求端点（<baseUrl>/chat/completions，归一化结尾斜杠）。
	// 评审明细「每次提交给大模型的 url」维度所需；同一跑次内各轮复用同一端点（client 仅创建一次）。
	RequestURL string `json:"requestUrl"`
}

// ToJSON 对外 JSON。
func (r *ReviewerRun) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", r.ID)
	o.Put("workerId", r.WorkerID)
	o.Put("reviewerId", r.ReviewerID)
	o.Put("sessionId", r.SessionID)
	o.Put("taskId", r.TaskID)
	o.Put("cycleId", r.CycleID)
	o.Put("round", r.Round)
	o.Put("status", r.Status)
	o.Put("startedAt", r.StartedAt)
	o.Put("endedAt", r.EndedAt)
	o.Put("modelConfig", r.ModelConfigJSON)
	o.Put("toolSpecs", r.ToolSpecsJSON)
	o.Put("tokenUsage", r.TokenUsageJSON)
	o.Put("requestUrl", r.RequestURL)
	return o
}

// ReviewerMessage 评审员独立对话流（不混入 worker message 表）。
type ReviewerMessage struct {
	ID         string `json:"id"`
	RunID      string `json:"runId"`
	ReviewerID string `json:"reviewerId"`
	Role       string `json:"role"` // system / user / assistant / tool
	Content    string `json:"content"`
	Reasoning  string `json:"reasoning"`
	ToolCalls  string `json:"toolCalls"` // JSON 数组
	Seq        int    `json:"seq"`
	CreatedAt  int64  `json:"createdAt"`
}

// ReviewerDecision 评审员一次跑次的最终决策。
type ReviewerDecision struct {
	ID          string `json:"id"`
	RunID       string `json:"runId"`
	ReviewerID  string `json:"reviewerId"`
	WorkerID    string `json:"workerId"` // 所属执行员工（无工作室化后作为归属维度）
	CycleID     string `json:"cycleId"`
	TaskID      string `json:"taskId"`
	Decision    string `json:"decision"` // pass / fail / revise_request
	Score       int    `json:"score"`
	Comments    string `json:"comments"`
	EvidenceJSON string `json:"evidence"` // JSON 数组：[{file,line,issue}]
	CreatedAt   int64  `json:"createdAt"`
}

// EvidenceArray 解析证据（失败返回空数组）。
func (d *ReviewerDecision) EvidenceArray() jsonx.Array {
	if a := jsonx.ParseArray(d.EvidenceJSON); a != nil {
		return a
	}
	return jsonx.NewArray()
}

// ToJSON 对外 JSON。
func (d *ReviewerDecision) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", d.ID)
	o.Put("runId", d.RunID)
	o.Put("reviewerId", d.ReviewerID)
	o.Put("workerId", d.WorkerID)
	o.Put("cycleId", d.CycleID)
	o.Put("taskId", d.TaskID)
	o.Put("decision", d.Decision)
	o.Put("score", d.Score)
	o.Put("comments", d.Comments)
	o.Put("evidence", d.EvidenceArray())
	o.Put("createdAt", d.CreatedAt)
	return o
}
