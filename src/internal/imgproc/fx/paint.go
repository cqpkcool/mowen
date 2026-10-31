// 颜料（Paint）与渐变：实色、五型渐变的取值算术，以及「覆盖率 × 颜料」的逐像素落地。
//
// 这一档补的是矢量族文件头里点名没搬的那半：crates/vector/src/lib.rs 的 Paint /
// CompiledShape::render_rgba。几何（覆盖率）在 vector.go 里算，颜色在这里取样，
// 两者相乘才是像点——顺序与源一致：先填后描，描色 source-over 压在填色上。
//
// 没搬的：图案填充（Fill::Pattern）。源里它在这个crate就已经回 Paint::None
// （lib.rs:286「需要文档的图案表，那在本 crate 之上」），Go 侧同样不算——
// 适配层收到图案填充必须点名告警「图案填充未移植」，不许静默画成透明。
// 源:crates/vector/src/lib.rs:228-457、:508-550。
package fx

import "math"

// GradientStyle 渐变的五种几何。零值 GradLinear 即源里的 #[default]，
// 枚举顺序照抄 crates/doc/src/effects.rs:15-22（Linear、Radial、Angle、Reflected、Diamond）。
type GradientStyle int

const (
	// GradLinear 线性：沿角度方向跨越一条弦。默认。
	GradLinear GradientStyle = iota
	// GradRadial 径向：从中心到半对角线。
	GradRadial
	// GradAngle 角度（锥形）：从渐变角度起顺时针扫一圈。
	GradAngle
	// GradReflected 对称：线性的一半跨度来回，中心在偏移后的圆心。
	GradReflected
	// GradDiamond 菱形：沿/跨两方向的绝对值之和，除半对角线。
	GradDiamond
)

// snapLayout 这两型要把端点折到整数像素栅格上（Photoshop 就是这么画的），
// 因而它们的落位需要 gradient_layout 那次预处理。源:lib.rs:323。
func (s GradientStyle) snapLayout() bool { return s == GradLinear || s == GradReflected }

// ColorStop 一条色标：位置（0..=1）+ 直通 RGBA。
// 源里是 (f32, Color)（Fill::Gradient.stops，crates/doc/src/lib.rs:303）；
// 这里的 RGBA 是「已经换算成 RGB 三分量 + alpha」的结果，
// 对应源:lib.rs:261-264 那个 rgba() 闭包——颜色模式换算属适配层，不在这一档。
type ColorStop struct {
	Loc  float32
	RGBA [4]float32
}

// OpacityStop 一条不透明度标：位置 + 该位置的整条颜料不透明度乘子。
// 源:Fill::Gradient.opacity_stops 的 (f32, f32)（crates/doc/src/lib.rs:311）。
type OpacityStop struct {
	Loc, Opacity float32
}

// GradientSpec 渐变的模型参数，十个字段一个不少（源里的 Fill::Gradient 变体，
// crates/doc/src/lib.rs:302-325）。源里那句「故意不写 ..」的注释是承重的：
// 新增字段必须在这里同时出现，否则「渲染没照顾到某个字段」就悄无声息。
type GradientSpec struct {
	// Stops 色标，可以乱序——编译时按位置排序（源:lib.rs:272）。
	Stops []ColorStop
	// Angle 渐变轴的角度，单位是度（不是弧度），y 向下因此正值视觉顺时针。
	Angle float32
	// Scale 跨度倍率；生效时被夹到最小 1e-3（源:lib.rs:380 的 scale.max(1e-3)）。
	Scale float32
	// Style 五型之一。
	Style GradientStyle
	// Reverse 取样后把 t 取反（1−t）。
	Reverse bool
	// OpacityStops 不透明度标；为空表示用每条色标自带的 alpha。可以乱序。
	OpacityStops []OpacityStop
	// Midpoints 每段的中点（相邻两条排序后的色标之间），缺的按 0.5。
	// 长度不必与 Stops 匹配：按下标取，越界即 0.5（源:mids.get(i).unwrap_or(0.5)）。
	Midpoints []float32
	// Offset 中心偏移，单位是「帧宽/高的比例」（PSD 的 Ofst）。
	Offset [2]float32
	// Dither 抖动：给颜色加一档噪声，打断 8 位的带状分层。
	Dither bool
	// Align 「与图层对齐」：真用自己的包盒当帧，假用画布当帧。默认真（源:effects::yes）。
	Align bool
}

