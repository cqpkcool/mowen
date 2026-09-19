package services

import (
	"testing"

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
			if got := matchRule(r, c.j, "", 0); got != c.want {
				t.Fatalf("matchRule(e2e/%s) 期望 %v，实际 %v", c.verdict, c.want, got)
			}
		})
	}

	// nil 判定：任何 e2e 规则都不命中（与既有行为一致）。
	rNil := &branchRule{Type: "e2e", Verdict: "pass"}
	if matchRule(rNil, nil, "", 0) {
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
	if !matchRule(toolsRule, failed, "", 2) {
		t.Fatal("有工具调用时 toolcalls/any 应命中")
	}
	// 有调用 + 通过：tools 规则同样命中（首条命中边胜出，见 filterBranchEdges + 出边 seq 升序）
	if !matchRule(toolsRule, passed, "", 1) {
		t.Fatal("有工具调用且通过时 toolcalls/any 应命中")
	}
	// 无调用 + 通过 → end；无调用 + 失败 → model（与旧模板一致）
	if !matchRule(passRule, passed, "", 0) || matchRule(failRule, passed, "", 0) {
		t.Fatal("无调用+通过 应只走 end")
	}
	if !matchRule(failRule, failed, "", 0) || matchRule(passRule, failed, "", 0) {
		t.Fatal("无调用+失败 应只走 model")
	}
	// 无调用时 tools 规则不命中（避免空转进 tools）
	if matchRule(toolsRule, failed, "", 0) {
		t.Fatal("无调用时 toolcalls/any 不应命中")
	}
}
