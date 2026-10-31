// 参数化形状 → 路径：矩形/圆角矩形/椭圆/正多边形与星形/直线。
//
// 全部是「路径的生成器」，不含任何光栅化：算出的锚点是精确的连续像素坐标
// （左上角 = (x, y)，右下 = (x+w, y+h) 是开区间）。源:crates/vector/src/shapes.rs。
package fx

import "math"

// Kappa 四分之一圆弧那段三次曲线的手柄长度，等于 4/3·(√2−1)·半径。
// 这个圆角化后的四次曲线偏离真圆约 0.027%·r，是矢量画圆里唯一需要的常数。
// 源:crates/vector/src/shapes.rs:7-8。
const Kappa = 0.5522847498307934

// RectPath 轴对齐矩形：过四个角的闭合多边形，屏幕上顺时针（y 向下），从左上角起。
// 这里不做 abs/clamp，那在 RoundedRectPath 里。源:crates/vector/src/shapes.rs:14-17。
func RectPath(x, y, w, h float64) Path {
	return NewPath([]Subpath{PolygonSubpath([]Point{
		NewPoint(x, y), NewPoint(x+w, y), NewPoint(x+w, y+h), NewPoint(x, y+h),
	})})
}

// ClampRadii 把四角半径 [左上, 右上, 右下, 左下] 钳成「相邻两个不超过所在边」，
// 超了就整组按比例缩小（CSS border-radius 的算法）。
//
// 配对关系是承重的：上边配 (tl,tr)、右边配 (tr,br)、下边配 (br,bl)、左边配 (bl,tl)。
// 配错会画出歪的圆角，而歪的程度肉眼看不出来。源:crates/vector/src/shapes.rs:19-30。
func ClampRadii(w, h float64, radii [4]float64) [4]float64 {
	var r [4]float64
	for i, v := range radii {
		r[i] = math.Max(v, 0.0)
	}
	f := 1.0
	pairs := [4][3]float64{{r[0], r[1], w}, {r[1], r[2], h}, {r[2], r[3], w}, {r[3], r[0], h}}
	for _, pr := range pairs {
		a, b, side := pr[0], pr[1], pr[2]
		// a+b>0 那条守卫是给「两个零半径」准备的：不守住就 0/0。
		if a+b > side && a+b > 0.0 {
			f = math.Min(f, side/(a+b))
		}
	}
	var out [4]float64
	for i, v := range r {
		out[i] = v * f
	}
	return out
}

// RoundedRectPath 带圆角的矩形；w/h 先取绝对值，四角全为 0 时退化成 RectPath。
//
// 每个角发一段三次弧（手柄在 ±Kappa·r 处），随后 rotate_left(n−1) 让首结点落在上边，
// 最后两趟丢弃距离小于 1e-12 的重复锚点——那对应零长度的直边。
// 源:crates/vector/src/shapes.rs:32-78。
func RoundedRectPath(x, y, w, h float64, radii [4]float64) Path {
	w, h = math.Abs(w), math.Abs(h)
	rs := ClampRadii(w, h, radii)
	tl, tr, br, bl := rs[0], rs[1], rs[2], rs[3]
	if tl <= 0 && tr <= 0 && br <= 0 && bl <= 0 {
		return RectPath(x, y, w, h)
	}
	x1, y1 := x+w, y+h
	k := make([]Knot, 0, 8)
	pushArc := func(start, end, cStart, cEnd Point, r float64) {
		if r <= 0.0 {
			k = append(k, Corner(start.X, start.Y))
			return
		}
		k = append(k, Knot{Anchor: start, InCtrl: start, OutCtrl: cStart})
		k = append(k, Knot{Anchor: end, InCtrl: cEnd, OutCtrl: end})
	}
	p := func(px, py float64) Point { return NewPoint(px, py) }
	// 每角的弧从一条边的终点到下一条边的起点（顺时针）。
	pushArc(p(x1-tr, y), p(x1, y+tr), p(x1-tr+Kappa*tr, y), p(x1, y+tr-Kappa*tr), tr)
	pushArc(p(x1, y1-br), p(x1-br, y1), p(x1, y1-br+Kappa*br), p(x1-br+Kappa*br, y1), br)
	pushArc(p(x+bl, y1), p(x, y1-bl), p(x+bl-Kappa*bl, y1), p(x, y1-bl+Kappa*bl), bl)
	pushArc(p(x, y+tl), p(x+tl, y), p(x, y+tl-Kappa*tl), p(x+tl-Kappa*tl, y), tl)
	// rotate_left(n−1)：把最后一个元素搬到最前，于是首结点落在左上那段弧的终点（上边）。
	n := len(k)
	if n > 1 {
		rotated := make([]Knot, 0, n)
		rotated = append(rotated, k[n-1])
		rotated = append(rotated, k[:n-1]...)
		k = rotated
	}
	// 第一趟：丢掉与前一枚锚点重合的结点，把出手柄并到幸存者上。
	out := make([]Knot, 0, len(k))
	for _, kn := range k {
		if len(out) > 0 {
			last := &out[len(out)-1]
			if math.Abs(last.Anchor.X-kn.Anchor.X) < 1e-12 && math.Abs(last.Anchor.Y-kn.Anchor.Y) < 1e-12 {
				last.OutCtrl = kn.OutCtrl
				continue
			}
		}
		out = append(out, kn)
	}
	// 第二趟：首尾也重合时（零长度的收口边）把进手柄并到首结点并弹出末结点。
	if len(out) > 1 {
		f, l := out[0], out[len(out)-1]
		if math.Abs(f.Anchor.X-l.Anchor.X) < 1e-12 && math.Abs(f.Anchor.Y-l.Anchor.Y) < 1e-12 {
			out[0].InCtrl = l.InCtrl
			out = out[:len(out)-1]
		}
	}
	return NewPath([]Subpath{{Closed: true, Knots: out}})
}

