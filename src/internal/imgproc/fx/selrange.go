// 选区族的「颜色」一半：色彩范围（RGB 域与 Lab 域）、色相族、色调族，
// 以及把 RGB 升到 Lab 的那条转换链（色彩范围对话框的 Lab 一支要用）。
//
// 为什么 Lab 的输入像点在真值表里是逐位给定的浮点、而不是从 RGB 现算：
// RGB→Lab 这条链带 powf(2.4) 与 cbrt 两枚超越函数，Go 的 stdlib 与平台 libm
// 在末位上不一致（实测 2^20 网格上 cbrt 有 28% 的格差 1 ulp，且两边都不是正确舍入，
// 见 scratch/psedit/oracle/cbrt_probe.* 与 cbrt_round.py）。判据边界因此画在算术与超越之间：
//   - Lab 之后的全部选区算术只用 + - * / sqrt floor round clamp 与比较，逐位判；
//   - SrgbToLab 本身按「逐通道有限绝对差」判（a、b 是 500×(f_x−f_y) 的差值，中性色上还是
//     两个近零数相减，按 ulp 数会数出上百万格、量的仍是同一个 6e-5），
//     并把它落到 8 位格后的翻转次数打进测试日志。
//
// 源:crates/algo/src/selection.rs:443-454（color_range）、:458-462（RangeSample）、
// :469-489（color_range_samples）、:494-562（LabRange）、:578-589（两个 coverage 出口）、
// :591-621（coverage）、:625-627（quantize_lab8）、:634-657（color_range_lab）、
// :660-716（hue_chroma/hue_range/tone_range）；
// crates/color/src/convert.rs:150-158（传输曲线，已住 transfer.go）、:176-209（D50 与矩阵、srgb_to_lab）。
package fx

import "math"

// ColorRange 色彩范围（吸管取一色 + 模糊度）在 RGB 域的覆盖率：逐通道取最大差、
// 线性衰减 (1−d/f) 后夹 0..1。源:selection.rs:443-454。
//
// 三条与「顺手改写」不等价的细节：
//   - f = max(fuzziness, 0) + 1.0：那枚 +1 让 0 模糊度也能吃掉完全相同的像素，
//     去掉它 0/0 会变成 NaN；NaN 模糊度经 maxF32 折成 0，于是 f=1。
//   - 距离是逐通道 abs×255 后取最大（切比雪夫），不是欧氏，也不是亮度差；
//   - 输入通道不做夹取：颜色本来就在 0..1 之外的像点（浮点中间态）照算。
//     这一条与 HueRange 相反，那一支自己夹了——两支的差别只有 S3 那幅夹具才量得到。
func ColorRange(px [][4]float32, color [3]float32, fuzziness float32) []float32 {
	f := maxF32(fuzziness, 0) + 1.0
	out := make([]float32, len(px))
	for i, p := range px {
		if p[3] <= 0.0 {
			continue
		}
		var d float32
		for c := 0; c < 3; c++ {
			d = maxF32(d, absF32(p[c]-color[c])*255.0)
		}
		out[i] = clampF32(1.0-d/f, 0, 1)
	}
	return out
}

// RangeSample 色彩范围里的一枚取样点：Color 是取到的颜色，At 是取样的文档坐标
// （nil 表示「这一枚没有位置」——参与颜色判定，但不参与局部化半径）。
// 源:selection.rs:458-462（at: Option<(f32,f32)>）。
type RangeSample struct {
	Color [3]float32
	At    *[2]float32
}

// LocalizedRange 「局部化颜色范围」的那个圆：Radius 是半径（文档像素），At 是取样点列表。
// 源:color_range_lab 的 localized: Option<(f32, &[(f32,f32)])>（selection.rs:634-657）。
type LocalizedRange struct {
	Radius float32
	At     [][2]float32
}

