// 形状族对外的面积判据：填充覆盖率的精确面积、绕数规则、布尔操作、描边面积与落位。
// 逐条抄自 photocraft 的 Rust 测试（crates/vector/src/tests.rs:13-210、:490-572）——
// 期望值是那边真跑出来的数，不是我按规范重述的数。
//
// 源里那几条走 render_shape/CompiledShape 的判据，这里换成覆盖率本身：颜料是不透明实色时
// alpha = 覆盖率（源:lib.rs:513-547 那个 `p[3] *= c`），Paint 那一族属渐变/接线批次。
package fx

import (
	"math"
	"testing"
)

// area 覆盖率之和，即被覆盖的像素面积。源:tests.rs:8-10。
func area(v []float32) float64 { return sumCov(v) }

// cov 路径在 rect 上的填充覆盖率。源:tests.rs:12（夹具 cov()）。
func cov(p *Path, rect Rect) []float32 { return PathCoverage(p, rect) }

// TestCircleAreaMatchesAnalytic 四次曲线近似的圆：面积对解析值 πr² 的相对误差
// 在小半径上放宽到 0.5%，r≥10 时收紧到 0.15%（kappa 圆最多超出真圆 0.027%·r）。
// 源:tests.rs:14-26。
func TestCircleAreaMatchesAnalytic(t *testing.T) {
	for _, r := range []float64{3.3, 10.0, 47.5, 200.25} {
		c := 256.0 + 0.37
		p := EllipsePath(c-r, c-r, 2.0*r, 2.0*r)
		got := area(cov(&p, NewRect(0, 0, 512, 512)))
		want := math.Pi * r * r
		rel := math.Abs(got-want) / want
		if rel >= 0.005 {
			t.Errorf("r=%v: %v vs %v", r, got, want)
		}
		if r >= 10.0 && rel >= 0.0015 {
			t.Errorf("r=%v: %v vs %v（大半径上应收紧到 0.15%%）", r, got, want)
		}
	}
}

// TestRectAreaExactAndRotated 轴对齐矩形面积精确到 1e-2；旋转 0.4 弧度后相对误差 1e-4
// （仿射行列式为 1 的旋转保面积，这条同时钉住 Path.Transform）。源:tests.rs:28-38。
func TestRectAreaExactAndRotated(t *testing.T) {
	p := RectPath(10.3, 20.7, 100.45, 50.2)
	got := area(cov(&p, NewRect(0, 0, 200, 100)))
	if math.Abs(got-100.45*50.2) > 1e-2 {
		t.Errorf("%v，应为 %v", got, 100.45*50.2)
	}
	rot := p.Transform(AffineRotate(0.4).Then(AffineTranslate(60.0, 30.0)))
	got = area(cov(&rot, NewRect(-100, -100, 400, 400)))
	if math.Abs(got-100.45*50.2)/(100.45*50.2) >= 1e-4 {
		t.Errorf("旋转后 %v，应为 %v", got, 100.45*50.2)
	}
}

// TestCoverageIsTileIndependent 裁一块来渲染必须和整幅渲染的对应格子逐格相等：
// 这条钉的是 drawCoverage 里「相对矩形 x」与 acc 前缀和的起点，写错就变成
// 「整幅对、局部全歪」。源:tests.rs:40-55。
func TestCoverageIsTileIndependent(t *testing.T) {
	p := PolygonPath(3.0, 5.0, 90.0, 80.0, 7, 0.45)
	full := cov(&p, NewRect(0, 0, 100, 100))
	for _, o := range [][2]int32{{0, 0}, {13, 29}, {50, 50}} {
		r := NewRect(o[0], o[1], o[0]+37, o[1]+23)
		part := cov(&p, r)
		for y := r.Y0; y < r.Y1; y++ {
			for x := r.X0; x < r.X1; x++ {
				a := full[y*100+x]
				b := part[((y-o[1])*37 + (x - o[0]))]
				if math.Abs(float64(a-b)) > 1e-5 {
					t.Fatalf("%d,%d: %v vs %v", x, y, a, b)
				}
			}
		}
	}
}