// PaintKind 颜料的三态。源:lib.rs:230-250 的 enum Paint。
type PaintKind int

const (
	// PaintNone 什么都不画（alpha 恒 0）。源:Paint::None。
	PaintNone PaintKind = iota
	// PaintSolid 实色。源:Paint::Solid。
	PaintSolid
	// PaintGradient 渐变。源:Paint::Gradient。
	PaintGradient
)

// gradState 编译好的渐变：排序后的色标/不透明度标、整数栅格折过的落位与帧。
// 字段与源里的 Paint::Gradient 变体逐一对应（lib.rs:232-249）。
type gradState struct {
	stops   []ColorStop
	mid     []float32
	opacity []OpacityStop
	style   GradientStyle
	layout  [4]float32 // [生效角度, 生效倍率, 生效偏移 x, 生效偏移 y]
	reverse bool
	dither  bool
	frame   [4]float64 // x0, y0, x1, y1
}

// Paint 一份颜料：实色或编译好的渐变。源:lib.rs:230-250。
type Paint struct {
	Kind  PaintKind
	Solid [4]float32 // 仅 PaintSolid 有意义：直通 RGBA
	grad  *gradState
}

// SolidPaint 实色颜料。源:Paint::Solid(c)。
func SolidPaint(rgba [4]float32) Paint { return Paint{Kind: PaintSolid, Solid: rgba} }

// NoPaint 空颜料（画不出任何东西，也不报错）。源:Paint::None。
func NoPaint() Paint { return Paint{Kind: PaintNone} }

// GradientPaint 把渐变参数编译成颜料：帧按 align 取图层包盒或画布，
// 色标与不透明度标各自按位置排序，落位过 gradient_layout 的整数像素折位。
// 源:lib.rs:260-288（Paint::from_fill 的 Gradient 分支）。
func GradientPaint(spec GradientSpec, bounds, canvas [4]float64) Paint {
	frame := canvas
	if spec.Align {
		frame = bounds
	}
	stops := append([]ColorStop(nil), spec.Stops...)
	// total_cmp 排序：NaN 位置被排到端点而不是让排序跳过它，与源的稳定全序一致。
	sortStops(stops)
	opacity := append([]OpacityStop(nil), spec.OpacityStops...)
	sortOpacityStops(opacity)
	la, ls, lo := gradientLayout(spec.Style, spec.Angle, spec.Scale, spec.Offset, frame)
	return Paint{Kind: PaintGradient, grad: &gradState{
		stops: stops, mid: spec.Midpoints, opacity: opacity, style: spec.Style,
		layout:  [4]float32{la, ls, lo[0], lo[1]},
		reverse: spec.Reverse, dither: spec.Dither, frame: frame,
	}}
}

// sortStops 按位置升序排色标（源:stops.sort_by(total_cmp)）。
func sortStops(s []ColorStop) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && stopLess(s[j].Loc, s[j-1].Loc); j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// sortOpacityStops 同上，作用于不透明度标（源:opacity.sort_by(total_cmp)）。
func sortOpacityStops(s []OpacityStop) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && stopLess(s[j].Loc, s[j-1].Loc); j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// stopLess 位置的小于；total_cmp 的等价写法：把浮点位当符号-幅值整数比。
// 这里只需区分「正常值 + NaN 有个确定落位」，因此负 NaN 排最前、正 NaN 排最后，
// 与 Rust 的 total ordering 一致（源用的正是 total_cmp，不是 part_cmp）。
func stopLess(a, b float32) bool {
	return float32TotalCmp(a, b) < 0
}