// ColorRangeSamples 多枚取样点的色彩范围，可带局部化半径。源:selection.rs:469-489。
//
// 与 ColorRange 同一条衰减式，只是对每枚取样点各算一次再取 max（源:`best.max(k)`，
// NaN 的 k 会被丢掉——取样点里有 NaN 颜色时不会污染整张掩码）。
// 局部化那一乘是 (1 − dist/max(radius,1)) 夹 0..1：radius.max(1.0) 让「半径 0」退化成
// 「只算取样点那一格」，而半径 NaN 经 maxF32 折成 1.0（不是把整格洗成 0），
// 这两个取值在真值表 SSMP 的 MS3/MS4 两行上分开钉着。
//
// w 是行幅，取样坐标按行主序下标反推 (x,y)；源里 w.max(1) 防的是 0 宽（除零）。
func ColorRangeSamples(px [][4]float32, w int, samples []RangeSample, fuzziness float32, localized *float32) []float32 {
	f := maxF32(fuzziness, 0) + 1.0
	stride := w
	if stride < 1 {
		stride = 1
	}
	out := make([]float32, len(px))
	for i, p := range px {
		if p[3] <= 0.0 {
			continue
		}
		x := float32(i % stride)
		y := float32(i / stride)
		var best float32
		for _, s := range samples {
			var d float32
			for c := 0; c < 3; c++ {
				d = maxF32(d, absF32(p[c]-s.Color[c])*255.0)
			}
			k := clampF32(1.0-d/f, 0, 1)
			if localized != nil && s.At != nil {
				dx := x - s.At[0]
				dy := y - s.At[1]
				dist := float32(math.Sqrt(float64(dx*dx + dy*dy)))
				k *= clampF32(1.0-dist/maxF32(*localized, 1.0), 0, 1)
			}
			best = maxF32(best, k)
		}
		out[i] = best
	}
	return out
}

// hueChroma 把 RGB 折成（色相角度, 彩度）。彩度是最大减最小通道，色相按六分之一圈的
// 分段取，最后 rem_euclid(6) 保证落在 [0,6) 再乘 60。源:selection.rs:660-675。
//
// d<=0 那一支回 (0,0)：灰与全透明同一条路，「没有彩度」谈不上色相。
func hueChroma(r, g, b float32) (float32, float32) {
	mx := maxF32(maxF32(r, g), b)
	mn := minNumF32(minNumF32(r, g), b)
	d := mx - mn
	if d <= 0.0 {
		return 0, 0
	}
	var h float32
	switch {
	case mx == r:
		h = remEuclidF32((g-b)/d, 6.0)
	case mx == g:
		h = (b-r)/d + 2.0
	default:
		h = (r-g)/d + 4.0
	}
	return h * 60.0, d
}

// remEuclidF32 欧几里得取模的 float32 版：结果恒在 [0, |b|)。
// 源:Rust 的 f32::rem_euclid。math.Mod 在被除数与除数都是 float32 精确值时不引入舍入，
// 所以「升 float64 再降回来」与硬件 fmodf 逐位相同；stroke.go 的 remEuclid 是 f64 那一份。
func remEuclidF32(a, b float32) float32 {
	r := float32(math.Mod(float64(a), float64(b)))
	if r < 0 {
		return r + absF32(b)
	}
	return r
}

// HueRange 色彩范围 › 预选「红/黄/绿/青/蓝/品红」那六族：center 是族的角度（0/60/…/300）。
// 源:selection.rs:677-700 与其上的注释（「满色在最靠近的角度、60° 外为 0，
// 所以橙色是半个红半个黄」，再乘彩度，故中性色永不被选中）。
//
// 角度差取 rem_euclid(360) 之后再 min(360−dh)：那是「圆上最短弧」，
// 少了 min 这一步，center=300 与 h=10 会算成 250° 而不是 70°（真值表 H_S1_300 那行的判据）。
// 输入先夹 0..1（与 ColorRange 相反，那一支不夹），NaN 通道经 maxF32/minNumF32 被跳过而不是传染。
func HueRange(px [][4]float32, center float32) []float32 {
	out := make([]float32, len(px))
	for i, p := range px {
		if p[3] <= 0.0 {
			continue
		}
		h, chroma := hueChroma(clampF32(p[0], 0, 1), clampF32(p[1], 0, 1), clampF32(p[2], 0, 1))
		dh := remEuclidF32(h-center, 360.0)
		dh = minNumF32(dh, 360.0-dh)
		out[i] = clampF32(clampF32(1.0-dh/60.0, 0, 1)*chroma, 0, 1)
	}
	return out
}

// ToneRange 色彩范围 › 预选「高光/中间调/阴影」：亮度（Rec.601 权，0..255）落在 lo..=hi 里全选，
// 外面按 falloff 级线性衰减到 0。源:selection.rs:702-716。
//
// falloff.max(1e-3) 那一步是地板：写成 0 会让区间外的 0/0 变 NaN，
// 而 clampF32 放行 NaN，最后掩码里就会出现 NaN。NaN 模糊度经 maxF32 折成 1e-3。
// 亮度含 NaN 时两个比较都走 false，于是 out=0、该格被当成「完全选中」——
// 这条不是笔误，是 clamp 与 NaN 比较的合流结果，真值表 T6_S3 钉着它。
func ToneRange(px [][4]float32, lo, hi, falloff float32) []float32 {
	ramp := maxF32(falloff, 1e-3)
	out := make([]float32, len(px))
	for i, p := range px {
		if p[3] <= 0.0 {
			continue
		}
		l := clampF32(0.299*p[0]+0.587*p[1]+0.114*p[2], 0, 1) * 255.0
		var dif float32
		switch {
		case l < lo:
			dif = lo - l
		case l > hi:
			dif = l - hi
		}
		out[i] = clampF32(1.0-dif/ramp, 0, 1)
	}
	return out
}

