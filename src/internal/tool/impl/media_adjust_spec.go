// 调色工具层的入参装配：把画布节点递出的 JSON 折成 imgproc.Adjust 的规格。
//
// 与绘图规格（media_draw_spec.go）同一条分层职责，一件事都不重写：
//   - 货币换算：面板刻度在这里换成 fx 的归一化数值，只换一次——
//     色阶的输入/输出收 0..255、颜色收 0..255，亮度对比度/饱和度/色彩平衡/权重收百分数，
//     色相收角度，gamma 与曝光的 EV 本来就是面板上那个数（不除任何刻度）；
//   - 取值域闸：NaN/±无穷与越界刻度在这里报成人话，不递进查找表去产生「一片黑或一片白」；
//   - 出厂值补齐：色阶与六族色相范围的**零值不是出厂值**（见 imgproc.DefaultLevelsSpec 的注），
//     缺的字段必须拿出厂值填，否则一张好图会被 1e-6 的跨度塌方刷黑；
//   - 「给了但这一条读不到」的点名：adjustVocab + adjustReadBy 两张清单，逐条告警。
package impl

import (
	"fmt"
	"math"
	"strings"

	"github.com/mowen/mowen-go/src/internal/imgproc"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// adjustKindListText 调色种类清单的文案，出处是 imgproc.AdjustKindNames（fx 那张表的唯一列表）。
// 描述、schema 与报错都从这一条取，不在三处手抄。
func adjustKindListText() string {
	return strings.Join(imgproc.AdjustKindNames(), " / ")
}

// adjNum 一个可选的数值旋钮：没给回 def，给了就必须有限且落在 lo..hi。
//
// 越界是报错而不是夹住：这一族的刻度分好几种（0..255、±100、±180），
// 一个 300 只会是「用了别的刻度」，夹成 255 就把尺度错误变成了一次静默的极端值。
func adjNum(m jsonx.Object, key, label string, lo, hi float64, def float32) (float32, error) {
	if !hasKey(m, key) {
		return def, nil
	}
	v := m.Float(key)
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("%s 的 %s 不是有限值（NaN 与 ±无穷都不收）", label, key)
	}
	if v < lo || v > hi {
		return 0, fmt.Errorf("%s 的 %s=%.6g 不在 %g..%g 之内（这一档的刻度见参数说明；越界一律报错而不是夹住）", label, key, v, lo, hi)
	}
	return float32(v), nil
}

// adjNumReq 一个必填的数值旋钮。缺失时报错点名「这个 kind 要它」，
// 而不是拿一个默认值把「忘了填」变成一次看不出原因的极端调色。
func adjNumReq(m jsonx.Object, key, label string, lo, hi float64) (float32, error) {
	if !hasKey(m, key) {
		return 0, fmt.Errorf("%s 缺 %s（取值 %g..%g）", label, key, lo, hi)
	}
	return adjNum(m, key, label, lo, hi, 0)
}

// adjUnit8 一个 0..255 档的旋钮 → fx 的 0..1 分数。换算走 u8To1，与颜色同一条出处。
func adjUnit8(m jsonx.Object, key, label string, def float32) (float32, error) {
	v, e := adjNum(m, key, label, 0, 255, def*255.0)
	if e != nil {
		return 0, e
	}
	if !hasKey(m, key) {
		return def, nil
	}
	return u8To1(float64(v)), nil
}

// levelsVocab 一条色阶记录的键（全都读，所以 audit 的 read 与 vocab 是同一份）。
var levelsVocab = keySet("in_black", "in_white", "gamma", "out_black", "out_white")

// parseLevelsSpec 一条色阶记录 → imgproc.LevelsSpec；对象没给就是出厂值。
func parseLevelsSpec(m jsonx.Object, label string, warns *[]string) (imgproc.LevelsSpec, error) {
	def := imgproc.DefaultLevelsSpec()
	if m == nil || len(m) == 0 {
		return def, nil
	}
	*warns = append(*warns, auditKeys(label, m, levelsVocab, levelsVocab)...)
	var err error
	out := def
	if out.InBlack, err = adjUnit8(m, "in_black", label, def.InBlack); err != nil {
		return out, err
	}
	if out.InWhite, err = adjUnit8(m, "in_white", label, def.InWhite); err != nil {
		return out, err
	}
	// gamma 是面板上那格 0.01..9.99，fx 直接拿它做幂的底（1/u^g），不除 255。
	if out.Gamma, err = adjNum(m, "gamma", label, 0.01, 10.0, def.Gamma); err != nil {
		return out, err
	}
	if out.OutBlack, err = adjUnit8(m, "out_black", label, def.OutBlack); err != nil {
		return out, err
	}
	if out.OutWhite, err = adjUnit8(m, "out_white", label, def.OutWhite); err != nil {
		return out, err
	}
	return out, nil
}

