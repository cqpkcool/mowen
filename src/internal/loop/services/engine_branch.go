package services

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopnodes "github.com/mowen/mowen-go/src/internal/loop/nodes"
)

// branchRule 单条分支路由规则（解析自 node.BranchCondJSON.rules）。
//
// 类型与语义：
//   - always：无条件命中（兜底出口，如「无工具调用则结束」）。
//   - toolcalls：按上一 model 节点产出的工具调用数量判断（控制「模型↔工具」回环）。
//     when=any(默认) 表示有工具调用即命中；when=none 表示无工具调用才命中。
//   - judge：按最近一次判定结果（judge/validate 节点产出）的 verdict(pass/fail) 命中。
//   - score：按判定分数 >= min 命中。
//   - output：按上一节点输出包含某子串命中。
//   - intent：按意图分流节点（intent）最近一次分类标签命中（is=标签，忽略大小写）。
//   - steps：按 plan 节点的步骤队列进度选边（架构 2 Plan-and-Execute）。when=pending(默认) 仍有待办，
//     done 队列已跑完；min 可要求「至少还剩 N 步」。
//   - count：按运行期计数限轮（见 countRuleTarget）。of=exec 某节点已执行次数（node 省略时取本分支节点），
//     attempts 某判定节点累计失败次数，streak 某判定节点连续通过次数（Peer 共识），turns 多角色讨论轮数。
//     op=lt(默认)/le/gt/ge/eq 与 max（省略时取 min）比较。
type branchRule struct {
	To       string `json:"to"`
	Type     string `json:"type"`
	When     string `json:"when"`
	Min      int    `json:"min"`
	Verdict  string `json:"verdict"`
	Contains string `json:"contains"`
	Is       string `json:"is"`
	// Of/Op/Node/Max 供 count 规则使用。
	Of   string `json:"of,omitempty"`
	Op   string `json:"op,omitempty"`
	Node string `json:"node,omitempty"`
	Max  int    `json:"max,omitempty"`
}

// branchCondJSON branch 节点的条件配置（BranchCondJSON 列）。
type branchCondJSON struct {
	Rules   []branchRule `json:"rules"`
	Default string       `json:"default"`
}

// parseBranchCond 解析 branch 节点的条件配置。解析失败返回零值（无规则）。
func parseBranchCond(raw string) branchCondJSON {
	var c branchCondJSON
	if raw == "" {
		return c
	}
	_ = json.Unmarshal([]byte(raw), &c)
	return c
}

// filterBranchEdges 按 branch_cond_json 的规则，筛选命中的出边（按顺序首条命中）。
// env 为本节点执行完一刻的运行态快照（判定 / 上游输出 / 工具调用数 / 计划进度 / 计数）。
func filterBranchEdges(node *loopdao.LoopNode, outs []*loopdao.LoopEdge, env *ruleEnv) []*loopdao.LoopEdge {
	rules := parseBranchCond(node.BranchCondJSON).Rules
	if len(rules) == 0 {
		return outs // 无规则：全部放行
	}
	var hit []*loopdao.LoopEdge
	for _, ed := range outs {
		for i := range rules {
			if rules[i].To != ed.ToNode {
				continue
			}
			// 命中规则（多条规则指向同一目标时，任一命中即视为该出边命中）。
			if matchRule(&rules[i], env) {
				hit = append(hit, ed)
				break
			}
		}
	}
	return hit
}

// defaultEdge 取 branch 节点的 default 指向的出边（无则返回 nil）。
func defaultEdge(node *loopdao.LoopNode, outs []*loopdao.LoopEdge) *loopdao.LoopEdge {
	def := parseBranchCond(node.BranchCondJSON).Default
	if def == "" {
		return nil
	}
	for _, ed := range outs {
		if ed.ToNode == def {
			return ed
		}
	}
	return nil
}

