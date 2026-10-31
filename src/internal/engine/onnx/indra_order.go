//go:build cgo

// Indra 的 L6 阅读顺序层：行特征、两套基线排序（top_down 与 XY-cut）、order.onnx 那四个头的解码，
// 以及「块先定序、块内再走几何」的那条主路。
//
// 逐条对照 scratch/indra/venv2/Lib/site-packages/indra_ocr/order_post.py：
//   - line_features:27-70（16 列特征：geom 十列 + txt 六列）与 display_len:22-24、SENTENCE_END:19
//   - decode_order:73-103（行和排名起步，再做 4 轮插入式局部搜索）
//   - order_top_down:111-121（半行高内算同行，同行按左沿）
//   - order_xycut:124-154（递归取最宽的空白缝，横缝优先；无缝落回 top_down）
//   - xycut_blocks:157-188（同上，但缝宽要过 min_gap×中位行高那道闸，返回的是**块**）
//   - _cluster:265-315（same-block logits 的平均连接聚类：组间均值 >0 才并）
//   - decode_blocks_order:318-352（块由 same 头聚、块内由几何或按 cls 走行序、块间由 order 头的块均值定序）
//   - BLOCK_CLASSES/GRID_LABELS:216-231（Table=5、Table-Of-Contents=8、Form=9 这三类走「按行读」）
//   调用侧在 pipeline.py 的 reading_order:638-659：<2 行或没有 order.onnx 就走 order_xycut（:643-645）。
//
// 三条**量出来的**口径（不是假设，脚本点名在下面）：
//  1. numpy 缺省 argsort 是不稳定 introsort，而这里三处都吃它（best_cut 的 lo、decode_order 的种子行和、
//     _cluster 的 argmax）。现量：14 页夹具里 118 笔 order.xycut 与 13 笔 order.decode_order 的键
//     **一枚重复都没有**（scratch/indra/probe_order_ties.py），所以本文件一律按「值同则原索引升序」实现，
//     与真实现实测逐笔一致；边界账里带重复键的那几笔由 dup_* 旗点名（同 §4 第 3 条 skew 的 winner_unique 口径）。
//  2. feats 的第 8、9 两列是 float32 数组上的 np.log，Go 只有 double 的 math.Log，
//     实测 14 页 4656 枚里差 160 枚、最大 2 ulp，且**只在这两列**（scratch/indra/probe_feats_ulp.py）；
//     numpy 那一支走它自己的 SIMD 循环，结果随 CPU 指令集变，所以逐位相同本来就不是一个定得下来的目标。
//     判据据此写成「第 8/9 两列容 2 ulp，其余十四列逐位」。
//  3. decode_order 的 gains 是 **float64**：源里 np.concatenate(([0.0], np.cumsum(before))) 那个
//     python 浮点 0.0 把整条升了上来（实测 dtype=='d'），cumsum 本身仍是 float32 顺序累加。
//     所以这里先在 float32 里累、再逐枚升到 float64 相加，别一路用 float64 累完再比。
//
// 判据两本，都由 indra_order_golden_test.go 现跑现比，本文件一个期望值都没手写：
//   - goldens/<页>/stages.jsonl：真 line_features 的入参（ocr.reading_order 的框与文案）对 run:order
//     的 in:feats、真 order_xycut 的 118 笔、真 decode_order 的 13 笔、真 decode_blocks_order 的整条
//     出参（ocr.reading_order 的 out[0]）；
//   - goldens/order_boundary.jsonl：56 笔边界账（由 scratch/indra/ordergolden.py 现调真实现记的），
//     盖夹具走不到的七族取值——display_len 的全角与谚文、digit 占比、句末字符十一种、中位行高、
//     横竖缝**恰好等宽**、min_gap 恰好等于缝宽、聚类均值恰好 0、改善量卡在 1e-6、cls 的三类网格标签。

package onnx

import (
	"math"
	"sort"
	"strings"
)

// feats 那 16 列的分界：前 geomFeatCols 列是几何，后 textFeatCols 列看文案。
// 源:14-16 的 N_GEOM/N_TEXT/N_FEATS。
const (
	indraFeatGeomCols = 10
	indraFeatTextCols = 6
	indraFeatCols     = 16
)

