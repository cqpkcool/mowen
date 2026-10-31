// 调色门面（adjust.go）的判据。
//
// 与绘图门面同一条分工：这里只量**装配对不对**——种类派发、顺序、深刻度选档、
// 色调曲线的选择、选区约束与透明像点的处理，以及「参数不对是报错还是静默画出别的东西」。
// 逐条算术的判据住在 fx 那一层（adjust_test.go / adjust_tone_test.go / adjust_color_test.go /
// adjust_hsl_test.go，期望值取自 Rust 注里抄写的锚点与可证的定义式），
// 在这里重抄一遍就是把 fx 的某个错固化成期望。
//
// 四条夹具约定：
//   - 夹具里的颜色一律是 8 位整数（盘上那一档），规格里的 0..1 分数由 adjU8 折算一次；
//   - 输出恒为 *image.NRGBA（ToNRGBA 那一步），所以断言可以逐字节比；
//   - 不写死任何由 fx 公式算出的中间数值，只写「相等/不相等/非 0 非 255」这类装配事实；
//   - 位深一律按 8（本族默认），只有「选档」那一条用例才故意改它。
package imgproc

import (
	"image"
	"image/color"
	"strings"
	"testing"
)

// adjU8 0..255 → 规格里的 0..1 分数（与工具层 u8To1 同一条换算，只在测试夹具里用）。
func adjU8(v uint8) float32 { return float32(v) / 255.0 }

// adjLevels 一条色阶记录：五个数都按 0..255 写，gamma 按面板那格写。
// 没给的字段拿出厂值填——零值色阶会把跨度塌到 1e-6 再炸成 NaN（见 DefaultLevelsSpec 的注）。
func adjLevels(inBlack, inWhite uint8, gamma float32) LevelsSpec {
	def := DefaultLevelsSpec()
	return LevelsSpec{
		InBlack: adjU8(inBlack), InWhite: adjU8(inWhite),
		Gamma: gamma, OutBlack: def.OutBlack, OutWhite: def.OutWhite,
	}
}

// adjOp 一条最简指令。
func adjOp(kind string) AdjustSpec { return adjLevelsOp(kind, LevelsSpec{}) }

// adjLevelsOp 一条**色阶类**指令：主记录用 master（非 levels 种类时忽略它），
// 三条通道记录一律拿出厂值填上。
//
// 这一步不是装饰：AdjustSpec 的通道色阶若留在零值，InWhite=0 会让跨度塌到 1e-6 的下限、
// 除完得无穷再配上 gamma 就是 Inf·0=NaN，整张图刷成黑或全 0，
// 于是「顺序」与「选档」那两条判据量的就只剩 NaN 的传递性——夹具自己就先坏了。
// 工具层 parseAdjustOp 本来就把这三栏填成 DefaultLevelsSpec，这里与它同一条口径。
func adjLevelsOp(kind string, master LevelsSpec) AdjustSpec {
	op := AdjustSpec{Kind: kind}
	def := DefaultLevelsSpec()
	op.MasterLevels, op.ChannelLevels[0], op.ChannelLevels[1], op.ChannelLevels[2] = def, def, def, def
	if kind == "levels" {
		op.MasterLevels = master
	}
	return op
}

// grayStrip 一张 w×1 的灰阶条，第 x 格是 51×(x+1)（51/102/153/204/255）。
// 挑这一组数是因为它把「暗、中、亮」三档都摆在同一行里，顺序类判据一眼能看完。
func grayStrip(w int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, 1))
	for x := 0; x < w; x++ {
		v := uint8(51 * (x + 1))
		img.SetNRGBA(x, 0, color8(v, v, v, 255))
	}
	return img
}

// color8 组一个 8 位格。
func color8(r, g, b, a uint8) color.NRGBA { return color.NRGBA{R: r, G: g, B: b, A: a} }

// mustAdjust 跑一次调色，出错直接判红（每个用例都摊开四个返回值就没法读）。
func mustAdjust(t *testing.T, req AdjustRequest) (*image.NRGBA, *AdjustReceipt, []string) {
	t.Helper()
	bmp, rec, warns, err := Adjust(req)
	if err != nil {
		t.Fatalf("Adjust 回错：%v（告警：%v）", err, warns)
	}
	out, ok := bmp.Image.(*image.NRGBA)
	if !ok {
		t.Fatalf("输出类型是 %T，门面答应过收尾走 ToNRGBA", bmp.Image)
	}
	return out, rec, warns
}

