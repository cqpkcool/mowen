// 调色一族的契约用例：派发形状、文档色调曲线、以及每一族里「抄错就变样」的那几个常数。
//
// 判据来源分三类，每条用例都写清是哪一类：
//   A 实测锚点 —— 源注释里从 Photoshop 真机或 psd-tools 语料量出来的数（例：偏移 0.1738 把 76 抬到 134）；
//   B 定义性质 —— 任何正确实现都必须成立的形状（例：负滑块把 max 映到 v2、min 映到 m2）；
//   C 方言钉 —— 与 Go 默认写法不同、必须照 Rust 语义的那些（饱和转换、NaN 分支、整数格比较）。
// 三类都不使用「本端口自己跑出来的输出」当期望值。
package fx

import (
	"math"
	"testing"
)

// l8 8 位档 → 0..1 的 float32（源里所有真值都按 k/255 给）。
func l8(k int) float32 { return float32(k) / 255.0 }

// cell 取 1×1 纯色表面的一个通道值（折成 8 位档，half 远离 0）。
func cell(s *Surface, c int) int32 { return int32(roundF32(s.Pix[c] * 255.0)) }

// onePx 一张 1×1 的纯色不透明位图，逐族取值用。
func onePx(c [3]float32) *Surface { return solid(1, 1, c) }

// runOne 在 1×1 上跑一次调色，回三个 8 位档。
func runOne(adj *Adjustment, c [3]float32, tone Tone) [3]int32 {
	s := onePx(c)
	Adjust(s, adj, tone)
	return [3]int32{cell(s, 0), cell(s, 1), cell(s, 2)}
}

// TestAdjustSkipsTransparentPixels alpha<=0 的像点整个不进公式，alpha 通道任何族都不动。
// 判据类别：C（源:adjust.rs:643-653 的 map_rgb 与渐变映射的自循环都有这一条 continue）。
func TestAdjustSkipsTransparentPixels(t *testing.T) {
	kinds := []AdjustKind{AdjustInvert, AdjustThreshold, AdjustPosterize, AdjustBrightnessContrast,
		AdjustLevels, AdjustCurves, AdjustHueSaturation, AdjustVibrance, AdjustColorBalance,
		AdjustBlackWhite, AdjustExposure, AdjustGradientMap}
	for _, k := range kinds {
		s := New(2, 1)
		// 第 0 格：全透明；第 1 格：不透明同色。两格颜色相同，所以任何「透明格被改了」都是派发漏了 continue。
		s.Pix[3] = 0.0
		s.Pix[0], s.Pix[1], s.Pix[2] = 0.2, 0.4, 0.6
		s.Pix[4], s.Pix[5], s.Pix[6] = 0.2, 0.4, 0.6
		s.Pix[7] = 1.0
		adj := &Adjustment{Kind: k, ThresholdLevel: 0.4, PosterizeLevels: 3, Brightness: 20, Contrast: 30,
			ExposureStops: 0.5, ExposureOffset: 0.1, ExposureGamma: 1.2, Vibrance: 40, Saturation: 20,
			BWWeights: DefaultBlackWhiteWeights(), HueSat: HueSatParams{Hue: 30, Saturation: 20, Lightness: 10, Ranges: editedHueRanges()},
			// 每一族都要有非出厂的参数，否则下面那条「什么都没做」会误报：
			// 出厂色阶与出厂色彩平衡都是恒等。
			MasterLevels: LevelsChannel{InBlack: 0.1, InWhite: 0.9, Gamma: 1.2, OutBlack: 0, OutWhite: 1},
			BalanceTones: [3][3]float32{{0, 0, 0}, {30, 0, 0}, {0, 0, 0}},
			MasterCurve:  []CurvePoint{{0, 0}, {0.5, 0.8}, {1, 1}},
			GradStops:    []GradientMapStop{{0, [3]float32{0, 0, 0}}, {1, [3]float32{1, 0, 1}}}, GradDither: true}
		Adjust(s, adj, ToneSrgb8())
		if s.Pix[0] != 0.2 || s.Pix[1] != 0.4 || s.Pix[2] != 0.6 {
			t.Errorf("%s 改了 alpha=0 的像点：%v", k.Name(), s.Pix[:4])
		}
		if s.Pix[3] != 0.0 || s.Pix[7] != 1.0 {
			t.Errorf("%s 动了 alpha：%v", k.Name(), s.Pix[3:8:8])
		}
		if s.Pix[4] == 0.2 && s.Pix[5] == 0.4 && s.Pix[6] == 0.6 {
			t.Errorf("%s 对不透明像点什么都没做", k.Name())
		}
	}
}

