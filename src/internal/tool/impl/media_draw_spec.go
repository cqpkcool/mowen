// 绘图与选区工具层的入参装配：把画布节点递出的 JSON 折成 imgproc 门面的规格。
//
// 这一层只做三件事，一条算术都不重写：
//   - 货币换算：颜色与 alpha 收 0..255（模型与 Photoshop 面板都在这一档说话），
//     fx 的数值底座是 0..1，换算只住在 u8To1 这一处、只发生一次；
//   - 取值域闸：NaN/±无穷、越界颜色、负容差在这里报成人话，不递给填充算法去产生
//     「面积取决于比较顺序」的垃圾；
//   - 「给了但这一条读不到」的点名：每个对象都带一份「这条 kind 读哪些键」的清单，
//     没读到的键逐条告警。JSON 的嵌套对象没有 additionalProperties 那道闸，
//     静默忽略一个旋钮是本族最贵的错——模型以为设了容差，实际没有。
package impl

import (
	"fmt"
	"math"
	"strings"

	"github.com/mowen/mowen-go/src/internal/imgproc"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// u8To1 8 位格 → 0..1 直通浮点，本族颜色唯一的换算点。
// 口径对齐 fx.Surface.FromNRGBA 的 v/255：工具层收 0..255、fx 收 0..1，
// 若在门面里再乘一次就变成两套货币，容差与色彩范围那几支都是按 8 位格计价的。
func u8To1(v float64) float32 { return float32(v) / 255.0 }

// checkFinite 几个数都必须是有限值。NaN 与 ±无穷不许进几何与颜色。
func checkFinite(label string, vs ...float64) error {
	for i, v := range vs {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("%s 的第 %d 个数值不是有限值", label, i+1)
		}
	}
	return nil
}

// colorRGBA 颜色数组 → [4]float32（0..1 直通 RGBA）。
// 收 [r,g,b] 或 [r,g,b,a]，每一项取值域 0..255；缺 alpha 按不透明（255）。
func colorRGBA(v any, label string) ([4]float32, error) {
	arr := jsonx.ToArray(v)
	if len(arr) < 3 || len(arr) > 4 {
		return [4]float32{}, fmt.Errorf("%s 要的是 3 或 4 个数的数组（[r,g,b] 或 [r,g,b,a]，取值 0..255），拿到 %d 个", label, len(arr))
	}
	vals := make([]float64, 4)
	for i := 0; i < 3; i++ {
		vals[i] = jsonx.ToFloat(arr[i])
	}
	vals[3] = 255
	if len(arr) == 4 {
		vals[3] = jsonx.ToFloat(arr[3])
	}
	if err := checkFinite(label, vals...); err != nil {
		return [4]float32{}, err
	}
	for i, x := range vals {
		if x < 0 || x > 255 {
			return [4]float32{}, fmt.Errorf("%s 的第 %d 项 %.6g 不在 0..255 之内", label, i+1, x)
		}
	}
	return [4]float32{u8To1(vals[0]), u8To1(vals[1]), u8To1(vals[2]), u8To1(vals[3])}, nil
}

// xyOf 一个二维量 → [2]float64。两种写法都收：{"x":..,"y":..} 与 [x,y]。
// 收两种是因为种子/偏移/中心点这类量在 JSON 里没有公认形状，
// 只认一种会让模型换写法重试同一件事。
func xyOf(v any, label string) ([2]float64, error) {
	if o := jsonx.ToObject(v); o != nil && (o.Has("x") || o.Has("y")) {
		out := [2]float64{o.Float("x"), o.Float("y")}
		if err := checkFinite(label, out[0], out[1]); err != nil {
			return out, err
		}
		return out, nil
	}
	arr := jsonx.ToArray(v)
	if len(arr) == 2 {
		out := [2]float64{jsonx.ToFloat(arr[0]), jsonx.ToFloat(arr[1])}
		if err := checkFinite(label, out[0], out[1]); err != nil {
			return out, err
		}
		return out, nil
	}
	return [2]float64{}, fmt.Errorf("%s 要的是 {x,y} 对象或 [x,y] 两个数", label)
}

// pointsOf 顶点表 → [][2]float64，每项收 {x,y} 或 [x,y]。
func pointsOf(v any, label string) ([][2]float64, error) {
	arr := jsonx.ToArray(v)
	if len(arr) == 0 {
		return nil, fmt.Errorf("%s 要的是顶点数组（每项写成 {x,y} 或 [x,y]）", label)
	}
	out := make([][2]float64, 0, len(arr))
	for i, it := range arr {
		p, e := xyOf(it, fmt.Sprintf("%s 的第 %d 个顶点", label, i+1))
		if e != nil {
			return nil, e
		}
		out = append(out, p)
	}
	return out, nil
}