// curvePointVocab 一枚曲线锚点的键。
var curvePointVocab = keySet("input", "output")

// parseCurvePoints 节点表 → []imgproc.CurvePointSpec。
//
// 每项收两种写法：{input:0..255, output:0..255} 与 [in,out]。
// 曲线轴按 Photoshop 的 0..255 收，换成 0..1 会让「拉一个中点」这类写法整体塌到黑场。
func parseCurvePoints(arr jsonx.Array, label string, warns *[]string) ([]imgproc.CurvePointSpec, error) {
	if len(arr) == 0 {
		return nil, nil
	}
	out := make([]imgproc.CurvePointSpec, 0, len(arr))
	for i, it := range arr {
		item := fmt.Sprintf("%s 的第 %d 枚锚点", label, i+1)
		if pair := jsonx.ToArray(it); len(pair) == 2 && jsonx.ToObject(it) == nil {
			var p [2]float64
			for k, v := range pair {
				f := jsonx.ToFloat(v)
				if math.IsNaN(f) || math.IsInf(f, 0) {
					return nil, fmt.Errorf("%s 的数值不是有限值", item)
				}
				if f < 0 || f > 255 {
					return nil, fmt.Errorf("%s 的 %.6g 不在 0..255 之内（曲线两轴都按 0..255 收）", item, f)
				}
				p[k] = f
			}
			out = append(out, imgproc.CurvePointSpec{Input: u8To1(p[0]), Output: u8To1(p[1])})
			continue
		}
		m := jsonx.ToObject(it)
		if m == nil || len(m) == 0 {
			return nil, fmt.Errorf("%s 要的是 {input,output} 对象或 [in,out] 两个数", item)
		}
		*warns = append(*warns, auditKeys(item, m, curvePointVocab, curvePointVocab)...)
		in, e := adjUnit8(m, "input", item, 0)
		if e != nil {
			return nil, e
		}
		o, e := adjUnit8(m, "output", item, 0)
		if e != nil {
			return nil, e
		}
		out = append(out, imgproc.CurvePointSpec{Input: in, Output: o})
	}
	return out, nil
}

// parseChannelCurves 三条通道各自的节点表（R、G、B）。给几行就填几行，剩下的按「没编辑」留空。
func parseChannelCurves(v any, label string, warns *[]string) ([3][]imgproc.CurvePointSpec, error) {
	var out [3][]imgproc.CurvePointSpec
	arr := jsonx.ToArray(v)
	if len(arr) == 0 {
		return out, nil
	}
	if len(arr) > 3 {
		return out, fmt.Errorf("%s 最多三条（R、G、B），拿到 %d 条", label, len(arr))
	}
	names := [3]string{"R", "G", "B"}
	for i := 0; i < len(arr); i++ {
		pts, e := parseCurvePoints(jsonx.ToArray(arr[i]), fmt.Sprintf("%s 的 %s 通道", label, names[i]), warns)
		if e != nil {
			return out, e
		}
		out[i] = pts
	}
	return out, nil
}

// hueSatVocab 色相/饱和度对象的键。
var hueSatVocab = keySet("hue", "saturation", "lightness", "colorize", "ranges")

// hueRangeVocab 一族颜色范围的键。
var hueRangeVocab = keySet("hue", "saturation", "lightness", "bounds")