// TestAdjustKindNamesRoundTrip 种类清单的形状：12 条、可反查、越界不 panic。
// 判据类别：B。工具层的参数取值域就是从这一条读出来的，改名要同步工具文档。
func TestAdjustKindNamesRoundTrip(t *testing.T) {
	names := AdjustKindNames()
	if len(names) != 12 {
		t.Fatalf("调色种类应有 12 条，得到 %d：%v", len(names), names)
	}
	for i, n := range names {
		k := AdjustKind(i)
		if k.Name() != n {
			t.Errorf("第 %d 条 Name()=%q 与清单 %q 不符", i, k.Name(), n)
		}
		back, ok := AdjustKindByName(n)
		if !ok || back != k {
			t.Errorf("%q 反查得到 %v(%v)", n, back, ok)
		}
	}
	if _, ok := AdjustKindByName("photo_filter"); ok {
		t.Errorf("照片滤镜在 SKIP 名单里，不该出现在取值域")
	}
	if AdjustKind(99).Name() != "unknown" {
		t.Errorf("越界种类没有回 unknown：%q", AdjustKind(99).Name())
	}
}

// TestTransferForDocumentAndExposure 文档曲线的取值与曝光那一次改写。
// 判据类别：A+C（点增益 gamma 1.732 是语料拟合值、32 位恒等是真机注、
// Srgb→Gamma(2.2) 是 psd-tools adjustment_nested_composition_4 的实测结论）。
func TestTransferForDocumentAndExposure(t *testing.T) {
	if got := ForDocument(false, 32); got != (TransferGamma(1.0)) {
		t.Errorf("32 位文档应当是恒等映射，得到 %+v", got)
	}
	if got := ForDocument(true, 8); got != (TransferGamma(DotGainGamma)) {
		t.Errorf("灰度文档应当走点增益 %v，得到 %+v", DotGainGamma, got)
	}
	if DotGainGamma != 1.732 {
		t.Errorf("点增益常数被改动：%v", DotGainGamma)
	}
	fe := TransferSrgb.ForExposure()
	if fe.UseSrgb || fe.Gamma != ExposureRgbGamma {
		t.Errorf("彩色的曝光曲线应当是纯幂 2.2，得到 %+v", fe)
	}
	g := TransferGamma(DotGainGamma).ForExposure()
	if g.Gamma != DotGainGamma || g.UseSrgb {
		t.Errorf("灰度的曝光曲线不该被改写，得到 %+v", g)
	}
	// 恒等映射这一支：任何值原样进出，负数折 0（源里的 v.max(0.0)）。
	id := TransferGamma(1.0)
	if id.Decode(0.3) != 0.3 || id.Encode(0.7) != 0.7 || id.Decode(-0.2) != 0 {
		t.Errorf("Gamma(1) 不再是恒等：%v %v %v", id.Decode(0.3), id.Encode(0.7), id.Decode(-0.2))
	}
}

// TestExposureOffsetUsesPower22NotSrgbCurve 源注释里唯一的曝光实测锚点。
// 判据类别：A（psd-tools adjustment_nested_composition_4：偏移 0.1738 把 76 抬到 134，不是 136）。
//
// 这一条同时是 ForExposure 那一句的判据：按 sRGB 分段曲线走会得到 136（下面 alt 用第二条路算出来），
// 按纯幂 2.2 走才是 134。两数差 2 档，容差 1 档足以分开。
func TestExposureOffsetUsesPower22NotSrgbCurve(t *testing.T) {
	v := [3]float32{l8(76), l8(76), l8(76)}
	adj := &Adjustment{Kind: AdjustExposure, ExposureStops: 0, ExposureOffset: 0.1738, ExposureGamma: 1.0}
	got := runOne(adj, v, ToneSrgb8())
	for i, g := range got {
		if math.Abs(float64(g)-134.0) > 1.0 {
			t.Errorf("通道 %d 得到 %d，锚点是 134（±1 档）", i, g)
		}
	}
	alt := clampF32(LinearToSrgb(maxF32(SrgbToLinear(v[0])+0.1738, 0)), 0, 1)
	if math.Abs(float64(alt)*255.0-136.0) > 1.0 {
		t.Fatalf("对照组本身没落在 136：%v——这条用例失去区分力", alt)
	}
}

// TestExposureStopsScaleLinearLight 一档 = 线性光翻倍，编码值因此按 2^(1/gamma) 放大。
// 判据类别：B（定义性质，与 gamma 曲线形状无关的比值不变量）。
func TestExposureStopsScaleLinearLight(t *testing.T) {
	tone := Tone{Transfer: TransferGamma(DotGainGamma), Bits: 8}
	lin := func(s *Surface) float32 { return tone.Transfer.Decode(s.Pix[0]) }
	a := onePx([3]float32{l8(120), l8(60), l8(60)})
	b := onePx([3]float32{l8(120), l8(60), l8(60)})
	Adjust(a, &Adjustment{Kind: AdjustExposure, ExposureStops: 0, ExposureGamma: 1}, tone)
	Adjust(b, &Adjustment{Kind: AdjustExposure, ExposureStops: 1, ExposureGamma: 1}, tone)
	ratio := lin(b) / lin(a)
	if math.Abs(float64(ratio)-2.0) > 1e-4 {
		t.Errorf("一档应当把线性光翻倍，比值 %v", ratio)
	}
	// 编码值上的比值应当是 2^(1/1.732)，不是 2。
	enc := float64(b.Pix[0]) / float64(a.Pix[0])
	if math.Abs(enc-math.Pow(2.0, 1.0/1.732)) > 0.01 {
		t.Errorf("编码值比值 %v 对不上 2^(1/1.732)", enc)
	}
}