// float32TotalCmp Rust f32::total_cmp 的等价序：符号-幅值映射成可比较的整数。
func float32TotalCmp(a, b float32) int {
	ia, ib := totalCmpKey(a), totalCmpKey(b)
	switch {
	case ia < ib:
		return -1
	case ia > ib:
		return 1
	default:
		return 0
	}
}

// totalCmpKey 把 f32 映成单调的 int64：负数翻转，正数直接抬。
func totalCmpKey(v float32) int64 {
	bits := int64(math.Float32bits(v))
	if bits < 0 {
		return ^bits
	}
	return bits
}

// GradientPaintForPath 按「形状层」的口径取帧再编译渐变：
// bounds 用路径自己的控制包盒（源里 `shape.path.control_bounds().unwrap_or((0,0,0,0))`），
// canvas 用递进来的矩形换算成连续坐标。这就是 CompiledShape::new 前那两行的算术。
// 源:crates/vector/src/lib.rs:471-479。
func GradientPaintForPath(spec GradientSpec, path *Path, canvas Rect) Paint {
	x0, y0, x1, y1, ok := path.ControlBounds()
	bounds := [4]float64{0, 0, 0, 0}
	if ok {
		bounds = [4]float64{x0, y0, x1, y1}
	}
	cb := [4]float64{float64(canvas.X0), float64(canvas.Y0), float64(canvas.X1), float64(canvas.Y1)}
	return GradientPaint(spec, bounds, cb)
}

// At (x, y) 处的直通 RGBA。坐标是像点中心（源在 render_rgba 里传 x+0.5, y+0.5）。
// 源:lib.rs:290-304（Paint::at）。
func (p Paint) At(x, y float64) [4]float32 {
	switch p.Kind {
	case PaintSolid:
		return p.Solid
	case PaintGradient:
		g := p.grad
		t := gradientT(g.style, g.layout[0], g.layout[1], g.reverse, [2]float32{g.layout[2], g.layout[3]}, g.frame, x, y)
		c := sampleStops(g.stops, g.mid, g.opacity, t)
		if g.dither {
			applyDither(&c, floorToI32(x), floorToI32(y))
		}
		return c
	default:
		return [4]float32{}
	}
}

// gradientUnits w×h 帧在 angle（弧度）下的 (弦长, 对角线长)。
// 线性与对称跨弦，其余三型跨半对角线。
//
// 平方写成乘法而不是 math.Pow：源里的 `.powi(2)` 按定义就是 x*x（精确一次乘法），
// Go 的 Pow 走 log/exp，规范只保证 1 ulp 级别——本机实测这几组入参两者同值，
// 但那是运气，不是语义。
// 源:lib.rs:307-315。
func gradientUnits(angle, w, h float64) (chord, length float64) {
	s, c := math.Sincos(angle)
	cw, sh := c*w, s*h
	length = math.Max(math.Sqrt(cw*cw+sh*sh), 1.0)
	chord = math.Max(math.Min(w/math.Max(math.Abs(c), 1e-6), h/math.Max(math.Abs(s), 1e-6)), 1.0)
	return chord, length
}