// parseHueSat 色相/饱和度对象 → imgproc.HueSatSpec。
//
// 六族范围必须拿出厂值打底再覆盖：HueRangeSpec 的零值是四枚滑块全 0，
// 那在源的梯形里是「满权重」，于是「只改红色族」会变成六族全动。
func parseHueSat(m jsonx.Object, label string, warns *[]string) (imgproc.HueSatSpec, error) {
	out := imgproc.HueSatSpec{Ranges: imgproc.DefaultHueRangesSpec()}
	if m == nil || len(m) == 0 {
		return out, nil
	}
	*warns = append(*warns, auditKeys(label, m, hueSatVocab, hueSatVocab)...)
	var err error
	// 色相收角度（±180），饱和度与亮度收百分数（±100）：fx 的派发里才除 100。
	if out.Hue, err = adjNum(m, "hue", label, -180, 180, 0); err != nil {
		return out, err
	}
	if out.Saturation, err = adjNum(m, "saturation", label, -100, 100, 0); err != nil {
		return out, err
	}
	if out.Lightness, err = adjNum(m, "lightness", label, -100, 100, 0); err != nil {
		return out, err
	}
	out.Colorize = m.Bool("colorize")
	arr := m.Arr("ranges")
	if len(arr) == 0 {
		return out, nil
	}
	if len(arr) > 6 {
		return out, fmt.Errorf("%s 的 ranges 最多六族（红/黄/绿/青/蓝/品红），拿到 %d 条", label, len(arr))
	}
	for i := 0; i < len(arr); i++ {
		rm := jsonx.ToObject(arr[i])
		if rm == nil || len(rm) == 0 {
			return out, fmt.Errorf("%s 的 ranges 第 %d 条要的是对象（hue/saturation/lightness/bounds）", label, i+1)
		}
		item := fmt.Sprintf("%s 的 ranges 第 %d 条", label, i+1)
		*warns = append(*warns, auditKeys(item, rm, hueRangeVocab, hueRangeVocab)...)
		r := out.Ranges[i]
		if r.Hue, err = adjNum(rm, "hue", item, -180, 180, 0); err != nil {
			return out, err
		}
		if r.Saturation, err = adjNum(rm, "saturation", item, -100, 100, 0); err != nil {
			return out, err
		}
		if r.Lightness, err = adjNum(rm, "lightness", item, -100, 100, 0); err != nil {
			return out, err
		}
		if b := rm.Arr("bounds"); len(b) > 0 {
			if len(b) != 4 {
				return out, fmt.Errorf("%s 的 bounds 要 4 个角度（淡入开始/全开开始/全开结束/淡出结束），拿到 %d 个", item, len(b))
			}
			var nb [4]float32
			for k := 0; k < 4; k++ {
				f := jsonx.ToFloat(b[k])
				if math.IsNaN(f) || math.IsInf(f, 0) {
					return out, fmt.Errorf("%s 的 bounds 第 %d 个角度不是有限值", item, k+1)
				}
				nb[k] = float32(f)
			}
			r.Bounds = nb
		}
		out.Ranges[i] = r
	}
	return out, nil
}

// balanceVocab 色彩平衡对象的键：三组各三枚，顺序按 Photoshop 面板的名字写死在键上，
// 不用位置数组——面板从上到下是「高光/中间调/阴影」，而 fx 的数组是 [0]=阴影，
// 位置写法会让两组滑块对调，而这种对调在画面上只是「偏色方向反了」，抓不到报错。
var balanceVocab = keySet("shadows", "midtones", "highlights")

// balanceGroupIndex 面板那三组在 fx.BalanceTones 里的下标。
var balanceGroupIndex = map[string]int{"shadows": 0, "midtones": 1, "highlights": 2}

// parseBalanceTones 色彩平衡的三组滑块。
func parseBalanceTones(m jsonx.Object, label string, warns *[]string) ([3][3]float32, error) {
	var out [3][3]float32
	if m == nil || len(m) == 0 {
		return out, nil
	}
	*warns = append(*warns, auditKeys(label, m, balanceVocab, balanceVocab)...)
	for _, g := range []string{"shadows", "midtones", "highlights"} {
		arr := m.Arr(g)
		if len(arr) == 0 {
			continue
		}
		if len(arr) != 3 {
			return out, fmt.Errorf("%s 的 %s 要 3 个数（青−红、品−绿、黄−蓝），拿到 %d 个", label, g, len(arr))
		}
		idx := balanceGroupIndex[g]
		for k := 0; k < 3; k++ {
			f := jsonx.ToFloat(arr[k])
			if math.IsNaN(f) || math.IsInf(f, 0) {
				return out, fmt.Errorf("%s 的 %s 第 %d 枚不是有限值", label, g, k+1)
			}
			if f < -100 || f > 100 {
				return out, fmt.Errorf("%s 的 %s 第 %d 枚 %.6g 不在 −100..100 之内", label, g, k+1, f)
			}
			out[idx][k] = float32(f)
		}
	}
	return out, nil
}

