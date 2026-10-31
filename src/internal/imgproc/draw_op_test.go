// 绘图门面判据的第二片：叠图指令、账面（applied/skipped）与「旋钮下递到 fx」那三组。
//
// 与 draw_test.go 的分工：那一片量画布、选区约束、形变、泛洪、渐变、描边、混合与不透明度；
// 这一片量 ops 数组本身的可信度——没落地的指令必须逐条点名（只回「画了 3 笔」而实际 2 笔
// 是最贵的错，模型会照着假数继续往下走），以及 reverse/dither/opacity_stops/midpoints/offset/
// scale/angle 这些旋钮真的递到了 fx 的 PaintSpec，而不是在装配层被吃掉。
//
// 夹具口径与那一片完全一致，helper（nan/fxColor/solidFill/mustDraw/px/countOpaque）住在那一片、
// 同包可见：颜色 0..1 浮点、输出恒为 *image.NRGBA、新建画布缺省全透明、
// 不重钉任何由 fx 公式算出的中间数值（那些住在 fx 的三本真值表与逐族 Go 用例里）。
package imgproc

import (
	"fmt"
	"image"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/imgproc/fx"
)

func TestDrawImageStampAtOffset(t *testing.T) {
	layer := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	for i := 0; i < 16; i++ {
		layer.Pix[i*4+0] = 255
		layer.Pix[i*4+3] = 255
	}
	img, rec, _ := mustDraw(t, DrawRequest{
		CanvasW: 10, CanvasH: 10,
		Ops: []DrawOp{{Kind: DrawImage, Layer: layer, Offset: [2]int32{8, 8}}},
	})
	if rec.Applied != 1 {
		t.Fatalf("叠图 Applied = %d：%+v", rec.Applied, rec.Skipped)
	}
	if got := countOpaque(img); got != 4 {
		t.Errorf("落在角上的 4×4 图层只该有画布内那 2×2＝4 格，拿到 %d", got)
	}
	if p := px(img, 0, 0); p[3] != 0 {
		t.Errorf("越界部分回绕到了 (0,0)：%v", p)
	}
}

// TestDrawImageWithGrayMaskScalesAlpha 灰度遮码按红通道当覆盖率：
// 50% 灰的掩码应把不透明红压成半透明红。
//
// 判据专门挑「读红通道」这一条：掩码 PNG 解出来 r=g=b=灰度、alpha=1，
// 若错读 alpha 通道（恒 255）遮码就等于没生效。
func TestDrawImageWithGrayMaskScalesAlpha(t *testing.T) {
	layer := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	for i := 0; i < 16; i++ {
		layer.Pix[i*4+0] = 255
		layer.Pix[i*4+3] = 255
	}
	mask := image.NewGray(image.Rect(0, 0, 4, 4))
	for i := 0; i < 16; i++ {
		mask.Pix[i] = 128
	}
	img, _, _ := mustDraw(t, DrawRequest{
		CanvasW: 6, CanvasH: 6,
		Ops: []DrawOp{{Kind: DrawImage, Layer: layer, Mask: mask, Offset: [2]int32{0, 0}}},
	})
	p := px(img, 1, 1)
	if p[3] < 120 || p[3] > 135 {
		t.Errorf("50%% 灰遮码没把 alpha 折半：拿到 %v", p)
	}
}

// TestDrawImageMaskSizeMismatchIsError 遮码与图层尺寸不符报错，而不是按左上角对齐静默取样。
func TestDrawImageMaskSizeMismatchIsError(t *testing.T) {
	layer := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	mask := image.NewGray(image.Rect(0, 0, 2, 2))
	_, _, _, err := Draw(DrawRequest{CanvasW: 6, CanvasH: 6,
		Ops: []DrawOp{{Kind: DrawImage, Layer: layer, Mask: mask}}})
	if err == nil || !strings.Contains(err.Error(), "不一致") {
		t.Errorf("遮码尺寸不符应当报错，拿到：%v", err)
	}
}

