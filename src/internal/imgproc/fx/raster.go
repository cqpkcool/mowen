// 扫描线覆盖率光栅化器：把一组闭合多边形算成每像素 0..=1 的精确面积。
//
// 算法（源:crates/vector/src/raster.rs:1-13 的模块注释）：每一行像素被切成的水平子带，
// 切口落在子带上下沿以及每个落在这一行内部的边端点；活跃边在一个子带内保持从左到右的顺序；
// 沿顺序走一遍并按部件累计绕数，就得出哪些区间在内部（非零或奇偶，再按路径操作折叠）；
// 内部区间的边界边作为「带符号的梯形面积」（边右侧的面积，左边界 +1 / 右边界 −1）累加进
// 每行的单元缓冲，它的前缀和就是每像素被覆盖的精确面积。没有子采样。
//
// 源里 render 在原生平台上按 32 行一条带并行（STRIP/64*1024 那两个阈值），
// 那是调度不是算术：每行都由串行的 render_into 独立算出，Go 侧顺序执行，结果与顺序无关。
package fx

import (
	"math"
	"sort"
)

// residue 覆盖率低于它就是 f32 前缀和的舍入残差，不是面积：
// 远小于半个 16 位台阶（7.6e-6），因此丢掉它对 8 位和 16 位输出都没影响。
// 源:crates/vector/src/raster.rs:20。
const residue float32 = 1e-6

// rasterEdge 一条参与扫描的边。源:crates/vector/src/raster.rs:22-31。
type rasterEdge struct {
	x0   float64 // 上端（y 小的那端）的 x
	y0   float64 // 上端 y
	y1   float64 // 下端 y；恒有 y0 < y1（水平边在这一步就被丢掉了）
	dir  int32   // 原线段向下走（y 增大）为 +1，向上为 −1；绕数就靠它
	comp uint32  // 属于哪个部件
	dxdy float64 // dx/dy，即每单位 y 的 x 变化
}

// xAt 边在给定 y 处的 x。源:crates/vector/src/raster.rs:33-38。
func (e *rasterEdge) xAt(y float64) float64 { return e.x0 + (y-e.y0)*e.dxdy }

// RasterComponent 一个组合步骤：一组按 Rule 填充的多边形，以及它折进结果的方式。
// 源:crates/vector/src/raster.rs:40-45（struct Component）。
type RasterComponent struct {
	Op   PathOp
	Rule FillRule
}

// Rasterizer 编译好的一组多边形，可对任意矩形出覆盖率。源:crates/vector/src/raster.rs:47-58。
type Rasterizer struct {
	edges     []rasterEdge // 按 y0 升序
	comps     []RasterComponent
	inverted  bool
	bounds    [4]float64 // 原始连续包盒 (x0,y0,x1,y1)；hasBounds 为假时无意义
	hasBounds bool
	unionOnly bool // 每个部件都是 Combine 且没有第二个部件：在内部 ⇔ 任一部件在内部
}

// NewRasterizer 建一个空光栅化器：什么都不画，inverted 时画满（最终结果取反）。
// 源:crates/vector/src/raster.rs:61-65。
func NewRasterizer(inverted bool) *Rasterizer {
	return &Rasterizer{inverted: inverted, unionOnly: true}
}

// AddComponent 加入一个部件（一组闭合多边形；开放的输入在这里被隐式闭合）。
//
// 三条留痕的规则：顶点少于 2 个的多边形跳过；非有限顶点跳过；水平边（a.Y == b.Y）丢掉——
// 它们对绕数没有贡献，留着会让 dxdy 除零。包盒对这些被跳过的几何照样更新，
// 因此 pixel_bounds 对「一整条都是水平线」的形状仍然有定义。
// 源:crates/vector/src/raster.rs:67-97。
func (r *Rasterizer) AddComponent(polys [][]Point, op PathOp, rule FillRule) {
	comp := uint32(len(r.comps))
	r.comps = append(r.comps, RasterComponent{Op: op, Rule: rule})
	if op != PathCombine && comp != 0 {
		r.unionOnly = false
	}
	for _, poly := range polys {
		n := len(poly)
		if n < 2 {
			continue
		}
		for i := 0; i < n; i++ {
			a := poly[i]
			b := poly[(i+1)%n]
			if !(isFinite(a.X) && isFinite(a.Y) && isFinite(b.X) && isFinite(b.Y)) {
				continue
			}
			loX, hiX := math.Min(a.X, b.X), math.Max(a.X, b.X)
			loY, hiY := math.Min(a.Y, b.Y), math.Max(a.Y, b.Y)
			if !r.hasBounds {
				r.bounds = [4]float64{loX, loY, hiX, hiY}
				r.hasBounds = true
			} else {
				r.bounds[0] = math.Min(r.bounds[0], loX)
				r.bounds[1] = math.Min(r.bounds[1], loY)
				r.bounds[2] = math.Max(r.bounds[2], hiX)
				r.bounds[3] = math.Max(r.bounds[3], hiY)
			}
			if a.Y == b.Y {
				continue
			}
			p, q, dir := a, b, int32(1)
			if a.Y > b.Y {
				p, q, dir = b, a, -1
			}
			r.edges = append(r.edges, rasterEdge{
				x0: p.X, y0: p.Y, y1: q.Y, dir: dir, comp: comp,
				dxdy: (q.X - p.X) / (q.Y - p.Y),
			})
		}
	}
	sort.SliceStable(r.edges, func(i, j int) bool { return r.edges[i].y0 < r.edges[j].y0 })
}

