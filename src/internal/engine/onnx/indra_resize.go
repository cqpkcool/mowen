//go:build cgo

// OpenCV 5.0.0 重采样的逐位复刻（只覆盖本路用得上的两种情形：uint8 单通道的
// INTER_AREA 与 INTER_LINEAR）。
//
// 为什么要在 Go 里复刻而不是「差一点也没关系」：Indra 的 det 输入是这张重采样出来的图，
// 它的行框由核心概率过 0.5 的连通域决定，像素差 1 就可能少检出一行。
// golden 基准（scratch/indra/goldens/<页>/arr/*_out0.npy）里的数就是 cv2 自己算的，
// 本文件的判据是「与它逐字节相同」，不是「近似」。
//
// 算法逐条对照 scratch/indra/refs/resize.cpp（OpenCV tag 5.0.0，modules/imgproc/src/resize.cpp）：
//   - 3974-3980：inv_scale = dst/src，scale = 1/inv_scale，is_area_fast 用 DBL_EPSILON 比整数性；
//   - 4025-4075：INTER_AREA 且 scale>=1 才走 area 本体（整数比走 fast，否则走 area tab）；
//   - 4079-4202：其余情形（含 INTER_AREA 放大）退回 INTER_LINEAR 的定点两抽头路径；
//   - 8U 不会进 IPP 分支（3753 行把 8u+Linear 排除，INTER_AREA 也映射到 ippLinear/ippSuper 而被排除），
//     所以 cv2 在这里用的就是上面那套通用实现——这是本文件能逐位对齐的前提。

package onnx

import (
	"math"
)

// indraDbEpsilon 是 C 的 DBL_EPSILON：2^-52（源:resize.cpp:3979 用它判「重采样比是不是整数」）。
const indraDbEpsilon = 2.220446049250313e-16

// indraInterResizeCoefScale 是 OpenCV 定点重采样的定点比例（源:resize.cpp:963 INTER_RESIZE_COEF_SCALE = 1<<11）。
const indraInterResizeCoefScale = 1 << 11

// indraRoundHalfEven 把浮点按「四舍六入五取偶」收成整数，等于 OpenCV 的 cvRound
// （x86 上 _mm_cvtsd_si32 用的就是 FE_TONEAREST）。Go 自己的 math.Round 是「五入」，
// 直接用会让 0.5 那批像素系统性偏高。
func indraRoundHalfEven(v float64) int {
	return int(math.RoundToEven(v))
}

// indraSaturateUchar 是 OpenCV 的 saturate_cast<uchar>：先 cvRound 再夹到 0..255（源:resize.cpp 各处收尾）。
func indraSaturateUchar(v float64) byte {
	i := indraRoundHalfEven(v)
	if i < 0 {
		return 0
	}
	if i > 255 {
		return 255
	}
	return byte(i)
}

// indraSaturateShort 是 OpenCV 的 saturate_cast<short>：cvRound 后夹到 int16 范围（源:resize.cpp:4150）。
func indraSaturateShort(v float32) int16 {
	i := indraRoundHalfEven(float64(v))
	if i < -32768 {
		return -32768
	}
	if i > 32767 {
		return 32767
	}
	return int16(i)
}

// indraSaturateInt 是 OpenCV 的 saturate_cast<int>(double)：cvRound（源:resize.cpp:3976 iscale_*）。
func indraSaturateInt(v float64) int {
	return indraRoundHalfEven(v)
}

// indraAreaTab 是一枚「源像素 → 目标列 + 权重」的抽头（源:resize.cpp:3080 struct DecimateAlpha）。
type indraAreaTab struct {
	si    int     // 源坐标（cn=1 时就是像素列/行号）
	di    int     // 目标坐标
	alpha float32 // 权重，float32 与 C++ 的 float 同宽
}

