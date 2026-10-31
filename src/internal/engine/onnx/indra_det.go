//go:build cgo

// Indra 检测层的移植：一页灰度 → det.onnx 的输入张量，以及 det.onnx 的输出 → 行框。
// 逐条对照 scratch/indra/venv2/Lib/site-packages/indra_ocr/det_post.py（page_to_input / decode），
// 判决口径由 scratch/indra/goldens/ 里 cv2 与 numpy 自己算出来的数组把。
//
// 这一层的数全是浮点细节：Python 的 round 是「四舍六入五取偶」、bincount 的权重是 float32 而
// 累加量是 float64、坐标外扩在 float64 上算完最后才收成 float32。这三条任何一条走偏，
// golden 对不上就会表现成「偶发少一行」。

package onnx

import "math"

// indraDetBox 是 decode 出来的一枚行框：输入像素上的 x0,y0,x1,y1 加核心概率均值。
// 与 det_post.py:151 那个五元组一一对应；float32 是最后 np.asarray(boxes, np.float32) 收的，
// 中间量按 float64 走（源:143-150），所以这里存 float64 的只有历史，交付给上层前才转 float32。
type indraDetBox [5]float64

// indraPageToInput 把一页 uint8 灰度等比缩到长边 longSide、补白到 indraInputMult 的倍数，
// 输出 det 要的 float32「墨度图」（0 = 白纸，1 = 纯墨）与那个缩放比（源:det_post.py:33-49）。
//
// 三条容易被改错的细节：
//   - 目标尺寸用「四舍六入五取偶」的 round（Python 的内建 round），不是 Go 的 math.Round；
//   - 缩小用面积法、放大用线性法（源:43 那行按 scale<1 分派），两者取整口径不同；
//   - padding 填的是 0（白纸），不是 255，所以补出来的那一条在墨度图里是 0。
//
// 返回的 x 长度是 ph*pw（行主序），scale 是那个缩放比：det 检出的框要除以它才回到原图像素。
func indraPageToInput(gray []byte, gw, gh, longSide int) (x []float32, ph, pw int, scale float64) {
	scale = float64(longSide) / float64(max(gh, gw))
	nh := max(1, indraRoundHalfEven(float64(gh)*scale))
	nw := max(1, indraRoundHalfEven(float64(gw)*scale))
	if nh != gh || nw != gw {
		if scale < 1 {
			gray = indraResize8U(gray, gw, gh, nw, nh, true)
		} else {
			gray = indraResize8U(gray, gw, gh, nw, nh, false)
		}
	}
	ph = (nh + indraInputMult - 1) / indraInputMult * indraInputMult
	pw = (nw + indraInputMult - 1) / indraInputMult * indraInputMult
	x = make([]float32, ph*pw) // 补出来的部分留零：np.zeros((ph, pw), float32)
	for y := 0; y < nh; y++ {
		row := x[y*pw : y*pw+nw]
		src := gray[y*nw : (y+1)*nw]
		for i, g := range src {
			row[i] = 1.0 - float32(g)/255.0
		}
	}
	return x, ph, pw, scale
}

// indraSigmoid32 是 numpy 那句 1/(1+np.exp(-logit)) 的等价值（源:det_post.py:126）。
// 关键是**三次 float32 收口**都要照做：numpy 先把 exp 收成 float32，加 1 再收成 float32，
// 除完再收一次；一路用 float64 只收口一次会让 score 的均值差出末位（实测 6e-8 量级，
// golden 对不上就是这里）。剩下的唯一差别是 math.Exp 的 double 精度比 numpy 的 expf 高，
// 收进 float32 后实测同值（判据：TestIndraDetDecodeGolden 逐枚比）。
func indraSigmoid32(logit float32) float32 {
	t := float32(math.Exp(float64(-logit)))
	return float32(1.0) / (float32(1.0) + t)
}

