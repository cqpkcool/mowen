// fx 参照算术的用例：判决值来自 photocraft 自己的测试模块，而那些模块里的数字
// 是 Photoshop 27.11 真机测量或按公开规范手算的（不是本端口跑出来的输出）。
//
// 源对照一律写在每条用例的第一行注释里，改公式时先改源对照号，
// 这样台账那一格红了能直接指回 Rust 的那一行。
package fx

import (
	"math"
	"testing"
)

// closeE 判两个通道值相等，容差 1e-5（源用例里的 E）。
// 源:crates/color/src/blend.rs:467
func closeE(a, b float32) bool { return math.Abs(float64(a-b)) < 1e-5 }

// TestBlendChannelIsNormal 普通模式的算术就是源层自己。
// 源:crates/color/src/blend.rs:494-498
func TestBlendChannelIsNormal(t *testing.T) {
	for _, tc := range [][2]float32{{0.2, 0.7}, {1.0, 0.0}, {0.0, 1.0}} {
		if got := BlendChannel(ModeNormal, tc[0], tc[1]); !closeE(got, tc[1]) {
			t.Errorf("normal(%v,%v)=%v，想要 %v（源层自己）", tc[0], tc[1], got, tc[1])
		}
	}
}

// TestBlendChannelIdentities 逐模式的极值恒等：乘白、屏黑、加黑、暗白……底色不动。
// 半灰对硬光/柔光/线性光中性。
// 源:crates/color/src/blend.rs:500-520
func TestBlendChannelIdentities(t *testing.T) {
	for _, cb := range [5]float32{0.0, 0.1, 0.5, 0.9, 1.0} {
		cases := []struct {
			mode Mode
			cs   float32
		}{
			{ModeMultiply, 1.0},
			{ModeScreen, 0.0},
			{ModeLinearDodge, 0.0},
			{ModeDarken, 1.0},
			{ModeLighten, 0.0},
			{ModeDifference, 0.0},
			{ModeSubtract, 0.0},
			{ModeLinearBurn, 1.0},
			{ModeExclusion, 0.0},
			{ModeHardLight, 0.5},
			{ModeSoftLight, 0.5},
			{ModeLinearLight, 0.5},
		}
		for _, c := range cases {
			if got := BlendChannel(c.mode, cb, c.cs); !closeE(got, cb) {
				t.Errorf("%v 对 Cs=%v 应中性，底色 %v 变成了 %v", c.mode, c.cs, cb, got)
			}
		}
	}
}

// TestBlendChannelKnownValues 手算得出来的已知点，逐个对着源用例的数字。
// 源:crates/color/src/blend.rs:522-540
func TestBlendChannelKnownValues(t *testing.T) {
	cases := []struct {
		mode        Mode
		cb, cs, exp float32
	}{
		{ModeMultiply, 0.5, 0.5, 0.25},
		{ModeScreen, 0.5, 0.5, 0.75},
		{ModeOverlay, 0.25, 0.5, 0.25},
		{ModeOverlay, 0.75, 1.0, 1.0},
		{ModeColorDodge, 0.5, 0.5, 1.0},
		{ModeColorBurn, 0.5, 0.5, 0.0},
		{ModeColorBurn, 1.0, 0.0, 1.0},
		{ModeColorDodge, 0.0, 1.0, 0.0},
		{ModeDivide, 0.25, 0.5, 0.5},
		{ModeDivide, 0.0, 0.0, 0.0},
		{ModeDivide, 0.3, 0.0, 1.0},
		{ModeExclusion, 0.5, 0.5, 0.5},
		{ModePinLight, 0.8, 0.2, 0.4},
		{ModePinLight, 0.1, 0.9, 0.8},
		{ModeHardMix, 0.6, 0.4, 1.0},
		{ModeHardMix, 0.6, 0.3, 0.0},
	}
	for _, c := range cases {
		if got := BlendChannel(c.mode, c.cb, c.cs); !closeE(got, c.exp) {
			t.Errorf("%v(%v,%v)=%v，想要 %v", c.mode, c.cb, c.cs, got, c.exp)
		}
	}
}