// indraComputeResizeAreaTab 复刻 computeResizeAreaTab（源:resize.cpp:3343-3382）：
// 每个目标像素收若干个源像素，边缘那两枚按重叠宽度给小数权重，中间整枚给 1/cellWidth。
// 两处 1e-3 的「重叠太小就不要这一枚」闸门是原样抄的，删掉会让末行/末列差 1。
func indraComputeResizeAreaTab(ssize, dsize int, scale float64) []indraAreaTab {
	tab := make([]indraAreaTab, 0, ssize*2)
	for dx := 0; dx < dsize; dx++ {
		fsx1 := float64(dx) * scale
		fsx2 := fsx1 + scale
		cellWidth := math.Min(scale, float64(ssize)-fsx1)
		sx1 := int(math.Ceil(fsx1))
		sx2 := int(math.Floor(fsx2))
		if sx2 > ssize-1 {
			sx2 = ssize - 1
		}
		if sx1 > sx2 {
			sx1 = sx2
		}
		if float64(sx1)-fsx1 > 1e-3 {
			tab = append(tab, indraAreaTab{si: sx1 - 1, di: dx, alpha: float32((float64(sx1) - fsx1) / cellWidth)})
		}
		one := float32(1.0 / cellWidth)
		for sx := sx1; sx < sx2; sx++ {
			tab = append(tab, indraAreaTab{si: sx, di: dx, alpha: one})
		}
		if fsx2-float64(sx2) > 1e-3 {
			a := math.Min(math.Min(fsx2-float64(sx2), 1.0), cellWidth) / cellWidth
			tab = append(tab, indraAreaTab{si: sx2, di: dx, alpha: float32(a)})
		}
	}
	return tab
}

// indraResizeAreaTab8U 是通用面积重采样（源:resize.cpp:3192 ResizeArea_Invoker<T=uchar,WT=float>）。
// 口径：先在 float32 上把一行源像素横向积分成 buf，再按 y 权重把 buf 累加进 sum，最后 saturate_cast<uchar>。
// 累加顺序与 C++ 一致（xtab 由小到大、ytab 由小到大），这是能逐位相同的一半原因。
func indraResizeAreaTab8U(src []byte, sw, sh, dw, dh int, scaleX, scaleY float64) []byte {
	xtab := indraComputeResizeAreaTab(sw, dw, scaleX)
	ytab := indraComputeResizeAreaTab(sh, dh, scaleY)
	dst := make([]byte, dw*dh)
	buf := make([]float32, dw)
	sum := make([]float32, dw)
	k := 0
	for dy := 0; dy < dh; dy++ {
		for dx := range sum {
			sum[dx] = 0
		}
		for ; k < len(ytab) && ytab[k].di == dy; k++ {
			e := ytab[k]
			row := src[e.si*sw : (e.si+1)*sw]
			for dx := range buf {
				buf[dx] = 0
			}
			for _, x := range xtab {
				buf[x.di] += float32(row[x.si]) * x.alpha
			}
			for dx := range sum {
				sum[dx] += e.alpha * buf[dx]
			}
		}
		for dx := 0; dx < dw; dx++ {
			dst[dy*dw+dx] = indraSaturateUchar(float64(sum[dx]))
		}
	}
	return dst
}