// radiiOf 圆角半径：CSS 简写的 1..4 个值 → 四角 [左上,右上,右下,左下]。
// 顺序与 fx.ClampRadii 的配对关系同源（shape.go:22-26：上边配 (tl,tr)、右边配 (tr,br)…），
// 配错会画出歪的圆角，而歪的程度肉眼看不出来。
func radiiOf(v any, label string) ([4]float64, error) {
	arr := jsonx.ToArray(v)
	if len(arr) == 0 || len(arr) > 4 {
		return [4]float64{}, fmt.Errorf("%s 要 1 到 4 个数（1=四角同、2=横/纵、3=左上/横/右下、4=逐角），拿到 %d 个", label, len(arr))
	}
	vals := make([]float64, len(arr))
	for i, it := range arr {
		vals[i] = jsonx.ToFloat(it)
	}
	if err := checkFinite(label, vals...); err != nil {
		return [4]float64{}, err
	}
	for i, r := range vals {
		if r < 0 {
			return [4]float64{}, fmt.Errorf("%s 的第 %d 个半径 %.6g 为负（半径只能是 0 或正数，超限会按 CSS 那套整组等比缩小）", label, i+1, r)
		}
	}
	switch len(vals) {
	case 1:
		return [4]float64{vals[0], vals[0], vals[0], vals[0]}, nil
	case 2:
		return [4]float64{vals[0], vals[1], vals[0], vals[1]}, nil
	case 3:
		return [4]float64{vals[0], vals[1], vals[2], vals[1]}, nil
	default:
		return [4]float64{vals[0], vals[1], vals[2], vals[3]}, nil
	}
}

// keySet 键名清单 → 集合。读到的与认得出的两份清单都用它构造。
func keySet(names ...string) map[string]bool {
	out := make(map[string]bool, len(names))
	for _, n := range names {
		out[n] = true
	}
	return out
}

// auditKeys 点名「这个对象里给了哪些没被读到的旋钮」。
//
// read 是这一条按其 kind 真会读的键，vocab 是该类对象全部认识的键。
// 只告警不报错：多给一个键不该让整次绘制失败，但它必须被说出来——
// 静默收下就是一句「我设了容差」而画面上没有任何东西对应它。
func auditKeys(label string, m jsonx.Object, read, vocab map[string]bool) []string {
	var out []string
	for _, k := range m.Keys() {
		if read[k] {
			continue
		}
		if !vocab[k] {
			out = append(out, fmt.Sprintf("%s 里的 %q 认不出，没有任何东西读它（检查拼写与大小写）", label, k))
			continue
		}
		out = append(out, fmt.Sprintf("%s 给了 %q，但这一条不读它（它只在别的种类里生效）", label, k))
	}
	return out
}

// 三类对象的键词汇表：vocab 是全量认识集，readBy 是「这个 kind 真读哪些」。
// 新增一个字段必须同时补进两份清单，否则新字段会被自己的审计误报成「认不出」。
var (
	// paintVocab 颜料对象的键（PaintSpec 的 JSON 形状）。
	paintVocab = keySet("kind", "color", "angle", "scale", "reverse", "dither", "align",
		"offset", "stops", "opacity_stops", "midpoints")
	// strokeVocab 描边对象的键（StrokeSpec 的 JSON 形状）。
	// color 在列是扁平实色兼容（flatSolidPaint）真读它，不是给审计凑数的。
	strokeVocab = keySet("paint", "color", "width", "cap", "join", "align", "miter_limit",
		"dashes", "dash_offset", "opacity")
	// modifyVocab 选区形变对象的键（ModifySpec 的 JSON 形状）。
	modifyVocab = keySet("expand", "contract", "border", "feather", "smooth")
	// opVocab 一条绘图指令的全部键。
	opVocab = keySet("kind", "x", "y", "width", "height", "radii", "points", "sides",
		"star_ratio", "x1", "y1", "x2", "y2", "weight", "fill", "stroke", "blend_mode",
		"opacity", "seed", "tolerance", "contiguous", "anti_alias", "color",
		"lock_transparency", "source_image", "offset", "mask_path")
	// selVocab 一条选区的全部键。
	selVocab = keySet("kind", "mode", "x", "y", "width", "height", "points", "point",
		"seed", "tolerance", "contiguous", "anti_alias", "color", "fuzziness",
		"samples", "localize_radius", "hue_center", "tone_lo", "tone_hi", "tone_falloff",
		"lab_lo", "lab_hi", "grid8")
)

// drawKindOrder 一条绘图指令可用的 kind，顺序与 imgproc.applyOp/buildPath 的分派一一对应，
// 也是 schema 文案与错误文案共用的那份权威清单（写两处就会分叉成两处）。
// 源:imgproc/draw.go:32-47 的 DrawRect…DrawImage 八枚常量。
var drawKindOrder = []string{imgproc.DrawRect, imgproc.DrawRoundedRect, imgproc.DrawEllipse,
	imgproc.DrawPolygon, imgproc.DrawStar, imgproc.DrawLine, imgproc.DrawBucket, imgproc.DrawImage}

// drawKinds 上面那份清单的查表形态。
var drawKinds = keySet(drawKindOrder...)