// bytesOf 把一张 NRGBA 折成逐格字节序列，用来比「两张图是否逐位相同」。
func bytesOf(img *image.NRGBA) []byte {
	b := img.Bounds()
	out := make([]byte, 0, b.Dx()*b.Dy()*4)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.NRGBAAt(x, y)
			out = append(out, c.R, c.G, c.B, c.A)
		}
	}
	return out
}

// sameBytes 两张图逐位相同。
func sameBytes(a, b *image.NRGBA) bool {
	return string(bytesOf(a)) == string(bytesOf(b))
}

// grayAt 取一个格的 Red 通道（灰阶夹具只看这一个通道就够）。
func grayAt(img *image.NRGBA, x, y int) uint8 { return img.NRGBAAt(x, y).R }

// TestAdjustRejectsBadInputs 四 kinds 之外的入口闸：没有图、没有指令、种类认不出、渐变没色标。
// 这四条都必须是**报错**而不是「跑完了但什么都没改」——后者会让回执说「调了 2 条」而盘上还是原图。
func TestAdjustRejectsBadInputs(t *testing.T) {
	if _, _, _, err := Adjust(AdjustRequest{Ops: []AdjustSpec{adjOp("invert")}}); err == nil {
		t.Error("没给 Src 应当报错：调色不新建画布")
	} else if !strings.Contains(err.Error(), "input_path") {
		t.Errorf("报错要指名缺什么参数，得 %q", err.Error())
	}

	src := grayStrip(4)
	if _, _, _, err := Adjust(AdjustRequest{Src: src}); err == nil {
		t.Error("ops 为空应当报错")
	} else if !strings.Contains(err.Error(), "invert") {
		t.Errorf("空 ops 的报错要带上可用种类清单，得 %q", err.Error())
	}

	// 第 2 条写错种类：错误要点名是第几条，并把权威清单（fx 那张表）一起给出。
	_, _, _, err := Adjust(AdjustRequest{Src: src, Ops: []AdjustSpec{adjOp("invert"), {Kind: "curve"}}})
	if err == nil {
		t.Fatal("认不出的种类应当报错（\"curve\" 是 levels/curves 那一档最常见的误写）")
	}
	for _, needle := range []string{"第 2 条", "curve", "levels", "gradient_map"} {
		if !strings.Contains(err.Error(), needle) {
			t.Errorf("报错里缺点名 %q，得 %q", needle, err.Error())
		}
	}

	// 渐变映射没有色标：fx 会「按亮度铺灰」而不是报错，画面上看着像调色没生效，所以门面拦住。
	gm := adjOp("gradient_map")
	if _, _, _, err := Adjust(AdjustRequest{Src: src, Ops: []AdjustSpec{gm}}); err == nil {
		t.Fatal("gradient_map 没给色标应当报错，而不是铺一张灰")
	} else if !strings.Contains(err.Error(), "色标") {
		t.Errorf("报错要说到色标，得 %q", err.Error())
	}
}

// TestAdjustTwiceInvertIsIdentity 两次反相逐位还原。
//
// 这条同时钉住三处装配：派发真的走了 invert、每条之后的量化没有把 8 位档的往返打歪、
// 收尾的 ToNRGBA 与入口的 FromImage 是同一条换算。任何一处多夹一次、多乘一次都会在这里红。
func TestAdjustTwiceInvertIsIdentity(t *testing.T) {
	src := grayStrip(5)
	out, rec, _ := mustAdjust(t, AdjustRequest{Src: src, Ops: []AdjustSpec{adjOp("invert"), adjOp("invert")}})
	if rec.Applied != 2 {
		t.Errorf("Applied=%d want 2", rec.Applied)
	}
	if !sameBytes(out, src) {
		t.Errorf("两次反相没有逐位还原：得 %v want %v", bytesOf(out), bytesOf(src))
	}
}

