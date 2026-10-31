//go:build cgo

// Indra 的斜角搜索与整页仿射：np.arange 的角度栅格、cv2.warpAffine 的逐像素复刻、
// 行锐度打分、estimate_skew 的三层搜索，以及 _turn 里「转完那一圈还要不要再测一次角」。
//
// 逐条对照 scratch/indra/venv2/Lib/site-packages/indra_ocr/pipeline.py：
//   - _ink_thumb:102-110（255 减 INTER_AREA 缩略；**没有** preview 那句 s>=1 提前返回）
//   - _row_sharpness:113-121（warpAffine 缺省 INTER_LINEAR+BORDER_CONSTANT 0 → 逐行墨量和 → 差分平方和）
//   - estimate_skew:124-146（空白页闸 / 粗搜 46 角 / 前两 best 与 0 各展开 ±2 步 0.5 去重 / 最优再展开 ±0.5 步 0.1）
//   - rotate_page:180-186（同一支仿射换 BORDER_REPLICATE）
//   - _turn:691-713（rot90 那一圈 → k 在 1/3/VERTICAL 时重测角 → |a|>=indraSkewMin 才整页仿射）
// 另加一支源里没有、但 numpy 有的东西：np.arange 的 double 填法（refs/ctors.c:3252 的
// _calc_length 与 refs/arraytypes.c.src:3749 的 @NAME@_fill），见 indraArange 那条。
//
// 判据是 scratch/indra/goldens/skew_boundary.jsonl 里由 scratch/indra/skewgolden.py
// 调真 indra_ocr + 真 cv2 5.0.0 现跑现记的 105 笔边界账（arange 21 / ink_thumb 6 / warp 29 /
// sharpness 8 / estimate_skew 34 / turn_skew 7），逐笔由 indra_skew_golden_test.go 现跑现比，
// 本仓一个期望值都没手写。两处刻意不留容差，都是量出来的结论：
//   - warp 那 29 笔与真实现**逐枚相同**（旧 17 笔由 probe_warp_v4.py 量出 worst_pixel=0，
//     tie_* 那 8 笔由判据自己现跑现比，两组宽噪声页分开看向量支与标量支的结合序），所以逐字节比；
//   - estimate_skew 那 31 笔非空白的落点角**逐位相同**（含 14 页真页的 side=800 那一档）。
//
// 仿射的**分组**是照着本机 AVX2 分派抄的，不是纸面推导（scratch/indra/probe_warp_fma.py）：
// 整页 e2e 里 tilt5 的 rotate_page 一开始差 46 枚像素，根子就是坐标那一乘加折不折 FMA。
// 四支候选里「坐标折 FMA、行项不折」（B）与「坐标+双线性都折」（C）都与真 cv2 逐枚相同，
// 而行项也折（D）反倒差 105 枚 —— 因为源:15-16 那两句 `y*M[1]+M[2]` 是 MSVC 没折的普通两次舍入。
// 列的**分段**也是量出来的：向量块每 16 列（AVX2 的 vlanes_32=8 × 2 条累加器），
// 余下的 w%16 列走标量支（源:3142-3143 的 `x*M[0] + y*M[1] + M[2]`，另一种结合序）。
// uf 取 16 而不是 8/32：probe 在 36 张噪声页上，uf=16 全对、uf=32 差 35 枚、uf=8 差 16 枚。
// 账里那两组宽噪声页是这条分段唯一的读者：其余各笔最宽 33 列且都是平滑图案，向量支与标量支
// 逐枚同判；w=200 的两笔只分得开「尾列也走向量支」，w=208 的两笔才分得开分块大小本身。
//
// 两处**不在契约内**的平局（源里那两处顺序都是隐式的）：
//   - :138 的 np.argsort 用的是不稳定的 introsort，平局时给出的下标序与稳定排不同；
//   - :138 那枚 starts 是 Python set，:140 的 near 按 set 迭代序展开，于是「并列第一的不同角度」
//     选哪一枚会跟着它走（实测 probe_skew_order.py：8 种平局样式里 1 种 default≠stable，
//     8 组 set 里 3 组的迭代序不是 [0.0, A, B]）。
//   两者只在「精修段里有不同角度并列第一」时才改变落点，所以账里每一笔记了 winner_unique，
//   Go 侧的判据现查这一旗：账里 31 笔非空白全是 unique=1，本契约在这些页上是确定的。
//
// 整页流水那一条（__call__:716-724 的 preview → 测角 → orient 读转正页 → _turn）住在
// indra_entry.go，本文件只管它用到的算式；还差的是接线那一批（#6）。