// LabRange 色彩范围 Lab 一支的取样盒。源:selection.rs:494-497（lo/hi 两个三元组）。
//
// 三轴顺序是 L,a,b；L 的取值域名义 0..100、a/b 名义 ±128，但这里不夹：
// 夹取发生在 quantize_lab8（落 8 位格）与 coverage（算衰减）那两处，各有判据。
type LabRange struct {
	Lo [3]float32
	Hi [3]float32
}

// LabPoint 单色的取样盒（lo 与 hi 相同）。源:LabRange::point，selection.rs:500-502。
func LabPoint(lab [3]float32) LabRange { return LabRange{Lo: lab, Hi: lab} }

// LabSpanning 包住一组颜色的最小盒；空列表回 false（源:Option::None，selection.rs:504-509）。
func LabSpanning(colors [][3]float32) (LabRange, bool) {
	if len(colors) == 0 {
		return LabRange{}, false
	}
	r := LabPoint(colors[0])
	for _, c := range colors[1:] {
		r = r.Grow(c)
	}
	return r, true
}

// Grow 「添加到取样」：盒长到把 lab 收进来。源:selection.rs:511-515。
// 逐轴 min/max 用 Rust 语义（NaN 取另一方），所以带 NaN 的取样点不会把盒洗成 NaN。
func (r LabRange) Grow(lab [3]float32) LabRange {
	var lo, hi [3]float32
	for k := 0; k < 3; k++ {
		lo[k] = minNumF32(r.Lo[k], lab[k])
		hi[k] = maxF32(r.Hi[k], lab[k])
	}
	return LabRange{Lo: lo, Hi: hi}
}

// Subtract 「从取样中减去」，按 Photoshop 颜色范围对话框观察到的形状只reshape盒子本身，
// 每轴各算各的。源:selection.rs:517-562（含那段实测注）。
//
// w 是该轴在给定模糊度下的步长：L 轴是 fuzziness/2.55 个单位，a/b 轴是
// fuzziness·256/255 的三分之一——源注释明说「实测：明度那一步没有 256/255 因子，
// a/b 有」，把两个分支写成一个就整族偏档。q = w/5，盒内近边移到被减值（平局归上边），
// 边上或外不到 w 时把那条边移到 m+q…m+5q 里第一个越过它的值，更远则不动，且边永不跨过对边。
func (r LabRange) Subtract(lab [3]float32, fuzziness float32) LabRange {
	fz := 0.0
	if isFinite(float64(fuzziness)) {
		fz = float64(maxF32(fuzziness, 0))
	}
	out := r
	for k := 0; k < 3; k++ {
		m := lab[k]
		var w float32
		if k == 0 {
			w = float32(fz) / 2.55
		} else {
			w = float32(fz) * 256.0 / 255.0 / 3.0
		}
		lo, hi := out.Lo[k], out.Hi[k]
		if !isFinite(float64(m)) {
			continue
		}
		if m > lo && m < hi {
			if m-lo < hi-m {
				out.Lo[k] = m
			} else {
				out.Hi[k] = m
			}
			continue
		}
		q := w / 5.0
		if q <= 0.0 {
			continue
		}
		var d float32
		if m <= lo {
			d = lo - m
		} else {
			d = m - hi
		}
		n := floorF32(d/q) + 1.0
		if n > 5.0 {
			continue
		}
		if m <= lo {
			out.Lo[k] = minNumF32(m+n*q, hi)
		} else {
			out.Hi[k] = maxF32(m-n*q, lo)
		}
	}
	return out
}

// LabRangeCoverage 非 8 位文档的 Lab 覆盖度。源:selection.rs:578-582。
func LabRangeCoverage(lab [3]float32, r *LabRange, fuzziness float32) float32 {
	return labCoverage(lab, r, fuzziness, false)
}

