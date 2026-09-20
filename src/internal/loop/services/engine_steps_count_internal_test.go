package services

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopnodes "github.com/mowen/mowen-go/src/internal/loop/nodes"
)

// 本文件锁定 steps / count 两类分支规则的语义与「默认模板靠这两类规则收敛」的路由结果。
// 它们撑起 Plan-and-Execute（架构 2 的进度分流）、Reflexion / CodeAct（架构 3、8 的限轮回炉）
// 和 Peer Multi-Agent（架构 6 的共识 + 轮次上限）四条主线，走错一条边就是死循环或提前结束。

// stateEnv 构造带全量 run 级状态的规则环境。
func stateEnv(plan *loopnodes.PlanState, reflect *loopnodes.ReflectState,
	dialog *loopnodes.DialogState, counts *loopnodes.CountState, nodeID string) *ruleEnv {
	return &ruleEnv{nodeID: nodeID, plan: plan, reflect: reflect, dialog: dialog, counts: counts}
}

// planOf 构造一个「共 n 步、已完成 done 步」的计划。
func planOf(n, done int) *loopnodes.PlanState {
	p := loopnodes.NewPlanState()
	steps := make([]loopnodes.PlanStep, 0, n)
	for i := 0; i < n; i++ {
		steps = append(steps, loopnodes.PlanStep{Title: "第" + strconv.Itoa(i+1) + "步"})
	}
	p.SetSteps(steps)
	for i := 0; i < done; i++ {
		p.Advance("产出" + strconv.Itoa(i+1))
	}
	return p
}

// condJSON 拼 branch_cond_json（rules 顺序即求值顺序，default 兜底）。
func condJSON(defaultTo string, rules ...map[string]any) string {
	raw, _ := json.Marshal(map[string]any{"rules": rules, "default": defaultTo})
	return string(raw)
}

// routeWith 按真实选边逻辑（出边升序 + 首条命中 + default 兜底）求下一节点。
func routeWith(nodeID, cond string, outs []string, env *ruleEnv) string {
	node := &loopdao.LoopNode{ID: nodeID, Type: loopdao.LoopNodeBranch, BranchCondJSON: cond}
	edges := make([]*loopdao.LoopEdge, 0, len(outs))
	nodeByID := map[string]*loopdao.LoopNode{nodeID: node}
	for _, o := range outs {
		edges = append(edges, &loopdao.LoopEdge{FromNode: nodeID, ToNode: o})
		nodeByID[o] = &loopdao.LoopNode{ID: o, Type: loopdao.LoopNodeModel}
	}
	return routeNextNode(node, map[string][]*loopdao.LoopEdge{nodeID: edges}, nodeByID, env)
}

// TestStepsRuleRouting steps 规则：pending=还有下一步（回炉执行），done=队列跑完（收尾）。
// 关键回退：**没有计划**（画布未配 plan 节点）时 remaining=0，只命中 done——
// 否则画布会卡在「等待下一步」的边上永远走不完。
func TestStepsRuleRouting(t *testing.T) {
	pending := &branchRule{Type: "steps", When: "pending"}
	done := &branchRule{Type: "steps", When: "done"}

	cases := []struct {
		name        string
		plan        *loopnodes.PlanState
		wantPending bool
		wantDone    bool
	}{
		{"无计划（nil）", nil, false, true},
		{"计划为空队列", loopnodes.NewPlanState(), false, true},
		{"2 步未开始", planOf(2, 0), true, false},
		{"2 步做了 1 步", planOf(2, 1), true, false},
		{"2 步全做完", planOf(2, 2), false, true},
	}
	for _, c := range cases {
		env := stateEnv(c.plan, nil, nil, nil, "n-b")
		if got := matchRule(pending, env); got != c.wantPending {
			t.Fatalf("%s: pending 期望 %v 实际 %v", c.name, c.wantPending, got)
		}
		if got := matchRule(done, env); got != c.wantDone {
			t.Fatalf("%s: done 期望 %v 实际 %v", c.name, c.wantDone, got)
		}
	}

	// min 语义：「还剩 >=N 步才走这条边」（用于「最后一步单独处理」这类画布）。
	env := stateEnv(planOf(3, 1), nil, nil, nil, "n-b") // 剩余 2
	if !matchRule(&branchRule{Type: "steps", When: "pending", Min: 2}, env) {
		t.Fatal("剩余 2 步应命中 min=2")
	}
	if matchRule(&branchRule{Type: "steps", When: "pending", Min: 3}, env) {
		t.Fatal("剩余 2 步不应命中 min=3")
	}
	// 未知 when 不命中（配错的规则宁可走 default，也不要乱选边）。
	if matchRule(&branchRule{Type: "steps", When: "bogus"}, env) {
		t.Fatal("未知 when 不应命中")
	}
}