// indraSentEnd 与 indraBulletChars 是源里那两串字面量（SENTENCE_END:19 与 :65 的那个 in 测试）。
// 逐字符照抄：句末那串是十一个（半角 .!?:; 加全角五枚加 U+FF0E 那枚「．」），
// 项目符那串含一枚 ASCII 连字符，改成「只认全角」会让 txt[:,2] 整列少一类。
const (
	indraSentEndChars = ".!?:;。！？：；．"
	indraBulletChars  = "•-–▪◦*·→"
)

// indraGridClassTable/Toc/Form 是 BLOCK_CLASSES（源:219-230）里 GRID_LABELS 那三类的下标。
// 这三类走「按行读」（order_top_down），其余类走 XY-cut——差别在两栏表格里的读序，别改数值。
const (
	indraGridClassTable = 5
	indraGridClassTOC   = 8
	indraGridClassForm  = 9
)

// indraFeatClassCols 是 cls 那一头的类别数（BLOCK_CLASSES 的长度，源:219-230 共十项）。
const indraFeatClassCols = 10

// indraDecodeSweeps 是 decode_order 缺省的局部搜索轮数（源:73 的 sweeps=4）。
const indraDecodeSweeps = 4

// indraGainEps 是源:98 那句 gains[k] > gains[cur] + 1e-6 的改善闸：不足这个量的换位不算更好。
const indraGainEps = 1e-6

// indraDisplayLen 是源:22-24 的 display_len：East Asian Width 为 W 或 F 的码位算两枚宽，其余一枚。
//
// 逐码位（不是逐字节、也不是逐 UTF-16 code unit——Python 的 str 是码位串）。
// 宽字表在 indra_order_tables.go，由产出 golden 的那份运行时现生成。
func indraDisplayLen(s string) int {
	n := 0
	for _, r := range s {
		if indraRuneInRanges(indraEawWideRunes, r) {
			n += 2
			continue
		}
		n++
	}
	return n
}

// indraRunePyDigit / indraRunePySpace 是 Python 的 chr(c).isdigit() 与 .isspace()。
//
// 都不等于 Go 标准库的近亲：isdigit 比 Nd 宽（² ³ ① 都算，它们是 txt[:,1] 的分子），
// isspace 比 White_Space 宽（\x1c..\x1f 与 \x85 都算，而 t.strip() 与「空文案跳过六列」吃它）。
func indraRunePyDigit(r rune) bool {
	return indraRuneInRanges(indraPyDigitRunes, r)
}

func indraRunePySpace(r rune) bool {
	return indraRuneInRanges(indraPySpaceRunes, r)
}

// indraPyStrip 是源:57 那句 t.strip()：两端各剥掉 isspace 的码位。
func indraPyStrip(s string) string {
	rs := []rune(s)
	i, j := 0, len(rs)
	for i < j && indraRunePySpace(rs[i]) {
		i++
	}
	for j > i && indraRunePySpace(rs[j-1]) {
		j--
	}
	return string(rs[i:j])
}

// indraPyIsUpper1 是「单枚码位的 str.isupper()」（源:69 的 t[0].isupper()）。
//
// 两个近亲都不对，所以取值域由生成的表给出（见 indraPyUpperRunes 顶上那段）：
//   - unicode.IsUpper 认 Lu+Lt，而 'ǅ'（Lt）的 isupper() 是 False；
//   - unicode.Is(unicode.Lu,·) 又**窄**了——CPython 的 isupper 还吃 Other_Uppercase，
//     罗马数字 Ⅰ..Ⅿ 与带圈 Ⓐ 那一类算大写，而 txt[:,5] 就吃这一枚。
//
// 后者是 features 边界账的 cjk_display_len 那一笔当场量出来的（第 4 行文案是 U+2167），
// 14 页真文案一枚都碰不到这类码位。
func indraPyIsUpper1(r rune) bool {
	return indraRuneInRanges(indraPyUpperRunes, r)
}

// indraPyIsDigitWord 是源:65 那句 t[:3].rstrip(".)").isdigit()：取前三枚码位、剥掉结尾的 . 与 )，
// 剩下的非空且全是 isdigit 才算真（空串在 Python 里 isdigit() 是 False）。
func indraPyIsDigitWord(rs []rune) bool {
	if len(rs) == 0 {
		return false
	}
	for _, r := range rs {
		if !indraRunePyDigit(r) {
			return false
		}
	}
	return true
}

