//go:build windows

package wechat

import "image"

// 聊天区几何：裁剪边界（聊天区在哪）+ 气泡归属（这行字是谁说的）。
//
// 这两件事合起来决定「模型看到的客户消息是哪一条」，是本包最容易出错、也最容易被
// 误判成「模型不听话」的地方。2026-09-30 真机返工把两个静态比例常量换成了图像判据：
//
//  1. 边界：微信 4.x 的聊天区由三条「横贯整区的浅灰细缝」围出来 ——
//     顶部=联系人标题栏下沿、底部=输入框上沿、左侧=会话列表右边界。
//     用固定比例裁的问题：标题栏/输入框高度是**固定像素**，它们占窗口高度的比例随窗口
//     大小变化；会话列表宽度同理。实测顶部比例 0.15 会把「滚到聊天区顶部的那条最新客户
//     消息」上沿切掉，OCR 整行识别失败（「输出9x9表」被读成 "#山XYY"）；底部比例 0.88
//     又会把输入框上半截框进来，输入框里若残留文字会被当成客户消息。
//
//  2. 气泡归属：微信我方气泡是**绿色底**，对方是白/浅灰底。原先按「文本行左边界 < 45%
//     ＝对方」判，但我方长回复换行后气泡几乎占满聊天区宽度，文本行左边界实测落在
//     0.16~0.19（与对方气泡相同）——于是我们自己的回复被判成客户消息，模型回头去回复
//     自己上一条回复里的文字碎片（实测「发送」「2026/9/30」「审委会」全出自我方回复正文），
//     对外表现就是「回复词不达意」。
const (
	// 上方行统计的 x 采样区间（相对整窗宽）：取聊天区中段。
	// 左界避开会话列表，右界必须避开**右侧头像列**（实测 0.88~0.98）——头像是有内容的方块，
	// 落在采样区间里会把「整行近乎同色」这条判据直接破坏掉，分隔缝就找不到了。
	chatProfileXLoRatio = 0.58
	chatProfileXHiRatio = 0.86

	// 分隔缝判据：行内亮度跨度小于此值（整行近乎同色）才算「缝」，否则是文字行。
	chatLineMaxSpread = 8
	// 分隔缝自身亮度区间：太暗是深色条/边框，太白说明这行就是背景。
	chatLineMinLuma = 190
	chatLineMaxLuma = 246
	// 分隔缝必须比它两侧的背景亮出这么多才算「薄缝」。
	// 背景取「紧邻的上下两行」，紧邻不比它亮时退一级取「再往外一行的两行」：微信在非整数缩放
	// （125% DPI／窗口被缩放过）下会把 1px 分隔线画成 **2px 淡带**，带内两行的紧邻行都还在带里，
	// 只有 ±2 才是真背景（实测 614x452 窗口的输入框上沿 = y275/276 两行 luma 236/234，上下都是 250）。
	// 用紧邻行优先：输入框上沿常常紧贴最后一条气泡（实测只隔 1 行白底），拿 ±2 会取到气泡本身的深色。
	// 这条判据同时排除了「色块内部的连续同色行」——那些行的两侧邻行与自己一样暗。
	chatLineMinDrop = 3
	// 裁到分隔缝之后往里再让 2 像素，避开细线本身的抗锯齿。
	chatAreaLinePad = 2

	// 标题栏下沿的搜索区间（相对整窗高）：标题栏以下、消息区上沿之上。
	chatHeaderSearchLo = 0.03
	chatHeaderSearchHi = 0.25
	// 输入框上沿的搜索区间：消息区下部到工具栏之上。
	chatInputSearchLo = 0.50
	chatInputSearchHi = 0.93

	// 分隔缝横向连通段允许的断口（像素）：分隔缝可能被圆角/图标打断几个像素。
	dividerMaxGap = 6
	// 判定「这个像素在缝上」的窄带半宽：缝近乎同色，±6 足够容下抗锯齿。
	dividerLumaTol = 6
	// 连通段至少要占整窗宽的这么多才算「横贯聊天区的缝」。
	dividerMinWidthRatio = 0.30
	// 由分隔缝横向覆盖范围推出的聊天区左边界，必须落在这个区间内才采信（相对整窗宽）。
	// 太靠左说明量到的是标题栏/窗口边；太靠右说明量到的是别的东西。
	chatAreaLeftDetectLo = 0.10
	chatAreaLeftDetectHi = 0.65

	// 气泡底色采样：文本行左右各让出这么多像素再取样（取到的是气泡内边而不是文字笔画）。
	bubbleSampleGap = 6
	// 我方气泡判定：采样列里绿点占比超过此值即判为我方气泡。
	// 微信默认我方气泡 ≈ rgb(157,242,159)（G 比 R/B 高 80+），对方是中性白/灰。
	bubbleGreenRatio = 0.5
	// 绿的判据：G 同时高出 R、B 这么多。深色主题下的深绿气泡同样满足。
	bubbleGreenMargin = 20
)

