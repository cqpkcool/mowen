// 贝塞尔压平：把三次曲线按弦高容差折成一串折点。
//
// 容差是「曲线到弦的距离」上限，单位是文档像素。源:crates/vector/src/flatten.rs。
package fx

import (
	"errors"
	"math"
)

// DefaultTolerance 压平缺省容差（像素）。源:crates/vector/src/lib.rs:39-40。
const DefaultTolerance = 0.01

// Polyline 压平后的一条折线。源:crates/vector/src/flatten.rs:6-14。
type Polyline struct {
	Pts    []Point // 折点，顺序即前进方向
	Knot   []bool  // 与 Pts 等长：true=来自路径的真结点（连接点在此生效），false=压平时插入的采样点
	Closed bool    // 闭合折线不在末尾重复首点
}

// push 追加一个点；与末点距离小于 1e-12 时不追加，但把 knot 标记或到幸存者身上
// （真结点绝不能因为重合而被记成采样点，否则描边的连接方式就变了）。
// 源:crates/vector/src/flatten.rs:16-29。
func (p *Polyline) push(pt Point, knot bool) {
	if n := len(p.Pts); n > 0 {
		last := p.Pts[n-1]
		if math.Abs(last.X-pt.X) < 1e-12 && math.Abs(last.Y-pt.Y) < 1e-12 {
			if knot {
				p.Knot[n-1] = true
			}
			return
		}
	}
	p.Pts = append(p.Pts, pt)
	p.Knot = append(p.Knot, knot)
}

// isLine 这条段是不是直的：两个控制点都落在弦上（垂直距离 <1e-9 像素）
// 且投影参数落在 [−1e-9, 1+1e-9] 里。弦几乎为零（len² <1e-24）时退化成
// 「两个控制点都在 p0 的 1e-9 邻域内」。源:crates/vector/src/flatten.rs:32-47。
func isLine(seg [4]Point) bool {
	p0, c1, c2, p1 := seg[0], seg[1], seg[2], seg[3]
	dx, dy := p1.X-p0.X, p1.Y-p0.Y
	len2 := dx*dx + dy*dy
	onChord := func(c Point) bool {
		vx, vy := c.X-p0.X, c.Y-p0.Y
		if len2 < 1e-24 {
			return math.Abs(vx) < 1e-9 && math.Abs(vy) < 1e-9
		}
		t := (vx*dx + vy*dy) / len2
		cross := math.Abs(vx*dy-vy*dx) / math.Sqrt(len2)
		return cross < 1e-9 && t >= -1e-9 && t <= 1.0+1e-9
	}
	return onChord(c1) && onChord(c2)
}

// pieces 要把这条段切成几段等参数区间。
//
// 用的是弦高上界 max|B″| / 8n²，其中 max|B″| ≤ 6·max(d1,d2)，化简后
// n = ceil(sqrt(0.75·m / tol))。有效容差取 min(tol, size·1e-3) 再 max 1e-4——
// 小曲线按比例给更细的容差，面积才准。结果钳在 1..=65536，非有限回 1。
// 源:crates/vector/src/flatten.rs:49-61。
func pieces(seg [4]Point, tol float64) int {
	p0, c1, c2, p1 := seg[0], seg[1], seg[2], seg[3]
	d1 := math.Hypot(p0.X-2*c1.X+c2.X, p0.Y-2*c1.Y+c2.Y)
	d2 := math.Hypot(c1.X-2*c2.X+p1.X, c1.Y-2*c2.Y+p1.Y)
	m := math.Max(d1, d2)
	size := math.Hypot(c1.X-p0.X, c1.Y-p0.Y) +
		math.Hypot(c2.X-c1.X, c2.Y-c1.Y) +
		math.Hypot(p1.X-c2.X, p1.Y-c2.Y)
	t := math.Max(math.Min(tol, size*1e-3), 1e-4)
	n := math.Ceil(math.Sqrt(0.75 * m / t))
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return 1
	}
	// Go 的 float→int 越界转换是实现定义的（不是 Rust 那样截断成大数），所以先自己钳。
	if n < 1 {
		return 1
	}
	if n > 1<<16 {
		return 1 << 16
	}
	return int(n)
}

// eval 德卡斯特里奥求三次段在参数 t 处的点。源:crates/vector/src/flatten.rs:63-71。
func eval(seg [4]Point, t float64) Point {
	p0, c1, c2, p1 := seg[0], seg[1], seg[2], seg[3]
	mt := 1.0 - t
	a := mt * mt * mt
	b := 3.0 * mt * mt * t
	c := 3.0 * mt * t * t
	d := t * t * t
	return Point{X: a*p0.X + b*c1.X + c*c2.X + d*p1.X, Y: a*p0.Y + b*c1.Y + c*c2.Y + d*p1.Y}
}