// drawPaintedKinds 走「路径 → 填充/描边」的那六种：只有它们接受 op 级扁平 color 当实色填充。
// bucket 的 color 是泛洪颜料、image 压根不读颜料（它的像素来自 source_image），别串台。
var drawPaintedKinds = keySet(imgproc.DrawRect, imgproc.DrawRoundedRect, imgproc.DrawEllipse,
	imgproc.DrawPolygon, imgproc.DrawStar, imgproc.DrawLine)

// drawKindsText 清单的展示形态："rect / rounded_rect / …"。
func drawKindsText() string { return strings.Join(drawKindOrder, " / ") }

// opReadBy 一条绘图指令的 kind → 真会读的键。出处是 imgproc.applyOp/buildPath 的分派：
// 少写一个键名就是把自己的工具描述与门面行为分叉成两处。
func opReadBy(kind string) map[string]bool {
	base := keySet("kind", "blend_mode", "opacity")
	// color 在列：形状没给 fill 时它被 flatSolidPaint 取成实色填充（真机复现过模型连两轮都只写 color）。
	shape := keySet("x", "y", "width", "height", "fill", "stroke", "color")
	switch kind {
	case "rect":
		return unionKeys(base, shape)
	case "rounded_rect":
		return unionKeys(base, shape, keySet("radii"))
	case "ellipse":
		return unionKeys(base, shape)
	case "polygon":
		return unionKeys(base, shape, keySet("points", "sides"))
	case "star":
		return unionKeys(base, shape, keySet("sides", "star_ratio"))
	case "line":
		// stroke 也在读：line 会读它只为留一条「整条忽略」的告警（draw.go:377）。
		return unionKeys(base, keySet("x1", "y1", "x2", "y2", "weight", "fill", "stroke", "color"))
	case "bucket":
		return unionKeys(base, keySet("seed", "tolerance", "contiguous", "anti_alias", "color", "lock_transparency"))
	case "image":
		return unionKeys(base, keySet("source_image", "offset", "mask_path"))
	default:
		// 认不出的 kind 在 parseDrawOp 入口就被逐条跳过了（文案里带着权威清单），走不到这里。
		return opVocab
	}
}

// selReadBy 一条选区的 kind → 真会读的键，出处是 imgproc.coverageOf 的分派。
func selReadBy(kind string) map[string]bool {
	base := keySet("kind", "mode")
	switch kind {
	case "rect":
		return unionKeys(base, keySet("x", "y", "width", "height"))
	case "ellipse":
		return unionKeys(base, keySet("x", "y", "width", "height", "anti_alias"))
	case "polygon":
		return unionKeys(base, keySet("points", "anti_alias"))
	case "line_row", "line_column":
		return unionKeys(base, keySet("point"))
	case "wand":
		return unionKeys(base, keySet("seed", "tolerance", "contiguous", "anti_alias"))
	case "color_range":
		return unionKeys(base, keySet("color", "fuzziness"))
	case "color_range_samples":
		return unionKeys(base, keySet("samples", "fuzziness", "localize_radius"))
	case "color_range_lab":
		// samples 在这一支只提供取样点位置（fx.ColorRangeLab 读 localized.At），
		// 颜色由 lab_lo/lab_hi 的盒决定，所以两者都算「读到」。
		return unionKeys(base, keySet("samples", "fuzziness", "localize_radius", "lab_lo", "lab_hi", "grid8"))
	case "hue_range":
		return unionKeys(base, keySet("hue_center"))
	case "tone_range":
		return unionKeys(base, keySet("tone_lo", "tone_hi", "tone_falloff"))
	case "invert":
		return base
	default:
		return selVocab
	}
}

// unionKeys 并集，用于上面两张分派表。
func unionKeys(S ...map[string]bool) map[string]bool {
	out := map[string]bool{}
	for _, s := range S {
		for k := range s {
			out[k] = true
		}
	}
	return out
}

