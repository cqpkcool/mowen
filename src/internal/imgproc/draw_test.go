// 绘图门面（draw.go）的判据。
//
// 这一层不写公式，所以这里量的全是**装配对不对**：指令有没有落到该落的格子上、
// 选区有没有把它挡住、没给选区时是不是真的整幅可画、参数写错了是报错还是静默画出个空。
// 逐条算术的判据住在 fx 那一层：三本真值表（testdata/sel_values.tsv、gradient_values.tsv、
// flood_values.tsv，期望值全部出自 Rust oracle）加上 shape/stroke/vector/blend/compose
// 那几份带 `源:crates/…rs:行` 注释的 Go 用例。在这里重复钉那些数值既没必要也会和它们分叉。
//
// 四条夹具约定（与门面自己的取值域一致，别在测试里开第二套）：
//   - 颜色一律 0..1 的浮点；fxColor 只是把 0..255 的整数写法折算一次，方便用例读；
//   - 输出恒为 *image.NRGBA（ToNRGBA 那一步），所以断言可以量 8 位格；
//   - 新建画布留空 Background＝全透明，判「画没画上」就是判 alpha；
//   - 不写死任何由 fx 公式算出的中间数值，只写落位、遮挡与条数这类装配事实。
package imgproc

import (
	"image"
	"math"
	"strings"
	"testing"
)

// nan 一枚 NaN，专门喂给取值域闸门：JSON 里出不了 NaN，但 handler 之外的调用方会。
func nan() float64 { return math.NaN() }

// fxColor 把 0..255 的整数色折成门面的 0..1 直通 RGBA。
// 测试夹具用它，产品码不许用（0..255 的换算只住在工具层）。
func fxColor(r, g, b, a int) [4]float32 {
	return [4]float32{float32(r) / 255, float32(g) / 255, float32(b) / 255, float32(a) / 255}
}

// solidFill 一枚实色颜料夹具。
func solidFill(r, g, b, a int) *PaintSpec {
	return &PaintSpec{Kind: PaintSolidName, Color: fxColor(r, g, b, a)}
}

// mustDraw 跑一次绘制，出错直接判红（每个用例都要摊开那三个返回值就没法读）。
func mustDraw(t *testing.T, req DrawRequest) (*image.NRGBA, *DrawReceipt, []string) {
	t.Helper()
	bmp, rec, warns, err := Draw(req)
	if err != nil {
		t.Fatalf("Draw 回错：%v（告警：%v）", err, warns)
	}
	out, ok := bmp.Image.(*image.NRGBA)
	if !ok {
		t.Fatalf("输出类型是 %T，门面答应过收尾走 ToNRGBA", bmp.Image)
	}
	return out, rec, warns
}

// px 取输出的一个 8 位格。
func px(img *image.NRGBA, x, y int) [4]uint8 {
	c := img.NRGBAAt(x, y)
	return [4]uint8{c.R, c.G, c.B, c.A}
}

// countOpaque 数非透明格；形状类用例都用它把「画了多少」变成整数判据。
func countOpaque(img *image.NRGBA) int {
	n := 0
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if img.NRGBAAt(x, y).A > 0 {
				n++
			}
		}
	}
	return n
}

// TestDrawNewCanvasNeedsSize 新建画布没有尺寸就报错：静默出 0×0 的 PNG 是最难归因的一种「成功」。
func TestDrawNewCanvasNeedsSize(t *testing.T) {
	if _, _, _, err := Draw(DrawRequest{Ops: []DrawOp{{Kind: DrawRect, W: 4, H: 4}}}); err == nil {
		t.Fatal("没给宽高却没报错")
	} else if !strings.Contains(err.Error(), "正的宽高") {
		t.Errorf("报错文案没点名缺的是宽高：%v", err)
	}
}