// parseBWWeights 黑白的六枚权重（红/黄/绿/青/蓝/品红），顺序与 fx.BWWeights 的索引一致。
// 没给就用出厂值：零值权重会把所有颜色压成 min 通道那一档灰（fx.blackWhiteGray 的 /100）。
func parseBWWeights(m jsonx.Object, key, label string, warns *[]string) ([6]float32, error) {
	out := imgproc.DefaultBWWeightsSpec()
	arr := m.Arr(key)
	if len(arr) == 0 {
		return out, nil
	}
	if len(arr) != 6 {
		return out, fmt.Errorf("%s 的 %s 要 6 个数（红/黄/绿/青/蓝/品红），拿到 %d 个", label, key, len(arr))
	}
	for i, v := range arr {
		f := jsonx.ToFloat(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return out, fmt.Errorf("%s 的 %s 第 %d 枚不是有限值", label, key, i+1)
		}
		if f < -100 || f > 100 {
			return out, fmt.Errorf("%s 的 %s 第 %d 枚 %.6g 不在 −100..100 之内（fx 按 /100 加权，越界会跑出 0..1 之外再被夹住）", label, key, i+1, f)
		}
		out[i] = float32(f)
	}
	return out, nil
}

// parseRGBTint 三通道的颜色（0..255）→ [3]float32（0..1）。
// 走 colorRGBA 那条唯一的颜色换算路，第四项（alpha）在这里没有意义，取前三通道。
func parseRGBTint(v any, label string) (*[3]float32, error) {
	arr := jsonx.ToArray(v)
	if len(arr) == 0 {
		return nil, nil
	}
	c, e := colorRGBA(v, label)
	if e != nil {
		return nil, e
	}
	return &[3]float32{c[0], c[1], c[2]}, nil
}

// parseGradientStops 渐变映射的色标 → []imgproc.GradientStopSpec。
// 排序不在这里做：门面是离 fx 最近的一层，它保证「进 fx 之前已按位置升序」（见 AdjustSpec.toFx）。
func parseGradientStops(arr jsonx.Array, label string, warns *[]string) ([]imgproc.GradientStopSpec, error) {
	if len(arr) == 0 {
		return nil, nil
	}
	out := make([]imgproc.GradientStopSpec, 0, len(arr))
	for i := 0; i < len(arr); i++ {
		sm := jsonx.ToObject(arr[i])
		if sm == nil {
			return nil, fmt.Errorf("%s 的第 %d 枚色标不是对象（{at, color}）", label, i+1)
		}
		item := fmt.Sprintf("%s 的第 %d 枚色标", label, i+1)
		*warns = append(*warns, auditKeys(item, sm, gradStopVocab, gradStopVocab)...)
		at, e := adjNumReq(sm, "at", item, 0, 1)
		if e != nil {
			return nil, e
		}
		if !hasKey(sm, "color") {
			return nil, fmt.Errorf("%s 缺 color（0..255 的 [r,g,b]）", item)
		}
		c, e := colorRGBA(sm.Get("color"), item)
		if e != nil {
			return nil, e
		}
		out = append(out, imgproc.GradientStopSpec{Pos: at, RGB: [3]float32{c[0], c[1], c[2]}})
	}
	return out, nil
}

// gradStopVocab 一枚渐变色标的键。
var gradStopVocab = keySet("at", "color")

// adjustVocab 一条调色指令的全部键。
var adjustVocab = keySet(
	"kind", "level", "levels_count",
	"brightness", "contrast", "legacy",
	"master_levels", "channel_levels",
	"master_curve", "channel_curves", "pencil",
	"hue_saturation", "vibrance", "saturation",
	"balance_tones", "preserve_luminosity",
	"bw_weights", "bw_tint",
	"exposure", "offset", "gamma",
	"gradient_stops", "reverse", "dither",
)