// FlattenSubpath 压平一条子路径；闭合的不在末尾重复首点。
// 源:crates/vector/src/flatten.rs:112-136。
func FlattenSubpath(s Subpath, tol float64) Polyline {
	out := Polyline{Closed: s.Closed}
	if len(s.Knots) > 0 {
		out.push(s.Knots[0].Anchor, true)
	}
	for _, seg := range s.Segments() {
		if isLine(seg) {
			out.push(seg[3], true)
			continue
		}
		n := pieces(seg, tol)
		for j := 1; j <= n; j++ {
			out.push(eval(seg, float64(j)/float64(n)), j == n)
		}
	}
	if s.Closed && len(out.Pts) > 1 {
		a, b := out.Pts[0], out.Pts[len(out.Pts)-1]
		if math.Abs(a.X-b.X) < 1e-12 && math.Abs(a.Y-b.Y) < 1e-12 {
			out.Pts = out.Pts[:len(out.Pts)-1]
			out.Knot = out.Knot[:len(out.Knot)-1]
			out.Knot[0] = true
		}
	}
	return out
}

// FlattenPath 压平路径里的每条子路径。源:crates/vector/src/flatten.rs:138-142。
func FlattenPath(p Path, tol float64) []Polyline {
	out := make([]Polyline, 0, len(p.Subpaths))
	for _, s := range p.Subpaths {
		out = append(out, FlattenSubpath(s, tol))
	}
	return out
}

// 压平与描边的工作量上界。源:crates/vector/src/flatten.rs:73-79、:96、:104。
const (
	// MaxShapeKnots 单条路径允许的结点与子路径上限。
	MaxShapeKnots = 4096
	// MaxShapeCoord 坐标绝对值上限（像素）。
	MaxShapeCoord = 1_000_000.0
	// MaxShapePoints 压平后的点数预算。
	MaxShapePoints = 100_000
	// MaxDashTransitions 虚线切换的次数预算。
	MaxDashTransitions = 100_000.0
)

// ValidateShape 在动手画之前校验路径：坐标有限且在 ±1e6 内、结点/子路径不超 4096、
// 压平点不超 100_000，虚线图案的切换次数也在预算内。
//
// 这是系统边界（参数来自模型，不是来自内部代码），因此这里必须守住：
// 一张 1e9 像素的曲线会让压平循环跑到天荒地老。弧长用三次控制多边形做上界，不分配像素。
// 源:crates/vector/src/flatten.rs:73-110。stroke 传 nil 表示只校验填充。
func ValidateShape(p Path, stroke *StrokeStyle) error {
	knots := 0
	for i := range p.Subpaths {
		knots += len(p.Subpaths[i].Knots)
		if knots > MaxShapeKnots {
			return errors.New("路径结点数超过 4096")
		}
	}
	if len(p.Subpaths) > MaxShapeKnots {
		return errors.New("路径子路径数超过 4096")
	}
	points := 0
	length := 0.0
	for i := range p.Subpaths {
		sub := p.Subpaths[i]
		for _, k := range sub.Knots {
			for _, pt := range [3]Point{k.Anchor, k.InCtrl, k.OutCtrl} {
				if math.IsNaN(pt.X) || math.IsInf(pt.X, 0) || math.IsNaN(pt.Y) || math.IsInf(pt.Y, 0) ||
					math.Abs(pt.X) > MaxShapeCoord || math.Abs(pt.Y) > MaxShapeCoord {
					return errors.New("路径坐标必须有限且在 ±1000000 像素内")
				}
			}
		}
		points++
		for _, seg := range sub.Segments() {
			if isLine(seg) {
				points++
			} else {
				points += pieces(seg, DefaultTolerance)
			}
			for j := 0; j+1 < len(seg); j++ {
				length += math.Hypot(seg[j+1].X-seg[j].X, seg[j+1].Y-seg[j].Y)
			}
		}
	}
	if points > MaxShapePoints {
		return errors.New("路径压平后的点数超过 100000")
	}
	if stroke != nil {
		if err := stroke.Validate(); err != nil {
			return err
		}
		if stroke.Width > 0.0 && len(stroke.Dashes) > 0 {
			total := 0.0
			for _, d := range stroke.Dashes {
				total += d
			}
			// 源里那段乘了 s.width，因为 ShapeStroke.dashes 存的是「宽度的倍数」；
			// fx 的 Dashes 已经是像素（换算在请求适配层做完），再乘一次宽度就把周期放大了一倍量级，
			// 于是密图案能通过校验、却在 dash_polyline 里撞上限步数预算而整条不画。
			period := total
			transitions := (length/period+2.0)*float64(len(stroke.Dashes)) + float64(points)
			if math.IsNaN(transitions) || math.IsInf(transitions, 0) || transitions > MaxDashTransitions {
				return errors.New("虚线图案对这个路径太密（超出 100000 步预算）")
			}
		}
	}
	return nil
}