// TestVividLightGenericExtremes 参照版里源的极值说话算数：Cs=0 给 0、Cs=1 给 1。
// 源:crates/color/src/blend.rs:542-551
func TestVividLightGenericExtremes(t *testing.T) {
	for _, cb := range [5]float32{0.0, 0.25, 0.5, 0.75, 1.0} {
		if got := BlendChannel(ModeVividLight, cb, 0.0); got != 0.0 {
			t.Errorf("vivid light(%v, 0)=%v，想要 0", cb, got)
		}
		if got := BlendChannel(ModeVividLight, cb, 1.0); got != 1.0 {
			t.Errorf("vivid light(%v, 1)=%v，想要 1", cb, got)
		}
	}
	if got := BlendChannel(ModeVividLight, 0.75, 0.25); !closeE(got, 0.5) {
		t.Errorf("vivid light(0.75,0.25)=%v，想要 0.5", got)
	}
	if got := BlendChannel(ModeVividLight, 0.25, 0.75); !closeE(got, 0.5) {
		t.Errorf("vivid light(0.25,0.75)=%v，想要 0.5", got)
	}
}

// TestHardMixExtremes 硬混合的角点：白底下的黑源给白，黑底下的白源给黑。
// 源:crates/color/src/blend.rs:553-562
func TestHardMixExtremes(t *testing.T) {
	cases := []struct {
		cb, cs, exp float32
	}{
		{1.0, 0.0, 1.0},
		{0.0, 1.0, 0.0},
		{1.0 - 1e-5, 0.0, 1.0},
		{1e-5, 1.0, 0.0},
		{0.6, 0.4, 1.0},
		{0.6, 0.3, 0.0},
	}
	for _, c := range cases {
		if got := BlendChannel(ModeHardMix, c.cb, c.cs); got != c.exp {
			t.Errorf("hard mix(%v,%v)=%v，想要 %v", c.cb, c.cs, got, c.exp)
		}
	}
}

// TestSeparableOutputsInRange 界内进必须界内出（±1e-5），21×21 网格 × 全部模式。
// 源:crates/color/src/blend.rs:592-606
func TestSeparableOutputsInRange(t *testing.T) {
	var steps [21]float32
	for i := range steps {
		steps[i] = float32(i) / 20.0
	}
	for _, m := range LayerModes() {
		for _, cb := range steps {
			for _, cs := range steps {
				v := blendRGBGeneric(m, [3]float32{cb, cs, 0.5}, [3]float32{cs, cb, 0.25})
				for _, c := range v {
					if !(c >= -1e-5 && c <= 1.0+1e-5) {
						t.Fatalf("%v cb=%v cs=%v 出界：%v", m, cb, cs, c)
					}
				}
			}
		}
	}
}

// TestNonSeparableModesUnchangedOnIntegerInputs 差分判据：本端口的 clipColor 与
// 「ISO 32000 / W3C 字面写法」在整数值域上必须逐位贴合（差 <=1e-6）。
//
// 这条用例是参照实现自己的差分测试，不是拿输出去对齐：specClipColor 是从
// Rust 测试模块里那个「守卫之前」的版本逐字抄下来的第二条独立实现。
// 源:crates/color/src/blend.rs:688-724
func TestNonSeparableModesUnchangedOnIntegerInputs(t *testing.T) {
	edges := []float32{0.0, 1.0 / 255.0, 0.5, 254.0 / 255.0, 65534.0 / 65535.0, 1.0}
	for i := 0; i <= 8; i++ {
		edges = append(edges, float32(i)/8.0)
	}
	var colors [][]float32
	for _, r := range edges {
		for _, g := range edges {
			for _, b := range edges {
				colors = append(colors, []float32{r, g, b})
			}
		}
	}
	seed := uint32(0x12345678)
	next := func(levels uint32) float32 {
		seed = seed*1664525 + 1013904223
		return float32((seed>>8)%(levels+1)) / float32(levels)
	}
	for i := 0; i < 2000; i++ {
		levels := uint32(255)
		if next(1) > 0.5 {
			levels = 65535
		}
		colors = append(colors, []float32{next(levels), next(levels), next(levels)})
	}
	var worst float32
	modes := [4]Mode{ModeHue, ModeSaturation, ModeColor, ModeLuminosity}
	for i := range colors {
		cb := colors[i]
		for j := i % 7; j < len(colors); j += 7 {
			cs := colors[j]
			for _, m := range modes {
				got := blendRGBGeneric(m, [3]float32(cb), [3]float32(cs))
				want := specBlendRGB(m, [3]float32(cb), [3]float32(cs))
				for k := 0; k < 3; k++ {
					if d := abs32(got[k] - want[k]); d > worst {
						worst = d
					}
				}
			}
		}
	}
	if worst > 1e-6 {
		t.Errorf("整数值域上守卫版与字面规范版最大偏差 %v，上限 1e-6", worst)
	}
}

