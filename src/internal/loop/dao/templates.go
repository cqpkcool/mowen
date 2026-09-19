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
	LoopTypeReflection = "reflection" // 生成后自审：有工具调用先执行，无调用才按 judge 结论分流（pass→end / fail→model 回环）
	LoopTypePlanExec   = "plan-execute"
	LoopTypeE2ETest    = "e2e-test" // 浏览器自动化 E2E 测试：模型生成→工具执行→E2E测试→错误回修/通过结束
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
		{Type: LoopTypeReflection, Label: "自审回环（反思）", Description: "模型生成后由 judge 节点评定质量：有工具调用先执行工具，无调用时通过则结束、不通过则回环重生成。"},
		{Type: LoopTypePlanExec, Label: "先规划后执行", Description: "先用 model 节点产出规划，再经 branch 进入工具执行，最后由 model 节点汇总输出；汇总仍需工具时回环继续执行。"},
		{Type: LoopTypeE2ETest, Label: "E2E 浏览器测试（思考↔工具→测试→修复）", Description: "标准循环 + E2E 测试节点：模型生成代码后经 E2E 自动化测试验证，发现错误回传给模型修复，通过则结束。适合前端/页面开发场景。"},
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
	case LoopTypeStandard, LoopTypeSimple, LoopTypeReflection, LoopTypePlanExec, LoopTypeE2ETest:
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
	case LoopTypeE2ETest:
		return seedE2ETest(nodes, edges, workerID, wc)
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
		map[string]any{"type": "toolcalls", "when": "none", "to": end.ID},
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

// reflection：start→model→judge→branch{有工具调用→tools→model / 无调用且pass→end / 无调用且fail→model 回环}。
// 注意：早期版本分支只有 judge 两条规则，模型产出的 tool_calls 永远得不到执行、
// 且 fail 回环时直接蒸发（表现为 30+ 轮空转、文件类产物始终不落地）。工具调用优先执行是硬约束。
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
	tools := newLoopNode(workerID, LoopNodeTools, "执行工具", 5)
	wc.Apply(tools)
	if _, err := nodes.Create(tools); err != nil {
		return err
	}
	end := newLoopNode(workerID, LoopNodeEnd, "结束", 6)
	if _, err := nodes.Create(end); err != nil {
		return err
	}

	// 规则求值是「首条命中边胜出」（engine.go filterBranchEdges + 出边 seq 升序）：
	// 有工具调用恒先走 tools（无论 judge 结论），否则按 judge 结论分流。
	branchCond := map[string]any{
		"rules": []any{
			map[string]any{"type": "toolcalls", "when": "any", "to": tools.ID},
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
		{WorkerID: workerID, FromNode: branch.ID, ToNode: tools.ID, Seq: 1},
		{WorkerID: workerID, FromNode: branch.ID, ToNode: end.ID, Seq: 2},
		{WorkerID: workerID, FromNode: branch.ID, ToNode: model.ID, Seq: 3},
		{WorkerID: workerID, FromNode: tools.ID, ToNode: model.ID, Seq: 1},
	} {
		if _, err := edges.Create(e); err != nil {
			return err
		}
	}
	return nil
}

// plan-execute：start→model(规划)→branch(always→tools)→tools→model(执行)→end。
// 注意：汇总 model 若仍产出 tool_calls，必须回环到 tools 执行，否则调用在 end 处蒸发
// （与旧 reflection 模板同类缺陷）。exec→tools 边排 Seq1：有调用走 tools（引擎 model 路由
// 无调用时自动跳过 tools 类目标），无调用走 end。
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
		{WorkerID: workerID, FromNode: exec.ID, ToNode: tools.ID, Seq: 1},
		{WorkerID: workerID, FromNode: exec.ID, ToNode: end.ID, Seq: 2},
	} {
		if _, err := edges.Create(e); err != nil {
			return err
		}
	}
	return nil
}

// E2EDefaultToolNames E2E 测试节点默认启用的工具白名单（供 seeds 与前端默认勾选使用）。
// 不在名单中的内置工具默认对 E2E 节点不可见；技能 / MCP 默认继承 worker 勾选，节点级可再调整。
//
// 2026-09-17 清理：脚本化验证循环（P0+P1）下，浏览器由外部 e2erun runner（playwright-core）
// 统一驱动，模型在 E2E 节点只「写确定性 spec 脚本 + 就地修复产出文件」，不再直调任何 browser_* 工具。
// 因此移除原 24 个 browser_*（其中 23 个来自未注册的 nuphus MCP，仅 browser_exec 是内置但需外部
// Playwright harness、本机不可用）。白名单仅保留模型真正需要的文件读写 / 修复 / 辅助校验工具。
// 前端 AL_E2E_DEFAULT_TOOLS 必须与此数组逐一对应（templates_test.go 做精确集合断言）。
var E2EDefaultToolNames = []string{
	// 文件读写 / 修复：写确定性 spec 脚本 + 就地修复上游产出文件
	"read_file", "write_file", "list_dir", "create_files", "search_replace",
	// 命令执行：非浏览器产物的辅助校验（如构建 / 单测）
	"run_terminal_cmd",
}

