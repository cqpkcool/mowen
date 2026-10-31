// 色相/饱和度与自然饱和度：两族都在「颜色」上做文章，但工作空间完全不同。
//
// 色相/饱和度全程跑在编码显示值上（HSL 直接读 sRGB 的 0..1，不解线性光），
// 所以它的滑块效果与显示器亮度无关，这也是 Photoshop 里它改完灰阶不变的缘故。
// 自然饱和度反过来：先按文档曲线解成线性光，在那里做 HSV，再编回去——
// 同一条式子接到灰度文档要换成点增益 gamma（Transfer 带进来正是为了这个）。
//
// 顺序是行为契约的一部分，两处都写在源注释里：
//
//	色相/饱和度 = 先亮度、再转色相与缩放饱和度；范围里的亮度编辑排在主编辑之后；
//	自然饱和度 = 先 vibrance、再 saturation。
//
// 源对照：crates/compose/src/adjust.rs:156-176、416-460、681-763、994-1032。
package fx

// VibranceGreyR / VibranceGreyG 是「自然饱和度 › 饱和度」那一枚滑块去饱和时靠的灰：
// 0.288·R + 0.712·G，蓝通道没有权重。
// 源:adjust.rs:695-702 的 VIBRANCE_GREY=[0.288,0.712]（在 7400 色的色卡上、
// 跨 sRGB/Adobe RGB/ProPhoto 三种文档实测出来的，蓝无权重在三份档里都成立）。
const (
	VibranceGreyR float32 = 0.288
	VibranceGreyG float32 = 0.712
)

// VibranceBoost 是正 vibrance 饱和提升拟合式的七个系数
// （c0, c1, p, q, r0, ra, rt），取值见 vibranceLin 里那条式子。
// 源:adjust.rs:704-705。这组数是拟合值，不是常数，改任何一个都会让整条曲线换形状。
var VibranceBoost = [7]float32{0.5001, 0.0887, 0.4374, 0.7573, -0.8113, 0.5154, 2.8026}

// HueSatRange 色相/饱和度面板里六族颜色之一的编辑量与范围。
// 源:doc/adjust.rs:109-177 的 struct HueRange（本端口改叫 HueSatRange，
// 因为 fx.HueRange 已经是「色彩范围 › 预选」那一条函数，两者不是同一个东西）。
type HueSatRange struct {
	// Hue 色相偏移，角度 −180..180。
	Hue float32
	// Saturation 饱和度变化，百分数 −100..100。
	Saturation float32
	// Lightness 亮度变化，百分数 −100..100。
	Lightness float32
	// Bounds 四枚范围滑块：开始淡入、全开开始、全开结束、结束淡出（角度，可以跨过 0/360）。
	Bounds [4]float32
}

// NeutralHueRange 第 i 族（0=红 … 5=品红）的出厂范围与零编辑量。
// 中心 60i，全开 30°、两侧各淡出 30°。源:doc/adjust.rs:122-125。
func NeutralHueRange(i int) HueSatRange {
	c := 60.0 * float32(i)
	return HueSatRange{Bounds: [4]float32{c - 45.0, c - 15.0, c + 15.0, c + 45.0}}
}

// DefaultHueRanges 六族出厂范围。源:doc/adjust.rs:127-129。
func DefaultHueRanges() [6]HueSatRange {
	var out [6]HueSatRange
	for i := 0; i < 6; i++ {
		out[i] = NeutralHueRange(i)
	}
	return out
}

// IsNeutral 这一族没有任何编辑（三枚滑块都停在 0）。源:doc/adjust.rs:138-140。
// 只有「恰好等于 0」算未动，−0.0 与 0.0 在这里相等（Go 的 == 也是），与源一致。
func (r HueSatRange) IsNeutral() bool {
	return r.Hue == 0.0 && r.Saturation == 0.0 && r.Lightness == 0.0
}