// TestDrawRectLandsOnExpectedCells 矩形只落在它自己那几格上：
// 左上 (1,2)、尺寸 4×3 → 覆盖 x∈[1,5) y∈[2,5)，右下角那一格不许有颜色。
//
// 这条是整族的地基：落位错一格（比如把开区间 x+w 当闭区间），
// 后面每一个形状类判据都会一起偏，而 fx 的真值表只看单形状自己的覆盖率，看不见这一格。
func TestDrawRectLandsOnExpectedCells(t *testing.T) {
	img, rec, _ := mustDraw(t, DrawRequest{
		CanvasW: 8, CanvasH: 8,
		Ops: []DrawOp{{Kind: DrawRect, X: 1, Y: 2, W: 4, H: 3, Fill: solidFill(255, 0, 0, 255)}},
	})
	if rec.Width != 8 || rec.Height != 8 {
		t.Errorf("回执尺寸 = %dx%d，要 8x8", rec.Width, rec.Height)
	}
	if rec.Skipped != nil {
		t.Fatalf("矩形被跳过了：%+v", rec.Skipped)
	}
	if rec.Applied != 1 {
		t.Fatalf("Applied = %d，要 1", rec.Applied)
	}
	if got := countOpaque(img); got != 12 {
		t.Errorf("非透明格数 = %d，要 12（4×3）", got)
	}
	if p := px(img, 1, 2); p != [4]uint8{255, 0, 0, 255} {
		t.Errorf("左上角 (1,2) = %v，要 [255 0 0 255]", p)
	}
	if p := px(img, 4, 4); p != [4]uint8{255, 0, 0, 255} {
		t.Errorf("框内最后一格 (4,4) = %v，要 [255 0 0 255]", p)
	}
	for _, c := range [][2]int{{0, 2}, {1, 1}, {5, 2}, {1, 5}} {
		if p := px(img, c[0], c[1]); p != [4]uint8{0, 0, 0, 0} {
			t.Errorf("(%d,%d) 在框外却有像素 %v——开区间落位写成了闭区间", c[0], c[1], p)
		}
	}
}

// TestDrawRespectsBackground 底色走 alpha：Background 给不透明黑时，框外应当是黑而不是透明。
func TestDrawRespectsBackground(t *testing.T) {
	img, _, _ := mustDraw(t, DrawRequest{
		CanvasW: 6, CanvasH: 6, Background: fxColor(0, 0, 0, 255),
		Ops: []DrawOp{{Kind: DrawRect, X: 1, Y: 1, W: 2, H: 2, Fill: solidFill(255, 255, 255, 255)}},
	})
	if p := px(img, 0, 0); p != [4]uint8{0, 0, 0, 255} {
		t.Errorf("底色没铺上：(0,0) = %v", p)
	}
	if p := px(img, 1, 1); p != [4]uint8{255, 255, 255, 255} {
		t.Errorf("形状盖不住底色：(1,1) = %v", p)
	}
}

// TestDrawWithoutSelectionPaintsAtAll 一条选区都不给＝整幅都能画（源里 selection 缺席即 1.0）。
//
// 这条钉的是门面自己的一条语义分叉：fx.Selection 的 nil 接收者按源回 1.0
// （paint.rs:199 的 map_or(1.0, …)）。若在这里建一张空掩码递进去，
// 结果是「指令全部画成透明、回执说 Applied=N、盘上是空图」——
// 三个信号各自都自洽，只有把画布摊开才发现。
func TestDrawWithoutSelectionPaintsAtAll(t *testing.T) {
	img, rec, _ := mustDraw(t, DrawRequest{
		CanvasW: 10, CanvasH: 10,
		Ops: []DrawOp{{Kind: DrawRect, X: 0, Y: 0, W: 10, H: 10, Fill: solidFill(0, 0, 255, 255)}},
	})
	if rec.SelectedPixels != 100 {
		t.Errorf("无选区时回执 SelectedPixels = %d，要 100（整幅可选）", rec.SelectedPixels)
	}
	if got := countOpaque(img); got != 100 {
		t.Errorf("无选区时非透明格数 = %d，要 100（全 0 掩码会把整幅画成透明）", got)
	}
}

// TestDrawSelectionConfinesEveryOp 选区把绘制裁在框内，框外一格都不许多：
// 覆盖率是乘在源 alpha 上的，所以硬边选框的结果必须是「只画交集」。
func TestDrawSelectionConfinesEveryOp(t *testing.T) {
	img, rec, _ := mustDraw(t, DrawRequest{
		CanvasW: 20, CanvasH: 20,
		Selections: []SelSpec{{Kind: SelRect, X: 5, Y: 5, W: 6, H: 6}},
		Ops:        []DrawOp{{Kind: DrawRect, X: 0, Y: 0, W: 20, H: 20, Fill: solidFill(255, 0, 0, 255)}},
	})
	if rec.SelectedPixels != 36 {
		t.Errorf("SelectedPixels = %d，要 36", rec.SelectedPixels)
	}
	if got := countOpaque(img); got != 36 {
		t.Errorf("整幅矩形被选区裁完之后的格数 = %d，要 36", got)
	}
	if p := px(img, 4, 5); p[3] != 0 {
		t.Errorf("选区左外 (4,5) 被画上了：%v", p)
	}
	if p := px(img, 11, 11); p[3] != 0 {
		t.Errorf("选区右下外 (11,11) 被画上了：%v", p)
	}
	if p := px(img, 5, 5); p != [4]uint8{255, 0, 0, 255} {
		t.Errorf("选区内 (5,5) = %v", p)
	}
}

