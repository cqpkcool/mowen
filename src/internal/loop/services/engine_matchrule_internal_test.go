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