// pentagram 一笔画的五角星（自相交的单条子路径）。源:tests.rs:57-66。
func pentagram() Path {
	pts := make([]Point, 5)
	for i := 0; i < 5; i++ {
		a := -math.Pi/2.0 + (2.0*math.Pi)*float64((i*2)%5)/5.0
		pts[i] = NewPoint(50.0+40.0*math.Cos(a), 50.0+40.0*math.Sin(a))
	}
	return NewPath([]Subpath{PolygonSubpath(pts)})
}

// TestEvenOddVsNonZero 五角星中心在非零绕数下实心（绕数 2）、奇偶下镂空；星尖两处都实。
// 两者面积差必须等于内部那个正五边形的面积（外接半径 R·cos72°/cos36°）。
// 源:tests.rs:68-83。
func TestEvenOddVsNonZero(t *testing.T) {
	r := NewRect(0, 0, 100, 100)
	p0 := pentagram()
	nz := cov(&p0, r)
	eoPath := pentagram()
	eoPath.FillRule = FillEvenOdd
	eo := cov(&eoPath, r)
	if nz[50*100+50] != 1.0 {
		t.Errorf("非零下中心应实心，实得 %v", nz[50*100+50])
	}
	if eo[50*100+50] != 0.0 {
		t.Errorf("奇偶下中心应镂空，实得 %v", eo[50*100+50])
	}
	if nz[16*100+50] != 1.0 || eo[16*100+50] != 1.0 {
		t.Errorf("星尖两种规则都该实心：%v / %v", nz[16*100+50], eo[16*100+50])
	}
	if !(area(nz) > area(eo)+500.0) {
		t.Errorf("非零面积 %v 应比奇偶 %v 大 500 以上", area(nz), area(eo))
	}
	rIn := 40.0 * math.Cos(72.0*math.Pi/180.0) / math.Cos(36.0*math.Pi/180.0)
	innerPent := 2.5 * rIn * rIn * math.Sin(72.0*math.Pi/180.0)
	rel := math.Abs((area(nz)-area(eo))-innerPent) / innerPent
	if rel >= 0.01 {
		t.Errorf("面积差 %v vs 内五边形 %v", area(nz)-area(eo), innerPent)
	}
}

// twoSquares 两个 40×40 正方形，错位 20 像素重叠，第二条按 op 折进来。源:tests.rs:85-88。
func twoSquares(op PathOp) Path {
	a := RectPath(10.0, 10.0, 40.0, 40.0)
	b := RectPath(30.0, 30.0, 40.0, 40.0)
	return NewPath([]Subpath{a.Subpaths[0], b.Subpaths[0].WithOp(op)})
}

// TestBooleanOpsAreas 四种路径操作的面积各自精确：并 2800、差 1200、交 400、异或 2400；
// 第一条子路径无论存着什么操作都按 Combine 执行；inverted 把区域取反；
// 圆环用精确布尔（椭圆压平后相减）对解析值。源:tests.rs:90-115。
func TestBooleanOpsAreas(t *testing.T) {
	r := NewRect(0, 0, 100, 100)
	a := func(op PathOp) float64 {
		p := twoSquares(op)
		return area(cov(&p, r))
	}
	if math.Abs(a(PathCombine)-2800.0) > 1e-2 {
		t.Errorf("Combine %v", a(PathCombine))
	}
	if math.Abs(a(PathSubtract)-1200.0) > 1e-2 {
		t.Errorf("Subtract %v", a(PathSubtract))
	}
	if math.Abs(a(PathIntersect)-400.0) > 1e-2 {
		t.Errorf("Intersect %v", a(PathIntersect))
	}
	if math.Abs(a(PathExclude)-2400.0) > 1e-2 {
		t.Errorf("Exclude %v", a(PathExclude))
	}
	// 顺序要紧：第一条恒按 Combine。
	rev := twoSquares(PathCombine)
	rev.Subpaths[0].Op = PathSubtract
	if math.Abs(area(cov(&rev, r))-2800.0) > 1e-2 {
		t.Errorf("第一条标 Subtract 时应仍按 Combine 画，实得 %v", area(cov(&rev, r)))
	}
	inv := twoSquares(PathIntersect)
	inv.Inverted = true
	if math.Abs(area(cov(&inv, r))-9600.0) > 1e-2 {
		t.Errorf("取反后 %v，应为 10000−400", area(cov(&inv, r)))
	}
	// 圆环：大圆减小圆。
	d := EllipsePath(10.0, 10.0, 80.0, 80.0)
	inner := EllipsePath(30.0, 30.0, 40.0, 40.0)
	d.Subpaths = append(d.Subpaths, inner.Subpaths[0].WithOp(PathSubtract))
	want := math.Pi * (1600.0 - 400.0)
	got := area(cov(&d, r))
	if math.Abs(got-want)/want >= 0.002 {
		t.Errorf("圆环 %v vs %v", got, want)
	}
}

