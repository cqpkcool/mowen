package services

import "testing"

// TestNodeExecCapDerivation 锁定节点执行次数熔断的推导口径：它必须随「一轮触碰多少节点」放大，
// 而不是直接等于模型调用上限。
//
// 回归背景：旧实现是 nodeCap = callLimit（或 MaxIterations*8，系数写死），于是
// model→tools→judge→branch 这种「一轮 1 次调用、4 次执行」的默认画布跑不到调用预算的 1/4
// 就以「疑似画布成环」终止，24h 长任务在时长与调用次数都没用完时就被判 limit。
func TestNodeExecCapDerivation(t *testing.T) {
	cases := []struct {
		name      string
		nodeCount int
		maxIter   int
		callLimit int
		execLimit int
		want      int
	}{
		{"窄画布按最小系数8放大", 4, 0, 20000, 0, 160000},
		{"宽画布按节点总数放大", 12, 0, 20000, 0, 240000},
		// 画布显式配了循环上限时按轮数算，仍乘每轮节点系数（此处 5 节点 > 8? 否，取 8）。
		{"循环上限按轮数换算", 5, 30, 20000, 0, 240},
		{"循环上限下宽画布同样放大", 20, 30, 20000, 0, 600},
		{"显式配置优先于推导", 12, 30, 20000, 999, 999},
		// 调用次数不限（callLimit=0）时推导出 0，表示不封顶，由时长上限收口——
		// 这与 mustAbort 的「0=不限」语义一致，绝不能退化成「第一次执行就超限」。
		{"不限调用次数则不封顶", 4, 0, 0, 0, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := nodeExecCap(c.nodeCount, c.maxIter, c.callLimit, c.execLimit); got != c.want {
				t.Fatalf("nodeExecCap(%d,%d,%d,%d)=%d，期望 %d",
					c.nodeCount, c.maxIter, c.callLimit, c.execLimit, got, c.want)
			}
		})
	}
}