// parsePaint 一份颜料 → imgproc.PaintSpec。
// 回 (nil, nil) 表示「这个键压根没给」，调用方按「不填/不描」办；
// 给了 solid 却没给 color 是错误而不是黑色透明：门面会照 alpha 0 画成完全透明，
// 于是「画了、回执说成功、图上是空的」。
//
// 颜料对象只有一种形状，所以「认识的键」全都读得到：这里只会报拼错的那一类。
func parsePaint(m jsonx.Object, label string, warns *[]string) (*imgproc.PaintSpec, error) {
	if m == nil || len(m) == 0 {
		return nil, nil
	}
	*warns = append(*warns, auditKeys(label, m, paintVocab, paintVocab)...)
	ps := &imgproc.PaintSpec{Kind: strings.ToLower(strings.TrimSpace(m.Str("kind")))}
	if hasKey(m, "color") {
		c, e := colorRGBA(m.Get("color"), label+" 的 color")
		if e != nil {
			return nil, e
		}
		ps.Color = c
	} else if ps.Kind == "" || ps.Kind == "solid" {
		return nil, fmt.Errorf("%s 是实色颜料但没给 color（要的是 0..255 的 [r,g,b,a]；不想填就写 kind:\"none\"）", label)
	}
	if hasKey(m, "angle") {
		ps.Angle = float32(m.Float("angle"))
	}
	if hasKey(m, "scale") {
		v := m.Float("scale")
		if v < 0 {
			return nil, fmt.Errorf("%s 的 scale %.6g 不能为负（留空或 1 都是原跨度，0 按 1.0 办）", label, v)
		}
		ps.Scale = float32(v)
	}
	ps.Reverse = m.Bool("reverse")
	ps.Dither = m.Bool("dither")
	if hasKey(m, "align") {
		a := m.Bool("align")
		ps.Align = &a
	}
	if hasKey(m, "offset") {
		o, e := xyOf(m.Get("offset"), label+" 的 offset")
		if e != nil {
			return nil, e
		}
		ps.Offset = [2]float32{float32To32(o[0]), float32To32(o[1])}
	}
	if stops := m.Arr("stops"); len(stops) > 0 {
		for i := 0; i < len(stops); i++ {
			sm := stops.Obj(i)
			if sm == nil {
				return nil, fmt.Errorf("%s 的第 %d 枚色标不是对象", label, i+1)
			}
			if !hasKey(sm, "color") {
				return nil, fmt.Errorf("%s 的第 %d 枚色标没给 color（0..255 的 [r,g,b,a]）", label, i+1)
			}
			c, e := colorRGBA(sm.Get("color"), fmt.Sprintf("%s 的第 %d 枚色标", label, i+1))
			if e != nil {
				return nil, e
			}
			at := sm.Float("at")
			if at < 0 || at > 1 {
				return nil, fmt.Errorf("%s 的第 %d 枚色标位置 %.6g 不在 0..1 之内", label, i+1, at)
			}
			ps.Stops = append(ps.Stops, imgproc.PaintStop{At: float32(at), Color: c})
		}
	}
	if ops := m.Arr("opacity_stops"); len(ops) > 0 {
		for i := 0; i < len(ops); i++ {
			om := ops.Obj(i)
			if om == nil {
				return nil, fmt.Errorf("%s 的第 %d 枚不透明度标不是对象", label, i+1)
			}
			at, o := om.Float("at"), om.Float("opacity")
			if at < 0 || at > 1 || o < 0 || o > 1 {
				return nil, fmt.Errorf("%s 的第 %d 枚不透明度标：位置与不透明度都要在 0..1（拿到 %.6g / %.6g）", label, i+1, at, o)
			}
			ps.OpacityStops = append(ps.OpacityStops, imgproc.PaintOpacityStop{At: float32(at), Opacity: float32(o)})
		}
	}
	if mid := m.Arr("midpoints"); len(mid) > 0 {
		ps.Midpoints = make([]float32, 0, len(mid))
		for i, v := range mid {
			f := jsonx.ToFloat(v)
			if f < 0 || f > 1 {
				return nil, fmt.Errorf("%s 的第 %d 个中点 %.6g 不在 0..1 之内", label, i+1, f)
			}
			ps.Midpoints = append(ps.Midpoints, float32(f))
		}
	}
	return ps, nil
}

// flatSolidPaint 扁平实色颜料兼容：在「颜料本该写成对象」的那个位置上直接给了 color 时补一份实色。
//
// 只认 color 这一个键、只补成 solid，是一道刻意收窄的口子，不是没做完的兼容：
//   - kind 在 op 上是形状种类、在 paint 上是颜料类型，同名不同义；
//   - align 在 stroke 上是笔画落位、在 paint 上是渐变帧对齐，同样不能猜；
//   - offset 在 op 上是叠图位置、在 paint 上是渐变帧偏移；
//   - 渐变没有色标就没有意义，而色标表放在扁平位置迟早与别的关键名撞车。
//
// 这四个旋钮要生效仍得写进 fill / stroke.paint，那里没有歧义。
// 回 (nil, nil) 表示这个对象里没有 color，调用方按「没给颜料」继续办。
//
// 真机复现过的失效形态（run lr-mvdaqtp42jf99930）：Qwen 连着两轮都写
// stroke:{color,width,cap,join} 与 op:{color,kind:"rounded_rect"} —— 那是 SVG/CSS 的写法、
// 也是 Photoshop 面板的写法。当时硬要嵌套对象，一条坏指令把同批写对的 8 条一起带走，
// 工作目录里最终一个文件都没有。
func flatSolidPaint(m jsonx.Object, label string) (*imgproc.PaintSpec, error) {
	if !hasKey(m, "color") {
		return nil, nil
	}
	c, e := colorRGBA(m.Get("color"), label+" 的 color")
	if e != nil {
		return nil, e
	}
	return &imgproc.PaintSpec{Color: c}, nil
}

