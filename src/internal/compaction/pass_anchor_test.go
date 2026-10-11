package compaction

import "testing"

// TestAnchorTo_IncrementIsNonNegative 锚点补判据的四格边界。
//
// 单独钉这一条是因为两个失效方向的代价不对称，而它们都能被「看起来一样」的实现混掉：
//   - 把结果 clamp 到 0（`max(0, est+anchor-base)`）：差值为负时水位归零 ⇒ 压缩永远不触发；
//   - 不查「缺读数」：首轮 base=0 时 est+anchor 把水位抬到离谱的高度 ⇒ 每次提交白烧一次摘要。
//
// 变异对照：`return est`（缺锚点那两格改回 `return 0`）或删掉非负那一格 ⇒ 对应行变红。
func TestAnchorTo_IncrementIsNonNegative(t *testing.T) {
	cases := []struct {
		name              string
		est, anchor, base int
		want              int
		why               string
	}{
		{name: "有偏差就补", est: 1000, anchor: 3000, base: 2500, want: 1500,
			why: "上一轮估少 500，本轮同形状的历史也该估少 500"},
		{name: "缺锚点退回纯估算", est: 1000, anchor: 0, base: 2500, want: 1000,
			why: "provider 没报 usage"},
		{name: "缺基线退回纯估算", est: 1000, anchor: 3000, base: 0, want: 1000,
			why: "老会话没有那一行：拿 0 当基准会把水位整体抬高一个锚点"},
		{name: "差值为负不倒扣", est: 1000, anchor: 2000, base: 2500, want: 1000,
			why: "上一轮压过：est_before 比真发出去的大，宁可晚一轮也别把水位抹平"},
		{name: "恰好相等没有增量", est: 1000, anchor: 2500, base: 2500, want: 1000, why: "边界"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := anchorTo(c.est, c.anchor, c.base); got != c.want {
				t.Fatalf("anchorTo(%d,%d,%d) 应为 %d，实际 %d（%s）", c.est, c.anchor, c.base, c.want, got, c.why)
			}
		})
	}
}
