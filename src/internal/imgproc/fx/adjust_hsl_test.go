// 色相/饱和度、自然饱和度、亮度/对比度三族的契约用例。
//
// 判据类别沿用 adjust_test.go 文件头的三分法（A 实测锚点 / B 定义性质 / C 方言钉）。
// 这三族都带超越函数（powf/exp/log 意义上的 rem_euclid），逐位真值拿不到，
// 所以期望值全部取「能从源的式子手算出来的闭式值」或「锚点的整数档」，容差逐条标在断言里。
//
// 手算过程留在每条用例的注释里，不复述代码：注释给出的是式子代入，
// 这样改坏了常数或顺序时用例红，改坏了注释里的推导也能看得出来。
package fx

import (
	"math"
	"testing"
)

// near 判断两个 float32 的绝对差在 tol 之内（NaN 一律判不等，用例自己决定要不要单独测 NaN）。
func near(got, want, tol float32) bool {
	return !math.IsNaN(float64(got)) && !math.IsNaN(float64(want)) && absF32(got-want) <= tol
}

// hueDeg 取颜色的 HSL 色相，单位角度（用来验「转色相没动彩度与明度」这类形状）。
func hueDeg(c [3]float32) float32 {
	h, _, _ := rgbToHsl(c)
	return h * 360.0
}

// TestHueSaturationOrderAnchor 主编辑的顺序锚点：Hue+40/Sat+25/Light−10 把 (240,160,30) 变成 (173,243,0)。
// 判据类别：A（源 adjust.rs:441-443 的注，Photoshop 27.11 语料 adjustments/rgb8/hue-saturation，
// 源同时给出「反序会得到 (168,230,14)」，所以这条也用来杀顺序变异）。
//
// 手算：lighten(v)=v·0.9 先作用在三通道上得 (0.84706,0.56471,0.10588)；
// 那里 HSL 是 h=0.10317 圈、s=0.77786、l=0.47647；h+40/360=0.21428 圈；
// 提升饱和 0.77786/(1−0.25)=1.0372 → 夹成 1；
// hslToRgb(0.21428,1,0.47647)：q=0.95294、p=2l−q=0 ⇒ R 落 2/3 段 =q·(2/3−0.54762)·6=0.68031→173，
// G 落 1/6..1/2 段 = q = 0.95294→243，B 落 default 段 = p = 0。逐通道与锚点差 ≤1 档。
func TestHueSaturationOrderAnchor(t *testing.T) {
	got := HueSaturation([3]float32{l8(240), l8(160), l8(30)}, 40.0, 0.25, -0.1, false)
	want := [3]float32{l8(173), l8(243), l8(0)}
	for i, name := range [3]string{"R", "G", "B"} {
		if d := absF32(got[i]*255.0 - want[i]*255.0); d > 1.0 {
			t.Errorf("%s 通道离锚点 %v 差 %v 档（结果 %v）", name, want[i]*255.0, d, got[i]*255.0)
		}
	}
	// 源给出的「反序」结果 (168,230,14) 必须明显不是本端口的输出，否则这条用例毫无判别力。
	alt := [3]float32{l8(168), l8(230), l8(14)}
	d := absF32(got[0]-alt[0]) + absF32(got[1]-alt[1]) + absF32(got[2]-alt[2])
	if d < 4.0/255.0 {
		t.Errorf("输出贴近了源注释里那个「错误顺序」的值：%v", got)
	}
}

// TestHueSaturationHueRotationOnPureColors 纯色的色相旋转是精确的 120° 一轮。
// 判据类别：B（标准 HSL 定义 + 本端口 rem_euclid 取圈；纯红/纯绿/纯蓝三枚在 hslToRgb 的分支边界上，
// 边界写法一错就跳段，所以这三枚比任何中间色都严）。
func TestHueSaturationHueRotationOnPureColors(t *testing.T) {
	red := [3]float32{1, 0, 0}
	if got := HueSaturation(red, 120.0, 0, 0, false); !near(got[0], 0, 1e-6) || !near(got[1], 1, 1e-6) || !near(got[2], 0, 1e-6) {
		t.Errorf("纯红 +120° 应当是纯绿，得到 %v", got)
	}
	if got := HueSaturation(red, -120.0, 0, 0, false); !near(got[0], 0, 1e-6) || !near(got[1], 0, 1e-6) || !near(got[2], 1, 1e-6) {
		t.Errorf("纯红 −120° 应当是纯蓝，得到 %v", got)
	}
	// 三次 120° 回原色（色相取圈的性质：旋转累积走 rem_euclid(1)，不该漂出 0..1）。
	cur := red
	for i := 0; i < 3; i++ {
		cur = HueSaturation(cur, 120.0, 0, 0, false)
	}
	if !near(cur[0], 1, 1e-5) || !near(cur[1], 0, 1e-5) || !near(cur[2], 0, 1e-5) {
		t.Errorf("三次 +120° 之后应当回到纯红，得到 %v", cur)
	}
	// 转色相不动彩度与明度：拿一个中间色，转 37° 后 HSL 的 s、l 逐位不变（只有 h 变）。
	mid := [3]float32{0.42, 0.30, 0.18}
	_, s0, l0 := rgbToHsl(mid)
	rot := HueSaturation(mid, 37.0, 0, 0, false)
	_, s1, l1 := rgbToHsl(rot)
	if !near(s0, s1, 1e-5) || !near(l0, l1, 1e-5) {
		t.Errorf("旋转色相改了彩度/明度：%v,%v → %v,%v", s0, l0, s1, l1)
	}
	if d := absF32(hueDeg(rot) - (hueDeg(mid) + 37.0)); d > 1e-3 {
		t.Errorf("色相没转满 37°：差 %v", d)
	}
}