// parseStroke 一条描边 → imgproc.StrokeSpec。颜料住在 paint 里而不是平铺：
// 平铺会让 align 这一个键同时是「渐变与图层对齐」和「笔画落在轮廓内侧/外侧」，
// 那两者在 JSON 里无法区分，静默挑一个就画错一半。
// 所以扁平兼容只补实色（见 flatSolidPaint），align 一律归笔画落位，渐变帧对齐仍必须写进 paint。
func parseStroke(m jsonx.Object, label string, warns *[]string) (*imgproc.StrokeSpec, error) {
	if m == nil || len(m) == 0 {
		return nil, nil
	}
	*warns = append(*warns, auditKeys(label+" 的 stroke", m, strokeVocab, strokeVocab)...)
	paint, e := parsePaint(m.Obj("paint"), label+" 的 paint", warns)
	if e != nil {
		return nil, e
	}
	if paint == nil {
		paint, e = flatSolidPaint(m, label+" 的 stroke")
		if e != nil {
			return nil, e
		}
		if paint != nil {
			*warns = append(*warns, fmt.Sprintf("%s 的 stroke 用了扁平 color：已按实色描边取用，渐变与帧对齐要写进 stroke.paint", label))
		}
	} else if hasKey(m, "color") {
		// 两种写法同时在场：嵌套的赢，但被让位的那一枚必须说出来（静默收下是本族最贵的错）。
		*warns = append(*warns, fmt.Sprintf("%s 的 stroke 同时给了 color 与 paint：取 paint，扁平的 color 没用上", label))
	}
	if paint == nil {
		return nil, fmt.Errorf("%s 的 stroke 没有颜料：把 color（0..255 的 [r,g,b,a]）平铺在 stroke 里，或给嵌套的 stroke.paint（实色 {\"kind\":\"solid\",\"color\":[…]}、渐变 {\"kind\":\"linear\",\"stops\":[…]}）；不想描就别写 stroke 这一项", label)
	}
	s := &imgproc.StrokeSpec{Paint: *paint}
	s.Width = 1.0
	if hasKey(m, "width") {
		s.Width = m.Float("width")
	}
	s.Cap = strings.ToLower(strings.TrimSpace(m.Str("cap")))
	s.Join = strings.ToLower(strings.TrimSpace(m.Str("join")))
	s.Align = strings.ToLower(strings.TrimSpace(m.Str("align")))
	if hasKey(m, "miter_limit") {
		s.MiterLimit = m.Float("miter_limit")
	}
	if d := m.Arr("dashes"); len(d) > 0 {
		s.Dashes = make([]float64, 0, len(d))
		for i, v := range d {
			f := jsonx.ToFloat(v)
			if math.IsNaN(f) || math.IsInf(f, 0) {
				return nil, fmt.Errorf("%s 的第 %d 段虚线长度不是有限值", label, i+1)
			}
			if f < 0 {
				return nil, fmt.Errorf("%s 的第 %d 段虚线长度 %.6g 为负", label, i+1, f)
			}
			s.Dashes = append(s.Dashes, f)
		}
	}
	if hasKey(m, "dash_offset") {
		s.DashOffset = m.Float("dash_offset")
	}
	o, e := parseOpacity(m, label+" 的 stroke")
	if e != nil {
		return nil, e
	}
	s.Opacity = o
	return s, nil
}

// parseOpacity 整笔/整条笔画的不透明度：0..1 的小数。
// 留空按源默认 1；显式写 0 在这里报错而不是照办——门面把 <=0 当成「没填」而画成不透明
// （Go 的零值分不出这两种），照办的结果与模型要的正好相反。
func parseOpacity(m jsonx.Object, label string) (float32, error) {
	if !hasKey(m, "opacity") {
		return 1.0, nil
	}
	v := m.Float("opacity")
	if v <= 0 || v > 1 {
		return 1.0, fmt.Errorf("%s opacity 要的是 0 到 1 的小数（拿到 %.6g）。要这一笔不出现就别写这条指令：留空或写 0 都会被当成「没填」而画成完全不透明", label, v)
	}
	return float32(v), nil
}

// drawOpsParsed parseDrawOps 的产出：能画的指令、它们各自的原数组序号、逐条没解析成的、以及告警。
type drawOpsParsed struct {
	// ops 成功装配出来的指令，相对顺序与原数组一致。
	ops []imgproc.DrawOp
	// origins 与 ops 一一对应：这条指令在模型写的那份 ops 数组里的 1 基序号。
	// 被跳过的指令不占位，所以门面回执里的序号必须靠这张表换算回去——否则模型看到的
	// 「第 3 条」其实是它写的第 4 条，它会改错对象，下一轮原样再犯。
	origins []int
	// skipped 逐条没能解析成的指令：Index 是原数组序号，Reason 点名改哪儿、为什么。
	skipped []imgproc.SkippedDraw
	// warns 「给了但这一条读不到」的逐条点名，以及扁平兼容取用时的说明。
	warns []string
}