// TestAdjustAppliesInOrder 指令按数组顺序落地，顺序不同结果就不同。
//
// 夹具：白场夹到 128 的色阶会把 129..255 全推成 255，反相再把它们压成 0。
// 先色阶后反相 → 那一格是 0；先反相后色阶 → 它落在中间档（既不是 0 也不是 255）。
// 只断言「一个为 0、另一个不是端点」，不抄 fx 的色阶算式。
func TestAdjustAppliesInOrder(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	src.SetNRGBA(0, 0, color8(200, 200, 200, 255))
	lv := adjLevelsOp("levels", adjLevels(0, 128, 1))
	inv := adjOp("invert")

	a, _, _ := mustAdjust(t, AdjustRequest{Src: src, Ops: []AdjustSpec{lv, inv}})
	b, _, _ := mustAdjust(t, AdjustRequest{Src: src, Ops: []AdjustSpec{inv, lv}})
	if got := grayAt(a, 0, 0); got != 0 {
		t.Errorf("先色阶（200→255）再反相应当是 0，得 %d", got)
	}
	if got := grayAt(b, 0, 0); got == 0 || got == 255 {
		t.Errorf("反相之后再走同一条色阶不该是端点值（那说明两条指令被当成一条、或顺序被排掉了），得 %d", got)
	}
	if sameBytes(a, b) {
		t.Error("两种顺序给出同一张图：指令数组根本没有按顺序落地")
	}
}

// TestAdjustFullMaskEqualsNoMask 覆盖率恒 1 的选区与「不给选区」必须逐位相同。
//
// 这条是混合那一步的边界判据：mixByCoverage 对 c>=1 走「原样保留改后值」那一支，
// 写成 before+(after−before)×1 也是同一个数，但一旦有人把覆盖率再乘进 alpha、
// 或者把 1.0 当成 0 处理，这里立刻红——而那种错在画面上只是「整图轻微偏了一下」。
func TestAdjustFullMaskEqualsNoMask(t *testing.T) {
	src := grayStrip(5)
	plain, _, _ := mustAdjust(t, AdjustRequest{Src: src, Ops: []AdjustSpec{adjOp("invert")}})

	full := SelSpec{Kind: SelRect, X: 0, Y: 0, W: 5, H: 1}
	masked, rec, _ := mustAdjust(t, AdjustRequest{Src: src, Ops: []AdjustSpec{adjOp("invert")}, Selections: []SelSpec{full}})
	if !sameBytes(plain, masked) {
		t.Errorf("全选区与无选区给出两张图：%v vs %v", bytesOf(plain), bytesOf(masked))
	}
	if rec.SelectedPixels != 5 {
		t.Errorf("全选区的 SelectedPixels=%d want 5（画布总格数）", rec.SelectedPixels)
	}
}

// TestAdjustSelectionConfinesChanges 选区外的像点必须一个字节都不动。
func TestAdjustSelectionConfinesChanges(t *testing.T) {
	src := grayStrip(5)
	left := SelSpec{Kind: SelRect, X: 0, Y: 0, W: 2, H: 1}
	out, rec, _ := mustAdjust(t, AdjustRequest{Src: src, Ops: []AdjustSpec{adjOp("invert")}, Selections: []SelSpec{left}})
	for x := 0; x < 2; x++ {
		if got, want := grayAt(out, x, 0), 255-grayAt(src, x, 0); got != want {
			t.Errorf("选区内第 %d 格没被改动：得 %d want %d", x, got, want)
		}
	}
	for x := 2; x < 5; x++ {
		if got, want := grayAt(out, x, 0), grayAt(src, x, 0); got != want {
			t.Errorf("选区外的第 %d 格被改了：得 %d want %d", x, got, want)
		}
	}
	if rec.SelectedPixels != 2 {
		t.Errorf("SelectedPixels=%d want 2", rec.SelectedPixels)
	}
	if rec.Bounds != [4]int32{0, 0, 2, 1} {
		t.Errorf("外接框=%v want [0 0 2 1]", rec.Bounds)
	}
}

