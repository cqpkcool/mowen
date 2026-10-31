//go:build cgo

// Indra 识别层的「行带准备」这一族：深浅判定、单行裁切、批分派、补白成张量。
// 逐条对照 scratch/indra/venv2/Lib/site-packages/indra_ocr/rec_preproc.py。
//
// 判决口径由 scratch/indra/goldens/ 里 cv2 与 numpy 自己算出来的数组把关
// （判据在 indra_rec_golden_test.go），本文件不许自己重算规范：
// 每一处取整、每一次 float32 收口、每一个比较符都是照抄那 146 行 Python 的写法。
//
// 这一层最容易改错的是**运算顺序**而不是公式：pad_y 那句
// (window*(1+2*PAD_Y)-1)/2 与代数上等价的 window*PAD_Y+(window-1)/2 在二进制上不等价，
// 而裁出来的行带只要差一枚像素，识别结果就可能整行不同。

package onnx

import (
	"math"
	"sort"
)

// indraPercentiles256 是 rec_preproc.py:27-42 那句「按直方图取分位数」的等价实现。
//
// 为什么不排序：那是 uint8 页上的一行，256 个桶就够，Python 也是靠 bincount+cumsum 做的。
// 三条口径必须照抄：
//   - 位置 x = q*(n-1)（不是 q*n），i=floor(x)、g=x-i；
//   - 桶下标用 np.searchsorted(cum, v, side="right") = 「cum[k] <= v 的枚数」，
//     hi 那枚的针是把 i+1 **夹到 n-1**（源:38 的 min(i+1, n-1)）；
//   - 插值取「靠哪端就从哪端走」：g>=0.5 用 hi-d*(1-g)，否则 lo+d*g（源:41）。
//
// 返回 (lo, med, hi) = q ∈ (0.02, 0.5, 0.98) 的分位；n 必须 >0（源:56-57 先判空再调）。
func indraPercentiles256(b []byte) (lo, med, hi float64) {
	n := len(b)
	var hist [256]int64
	for _, v := range b {
		hist[v]++
	}
	cum := make([]int64, 256)
	var acc int64
	for i := range hist {
		acc += int64(hist[i])
		cum[i] = acc
	}
	out := [3]float64{}
	for k, q := range [3]float64{0.02, 0.5, 0.98} {
		x := q * float64(n-1)
		i := math.Floor(x)
		g := x - i
		loV := float64(indraSearchsortedRight(cum, i))
		hiV := float64(indraSearchsortedRight(cum, math.Min(i+1.0, float64(n-1))))
		d := hiV - loV
		if g >= 0.5 {
			out[k] = hiV - d*(1.0-g)
		} else {
			out[k] = loV + d*g
		}
	}
	return out[0], out[1], out[2]
}