package onnx

import (
	"math"
)

// indraSkewSide 是 estimate_skew 的缺省缩略边长（源:pipeline.py:124 的 side: int = 800）。
// 粗搜那一档用的是它的整除一半（源:135 的 side // 2，800 时就是 400），不是另一枚常量。
const indraSkewSide = 800

// indraWarpBorder 是整页仿射的边界取法，两条各对一个调用点：
// 搜索那一支走缺省 BORDER_CONSTANT(0)（源:117），转正那一支走 BORDER_REPLICATE（源:185）。
const (
	indraBorderConstant  = iota // 越界的邻域当 0（白纸上就是「墨度 0」，黑页上会露出黑边）
	indraBorderReplicate        // 每个轴各自夹到 [0, n-1]
)

// indraArange 复刻 numpy 2.4.6 的 np.arange(start, stop, step)（double 那一支）。
//
// 三条都不是想当然：
//   - 长度是 ceil((stop-start)/step)，且是**先做 double 除法再 ceil**（refs/ctors.c:3175-3188
//     与 :3449 的 _calc_length，两条入口同一式）；
//   - 第二枚是**加**出来的：buffer[1] = start + step（ctors.c:3219）；
//   - 其余各枚用的是「把 step **减回来**的那个 delta」：delta = buffer[1]-buffer[0]，
//     out[i] = start + i*delta（refs/arraytypes.c.src:3749-3760）。
//
// 为什么这一条要写这么死：delta 两头各舍一次（先被 start+step 舍掉，再被减法取回来），
// |start| 越大越脏，实测在 estimate_skew 走得到的 477 个三元组上，
// 「start+i*step」有 420 个不等、「逐项累加」有 32 个不等，只有这一式逐位相同
// （scratch/indra/probe_arange.py）。而这**不是**纸面洁癖：竖排与转 1/4/3/4 圈之外的那些页，
// 真实现落下的角就是定角栅格里第 5 枚 -1.1102230246251565e-16（不是 0.0），
// 14 页夹具里有 12 页如此（goldens/skew_boundary.jsonl 的 estimate_skew 那一族）。
func indraArange(start, stop, step float64) []float64 {
	length := int(math.Ceil((stop - start) / step))
	if length <= 0 {
		return nil
	}
	out := make([]float64, length)
	out[0] = start
	if length == 1 {
		return out
	}
	out[1] = start + step
	if length == 2 {
		return out
	}
	delta := out[1] - out[0]
	for i := 2; i < length; i++ {
		out[i] = start + float64(i)*delta
	}
	return out
}

// indraInvertAffine 把 2×3 仿射求逆并收成 float32（cv::warpAffine 里那一步，
// refs/imgwarp.cpp:2490-2500：整条逆运算在 double 上走完，最后才 static_cast<float>）。
//
// 行列式恰为 0 时 OpenCV 把倒数当 0（D = 1/D if D != 0 else 0），照抄，不补错误分支——
// 这一支的入参只有 getRotationMatrix2D(·, angle, 1.0)，尺度恒为 1、行列式恒为 1。
func indraInvertAffine(m [6]float64) [6]float32 {
	d := m[0]*m[4] - m[1]*m[3]
	if d != 0 {
		d = 1.0 / d
	} else {
		d = 0.0
	}
	a00 := m[4] * d
	a11 := m[0] * d
	a01 := m[1] * (-d)
	a10 := m[3] * (-d)
	b0 := -a00*m[2] - a01*m[5]
	b1 := -a10*m[2] - a11*m[5]
	return [6]float32{
		float32(a00), float32(a01), float32(b0),
		float32(a10), float32(a11), float32(b1),
	}
}

// indraFloorF32 是 cvFloor 在 float32 上的那一支：向负无穷取整。
//
// 没调 math.Floor 是因为它收 float64、每次升宽再降回来会让内循环多两次转换；
// Go 的 int(v) 是向零截断，负的非整值要再降一格。
func indraFloorF32(v float32) int {
	i := int(v)
	if v < float32(i) {
		i--
	}
	return i
}