// indraMedianF32 是 np.median 作用在 float32 数组上那一支（源:38 与 :116）：
// 奇数取中间那枚，偶数取**中间两枚在 float32 里**相加再除 2（numpy 的 (a+b)/2 就在 float32 上做，
// 不升 double），返回 float32。
func indraMedianF32(v []float32) float32 {
	n := len(v)
	if n == 0 {
		return 0
	}
	s := make([]float32, n)
	copy(s, v)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

// indraLineFeatures 把 n 枚行框（[n][4] 展平的 float32：x0,y0,x1,y1）连页尺寸与文案做成 n×16 特征
// （源:27-70）。texts 为 nil 就是源里 texts=None 那一支：六列 txt 全零。
//
// 三条取整路径分毫不许混，因为这就是源里的形状：
//   - geom 前九列在 **float32** 上做（除法、减法、log 的入参都是 float32，页宽高先把整数换成 float32）；
//   - 第十列 med_h/H*20.0 在 **float64** 上算（源:50 的 np.full 收到的是 python 浮点，dtype 是 d），
//     然后随 stack/concatenate 升到 float64、末尾 astype(float32) 一起窄回来——前九列那一趟往返无损；
//   - txt 六列各是 python float64 算完再塞进 float32 格（源:62-69 的逐格赋值）。
func indraLineFeatures(boxes []float32, pageW, pageH int, texts []string) []float32 {
	n := len(boxes) / 4
	if n == 0 {
		return nil
	}
	wf := make([]float32, n)
	hf := make([]float32, n)
	hs := make([]float32, n)
	for i := 0; i < n; i++ {
		b := boxes[i*4 : i*4+4]
		// 源:36-37 的 np.maximum(x1-x0, 1e-3)：减法在 float32 上做，1e-3 先窄成 float32。
		wf[i] = max32(b[2]-b[0], float32(1e-3))
		hf[i] = max32(b[3]-b[1], float32(1e-3))
		hs[i] = hf[i]
	}
	// 源:38 的 float(np.median(h))：float32 的中位数再 widen 成 float64（无损）。
	medH := float64(indraMedianF32(hs))
	W := float32(pageW)
	H := float32(pageH)

	out := make([]float32, n*indraFeatCols)
	for i := 0; i < n; i++ {
		b := boxes[i*4 : i*4+4]
		row := out[i*indraFeatCols:]
		row[0] = b[0] / W
		row[1] = b[1] / H
		row[2] = b[2] / W
		row[3] = b[3] / H
		row[4] = (b[0] + b[2]) / float32(2*pageW)
		row[5] = (b[1] + b[3]) / float32(2*pageH)
		row[6] = wf[i] / W
		// 源:48 的 np.log(h / med_h)：除法在 float32 里（med_h 先窄成 float32），log 见文件头第 2 条。
		row[7] = float32(math.Log(float64(hf[i] / float32(medH))))
		// 源:49 的 np.log(w / h) / 4.0：除以 4 是 2 的幂，float32 里精确。
		row[8] = float32(math.Log(float64(wf[i]/hf[i])) / 4.0)
		// 源:50 的 np.full(n, med_h / H * 20.0)：整式在 float64 上算完，末尾统一窄。
		row[9] = float32(medH / float64(pageH) * 20.0)
	}

	if texts == nil {
		return out
	}
	for i := 0; i < n && i < len(texts); i++ {
		// 源:56-59：strip 后为空就整行跳过（六列留零）。
		t := []rune(indraPyStrip(texts[i]))
		if len(t) == 0 {
			continue
		}
		row := out[i*indraFeatCols:]
		// 源:62 log1p(display_len)/5.0 与 源:63 数字占比：都是 float64 算完再窄。
		row[indraFeatGeomCols+0] = float32(math.Log1p(float64(indraDisplayLen(string(t)))) / 5.0)
		digits := 0
		for _, r := range t {
			if indraRunePyDigit(r) {
				digits++
			}
		}
		row[indraFeatGeomCols+1] = float32(float64(digits) / float64(len(t)))
		// 源:64-66：首枚是项目符，或「前三枚剥掉结尾的 . 与 ) 之后全是数字」且长度大于 3。
		head3 := t
		if len(head3) > 3 {
			head3 = head3[:3]
		}
		bulleted := strings.ContainsRune(indraBulletChars, t[0]) ||
			(indraPyIsDigitWord(indraPyStripRight([]rune(string(head3)), ".)")) && len(t) > 3)
		row[indraFeatGeomCols+2] = b2f(bulleted)
		row[indraFeatGeomCols+3] = b2f(t[len(t)-1] == '-')
		row[indraFeatGeomCols+4] = b2f(strings.ContainsRune(indraSentEndChars, t[len(t)-1]))
		row[indraFeatGeomCols+5] = b2f(indraPyIsUpper1(t[0]))
	}
	return out
}

// indraPyStripRight 是 str.rstrip(".)")：只从尾部剥这两枚。
func indraPyStripRight(rs []rune, cutset string) []rune {
	j := len(rs)
	for j > 0 && strings.ContainsRune(cutset, rs[j-1]) {
		j--
	}
	return rs[:j]
}

// b2f 是源里遍布的 float(True/False)。
func b2f(v bool) float32 {
	if v {
		return 1
	}
	return 0
}

// max32 是 np.maximum 的两参数版（NaN 不进这一族：框由 det 算出，全是有限值）。
func max32(a, b float32) float32 {
	if a > b {
		return a
	}
	return b
}

// indraArgsortF32 给 keys 的升序下标，值同则**原索引升序**（口径见文件头第 1 条）。
func indraArgsortF32(keys []float32) []int {
	idx := make([]int, len(keys))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(i, j int) bool { return keys[idx[i]] < keys[idx[j]] })
	return idx
}