// cropChatArea 从整窗截图裁出聊天区：上/下边界用分隔缝检测定位，左边界由该缝的横向覆盖
// 范围推出；任一项检测不到就退回对应的比例常量（见本文件顶部说明，比例常量只是兜底口径）。
func cropChatArea(full image.Image) *image.RGBA {
	b := full.Bounds()
	x0 := b.Min.X + int(float64(b.Dx())*chatAreaLeftRatio)
	y0 := b.Min.Y + int(float64(b.Dy())*chatAreaTopRatio)
	y1 := b.Min.Y + int(float64(b.Dy())*chatAreaBottomRatio)

	if top, bottom, mean := detectChatAreaLines(full); top > 0 || bottom > 0 {
		if top > 0 {
			y0 = top + chatAreaLinePad
		}
		if bottom > 0 {
			y1 = bottom - chatAreaLinePad
		}
		// 左边界改用分隔缝的横向覆盖范围：微信 4.x 的输入框顶边/标题栏底边严格等于聊天区宽度，
		// 而会话列表宽度是**固定像素**，占窗口宽的比例随窗口大小漂移 —— 窗口一窄，固定比例
		// 0.40 就会切进会话列表，把别人的会话预览当成客户消息读进来（实测读到过
		// 「肖司清零」「每周新游」这类会话名/预览碎片）。分隔缝的宽度则天然跟着窗口走。
		if lx := detectChatAreaLeft(full, mean, bottom, top); lx > 0 {
			x0 = lx
		}
	}
	if y0 >= y1 { // 检测结果自相矛盾时整体退回比例口径
		y0 = b.Min.Y + int(float64(b.Dy())*chatAreaTopRatio)
		y1 = b.Min.Y + int(float64(b.Dy())*chatAreaBottomRatio)
	}
	if x0 >= b.Max.X || y0 >= y1 {
		return image.NewRGBA(image.Rect(0, 0, 0, 0))
	}
	return cropImage(full, image.Rect(x0, y0, b.Max.X, y1))
}

// detectChatAreaLines 找标题栏下沿与输入框上沿（绝对 y 坐标）；找不到的返回 -1。
// 同时回传行亮度剖面：左边界要靠分隔缝自身的亮度去量它的横向覆盖范围。
func detectChatAreaLines(full image.Image) (top, bottom int, mean []float64) {
	var spread []float64
	mean, spread = rowLumaProfile(full)
	if mean == nil {
		return -1, -1, nil
	}
	yOff := full.Bounds().Min.Y
	top = findDividerRow(mean, spread, yOff, chatHeaderSearchLo, chatHeaderSearchHi)
	bottom = findDividerRow(mean, spread, yOff, chatInputSearchLo, chatInputSearchHi)
	return top, bottom, mean
}

// detectChatAreaLeft 由分隔缝的横向覆盖范围推出聊天区左边界；推不出来返回 -1。
// 优先用输入框上沿（bottom）：它两侧都是空白，连通段最干净；其次用标题栏下沿。
func detectChatAreaLeft(full image.Image, mean []float64, bottom, top int) int {
	b := full.Bounds()
	at := func(y int) float64 {
		i := y - b.Min.Y
		if i < 0 || i >= len(mean) {
			return -1
		}
		return mean[i]
	}
	for _, y := range []int{bottom, top} {
		luma := at(y)
		if luma < 0 {
			continue
		}
		x0, x1 := dividerRowExtent(full, y, luma)
		if x0 <= 0 || x1 <= x0 {
			continue
		}
		f := float64(x0-b.Min.X) / float64(b.Dx())
		if f < chatAreaLeftDetectLo || f > chatAreaLeftDetectHi {
			continue
		}
		return x0
	}
	return -1
}