// TestHueSaturationSaturationScaling 饱和度滑块的三条支：提升除 (1−s)、压低乘 (1+s)、+100% 吃满地板。
// 判据类别：A（源 adjust.rs:446-448 的注：「+50 % doubles it（Photoshop 27.11 实测）」）
// + B（1/512 那个分母地板让 +100% 不除零，而是把「有任何饱和度」的颜色推成纯色）。
//
// 夹具 (0.42,0.30,0.18) 是手挑的：max−min=0.24、max+min=0.6 ⇒ HSL 的 s 恰为 0.4、l 恰为 0.3，
// 于是 +50% → 0.8、−50% → 0.2 都是十进制闭式，不需要跑代码反推。
func TestHueSaturationSaturationScaling(t *testing.T) {
	c := [3]float32{0.42, 0.30, 0.18}
	_, s0, l0 := rgbToHsl(c)
	if !near(s0, 0.4, 1e-6) || !near(l0, 0.3, 1e-6) {
		t.Fatalf("夹具的 HSL 饱和度/明度应当是 0.4/0.3，得到 %v/%v", s0, l0)
	}
	_, sUp, _ := rgbToHsl(HueSaturation(c, 0, 0.5, 0, false))
	if !near(sUp, 0.8, 1e-5) {
		t.Errorf("+50%% 应当把饱和度翻倍成 0.8，得到 %v", sUp)
	}
	_, sDown, _ := rgbToHsl(HueSaturation(c, 0, -0.5, 0, false))
	if !near(sDown, 0.2, 1e-5) {
		t.Errorf("−50%% 应当把饱和度减半成 0.2，得到 %v", sDown)
	}
	// +100%：分母 (1−1) 夹成 1/512 ⇒ 0.4·512=204.8，再夹 0..1 ⇒ 纯色。
	_, sMax, _ := rgbToHsl(HueSaturation(c, 0, 1.0, 0, false))
	if !near(sMax, 1.0, 1e-5) {
		t.Errorf("+100%% 应当把有饱和的颜色推成纯色，得到 %v", sMax)
	}
	// 纯灰（s=0）在 +100% 下仍是纯灰：0·512 还是 0，地板不会把灰刷成色。
	grey := [3]float32{0.3, 0.3, 0.3}
	if got := HueSaturation(grey, 0, 1.0, 0, false); !near(got[0], 0.3, 1e-6) || !near(got[1], 0.3, 1e-6) || !near(got[2], 0.3, 1e-6) {
		t.Errorf("灰色不该被饱和度滑块带出颜色，得到 %v", got)
	}
	// −100% 把饱和度乘 (1−1)=0 ⇒ 纯灰，且与「+100% 之后再来一次 −100%」同值（两支都到底）。
	if got := HueSaturation(c, 0, -1.0, 0, false); !near(got[0], got[1], 1e-6) || !near(got[1], got[2], 1e-6) {
		t.Errorf("−100%% 应当去成纯灰，得到 %v", got)
	}
}

// TestHueSaturationColorizeSetsInsteadOfShifting 着色：色相与饱和度是「设定」，只有亮度仍叠加。
// 判据类别：A（源 adjust.rs:433-436 的注：黑 + 亮度 30 得到明度 30 的**彩色**而不是灰，
// Photoshop 27.11 实测）+ B（输出只读 (hue, |s|, lighten(l)) ⇒ 同明度的两个输入必须给同一个输出）。
func TestHueSaturationColorizeSetsInsteadOfShifting(t *testing.T) {
	// 黑 + L30/S50/H0：rgbToHsl 的 l=0 ⇒ lighten 给 0.3；hslToRgb(0, 0.5, 0.3) 的 q=0.45、p=0.15，
	// 三通道落 (q, p, p) = (0.45, 0.15, 0.15) ⇒ 8 位 (115, 38, 38)，正是源注的那一枚。
	got := HueSaturation([3]float32{0, 0, 0}, 0, 0.5, 0.3, true)
	if !near(got[0], l8(115), 1.0/255.0) || !near(got[1], l8(38), 1.0/255.0) || !near(got[2], l8(38), 1.0/255.0) {
		t.Errorf("着色后的黑应当是明度 30 的红 (115,38,38)，得到 %v", [3]float32{got[0] * 255, got[1] * 255, got[2] * 255})
	}
	// 同明度的两枚（红相与蓝相，l 都是 0.3）⇒ 着色输出逐位相同；非着色时必须不同。
	a := [3]float32{0.42, 0.30, 0.18}
	b := [3]float32{0.18, 0.30, 0.42}
	ca, cb := HueSaturation(a, 200, 0.5, 0, true), HueSaturation(b, 200, 0.5, 0, true)
	if !near(ca[0], cb[0], 1e-6) || !near(ca[1], cb[1], 1e-6) || !near(ca[2], cb[2], 1e-6) {
		t.Errorf("着色只看色相/饱和度/明度，同明度输入必须同输出：%v vs %v", ca, cb)
	}
	na, nb := HueSaturation(a, 200, 0.5, 0, false), HueSaturation(b, 200, 0.5, 0, false)
	if near(na[0], nb[0], 1e-3) && near(na[2], nb[2], 1e-3) {
		t.Errorf("非着色时两枚输入塌成同一个颜色，说明色相被当成了设定值")
	}
	// 色相取 360 的模：−90 与 270 同值（源里那条 rem_euclid(360) 在着色支上）。
	h1 := HueSaturation(a, -90, 0.5, 0, true)
	h2 := HueSaturation(a, 270, 0.5, 0, true)
	for i := 0; i < 3; i++ {
		if !near(h1[i], h2[i], 1e-6) {
			t.Errorf("着色的色相没有取圈：%v vs %v", h1, h2)
		}
	}
	// 饱和度取绝对值（s.abs().min(1)）：−50 与 +50 在着色下逐位相同。
	s1 := HueSaturation(a, 200, -0.5, 0, true)
	s2 := HueSaturation(a, 200, 0.5, 0, true)
	if s1 != s2 {
		t.Errorf("着色的饱和度不该带符号：%v vs %v", s1, s2)
	}
}