// HueRangeWeight 色相为 deg 的像点属于这一族的程度，0..1。
//
// 源:doc/adjust.rs:142-168。整段度量都从「范围起点 a」出发取 rem_euclid(360)，
// 这样跨过 0/360 的红色族（bounds −45..45 或 315..405 都写得出）算出来的相对位置相同。
// 梯形：a→b 淡入，b→c 满，c→d 淡出，d 之后 0。b==a 时淡入段直接满、
// d==c 时淡出段也直接满（源里两处显式的 `if <= 0 {1.0}` 就是这两条退化）。
// deg 非有限时按 0 处理（rel 里那个 is_finite 守卫），不至于让一个 NaN 像点把整族带跑。
func (r HueSatRange) Weight(deg float32) float32 {
	a, bb, cc, d := r.Bounds[0], r.Bounds[1], r.Bounds[2], r.Bounds[3]
	rel := func(x float32) float32 {
		if isFiniteF32(x) {
			return remEuclidF32(x-a, 360.0)
		}
		return 0.0
	}
	b := rel(bb)
	c := maxF32(rel(cc), b)
	d2 := maxF32(rel(d), c)
	h := rel(deg)
	if h <= b {
		if b <= 0.0 {
			return 1.0
		}
		return h / b
	}
	if h <= c {
		return 1.0
	}
	if h <= d2 {
		if d2 <= c {
			return 1.0
		}
		return (d2 - h) / (d2 - c)
	}
	return 0.0
}

// CanonicalHueBounds 把四枚滑块写成「递增、落在一圈内、中心在 −30..330」的标准形。
// 源:doc/adjust.rs:131-136：红色的出厂范围无论从 −45 还是 315 起写，规范化后都是 −45..45。
// 有非有限值时整组退回出厂红色范围（源就是这么定的兜底，不是我们的发明）。
func CanonicalHueBounds(b [4]float32) [4]float32 {
	for _, v := range b {
		if !isFiniteF32(v) {
			return [4]float32{-45.0, -15.0, 15.0, 45.0}
		}
	}
	out := [4]float32{b[0], b[0], b[0], b[0]}
	for k := 1; k < 4; k++ {
		v := out[k-1] + remEuclidF32(b[k]-out[k-1], 360.0)
		if v > out[0]+359.0 {
			v = out[0] + 359.0
		}
		out[k] = v
	}
	centre := (out[1] + out[2]) / 2.0
	shift := remEuclidF32(centre+30.0, 360.0) - 30.0 - centre
	for k := 0; k < 4; k++ {
		out[k] = out[k] + shift
	}
	return out
}

// HueSatParams 色相/饱和度面板的全部旋钮。
// 源:doc/adjust.rs:223-231 的 HueSaturation 变体载荷。
type HueSatParams struct {
	// Hue 主色相偏移，角度（界面 −180..180）。
	Hue float32
	// Saturation 主饱和度，百分数（派发里 /100）。
	Saturation float32
	// Lightness 主亮度，百分数（派发里 /100）。
	Lightness float32
	// Colorize 着色：色相与饱和度变成「设定」而不是「偏移」，只有亮度仍是叠加。
	Colorize bool
	// Ranges 六族颜色的编辑量；着色模式下源直接不读它们。
	Ranges [6]HueSatRange
}

// rgbToHsl 编码 RGB → HSL，色相以「圈」为单位（0..1）。
//
// 源:adjust.rs:994-1010。彩度判据是 (max−min) 的绝对值 < 1e-7 —— 纯灰因此回 (0,0,l)，
// 饱和度为 0 而不是除零出的 NaN；这一条决定了灰色在色相范围表里拿到的权重。
// 色相那一支用 `max == c[0]` 这种精确相等比较，三通道相等时落第一支（前一句已经拦掉了）。
func rgbToHsl(c [3]float32) (h, s, l float32) {
	mx := maxF32(c[0], maxF32(c[1], c[2]))
	mn := minF32(c[0], minF32(c[1], c[2]))
	l = (mx + mn) / 2.0
	if absF32(mx-mn) < 1e-7 {
		return 0, 0, l
	}
	d := mx - mn
	if l > 0.5 {
		s = d / (2.0 - mx - mn)
	} else {
		s = d / (mx + mn)
	}
	var hh float32
	switch {
	case mx == c[0]:
		hh = remEuclidF32((c[1]-c[2])/d, 6.0)
	case mx == c[1]:
		hh = (c[2]-c[0])/d + 2.0
	default:
		hh = (c[0]-c[1])/d + 4.0
	}
	return hh / 6.0, s, l
}

