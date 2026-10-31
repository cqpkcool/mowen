// 描边的判据：虚线按弧长切分、每块多边形正定向、收口处是折角不是端帽、非法与过密的图案
// 在有限步内返回空。逐条抄自 photocraft 的 Rust 测试（crates/vector/src/stroke.rs:405-469）。
package fx

import (
	"math"
	"testing"
)

// strokeLine 一条折线夹具：源里测试用的 line(pts, closed)，结点全标 true。
// 源:stroke.rs:409-411。
func strokeLine(pts []Point, closed bool) Polyline {
	knot := make([]bool, len(pts))
	for i := range knot {
		knot[i] = true
	}
	return Polyline{Pts: pts, Knot: knot, Closed: closed}
}

// TestDashesSplitByLength 2 亮 1 灭的图案把 10 像素的线切成 [0,2] [3,5] [6,8] [9,10] 四段；
// 偏移 1 之后首段止于 x=1。源:stroke.rs:413-423。
func TestDashesSplitByLength(t *testing.T) {
	pl := strokeLine([]Point{NewPoint(0, 0), NewPoint(10, 0)}, false)
	d := DashPolyline(&pl, []float64{2.0, 1.0}, 0.0)
	if len(d) != 4 {
		t.Fatalf("段数 %d，应为 4：%+v", len(d), d)
	}
	if math.Abs(d[1].Pts[0].X-3.0) > 1e-9 || math.Abs(d[1].Pts[len(d[1].Pts)-1].X-5.0) > 1e-9 {
		t.Errorf("第二段 [%v, %v]，应为 [3, 5]", d[1].Pts[0].X, d[1].Pts[len(d[1].Pts)-1].X)
	}
	if math.Abs(d[3].Pts[len(d[3].Pts)-1].X-10.0) > 1e-9 {
		t.Errorf("末段止于 %v，应为 10", d[3].Pts[len(d[3].Pts)-1].X)
	}
	o := DashPolyline(&pl, []float64{2.0, 1.0}, 1.0)
	if math.Abs(o[0].Pts[len(o[0].Pts)-1].X-1.0) > 1e-9 {
		t.Errorf("偏移 1 之后首段止于 %v，应为 1", o[0].Pts[len(o[0].Pts)-1].X)
	}
}

// TestPiecesArePositive 每种连接×端帽组合下，发出的每块多边形都是有正面积的方向——
// 非零绕数填充等于并集全靠这个不变量，翻一块就咬出一个洞。源:stroke.rs:425-436。
func TestPiecesArePositive(t *testing.T) {
	pl := strokeLine([]Point{NewPoint(0, 0), NewPoint(10, 0), NewPoint(10, 10)}, false)
	for _, join := range []LineJoin{JoinMiter, JoinRound, JoinBevel} {
		for _, cap := range []LineCap{CapButt, CapRound, CapSquare} {
			st := StrokeStyle{Width: 2.0, Join: join, Cap: cap, MiterLimit: 4.0}
			for _, p := range StrokePolygons([]Polyline{pl}, &st, 0.1) {
				if !(signedArea(p) > 0.0) {
					t.Fatalf("join=%v cap=%v 出现非正定向的一块：%+v", join, cap, p)
				}
			}
		}
	}
}

