// fx 精确层的用例：数字直接来自 Photoshop 27.11 的真机测量。
//
// 这些不是「本端口跑出来的输出」，是从 photocraft 的测试模块里逐字抄来的实测表
// （源:crates/compose/src/psblend.rs:322-479）。抄它们是为了让这条移植有外部oracle：
// 只对齐自己的输出，改错了公式照样绿。
package fx

import (
	"math"
	"testing"
)

// px8 一个 8 位颜色升成直通 alpha 的浮点像素（α=1）。
func px8(r, g, b uint8) [4]float32 {
	return [4]float32{float32(r) / 255.0, float32(g) / 255.0, float32(b) / 255.0, 1.0}
}

// near8 判合成结果的某一通道与 Photoshop 显示的 8 位值差多少档。
func near8(v float32, want uint8) float64 { return math.Abs(float64(v)*255.0 - float64(want)) }

// TestSpecialEightFillMatchesPhotoshop 特殊八种在填充度下的真机对照。
//
// 第一组：底色 #c89664（200,150,100），图层 #64b4dc（100,180,220），填充 50%（128/255），
// 不透明度 100%，容差 1.5 档。
// 第二组：底色 (60,120,180)、图层 (210,90,30)，填充 25%（64/255）与 75%（191/255）；
// Hard Mix 在 75% 那格红通道差 3 档——1−f=0.25 把 Photoshop 自己的 8 位舍入放大了，
// 所以那一档容差是 3.5，不是抄错。
// 源:crates/compose/src/psblend.rs:344-420
func TestSpecialEightFillMatchesPhotoshop(t *testing.T) {
	measured := []struct {
		mode Mode
		want [3]uint8
	}{
		{ModeColorBurn, [3]uint8{176, 132, 88}},
		{ModeLinearBurn, [3]uint8{122, 112, 82}},
		{ModeColorDodge, [3]uint8{249, 232, 176}},
		{ModeLinearDodge, [3]uint8{250, 240, 210}},
		{ModeVividLight, [3]uint8{193, 188, 157}},
		{ModeLinearLight, [3]uint8{171, 202, 192}},
		{ModeHardMix, [3]uint8{245, 225, 165}},
		{ModeDifference, [3]uint8{150, 60, 10}},
	}
	b, s := px8(200, 150, 100), px8(100, 180, 220)
	for _, m := range measured {
		got := CompositeFill(m.mode, b, s, 1.0, 128.0/255.0, 1.0)
		for i := 0; i < 3; i++ {
			if d := near8(got[i], m.want[i]); d > 1.5 {
				t.Errorf("%v 填充 50%% 通道 %d：%v（Photoshop 显示 %v，差 %v 档）", m.mode, i, got[i]*255.0, m.want[i], d)
			}
		}
	}

	confirm := []struct {
		mode Mode
		q25  [3]uint8
		q75  [3]uint8
	}{
		{ModeColorBurn, [3]uint8{51, 94, 159}, [3]uint8{30, 0, 33}},
		{ModeLinearBurn, [3]uint8{49, 79, 124}, [3]uint8{26, 0, 11}},
		{ModeColorDodge, [3]uint8{76, 132, 186}, [3]uint8{156, 163, 197}},
		{ModeLinearDodge, [3]uint8{113, 143, 188}, [3]uint8{217, 187, 202}},
		{ModeVividLight, [3]uint8{71, 109, 162}, [3]uint8{117, 81, 80}},
		{ModeLinearLight, [3]uint8{100, 100, 130}, [3]uint8{183, 63, 33}},
		{ModeHardMix, [3]uint8{65, 105, 166}, [3]uint8{102, 0, 47}},
		{ModeDifference, [3]uint8{7, 97, 172}, [3]uint8{97, 53, 158}},
	}
	b2, s2 := px8(60, 120, 180), px8(210, 90, 30)
	for _, c := range confirm {
		tol := 1.5
		if c.mode == ModeHardMix {
			tol = 3.5
		}
		for _, step := range []struct {
			fill float32
			want [3]uint8
		}{{64.0 / 255.0, c.q25}, {191.0 / 255.0, c.q75}} {
			got := CompositeFill(c.mode, b2, s2, 1.0, step.fill, 1.0)
			for i := 0; i < 3; i++ {
				if d := near8(got[i], step.want[i]); d > tol {
					t.Errorf("%v 填充 %v 通道 %d：%v（Photoshop 显示 %v，差 %v 档，容差 %v）",
						c.mode, step.fill, i, got[i]*255.0, step.want[i], d, tol)
				}
			}
		}
	}
}

