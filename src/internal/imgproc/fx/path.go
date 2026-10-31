// 路径模型：贝塞尔轮廓的纯数据。坐标是文档像素（float64、y 向下），三次曲线。
//
// 分段约定（源:crates/doc/src/vector.rs:38-42，逐字）：子路径是一段结点的列表，
// 第 i 段从 knots[i].anchor 出发，经 knots[i].out_ctrl 与 knots[i+1].in_ctrl，
// 到 knots[i+1].anchor；闭合子路径补一条回到第一枚结点的段。控制点与锚点重合的结点
// 就是角点（直边）。
//
// 布尔运作的口径跟着 Photoshop（源:crates/doc/src/vector.rs:44-50）：每条子路径各自按
// 路径的 FillRule 填充，再依次用它的 PathOp 折进结果；第一条子路径无论存着什么操作都按
// Combine 执行（一条单独的「相交」形状仍然要画得出来）。标为 Join 的子路径并入它前面那个
// 形状部件、与它一起填充（自定义形状的洞）。Inverted 翻转最终区域。
package fx

// FillRule 填充绕数规则。源:crates/doc/src/vector.rs:69-76；零值 NonZero 即 Rust 的 #[default]。
type FillRule int

const (
	// FillNonZero 非零绕数：绕数不为 0 即在内部。默认。
	FillNonZero FillRule = iota
	// FillEvenOdd 奇偶：绕数取奇数即在内部。
	FillEvenOdd
)

// PathOp 一条子路径折进结果的方式。源:crates/doc/src/vector.rs:52-67；零值 Combine 即 #[default]。
type PathOp int

const (
	// PathCombine 并集。默认，也是第一条子路径恒用的操作。
	PathCombine PathOp = iota
	// PathSubtract 从前面的结果里挖掉这一条。
	PathSubtract
	// PathIntersect 只留交集。
	PathIntersect
	// PathExclude 异或：重叠处互相抵消。
	PathExclude
	// PathJoin 并入它前面那个形状部件（PSD 里部件首条记录之后的 operation = -1）：
	// 部件内所有子路径按路径自己的 FillRule 一起填，反向绕的那条就咬出洞来。
	PathJoin
)

// LineCap 开放端点的收尾。源:crates/doc/src/vector.rs:213-218；零值 Butt 即 #[default]。
type LineCap int

const (
	// CapButt 平头：笔画到端点为止。默认。
	CapButt LineCap = iota
	// CapRound 圆头：补一个半圆。
	CapRound
	// CapSquare 方头：沿端点方向再伸出半个宽度。
	CapSquare
)

// LineJoin 折角处的连接方式。源:crates/doc/src/vector.rs:220-227；零值 Miter 即 #[default]。
type LineJoin int

const (
	// JoinMiter 尖角：超出 miter_limit 时退化成斜接。默认。
	JoinMiter LineJoin = iota
	// JoinRound 圆角：外沿补一段圆弧。
	JoinRound
	// JoinBevel 斜角：只补一个三角形。
	JoinBevel
)

// StrokeAlign 描边相对轮廓的落位。源:crates/doc/src/vector.rs:205-211。
//
// 这一档故意偏离源的枚举顺序：源把 Inside 排第一、Center 标 #[default]（Rust 取默认值，
// 顺序无所谓）。Go 没有 default，零值会落到 Inside，「忘记填字段」就得到内描边，
// 而 Photoshop 与源的默认都是居中。因此这里把 Center 排成零值——取值域不变，
// 只是让零值落在源里的默认上。
type StrokeAlign int

const (
	// AlignCenter 居中：轮廓两侧各一半。默认。
	AlignCenter StrokeAlign = iota
	// AlignInside 内描边：整条笔画压在轮廓内侧。
	AlignInside
	// AlignOutside 外描边：整条笔画落在轮廓外侧。
	AlignOutside
)

// Knot 一枚贝塞尔结点：锚点 + 进/出两条手柄。源:crates/doc/src/vector.rs:24-35。
type Knot struct {
	Anchor  Point // 锚点，曲线真的经过这里
	InCtrl  Point // 到达本结点的这段曲线的控制点
	OutCtrl Point // 离开本结点的这段曲线的控制点
	Smooth  bool  // 平滑结点（手柄联动保持共线）；源里的 #[serde(default)] 即 false=角点
}

// Corner 手柄全部收回锚点的角点（直边）。源:crates/doc/src/vector.rs:38-41。
func Corner(x, y float64) Knot {
	p := NewPoint(x, y)
	return Knot{Anchor: p, InCtrl: p, OutCtrl: p}
}

// SmoothKnot 显式给两条手柄的平滑结点。源:crates/doc/src/vector.rs:43-45。
func SmoothKnot(anchor, inCtrl, outCtrl Point) Knot {
	return Knot{Anchor: anchor, InCtrl: inCtrl, OutCtrl: outCtrl, Smooth: true}
}

// Transform 把结点整枚（锚点与两条手柄）变换过去，Smooth 标记原样保留。
// 源:crates/doc/src/vector.rs:46-49。
func (k Knot) Transform(a Affine) Knot {
	return Knot{
		Anchor: a.Apply(k.Anchor), InCtrl: a.Apply(k.InCtrl), OutCtrl: a.Apply(k.OutCtrl),
		Smooth: k.Smooth,
	}
}

// Subpath 一条子路径。源:crates/doc/src/vector.rs:78-84。
type Subpath struct {
	Closed bool   // 闭合与否决定最后一段是否回到首结点，也决定描边要不要收尾
	Knots  []Knot // 结点序列；长度 <2 时 Segments 回空
	Op     PathOp // 折进结果的方式；零值 PathCombine
}

