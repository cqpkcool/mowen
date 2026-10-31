//go:build cgo

package onnx

import (
	"image"
	"image/color"
	"math"
	"testing"
)

// TestOcrPreprocessNormalizationContract 钉住两路前处理**铺张量**那一段的形状契约：
// 归一化常数、通道步幅（NCHW 的 ch 偏移）、右侧/下侧补零、以及检测那 32 像素对齐。
//
// 为什么单独一本账而不是靠真模型的字准：本包其余判据都是**同一次运行里互相比**
// （出厂档 vs 宽档、端到端 vs 真值裁）。归一化写错时两边一起错，比值一点不掉 ——
// 实测变异体「把识别那对 0.5/0.5 换成检测那对 0.485/0.229」在字准两本扫描上**全绿存活**，
// 而真机上它会让整屏识别静默变差。这类「绝对值错了但相对读数没错」的东西只有拿
// 写死的期望数才能看着：下面四个小数是 (128/255 - mean)/std 手算出来的，
// 任何一侧（常数、步幅、补零位）被改动都会在这里红。
//
// 夹具是纯灰图（R=G=B=128）：三通道同值，所以 rec 那一路三个通道的期望数相同，
// 而 det 那一路三通道期望数各不同 —— 后者才能证「ch 偏移没写串」。
//
// 为什么 det 那枚是 **40x48 而不是正方形**：行/列步幅写串（y*outW+x ↔ x*outW+y）在
// 正方形有效区上是**等价变异** —— 落到内存里的位置集合一模一样，只有长方形才分得开。
func TestOcrPreprocessNormalizationContract(t *testing.T) {
	// ── 检测那一路：40 宽 × 48 高 ──
	img := solidGrayRGBA(40, 48, 128)
	data, dims, scale, outW, outH := preprocessDet(img, 960)
	if len(dims) != 4 || dims[0] != 1 || dims[1] != 3 {
		t.Fatalf("检测张量前两维是 %v，期望 [1 3 ...]（NCHW 的 N/C 写错时模型会静默给出整屏乱框）", dims)
	}
	if outW != int(dims[2]) || outH != int(dims[3]) {
		t.Fatalf("回报的尺寸 %dx%d 与张量形状 %v 不一致 —— 后面按哪个铺内存都是赌", outW, outH, dims)
	}
	// 40x48 在 960 档不缩放（scale=1），有效区补到 32 的倍数 → 64x64。
	// 32 是 DB 骨干的下采样倍数：改成 16 对齐时这里给 48x48，模型输出与输入形状不再一致。
	if scale != 1 {
		t.Errorf("scale=%v，期望 1（40x48 的图在 960 档不该被缩放）—— 缩放比错了，检出框就停在概率图坐标系上", scale)
	}
	if outW != 64 || outH != 64 {
		t.Errorf("padding 后是 %dx%d，期望 64x64（48 高补到 64、40 宽补到 64，32 对齐）", outW, outH)
	}
	if len(data) != 3*outW*outH {
		t.Fatalf("张量长度 %d，期望 %d —— 步幅与形状对不上，读第 2 通道会越界", len(data), 3*outW*outH)
	}
	const stride = 64 * 64
	// 三通道各自的期望值：R 用 0.485/0.229，G 用 0.456/0.224，B 用 0.406/0.225。
	for ch, want := range [3]float32{0.0740646, 0.2051821, 0.4264924} {
		got := data[ch*stride]
		if math.Abs(float64(got-want)) > 1e-5 {
			t.Errorf("检测 ch=%d 左上元素是 %.7f，期望 %.7f（(128/255-mean)/std）—— 常数或通道步幅被改", ch, got, want)
		}
	}
	// 补零区：有效区右侧那一列（x=40）与下侧那一行（y=48）必须是 0，不能填成「灰底归一化后的值」。
	// 填成背景值是常见的「先 memset 成均值」写法，它会让模型把 padding 读成一片文本。
	if v := data[40]; v != 0 {
		t.Errorf("检测 padding（ch0,y0,x40）= %v，期望 0 —— 补的不是零", v)
	}
	if v := data[48*outW]; v != 0 {
		t.Errorf("检测 padding（ch0,y48,x0）= %v，期望 0", v)
	}
	if v := data[len(data)-1]; v != 0 {
		t.Errorf("检测张量最后一格 = %v，期望 0（右下角必须在补零区）", v)
	}
	// 行列步幅那一格：有效区左下角（y=47,x=0）必须有点，而它「转置后的落点」（y=0,x=47）必须没点。
	// 只有长方形能让这两句同时成立：写成 data[...+x*outW+y] 后这 48 行只铺到前 40 行，
	// 左下角这一格就空了 —— 正方形夹具下两处都在有效区内，这句话就白写。
	if v := data[47*outW]; v == 0 {
		t.Errorf("检测有效区左下角（ch0,y47,x0）= 0，期望非零 —— 行列步幅写串时最后 8 行不会有人写")
	}
	if v := data[47]; v != 0 {
		t.Errorf("检测（ch0,y0,x47）= %v，期望 0（x=47 在有效区外，只有步幅写串才会碰到它）", v)
	}
	// 反向自证：非零区真的只有那 40x48（padding 若被填值，这里也会跟着红）。
	var nonzero int
	for i, v := range data {
		if v != 0 && i < 3*outW*outH {
			nonzero++
		}
	}
	if want := 3 * 40 * 48; nonzero != want {
		t.Errorf("非零元素 %d 个，期望 %d（3 通道 × 40x48 有效像素）—— 有效区与补零区写串了", nonzero, want)
	}

	// 下界那一格：不足 32 的输入会被**抬到** 32 而不是补到 32（nw/nh 各取 max(·,32)）。
	// 桌面截图永远走不到这里（1920 宽），但它解释了为什么小图量出来的框停在 32 坐标系上：
	// 回报的 scale 仍是缩放前的比值 1，调用方按 scale 回除时会把这 3.2 倍放大当成没发生。
	// 这里只钉「下界存在」，不改行为 —— 真要裁小图时先回来改这条判据。
	_, smallDims, _, smallW, smallH := preprocessDet(solidGrayRGBA(10, 10, 128), 960)
	if smallW != 32 || smallH != 32 || int(smallDims[2]) != 32 || int(smallDims[3]) != 32 {
		t.Errorf("10x10 的输入得到的是 %dx%d（张量 %v），期望 32x32 —— 那两道 max(·,32) 的下界没了", smallW, smallH, smallDims)
	}

	// ── 识别那一路 ──
	const maxW = 640
	recImg := solidGrayRGBA(10, 10, 128)
	rdata, tw, th := preprocessRec(recImg, maxW)
	if tw != maxW || th != recImgH {
		t.Fatalf("识别张量是 %dx%d，期望 %dx%d（宽=上限、高=recImgH）", tw, th, maxW, recImgH)
	}
	if len(rdata) != 3*th*tw {
		t.Fatalf("识别张量长度 %d，期望 %d", len(rdata), 3*th*tw)
	}
	// 10x10 等比放大到 48 高 → 有效宽 48，右侧 640-48 格补零。
	if 48 >= tw {
		t.Fatalf("有效宽 48 不小于张量宽 %d —— 补零那格成了空转，先把夹具改宽", tw)
	}
	for ch := 0; ch < 3; ch++ {
		// 0.5/0.5 是 PP-OCR rec 训练时的归一化（与检测那对**不同**，混用是本包最容易犯的错）。
		want := float32(0.0039216) // (128/255 - 0.5) / 0.5
		got := rdata[ch*th*tw]
		if math.Abs(float64(got-want)) > 1e-5 {
			t.Errorf("识别 ch=%d 左上元素是 %.7f，期望 %.7f（0.5/0.5 那对常数）—— 换成了检测那套就会掉到这以外", ch, got, want)
		}
	}
	if v := rdata[48]; v != 0 {
		t.Errorf("识别 padding（ch0,y0,x48）= %v，期望 0 —— 有效区右边界不是 nw=%d", v, 48)
	}
	if v := rdata[len(rdata)-1]; v != 0 {
		t.Errorf("识别张量最后一格 = %v，期望 0（右下角必须在补零区）", v)
	}
	var rnonzero int
	for _, v := range rdata {
		if v != 0 {
			rnonzero++
		}
	}
	if want := 3 * 48 * 48; rnonzero != want {
		t.Errorf("识别非零元素 %d 个，期望 %d（3 通道 × 48x48）—— 有效区宽高写错", rnonzero, want)
	}
}

// solidGrayRGBA 造一枚 w×h 的纯灰图（每通道同值 v）。
func solidGrayRGBA(w, h int, v uint8) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	c := color.RGBA{v, v, v, 255}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	return img
}