// TestRangeLightnessMovesTowardOwnExtreme 范围亮度推向「这个像素自己的最亮/最暗通道」，不是白或黑。
// 判据类别：A（源 adjust.rs:452-460 的注：Blues −50 把 (102,128,204) 变成 (102,115,153)，
// Photoshop 27.11 实测；Blues +50 把 (0,29,115) 变成 (57,71,115)，蓝通道纹丝不动）。
func TestRangeLightnessMovesTowardOwnExtreme(t *testing.T) {
	// l=−0.5：min=102/255=0.4 是不动的那条，另两条走中点。
	// G: 0.50196 + (0.4−0.50196)·0.5 = 0.45098 → 115；B: 0.8 + (0.4−0.8)·0.5 = 0.6 → 153。
	rgb := [3]float32{l8(102), l8(128), l8(204)}
	got := RangeLightness(rgb, -0.5)
	for i, want := range [3]float32{l8(102), l8(115), l8(153)} {
		if d := absF32(got[i]*255.0 - want*255.0); d > 1.0 {
			t.Errorf("Blues −50 的第 %d 通道离锚点差 %v 档（得到 %v）", i, d, got[i]*255.0)
		}
	}
	// l=+0.5 的 (0,29,115)：max=115 不动，另两条取中点 ⇒ (57.5, 72, 115)。
	// 源注给的 (57,71,115) 是 Photoshop 自己那套范围权重下的末位（本端口的梯形给 0.996 而不是 1），
	// 承重的是「最亮通道纹丝不动」这一条，所以它单独断言，容差一档。
	rgb2 := [3]float32{0, l8(29), l8(115)}
	up := RangeLightness(rgb2, 0.5)
	if !near(up[2], l8(115), 1e-6) {
		t.Errorf("提亮时最亮通道必须不动：得到 %v", up[2]*255.0)
	}
	// 推向白会得到 0.45098 + 0.54902·0.5 = 0.72549 → 185 档，这一条把它和「推向自身 max」分开。
	if near(up[2], 185.0/255.0, 1.0/255.0) {
		t.Errorf("范围亮度变成了推向白，源的形状被改掉")
	}
	if !near(up[0], 57.5/255.0, 1.0/255.0) || !near(up[1], 72.0/255.0, 1.0/255.0) {
		t.Errorf("提亮应当逐通道走中点，得到 %v", [3]float32{up[0] * 255, up[1] * 255, up[2] * 255})
	}
	// 夹到 ±1：l=2 与 l=1 同值，且结果是「全部等于 max」/「全部等于 min」。
	maxAll := RangeLightness(rgb2, 1.0)
	if !near(maxAll[0], l8(115), 1e-6) || !near(maxAll[1], l8(115), 1e-6) || !near(maxAll[2], l8(115), 1e-6) {
		t.Errorf("l=1 应当把整色推成它的 max 通道，得到 %v", maxAll)
	}
	if RangeLightness(rgb2, 2.0) != maxAll {
		t.Errorf("l 没夹在 ±1：2 与 1 给不同结果")
	}
	minAll := RangeLightness(rgb, -1.0)
	for i := 0; i < 3; i++ {
		if !near(minAll[i], l8(102), 1e-6) {
			t.Errorf("l=−1 应当把整色推成 min 通道：%v", minAll)
			break
		}
	}
	// 灰像素（max==min）任何范围亮度都不动：推向自己等于不推。
	g := RangeLightness([3]float32{0.4, 0.4, 0.4}, 0.7)
	if g != [3]float32{0.4, 0.4, 0.4} {
		t.Errorf("灰不该被范围亮度改动：%v", g)
	}
}

// TestHueSatRangeWeightTrapezoidAndWrap 六族范围的梯形权重，以及跨 0/360 的取圈度量。
// 判据类别：B（源 doc/adjust.rs:142-168：a→b 淡入、b→c 满、c→d 淡出，整段从 a 出发取 rem_euclid(360)）。
func TestHueSatRangeWeightTrapezoidAndWrap(t *testing.T) {
	red := NeutralHueRange(0) // 出厂红色族：bounds −45,−15,15,45
	cases := []struct {
		deg  float32
		want float32
	}{
		{-45, 0}, {-30, 0.5}, {-15, 1}, {0, 1}, {15, 1}, {30, 0.5}, {45, 0}, {90, 0},
	}
	for _, c := range cases {
		if got := red.Weight(c.deg); !near(got, c.want, 1e-6) {
			t.Errorf("红色族在 %v° 的权重应当是 %v，得到 %v", c.deg, c.want, got)
		}
	}
	// 跨 0/360：330° 与 −30° 是同一个方向，必须同权重（这就是「整段从 a 出发取模」的用处）。
	if !near(red.Weight(330.0), 0.5, 1e-6) || !near(red.Weight(330.0), red.Weight(-30.0), 1e-9) {
		t.Errorf("红色族跨 0/360 的度量不一致：%v vs %v", red.Weight(330.0), red.Weight(-30.0))
	}
	// 退化一：b==a ⇒ 淡入段没有宽度，起点直接满（源里那条显式 `if <= 0 {1.0}`）。
	flat := HueSatRange{Bounds: [4]float32{0, 0, 90, 90}}
	if !near(flat.Weight(0), 1, 1e-6) || !near(flat.Weight(45), 1, 1e-6) || !near(flat.Weight(90), 1, 1e-6) {
		t.Errorf("b==a/d==c 的退化族应当整段满：%v %v %v", flat.Weight(0), flat.Weight(45), flat.Weight(90))
	}
	// 退化二：四枚全等 ⇒ 只有那一个方向满，其余为 0（不是「整段满」，别把它当同一条）。
	pin := HueSatRange{Bounds: [4]float32{10, 10, 10, 10}}
	if !near(pin.Weight(10.0), 1, 1e-6) || !near(pin.Weight(11.0), 0, 1e-6) {
		t.Errorf("点状范围应当只在那一点满：%v %v", pin.Weight(10), pin.Weight(11))
	}
	// 非有限的色相按 0 处理（rel 的 is_finite 守卫），权重要是 0 而不是 NaN：
	// 一个 NaN 像点不许把整族带跑。
	if w := red.Weight(float32(math.NaN())); math.IsNaN(float64(w)) || w != 0 {
		t.Errorf("NaN 色相应当拿到 0 权重，得到 %v", w)
	}
	// 反向范围（c<a 之类）不会让 rel 变负：rel 全部取模后再逐枚 max，所以表仍是递增的。
	rev := HueSatRange{Bounds: [4]float32{0, 300, 60, 120}}
	for _, deg := range []float32{0, 100, 200, 300} {
		if w := rev.Weight(deg); math.IsNaN(float64(w)) || w < 0 || w > 1 {
			t.Errorf("乱序范围在 %v° 给出越界权重 %v", deg, w)
		}
	}
}

