// 选区门面（mask.go）的判据。
//
// 与 draw_test.go 同一条分工：这一层不写公式，所以这里量的是**装配对不对**——
// 参数折成了 fx 的哪一种入参、各条选区的掩码有没有落在同一个文档坐标系上、
// 统计口径（外接框/非零格数/覆盖率之和）算的是不是同一批格、
// 没移植的旋钮是不是变成了看得见的告警。
// 逐格覆盖率的算术判据在 fx 的真值表（testdata/sel_values.tsv，期望值全部出自 Rust oracle）。
//
// 夹具约定与门面自身一致：颜色 0..1 直通、掩码恒为整幅 w×h、行主序下标。
package imgproc

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/imgproc/fx"
)

// grayPx 一张全灰的像点表（w×h，行主序），alpha 恒 1。
func grayPx(w, h int, v float32) [][4]float32 {
	out := make([][4]float32, w*h)
	for i := range out {
		out[i] = [4]float32{v, v, v, 1.0}
	}
	return out
}

// halfPx 左半白、右半黑的像点表：魔棒与色彩范围那几支都拿它做「选中一半」的夹具。
// rightAlpha 给右半的 alpha：0 用来钉「透明格不参与取色」那一条。
func halfPx(w, h int, rightAlpha float32) [][4]float32 {
	out := make([][4]float32, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := float32(1.0)
			if x >= w/2 {
				v = 0.0
			}
			a := float32(1.0)
			if x >= w/2 {
				a = rightAlpha
			}
			out[y*w+x] = [4]float32{v, v, v, a}
		}
	}
	return out
}

// mustBuild 跑一次 BuildSelection，出错直接判红。
func mustBuild(t *testing.T, px [][4]float32, w, h int, specs []SelSpec, mod ModifySpec) (*fx.Selection, *SelectionStats, []string) {
	t.Helper()
	sel, st, warns, err := BuildSelection(px, w, h, specs, mod)
	if err != nil {
		t.Fatalf("BuildSelection 回错：%v（告警：%v）", err, warns)
	}
	if len(sel.Cov) != w*h {
		t.Fatalf("掩码长度 %d，要 %d（门面答应过恒为整幅画布）", len(sel.Cov), w*h)
	}
	return sel, st, warns
}

// covAt 按文档坐标取一格覆盖率。
func covAt(sel *fx.Selection, w, x, y int) float32 { return sel.Cov[y*w+x] }

// TestBuildSelectionNeedsCanvasAndPixels 两条入口闸：尺寸不合法、像点长度与宽高不符都报错。
// 少了它们，下标会按错的行幅铺开，出来的是一张平移过的掩码而不报错。
func TestBuildSelectionNeedsCanvasAndPixels(t *testing.T) {
	if _, _, _, err := BuildSelection(nil, 0, 4, nil, ModifySpec{}); err == nil {
		t.Error("0 宽画布没报错")
	}
	if _, _, _, err := BuildSelection(grayPx(2, 2, 1), 4, 4, nil, ModifySpec{}); err == nil {
		t.Error("像点只有 4 格（要 16 格）时没报错")
	}
}

// TestBuildSelectionRectRounding 浮点选框折成整数格的两个方向：左上 floor、右下 ceil。
// 写成 int(v) 截断时右下角少一格，外接框因此小一圈——这里是唯一能看见那一条的格子。
func TestBuildSelectionRectRounding(t *testing.T) {
	sel, st, _ := mustBuild(t, grayPx(12, 12, 1), 12, 12,
		[]SelSpec{{Kind: SelRect, X: 2.4, Y: 2.6, W: 3.2, H: 1.2}}, ModifySpec{})
	if st.SelectedPixels != 8 || st.Bounds != [4]int32{2, 2, 6, 4} {
		t.Errorf("选框 (2.4,2.6)+3.2×1.2 的落位是 %v/%d 格，要 [2 2 6 4]/8 格", st.Bounds, st.SelectedPixels)
	}
	if covAt(sel, 12, 2, 2) != 1.0 || covAt(sel, 12, 5, 3) != 1.0 {
		t.Error("硬边选框内部不是满覆盖（选框在源里没有抗锯齿）")
	}
	if covAt(sel, 12, 6, 3) != 0.0 {
		t.Error("右下边界外的格被算进了选区")
	}
}