// TestJoinedSubpathsFillAsOneComponent 标 Join 的子路径并进前一个部件：反向绕的内框成洞；
// 不标 Join 时两条各自 Combine，就没有洞。部件区间、以及「Join 之后新部件按自己的操作起算」
// 都在这里点名。源:tests.rs:490-516。
func TestJoinedSubpathsFillAsOneComponent(t *testing.T) {
	outer := PolygonSubpath([]Point{NewPoint(2, 2), NewPoint(18, 2), NewPoint(18, 18), NewPoint(2, 18)})
	inner := PolygonSubpath([]Point{NewPoint(6, 6), NewPoint(6, 14), NewPoint(14, 14), NewPoint(14, 6)})
	r := NewRect(0, 0, 20, 20)

	joined := NewPath([]Subpath{outer, inner.WithOp(PathJoin)})
	v := cov(&joined, r)
	if v[10*20+10] != 0.0 {
		t.Errorf("部件内反向绕的内框应咬出洞，中心实得 %v", v[10*20+10])
	}
	if v[4*20+4] != 1.0 {
		t.Errorf("洞外应实心，实得 %v", v[4*20+4])
	}
	if math.Abs(area(v)-192.0) > 1e-3 {
		t.Errorf("面积 %v，应为 256−64", area(v))
	}
	separate := NewPath([]Subpath{outer, inner})
	if cov(&separate, r)[10*20+10] != 1.0 {
		t.Errorf("两条各自 Combine 时中心不该是洞")
	}
	if got := joined.Components(); len(got) != 1 || got[0] != [2]int{0, 2} {
		t.Errorf("部件区间 %v，应为 [0..2]", got)
	}
	if got := separate.Components(); len(got) != 2 || got[0] != [2]int{0, 1} || got[1] != [2]int{1, 2} {
		t.Errorf("部件区间 %v，应为 [0..1, 1..2]", got)
	}
	// Join 之后的新部件带着自己的操作起算。
	cut := PolygonSubpath([]Point{NewPoint(0, 0), NewPoint(20, 0), NewPoint(20, 4), NewPoint(0, 4)}).WithOp(PathSubtract)
	p := NewPath([]Subpath{outer, inner.WithOp(PathJoin), cut})
	if got := p.Components(); len(got) != 2 || got[0] != [2]int{0, 2} || got[1] != [2]int{2, 3} {
		t.Errorf("部件区间 %v，应为 [0..2, 2..3]", got)
	}
	v = cov(&p, r)
	if v[3*20+10] != 0.0 {
		t.Errorf("被 Subtract 的那条应咬掉上沿，(10,3) 实得 %v", v[3*20+10])
	}
	if v[5*20+10] != 1.0 {
		t.Errorf("咬口之下应仍是实心，(10,5) 实得 %v", v[5*20+10])
	}
	// 单独一条 Join 子路径按第一个部件（也就是 Combine）执行。
	lone := NewPath([]Subpath{PolygonSubpath([]Point{NewPoint(2, 2), NewPoint(8, 2), NewPoint(8, 8)}).WithOp(PathJoin)})
	if cov(&lone, r)[3*20+6] != 1.0 {
		t.Errorf("单独一条 Join 也该画得出来")
	}
}

// coverageBounds 覆盖率非零的像素范围（源里 Surface::content_bounds 的等价量法）。
// 空集回 RectEmpty。
func coverageBounds(cov []float32, rect Rect) Rect {
	b := RectEmpty
	first := true
	w := int(rect.Width())
	for i, v := range cov {
		if v <= 0.0 {
			continue
		}
		x := rect.X0 + int32(i%w)
		y := rect.Y0 + int32(i/w)
		if first {
			b = NewRect(x, y, x+1, y+1)
			first = false
			continue
		}
		b = b.Union(NewRect(x, y, x+1, y+1))
	}
	return b
}