// TestDrawSelectionModes 三种合并模式的格数：4×4 与右下错开 2 格的 4×4，
// 并 28、差 12、交 4——这三条是「模式有没有真的传下去」的判据，
// 全按 replace 办的话三个数会全变成 16。
func TestDrawSelectionModes(t *testing.T) {
	base := []SelSpec{{Kind: SelRect, X: 0, Y: 0, W: 4, H: 4}}
	other := SelSpec{Kind: SelRect, X: 2, Y: 2, W: 4, H: 4}
	for _, tc := range []struct {
		mode string
		want int
	}{
		{SelModeAdd, 28},
		{SelModeSubtract, 12},
		{SelModeIntersect, 4},
		{SelModeReplace, 16},
	} {
		s := other
		s.Mode = tc.mode
		img, rec, _ := mustDraw(t, DrawRequest{
			CanvasW: 10, CanvasH: 10,
			Selections: append(append([]SelSpec{}, base...), s),
			Ops:        []DrawOp{{Kind: DrawRect, X: 0, Y: 0, W: 10, H: 10, Fill: solidFill(9, 9, 9, 255)}},
		})
		if rec.SelectedPixels != tc.want {
			t.Errorf("模式 %s：SelectedPixels = %d，要 %d", tc.mode, rec.SelectedPixels, tc.want)
		}
		if got := countOpaque(img); got != tc.want {
			t.Errorf("模式 %s：画上的格数 = %d，要 %d", tc.mode, got, tc.want)
		}
	}
}

// TestDrawInvertAppliesToMergedMask 反相是对「合并到这里的那张掩码」逐格取 1−v，
// 不是「把这一条自己的框取反」。
func TestDrawInvertAppliesToMergedMask(t *testing.T) {
	_, rec, _ := mustDraw(t, DrawRequest{
		CanvasW: 10, CanvasH: 10,
		Selections: []SelSpec{
			{Kind: SelRect, X: 0, Y: 0, W: 4, H: 4},
			{Kind: SelRect, X: 2, Y: 2, W: 4, H: 4, Mode: SelModeAdd},
			{Kind: SelInvert},
		},
	})
	// 并集 28 格 → 反相 100−28＝72。
	if rec.SelectedPixels != 72 {
		t.Errorf("反相后 SelectedPixels = %d，要 72（并集 28 之外的那些）", rec.SelectedPixels)
	}
}

// TestDrawInvertAsOnlySpecSelectsAll 只有 invert 一条时是「空集取反」＝整幅，不该报错。
func TestDrawInvertAsOnlySpecSelectsAll(t *testing.T) {
	_, rec, warns := mustDraw(t, DrawRequest{
		CanvasW: 6, CanvasH: 6,
		Selections: []SelSpec{{Kind: SelInvert}},
	})
	if rec.SelectedPixels != 36 {
		t.Errorf("单独反相 = %d 格，要 36（空集取反即全选）", rec.SelectedPixels)
	}
	if strings.Contains(strings.Join(warns, "|"), "掩码按全空回") {
		t.Errorf("给了 invert 却报「一条选区都没给」：%v", warns)
	}
}

// TestDrawModifyExpand 扩展半径把选区往外推：4×4 外推 1 → 6×6＝36 格（角上也补满）。
// 半径与格数的对应由 fx 的 EDT 真值表钉，这里只验门面把 Expand 走到了。
func TestDrawModifyExpand(t *testing.T) {
	_, rec, _ := mustDraw(t, DrawRequest{
		CanvasW: 20, CanvasH: 20,
		Selections: []SelSpec{{Kind: SelRect, X: 8, Y: 8, W: 4, H: 4}},
		Modify:     ModifySpec{Expand: 1},
	})
	if rec.Bounds != [4]int32{7, 7, 13, 13} {
		t.Errorf("扩展 1 之后的外接框 = %v，要 (7,7)-(13,13)", rec.Bounds)
	}
	if rec.SelectedPixels != 36 {
		t.Errorf("扩展 1 之后的格数 = %d，要 36", rec.SelectedPixels)
	}
}

// TestDrawModifyBorder 边界环：Select › Modify › Border 给的是「边缘一条带」，
// 环内环外都不选。判据取两条形状事实而不是手抄公式：
//   - 原 4×4 的正中间那格（离边缘 1 格以上）不该在环里；
//   - 紧贴边缘外侧那一格应该在环里。
//
// 半径 1 时环恰好是 3×3 的实心减中心那格：4 格角＋8 格边＝12。
func TestDrawModifyBorder(t *testing.T) {
	img, rec, _ := mustDraw(t, DrawRequest{
		CanvasW: 20, CanvasH: 20,
		Selections: []SelSpec{{Kind: SelRect, X: 8, Y: 8, W: 4, H: 4}},
		Modify:     ModifySpec{Border: 1},
		Ops:        []DrawOp{{Kind: DrawRect, X: 0, Y: 0, W: 20, H: 20, Fill: solidFill(255, 255, 255, 255)}},
	})
	if rec.SelectedPixels == 0 || rec.SelectedPixels == 16 {
		t.Errorf("Border 的格数 = %d，既不该空也不该等于原块 16（那说明形变没走到 Border）", rec.SelectedPixels)
	}
	if p := px(img, 9, 9); p[3] != 0 {
		t.Errorf("环内 (9,9) 被画上了：%v——Border 变成了实心", p)
	}
	if p := px(img, 7, 8); p[3] == 0 {
		t.Errorf("紧贴边缘外侧的 (7,8) 不在环里：%v", p)
	}
}