// TestCanonicalHueBoundsNormalisesWraps 四枚滑块的标准形：同一条红色范围无论从 −45 还是 315 起写都归到 −45..45。
// 判据类别：B（源 doc/adjust.rs:131-136 的规范式定义，含「非有限整组退回出厂红」那条兜底）。
func TestCanonicalHueBoundsNormalisesWraps(t *testing.T) {
	want := [4]float32{-45, -15, 15, 45}
	if got := CanonicalHueBounds([4]float32{315, 345, 15, 45}); got != want {
		t.Errorf("跨 360 的红色范围没归标准形：%v（期望 %v）", got, want)
	}
	// 已经是标准形时是不动点（规范化的幂等性）。
	if got := CanonicalHueBounds(want); got != want {
		t.Errorf("标准形不是不动点：%v", got)
	}
	// 出厂六族逐族规范化后仍是自己（中心 60i，两侧各 45）。
	for i := 0; i < 6; i++ {
		r := NeutralHueRange(i)
		if got := CanonicalHueBounds(r.Bounds); got != r.Bounds {
			t.Errorf("第 %d 族出厂范围被改写了：%v vs %v", i, got, r.Bounds)
		}
	}
	// 越出一圈的部分被夹住，且中心落回 −30..330：拿一组乱序的滑块当输入。
	got := CanonicalHueBounds([4]float32{0, 350, 10, 20})
	for k := 1; k < 4; k++ {
		if got[k] < got[k-1] {
			t.Errorf("标准形不递增：%v", got)
		}
	}
	if got[3]-got[0] > 359.0 {
		t.Errorf("标准形跨出一圈以上：%v", got)
	}
	if c := (got[1] + got[2]) / 2.0; c < -30.0 || c > 330.0 {
		t.Errorf("标准形的中心越出 −30..330：%v（%v）", c, got)
	}
	// 权重只依赖相对位置：规范化前后同权重（这是「规范化不改行为」的硬判据）。
	raw := HueSatRange{Bounds: [4]float32{315, 345, 15, 45}}
	can := raw
	can.Bounds = CanonicalHueBounds(raw.Bounds)
	for _, deg := range []float32{-30, 0, 30, 330} {
		if !near(raw.Weight(deg), can.Weight(deg), 1e-6) {
			t.Errorf("规范化改了权重，deg=%v：%v vs %v", deg, raw.Weight(deg), can.Weight(deg))
		}
	}
	// 任一滑块非有限 ⇒ 整组退回出厂红色范围（源定死的兜底，不是本端口的发明）。
	if got := CanonicalHueBounds([4]float32{0, float32(math.NaN()), 90, 120}); got != want {
		t.Errorf("NaN 滑块没有退回出厂红：%v", got)
	}
}

// TestHueRangeTablesAreAdditiveAndNeutral 六族烘表：重叠相加而不是覆盖，出厂状态三张表全 0。
// 判据类别：B（源 adjust.rs:416-428 的 acc[..] += w * ..）。
// 相加是「同时编辑红族与蓝族」时唯一正确的合成方式；写成覆盖会让两族交界的权重取决于循环顺序。
func TestHueRangeTablesAreAdditiveAndNeutral(t *testing.T) {
	zero := DefaultHueRanges()
	if HueSaturationHasRangeEdits(&zero) {
		t.Errorf("出厂六族被判定为有编辑")
	}
	for _, tab := range hueRangeTables(&zero) {
		for k := 0; k < LUT_SIZE; k++ {
			if tab[k] != 0 {
				t.Fatalf("出厂状态的表应当全 0，第 %d 格 %v", k, tab[k])
			}
		}
	}
	// 只编辑一族，取该族中心方向的格点：权重 1 ⇒ 表值就是编辑量本身。
	one := DefaultHueRanges()
	one[2].Hue, one[2].Saturation, one[2].Lightness = 12, 34, 56 // 绿族（中心 120°）
	tables := hueRangeTables(&one)
	k := int(float32(120) / 360.0 * float32(LUT_SIZE-1))
	if !near(lut(tables[0], gridF(k)), 12.0, 1e-3) {
		t.Errorf("色相表在族中心应当等于该族的偏移角，得到 %v", lut(tables[0], gridF(k)))
	}
	if !near(lut(tables[1], gridF(k)), 0.34, 1e-3) {
		t.Errorf("饱和度表在族中心应当等于百分数/100，得到 %v", lut(tables[1], gridF(k)))
	}
	if !near(lut(tables[2], gridF(k)), 0.56, 1e-3) {
		t.Errorf("亮度表在族中心应当等于百分数/100，得到 %v", lut(tables[2], gridF(k)))
	}
	// 两族同编辑：在 120° 方向上「红族的淡出尾巴 + 绿族的满值」等于各自单独烘表的和。
	two := DefaultHueRanges()
	two[2].Hue = 12
	red := DefaultHueRanges()
	red[0].Hue = 40
	both := DefaultHueRanges()
	both[0].Hue, both[2].Hue = 40, 12
	tt, tr, tb := hueRangeTables(&two), hueRangeTables(&red), hueRangeTables(&both)
	for _, kk := range []int{0, 200, 1024, 2048, 3000, LUT_SIZE - 1} {
		if !near(tb[0][kk], tt[0][kk]+tr[0][kk], 1e-5) {
			t.Errorf("第 %d 格不是相加合成：%v vs %v", kk, tb[0][kk], tt[0][kk]+tr[0][kk])
		}
	}
}

// gridF 建表取样点的横坐标（与 hueRangeTables 内部那条 k/(LUT_SIZE-1) 同式）。
func gridF(k int) float32 { return float32(k) / float32(LUT_SIZE-1) }

// TestHueSaturationRangeChromaFade 范围编辑的权重再乘彩度衰减 ((max−min)·4 夹 1)：灰拿不到任何偏移。
// 判据类别：A（源 adjust.rs:163 的注「灰色没有色相」）+ B（那个 ×4 意味着彩度 0.25 就吃满，
// 是实测值而不是标准 HSV，所以两枚只差彩度的像点必须给出 0.4 与 1.0 两档权重）。
//
// 夹具都挑在红族中心（色相 0°，权重 1），只改彩度：
//
//	A=(0.5,0.25,0.25) ⇒ max−min=0.25 ⇒ 衰减 1 ⇒ 色相转满 60°；
//	B=(0.5,0.4,0.4)    ⇒ max−min=0.10 ⇒ 衰减 0.4 ⇒ 色相只转 24°；
//	C=(0.4,0.4,0.4)    ⇒ 纯灰 ⇒ 衰减 0 ⇒ 一点不动。
func TestHueSaturationRangeChromaFade(t *testing.T) {
	ranges := DefaultHueRanges()
	ranges[0].Hue = 60
	adj := &Adjustment{Kind: AdjustHueSaturation}
	adj.HueSat.Ranges = ranges

	a := onePx([3]float32{0.5, 0.25, 0.25})
	b := onePx([3]float32{0.5, 0.4, 0.4})
	c := onePx([3]float32{0.4, 0.4, 0.4})
	for _, s := range []*Surface{a, b, c} {
		Adjust(s, adj, ToneSrgb8())
	}
	ha := hueDeg([3]float32{a.Pix[0], a.Pix[1], a.Pix[2]})
	hb := hueDeg([3]float32{b.Pix[0], b.Pix[1], b.Pix[2]})
	if d := absF32(ha - 60.0); d > 0.5 {
		t.Errorf("彩度吃满的像点应当转满 60°，得到 %v", ha)
	}
	if d := absF32(hb - 24.0); d > 0.5 {
		t.Errorf("彩度 0.10 的像点应当只转 24°（衰减 0.4），得到 %v", hb)
	}
	if c.Pix[0] != 0.4 || c.Pix[1] != 0.4 || c.Pix[2] != 0.4 {
		t.Errorf("灰色拿到了范围色相偏移：%v", c.Pix[:3])
	}
	// 彩度衰减把主编辑也带上？不：主编辑在 HueSaturation 里无条件作用，灰色仍会被主亮度改动。
	// 这一条钉住「衰减只裹范围表，不裹主滑块」的接线。
	master := &Adjustment{Kind: AdjustHueSaturation}
	master.HueSat.Lightness = 50
	master.HueSat.Ranges = ranges
	g := onePx([3]float32{0.4, 0.4, 0.4})
	Adjust(g, master, ToneSrgb8())
	// lighten(0.4) 在 l=0.5 下是 0.4 + 0.6·0.5 = 0.7；范围亮度对灰是 0（衰减为 0）。
	if !near(g.Pix[0], 0.7, 1e-5) {
		t.Errorf("主亮度被彩度衰减误伤，灰应当到 0.7，得到 %v", g.Pix[0])
	}
}

