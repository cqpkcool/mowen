// 精确欧氏距离变换（EDT）与由它派生的三条选区形变：扩展、收缩、边界。
//
// 这一档住在独立文件里是因为它是本族唯一带「算法结构」的一段：
// 两趟二值最近种子扫描 + 按 32 行分带的 Felzenszwalb 抛物线下包络，
// 逐格写回的行主序/列主序换算是刻意的（源注释说这是为了两次扫描都连续）。
// 选区族其余部分是逐格算术，放 selmask.go / selrange.go。
//
// 源:crates/algo/src/selection/distance.rs:4-7（三枚常量）、:15-84（edt 与 for_chunks）、
// :88-129（row_distance）；crates/algo/src/selection.rs:725-753（expand / contract / border）。
//
// 两处口径（如实写下，不当它不存在）：
//   - for_chunks 的并行分支与顺序分支取的是同一表达式（源里 wasm 那一支），
//     按行/按列切分且互不写同一格，所以本端口只写顺序一路，结果逐格相同；
//   - 真值表里 SEDT 那一族把「尺寸不一致」「0 面积」「无种子」「全种子」四条出口都跑了，
//     四条各回各的形状（空表 / 1e10 / 0），不是随口写的守卫。
package fx

import "math"

// edtNoSeed 是「这一列还没有最近的种子」的哨兵值，同时是 u32 的上界。
// 源:distance.rs:4 `const NO_SEED: u32 = u32::MAX`。
const edtNoSeed uint32 = math.MaxUint32

// edtEmptyDistance 是「整张掩码一个种子都没有」时回的距离。
// 源:distance.rs:5-6 的注释：公开 API 要求结果是有限的，所以这里给 1e10 而不是无穷大。
// 这个值有下游后果：expand 里 (r+1−d) 会因此被夹成 0，即「没选中的扩展不动任何东西」。
const edtEmptyDistance float32 = 1e10

// edtBandRows 每次处理的行数。源:distance.rs:7 `const BAND_ROWS: usize = 32`。
const edtBandRows = 32

// edt 把「哪些格是种子」算成每格到最近种子中心的欧氏距离。
//
// 源:distance.rs:15-84。返回值与 inside 等长；五条提前出口的口径逐条照源：
//   - w*h 溢出、n==0、n 与 inside 长度不符、w 或 h 超过 u32 → 回空表（不是零表）；
//   - 一个种子都没有 → 整表 edtEmptyDistance；
//   - 全是种子 → 整表 0。
//
// 尺寸闸为什么留：源里那几条 guard 是给「调用方递错长度」用的，本包对外的 w/h
// 由 Selection.Area 推出来，正常路径走不到；但真值表 SEDT 的 D7 那行（3×3 配 4 个字节）
// 就是拿它当判据的，删掉守卫那一格就杀不掉。
func edt(inside []bool, w, h int) []float32 {
	if w < 0 || h < 0 {
		// 源里 w/h 是 usize，取不到负；这一支只是 Go 的 int 会负，形状与其余几条提前出口一致（空表）。
		return []float32{}
	}
	n := w * h
	// 源:distance.rs:16 的 `w.checked_mul(h)`——Go 的 int 是 64 位，乘不溢出，
	// 但源里那条 n > isize::MAX/size_of::<u32>() 的内存上限要留着：
	// 它挡的是「尺寸大到放不下 u32 代价表」，换算成 Go 就是 int64 上界除以 4。
	if n == 0 || int64(n) > math.MaxInt64/4 || n != len(inside) || uint64(w) > math.MaxUint32 || uint64(h) > math.MaxUint32 {
		return []float32{}
	}
	anySeed, allSeed := false, true
	for _, v := range inside {
		if v {
			anySeed = true
		} else {
			allSeed = false
		}
	}
	if !anySeed {
		out := make([]float32, n)
		for i := range out {
			out[i] = edtEmptyDistance
		}
		return out
	}
	if allSeed {
		return make([]float32, n)
	}
	// 列主序的竖直距离平面：vertical[x*h+y] = 这一列的 y 到最近上下种子的格数。
	vertical := make([]uint32, n)
	for i := range vertical {
		vertical[i] = edtNoSeed
	}
	for x := 0; x < w; x++ {
		col := vertical[x*h : (x+1)*h]
		nearest := -1
		for y := range col {
			if inside[y*w+x] {
				nearest = y
			}
			if nearest >= 0 {
				col[y] = uint32(y - nearest)
			}
		}
		nearest = -1
		for y := h - 1; y >= 0; y-- {
			if col[y] == 0 {
				nearest = y
			}
			if nearest >= 0 {
				if up := uint32(nearest - y); up < col[y] {
					col[y] = up
				}
			}
		}
	}
	out := make([]float32, n)
	bandLen := w * edtBandRows
	for bandStart := 0; bandStart < n; bandStart += bandLen {
		end := bandStart + bandLen
		if end > n {
			end = n
		}
		band := bandStart / bandLen
		dst := out[bandStart:end]
		y0 := band * edtBandRows
		rows := len(dst) / w
		// 把这一带的竖直代价从列主序平面抄进行主序 costs：源里注释说明白了为什么绕这一道
		// ——直接按行读转置平面会在大画布上每像素踩一条 cache line。
		costs := make([]uint32, len(dst))
		for i := range costs {
			costs[i] = edtNoSeed
		}
		for x := 0; x < w; x++ {
			for y := 0; y < rows; y++ {
				// vertical 是列主序（第 x 列住在 vertical[x*h..(x+1)*h]），源里就是
				// `vertical.chunks_exact(h)` 取第 x 段再切 `[y0..y0+rows]`。
				costs[y*w+x] = vertical[x*h+y0+y]
			}
		}
		sites := make([]int, w)
		starts := make([]float64, w)
		for rowIdx := 0; (rowIdx+1)*w <= len(dst); rowIdx++ {
			row := costs[rowIdx*w : (rowIdx+1)*w]
			res := dst[rowIdx*w : (rowIdx+1)*w]
			rowDistance(row, res, sites, starts)
		}
	}
	return out
}