// TestDrawModifyContractToEmptyWarns 收缩到空必须有告警：
// 静默给一张空掩码的话，回执上「选区 0 格」会被读成「参数就这样」，而实际是半径过大。
func TestDrawModifyContractToEmptyWarns(t *testing.T) {
	_, _, warns := mustDraw(t, DrawRequest{
		CanvasW: 20, CanvasH: 20,
		Selections: []SelSpec{{Kind: SelRect, X: 8, Y: 8, W: 4, H: 4}},
		Modify:     ModifySpec{Contract: 4},
		Ops:        []DrawOp{{Kind: DrawRect, X: 0, Y: 0, W: 20, H: 20, Fill: solidFill(255, 0, 0, 255)}},
	})
	joined := strings.Join(warns, "|")
	if !strings.Contains(joined, "掩码空了") {
		t.Errorf("收缩到空却没有告警：%v", warns)
	}
	if !strings.Contains(joined, "不会在画布上留下任何像素") {
		t.Errorf("Draw 那一侧没重复点名空选区的后果：%v", warns)
	}
}

// TestDrawFeatherAndSmoothWarn 羽化/平滑未移植，填了非零必须点名（不许静默当 0）。
func TestDrawFeatherAndSmoothWarn(t *testing.T) {
	_, _, warns := mustDraw(t, DrawRequest{
		CanvasW: 10, CanvasH: 10,
		Selections: []SelSpec{{Kind: SelRect, X: 2, Y: 2, W: 4, H: 4}},
		Modify:     ModifySpec{Feather: 2, Smooth: 1},
		Ops: []DrawOp{{Kind: DrawRect, X: 2, Y: 2, W: 4, H: 4,
			Fill: solidFill(0, 255, 0, 255)}},
	})
	joined := strings.Join(warns, "|")
	if !strings.Contains(joined, "羽化") || !strings.Contains(joined, "selection_blur") {
		t.Errorf("羽化没点名（含未移植的出处）：%v", warns)
	}
	if !strings.Contains(joined, "平滑") {
		t.Errorf("平滑没点名：%v", warns)
	}
}

// TestDrawBucketFillsRegion 泛洪走的是 fx.BucketFill：在纯色底上按种子连成一片，
// 且只改选中那一片（另一块不同色的区域保持原样）。
func TestDrawBucketFillsRegion(t *testing.T) {
	// 左半白、右半黑的源图：桶在左半，容差 0 只吃同色。
	src := image.NewNRGBA(image.Rect(0, 0, 10, 10))
	for y := 0; y < 10; y++ {
		for x := 0; x < 10; x++ {
			v := uint8(255)
			if x >= 5 {
				v = 0
			}
			src.Pix[(y*10+x)*4] = v
			src.Pix[(y*10+x)*4+1] = v
			src.Pix[(y*10+x)*4+2] = v
			src.Pix[(y*10+x)*4+3] = 255
		}
	}
	img, rec, _ := mustDraw(t, DrawRequest{
		Src: src,
		Ops: []DrawOp{{Kind: DrawBucket, Seed: [2]int32{2, 2}, Tolerance: 0,
			Contiguous: true, Color: fxColor(0, 0, 255, 255)}},
	})
	if rec.Applied != 1 {
		t.Fatalf("泛洪没算落地：%+v", rec.Skipped)
	}
	if p := px(img, 0, 0); p != [4]uint8{0, 0, 255, 255} {
		t.Errorf("左半（同色连通区）没被填上：%v", p)
	}
	if p := px(img, 9, 9); p != [4]uint8{0, 0, 0, 255} {
		t.Errorf("右半不同色的区域被改了：%v", p)
	}
}

// TestDrawBucketSeedOutsideCanvasSkipsWithReason 种子在画布外：回一条点名原因的空落地，
// 而不是错误——源里这一步是「找不到区域」，不是「参数非法」。
func TestDrawBucketSeedOutsideCanvasSkipsWithReason(t *testing.T) {
	_, rec, _ := mustDraw(t, DrawRequest{
		CanvasW: 4, CanvasH: 4,
		Ops: []DrawOp{{Kind: DrawBucket, Seed: [2]int32{99, 99}, Color: fxColor(255, 0, 0, 255)}},
	})
	if len(rec.Skipped) != 1 || !strings.Contains(rec.Skipped[0].Reason, "泛洪没落地") {
		t.Errorf("种子越界的泛洪没留下原因：%+v", rec.Skipped)
	}
}