// TestExposureGammaFloorAndHdrSign 伽马下限 0.01 与浮点文档保负号。
// 判据类别：C（源 adjust.rs:118 的 gamma.max(0.01)；hdr 分支的 signum·|x|^p）。
func TestExposureGammaFloorAndHdrSign(t *testing.T) {
	// 8 位文档：gamma 传 0 会被夹成 0.01，1/g=100 → 中间调塌到黑，且不产生 NaN。
	got := runOne(&Adjustment{Kind: AdjustExposure, ExposureGamma: 0}, [3]float32{0.5, 0.5, 0.5}, ToneSrgb8())
	if got[0] != 0 {
		t.Errorf("gamma 0 应当夹到下限后把中间调压成黑，得到 %d", got[0])
	}
	got2 := runOne(&Adjustment{Kind: AdjustExposure, ExposureGamma: 0.5, ExposureStops: -1}, [3]float32{0.5, 0.5, 0.5}, ToneSrgb8())
	for _, v := range got2 {
		if v < 0 || v > 255 {
			t.Errorf("8 位文档的结果越界：%v", got2)
		}
	}
	// 32 位文档：0 档、负偏移把样点压成负数，源保留负值而不是夹 0。
	// gamma 必须显式给 1.0：留零会走 gamma.max(0.01) 那条下限（上面第一条测的就是它）。
	f := onePx([3]float32{0.1, 0.1, 0.1})
	Adjust(f, &Adjustment{Kind: AdjustExposure, ExposureOffset: -0.5, ExposureGamma: 1.0}, Tone{Transfer: TransferGamma(1), Bits: 32})
	if !(f.Pix[0] < 0) {
		t.Errorf("浮点文档应当留下负的欠曝值，得到 %v", f.Pix[0])
	}
	if math.Abs(float64(f.Pix[0]) - (-0.4)) > 1e-5 {
		t.Errorf("浮点分支的值应当是 0.1−0.5=−0.4，得到 %v", f.Pix[0])
	}
	// 浮点分支 g≠1 时走 signum·|x|^(1/g)：−0.4 开方成 −0.632456，而不是对负数求幂得 NaN。
	f2 := onePx([3]float32{0.1, 0.1, 0.1})
	Adjust(f2, &Adjustment{Kind: AdjustExposure, ExposureOffset: -0.5, ExposureGamma: 2.0}, Tone{Transfer: TransferGamma(1), Bits: 32})
	if math.Abs(float64(f2.Pix[0])-(-0.63245553)) > 1e-5 {
		t.Errorf("浮点分支的带符号幂应当是 −√0.4，得到 %v", f2.Pix[0])
	}
	// 同一组参数走 8 位分支必须夹回 0。
	if runOne(&Adjustment{Kind: AdjustExposure, ExposureOffset: -0.5, ExposureGamma: 1.0}, [3]float32{0.1, 0.1, 0.1}, Tone{Transfer: TransferGamma(1), Bits: 8})[0] != 0 {
		t.Errorf("非浮点文档必须夹 0")
	}
}

