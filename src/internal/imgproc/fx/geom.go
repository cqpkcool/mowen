// 几何基元：文档像素坐标。约定是 float64、y 向下、原点在画布左上角，负坐标合法
// （图层可以整个伸出画布外）。源:crates/geom/src/lib.rs:1-4（模块注释）。
//
// 这一档没带的两样，都在 scratch/psedit/notes/vector.md 的 SKIP LIST 里点过名：
//   - TileCoord 与 Rect::tiles（256 像素瓦片寻址）：那是内存分块的调度，不是几何算术，
//     Go 侧整块矩形一次渲染，逐行算术与分块顺序无关；
//   - crates/geom/src/warp.rs 的非仿射透视/形变：属几何变换那一族，另档处理。
package fx

import "math"

// Point 一个文档坐标点。源:crates/geom/src/lib.rs:124-134。
type Point struct {
	X, Y float64 // 文档像素坐标；可为负、可为小数，取值域无上限（校验在 ValidateShape）
}

// NewPoint 建一个点。
func NewPoint(x, y float64) Point { return Point{X: x, Y: y} }

// Rect 整数半开矩形 [X0,X1)×[Y0,Y1)。源:crates/geom/src/lib.rs:33-40。
//
// 用 int32 不是随口选的：pixel_bounds 要把连续坐标折成整数边界并在 i32::MAX 处钳住，
// 换成 Go 的 int 就把那条钳位悄悄放宽成了 2^63。
type Rect struct {
	X0, Y0, X1, Y1 int32 // 半开区间：X1/Y1 本身不在矩形内
}

// RectEmpty 空矩形。源:Rect::EMPTY。
var RectEmpty = Rect{}

// NewRect 按四条边建矩形（不做归一化：X1<X0 就是空的，源:crates/geom/src/lib.rs:41-43）。
func NewRect(x0, y0, x1, y1 int32) Rect { return Rect{X0: x0, Y0: y0, X1: x1, Y1: y1} }

// RectFromXYWH 由左下角与宽高建矩形。int32(w) 是逐位换算（w 超过 i32 上界会折成负数，
// 与 Rust 的 `w as i32` 同款），随后加法饱和、绝不绕回。源:crates/geom/src/lib.rs:44-46。
func RectFromXYWH(x, y int32, w, h uint32) Rect {
	return NewRect(x, y, satAdd32(x, int32(w)), satAdd32(y, int32(h)))
}

// Width 水平跨度；X1<=X0 时回 0。用 64 位中间量，所以 i32 两端也不丢精度。
// 源:crates/geom/src/lib.rs:48-52（abs_diff）。
func (r Rect) Width() uint32 {
	if r.X1 > r.X0 {
		return absDiffU32(r.X1, r.X0)
	}
	return 0
}

// Height 垂直跨度；Y1<=Y0 时回 0。源:crates/geom/src/lib.rs:53-57。
func (r Rect) Height() uint32 {
	if r.Y1 > r.Y0 {
		return absDiffU32(r.Y1, r.Y0)
	}
	return 0
}

// IsEmpty 退化矩形（宽或高为 0）。源:crates/geom/src/lib.rs:58-60。
func (r Rect) IsEmpty() bool { return r.X1 <= r.X0 || r.Y1 <= r.Y0 }

// Contains 一个整数格点是否落在半开区间内。源:crates/geom/src/lib.rs:68-70。
func (r Rect) Contains(x, y int32) bool {
	return x >= r.X0 && x < r.X1 && y >= r.Y0 && y < r.Y1
}

// ContainsRect other 是否整个落在 self 里；空的 other 落在任何矩形里。
// 源:crates/geom/src/lib.rs:64-67。
func (r Rect) ContainsRect(o Rect) bool {
	if o.IsEmpty() {
		return true
	}
	return o.X0 >= r.X0 && o.Y0 >= r.Y0 && o.X1 <= r.X1 && o.Y1 <= r.Y1
}

// Intersect 交集；不相交回 RectEmpty。源:crates/geom/src/lib.rs:75-79。
func (r Rect) Intersect(o Rect) Rect {
	m := NewRect(max32(r.X0, o.X0), max32(r.Y0, o.Y0), min32(r.X1, o.X1), min32(r.Y1, o.Y1))
	if m.IsEmpty() {
		return RectEmpty
	}
	return m
}

// Union 并集的最小外接矩形；任一侧为空则直接回另一侧。
// 源:crates/geom/src/lib.rs:80-88。
func (r Rect) Union(o Rect) Rect {
	if r.IsEmpty() {
		return o
	}
	if o.IsEmpty() {
		return r
	}
	return NewRect(min32(r.X0, o.X0), min32(r.Y0, o.Y0), max32(r.X1, o.X1), max32(r.Y1, o.Y1))
}

// Translate 平移；加法饱和。源:crates/geom/src/lib.rs:89-92。
func (r Rect) Translate(dx, dy int32) Rect {
	return NewRect(satAdd32(r.X0, dx), satAdd32(r.Y0, dy), satAdd32(r.X1, dx), satAdd32(r.Y1, dy))
}