// indraArgsortF64 是上面那位的 float64 版（_cluster 全程在 float64 上走，源:277）。
func indraArgsortF64(keys []float64) []int {
	idx := make([]int, len(keys))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(i, j int) bool { return keys[idx[i]] < keys[idx[j]] })
	return idx
}

// indraGatherRows 按 ids 从展平的 [n][4] 里挑行（源里 boxes[ids] 的那次 fancy index）。
func indraGatherRows(boxes []float32, ids []int) []float32 {
	out := make([]float32, 0, len(ids)*4)
	for _, i := range ids {
		out = append(out, boxes[i*4:i*4+4]...)
	}
	return out
}

// indraOrderTopDown 是最笨的那条基线：自上下行、同行内自左至右（源:111-121）。
//
// 同行判据是「中心落在半枚中位行高之内」——round 是 CPython 的**平局取偶**，
// 而 cy 与 h 都在 float32 里算（源:115-116），除完再 widen 给 round。
// 排序用 CPython 的 sorted（稳定），所以两枚键全同的框按原索引。
func indraOrderTopDown(boxes []float32) []int {
	n := len(boxes) / 4
	if n == 0 {
		return nil
	}
	hs := make([]float32, n)
	cy := make([]float32, n)
	for i := 0; i < n; i++ {
		b := boxes[i*4 : i*4+4]
		hs[i] = b[3] - b[1]
		cy[i] = (b[1] + b[3]) / 2
	}
	// 源:116 的 np.median(boxes[:,3]-boxes[:,1])：float32 中位数，然后 max(h*0.5, 1e-3) 也在 float32 里。
	step := max32(indraMedianF32(hs)*0.5, float32(1e-3))
	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(i, j int) bool {
		a, b := idx[i], idx[j]
		ka := indraRoundHalfEven(float64(cy[a] / step))
		kb := indraRoundHalfEven(float64(cy[b] / step))
		if ka != kb {
			return ka < kb
		}
		return boxes[a*4] < boxes[b*4]
	})
	return idx
}

// indraBestCut 是 best_cut（源:132-141 与 :166-176，两处逐字相同）：
// 沿 axis 那一轴找**最宽**的空白缝，返回缝宽、切点（在按 lo 排好的下标里）与那串下标。
//
// axis==1 用 y0/y1（横缝，把页切成上下两段），axis==0 用 x0/x1（竖缝，切成左右两段）。
// 只记「严格大于」的缝（源:138 的 gap > best_gap），所以等宽时留**先**碰到的那个切点。
func indraBestCut(boxes []float32, axis int) (float32, int, []int) {
	n := len(boxes) / 4
	lo := make([]float32, n)
	hi := make([]float32, n)
	for i := 0; i < n; i++ {
		b := boxes[i*4 : i*4+4]
		if axis == 1 {
			lo[i], hi[i] = b[1], b[3]
		} else {
			lo[i], hi[i] = b[0], b[2]
		}
	}
	o := indraArgsortF32(lo)
	if len(o) == 0 {
		return 0, -1, o
	}
	end := hi[o[0]]
	bestGap, bestK := float32(0), -1
	for k := 1; k < len(o); k++ {
		gap := lo[o[k]] - end
		if gap > bestGap {
			bestGap, bestK = gap, k
		}
		if hi[o[k]] > end {
			end = hi[o[k]]
		}
	}
	return bestGap, bestK, o
}