// TestThresholdComparesOnEightBitGrid 阈值在 8 位格上比，不在浮点上比。
// 判据类别：C（源 adjust.rs:82-89 的两次 round）。
//
// 取亮度 127.6/255 与分界 0.5：浮点比较是 127.6>=127.5 → 白，
// 整数格比较是 round(127.6)=128 >= round(127.5)=128 → 也是白；
// 真正的分岔在 127.4：浮点 127.4>=127.5 为假 → 黑，整数 round(127.4)=127 >= 128 也为假 → 黑，
// 所以两条在 127.5 这一格附近同判。分开它们的输入是 t 本身：level=127.5/255 时 t=128，
// 亮度 127.6 的像点按浮点会过、按整数格也过；亮度 127.499999 时两者分开（0 档与 128 档）。
// 下面用的是「level 折到整数档、像点亮度折到整数档」的四种组合。
func TestThresholdComparesOnEightBitGrid(t *testing.T) {
	gray := func(v float32) [3]float32 { return [3]float32{v, v, v} }
	// level=0.5 → t=round(127.5)=128（Rust 的 round 是 half 远离 0，不是 half 向上）。
	// 0.4999·255=127.4745 → round=127 < 128 → 黑。
	if got := runOne(&Adjustment{Kind: AdjustThreshold, ThresholdLevel: 0.5}, gray(0.4999), ToneSrgb8()); got[0] != 0 {
		t.Errorf("127.47 档应当落在 128 档之下（黑），得到 %d", got[0])
	}
	// 0.50196·255=128 → round=128 → 白，且三通道相等。
	if got := runOne(&Adjustment{Kind: AdjustThreshold, ThresholdLevel: 0.5}, gray(l8(128)), ToneSrgb8()); got != [3]int32{255, 255, 255} {
		t.Errorf("128 档应当整格出白，得到 %v", got)
	}
	// 彩色的亮度用 Rec.601：纯蓝 0.114·255=29.07 → round=29 < 128 → 黑。
	if got := runOne(&Adjustment{Kind: AdjustThreshold, ThresholdLevel: 0.5}, [3]float32{0, 0, 1}, ToneSrgb8()); got[0] != 0 {
		t.Errorf("纯蓝亮度 29 档不该过 128 的分界，得到 %v", got)
	}
	// 分界本身也折到格上：level=127.4/255 → t=127，于是 127 档的像点出白。
	if got := runOne(&Adjustment{Kind: AdjustThreshold, ThresholdLevel: l8(127) * 0.9999}, gray(l8(127)), ToneSrgb8()); got[0] != 255 {
		t.Errorf("t 折到 127 之后 127 档应当过界，得到 %v", got)
	}
}

// TestRgbToGrayUsesRec601 灰度亮度是 Rec.601 的 0.299/0.587/0.114，不是混合模式那族的 0.3/0.59/0.11。
// 判据类别：A（源 convert.rs:213 与 blend.rs:336 是两套数，注释明确要求不要合并）。
func TestRgbToGrayUsesRec601(t *testing.T) {
	cases := []struct {
		c    [3]float32
		want float32
	}{
		{[3]float32{1, 0, 0}, 0.299},
		{[3]float32{0, 1, 0}, 0.587},
		{[3]float32{0, 0, 1}, 0.114},
		{[3]float32{1, 1, 1}, 1},
	}
	for _, x := range cases {
		if got := RgbToGray(x.c); math.Abs(float64(got-x.want)) > 1e-6 {
			t.Errorf("RgbToGray(%v)=%v，期望 %v", x.c, got, x.want)
		}
		if got := Lum(x.c); math.Abs(float64(got-x.want)) < 1e-9 && x.c != [3]float32{1, 1, 1} {
			t.Errorf("两族亮度没分开：%v 同时等于 %v", x.c, x.want)
		}
	}
}

// TestPosterizeBinsAndLevelClamp 色调分离的分箱除数是 256、输出坡是 255，档数夹 2..255。
// 判据类别：C（源 adjust.rs:796-801 的不对称）+ B（末档必须落在纯白）。
func TestPosterizeBinsAndLevelClamp(t *testing.T) {
	// n=3：85/255 落在第 0 箱（85*3/256=0.996 → floor 0），
	// 若把分箱除数「顺手」改成 255，这里会变成第 1 箱（1.0）→ 输出 127 而不是 0。
	if got := int(roundF32(Posterize(l8(85), 3) * 255.0)); got != 0 {
		t.Errorf("3 档时 85 应当还在第 0 档，得到 %d（分箱除数是不是被改了？）", got)
	}
	if got := int(roundF32(Posterize(l8(86), 3) * 255.0)); got != 127 {
		t.Errorf("3 档时 86 应当进第 1 档（127），得到 %d", got)
	}
	if got := int(roundF32(Posterize(1.0, 3) * 255.0)); got != 255 {
		t.Errorf("末档必须落在 255，得到 %d", got)
	}
	// 输入先夹 0..1 再折到格上。
	if Posterize(1.5, 3) != Posterize(1.0, 3) || Posterize(-1, 3) != Posterize(0, 3) {
		t.Errorf("Posterize 没有先夹输入")
	}
	// 档数夹 2..255：0 与 1 都当 2 档，300 当 255 档（不除零、不出 NaN）。
	for _, n := range []uint32{0, 1, 2} {
		if got := Posterize(l8(128), n); math.IsNaN(float64(got)) {
			t.Errorf("%d 档产生了 NaN", n)
		}
		if got, want := Posterize(l8(128), n), Posterize(l8(128), 2); got != want {
			t.Errorf("%d 档应当与 2 档同值：%v vs %v", n, got, want)
		}
	}
	if got, want := Posterize(l8(100), 300), Posterize(l8(100), 255); got != want {
		t.Errorf("300 档应当夹到 255：%v vs %v", got, want)
	}
	// 2 档的分界在 128 而不是 127（127*2/256=0.99、128*2/256=1.0）。
	if int(roundF32(Posterize(l8(127), 2)*255.0)) != 0 || int(roundF32(Posterize(l8(128), 2)*255.0)) != 255 {
		t.Errorf("2 档的分界不在 127/128")
	}
}

