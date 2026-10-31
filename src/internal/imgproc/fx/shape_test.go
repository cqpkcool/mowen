// 参数化形状发生器的判据：结点条数、半径钳制配对与首顶点朝向。
// 逐条抄自 photocraft 的 Rust 测试（crates/vector/src/shapes.rs:135-152），
// 期望值是那边真跑出来的数。零长度直线那条是本族的取值域边界，源里没有对应断言，
// 按 line() 的实现补上并在注释里点名它是补的。
package fx

import (
	"math"
	"testing"
)

// TestRoundedRectKnots 圆角矩形的结点条数：四角都有半径时 8 枚（每角一段弧、两个结点，
// 零长度直边被去掉后正好每角 2 枚）；全 0 退化成 4 枚角点；
// 一半有半径一半没有是 6 枚。clamp_radii 把 10×10 方形的四个 10 半径按比例收成 5。
// 源:shapes.rs:135-144。
func TestRoundedRectKnots(t *testing.T) {
	p := RoundedRectPath(0, 0, 100, 50, [4]float64{10, 10, 10, 10})
	if n := len(p.Subpaths[0].Knots); n != 8 {
		t.Errorf("四角圆角应有 8 枚结点，实得 %d", n)
	}
	sharp := RoundedRectPath(0, 0, 100, 50, [4]float64{0, 0, 0, 0})
	if n := len(sharp.Subpaths[0].Knots); n != 4 {
		t.Errorf("全尖角应有 4 枚结点，实得 %d", n)
	}
	mixed := RoundedRectPath(0, 0, 100, 50, [4]float64{10, 0, 10, 0})
	if n := len(mixed.Subpaths[0].Knots); n != 6 {
		t.Errorf("隔角圆角应有 6 枚结点，实得 %d", n)
	}
	if got := ClampRadii(10, 10, [4]float64{10, 10, 10, 10}); got != [4]float64{5, 5, 5, 5} {
		t.Errorf("clamp_radii(10,10,[10;4]) = %v，应为 [5 5 5 5]", got)
	}
	// 配对关系：只有上边那对角（tl+tr）超 10 时，收缩比例由那条边决定，
	// 左右两边（tl+bl、tr+br）各自 10+0 不超。这条钉的是 pairs 那四组，配错就没人缩。
	// 比例是 10/15，逐位比浮点太脆，按 1e-12 比。
	want := [4]float64{20.0 / 3.0, 10.0 / 3.0, 0, 0}
	if got := ClampRadii(10, 100, [4]float64{10, 5, 0, 0}); !near4(got, want) {
		t.Errorf("tl+tr 超出上边时应整组按比例缩，实得 %v，应为 %v", got, want)
	}
	// 负半径先取 0（不是取绝对值），所以 [-10, 0, 0, 0] 与 [0;4] 同形。
	if got := ClampRadii(10, 10, [4]float64{-10, 0, 0, 0}); got != [4]float64{0, 0, 0, 0} {
		t.Errorf("负半径应夹到 0，实得 %v", got)
	}
}

// TestStarVertices 星形顶点数 = 边数×2，star_ratio=1.0 时是普通多边形；
// 首顶点固定在正上方 (x+w/2, y)。源:shapes.rs:146-152。
func TestStarVertices(t *testing.T) {
	if n := len(PolygonPath(0, 0, 10, 10, 5, 0.5).Subpaths[0].Knots); n != 10 {
		t.Errorf("五角星应有 10 枚顶点，实得 %d", n)
	}
	if n := len(PolygonPath(0, 0, 10, 10, 6, 1.0).Subpaths[0].Knots); n != 6 {
		t.Errorf("ratio=1 的六边形应有 6 枚顶点，实得 %d", n)
	}
	top := PolygonPath(0, 0, 10, 10, 3, 1.0).Subpaths[0].Knots[0].Anchor
	if math.Abs(top.X-5.0) >= 1e-9 || math.Abs(top.Y) >= 1e-9 {
		t.Errorf("首顶点应落在正上方 (5,0)，实得 (%v, %v)", top.X, top.Y)
	}
	// sides 的取值域两端都夹住：低于 3 夹到三角形，高于 100 夹到 100 边形。
	if n := len(PolygonPath(0, 0, 10, 10, 1, 1.0).Subpaths[0].Knots); n != 3 {
		t.Errorf("sides=1 应夹到 3，实得 %d 枚顶点", n)
	}
	if n := len(PolygonPath(0, 0, 10, 10, 5000, 1.0).Subpaths[0].Knots); n != 100 {
		t.Errorf("sides=5000 应夹到 100，实得 %d 枚顶点", n)
	}
	// ratio 落在取值域外（≤0 或 ≥1）都是普通多边形，不会冒出 2·sides 枚顶点。
	if n := len(PolygonPath(0, 0, 10, 10, 5, 0.0).Subpaths[0].Knots); n != 5 {
		t.Errorf("ratio=0 应按普通多边形走，实得 %d 枚顶点", n)
	}
}