// TestBuildSelectionRectClippedToCanvas 越界的选框夹进画布：负起点从 0 起，超出右下的部分截掉。
func TestBuildSelectionRectClippedToCanvas(t *testing.T) {
	_, st, _ := mustBuild(t, grayPx(10, 10, 1), 10, 10,
		[]SelSpec{{Kind: SelRect, X: -3, Y: -3, W: 5, H: 5}}, ModifySpec{})
	if st.Bounds != [4]int32{0, 0, 2, 2} || st.SelectedPixels != 4 {
		t.Errorf("越界选框没夹进画布：%v / %d 格", st.Bounds, st.SelectedPixels)
	}
}

// TestBuildSelectionEllipseKeepsDocumentCoords fx.EllipseMask 回的是「裁剪框 + 框内掩码」，
// 门面必须按文档坐标铺回整幅。照下标直接抄会把选区平移到左上角——这条判据专门抓那一次平移。
func TestBuildSelectionEllipseKeepsDocumentCoords(t *testing.T) {
	sel, st, _ := mustBuild(t, grayPx(16, 16, 1), 16, 16,
		[]SelSpec{{Kind: SelEllipse, X: 8, Y: 8, W: 6, H: 6}}, ModifySpec{})
	if st.Bounds[0] < 8 || st.Bounds[1] < 8 {
		t.Errorf("椭圆选区被平移到左上角了：外接框 %v", st.Bounds)
	}
	if covAt(sel, 16, 0, 0) != 0.0 {
		t.Errorf("(0,0) 也被选中了（裁剪框的第一格被抄到了整幅的第一格）")
	}
	// 椭圆的中心（文档坐标 (11,11)）必须在选区里，否则「铺回整幅」的偏移算反了也一样看不出来。
	if covAt(sel, 16, 11, 11) != 1.0 {
		t.Errorf("椭圆中心 (11,11) 的覆盖率是 %v，要 1.0", covAt(sel, 16, 11, 11))
	}
}

// TestBuildSelectionMergeModes 四种合并模式的等效选中数：
// 两枚 4×4、右下错开 2 格 → 并 28、差 12、交 4、替换 16。
// 全按 replace 办的话四个数会全是 16，所以这一条钉的是「模式真的分派了」。
func TestBuildSelectionMergeModes(t *testing.T) {
	box := SelSpec{Kind: SelRect, X: 0, Y: 0, W: 4, H: 4}
	two := SelSpec{Kind: SelRect, X: 2, Y: 2, W: 4, H: 4}
	for _, tc := range []struct {
		mode string
		want int
	}{
		{SelModeAdd, 28}, {SelModeSubtract, 12}, {SelModeIntersect, 4}, {SelModeReplace, 16},
		{"", 16}, // 空串＝replace（与 fx.ParseSelectionMode 的默认一致）
	} {
		second := two
		second.Mode = tc.mode
		_, st, _ := mustBuild(t, grayPx(12, 12, 1), 12, 12, []SelSpec{box, second}, ModifySpec{})
		if st.SelectedPixels != tc.want {
			t.Errorf("合并模式 %q 选中 %d 格，要 %d 格", tc.mode, st.SelectedPixels, tc.want)
		}
	}
}

// TestBuildSelectionUnknownModeWarns 认不出的合并模式照样按 replace 办，但必须留一条告警：
// 「add 写成 addon」静默变成替换，模型收到的是掩码被整块换掉而不知道为什么。
func TestBuildSelectionUnknownModeWarns(t *testing.T) {
	_, _, warns := mustBuild(t, grayPx(12, 12, 1), 12, 12,
		[]SelSpec{{Kind: SelRect, W: 4, H: 4}, {Kind: SelRect, X: 6, Y: 6, W: 2, H: 2, Mode: "addon"}},
		ModifySpec{})
	if !strings.Contains(strings.Join(warns, "|"), "addon") {
		t.Errorf("认不出的合并模式没点名：%v", warns)
	}
	// 写成 replace 时不许有这条告警：否则告警就成了噪音，模型不再读它。
	_, _, warns = mustBuild(t, grayPx(12, 12, 1), 12, 12,
		[]SelSpec{{Kind: SelRect, W: 4, H: 4}, {Kind: SelRect, X: 6, Y: 6, W: 2, H: 2, Mode: SelModeReplace}},
		ModifySpec{})
	if strings.Contains(strings.Join(warns, "|"), "认不出") {
		t.Errorf("replace 被当成了认不出的模式：%v", warns)
	}
}