// TestHueSaturationColorizeIgnoresRangeTables 着色模式下三张范围表整个不建。
// 判据类别：B（源 adjust.rs:157 那条 `!colorize && ranges.iter().any(..)`）。
// 行为判据：带范围编辑的着色与不带范围编辑的着色必须逐位相同——表建了就会把色相与饱和度带跑。
func TestHueSaturationColorizeIgnoresRangeTables(t *testing.T) {
	withRanges := &Adjustment{Kind: AdjustHueSaturation}
	withRanges.HueSat.Colorize = true
	withRanges.HueSat.Hue = 200
	withRanges.HueSat.Saturation = 50
	withRanges.HueSat.Ranges = editedHueRanges()
	withRanges.HueSat.Ranges[0].Hue = 90
	withRanges.HueSat.Ranges[0].Saturation = -80
	withRanges.HueSat.Ranges[0].Lightness = 70

	plain := &Adjustment{Kind: AdjustHueSaturation}
	plain.HueSat.Colorize = true
	plain.HueSat.Hue = 200
	plain.HueSat.Saturation = 50

	for _, c := range [][3]float32{{0.5, 0.25, 0.25}, {0.2, 0.7, 0.4}, {0.9, 0.9, 0.1}} {
		a, b := onePx(c), onePx(c)
		Adjust(a, withRanges, ToneSrgb8())
		Adjust(b, plain, ToneSrgb8())
		if a.Pix[0] != b.Pix[0] || a.Pix[1] != b.Pix[1] || a.Pix[2] != b.Pix[2] {
			t.Errorf("着色模式下范围表仍在生效：%v vs %v", a.Pix[:3], b.Pix[:3])
		}
	}
}

// TestVibranceSaturationGreyWeights 自然饱和度的「饱和度」那枚滑块去饱和时靠的灰是 0.288/0.712/0。
// 判据类别：A（源 adjust.rs:695-702 的 VIBRANCE_GREY=[0.288,0.712]，在 7400 色色卡上跨三种文档实测，
// 蓝通道在三份档里都没有权重）。
//
// 取 TransferGamma(1)（恒等曲线）与 hi=1，让线性光就是输入本身，三条纯色的结果分别等于三个权重：
// 纯红 → 0.288、纯绿 → 0.712、纯蓝 → 0。这一组是逐位判据，容差 0。
func TestVibranceSaturationGreyWeights(t *testing.T) {
	ident := TransferGamma(1)
	cases := []struct {
		in   [3]float32
		want float32
	}{
		{[3]float32{1, 0, 0}, VibranceGreyR},
		{[3]float32{0, 1, 0}, VibranceGreyG},
		{[3]float32{0, 0, 1}, 0},
	}
	for _, c := range cases {
		got := VibrancePx(c.in, 0, -1.0, ident, 1)
		for i := 0; i < 3; i++ {
			if got[i] != c.want {
				t.Errorf("输入 %v 在饱和度 −100%% 下应当整色等于灰 %v，第 %d 通道得 %v", c.in, c.want, i, got[i])
			}
		}
	}
	// 混合色：g = 0.288·0.8 + 0.712·0.5 = 0.5864，+50% 把每条通道从那个灰推开 1.5 倍。
	got := VibrancePx([3]float32{0.8, 0.5, 0.2}, 0, 0.5, ident, 1)
	want := [3]float32{0.9068, 0.4568, 0.0068}
	for i := 0; i < 3; i++ {
		if !near(got[i], want[i], 1e-4) {
			t.Errorf("饱和度 +50%% 的第 %d 通道应当是 %v，得到 %v", i, want[i], got[i])
		}
	}
}

// TestVibrancePreservesHueAndGreys vibrance 是 HSV 空间的改动且保住色相：通道差按同一个 k 缩放。
// 判据类别：B（源 adjust.rs:707-736 的末尾 c.map(|x| m2 + (x−mn)·k)，「色相不动」就长在这一句上）。
func TestVibrancePreservesHueAndGreys(t *testing.T) {
	ident := TransferGamma(1)
	c := [3]float32{0.8, 0.4, 0.4}
	got := VibrancePx(c, 0.5, 0, ident, 1)
	// 两枚低通道本来就相等（mn=0.4），乘同一个 k 之后仍相等——色相为 0 的颜色不会转出颜色。
	if !near(got[1], got[2], 1e-6) {
		t.Errorf("vibrance 把纯色带歪了：%v vs %v", got[1], got[2])
	}
	// 通道差的比例逐通道一致（同一个 k）。
	k01 := (got[0] - got[1]) / (c[0] - c[1])
	k02 := (got[0] - got[2]) / (c[0] - c[2])
	if !near(k01, k02, 1e-5) {
		t.Errorf("通道差没有按同一个比例缩放：%v vs %v", k01, k02)
	}
	// 手算的闭式值（v=−0.5，同一枚夹具）：t=0.5、shape=0.07 ⇒ v2=0.765、t2=0.30078125、
	// m2=0.53490234375、k=(0.765−m2)/0.4 ⇒ 输出 (0.765, 0.5349023, 0.5349023)。
	neg := VibrancePx(c, -0.5, 0, ident, 1)
	if !near(neg[0], 0.765, 1e-5) || !near(neg[1], 0.53490234375, 1e-5) || !near(neg[2], 0.53490234375, 1e-5) {
		t.Errorf("负滑块的闭式对不上，得到 %v", neg)
	}
	// 纯灰与纯黑不进公式（源里那条彩度门槛 mx−min<=1e-9 与 max<=0）：
	// 走公式会除以 mx−min，那样出来的是 NaN 或 0，而不是「原样」。
	if g := VibrancePx([3]float32{0.4, 0.4, 0.4}, 0.9, 0, ident, 1); g != [3]float32{0.4, 0.4, 0.4} {
		t.Errorf("灰色被 vibrance 改动了：%v", g)
	}
	if b := VibrancePx([3]float32{0, 0, 0}, 0.9, 0.9, ident, 1); b != [3]float32{0, 0, 0} {
		t.Errorf("纯黑被改动：%v", b)
	}
	// 两枚滑块都为 0 时逐位原样返回（恒等曲线下的 round trip 不进 pow，不该有任何末位差）。
	if z := VibrancePx(c, 0, 0, ident, 1); z != c {
		t.Errorf("零编辑应当逐位透传，得到 %v", z)
	}
}