// indraResizeAreaFast8U 是整数比面积重采样（源:resize.cpp:2984 resizeAreaFast_Invoker<T=uchar,WT=int>）。
// 两条取整口径都照抄，因为它们实测不等价：
//   - 2x2 且单通道走 SIMD fast_mode，是整数 (和+2)>>2（半入向上）；
//   - 其余整数比走标量 sum*(1/area) 再 cvRound（半取偶）。
//     实测：2x2 里和=2 的那块得 1，3x2 里和=3 的那块得 0。
//
// 尾部不够一整块的行/列用 (float)sum/count（源:3037-3059），count 可能小于 area。
func indraResizeAreaFast8U(src []byte, sw, sh, dw, dh, isX, isY int) []byte {
	dst := make([]byte, dw*dh)
	area := isX * isY
	scale := float32(1.0) / float32(area)
	dwidth1 := sw / isX
	fast2x2 := isX == 2 && isY == 2
	for dy := 0; dy < dh; dy++ {
		sy0 := dy * isY
		row := dst[dy*dw : (dy+1)*dw]
		if sy0 >= sh {
			continue // 整行留 0（源:3014-3019）
		}
		w := 0
		if sy0+isY <= sh {
			w = dwidth1
		}
		dx := 0
		for ; dx < w; dx++ {
			sum := 0
			for sy := 0; sy < isY; sy++ {
				base := (sy0+sy)*sw + dx*isX
				for sx := 0; sx < isX; sx++ {
					sum += int(src[base+sx])
				}
			}
			if fast2x2 {
				row[dx] = byte((sum + area/2) >> 2)
			} else {
				row[dx] = indraSaturateUchar(float64(float32(sum) * scale))
			}
		}
		for ; dx < dw; dx++ { // 右端不满一块
			sx0 := dx * isX
			sum, count := 0, 0
			for sy := 0; sy < isY; sy++ {
				if sy0+sy >= sh {
					break
				}
				for sx := 0; sx < isX; sx++ {
					if sx0+sx >= sw {
						break
					}
					sum += int(src[(sy0+sy)*sw+sx0+sx])
					count++
				}
			}
			row[dx] = indraSaturateUchar(float64(float32(sum) / float32(count)))
		}
	}
	return dst
}