// matchRule 单条分支规则是否命中。env 为运行态快照；对 nil 字段一律按「不命中」处理。
func matchRule(r *branchRule, env *ruleEnv) bool {
	if r == nil {
		return false
	}
	if env == nil {
		env = newRuleEnv(nil, "", 0)
	}
	switch r.Type {
	case "always":
		return true
	case "judge":
		return verdictHit(env.judge, r.Verdict)
	case "score":
		if env.judge == nil {
			return false
		}
		return env.judge.Score >= r.Min
	case "output":
		if r.Contains == "" {
			return true
		}
		return strings.Contains(strings.ToLower(env.output), strings.ToLower(r.Contains))
	case "toolcalls":
		// 按上一 model 节点产出的工具调用数量判断（控制「模型↔工具」回环）。
		switch r.When {
		case "none":
			return env.toolCalls == 0
		case "any", "":
			if r.Min > 0 {
				return env.toolCalls >= r.Min
			}
			return env.toolCalls > 0
		}
		if r.Min > 0 {
			return env.toolCalls >= r.Min
		}
		return env.toolCalls > 0
	case "e2e":
		// 按 E2E 测试节点的判定结果路由（pass → 通过 / fail → 回 model 修复 / skip → 不适用）。
		// E2EExecutor 执行后把 Judgment 写入 lastJudge，此处与 judge 规则语义一致。
		// skip 态：本次评估根本不适用（如非前端/JS 项目），由 normalizeJudgment 强制 Pass=true，
		// 默认模板（仅配 pass/fail）下会命中 pass→end 自动结束；用户也可显式配 verdict=skip 单独路由。
		return verdictHit(env.judge, r.Verdict)
	case "intent":
		// 按意图分流节点的分类标签路由（IntentExecutor 把结果写入 lastJudge.Intent）。
		// 未识别（标签为空）时规则不命中 → 引擎走 default/首条边兜底。
		if env.judge == nil || r.Is == "" {
			return false
		}
		return strings.EqualFold(strings.TrimSpace(env.judge.Intent), strings.TrimSpace(r.Is))
	case "steps":
		// 按 plan 节点的步骤队列进度选边：pending=还有待办（回炉做下一步），done=队列跑完（收尾）。
		// 无计划（未配 plan 节点，或 plan 未产出步骤）时 remaining=0 → 只命中 done，
		// 于是画布不会因为「没规划」而卡在等待下一步的边上。
		rem := env.plan.Remaining()
		switch r.When {
		case "done":
			return rem == 0
		case "pending", "":
			if r.Min > 0 {
				return rem >= r.Min
			}
			return rem > 0
		}
		return false
	case "count":
		// 限轮规则常与判定结论复合使用（「失败且还没到 3 轮 → 回炉」），故 verdict 可选前置门。
		if r.Verdict != "" && !verdictHit(env.judge, r.Verdict) {
			return false
		}
		got, want := countRuleTarget(r, env), r.Max
		if want == 0 {
			want = r.Min
		}
		op := r.Op
		if op == "" {
			op = "lt"
		}
		switch op {
		case "lt":
			return got < want
		case "le":
			return got <= want
		case "gt":
			return got > want
		case "ge":
			return got >= want
		case "eq":
			return got == want
		}
		return false
	default:
		return false
	}
}

// verdictHit 判定结论是否满足 verdict（pass/fail/skip，与 judge、e2e 规则同语义）。
func verdictHit(j *loopnodes.Judgment, verdict string) bool {
	if j == nil {
		return false
	}
	switch verdict {
	case "pass":
		return j.Pass
	case "fail":
		return !j.Pass
	case "skip":
		return j.Skipped
	}
	return false
}

// countRuleTarget 取 count 规则的左值（按 of 选择计数来源）。
//
// of=exec 默认目标为本分支节点自身——「这条判断被走过几次」正是限轮想要的语义；
// of=attempts/streak 目标是判定节点，node 省略时汇总所有判定节点的失败数（streak 取本分支
// 无法汇总，必须显式配 node）。
func countRuleTarget(r *branchRule, env *ruleEnv) int {
	nodeID := strings.TrimSpace(r.Node)
	switch r.Of {
	case "attempts":
		return env.reflect.TotalAttempts(nodeID)
	case "streak":
		return env.reflect.StreakOf(nodeID)
	case "turns":
		return env.dialog.TurnsOf()
	case "exec", "":
		if nodeID == "" {
			nodeID = env.nodeID
		}
		return env.counts.Of(nodeID)
	}
	return 0
}

// ----------------------------------------------------------- 轨迹事件辅助