// TestBayer4MatrixAndNegativeCoords 4×4 有序抖动的取值与负坐标的按位与。
// 判据类别：C（源 adjust.rs:488-492 的矩阵与 (y&3)*4+(x&3)）。
func TestBayer4MatrixAndNegativeCoords(t *testing.T) {
	if got := Bayer4(1, 0); math.Abs(float64(got)-0.03125) > 1e-7 {
		t.Errorf("Bayer4(1,0) 应是 (8+0.5)/16−0.5=0.03125，得到 %v", got)
	}
	if got := Bayer4(0, 0); math.Abs(float64(got)+0.46875) > 1e-7 {
		t.Errorf("Bayer4(0,0) 应是 −0.46875，得到 %v", got)
	}
	// 周期 4：同一格每 4 像素重复一次。
	for x := int32(0); x < 4; x++ {
		for y := int32(0); y < 4; y++ {
			if Bayer4(x, y) != Bayer4(x+4, y+4) || Bayer4(x, y) == Bayer4((x+1)%4, y) && x != (x+1)%4 {
				t.Errorf("Bayer4 的周期形状不对：(%d,%d)", x, y)
			}
		}
	}
	// 负坐标走补码按位与，落回 0..3（−1&3=3）：(-1,-1) 取矩阵第 15 项 = 5。
	if got := Bayer4(-1, -1); math.Abs(float64(got)-(5.5/16.0-0.5)) > 1e-7 {
		t.Errorf("Bayer4(-1,-1) 应取矩阵第 15 项，得到 %v", got)
	}
	// 16 个取值恰是 (k+0.5)/16−0.5 的一个排列，且幅度不超 0.5。
	seen := map[float32]int{}
	for y := int32(0); y < 4; y++ {
		for x := int32(0); x < 4; x++ {
			seen[Bayer4(x, y)]++
		}
	}
	if len(seen) != 16 {
		t.Errorf("4×4 里应当出现 16 个不同相位，得到 %d 个", len(seen))
	}
}

// TestGradientMapAnchors 渐变映射的三条底色：空表铺灰、单点恒色、两点等于按亮度查灰。
// 判据类别：B（源 gradient() 的三种表形状）+ C（驱动量用 Rec.601，不是样条也不是 Lum）。
func TestGradientMapAnchors(t *testing.T) {
	tone := ToneSrgb8()
	// 空表：结果等于 RgbToGray 的灰。纯蓝 0.114 → 29 档。
	got := runOne(&Adjustment{Kind: AdjustGradientMap}, [3]float32{0, 0, 1}, tone)
	if got != [3]int32{29, 29, 29} {
		t.Errorf("空色标应当铺 Rec.601 灰，得到 %v（纯蓝的亮度是 29 档）", got)
	}
	// 单色标：整幅恒为该色。
	got = runOne(&Adjustment{Kind: AdjustGradientMap, GradStops: []GradientMapStop{{0.3, [3]float32{0, 0.5, 1}}}}, [3]float32{1, 1, 1}, tone)
	if got != [3]int32{0, 128, 255} {
		t.Errorf("单色标应当恒为该色，得到 %v", got)
	}
	// 黑白两点：结果就是亮度本身；反向就是 1−亮度。纯红 0.299 → 76 档。
	two := []GradientMapStop{{0, [3]float32{0, 0, 0}}, {1, [3]float32{1, 1, 1}}}
	got = runOne(&Adjustment{Kind: AdjustGradientMap, GradStops: two}, [3]float32{1, 0, 0}, tone)
	if got != [3]int32{76, 76, 76} {
		t.Errorf("黑白渐变应当给出亮度 76，得到 %v", got)
	}
	got = runOne(&Adjustment{Kind: AdjustGradientMap, GradStops: two, GradReverse: true}, [3]float32{1, 0, 0}, tone)
	if got != [3]int32{179, 179, 179} {
		t.Errorf("反向应当给 255−76=179，得到 %v", got)
	}
	// 段内线性：t=0.5 落在 (0,0,0)→(1,1,1) 的中点。
	if g := Gradient([]GradientMapStop{{0, [3]float32{0, 0, 0}}, {1, [3]float32{1, 1, 1}}}, 0.5); g != [3]float32{0.5, 0.5, 0.5} {
		t.Errorf("段内插值不是线性：%v", g)
	}
	// 越界取端点，且重复位置不产生 NaN（源里那个 x1>x0 守卫）。
	st := []GradientMapStop{{0.25, [3]float32{1, 0, 0}}, {0.25, [3]float32{0, 0, 1}}}
	for _, tt := range []float32{-1, 0, 0.3, 2} {
		if g := Gradient(st, tt); math.IsNaN(float64(g[0])) || math.IsNaN(float64(g[2])) {
			t.Errorf("同位置色标在 t=%v 产生了 NaN：%v", tt, g)
		}
	}
}