// TestPlanExecTemplateRouting 复刻 plan-execute 模板的进度分流：pending→执行步、done→汇总，
// 且无计划时直接落到汇总边（旧模板「规划完就失忆、卡在等下一步」的回归防线）。
func TestPlanExecTemplateRouting(t *testing.T) {
	cond := condJSON("n-final",
		map[string]any{"type": "steps", "when": "pending", "to": "n-exec"},
		map[string]any{"type": "steps", "when": "done", "to": "n-final"})
	outs := []string{"n-exec", "n-final"}

	if got := routeWith("n-b", cond, outs, stateEnv(planOf(3, 0), nil, nil, nil, "n-b")); got != "n-exec" {
		t.Fatalf("有 3 步待办应走 n-exec，实际 %q", got)
	}
	if got := routeWith("n-b", cond, outs, stateEnv(planOf(3, 3), nil, nil, nil, "n-b")); got != "n-final" {
		t.Fatalf("队列跑完应走 n-final，实际 %q", got)
	}
	if got := routeWith("n-b", cond, outs, stateEnv(nil, nil, nil, nil, "n-b")); got != "n-final" {
		t.Fatalf("无计划应走 n-final，实际 %q", got)
	}
	// 展示文案（前端连线标签与「为什么走这条」）。
	node := &loopdao.LoopNode{ID: "n-b", Type: loopdao.LoopNodeBranch, BranchCondJSON: cond}
	env := stateEnv(planOf(3, 1), nil, nil, nil, "n-b")
	label, reason := (&Engine{}).branchDecisionInfo(node, "n-exec", env)
	if label != "有待办步骤" || !strings.Contains(reason, "剩余步骤=2") {
		t.Fatalf("steps 边文案期望「有待办步骤 / 剩余步骤=2」，实际 %q / %q", label, reason)
	}
}

// TestCountRuleRouting count 规则的 of/op/verdict 三个维度。
func TestCountRuleRouting(t *testing.T) {
	failed := &loopnodes.Judgment{Pass: false, Score: 20, Issues: []string{"报错"}}
	passed := &loopnodes.Judgment{Pass: true, Score: 90}

	ref := loopnodes.NewReflectState()
	ref.Record("n-j1", "judge", failed, 1)
	ref.Record("n-j2", "judge", failed, 2)
	ref.Record("n-j1", "judge", passed, 3) // j1：attempts=1，streak=1
	ref.Record("n-j2", "judge", passed, 4) // j2：attempts=1，streak=1（先败后过）

	dialog := &loopnodes.DialogState{}
	dialog.NextTurn("提案者")
	dialog.NextTurn("批评者")

	counts := loopnodes.NewCountState()
	counts.Bump("n-b")
	counts.Bump("n-b")
	counts.Bump("n-tools")

	env := stateEnv(nil, ref, dialog, counts, "n-b")
	env.judge = failed

	cases := []struct {
		name string
		rule *branchRule
		want bool
	}{
		{"exec 默认目标=本分支节点，2<3", &branchRule{Type: "count", Of: "exec", Op: "lt", Max: 3}, true},
		{"exec 点名 tools 节点：1<2", &branchRule{Type: "count", Of: "exec", Node: "n-tools", Op: "lt", Max: 2}, true},
		{"exec 未点名且 op 缺省 → 按 lt", &branchRule{Type: "count", Of: "exec", Max: 1}, false},
		{"attempts 汇总全部判定节点：2<3", &branchRule{Type: "count", Of: "attempts", Op: "lt", Max: 3}, true},
		{"attempts 点名 n-j1：1<2", &branchRule{Type: "count", Of: "attempts", Node: "n-j1", Op: "lt", Max: 2}, true},
		{"streak n-j2 只有 1（先败后过），ge2 不命中", &branchRule{Type: "count", Of: "streak", Node: "n-j2", Op: "ge", Max: 2}, false},
		{"streak n-j1 为 1，ge1 命中", &branchRule{Type: "count", Of: "streak", Node: "n-j1", Op: "ge", Max: 1}, true},
		{"turns 2<8", &branchRule{Type: "count", Of: "turns", Op: "lt", Max: 8}, true},
		{"op=eq", &branchRule{Type: "count", Of: "turns", Op: "eq", Max: 2}, true},
		{"op=gt", &branchRule{Type: "count", Of: "turns", Op: "gt", Max: 2}, false},
		{"op=le", &branchRule{Type: "count", Of: "turns", Op: "le", Max: 2}, true},
		// verdict 前置门：限轮语义常与「且这次真的失败了」复合使用。
		{"verdict=fail + 本次失败：命中", &branchRule{Type: "count", Of: "attempts", Op: "lt", Max: 3, Verdict: "fail"}, true},
		{"verdict=pass + 本次失败：不命中", &branchRule{Type: "count", Of: "attempts", Op: "lt", Max: 3, Verdict: "pass"}, false},
		{"未知 op 不命中", &branchRule{Type: "count", Of: "turns", Op: "bogus", Max: 8}, false},
		{"未知 of 不命中（左值 0，lt 0 亦假）", &branchRule{Type: "count", Of: "bogus", Op: "lt", Max: 0}, false},
	}
	for _, c := range cases {
		if got := matchRule(c.rule, env); got != c.want {
			t.Fatalf("%s: 期望 %v 实际 %v（规则 %+v）", c.name, c.want, got, *c.rule)
		}
	}

	// verdict 门单独验证：切换 lastJudge 后同一条规则结论翻转。
	envPass := stateEnv(nil, ref, dialog, counts, "n-b")
	envPass.judge = passed
	r := &branchRule{Type: "count", Of: "attempts", Op: "lt", Max: 3, Verdict: "fail"}
	if matchRule(r, envPass) {
		t.Fatal("判定通过时 verdict=fail 门应挡住限轮回炉边")
	}
	// Max=0 时回落 Min（旧规则只有 min 字段）。
	if !matchRule(&branchRule{Type: "count", Of: "turns", Op: "lt", Min: 8}, env) {
		t.Fatal("count 规则应兼容只写 min 的旧配置")
	}
	// 状态全为 nil（节点试跑路径）：一律按 0 处理，不得 panic。
	zero := stateEnv(nil, nil, nil, nil, "n-b")
	if !matchRule(&branchRule{Type: "count", Of: "exec", Op: "lt", Max: 1}, zero) {
		t.Fatal("零状态应视为 0 次执行")
	}
	if matchRule(&branchRule{Type: "count", Of: "streak", Node: "n-j1", Op: "ge", Max: 1}, zero) {
		t.Fatal("零状态不应有连过记录")
	}
}