// PixelBounds 可能被覆盖到的像素范围。源:crates/vector/src/raster.rs:99-109。
//
// 两个回 false 的情形含义不同，别混：没有任何几何（bounds 为空），
// 或者几何整个越过 i32 的上界。inverted 也回 false——那是「整张平面」，由调用方按自己的范围裁。
// 下沿取 floor，上沿取 ceil 再加 1（半开区间因此一定盖住边界像素），上沿饱和在 i32 最大。
func (r *Rasterizer) PixelBounds() (Rect, bool) {
	if r.inverted {
		return Rect{}, false
	}
	if !r.hasBounds {
		return Rect{}, false
	}
	x1 := r.bounds[2]
	y1 := r.bounds[3]
	// 饱和在 i32::MAX：那是能表示的最大的开区间上沿。
	upperX := saturatingCeilI32(x1)
	upperY := saturatingCeilI32(y1)
	rec := Rect{
		X0: floorToI32(r.bounds[0]),
		Y0: floorToI32(r.bounds[1]),
		X1: upperX,
		Y1: upperY,
	}
	if rec.IsEmpty() {
		return Rect{}, false
	}
	return rec, true
}

// FillCoverage 出 rect 内每个像素的覆盖率（0..=1），行主序。源:render()。
// 源:crates/vector/src/raster.rs:147-175（并行那半属于调度，见文件头）。
func (r *Rasterizer) FillCoverage(rect Rect) []float32 {
	w := int(rect.Width())
	h := int(rect.Height())
	out := make([]float32, w*h)
	if w == 0 || h == 0 {
		return out
	}
	r.FillCoverageInto(rect, out)
	return out
}

// FillCoverageInto 顺序地把 rect 渲染进 out（长必须是 Width*Height）。
// 源:crates/vector/src/raster.rs:177-229。
func (r *Rasterizer) FillCoverageInto(rect Rect, out []float32) {
	w := int(rect.Width())
	st := newRowState(len(r.comps), w)
	top := float64(rect.Y0)
	// 边按 y0 升序，next 是第一条还没激活的边。
	next := 0
	for next < len(r.edges) && r.edges[next].y0 < top {
		next++
	}
	for i := 0; i < next; i++ {
		if r.edges[i].y1 > top {
			st.active = append(st.active, i)
		}
	}
	for row := 0; row < int(rect.Height()); row++ {
		y := rect.Y0 + int32(row)
		ya, yb := float64(y), float64(y)+1.0
		kept := st.active[:0]
		for _, i := range st.active {
			if r.edges[i].y1 > ya {
				kept = append(kept, i)
			}
		}
		st.active = kept
		for next < len(r.edges) && r.edges[next].y0 < yb {
			if r.edges[next].y1 > ya {
				st.active = append(st.active, next)
			}
			next++
		}
		for i := range st.acc {
			st.acc[i] = 0
		}
		rowOut := out[row*w : (row+1)*w]
		if len(st.active) == 0 {
			fill := float32(0)
			if r.inverted {
				fill = 1.0
			}
			for i := range rowOut {
				rowOut[i] = fill
			}
			continue
		}
		// 子带的切口：这一行的上下沿，加上落在行内的每个边端点。
		st.cuts = st.cuts[:0]
		st.cuts = append(st.cuts, ya, yb)
		for _, i := range st.active {
			e := &r.edges[i]
			if e.y0 > ya && e.y0 < yb {
				st.cuts = append(st.cuts, e.y0)
			}
			if e.y1 > ya && e.y1 < yb {
				st.cuts = append(st.cuts, e.y1)
			}
		}
		sort.Float64s(st.cuts)
		deduped := st.cuts[:0]
		for _, v := range st.cuts {
			// 和「上一个写进去的值」比，不是和 st.cuts[i−1] 比：原地压缩会提前覆盖读指针后面的格子。
			if len(deduped) == 0 || v != deduped[len(deduped)-1] {
				deduped = append(deduped, v)
			}
		}
		st.cuts = deduped
		for i := 0; i+1 < len(st.cuts); i++ {
			r.band(st.cuts[i], st.cuts[i+1], rect.X0, st, 0)
		}
		// 前缀和即每像素面积；反向边界在 f32 里不会正好抵消，形状右缘之后会留下约 1e-7 的残渣
		//（那是第 2537 号问题的成因），连同 NaN 一起 snapped 成 0。
		sum := float32(0)
		for i := range rowOut {
			sum += st.acc[i]
			if sum >= residue {
				rowOut[i] = minF32(sum, 1.0)
			} else {
				rowOut[i] = 0
			}
		}
	}
}