// TestGradientMapDitherIsBayerPhase 抖动是 4×4 网点相位，不是位置哈希，幅度不超一档的三分之一。
// 判据类别：C（源 adjust.rs:212-213 的 +bayer4/255）+ B（周期 4 是有序抖动的定义）。
func TestGradientMapDitherIsBayerPhase(t *testing.T) {
	stops := []GradientMapStop{{0, [3]float32{0.5, 0.5, 0.5}}, {1, [3]float32{0.5, 0.5, 0.5}}}
	plain := solid(8, 8, [3]float32{0.5, 0.5, 0.5})
	Adjust(plain, &Adjustment{Kind: AdjustGradientMap, GradStops: stops}, ToneSrgb8())
	dithered := solid(8, 8, [3]float32{0.5, 0.5, 0.5})
	Adjust(dithered, &Adjustment{Kind: AdjustGradientMap, GradStops: stops, GradDither: true}, ToneSrgb8())
	distinct := map[float32]int{}
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			i := (y*8 + x) * ChanNum
			got := dithered.Pix[i]
			delta := math.Abs(float64(got - plain.Pix[i]))
			if delta > float64(0.5/255.0)+1e-6 {
				t.Fatalf("抖动幅度超过一档的一半：(%d,%d) %v vs %v", x, y, got, plain.Pix[i])
			}
			if got != dithered.Pix[((y+4)%8*8+(x+4)%8)*ChanNum] {
				t.Errorf("(%d,%d) 与平移 4 格后的同色像素不等——网点不是 4×4 周期", x, y)
			}
			distinct[got]++
		}
	}
	if len(distinct) != 16 {
		t.Errorf("8×8 里应当出现 16 个抖动相位，得到 %d（是不是换成了哈希噪声？）", len(distinct))
	}
	// GradOrigin 把相位整体平移：原点 (1,1) 的第 0 格等于原点 (0,0) 的第 (1,1) 格。
	off := solid(8, 8, [3]float32{0.5, 0.5, 0.5})
	Adjust(off, &Adjustment{Kind: AdjustGradientMap, GradStops: stops, GradDither: true, GradOrigin: [2]int32{1, 1}}, ToneSrgb8())
	if off.Pix[0] != dithered.Pix[(1*8+1)*ChanNum] {
		t.Errorf("文档原点没有平移网点相位：%v vs %v", off.Pix[0], dithered.Pix[(1*8+1)*ChanNum])
	}
}

// TestBlackWhiteDefaultsSixColors 六色过出厂权重的灰值（红40 黄60 绿40 青60 蓝20 品红80）。
// 判据类别：A（出厂权重是源文档与两处测试里逐字给的值 adjust.rs:464-465/1382/1395）
// + B（「灰底 + 次色分量×次色权重 + 主色分量×主色权重」的拆法直接给出下面六个数）。
func TestBlackWhiteDefaultsSixColors(t *testing.T) {
	adj := &Adjustment{Kind: AdjustBlackWhite, BWWeights: DefaultBlackWhiteWeights()}
	cases := []struct {
		name string
		c    [3]float32
		want int32
	}{
		{"红", [3]float32{1, 0, 0}, 102},   // max−mid=1 × 40% = 0.4 → 102
		{"黄", [3]float32{1, 1, 0}, 153},   // mid−min=1 × 60% = 0.6 → 153
		{"绿", [3]float32{0, 1, 0}, 102},   // 主色权重 40%
		{"青", [3]float32{0, 1, 1}, 153},   // 次色权重 60%
		{"蓝", [3]float32{0, 0, 1}, 51},    // 主色权重 20%
		{"品红", [3]float32{1, 0, 1}, 204}, // mid−min=1 走次色（品红 80%）→ 0.8
		{"白", [3]float32{1, 1, 1}, 255},
		{"黑", [3]float32{0, 0, 0}, 0},
	}
	for _, x := range cases {
		got := runOne(adj, x.c, ToneSrgb8())
		if got[0] != x.want || got[1] != x.want || got[2] != x.want {
			t.Errorf("%s 得到 %v，期望三通道都是 %d", x.name, got, x.want)
		}
	}
	// 权重改一枚只动相关的分量：把蓝的 20 抬到 100，纯蓝应当从 51 变 255。
	strong := DefaultBlackWhiteWeights()
	strong[4] = 100
	if got := runOne(&Adjustment{Kind: AdjustBlackWhite, BWWeights: strong}, [3]float32{0, 0, 1}, ToneSrgb8()); got[0] != 255 {
		t.Errorf("蓝权重 100 时纯蓝应当归白，得到 %v", got)
	}
	// 次色的下标是选出来的，不是写死的 1：把品红权重归零，红+蓝那格就整个塌掉
	// （若把 secondary 的三条分支收成「总是 1」，这里会得到 153 而不是 0）。
	noMagenta := DefaultBlackWhiteWeights()
	noMagenta[5] = 0
	if got := runOne(&Adjustment{Kind: AdjustBlackWhite, BWWeights: noMagenta}, [3]float32{1, 0, 1}, ToneSrgb8()); got[0] != 0 {
		t.Errorf("品红权重归零后红+蓝应当是 0，得到 %v", got)
	}
	// 权重 200 会把灰推到界外，源在这里夹 0..1。
	over := DefaultBlackWhiteWeights()
	over[0] = 200
	if got := runOne(&Adjustment{Kind: AdjustBlackWhite, BWWeights: over}, [3]float32{1, 0, 0}, ToneSrgb8()); got[0] != 255 {
		t.Errorf("超界权重没有被夹住：%v", got)
	}
}