// TestBuildSelectionInvert 反相的两态：没有旧选区时反相＝全选；给一枚 6×6 时反相＝其余全幅。
// 这一条同时钉「invert 走合并那一步的特判」而不是单条掩码。
func TestBuildSelectionInvert(t *testing.T) {
	sel, st, _ := mustBuild(t, grayPx(10, 10, 1), 10, 10, []SelSpec{{Kind: SelInvert}}, ModifySpec{})
	if st.SelectedPixels != 100 || covAt(sel, 10, 3, 3) != 1.0 {
		t.Errorf("空选区反相应当＝全选：%v", st)
	}
	sel, st, _ = mustBuild(t, grayPx(10, 10, 1), 10, 10,
		[]SelSpec{{Kind: SelRect, X: 2, Y: 2, W: 6, H: 6}, {Kind: SelInvert}}, ModifySpec{})
	if st.SelectedPixels != 64 {
		t.Errorf("6×6 反相后应当剩 64 格，拿到 %d", st.SelectedPixels)
	}
	if covAt(sel, 10, 2, 2) != 0.0 || covAt(sel, 10, 0, 0) != 1.0 {
		t.Error("反相只换了数，没换格（框内还亮着）")
	}
	// coverageOf 那一支必须拒绝 invert：漏了特判就会把「整幅全选」当成反相的结果。
	if _, err := coverageOf(SelSpec{Kind: SelInvert}, grayPx(4, 4, 1), 4, 4, fx.NewRect(0, 0, 4, 4)); err == nil {
		t.Error("invert 走进了单条掩码那条路而没报错")
	}
}

// TestBuildSelectionLineMarquee 单行/单列选框各占满一条：行读 Point[1]、列读 Point[0]，
// 落点 floor 后夹进画布。两支点反了的话外接框会横竖对调。
func TestBuildSelectionLineMarquee(t *testing.T) {
	sel, st, _ := mustBuild(t, grayPx(10, 8, 1), 10, 8,
		[]SelSpec{{Kind: SelLineRow, Point: [2]float64{3.7, 5.9}}}, ModifySpec{})
	if st.SelectedPixels != 10 || st.Bounds != [4]int32{0, 5, 10, 6} {
		t.Errorf("单行选框：%v / %d 格，要 [0 5 10 6]/10 格", st.Bounds, st.SelectedPixels)
	}
	if covAt(sel, 10, 9, 5) != 1.0 {
		t.Error("单行选框没横贯整幅")
	}
	sel, st, _ = mustBuild(t, grayPx(10, 8, 1), 10, 8,
		[]SelSpec{{Kind: SelLineColumn, Point: [2]float64{4.2, 1.0}}}, ModifySpec{})
	if st.SelectedPixels != 8 || st.Bounds != [4]int32{4, 0, 5, 8} {
		t.Errorf("单列选框：%v / %d 格，要 [4 0 5 8]/8 格", st.Bounds, st.SelectedPixels)
	}
	// 越界落点被夹回画布边缘（fx 那支自己 clamp），不许回全 0 掩码还不吭声。
	_, st, _ = mustBuild(t, grayPx(10, 8, 1), 10, 8,
		[]SelSpec{{Kind: SelLineRow, Point: [2]float64{0, 99}}}, ModifySpec{})
	if st.Bounds[1] != 7 {
		t.Errorf("落点 99 的行没夹到底边：%v", st.Bounds)
	}
}

// TestBuildSelectionPolygonNeedsThreePoints 顶点不足 3 枚时按源回全 0，并留下 Empty。
//
// 「空选区」在源里是一个合法状态（Option<Surface>＝None＝当前没有选区），不是失败：
// 把它当错误返回的话，模型把选区减空就收到一条报错而不是那张空掩码。
func TestBuildSelectionPolygonNeedsThreePoints(t *testing.T) {
	_, st, warns := mustBuild(t, grayPx(10, 10, 1), 10, 10,
		[]SelSpec{{Kind: SelPolygon, Points: [][2]float32{{2, 2}, {6, 6}}}}, ModifySpec{})
	if !st.Empty || st.SelectedPixels != 0 {
		t.Errorf("两枚顶点的套索应当回空掩码，拿到 %+v", st)
	}
	if !strings.Contains(strings.Join(warns, "|"), "合并之后是空的") {
		t.Errorf("空选区没留一条说明它为什么是空的：%v", warns)
	}
	tri := [][2]float32{{1, 1}, {8, 1}, {1, 8}}
	_, st, warns = mustBuild(t, grayPx(10, 10, 1), 10, 10, []SelSpec{{Kind: SelPolygon, Points: tri}}, ModifySpec{})
	if st.Empty {
		t.Error("三枚顶点的套索画不出任何格子")
	}
	for _, wd := range warns {
		if strings.Contains(wd, "合并之后是空的") {
			t.Errorf("选区非空却留了空选区告警：%s", wd)
		}
	}
}