// TestCurvedShapeBoundsAreExact 曲线形状的像素包盒必须精确：f32 残差在形状右缘之后会留下
// 约 1e-7 的「内容」，源里那起就是 2537 号问题（包盒多报一像素）。矩形永远暴露不出来，
// 所以每一枚曲线形状都点名。源:tests.rs:518-560。
func TestCurvedShapeBoundsAreExact(t *testing.T) {
	canvas := NewRect(0, 0, 1920, 1080)
	blob := NewPath([]Subpath{{Closed: true, Knots: []Knot{
		SmoothKnot(NewPoint(60, 0), NewPoint(30, 0), NewPoint(80, 0)),
		SmoothKnot(NewPoint(100, 45), NewPoint(100, 20), NewPoint(100, 70)),
		SmoothKnot(NewPoint(40, 100), NewPoint(75, 100), NewPoint(15, 100)),
		SmoothKnot(NewPoint(0, 55), NewPoint(0, 85), NewPoint(0, 25)),
	}}})
	cases := []struct {
		what string
		path Path
		want Rect
	}{
		{"ellipse", EllipsePath(0, 0, 100, 100), NewRect(0, 0, 100, 100)},
		{"ellipse 600", EllipsePath(660, 240, 600, 600), NewRect(660, 240, 1260, 840)},
		{"ellipse at x.5", EllipsePath(10.5, 10, 100, 100), NewRect(10, 10, 111, 110)},
		{"rounded rect", RoundedRectPath(0, 0, 100, 100, [4]float64{20, 20, 20, 20}), NewRect(0, 0, 100, 100)},
		// 外顶点在 x = 50 ± 50·cos18°（2.45、97.55），最低在 y = 50 + 50·sin54°（90.45）。
		{"star", PolygonPath(0, 0, 100, 100, 5, 0.5), NewRect(2, 0, 98, 91)},
		{"custom path", blob, NewRect(0, 0, 100, 100)},
		{"rect", RectPath(0, 0, 100, 100), NewRect(0, 0, 100, 100)},
	}
	for _, c := range cases {
		p := c.path
		got := coverageBounds(cov(&p, canvas), canvas)
		if got != c.want {
			t.Errorf("%s: 包盒 %v，应为 %v", c.what, got, c.want)
		}
	}
}

// TestThinAntialiasedEdgesStillCountTowardBounds 四分之一像素的外伸、跨两列的 1 像素细条、
// 1% 的薄边都算内容；到 32 位只剩纯舍入才被丢掉。源:tests.rs:562-572。
func TestThinAntialiasedEdgesStillCountTowardBounds(t *testing.T) {
	canvas := NewRect(0, 0, 1920, 1080)
	cases := []struct {
		what string
		path Path
		want Rect
	}{
		{"quarter overhang", RectPath(0, 0, 100.25, 100), NewRect(0, 0, 101, 100)},
		{"1-px bar", RectPath(10.5, 0, 1.0, 50), NewRect(10, 0, 12, 50)},
		{"1% sliver", RectPath(0, 0, 100.01, 10), NewRect(0, 0, 101, 10)},
	}
	for _, c := range cases {
		p := c.path
		if got := coverageBounds(cov(&p, canvas), canvas); got != c.want {
			t.Errorf("%s: 包盒 %v，应为 %v", c.what, got, c.want)
		}
	}
	r := FillRasterizer(func() *Path { x := RectPath(0, 0, 100.0001, 10); return &x }(), DefaultTolerance)
	c := r.FillCoverage(NewRect(0, 0, 102, 10))
	if !(c[100] > 5e-5) || c[101] != 0.0 {
		t.Errorf("1e-4 的薄边：c[100]=%v（应 >5e-5）、c[101]=%v（应 =0）", c[100], c[101])
	}
}

// strokeArea 描边在 (-50,-50,250,250) 上的覆盖面积。源:tests.rs:117-120。
func strokeArea(t *testing.T, path *Path, st *StrokeStyle) float64 {
	t.Helper()
	if err := ValidateShape(*path, st); err != nil {
		t.Fatalf("夹具没过校验：%v", err)
	}
	return area(StrokeCoverage(path, st, NewRect(-50, -50, 250, 250)))
}