// specClipColor 是 ISO 32000 / W3C 的字面写法（没有「亮度出界就落成灰」那层守卫）。
// 源:crates/color/src/blend.rs:652-670
func specClipColor(c [3]float32) [3]float32 {
	l := Lum(c)
	n := min(c[0], min(c[1], c[2]))
	x := max(c[0], max(c[1], c[2]))
	out := c
	if n < 0.0 {
		d := l - n
		for i := 0; i < 3; i++ {
			if math.Abs(float64(d)) < 1e-12 {
				out[i] = l
			} else {
				out[i] = l + (out[i]-l)*l/d
			}
		}
	}
	if x > 1.0 {
		d := x - l
		for i := 0; i < 3; i++ {
			if math.Abs(float64(d)) < 1e-12 {
				out[i] = l
			} else {
				out[i] = l + (out[i]-l)*(1.0-l)/d
			}
		}
	}
	return out
}

// specBlendRGB 用字面 ClipColor 重算非分离四模式，其余转给参照实现。
// 源:crates/color/src/blend.rs:672-684
func specBlendRGB(m Mode, cb, cs [3]float32) [3]float32 {
	specSetLum := func(c [3]float32, l float32) [3]float32 {
		d := l - Lum(c)
		return specClipColor([3]float32{c[0] + d, c[1] + d, c[2] + d})
	}
	switch m {
	case ModeHue:
		return specSetLum(setSat(cs, sat(cb)), Lum(cb))
	case ModeSaturation:
		return specSetLum(setSat(cb, sat(cs)), Lum(cb))
	case ModeColor:
		return specSetLum(cs, Lum(cb))
	case ModeLuminosity:
		return specSetLum(cb, Lum(cs))
	default:
		return blendRGBGeneric(m, cb, cs)
	}
}

// TestLuminosityAndColorSwapComponents 亮度/颜色/色相的分工：亮度搬运、色度留下。
// 源:crates/color/src/blend.rs:636-648
func TestLuminosityAndColorSwapComponents(t *testing.T) {
	cb := [3]float32{0.8, 0.2, 0.2}
	cs := [3]float32{0.1, 0.1, 0.9}
	if l := blendRGBGeneric(ModeLuminosity, cb, cs); !closeE(Lum(l), Lum(cs)) {
		t.Errorf("luminosity 的结果亮度 %v 不是源层的 %v", Lum(l), Lum(cs))
	}
	if c := blendRGBGeneric(ModeColor, cb, cs); !closeE(Lum(c), Lum(cb)) {
		t.Errorf("color 的结果亮度 %v 不是底色的 %v", Lum(c), Lum(cb))
	}
	if h := blendRGBGeneric(ModeHue, cb, cs); !closeE(Lum(h), Lum(cb)) {
		t.Errorf("hue 的结果亮度 %v 不是底色的 %v", Lum(h), Lum(cb))
	}
	s := blendRGBGeneric(ModeSaturation, cb, [3]float32{0.5, 0.5, 0.5})
	if !(closeE(s[0], s[1]) && closeE(s[1], s[2])) {
		t.Errorf("零饱和的源层应把底色洗成灰，实际 %v", s)
	}
}

// TestDarkerLighterColorPickWholePixel 暗色/亮色模式整像素二选一，不是逐通道比。
// 源:crates/color/src/blend.rs:793-799
func TestDarkerLighterColorPickWholePixel(t *testing.T) {
	a := [3]float32{0.9, 0.1, 0.1}
	b := [3]float32{0.2, 0.6, 0.2}
	wantDarker := a
	if Lum(b) < Lum(a) {
		wantDarker = b
	}
	if got := blendRGBGeneric(ModeDarkerColor, a, b); got != wantDarker {
		t.Errorf("darker color 给了 %v，想要整像素的 %v", got, wantDarker)
	}
	wantLighter := a
	if Lum(b) > Lum(a) {
		wantLighter = b
	}
	if got := blendRGBGeneric(ModeLighterColor, a, b); got != wantLighter {
		t.Errorf("lighter color 给了 %v，想要整像素的 %v", got, wantLighter)
	}
}