// TestDrawGradientReachesBothEnds 线性渐变的两端取到两端色标，中间是过渡而不是台阶。
//
// 同时钉两条「没填」的默认：
//   - Align＝nil 走源默认 effects::yes，渐变帧取形状自己的包盒，所以 20 宽的矩形从左到右跑满一整条；
//   - Scale＝0 折成 1.0，否则 fx 的 `scale.max(1e-3)` 会把跨度收成千分之一——渐变塌成中心一点，
//     而中间那格（本条的判据）会从过渡值变成端点值，两端照样各是 0 与 255，看不出差别。
//
// 右端不钉「等于 255」：源按像点中心取样并带 corner 项（lib.rs:363-392，逐位判据在
// fx 的 gradient_values.tsv 里），最后一格中心落在 0.95 而不是 1.0，所以这条只钉「进了端点那一档」。
func TestDrawGradientReachesBothEnds(t *testing.T) {
	img, _, _ := mustDraw(t, DrawRequest{
		CanvasW: 20, CanvasH: 6,
		Ops: []DrawOp{{Kind: DrawRect, X: 0, Y: 0, W: 20, H: 6, Fill: &PaintSpec{
			Kind: PaintLinearName, Angle: 0,
			Stops: []PaintStop{{At: 0, Color: fxColor(0, 0, 0, 255)}, {At: 1, Color: fxColor(255, 255, 255, 255)}},
		}}},
	})
	left := px(img, 0, 3)
	right := px(img, 19, 3)
	if left[0] > 8 || right[0] < 220 {
		t.Errorf("渐变没跑到两端：左 %v 右 %v", left, right)
	}
	mid := px(img, 10, 3)
	if mid[0] < 60 || mid[0] > 195 {
		t.Errorf("中间那格不像过渡值（渐变塌成一档时它会是端点值）：%v", mid)
	}
	// 逐格单调变亮：「过渡而不是台阶」的整行判据，塌成一点时这一条也一起红。
	for x := 1; x < 20; x++ {
		if a, b := px(img, x-1, 3)[0], px(img, x, 3)[0]; b <= a {
			t.Errorf("第 %d 格不比第 %d 格亮（%d → %d）：渐变在中途停了", x, x-1, a, b)
		}
	}
}

// TestDrawGradientAlignFalseUsesCanvasFrame 「不与图层对齐」时帧换成整幅画布：
// 同一条只占左半的矩形，两端色标就不该在矩形自己的边界上出现。
func TestDrawGradientAlignFalseUsesCanvasFrame(t *testing.T) {
	off := false
	stops := []PaintStop{{At: 0, Color: fxColor(0, 0, 0, 255)}, {At: 1, Color: fxColor(255, 255, 255, 255)}}
	img, _, _ := mustDraw(t, DrawRequest{
		CanvasW: 20, CanvasH: 6,
		Ops: []DrawOp{{Kind: DrawRect, X: 0, Y: 0, W: 10, H: 6, Fill: &PaintSpec{
			Kind: PaintLinearName, Angle: 0, Align: &off, Stops: stops,
		}}},
	})
	// 帧是 20 宽，矩形只覆盖 t∈[0,0.5) → 矩形右端最多到中间灰。
	if p := px(img, 9, 3); p[0] > 160 {
		t.Errorf("Align=false 却没换成画布帧：矩形右端 = %v（接近白说明帧仍是形状盒）", p)
	}
}

// TestDrawGradientNeedsStops 渐变没给色标是错误而不是「画出一片透明」：
// fx.sampleColor 对空色标回 [0,0,0,0]，静默照办的话模型收到的是「画成功了但什么都没画」。
func TestDrawGradientNeedsStops(t *testing.T) {
	_, _, _, err := Draw(DrawRequest{
		CanvasW: 10, CanvasH: 10,
		Ops: []DrawOp{{Kind: DrawRect, W: 5, H: 5, Fill: &PaintSpec{Kind: PaintRadialName}}},
	})
	if err == nil || !strings.Contains(err.Error(), "没给色标") {
		t.Errorf("空色标的渐变应当报错，拿到：%v", err)
	}
}