// parseDrawOps 指令数组 → 可执行的指令 + 逐条账面。
//
// 「一条坏指令废整次调用」是本族最贵的失效形态（真机复现过：9 条里第 9 条描边写成扁平的，
// 前 8 条一起没画，工作目录空空如也，交付验收连判三轮「未提供任何实际设计」）。
// 所以这里逐条收：坏的那条进 skipped 并带上改法，其余照画。
// 门面自己的硬错（几何越界那一类）仍然作废整次调用——那是 imgproc.Draw 的契约，不在这一层改。
func parseDrawOps(ctx *services.ToolContext, items jsonx.Array) drawOpsParsed {
	var p drawOpsParsed
	for i := 0; i < len(items); i++ {
		label := fmt.Sprintf("第 %d 条指令", i+1)
		m := items.Obj(i)
		kind := ""
		if m != nil {
			kind = strings.ToLower(strings.TrimSpace(m.Str("kind")))
		}
		op, e := parseDrawOp(ctx, m, kind, label, &p.warns)
		if e != nil {
			p.skipped = append(p.skipped, imgproc.SkippedDraw{Index: i + 1, Kind: kind, Reason: e.Error()})
			continue
		}
		p.ops = append(p.ops, op)
		p.origins = append(p.origins, i+1)
	}
	return p
}

// parseDrawOp 一条指令 → imgproc.DrawOp，叠图那一条顺便把要用的图片读进来。
// 出错只否这一条，记账交给调用方；m 不是对象（模型把它写成了字符串）也算这一条的错。
func parseDrawOp(ctx *services.ToolContext, m jsonx.Object, kind, label string, warns *[]string) (imgproc.DrawOp, error) {
	var op imgproc.DrawOp
	if m == nil {
		return op, fmt.Errorf("%s 不是一个对象", label)
	}
	// kind 先闸：以前由门面报错并作废整次调用，现在在这里逐条跳过（清单只有 drawKinds 这一处）。
	if !drawKinds[kind] {
		return op, fmt.Errorf("认不出的指令种类 %q（可用的：%s）", kind, drawKindsText())
	}
	*warns = append(*warns, auditKeys(label, m, opReadBy(kind), opVocab)...)
	op = imgproc.DrawOp{Kind: kind, BlendMode: strings.ToLower(strings.TrimSpace(m.Str("blend_mode")))}
	if v, e := parseOpacity(m, label); e != nil {
		return op, e
	} else {
		op.Opacity = v
	}
	op.X, op.Y = m.Float("x"), m.Float("y")
	op.W, op.H = m.Float("width"), m.Float("height")
	if hasKey(m, "radii") {
		r, e := radiiOf(m.Get("radii"), label+" 的 radii")
		if e != nil {
			return op, e
		}
		op.Radii = r
	}
	if hasKey(m, "points") {
		ps, e := pointsOf(m.Get("points"), label+" 的 points")
		if e != nil {
			return op, e
		}
		op.Points = ps
	}
	// sides 先夹 0：直接 uint32(负数) 会绕回天文数字，而 fx.PolygonPath 那边按边数分配顶点。
	op.Sides = uint32(maxInt(0, m.Int("sides")))
	op.StarRatio = m.Float("star_ratio")
	op.X1, op.Y1, op.X2, op.Y2 = m.Float("x1"), m.Float("y1"), m.Float("x2"), m.Float("y2")
	op.Weight = m.Float("weight")
	fill, e := parsePaint(m.Obj("fill"), label+" 的 fill", warns)
	if e != nil {
		return op, e
	}
	if fill == nil && drawPaintedKinds[kind] {
		// 形状没给 fill 时，op 级 color 按实色填充取用（模型最自然的写法，理由见 flatSolidPaint）。
		fill, e = flatSolidPaint(m, label)
		if e != nil {
			return op, e
		}
		if fill != nil {
			*warns = append(*warns, fmt.Sprintf("%s 用了扁平 color：已按实色填充取用，渐变要写进 fill", label))
		}
	} else if fill != nil && drawPaintedKinds[kind] && hasKey(m, "color") {
		// 两种写法同时在场：嵌套的赢，但被让位的那一枚必须说出来（静默收下是本族最贵的错）。
		*warns = append(*warns, fmt.Sprintf("%s 同时给了 color 与 fill：取 fill，扁平的 color 没用上", label))
	}
	op.Fill = fill
	stroke, e := parseStroke(m.Obj("stroke"), label, warns)
	if e != nil {
		return op, e
	}
	op.Stroke = stroke
	if hasKey(m, "seed") {
		s, e := xyOf(m.Get("seed"), label+" 的 seed")
		if e != nil {
			return op, e
		}
		op.Seed = [2]int32{int32(math.Round(s[0])), int32(math.Round(s[1]))}
	}
	op.Tolerance = float32(m.Float("tolerance"))
	if op.Tolerance < 0 {
		return op, fmt.Errorf("%s 的容差 %.6g 为负（0 是精确匹配，按 8 位格计价）", label, op.Tolerance)
	}
	op.Contiguous = m.Bool("contiguous")
	op.AntiAlias = m.Bool("anti_alias")
	op.LockTransparency = m.Bool("lock_transparency")
	if hasKey(m, "color") {
		c, e := colorRGBA(m.Get("color"), label+" 的 color")
		if e != nil {
			return op, e
		}
		op.Color = c
	}
	if kind == "bucket" && !hasKey(m, "color") {
		return op, fmt.Errorf("%s 是 bucket 但没给 color（泛洪只填实色，0..255 的 [r,g,b,a]；图案取样本包未移植）", label)
	}
	if kind == "image" {
		src := strings.TrimSpace(m.Str("source_image"))
		if src == "" {
			return op, fmt.Errorf("%s 是 image 但没给 source_image（要叠进来的那张图）", label)
		}
		abs, _, e := mediaResolveInput(ctx, src)
		if e != nil {
			return op, e
		}
		bmp, de := imageDecode(abs)
		if de != nil {
			return op, fmt.Errorf("%s 的 source_image：%w", label, de)
		}
		op.Layer = bmp.Image
		if mp := strings.TrimSpace(m.Str("mask_path")); mp != "" {
			mabs, _, e := mediaResolveInput(ctx, mp)
			if e != nil {
				return op, e
			}
			mb, de := imageDecode(mabs)
			if de != nil {
				return op, fmt.Errorf("%s 的 mask_path：%w", label, de)
			}
			op.Mask = mb.Image
		}
		if hasKey(m, "offset") {
			o, e := xyOf(m.Get("offset"), label+" 的 offset")
			if e != nil {
				return op, e
			}
			op.Offset = [2]int32{int32(math.Round(o[0])), int32(math.Round(o[1]))}
		}
	}
	return op, nil
}