// dividerRowExtent 量出 y 这一行上「分隔缝」横向覆盖的范围 [x0,x1)（整窗坐标）。
//
// 判据用**窄带**而不是「最暗」：分隔缝本身近乎同色（行均值 lineLuma 已知，来自行剖面），
// 于是「亮度落在 lineLuma±dividerLumaTol」就是缝上的像素。用最暗值兜不住 —— 同一行里
// 常混着更暗的东西（右侧头像列实测亮度 ~90，而缝是 223），一取最暗就全被带偏。
// 允许缝被头像/圆角打断 `dividerMaxGap` 个像素；连通段长度不足整窗宽的
// `dividerMinWidthRatio` 就认为不是缝，返回 (-1,-1)。
func dividerRowExtent(full image.Image, y int, lineLuma float64) (int, int) {
	rgba := asRGBA(full)
	b := rgba.Bounds()
	if y <= b.Min.Y || y >= b.Max.Y {
		return -1, -1
	}
	lo, hi := lineLuma-dividerLumaTol, lineLuma+dividerLumaTol
	bestX0, bestX1, bestLen := -1, -1, 0
	runX0, gap := -1, 0
	for x := b.Min.X; x < b.Max.X; x++ {
		v := float64(lumaAt(rgba, x, y))
		if v >= lo && v <= hi {
			if runX0 < 0 {
				runX0 = x
			}
			gap = 0
			if x+1-runX0 > bestLen {
				bestLen, bestX0, bestX1 = x+1-runX0, runX0, x+1
			}
			continue
		}
		if runX0 >= 0 {
			gap++
			if gap > dividerMaxGap {
				runX0, gap = -1, 0
			}
		}
	}
	if bestLen < int(float64(b.Dx())*dividerMinWidthRatio) {
		return -1, -1
	}
	return bestX0, bestX1
}

// rowLumaProfile 逐行统计聊天区中段的亮度均值与行内亮度跨度（x 隔 2 像素采样）。
// 只用来找「横贯整区的细缝」，不需要全分辨率精度。
func rowLumaProfile(img image.Image) (mean, spread []float64) {
	rgba := asRGBA(img)
	b := rgba.Bounds()
	if b.Dy() < 40 || b.Dx() < 40 {
		return nil, nil
	}
	x0 := b.Min.X + int(float64(b.Dx())*chatProfileXLoRatio)
	x1 := b.Min.X + int(float64(b.Dx())*chatProfileXHiRatio)
	if x1 <= x0+4 {
		return nil, nil
	}
	mean = make([]float64, b.Dy())
	spread = make([]float64, b.Dy())
	for y := b.Min.Y; y < b.Max.Y; y++ {
		lo, hi, sum, n := 256.0, -1.0, 0.0, 0
		for x := x0; x < x1; x += 2 {
			v := float64(lumaAt(rgba, x, y))
			sum += v
			n++
			if v < lo {
				lo = v
			}
			if v > hi {
				hi = v
			}
		}
		if n == 0 {
			continue
		}
		mean[y-b.Min.Y] = sum / float64(n)
		spread[y-b.Min.Y] = hi - lo
	}
	return mean, spread
}