// e2e-test：start→model→branch{有工具?→tools(执行工具)回环 model / 无工具?→e2e}→
// e2e(测试)→branch2{e2e:fail?→e2e 修复重测 / e2e:pass|skip?→end}。
//
// 核心改动（2026-09-15）：E2E 测试节点改为「对上游节点产出做 E2E 测试」的可调工具智能体——
// 每轮执行=一次测试迭代（写确定性 spec 脚本 + 修复产出文件），由 e2erun 包驱动真实浏览器执行，
// 收敛判据=确定性测试结果（pass/fail），而非模型自述。
//
// 脚本化验证循环（P0+P1，2026-09-17）：测试对象从「上游输出文本」升级为「真实文件清单 + baseURL」；
// 浏览器运行时（node/Chrome/playwright-core）缺失时显式 skipped（不伪装通过）；判据由「运行结果」
// 结构化反馈驱动模型修复（而非模型主观判断）。branch2 按 e2e verdict 路由（matchRule 已原生支持）。
//
// 防空转加固：e2e 节点保证「测试对象恒定」（不回写 LastOutput）+ 环境闸门 + 迭代上限（默认 12 轮，
// 节点 maxIterations 可配），达限强制收敛走 end——画布层无需为收敛性做额外配置。
func seedE2ETest(nodes LoopNodeDao, edges LoopEdgeDao, workerID string, wc WorkerConfig) error {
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
	e2e := &LoopNode{WorkerID: workerID, Type: LoopNodeE2E, OrderNo: 5, TaskDesc: "E2E测试", CreatedAt: now, UpdatedAt: now}
	e2e.WorkRole = "E2E测试专家"
	e2e.WorkSystemPrompt = "你是一个浏览器自动化 E2E 测试与修复专家。对上游节点产出的代码/页面进行端到端测试与修复：运行浏览器自动化、检查功能正确性与 UI 交互，发现问题直接修复（写文件 / 重跑命令）。测试迭代有上限，请高效收敛：每轮尽量合并多个验证/修复动作，全部通过后立即给出最终结论（不再调用任何工具）。"
	// E2E 测试节点默认仅暴露浏览器自动化 / 文件 / 命令等测试必备工具，避免把 worker 全量工具塞给测试模型。
	selected := make([]any, len(E2EDefaultToolNames))
	for i, n := range E2EDefaultToolNames {
		selected[i] = n
	}
	cfgBytes, _ := json.Marshal(map[string]any{
		"tools": map[string]any{"enabled": true, "selected": selected},
	})
	e2e.WorkConfigJSON = string(cfgBytes)
	wc.Apply(e2e)
	if _, err := nodes.Create(e2e); err != nil {
		return err
	}
	branch2 := &LoopNode{WorkerID: workerID, Type: LoopNodeBranch, OrderNo: 6, TaskDesc: "测试收敛", CreatedAt: now, UpdatedAt: now}
	wc.Apply(branch2)
	if _, err := nodes.Create(branch2); err != nil {
		return err
	}
	end := &LoopNode{WorkerID: workerID, Type: LoopNodeEnd, OrderNo: 7, TaskDesc: "结束", CreatedAt: now, UpdatedAt: now}
	if _, err := nodes.Create(end); err != nil {
		return err
	}

	// 第一个 branch（是否调用工具）：模型有工具调用才进 tools 执行并回环；无工具调用直接进 e2e 测试。
	branchCond := map[string]any{
		"rules": []any{
			map[string]any{"type": "toolcalls", "when": "none", "to": e2e.ID},
			map[string]any{"type": "toolcalls", "when": "any", "to": tools.ID},
		},
	}
	if b, err := json.Marshal(branchCond); err == nil {
		branch.BranchCondJSON = string(b)
		if _, err := nodes.Update(branch); err != nil {
			return err
		}
	}

	// 第二个 branch（测试收敛）：按 E2E 测试节点的 verdict 路由（P1，收敛判据=确定性测试结果，
	// 而非「本轮是否产出工具调用」间接信号）——
	//   fail → 回 e2e 节点修复重测（fail 自环由迭代上限兜底防空转）；
	//   pass / skip → 结束工作。
	// default 指向 end：若 e2e 结果缺失（异常）则保守结束，避免画布卡死。
	branch2Cond := map[string]any{
		"rules": []any{
			map[string]any{"type": "e2e", "verdict": "fail", "to": e2e.ID},
			map[string]any{"type": "e2e", "verdict": "pass", "to": end.ID},
			map[string]any{"type": "e2e", "verdict": "skip", "to": end.ID},
		},
		"default": end.ID,
	}
	if b, err := json.Marshal(branch2Cond); err == nil {
		branch2.BranchCondJSON = string(b)
		if _, err := nodes.Update(branch2); err != nil {
			return err
		}
	}

	for _, e := range []*LoopEdge{
		{WorkerID: workerID, FromNode: start.ID, ToNode: model.ID, Seq: 1},
		{WorkerID: workerID, FromNode: model.ID, ToNode: branch.ID, Seq: 1},
		{WorkerID: workerID, FromNode: branch.ID, ToNode: e2e.ID, Seq: 2},      // 无工具 → 进 e2e（主链，seq 最高）
		{WorkerID: workerID, FromNode: branch.ID, ToNode: tools.ID, Seq: 1},     // 有工具 → 执行工具（旁路回环）
		{WorkerID: workerID, FromNode: tools.ID, ToNode: model.ID, Seq: 1},      // 工具执行后回 model 继续构建
		{WorkerID: workerID, FromNode: e2e.ID, ToNode: branch2.ID, Seq: 1},
		{WorkerID: workerID, FromNode: branch2.ID, ToNode: end.ID, Seq: 2},      // 无工具调用 → 结束（主链，seq 最高）
		{WorkerID: workerID, FromNode: branch2.ID, ToNode: e2e.ID, Seq: 1},      // 有工具调用 → 自环继续测试（回边）
	} {
		if _, err := edges.Create(e); err != nil {
			return err
		}
	}
	return nil
}