// PolygonSubpath 过 pts 的闭合多边形（全是角点）。源:crates/doc/src/vector.rs:87-90。
func PolygonSubpath(pts []Point) Subpath {
	knots := make([]Knot, len(pts))
	for i, p := range pts {
		knots[i] = Corner(p.X, p.Y)
	}
	return Subpath{Closed: true, Knots: knots, Op: PathCombine}
}

// PolylineSubpath 过 pts 的开放折线。源:crates/doc/src/vector.rs:91-94。
func PolylineSubpath(pts []Point) Subpath {
	s := PolygonSubpath(pts)
	s.Closed = false
	return s
}

// WithOp 换掉这条子路径的操作（源里是链式构造器）。源:crates/doc/src/vector.rs:95-98。
func (s Subpath) WithOp(op PathOp) Subpath {
	s.Op = op
	return s
}

// Segments 三次段的控制四元组 [p0, c1, c2, p1]。
// 闭合子路径有 n 段（末段经 %n 绕回首点），开放子路径有 n−1 段；结点少于 2 个回空。
// 源:crates/doc/src/vector.rs:99-113。
func (s Subpath) Segments() [][4]Point {
	n := len(s.Knots)
	if n < 2 {
		return nil
	}
	count := n
	if !s.Closed {
		count = n - 1
	}
	out := make([][4]Point, 0, count)
	for i := 0; i < count; i++ {
		a := &s.Knots[i]
		b := &s.Knots[(i+1)%n]
		out = append(out, [4]Point{a.Anchor, a.OutCtrl, b.InCtrl, b.Anchor})
	}
	return out
}

// Path 一条矢量路径：子路径 + 填充规则 + 是否翻转。源:crates/doc/src/vector.rs:116-125。
type Path struct {
	Subpaths []Subpath
	FillRule FillRule // 零值 FillNonZero 即源里的默认
	Inverted bool     // 最终区域取反（PSD 矢量遮罩的 invert 标志 / “initial fill rule”=1）
}

// NewPath 由若干子路径建路径（非零绕数、不翻转）。源:crates/doc/src/vector.rs:128-130。
func NewPath(subpaths []Subpath) Path { return Path{Subpaths: subpaths, FillRule: FillNonZero} }

// IsEmpty 所有子路径都没有结点。源:crates/doc/src/vector.rs:131-133。
func (p Path) IsEmpty() bool {
	for i := range p.Subpaths {
		if len(p.Subpaths[i].Knots) > 0 {
			return false
		}
	}
	return true
}

// EffectiveOp 第 i 条子路径实际执行的操作：第一条恒为 Combine，
// 无论它存着什么——单独一条「相交」形状也得画得出来。
// 源:crates/doc/src/vector.rs:134-138。
func (p Path) EffectiveOp(i int) PathOp {
	if i == 0 {
		return PathCombine
	}
	return p.Subpaths[i].Op
}

// Components 形状部件的区间：连续子路径归成一组，标 Join 的那条并进前一组。
// 返回的每个区间 [start, end) 半开，与源的 Range<usize> 同义。
// 源:crates/doc/src/vector.rs:139-151。
func (p Path) Components() [][2]int {
	var out [][2]int
	for i := range p.Subpaths {
		if len(out) > 0 && p.Subpaths[i].Op == PathJoin {
			out[len(out)-1][1] = i + 1
			continue
		}
		out = append(out, [2]int{i, i + 1})
	}
	return out
}

// ControlBounds 所有锚点与控制点的包盒（比真实曲线范围大，是超集）。
// 空路径回 ok=false。源:crates/doc/src/vector.rs:161-166。
func (p Path) ControlBounds() (x0, y0, x1, y1 float64, ok bool) {
	first := true
	for i := range p.Subpaths {
		for j := range p.Subpaths[i].Knots {
			for _, pt := range [3]Point{p.Subpaths[i].Knots[j].Anchor, p.Subpaths[i].Knots[j].InCtrl, p.Subpaths[i].Knots[j].OutCtrl} {
				if first {
					x0, y0, x1, y1, first = pt.X, pt.Y, pt.X, pt.Y, false
					continue
				}
				x0 = minF64(x0, pt.X)
				y0 = minF64(y0, pt.Y)
				x1 = maxF64(x1, pt.X)
				y1 = maxF64(y1, pt.Y)
			}
		}
	}
	if first {
		return 0, 0, 0, 0, false
	}
	return x0, y0, x1, y1, true
}

// Transform 整条路径变换（逐结点）。源:crates/doc/src/vector.rs:152-159。
func (p Path) Transform(a Affine) Path {
	out := make([]Subpath, len(p.Subpaths))
	for i := range p.Subpaths {
		knots := make([]Knot, len(p.Subpaths[i].Knots))
		for j, k := range p.Subpaths[i].Knots {
			knots[j] = k.Transform(a)
		}
		out[i] = Subpath{Closed: p.Subpaths[i].Closed, Knots: knots, Op: p.Subpaths[i].Op}
	}
	return Path{Subpaths: out, FillRule: p.FillRule, Inverted: p.Inverted}
}

// minF64 Rust 的 f64::min：a 是 NaN 时取 b（比较为假走另一侧）。
func minF64(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

// maxF64 Rust 的 f64::max：a 是 NaN 时取 b。
// 这里曾经写反成「a>b 就回 b」，ControlBounds 因此把包盒收成一条线（渐变帧跟着塌成 1px 宽），
// 由 paint_test.go 的 TestControlBoundsIsNotNull 钉住。
func maxF64(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}