// TestBlackWhiteTintKeepsGreyLuminosity 色调走 Color 混合模式那套：把色调色的亮度搬到灰的亮度。
// 判据类别：B（源 adjust.rs:191-196 的 set_lum(tint, g)）。
func TestBlackWhiteTintKeepsGreyLuminosity(t *testing.T) {
	tint := [3]float32{0.8, 0.2, 0.1}
	adj := &Adjustment{Kind: AdjustBlackWhite, BWWeights: DefaultBlackWhiteWeights(), BWTint: &tint}
	g := blackWhiteGray([3]float32{0.6, 0.4, 0.2}, &adj.BWWeights)
	got := runOne(adj, [3]float32{0.6, 0.4, 0.2}, ToneSrgb8())
	out := [3]float32{l8(int(got[0])), l8(int(got[1])), l8(int(got[2]))}
	if math.Abs(float64(Lum(out)-g)) > 0.02 {
		t.Errorf("上色调后亮度 %v 应当等于灰值 %v", Lum(out), g)
	}
	// 无色调时三通道相等（上面那族已覆盖），有色调时不能相等（否则 SetLum 没生效）。
	if got[0] == got[1] && got[1] == got[2] {
		t.Errorf("带色调却出了灰：%v", got)
	}
}

// TestColorBalanceBlackWhitePoints 色彩平衡的滑块幅度：阴影 −100 把 99.5/255 归黑、高光 +100 把 155.5/255 归白。
// 判据类别：A（源 adjust.rs:533-535 的实测值，即 BALANCE_LEVELS=0.39 的出处）。
func TestColorBalanceBlackWhitePoints(t *testing.T) {
	// 阴影滑块：只作用于自己那条通道，且是「黑点 + gamma」。
	tones := [3][3]float32{{-100, 0, 0}, {0, 0, 0}, {0, 0, 0}}
	black := colorBalanceChannel(tones, false, 0, l8(99))
	if black != 0 {
		t.Errorf("阴影 −100 之后 99 档应当归黑，得到 %v", black)
	}
	if v := colorBalanceChannel(tones, false, 0, l8(150)); v <= 0.1 {
		t.Errorf("阴影 −100 把 150 档也压没了：%v（黑点是不是不在 0.39？）", v)
	}
	// 相邻通道不受影响（不保亮度时滑块只动自己那条）。
	if v := colorBalanceChannel(tones, false, 1, l8(99)); v != l8(99) {
		t.Errorf("绿通道被动了：%v", v)
	}
	// 高光滑块 +100：白点在 1−0.39=0.61，即 155.5 档以上归白。
	tones = [3][3]float32{{0, 0, 0}, {0, 0, 0}, {100, 0, 0}}
	if v := colorBalanceChannel(tones, false, 0, l8(156)); math.Abs(float64(v)-1) > 1e-6 {
		t.Errorf("156 档应当被推到白，得到 %v", v)
	}
	if v := colorBalanceChannel(tones, false, 0, l8(155)); v >= 1 {
		t.Errorf("155 档不该归白：%v", v)
	}
	// 中间调：v^(2^−a)，a=+1 时指数 0.5、a=−1 时指数 2，两条互逆。
	up := [3][3]float32{{0, 0, 0}, {100, 0, 0}, {0, 0, 0}}
	if v := colorBalanceChannel(up, false, 0, 0.25); math.Abs(float64(v)-0.5) > 1e-6 {
		t.Errorf("中间调 +100 应当是 0.25^0.5=0.5，得到 %v", v)
	}
	down := [3][3]float32{{0, 0, 0}, {-100, 0, 0}, {0, 0, 0}}
	if v := colorBalanceChannel(down, false, 0, 0.5); math.Abs(float64(v)-0.25) > 1e-6 {
		t.Errorf("中间调 −100 应当是 0.5^2=0.25，得到 %v", v)
	}
}

