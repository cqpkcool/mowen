package engine

import (
	"image"
	"testing"
)

// 本文件钉 ocr_reply_rect.go 那唯一一次坐标换算的三条判据（以及它刻意不办的那一个盲区）。
//
// 为什么要单独钉：这条换算坏了**不报错**——框照画，只是全落在错的地方。而且本地各档给的
// 本来就是像素，改坏之后只有「远程模型 + 有预览/点击的界面」才看得出，静态编译一路绿。

// rectImage 造一张 spanX×spanY 的空图（只为给出 Bounds，不画内容）。
func rectImage(spanX, spanY int) image.Image {
	return image.NewRGBA(image.Rect(0, 0, spanX, spanY))
}

// rectsEqual 逐字段比（切片里没有指针，直接比即可）。
func rectsEqual(a, b []TextBlock) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestPixelRectsNormalizedToPixels 归一化回复要换回原图像素。
//
// 数字取自 2026-10-29 的真机实测（1175x701 的截图 → Qwen3.6-35B 回的 rect），
// 最右沿 964、最下沿 986 都是实测值：它们合在一起才构成「这是归一化」的证据。
func TestPixelRectsNormalizedToPixels(t *testing.T) {
	in := []TextBlock{
		{Text: "MENU", X: 482, Y: 0, W: 41, H: 26, Confidence: 0.9},
		{Text: "节目制作", X: 58, Y: 106, W: 52, H: 24, Confidence: 0.9},
		{Text: "报表管理", X: 880, Y: 960, W: 84, H: 26, Confidence: 0.9},
	}
	got := pixelRects(in, rectImage(1175, 701))
	want := []TextBlock{
		{Text: "MENU", X: 566, Y: 0, W: 48, H: 18, Confidence: 0.9},
		{Text: "节目制作", X: 68, Y: 74, W: 61, H: 17, Confidence: 0.9},
		{Text: "报表管理", X: 1034, Y: 673, W: 99, H: 18, Confidence: 0.9},
	}
	if !rectsEqual(got, want) {
		t.Fatalf("归一化 rect 应换成原图像素：\n got=%+v\nwant=%+v", got, want)
	}
	// 入参不许被就地改写：同一个切片可能还被调用方留着（合成层要拿原件核对）。
	if in[0].X != 482 || in[2].Y != 960 {
		t.Fatalf("pixelRects 改写了入参：%+v", in)
	}
}

// TestPixelRectsKeepsPixelReply 真像素回复必须原样透出（这是「别乱猜」那一半）。
//
// 若有人把换算做成无条件的，1920x1080 的整屏截图会被再放大 1.92 倍——框跑到屏幕外，
// 而这一格就是唯一会响的地方。
func TestPixelRectsKeepsPixelReply(t *testing.T) {
	in := []TextBlock{
		{Text: "提交", X: 1850, Y: 1040, W: 60, H: 30},
		{Text: "取消", X: 12, Y: 8, W: 40, H: 20},
	}
	if got := pixelRects(in, rectImage(1920, 1080)); !rectsEqual(got, in) {
		t.Fatalf("超过满量程的坐标只能是像素，必须原样透出：got=%+v", got)
	}
}

// TestPixelRectsKeepsSmallImagePixels 小图上的像素回复同样不许动：坐标都在 1000 以内，
// 但没有一个轴顶到满量程 ⇒ 没有归一化的证据。
func TestPixelRectsKeepsSmallImagePixels(t *testing.T) {
	in := []TextBlock{
		{Text: "HELLO", X: 300, Y: 200, W: 62, H: 16},
		{Text: "WORLD", X: 50, Y: 350, W: 62, H: 16},
	}
	if got := pixelRects(in, rectImage(600, 400)); !rectsEqual(got, in) {
		t.Fatalf("小图上的像素回复被误换算（把一个 600x400 的坐标缩成 6 折）：got=%+v", got)
	}
}

// TestPixelRectsSingleAxisHugsGrid 只要一个轴顶到满量程，就算归一化。
//
// 真实的整屏截图总有一侧贴边（任务栏贴底、侧栏贴右），所以「一个轴够了」不是宽松而是实测形状；
// 换成「两个轴都要顶到」会放过竖版截图（宽方向贴边、高方向内容少）。
func TestPixelRectsSingleAxisHugsGrid(t *testing.T) {
	in := []TextBlock{{Text: "右栏", X: 940, Y: 120, W: 60, H: 20}}
	got := pixelRects(in, rectImage(1600, 1200))
	want := []TextBlock{{Text: "右栏", X: 1504, Y: 144, W: 96, H: 24}}
	if !rectsEqual(got, want) {
		t.Fatalf("只有 x 轴顶到满量程时也应换算：got=%+v want=%+v", got, want)
	}
}

// TestPixelRectsLeavesEmptyAndNilAlone 空结果与无图都不许炸，也不许造出空切片差异。
func TestPixelRectsLeavesEmptyAndNilAlone(t *testing.T) {
	if got := pixelRects(nil, rectImage(100, 100)); got != nil {
		t.Fatalf("空结果应原样返回 nil：%+v", got)
	}
	in := []TextBlock{{X: 950, Y: 950, W: 20, H: 20}}
	if got := pixelRects(in, nil); !rectsEqual(got, in) {
		t.Fatalf("无图时无法判断币种，必须原样透出：%+v", got)
	}
	if got := pixelRects(in, rectImage(0, 0)); !rectsEqual(got, in) {
		t.Fatalf("图尺寸不可读时必须原样透出：%+v", got)
	}
}

// TestPixelRectsDocumentsOverhangBlindSpot 钉住**刻意不办**的那一格：归一化回复若溢出满量程
// （1002），按文件头写的判据会被当成像素原样透出。
//
// 为什么把它写成测试：哪天有人想「顺手加 2% 容差」，这条会红，逼他回来读文件头那段盲区说明
// 再决定——容差把这一格修好的同时，会把「像素回复恰好落在 1002 附近」的真机截图放大两倍。
func TestPixelRectsDocumentsOverhangBlindSpot(t *testing.T) {
	in := []TextBlock{{Text: "溢出", X: 960, Y: 900, W: 42, H: 30}}
	if got := pixelRects(in, rectImage(1200, 800)); !rectsEqual(got, in) {
		t.Fatalf("溢出满量程的回复按现行判据应原样透出（盲区是已知的，改它要先改文件头）：%+v", got)
	}
}