// indraWarpTap 取一枚邻域像素：越界时按边界取法给值（源:117 与 :185 各一种）。
func indraWarpTap(img []byte, w, h, x, y int, border int) byte {
	switch border {
	case indraBorderReplicate:
		// cv::BORDER_REPLICATE 在每一根轴上各自夹住（两个轴独立，所以角上就是夹两回）。
		return img[max(min(y, h-1), 0)*w+max(min(x, w-1), 0)]
	default:
		// BORDER_CONSTANT 且边界值是 0：邻域越界就当 0。
		// 源里 warpAffine 还有一条「整枚像素都在界外就直接给 cval」的捷径，
		// 对 cval==0 那与「四枚邻域各自给 0」同判，所以这里只留一条。
		if x >= 0 && x < w && y >= 0 && y < h {
			return img[y*w+x]
		}
		return 0
	}
}

// indraWarpBlock 是向量支一次吃掉的列数：AVX2 那支 uf = vlanes_32*2 = 8*2（源:3077-3079 的
// uf 与 :3112 的循环步长）。**不是**可调旋钮——余下的 w%16 列走的是另一种结合序（见 indraWarpAffine8U）。
const indraWarpBlock = 16

// indraFMA32 是一次舍入的 float32 乘加 a*b+c，对应 AVX2 那支里的 v_fma。
//
// 走 float64 中转是精确的，有两步：
//   - 两枚 float32 的积在 float64 里**精确**（24+24 ≤ 53 位）；
//   - 乘积再加一枚 float32 在**本调用点的取值域**里也不出误差：页坐标 x,y < 2^16、
//     旋转矩阵元 ≤ 1，于是和的有效位最多 24+16+几位 « 53（实测 tilt5 那一页 228 万次
//     坐标乘加的 TwoSum 舍入项恒为 0，probe_warp_fma.py）。
//
// 于是收尾那次 float32 转换就是唯一一次舍入 = 真 FMA，不存在二次舍入。
func indraFMA32(a, b, c float32) float32 {
	return float32(float64(a)*float64(b) + float64(c))
}

// indraWarpPixel 取一枚输出像素：把源坐标拆成邻域下标与格内偏移，双线性插值后收成 uint8。
//
// fused 对应源里那两支：向量支（源:3146 的 CV_WARP_LINEAR_VECTOR_INTER_CALC_F32）三步都折 FMA，
// 标量支（源:3146 同名字面但走 .scalar.hpp:156-172）三步都是普通两次舍入。
// 账上这两支目前逐枚同判（probe_warp_fma.py 在 36 张噪声页上一个像素都分不开），
// 留着分开是因为真实现就是分开的——它一旦可分，这里就是唯一能对上的写法。
func indraWarpPixel(img []byte, w, h int, sx, sy float32, border int, fused bool) byte {
	ix := indraFloorF32(sx)
	iy := indraFloorF32(sy)
	frx := sx - float32(ix)
	fry := sy - float32(iy)
	a00 := float32(indraWarpTap(img, w, h, ix, iy, border))
	a01 := float32(indraWarpTap(img, w, h, ix+1, iy, border))
	a10 := float32(indraWarpTap(img, w, h, ix, iy+1, border))
	a11 := float32(indraWarpTap(img, w, h, ix+1, iy+1, border))
	var v float32
	if fused {
		v0 := indraFMA32(frx, a01-a00, a00)
		v1 := indraFMA32(frx, a11-a10, a10)
		v = indraFMA32(fry, v1-v0, v0)
	} else {
		v0 := a00 + frx*(a01-a00)
		v1 := a10 + frx*(a11-a10)
		v = v0 + fry*(v1-v0)
	}
	return indraSaturateU8(v)
}