// TestDrawImageOffCanvasSkipsWithReason 整张图层都在画布外时不报错，但账面必须写明原因。
func TestDrawImageOffCanvasSkipsWithReason(t *testing.T) {
	layer := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	for i := 0; i < 4; i++ {
		layer.Pix[i*4+3] = 255
	}
	_, rec, _ := mustDraw(t, DrawRequest{CanvasW: 4, CanvasH: 4,
		Ops: []DrawOp{{Kind: DrawImage, Layer: layer, Offset: [2]int32{10, 10}}}})
	if len(rec.Skipped) != 1 || !strings.Contains(rec.Skipped[0].Reason, "推到了") {
		t.Errorf("画布外的叠图没留下原因：%+v", rec.Skipped)
	}
}

// TestDrawScratchIsClearedBetweenOps 每条指令都要把整张临时层清零。
//
// 这是复用 scratch 那个决定的判据：若只清上一笔那块，第一条的像素会在第二条里
// 被再合成一次——两笔同色时看不出来，所以这里用「第一条压满、第二条只画一格」的形状，
// 让重复合成必然改变画面。
func TestDrawScratchIsClearedBetweenOps(t *testing.T) {
	img, _, _ := mustDraw(t, DrawRequest{
		CanvasW: 6, CanvasH: 6,
		Ops: []DrawOp{
			{Kind: DrawRect, X: 0, Y: 0, W: 6, H: 6, Fill: solidFill(0, 0, 255, 255)},
			{Kind: DrawRect, X: 3, Y: 3, W: 1, H: 1, Fill: solidFill(0, 255, 0, 128)},
		},
	})
	if p := px(img, 3, 3); !(p[1] > 100 && p[2] > 100) {
		t.Errorf("第二笔没半透明地压在蓝上：%v", p)
	}
	for _, xy := range [][2]int{{0, 0}, {5, 5}, {0, 5}, {2, 4}} {
		if p := px(img, xy[0], xy[1]); p != [4]uint8{0, 0, 255, 255} {
			t.Errorf("(%d,%d) 被重复合成污染成了 %v，要纯蓝", xy[0], xy[1], p)
		}
	}
}

// TestDrawSkipsAndNamesReasons 三条画不出来的指令各自留下自己的原因，而不是只让 Applied 少 1：
// 完全在框外 / 外接框零宽 / 没给颜料。
//
// 原因里报出的坐标必须是**形状自己的**外接框：fx.Rect.Intersect 对「不相交」和「退化」
// 都回零矩形，拿交集去写文案就会把 (100,100) 那个框外矩形报成「(0,0)-(0,0) 与画布不相交」，
// 把模型引到画布的另一头去重画。
func TestDrawSkipsAndNamesReasons(t *testing.T) {
	img, rec, _ := mustDraw(t, DrawRequest{
		CanvasW: 8, CanvasH: 8,
		Ops: []DrawOp{
			{Kind: DrawRect, X: 100, Y: 100, W: 4, H: 4, Fill: solidFill(255, 0, 0, 255)},
			{Kind: DrawRect, X: 2, Y: 2, W: 0, H: 5, Fill: solidFill(0, 255, 0, 255)},
			{Kind: DrawRect, X: 0, Y: 0, W: 8, H: 8},
			{Kind: DrawRect, X: 1, Y: 1, W: 2, H: 2, Fill: solidFill(0, 0, 255, 255)},
		},
	})
	if rec.Applied != 1 {
		t.Errorf("Applied = %d，要 1（只有最后一条画得出来）", rec.Applied)
	}
	if len(rec.Skipped) != 3 {
		t.Fatalf("Skipped = %d 条，要 3 条：%+v", len(rec.Skipped), rec.Skipped)
	}
	want := map[int]string{1: "不相交", 2: "宽或高为 0", 3: "颜料"}
	// 第一条还要报出它自己在外面的位置，只说「不相交」不够。
	coord := map[int]string{1: "(100,100)-(104,104)", 2: "(2,2)-(2,7)"}
	for _, s := range rec.Skipped {
		if !strings.Contains(s.Reason, want[s.Index]) {
			t.Errorf("第 %d 条（%s）的原因不含 %q：%q", s.Index, s.Kind, want[s.Index], s.Reason)
		}
		if c, ok := coord[s.Index]; ok && !strings.Contains(s.Reason, c) {
			t.Errorf("第 %d 条的原因没报出形状自己的外接框 %q：%q", s.Index, c, s.Reason)
		}
	}
	if p := px(img, 1, 1); p != [4]uint8{0, 0, 255, 255} {
		t.Errorf("唯一该画的那条没落地：%v", p)
	}
	if p := px(img, 5, 5); p != [4]uint8{0, 0, 0, 0} {
		t.Errorf("被跳过的整幅矩形在画布上留下了东西：%v", p)
	}
}