// TestBuildSelectionWand 魔棒在左右两色的图上只选种子那一侧（只连），
// 关掉「只连」时同色的两半都进选区。两条合起来钉的是 tolerance/contiguous 真的往下递了。
func TestBuildSelectionWand(t *testing.T) {
	px := halfPx(10, 10, 1)
	sel, st, _ := mustBuild(t, px, 10, 10,
		[]SelSpec{{Kind: SelWand, Seed: [2]int32{2, 2}, Tolerance: 0, Contiguous: true}}, ModifySpec{})
	if st.SelectedPixels != 50 {
		t.Errorf("只连魔棒选中 %d 格，要 50（左半）", st.SelectedPixels)
	}
	if covAt(sel, 10, 9, 9) != 0.0 {
		t.Error("右半（不同色）被连进了选区")
	}
	_, st, _ = mustBuild(t, px, 10, 10,
		[]SelSpec{{Kind: SelWand, Seed: [2]int32{2, 2}, Tolerance: 0, Contiguous: false}}, ModifySpec{})
	if st.SelectedPixels != 50 {
		t.Errorf("全图同色那支也应当是 50 格，拿到 %d", st.SelectedPixels)
	}
	// 容差按 8 位格计价：差 10/255 的两块，容差 5 分开、容差 20 连成一片。
	tw := make([][4]float32, 100)
	for i := range tw {
		v := float32(0.5)
		if i%10 >= 5 {
			v = 0.5 + 10.0/255.0
		}
		tw[i] = [4]float32{v, v, v, 1.0}
	}
	_, st, _ = mustBuild(t, tw, 10, 10, []SelSpec{{Kind: SelWand, Seed: [2]int32{0, 0}, Tolerance: 5, Contiguous: true}}, ModifySpec{})
	if st.SelectedPixels != 50 {
		t.Errorf("容差 5 时应当只吃同色那半，拿到 %d 格", st.SelectedPixels)
	}
	_, st, _ = mustBuild(t, tw, 10, 10, []SelSpec{{Kind: SelWand, Seed: [2]int32{0, 0}, Tolerance: 20, Contiguous: true}}, ModifySpec{})
	if st.SelectedPixels != 100 {
		t.Errorf("容差 20 时两半该连成整幅，拿到 %d 格", st.SelectedPixels)
	}
	// 种子在画布外：fx 回全 0，门面不许报错也不许「顺手」选一片；空就是空，并说明为什么。
	_, st, warns := mustBuild(t, px, 10, 10, []SelSpec{{Kind: SelWand, Seed: [2]int32{99, 99}}}, ModifySpec{})
	if !st.Empty {
		t.Errorf("越界种子画出了选区：%+v", st)
	}
	if !strings.Contains(strings.Join(warns, "|"), "合并之后是空的") {
		t.Errorf("越界种子的空选区没留说明：%v", warns)
	}
}

// TestBuildSelectionColorRangeSkipsTransparent 色彩范围不读透明格（源里那一句 `p[3] <= 0`）：
// 右半颜色与吸管相同但 alpha 为 0，它必须留在选区之外。
func TestBuildSelectionColorRangeSkipsTransparent(t *testing.T) {
	px := halfPx(10, 10, 0)
	_, st, _ := mustBuild(t, px, 10, 10,
		[]SelSpec{{Kind: SelColorRange, Color: [3]float32{1, 1, 1}, Fuzziness: 0}}, ModifySpec{})
	if st.SelectedPixels != 50 {
		t.Errorf("透明格被算进了色彩范围：选中 %d 格，要 50", st.SelectedPixels)
	}
	// 模糊度往下递：f = max(fuzz,0)+1 是按 255 量级吃切比雪夫距离的，
	// 300 时纯黑那一半（差 255）拿到 1−255/301 ≈ 0.15，也进选区。
	_, st, _ = mustBuild(t, halfPx(10, 10, 1), 10, 10,
		[]SelSpec{{Kind: SelColorRange, Color: [3]float32{1, 1, 1}, Fuzziness: 300}}, ModifySpec{})
	if st.SelectedPixels != 100 {
		t.Errorf("模糊度 300 没把整幅吃掉：选中 %d 格", st.SelectedPixels)
	}
}

