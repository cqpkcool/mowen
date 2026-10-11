//go:build windows

package wechat

import (
	"image"
	"testing"
)

// 聊天区几何的纯函数单测。这些判据是「模型看到的客户消息是哪一条」的最后一道关口，
// 一旦回归就会表现成「模型答非所问」，而线上很难看出是几何错 —— 所以在这里钉死。
//
// 真实布局参数取自 2026-09-30 真机实测（微信 4.x，窗口 984x1014，DPI 100%）：
//
//	标题栏 0..47、联系人标题栏 48..119、标题栏下沿分隔缝 y=120、
//	消息区 121..750、输入框上沿分隔缝 y=751、输入框 752..1000；
//	会话列表 x 75..368、聊天区 x 368..961、右侧头像列 x 880..960；
//	我方气泡底色 rgb(157,242,159)，对方气泡/背景白到浅灰(250)。
const (
	synthW, synthH = 984, 1014

	synthHeaderLine = 120
	synthInputLine  = 751
	// 聊天区横向范围：会话列表右边界 ~ 窗口右内边。分隔缝严格覆盖这一段。
	synthChatX0 = 368
	synthChatX1 = 961

	synthBg      = 0xFAFAFA // 页面/气泡底色 250
	synthTitleBg = 0xE0E0E0 // 窗口标题栏 224
	synthOurs    = 0x9DF29F // 我方气泡底色 rgb(157,242,159)
	synthOther   = 0xFFFFFF // 对方气泡（白）
)

// synthWindow 造一张仿微信 4.x 布局的整窗截图，用于离线验证几何判据。
func synthWindow() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, synthW, synthH))
	gray := func(v int) int { return v<<16 | v<<8 | v }
	fill := func(x0, y0, x1, y1 int, rgb int) {
		r, g, b := uint8(rgb>>16), uint8(rgb>>8), uint8(rgb)
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				i := img.PixOffset(x, y)
				img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = r, g, b, 0xff
			}
		}
	}
	fill(0, 0, synthW, 48, synthTitleBg)                                          // 窗口标题栏
	fill(0, 48, synthW, synthHeaderLine, synthBg)                                 // 联系人标题栏
	fill(synthChatX0, synthHeaderLine, synthChatX1, synthHeaderLine+1, gray(240)) // 标题栏下沿分隔缝
	fill(0, synthHeaderLine+1, synthW, synthInputLine, synthBg)                   // 消息区
	fill(synthChatX0, synthInputLine, synthChatX1, synthInputLine+1, gray(223))   // 输入框上沿分隔缝
	fill(0, synthInputLine+1, synthW, synthH, synthBg)                            // 输入框

	fill(75, 48, 368, synthH, gray(245)) // 会话列表（右侧一条边，内容省略）
	fill(880, 690, 960, 760, gray(90))   // 右侧头像列（深色方块，会破坏「整行同色」判据）
	fill(484, 132, 620, 190, synthOther) // 对方一条短消息气泡（白）
	fill(484, 213, 868, 749, synthOurs)  // 我方一条长回复气泡（绿，几乎占满聊天区）
	return img
}

func TestDetectChatAreaLinesOnSynth(t *testing.T) {
	img := synthWindow()
	top, bottom, _ := detectChatAreaLines(img)
	if top != synthHeaderLine {
		t.Errorf("标题栏下沿 = %d, want %d", top, synthHeaderLine)
	}
	if bottom != synthInputLine {
		t.Errorf("输入框上沿 = %d, want %d", bottom, synthInputLine)
	}
}

func TestCropChatAreaExcludesHeaderAndInput(t *testing.T) {
	chat := cropChatArea(synthWindow())
	b := chat.Bounds()
	if b.Empty() {
		t.Fatal("裁剪结果为空")
	}
	// cropImage 会把原点重置为 (0,0)，所以只能按尺寸与像素内容断言，不能比 Min。
	wantTop := synthHeaderLine + chatAreaLinePad
	wantBottom := synthInputLine - chatAreaLinePad
	if b.Dy() != wantBottom-wantTop {
		t.Errorf("裁剪高度 = %d, want %d", b.Dy(), wantBottom-wantTop)
	}
	// 左边界不再用固定比例，而是由分隔缝的横向覆盖范围推出（会话列表宽度是固定像素，
	// 比例会随窗口大小漂移）。wantX = 分隔缝左端 = 聊天区左边界。
	wantX := synthChatX0
	if b.Dx() != synthW-wantX {
		t.Errorf("裁剪宽度 = %d, want %d（左边界应为 %d）", b.Dx(), synthW-wantX, wantX)
	}
	// 顶部不能残留标题栏下沿那条分隔缝，底部不能残留输入框上沿那条。
	if got := chat.RGBAAt(b.Min.X+295, b.Min.Y).R; got != 0xFA {
		t.Errorf("裁剪首行像素 R=%d, want 250（不应包含分隔缝 %d）", got, 240)
	}
	if got := chat.RGBAAt(b.Min.X+295, b.Max.Y-1).R; got != 0x9D {
		t.Errorf("裁剪末行像素 R=%d, want 157（应为最后一条气泡内部，说明输入框已被排除）", got)
	}
	// 左边界必须落在聊天区里：命中会话列表底色(245) 就说明切进了会话列表。
	if got := chat.RGBAAt(b.Min.X, b.Min.Y+5).R; got != 0xFA {
		t.Errorf("裁剪最左列像素 R=%d, want 250（不应包含会话列表 %d）", got, 245)
	}
}

