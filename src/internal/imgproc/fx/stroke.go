// 描边几何：一条笔画是「每段一个四边形 + 每个折角一个楔形 + 每个开放端一个端帽」的并集。
// 每一块都按正定向（面积为正）输出，所以把它们一起用非零绕数填充，就得到精确的并集，
// 不需要真的去算偏移曲线。虚线先按弧长把压平后的折线切成若干小段，再逐段描边。
// 源:crates/vector/src/stroke.rs:1-4。
//
// 单位口径（承重）：这一档的 Width / Dashes / DashOffset 全是文档像素。模型层里
// 「虚线长度与偏移是宽度的倍数」，换算发生在 stroke_style()（源:crates/vector/src/lib.rs:64-74），
// 也就是请求适配层——把那份换算再抄一遍到这儿，虚线周期就会被乘两次宽度。
package fx

import (
	"errors"
	"math"
)

// StrokeStyle 描边的几何参数。源:crates/vector/src/stroke.rs:11-21。
type StrokeStyle struct {
	Width      float64   // 笔画宽度（像素）；<=0、非有限都不画
	Cap        LineCap   // 开放端点的收尾；零值 CapButt
	Join       LineJoin  // 折角的连接方式；零值 JoinMiter
	MiterLimit float64   // 斜接上限，单位是「宽度的倍数」（斜接长 / 宽，与 SVG 同义）；缺省 4.0
	Dashes     []float64 // 虚线图案 on,off,on,off…（像素）；空 = 实线
	DashOffset float64   // 图案起始相位（像素），可为负
}

// DefaultStrokeStyle 源里 Default impl 的那组值。源:crates/vector/src/stroke.rs:23-27。
func DefaultStrokeStyle() StrokeStyle {
	return StrokeStyle{Width: 1.0, Cap: CapButt, Join: JoinMiter, MiterLimit: 4.0, Dashes: nil, DashOffset: 0.0}
}

// Validate 描边参数的取值域检查（系统边界：参数来自模型）。
//
// 这是源里 ShapeStroke::validate（crates/doc/src/vector.rs:269-289）的像素版，逐条对应，
// 只有一处口径不同：源里 dashes 与 dash_offset 以「宽度」计价（10000 段、±1000000 偏移），
// 这一档按像素计价，因此三条长度上限统一成与坐标同一条的 ±1000000 像素。
// opacity 不在这一档（它属于形状层，不是几何），由形状层自己校验。
// 源:crates/doc/src/vector.rs:269-289。
func (s StrokeStyle) Validate() error {
	if !isFinite(s.Width) || s.Width < 0.0 || s.Width > MaxShapeCoord {
		return errors.New("描边宽度必须有限且在 0 到 1000000 像素之间")
	}
	if !isFinite(s.MiterLimit) || s.MiterLimit < 1.0 || s.MiterLimit > 500.0 {
		return errors.New("斜接上限必须在 1 到 500 之间")
	}
	// 源里偏移量的上限是 ±1000000 个宽度且不看有没有虚线（crates/doc/src/vector.rs:279），
	// 这里按像素计价就与坐标、虚线段共用同一条 ±1000000 的上限。
	if !isFinite(s.DashOffset) || math.Abs(s.DashOffset) > MaxShapeCoord {
		return errors.New("虚线偏移必须有限且在 ±1000000 像素之内")
	}
	if len(s.Dashes) > 32 {
		return errors.New("虚线图案最多 32 段")
	}
	total := 0.0
	for _, d := range s.Dashes {
		// 源里每段的上限写作 10000 个宽度（crates/doc/src/vector.rs:282）。这一档按像素计价，
		// 拿 10000·Width 当上限会在 Width=0 时把所有正数都判非法（而零宽笔画本来什么都不画），
		// 所以用与坐标同一条的 1000000 像素上限——被限制的仍然是「工作量」，不是某个单位下的数值。
		if !isFinite(d) || d < 0.0 || d > MaxShapeCoord {
			return errors.New("虚线段的长度必须有限且在 0 到 1000000 像素之间")
		}
		total += d
	}
	// 源里 0.01 个宽度 ⇒ 这里是 0.01·Width 像素；乘出来正好是「图案总长不能短到没一个像素」。
	if len(s.Dashes) > 0 && total < 0.01*s.Width {
		return errors.New("虚线图案总长至少为宽度的 0.01 倍")
	}
	return nil
}