// TestAdjustEmptySelectionWarnsAndChangesNothing 形变/合并之后掩码为空：留一条告警、图像逐位不变、账面照实。
//
// 这条不许报错：源里「选区被减空」不是失败，Photoshop 也只是没东西可改。
// 但「调了 1 条」与「什么都没变」必须同时被说出来，否则模型以为改过了。
func TestAdjustEmptySelectionWarnsAndChangesNothing(t *testing.T) {
	src := grayStrip(5)
	out, rec, warns := mustAdjust(t, AdjustRequest{
		Src: src, Ops: []AdjustSpec{adjOp("invert")},
		Selections: []SelSpec{{Kind: SelRect, X: 1, Y: 0, W: 0, H: 0}},
	})
	if !sameBytes(out, src) {
		t.Errorf("空选区却改动了图像：%v vs 原图 %v", bytesOf(out), bytesOf(src))
	}
	if rec.Applied != 1 {
		t.Errorf("Applied=%d want 1（指令确实执行了，只是掩码是空的）", rec.Applied)
	}
	if !strings.Contains(strings.Join(warns, " | "), "空的") {
		t.Errorf("空选区必须留一条告警，得 %v", warns)
	}
}

// TestAdjustLeavesAlphaAndTransparentPixels 三种 kind 都不许动 alpha，也不许往全透明的像点上写色。
//
// 源:adjust.rs:643-653——map_rgb 只写前三通道，且 alpha<=0 的像点整个跳过（连公式都不进）。
// 这条判据管的是「调色把透明处刷出色」那类静默事故：图层蒙版会被这种改动整张毁掉。
func TestAdjustLeavesAlphaAndTransparentPixels(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	src.SetNRGBA(0, 0, color8(200, 30, 90, 77))
	src.SetNRGBA(1, 0, color8(200, 0, 0, 0))

	kinds := []string{"invert", "posterize", "brightness_contrast", "levels", "curves",
		"hue_saturation", "vibrance", "color_balance", "black_white", "exposure", "gradient_map"}
	for _, k := range kinds {
		op := adjOp(k)
		switch k {
		case "posterize":
			op.PosterizeLevels = 4
		case "levels":
			op.MasterLevels = adjLevels(20, 200, 1.4)
		case "curves":
			op.MasterCurve = []CurvePointSpec{{Input: 0, Output: adjU8(64)}, {Input: 1, Output: 1}}
		case "vibrance":
			op.Vibrance, op.Saturation = 60, 20
		case "color_balance":
			op.BalanceTones = [3][3]float32{{20, -20, 0}, {0, 30, -30}, {10, 10, -20}}
		case "black_white":
			op.BWWeights = DefaultBWWeightsSpec()
		case "exposure":
			op.ExposureStops, op.ExposureGamma = 1.5, 1.2
		case "gradient_map":
			op.GradStops = []GradientStopSpec{{Pos: 0, RGB: [3]float32{0, 0, 0}}, {Pos: 1, RGB: [3]float32{1, 1, 1}}}
		}
		out, _, _ := mustAdjust(t, AdjustRequest{Src: src, Ops: []AdjustSpec{op}})
		if a := out.NRGBAAt(0, 0).A; a != 77 {
			t.Errorf("%s 把 alpha 从 77 改成了 %d", k, a)
		}
		if c := out.NRGBAAt(1, 0); c.A != 0 || c.R != 200 || c.G != 0 || c.B != 0 {
			t.Errorf("%s 动了全透明像点（源里这一格连公式都不进）：%v", k, c)
		}
	}
}