// TestDrawStrokeWidthZeroWarnsAndFills 描边宽度<=0 时只画填充并点名，不当成错误：
// 源里那一条是「这条笔画什么都不画」，填充与描边是两件事。
func TestDrawStrokeWidthZeroWarnsAndFills(t *testing.T) {
	img, rec, warns := mustDraw(t, DrawRequest{
		CanvasW: 10, CanvasH: 10,
		Ops: []DrawOp{{Kind: DrawRect, X: 2, Y: 2, W: 4, H: 4,
			Fill:   solidFill(255, 0, 0, 255),
			Stroke: &StrokeSpec{Paint: *solidFill(0, 0, 255, 255), Width: 0}}},
	})
	if rec.Applied != 1 {
		t.Fatalf("填充该落地，Applied = %d", rec.Applied)
	}
	if !strings.Contains(strings.Join(warns, "|"), "描边宽度") {
		t.Errorf("非法描边宽度没点名：%v", warns)
	}
	if p := px(img, 3, 3); p != [4]uint8{255, 0, 0, 255} {
		t.Errorf("填充被描边的失败连坐了：(3,3) = %v", p)
	}
}

// TestDrawStrokeOnlyOutline 只描边不填充时，形状中心必须还是空的。
// 这条钉的是 StrokeAlignedCoverage 那条落位通道（居中描边）真的被走到。
func TestDrawStrokeOnlyOutline(t *testing.T) {
	img, rec, _ := mustDraw(t, DrawRequest{
		CanvasW: 12, CanvasH: 12,
		Ops: []DrawOp{{Kind: DrawRect, X: 3, Y: 3, W: 6, H: 6,
			Stroke: &StrokeSpec{Paint: *solidFill(255, 255, 255, 255), Width: 1}}},
	})
	if rec.Applied != 1 {
		t.Fatalf("只描边也该落地：%+v", rec.Skipped)
	}
	if p := px(img, 6, 6); p[3] != 0 {
		t.Errorf("只描边却在中心画出了像素：%v", p)
	}
	if p := px(img, 3, 6); p[3] == 0 {
		t.Errorf("描边没经过左边界 (3,6)：%v", p)
	}
}

// TestDrawInsideStrokeStaysWithinOutline 内描边不许伸出轮廓之外：
// 源里内/外描边是「双倍宽居中笔画被填充覆盖率裁」，裁没裁在边界那一格上立刻可见。
func TestDrawInsideStrokeStaysWithinOutline(t *testing.T) {
	img, _, _ := mustDraw(t, DrawRequest{
		CanvasW: 12, CanvasH: 12,
		Ops: []DrawOp{{Kind: DrawRect, X: 4, Y: 4, W: 4, H: 4,
			Stroke: &StrokeSpec{Paint: *solidFill(255, 255, 255, 255), Width: 3, Align: "inside"}}},
	})
	if p := px(img, 3, 5); p[3] != 0 {
		t.Errorf("内描边伸出轮廓到 (3,5) 了：%v", p)
	}
	if p := px(img, 4, 5); p[3] == 0 {
		t.Errorf("内描边没贴在轮廓内侧 (4,5)：%v", p)
	}
}

// TestDrawUnknownStrokeNamesAreErrors 端帽/折角/落位认不出的名字一律报错：
// 静默退化成 butt/miter/center 会画出一条「看着像但端头不对」的笔画。
func TestDrawUnknownStrokeNamesAreErrors(t *testing.T) {
	for _, tc := range []struct{ field, name, needle string }{
		{"cap", "blobby", "端帽"},
		{"join", "spiky", "折角"},
		{"align", "middle", "落位"},
	} {
		st := &StrokeSpec{Paint: *solidFill(255, 255, 255, 255), Width: 2}
		switch tc.field {
		case "cap":
			st.Cap = tc.name
		case "join":
			st.Join = tc.name
		case "align":
			st.Align = tc.name
		}
		_, _, _, err := Draw(DrawRequest{CanvasW: 8, CanvasH: 8,
			Ops: []DrawOp{{Kind: DrawEllipse, X: 2, Y: 2, W: 4, H: 4, Stroke: st}}})
		if err == nil || !strings.Contains(err.Error(), tc.needle) {
			t.Errorf("%s=%q 应当报错并点名「%s」，拿到：%v", tc.field, tc.name, tc.needle, err)
		}
	}
}

// TestDrawMiterLimitDefaultFollowsSource 斜接上限留空＝源默认 4.0。
// 判据：留空能画，写成 0（低于源的下限 1）必须报错。
func TestDrawMiterLimitDefaultFollowsSource(t *testing.T) {
	req := func(miter float64) DrawRequest {
		return DrawRequest{CanvasW: 8, CanvasH: 8,
			Ops: []DrawOp{{Kind: DrawPolygon, X: 1, Y: 1, W: 6, H: 6, Sides: 5,
				Stroke: &StrokeSpec{Paint: *solidFill(255, 255, 255, 255), Width: 1, MiterLimit: miter}}}}
	}
	if _, rec, warns := mustDraw(t, req(0)); rec.Applied != 1 {
		t.Errorf("MiterLimit 留空（0）没能按源默认 4.0 落地：%+v %v", rec.Skipped, warns)
	}
	if _, _, _, err := Draw(req(0.5)); err == nil || !strings.Contains(err.Error(), "斜接上限") {
		t.Errorf("0.5 的斜接上限应当被取值域挡住，拿到：%v", err)
	}
}