// indraWarpAffine8U 是 cv2.warpAffine(一页 uint8 灰度, getRotationMatrix2D((w/2,h/2), degrees, 1.0), (w,h))
// 的 INTER_LINEAR 复刻（源:117 与 :184-185 调的都是它，差别只在边界取法）。
//
// 三处分段/分组都是照本机 AVX2 那支抄的（warp_kernels.simd.hpp:3046-3152），不是化简过的等价式：
//   - 前 w-w%16 列走**向量支**：行项 fl(fl(y*M1)+M2) 每行算一次，列上是 fma(M0, x, 行项)（源:61-64）。
//     早先那一版照「行项 + fl(fl(x*M0)+行项)」写，整页 e2e 里 tilt5 的转正差了 46 枚像素，
//     一路把 det 的输入顶歪、把一行置信度的第四位小数顶翻（probe_warp_fma.py 的 A 支）；
//   - 余下 w%16 列走**标量支**：`x*M[0] + y*M[1] + M[2]` 的另一种结合序（源:3142-3143），
//     即 fl(fl(fl(x*M0)+fl(y*M1))+M2)——行项不预算、也不折 FMA（probe 里 200×150 那笔
//     唯一的差像素就在最后一列）；
//   - 收尾 saturate_cast<uint8>：先升到 float64 做就近取整（平局取偶，= np.rint），再夹进 0..255。
func indraWarpAffine8U(img []byte, w, h int, degrees float64, border int) []byte {
	m := indraInvertAffine(indraRotationMatrix2D(float64(w)/2.0, float64(h)/2.0, degrees, 1.0))
	nvec := w - w%indraWarpBlock
	out := make([]byte, w*h)
	for y := 0; y < h; y++ {
		fy := float32(y)
		rowX := fy*m[1] + m[2]
		rowY := fy*m[4] + m[5]
		line := out[y*w : (y+1)*w]
		for x := 0; x < nvec; x++ {
			fx := float32(x)
			line[x] = indraWarpPixel(img, w, h, indraFMA32(m[0], fx, rowX), indraFMA32(m[3], fx, rowY), border, true)
		}
		if nvec == w {
			continue
		}
		// 标量支的两枚 y 项：源里是逐像素重算的 x*M0 + y*M1 + M2，y 项每行算一次与它同值。
		tx := fy * m[1]
		ty := fy * m[4]
		for x := nvec; x < w; x++ {
			fx := float32(x)
			sx := (fx*m[0] + tx) + m[2]
			sy := (fx*m[3] + ty) + m[5]
			line[x] = indraWarpPixel(img, w, h, sx, sy, border, false)
		}
	}
	return out
}

// indraSaturateU8 是 OpenCV 的 saturate_cast<uint8_t>（float32 那一个重载）：
// 就近取整、平局取偶，再夹进 0..255。
func indraSaturateU8(v float32) byte {
	r := math.RoundToEven(float64(v))
	if r <= 0 {
		return 0
	}
	if r >= 255 {
		return 255
	}
	return byte(r)
}

// indraInkThumb 是一页的墨度缩略（源:102-110）：255 减 INTER_AREA 缩到最长边 side。
//
// 与 indraPreview 唯一的差别就是源里那三行没有的那句话——**没有** s>=1 提前返回，
// 所以页比 side 短时也照样调 resize（OpenCV 的 INTER_AREA 在放大那一路退化成最近邻）。
// 返回的字节数 = nw*nh（行主序，宽 nw 高 nh）。
func indraInkThumb(gray []byte, gw, gh, side int) ([]byte, int, int) {
	s := float64(side) / float64(max(gh, gw))
	nw := max(1, indraRoundHalfEven(float64(gw)*s))
	nh := max(1, indraRoundHalfEven(float64(gh)*s))
	small := indraResize8U(gray, gw, gh, nw, nh, true)
	out := make([]byte, nw*nh)
	for i, v := range small {
		out[i] = 255 - v
	}
	return out, nw, nh
}

// indraMeanU8 是 numpy 的 .mean()：整页先求和再除以枚数（和是整数、上限 255*枚数，
// 在 float64 里逐枚精确，所以求和顺序不影响结果）。
func indraMeanU8(v []byte) float64 {
	if len(v) == 0 {
		return 0
	}
	var sum int64
	for _, b := range v {
		sum += int64(b)
	}
	return float64(sum) / float64(len(v))
}

// indraRowSharpness 是「把这一页转正到 degrees 之后，逐行墨量差分得有多尖」（源:113-121）。
// 越尖说明行越平，这就是搜索要最大化的那个数。
//
// 三处口径都照源：warpAffine 用缺省边界（BORDER_CONSTANT 0）；行和走 int64；
// 差分与平方在 float64 上——每一项都是整数，所以平方和也落在 2^53 之内（实测这一路的
// 上限是 3.3e13），求和顺序不影响结果。
func indraRowSharpness(ink []byte, w, h int, degrees float64) float64 {
	r := indraWarpAffine8U(ink, w, h, degrees, indraBorderConstant)
	p := make([]int64, h)
	for y := 0; y < h; y++ {
		var acc int64
		for _, v := range r[y*w : (y+1)*w] {
			acc += int64(v)
		}
		p[y] = acc
	}
	score := 0.0
	for i := 1; i < h; i++ {
		d := float64(p[i] - p[i-1])
		score += d * d
	}
	return score
}

