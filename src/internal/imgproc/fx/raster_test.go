// 扫描线光栅化器的判据：逐条抄自 photocraft 自己的 Rust 测试（crates/vector/src/raster.rs:382-461），
// 期望值是那边跑出来的数，不是我按规范重述的数。
package fx

import (
	"math"
	"testing"
)

// squarePoly 边长 s 的正方形闭合折线。源:raster.rs 测试夹具 square()。
func squarePoly(x, y, s float64) []Point {
	return []Point{{X: x, Y: y}, {X: x + s, Y: y}, {X: x + s, Y: y + s}, {X: x, Y: y + s}}
}

// sumCov 覆盖率之和，即像素面积。源:raster.rs 测试夹具 sum()。
func sumCov(v []float32) float64 {
	sum := 0.0
	for _, x := range v {
		sum += float64(x)
	}
	return sum
}

// TestAxisAlignedSquareExact 轴对齐小正方形：面积精确、半个像素那种边角按精确面积给、
// 完全在形状外的像素必须是 0。源:raster.rs:396-405。
func TestAxisAlignedSquareExact(t *testing.T) {
	r := NewRasterizer(false)
	r.AddComponent([][]Point{squarePoly(2.25, 3.5, 4.0)}, PathCombine, FillNonZero)
	c := r.FillCoverage(NewRect(0, 0, 10, 10))
	if math.Abs(sumCov(c)-16.0) > 1e-4 {
		t.Errorf("面积 %v，应为 16", sumCov(c))
	}
	if math.Abs(float64(c[3*10+2])-0.75*0.5) > 1e-5 {
		t.Errorf("左上角那格 %v，应为 0.375", c[3*10+2])
	}
	if math.Abs(float64(c[5*10+4])-1.0) > 1e-6 {
		t.Errorf("内部那格 %v，应为 1", c[5*10+4])
	}
	if c[0] != 0.0 {
		t.Errorf("(0,0) 应为 0，实得 %v", c[0])
	}
}

// TestClippedRectMatchesFullRender 同一条边裁出来和整幅渲染逐格一致（渲染与矩形起点无关），
// 且三角形总面积等于鞋带公式。源:raster.rs:407-423。
func TestClippedRectMatchesFullRender(t *testing.T) {
	r := NewRasterizer(false)
	r.AddComponent([][]Point{{NewPoint(1.3, 0.7), NewPoint(17.9, 5.2), NewPoint(8.1, 19.6)}}, PathCombine, FillNonZero)
	full := r.FillCoverage(NewRect(0, 0, 20, 20))
	part := r.FillCoverage(NewRect(7, 4, 13, 15))
	for y := int32(4); y < 15; y++ {
		for x := int32(7); x < 13; x++ {
			a := full[y*20+x]
			b := part[(y-4)*6+(x-7)]
			if math.Abs(float64(a-b)) > 1e-5 {
				t.Fatalf("%d,%d: %v vs %v（裁一块和整幅画不一致）", x, y, a, b)
			}
		}
	}
	area := 0.5 * math.Abs((17.9-1.3)*(19.6-0.7)-(8.1-1.3)*(5.2-0.7))
	if math.Abs(sumCov(full)-area) > 1e-3 {
		t.Errorf("面积 %v，鞋带公式给 %v", sumCov(full), area)
	}
}

// TestInvertedEmptyIsFull 反向且没有任何几何 ⇒ 整幅都是 1。源:raster.rs:425-429。
func TestInvertedEmptyIsFull(t *testing.T) {
	r := NewRasterizer(true)
	for i, v := range r.FillCoverage(NewRect(0, 0, 4, 4)) {
		if v != 1.0 {
			t.Fatalf("第 %d 格 %v，反向空集应全是 1", i, v)
		}
	}
}

// TestPixelBoundsClipUpperEdgeAtI32Max 越过 i32 上界的边饱和在 i32::MAX：
// 报出来的矩形必须仍然非空、且不会拿去当分配尺寸。
// 源:raster.rs:431-443（那半条 coverage_surface 的瓦片判据属渲染层，这里量的是同一条算术：
// 裁到普通文档区域后一格都不该被写）。
func TestPixelBoundsClipUpperEdgeAtI32Max(t *testing.T) {
	r := NewRasterizer(false)
	max := float64(math.MaxInt32)
	r.AddComponent([][]Point{squarePoly(max-2.0, max-2.0, 4.0)}, PathCombine, FillNonZero)
	got, ok := r.PixelBounds()
	want := NewRect(math.MaxInt32-2, math.MaxInt32-2, math.MaxInt32, math.MaxInt32)
	if !ok || got != want {
		t.Fatalf("pixel_bounds 得 %v/%v，应为 %+v", got, ok, want)
	}
	// 裁到 (0,0,8,8)：那枚正方形整个在外面，一格都不该有覆盖。
	c := r.FillCoverage(NewRect(0, 0, 8, 8))
	if sumCov(c) != 0.0 {
		t.Errorf("极端坐标的矩形被裁到普通区域后仍有覆盖 %v", sumCov(c))
	}
}