// TestBuildSelectionColorRangeSamplesAndLocalization 多枚取样点是「各算一次取 max」：
// 两枚取样色合起来必须比单枚宽；带局部化半径时又必须比不带半径窄。
func TestBuildSelectionColorRangeSamplesAndLocalization(t *testing.T) {
	px := halfPx(20, 20, 1)
	white := SelSample{Color: [3]float32{1, 1, 1}}
	black := SelSample{Color: [3]float32{0, 0, 0}}
	_, one, _ := mustBuild(t, px, 20, 20,
		[]SelSpec{{Kind: SelColorRangeSamples, Samples: []SelSample{white}, Fuzziness: 0}}, ModifySpec{})
	if one.SelectedPixels != 200 {
		t.Errorf("单枚取样点选中 %d 格，要 200（左半）", one.SelectedPixels)
	}
	_, two, _ := mustBuild(t, px, 20, 20,
		[]SelSpec{{Kind: SelColorRangeSamples, Samples: []SelSample{white, black}, Fuzziness: 0}}, ModifySpec{})
	if two.SelectedPixels != 400 {
		t.Errorf("两枚取样点（取 max）选中 %d 格，要 400（20×20 整幅）", two.SelectedPixels)
	}
	radius := float32(4)
	at := [2]float32{2, 2}
	_, loc, _ := mustBuild(t, px, 20, 20,
		[]SelSpec{{Kind: SelColorRangeSamples, Fuzziness: 0, LocalizeRadius: &radius,
			Samples: []SelSample{{Color: [3]float32{1, 1, 1}, At: &at}}}}, ModifySpec{})
	if loc.SelectedPixels >= one.SelectedPixels {
		t.Errorf("局部化半径没把选区收小：%d ≥ %d", loc.SelectedPixels, one.SelectedPixels)
	}
	// 局部化按「离取样点的距离」衰减，所以选区必须贴着 (2,2) 那一角，而不是铺满左半。
	if loc.Bounds[2] > 8 || loc.Bounds[3] > 8 {
		t.Errorf("局部化选区没贴着取样点 (2,2)：外接框 %v 半径 4", loc.Bounds)
	}
	// 给了半径却没有一枚带坐标：fx 那边是静默不生效（逐枚看 At），这里必须报错。
	at0 := float32(6)
	if _, _, _, err := BuildSelection(px, 20, 20,
		[]SelSpec{{Kind: SelColorRangeSamples, Samples: []SelSample{white}, LocalizeRadius: &at0}}, ModifySpec{}); err == nil {
		t.Error("取样点全都没坐标时给了局部化半径，却没报错")
	}
}

// TestBuildSelectionColorRangeLabLocalizeNeedsPositions Lab 那一支的局部化只读取样点的位置，
// 半径给了而位置缺了 → 报错（否则模型以为「局部化颜色范围」生效了）。
func TestBuildSelectionColorRangeLabLocalizeNeedsPositions(t *testing.T) {
	px := grayPx(10, 10, 0.5)
	radius := float32(3)
	_, _, _, err := BuildSelection(px, 10, 10, []SelSpec{{
		Kind: SelColorRangeLab, LabLo: [3]float32{0, -128, -128}, LabHi: [3]float32{100, 127, 127},
		LocalizeRadius: &radius, Samples: []SelSample{{Color: [3]float32{0.5, 0.5, 0.5}}},
	}}, ModifySpec{})
	if err == nil || !strings.Contains(err.Error(), "没有一枚带坐标的取样点") {
		t.Errorf("Lab 局部化缺位置时没报错：%v", err)
	}
	// 补上位置就能画：同一条区间不设半径时选中整幅。
	at := [2]float32{5, 5}
	_, st, _ := mustBuild(t, px, 10, 10, []SelSpec{{
		Kind: SelColorRangeLab, LabLo: [3]float32{0, -128, -128}, LabHi: [3]float32{100, 127, 127},
		Samples: []SelSample{{Color: [3]float32{0.5, 0.5, 0.5}, At: &at}},
	}}, ModifySpec{})
	if st.SelectedPixels == 0 {
		t.Error("Lab 区间放开到全域却一个格都没选中")
	}
}