// TestVibranceSkinDamping 正 vibrance 对肤色（HSV 0–30°）打折：同样的彩度只涨得更少。
// 判据类别：A（源 adjust.rs:738-748 的淡入淡出，30–45° 线性淡出、300° 起再淡入）
// + B（a = v·(1−w) + 0.64·v^1.6·w，v∈(0,1) 时 0.64·v^1.6 < v，所以 w=1 那一支的 boost 必小）。
func TestVibranceSkinDamping(t *testing.T) {
	// 权重表本身：两端点与四段的形状，逐位判（只有乘除，没有超越函数）。
	for _, c := range []struct {
		h    float32
		want float32
	}{{0, 1}, {30, 1}, {37.5, 0.5}, {45, 0}, {120, 0}, {300, 0}, {330, 0.5}, {360, 1}} {
		if got := vibranceSkin(c.h); !near(got, c.want, 1e-6) {
			t.Errorf("肤色权重在 %v° 应当是 %v，得到 %v", c.h, c.want, got)
		}
	}
	// 两枚 max/min 都相同、只有色相不同的颜色：0° 是肤色，120° 不是。
	ident := TransferGamma(1)
	skin := VibrancePx([3]float32{0.8, 0.4, 0.4}, 0.5, 0, ident, 1)
	green := VibrancePx([3]float32{0.4, 0.8, 0.4}, 0.5, 0, ident, 1)
	if mx := maxF32(skin[0], maxF32(skin[1], skin[2])); !near(mx, maxF32(green[0], maxF32(green[1], green[2])), 1e-5) {
		t.Errorf("两枚的明度 V 应当一致（肤色只折饱和提升）：%v vs %v", mx, green[0])
	}
	cs := maxF32(skin[0], maxF32(skin[1], skin[2])) - minF32(skin[0], minF32(skin[1], skin[2]))
	cg := maxF32(green[0], maxF32(green[1], green[2])) - minF32(green[0], minF32(green[1], green[2]))
	if !(cs < cg) {
		t.Errorf("肤色彩度涨得应当比非肤色少：%v vs %v", cs, cg)
	}
	// 45° 是「不打折」那一支（源用 < 分派）：拿 44° 与 46° 比，前者的提升更小。
	// 夹具按 hsvHue 的分支挑：mx=R、mn=B 时 h=(G−B)/d·60，取 d=0.4、mn=0.4 ⇒
	// G=0.69333 给 44°、G=0.70667 给 46°（两枚的 max/min/彩度门槛完全相同，只差色相）。
	a44 := VibrancePx([3]float32{0.8, 0.69333, 0.4}, 0.5, 0, ident, 1)
	a46 := VibrancePx([3]float32{0.8, 0.70667, 0.4}, 0.5, 0, ident, 1)
	// 先证夹具本身：一枚在淡出段里、另一枚已经出了淡出段，否则这条比较毫无意义。
	if h := hsvHue([3]float32{0.8, 0.69333, 0.4}, 0.8, 0.4); h < 43.0 || h > 45.0 {
		t.Fatalf("44° 夹具落到了 %v°，两枚夹具塌进了同一段肤色权重", h)
	}
	if h := hsvHue([3]float32{0.8, 0.70667, 0.4}, 0.8, 0.4); h < 45.0 || h > 47.0 {
		t.Fatalf("46° 夹具落到了 %v°，两枚夹具塌进了同一段肤色权重", h)
	}
	c44 := maxF32(a44[0], maxF32(a44[1], a44[2])) - minF32(a44[0], minF32(a44[1], a44[2]))
	c46 := maxF32(a46[0], maxF32(a46[1], a46[2])) - minF32(a46[0], minF32(a46[1], a46[2]))
	if !(c44 < c46) {
		t.Errorf("44°（肤色淡出段）的提升应当小于 46°（已不打折）：%v vs %v", c44, c46)
	}
}

// TestVibranceFloatHeaderUpperBound 32 位文档的样点上界是 +∞：超亮通道不被夹回 1。
// 判据类别：A（源 adjust.rs:681-699 的 hi 参数，浮点文档传 f32::INFINITY）
// + B（饱和度那一枚是「从灰推开 (1+s) 倍」，线性光上的超亮样点本来就可以越过 1）。
func TestVibranceFloatHeaderUpperBound(t *testing.T) {
	c := [3]float32{2.0, 1.0, 0.5}
	// g = 0.288·2 + 0.712·1 = 1.288；s=+1 ⇒ 每通道 2·l − g：R=2.712、G=0.712、B=−0.288→夹 0。
	hdr := VibrancePx(c, 0, 1.0, TransferGamma(1), float32(math.Inf(1)))
	if !near(hdr[0], 2.712, 1e-4) || !near(hdr[1], 0.712, 1e-4) || !near(hdr[2], 0, 1e-6) {
		t.Errorf("32 位的自然饱和度应当留住超亮通道，得到 %v", hdr)
	}
	sdr := VibrancePx(c, 0, 1.0, TransferGamma(1), 1)
	if !near(sdr[0], 1.0, 1e-6) {
		t.Errorf("非浮点文档应当把结果夹回 1，得到 %v", sdr[0])
	}
	// 派发层的接线：Bits 32 与 8 在同一个 Adjustment 下必须给出不同的红通道。
	adj := &Adjustment{Kind: AdjustVibrance, Saturation: 100}
	a := onePx(c)
	b := onePx(c)
	Adjust(a, adj, Tone{Transfer: TransferGamma(1), Bits: 32})
	Adjust(b, adj, Tone{Transfer: TransferGamma(1), Bits: 32 - 24})
	if a.Pix[0] == b.Pix[0] {
		t.Errorf("位深没往下传：两版的红通道都是 %v", a.Pix[0])
	}
}