// indraXycutRec 是 order_xycut 里那个 rec（源:143-152）。
func indraXycutRec(boxes []float32, ids []int) []int {
	if len(ids) <= 1 {
		out := make([]int, len(ids))
		copy(out, ids)
		return out
	}
	b := indraGatherRows(boxes, ids)
	gy, ky, oy := indraBestCut(b, 1)
	gx, kx, ox := indraBestCut(b, 0)
	if ky < 0 && kx < 0 {
		td := indraOrderTopDown(b)
		out := make([]int, len(td))
		for i, t := range td {
			out[i] = ids[t]
		}
		return out
	}
	// 源:151 的 (ky, oy) if gy >= gx：横竖缝**恰好等宽**时切横缝（上面先落进那一段）。
	var k int
	var o []int
	if gy >= gx {
		k, o = ky, oy
	} else {
		k, o = kx, ox
	}
	// 源:152 的 rec([ids[i] for i in o[:k]])：oy/ox 是**那一段自己**的下标（b 是按 ids 挑出来的），
	// 必须过一层 ids 才是页上的行号。顶层 ids 恒等，所以这一层只在第二次往下的递归里才露出来。
	left := make([]int, k)
	for i, idx := range o[:k] {
		left[i] = ids[idx]
	}
	right := make([]int, len(o)-k)
	for i, idx := range o[k:] {
		right[i] = ids[idx]
	}
	return append(indraXycutRec(boxes, left), indraXycutRec(boxes, right)...)
}

// indraOrderXycut 递归 XY-cut：任一轴上最宽的空白缝先切，横切上半优先、竖切左半优先（源:124-154）。
// 没有缝可切时落回 indraOrderTopDown——这也是 order.onnx 不在盘上时整页唯一的那条活路。
func indraOrderXycut(boxes []float32) []int {
	n := len(boxes) / 4
	ids := make([]int, n)
	for i := range ids {
		ids[i] = i
	}
	return indraXycutRec(boxes, ids)
}

// indraXycutBlocks 是 xycut_blocks（源:157-188）：同样的递归切缝，但缝宽要 **>= min_gap×中位行高**
// 才算一块的分界，切不动就把手上这批整体当一块、块内按 indraOrderXycut 排。
//
// 用在「order 模型不认识这一页」的那两支上（竖排页、读成了转向）。中位行高 h 在源:164 是
// float(np.median(...))——先取 float32 中位数再 widen，而闸口那一句 gap >= min_gap*h 里
// gap 是 float32、min_gap*h 是 python float64，比的是 widen 后的 float32（无损）。
func indraXycutBlocks(boxes []float32, minGap float32) [][]int {
	n := len(boxes) / 4
	if n == 0 {
		return nil
	}
	hs := make([]float32, n)
	for i := 0; i < n; i++ {
		b := boxes[i*4 : i*4+4]
		hs[i] = b[3] - b[1]
	}
	h := float64(indraMedianF32(hs))
	ids := make([]int, n)
	for i := range ids {
		ids[i] = i
	}
	return indraXycutBlocksRec(boxes, ids, minGap, h)
}

func indraXycutBlocksRec(boxes []float32, ids []int, minGap float32, h float64) [][]int {
	if len(ids) > 1 {
		b := indraGatherRows(boxes, ids)
		gy, ky, oy := indraBestCut(b, 1)
		gx, kx, ox := indraBestCut(b, 0)
		gap, k, o := gy, ky, oy
		if gx > gy {
			gap, k, o = gx, kx, ox
		}
		// 源:184：k>=0 且 gap 过 min_gap*h 才真切（等号算过，实测 gap==min_gap*h 那笔给两块）。
		if k >= 0 && float64(gap) >= float64(minGap)*h {
			// 与 indraXycutRec 同一条：o 是 b 的局部下标，过一层 ids 才是页上的行号。
			left := make([]int, k)
			for i, idx := range o[:k] {
				left[i] = ids[idx]
			}
			right := make([]int, len(o)-k)
			for i, idx := range o[k:] {
				right[i] = ids[idx]
			}
			return append(indraXycutBlocksRec(boxes, left, minGap, h),
				indraXycutBlocksRec(boxes, right, minGap, h)...)
		}
	}
	b := indraGatherRows(boxes, ids)
	inner := indraOrderXycut(b)
	out := make([]int, len(inner))
	for i, t := range inner {
		out[i] = ids[t]
	}
	return [][]int{out}
}