// indraDecodeDet 把 det.onnx 的 [3,oh,ow] logit 图（核心、上距离、下距离，未过 sigmoid）
// 解成行框 [N,5]，坐标在**输入张量像素**上（源:det_post.py:100-155，thresh/min_area/grow 用出厂默认）。
//
// 步骤与口径：
//  1. 核心概率过 thresh 变掩膜；
//  2. 4 邻域连通域标记，编号按「光栅序里第一次出现」递增——与 cv2 的 connectedComponentsWithStats
//     同序，所以框的先后顺序也一致（后面按行读的那步依赖这个顺序）；
//  3. 每枚连通域的上/下边不是取极值，而是把域内每个像素的 (行+0.5)*2 ∓ 距离通道**求均值**
//     （源:134-137 的 np.bincount），累加顺序是整幅图的光栅序、量是 float64；
//  4. 左右按核心带的收缩量 indraCoreXShrink 外扩，外扩量以行高 lh 为尺（源:145-147），
//     lh 有下限 1.0，avoid 零高行把外扩算成 0。
func indraDecodeDet(out []float32, oh, ow int, thresh float32, minArea int, growY, growX float64) []indraDetBox {
	// out 的三条通道按 [3][oh][ow] 平铺；第 0 条是核心 logit。
	core, dTop, dBot := out[0:oh*ow], out[oh*ow:2*oh*ow], out[2*oh*ow:3*oh*ow]
	prob := make([]float32, oh*ow)
	mask := make([]bool, oh*ow)
	for i, v := range core {
		p := indraSigmoid32(v)
		prob[i] = p
		mask[i] = p > thresh
	}

	labels := make([]int32, oh*ow)
	var left, last []int
	var area []int
	fill := make([]int, 0, 256) // 连通域遍历用的栈，整页复用（一枚栈的深度到不了页大小）
	next := int32(1)
	for y := 0; y < oh; y++ {
		for x := 0; x < ow; x++ {
			i := y*ow + x
			if !mask[i] || labels[i] != 0 {
				continue
			}
			l := next
			next++
			labels[i] = l
			fill = append(fill[:0], i)
			li, ri, n := x, x, 1
			for len(fill) > 0 {
				p := fill[len(fill)-1]
				fill = fill[:len(fill)-1]
				px := p % ow
				if px < li {
					li = px
				}
				if px > ri {
					ri = px
				}
				// 4 邻域：上下左右各一枚（源:decode 里 connectivity=4）
				for _, q := range [4]int{p - ow, p + ow, p - 1, p + 1} {
					if q < 0 || q >= len(mask) || !mask[q] || labels[q] != 0 {
						continue
					}
					if (q == p-1 && px == 0) || (q == p+1 && px == ow-1) {
						continue // 左右两枚不许跨行
					}
					labels[q] = l
					n++
					fill = append(fill, q)
				}
			}
			left = append(left, li)
			last = append(last, ri)
			area = append(area, n)
		}
	}
	n := int(next)
	if n <= 1 {
		return nil
	}

	// 光栅序把域内像素的上/下边和概率累加起来（等价 np.bincount 的 float64 累加量）。
	sumTop := make([]float64, n)
	sumBot := make([]float64, n)
	sumProb := make([]float64, n)
	cnt := make([]int, n)
	s := float32(indraOutStride)
	for i := 0; i < oh*ow; i++ {
		l := labels[i]
		if l == 0 {
			continue
		}
		ys := (float32(i/ow) + 0.5) * s
		sumTop[l] += float64(ys - dTop[i])
		sumBot[l] += float64(ys + dBot[i])
		sumProb[l] += float64(prob[i])
		cnt[l]++
	}

	boxes := make([]indraDetBox, 0, n-1)
	for l := 1; l < n; l++ {
		if area[l-1] < minArea { // 面积不足整枚丢掉（源:141）
			continue
		}
		den := float64(max(float32(cnt[l]), 1)) // np.maximum(cnt, 1)：cnt 是 float32
		y0 := sumTop[l] / den
		y1 := sumBot[l] / den
		score := sumProb[l] / den
		lh := math.Max(1.0, y1-y0)
		ex := math.Min(indraCoreXShrink*lh, 0.5*lh)
		// 左沿取连通域最左像素的外一侧、右沿取最右像素+1（= cv2 的 LEFT 与 LEFT+WIDTH），各外扩 ex。
		x0 := float64(left[l-1])*float64(indraOutStride) - ex
		x1 := float64(last[l-1]+1)*float64(indraOutStride) + ex
		boxes = append(boxes, indraDetBox{
			x0 - growX*lh,
			y0 - growY*lh,
			x1 + growX*lh,
			y1 + growY*lh,
			score,
		})
	}
	return boxes
}