// TestStrokeWidthsCapsAndJoins 平头恰好是长×宽；方头两端各加 w/2；圆头补一整圆盘；
// 直角折线里尖角补满一个外角方、斜角补一半、圆角补四分之一圆；
// 极尖的角超过斜接上限就退化成斜角。源:tests.rs:122-150。
func TestStrokeWidthsCapsAndJoins(t *testing.T) {
	line := NewPath([]Subpath{PolylineSubpath([]Point{NewPoint(20, 50), NewPoint(120, 50)})})
	st := func(w float64, cap LineCap) *StrokeStyle {
		s := DefaultStrokeStyle()
		s.Width, s.Cap = w, cap
		return &s
	}
	for _, w := range []float64{1.0, 2.5, 10.0} {
		if got := strokeArea(t, &line, st(w, CapButt)); math.Abs(got-100.0*w) > 1e-2 {
			t.Errorf("w=%v 平头面积 %v，应为 %v", w, got, 100.0*w)
		}
	}
	if got := strokeArea(t, &line, st(10.0, CapSquare)); math.Abs(got-1100.0) > 1e-2 {
		t.Errorf("方头面积 %v，应为 110×10", got)
	}
	round := strokeArea(t, &line, st(10.0, CapRound))
	if math.Abs(round-(1000.0+math.Pi*25.0)) >= 0.5 {
		t.Errorf("圆头面积 %v，应为 1000+25π", round)
	}
	l := NewPath([]Subpath{PolylineSubpath([]Point{NewPoint(20, 20), NewPoint(120, 20), NewPoint(120, 120)})})
	j := func(join LineJoin) float64 {
		s := DefaultStrokeStyle()
		s.Width, s.Join = 10.0, join
		return strokeArea(t, &l, &s)
	}
	base := 2.0 * 100.0 * 10.0
	miter, bevel, roundj := j(JoinMiter), j(JoinBevel), j(JoinRound)
	if math.Abs(miter-base) > 1e-2 {
		t.Errorf("尖角面积 %v，应为 %v", miter, base)
	}
	if math.Abs(bevel-(base-12.5)) > 1e-2 {
		t.Errorf("斜角面积 %v，应为 %v", bevel, base-12.5)
	}
	if math.Abs(roundj-(base-25.0+math.Pi*25.0/4.0)) >= 0.1 {
		t.Errorf("圆角面积 %v，应为 %v", roundj, base-25.0+math.Pi*25.0/4.0)
	}
	sharp := NewPath([]Subpath{PolylineSubpath([]Point{NewPoint(0, 0), NewPoint(100, 5), NewPoint(0, 10)})})
	lim := func(m float64) float64 {
		s := DefaultStrokeStyle()
		s.Width, s.Join, s.MiterLimit = 4.0, JoinMiter, m
		return strokeArea(t, &sharp, &s)
	}
	if !(lim(100.0) > lim(4.0)+10.0) {
		t.Errorf("极尖的角：上限 100 时面积 %v，应比上限 4 的 %v 大 10 以上", lim(100.0), lim(4.0))
	}
}

// TestClosedRectStrokeAndAlignment 闭合方形的居中尖角描边 = 外 110² 减内 90²；
// 内/外描边走「双倍宽的居中笔画被填充面积裁」这条路，面积各自精确到 0.05。
// 源:tests.rs:152-171。
func TestClosedRectStrokeAndAlignment(t *testing.T) {
	sq := RectPath(20.0, 20.0, 100.0, 100.0)
	s := DefaultStrokeStyle()
	s.Width = 10.0
	if got := strokeArea(t, &sq, &s); math.Abs(got-(110.0*110.0-90.0*90.0)) > 1e-2 {
		t.Errorf("居中描边面积 %v，应为 110²−90²", got)
	}
	clip := NewRect(0, 0, 150, 150)
	alphaArea := func(align StrokeAlign) float64 {
		st := DefaultStrokeStyle()
		st.Width = 10.0
		return area(StrokeAlignedCoverage(&sq, &st, align, clip))
	}
	if got := alphaArea(AlignInside); math.Abs(got-(100.0*100.0-80.0*80.0)) > 0.05 {
		t.Errorf("内描边面积 %v，应为 100²−80²", got)
	}
	if got := alphaArea(AlignOutside); math.Abs(got-(120.0*120.0-100.0*100.0)) > 0.05 {
		t.Errorf("外描边面积 %v，应为 120²−100²", got)
	}
	if got := alphaArea(AlignCenter); math.Abs(got-(110.0*110.0-90.0*90.0)) > 0.05 {
		t.Errorf("居中描边面积 %v，应为 110²−90²", got)
	}
}