// capOutput 截断过长的节点产出，控制 SSE 体积（轨迹展示只需摘要，全文仍以 nodeRun 落库）。
func capOutput(s string) string {
	const capN = 1200
	r := []rune(s)
	if len(r) > capN {
		return string(r[:capN]) + "…"
	}
	return s
}

// nodeDisplayName 节点显示名：优先 taskDesc（节点级独立显示名），缺失回退类型中文标签。
// 对应需求 §6.2：名称读取自节点级独立字段，不依赖 worker config 原定义。
func nodeDisplayName(n *loopdao.LoopNode) string {
	if n == nil {
		return ""
	}
	if d := strings.TrimSpace(n.TaskDesc); d != "" {
		return d
	}
	return loopNodeTypeLabel(n.Type)
}

func loopNodeTypeLabel(t string) string {
	switch t {
	case loopdao.LoopNodeStart:
		return "开始"
	case loopdao.LoopNodeEnd:
		return "结束"
	case loopdao.LoopNodeModel:
		return "模型思考"
	case loopdao.LoopNodeTools:
		return "执行工具"
	case loopdao.LoopNodeJudge:
		return "判定"
	case loopdao.LoopNodeBranch:
		return "条件分支"
	case loopdao.LoopNodeIntent:
		return "意图分流"
	case loopdao.LoopNodeValidate:
		return "校验"
	case loopdao.LoopNodeE2E:
		return "E2E 测试"
	case loopdao.LoopNodePlan:
		return "规划"
	case loopdao.LoopNodeSummarize:
		return "观察摘要"
	case loopdao.LoopNodeCompress:
		return "分层压缩"
	case loopdao.LoopNodeRepl:
		return "代码执行"
	case loopdao.LoopNodeKnowledge:
		return "知识库检索"
	case loopdao.LoopNodeWordTemplate:
		return "Word 样式加载"
	case loopdao.LoopNodeModelConstraint:
		return "模型调用约束"
	case loopdao.LoopNodeTemplateRender:
		return "渲染并导出"
	}
	return t
}

// verdictLabel 判定三态的中文文案（与前端节点执行明细的徽章口径一致：通过 / 不通过 / 不适用）。
//
// 注意 skipped 必须排在 Pass 之前判：normalizeJudgment 会把 skipped 归一成 Pass=true。
func verdictLabel(j *loopnodes.Judgment) string {
	switch {
	case j == nil:
		return "无判定"
	case j.Skipped:
		return "不适用"
	case j.Pass:
		return "通过"
	default:
		return "不通过"
	}
}

// branchDecisionTrace 把一次选边的**全部**依据整理成可展示 JSON，写进分支节点的 responseJson。
//
// 为什么需要它（2026-09-23）：分支节点自身不调用模型，面板此前只透出「命中那一条」的标签与理由，
// 于是两件事在 UI 上回答不了——① 「分支是不是也偷偷调了模型，怎么没有提交信息与模型参数」；
// ② 排在命中项之后的规则（例如零产物轮次的 e2e:skip）到底有没有被求值过。
// 这里按**真实求值顺序**逐条记录：出边 seq 升序 → 该出边在规则数组里的顺序，首条命中即停
// （与 filterBranchEdges 一字不差）。state 取 hit / miss / unreached（同目标已被前面的规则命中，本条没轮到）。
func branchDecisionTrace(node *loopdao.LoopNode, outs []*loopdao.LoopEdge,
	nodeByID map[string]*loopdao.LoopNode, env *ruleEnv, next string) jsonx.Object {
	rules := parseBranchCond(node.BranchCondJSON).Rules
	list := jsonx.NewArray()
	anyHit := false
	for _, ed := range outs {
		hitIdx := -1
		for i := range rules {
			if rules[i].To != ed.ToNode {
				continue
			}
			if matchRule(&rules[i], env) {
				hitIdx = i
				break
			}
		}
		if hitIdx >= 0 {
			anyHit = true
		}
		for i := range rules {
			if rules[i].To != ed.ToNode {
				continue
			}
			state := "miss"
			switch {
			case hitIdx == i:
				state = "hit"
			case hitIdx >= 0:
				state = "unreached"
			}
			list.Add(branchRuleTraceRow(&rules[i], ed.ToNode, nodeByID, state))
		}
	}
	// default 兜底：routeNextNode 只有在**没有任何规则命中**时才会走它，所以有规则命中时它标未命中
	// （哪怕 default 恰好指向同一个目标，也不该被读成「走了兜底」——那是另一套因果）。
	if def := parseBranchCond(node.BranchCondJSON).Default; def != "" {
		state := "miss"
		if !anyHit && next == def {
			state = "hit"
		}
		row := branchRuleTraceRow(&branchRule{Type: "always"}, def, nodeByID, state)
		row.Put("label", "默认")
		list.Add(row)
	}
	o := jsonx.NewObject()
	o.Put("rules", list)
	o.Put("signals", ruleEnvSignals(env))
	return o
}