// indraLogSigmoid32 是源:85 的 lp = -np.logaddexp(0.0, -a)，即 log(sigmoid(a))。
//
// 写成「分正负两支的 log1p(exp(·))」是为了不因 a 很大而 exp 上溢；a 是 float32，两支都在
// float32 窄回来之前用 float64 算（见文件头第 2 条：与 numpy 的 float32 SIMD log 差 ≤2 ulp，
// 这一列不进逐位契约，契约是**最终行序**——账里每笔都带了 ±1e-5 的 robust 旗）。
func indraLogSigmoid32(a float32) float32 {
	x := float64(a)
	if x >= 0 {
		return float32(-math.Log1p(math.Exp(-x)))
	}
	return float32(x - math.Log1p(math.Exp(x)))
}

// indraDecodeOrder 从两两比较的 logit 矩阵（展平的 [n][n]）解出阅读顺序（源:73-103）。
//
// 起步是「行和排名」（本行赢过的减去输给别人的），再做 sweeps 轮**插入式**局部搜索：
// 每枚取出来，插回让两两关系的对数概率总和最大的位置。与相邻交换不同，插入能把
// 「被排到下一栏之后的一栏末行」这种一次挪远的情况纠正回来。
// 每个位置的收益 = 它左边各枚对它赢的次数 + 右边各枚对它输的次数，源里用两次 cumsum 摊平。
func indraDecodeOrder(a []float32, n int, sweeps int) []int {
	if n <= 1 {
		out := make([]int, n)
		for i := range out {
			out[i] = i
		}
		return out
	}
	lp := make([]float32, n*n)
	for i := range lp {
		lp[i] = indraLogSigmoid32(a[i])
	}
	// 源:86：np.argsort(-lp.sum(1) + lp.sum(0))。
	// 行和走 numpy 的 pairwise 形状（归约轴是连续的），列和走顺序累加（归约轴是带步长的，
	// numpy 的 pairwise 快路只用在连续归约上）——两条次序在这儿不同末位，别「顺手统一」。
	rowSum := make([]float32, n)
	colSum := make([]float32, n)
	for i := 0; i < n; i++ {
		row := lp[i*n : (i+1)*n]
		rowSum[i] = indraPairwiseSum32(row)
	}
	for j := 0; j < n; j++ {
		var s float32
		for i := 0; i < n; i++ {
			s += lp[i*n+j]
		}
		colSum[j] = s
	}
	key := make([]float32, n)
	for i := 0; i < n; i++ {
		key[i] = -rowSum[i] + colSum[i]
	}
	order := indraArgsortF32(key)

	for _ = range sweeps {
		improved := false
		snapshot := make([]int, len(order))
		copy(snapshot, order)
		for _, x := range snapshot {
			cur := -1
			rest := make([]int, 0, n-1)
			for i, v := range order {
				if v == x {
					if cur < 0 {
						cur = i
					}
					continue
				}
				rest = append(rest, v)
			}
			// before[j] = lp[rest[j]][x]（x 排在它们之后 ⇒ 它们赢 x 的对数概率）
			// after[j]  = lp[x][rest[j]]（x 排在它们之前）
			before := make([]float64, len(rest))
			after := make([]float64, len(rest))
			for j, r := range rest {
				before[j] = float64(indraLpAt(r, x, n, lp))
				after[j] = float64(indraLpAt(x, r, n, lp))
			}
			// 源:93-95：left = [0] + cumsum(before)（正向顺序累加，float32 里）；
			// right = reverse(cumsum(reverse(after))) + [0]。
			left := make([]float64, len(rest)+1)
			left[0] = 0
			var acc float32
			for j := 0; j < len(rest); j++ {
				acc += float32(before[j])
				left[j+1] = float64(acc)
			}
			right := make([]float64, len(rest)+1)
			right[len(rest)] = 0
			acc = 0
			for j := len(rest) - 1; j >= 0; j-- {
				acc += float32(after[j])
				right[j] = float64(acc)
			}
			gains := make([]float64, len(rest)+1)
			for k := range gains {
				gains[k] = left[k] + right[k]
			}
			best := 0
			for k := 1; k < len(gains); k++ {
				if gains[k] > gains[best] {
					best = k
				}
			}
			if gains[best] > gains[cur]+indraGainEps {
				next := make([]int, 0, n)
				next = append(next, rest[:best]...)
				next = append(next, x)
				next = append(next, rest[best:]...)
				order = next
				improved = true
			}
		}
		if !improved {
			break
		}
	}
	return order
}