// LabRangeCoverage8bit 8 位文档的 Lab 覆盖度：Photoshop 在 8 位 Lab 格上比较
// （像点与取样都先过 QuantizeLab8）。源:selection.rs:584-589。
//
// 与上面那个出口唯一的差别是 a/b 轴的步长不对称：盒上沿之外多算半格、下沿之外少算半格，
// 而盒内（含被取样的那格本身）仍是全选。源注释说这是在 Photoshop 的吸管掩码上实测出来的，
// 「比直接距离把误差减半」——所以两出口必须各自存在，接线时按文档位深选一个。
func LabRangeCoverage8bit(lab [3]float32, r *LabRange, fuzziness float32) float32 {
	return labCoverage(lab, r, fuzziness, true)
}

// labOutside 一个值到盒外的距离（盒内为 0）。源:selection.rs:592 的 outside 闭包。
// NaN 在这里折成 0：两次 max 把 NaN 丢掉，最后 max(0.0) 又拿另一方。
func labOutside(v, lo, hi float32) float32 {
	return maxF32(maxF32(lo-v, v-hi), 0)
}

// labCoverage 取样盒的覆盖度本体。源:selection.rs:591-621。
//
// 两段分支的口径都不许化简：
//   - 模糊度是 NaN 或 <=0 时走「硬判定」：三轴距离折成一档（L 乘 2.55，a/b 直接比），
//     小于半格算全选，否则全不选。这里没有 8 位格的不对称修正。
//   - 否则走二次衰减：t = max(三轴)/（fuzziness·256/255），t<=0.5 给 1−2t²、
//     t<1 给 2(1−t)²，再往下为 0；最后 (v·256) 向下取整夹到 0..255 再除 255——
//     这一步把结果打到 8 位格上，所以 coverage 的输出天然是 1/255 的整数倍。
//     把 round 写成 floor、或把 256 写成 255，末位档位就整体错一格。
func labCoverage(lab [3]float32, r *LabRange, fuzziness float32, grid8 bool) float32 {
	if math.IsNaN(float64(fuzziness)) || fuzziness <= 0.0 {
		d := maxF32(maxF32(labOutside(lab[0], r.Lo[0], r.Hi[0])*2.55,
			labOutside(lab[1], r.Lo[1], r.Hi[1])),
			labOutside(lab[2], r.Lo[2], r.Hi[2]))
		if d < 0.5 {
			return 1.0
		}
		return 0.0
	}
	ab := func(v, lo, hi float32) float32 {
		if !grid8 {
			return labOutside(v, lo, hi)
		}
		if v > hi {
			return v - hi + 0.5
		}
		if v < lo {
			return maxF32(lo-v-0.5, 0)
		}
		return 0.0
	}
	dl := labOutside(lab[0], r.Lo[0], r.Hi[0]) * 2.55
	da := 3.0 * ab(lab[1], r.Lo[1], r.Hi[1])
	db := 3.0 * ab(lab[2], r.Lo[2], r.Hi[2])
	t := maxF32(maxF32(dl, da), db) / (fuzziness * 256.0 / 255.0)
	var v float32
	switch {
	case t <= 0.5:
		v = 1.0 - 2.0*t*t
	case t < 1.0:
		v = 2.0 * (1.0 - t) * (1.0 - t)
	}
	return clampF32(floorF32(v*256.0), 0, 255) / 255.0
}

// QuantizeLab8 把 Lab 打到 8 位格的刻度上。源:selection.rs:625-627。
// L 先乘 2.55（0..100 → 0..255）取整再除回来，a/b 直接取整——
// 所以 a/b 的格宽是 1 个单位、L 的是 1/2.55。round 是「half 远离 0」，
// 平局方向在真值表 SLQ8 那九行里逐轴钉着（含 -0.5 与 ±0.49999997 两枚贴边的）。
func QuantizeLab8(lab [3]float32) [3]float32 {
	return [3]float32{roundF32(lab[0]*2.55) / 2.55, roundF32(lab[1]), roundF32(lab[2])}
}

// ColorRangeLab 色彩范围 Lab 一支：对每个 Lab 像点算覆盖度，可带局部化圆。
// 源:selection.rs:634-657。
//
// 四条契约：
//   - 输出长度是像点个数，不是 w*h：源里 out 由 lab.len() 决定，行主序分带只做调度；
//   - alpha 是 NaN 或 <=0 的像点跳过（留 0），所以「透明的隐藏颜色」不会被选中；
//   - localized 带空取样列表时等价于没有局部化（源:`filter(|(_, at)| !at.is_empty())`）；
//   - 只在覆盖度 >0 的格上乘局部化系数——先乘再判会把 0 乘成 NaN。
func ColorRangeLab(lab [][4]float32, w int, r *LabRange, fuzziness float32, grid8 bool, localized *LocalizedRange) []float32 {
	stride := w
	if stride < 1 {
		stride = 1
	}
	out := make([]float32, len(lab))
	if localized != nil && len(localized.At) == 0 {
		localized = nil
	}
	for i, p := range lab {
		if math.IsNaN(float64(p[3])) || p[3] <= 0.0 {
			continue
		}
		k := labCoverage([3]float32{p[0], p[1], p[2]}, r, fuzziness, grid8)
		if localized != nil && k > 0.0 {
			px := float32(i % stride)
			py := float32(i / stride)
			var near float32
			for _, at := range localized.At {
				dx := px - at[0]
				dy := py - at[1]
				dist := float32(math.Sqrt(float64(dx*dx + dy*dy)))
				near = maxF32(near, clampF32(1.0-dist/maxF32(localized.Radius, 1.0), 0, 1))
			}
			k *= near
		}
		out[i] = k
	}
	return out
}