// branchRuleTraceRow 单条规则的展示行：标签 + 目标（名字与类型，供前端不再显示裸节点 ID）。
func branchRuleTraceRow(r *branchRule, to string, nodeByID map[string]*loopdao.LoopNode, state string) jsonx.Object {
	row := jsonx.NewObject()
	row.Put("label", branchRuleLabel(r))
	row.Put("to", to)
	tgt := nodeByID[to]
	if tgt != nil {
		row.Put("toName", nodeDisplayName(tgt))
		row.Put("toType", tgt.Type)
	}
	row.Put("state", state)
	return row
}

// ruleEnvSignals 规则求值时实际读到的输入快照（用户据此能自己复算一遍为什么命中这条）。
func ruleEnvSignals(env *ruleEnv) jsonx.Object {
	s := jsonx.NewObject()
	if env == nil {
		env = newRuleEnv(nil, "", 0)
	}
	s.Put("toolCalls", env.toolCalls)
	s.Put("outputChars", len([]rune(env.output)))
	s.Put("planRemaining", env.plan.Remaining())
	j := jsonx.NewObject()
	j.Put("verdict", verdictLabel(env.judge))
	if q := env.judge; q != nil {
		j.Put("score", q.Score)
		j.Put("issues", len(q.Issues))
		if q.SkipReason != "" {
			j.Put("skipReason", q.SkipReason)
		}
		if q.Intent != "" {
			j.Put("intent", q.Intent)
		}
	}
	s.Put("judge", j)
	return s
}

// branchDecisionInfo 计算分支命中边的展示标签与判定理由。
func (e *Engine) branchDecisionInfo(node *loopdao.LoopNode, toNode string, env *ruleEnv) (string, string) {
	rules := parseBranchCond(node.BranchCondJSON).Rules
	for i := range rules {
		if rules[i].To != toNode {
			continue
		}
		if matchRule(&rules[i], env) {
			return branchRuleLabel(&rules[i]), branchRuleReason(&rules[i], env)
		}
	}
	if parseBranchCond(node.BranchCondJSON).Default == toNode {
		return "默认", "default 兜底分支"
	}
	return "分支", ""
}

// branchRuleLabel 把一条分支规则渲染成连线标签文案（对齐前端 alBranchEdgeLabel）。
func branchRuleLabel(r *branchRule) string {
	switch r.Type {
	case "toolcalls":
		if r.When == "any" {
			return "有工具"
		}
		if r.When == "none" {
			return "无工具"
		}
		return "工具"
	case "steps":
		// 进度边的读法就是「还剩几步 / 做完了没」，直接写中文而不是 steps:pending。
		if r.When == "done" {
			return "步骤已完成"
		}
		if r.Min > 0 {
			return "还剩>=" + strconv.Itoa(r.Min) + "步"
		}
		return "有待办步骤"
	case "count":
		return countRuleLabel(r)
	}
	m := map[string]string{"judge": "判定", "score": "分数", "output": "输出", "e2e": "E2E 测试", "always": "无条件", "intent": "意图", "steps": "步骤", "count": "轮次"}
	base := m[r.Type]
	if base == "" {
		base = r.Type
		if base == "" {
			base = "判定"
		}
	}
	v := ""
	if r.Verdict != "" {
		v = r.Verdict
	} else if r.Min != 0 {
		v = strconv.Itoa(r.Min)
	} else if r.Contains != "" {
		v = r.Contains
	} else if r.Is != "" {
		v = r.Is
	}
	if v != "" {
		return base + ":" + v
	}
	return base
}