// TestDrawErrorsOnBadParameters 参数写错一律回错误，不许静默降级：
// 认不出的指令种类/颜料种类、NaN 与超量程坐标、星形给顶点、多边形既没点也没边数。
func TestDrawErrorsOnBadParameters(t *testing.T) {
	cases := []struct {
		name   string
		op     DrawOp
		needle string
	}{
		{"指令种类", DrawOp{Kind: "squiggle"}, "认不出的指令种类"},
		{"颜料种类", DrawOp{Kind: DrawRect, W: 2, H: 2, Fill: &PaintSpec{Kind: "sparkly"}}, "认不出的颜料种类"},
		{"NaN 坐标", DrawOp{Kind: DrawRect, X: nan(), W: 2, H: 2, Fill: solidFill(255, 255, 255, 255)}, "不是有限值"},
		{"超量程坐标", DrawOp{Kind: DrawRect, X: 2e6, W: 2, H: 2, Fill: solidFill(255, 255, 255, 255)}, "超出"},
		{"NaN 半径", DrawOp{Kind: DrawRoundedRect, W: 2, H: 2, Radii: [4]float64{nan(), 0, 0, 0},
			Fill: solidFill(255, 255, 255, 255)}, "圆角半径"},
		{"星形给顶点", DrawOp{Kind: DrawStar, Points: [][2]float64{{0, 0}, {1, 1}, {2, 0}}}, "不接受顶点表"},
		{"多边形没点也没边数", DrawOp{Kind: DrawPolygon, W: 2, H: 2, Fill: solidFill(255, 255, 255, 255)}, "要么给 3 个以上顶点"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, err := Draw(DrawRequest{CanvasW: 4, CanvasH: 4, Ops: []DrawOp{tc.op}})
			if err == nil {
				t.Fatal("期望错误，却画成功了")
			}
			if !strings.Contains(err.Error(), tc.needle) {
				t.Errorf("错误里没有 %q：%v", tc.needle, err)
			}
			// 出错必须带指令序号：一批 20 条时报「第 7 条」才找得到是哪条。
			if !strings.Contains(err.Error(), "第 1 条") {
				t.Errorf("错误没带序号：%v", err)
			}
		})
	}
}

// TestDrawLineIgnoresStrokeButSaysSo 直线的宽度只读 weight：给它 stroke 等于把同一条笔画描两遍，
// 所以整条忽略，但必须留一条告警（静默忽略参数是这一族最贵的错）。
func TestDrawLineIgnoresStrokeButSaysSo(t *testing.T) {
	_, _, warns := mustDraw(t, DrawRequest{
		CanvasW: 10, CanvasH: 10,
		Ops: []DrawOp{{Kind: DrawLine, X1: 1, Y1: 5, X2: 8, Y2: 5, Weight: 2,
			Fill:   solidFill(255, 255, 255, 255),
			Stroke: &StrokeSpec{Paint: *solidFill(0, 0, 255, 255), Width: 6}}},
	})
	if !strings.Contains(strings.Join(warns, "|"), "line 的宽度只读 weight") {
		t.Errorf("line 上的 stroke 被静默忽略了：%v", warns)
	}
}