// gradientLayout 折到整数像素栅格后的 (角度, 倍率, 偏移)。
//
// 只有线性与对称需要折位；小帧上这一下会改动「生效角度」，源里那句注释是承重的。
// 任何输入非有限、或折完跨度不足半像素，都退回原值（不折）。
// 源:lib.rs:317-361。
func gradientLayout(style GradientStyle, angle, scale float32, offset [2]float32, frame [4]float64) (float32, float32, [2]float32) {
	if !style.snapLayout() || !isFinite(float64(angle)) || !isFinite(float64(scale)) ||
		!isFinite(float64(offset[0])) || !isFinite(float64(offset[1])) {
		return angle, scale, offset
	}
	w := math.Max(frame[2]-frame[0], 1.0)
	h := math.Max(frame[3]-frame[1], 1.0)
	cx := frame[0] + w/2.0 + float64(offset[0])*w
	cy := frame[1] + h/2.0 + float64(offset[1])*h
	chordOf := func(a float64) float64 {
		ch, _ := gradientUnits(a, w, h)
		return ch
	}
	a := float64(angle) * math.Pi / 180.0
	half := chordOf(a) * math.Max(float64(scale), 1e-3) / 2.0
	s, c := math.Sincos(a)
	dx, dy := c*half, -s*half
	// 截到像素栅格（给恰好落在整数上的情形留一点余量）。
	snap := func(v float64) float64 { return math.Floor(v + 1e-4) }
	end := [2]float64{snap(cx + dx), snap(cy + dy)}
	var start, mid [2]float64
	if style == GradReflected {
		start, mid = [2]float64{cx, cy}, [2]float64{cx, cy}
	} else {
		start = [2]float64{snap(cx - dx), snap(cy - dy)}
		mid = [2]float64{(start[0] + end[0]) / 2.0, (start[1] + end[1]) / 2.0}
	}
	vx, vy := end[0]-start[0], end[1]-start[1]
	length := math.Hypot(vx, vy)
	if length < 0.5 {
		return angle, scale, offset
	}
	a2 := math.Atan2(-vy, vx)
	// 对称只跨弦的一半（从中心起），线性跨整条弦。
	span := length
	if style == GradReflected {
		span = 2.0 * length
	}
	scale2 := float32(span / chordOf(a2))
	shift := [2]float32{float32((mid[0] - cx) / w), float32((mid[1] - cy) / h)}
	return float32(a2 * 180.0 / math.Pi), scale2, [2]float32{offset[0] + shift[0], offset[1] + shift[1]}
}

// gradientT 像点 (x, y) 在帧里的渐变参数 t（0..=1）。
//
// 中心按 offset（帧的比例）挪动；线性与对称取样用像点的左上角——那是 Photoshop 的
// 「整数像素端点」，靠 gradient_layout 的折位达成，而帧本身保持精确的小数包盒。
// t 超出 0..=1 一律夹住；源用的是 Rust 的 clamp，NaN 原样穿过去（不 panic、不贴边），
// 后面 sample_stops 拿 NaN 时两个 `t <=` 都为 false，于是落到最后一个色标。
// 源:lib.rs:363-392。
func gradientT(style GradientStyle, angle, scale float32, reverse bool, offset [2]float32, frame [4]float64, x, y float64) float32 {
	w := math.Max(frame[2]-frame[0], 1.0)
	h := math.Max(frame[3]-frame[1], 1.0)
	cx := frame[0] + w/2.0 + float64(offset[0])*w
	cy := frame[1] + h/2.0 + float64(offset[1])*h
	a := float64(angle) * math.Pi / 180.0
	s, c := math.Sincos(a)
	dx, dy := x-cx, y-cy
	along := dx*c - dy*s
	across := dx*s + dy*c
	chord, length := gradientUnits(a, w, h)
	mul := math.Max(float64(scale), 1e-3)
	chord *= mul
	length *= mul
	corner := 0.5 * (c - s)
	var t float64
	switch style {
	case GradLinear:
		t = (along-corner)/chord + 0.5
	case GradReflected:
		t = math.Abs((along - corner) / (chord / 2.0))
	case GradRadial:
		t = math.Hypot(dx, dy) / (length / 2.0)
	case GradDiamond:
		t = (math.Abs(along) + math.Abs(across)) / (length / 2.0)
	case GradAngle:
		// 从渐变角度起顺时针扫一圈。
		t = remEuclid((a-math.Atan2(-dy, dx))/tau, 1.0)
	}
	t = clampF64(t, 0.0, 1.0)
	if reverse {
		t = 1.0 - t
	}
	return float32(t)
}