// indraSearchsortedRight 是 np.searchsorted(cum, v, side="right")（源:37-38）。
// 返回第一个「cum[k] > v」的下标，等价于「<= v 的枚数」；cum 是非降的 int64，针 v 是 float64。
// numpy 在这里把 int64 升成 float64 再比，页像素到不了 2^53，所以两边同判。
func indraSearchsortedRight(cum []int64, v float64) int {
	lo, hi := 0, len(cum)
	for lo < hi {
		mid := (lo + hi) / 2
		if float64(cum[mid]) <= v {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo
}

// indraIsDarkLine 判一行是不是「深底浅字」（源:rec_preproc.py:45-61）。
//
// 尺子：行框里部的三分位满足 hi-med > 2*(med-lo)+8 就是暗底（亮尾更长）。
// 三条边界与源同形：
//   - 取子矩形用 int() **向零截断**（不是 floor），再 max(0,·)/min(H,·) 夹进页里；
//     检测给的框外扩过，x0 可以为负，所以这里不能换成 Floor；
//   - 下沿是 int(y1)+1（Python 切片含那一行）；
//   - 空矩形返回 false（源:56-57）。
//
// box 只有前四枚被读（源:52 的 box[:4]），dtype 是 float32——升 double 后才参加减法。
func indraIsDarkLine(gray []byte, gw, gh int, box [4]float32) bool {
	x0, y0 := float64(box[0]), float64(box[1])
	x1, y1 := float64(box[2]), float64(box[3])
	r0, r1 := max(0, int(y0)), min(gh, int(y1)+1)
	c0, c1 := max(0, int(x0)), min(gw, int(x1)+1)
	if r1 <= r0 || c1 <= c0 {
		return false
	}
	b := make([]byte, 0, (r1-r0)*(c1-c0))
	for r := r0; r < r1; r++ {
		b = append(b, gray[r*gw+c0:r*gw+c1]...)
	}
	lo, med, hi := indraPercentiles256(b)
	return hi-med > 2*(med-lo)+8
}

// indraCropLine 从一页 uint8 灰度裁出**一行**的墨度图（源:rec_preproc.py:64-101），
// 返回行主序的 float32 数组（0 = 白纸、1 = 纯墨）与它的高/宽。
//
// height 是单行高（出厂 32），window 是把窗口撑到 window 行高的倍数（识别器读 96 高时 window=3）：
//   - pad_y 按源:80 那条式子在 double 上算，别用代数等价式；
//   - 外扩的左右按**行高 h** 给（源:85，注意比例尺是 h 不是行宽）；
//   - 页外的部分补成「纸」：dark 时补 0、否则补 255（源:94），补完才重采样；
//   - 目标宽 = round(cw*height/ch) 夹进 [WIDTH_MULTIPLE, max_width]（源:97），
//     round 是半取偶（Python 的内建 round），下界 8 是时间步长口径；
//   - 重采样分支：ch>height 走面积法，否则线性法（源:98），两种都由 indraResize8U 逐位复刻；
//   - 最后 ink = float32(g)/255，浅底还要再 1-ink（源:100-101），**两次都收在 float32**。
//
// dark 由调用侧一次定死给上下两条裁切共用（源:pipeline.py:429-438），所以这里是入参而不是内部再判。
func indraCropLine(gray []byte, gw, gh int, box [4]float32, height, window int, dark bool) (ink []float32, rows, cols int) {
	padY := (float64(window)*(1.0+2.0*indraPadY) - 1.0) / 2.0
	hpx := height * window

	x0, y0 := float64(box[0]), float64(box[1])
	x1, y1 := float64(box[2]), float64(box[3])
	h := math.Max(1.0, y1-y0)
	X0, X1 := x0-indraPadX*h, x1+indraPadX*h
	Y0, Y1 := y0-padY*h, y1+padY*h

	ix0, iy0 := int(math.Floor(X0)), int(math.Floor(Y0))
	ix1, iy1 := int(math.Ceil(X1)), int(math.Ceil(Y1))
	cw, ch := max(1, ix1-ix0), max(1, iy1-iy0)
	sx0, sy0 := max(0, ix0), max(0, iy0)
	sx1, sy1 := min(gw, ix1), min(gh, iy1)

	fill := byte(255)
	if dark {
		fill = 0
	}
	crop := make([]byte, ch*cw)
	for i := range crop {
		crop[i] = fill
	}
	if sx1 > sx0 && sy1 > sy0 {
		for r := sy0; r < sy1; r++ {
			copy(crop[(r-iy0)*cw+(sx0-ix0):(r-iy0)*cw+(sx1-ix0)], gray[r*gw+sx0:r*gw+sx1])
		}
	}

	outW := max(indraWidthMul, min(indraMaxLineW, indraRoundHalfEven(float64(cw*hpx)/float64(ch))))
	resized := indraResize8U(crop, cw, ch, outW, hpx, ch > hpx)

	ink = make([]float32, hpx*outW)
	if dark {
		for i, g := range resized {
			ink[i] = float32(g) / float32(255.0)
		}
		return ink, hpx, outW
	}
	for i, g := range resized {
		ink[i] = float32(1.0) - float32(g)/float32(255.0)
	}
	return ink, hpx, outW
}

// indraWidthBatches 把行带按下标分进「宽度接近」的批（源:rec_preproc.py:117-145）。
//
// 口径三条，少一条就会换批：
//   - 排序是 Python 的 sorted(key=...)，**稳定**：同宽的行走原序，所以这里必须 SliceStable；
//   - 比宽时先夹下界：max(width, minWidth)，源:128 特意让窄行按 minWidth 参比，免得短行把批切细；
//   - 收尾闸是 (len(last)+1)*max(width,minWidth) <= maxArea（源:140）：先算「加上这一枚之后」的量。
//
// 批内顺序 = 排序后依次塞进最后一批的顺序，即按宽度递增；返回的是**原下标**。
func indraWidthBatches(widths []int, maxBatch int, maxRatio float64, minWidth, maxArea int) [][]int {
	order := make([]int, len(widths))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return widths[order[a]] < widths[order[b]] })

	var batches [][]int
	for _, i := range order {
		if len(batches) > 0 {
			last := batches[len(batches)-1]
			w := max(widths[i], minWidth)
			if len(last) < maxBatch &&
				float64(w) <= maxRatio*float64(max(widths[last[0]], minWidth)) &&
				(len(last)+1)*w <= maxArea {
				batches[len(batches)-1] = append(last, i)
				continue
			}
		}
		batches = append(batches, []int{i})
	}
	return batches
}

// indraPadBatch 把若干枚同高行带右补零拼成会话要的 [B,1,H,W] 张量（源:rec_preproc.py:104-114）。
//
// rows 是公共行高（源:106 取 lines[0].shape[0]，本路全部同高），每枚行带的长度是 rows*它的宽。
// 补齐宽度 Wm = ceil(最大实际宽/multiple)*multiple（源:107-108），widths 交的是**每枚的真实宽**
// （int64，真有效宽度，模型靠它算 CTC 时间步，不是补齐后的 Wm）。
// 补出来的部分留 0 = 白纸，与 indraPageToInput 那侧的补白同口径。
func indraPadBatch(lines [][]float32, rows, multiple int) (x []float32, b, wm int, widths []int64) {
	b = len(lines)
	m := 0
	for _, l := range lines {
		if w := len(l) / rows; w > m {
			m = w
		}
	}
	wm = (m + multiple - 1) / multiple * multiple
	x = make([]float32, b*rows*wm)
	widths = make([]int64, b)
	for i, l := range lines {
		w := len(l) / rows
		base := i * rows * wm
		for r := 0; r < rows; r++ {
			copy(x[base+r*wm:base+r*wm+w], l[r*w:r*w+w])
		}
		widths[i] = int64(w)
	}
	return x, b, wm, widths
}