// vecSub 向量差。源:crates/vector/src/stroke.rs:31-33。
func vecSub(a, b Point) Point { return Point{X: a.X - b.X, Y: a.Y - b.Y} }

// vecAdd 向量和。源:crates/vector/src/stroke.rs:34。
func vecAdd(a, b Point) Point { return Point{X: a.X + b.X, Y: a.Y + b.Y} }

// vecMul 数乘。源:crates/vector/src/stroke.rs:35-37。
func vecMul(a Point, k float64) Point { return Point{X: a.X * k, Y: a.Y * k} }

// vecLen 模长；走 Hypot 因此极大/极小不溢出。源:crates/vector/src/stroke.rs:38-40。
func vecLen(a Point) float64 { return math.Hypot(a.X, a.Y) }

// vecNorm 单位化；模长为 0 时回零向量（源里就是这么退化的，不是错误）。
// 源:crates/vector/src/stroke.rs:41-44。
func vecNorm(a Point) Point {
	l := vecLen(a)
	if l > 0.0 {
		return Point{X: a.X / l, Y: a.Y / l}
	}
	return Point{}
}

// vecPerp y 向下坐标系里的左法向。源:crates/vector/src/stroke.rs:45-48。
//
// 是 (y, −x) 不是 (−y, x)：取反会把左右两侧整个对调，于是内描边变成外描边、
// 折角的「外侧」挑到内侧，而图形看起来仍然像一条笔画。
func vecPerp(a Point) Point { return Point{X: a.Y, Y: -a.X} }

// vecCross 叉积 z 分量；在 y 向下坐标系里 >0 表示从左条边「向右转」。
// 源:crates/vector/src/stroke.rs:49-51。
func vecCross(a, b Point) float64 { return a.X*b.Y - a.Y*b.X }

// vecDot 点积。源:crates/vector/src/stroke.rs:52-54。
func vecDot(a, b Point) float64 { return a.X*b.X + a.Y*b.Y }

// signedArea 闭合多边形的有向面积（鞋带公式）。y 向下因此屏幕上顺时针的环面积为正。
// 源:crates/vector/src/stroke.rs:56-61。
func signedArea(p []Point) float64 {
	n := len(p)
	if n == 0 {
		return 0.0
	}
	sum := 0.0
	for i := 0; i < n; i++ {
		sum += vecCross(p[i], p[(i+1)%n])
	}
	return sum * 0.5
}

// emitPoly 收下一块多边形：面积小于 1e-12 的退化块丢掉，负定向的翻向。
// 源里靠这一点保证「所有块都是正定向」，非零填充才等于并集。
// 源:crates/vector/src/stroke.rs:63-73。
func emitPoly(out *[][]Point, poly []Point) {
	a := signedArea(poly)
	if math.Abs(a) < 1e-12 {
		return
	}
	if a < 0.0 {
		for i, j := 0, len(poly)-1; i < j; i, j = i+1, j-1 {
			poly[i], poly[j] = poly[j], poly[i]
		}
	}
	*out = append(*out, poly)
}