// TestVibranceUsesDocumentCurveNotExposureGamma 自然饱和度解线性光用文档曲线（彩色是 sRGB 分段），
// 与曝光那一族刻意用纯幂 2.2 不同。判据类别：A（源 adjust.rs:681-699 用的是 Transfer::default_for_document）。
func TestVibranceUsesDocumentCurveNotExposureGamma(t *testing.T) {
	c := [3]float32{0.5, 0.3, 0.1}
	viaSrgb := VibrancePx(c, 0.5, 0, TransferSrgb, 1)
	viaPow := VibrancePx(c, 0.5, 0, TransferGamma(ExposureRgbGamma), 1)
	if viaSrgb == viaPow {
		t.Errorf("自然饱和度的解线性光被换成了纯幂，两种曲线给出同一个结果：%v", viaSrgb)
	}
	// 灰度文档（点增益 1.732）与彩色文档也必须不同：Transfer 带进来正是为了这个。
	viaGray := VibrancePx(c, 0.5, 0, TransferGamma(DotGainGamma), 1)
	if viaGray == viaSrgb || viaGray == viaPow {
		t.Errorf("点增益曲线与另外两条重合，文档曲线没往下传")
	}
}

// TestLegacyBrightnessContrastPivot 旧版那一根直线绕 128/255 缩放，不是绕 0.5。
// 判据类别：A（源 adjust.rs:1528-1530 的 LEGACY_PIVOT=128/255；arm 在 adjust.rs:241-248）。
//
// 128/255 与 0.5 只差 1/255/2，但放大 k=5 倍后差到看得见：127 档在 128/255 中点下是 123，
// 拿 0.5 当中点会算成 125——这一条就是那枚常数的判据。
func TestLegacyBrightnessContrastPivot(t *testing.T) {
	curve := legacyBrightnessContrast(0, 80)
	if got := curve(l8(128)); !near(got, l8(128), 1e-6) {
		t.Errorf("中点在 128/255：它必须原样不动，得到 %v", got*255)
	}
	if got := roundF32(curve(l8(127)) * 255.0); got != 123 {
		t.Errorf("127 档在 k=5 下应当到 123（绕 0.5 会是 125），得到 %v", got)
	}
	if got := roundF32(curve(l8(129)) * 255.0); got != 133 {
		t.Errorf("129 档在 k=5 下应当到 133，得到 %v", got)
	}
	// 对比度 −100：k=1+c/100=0 ⇒ 整根线塌成中点（这才是「对比度拉到底就是灰片」的形状）。
	flat := legacyBrightnessContrast(0, -100)
	for _, k := range []int{0, 40, 128, 200, 255} {
		if got := roundF32(flat(l8(k)) * 255.0); got != 128 {
			t.Errorf("旧版对比度 −100 应当把 %v 档压到中点 128，得到 %v", k, got)
		}
	}
	// 上界夹 99 而不是 100：c=100 时 1/(1−c/100) 要除零，源把那一边交给下界分支。
	c99 := legacyBrightnessContrast(0, 100)
	if got := c99(l8(200)); math.IsNaN(float64(got)) || got > 1 {
		t.Errorf("c=100 应当被夹到 99 的有限斜率，得到 %v", got)
	}
	// 亮度在 c>=0 那一支是「先加再缩放」（pre=b、post=0），在 c<0 那一支是「后加」（post=b）。
	bp := legacyBrightnessContrast(20, 50)
	// ((128+20−128)/255)·k(=2) + 128/255 = 0.15686·... 手算：v+pre−pivot = 20/255，×2 = 40/255，+128/255 = 168/255。
	if got := roundF32(bp(l8(128)) * 255.0); got != 168 {
		t.Errorf("旧版亮度应当在中点上加 2·20=40 档，得到 %v", got)
	}
	bn := legacyBrightnessContrast(20, -50)
	// k=0.5：(128/255 − 128/255)·0.5 + 128/255 + 20/255 = 148/255。
	if got := roundF32(bn(l8(128)) * 255.0); got != 148 {
		t.Errorf("旧版负对比度下亮度应当后加（148 档），得到 %v", got)
	}
	// 夹断：+255 的亮度在 0 档上也压不出负数，结果落在 0..1。
	if got := legacyBrightnessContrast(255, 90)(0); got < 0 || got > 1 {
		t.Errorf("旧版曲线越出 0..1：%v", got)
	}
}

