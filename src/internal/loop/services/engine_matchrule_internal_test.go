package services

import (
	"strings"
	"testing"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopnodes "github.com/mowen/mowen-go/src/internal/loop/nodes"
)

// TestMatchRuleE2ESkip 锁定 e2e 分支规则对三态判定的路由（R-16）：
//   - verdict=pass 命中 j.Pass
//   - verdict=fail 命中 !j.Pass
//   - verdict=skip 命中 j.Skipped（供高级用户显式分流「不适用」走向）
func TestMatchRuleE2ESkip(t *testing.T) {
	skipped := &loopnodes.Judgment{Pass: true, Skipped: true, Score: 0}
	failed := &loopnodes.Judgment{Pass: false, Score: 30}
	passed := &loopnodes.Judgment{Pass: true, Score: 90}

	cases := []struct {
		name    string
		verdict string
		j       *loopnodes.Judgment
		want    bool
	}{
		{"pass 命中已通过", "pass", passed, true},
		{"pass 不命中失败", "pass", failed, false},
		{"pass 命中 skipped（normalize 强制 Pass=true）", "pass", skipped, true},
		{"fail 命中失败", "fail", failed, true},
		{"fail 不命中通过", "fail", passed, false},
		{"fail 不命中 skipped", "fail", skipped, false},
		{"skip 命中 skipped", "skip", skipped, true},
		{"skip 不命中 passed", "skip", passed, false},
		{"skip 不命中 failed", "skip", failed, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := &branchRule{Type: "e2e", Verdict: c.verdict}
			if got := matchRule(r, newRuleEnv(c.j, "", 0)); got != c.want {
				t.Fatalf("matchRule(e2e/%s) 期望 %v，实际 %v", c.verdict, c.want, got)
			}
		})
	}

	// nil 判定：任何 e2e 规则都不命中（与既有行为一致）。
	rNil := &branchRule{Type: "e2e", Verdict: "pass"}
	if matchRule(rNil, newRuleEnv(nil, "", 0)) {
		t.Fatalf("nil 判定下 e2e 规则不应命中")
	}
}

// TestReflectionBranchToolsFirst 锁定自审回环模板的路由语义（reflection 模板缺陷修复）：
// 有工具调用恒先走 tools（无论 judge 结论），否则按 judge 结论分流。
// 回归目标：模型产出 tool_calls + judge fail 时，调用不得被丢弃（曾导致 30+ 轮空转、文件产物不落地）。
func TestReflectionBranchToolsFirst(t *testing.T) {
	toolsRule := &branchRule{Type: "toolcalls", When: "any", To: "n-tools"}
	passRule := &branchRule{Type: "judge", Verdict: "pass", To: "n-end"}
	failRule := &branchRule{Type: "judge", Verdict: "fail", To: "n-model"}
	failed := &loopnodes.Judgment{Pass: false, Score: 30}
	passed := &loopnodes.Judgment{Pass: true, Score: 90}

	// 有调用 + 失败：tools 规则命中（调用优先执行，不因 fail 蒸发）
	if !matchRule(toolsRule, newRuleEnv(failed, "", 2)) {
		t.Fatal("有工具调用时 toolcalls/any 应命中")
	}
	// 有调用 + 通过：tools 规则同样命中（首条命中边胜出，见 filterBranchEdges + 出边 seq 升序）
	if !matchRule(toolsRule, newRuleEnv(passed, "", 1)) {
		t.Fatal("有工具调用且通过时 toolcalls/any 应命中")
	}
	// 无调用 + 通过 → end；无调用 + 失败 → model（与旧模板一致）
	if !matchRule(passRule, newRuleEnv(passed, "", 0)) || matchRule(failRule, newRuleEnv(passed, "", 0)) {
		t.Fatal("无调用+通过 应只走 end")
	}
	if !matchRule(failRule, newRuleEnv(failed, "", 0)) || matchRule(passRule, newRuleEnv(failed, "", 0)) {
		t.Fatal("无调用+失败 应只走 model")
	}
	// 无调用时 tools 规则不命中（避免空转进 tools）
	if matchRule(toolsRule, newRuleEnv(failed, "", 0)) {
		t.Fatal("无调用时 toolcalls/any 不应命中")
	}
}

// TestIntentRuleRouting 锁定意图分流节点（intent）的规则匹配与选边语义：
// 标签相等（忽略大小写/首尾空白）命中；未识别（空标签）不命中，交由 default 兜底。
func TestIntentRuleRouting(t *testing.T) {
	node := &loopdao.LoopNode{
		ID:   "n-intent",
		Type: loopdao.LoopNodeIntent,
		BranchCondJSON: `{"default":"n-chat","rules":[` +
			`{"type":"intent","is":"修复","to":"n-fix"},` +
			`{"type":"intent","is":"咨询","to":"n-chat"}]}`,
	}
	outs := []*loopdao.LoopEdge{{ToNode: "n-fix"}, {ToNode: "n-chat"}}

	hit := filterBranchEdges(node, outs, newRuleEnv(&loopnodes.Judgment{Intent: " 修复 ", Pass: true}, "上游产出", 0))
	if len(hit) != 1 || hit[0].ToNode != "n-fix" {
		t.Fatalf("标签「修复」应只命中 n-fix 出边，实际 %+v", intentEdgeTargets(hit))
	}
	// 大小写不敏感（英文标签常见）。
	hit = filterBranchEdges(node, outs, newRuleEnv(&loopnodes.Judgment{Intent: "咨询"}, "", 0))
	if len(hit) != 1 || hit[0].ToNode != "n-chat" {
		t.Fatalf("标签「咨询」应命中 n-chat，实际 %+v", intentEdgeTargets(hit))
	}
	// 未识别意图：无规则命中 → 引擎回落到 default 边。
	hit = filterBranchEdges(node, outs, newRuleEnv(&loopnodes.Judgment{Intent: "", Pass: true}, "", 0))
	if len(hit) != 0 {
		t.Fatalf("空标签不应命中任何规则，实际 %+v", intentEdgeTargets(hit))
	}
	if d := defaultEdge(node, outs); d == nil || d.ToNode != "n-chat" {
		t.Fatalf("未命中时应回落到 default=n-chat，实际 %+v", d)
	}

	label, reason := (&Engine{}).branchDecisionInfo(node, "n-fix", newRuleEnv(&loopnodes.Judgment{Intent: "修复"}, "", 0))
	if label != "意图:修复" {
		t.Fatalf("连线标签期望「意图:修复」，实际 %q", label)
	}
	if !strings.Contains(reason, "修复") {
		t.Fatalf("命中理由应含分类标签，实际 %q", reason)
	}
	// 未识别时的兜底理由（前端「为什么走这条」要能解释默认路径）。
	label, reason = (&Engine{}).branchDecisionInfo(node, "n-chat", newRuleEnv(&loopnodes.Judgment{}, "", 0))
	if label != "默认" || !strings.Contains(reason, "兜底") {
		t.Fatalf("default 兜底应给出可解释理由，实际 %q / %q", label, reason)
	}
}

// intentEdgeTargets 取出边命中的目标节点列表（失败时便于打印实际结果）。
func intentEdgeTargets(es []*loopdao.LoopEdge) []string {
	out := make([]string, 0, len(es))
	for _, e := range es {
		out = append(out, e.ToNode)
	}
	return out
}