// TestDrawPolygonStarAndLineLand 三种参数化形状各画出一块非空像素，
// 且「顶点表那一条支」走的是显式顶点而不是外接框。
func TestDrawPolygonStarAndLineLand(t *testing.T) {
	ops := map[string]DrawOp{
		"polygon 外接框": {Kind: DrawPolygon, X: 0, Y: 0, W: 10, H: 10, Sides: 3, Fill: solidFill(255, 255, 255, 255)},
		"polygon 顶点表": {Kind: DrawPolygon, Points: [][2]float64{{1, 1}, {8, 2}, {4, 8}}, Fill: solidFill(255, 255, 255, 255)},
		"star":        {Kind: DrawStar, X: 0, Y: 0, W: 10, H: 10, Sides: 5, StarRatio: 0.4, Fill: solidFill(255, 255, 255, 255)},
		"line":        {Kind: DrawLine, X1: 0, Y1: 9, X2: 9, Y2: 0, Weight: 2, Fill: solidFill(255, 255, 255, 255)},
	}
	for name, op := range ops {
		img, rec, warns := mustDraw(t, DrawRequest{CanvasW: 12, CanvasH: 12, Ops: []DrawOp{op}})
		if rec.Applied != 1 {
			t.Fatalf("%s 没落地：%+v %v", name, rec.Skipped, warns)
		}
		if n := countOpaque(img); n == 0 {
			t.Errorf("%s 画出了空像素集合", name)
		} else {
			t.Logf("%s 占了 %d 格", name, n)
		}
	}
}

// TestDrawStarRatioClampedToSaneShape 星形比例取 1.0 时退化成正多边形（源口径），
// 且两种画法各占不同格数——这证明 star_ratio 真的被往下递了。
func TestDrawStarRatioClampedToSaneShape(t *testing.T) {
	area := func(ratio float64) int {
		img, _, _ := mustDraw(t, DrawRequest{CanvasW: 12, CanvasH: 12,
			Ops: []DrawOp{{Kind: DrawStar, X: 1, Y: 1, W: 10, H: 10, Sides: 5, StarRatio: ratio,
				Fill: solidFill(255, 255, 255, 255)}}})
		return countOpaque(img)
	}
	star, poly := area(0.35), area(1.0)
	if !(star < poly) {
		t.Errorf("星形（0.35）占 %d 格，不该 ≥ 正多边形（1.0）的 %d 格", star, poly)
	}
}

// TestDrawRoundedRectCornersCut 圆角真的切掉了角：角上那一格空、中心那格满。
// 半径超限时整组等比缩小（CSS 那套），所以这条用例给的是超限半径仍要能画出形状。
func TestDrawRoundedRectCornersCut(t *testing.T) {
	img, rec, _ := mustDraw(t, DrawRequest{CanvasW: 10, CanvasH: 10,
		Ops: []DrawOp{{Kind: DrawRoundedRect, X: 1, Y: 1, W: 8, H: 8,
			Radii: [4]float64{50, 50, 50, 50}, Fill: solidFill(255, 0, 0, 255)}}})
	if rec.Applied != 1 {
		t.Fatalf("超限半径没退化成可画形状：%+v", rec.Skipped)
	}
	if p := px(img, 5, 5); p[3] != 255 {
		t.Errorf("中心那格 = %v，要满 alpha", p)
	}
	if p := px(img, 1, 1); p[3] != 0 {
		t.Errorf("左上角没被圆角切掉：%v", p)
	}
	if p := px(img, 2, 5); p[3] == 0 {
		t.Errorf("等比缩小后左边缘中段被切空了：%v", p)
	}
}

// TestDrawEllipseFitsBox 椭圆内切于给定矩形框：框的左右中点该在形状上，四角不该。
func TestDrawEllipseFitsBox(t *testing.T) {
	img, _, _ := mustDraw(t, DrawRequest{CanvasW: 12, CanvasH: 12,
		Ops: []DrawOp{{Kind: DrawEllipse, X: 2, Y: 2, W: 8, H: 8, Fill: solidFill(255, 255, 255, 255)}}})
	if p := px(img, 6, 6); p[3] == 0 {
		t.Errorf("椭圆中心是空的：%v", p)
	}
	if p := px(img, 2, 6); p[3] == 0 {
		t.Errorf("内切点 (2,6) 不在椭圆上：%v", p)
	}
	if p := px(img, 2, 2); p[3] != 0 {
		t.Errorf("框的角 (2,2) 被画上了：%v——那说明画的是矩形", p)
	}
}