// TestFillInvariants 填充度的四条结构判据：满填充等于普通合成、零填充等于底色、
// 非特殊模式把 Fill 当覆盖率、叠在透明上时特殊八种的 Fill 也还是覆盖率。
// 源:crates/compose/src/psblend.rs:371-419
func TestFillInvariants(t *testing.T) {
	b, s := px8(200, 150, 100), px8(100, 180, 220)
	for _, m := range LayerModes() {
		if got, want := CompositeFill(m, b, s, 1.0, 1.0, 1.0), Composite(m, b, s, 1.0); got != want {
			t.Errorf("%v 在填充 100%% 时必须等于普通合成：%v vs %v", m, got, want)
		}
		none := CompositeFill(m, b, s, 1.0, 0.0, 1.0)
		for i := 0; i < 3; i++ {
			if math.Abs(float64(none[i]-b[i])) >= 1e-5 {
				t.Errorf("%v 在填充 0%% 时通道 %d 动了底色：%v", m, i, none)
			}
		}
	}
	// 非特殊模式：Fill 与不透明度相乘等价。
	if got, want := CompositeFill(ModeMultiply, b, s, 0.8, 0.5, 1.0), Composite(ModeMultiply, b, s, 0.4); got != want {
		t.Errorf("乘法模式的 Fill 应等于覆盖率：逐像素 %v vs 不透明度折半 %v", got, want)
	}
	// 叠在透明上：线性减淡的 Fill 仍是覆盖率，α 也跟着走。
	r := CompositeFill(ModeLinearDodge, [4]float32{}, s, 1.0, 0.5, 1.0)
	if math.Abs(float64(r[3]-0.5)) >= 1e-6 || math.Abs(float64(r[0]-s[0])) >= 1e-6 {
		t.Errorf("透明底色上线性减淡该保留源色并把 Fill 当覆盖率，实际 %v", r)
	}
}

// TestFillIsSpecialTable 「特殊八种」的名单本身：多一个少一个都会让填充度走错通道，
// 而那条错路在数值上很像「Fill 被忽略了」，所以名单要单独钉住。
// 源:crates/compose/src/psblend.rs:124-140
func TestFillIsSpecialTable(t *testing.T) {
	want := map[Mode]bool{
		ModeColorBurn: true, ModeLinearBurn: true, ModeColorDodge: true, ModeLinearDodge: true,
		ModeVividLight: true, ModeLinearLight: true, ModeHardMix: true, ModeDifference: true,
	}
	n := 0
	for _, m := range LayerModes() {
		if FillIsSpecial(m) != want[m] {
			t.Errorf("%v 的 Fill 归类错了：FillIsSpecial=%v，源名单 %v", m, FillIsSpecial(m), want[m])
		}
		if want[m] {
			n++
		}
	}
	if n != 8 {
		t.Errorf("特殊八种实际点了 %d 个名", n)
	}
}

// TestTextGammaLightensDarkEdges 文字层的覆盖率 gamma：真机数字。
//
// 69% 的蓝（0,51,153）压在灰 129 上，Photoshop 显示 (57,80,146)；
// 直接混编码值给的是红 40，太暗。94% 那格（覆盖率接近实心）给 (13,57,152)，
// 而 v^1.45 的混法在红通道会到 19——所以这是「先解成线性光再取 1/1.45 次幂」而不是幂混合。
// 源:crates/compose/src/psblend.rs:324-340
func TestTextGammaLightensDarkEdges(t *testing.T) {
	grey := [4]float32{129.0 / 255.0, 129.0 / 255.0, 129.0 / 255.0, 1.0}
	got := CompositeGamma(ModeNormal, grey, [4]float32{0.0, 0.2, 0.6, 0.686}, 1.0, TextGamma)
	for i, want := range [3]uint8{57, 80, 146} {
		if near8(got[i], want) >= 1.0 {
			t.Errorf("69%% 覆盖的蓝压灰：通道 %d 得 %v，Photoshop 显示 %v", i, got[i]*255.0, want)
		}
	}
	got = CompositeGamma(ModeNormal, grey, [4]float32{0.0, 0.2, 0.6, 0.937}, 1.0, TextGamma)
	for i, want := range [3]uint8{13, 57, 152} {
		if near8(got[i], want) >= 1.0 {
			t.Errorf("94%% 覆盖的蓝压灰：通道 %d 得 %v，Photoshop 显示 %v", i, got[i]*255.0, want)
		}
	}
	// gamma=1 是「把这个设置关掉」，必须逐位等于普通合成。
	a := CompositeGamma(ModeMultiply, [4]float32{0.2, 0.4, 0.6, 0.7}, [4]float32{0.5, 0.1, 0.9, 0.5}, 0.8, 1.0)
	if b := Composite(ModeMultiply, [4]float32{0.2, 0.4, 0.6, 0.7}, [4]float32{0.5, 0.1, 0.9, 0.5}, 0.8); a != b {
		t.Errorf("gamma=1 没有退回普通合成：%v vs %v", a, b)
	}
}