// hslToRgb HSL → 编码 RGB（色相以圈为单位）。源:adjust.rs:1012-1032。
// 饱和度<=0 直接回三个 l（源里那条短路）；分支的 1/6、1/2、2/3 是标准 HSL 定义。
// t 先取 rem_euclid(1) 所以色相可以任意圈数与负值，绕回 0..1。
func hslToRgb(h, s, l float32) [3]float32 {
	if s <= 0.0 {
		return [3]float32{l, l, l}
	}
	var q float32
	if l < 0.5 {
		q = l * (1.0 + s)
	} else {
		q = l + s - l*s
	}
	p := 2.0*l - q
	f := func(t float32) float32 {
		t = remEuclidF32(t, 1.0)
		switch {
		case t < 1.0/6.0:
			return p + (q-p)*6.0*t
		case t < 0.5:
			return q
		case t < 2.0/3.0:
			return p + (q-p)*(2.0/3.0-t)*6.0
		default:
			return p
		}
	}
	return [3]float32{f(h + 1.0/3.0), f(h), f(h - 1.0/3.0)}
}

// HueSaturation 单个颜色的色相/饱和度求值。
// hue 是角度、s 与 l 是 −1..1 的分数（派发里已经把百分数除以 100）。
//
// 源:adjust.rs:430-450。两条注释是契约不是文学：
//   - 着色时是在「加亮后的明度」上直接造色，所以黑 + 亮度30 得到的是明度 30 的色而不是灰；
//   - 非着色时先做亮度，再转色相、再缩放「那个结果」的饱和度——
//     实测 Hue+40/Sat+25/Light−10 把 (240,160,30) 变成 (173,243,0) 而不是 (168,230,14)，
//     两个顺序的差别在纯色上看得见，所以 lighten 必须在 rgb_to_hsl 之前 map 上去。
//
// 饱和度提升走除法 ss/(1−s) 而不是 ss*(1+s)：+50% 让饱和度翻倍（实测），
// 分母夹 1/512 是为了 +100% 时不除零，那会把「有任何饱和度」的颜色推成纯色。
func HueSaturation(c [3]float32, hue, s, l float32, colorize bool) [3]float32 {
	lighten := func(v float32) float32 {
		if l > 0.0 {
			return v + (1.0-v)*l
		}
		return v * (1.0 + l)
	}
	if colorize {
		_, _, ll := rgbToHsl(c)
		return hslToRgb(remEuclidF32(hue, 360.0)/360.0, minF32(absF32(s), 1.0), lighten(ll))
	}
	hh, ss, ll := rgbToHsl([3]float32{lighten(c[0]), lighten(c[1]), lighten(c[2])})
	hh = remEuclidF32(hh+hue/360.0, 1.0)
	if s > 0.0 {
		ss = ss / maxF32(1.0-s, 1.0/512.0)
	} else {
		ss = ss * (1.0 + s)
	}
	ss = clampF32(ss, 0, 1)
	return hslToRgb(hh, ss, ll)
}

// RangeLightness 某一族颜色范围的亮度编辑，作用在主编辑之后。
//
// 源:adjust.rs:452-460。它把每个通道推向「这个像素自己的最亮通道」（提亮）
// 或「最暗通道」（压暗），而不是推向白或黑——实测 Blues−50 把 (102,128,204) 变成 (102,115,153)，
// 最暗的红通道纹丝不动；推向黑的话它会跌到 51。这条区别是 Photoshop 的实测形状。
func RangeLightness(c [3]float32, l float32) [3]float32 {
	l = clampF32(l, -1, 1)
	target := float32(0)
	if l > 0.0 {
		target = maxF32(c[0], maxF32(c[1], c[2]))
	} else {
		target = minF32(c[0], minF32(c[1], c[2]))
	}
	return [3]float32{
		c[0] + (target-c[0])*absF32(l),
		c[1] + (target-c[1])*absF32(l),
		c[2] + (target-c[2])*absF32(l),
	}
}

// hueRangeTables 六族的编辑量烘成三张按色相索引的表（色相偏移为角度、饱和度与亮度为分数）。
// 源:adjust.rs:416-428。表点在色相 k/(LUT_SIZE-1) 圈上取样；重叠的族是相加，不是覆盖。
// 未编辑的族整个不参与（filter 掉），所以出厂状态三张表全 0。
func hueRangeTables(ranges *[6]HueSatRange) [3][]float32 {
	at := func(k int) [3]float32 {
		deg := float32(k) / float32(LUT_SIZE-1) * 360.0
		var acc [3]float32
		for i := 0; i < 6; i++ {
			r := &ranges[i]
			if r.IsNeutral() {
				continue
			}
			w := r.Weight(deg)
			acc[0] += w * r.Hue
			acc[1] += w * r.Saturation / 100.0
			acc[2] += w * r.Lightness / 100.0
		}
		return acc
	}
	rows := make([][3]float32, LUT_SIZE)
	for k := 0; k < LUT_SIZE; k++ {
		rows[k] = at(k)
	}
	var out [3][]float32
	for c := 0; c < 3; c++ {
		t := make([]float32, LUT_SIZE)
		for k := 0; k < LUT_SIZE; k++ {
			t[k] = rows[k][c]
		}
		out[c] = t
	}
	return out
}