// adjustReadBy 一条调色的 kind → 真会读的键。
// 出处是 fx.Adjust 的分派（adjust.go:301-356）：少写一个键名就是把自己的工具描述与门面行为分叉成两处。
func adjustReadBy(kind string) map[string]bool {
	base := keySet("kind")
	switch kind {
	case "invert":
		// 反相没有旋钮：这一支必须显式列出来。漏掉它就走 default（返回全量词表），
		// 于是「给反相配了一枚 vibrance」会被静默收下——正是这套审计要拦的那一类。
		return base
	case "threshold":
		return unionKeys(base, keySet("level"))
	case "posterize":
		return unionKeys(base, keySet("levels_count"))
	case "brightness_contrast":
		return unionKeys(base, keySet("brightness", "contrast", "legacy"))
	case "levels":
		return unionKeys(base, keySet("master_levels", "channel_levels"))
	case "curves":
		return unionKeys(base, keySet("master_curve", "channel_curves", "pencil"))
	case "hue_saturation":
		return unionKeys(base, keySet("hue_saturation"))
	case "vibrance":
		return unionKeys(base, keySet("vibrance", "saturation"))
	case "color_balance":
		return unionKeys(base, keySet("balance_tones", "preserve_luminosity"))
	case "black_white":
		return unionKeys(base, keySet("bw_weights", "bw_tint"))
	case "exposure":
		return unionKeys(base, keySet("exposure", "offset", "gamma"))
	case "gradient_map":
		return unionKeys(base, keySet("gradient_stops", "reverse", "dither"))
	default:
		// 认不出的 kind 由门面报错（错误文案里带着权威清单），这里不再补一条告警。
		return adjustVocab
	}
}

// parseAdjustOps 一组调色指令 → []imgproc.AdjustSpec。
//
// 顺序就是执行顺序（后一条在前一条的结果上继续改），所以这一条不许排序、不许并发。
func parseAdjustOps(arr jsonx.Array) ([]imgproc.AdjustSpec, []string, error) {
	var warns []string
	if len(arr) == 0 {
		return nil, nil, nil
	}
	out := make([]imgproc.AdjustSpec, 0, len(arr))
	for i := 0; i < len(arr); i++ {
		m := arr.Obj(i)
		if m == nil {
			return nil, warns, fmt.Errorf("第 %d 条调色不是对象（要有 kind）", i+1)
		}
		label := fmt.Sprintf("第 %d 条调色（%s）", i+1, strings.TrimSpace(m.Str("kind")))
		spec, e := parseAdjustOp(m, label, &warns)
		if e != nil {
			return nil, warns, e
		}
		out = append(out, spec)
	}
	return out, warns, nil
}