// TestPsVividLightSourceExtremesWin 鲜艳光：源的极值优先于底色的极值。
// 源:crates/compose/src/psblend.rs:437-444
func TestPsVividLightSourceExtremesWin(t *testing.T) {
	if got := psVividLight(0.0, 1.0); got != 1.0 {
		t.Errorf("黑底下的白源该给 1，实际 %v", got)
	}
	if got := psVividLight(1.0, 0.0); got != 0.0 {
		t.Errorf("白底下的黑源该给 0，实际 %v", got)
	}
	if got := psVividLight(0.5, 0.75); math.Abs(float64(got-1.0)) >= 1e-6 {
		t.Errorf("vivid light(0.5,0.75) 该是 1，实际 %v", got)
	}
	if got := psVividLight(0.5, 0.25); math.Abs(float64(got)) >= 1e-6 {
		t.Errorf("vivid light(0.5,0.25) 该是 0，实际 %v", got)
	}
}

// TestPsHardMixEdges 硬混合的角点对着 Photoshop。
// 源:crates/compose/src/psblend.rs:446-452
func TestPsHardMixEdges(t *testing.T) {
	for _, c := range []struct {
		cb, cs, exp float32
	}{{1, 0, 1}, {0, 1, 0}, {0.6, 0.6, 1}, {0.3, 0.3, 0}} {
		if got := psHardMix(c.cb, c.cs); got != c.exp {
			t.Errorf("hard mix(%v,%v)=%v，想要 %v", c.cb, c.cs, got, c.exp)
		}
	}
}

// TestBurnDodgeNearExtremesCountAsExact 色相加深/减淡把「离极值差一档」当极值处理。
// 这正是 Edge 容差存在的理由：合成中间态本该是 1 的值常落在差一档的位置。
// 源:crates/compose/src/psblend.rs:454-461
func TestBurnDodgeNearExtremesCountAsExact(t *testing.T) {
	if got := psColorBurn(1-1e-6, 0.0); got != 1.0 {
		t.Errorf("贴着白的底色该当成白，实际 %v", got)
	}
	if got := psColorDodge(1e-6, 1.0); got != 0.0 {
		t.Errorf("贴着黑的底色该当成黑，实际 %v", got)
	}
	if got := psColorBurn(0.5, 0.5); math.Abs(float64(got)) >= 1e-6 {
		t.Errorf("color burn(0.5,0.5) 该是 0，实际 %v", got)
	}
	if got := psColorDodge(0.25, 0.5); math.Abs(float64(got-0.5)) >= 1e-6 {
		t.Errorf("color dodge(0.25,0.5) 该是 0.5，实际 %v", got)
	}
}

// TestGenericAndPsAgreeWhereTheyShould 界内值上，参照版与 Photoshop 版在鲜艳光/硬混合上
// 必须给同一个结果——它们只在极值附近的那个容差上分开。这条用例的存在意义是：
// 若哪天两处派发写反了（PSD 走了参照版），界内像素不会红，只有角点红；这条把角点也点名。
// 源:crates/compose/src/psblend.rs:463-479
func TestGenericAndPsAgreeWhereTheyShould(t *testing.T) {
	cases := []struct {
		mode   Mode
		cb, cs float32
	}{
		{ModeHardMix, 0.0, 1.0},
		{ModeHardMix, 1.0, 0.0},
		{ModeHardMix, 0.6, 0.4},
		{ModeHardMix, 0.6, 0.3},
		{ModeVividLight, 1.0, 0.0},
		{ModeVividLight, 0.0, 1.0},
		{ModeVividLight, 0.75, 0.25},
		{ModeVividLight, 0.25, 0.75},
	}
	for _, c := range cases {
		backdrop := [4]float32{c.cb, c.cb, c.cb, 1.0}
		source := [4]float32{c.cs, c.cs, c.cs, 1.0}
		generic := CompositeGamma(c.mode, backdrop, source, 1.0, 1.0)
		photoshop := Composite(c.mode, backdrop, source, 1.0)
		for ch := 0; ch < 4; ch++ {
			if math.Abs(float64(generic[ch]-photoshop[ch])) >= 1e-6 {
				t.Errorf("%v Cb=%v Cs=%v 两版合成不一致：%v vs %v", c.mode, c.cb, c.cs, generic, photoshop)
			}
		}
	}
}