// TestColorBalancePreserveLuminosity 保亮度时中间调本通道 2^(−a/2)、另两条 2^(a/2)；
// 阴影/高光改看「整组三枚的差」：一枚抬起会把另两条推黑，两枚同抬只压第三条。
// 判据类别：A（源 adjust.rs:537-552 的实测形状）。
func TestColorBalancePreserveLuminosity(t *testing.T) {
	tones := [3][3]float32{{0, 0, 0}, {100, 0, 0}, {0, 0, 0}}
	v := float32(0.5)
	own := colorBalanceChannel(tones, true, 0, v)
	other := colorBalanceChannel(tones, true, 1, v)
	if math.Abs(float64(own)-0.6125474) > 1e-5 {
		t.Errorf("本通道应是 0.5^(2^-0.5)=0.5^0.7071=0.612547，得到 %v", own)
	}
	if math.Abs(float64(other)-0.3752191) > 1e-5 {
		t.Errorf("另两条应是 0.5^(2^0.5)=0.5^1.41421=0.375219，得到 %v", other)
	}
	// 阴影：黑点是 0.39·(整组最大值 − 自己)。只抬第一枚时，本通道的差是 0 → 黑点 0 → 恒等；
	// 另两条吃满 0.39，于是 0.3 归黑、0.6 折到 (0.6−0.39)/0.61=0.34426。
	sh := [3][3]float32{{100, 0, 0}, {0, 0, 0}, {0, 0, 0}}
	if got := colorBalanceChannel(sh, true, 0, 0.6); got != 0.6 {
		t.Errorf("抬自己的阴影滑块不该动自己：%v", got)
	}
	if got := colorBalanceChannel(sh, true, 1, 0.3); got != 0 {
		t.Errorf("抬红轴应当把 0.3 的绿通道推到黑点之下，得到 %v", got)
	}
	if got := colorBalanceChannel(sh, true, 1, 0.6); math.Abs(float64(got)-0.34426230) > 1e-5 {
		t.Errorf("绿通道的黑点不是 0.39：%v（应为 (0.6−0.39)/0.61）", got)
	}
	// 两枚同抬：被抬的两条差仍是 0（不动），第三条吃满 → 归黑。
	two := [3][3]float32{{100, 100, 0}, {0, 0, 0}, {0, 0, 0}}
	if got := colorBalanceChannel(two, true, 2, 0.3); got != 0 {
		t.Errorf("两条同抬应当只压第三条：%v", got)
	}
	if got := colorBalanceChannel(two, true, 0, 0.3); got != 0.3 {
		t.Errorf("被抬的那条不该动：%v", got)
	}
	// 高光：白点是 1 − 0.39·(自己 − 整组最小值)，形状与阴影对称。
	hi := [3][3]float32{{0, 0, 0}, {0, 0, 0}, {-100, 0, 0}}
	if got := colorBalanceChannel(hi, true, 0, 0.6); got != 0.6 {
		t.Errorf("压自己的高光滑块不该动自己：%v", got)
	}
	if got := colorBalanceChannel(hi, true, 1, 0.6); math.Abs(float64(got)-0.98360656) > 1e-5 {
		t.Errorf("绿通道该被抬到 0.6/0.61：%v", got)
	}
	if got := colorBalanceChannel(hi, true, 1, l8(156)); got != 1 {
		t.Errorf("越过白点 0.61 的绿通道应当夹到白：%v", got)
	}
}

// TestToneCurveKindAppliesLUTNotFormula 曲线族走表、色阶族也走表，两者都不改 alpha。
// 判据类别：B（派发形状）。
func TestAdjustLeavesAlphaAndHonoursCurveKind(t *testing.T) {
	s := New(1, 2)
	s.Pix[0], s.Pix[1], s.Pix[2], s.Pix[3] = 0.5, 0.5, 0.5, 0.25
	s.Pix[4], s.Pix[5], s.Pix[6], s.Pix[7] = 0.5, 0.5, 0.5, 0.75
	adj := &Adjustment{Kind: AdjustCurves, MasterCurve: []CurvePoint{{0, 0}, {0.5, 0.25}, {1, 1}}}
	Adjust(s, adj, ToneSrgb8())
	if s.Pix[3] != 0.25 || s.Pix[7] != 0.75 {
		t.Errorf("曲线动了 alpha：%v", s.Pix[3:8])
	}
	if s.Pix[0] != s.Pix[4] {
		t.Errorf("同一颜色不同 alpha 应当得到同一个颜色：%v vs %v", s.Pix[0], s.Pix[4])
	}
	if s.Pix[0] == 0.5 {
		t.Errorf("曲线没生效")
	}
}

// editedHueRanges 六族里给 Blues 加一组编辑，其余出厂（范围表的判据夹具）。
func editedHueRanges() [6]HueSatRange {
	r := DefaultHueRanges()
	r[4].Saturation = 50
	return r
}