// HueSaturationHasRangeEdits 六族里是否有过任何编辑（派发决定要不要烘那三张表）。
// 源:adjust.rs:157 的 ranges.iter().any(|r| !r.is_neutral())。
func HueSaturationHasRangeEdits(ranges *[6]HueSatRange) bool {
	for i := 0; i < 6; i++ {
		if !ranges[i].IsNeutral() {
			return true
		}
	}
	return false
}

// hueSaturationOp 色相/饱和度的整幅派发。源:adjust.rs:156-171。
//
// 范围编辑的权重还要乘一个「彩度衰减」：((max−min)*4).min(1)，
// 灰色因此拿不到任何族的偏移（灰没有色相，源:adjust.rs:163 的注）。
// 那个 ×4 意味着彩度到 0.25 就吃满权重，是实测值而不是标准 HSV。
// 着色模式下三张表整个不建：源里那条 `!*colorize && any` 就是这一句。
func hueSaturationOp(s *Surface, p *HueSatParams) {
	var tables [3][]float32
	useTables := !p.Colorize && HueSaturationHasRangeEdits(&p.Ranges)
	if useTables {
		tables = hueRangeTables(&p.Ranges)
	}
	hue, satPct, lightPct, colorize := p.Hue, p.Saturation, p.Lightness, p.Colorize
	mapRGB(s, func(c [3]float32) [3]float32 {
		dh, ds, dl := float32(0), float32(0), float32(0)
		if useTables {
			h0, _, _ := rgbToHsl(c)
			chroma := minF32((maxF32(c[0], maxF32(c[1], c[2]))-minF32(c[0], minF32(c[1], c[2])))*4.0, 1.0)
			dh = lut(tables[0], h0) * chroma
			ds = lut(tables[1], h0) * chroma
			dl = lut(tables[2], h0) * chroma
		}
		out := HueSaturation(c, hue+dh, clampF32(satPct/100.0+ds, -1, 1), clampF32(lightPct/100.0, -1, 1), colorize)
		return RangeLightness(out, dl)
	})
}

// vibrancePx 单个像素的自然饱和度。v 与 s 是「滑块/100」，hi 是样点上界（浮点文档是 +∞）。
// 源:adjust.rs:681-699。三件事按源注释的形状来：
//   - 全程在线性光里算，用文档曲线编解码（彩色文档是 sRGB 分段曲线，不是曝光那族用的纯幂 2.2）；
//   - 先 vibrance 后 saturation，顺序换结果就换；
//   - 饱和度那一枚是「把颜色从那个 0.288/0.712 的灰推开 (1+s) 倍」，逐通道夹住，
//     所以它不会让单通道跑到负值；最后编回编码值前又夹一次 0..hi。
//
// v 或 s 恰好为 0 时那一整段跳过：不是省时间，是不让 powf/exp 的末位动到不该动的通道。
func vibrancePx(c [3]float32, v, s float32, tr Transfer, hi float32) [3]float32 {
	l := [3]float32{tr.Decode(c[0]), tr.Decode(c[1]), tr.Decode(c[2])}
	if v != 0.0 {
		l = vibranceLin(l, v)
	}
	if s != 0.0 {
		g := VibranceGreyR*l[0] + VibranceGreyG*l[1]
		for i := 0; i < 3; i++ {
			l[i] = clampF32(g+(1.0+s)*(l[i]-g), 0, hi)
		}
	}
	for i := 0; i < 3; i++ {
		l[i] = tr.Encode(clampF32(l[i], 0, hi))
	}
	return l
}

// VibrancePx 暴露给真值表。源:adjust.rs:681-699。
func VibrancePx(c [3]float32, v, s float32, tr Transfer, hi float32) [3]float32 {
	return vibrancePx(c, v, s, tr, hi)
}