// TestPixelBoundsBeyondI32MaxAreEmpty 整条几何越过 i32::MAX ⇒ 回 false（不是回一个巨大矩形）。
// 这条钉的就是 Go 的 float→int 绕回：不做饱和转换会得到 X0<0 的「巨大」矩形。
// 源:raster.rs:445-452。
func TestPixelBoundsBeyondI32MaxAreEmpty(t *testing.T) {
	r := NewRasterizer(false)
	max := float64(math.MaxInt32)
	r.AddComponent([][]Point{squarePoly(max+10.0, max+10.0, 4.0)}, PathCombine, FillNonZero)
	if _, ok := r.PixelBounds(); ok {
		t.Fatalf("越过 i32 上界的几何应报没有像素范围")
	}
}

// TestPixelBoundsKeepNormalBoundaryRounding 正常坐标下沿取 floor、上沿取 ceil 再 +1。
// 源:raster.rs:454-460。
func TestPixelBoundsKeepNormalBoundaryRounding(t *testing.T) {
	r := NewRasterizer(false)
	r.AddComponent([][]Point{squarePoly(1.0, 2.0, 3.0)}, PathCombine, FillNonZero)
	got, ok := r.PixelBounds()
	if !ok || got != NewRect(1, 2, 5, 6) {
		t.Fatalf("pixel_bounds 得 %v/%v，应为 {1 2 5 6}", got, ok)
	}
}

// TestHorizontalOnlyShapeHasBoundsButNoArea 全是水平边的形状：边全被丢掉（它们不贡献绕数），
// 但包盒照样更新——所以 pixel_bounds 有定义，而面积为 0。这条是 AddComponent 里
// 「先更新 bounds 再 continue」那个顺序的判据，把它写成先 continue 就会红。
// 源:crates/vector/src/raster.rs:67-97。
func TestHorizontalOnlyShapeHasBoundsButNoArea(t *testing.T) {
	r := NewRasterizer(false)
	r.AddComponent([][]Point{{NewPoint(2.0, 3.0), NewPoint(9.0, 3.0)}}, PathCombine, FillNonZero)
	got, ok := r.PixelBounds()
	if !ok || got != NewRect(2, 3, 10, 4) {
		t.Fatalf("pixel_bounds 得 %v/%v，应为 {2 3 10 4}", got, ok)
	}
	if sumCov(r.FillCoverage(NewRect(0, 0, 12, 6))) != 0.0 {
		t.Errorf("一条水平线应画出零面积")
	}
}

// TestNonFiniteGeometryContributesNothing 非有限顶点参与的边整条跳过，连包盒都不污染：
// 同一次 AddComponent 里一块正常的正方形加一块全是 NaN 的多边形，面积仍只有 16，
// pixel_bounds 仍只有那 6×6 的范围。判据钉的是源里「先查有限、再更新 bounds」的顺序，
// 把两步调换就会报出一个覆盖 NaN 坐标的巨大矩形。
// 源:crates/vector/src/raster.rs:79-94。
func TestNonFiniteGeometryContributesNothing(t *testing.T) {
	r := NewRasterizer(false)
	nan := []Point{{X: math.NaN(), Y: math.NaN()}, {X: math.Inf(1), Y: 0}, {X: 0, Y: math.Inf(-1)}}
	r.AddComponent([][]Point{squarePoly(2.0, 2.0, 4.0), nan}, PathCombine, FillNonZero)
	c := r.FillCoverage(NewRect(0, 0, 8, 8))
	if math.Abs(sumCov(c)-16.0) > 1e-4 {
		t.Errorf("面积 %v，应为 16", sumCov(c))
	}
	got, ok := r.PixelBounds()
	// 上沿是开区间：覆盖 [2,6] 的形状要报出 7，那条 +1 在 pixel_bounds 里是承重的。
	if !ok || got != NewRect(2, 2, 7, 7) {
		t.Fatalf("pixel_bounds 得 %v/%v，应为 {2 2 7 7}（NaN 那组点不该进包盒）", got, ok)
	}
}