// TestDrawSourceBoundsWinOverCanvasSize 给了 Src 时尺寸取源位图，CanvasW/H 不起作用。
// 这条口径要钉住：工具层两个字段同时给时，取错的那一半会把画面裁掉或撑大。
func TestDrawSourceBoundsWinOverCanvasSize(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 5, 3))
	for i := 0; i < 15; i++ {
		src.Pix[i*4+0], src.Pix[i*4+3] = 255, 255
	}
	img, rec, _ := mustDraw(t, DrawRequest{CanvasW: 100, CanvasH: 100, Src: src,
		Ops: []DrawOp{{Kind: DrawRect, X: 4, Y: 2, W: 1, H: 1, Fill: solidFill(0, 0, 0, 255)}}})
	if rec.Width != 5 || rec.Height != 3 {
		t.Fatalf("输出尺寸 = %dx%d，要沿用源位图的 5x3", rec.Width, rec.Height)
	}
	if p := px(img, 4, 2); p != [4]uint8{0, 0, 0, 255} {
		t.Errorf("右下角那格 = %v，要黑色", p)
	}
	if p := px(img, 0, 0); p != [4]uint8{255, 0, 0, 255} {
		t.Errorf("源的像素被改了：(0,0) = %v", p)
	}
}

// TestDrawOffsetOriginWarns 起点非 (0,0) 的子图按左上角对齐取用，必须留一条告警：
// 文档坐标的 (0,0) 从此就是它左上角那一格，这一条不写出来没人能猜到。
func TestDrawOffsetOriginWarns(t *testing.T) {
	full := image.NewNRGBA(image.Rect(0, 0, 6, 6))
	for i := range full.Pix {
		full.Pix[i] = 255
	}
	sub := full.SubImage(image.Rect(2, 2, 5, 5))
	_, _, warns := mustDraw(t, DrawRequest{Src: sub,
		Ops: []DrawOp{{Kind: DrawRect, X: 0, Y: 0, W: 1, H: 1, Fill: solidFill(0, 0, 0, 255)}}})
	if !strings.Contains(strings.Join(warns, "|"), "左上角对齐") {
		t.Errorf("子图起点没留告警：%v", warns)
	}
}

// TestBlendModeNamesComeFromFxAndExcludePassThrough 工具描述里的模式清单只从 fx 取，
// 且每一条都能在 fx 那边认回来——手抄一份清单＝多一次「描述里有、实现认不出」的机会。
func TestBlendModeNamesComeFromFxAndExcludePassThrough(t *testing.T) {
	names := BlendModeNames()
	if len(names) == 0 {
		t.Fatal("模式清单为空")
	}
	for _, n := range names {
		if n == "pass-through" || n == "unknown" {
			t.Errorf("清单里混进了非像素模式 %q", n)
		}
		if _, ok := fx.ModeByName(n); !ok {
			t.Errorf("%q 在 fx 那边认不出（清单与实现分叉）", n)
		}
	}
}