// TestEllipseKnotsAreSmooth 椭圆是 4 枚平滑结点，手柄长度 = Kappa 乘半轴，
// 且每枚的手柄与锚点共线（不是收回锚点的角点）。源:shapes.rs:80-92（形状由实现定，
// 数值由 Kappa 常数推）。
func TestEllipseKnotsAreSmooth(t *testing.T) {
	p := EllipsePath(10, 20, 100, 60)
	ks := p.Subpaths[0].Knots
	if len(ks) != 4 {
		t.Fatalf("椭圆应有 4 枚结点，实得 %d", len(ks))
	}
	if !p.Subpaths[0].Closed {
		t.Errorf("椭圆子路径必须闭合")
	}
	// rx=50、ry=30，圆心 (60, 50)；首结点在正上方。
	if math.Abs(ks[0].Anchor.X-60) >= 1e-12 || math.Abs(ks[0].Anchor.Y-20) >= 1e-12 {
		t.Errorf("首锚点应为 (60,20)，实得 (%v,%v)", ks[0].Anchor.X, ks[0].Anchor.Y)
	}
	if !ks[0].Smooth || !ks[1].Smooth {
		t.Errorf("椭圆的结点都得标平滑")
	}
	// 出手柄在 +x 方向，长度 50·Kappa。
	if d := ks[0].OutCtrl.X - ks[0].Anchor.X; math.Abs(d-50.0*Kappa) > 1e-9 {
		t.Errorf("首结点的出手柄应偏移 50·Kappa，实得 %v", d)
	}
	if math.Abs(ks[0].OutCtrl.Y-ks[0].Anchor.Y) > 1e-12 {
		t.Errorf("首结点的出手柄不该离开水平线")
	}
	// 右端结点：进/出手柄在半轴高 ±30·Kappa 处。
	if math.Abs(ks[1].InCtrl.Y-(50.0-30.0*Kappa)) > 1e-9 || math.Abs(ks[1].OutCtrl.Y-(50.0+30.0*Kappa)) > 1e-9 {
		t.Errorf("右端结点的手柄 %v / %v，应落在 %v / %v", ks[1].InCtrl.Y, ks[1].OutCtrl.Y, 50.0-30.0*Kappa, 50.0+30.0*Kappa)
	}
}

// TestLinePathBarAndZeroLength 直线画成一条 weight 宽的扁条：水平线在 y 两侧各 half；
// 零长度退化出四个重合锚点（零面积，不炸也不画出东西）。
// 前者源:shapes.rs:112-119；零长度那条是本族补的取值域边界。
func TestLinePathBarAndZeroLength(t *testing.T) {
	h := LinePath(10, 20, 50, 20, 4)
	ks := h.Subpaths[0].Knots
	if len(ks) != 4 {
		t.Fatalf("直线扁条应有 4 枚结点，实得 %d", len(ks))
	}
	// 法向 (−dy, dx)/len·hw：水平线的法向是 (0, hw)，首点是 (a+(0), 20+2)。
	if math.Abs(ks[0].Anchor.X-10) >= 1e-12 || math.Abs(ks[0].Anchor.Y-22) >= 1e-12 {
		t.Errorf("扁条左上角应为 (10,22)，实得 (%v,%v)", ks[0].Anchor.X, ks[0].Anchor.Y)
	}
	if math.Abs(ks[2].Anchor.X-50) >= 1e-12 || math.Abs(ks[2].Anchor.Y-18) >= 1e-12 {
		t.Errorf("扁条右下角应为 (50,18)，实得 (%v,%v)", ks[2].Anchor.X, ks[2].Anchor.Y)
	}
	// weight 为负先夹到 0：扁条塌成一条零面积的线。
	neg := LinePath(0, 0, 10, 0, -4).Subpaths[0].Knots
	for _, k := range neg {
		if math.Abs(k.Anchor.Y) > 1e-12 {
			t.Errorf("负宽度应夹到 0，实得 y=%v", k.Anchor.Y)
		}
	}
	zero := LinePath(5, 5, 5, 5, 6).Subpaths[0].Knots
	// 长度为零时法向退化成 (0, hw)，四个锚点聚在 x=5、y = 5±3 两处，各自重合。
	for i, k := range zero {
		if math.Abs(k.Anchor.X-5) > 1e-12 {
			t.Errorf("零长度线第 %d 枚锚点 x=%v，应聚在 5", i, k.Anchor.X)
		}
	}
	if got := area(PathCoverage(func() *Path { p := LinePath(5, 5, 5, 5, 6); return &p }(), NewRect(0, 0, 20, 20))); got > 1e-6 {
		t.Errorf("零长度线不该覆盖任何面积，实得 %v", got)
	}
}

// TestRectPathTakesNoAbs RectPath 不碰 abs/clamp（那是 RoundedRectPath 的事）：
// 负宽高就是往左上走的矩形，包盒跟着走（矩形占 x∈[6,10)、y∈[4,10)）。源:shapes.rs:14-17。
func TestRectPathTakesNoAbs(t *testing.T) {
	p := RectPath(10, 10, -4, -6)
	if got := coverageBounds(PathCoverage(&p, NewRect(0, 0, 20, 20)), NewRect(0, 0, 20, 20)); got != NewRect(6, 4, 10, 10) {
		t.Errorf("负宽高的包盒 %v，应为 (6,4)-(10,10)", got)
	}
	// 同样的输入走圆角生成器时先取绝对值，就落回右下。
	q := RoundedRectPath(10, 10, -4, -6, [4]float64{0, 0, 0, 0})
	if got := coverageBounds(PathCoverage(&q, NewRect(0, 0, 20, 20)), NewRect(0, 0, 20, 20)); got != NewRect(10, 10, 14, 16) {
		t.Errorf("RoundedRectPath 应先取绝对值，实得 %v", got)
	}
}

// near4 四个半径逐位比较的宽松版（比例 10/15 那种除不尽的数不做位比）。
func near4(a, b [4]float64) bool {
	for i := range a {
		if math.Abs(a[i]-b[i]) > 1e-12 {
			return false
		}
	}
	return true
}