// parseSelSpecs 选区数组 → []imgproc.SelSpec，附带「旋钮没被读到」的告警。
func parseSelSpecs(items jsonx.Array) ([]imgproc.SelSpec, []string, error) {
	if len(items) == 0 {
		return nil, nil, nil
	}
	specs := make([]imgproc.SelSpec, 0, len(items))
	var warns []string
	for i := 0; i < len(items); i++ {
		label := fmt.Sprintf("第 %d 条选区", i+1)
		m := items.Obj(i)
		if m == nil {
			return nil, nil, fmt.Errorf("%s 不是一个对象", label)
		}
		kind := strings.ToLower(strings.TrimSpace(m.Str("kind")))
		warns = append(warns, auditKeys(label, m, selReadBy(kind), selVocab)...)
		s := imgproc.SelSpec{
			Kind:        kind,
			Mode:        strings.ToLower(strings.TrimSpace(m.Str("mode"))),
			X:           m.Float("x"),
			Y:           m.Float("y"),
			W:           m.Float("width"),
			H:           m.Float("height"),
			Tolerance:   float32(m.Float("tolerance")),
			Contiguous:  m.Bool("contiguous"),
			AntiAlias:   m.Bool("anti_alias"),
			Fuzziness:   float32(m.Float("fuzziness")),
			HueCenter:   float32(m.Float("hue_center")),
			ToneLo:      float32(m.Float("tone_lo")),
			ToneHi:      float32(m.Float("tone_hi")),
			ToneFalloff: float32(m.Float("tone_falloff")),
			LabGrid8:    m.Bool("grid8"),
		}
		if s.Tolerance < 0 {
			return nil, nil, fmt.Errorf("%s 的容差 %.6g 为负", label, s.Tolerance)
		}
		if s.Fuzziness < 0 {
			return nil, nil, fmt.Errorf("%s 的模糊度 %.6g 为负", label, s.Fuzziness)
		}
		if hasKey(m, "seed") {
			p, e := xyOf(m.Get("seed"), label+" 的 seed")
			if e != nil {
				return nil, nil, e
			}
			s.Seed = [2]int32{int32(math.Round(p[0])), int32(math.Round(p[1]))}
		}
		if hasKey(m, "point") {
			p, e := xyOf(m.Get("point"), label+" 的 point")
			if e != nil {
				return nil, nil, e
			}
			s.Point = p
		}
		if hasKey(m, "points") {
			ps, e := pointsOf(m.Get("points"), label+" 的 points")
			if e != nil {
				return nil, nil, e
			}
			s.Points = make([][2]float32, len(ps))
			for k, p := range ps {
				s.Points[k] = [2]float32{float32To32(p[0]), float32To32(p[1])}
			}
		}
		if hasKey(m, "color") {
			c, e := colorRGBA(m.Get("color"), label+" 的 color")
			if e != nil {
				return nil, nil, e
			}
			s.Color = [3]float32{c[0], c[1], c[2]}
		}
		if arr := m.Arr("samples"); len(arr) > 0 {
			for j := 0; j < len(arr); j++ {
				sm := arr.Obj(j)
				if sm == nil {
					return nil, nil, fmt.Errorf("%s 的第 %d 枚取样点不是对象", label, j+1)
				}
				if !hasKey(sm, "color") {
					return nil, nil, fmt.Errorf("%s 的第 %d 枚取样点没给 color（0..255 的 [r,g,b,a]）", label, j+1)
				}
				c, e := colorRGBA(sm.Get("color"), fmt.Sprintf("%s 的第 %d 枚取样点", label, j+1))
				if e != nil {
					return nil, nil, e
				}
				sample := imgproc.SelSample{Color: [3]float32{c[0], c[1], c[2]}}
				// 位置两种写法：{x,y} 两个键，或直接给 x/y；都不给就是「不参与局部化」的那一枚。
				if hasKey(sm, "x") || hasKey(sm, "y") {
					at := [2]float32{float32To32(sm.Float("x")), float32To32(sm.Float("y"))}
					sample.At = &at
				}
				s.Samples = append(s.Samples, sample)
			}
		}
		if hasKey(m, "localize_radius") {
			r := float32(m.Float("localize_radius"))
			if r < 0 {
				return nil, nil, fmt.Errorf("%s 的局部化半径 %.6g 为负", label, r)
			}
			s.LocalizeRadius = &r
		}
		if hasKey(m, "lab_lo") {
			v, e := labTriple(m.Get("lab_lo"), label+" 的 lab_lo")
			if e != nil {
				return nil, nil, e
			}
			s.LabLo = v
		}
		if hasKey(m, "lab_hi") {
			v, e := labTriple(m.Get("lab_hi"), label+" 的 lab_hi")
			if e != nil {
				return nil, nil, e
			}
			s.LabHi = v
		}
		specs = append(specs, s)
	}
	return specs, warns, nil
}