// TestCodeActTemplateConvergesAtAttemptCap 复刻 codeact 模板的收敛语义：
// 代码执行失败且还没到 3 次 → 回「写代码」修复；到 3 次 → 只能走结束（回炉边排在前面，
// 未命中才轮到结束边）。这条顺序就是「有界重试」的全部实现，反过来写会提前结束。
func TestCodeActTemplateConvergesAtAttemptCap(t *testing.T) {
	cond := condJSON("n-end",
		map[string]any{"type": "count", "of": "attempts", "node": "n-repl", "verdict": "fail", "op": "lt", "max": 3, "to": "n-coder"},
		map[string]any{"type": "judge", "verdict": "fail", "to": "n-end"})
	outs := []string{"n-coder", "n-end"}
	failed := &loopnodes.Judgment{Pass: false, Score: 20, Issues: []string{"ReferenceError"}}

	ref := loopnodes.NewReflectState()
	envOf := func() *ruleEnv {
		e := stateEnv(nil, ref, nil, nil, "n-b")
		e.judge = failed
		return e
	}
	// 展示文案（前端连线标签 + 「为什么走这条」）：规则未命中时不该给出命中理由。
	node := &loopdao.LoopNode{ID: "n-b", Type: loopdao.LoopNodeBranch, BranchCondJSON: cond}
	label, reason := (&Engine{}).branchDecisionInfo(node, "n-coder", envOf())
	if label != "失败轮<3" || !strings.Contains(reason, "attempts(n-repl)=0") {
		t.Fatalf("限轮边文案异常：%q / %q", label, reason)
	}
	for i := 1; i <= 3; i++ {
		if got := routeWith("n-b", cond, outs, envOf()); got != "n-coder" {
			t.Fatalf("第 %d 次失败应回炉修代码，实际走了 %q", i, got)
		}
		ref.Record("n-repl", "代码执行:node", failed, i)
	}
	if got := routeWith("n-b", cond, outs, envOf()); got != "n-end" {
		t.Fatalf("第 4 次仍失败应走降级/结束边（有界重试），实际 %q", got)
	}
	// 中途成功：结束边（judge pass 规则未配 → default 兜底到 n-end）。
	okEnv := stateEnv(nil, ref, nil, nil, "n-b")
	okEnv.judge = &loopnodes.Judgment{Pass: true, Score: 100}
	if got := routeWith("n-b", cond, outs, okEnv); got != "n-end" {
		t.Fatalf("代码跑通应结束，实际 %q", got)
	}
	label, reason = (&Engine{}).branchDecisionInfo(node, "n-end", envOf())
	if label != "判定:fail" || reason == "" {
		t.Fatalf("超限后应改由判定边解释（降级/结束），实际 %q / %q", label, reason)
	}
	if l, _ := (&Engine{}).branchDecisionInfo(node, "n-coder", envOf()); l != "分支" {
		t.Fatalf("未命中的规则不该给出命中标签")
	}
}