const tau = 2.0 * math.Pi

// midpointReMap 段内位置 u 在中点为 m 时的重映射：颜色在 m 处恰好一半，两侧线性。
// m 先夹到 0.05..=0.95（夹到端点会让分母为 0），离 0.5 不足 1e-6 时原样返回。
// 源:lib.rs:394-406（midpoint_remap）。
func midpointRemap(u, m float32) float32 {
	m = clampF32(m, 0.05, 0.95)
	if math.Abs(float64(m-0.5)) < 1e-6 {
		return u
	}
	if u <= m {
		return 0.5 * u / m
	}
	return 0.5 + 0.5*(u-m)/(1.0-m)
}

// sampleColor 色标（含中点）在 t 处的颜色。源:lib.rs:408-423。
func sampleColor(stops []ColorStop, mids []float32, t float32) [4]float32 {
	if len(stops) == 0 {
		return [4]float32{}
	}
	first, last := stops[0], stops[len(stops)-1]
	if t <= first.Loc {
		return first.RGBA
	}
	for i := 0; i+1 < len(stops); i++ {
		a, b := stops[i], stops[i+1]
		if t <= b.Loc {
			u := float32(0.0)
			if b.Loc > a.Loc {
				u = (t - a.Loc) / (b.Loc - a.Loc)
			}
			m := float32(0.5)
			if i < len(mids) {
				m = mids[i]
			}
			k := midpointRemap(u, m)
			var out [4]float32
			for ch := 0; ch < 4; ch++ {
				out[ch] = a.RGBA[ch] + (b.RGBA[ch]-a.RGBA[ch])*k
			}
			return out
		}
	}
	return last.RGBA
}

// sampleOpacity 不透明度标在 t 处的值；空表回 1.0。源:lib.rs:425-438。
func sampleOpacity(stops []OpacityStop, t float32) float32 {
	if len(stops) == 0 {
		return 1.0
	}
	first, last := stops[0], stops[len(stops)-1]
	if t <= first.Loc {
		return first.Opacity
	}
	for i := 0; i+1 < len(stops); i++ {
		a, b := stops[i], stops[i+1]
		if t <= b.Loc {
			u := float32(0.0)
			if b.Loc > a.Loc {
				u = (t - a.Loc) / (b.Loc - a.Loc)
			}
			return a.Opacity + (b.Opacity-a.Opacity)*u
		}
	}
	return last.Opacity
}

// sampleStops t 处的颜色与 alpha：颜色走色标+中点，alpha 再乘不透明度标（非空时）。
// 源:lib.rs:440-448。
func sampleStops(stops []ColorStop, mids []float32, opacity []OpacityStop, t float32) [4]float32 {
	c := sampleColor(stops, mids, t)
	if len(opacity) > 0 {
		c[3] *= sampleOpacity(opacity, t)
	}
	return c
}

// ditherNoise 由位置哈希出的 [0,1) 噪声，逐位照抄 Rust：
// 三个 uint32 的式子全部自然溢出回绕，最后取低 16 位除 65535。
// 源:crates/color/src/lib.rs:13-22。
func ditherNoise(x, y int32) float32 {
	h := uint32(x)*0x9E3779B1 ^ uint32(y)*0x85EBCA77
	h ^= h >> 15
	h *= 0x2C1B3C6D
	h ^= h >> 12
	return float32(uint16(h&0xFFFF)) / 65535.0
}

// applyDither 给颜色的三原色通道加一档噪声（alpha 不动），再加减夹回 0..=1。
// 源:lib.rs:450-457（dither()）。
func applyDither(c *[4]float32, x, y int32) {
	n := (ditherNoise(x, y) - 0.5) / 255.0
	for ch := 0; ch < 3; ch++ {
		c[ch] = clampF32(c[ch]+n, 0.0, 1.0)
	}
}