// parseModify 选区形变对象 → ModifySpec。羽化与平滑在这里照收，
// 生效与否由门面说话（那两支的高斯核未移植，填了会落一条可见告警）。
func parseModify(m jsonx.Object, warns *[]string) (imgproc.ModifySpec, error) {
	var mod imgproc.ModifySpec
	if m == nil || len(m) == 0 {
		return mod, nil
	}
	// modify 只有一种形状，读不到的键就是拼错的键；报成告警而不是失败一次绘制。
	*warns = append(*warns, auditKeys("modify", m, modifyVocab, modifyVocab)...)
	// 顺序写死在这里而不是遍历 map：同一次调用里多个半径都越界时，报错文案必须逐字稳定
	// （台账与 e2e 都按那句文案取锚点，map 遍历顺序每次都换）。
	radii := map[string]*float32{
		"expand": &mod.Expand, "contract": &mod.Contract, "border": &mod.Border,
		"feather": &mod.Feather, "smooth": &mod.Smooth,
	}
	for _, k := range []string{"expand", "contract", "border", "feather", "smooth"} {
		if !hasKey(m, k) {
			continue
		}
		v := m.Float(k)
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return mod, fmt.Errorf("modify 的 %s 不是有限值", k)
		}
		if v < 0 {
			// 五个半径在这里一律不许为负：fx.Contract 是「反相再 Expand」（distance.go:221-232），
			// 负的 r 递进 Expand 得到的不是「反向收缩」而是一个说不清的核半径。
			// 静默当 0 等于吃掉一个旋钮，取绝对值等于替模型改参数——只能报错。
			return mod, fmt.Errorf("modify 的 %s %.6g 为负（五个半径都只能 >=0；要往回收就写 contract）", k, v)
		}
		*radii[k] = float32(v)
	}
	return mod, nil
}

// parseBackground 新建画布的底色。没写这一栏按不透明白（与位图族「底色是有色的」一致，
// 全透明底色会让模型第一眼以为画失败了）；显式写 [0,0,0,0] 仍是全透明。
func parseBackground(args jsonx.Object) ([4]float32, error) {
	if !hasKey(args, "background") {
		return [4]float32{1, 1, 1, 1}, nil
	}
	return colorRGBA(args.Get("background"), "background")
}

// labTriple 一个 Lab 端点：三个数 [L,a,b]（L 0..100，a/b 名义 −128..127）。
// 这里不夹量程：fx 的 Lab 换算对越界照样出数，夹了反而看不出「给的盒够不着任何像点」。
func labTriple(v any, label string) ([3]float32, error) {
	arr := jsonx.ToArray(v)
	if len(arr) != 3 {
		return [3]float32{}, fmt.Errorf("%s 要的是 [L,a,b] 三个数（L 0..100，a/b 名义 −128..127）", label)
	}
	out := [3]float32{}
	vals := make([]float64, 3)
	for i, it := range arr {
		vals[i] = jsonx.ToFloat(it)
	}
	if err := checkFinite(label, vals...); err != nil {
		return out, err
	}
	for i := range vals {
		out[i] = float32(vals[i])
	}
	return out, nil
}

// float32To32 float64 → float32，非有限值折成 0：这几处已过闸，不该再有 NaN 漏下去。
func float32To32(v float64) float32 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return float32(v)
}