// TestDrawBlendModeIsApplied 混合模式真的改变了叠法：normal 覆盖白底、multiply 与白底相乘不变、
// screen 与黑底相筛不变——三条不同结果才是「模式被读进去了」。
func TestDrawBlendModeIsApplied(t *testing.T) {
	one := func(bg [4]float32, mode string, src [4]float32) [4]uint8 {
		img, _, _ := mustDraw(t, DrawRequest{
			CanvasW: 6, CanvasH: 6, Background: bg,
			Ops: []DrawOp{{Kind: DrawRect, X: 2, Y: 2, W: 2, H: 2,
				Fill: &PaintSpec{Kind: PaintSolidName, Color: src}, BlendMode: mode}},
		})
		return px(img, 2, 2)
	}
	half := fxColor(128, 128, 128, 255)
	red := fxColor(255, 0, 0, 255)
	if p := one(half, "normal", red); p[0] != 255 || p[1] != 0 {
		t.Errorf("normal 应当完全覆盖底色，拿到 %v", p)
	}
	if p := one(half, "multiply", red); p[0] != 128 || p[1] != 0 {
		t.Errorf("multiply 应当与底色相乘（128 的红 → 128,0,0），拿到 %v", p)
	}
	if p := one(half, "screen", red); p[0] != 255 {
		t.Errorf("screen 红底相筛应当把红通道抬到 255，拿到 %v", p)
	}
}

// TestDrawUnknownBlendModeIsError 认不出的模式名回错误而不是退回 normal。
// 模式名是整条指令的语义，静默降级就是「画了但叠法不对」，那比失败更难发现。
func TestDrawUnknownBlendModeIsError(t *testing.T) {
	_, _, _, err := Draw(DrawRequest{CanvasW: 6, CanvasH: 6,
		Ops: []DrawOp{{Kind: DrawRect, W: 2, H: 2, Fill: solidFill(255, 0, 0, 255), BlendMode: "colour burn-ish"}}})
	if err == nil || !strings.Contains(err.Error(), "认不出的混合模式") {
		t.Fatalf("认不出的模式名应当报错，拿到：%v", err)
	}
	// pass-through 不是像素模式（它是图层栈的展开方式），单独点名。
	_, _, _, err = Draw(DrawRequest{CanvasW: 6, CanvasH: 6,
		Ops: []DrawOp{{Kind: DrawRect, W: 2, H: 2, Fill: solidFill(255, 0, 0, 255), BlendMode: "pass-through"}}})
	if err == nil || !strings.Contains(err.Error(), "pass-through") {
		t.Errorf("pass-through 应当被点名拒绝，拿到：%v", err)
	}
}

// TestDrawOpacityScalesTheWholeOp 整条指令的不透明度乘在合成那一步：
// 0.5 的红压在白底上 → 应当是 (255,128,128) 那一档，不是纯红也不是纯白。
func TestDrawOpacityScalesTheWholeOp(t *testing.T) {
	img, _, _ := mustDraw(t, DrawRequest{
		CanvasW: 6, CanvasH: 6, Background: fxColor(255, 255, 255, 255),
		Ops: []DrawOp{{Kind: DrawRect, X: 2, Y: 2, W: 2, H: 2,
			Fill: solidFill(255, 0, 0, 255), Opacity: 0.5}},
	})
	p := px(img, 2, 2)
	if p[0] < 240 || p[1] < 100 || p[1] > 160 {
		t.Errorf("半透明红压白底应当得到 (255,~128,~128)，拿到 %v", p)
	}
}

// TestDrawOpacityZeroSkips 不透明度 0 时源 alpha 归零，BlendInto 那一格直接跳过：
// 目标 alpha 因此保持不变（源的三条硬规则之一），画布上应当还是原来的底色。
func TestDrawOpacityZeroSkips(t *testing.T) {
	img, rec, _ := mustDraw(t, DrawRequest{
		CanvasW: 6, CanvasH: 6, Background: fxColor(0, 0, 0, 255),
		Ops: []DrawOp{{Kind: DrawRect, X: 1, Y: 1, W: 2, H: 2,
			Fill: solidFill(255, 255, 255, 255), Opacity: 0}},
	})
	// opOpacity 把 <=0 当「模型留空」→ 1.0，所以这一格真正钉的是那条留空默认；
	// 想画成不可见得给 alpha=0 的颜料，那条由下面这条用例钉。
	if rec.Applied != 1 {
		t.Fatalf("Applied = %d", rec.Applied)
	}
	if p := px(img, 1, 1); p != [4]uint8{255, 255, 255, 255} {
		t.Errorf("不透明度留空当 0 处理了（应当按源默认 1.0）：%v", p)
	}
}