func TestDetectDividerRowOnTwoPixelSeam(t *testing.T) {
	// 回归：微信在非整数缩放（125% DPI / 窗口被缩放过）下会把 1px 分隔线画成 2px 淡带。
	// 实测生产截图（614x452 窗口）输入框上沿 = y400/401 两行 luma 235、上下都是背景 250 ——
	// 只看紧邻行会两行都判否（互为对方的邻行），整条缝就找不到了。
	const w, h = 400, 600
	const seamY = 400
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	gray := func(v int) int { return v<<16 | v<<8 | v }
	fill := func(x0, y0, x1, y1 int, rgb int) {
		r, g, b := uint8(rgb>>16), uint8(rgb>>8), uint8(rgb)
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				i := img.PixOffset(x, y)
				img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = r, g, b, 0xff
			}
		}
	}
	fill(0, 0, w, h, gray(250))
	fill(0, seamY, w, seamY+2, gray(235)) // 2px 淡带

	mean, spread := rowLumaProfile(img)
	got := findDividerRow(mean, spread, 0, chatInputSearchLo, chatInputSearchHi)
	if got != seamY && got != seamY+1 {
		t.Fatalf("2px 淡带分隔缝定位 = %d, want %d 或 %d", got, seamY, seamY+1)
	}
	// 裁剪必须把整条带排除掉（不能只切一半，否则半条灰线留在图底部）。
	chat := cropChatArea(img)
	wantY1 := seamY - chatAreaLinePad
	wantY0 := int(float64(h) * chatAreaTopRatio)
	if chat.Bounds().Dy() != wantY1-wantY0 {
		t.Errorf("裁剪高度 = %d, want %d（下边界应切在淡带之上）", chat.Bounds().Dy(), wantY1-wantY0)
	}
}

func TestBubbleIsOursByFill(t *testing.T) {
	img := synthWindow()
	chat := cropChatArea(img)
	// 换算：整窗坐标 → 裁剪图归一化坐标
	b := chat.Bounds()
	yOff := synthHeaderLine + chatAreaLinePad
	xOff := synthChatX0
	norm := func(x0, y0, x1, y1 int) ocrLine {
		return ocrLine{
			Left:   float64(x0-xOff) / float64(b.Dx()),
			Top:    float64(y0-yOff) / float64(b.Dy()),
			Right:  float64(x1-xOff) / float64(b.Dx()),
			Bottom: float64(y1-yOff) / float64(b.Dy()),
		}
	}
	ours := norm(500, 300, 850, 340)  // 绿气泡内部
	other := norm(500, 140, 600, 180) // 白气泡内部
	if !bubbleIsOurs(chat, ours) {
		t.Errorf("绿底气泡内的行被判成对方气泡")
	}
	if bubbleIsOurs(chat, other) {
		t.Errorf("白底气泡内的行被判成我方气泡")
	}
}

func TestPickCustomerMessageSkipsOurOwnBubble(t *testing.T) {
	// 关键回归：我方长回复换行后，文本行左边界与对方一样靠左（实测 0.16~0.19），
	// 只靠左边界会把我们自己的回复当成客户新消息 —— 模型就会去回复自己上一条回复里的碎片。
	lines := []ocrLine{
		{Text: "输出9x9表", Left: 0.156, Top: 0.040, Right: 0.321},
		{Text: "您好～这边收到的内容只有「发", Left: 0.190, Top: 0.172, Right: 0.758, Ours: true},
		{Text: "送」两个字，暂时没能看到您想办理", Left: 0.190, Top: 0.219, Right: 0.758, Ours: true},
	}
	got, top := pickCustomerMessage(lines)
	if got != "输出9x9表" {
		t.Fatalf("选中 %q, want %q（我方气泡必须排除）", got, "输出9x9表")
	}
	if top != 0.040 {
		t.Errorf("top = %v, want 0.040", top)
	}
	// 全是我方气泡时应当什么都不选，而不是硬挑一条去回复。
	if got, _ := pickCustomerMessage([]ocrLine{
		{Text: "我方回复", Left: 0.19, Top: 0.2, Ours: true},
	}); got != "" {
		t.Errorf("只有我方气泡时选中了 %q, want 空", got)
	}
}
