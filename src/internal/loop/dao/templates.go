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
	LoopTypeStandard   = "standard"      // 思考→工具→回喂→再思考→收敛（5 节点真实 loop）
	LoopTypeSimple     = "simple"        // 单步生成，不调工具（start→model→end）
	LoopTypeReflection = "reflection"    // Reflexion：judge 失败归因回灌下一轮 + 反思轮次上限
	LoopTypePlanExec   = "plan-execute"  // Plan-and-Execute：plan 节点维护步骤队列/游标，按进度选边
	LoopTypeE2ETest    = "e2e-test"      // 浏览器自动化 E2E 测试：模型生成→工具执行→E2E测试→错误回修/通过结束
	LoopTypeReact      = "react"         // ReAct：标准循环 + 观察摘要（tools 大返回先压缩再回喂模型）
	LoopTypePeer       = "peer-debate"   // 对等多角色讨论：提案者↔批评者轮转，连续两次无异议即达成共识
	LoopTypeCodeAct    = "codeact"       // CodeAct：模型写代码 → 常驻内核执行（变量跨轮保留）→ 异常回修
	LoopTypeRouter     = "intent-router" // Router：意图识别节点先分类，再按类别整条切换架构（问答/工具循环/代码执行）
)

// LoopTypeMeta 单个默认类型的展示元信息（前端下拉使用）。
type LoopTypeMeta struct {
	Type        string `json:"type"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

// LoopTemplateTypes 返回可选默认类型清单（顺序即下拉顺序）。
//
// 顺序按「能力阶梯」排：先最通用的单步/循环，再带自我改进语义的回环，然后是
// 多角色与代码执行，最后是「按意图切换架构」的编排画布。
func LoopTemplateTypes() []LoopTypeMeta {
	return []LoopTypeMeta{
		{Type: LoopTypeStandard, Label: "标准循环（思考↔工具）", Description: "模型思考→调用工具→结果回喂前先压缩一次上下文→再思考，直到模型不再请求工具后结束。最通用。"},
		{Type: LoopTypeSimple, Label: "单步生成", Description: "仅模型一次生成即结束，不调用任何工具。适合纯问答/写作。"},
		{Type: LoopTypeReact, Label: "ReAct（思考↔工具+观察摘要+上下文压缩）", Description: "标准循环再加两道观察处理：工具的大段返回先压成要点（观察摘要），回喂前再压一次累积的会话历史（上下文压缩），前者管单次结果撑爆窗口、后者管多轮累积。"},
		{Type: LoopTypeReflection, Label: "自审回环（Reflexion）", Description: "模型生成后由 judge 节点评定质量：有工具调用先执行工具，无调用时通过则结束。不通过时把「差在哪」的失败归因回灌进下一轮提示词，并限制反思轮数后收敛。"},
		{Type: LoopTypePlanExec, Label: "先规划后执行（Plan-and-Execute）", Description: "plan 节点把目标拆成结构化步骤队列并维护游标，逐步执行、逐步结账；进度由引擎持有，模型不再自己数步子。"},
		{Type: LoopTypePeer, Label: "多角色讨论（Peer Multi-Agent）", Description: "提案者↔批评者按轮次交替发言（各自独立角色），judge 给出结构化共识判据：连续两轮无异议即结束，另有讨论轮数上限兜底。"},
		{Type: LoopTypeCodeAct, Label: "代码执行（CodeAct）", Description: "模型不再逐个调工具，而是写一段代码交给常驻内核执行（变量跨轮保留）；执行异常作为观察回喂，模型针对异常修复后重跑。"},
		{Type: LoopTypeE2ETest, Label: "E2E 浏览器测试（思考↔工具→测试→修复）", Description: "标准循环 + E2E 测试节点：模型生成代码后经 E2E 自动化测试验证，发现错误回传给模型修复，通过则结束。适合前端/页面开发场景。"},
		{Type: LoopTypeRouter, Label: "意图路由（按意图选架构）", Description: "先用意图节点把任务分成三类，再整条切换架构：问答→单步直答（不调工具）、任务→思考↔工具循环、代码→写代码交常驻内核执行。未识别意图回落到直答。适合职责混杂的 worker，代价是每轮多一次分类调用。"},
	}
}

// plannerLegacyPrompt 旧版「规划者」节点默认提示词（过薄，模型易把用户需求原样复述成计划开头）。
// 仅用于 NodeModelOverride 识别「旧种子」并在运行时追加「禁止复述」约束，避免存量 worker 仍需手动改画布。
const plannerLegacyPrompt = "先产出可执行的步骤计划，再进入工具执行阶段。"

// PlannerAntiEchoMarker 标记词：提示词已含此标记即视为已带「禁止复述」约束，不再重复追加。
const PlannerAntiEchoMarker = "禁止复述"

// PlannerAntiEchoSuffix 运行时给旧版规划者节点追加的「禁止复述」约束。
//
// 旧 plan-execute 模板把「规划」做成一个 WorkRole=规划者 的 model 节点，其提示词过薄导致
// 模型把用户需求原文复述回来（聊天区看起来像「把我的话吐回来」）。存量画布的节点提示词已
// 落库、无法在 seeds 侧修正，故在运行时按「角色名 + 缺标记」两个条件补齐约束（见 nodes/override.go）。
// 新模板改用 plan 节点，其 prompt 由 nodes/plan.go 内置，不再需要这段追加。
func PlannerAntiEchoSuffix() string {
	return "\n\n约束：禁止复述或改写用户的原始需求原文——不要以「用户要求…」「根据您的需求…」「你需要…」这类句式开头，" +
		"也绝不要把用户的原话照搬进计划。直接给出结构化、可执行的步骤计划。"
}

// IsValidLoopType 类型是否受支持；未知类型一律回退 standard。
func IsValidLoopType(t string) bool {
	switch t {
	case LoopTypeStandard, LoopTypeSimple, LoopTypeReflection, LoopTypePlanExec, LoopTypeE2ETest,
		LoopTypeReact, LoopTypePeer, LoopTypeCodeAct, LoopTypeRouter:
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
	Role         string
	SystemPrompt string
	Mode         string
	ModelConfig  string // JSON 对象字符串
	MemoryConfig string // JSON 对象字符串
	Config       string // JSON 对象字符串（worker 级运行参数覆盖，如 tools/skills/mcp.disabled）
	UserMemory   string
	ClientConfig string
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
	// 注：ReflectModelJSON 自 2026-09 起仅作展示快照——运行时判定不据它覆盖模型
	// （见 nodes/override.go NodeReflectOverride），派生口径保留是为了面板不回显空值。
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
//
// 压缩节点的出厂口径（templates_test.go 逐条守）：凡回环会把工具/内核/对话产出累积进会话历史的
// 模板，在「回喂口的线性段」上挂一个 compact 节点——即刚产出大块内容、下游还要再走回环的那段边，
// 一律不改 branch 规则的目标节点（分流规则锚在真正干活的节点上才读得懂）。
// 单步生成（simple）没有回环，也就没有可压的历史，不挂。
func SeedTemplateGraph(nodes LoopNodeDao, edges LoopEdgeDao, workerID, loopType string, wc WorkerConfig) error {
	switch NormalizeLoopType(loopType) {
	case LoopTypeSimple:
		return seedSimple(nodes, edges, workerID, wc)
	case LoopTypeReflection:
		return seedReflection(nodes, edges, workerID, wc)
	case LoopTypePlanExec:
		return seedPlanExec(nodes, edges, workerID, wc)
	case LoopTypeReact:
		return seedReact(nodes, edges, workerID, wc)
	case LoopTypePeer:
		return seedPeerDebate(nodes, edges, workerID, wc)
	case LoopTypeCodeAct:
		return seedCodeAct(nodes, edges, workerID, wc)
	case LoopTypeE2ETest:
		return seedE2ETest(nodes, edges, workerID, wc)
	case LoopTypeRouter:
		return seedIntentRouter(nodes, edges, workerID, wc)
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

// newCompactNode 出厂画布上的「上下文压缩」节点。
//
// 出厂只带 mode=auto、十个压缩参数一律留空：留空即「继承全局」，填 0 会被后端理解成
// 「把这道护栏关掉」（contextTokenBudget=0 是压缩总开关）。因此模板里绝不能图省事写 0。
// 节点摆在回喂口的意义是「显式、可挪、可就地调参的压缩点 + 轨迹里看得见水位」，
// 而不是新增一道全局本来没有的护栏——模型节点每轮调用前本来就有同判据的自动压缩。
func newCompactNode(workerID string, order int) *LoopNode {
	n := newLoopNode(workerID, LoopNodeCompact, "上下文压缩", order)
	n.WorkConfigJSON = `{"mode":"auto"}`
	return n
}

// standard：start→model→branch{有工具调用?→tools / 否则→end}→tools→压缩→model（回环）。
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
	// 回喂口：工具结果刚进历史，这里先看水位、该压就压，再交给下一轮思考。
	cp := newCompactNode(workerID, 5)
	if err := create(nodes, cp); err != nil {
		return err
	}
	end := &LoopNode{WorkerID: workerID, Type: LoopNodeEnd, OrderNo: 6, TaskDesc: "结束", CreatedAt: now, UpdatedAt: now}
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
		{WorkerID: workerID, FromNode: tools.ID, ToNode: cp.ID, Seq: 1},
		{WorkerID: workerID, FromNode: cp.ID, ToNode: model.ID, Seq: 1},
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

// reflection：start→model→judge→branch{有工具调用→tools→压缩→model / 无调用且pass→end / 无调用且fail→model 回环}。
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
	// 回喂口：与 standard 同款，工具结果先压历史再回模型（judge 与思考轮的产出也都记在历史里）。
	cp := newCompactNode(workerID, 6)
	end := newLoopNode(workerID, LoopNodeEnd, "结束", 7)
	if err := creates(nodes, cp, end); err != nil {
		return err
	}

	// 规则按「目标出边」求值（engine.go filterBranchEdges：遍历出边 × 指向该边的规则，首条命中即走）：
	//   有工具调用恒先走 tools（调用优先执行，不因 fail 蒸发——曾经的 30+ 轮空转根因）；
	//   通过走 end；不通过且反思未满 3 轮走 model 重做（judge 节点会把失败归因 Inject 进这一轮提示词）；
	//   不通过但已达 3 轮 → 走 end 交出当前最好结果（Reflexion 的收敛兜底，不再烧穿调用上限）。
	if err := setCond(nodes, branch, end.ID,
		map[string]any{"type": "toolcalls", "when": "any", "to": tools.ID},
		map[string]any{"type": "judge", "verdict": "pass", "to": end.ID},
		map[string]any{"type": "count", "of": "attempts", "node": judge.ID, "verdict": "fail", "op": "lt", "max": maxReflectionRounds, "to": model.ID},
		map[string]any{"type": "judge", "verdict": "fail", "to": end.ID},
	); err != nil {
		return err
	}

	for _, e := range []*LoopEdge{
		{WorkerID: workerID, FromNode: start.ID, ToNode: model.ID, Seq: 1},
		{WorkerID: workerID, FromNode: model.ID, ToNode: judge.ID, Seq: 1},
		{WorkerID: workerID, FromNode: judge.ID, ToNode: branch.ID, Seq: 1},
		// 出边 seq 即求值顺序：tools(1) → model(2，未达反思上限的重做回环) → end(3，通过或收敛)。
		// model 必须排在 end 之前，否则「fail 且还有反思余量」会先被 fail→end 规则吃掉。
		{WorkerID: workerID, FromNode: branch.ID, ToNode: tools.ID, Seq: 1},
		{WorkerID: workerID, FromNode: branch.ID, ToNode: model.ID, Seq: 2},
		{WorkerID: workerID, FromNode: branch.ID, ToNode: end.ID, Seq: 3},
		{WorkerID: workerID, FromNode: tools.ID, ToNode: cp.ID, Seq: 1},
		{WorkerID: workerID, FromNode: cp.ID, ToNode: model.ID, Seq: 1},
	} {
		if _, err := edges.Create(e); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------- seeds 通用小工具
//
// 各模板此前把「建节点 + 塞 worker 配置 + 连边 + 写分支条件」抄了五遍，新增三个模板再抄五遍
// 只会让 diffs 淹没结构差异。这里收拢成 5 个小助手，seeds 函数只留下真正的拓扑。

// tplEdge 模板连线：seq 决定同一起点多条出边的求值顺序（引擎按 seq 升序取首条命中边）。
type tplEdge struct {
	from, to *LoopNode
	seq      int
}

// chain 把一串节点连成线性路径（每条边 seq=1）。
func chain(ns ...*LoopNode) []tplEdge {
	out := make([]tplEdge, 0, len(ns))
	for i := 1; i < len(ns); i++ {
		out = append(out, tplEdge{from: ns[i-1], to: ns[i], seq: 1})
	}
	return out
}

// create 建单个节点。
func create(nodes LoopNodeDao, n *LoopNode) error {
	_, err := nodes.Create(n)
	return err
}

// creates 按序建多个节点（任一失败即返回）。
func creates(nodes LoopNodeDao, ns ...*LoopNode) error {
	for _, n := range ns {
		if err := create(nodes, n); err != nil {
			return err
		}
	}
	return nil
}

// link 批量建边。
func link(edges LoopEdgeDao, workerID string, es ...tplEdge) error {
	for _, e := range es {
		if _, err := edges.Create(&LoopEdge{WorkerID: workerID, FromNode: e.from.ID, ToNode: e.to.ID, Seq: e.seq}); err != nil {
			return err
		}
	}
	return nil
}

// setCond 写入分支节点的规则与 default 并落库。
// 规则按「目标出边」分组求值（同一目标多条规则任一命中即算该边命中），所以这里只需保证
// 每条出边至少有一条规则指向它，边的先后由 tplEdge.seq 控制。
func setCond(nodes LoopNodeDao, n *LoopNode, def string, rules ...map[string]any) error {
	b, err := json.Marshal(map[string]any{"rules": rules, "default": def})
	if err != nil {
		return err
	}
	n.BranchCondJSON = string(b)
	if _, err := nodes.Update(n); err != nil {
		return err
	}
	return nil
}

// maxReflectionRounds 自审回环（Reflexion）的反思重做上限：judge 连续给出 fail 达到该轮数后
// 直接交出当前最好结果走 end，不再回 model。
//
// 曾经的缺陷：fail→model 是无上限回环，判定节点又始终挑不出可改的毛病时，画布会一路烧到
// 全局调用上限（默认 20000 次）才停。文档 §3 的工程要点正是「反思轮数 1~3 轮，边际收益递减」。
const maxReflectionRounds = 3

// plan-execute（架构 2 Plan-and-Execute）：
// start→plan(规划/结账/取步)→b{ 有待办→exec→(tools↔exec)→压缩→回 plan ；队列跑完→final 汇总 }→end。
//
// 与旧版的关键差别（旧版是 model(规划自由文本)→branch(always→tools)→…）：
//   - 进度改由 plan 节点持有的「步骤队列 + 游标」承担，branch 按 steps 规则选边，
//     不再靠模型自己记住做到第几步；
//   - 每完成一步回到 plan 结账（把上游产出记为该步结果），再取下一步；
//   - 规划产出通过 PendingInject 真正投递给执行 model（旧版规划文本根本到不了下游 model，
//     因为 model 节点只在首轮注入 task，见 nodes/model.go）。
func seedPlanExec(nodes LoopNodeDao, edges LoopEdgeDao, workerID string, wc WorkerConfig) error {
	start := newLoopNode(workerID, LoopNodeStart, "开始", 1)
	if err := create(nodes, start); err != nil {
		return err
	}
	plan := newLoopNode(workerID, LoopNodePlan, "规划", 2)
	plan.WorkConfigJSON = `{"mode":"","maxSteps":8}`
	wc.Apply(plan)
	if err := create(nodes, plan); err != nil {
		return err
	}
	b := newLoopNode(workerID, LoopNodeBranch, "步骤分流", 3)
	if err := create(nodes, b); err != nil {
		return err
	}
	exec := newLoopNode(workerID, LoopNodeModel, "执行当前步骤", 4)
	exec.WorkRole = "执行者"
	exec.WorkSystemPrompt = "只做「当前这一步」，不要顺手把后面的步骤也做了。产出要点明确、可被下一步直接引用。"
	wc.Apply(exec)
	if err := create(nodes, exec); err != nil {
		return err
	}
	tools := newLoopNode(workerID, LoopNodeTools, "执行工具", 5)
	wc.Apply(tools)
	if err := create(nodes, tools); err != nil {
		return err
	}
	// 步骤边界：每完成一步、结账回 plan 之前先压一次历史（8 步跑下来累积的就是这里长的）。
	cp := newCompactNode(workerID, 6)
	final := newLoopNode(workerID, LoopNodeModel, "汇总输出", 7)
	final.WorkRole = "汇总者"
	final.WorkSystemPrompt = "各步骤已完成。请把它们的产出整合成面向用户的最终回复，不要复述步骤清单本身。"
	wc.Apply(final)
	end := newLoopNode(workerID, LoopNodeEnd, "结束", 8)
	if err := creates(nodes, cp, final, end); err != nil {
		return err
	}

	if err := setCond(nodes, b, final.ID,
		map[string]any{"type": "steps", "when": "pending", "to": exec.ID},
		map[string]any{"type": "steps", "when": "done", "to": final.ID},
	); err != nil {
		return err
	}

	// plan→b 而非 plan→final：进度分流由 branch 的 steps 规则承担（见 setCond）。
	return link(edges, workerID, append([]tplEdge{
		{plan, b, 1},
		{b, exec, 1},
		{b, final, 2},
		{exec, tools, 1}, // 有工具调用 → 执行工具（引擎在无调用时自动跳过 tools 类目标）
		{tools, exec, 1}, // 工具回喂后继续本步
		{exec, cp, 2},    // 本步完成（无调用）→ 先压历史
		{cp, plan, 1},    // 再回 plan 结账并取下一步
		{final, end, 1},
	}, chain(start, plan)...)...)
}

// react（架构 1 ReAct）：standard 的全部结构，在「工具结果 → 模型」这条观察回路上插两个节点：
// summarize 把工具的大段返回先压成要点再入上下文（上游产出不长时零成本透传），
// compact 再压「已经累积下来的整份历史」——两者压的是不同的通道，缺一个都会留一类膨胀。
func seedReact(nodes LoopNodeDao, edges LoopEdgeDao, workerID string, wc WorkerConfig) error {
	start := newLoopNode(workerID, LoopNodeStart, "开始", 1)
	model := newLoopNode(workerID, LoopNodeModel, "思考", 2)
	b := newLoopNode(workerID, LoopNodeBranch, "是否调用工具", 3)
	tools := newLoopNode(workerID, LoopNodeTools, "行动（执行工具）", 4)
	obs := newLoopNode(workerID, LoopNodeSummarize, "观察摘要", 5)
	obs.WorkConfigJSON = `{"mode":"once","maxChars":800,"focus":"只保留下一步决策需要的事实、数字、路径与错误信息"}`
	cp := newCompactNode(workerID, 6)
	end := newLoopNode(workerID, LoopNodeEnd, "结束", 7)
	for _, n := range []*LoopNode{model, b, tools, obs} {
		wc.Apply(n)
	}
	if err := creates(nodes, start, model, b, tools, obs, cp, end); err != nil {
		return err
	}
	if err := setCond(nodes, b, end.ID,
		map[string]any{"type": "toolcalls", "when": "any", "to": tools.ID},
		map[string]any{"type": "toolcalls", "when": "none", "to": end.ID},
	); err != nil {
		return err
	}
	// chain 里已有 b→tools(seq 1)，这里只补「不调工具 → 结束」(seq 2)。
	return link(edges, workerID, append([]tplEdge{
		{b, end, 2},
	}, chain(start, model, b, tools, obs, cp, model)...)...)
	// 注：chain 末段 cp→model 即「观察回喂思考」的 ReAct 主回环。
}

// peer-debate（架构 6 Peer Multi-Agent）：start→提案者→批评者→共识判定→压缩→b{
// 连续两轮无异议→end / 讨论未超 8 轮→回提案者下一轮 / 否则→end }。
//
// 三个易失效点分别由三处兜住（见 docs/8种ai agent架构.md §6）：
//   - 「互相点赞」→ 两个 model 节点各带 speaker，轮转说明由 DialogState 注入，批评者被明确要求挑错；
//   - 「终止条件难定义」→ judge 给结构化 pass/fail，连续 2 次通过才算共识，而非模型自述「我同意」；
//   - 「上下文被讨论历史撑满」→ 压缩节点在每轮收尾处压整份对话记录 + count 规则限轮 + 全局调用上限兜底。
func seedPeerDebate(nodes LoopNodeDao, edges LoopEdgeDao, workerID string, wc WorkerConfig) error {
	start := newLoopNode(workerID, LoopNodeStart, "开始", 1)
	proposer := newLoopNode(workerID, LoopNodeModel, "提案者", 2)
	proposer.WorkRole = "提案者"
	proposer.WorkSystemPrompt = "针对议题给出（或修订）方案。上一轮若有批评意见，必须逐条回应：采纳的改到位，不采纳的说清理由。"
	proposer.WorkConfigJSON = `{"speaker":"提案者"}`
	critic := newLoopNode(workerID, LoopNodeModel, "批评者", 3)
	critic.WorkRole = "批评者"
	critic.WorkSystemPrompt = "以挑错为职责：找出方案中会导致失败的具体缺陷（边界、并发、数据一致性、遗漏的需求）。" +
		"不要客套附和，也不要重复对方已说过的话；确实无实质缺陷可指时，明确说「无异议」。"
	critic.WorkConfigJSON = `{"speaker":"批评者"}`
	consensus := newLoopNode(workerID, LoopNodeJudge, "共识判定", 4)
	consensus.WorkSystemPrompt = "判断上一份批评意见里是否还存在「实质缺陷」：有缺陷则 pass=false 并在 issues 里列出待办；" +
		"批评者明确表示无异议、或只剩措辞类小问题时 pass=true。"
	b := newLoopNode(workerID, LoopNodeBranch, "收敛判定", 6)
	cp := newCompactNode(workerID, 5)
	end := newLoopNode(workerID, LoopNodeEnd, "结束", 7)
	for _, n := range []*LoopNode{proposer, critic, consensus, b} {
		wc.Apply(n)
	}
	if err := creates(nodes, start, proposer, critic, consensus, cp, b, end); err != nil {
		return err
	}
	// 出边 seq：end(1) 先判共识/超限，未命中才回提案者（2）。
	if err := setCond(nodes, b, end.ID,
		map[string]any{"type": "count", "of": "streak", "node": consensus.ID, "op": "ge", "max": 2, "to": end.ID},
		map[string]any{"type": "count", "of": "turns", "op": "lt", "max": 8, "to": proposer.ID},
	); err != nil {
		return err
	}
	return link(edges, workerID, append([]tplEdge{
		{b, end, 1},
		{b, proposer, 2},
	}, chain(start, proposer, critic, consensus, cp, b)...)...)
}

// codeActCoderPrompt CodeAct「写代码」节点的默认提示词（codeact 与 intent-router 共用一份）。
//
// 必须显式声明「内核只认 js/python」并给出「交付物不是可运行程序时怎么办」：曾因只说
// 「用 ```js 或 ```python 围栏」，用户要「用 html 画 K 线图」时模型直接给整页 HTML，
// repl 节点挑不出内核 → skipped → 画布静默退化成一次纯生成（代码没跑、也没落盘）。
const codeActCoderPrompt = "把要完成的事写成一段可执行代码，用 ```js 或 ```python 围栏包起来，" +
	"代码自包含（自己准备所需数据），并把关键结果 print 出来。" +
	"若上一轮执行报了异常，针对异常修复后再给完整代码（不要只给补丁片段）。" +
	"注意：内核只能运行 JavaScript 与 Python。若本任务的交付物本身不是可运行程序" +
	"（HTML 页面、文案、配置、SQL 等），就直接给出交付物并说明无需执行，不要把它塞进围栏假装可跑。"

// codeact（架构 8 CodeAct）：start→model(写代码)→repl(常驻内核执行)→压缩→b{
// 异常且未超 3 次→回 model 修复 / 通过或超限→end }。
//
// 与标准循环的区别：动作空间从「逐个 JSON 工具调用」换成「一段可编程代码」，且内核跨轮存活，
// 中间变量与已加载数据留在进程里、只有摘要进上下文。repl 节点自身不调模型（0 次调用）。
// 模型节点关掉工具，避免它退回「调工具」的老路（关掉后 tool_calls 也不会被丢弃：无 tools 节点）。
// 压缩节点吃的是「每轮整段代码 + 内核 stdout」——这两样叠三轮就是本画布的历史增量来源。
func seedCodeAct(nodes LoopNodeDao, edges LoopEdgeDao, workerID string, wc WorkerConfig) error {
	start := newLoopNode(workerID, LoopNodeStart, "开始", 1)
	coder := newLoopNode(workerID, LoopNodeModel, "写代码", 2)
	coder.WorkRole = "代码作者"
	coder.WorkSystemPrompt = codeActCoderPrompt
	coder.WorkConfigJSON = `{"tools":{"enabled":false}}`
	repl := newLoopNode(workerID, LoopNodeRepl, "内核执行", 3)
	repl.WorkConfigJSON = `{"kernel":"node","timeoutMs":30000}`
	cp := newCompactNode(workerID, 4)
	b := newLoopNode(workerID, LoopNodeBranch, "执行结果分流", 5)
	end := newLoopNode(workerID, LoopNodeEnd, "结束", 6)
	for _, n := range []*LoopNode{coder, repl, b} {
		wc.Apply(n)
	}
	if err := creates(nodes, start, coder, repl, cp, b, end); err != nil {
		return err
	}
	if err := setCond(nodes, b, end.ID,
		map[string]any{"type": "count", "of": "attempts", "node": repl.ID, "verdict": "fail", "op": "lt", "max": 3, "to": coder.ID},
		map[string]any{"type": "judge", "verdict": "fail", "to": end.ID},
	); err != nil {
		return err
	}
	return link(edges, workerID, append([]tplEdge{
		{b, coder, 1},
		{b, end, 2},
	}, chain(start, coder, repl, cp, b)...)...)
}

// intentRouterLabels 意图路由模板的候选意图（分类域 = 路由域，见 nodes/intent.go）。
const (
	IntentAsk  = "问答"
	IntentTask = "任务"
	IntentCode = "代码"
)

// intent-router（架构 4 Router）：start→intent{问答→直答 / 任务→工具循环（回喂前先压缩）/ 代码→内核执行}→end。
//
// 与其余模板的区别：这里分流的不是「同一条链上的下一步」，而是**整条 agent 架构**——
// 一次意图分类决定本次任务走单步生成、ReAct 工具循环还是 CodeAct，避免「用重型画布跑轻任务」。
//
// 三条出口的设计约束（都是踩过的坑）：
//   - default 必须指向「直答」而不是 end：未识别意图时 end 拿不到任何模型产出，
//     聊天区会直接回显 start 节点的上下文预览；直答至少交出可用答案。
//   - 直答与写代码两个 model 节点都要关工具：前者要的是「一次成型」，
//     后者关工具是 CodeAct 的本职（不关就退回逐个工具调用，内核永远拿不到代码）。
//   - 代码支路的 repl 若因产物不是 js/python 而 skipped，branch 的两条规则都不吃 →
//     落 default=end 正常收尾（这正是 repl skip 不判 fail 的意义）。
func seedIntentRouter(nodes LoopNodeDao, edges LoopEdgeDao, workerID string, wc WorkerConfig) error {
	start := newLoopNode(workerID, LoopNodeStart, "开始", 1)
	rt := newLoopNode(workerID, LoopNodeIntent, "意图识别", 2)
	rt.WorkSystemPrompt = "先问「光靠一段文字能不能把东西交付完」，再问「交付物是什么形态」，不要按话题或语气分类：" +
		"「问答」= 不产出文件、不改动任何东西，一段文字就交付完了（解释/翻译/总结/咨询）；" +
		"「任务」= 需要写文件、改工作区、读已有文件或查外部信息才能交付，" +
		"一切要落成页面或前端产物的（HTML/CSS/JS 页面、组件、配置文件）都算；" +
		"「代码」= 交付物本身就是一段能用 js/python 直接跑并算出结果的计算、数据处理或算法验证，不要求落盘成页面。" +
		"判据是「要不要动工作区」，不是「模型会不会写」：能凭知识写出 HTML 也仍属于「任务」。"

	ask := newLoopNode(workerID, LoopNodeModel, "直接回答", 3)
	ask.WorkRole = "问答助手"
	ask.WorkSystemPrompt = "直接、完整地回答用户的问题，不要请求工具，也不要输出待执行的中途步骤。"
	ask.WorkConfigJSON = `{"tools":{"enabled":false}}`

	task := newLoopNode(workerID, LoopNodeModel, "任务处理", 4)
	task.WorkRole = "任务执行者"
	task.WorkSystemPrompt = "为完成任务按需调用工具，拿到结果后再给最终答复；无需工具时直接答复。"
	tb := newLoopNode(workerID, LoopNodeBranch, "是否调用工具", 5)
	tools := newLoopNode(workerID, LoopNodeTools, "执行工具", 6)
	// 任务支路是三条出口里唯一无界的一条（工具回环轮数不由本画布封顶），压缩只挂在这里；
	// 问答支路单次生成没有历史可压，代码支路已被「异常回炉 ≤3 次」的 count 规则收口。
	cp := newCompactNode(workerID, 7)

	coder := newLoopNode(workerID, LoopNodeModel, "写代码", 8)
	coder.WorkRole = "代码作者"
	coder.WorkSystemPrompt = codeActCoderPrompt
	coder.WorkConfigJSON = `{"tools":{"enabled":false}}`
	repl := newLoopNode(workerID, LoopNodeRepl, "内核执行", 9)
	repl.WorkConfigJSON = `{"kernel":"node","timeoutMs":30000}`
	cb := newLoopNode(workerID, LoopNodeBranch, "执行结果分流", 10)

	end := newLoopNode(workerID, LoopNodeEnd, "结束", 11)
	for _, n := range []*LoopNode{rt, ask, task, tb, tools, coder, repl, cb} {
		wc.Apply(n)
	}
	if err := creates(nodes, start, rt, ask, task, tb, tools, cp, coder, repl, cb, end); err != nil {
		return err
	}
	// 分流节点：三条意图各走一条流程，未识别走「直接回答」（见函数头注释）。
	if err := setCond(nodes, rt, ask.ID,
		map[string]any{"type": "intent", "is": IntentAsk, "to": ask.ID},
		map[string]any{"type": "intent", "is": IntentTask, "to": task.ID},
		map[string]any{"type": "intent", "is": IntentCode, "to": coder.ID},
	); err != nil {
		return err
	}
	// 工具支路：有调用先执行、执行完回模型；无调用收尾。
	if err := setCond(nodes, tb, end.ID,
		map[string]any{"type": "toolcalls", "when": "any", "to": tools.ID},
		map[string]any{"type": "toolcalls", "when": "none", "to": end.ID},
	); err != nil {
		return err
	}
	// 代码支路：与 codeact 模板同款——异常且未超 3 次回炉修复，否则结束。
	if err := setCond(nodes, cb, end.ID,
		map[string]any{"type": "count", "of": "attempts", "node": repl.ID, "verdict": "fail", "op": "lt", "max": 3, "to": coder.ID},
		map[string]any{"type": "judge", "verdict": "fail", "to": end.ID},
	); err != nil {
		return err
	}
	es := []tplEdge{
		{rt, ask, 1}, {rt, task, 2}, {rt, coder, 3},
		{task, tb, 1},
		{tb, tools, 1}, {tb, end, 2},
		{tools, cp, 1}, {cp, task, 1},
		{cb, coder, 1}, {cb, end, 2},
	}
	es = append(es, chain(start, rt)...)
	es = append(es, chain(ask, end)...)
	es = append(es, chain(coder, repl, cb)...)
	return link(edges, workerID, es...)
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

// e2e-test：start→model→branch{有工具?→tools(执行工具)→压缩→回环 model / 无工具?→e2e}→
// e2e(测试)→branch2{要来的工具调用?→tools 落盘 spec / e2e:fail?→model 修复重测 / e2e:pass|skip?→end}。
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
//
// 零产物不再静默跳过（2026-09-22）：A 闸门首次命中置 fail（走 fail 边回 model 补实现，并注入
// 「请先写文件再来测」的归因），第二次起才 skip。原行为下「模型一轮没写文件」会被零成本 skip
// 吞掉，画布照样报完成——用户看到的就是「既没有工具执行、也没写 e2e 代码」。回炉配额=1 次，
// 纯问答任务（hello）最多多走一次模型生成就结束，不会滚进实现回环。
//
// 节点内循环拆掉（2026-09-22 同日，branch2 多一条 toolcalls 边）：e2e 节点向模型要「写 spec」的
// 工具调用后，**交给画布上的 [执行工具] 节点执行**，不在自己内部起 eval 会话跑 ModelStep+ToolStep。
// 内部执行的那部分是监控盲区——不落 node_run、不发实时轨迹帧、不计入调用次数（会话监听器传的是
// NOOP），所以「E2E 节点到底做了什么」在轨迹里根本看不见。摊开之后：spec 由谁写、写了哪个文件、
// 耗时多少，都是一个独立的 [执行工具] 节点。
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
	cp := newCompactNode(workerID, 5)
	if err := create(nodes, cp); err != nil {
		return err
	}
	e2e := &LoopNode{WorkerID: workerID, Type: LoopNodeE2E, OrderNo: 6, TaskDesc: "E2E测试", CreatedAt: now, UpdatedAt: now}
	e2e.WorkRole = "E2E测试专家"
	e2e.WorkSystemPrompt = "你是一个浏览器自动化 E2E 测试专家。你只做两件事：判断本次任务是否真有可被浏览器验证的产物，以及产出一份确定性的 spec 脚本（用 write_file 落到指定路径）与必要的修复动作。你不亲自操作浏览器：你的工具调用会交给画布上的 [执行工具] 节点真实执行，测试再由运行器跑那份 spec，通过与否只按断言结果判定，不要自述「已测试通过」。测试迭代有上限，请高效收敛：每轮尽量合并多个动作。"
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
	branch2 := &LoopNode{WorkerID: workerID, Type: LoopNodeBranch, OrderNo: 7, TaskDesc: "测试收敛", CreatedAt: now, UpdatedAt: now}
	wc.Apply(branch2)
	if _, err := nodes.Create(branch2); err != nil {
		return err
	}
	end := &LoopNode{WorkerID: workerID, Type: LoopNodeEnd, OrderNo: 8, TaskDesc: "结束", CreatedAt: now, UpdatedAt: now}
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

	// 第二个 branch（测试收敛）：规则与出边成对，**选边依据是出边 seq**（见下面 edges 的 Seq）——
	//   ① toolcalls:any → [执行工具]：E2E 节点向模型要来的「写 spec」工具调用**必须交给画布上的
	//      工具节点执行**（它自己不执行工具）。旧实现在 e2e 节点内起独立 eval 会话、内部
	//      ModelStep+ToolStep，写盘与修复不落 node_run、不发实时轨迹帧（监听器还是 NOOP），
	//      用户看到的「E2E 什么都没干」正是这么来的。摊成 [执行工具] 节点后每一步都可见。
	//      ask 那一轮 ① 与 ② 同时命中，靠 tools 边的 seq 更低才先走它；规则写在最前，
	//      为的是让画布上的呈现顺序与真实走法一致。
	//   ② e2e:fail → 回 model 修复：测试挂在哪、本轮为何没产物，都由 e2e 节点经 Reflexion 通道
	//      注入下一次模型生成；回 model 而不是回 e2e，是因为握着主会话与全量工具的才是生成方，
	//      e2e 自环里没人去写文件，fail 只会原地撞满迭代上限。
	//   ③ pass / skip → 结束工作。
	// default 指向 end：若 e2e 结果缺失（异常）则保守结束，避免画布卡死。
	branch2Cond := map[string]any{
		"rules": []any{
			map[string]any{"type": "toolcalls", "when": "any", "to": tools.ID},
			map[string]any{"type": "e2e", "verdict": "fail", "to": model.ID},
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
		{WorkerID: workerID, FromNode: branch.ID, ToNode: e2e.ID, Seq: 2},   // 无工具 → 进 e2e（主链，seq 最高）
		{WorkerID: workerID, FromNode: branch.ID, ToNode: tools.ID, Seq: 1}, // 有工具 → 执行工具（旁路回环）
		{WorkerID: workerID, FromNode: tools.ID, ToNode: cp.ID, Seq: 1},     // 工具执行后先压历史
		{WorkerID: workerID, FromNode: cp.ID, ToNode: model.ID, Seq: 1},     // 再回 model 继续构建
		{WorkerID: workerID, FromNode: e2e.ID, ToNode: branch2.ID, Seq: 1},
		// branch2 出边 seq 即求值顺序：tools(1，交回 e2e 要来的写 spec 工具调用) →
		// model(2，测挂 / 零产物回炉补实现) → end(3，测通或跳过，主链 seq 最高)。
		// tools 必须排在 model 之前：spec 没落地时先把调用交给它，否则 e2e:fail 先命中，
		// 「去写 spec」会被误路由成「重答问题」。
		{WorkerID: workerID, FromNode: branch2.ID, ToNode: tools.ID, Seq: 1},  // 交工具落盘 spec（回边）
		{WorkerID: workerID, FromNode: branch2.ID, ToNode: model.ID, Seq: 2},  // 测挂/没产物 → 回 model 修复重测（回边）
		{WorkerID: workerID, FromNode: branch2.ID, ToNode: end.ID, Seq: 3},    // 测通/跳过 → 结束（主链，seq 最高）
	} {
		if _, err := edges.Create(e); err != nil {
			return err
		}
	}
	return nil
}