// TestBuildSelectionHueAndToneRanges 色相预选与色调预选各挑走「对的那一半」：
// 夹具是左半纯红、右半纯绿，所以色相红不许选中绿，色调夹具用亮暗两半。
func TestBuildSelectionHueAndToneRanges(t *testing.T) {
	px := make([][4]float32, 100)
	for y := 0; y < 10; y++ {
		for x := 0; x < 10; x++ {
			c := [4]float32{1, 0, 0, 1}
			if x >= 5 {
				c = [4]float32{0, 1, 0, 1}
			}
			px[y*10+x] = c
		}
	}
	sel, st, _ := mustBuild(t, px, 10, 10, []SelSpec{{Kind: SelHueRange, HueCenter: 0}}, ModifySpec{})
	if st.Empty {
		t.Fatal("色相红一支什么都没选中")
	}
	if covAt(sel, 10, 7, 7) > 0.5 {
		t.Errorf("色相红把纯绿那一半也选中了：%v", covAt(sel, 10, 7, 7))
	}
	if covAt(sel, 10, 2, 2) < 0.5 {
		t.Errorf("色相红没选中纯红那一半：%v", covAt(sel, 10, 2, 2))
	}
	// 色调：高光区间只吃亮的那半（亮度按 Rec.601，夹具三通道同值）。
	lum := halfPx(10, 10, 1)
	sel, _, _ = mustBuild(t, lum, 10, 10,
		[]SelSpec{{Kind: SelToneRange, ToneLo: 200, ToneHi: 255, ToneFalloff: 10}}, ModifySpec{})
	if covAt(sel, 10, 2, 2) < 0.5 {
		t.Error("高光区间没选中白色那一半")
	}
	if covAt(sel, 10, 7, 7) > 0 {
		t.Error("高光区间选中了纯黑那一半")
	}
}

// TestBuildSelectionUnknownKindNamesList 认不出的种类报错，且错误文案里列出全部可选 kinds——
// 模型只有从错误里读到清单才可能改对参数。
func TestBuildSelectionUnknownKindNamesList(t *testing.T) {
	_, _, _, err := BuildSelection(grayPx(4, 4, 1), 4, 4, []SelSpec{{Kind: "lasso3d"}}, ModifySpec{})
	if err == nil || !strings.Contains(err.Error(), "lasso3d") {
		t.Fatalf("认不出的选区种类没点名它自己：%v", err)
	}
	for _, k := range []string{SelRect, SelEllipse, SelPolygon, SelLineRow, SelLineColumn, SelWand,
		SelColorRange, SelColorRangeSamples, SelColorRangeLab, SelHueRange, SelToneRange, SelInvert} {
		if !strings.Contains(selKindList, k) {
			t.Errorf("报错清单缺 %q", k)
		}
	}
}

// TestBuildSelectionModifyExpandContractBorder 三条形变半径的形状判据：
// 扩展只会加、收缩只会减、边界把中间掏空。三条各拿一枚 6×6 的框量格数与落位。
func TestBuildSelectionModifyExpandContractBorder(t *testing.T) {
	px := grayPx(20, 20, 1)
	box := []SelSpec{{Kind: SelRect, X: 5, Y: 5, W: 6, H: 6}}

	_, stBase, _ := mustBuild(t, px, 20, 20, box, ModifySpec{})
	if stBase.SelectedPixels != 36 {
		t.Fatalf("夹具本身就该是 36 格，拿到 %d", stBase.SelectedPixels)
	}

	sel, st, _ := mustBuild(t, px, 20, 20, box, ModifySpec{Expand: 1})
	if st.SelectedPixels != 64 || st.Bounds != [4]int32{4, 4, 12, 12} {
		t.Errorf("扩展 1 之后是 %v / %d 格，要 [4 4 12 12]/64 格", st.Bounds, st.SelectedPixels)
	}
	if covAt(sel, 20, 4, 4) == 0 {
		t.Error("扩展没能推到对角那一格")
	}

	sel, st, _ = mustBuild(t, px, 20, 20, box, ModifySpec{Contract: 1})
	if st.SelectedPixels >= 36 {
		t.Errorf("收缩 1 之后还是 %d 格（没往里收）", st.SelectedPixels)
	}
	if covAt(sel, 20, 5, 5) >= 0.5 {
		t.Errorf("收缩没能削掉框边上那一格：%v", covAt(sel, 20, 5, 5))
	}
	if covAt(sel, 20, 8, 8) != 1.0 {
		t.Errorf("收缩把中心也削没了：%v", covAt(sel, 20, 8, 8))
	}

	sel, st, _ = mustBuild(t, px, 20, 20, box, ModifySpec{Border: 2})
	if st.Empty {
		t.Fatal("边界形变回空掩码")
	}
	if covAt(sel, 20, 8, 8) != 0 {
		t.Errorf("Border 应当把框中间掏空，中心却是 %v", covAt(sel, 20, 8, 8))
	}
	if covAt(sel, 20, 6, 6) <= 0 {
		t.Errorf("Border 没在框边那一条上留带：%v", covAt(sel, 20, 6, 6))
	}
	if covAt(sel, 20, 12, 12) <= 0 {
		t.Error("Border 的带只朝内侧，没跨到外侧")
	}
}