// TestAlignedDashesKeepWidthUnitsAndOpenPathsStayCentered 虚线在内/外描边里仍按「宽度」计：
// 裁切只改落位不改周期，所以每条亮段的宽度都还是 4 像素；有开放子路径时 align 整个忽略。
// 源:tests.rs:173-197。
func TestAlignedDashesKeepWidthUnitsAndOpenPathsStayCentered(t *testing.T) {
	clip := NewRect(0, 0, 100, 100)
	square := RectPath(10.0, 10.0, 80.0, 80.0)
	// 源里 ShapeStroke.dashes = [2,1] 是「宽度的倍数」，stroke_style() 换成像素就是 [8,4]。
	for _, c := range []struct {
		align    StrokeAlign
		y, other int32
	}{
		{AlignInside, 11, 7},
		{AlignCenter, 9, 6},
		{AlignOutside, 7, 11},
	} {
		st := DefaultStrokeStyle()
		st.Width, st.Dashes = 4.0, []float64{8.0, 4.0}
		rgba := StrokeAlignedCoverage(&square, &st, c.align, clip)
		if !(rgba[c.y*100+13] > 0.99) {
			t.Errorf("align=%v：亮段 (13,%d) 覆盖率 %v，应 >0.99", c.align, c.y, rgba[c.y*100+13])
		}
		if !(rgba[c.y*100+21] < 0.01) {
			t.Errorf("align=%v：灭段 (13,%d) 覆盖率 %v，应 <0.01", c.align, c.y, rgba[c.y*100+21])
		}
		if !(rgba[c.other*100+13] < 0.01) {
			t.Errorf("align=%v：笔画外 (13,%d) 覆盖率 %v，应 <0.01", c.align, c.other, rgba[c.other*100+13])
		}
	}
	open := NewPath([]Subpath{PolylineSubpath([]Point{NewPoint(10, 50), NewPoint(90, 50)})})
	render := func(align StrokeAlign) []float32 {
		st := DefaultStrokeStyle()
		st.Width, st.Cap = 4.0, CapRound
		return StrokeAlignedCoverage(&open, &st, align, clip)
	}
	center := render(AlignCenter)
	for _, a := range []StrokeAlign{AlignInside, AlignOutside} {
		other := render(a)
		for i := range center {
			if center[i] != other[i] {
				t.Fatalf("开放路径的 align=%v 改变了落位（第 %d 格 %v vs %v）", a, i, center[i], other[i])
			}
		}
	}
}

// TestDashesCoverExpectedFraction 120 像素的线按 [8,4] 切正好 10 个周期 ⇒ 80 像素实宽；
// 零长度亮段配圆头画出一串圆点，点数由周期决定。
// 源:tests.rs:199-210（那半条「模型单位换算成像素」的断言属请求适配层，不在这档）。
func TestDashesCoverExpectedFraction(t *testing.T) {
	line := NewPath([]Subpath{PolylineSubpath([]Point{NewPoint(0, 50), NewPoint(120, 50)})})
	st := DefaultStrokeStyle()
	st.Width, st.Dashes = 4.0, []float64{8.0, 4.0}
	if got := strokeArea(t, &line, &st); math.Abs(got-320.0) > 1e-2 {
		t.Errorf("虚线面积 %v，应为 80×4", got)
	}
	dots := DefaultStrokeStyle()
	dots.Width, dots.Cap, dots.Dashes = 4.0, CapRound, []float64{0.0, 12.0}
	a := strokeArea(t, &line, &dots)
	one := math.Pi * 4.0
	if !(a > 9.0*one && a < 11.5*one) {
		t.Errorf("圆点面积 %v，应落在 9~11.5 枚半径 2 的圆盘之间", a)
	}
}