// d50White ICC PCS 用的 D50 白点。源:convert.rs:177。
var d50White = [3]float32{0.96422, 1.0, 0.82521}

// srgbToXyzD50 线性 sRGB → D50 XYZ（Bradford 适配，与 ICC 的 sRGB 档一致；各行相加得 D50）。
// 源:convert.rs:179-180 的 SRGB_TO_XYZ_D50。这三个 3×3 是本族唯一的常数表，
// 抄错一个数会让整条 Lab 链偏，且不会有任何编译或运行时报错——所以真值表 SLRGB 逐行钉它。
var srgbToXyzD50 = [3][3]float32{
	{0.436074, 0.385064, 0.143080},
	{0.222504, 0.716878, 0.060618},
	{0.013932, 0.097104, 0.714173},
}

// mat3Mul 行主序 3×3 乘列向量。源:convert.rs:187-189。
// 乘加顺序写成 r[0]v0 + r[1]v1 + r[2]v2（左结合），换成分组会把末位挪一档。
func mat3Mul(m *[3][3]float32, v [3]float32) [3]float32 {
	var out [3]float32
	for r := 0; r < 3; r++ {
		out[r] = m[r][0]*v[0] + m[r][1]*v[1] + m[r][2]*v[2]
	}
	return out
}

// labCbrtCutoff CIE 立方根分支的阈值 (6/29)³。
// 源:convert.rs:206 的 `(6.0f32/29.0).powi(3)`。
//
// 写成位模式常量而不是连乘：实测 Rust 的 powi(3) 与左结合连乘差 1 ulp
// （0x3c111aa8 对 0x3c111aa7，见 scratch/psedit/oracle/powi_probe.rs），
// 用 (x*x)*x 会把这条分支的阈值挪末位一档。
var labCbrtCutoff = math.Float32frombits(0x3c111aa8)

// labSixTwenty9 源里那枚 f32 常数 6.0f32/29.0，先在 float32 上舍一次。
var labSixTwenty9 float32 = 6.0 / 29.0

// labLinearDivisor 线性那一段的除数 3·(6/29)²。源:convert.rs:206 的 `3.0 * (6.0f32/29.0).powi(2)`；
// powi(2) 实测与自乘逐位相同（同一份 probe 的 powi2/mul2 两行），所以这里直接写乘法。
//
// 但必须是「变量逐步乘」而不是无类型常量表达式：Go 的 3.0*(6.0/29.0)*(6.0/29.0) 拿精确有理数
// 算完只舍一次，源在 f32 上舍三步，两者差 1 ulp 就会把线性那一段的商整体挪位。
var labLinearDivisor = 3.0 * (labSixTwenty9 * labSixTwenty9)

// SrgbToLab 编码 sRGB（0..1 名义）→ CIE L*a*b*（D50）。源:convert.rs:202-208。
//
// 这是本族唯一的超越函数段：powf(2.4) 与 cbrt。判据不是逐位而是有限的绝对差，
// 原因与那条线的取值写在文件头；除它之外的 Lab 算术都是逐位判。
func SrgbToLab(rgb [3]float32) [3]float32 {
	var lin [3]float32
	for c := 0; c < 3; c++ {
		lin[c] = SrgbToLinear(rgb[c])
	}
	xyz := mat3Mul(&srgbToXyzD50, lin)
	f := func(t float32) float32 {
		if t > labCbrtCutoff {
			return float32(math.Cbrt(float64(t)))
		}
		return t/labLinearDivisor + 4.0/29.0
	}
	fx := f(xyz[0] / d50White[0])
	fy := f(xyz[1] / d50White[1])
	fz := f(xyz[2] / d50White[2])
	return [3]float32{116.0*fy - 16.0, 500.0 * (fx - fy), 200.0 * (fy - fz)}
}