// indraLpAt 从展平的 [n][n] 里取 lp[i][j]，省掉调用点各写一遍下标。
func indraLpAt(i, j, n int, lp []float32) float32 {
	return lp[i*n+j]
}

// indraClusterSame 把 same-block 的 logit 矩阵（展平 [n][n]）聚成组（源:265-315）。
//
// 平均连接：只要「两组之间的均值 logit」最大且 **>0**（概率过半）就并起来。
// 与连通域不同，一对错的不会把两组硬拉到一块。全程 float64（源:277 那句 astype）。
// 合并只改这一组的行与列，每行另记住自己最好的搭档，所以一页 n 行约 n^2 而不是 n^3。
func indraClusterSame(same []float32, n int) [][]int {
	if n == 0 {
		return nil
	}
	S := make([]float64, n*n)
	for i, v := range same {
		S[i] = float64(v)
	}
	for i := 0; i < n; i++ {
		S[i*n+i] = 0
	}
	size := make([]float64, n)
	alive := make([]bool, n)
	members := make([][]int, n)
	for i := range size {
		size[i] = 1
		alive[i] = true
		members[i] = []int{i}
	}
	M := make([]float64, n*n)
	copy(M, S)
	negInf := math.Inf(-1)
	for i := 0; i < n; i++ {
		M[i*n+i] = negInf
	}
	best := make([]int, n)
	bestV := make([]float64, n)
	for i := 0; i < n; i++ {
		best[i] = indraArgmaxFirst(M[i*n : (i+1)*n])
		bestV[i] = M[i*n+best[i]]
	}

	for range n - 1 {
		a := indraArgmaxFirst(bestV)
		b := best[a]
		if bestV[a] <= 0 {
			break
		}
		if b < a {
			a, b = b, a
		}
		for j := 0; j < n; j++ {
			S[a*n+j] += S[b*n+j]
			S[j*n+a] += S[j*n+b]
		}
		S[a*n+a] = 0
		size[a] += size[b]
		alive[b] = false
		members[a] = append(members[a], members[b]...)

		row := make([]float64, n)
		for j := 0; j < n; j++ {
			row[j] = S[a*n+j] / (size[a] * size[j])
		}
		for j := 0; j < n; j++ {
			if !alive[j] {
				row[j] = negInf
			}
		}
		row[a] = negInf
		copy(M[a*n:(a+1)*n], row)
		for j := 0; j < n; j++ {
			M[j*n+a] = row[j]
		}
		for j := 0; j < n; j++ {
			M[b*n+j] = negInf
			M[j*n+b] = negInf
		}
		bestV[b] = negInf
		best[a] = indraArgmaxFirst(row)
		bestV[a] = row[best[a]]

		// 源:307-311：搭档变成 a 或 b 的那些活行要重算。
		for j := 0; j < n; j++ {
			if !alive[j] || j == a || (best[j] != a && best[j] != b) {
				continue
			}
			best[j] = indraArgmaxFirst(M[j*n : (j+1)*n])
			bestV[j] = M[j*n+best[j]]
		}
		// 源:312-314：新行比旧搭档更好的那些行，直接把搭档改成 a。
		for j := 0; j < n; j++ {
			if !alive[j] || j == a || !(row[j] > bestV[j]) {
				continue
			}
			best[j] = a
			bestV[j] = row[j]
		}
	}

	out := make([][]int, 0, n)
	for i := 0; i < n; i++ {
		if !alive[i] {
			continue
		}
		g := make([]int, len(members[i]))
		copy(g, members[i])
		sort.Ints(g)
		out = append(out, g)
	}
	return out
}

// indraArgmaxFirst 是 numpy 的 argmax：平局取**第一枚**（源里 M.argmax / np.argmax 全靠这条）。
func indraArgmaxFirst(v []float64) int {
	b := 0
	for i := 1; i < len(v); i++ {
		if v[i] > v[b] {
			b = i
		}
	}
	return b
}

// indraGridClass 判 cls 里这一 argmax 下标是不是「按行读」的那三类（源:216 的 GRID_LABELS）。
func indraGridClass(id int) bool {
	return id == indraGridClassTable || id == indraGridClassTOC || id == indraGridClassForm
}