// TestCompositeAlphaRules alpha 的四条规则：透明源不动、不透明普通层替换、
// 半不透明是插值、叠在透明上就是源层本身、alpha 会累积。
// 源:crates/color/src/blend.rs:801-818
func TestCompositeAlphaRules(t *testing.T) {
	bg := [4]float32{0.2, 0.4, 0.6, 1.0}
	if got := Composite(ModeMultiply, bg, [4]float32{1, 0, 0, 0}, 1.0); got != bg {
		t.Errorf("全透明源层改写了底色：%v", got)
	}
	if r := Composite(ModeNormal, bg, [4]float32{1, 0, 0, 1}, 1.0); !closeE(r[0], 1.0) || !closeE(r[3], 1.0) {
		t.Errorf("不透明的普通层没有替换底色：%v", r)
	}
	if r := Composite(ModeNormal, bg, [4]float32{1, 1, 1, 1}, 0.5); !closeE(r[0], 0.6) || !closeE(r[1], 0.7) || !closeE(r[2], 0.8) {
		t.Errorf("半不透明的普通层应是插值 (0.6,0.7,0.8)，实际 %v", r)
	}
	r := Composite(ModeMultiply, [4]float32{}, [4]float32{0.3, 0.5, 0.7, 1.0}, 1.0)
	if !(closeE(r[0], 0.3) && closeE(r[1], 0.5) && closeE(r[2], 0.7) && closeE(r[3], 1.0)) {
		t.Errorf("叠在透明上必须就是源层本身，实际 %v", r)
	}
	if r := Composite(ModeScreen, [4]float32{0, 0, 0, 0.5}, [4]float32{0, 0, 0, 0.5}, 1.0); !closeE(r[3], 0.75) {
		t.Errorf("两层半透明叠完 α 应是 0.75，实际 %v", r[3])
	}
}

// TestQuantizeFloorsNotRounds 量化必须用 floor(v*q+0.5)，不是 round。
//
// 两者只在 v*q 为负时分开；负中间态是真的会存在（Linear Light 到 -1、Subtract 未夹之前）。
// 源:crates/compose/src/lib.rs:616-622
func TestQuantizeFloorsNotRounds(t *testing.T) {
	s := New(1, 1)
	// -0.5/255 乘 255 得 -0.5：floor(-0.5+0.5)=0，round 会给 -1（也就是 -1/255）。
	s.Pix[0] = -0.5 / 255.0
	s.Quantize(255)
	if s.Pix[0] != 0 {
		t.Errorf("floor 语义下 -0.5 档该落成 0，实际 %v（落成 %v 就是用了 round）", s.Pix[0], -1.0/255.0)
	}
	// alpha 也一起量化：源里对四个通道循环。
	s = New(1, 1)
	for i := range s.Pix {
		s.Pix[i] = 100.5 / 255.0
	}
	s.Quantize(255)
	for i, v := range s.Pix {
		if !closeE(v, 101.0/255.0) {
			t.Errorf("通道 %d 量化成 %v，想要 101/255（四通道都得打）", i, v)
		}
	}
	// levels<=0 表示不量化。
	s = New(1, 1)
	s.Pix[0] = 0.1234567
	s.Quantize(0)
	if s.Pix[0] != 0.1234567 {
		t.Errorf("levels=0 应原样返回，实际 %v", s.Pix[0])
	}
}

// TestTransferCurveKnownPoints sRGB 分段曲线的两个分段点与已知值。
// 源:crates/color/src/convert.rs:150-158
func TestTransferCurveKnownPoints(t *testing.T) {
	if v := SrgbToLinear(0.04045); math.Abs(float64(v-0.04045/12.92)) > 1e-9 {
		t.Errorf("0.04045 该走线性那一段：%v", v)
	}
	if v := SrgbToLinear(0.04046); math.Abs(float64(v-0.04046/12.92)) < 1e-9 {
		t.Errorf("刚过分段点就该走幂那一段：%v", v)
	}
	if v := SrgbToLinear(1.0); math.Abs(float64(v-1.0)) > 1e-6 {
		t.Errorf("白进线性光还是白，实际 %v", v)
	}
	if v := LinearToSrgb(0.0031308); math.Abs(float64(v-0.0031308*12.92)) > 1e-9 {
		t.Errorf("0.0031308 该走线性那一段：%v", v)
	}
	// 往返一致到 float32 的位数。
	for _, v := range []float32{0, 0.01, 0.2, 0.5, 0.8, 1} {
		if back := LinearToSrgb(SrgbToLinear(v)); math.Abs(float64(back-v)) > 1e-6 {
			t.Errorf("%v 往返一次偏了 %v", v, back)
		}
	}
	// TextEncode 先把负数收成 0：NaN 会顺着合成链污染整张图。
	if v := TextEncode(-1, TextGamma); math.IsNaN(float64(v)) || v != 0 {
		t.Errorf("TextEncode 对负数该给 0，实际 %v", v)
	}
	if v := TextEncode(1, 1.0); math.Abs(float64(v-1.0)) > 1e-6 {
		t.Errorf("gamma=1 时编码不该动值：%v", v)
	}
}