// inside 给定各部件的绕数，组合后的形状是否覆盖这一点。
// 源:crates/vector/src/raster.rs:115-141。
func (r *Rasterizer) inside(wind []int32, unionCount int32) bool {
	if r.unionOnly {
		return (unionCount > 0) != r.inverted
	}
	acc := false
	for i, c := range r.comps {
		v := wind[i] != 0
		if c.Rule == FillEvenOdd {
			v = wind[i]&1 != 0
		}
		// Photoshop 恒把第一个部件当 Combine 执行。
		op := c.Op
		if i == 0 {
			op = PathCombine
		}
		switch op {
		case PathCombine, PathJoin:
			// Join 部件（只有手工构造才会走到这里）与前面合并。
			acc = acc || v
		case PathSubtract:
			acc = acc && !v
		case PathIntersect:
			acc = acc && v
		case PathExclude:
			acc = acc != v
		}
	}
	return acc != r.inverted
}

// compInside 单个部件按自己的绕数规则是否在内部。源:crates/vector/src/raster.rs:142-146。
func (r *Rasterizer) compInside(comp int, w int32) bool {
	if r.comps[comp].Rule == FillEvenOdd {
		return w&1 != 0
	}
	return w != 0
}

// band 累加当前这一行的子带 [a, b)。源:crates/vector/src/raster.rs:231-296。
func (r *Rasterizer) band(a, b float64, x0 int32, st *rowState, depth int) {
	if b-a <= 1e-12 {
		return
	}
	st.band = st.band[:0]
	mid := 0.5 * (a + b)
	for _, i := range st.active {
		e := &r.edges[i]
		if e.y0 <= mid && e.y1 >= mid {
			xa, xb := e.xAt(a), e.xAt(b)
			st.band = append(st.band, bandEdge{xa: xa, xb: xb, xm: 0.5 * (xa + xb), idx: i})
		}
	}
	if len(st.band) == 0 {
		if r.inverted {
			addFull(&st.acc, b-a)
		}
		return
	}
	sort.SliceStable(st.band, func(i, j int) bool { return st.band[i].xm < st.band[j].xm })
	// 在子带的上沿或下沿出现了顺序颠倒，说明有两条边在这段里交叉：在那里劈开，
	// 让每一块内部顺序恒定。
	if depth < 24 {
		for k := 1; k < len(st.band); k++ {
			p, q := st.band[k-1], st.band[k]
			top := p.xa - q.xa
			bot := p.xb - q.xb
			if top > 1e-9 || bot > 1e-9 {
				// (p − q)(y) = 0 的交叉处；对 y 是线性的。
				t := 0.5
				if math.Abs(top-bot) > 1e-15 {
					t = top / (top - bot)
				}
				yy := a + (b-a)*clampF64(t, 0.0, 1.0)
				if yy <= a+1e-9 || yy >= b-1e-9 {
					yy = mid
				}
				r.band(a, yy, x0, st, depth+1)
				r.band(yy, b, x0, st, depth+1)
				return
			}
		}
	}
	for i := range st.wind {
		st.wind[i] = 0
	}
	unionCount := int32(0)
	inside := r.inverted
	if inside {
		addFull(&st.acc, b-a)
	}
	for k := 0; k < len(st.band); k++ {
		be := st.band[k]
		e := &r.edges[be.idx]
		c := int(e.comp)
		if r.unionOnly {
			was := r.compInside(c, st.wind[c])
			st.wind[c] += e.dir
			now := r.compInside(c, st.wind[c])
			n := int32(0)
			if now {
				n = 1
			}
			o := int32(0)
			if was {
				o = 1
			}
			unionCount += n - o
		} else {
			st.wind[c] += e.dir
		}
		now := r.inside(st.wind, unionCount)
		if now != inside {
			w := 1.0
			if !now {
				w = -1.0
			}
			drawCoverage(&st.acc, x0, be.xa, a, be.xb, b, w)
			inside = now
		}
	}
}