// EllipsePath 内切于矩形的椭圆：四枚平滑结点落在四个顶点方向，
// 手柄是 Kappa 缩放的切线偏移（kx = rx·Kappa，ky = ry·Kappa）。
// 源:crates/vector/src/shapes.rs:80-92。
func EllipsePath(x, y, w, h float64) Path {
	rx, ry := w/2.0, h/2.0
	cx, cy := x+rx, y+ry
	kx, ky := rx*Kappa, ry*Kappa
	sm := func(ax, ay, ix, iy, ox, oy float64) Knot {
		return SmoothKnot(NewPoint(ax, ay), NewPoint(ix, iy), NewPoint(ox, oy))
	}
	knots := []Knot{
		sm(cx, cy-ry, cx-kx, cy-ry, cx+kx, cy-ry),
		sm(cx+rx, cy, cx+rx, cy-ky, cx+rx, cy+ky),
		sm(cx, cy+ry, cx+kx, cy+ry, cx-kx, cy+ry),
		sm(cx-rx, cy, cx-rx, cy+ky, cx-rx, cy-ky),
	}
	return NewPath([]Subpath{{Closed: true, Knots: knots}})
}

// PolygonPath 内切于矩形椭圆的正多边形；starRatio 在 (0,1) 时是星形（内/外半径之比）。
//
// 首顶点固定朝上（起始角 −π/2）。sides 钳到 3..=100；star_ratio 取 1.0、≥1 或 ≤0 都是普通多边形。
// 源:crates/vector/src/shapes.rs:94-110。
func PolygonPath(x, y, w, h float64, sides uint32, starRatio float64) Path {
	if sides < 3 {
		sides = 3
	}
	if sides > 100 {
		sides = 100
	}
	rx, ry := w/2.0, h/2.0
	cx, cy := x+rx, y+ry
	star := starRatio > 0.0 && starRatio < 1.0
	count := int(sides)
	if star {
		count *= 2
	}
	pts := make([]Point, count)
	for i := 0; i < count; i++ {
		a := -math.Pi/2.0 + 2.0*math.Pi*float64(i)/float64(count)
		k := 1.0
		if star && i%2 == 1 {
			k = starRatio
		}
		pts[i] = NewPoint(cx+rx*k*math.Cos(a), cy+ry*k*math.Sin(a))
	}
	return NewPath([]Subpath{PolygonSubpath(pts)})
}

// LinePath 一条从 a 到 b、按 weight 像素宽「填充成扁条」的直线。
//
// 法向取 (−dy, dx)/长度 再乘半宽；长度为零时法向退化成 (0, hw)，
// 于是一条零长度线就是零面积的扁条（画不出东西，也不炸）。
// 源:crates/vector/src/shapes.rs:112-119。
func LinePath(ax, ay, bx, by, weight float64) Path {
	dx, dy := bx-ax, by-ay
	l := math.Hypot(dx, dy)
	hw := math.Max(weight, 0.0) / 2.0
	nx, ny := 0.0, hw
	if l > 0.0 {
		nx, ny = -dy/l*hw, dx/l*hw
	}
	return NewPath([]Subpath{PolygonSubpath([]Point{
		NewPoint(ax+nx, ay+ny), NewPoint(bx+nx, by+ny),
		NewPoint(bx-nx, by-ny), NewPoint(ax-nx, ay-ny),
	})})
}