// rowDistance 一行的一维距离变换：对每个横坐标取「竖直代价² + 水平距离²」最小的那枚种子。
//
// 源:distance.rs:88-129。用的是下包络（抛物线剪枝），不是逐格全比：
// sites/starts 是两个长度 w 的复用缓冲，count 是它们的有效长度。
//
// 三个必须照抄的数值口径：
//   - 分界点用 (q²−p²)/(2(q−p)) + (q+p)/2，源注释点名「不要写成大坐标平方相减」——
//     那是 PSB 上半像素精度的来源，本端口把这条式子原样搬过来，不化简成 (q+p)/2
//     （两者只在浮点末位上等价，化简后台账里那一格就没了判据）；
//   - 分界与比较都在 float64 上做，最后一步才降回 float32（源:`(...) as f32`）；
//   - `starts[k+1] < x` 用的是严格小于，等号落在左边那一支，改成 <= 会把边界像素换一枚种子。
func rowDistance(costs []uint32, out []float32, sites []int, starts []float64) {
	count := 0
	for q, distance := range costs {
		if distance == edtNoSeed {
			continue
		}
		fq := float64(distance) * float64(distance) // 源:f64::from(distance).powi(2)；powi(2) 实测与自乘逐位相同
		start := math.Inf(-1)
		for count > 0 {
			p := sites[count-1]
			dp := float64(costs[p]) * float64(costs[p])
			start = (fq-dp)/(2.0*float64(q-p)) + float64(q+p)*0.5
			if start > starts[count-1] {
				break
			}
			count--
		}
		if count == 0 {
			start = math.Inf(-1)
		}
		sites[count] = q
		starts[count] = start
		count++
	}
	if count == 0 {
		for i := range out {
			out[i] = edtEmptyDistance
		}
		return
	}
	k := 0
	for x := range out {
		for k+1 < count && starts[k+1] < float64(x) {
			k++
		}
		site := sites[k]
		vertical := float64(costs[site])
		dx := float64(x - site)
		out[x] = float32(math.Sqrt(dx*dx + vertical*vertical))
	}
}