// TestPeerDebateConsensusStopsAtStreak 复刻 peer-debate 模板：批评者连续 2 轮无异议（共识判定
// 连续通过 2 次）即结束；否则在硬轮次上限内继续回提案者。end 边排第 1，先判共识再判轮次。
func TestPeerDebateConsensusStopsAtStreak(t *testing.T) {
	cond := condJSON("n-end",
		map[string]any{"type": "count", "of": "streak", "node": "n-consensus", "op": "ge", "max": 2, "to": "n-end"},
		map[string]any{"type": "count", "of": "turns", "op": "lt", "max": 8, "to": "n-proposer"})
	outs := []string{"n-end", "n-proposer"}

	ref := loopnodes.NewReflectState()
	dialog := &loopnodes.DialogState{}
	ok := &loopnodes.Judgment{Pass: true, Score: 80}
	env := stateEnv(nil, ref, dialog, nil, "n-b")
	env.judge = ok

	if got := routeWith("n-b", cond, outs, env); got != "n-proposer" {
		t.Fatalf("尚无共识应继续讨论，实际 %q", got)
	}
	ref.Record("n-consensus", "judge", ok, 1)
	if got := routeWith("n-b", cond, outs, env); got != "n-proposer" {
		t.Fatalf("连续通过 1 次还不够（文档：连续两轮无异议才算共识），实际 %q", got)
	}
	ref.Record("n-consensus", "judge", ok, 2)
	if got := routeWith("n-b", cond, outs, env); got != "n-end" {
		t.Fatalf("连续通过 2 次应判定达成共识并结束，实际 %q", got)
	}
	// 反证共识不是单调累加：中途一次失败即清零，又回到讨论。
	ref.Record("n-consensus", "judge", &loopnodes.Judgment{Pass: false, Issues: []string{"还有缺陷"}}, 3)
	if ref.StreakOf("n-consensus") != 0 {
		t.Fatalf("失败应清零连续通过，实际 %d", ref.StreakOf("n-consensus"))
	}
	if got := routeWith("n-b", cond, outs, env); got != "n-proposer" {
		t.Fatalf("共识被打破后应继续讨论，实际 %q", got)
	}
	// 硬轮次上限：讨论满 8 轮即使没共识也必须收敛（文档 §6 工程要点第一条）。
	for i := 0; i < 8; i++ {
		dialog.NextTurn("提案者")
	}
	if got := routeWith("n-b", cond, outs, env); got != "n-end" {
		t.Fatalf("讨论轮次到上限应走 default 结束，实际 %q", got)
	}
}

// TestSkippedNeverCountsAsFailure skip（不适用）既不进失败归因也不进共识计数——
// 否则「本轮没有可评估对象」会被当成缺陷，驱动无解的修复回环（R-16 教训）。
func TestSkippedNeverCountsAsFailure(t *testing.T) {
	ref := loopnodes.NewReflectState()
	ref.Record("n-repl", "代码执行:node", &loopnodes.Judgment{Pass: true, Skipped: true}, 1)
	if ref.TotalAttempts("") != 0 || ref.StreakOf("n-repl") != 0 || len(ref.Notes) != 0 {
		t.Fatalf("skipped 不应计入失败或共识：%+v notes=%d attempts=%d streak=%d",
			ref, len(ref.Notes), ref.TotalAttempts(""), ref.StreakOf("n-repl"))
	}
	env := stateEnv(nil, ref, nil, nil, "n-b")
	// skipped 归一后 Pass=true，故 verdict=fail 的回炉边也放不过它。
	env.judge = &loopnodes.Judgment{Pass: true, Skipped: true}
	if matchRule(&branchRule{Type: "count", Of: "attempts", Op: "lt", Max: 3, Verdict: "fail"}, env) {
		t.Fatal("skipped 不应命中 verdict=fail 的回炉边")
	}
}