// TestModernBrightnessContrastPins 现代版两条曲线的钉点与斜率：0/0.5/1 三点不动，端点斜率 1−c/128。
// 判据类别：A（源 adjust.rs:767-794 的式子与 1.375^(b/50)、4.5−0.013b、5−0.072b、c/128 那四个常数）。
func TestModernBrightnessContrastPins(t *testing.T) {
	// 端点：现代亮度把纯黑纯白钉住（s·0+(1−s)·0^P=0；s·1+(1−s)·1=1）。
	for _, b := range []float32{-150, -50, 50, 150} {
		if v := modernBrightness(0, b); v != 0 {
			t.Errorf("b=%v 把纯黑抬起来了：%v", b, v)
		}
		if v := modernBrightness(1, b); !near(v, 1, 1e-6) {
			t.Errorf("b=%v 把纯白压下去了：%v", b, v)
		}
	}
	// 对比度：0、0.5、1 三点被钉住（Hermite 的端点值与中点对称性）。
	for _, c := range []float32{-50, 30, 100} {
		if v := modernContrast(0, c); !near(v, 0, 1e-6) {
			t.Errorf("c=%v 动了纯黑：%v", c, v)
		}
		if v := modernContrast(0.5, c); !near(v, 0.5, 1e-6) {
			t.Errorf("c=%v 动了中点：%v", c, v)
		}
		if v := modernContrast(1, c); !near(v, 1, 1e-6) {
			t.Errorf("c=%v 动了纯白：%v", c, v)
		}
	}
	// 小信号斜率：现代亮度在原点是 1.375^(b/50)（v^P 那项在 P>=2 时可以忽略）。
	e := float32(1e-4)
	if slope := modernBrightness(e, 50) / e; !near(slope, 1.375, 1e-3) {
		t.Errorf("b=50 的原点斜率应当是 1.375，得到 %v", slope)
	}
	if slope := modernBrightness(e, 100) / e; !near(slope, 1.375*1.375, 1e-2) {
		t.Errorf("b=100 的原点斜率应当是 1.375²，得到 %v", slope)
	}
	// 对比度的端点斜率 1−c/128 与中点斜率 1+c/128（half() 的 Hermite 基函数系数就是这两枚）。
	k := float32(64) / 128.0
	if slope := modernContrast(e, 64) / e; !near(slope, 1.0-k, 1e-3) {
		t.Errorf("c=64 的端点斜率应当是 1−64/128=0.5，得到 %v", slope)
	}
	if slope := (modernContrast(0.5+e, 64) - 0.5) / e; !near(slope, 1.0+k, 1e-3) {
		t.Errorf("c=64 的中点斜率应当是 1+64/128=1.5，得到 %v", slope)
	}
	// b=0 与 c=0 必须逐位原样返回（不是「近似」：源那两条短路就是为了不让 powf 的末位动到全图）。
	for _, v := range []float32{0, 0.0137, 0.5, 0.98823, 1} {
		if modernBrightness(v, 0) != v || modernContrast(v, 0) != v {
			t.Errorf("零滑块应当逐位透传，v=%v", v)
		}
	}
	// 镜面对称：c 那一支在 v>0.5 走 1−half((1−v)/0.5)，所以 f(1−v)=1−f(v)。
	for _, v := range []float32{0.05, 0.2, 0.33} {
		a := modernContrast(v, 45)
		b := modernContrast(1.0-v, 45)
		if !near(a, 1.0-b, 1e-6) {
			t.Errorf("对比度曲线不对称：f(%v)=%v 而 f(%v)=%v", v, a, 1.0-v, b)
		}
	}
}

// TestModernBrightnessContrastOrder 现代版的合成顺序是先亮度后对比度（源的嵌套写法）。
// 判据类别：B（源 adjust.rs:112 的 `modern_contrast(modern_brightness(v, b), c)`）。
//
// 顺序反过来会是真的不同：两条曲线都钉住 0/0.5/1，但斜率作用的位置不一样。
// 这里在测试里各算两个顺序的闭式结果，要求「页面拿到的」等于先亮度那一支，
// 并且两支确实不等（否则这条用例没有判别力）。
func TestModernBrightnessContrastOrder(t *testing.T) {
	b, c := float32(60), float32(40)
	v := float32(0.3)
	want := clampF32(modernContrast(modernBrightness(v, b), c), 0, 1)
	other := clampF32(modernBrightness(modernContrast(v, c), b), 0, 1)
	if near(want, other, 1e-4) {
		t.Fatalf("两个顺序在这组滑块下几乎相同，夹具没有判别力")
	}
	got := runOne(&Adjustment{Kind: AdjustBrightnessContrast, Brightness: b, Contrast: c},
		[3]float32{v, v, v}, ToneSrgb8())
	// 8 位档比较：want 折成档，允许一档的末位。
	if d := absF32(float32(got[0])/255.0 - want); d > 1.0/255.0 {
		t.Errorf("先亮度后对比度应当给 %v 档，得到 %v 档", want*255.0, float32(got[0]))
	}
	// 全零滑块整条链是恒等（两条短路 + clamp 都碰不到）。折成 8 位档时 0.3·255=76.5，
	// roundF32 是 half 远离 0 ⇒ 77（这一档也顺手钉住取档的方向）。
	if got := runOne(&Adjustment{Kind: AdjustBrightnessContrast}, [3]float32{v, v, v}, ToneSrgb8()); got != [3]int32{77, 77, 77} {
		t.Errorf("零滑块把 0.3 改动了：%v（0.3·255=76.5→77）", got)
	}
	// 现代版再亮也夹在 0..1（源 adjust.rs:112 末尾那条 clamp）；旧版同样夹，但走的是另一根线。
	hot := runOne(&Adjustment{Kind: AdjustBrightnessContrast, Brightness: 150, Contrast: 100},
		[3]float32{0.9, 0.9, 0.9}, ToneSrgb8())
	if hot != [3]int32{255, 255, 255} {
		t.Errorf("现代版爆亮应当夹到 255，得到 %v", hot)
	}
	// Legacy=true 走的是另一根线：b=60/c=40 时 k=1/(1−0.4)=1.6667，中点 0.5 落在
	// (0.5+60/255−128/255)·1.6667+128/255 = 0.89085 → 227 档（现代版在 0.5 上是钉住不动的 0.5）。
	leg := runOne(&Adjustment{Kind: AdjustBrightnessContrast, Brightness: 60, Contrast: 40, Legacy: true},
		[3]float32{0.5, 0.5, 0.5}, ToneSrgb8())
	if leg[0] < 226 || leg[0] > 228 {
		t.Errorf("旧版在同样滑块下应当把中点亮到 227 档附近，得到 %v", leg[0])
	}
}

// TestAdjustHslFamilyLeavesAlpha 色相/饱和度、自然饱和度、亮度/对比度五支派发都只写三个原色通道。
// 判据类别：B（派发形状：map_rgb 只回前三通道，且每一支都得真的改动颜色，防「接错线的那一族静默透传」）。
func TestAdjustHslFamilyLeavesAlpha(t *testing.T) {
	adjs := []*Adjustment{
		{Kind: AdjustHueSaturation, HueSat: HueSatParams{Hue: 30, Saturation: 20, Lightness: 10, Ranges: editedHueRanges()}},
		{Kind: AdjustHueSaturation, HueSat: HueSatParams{Colorize: true, Hue: 200, Saturation: 50, Lightness: 20}},
		{Kind: AdjustVibrance, Vibrance: 40, Saturation: 25},
		{Kind: AdjustBrightnessContrast, Brightness: 30, Contrast: 20},
		{Kind: AdjustBrightnessContrast, Brightness: 30, Contrast: 20, Legacy: true},
	}
	for i, adj := range adjs {
		s := New(1, 1)
		s.Pix[0], s.Pix[1], s.Pix[2], s.Pix[3] = 0.5, 0.3, 0.2, 0.4
		Adjust(s, adj, ToneSrgb8())
		if s.Pix[3] != 0.4 {
			t.Errorf("第 %d 族动了 alpha：%v", i, s.Pix[3])
		}
		if s.Pix[0] == 0.5 && s.Pix[1] == 0.3 && s.Pix[2] == 0.2 {
			t.Errorf("第 %d 族什么都没做", i)
		}
	}
}