// TestAdjustBitsSelectsQuantum 深刻度真的换了分叉：越界的档位折成 8 并留告警，没填则按 8 且不留告警。
//
// 为什么拿曝光而不是色阶来量这一条（照理说色阶才是「整档楼梯 vs 浮点」那处分叉）：
// 本门面收尾恒走 ToNRGBA，也就是输出只有 8 位这一档刻度。
// levelsQ 把拉伸结果落到 255 档、levelsFloat 不落，两者再各自 round 成字节——同一张 8 位图，
// 逐字节比不出来；而 IsFloat 的三条分叉里只有曝光那条会改像素值本身
// （浮点文档存的已经是线性光，公式直接作用在原值上，非浮点要先解 sRGB 再编回），
// 所以这一档判据必须落在曝光上，落在色阶上就是一条永远量不到东西的假判据。
// 16 位与 8 位在这张出口上本来就同图（两条都走非浮点、都按 sRGB 解），不在这里断言它们不同。
func TestAdjustBitsSelectsQuantum(t *testing.T) {
	src := grayStrip(5)
	op := adjOp("exposure")
	op.ExposureStops = 1.0
	// gamma 必须显式给 1.0：这个字段在规格里没有出厂值构造器，留 0 会被 fx 夹成 0.01，
	// 于是每条曝光都变成「取 100 次幂」那张退化档——夹具就测不到调用方真正递进来的那条路
	// （工具层 adjNum 对 exposure 的 gamma 补的就是 1.0）。
	op.ExposureGamma = 1.0

	eight, rec8, _ := mustAdjust(t, AdjustRequest{Src: src, Ops: []AdjustSpec{op}, Bits: 8})
	flex, recF, warnsF := mustAdjust(t, AdjustRequest{Src: src, Ops: []AdjustSpec{op}, Bits: 32})
	if rec8.Bits != 8 || recF.Bits != 32 {
		t.Errorf("账面位深没跟着旋钮走：%d / %d", rec8.Bits, recF.Bits)
	}
	if sameBytes(eight, flex) {
		t.Error("8 位与 32 位给出同一张图：Bits 没有递到色调条件里（浮点那条分叉是装饰）")
	}
	for _, w := range warnsF {
		if strings.Contains(w, "bits") {
			t.Errorf("32 是合法档位，不该有告警：%v", warnsF)
		}
	}

	def, recDef, defWarns := mustAdjust(t, AdjustRequest{Src: src, Ops: []AdjustSpec{op}})
	// 账面必须钉 rec.Bits 而不是只比像素：16 位与 8 位在这条出口上逐位相同（产物恒是 8 位刻度），
	// 只比图就抓不到「缺省档被改成 16」——那是调用方以为生效而实际没生效的一档。
	if recDef.Bits != 8 {
		t.Errorf("省略 bits 的缺省档该是 8，得 %d", recDef.Bits)
	}
	if !sameBytes(def, eight) {
		t.Error("不给 bits 的默认档不是 8 位")
	}
	// 没填与填了 8 是同一件事，不该占一条告警：工具层 parseAdjustBits 已经把显式的 bits 拦成三档，
	// 而本层输出恒是 8 位刻度，「省略」并不改变口径。
	for _, w := range defWarns {
		if strings.Contains(w, "bits") {
			t.Errorf("省略 bits 不该报「按 8 位档处理」（那是默认值，不是被折掉的非法值）：%v", defWarns)
		}
	}
	if _, rec, warns := mustAdjust(t, AdjustRequest{Src: src, Ops: []AdjustSpec{op}, Bits: 12}); rec.Bits != 8 {
		t.Errorf("bits=12 应当折成 8 档，得 %d", rec.Bits)
	} else if !strings.Contains(strings.Join(warns, " | "), "按 8 位") {
		t.Errorf("折档必须留一条告警（静默改档位就是静默改口径），得 %v", warns)
	}
}

// TestAdjustEachOpSnapsBackToBitDepth 每条调色之后必须打回位深刻度（源里每个调整图层都这么收尾）。
//
// 夹具是 40 条极小的曝光（+0.01 档）：在 8 位刻度下每一格的增量不足一档，
// 所以「每条都 Quantize」的结果是暗的三格逐位不动、亮的格子仍在往上爬；
// 一旦去掉那步量化，同一个数会一路累加上去（实测 [51 102 153 244] 变 [58 116 174 231]）。
// 这条判据量的就是「每条之后有没有落回刻度」，与色调曲线无关，所以 gamma 显式钉成 1.0。
func TestAdjustEachOpSnapsBackToBitDepth(t *testing.T) {
	src := grayStrip(5)
	op := adjOp("exposure")
	op.ExposureStops = 0.01
	op.ExposureGamma = 1.0
	ops := make([]AdjustSpec, 40)
	for i := range ops {
		ops[i] = op
	}

	out, rec, _ := mustAdjust(t, AdjustRequest{Src: src, Ops: ops, Bits: 8})
	if rec.Applied != 40 {
		t.Fatalf("40 条只落地了 %d 条，后面比的都不是同一件事", rec.Applied)
	}
	for x, want := range []uint8{51, 102, 153} {
		if got := out.Pix[x*4]; got != want {
			t.Errorf("第 %d 格在 8 位楼梯上该一步都走不动（每条都打回刻度），得 %d want %d", x+1, got, want)
		}
	}
	if top := out.Pix[4*4]; top == 204 {
		t.Error("40 条曝光之后亮的那格一格没动：这一批根本没执行")
	}
}