// indraDecodeBlocksOrder 是带版面头的那条主路（源:318-352）：
// 块由 same 头聚类定（与顺序无关），块内的行按几何走 XY-cut、或（cls 判成表格/表单/目录时）按行走 top_down，
// 块与块之间由 order 头的「块间平均 logit」定序。
//
// cls 传 nil 就是源里 cls=None 那一支（不看类别）。hasCls 单独传是因为 texts/cls 的「没有」在 Go 里
// 用 nil 表达就够，调用侧（pipeline 的 reading_order）要么三头齐全、要么整条不走这一支。
// 块间那枚矩阵是 G·a·Gᵀ（G 是「成员 × 1/块大小」），源里就一次矩阵乘，上三角减下三角再窄成 float32。
func indraDecodeBlocksOrder(a, same, boxes, cls []float32, n int) []int {
	if n <= 1 {
		out := make([]int, n)
		for i := range out {
			out[i] = i
		}
		return out
	}
	blocks := indraClusterSame(same, n)
	inner := make([][]int, 0, len(blocks))
	for _, blk := range blocks {
		bx := indraGatherRows(boxes, blk)
		var local []int
		if cls != nil && indraGridClass(indraBlockArgClass(cls, blk)) {
			local = indraOrderTopDown(bx)
		} else {
			local = indraOrderXycut(bx)
		}
		got := make([]int, len(local))
		for i, t := range local {
			got[i] = blk[t]
		}
		inner = append(inner, got)
	}

	m := len(blocks)
	// 源:346-352：G 是 m×n 的 float64，每行是「本块成员 × 1/块大小」；上三角(G·a·Gᵀ) 减下三角。
	// 直接把那两次矩阵乘按块的成员展开算（G 每行只有 len(blk) 枚非零），求和次序与源里同一趟：
	// 先对内层轴 j 累加，再对成员累加——BLAS 的分块顺序本来就不定，账里每笔都带 robust 旗。
	U := make([]float64, m*m)
	for k := 0; k < m; k++ {
		for q := 0; q < m; q++ {
			if q <= k {
				continue
			}
			var s float64
			den := float64(len(blocks[k])) * float64(len(blocks[q]))
			for _, p := range blocks[k] {
				for _, j := range blocks[q] {
					s += float64(a[p*n+j])
				}
			}
			U[k*m+q] = s / den
		}
	}
	ab := make([]float32, m*m)
	for k := 0; k < m; k++ {
		for q := 0; q < m; q++ {
			ab[k*m+q] = float32(U[k*m+q] - U[q*m+k])
		}
	}
	bo := indraDecodeOrder(ab, m, indraDecodeSweeps)
	var out []int
	for _, k := range bo {
		out = append(out, inner[k]...)
	}
	return out
}

// indraBlockArgClass 取一块里 cls 的**列和 argmax**（源:338 那句 int(cls[b].sum(0).argmax())）。
//
// 归约轴（块内成员）是带步长的，所以 numpy 走顺序累加而不是 pairwise；argmax 平局取第一枚。
func indraBlockArgClass(cls []float32, blk []int) int {
	cols := make([]float32, indraFeatClassCols)
	for _, r := range blk {
		row := cls[r*indraFeatClassCols : (r+1)*indraFeatClassCols]
		for c := range cols {
			cols[c] += row[c]
		}
	}
	best := 0
	for c := 1; c < len(cols); c++ {
		if cols[c] > cols[best] {
			best = c
		}
	}
	return best
}

// indraReadingOrder 是源里 reading_order:638-659 那条**分支闸**本身：
// 少于两枚框、或 order.onnx 不在盘上（hasOrder=false）→ 只走 XY-cut 那条基线；
// 三头齐全 → decode_blocks_order 那条主路。
//
// a/same/cls 只在 hasOrder=true 时才被读，所以调用侧可以全传 nil——接线那一批（#6）按「模型在不在盘上」给旗。
// 这一支是「模型不在盘上不许整页失败、也不许静默换成别的引擎」那条裁定唯一能被静态钉住的形状。
func indraReadingOrder(boxes []float32, a, same, cls []float32, hasOrder bool) []int {
	n := len(boxes) / 4
	// 源:642 的 `len(boxes) < 2 or self.order is None`；一枚都没有时 indraOrderXycut 自己回空。
	if n < 2 || !hasOrder {
		return indraOrderXycut(boxes)
	}
	return indraDecodeBlocksOrder(a, same, boxes, cls, n)
}