// indraTop2 给出「按 (分数升序, 下标升序) 稳定排完之后最后两枚」的下标。
//
// 这就是源:138 那句 np.argsort(scores)[-2:] 给出的**那两枚**（谁在前谁在后不重要，
// 因为下一行就把它们塞进一枚 set）。numpy 的缺省 argsort 是不稳定的 introsort，
// 实测在 8 种平局样式上给出的「枚」与稳定排全同（scratch/indra/probe_skew_order.py，
// 其中一种样式给出的**序**不同）；至于不同角度并列第一时选哪两枚，那本来就不在契约内。
func indraTop2(scores []float64) []int {
	first, second := -1, -1
	for i, s := range scores {
		// 下标是递增扫的，所以「s >= 当前那枚」就等于「分数相等时取下标靠后的那一枚」，
		// 这正是稳定升序排把并列者按索引序留下的结果。
		if first < 0 || s >= scores[first] {
			second, first = first, i
			continue
		}
		if second < 0 || s >= scores[second] {
			second = i
		}
	}
	return []int{second, first}
}

// 搜索那三段的段号（indraSkewTrace 用它给每一笔打分归类；次序与段长就是源:135-146 的次序与段长）。
const (
	indraSkewPhaseCoarse = iota // 源:135-137 的粗搜栅格（46 枚，步 2.0，在 side/2 那一档缩略图上）
	indraSkewPhaseFine          // 源:138-143 的三个起点展开 ±2.0 步 0.5、去重（在 side 那一档上）
	indraSkewPhaseLast          // 源:144-146 的定角段 ±0.5 步 0.1（11 枚）
)

// indraSkewTrace 是整条搜索的**观察钩子**：产品里恒为 nil，只在测试里挂上，
// 每评一枚角度就收到 (段号, 角度) 一笔。
//
// 为什么要这么一枚钩子：只比最终那枚角，**分不开「候选清单变了」这一族改动**——
// 粗搜栅格少了尾角、精修段每个起点少了右端点、定角段 11 枚变 10 枚、starts 里那枚 0.0 没了，
// 这四改在 34 笔账上的落点一枚都不动（实测：只比最终角时 SK18~SK21 全部 SURVIVED）。
// 把三段各评了哪些角度逐位记下来跟真实现对（账里的 trace 字段由 scratch/indra/skewgolden.py
// 包住真 _row_sharpness 现跑现记），这一族就都有了判据。
//
// 只报角度、不报分数：分数逐位比不了——可移植的逐步 float32 与本机 AVX2 分派在最里层差
// 最后一位，一页最多差一枚像素，而一枚像素就让所在行的行和差 1、平方和那笔分数量级地动
// （实测 ruled_flat 在 -39 度差 334）。落点角由 estimate_skew 那两族判据逐位钉着，分数不在本契约内。
var indraSkewTrace func(phase int, angle float64)