// branchRuleReason 生成命中理由（便于前端展示「为什么走这条」）。
func branchRuleReason(r *branchRule, env *ruleEnv) string {
	if env == nil {
		env = newRuleEnv(nil, "", 0)
	}
	j := env.judge
	toolCalls := env.toolCalls
	switch r.Type {
	case "toolcalls":
		switch r.When {
		case "none":
			return "tool_calls=" + strconv.Itoa(toolCalls) + " == 0（无工具调用）"
		default:
			return "tool_calls=" + strconv.Itoa(toolCalls) + " > 0（有工具调用）"
		}
	case "judge":
		if j == nil {
			return "judge 结果缺失"
		}
		return "判定：" + verdictLabel(j) + "（score=" + strconv.Itoa(j.Score) + "）"
	case "score":
		if j == nil {
			return "judge 结果缺失"
		}
		return "score=" + strconv.Itoa(j.Score) + " >= " + strconv.Itoa(r.Min)
	case "output":
		return "output 包含 " + strconv.Quote(r.Contains)
	case "e2e":
		if j == nil {
			return "e2e 结果缺失"
		}
		// 三态必须原样透出：skipped 经 normalizeJudgment 后 Pass=true，只写 pass=<bool>
		// 会把「不适用」渲染成「测试通过」（2026-09-23 用户看截图质疑路由依据时抓到）。
		if j.Skipped {
			if strings.TrimSpace(j.SkipReason) == "" {
				return "E2E 判定：不适用（未给出原因）"
			}
			return "E2E 判定：不适用（" + j.SkipReason + "）"
		}
		if j.Pass {
			return "E2E 判定：测试通过（score=" + strconv.Itoa(j.Score) + "）"
		}
		return "E2E 判定：测试不通过（score=" + strconv.Itoa(j.Score) +
			"，问题 " + strconv.Itoa(len(j.Issues)) + " 条）"
	case "intent":
		if j == nil || j.Intent == "" {
			return "意图未识别（分类结果为空，走 default 兜底）"
		}
		return "intent=" + strconv.Quote(j.Intent)
	case "steps":
		rem := env.plan.Remaining()
		if r.When == "done" {
			return "计划剩余步骤=" + strconv.Itoa(rem) + "（已跑完）"
		}
		return "计划剩余步骤=" + strconv.Itoa(rem) + "（仍有待办）"
	case "count":
		op := r.Op
		if op == "" {
			op = "lt"
		}
		want := r.Max
		if want == 0 {
			want = r.Min
		}
		return countRuleDesc(r) + "=" + strconv.Itoa(countRuleTarget(r, env)) + " " + op + " " + strconv.Itoa(want)
	case "always":
		return "无条件命中"
	}
	return ""
}

// countRuleLabel count 规则的连线标签：一句话说明「在限第几轮」。
func countRuleLabel(r *branchRule) string {
	want := r.Max
	if want == 0 {
		want = r.Min
	}
	op := r.Op
	if op == "" {
		op = "lt"
	}
	unit := map[string]string{"exec": "执行", "attempts": "失败", "streak": "连过", "turns": "讨论"}[r.Of]
	if unit == "" {
		unit = "执行"
	}
	sym := map[string]string{"lt": "<", "le": "≤", "gt": ">", "ge": "≥", "eq": "="}[op]
	return unit + "轮" + sym + strconv.Itoa(want)
}

// countRuleDesc count 规则的计数来源描述（判定理由前缀）。
func countRuleDesc(r *branchRule) string {
	of := r.Of
	if of == "" {
		of = "exec"
	}
	if r.Node != "" {
		return of + "(" + r.Node + ")"
	}
	return of
}

// ----------------------------------------------------------- 助手

// sortEdges 按 seq 升序排序（确定性）。
func sortEdges(es []*loopdao.LoopEdge) {
	for i := 1; i < len(es); i++ {
		for j := i; j > 0; j-- {
			if es[j-1].Seq <= es[j].Seq {
				break
			}
			es[j-1], es[j] = es[j], es[j-1]
		}
	}
}