// Expand 把选区向外推 r 像素。源:selection.rs:725-736。
//
// 逐格口径：先按 v>=0.5 折成二值种子，再算到最近种子中心的距离 d，
// 覆盖率取 max(旧值, clamp(r+1−d, 0, 1))——分数半径因此给出部分覆盖（源注释同句）。
//
// r 的取值域是「任何 float32」，三处特别值都有判据（真值表 SEXP 的 r=NaN/−1/1e30 三行）：
//   - NaN：r+1−d 是 NaN，clampF32 放行 NaN，maxF32 取另一方 → 旧值原样留着；
//   - 负数：r+1−d 普遍 <0 → 夹成 0，等价于不动；半径 0 时 (1−d) 仍给边缘半格；
//   - 1e30：整表夹成 1。
func Expand(m []float32, w, h int, r float32) []float32 {
	inside := make([]bool, len(m))
	for i, v := range m {
		inside[i] = v >= 0.5
	}
	d := edt(inside, w, h)
	// 源:`m.iter().zip(d)`——长度不齐时取短的那一支，输出的长度因此也是短的。
	// 走到这一支的唯一条件是 w*h 与 len(m) 不符（调用方传错尺寸），真值表里没有这种行，
	// 所以这三格是「源码抄来的守卫」而不是「有判据的分支」，台账里如实标成等价体。
	n := len(m)
	if len(d) < n {
		n = len(d)
	}
	out := make([]float32, n)
	for i := 0; i < n; i++ {
		out[i] = maxF32(m[i], clampF32(r+1.0-d[i], 0, 1))
	}
	return out
}

// Contract 把选区向内收 r 像素。源:selection.rs:738-742。
//
// 形状是「取反→扩展→再取反」，不是新写一支：所以 1−v 的减法顺序、
// 以及「旧值 0.75 收不动」这类结果都来自那支 expand，别改成直接对内侧算距离。
func Contract(m []float32, w, h int, r float32) []float32 {
	inv := make([]float32, len(m))
	for i, v := range m {
		inv[i] = 1.0 - v
	}
	e := Expand(inv, w, h, r)
	out := make([]float32, len(m))
	for i, v := range e {
		out[i] = 1.0 - v
	}
	return out
}

// Border 出「选区边缘一条 2r 宽的软带」：Select › Modify › Border。
// 源:selection.rs:744-753 与其上那段实测注（Photoshop 27.11，Border 4 跨直边读得
// 63,127,191,255 | 255,191,127,63，转角内侧同式）。
//
// 距边缘 D（中心到中心）的格取 1−(D−1)/r：边缘上全选，向外 r 格淡到没有。
// 源自己写了「以前是 r 宽的硬带」，所以 (D−1) 这个偏移与 r 的除法顺序都不许化简。
//
// r<=0 直接整表 0（源里同一条 if 也顺带兜住了「两张距离表长度不齐」这种内部不变量破坏，
// 本端口 edt 的长度不齐只会来自 len(m) 与 w*h 不符，那一支同样回全 0）。
func Border(m []float32, w, h int, r float32) []float32 {
	out := make([]float32, len(m))
	inside := make([]bool, len(m))
	for i, v := range m {
		inside[i] = v >= 0.5
	}
	outside := make([]bool, len(m))
	for i, v := range inside {
		outside[i] = !v
	}
	toInside := edt(inside, w, h)
	toOutside := edt(outside, w, h)
	// 判据是 `r <= 0.0` 而不是 `!(r > 0.0)`：源里 NaN 走得进下面的逐格算式
	// （(D−1)/NaN 是 NaN，clamp 放行）所以 r=NaN 那行输出整表 NaN，
	// 换成后者会把 NaN 折成「整表 0」，SBORO 的 BD_*_NaN 那一行立刻红。
	if r <= 0.0 || len(toInside) != len(m) || len(toOutside) != len(m) {
		return out
	}
	for i, sel := range inside {
		// 源里的 `if sel { dout } else { di }`：选中的一侧量到「未选中那侧」的距离，
		// 反过来也一样——写反了就变成「带宽恒等于 1」（边缘那格永远拿得到自己那一侧的 0）。
		d := toInside[i]
		if sel {
			d = toOutside[i]
		}
		out[i] = clampF32(1.0-((d-1.0)/r), 0, 1)
	}
	return out
}