// indraResizeLinear8U 是定点两抽头线性重采样（源:resize.cpp:4079-4202 + 1886/1972 那两个 8U 特化）。
// areaMode 为真就是「INTER_AREA 但 scale<1（放大）」时走的那条：抽头位置用面积口径算，
// 权重仍按两点线性给（源:4116-4118）。INTER_LINEAR 的常规路径是 areaMode=false。
func indraResizeLinear8U(src []byte, sw, sh, dw, dh int, areaMode bool, invX, invY, scaleX, scaleY float64) []byte {
	xofs := make([]int, dw)
	xalpha := make([]int16, dw*2)
	xmax := dw
	for dx := 0; dx < dw; dx++ {
		var fx float32
		var sx int
		if !areaMode {
			fx = float32((float64(dx)+0.5)*scaleX - 0.5)
			sx = int(math.Floor(float64(fx)))
			fx -= float32(sx)
		} else {
			sx = int(math.Floor(float64(dx) * scaleX))
			fx = float32(float64(dx+1) - float64(sx+1)*invX)
			if fx <= 0 {
				fx = 0
			} else {
				fx -= float32(math.Floor(float64(fx)))
			}
		}
		if sx < 0 { // 左端越界：抽头钉在第 0 列、权重给满（源:4121-4126；那里顺手写的 xmin 在 8U 线性这条路上没人读）
			fx, sx = 0, 0
		}
		if sx+1 >= sw { // 右边界：从这列起都只取最后一列（源:4128-4133）
			if dx < xmax {
				xmax = dx
			}
			if sx >= sw-1 {
				fx, sx = 0, sw-1
			}
		}
		xofs[dx] = sx
		xalpha[dx*2] = indraSaturateShort((1.0 - fx) * indraInterResizeCoefScale)
		xalpha[dx*2+1] = indraSaturateShort(fx * indraInterResizeCoefScale)
	}
	yofs := make([]int, dh)
	ybeta := make([]int16, dh*2)
	for dy := 0; dy < dh; dy++ {
		var fy float32
		var sy int
		if !areaMode {
			fy = float32((float64(dy)+0.5)*scaleY - 0.5)
			sy = int(math.Floor(float64(fy)))
			fy -= float32(sy)
		} else {
			sy = int(math.Floor(float64(dy) * scaleY))
			fy = float32(float64(dy+1) - float64(sy+1)*invY)
			if fy <= 0 {
				fy = 0
			} else {
				fy -= float32(math.Floor(float64(fy)))
			}
		}
		yofs[dy] = sy
		ybeta[dy*2] = indraSaturateShort((1.0 - fy) * indraInterResizeCoefScale)
		ybeta[dy*2+1] = indraSaturateShort(fy * indraInterResizeCoefScale)
	}

	dst := make([]byte, dw*dh)
	rows := [2][]int32{make([]int32, dw), make([]int32, dw)}
	prev := [2]int{-1, -1} // -1 = 这槽还没铺过；真正的行号已被夹进 [0,sh-1]，撞不上这个哨兵
	hrow := func(buf []int32, s []byte) {
		for dx := 0; dx < xmax; dx++ {
			sx := xofs[dx]
			a0, a1 := int32(xalpha[dx*2]), int32(xalpha[dx*2+1])
			buf[dx] = int32(s[sx])*a0 + int32(s[sx+1])*a1
		}
		for dx := xmax; dx < dw; dx++ { // 尾列：单抽头，权重固定 2048（源:1916-1920 的 ONE）
			buf[dx] = int32(s[xofs[dx]]) * indraInterResizeCoefScale
		}
	}
	for dy := 0; dy < dh; dy++ {
		sy0 := yofs[dy]
		for k := 0; k < 2; k++ {
			sy := sy0 + k
			if sy < 0 { // 首行上面那一档：clip 的下界给 0（源:2168-2171）
				sy = 0
			}
			if sy > sh-1 { // 末行下一档：clip 的上界是「开区间」写法 clip(x,0,h)=>h-1（源:2168-2171 与 2220），等于按末行复制
				sy = sh - 1
			}
			if sy == prev[k] { // 上一轮已经算过的行直接留用（源:2223-2228）
				continue
			}
			prev[k] = sy
			hrow(rows[k], src[sy*sw:(sy+1)*sw])
		}
		b0, b1 := int32(ybeta[dy*2]), int32(ybeta[dy*2+1])
		S0, S1 := rows[0], rows[1]
		out := dst[dy*dw : (dy+1)*dw]
		// 竖向收尾是那条特化式（源:1989），先 >>4 再 >>16，不是等价的定点乘加。
		for x := 0; x < dw; x++ {
			out[x] = byte((((b0 * (S0[x] >> 4)) >> 16) + ((b1 * (S1[x] >> 4)) >> 16) + 2) >> 2)
		}
	}
	return dst
}

// indraResize8U 按 cv2.resize(src,(dw,dh),interpolation) 的语义重采样 uint8 单通道图。
// area=true 是 INTER_AREA，false 是 INTER_LINEAR。放大、整数比、非整数比三条分支都在里面，
// 由 indra_det_golden_test.go 的 TestIndraPageToInputGolden 拿 cv2 的真输出逐字节对。
func indraResize8U(src []byte, sw, sh, dw, dh int, area bool) []byte {
	if sw == dw && sh == dh {
		out := make([]byte, len(src))
		copy(out, src)
		return out
	}
	invX := float64(dw) / float64(sw)
	invY := float64(dh) / float64(sh)
	scaleX, scaleY := 1.0/invX, 1.0/invY
	isX, isY := indraSaturateInt(scaleX), indraSaturateInt(scaleY)
	areaFast := math.Abs(scaleX-float64(isX)) < indraDbEpsilon && math.Abs(scaleY-float64(isY)) < indraDbEpsilon
	if area && scaleX >= 1 && scaleY >= 1 {
		if areaFast && isX >= 1 && isY >= 1 {
			return indraResizeAreaFast8U(src, sw, sh, dw, dh, isX, isY)
		}
		return indraResizeAreaTab8U(src, sw, sh, dw, dh, scaleX, scaleY)
	}
	return indraResizeLinear8U(src, sw, sh, dw, dh, area, invX, invY, scaleX, scaleY)
}