// TestAdjustGrayChoosesTransfer 灰度文档走点增益曲线，彩色文档走 sRGB：曝光那一族的结果必须不同。
//
// 同时钉住自动判别：*image.Gray 判得出、*image.NRGBA 判不出（判不出的那条路如实回 gray=false，
// 而不是猜一个 true 把曲线换掉）。
func TestAdjustGrayChoosesTransfer(t *testing.T) {
	g8 := image.NewGray(image.Rect(0, 0, 4, 1))
	for x := 0; x < 4; x++ {
		g8.SetGray(x, 0, color.Gray{Y: uint8(60 * (x + 1))})
	}
	op := adjOp("exposure")
	op.ExposureStops = 1.0

	auto, recAuto, _ := mustAdjust(t, AdjustRequest{Src: g8, Ops: []AdjustSpec{op}})
	if !recAuto.Gray {
		t.Error("*image.Gray 的文档没有被判成灰度")
	}
	forced, recForced, _ := mustAdjust(t, AdjustRequest{Src: g8, Ops: []AdjustSpec{op}, Gray: boolPtr(false)})
	if recForced.Gray {
		t.Error("显式给了 grayscale=false 却仍按灰度走")
	}
	if sameBytes(auto, forced) {
		t.Error("点增益 1.732 与 sRGB 两条曲线给出同一张图：色调条件没递进曝光")
	}

	colored, rec, _ := mustAdjust(t, AdjustRequest{Src: grayStrip(5), Ops: []AdjustSpec{op}})
	if rec.Gray {
		t.Error("*image.NRGBA 不该被判成灰度文档")
	}
	_ = colored
}

// TestAdjustGradientStopsAreSorted 乱序色标与升序色标必须给出同一张图。
//
// 源里 gradient 的窗口扫描假定升序、不排序（fx.gradientMapOp 的注），所以「排好序」是进 fx 之前的前置条件。
// 夹具故意把白标写在前面（0.8）而黑标在后（0.2）：不排序的话中段会被整段跳过，
// 而画面上的表现只是「渐变方向反了/塌成两端色」，肉眼看不出少了哪一段。
func TestAdjustGradientStopsAreSorted(t *testing.T) {
	src := grayStrip(5)
	shuffled := adjOp("gradient_map")
	shuffled.GradStops = []GradientStopSpec{
		{Pos: adjU8(204), RGB: [3]float32{1, 1, 1}},
		{Pos: adjU8(51), RGB: [3]float32{0, 0, 0}},
		{Pos: adjU8(128), RGB: [3]float32{0.5, 0, 0}},
	}
	sorted := adjOp("gradient_map")
	sorted.GradStops = []GradientStopSpec{
		{Pos: adjU8(51), RGB: [3]float32{0, 0, 0}},
		{Pos: adjU8(128), RGB: [3]float32{0.5, 0, 0}},
		{Pos: adjU8(204), RGB: [3]float32{1, 1, 1}},
	}
	a, _, _ := mustAdjust(t, AdjustRequest{Src: src, Ops: []AdjustSpec{shuffled}})
	b, _, _ := mustAdjust(t, AdjustRequest{Src: src, Ops: []AdjustSpec{sorted}})
	if !sameBytes(a, b) {
		t.Errorf("乱序色标没有被排好：乱序 %v vs 升序 %v", bytesOf(a), bytesOf(b))
	}
	// 中间那一格（亮度落在两枚色标之间）必须是插出来的颜色，而不是任一端的色标值。
	// 夹具那两端的色标是 (0,0,0) 与 (1,1,1)，中间档是 (0.5,0,0)：中段被跳过时这一格会落在
	// 某枚**色标**上，那里三个通道必然相等（全 0、全 255、或半灰），
	// 而插出来的红是 R 高于 G=B 且三者都不是端点——两条一起才排除得掉「塌成色标」。
	mid := a.NRGBAAt(2, 0)
	if mid.R == 0 || mid.R == 255 || mid.G != mid.B || mid.G >= mid.R {
		t.Errorf("色标之间没有插值（中段被跳过时这一格会等于某枚色标，三通道就相等了）：%v", mid)
	}
}

// boolPtr 给 AdjustRequest.Gray 递一个显式判定（nil 才是「由门面自己判」）。
func boolPtr(v bool) *bool { return &v }