// parseAdjustOp 一条调色指令。每个分支只读自己那一种 kind 的键，
// 读不到的键由开头的 auditKeys 逐条点名——静默收下就是一句「我调了色」而图上没有任何东西对应它。
func parseAdjustOp(m jsonx.Object, label string, warns *[]string) (imgproc.AdjustSpec, error) {
	var out imgproc.AdjustSpec
	out.Kind = strings.ToLower(strings.TrimSpace(m.Str("kind")))
	if out.Kind == "" {
		return out, fmt.Errorf("%s 缺 kind（可用：%s）", label, adjustKindListText())
	}
	*warns = append(*warns, auditKeys(label, m, adjustReadBy(out.Kind), adjustVocab)...)
	// 只给了 kind：这一条会原样跑完而不改任何像点，必须说出来，否则回执上的
	// 「调了 N 条」里有一条是空的。必填项那几种（threshold/posterize/gradient_map）
	// 走各自的报错，走不到这里。
	if len(m) == 1 && out.Kind != "invert" {
		*warns = append(*warns, label+" 没给任何旋钮：这一条不会改动图像（每种 kind 要哪些键见参数说明）")
	}
	var err error
	switch out.Kind {
	case "invert":
	case "threshold":
		// 阈值分界按 0..255 收（Photoshop 面板就是这一档），fx 里比的是 0..1。
		v, e := adjNumReq(m, "level", label, 0, 255)
		if e != nil {
			return out, e
		}
		out.ThresholdLevel = u8To1(float64(v))
	case "posterize":
		v, e := adjNumReq(m, "levels_count", label, 2, 255)
		if e != nil {
			return out, e
		}
		out.PosterizeLevels = uint32(math.Round(float64(v)))
	case "brightness_contrast":
		// 两档刻度并存：现代 −150..150 / −50..100，旧版 −255..255 / −100..99。
		// 取值域按 legacy 分岔，越界的报错会把两档都列出来。
		legacy := m.Bool("legacy")
		out.Legacy = legacy
		lo, hi, plo, phi := -150.0, 150.0, -50.0, 100.0
		if legacy {
			lo, hi, plo, phi = -255, 255, -100, 99
		}
		if out.Brightness, err = adjNum(m, "brightness", label, lo, hi, 0); err != nil {
			return out, err
		}
		if out.Contrast, err = adjNum(m, "contrast", label, plo, phi, 0); err != nil {
			return out, err
		}
	case "levels":
		if out.MasterLevels, err = parseLevelsSpec(m.Obj("master_levels"), label+" 的 master_levels", warns); err != nil {
			return out, err
		}
		arr := m.Arr("channel_levels")
		if len(arr) > 3 {
			return out, fmt.Errorf("%s 的 channel_levels 最多三条（R、G、B），拿到 %d 条", label, len(arr))
		}
		names := [3]string{"R", "G", "B"}
		out.ChannelLevels = [3]imgproc.LevelsSpec{
			imgproc.DefaultLevelsSpec(), imgproc.DefaultLevelsSpec(), imgproc.DefaultLevelsSpec(),
		}
		for i := 0; i < len(arr); i++ {
			ch, e := parseLevelsSpec(jsonx.ToObject(arr[i]), fmt.Sprintf("%s 的 channel_levels %s", label, names[i]), warns)
			if e != nil {
				return out, e
			}
			out.ChannelLevels[i] = ch
		}
	case "curves":
		if out.MasterCurve, err = parseCurvePoints(m.Arr("master_curve"), label+" 的 master_curve", warns); err != nil {
			return out, err
		}
		if out.ChannelCurves, err = parseChannelCurves(m.Get("channel_curves"), label+" 的 channel_curves", warns); err != nil {
			return out, err
		}
		out.Pencil = m.Bool("pencil")
	case "hue_saturation":
		if out.HueSat, err = parseHueSat(m.Obj("hue_saturation"), label+" 的 hue_saturation", warns); err != nil {
			return out, err
		}
	case "vibrance":
		if out.Vibrance, err = adjNum(m, "vibrance", label, -100, 100, 0); err != nil {
			return out, err
		}
		if out.Saturation, err = adjNum(m, "saturation", label, -100, 100, 0); err != nil {
			return out, err
		}
	case "color_balance":
		if out.BalanceTones, err = parseBalanceTones(m.Obj("balance_tones"), label+" 的 balance_tones", warns); err != nil {
			return out, err
		}
		out.PreserveLuminosity = m.BoolOr("preserve_luminosity", true)
	case "black_white":
		if out.BWWeights, err = parseBWWeights(m, "bw_weights", label, warns); err != nil {
			return out, err
		}
		if out.BWTint, err = parseRGBTint(m.Get("bw_tint"), label+" 的 bw_tint"); err != nil {
			return out, err
		}
	case "exposure":
		if out.ExposureStops, err = adjNum(m, "exposure", label, -40, 40, 0); err != nil {
			return out, err
		}
		if out.ExposureOffset, err = adjNum(m, "offset", label, -10, 10, 0); err != nil {
			return out, err
		}
		// gamma 必须为正：0 会把整张图刷白（pow(v,0)=1），负数出 NaN。fx 再夹一个 0.01 的下限。
		if out.ExposureGamma, err = adjNum(m, "gamma", label, 0.01, 100, 1.0); err != nil {
			return out, err
		}
	case "gradient_map":
		if out.GradStops, err = parseGradientStops(m.Arr("gradient_stops"), label+" 的 gradient_stops", warns); err != nil {
			return out, err
		}
		if len(out.GradStops) == 0 {
			return out, fmt.Errorf("%s 缺 gradient_stops（渐变映射要有色标可查：[{at:0..1, color:[r,g,b]}]，至少 1 枚）", label)
		}
		out.GradReverse = m.Bool("reverse")
		out.GradDither = m.Bool("dither")
	default:
		// 种类认不出来：交给门面那一张表报错，文案里带着权威清单（唯一出处是 fx 的名字表）。
		return out, nil
	}
	return out, nil
}

// parseAdjustBits 深刻度旋钮：没给按 8。
// 越界的档位不在这里拦——门面会折成 8 并留一条告警，两处各定一套政策迟早分叉。
func parseAdjustBits(m jsonx.Object) int {
	if !hasKey(m, "bits") {
		return 8
	}
	return m.Int("bits")
}