// TestDrawKindAndPaintKindListsMatchConstants 报错文案里的两份清单与常量表同批：
// 加一档而清单没跟上，模型就只能靠猜。
func TestDrawKindAndPaintKindListsMatchConstants(t *testing.T) {
	for _, k := range []string{DrawRect, DrawRoundedRect, DrawEllipse, DrawPolygon, DrawStar,
		DrawLine, DrawBucket, DrawImage} {
		if !strings.Contains(drawKindList, k) {
			t.Errorf("指令清单缺 %q：%s", k, drawKindList)
		}
	}
	for _, p := range []string{PaintSolidName, PaintNoneName, PaintLinearName, PaintRadialName,
		PaintAngleName, PaintReflectedName, PaintDiamondName} {
		if !strings.Contains(paintKindList, p) {
			t.Errorf("颜料清单缺 %q：%s", p, paintKindList)
		}
	}
	// 五型渐变都能画出一张不同的图：漏接一型的话 gradientStyleOf 会报错，这里逐型点名。
	for _, kind := range []string{PaintLinearName, PaintRadialName, PaintAngleName,
		PaintReflectedName, PaintDiamondName} {
		_, rec, _ := mustDraw(t, DrawRequest{CanvasW: 10, CanvasH: 10,
			Ops: []DrawOp{{Kind: DrawRect, X: 2, Y: 2, W: 6, H: 6, Fill: &PaintSpec{
				Kind: kind, Angle: 30,
				Stops: []PaintStop{{At: 0, Color: fxColor(255, 0, 0, 255)}, {At: 1, Color: fxColor(0, 0, 255, 255)}},
			}}}})
		if rec.Applied != 1 {
			t.Errorf("渐变 %s 没落地：%+v", kind, rec.Skipped)
		}
	}
}

// TestDrawFiveGradientStylesAreFiveDifferentImages 五型渐变必须画出五张不同的图。
//
// 这条是「Kind 被读进去了」的差分判据：如果装配时把五型全接成 GradLinear，
// 上面那条只验 Applied 的用例照样全绿，而画面上的区别肉眼看不出来。
func TestDrawFiveGradientStylesAreFiveDifferentImages(t *testing.T) {
	kinds := []string{PaintLinearName, PaintRadialName, PaintAngleName, PaintReflectedName, PaintDiamondName}
	shots := map[string]string{}
	for _, k := range kinds {
		img, _, _ := mustDraw(t, DrawRequest{CanvasW: 16, CanvasH: 16,
			Ops: []DrawOp{{Kind: DrawRect, X: 0, Y: 0, W: 16, H: 16, Fill: &PaintSpec{
				Kind: k, Angle: 0,
				Stops: []PaintStop{{At: 0, Color: fxColor(255, 255, 255, 255)}, {At: 1, Color: fxColor(0, 0, 0, 255)}},
			}}}})
		shots[k] = fmt.Sprintf("%v", img.Pix)
	}
	seen := map[string]string{}
	for _, k := range kinds {
		if other, dup := seen[shots[k]]; dup {
			t.Errorf("渐变 %s 与 %s 画出逐字节相同的图——Kind 没被往下递", k, other)
		}
		seen[shots[k]] = k
	}
}

// TestDrawReverseAndDitherAndOpacityStopsArePassedDown 渐变的三个旋钮各自必须改变画面：
// Reverse 换端点、OpacityStops 压 alpha、Dither 打散带状分层。
// 留空（false）与填上（true/给了）成对量，装配漏递某一个就会相等。
func TestDrawReverseAndDitherAndOpacityStopsArePassedDown(t *testing.T) {
	base := func(mut func(*PaintSpec)) *PaintSpec {
		ps := &PaintSpec{Kind: PaintLinearName, Angle: 0, Stops: []PaintStop{
			{At: 0, Color: fxColor(255, 255, 255, 255)}, {At: 1, Color: fxColor(0, 0, 0, 255)}}}
		mut(ps)
		return ps
	}
	shot := func(ps *PaintSpec) *image.NRGBA {
		img, rec, _ := mustDraw(t, DrawRequest{CanvasW: 24, CanvasH: 24,
			Ops: []DrawOp{{Kind: DrawRect, X: 0, Y: 0, W: 24, H: 24, Fill: ps}}})
		if rec.Applied != 1 {
			t.Fatalf("渐变指令没落地：%+v", rec.Skipped)
		}
		return img
	}
	plain := shot(base(func(*PaintSpec) {}))
	reversed := shot(base(func(p *PaintSpec) { p.Reverse = true }))
	if px(plain, 0, 12) == px(reversed, 0, 12) {
		t.Errorf("Reverse 没换端点：两端第一格都是 %v", px(plain, 0, 12))
	}
	dithered := shot(base(func(p *PaintSpec) { p.Dither = true }))
	if fmt.Sprintf("%v", plain.Pix) == fmt.Sprintf("%v", dithered.Pix) {
		t.Errorf("Dither 逐字节没改变画面（源里它给颜色加一档噪声，应当看得见差别）")
	}
	withOpacity := base(func(p *PaintSpec) {
		p.OpacityStops = []PaintOpacityStop{{At: 0, Opacity: 0}, {At: 1, Opacity: 1}}
	})
	faded := shot(withOpacity)
	if px(faded, 0, 12)[3] > 8 || px(faded, 23, 12)[3] < 240 {
		t.Errorf("不透明度标没生效：左端 %v 右端 %v", px(faded, 0, 12), px(faded, 23, 12))
	}
}