// clampF32 夹到 lo..=hi，写法逐字对齐 Rust 的 f32::clamp：
// 只比大小，NaN 两次比较都是 false 于是原样返回。
// oracle 实测（scratch/psedit/oracle/gradient_values.tsv 的 MID NaN 行）：
// `midpoint_remap(NaN, 0.1)` 出 NaN，既不 panic 也不贴到 lo——之前这里写成「NaN 落 lo」
// 是我对方言的误解，会把 NaN 悄悄洗成 0.05，下游那段插值因此拿到一个假的中点。
// 源:std f32::clamp（`if self < min { min } else if self > max { max } else { self }`）。
func clampF32(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// FillRGBA 把路径的填充覆盖率乘上颜料，出 rect 每像素的直通 RGBA，行主序。
//
// 这是源里 render_rgba 的填充分支（lib.rs:513-523）：覆盖率为 0 的格子留 [0,0,0,0]，
// 否则取像点中心 (x+0.5, y+0.5) 的颜料，把 alpha 乘上覆盖率。
// 颜料是不透明实色时 alpha 就等于覆盖率——面积类判据因此可以直接量覆盖率。
func FillRGBA(path *Path, p Paint, rect Rect) [][4]float32 {
	w := int(rect.Width())
	h := int(rect.Height())
	n := w * h
	out := make([][4]float32, n)
	if n == 0 {
		return out
	}
	cov := FillRasterizer(path, DefaultTolerance).FillCoverage(rect)
	for i, c := range cov {
		if c <= 0.0 {
			continue
		}
		x := float64(rect.X0+int32(i%w)) + 0.5
		y := float64(rect.Y0+int32(i/w)) + 0.5
		px := p.At(x, y)
		px[3] *= c
		out[i] = px
	}
	return out
}

// PaintOver 把一份颜料按覆盖率 source-over 压进已有的像点数组。
//
// 这就是源里 render_rgba 的描边分支（lib.rs:524-547）：直通 alpha 的 source-over，
// 覆盖率与整条笔画的不透明度一起乘进源 alpha；覆盖率为 0 的格子整个跳过。
// 内/外描边的裁切在调用前就折进 cov（见 StrokeAlignedCoverage），这里只管落色。
// opacity 是笔画自己的不透明度（源里 s.opacity.clamp(0,1)，夹它的是调用方）。
func PaintOver(dst [][4]float32, p Paint, cov []float32, rect Rect, opacity float32) {
	w := int(rect.Width())
	for i, c := range cov {
		if i >= len(dst) || c <= 0.0 {
			continue
		}
		x := float64(rect.X0+int32(i%w)) + 0.5
		y := float64(rect.Y0+int32(i/w)) + 0.5
		s := p.At(x, y)
		sa := s[3] * c * opacity
		da := dst[i][3]
		a := sa + da*(1.0-sa)
		if a > 0.0 {
			for k := 0; k < 3; k++ {
				dst[i][k] = (s[k]*sa + dst[i][k]*da*(1.0-sa)) / a
			}
		}
		dst[i][3] = a
	}
}

// RenderShapeRGBA 画一个形状：先填后描，描色压在填色上。
//
// 源里这一层是 CompiledShape::render_rgba（lib.rs:508-550）。Go 侧不建 CompiledShape：
// 形状层模型（哪个填充、哪条描边、各自颜料与落位）由编排层持有并逐字段递进来，
// 这里只收「覆盖率已经算好」的两组原料，免得在算术层再养一份模型。
// 源:crates/vector/src/lib.rs:459-550。
func RenderShapeRGBA(fill [][4]float32, strokePaint Paint, strokeCov []float32, strokeOpacity float32, rect Rect) [][4]float32 {
	out := fill
	if len(out) == 0 {
		out = make([][4]float32, len(strokeCov))
	}
	if strokePaint.Kind != PaintNone {
		PaintOver(out, strokePaint, strokeCov, rect, strokeOpacity)
	}
	return out
}