// indraEstimateSkew 是「这一页要逆时针转多少度才能把行转平」（源:124-146），三层搜索：
// 粗搜 ±indraSkewMax 步 2.0 的 46 枚（在 side 的一半那一档缩略图上），
// 前两 best 与 0.0 三个起点各展开 ±2.0 步 0.5 去重（在 side 那一档上），
// 最优再展开 ±0.5 步 0.1。
//
// 三条口径必须照源：
//   - 空白页那道闸比的是 fine.mean() < 0.003*255，**在缩略之后**才比（源:132-134），
//     过了就直接返回 0.0，连搜索都不做；
//   - 两处取最大都是 Python 的 max(…, key=…)，**并列时取第一个**（严格大于才换），
//     定角那一段的 11 枚也是这个取法（源:143、:146）；
//   - 去重段那一句 seen = dict.fromkeys(near) 保序，所以打分顺序=首次出现顺序；
//     源:143 的 max 走的是**没去重**的 near，但重复的下标各处分数相同，
//     「第一个最大值」在两份清单上是同一枚，所以这里直接在去重后的 order 上走。
func indraEstimateSkew(gray []byte, gw, gh, side int) float64 {
	trace := indraSkewTrace
	if trace == nil {
		trace = func(int, float64) {}
	}
	fine, fw, fh := indraInkThumb(gray, gw, gh, side)
	if indraMeanU8(fine) < 0.003*255 {
		return 0.0
	}
	coarse, cw, ch := indraInkThumb(gray, gw, gh, side/2)
	grid := indraArange(-indraSkewMax, indraSkewMax+1e-6, 2.0)
	scores := make([]float64, len(grid))
	for i, a := range grid {
		scores[i] = indraRowSharpness(coarse, cw, ch, a)
		trace(indraSkewPhaseCoarse, a)
	}
	starts := []float64{0.0}
	for _, i := range indraTop2(scores) {
		starts = append(starts, grid[i])
	}
	near := make([]float64, 0, len(starts)*9)
	for _, s0 := range starts {
		near = append(near, indraArange(s0-2.0, s0+2.0+1e-6, 0.5)...)
	}
	seen := make(map[float64]float64, len(near))
	order := make([]float64, 0, len(near))
	for _, a := range near {
		if _, ok := seen[a]; ok {
			continue
		}
		seen[a] = indraRowSharpness(fine, fw, fh, a)
		trace(indraSkewPhaseFine, a)
		order = append(order, a)
	}
	a1 := order[0]
	for _, a := range order[1:] {
		if seen[a] > seen[a1] {
			a1 = a
		}
	}
	last := indraArange(a1-0.5, a1+0.5+1e-6, 0.1)
	vals := make([]float64, len(last))
	for i, a := range last {
		vals[i] = indraRowSharpness(fine, fw, fh, a)
		trace(indraSkewPhaseLast, a)
	}
	bestIdx := 0
	for i, v := range vals {
		if v > vals[bestIdx] {
			bestIdx = i
		}
	}
	return last[bestIdx]
}

// indraRotatePage 把整页逆时针转 degrees 度、尺寸不变（源:180-186）：
// 与搜索那一步同一支仿射，只是边界换成 BORDER_REPLICATE（转正一页不该在边上留黑）。
func indraRotatePage(gray []byte, gw, gh int, degrees float64) []byte {
	return indraWarpAffine8U(gray, gw, gh, degrees, indraBorderReplicate)
}

// indraTurnPage 是 _turn 的整条链（源:691-713）：先按类号那一圈 rot90，
// k 在 1/3/indraVertical 时（转了 1/4 圈，原先的列变成了行）拿 preview 那页**重测一次角**，
// 最后 |a| >= indraSkewMin 才整页仿射，否则把 a 归零（归零那一句是源:712，
// 它决定 page.skew 记的是 0 还是那枚连续角）。
//
// small 是源:713 传进来的那一页 preview（重测角用它，不是拿转正后的整页）；
// 传 nil 时退回源里 else 那一支——在已经 rot90 过的那页上测（_turn:705-708）。
// 返回的 ow/oh 是转完那一圈之后的页尺寸（整页仿射不改尺寸）。
//
// 源:695 只算了一枚 q（`q = 1 if k == VERTICAL else -k`），整页那一圈与探针页那一圈用的
// 都是它，只是整页那一步在源里写成了 if/elif 两支；这里收成同一枚 indraTurnRot(k)，
// 让「竖排逆时针一圈、其余顺时针 k 圈」这张表只有一个真实出处。
func indraTurnPage(gray []byte, gw, gh, k int, a float64, small []byte, sw, sh int) ([]byte, int, int, float64) {
	q := indraTurnRot(k)
	out, ow, oh := gray, gw, gh
	if k != 0 {
		out, ow, oh = indraRot90(gray, gw, gh, q)
	}
	switch k {
	case 1, 3, indraVertical:
		probe := out
		pw, ph := ow, oh
		if small != nil {
			probe, pw, ph = indraRot90(small, sw, sh, q)
		}
		a = indraEstimateSkew(probe, pw, ph, indraSkewSide)
	}
	if math.Abs(a) >= indraSkewMin {
		out = indraRotatePage(out, ow, oh, a)
	} else {
		a = 0.0
	}
	return out, ow, oh, a
}