// Inflate 四边各外扩 d（d 为负即内缩）；减法饱和。源:crates/geom/src/lib.rs:93-96。
func (r Rect) Inflate(d int32) Rect {
	return NewRect(satSub32(r.X0, d), satSub32(r.Y0, d), satAdd32(r.X1, d), satAdd32(r.Y1, d))
}

// Affine 二维仿射阵，排列 [a b c d e f] 代表 [a c e; b d f; 0 0 1]（列向量）。
// 源:crates/geom/src/lib.rs:136-142。注意 m[1] 是 y 对 x 的项、m[2] 是 x 对 y 的项——
// 读成行主序会把旋转整个转置，而这恰好是「看起来还像旋转」的错。
type Affine struct {
	M [6]float64 // [a, b, c, d, e, f]；e/f 是平移分量
}

// AffineIdentity 单位阵。源:crates/geom/src/lib.rs:150。
var AffineIdentity = Affine{M: [6]float64{1, 0, 0, 1, 0, 0}}

// AffineTranslate 平移阵。源:crates/geom/src/lib.rs:152-154。
func AffineTranslate(dx, dy float64) Affine {
	return Affine{M: [6]float64{1, 0, 0, 1, dx, dy}}
}

// AffineScale 等比缩放。源:crates/geom/src/lib.rs:155-157。
func AffineScale(s float64) Affine { return Affine{M: [6]float64{s, 0, 0, s, 0, 0}} }

// AffineRotate 绕原点转 radians 弧度；y 向下因此视觉上顺时针。
// 源:crates/geom/src/lib.rs:158-161。
func AffineRotate(radians float64) Affine {
	s, c := math.Sincos(radians)
	return Affine{M: [6]float64{c, s, -s, c, 0, 0}}
}

// Then 先施 o 再施 a（源里 self*other 的含义）。源:crates/geom/src/lib.rs:162-165。
func (a Affine) Then(o Affine) Affine { return o.Mul(a) }

// Mul 矩阵乘法 a·o。源:crates/geom/src/lib.rs:166-171。
func (a Affine) Mul(o Affine) Affine {
	av, ov := a.M, o.M
	return Affine{M: [6]float64{
		av[0]*ov[0] + av[2]*ov[1],
		av[1]*ov[0] + av[3]*ov[1],
		av[0]*ov[2] + av[2]*ov[3],
		av[1]*ov[2] + av[3]*ov[3],
		av[0]*ov[4] + av[2]*ov[5] + av[4],
		av[1]*ov[4] + av[3]*ov[5] + av[5],
	}}
}

// Apply 施到一个点。源:crates/geom/src/lib.rs:172-175。
func (a Affine) Apply(p Point) Point {
	m := a.M
	return Point{X: m[0]*p.X + m[2]*p.Y + m[4], Y: m[1]*p.X + m[3]*p.Y + m[5]}
}

// Determinant 行列式 ad−bc。源:crates/geom/src/lib.rs:176-178。
func (a Affine) Determinant() float64 { return a.M[0]*a.M[3] - a.M[1]*a.M[2] }

// Inverse 逆阵；|det| < 1e-12 视为奇异（比如 AffineScale(0)）回 false。
// 源:crates/geom/src/lib.rs:179-186。
func (a Affine) Inverse() (Affine, bool) {
	det := a.Determinant()
	if math.Abs(det) < 1e-12 {
		return Affine{}, false
	}
	m := a.M
	inv := 1.0 / det
	return Affine{M: [6]float64{
		m[3] * inv, -m[1] * inv, -m[2] * inv, m[0] * inv,
		(m[2]*m[5] - m[3]*m[4]) * inv,
		(m[1]*m[4] - m[0]*m[5]) * inv,
	}}, true
}

// absDiffU32 两个 int32 的距离，走 64 位中间量因此对 i32 两端也精确。
// 源:u32::abs_diff。
func absDiffU32(a, b int32) uint32 {
	if a >= b {
		return uint32(int64(a) - int64(b))
	}
	return uint32(int64(b) - int64(a))
}

// satAdd32 饱和加法：越过 i32 上界就停在边界，不绕回。源:i32::saturating_add。
func satAdd32(a, b int32) int32 {
	sum := int64(a) + int64(b)
	if sum > math.MaxInt32 {
		return math.MaxInt32
	}
	if sum < math.MinInt32 {
		return math.MinInt32
	}
	return int32(sum)
}

// satSub32 饱和减法。源:i32::saturating_sub。
func satSub32(a, b int32) int32 {
	dif := int64(a) - int64(b)
	if dif > math.MaxInt32 {
		return math.MaxInt32
	}
	if dif < math.MinInt32 {
		return math.MinInt32
	}
	return int32(dif)
}

func max32(a, b int32) int32 {
	if a > b {
		return a
	}
	return b
}

func min32(a, b int32) int32 {
	if a < b {
		return a
	}
	return b
}