// clampF64 夹到 [lo, hi]，写法逐字对齐 Rust 的 f64::clamp：只比大小，
// NaN 两次比较都为 false 于是原样返回（oracle 实测：f32::clamp 遇 NaN 不 panic、不贴边）。
// 本包调用点的入参都先过非有限检查，拿不到 NaN；NaN 传到这里时也保持「脏就脏到底」，
// 不被悄悄洗成 lo——那会让下游按一个并不存在的合法值继续算。
// 源:std f64::clamp。
func clampF64(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// arcStep 每步的最大圆心角，让半径 r 的圆弧弦高不超过 tol。
// 弦高 = r(1 − cos(θ/2)) ≤ tol ⇒ θ ≤ 2·acos(1 − tol/r)。
// r ≤ tol 时整段四分之一圆都够；结果再夹在 [0.01, π/2]。
// 源:crates/vector/src/stroke.rs:75-81。
func arcStep(r, tol float64) float64 {
	if r <= tol {
		return math.Pi / 2.0
	}
	return clampF64(2.0*math.Acos(clampF64(1.0-tol/r, -1.0, 1.0)), 0.01, math.Pi/2.0)
}

// areaRadius 用 step 弧度切圆时，顶点所在的半径：让每块扇形三角形的面积等于真扇形的面积，
// 于是圆头与圆角在任意细分程度下面积都精确（弦切掉的那块由外移的顶点补回来）。
// 源:crates/vector/src/stroke.rs:83-87。
func areaRadius(r, step float64) float64 {
	if step < 1e-9 {
		return r
	}
	return r * math.Sqrt(step/math.Sin(step))
}

// circlePolygon 半径 r 的内接正多边形（近似圆）。段数按 arcStep 定，最少 8 段。
//
// arcStep 恒在 [0.01, π/2]，因此 TAU/arcStep 落在 [4, 629]：这个 float→int 转换不会越界，
// 不需要像 pieces() 那样先饱和。
// 源:crates/vector/src/stroke.rs:89-98。
func circlePolygon(c Point, r, tol float64) []Point {
	n := int(math.Ceil((2.0 * math.Pi) / arcStep(r, tol)))
	if n < 8 {
		n = 8
	}
	rr := areaRadius(r, (2.0*math.Pi)/float64(n))
	pts := make([]Point, n)
	for i := 0; i < n; i++ {
		a := (2.0 * math.Pi) * float64(i) / float64(n)
		pts[i] = Point{X: c.X + rr*math.Cos(a), Y: c.Y + rr*math.Sin(a)}
	}
	return pts
}

// StrokePolygons 给出 lines 的描边块，填它们（非零绕数）即笔画本身。
//
// 四道闸门：宽度非正/非有限、斜接上限非有限或小于 1 都直接回空（源里 miter_limit < 1
// 会让「超限退化成斜接」的判断永远不成立，等于静默画成尖角）；含非有限点的折线整条跳过。
// 源:crates/vector/src/stroke.rs:100-119。
func StrokePolygons(lines []Polyline, style *StrokeStyle, tol float64) [][]Point {
	var out [][]Point
	if style.Width <= 0.0 || !isFinite(style.Width) || !isFinite(style.MiterLimit) || style.MiterLimit < 1.0 {
		return out
	}
	for li := range lines {
		pl := &lines[li]
		bad := false
		for _, p := range pl.Pts {
			if !isFinite(p.X) || !isFinite(p.Y) {
				bad = true
				break
			}
		}
		if bad {
			continue
		}
		if len(style.Dashes) > 0 {
			for _, dash := range DashPolyline(pl, style.Dashes, style.DashOffset) {
				d := dash
				strokeOne(&d, style, tol, &out)
			}
			continue
		}
		strokeOne(pl, style, tol, &out)
	}
	return out
}

// strokeOne 一条折线的描边块：带状四边形 + 折角楔形 + 开放端端帽。
// 源:crates/vector/src/stroke.rs:121-225。
func strokeOne(pl *Polyline, style *StrokeStyle, tol float64, out *[][]Point) {
	hw := style.Width * 0.5
	// 丢弃连续重合的点，保留结点标记（源里越界下标当作 true）。
	var pts []Point
	var knot []bool
	for i, p := range pl.Pts {
		if len(pts) > 0 && vecLen(vecSub(p, pts[len(pts)-1])) < 1e-9 {
			continue
		}
		pts = append(pts, p)
		k := true
		if i < len(pl.Knot) {
			k = pl.Knot[i]
		}
		knot = append(knot, k)
	}
	closed := pl.Closed
	if closed && len(pts) > 1 && vecLen(vecSub(pts[0], pts[len(pts)-1])) < 1e-9 {
		pts = pts[:len(pts)-1]
		knot = knot[:len(knot)-1]
	}
	if len(pts) < 3 {
		closed = false
	}
	if len(pts) == 0 {
		return
	}
	if len(pts) == 1 {
		// 一个点：只有圆头和方头画得出东西（平头是零面积）。
		c := pts[0]
		switch style.Cap {
		case CapRound:
			emitPoly(out, circlePolygon(c, hw, tol))
		case CapSquare:
			emitPoly(out, []Point{
				{X: c.X - hw, Y: c.Y - hw}, {X: c.X + hw, Y: c.Y - hw},
				{X: c.X + hw, Y: c.Y + hw}, {X: c.X - hw, Y: c.Y + hw},
			})
		case CapButt:
		}
		return
	}
	n := len(pts)
	segs := n - 1
	if closed {
		segs = n
	}
	dir := func(i int) Point { return vecNorm(vecSub(pts[(i+1)%n], pts[i])) }
	segLen := func(i int) float64 { return vecLen(vecSub(pts[(i+1)%n], pts[i])) }
	// 一个顶点「延续同一条带状物」（不单独发折角块）当它是压平点、转角小于 25°，
	// 且内侧偏移不会折回来；或者是真结点而路径在这里确实是直的。
	// 源:crates/vector/src/stroke.rs:158-175。
	cosSmooth := math.Cos(25.0 * math.Pi / 180.0)
	smooth := func(j int) bool {
		if j == 0 || (!closed && j == n-1) {
			return false
		}
		i0, i1 := (j+n-1)%n, j
		d := vecDot(dir(i0), dir(i1))
		if knot[j] {
			return d > 1.0-1e-12
		}
		if d < cosSmooth {
			return false
		}
		tanHalf := math.Sqrt(clampF64((1.0-d)/(1.0+d), 0.0, math.Inf(1)))
		return hw*tanHalf < 0.5*minF64(segLen(i0), segLen(i1))
	}
	var left, right []Point
	notClosed := 0
	if !closed {
		notClosed = 1
	}
	for i := 0; i < segs; i++ {
		a := pts[i]
		b := pts[(i+1)%n]
		nrm := vecMul(vecPerp(dir(i)), hw)
		if len(left) == 0 {
			left = append(left, vecAdd(a, nrm))
			right = append(right, vecSub(a, nrm))
		}
		j := (i + 1) % n
		if i+1 < segs+notClosed && smooth(j) {
			// 两段的中线偏移在 v ± 角平分线·hw/cos(θ/2) 处相交，直接接上去即可。
			n2 := vecMul(vecPerp(dir(j)), hw)
			bis := vecNorm(vecAdd(nrm, n2))
			cosHalf := math.Sqrt(clampF64((1.0+vecDot(dir(i), dir(j)))*0.5, 1e-9, math.Inf(1)))
			off := vecMul(bis, hw/cosHalf)
			left = append(left, vecAdd(b, off))
			right = append(right, vecSub(b, off))
			continue
		}
		left = append(left, vecAdd(b, nrm))
		right = append(right, vecSub(b, nrm))
		poly := make([]Point, 0, len(left)+len(right))
		poly = append(poly, left...)
		for k := len(right) - 1; k >= 0; k-- {
			poly = append(poly, right[k])
		}
		emitPoly(out, poly)
		left = left[:0]
		right = right[:0]
		isJoin := closed || j != n-1
		if isJoin {
			prev := pts[i]
			v := pts[j]
			next := pts[(j+1)%n]
			d1 := vecNorm(vecSub(v, prev))
			d2 := vecNorm(vecSub(next, v))
			// 压平点用尖角（那是光滑曲线的真实偏移），除非请求的就是圆角；
			// 斜角只在真结点处生效。斜接上限也只在真结点生效。
			join := JoinMiter
			if knot[j] {
				join = style.Join
			}
			if style.Join == JoinRound {
				join = JoinRound
			}
			miterLimit := math.Inf(1)
			if knot[j] {
				miterLimit = minF64(style.MiterLimit, 500.0)
			}
			joinPiece(v, d1, d2, hw, join, miterLimit, tol, out)
		}
	}
	if !closed {
		d0 := vecNorm(vecSub(pts[1], pts[0]))
		d1 := vecNorm(vecSub(pts[n-1], pts[n-2]))
		capPiece(pts[0], vecMul(d0, -1.0), hw, style.Cap, tol, out)
		capPiece(pts[n-1], d1, hw, style.Cap, tol, out)
	}
}

// joinPiece 发出折角 v 处外侧那块多边形。d1 是进入方向、d2 是离开方向（都已单位化）。
//
// 「外侧」由叉积定：y 向下时 c > 0 是向右转，被打开的是左法向那一侧（s = +1）。
// 源:crates/vector/src/stroke.rs:227-281。
func joinPiece(v, d1, d2 Point, hw float64, join LineJoin, miterLimit, tol float64, out *[][]Point) {
	c := vecCross(d1, d2)
	d := vecDot(d1, d2)
	if math.Abs(c) < 1e-12 && d > 0.0 {
		return
	}
	s := -1.0
	if c > 0.0 {
		s = 1.0
	}
	n1 := vecMul(vecPerp(d1), hw*s)
	n2 := vecMul(vecPerp(d2), hw*s)
	a := vecAdd(v, n1)
	b := vecAdd(v, n2)
	switch join {
	case JoinBevel:
		emitPoly(out, []Point{v, a, b})
	case JoinMiter:
		// 斜接长 / 宽度 = 1 / sin(θ/2)，θ 是两段的夹角；源里等价地用 1/cos(半转角) 判断上限，
		// half（sin 那半）算出来却没被用——那是源里的一条死变量，照抄会误导，这里不抄。
		cosHalf := math.Sqrt(clampF64((1.0+d)*0.5, 0.0, math.Inf(1)))
		if cosHalf < 1e-9 || 1.0/cosHalf > miterLimit {
			emitPoly(out, []Point{v, a, b})
			return
		}
		bis := vecNorm(vecAdd(n1, n2))
		m := vecAdd(v, vecMul(bis, hw/cosHalf))
		emitPoly(out, []Point{v, a, m, b})
	case JoinRound:
		a0 := math.Atan2(n1.Y, n1.X)
		delta := math.Atan2(n2.Y, n2.X) - a0
		// 走短的那条弧（外侧）。
		for delta > math.Pi {
			delta -= 2.0 * math.Pi
		}
		for delta < -math.Pi {
			delta += 2.0 * math.Pi
		}
		if math.Abs(c) < 1e-12 {
			// 掉头：补半圆，转向由 n1 到 d1 的叉积定。
			delta = math.Pi
			if vecCross(n1, d1) <= 0.0 {
				delta = -math.Pi
			}
		}
		a1 := a0 + delta
		steps := int(math.Ceil(math.Abs(delta) / arcStep(hw, tol)))
		if steps < 1 {
			steps = 1
		}
		rr := areaRadius(hw, math.Abs(delta)/float64(steps))
		poly := []Point{v, a}
		for k := 1; k < steps; k++ {
			t := a0 + (a1-a0)*float64(k)/float64(steps)
			poly = append(poly, Point{X: v.X + rr*math.Cos(t), Y: v.Y + rr*math.Sin(t)})
		}
		poly = append(poly, b)
		emitPoly(out, poly)
	}
}

// capPiece 开放端 p 的端帽；dir 是「指向端外」的方向。
// 源:crates/vector/src/stroke.rs:283-293。
func capPiece(p, dir Point, hw float64, cap LineCap, tol float64, out *[][]Point) {
	switch cap {
	case CapButt:
	case CapRound:
		emitPoly(out, circlePolygon(p, hw, tol))
	case CapSquare:
		n := vecMul(vecPerp(dir), hw)
		e := vecMul(dir, hw)
		pn := vecSub(p, n)
		emitPoly(out, []Point{vecAdd(p, n), vecAdd(vecAdd(p, n), e), vecAdd(pn, e), pn})
	}
}

// DashPolyline 按弧长把一条折线切成虚线段（全是开放折线）。pattern 交替给 on/off 长度（像素）。
//
// 源里对「图案太密」的回答复是空切片，但含义分两种：非法输入（图案超过 32 段、含负数或
// 非有限、折线含非有限点、偏移非有限、周期 ≤1e-9、点数 <2）与步数超过 100_000 预算。
// 后者专门防的是文件里带进来的极端图案，因此宁可整条不画也不能失控分配。
// 源:crates/vector/src/stroke.rs:295-403。
func DashPolyline(pl *Polyline, pattern []float64, offset float64) []Polyline {
	if len(pattern) == 0 {
		return []Polyline{clonePolyline(pl)}
	}
	if len(pattern) > 32 || !isFinite(offset) {
		return nil
	}
	for _, d := range pattern {
		if !isFinite(d) || d < 0.0 {
			return nil
		}
	}
	for _, p := range pl.Pts {
		if !isFinite(p.X) || !isFinite(p.Y) {
			return nil
		}
	}
	pat := make([]float64, len(pattern))
	copy(pat, pattern)
	if len(pat)%2 == 1 {
		cp := make([]float64, len(pat))
		copy(cp, pat)
		pat = append(pat, cp...)
	}
	total := 0.0
	for _, d := range pat {
		total += d
	}
	if !isFinite(total) || total <= 1e-9 || len(pl.Pts) < 2 {
		return nil
	}
	pts := make([]Point, len(pl.Pts))
	copy(pts, pl.Pts)
	knots := make([]bool, len(pts))
	for i := range knots {
		knots[i] = true
	}
	for i := 0; i < len(pl.Knot) && i < len(pts); i++ {
		knots[i] = pl.Knot[i]
	}
	if pl.Closed {
		pts = append(pts, pl.Pts[0])
		knots = append(knots, true)
	}
	// 图案相位：先把 offset 折进 [0, total)，再沿图案往前走这么远。
	idx := 0
	left := pat[0]
	skip := remEuclid(offset, total)
	for skip > 0.0 {
		if skip >= left {
			skip -= left
			idx = (idx + 1) % len(pat)
			left = pat[idx]
		} else {
			left -= skip
			skip = 0.0
		}
	}
	var out []Polyline
	var cur *Polyline
	if idx%2 == 0 {
		cur = &Polyline{Pts: []Point{pts[0]}, Knot: []bool{true}}
	}
	guard := 0
	for wi := 0; wi+1 < len(pts); wi++ {
		a := pts[wi]
		b := pts[wi+1]
		bKnot := knots[wi+1]
		seg := vecLen(vecSub(b, a))
		pos := 0.0
		for seg-pos > 1e-12 {
			guard++
			if guard > 100_000 {
				return nil
			}
			step := minF64(left, seg-pos)
			if step > 0.0 && pos+step == pos {
				return nil
			}
			pos += step
			left -= step
			atEnd := seg-pos <= 1e-12
			p := b
			if !atEnd {
				p = vecAdd(a, vecMul(vecSub(b, a), pos/seg))
			}
			if cur != nil {
				cur.Pts = append(cur.Pts, p)
				cur.Knot = append(cur.Knot, !atEnd || bKnot)
			}
			if left <= 1e-12 {
				idx = (idx + 1) % len(pat)
				left = pat[idx]
				if idx%2 == 1 {
					if cur != nil {
						out = append(out, *cur)
						cur = nil
					}
				} else {
					cur = &Polyline{Pts: []Point{p}, Knot: []bool{true}}
				}
			}
		}
		// b 处的顶点落在同一段虚线里时它就是折角：到达时已经压进点了。
	}
	if cur != nil && len(cur.Pts) > 1 {
		out = append(out, *cur)
	}
	if pl.Closed && len(out) > 0 {
		// 跨过收口顶点的虚线在那里是折角，不是两个端帽：把末段缝回首段，
		// 并且拼接时要保住 knot 标记（丢了就把真结点当成压平点了）。
		seam := pl.Pts[0]
		head, tail := out[0], out[len(out)-1]
		wraps := head.Pts[0] == seam && tail.Pts[len(tail.Pts)-1] == seam
		if wraps && len(out) == 1 {
			out[0].Closed = true
		} else if wraps {
			out = out[:len(out)-1]
			tail.Pts = append(tail.Pts, out[0].Pts[1:]...)
			tail.Knot = append(tail.Knot, out[0].Knot[1:]...)
			out[0] = tail
		}
	}
	return out
}

// clonePolyline 逐字复制一条折线（源里的 pl.clone()）。
// 源:crates/vector/src/stroke.rs:298。
func clonePolyline(pl *Polyline) Polyline {
	pts := make([]Point, len(pl.Pts))
	copy(pts, pl.Pts)
	knot := make([]bool, len(pl.Knot))
	copy(knot, pl.Knot)
	return Polyline{Pts: pts, Knot: knot, Closed: pl.Closed}
}

// remEuclid 欧几里得取模：结果恒在 [0, b)（当 b > 0），负的 offset 因此向前绕而不是往后退。
// 源:Rust 的 f64::rem_euclid。Go 的 % 运算符对被除数取号，直接用会把
// 「offset = −10」变成 idx 从负数起算，图案相位整个错位。
func remEuclid(a, b float64) float64 {
	r := math.Mod(a, b)
	if r < 0 {
		r += b
	}
	return r
}