// TestBlendRGBDelegatesForOtherModes 除了那四个被就地换掉的，其余模式必须逐位转给参照实现。
// 源:crates/compose/src/psblend.rs:112-122 的派发形状
func TestBlendRGBDelegatesForOtherModes(t *testing.T) {
	overridden := map[Mode]bool{ModeVividLight: true, ModeHardMix: true, ModeColorBurn: true, ModeColorDodge: true}
	cb, cs := [3]float32{0.2, 0.5, 0.9}, [3]float32{0.7, 0.1, 0.4}
	delegated := 0
	for _, m := range LayerModes() {
		if overridden[m] {
			continue
		}
		if got, want := BlendRGB(m, cb, cs), blendRGBGeneric(m, cb, cs); got != want {
			t.Errorf("%v 没有转给参照实现：%v vs %v", m, got, want)
		}
		delegated++
	}
	if delegated != len(LayerModes())-4 {
		t.Errorf("转发的模式 %d 个，应当是 %d 个（27 减掉就地换掉的 4 个）", delegated, len(LayerModes())-4)
	}
	// 反过来：四个「就地换掉」的模式里，只有色相加深与色相减淡真的会给出不同答案，
	// 而且各只在自己那一侧——Color Burn 的守卫在白的上沿（Cb>=1−Edge 算白），
	// Color Dodge 的守卫在黑的下沿（Cb<=Edge 算黑）。这两条必须钉住，否则
	// 「精确版」被换回参照版时整片像素照旧正常，只有合成链跑出的中间态（本该是极值、
	// 实际差一档）会翻，而那种格子肉眼看不出来。
	for _, probe := range []struct {
		mode Mode
		cb   float32
		cs   float32
	}{
		{ModeColorBurn, 1 - Edge/2, 0.0},
		{ModeColorBurn, 1 - Edge/2, 0.5},
		{ModeColorDodge, Edge / 2, 0.5},
	} {
		cb := [3]float32{probe.cb, probe.cb, probe.cb}
		cs := [3]float32{probe.cs, probe.cs, probe.cs}
		if BlendRGB(probe.mode, cb, cs) == blendRGBGeneric(probe.mode, cb, cs) {
			t.Errorf("%v 的 Photoshop 变体没生效：Cb=%v Cs=%v 两版给同一个值", probe.mode, probe.cb, probe.cs)
		}
	}
	// 鲜艳光与硬混合的两版则是刻意逐位相同：派发那两条臂不是「另一种答案」，
	// 而是把参照实现里的同一组守卫搬进 PSD 侧，好让参照实现哪天改回 W3C 的定义时
	// PSD 不跟着漂。源项目自己就把这条一致性当 golden
	//（generic_vivid_light_and_hard_mix_composites_match_photoshop，psblend.rs:463-479）。
	// 界内 201×201 网格与贴着极值的探针都要一致，才算「两版等价」而不是「两版都没生效」。
	for _, m := range []Mode{ModeVividLight, ModeHardMix} {
		var cbs []float32
		for i := 0; i <= 200; i++ {
			cbs = append(cbs, float32(i)/200.0)
		}
		cbs = append(cbs, Edge/2, 1-Edge/2, 1e-6, 1-1e-6)
		for _, cb := range cbs {
			for _, cs := range cbs {
				a, b := [3]float32{cb, cb, cb}, [3]float32{cs, cs, cs}
				if got, want := BlendRGB(m, a, b), blendRGBGeneric(m, a, b); got != want {
					t.Errorf("%v Cb=%v Cs=%v 两版分开：%v vs %v（这两条臂必须等价）", m, cb, cs, got, want)
				}
			}
		}
	}
}

// TestCompositeFillUsesBlendRGBFill 填充度只改混合、不改 α：
// b 通道必须等于 BlendRGBFill 的直接结果（γ=1、不透明底、满覆盖）。
// 源:crates/compose/src/psblend.rs:164-192
func TestCompositeFillUsesBlendRGBFill(t *testing.T) {
	b, s := px8(200, 150, 100), px8(100, 180, 220)
	f := float32(128.0 / 255.0)
	got := CompositeFill(ModeColorDodge, b, s, 1.0, f, 1.0)
	want := BlendRGBFill(ModeColorDodge, [3]float32{b[0], b[1], b[2]}, [3]float32{s[0], s[1], s[2]}, f)
	for i := 0; i < 3; i++ {
		if math.Abs(float64(got[i]-want[i])) >= 1e-6 {
			t.Errorf("通道 %d：CompositeFill 给 %v，BlendRGBFill 给 %v（不透明满覆盖下两者必须同一条式子）", i, got[i], want[i])
		}
	}
	if got[3] != 1.0 {
		t.Errorf("α 被填充度改写了：%v", got[3])
	}
}