// findDividerRow 在 [loRatio,hiRatio] 行区间里找「横贯整区的浅灰细缝」，返回绝对 y（找不到 -1）。
//
// 判据（缺一不可）：
//   - 行内亮度跨度小（近乎同色）→ 排除文字行，也排除「色块只覆盖部分采样宽度」的气泡上下边缘；
//   - 自身亮度落在「浅灰」区间 → 排除纯背景与深色条；
//   - 比**紧邻的上下两行**都暗 `chatLineMinDrop` 以上 → 确认它是 1 像素薄缝，
//     而不是某条深色横条（深色条的中间行上下同样暗，不满足）。
//
// 区间内可能有多条候选（如输入框的圆角与阴影），取最暗的一条作为分隔缝。
func findDividerRow(mean, spread []float64, yOff int, loRatio, hiRatio float64) int {
	h := len(mean)
	if h == 0 {
		return -1
	}
	lo := int(float64(h) * loRatio)
	if lo < 1 {
		lo = 1
	}
	hi := int(float64(h) * hiRatio)
	if hi > h-1 {
		hi = h - 1
	}
	best, bestLuma := -1, 0.0
	for i := lo; i < hi; i++ {
		l := mean[i]
		if l > chatLineMaxLuma || l < chatLineMinLuma || spread[i] > chatLineMaxSpread {
			continue
		}
		if seamBackdrop(mean, i) < l+chatLineMinDrop {
			continue
		}
		if best < 0 || l < bestLuma {
			best, bestLuma = i, l
		}
	}
	if best < 0 {
		return -1
	}
	return yOff + best
}

// seamBackdrop 返回第 i 行两侧背景的亮度（取两侧较暗的一侧），用于判断 i 是不是一条薄缝。
//
// 先看紧邻的上下两行；都不比 i 亮时退一级看 ±2（原因见 chatLineMinDrop 注释：非整数缩放下
// 1px 线会变成 2px 淡带）。两级都够不着就返回一个很小的值。
func seamBackdrop(mean []float64, i int) float64 {
	best := -1.0
	for _, d := range []int{1, 2} {
		if i-d < 0 || i+d >= len(mean) {
			continue
		}
		if v := minFloat(mean[i-d], mean[i+d]); v > best {
			best = v
		}
	}
	return best
}

func minFloat(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

// markBubbleOwner 给每个 OCR 行打上「是否我方气泡」标记（按气泡底色，见文件顶部说明）。
// 就地修改传入切片，同时返回以便链式调用。
func markBubbleOwner(lines []ocrLine, img image.Image) []ocrLine {
	if len(lines) == 0 || img == nil {
		return lines
	}
	rgba := asRGBA(img)
	for i := range lines {
		lines[i].Ours = bubbleIsOurs(rgba, lines[i])
	}
	return lines
}

// bubbleIsOurs 采样该行左右两侧的气泡底色，绿色占比够高即判为我方气泡。
//
// 只采「文本行内侧紧邻的那几列」：文字笔画本身不可能是绿色，所以只要这几列里绿点过半，
// 就说明这行字压在绿色气泡上。对方气泡（白/浅灰）与页面背景都取不到绿点。
func bubbleIsOurs(rgba *image.RGBA, l ocrLine) bool {
	b := rgba.Bounds()
	if b.Dx() < 20 || b.Dy() < 20 {
		return false
	}
	w, h := float64(b.Dx()), float64(b.Dy())
	y0 := int(l.Top*h) + 2
	y1 := int(l.Bottom * h)
	if y1-y0 < 3 { // 行太薄（框不准）时退化为取整条线的中点附近一行
		mid := int((l.Top + l.Bottom) / 2 * h)
		y0, y1 = mid-1, mid+2
	}
	for _, x := range []int{int(l.Left*w) - bubbleSampleGap, int(l.Right*w) + bubbleSampleGap} {
		if x < b.Min.X || x >= b.Max.X {
			continue
		}
		if greenRatioColumn(rgba, x, y0, y1) >= bubbleGreenRatio {
			return true
		}
	}
	return false
}

// greenRatioColumn 返回 [y0,y1) 这一段里「绿色像素」的占比。
func greenRatioColumn(rgba *image.RGBA, x, y0, y1 int) float64 {
	b := rgba.Bounds()
	n, green := 0, 0
	for y := y0; y < y1; y++ {
		if y < b.Min.Y || y >= b.Max.Y {
			continue
		}
		i := rgba.PixOffset(x, y)
		r, g, bl := int(rgba.Pix[i]), int(rgba.Pix[i+1]), int(rgba.Pix[i+2])
		n++
		if g > r+bubbleGreenMargin && g > bl+bubbleGreenMargin {
			green++
		}
	}
	if n == 0 {
		return 0
	}
	return float64(green) / float64(n)
}