// TestDrawMidpointsAndOffsetAndScaleAndAnglePassedDown 剩下四个渐变旋钮的差分判据。
// 每一条都是「留空 vs 填上」两幅图比较，装配时漏递任何一个都会相等。
func TestDrawMidpointsAndOffsetAndScaleAndAnglePassedDown(t *testing.T) {
	shot := func(mut func(*PaintSpec)) *image.NRGBA {
		ps := &PaintSpec{Kind: PaintLinearName, Angle: 0, Stops: []PaintStop{
			{At: 0, Color: fxColor(255, 255, 255, 255)}, {At: 1, Color: fxColor(0, 0, 0, 255)}}}
		mut(ps)
		img, rec, warns := mustDraw(t, DrawRequest{CanvasW: 24, CanvasH: 24,
			Ops: []DrawOp{{Kind: DrawRect, X: 0, Y: 0, W: 24, H: 24, Fill: ps}}})
		if rec.Applied != 1 {
			t.Fatalf("渐变指令没落地：%+v %v", rec.Skipped, warns)
		}
		return img
	}
	plain := fmt.Sprintf("%v", shot(func(*PaintSpec) {}).Pix)
	for _, tc := range []struct {
		name string
		mut  func(*PaintSpec)
	}{
		{"Midpoints", func(p *PaintSpec) { p.Midpoints = []float32{0.9} }},
		{"Offset", func(p *PaintSpec) { p.Offset = [2]float32{0.4, 0} }},
		{"Scale", func(p *PaintSpec) { p.Scale = 2 }},
		{"Angle", func(p *PaintSpec) { p.Angle = 90 }},
	} {
		if got := fmt.Sprintf("%v", shot(tc.mut).Pix); got == plain {
			t.Errorf("渐变旋钮 %s 填上之后画面没变（说明没往下递）", tc.name)
		}
	}
}

// TestDrawScratchLeftoverNotReblended 上一条指令的半透明残留不能被下一条再合成一遍。
//
// 每条指令复用同一张临时层，进下一条之前必须清空。判据不手抄数值：
// 「只画第一笔」就是基准，第二笔落在别处，那么除那一格以外整幅必须与基准逐字节相同。
// 少了 clearSurface 时第一笔的半透明白会被再叠一次（往不透明方向漂），这里就红。
func TestDrawScratchLeftoverNotReblended(t *testing.T) {
	first := DrawOp{Kind: DrawRect, X: 0, Y: 0, W: 8, H: 8, Fill: solidFill(255, 255, 255, 128)}
	one, _, _ := mustDraw(t, DrawRequest{CanvasW: 8, CanvasH: 8,
		Background: fxColor(0, 0, 255, 255), Ops: []DrawOp{first}})
	two, rec, _ := mustDraw(t, DrawRequest{CanvasW: 8, CanvasH: 8,
		Background: fxColor(0, 0, 255, 255),
		Ops:        []DrawOp{first, {Kind: DrawRect, X: 7, Y: 7, W: 1, H: 1, Fill: solidFill(0, 255, 0, 255)}}})
	if rec.Applied != 2 {
		t.Fatalf("两笔都该落地：%+v", rec)
	}
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			if x == 7 && y == 7 {
				continue
			}
			if a, b := px(one, x, y), px(two, x, y); a != b {
				t.Fatalf("(%d,%d) 被第二条指令的临时层残留重复合成了：基准 %v，两笔后 %v", x, y, a, b)
			}
		}
	}
}