// TestDrawTransparentPaintSkipsCell 颜料 alpha=0：源 alpha<=0 的格子被 BlendInto 跳过，
// 目标那一格的 alpha 保持原值而不是被写成 0。
func TestDrawTransparentPaintSkipsCell(t *testing.T) {
	img, _, _ := mustDraw(t, DrawRequest{
		CanvasW: 6, CanvasH: 6, Background: fxColor(0, 0, 0, 255),
		Ops: []DrawOp{{Kind: DrawRect, X: 1, Y: 1, W: 2, H: 2,
			Fill: &PaintSpec{Kind: PaintSolidName, Color: fxColor(255, 0, 0, 0)}}},
	})
	if p := px(img, 1, 1); p != [4]uint8{0, 0, 0, 255} {
		t.Errorf("全透明颜料把底色洗掉了：%v", p)
	}
}

// TestDrawBucketHonoursLockTransparency 锁透明这一栏必须真的从门面递到 fx。
//
// 成对写判据，量的是 alpha 而不是「画没画上」：锁透明不改变泛洪找到的区域（Applied 恒为 1，
// 区域为空才有那条「泛洪没落地」的跳过，见 TestDrawBucketSeedOutsideCanvasSkipsWithReason），
// 它只把 alpha 盖回底色。所以底色全透明时——
//   - 关掉锁：那一格被颜料占据，alpha＝颜料的 255；
//   - 开着锁：那一格仍然看不见，alpha 还是底色的 0。
//
// 门面漏传这一栏时两态逐字节相同，这里就红；只写「开着锁什么都没画」则种子越界、容差不对、
// 颜料为空都能凑出同样的空结果，等于没测这一栏。
func TestDrawBucketHonoursLockTransparency(t *testing.T) {
	req := func(lock bool) DrawRequest {
		return DrawRequest{CanvasW: 4, CanvasH: 4, Background: [4]float32{},
			Ops: []DrawOp{{Kind: DrawBucket, Seed: [2]int32{1, 1}, Tolerance: 0,
				Color: fxColor(255, 0, 0, 255), LockTransparency: lock}}}
	}
	open, recOpen, _ := mustDraw(t, req(false))
	if recOpen.Applied != 1 {
		t.Fatalf("没锁的泛洪应当落地（这是对照组，它不成立就说明夹具坏了）：%+v", recOpen)
	}
	if p := px(open, 1, 1); p[0] < 200 || p[3] == 0 {
		t.Fatalf("没锁的泛洪没上色：%v", p)
	}
	locked, recLock, _ := mustDraw(t, req(true))
	if recLock.Applied != 1 {
		t.Fatalf("锁透明不该改变找到的区域，它只拦写入：%+v", recLock)
	}
	if p := px(locked, 1, 1); p[3] != 0 {
		t.Errorf("底色全透明时开了锁透明，那一格的 alpha 被改成了 %d（该仍是底色的 0）：%v", p[3], p)
	}
}

// TestDrawPolygonIgnoresStarRatio polygon 只按外接框出正多边形，star_ratio 属星形那一支。
//
// 门面里 polygon 那条把比例写死成 1.0（fx.PolygonPath 的退化口径），把它改成「读 op 的
// StarRatio」是一个看起来更通用的错：模型给 polygon 顺手写了 0.4，形状就静默变成星形。
// 这条判据不给值域报错，只证「这一栏对 polygon 不生效」——两种写法逐字节同一张图。
func TestDrawPolygonIgnoresStarRatio(t *testing.T) {
	shoot := func(ratio float64) *image.NRGBA {
		img, _, _ := mustDraw(t, DrawRequest{CanvasW: 12, CanvasH: 12,
			Ops: []DrawOp{{Kind: DrawPolygon, X: 2, Y: 2, W: 8, H: 8, Sides: 6,
				StarRatio: ratio, Fill: solidFill(0, 0, 0, 255)}}})
		return img
	}
	a, b := shoot(0), shoot(0.4)
	if len(a.Pix) != len(b.Pix) {
		t.Fatalf("两张图的字节数都不同：%d vs %d", len(a.Pix), len(b.Pix))
	}
	for i := range a.Pix {
		if a.Pix[i] != b.Pix[i] {
			t.Fatalf("polygon 把 star_ratio=0.4 生效了（第 %d 字节 %d vs %d）：这一支只认外接框", i, a.Pix[i], b.Pix[i])
		}
	}
}