// TestBuildSelectionContractToEmptyWarns 收缩过头把整块吃掉时留一条告警：
// 回执上「0 格选中」与「形变吃光了」是两件事，模型只从告警里看得出该减小半径。
func TestBuildSelectionContractToEmptyWarns(t *testing.T) {
	_, _, warns := mustBuild(t, grayPx(20, 20, 1), 20, 20,
		[]SelSpec{{Kind: SelRect, X: 5, Y: 5, W: 2, H: 2}}, ModifySpec{Contract: 9})
	if !strings.Contains(strings.Join(warns, "|"), "形变之后掩码空了") {
		t.Errorf("收缩到空没留告警：%v", warns)
	}
}

// TestBuildSelectionFeatherAndSmoothAreNamedNotSilent 羽化/平滑还没移植：
// 填了必须点名（含未移植的出处），且掩码按没填办。静默当 0 等于对模型说「羽化生效了」。
func TestBuildSelectionFeatherAndSmoothAreNamedNotSilent(t *testing.T) {
	px := grayPx(20, 20, 1)
	box := []SelSpec{{Kind: SelRect, X: 5, Y: 5, W: 6, H: 6}}
	base, _, _ := mustBuild(t, px, 20, 20, box, ModifySpec{})
	sel, _, warns := mustBuild(t, px, 20, 20, box, ModifySpec{Feather: 3, Smooth: 2})
	joined := strings.Join(warns, "|")
	if !strings.Contains(joined, "羽化") || !strings.Contains(joined, "selection_blur") {
		t.Errorf("羽化没点名（含未移植的出处）：%v", warns)
	}
	if !strings.Contains(joined, "平滑") {
		t.Errorf("平滑没点名：%v", warns)
	}
	for i := range sel.Cov {
		if sel.Cov[i] != base.Cov[i] {
			t.Fatalf("羽化/平滑虽然报了告警，却还是改了掩码（第 %d 格 %v ≠ %v）",
				i, sel.Cov[i], base.Cov[i])
		}
	}
	// 三条半径都是 0 时不该有「未生效」这类噪音。
	_, _, warns = mustBuild(t, px, 20, 20, box, ModifySpec{})
	for _, wd := range warns {
		if strings.Contains(wd, "未生效") {
			t.Errorf("没填半径却留了未生效告警：%s", wd)
		}
	}
}

// TestBuildSelectionNoSpecsIsAllBlack 一条选区都不给：掩码全空 + 点名。
// 这条与绘图那侧的「没选区＝整幅可画」是**相反**的口径，各有各的调用方，
// 所以两条都必须留在测试里，防止有人把它们「统一」掉。
func TestBuildSelectionNoSpecsIsAllBlack(t *testing.T) {
	sel, st, warns := mustBuild(t, grayPx(8, 8, 1), 8, 8, nil, ModifySpec{})
	if !st.Empty || st.Bounds != [4]int32{0, 0, 0, 0} {
		t.Errorf("空选区统计：%+v", st)
	}
	if !strings.Contains(strings.Join(warns, "|"), "一条选区都没给") {
		t.Errorf("没留告警：%v", warns)
	}
	for i, v := range sel.Cov {
		if v != 0 {
			t.Fatalf("第 %d 格覆盖率是 %v，要 0", i, v)
		}
	}
	if st.FullPixels != 64 {
		t.Errorf("FullPixels = %d，要 64", st.FullPixels)
	}
}

