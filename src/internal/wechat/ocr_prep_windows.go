//go:build windows

package wechat

import "image"

// OCR 输入预处理。
//
// 为什么需要：微信 4.x（MMUI 自绘）在 96 DPI 下的正文字号只有 ~11-13px，且气泡文字是
// 深灰落在浅灰气泡上。真机实测（2026-09-30）同一张聊天区截图：
//
//	原图           → OCR 0 行（聊天气泡一个字都认不出）
//	仅放大 3 倍     → 0~2 行
//	双线性 3 倍+二值化 → 认出「你好」
//
// 即 WinRT OCR 自带的版面分析与阈值化在这种低对比小字上会整块漏掉气泡区；
// 先把图放大并做硬二值化（黑字白底），识别率才稳定。

const (
	// ocrUpscale OCR 前的放大倍数（双线性）。
	ocrUpscale = 3
	// ocrAdaptiveWindow / ocrAdaptiveC 时间标签通道的自适应阈值参数（窗口边长、均值偏移）。
	// 真机实测（同图）：硬二值化完全吃掉浅灰时间戳，自适应能稳定读出「16：13」
	// （2x/3x/4x/5x、window 21~51 共 5 组全部命中）。
	ocrAdaptiveWindow = 31
	ocrAdaptiveC      = 10
)



// adaptiveBinarizeGray 自适应（局部均值）二值化 + 放大：窗口内均值 - c 为阈值。
// 用于「浅灰小字」通道——时间戳（如「16:13」）与气泡底色对比度极低，
// 全局硬阈值二值化会连字一起判成背景；自适应按局部背景浮动出阈值才能保住它。
func adaptiveBinarizeGray(src *image.RGBA, n, window, c int) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if n <= 1 {
		n = 1
	}
	sw, sh := w*n, h*n
	if window < 3 {
		window = 3
	}
	// 积分图求邻域和（灰度按双线性放大后的坐标采样）
	integral := make([]int64, (sw+1)*(sh+1))
	at := func(x, y int) int64 { return integral[y*(sw+1)+x] }
	for y := 0; y < sh; y++ {
		for x := 0; x < sw; x++ {
			integral[(y+1)*(sw+1)+(x+1)] = at(x, y+1) + at(x+1, y) - at(x, y) +
				int64(lumaAt(src, x/n, y/n))
		}
	}
	half := window / 2
	dst := image.NewRGBA(image.Rect(0, 0, sw, sh))
	for y := 0; y < sh; y++ {
		y0, y1 := clampInt(y-half, 0, sh), clampInt(y+half+1, 0, sh)
		for x := 0; x < sw; x++ {
			x0, x1 := clampInt(x-half, 0, sw), clampInt(x+half+1, 0, sw)
			mean := (at(x1, y1) - at(x0, y1) - at(x1, y0) + at(x0, y0)) / int64((x1-x0)*(y1-y0))
			v := uint8(255)
			if int64(lumaAt(src, x/n, y/n)) < mean-int64(c) {
				v = 0
			}
			i := dst.PixOffset(x, y)
			dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2], dst.Pix[i+3] = v, v, v, 0xff
		}
	}
	return dst
}

// clampInt 把 v 夹到 [lo, hi]。
func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}


// lumaAt 取像素亮度（0.299R + 0.587G + 0.114B）。
func lumaAt(img *image.RGBA, x, y int) uint8 {
	b := img.Bounds()
	if x < 0 || y < 0 || x >= b.Dx() || y >= b.Dy() {
		return 255
	}
	i := img.PixOffset(b.Min.X+x, b.Min.Y+y)
	r := uint32(img.Pix[i])
	g := uint32(img.Pix[i+1])
	bl := uint32(img.Pix[i+2])
	return uint8((299*r + 587*g + 114*bl) / 1000)
}

// asRGBA 尽量零拷贝地把图像取成 *image.RGBA（截屏链路本来就产出 RGBA）。
func asRGBA(img image.Image) *image.RGBA {
	if r, ok := img.(*image.RGBA); ok {
		return r
	}
	b := img.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			dst.Set(x, y, img.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return dst
}