// bandEdge 子带里的一条边：上下沿的 x、两者均值（用来排序）以及边的下标。
// 源:crates/vector/src/raster.rs:299-306。
type bandEdge struct {
	xa, xb, xm float64
	idx        int
}

// rowState 一行扫描的复用状态。源:crates/vector/src/raster.rs:308-320。
type rowState struct {
	active []int     // 当前行活跃的边下标
	cuts   []float64 // 子带切口
	band   []bandEdge
	wind   []int32 // 每个部件的绕数；长度取 max(comps,1)
	acc    []float32
}

// newRowState 建一行状态；acc 有 width+1 格，多出来的那一格接住越过右界的溢出。
func newRowState(comps, width int) *rowState {
	if comps < 1 {
		comps = 1
	}
	return &rowState{wind: make([]int32, comps), acc: make([]float32, width+1)}
}

// addFull 整行都被覆盖（边界落在矩形左侧之外）。源:crates/vector/src/raster.rs:323-326。
func addFull(acc *[]float32, h float64) { (*acc)[0] += float32(h) }

// drawCoverage 把「线段 (xa,ya)→(xb,yb) 右侧的面积」乘上 w 累进单元缓冲，
// 0 号单元对应列 x0。子像素的那一段按整数列边界劈开：h_of 给出每单位 x 的垂直跨度，
// 近乎竖直的边（dx ≤ 1e-12）只按小数部分在 ci 与 ci+1 两格之间分。
// 完全落在矩形左边的部分整列计入 acc[0]。
// 源:crates/vector/src/raster.rs:328-380。
func drawCoverage(acc *[]float32, x0 int32, xa, ya, xb, yb, w float64) {
	cells := *acc
	width := float64(len(cells) - 1)
	left := float64(x0)
	// 换算成矩形内相对 x。
	ua, ub := xa-left, xb-left
	dy := yb - ya
	if dy <= 0.0 {
		return
	}
	// 按 x 排序：要紧的是每单位 x 的垂直跨度。
	if ua > ub {
		ua, ub = ub, ua
	}
	dx := ub - ua
	hOf := func(u0, u1 float64) float64 {
		if dx > 1e-12 {
			return dy * (u1 - u0) / dx
		}
		return dy
	}
	// 落在矩形左边的部分：每一列都全覆盖。
	if ua < 0.0 {
		cut := math.Min(ub, 0.0)
		cells[0] += float32(w * hOf(ua, cut))
		if ub <= 0.0 {
			return
		}
		ua = 0.0
	}
	if ua >= width {
		return
	}
	end := math.Min(ub, width)
	if dx <= 1e-12 {
		c := math.Floor(ua)
		f := ua - c
		ci := int(c)
		cells[ci] += float32(w * dy * (1.0 - f))
		cells[ci+1] += float32(w * dy * f)
		return
	}
	u := ua
	for u < end {
		c := math.Floor(u)
		v := math.Min(c+1.0, end)
		h := hOf(u, v)
		m := 0.5*(u+v) - c
		ci := int(c)
		cells[ci] += float32(w * h * (1.0 - m))
		cells[ci+1] += float32(w * h * m)
		if v <= u {
			break
		}
		u = v
	}
}

// satI32 连续坐标折成 int32，逐位照抄 Rust 的饱和浮点→整数转换：越界停在端点，
// NaN 折成 0，界内按截断（取整由调用方先做 floor/ceil）。
// Go 的 float→int 越界转换是实现定义的（实际会绕成负数），不自己饱和就会把
// 「整条形状越过 i32 上界」误报成「覆盖了一个巨大的负坐标范围」。
func satI32(v float64) int32 {
	if math.IsNaN(v) {
		return 0
	}
	if v >= float64(math.MaxInt32) {
		return math.MaxInt32
	}
	if v <= float64(math.MinInt32) {
		return math.MinInt32
	}
	return int32(v)
}

// floorToI32 下沿：向下取整后饱和转换。源:crates/vector/src/raster.rs:107 的 `x0.floor() as i32`。
func floorToI32(v float64) int32 { return satI32(math.Floor(v)) }

// saturatingCeilI32 上沿：向上取整后转换、再饱和地加 1（开区间上沿能表示的最大值就是 i32::MAX）。
// 源:crates/vector/src/raster.rs:107 的 `(x1.ceil() as i32).saturating_add(1)`。
func saturatingCeilI32(v float64) int32 { return satAdd32(satI32(math.Ceil(v)), 1) }

func isFinite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func minF32(a, b float32) float32 {
	if a < b {
		return a
	}
	return b
}