// vibranceLin 线性光上的 vibrance 滑块（v 取 −1..1）。
//
// 源:adjust.rs:707-736。它是 HSV 空间的改动且保住色相：
// 先取 V=max、t=1−min/max（即 HSV 饱和度），算出新的 t′/V′，再按 (x−min) 的比例把整条颜色重铺。
// 三个形状值得单独记：
//   - 彩度门槛 mx−min<=1e-9 或 max<=0 时原样返回：灰与纯黑没有任何色相可以动，
//     走公式会除以 mx−min；
//   - 负滑块有一条闭式（源注：除了最深处 V<0.05 的暗部，误差 0.2/255）；
//   - 正滑块是拟合：提亮量随 t 与 V 下降而增大，并对「肤色」（HSV 色相 0–30°，
//     45° 淡出、300° 淡入）打折——那枚 0.64·v^1.6 是混合权重里肤色那一支的替代曲线。
//     源注给的实测平均误差是 +10 时 0.4/255、+100 时 5/255，也就是说这一支本来就是近似。
//
// shape 里 (1−mx).max(0.0) 只裹住那一个因子，不是整个乘积；
// 末尾 k=(v2−m2)/(mx−mn) 之后 c.map(m2+(x−mn)k) 保证灰阶像素整体平移而不是各走各的。
func vibranceLin(c [3]float32, v float32) [3]float32 {
	mx := maxF32(c[0], maxF32(c[1], c[2]))
	mn := minF32(c[0], minF32(c[1], c[2]))
	if mx <= 0.0 || mx-mn <= 1e-9 {
		return c
	}
	t := 1.0 - mn/mx
	shape := t * (1.0 - t) * (2.0 - t + t*t) * mx * maxF32(1.0-mx, 0.0)
	var t2, v2 float32
	if v < 0.0 {
		a := -v
		t2 = t * (1.0 - a/4.0) * (1.0 - a + a*t*(1.0+t)/2.0)
		v2 = mx - a*shape
	} else {
		c0, c1, p, q, r0, ra, rt := VibranceBoost[0], VibranceBoost[1], VibranceBoost[2], VibranceBoost[3], VibranceBoost[4], VibranceBoost[5], VibranceBoost[6]
		w := vibranceSkin(hsvHue(c, mx, mn))
		a := v*(1.0-w) + 0.64*powF32(v, 1.6)*w
		boost := (c0*a + c1*a*a) * powF32(t, p) * powF32(1.0-t, q) *
			expF32((r0 + ra*a + rt*maxF32(1.0-mx, 0.0)))
		t2 = minF32(t*(1.0+boost), 1.0)
		v2 = mx + v/4.0*shape
	}
	m2 := v2 * (1.0 - t2)
	k := (v2 - m2) / (mx - mn)
	return [3]float32{m2 + (c[0]-mn)*k, m2 + (c[1]-mn)*k, m2 + (c[2]-mn)*k}
}

// vibranceSkin 正 vibrance 把某个 HSV 色相当作皮肤的程度：0–30° 是 1，
// 30–45° 线性淡出，45–300° 是 0，300–360° 再线性淡入。源:adjust.rs:738-748。
// 那两处除数是 15.0 与 60.0，对应两段淡入淡出的跨度；端点用 <= 与 < 分派，
// 30° 落在「满」那一支、45° 落在「0」那一支。
func vibranceSkin(h float32) float32 {
	switch {
	case h <= 30.0:
		return 1.0
	case h < 45.0:
		return (45.0 - h) / 15.0
	case h < 300.0:
		return 0.0
	default:
		return (h - 300.0) / 60.0
	}
}

// hsvHue 颜色的 HSV 色相，单位角度。源:adjust.rs:750-763（mx 与 mn 由调用方给，且 mx>mn）。
// 与 rgbToHsl 那一条的区别：这一枚不先算明度、返回的是角度而不是圈，
// 且比较用 `mx == c[0]` 的精确相等——两支在三通道相等时行为不同，
// 但那一支在前面已经被彩度门槛拦掉了。
func hsvHue(c [3]float32, mx, mn float32) float32 {
	d := mx - mn
	var h float32
	switch {
	case mx == c[0]:
		h = remEuclidF32((c[1]-c[2])/d, 6.0)
	case mx == c[1]:
		h = (c[2]-c[0])/d + 2.0
	default:
		h = (c[0]-c[1])/d + 4.0
	}
	return h * 60.0
}
