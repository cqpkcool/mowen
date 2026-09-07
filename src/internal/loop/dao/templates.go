package dao

import (
	"encoding/json"
	"strings"
)

// AgentLoop 默认类型（不同「类型」= 一份规范画布模板 = 不同的 agentloop 执行语义）。
//
// 核心约束：引擎（engine.go）只认画布图、不认类型，因此「切换默认类型」本质是
// 「重 seeds 一份不同结构的节点/边图」——runGraph 遍历出不同节点序列即得到不同 agentloop，
// 引擎零改动。所有类型都必须满足 ValidateForRun（见 services/validate.go）。
const (
	LoopTypeStandard   = "standard"   // 思考→工具→回喂→再思考→收敛（5 节点真实 loop）
	LoopTypeSimple     = "simple"     // 单步生成，不调工具（start→model→end）
	LoopTypeReflection = "reflection" // 生成后自审，不过则重生成（judge + branch 回环）
	LoopTypePlanExec   = "plan-execute"
)

// LoopTypeMeta 单个默认类型的展示元信息（前端下拉使用）。
type LoopTypeMeta struct {
	Type        string `json:"type"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

// LoopTemplateTypes 返回可选默认类型清单（顺序即下拉顺序）。
func LoopTemplateTypes() []LoopTypeMeta {
	return []LoopTypeMeta{
		{Type: LoopTypeStandard, Label: "标准循环（思考↔工具）", Description: "模型思考→调用工具→结果回喂→再思考，直到模型不再请求工具后结束。最通用。"},
		{Type: LoopTypeSimple, Label: "单步生成", Description: "仅模型一次生成即结束，不调用任何工具。适合纯问答/写作。"},
		{Type: LoopTypeReflection, Label: "自审回环（反思）", Description: "模型生成后由 judge 节点评定质量：通过则结束，不通过则回环重生成。"},
		{Type: LoopTypePlanExec, Label: "先规划后执行", Description: "先用 model 节点产出规划，再经 branch 进入工具执行，最后由 model 节点汇总输出。"},
	}
}

// plannerLegacyPrompt 旧版「规划者」节点默认提示词（过薄，模型易把用户需求原样复述成计划开头）。
// 仅用于 NodeModelOverride 识别「旧种子」并在运行时追加「禁止复述」约束，避免存量 worker 仍需手动改画布。
const plannerLegacyPrompt = "先产出可执行的步骤计划，再进入工具执行阶段。"

// PlannerAntiEchoMarker 标记词：提示词已含此标记即视为已带「禁止复述」约束，不再重复追加。
const PlannerAntiEchoMarker = "禁止复述"

// plannerSystemPrompt 规划者节点的系统提示词（新 seeds 直接采用）。
// 关键约束：禁止把用户的原始需求原文复述/照搬成计划开头——否则聊天区看起来像「模型把我的话当回复吐出来」。
func plannerSystemPrompt() string {
	return "先产出可执行的步骤计划，再进入工具执行阶段。\n\n" +
		"约束：禁止复述或改写用户的原始需求原文——不要以「用户要求…」「根据您的需求…」「你需要…」这类句式开头，" +
		"也绝不要把用户的原话照搬进计划。直接给出结构化、可执行的步骤计划，聚焦「要做什么 / 按什么顺序 / 产出什么」。" +
		"计划确定后可调用 todo_write 记录任务清单。"
}

// PlannerAntiEchoSuffix 运行时给旧版规划者节点追加的「禁止复述」约束（与 plannerSystemPrompt 的约束同源）。
func PlannerAntiEchoSuffix() string {
	return "\n\n约束：禁止复述或改写用户的原始需求原文——不要以「用户要求…」「根据您的需求…」「你需要…」这类句式开头，" +
		"也绝不要把用户的原话照搬进计划。直接给出结构化、可执行的步骤计划。"
}

// IsValidLoopType 类型是否受支持；未知类型一律回退 standard。
func IsValidLoopType(t string) bool {
	switch t {
	case LoopTypeStandard, LoopTypeSimple, LoopTypeReflection, LoopTypePlanExec:
		return true
	}
	return false
}

// NormalizeLoopType 规范化：空串/未知类型回退 standard。
func NormalizeLoopType(t string) string {
	if t == "" || !IsValidLoopType(t) {
		return LoopTypeStandard
	}
	return t
}

// WorkerConfig worker 配置中可被「节点干活配置」继承的字段集合。
//
// 加载默认画布（seeds 模板）时，把 worker 的对应配置项复制到每个节点的干活配置里，
// 使节点默认复用 worker 的角色/模型/提示词/记忆/运行参数等配置；用户仍可在节点弹窗单独覆写。
// 字段映射：worker.Role→WorkRole、SystemPrompt→WorkSystemPrompt、Mode→WorkMode、
// ModelConfig→WorkModelJSON、MemoryConfig→WorkMemoryConfigJSON、Config→WorkConfigJSON、
// UserMemory→WorkUserMemory、ClientConfig→WorkClientConfig。
type WorkerConfig struct {
	Role          string
	SystemPrompt  string
	Mode          string
	ModelConfig   string // JSON 对象字符串
	MemoryConfig  string // JSON 对象字符串
	Config        string // JSON 对象字符串（worker 级运行参数覆盖，如 tools/skills/mcp.disabled）
	UserMemory    string
	ClientConfig  string
	// 反思配置默认等于 worker 的干活配置（节点换角色/模型再审时再覆写）。
//
// 调用方可不填这三项：Apply 会在其为空时自动从同组的干活配置（Role/SystemPrompt/ModelConfig）
// 派生，保证「反思模型配置复制 worker 使用的模型」在任何调用路径下都成立——
// 曾因 worker 创建路径（WorkersDao.Create）漏填，导致种子画布节点反思配置为空，
// judge/validate 节点判定回落全局默认模型（无 provider/model/apiKey）而鉴权失败。
	ReflectRole   string
	ReflectPrompt string
	ReflectModel  string // JSON 对象字符串
}

// Apply 把 worker 配置复制到节点的「干活配置」字段。
// 仅当节点该字段为空时覆盖——这样既保证「默认从 worker 拷贝」，又不会抹掉模板显式设置的值
// （例如 plan-execute 的两个 model 节点分别写了「规划者 / 执行者」角色与提示词）。
func (wc WorkerConfig) Apply(n *LoopNode) {
	if n.WorkRole == "" {
		n.WorkRole = wc.Role
	}
	if n.WorkSystemPrompt == "" {
		n.WorkSystemPrompt = wc.SystemPrompt
	}
	if n.WorkMode == "" {
		n.WorkMode = wc.Mode
	}
	// worker 未配模型时保留节点空（让引擎回退全局默认）；否则仅在节点未显式设置时拷贝。
	if n.WorkModelJSON == "" && !emptyJSONStr(wc.ModelConfig) {
		n.WorkModelJSON = wc.ModelConfig
	}
	if n.WorkMemoryConfigJSON == "" {
		n.WorkMemoryConfigJSON = wc.MemoryConfig
	}
	if emptyJSONStr(n.WorkConfigJSON) && !emptyJSONStr(wc.Config) {
		n.WorkConfigJSON = wc.Config
	}
	if n.WorkUserMemory == "" {
		n.WorkUserMemory = wc.UserMemory
	}
	if n.WorkClientConfig == "" {
		n.WorkClientConfig = wc.ClientConfig
	}
	// 反思配置默认继承 worker 的干活配置（角色/提示词/模型），节点可覆写。
	// 调用方未显式给 Reflect* 时，自动从同组干活配置派生（单一事实来源），
	// 杜绝「某条调用路径漏填 → 反思模型为空 → 判定节点回落全局默认模型」的回归。
	if n.ReflectRole == "" {
		n.ReflectRole = firstNonEmpty(wc.ReflectRole, wc.Role)
	}
	if n.ReflectPrompt == "" {
		n.ReflectPrompt = firstNonEmpty(wc.ReflectPrompt, wc.SystemPrompt)
	}
	if n.ReflectModelJSON == "" {
		if !emptyJSONStr(wc.ReflectModel) {
			n.ReflectModelJSON = wc.ReflectModel
		} else if !emptyJSONStr(wc.ModelConfig) {
			n.ReflectModelJSON = wc.ModelConfig
		}
	}
}

// firstNonEmpty 取首个非空字符串（均空返回 ""）。
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// emptyJSONStr JSON 字符串是否为空（"" 或仅 "{}"）。
func emptyJSONStr(s string) bool {
	s = strings.TrimSpace(s)
	return s == "" || s == "{}"
}

// SeedTemplateGraph 按指定类型 seeds 节点与连线（单一事实来源：所有「重置/切换类型/创建 worker」都必须经此）。
//
// nodes / edges 为已构造的 DAO；workerID 用于归属；wc 为 worker 配置（用于把 worker 的对应配置项
// 复制到每个节点的干活配置）。调用方负责在 seeds 前清空旧节点/连线。
// 不同类型产生不同图结构 = 不同 agentloop。每个类型都满足 ValidateForRun。
func SeedTemplateGraph(nodes LoopNodeDao, edges LoopEdgeDao, workerID, loopType string, wc WorkerConfig) error {
	switch NormalizeLoopType(loopType) {
	case LoopTypeSimple:
		return seedSimple(nodes, edges, workerID, wc)
	case LoopTypeReflection:
		return seedReflection(nodes, edges, workerID, wc)
	case LoopTypePlanExec:
		return seedPlanExec(nodes, edges, workerID, wc)
	default:
		return seedStandard(nodes, edges, workerID, wc)
	}
}

// ---------------------------------------------------------- 各类型 seeds

// newLoopNode 构造模板节点。judge / validate 这类判定节点默认开启 enableReflect——
// 「启用独立反思配置」是该节点的本职语义，模板 seeds 出的判定节点必须开启，
// 否则判定会退化成沿用干活配置、反思配置形同虚设（见 nodes/override.go NodeReflectOverride）。
func newLoopNode(workerID, typ, taskDesc string, order int) *LoopNode {
	n := &LoopNode{
		WorkerID:  workerID,
		Type:      typ,
		OrderNo:   order,
		TaskDesc:  taskDesc,
		CreatedAt: loopNowMs(),
		UpdatedAt: loopNowMs(),
	}
	if typ == LoopNodeJudge || typ == LoopNodeValidate {
		n.EnableReflect = true
	}
	return n
}

// standard：start→model→branch{有工具调用?→tools / 否则→end}→tools→model（回环）。
func seedStandard(nodes LoopNodeDao, edges LoopEdgeDao, workerID string, wc WorkerConfig) error {
	now := loopNowMs()
	start := &LoopNode{WorkerID: workerID, Type: LoopNodeStart, OrderNo: 1, TaskDesc: "开始", CreatedAt: now, UpdatedAt: now}
	if _, err := nodes.Create(start); err != nil {
		return err
	}
	model := &LoopNode{WorkerID: workerID, Type: LoopNodeModel, OrderNo: 2, TaskDesc: "模型思考", CreatedAt: now, UpdatedAt: now}
	wc.Apply(model)
	if _, err := nodes.Create(model); err != nil {
		return err
	}
	branch := &LoopNode{WorkerID: workerID, Type: LoopNodeBranch, OrderNo: 3, TaskDesc: "是否调用工具", CreatedAt: now, UpdatedAt: now}
	wc.Apply(branch)
	if _, err := nodes.Create(branch); err != nil {
		return err
	}
	tools := &LoopNode{WorkerID: workerID, Type: LoopNodeTools, OrderNo: 4, TaskDesc: "执行工具", CreatedAt: now, UpdatedAt: now}
	wc.Apply(tools)
	if _, err := nodes.Create(tools); err != nil {
		return err
	}
	end := &LoopNode{WorkerID: workerID, Type: LoopNodeEnd, OrderNo: 5, TaskDesc: "结束", CreatedAt: now, UpdatedAt: now}
	if _, err := nodes.Create(end); err != nil {
		return err
	}

	branchCond := map[string]any{
		"rules": []any{
			map[string]any{"type": "toolcalls", "when": "any", "to": tools.ID},
			map[string]any{"type": "always", "to": end.ID},
		},
	}
	if b, err := json.Marshal(branchCond); err == nil {
		branch.BranchCondJSON = string(b)
		if _, err := nodes.Update(branch); err != nil {
			return err
		}
	}

	for _, e := range []*LoopEdge{
		{WorkerID: workerID, FromNode: start.ID, ToNode: model.ID, Seq: 1},
		{WorkerID: workerID, FromNode: model.ID, ToNode: branch.ID, Seq: 1},
		{WorkerID: workerID, FromNode: branch.ID, ToNode: tools.ID, Seq: 1},
		{WorkerID: workerID, FromNode: branch.ID, ToNode: end.ID, Seq: 2},
		{WorkerID: workerID, FromNode: tools.ID, ToNode: model.ID, Seq: 1},
	} {
		if _, err := edges.Create(e); err != nil {
			return err
		}
	}
	return nil
}

// simple：start→model→end（不调工具）。
func seedSimple(nodes LoopNodeDao, edges LoopEdgeDao, workerID string, wc WorkerConfig) error {
	start := newLoopNode(workerID, LoopNodeStart, "开始", 1)
	if _, err := nodes.Create(start); err != nil {
		return err
	}
	model := newLoopNode(workerID, LoopNodeModel, "模型生成", 2)
	wc.Apply(model)
	if _, err := nodes.Create(model); err != nil {
		return err
	}
	end := newLoopNode(workerID, LoopNodeEnd, "结束", 3)
	if _, err := nodes.Create(end); err != nil {
		return err
	}
	for _, e := range []*LoopEdge{
		{WorkerID: workerID, FromNode: start.ID, ToNode: model.ID, Seq: 1},
		{WorkerID: workerID, FromNode: model.ID, ToNode: end.ID, Seq: 1},
	} {
		if _, err := edges.Create(e); err != nil {
			return err
		}
	}
	return nil
}

// reflection：start→model→judge→branch{pass→end / fail→model 回环}。
func seedReflection(nodes LoopNodeDao, edges LoopEdgeDao, workerID string, wc WorkerConfig) error {
	start := newLoopNode(workerID, LoopNodeStart, "开始", 1)
	if _, err := nodes.Create(start); err != nil {
		return err
	}
	model := newLoopNode(workerID, LoopNodeModel, "模型生成", 2)
	wc.Apply(model)
	if _, err := nodes.Create(model); err != nil {
		return err
	}
	judge := newLoopNode(workerID, LoopNodeJudge, "质量判定", 3)
	wc.Apply(judge)
	if _, err := nodes.Create(judge); err != nil {
		return err
	}
	branch := newLoopNode(workerID, LoopNodeBranch, "判定分流", 4)
	wc.Apply(branch)
	if _, err := nodes.Create(branch); err != nil {
		return err
	}
	end := newLoopNode(workerID, LoopNodeEnd, "结束", 5)
	if _, err := nodes.Create(end); err != nil {
		return err
	}

	branchCond := map[string]any{
		"rules": []any{
			map[string]any{"type": "judge", "verdict": "pass", "to": end.ID},
			map[string]any{"type": "judge", "verdict": "fail", "to": model.ID},
		},
	}
	if b, err := json.Marshal(branchCond); err == nil {
		branch.BranchCondJSON = string(b)
		if _, err := nodes.Update(branch); err != nil {
			return err
		}
	}

	for _, e := range []*LoopEdge{
		{WorkerID: workerID, FromNode: start.ID, ToNode: model.ID, Seq: 1},
		{WorkerID: workerID, FromNode: model.ID, ToNode: judge.ID, Seq: 1},
		{WorkerID: workerID, FromNode: judge.ID, ToNode: branch.ID, Seq: 1},
		{WorkerID: workerID, FromNode: branch.ID, ToNode: end.ID, Seq: 1},
		{WorkerID: workerID, FromNode: branch.ID, ToNode: model.ID, Seq: 2},
	} {
		if _, err := edges.Create(e); err != nil {
			return err
		}
	}
	return nil
}

// plan-execute：start→model(规划)→branch(always→tools)→tools→model(执行)→end。
func seedPlanExec(nodes LoopNodeDao, edges LoopEdgeDao, workerID string, wc WorkerConfig) error {
	start := newLoopNode(workerID, LoopNodeStart, "开始", 1)
	if _, err := nodes.Create(start); err != nil {
		return err
	}
	plan := newLoopNode(workerID, LoopNodeModel, "规划", 2)
	plan.WorkRole = "规划者"
	plan.WorkSystemPrompt = plannerSystemPrompt()
	wc.Apply(plan) // 仅补 worker 的模型/记忆等未显式设置的配置（角色/提示词保留模板值）
	if _, err := nodes.Create(plan); err != nil {
		return err
	}
	branch := newLoopNode(workerID, LoopNodeBranch, "规划分流", 3)
	wc.Apply(branch)
	if _, err := nodes.Create(branch); err != nil {
		return err
	}
	tools := newLoopNode(workerID, LoopNodeTools, "执行工具", 4)
	wc.Apply(tools)
	if _, err := nodes.Create(tools); err != nil {
		return err
	}
	exec := newLoopNode(workerID, LoopNodeModel, "汇总输出", 5)
	exec.WorkRole = "执行者"
	exec.WorkSystemPrompt = "根据工具执行结果汇总并生成最终回复。"
	wc.Apply(exec)
	if _, err := nodes.Create(exec); err != nil {
		return err
	}
	end := newLoopNode(workerID, LoopNodeEnd, "结束", 6)
	if _, err := nodes.Create(end); err != nil {
		return err
	}

	branchCond := map[string]any{
		"rules": []any{
			map[string]any{"type": "always", "to": tools.ID},
		},
	}
	if b, err := json.Marshal(branchCond); err == nil {
		branch.BranchCondJSON = string(b)
		if _, err := nodes.Update(branch); err != nil {
			return err
		}
	}

	for _, e := range []*LoopEdge{
		{WorkerID: workerID, FromNode: start.ID, ToNode: plan.ID, Seq: 1},
		{WorkerID: workerID, FromNode: plan.ID, ToNode: branch.ID, Seq: 1},
		{WorkerID: workerID, FromNode: branch.ID, ToNode: tools.ID, Seq: 1},
		{WorkerID: workerID, FromNode: tools.ID, ToNode: exec.ID, Seq: 1},
		{WorkerID: workerID, FromNode: exec.ID, ToNode: end.ID, Seq: 1},
	} {
		if _, err := edges.Create(e); err != nil {
			return err
		}
	}
	return nil
}
