// 矢量光栅化的对外出口：把路径编译成光栅化器、把路径与描边算成每像素覆盖率。
//
// 这一档只做几何，不做颜色：Coverage 出来的是「每像素覆盖多少」，取哪种颜料、怎么落进图层，
// 住在同包的 paint.go（Paint 的实色/渐变两支、RenderShapeRGBA 的填色+描色）与 blend.go/compose.go。
// 源里对应 crates/vector/src/lib.rs 的 CompiledShape::render_rgba——那一支剩下的
// gradient_t / sample_stops / dither 已随渐变族落进本包（paint.go），图案（Fill::Pattern）未移植。
// 源:crates/vector/src/lib.rs:42-79、:480-496、:524-531。
package fx

import "math"

// FillRasterizer 编译路径的填充区域：每条子路径各自成一个部件（按路径自己的 FillRule 填），
// 再按子路径操作依次折叠；开放的子路径在这里隐式闭合。
// 源:crates/vector/src/lib.rs:42-51。
func FillRasterizer(path *Path, tol float64) *Rasterizer {
	r := NewRasterizer(path.Inverted)
	for _, comp := range path.Components() {
		polys := make([][]Point, 0, comp[1]-comp[0])
		for i := comp[0]; i < comp[1]; i++ {
			polys = append(polys, FlattenSubpath(path.Subpaths[i], tol).Pts)
		}
		r.AddComponent(polys, path.EffectiveOp(comp[0]), path.FillRule)
	}
	return r
}

// StrokeRasterizer 编译路径的描边轮廓（所有子路径，一个非零绕数部件）。
//
// 描边能容许比填充更粗的压平：偏移曲线本身就把弦高误差藏起来了，
// 所以容差取 min(4·tol, max(width,0.01)·0.1) 再保底 1e-3。
// 源:crates/vector/src/lib.rs:53-61。
func StrokeRasterizer(path *Path, style *StrokeStyle, tol float64) *Rasterizer {
	eff := math.Max(math.Min(tol*4.0, math.Max(style.Width, 0.01)*0.1), 1e-3)
	lines := FlattenPath(*path, eff)
	polys := StrokePolygons(lines, style, tol)
	r := NewRasterizer(false)
	r.AddComponent(polys, PathCombine, FillNonZero)
	return r
}

// PathCoverage rect 内每个像素的填充覆盖率（0..=1），行主序。源:crates/vector/src/lib.rs:76-79。
func PathCoverage(path *Path, rect Rect) []float32 {
	return FillRasterizer(path, DefaultTolerance).FillCoverage(rect)
}

// StrokeCoverage rect 内每个像素的描边覆盖率（0..=1），居中落位。
// 源:crates/vector/src/tests.rs 的 stroke_area()（tests 里的取数方式，非产品码）。
func StrokeCoverage(path *Path, style *StrokeStyle, rect Rect) []float32 {
	return StrokeRasterizer(path, style, DefaultTolerance).FillCoverage(rect)
}

// StrokeAlignedCoverage 按 StrokeAlign 落位的描边覆盖率。
//
// 源里的规则（crates/vector/src/lib.rs:480-496 与 :524-531）：内/外描边不是另一套偏移算法，
// 而是「双倍宽的居中笔画」被填充面积裁——inside 乘填充覆盖，outside 乘 1−填充覆盖。
// 只有子路径全部闭合时才这么做；有开放子路径时 align 整个忽略（描边保持居中）。
// 返回的覆盖率就是源里 render_rgba 里那个 `cov`：它乘上颜料 alpha 后才是最终 alpha，
// 而实色不透明颜料下两者相等，所以面积类判据可以直接量它。
func StrokeAlignedCoverage(path *Path, style *StrokeStyle, align StrokeAlign, rect Rect) []float32 {
	allClosed := true
	for i := range path.Subpaths {
		if !path.Subpaths[i].Closed {
			allClosed = false
			break
		}
	}
	st := *style
	var clip *Rasterizer
	inside := false
	if allClosed && align != AlignCenter {
		st.Width *= 2.0
		clip = FillRasterizer(path, DefaultTolerance)
		inside = align == AlignInside
	}
	cov := StrokeRasterizer(path, &st, DefaultTolerance).FillCoverage(rect)
	if clip == nil {
		return cov
	}
	f := clip.FillCoverage(rect)
	for i := range cov {
		if inside {
			cov[i] *= f[i]
		} else {
			cov[i] *= 1.0 - f[i]
		}
	}
	return cov
}