// TestClosedDashesHaveAJoinAtTheSeam 闭合折线被虚线跨过收口顶点时，那一段必须同时带着
// 收口点两侧的点、并且三个点都标成真结点（否则收口处画成两个端帽而不是一个折角）；
// 一整圈都在亮段里的图案必须返回一条闭合折线。源:stroke.rs:438-449。
func TestClosedDashesHaveAJoinAtTheSeam(t *testing.T) {
	square := strokeLine([]Point{NewPoint(0, 0), NewPoint(10, 0), NewPoint(10, 10), NewPoint(0, 10)}, true)
	dashes := DashPolyline(&square, []float64{8.0, 4.0}, 2.0)
	if len(dashes) != 3 {
		t.Fatalf("段数 %d，应为 3", len(dashes))
	}
	crossing := dashes[0]
	want := []Point{NewPoint(0, 6), NewPoint(0, 0), NewPoint(6, 0)}
	if len(crossing.Pts) != 3 {
		t.Fatalf("跨收口那段的点 %+v，应为 %v", crossing.Pts, want)
	}
	for i := range want {
		if crossing.Pts[i] != want[i] {
			t.Fatalf("跨收口那段第 %d 个点是 %v，应为 %v", i, crossing.Pts[i], want[i])
		}
		if !crossing.Knot[i] {
			t.Errorf("跨收口那段第 %d 个点的结点标记丢了，收口就画成端帽", i)
		}
	}
	full := DashPolyline(&square, []float64{80.0, 2.0}, 0.0)
	if len(full) != 1 || !full[0].Closed {
		t.Fatalf("一整圈亮段应得到一条闭合折线，实得 %d 段（closed=%v）", len(full), len(full) > 0 && full[0].Closed)
	}
}

// TestInvalidAndTooDenseDashesFinishWithBoundedWork 退化图案（全零、含非有限、含负数、超过
// 32 段、密到 1e-8）、非有限偏移、非有限点：一律返回空，且不许走进无界循环。
// 源:stroke.rs:451-459。
func TestInvalidAndTooDenseDashesFinishWithBoundedWork(t *testing.T) {
	pl := strokeLine([]Point{NewPoint(0, 0), NewPoint(100, 0)}, false)
	patterns := [][]float64{
		{0.0, 0.0},
		{math.Inf(1), 1.0},
		{math.NaN(), 1.0},
		{-1.0, 2.0},
		repeatOnes(33),
		{1e-8, 1e-8},
	}
	for _, pat := range patterns {
		if got := DashPolyline(&pl, pat, 0.0); len(got) != 0 {
			t.Errorf("图案 %v 应返回空，实得 %d 段", pat, len(got))
		}
	}
	if got := DashPolyline(&pl, []float64{2.0, 1.0}, math.Inf(1)); len(got) != 0 {
		t.Errorf("非有限偏移应返回空，实得 %d 段", len(got))
	}
	bad := strokeLine([]Point{NewPoint(math.NaN(), 0), NewPoint(1, 0)}, false)
	if got := DashPolyline(&bad, []float64{2.0, 1.0}, 0.0); len(got) != 0 {
		t.Errorf("含非有限点的折线应返回空，实得 %d 段", len(got))
	}
}

// repeatOnes 构造 33 段的图案（源里用 vec![1.0; 33]）。
func repeatOnes(n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = 1.0
	}
	return out
}

// TestNonuniformPatternsAndNegativeOffsetsRepeatByArcLength 非均匀图案按 [4,2,1,3] 的周期走，
// 负偏移 −10 折进周期后与 +2 等价；亮段的起止点逐个精确。源:stroke.rs:461-469。
func TestNonuniformPatternsAndNegativeOffsetsRepeatByArcLength(t *testing.T) {
	pl := strokeLine([]Point{NewPoint(0, 0), NewPoint(30, 0)}, false)
	d := DashPolyline(&pl, []float64{4.0, 2.0, 1.0, 3.0}, -10.0)
	want := [][2]float64{{0, 4}, {6, 7}, {10, 14}, {16, 17}, {20, 24}, {26, 27}}
	got := make([][2]float64, 0, len(d))
	for _, p := range d {
		got = append(got, [2]float64{p.Pts[0].X, p.Pts[len(p.Pts)-1].X})
	}
	if len(got) != len(want) {
		t.Fatalf("亮段 %v，应为 %v", got, want)
	}
	for i := range want {
		if math.Abs(got[i][0]-want[i][0]) > 1e-9 || math.Abs(got[i][1]-want[i][1]) > 1e-9 {
			t.Fatalf("第 %d 段 %v，应为 %v", i, got[i], want[i])
		}
	}
}