// TestSelectionStatsCoverageSum 统计三条口径：非零格数按「>0」而不是「过半」、
// CoverageSum 把半格算半、外接框含那圈半格。
//
// 夹具直接摆一张手工掩码（不走 fx 的形变），因为这里要量的就是 statsOf 自己的数。
func TestSelectionStatsCoverageSum(t *testing.T) {
	cov := make([]float32, 100)
	cov[5*10+5] = 1.0
	cov[6] = 0.25
	cov[3] = 0.0 // 恰好为 0：不算选中，也不进外接框
	st := statsOf(cov, 10, 10)
	if st.SelectedPixels != 2 {
		t.Errorf("SelectedPixels = %d，要 2（0 那一格不算）", st.SelectedPixels)
	}
	if st.CoverageSum != 1.25 {
		t.Errorf("CoverageSum = %v，要 1.25（半格按半算）", st.CoverageSum)
	}
	if st.Bounds != [4]int32{5, 0, 7, 6} {
		t.Errorf("外接框 = %v，要 [5 0 7 6]（含 (6,0) 那枚 0.25，不含 (3,0) 那枚 0）", st.Bounds)
	}
	if st.Empty || st.FullPixels != 100 {
		t.Errorf("Empty/FullPixels：%+v", st)
	}
	empty := statsOf(make([]float32, 100), 10, 10)
	if !empty.Empty || empty.Bounds != [4]int32{0, 0, 0, 0} {
		t.Errorf("全空掩码的统计：%+v", empty)
	}
}

// TestMaskSurfaceIsGrayscaleOpaque 掩码位图：r=g=b=覆盖率、alpha 恒 1，量化用本族那唯一一条
// 8 位折式（夹 0..1、×255、+0.5 截断）。0.5 因此是 128 而不是 127。
func TestMaskSurfaceIsGrayscaleOpaque(t *testing.T) {
	cov := []float32{0.5, 1.0, 0.0, 1.5}
	s := MaskSurface(cov, 2, 2)
	img := s.ToNRGBA()
	want := []uint8{128, 255, 0, 255}
	for i, w := range want {
		p := i * fx.ChanNum
		if img.Pix[p] != w || img.Pix[p+1] != w || img.Pix[p+2] != w {
			t.Errorf("第 %d 格的灰度是 (%d,%d,%d)，要 %d", i, img.Pix[p], img.Pix[p+1], img.Pix[p+2], w)
		}
		if img.Pix[p+3] != 255 {
			t.Errorf("第 %d 格的 alpha 是 %d，掩码位图必须不透明", i, img.Pix[p+3])
		}
	}
}

// TestBuildSelectionAreaIsWholeCanvas 返回的 Selection.Area 恒为整幅：
// 下游（画布工具与 image_draw）按下标当整幅掩码用，Area 带偏移就会读错行幅。
func TestBuildSelectionAreaIsWholeCanvas(t *testing.T) {
	sel, _, _ := mustBuild(t, grayPx(9, 7, 1), 9, 7,
		[]SelSpec{{Kind: SelRect, X: 2, Y: 2, W: 3, H: 3}}, ModifySpec{})
	if sel.Area != fx.NewRect(0, 0, 9, 7) {
		t.Errorf("Area = %v，要 (0,0)-(9,7)", sel.Area)
	}
}

// TestBuildSelectionMergedEmptyWithExpandStillSaysMerge 「两种空」的归因各归各的。
//
// 交选不相交＝合并那一步就空了；expand 只会加不会减，所以它绝不能进「形变吃光」那条判据。
// 归因写错不是无害的措辞问题：模型看到「收缩/边界把选区吃掉了」会去改 contract，
// 而真正该改的是那两个不相交的框。
func TestBuildSelectionMergedEmptyWithExpandStillSaysMerge(t *testing.T) {
	_, _, warns := mustBuild(t, grayPx(20, 20, 1), 20, 20,
		[]SelSpec{
			{Kind: SelRect, X: 1, Y: 1, W: 2, H: 2},
			{Kind: SelRect, X: 10, Y: 10, W: 2, H: 2, Mode: SelModeIntersect},
		}, ModifySpec{Expand: 3})
	ws := strings.Join(warns, "|")
	if !strings.Contains(ws, "合并之后是空的") {
		t.Errorf("不相交的交选必须归因到「合并就空」：%v", warns)
	}
	if strings.Contains(ws, "形变之后掩码空了") {
		t.Errorf("expand 参与不了「形变吃光」那条判据（它只会加），却报了形变：%v", warns)
	}
}
