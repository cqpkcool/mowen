//go:build cgo

// Indra 识别层的「CTC 解码」这一族：greedy 输出折叠、时间步→页坐标、置信度与多条读法的择路。
// 逐条对照 scratch/indra/venv2/Lib/site-packages/indra_ocr/pipeline.py:466-514（recognize 的内层循环）。
//
// 这一层最容易错的三处都不是公式而是**数的类型与结合顺序**：
//   - 置信度是 float32 数组上的平均，numpy 用 pairwise 求和（不是顺序累加），
//     换一种加法次序末位就差一两个 ulp，而判据比的是位形；
//   - ix0/cw 在源里是 np.floor/np.ceil 留在 float64 上的标量（不是 int），后面直接参加乘加；
//   - (t+0.5)*stride*f 在源里从左到右结合，先乘 stride 再乘 f，回收成 float64。
//
// 谁调这些：分组路由（哪些行框进哪一组、哪一批）归 indra_rec 那侧的分派，本文件只管
// 「一批会话输出进来、一枚行框的读法出去」。

package onnx

import (
	"math"
)

// indraPairwiseSum32 是 numpy 的 float32 求和形状（loops.c 的 @SUM@_pairwise_sum）。
//
// 三段必须照抄，换任何一段末位都会变：
//   - n<8：从 a[0] 起顺序加；
//   - 8<=n<=128：8 条车道各按步长 8 累加（先取 a[0..7] 作初值，再吃掉接下来 (n/8-1) 组整 8 枚），
//     收成 ((r0+r1)+(r2+r3))+((r4+r5)+(r6+r7))，剩下的 <8 枚尾巴顺序加进结果；
//   - n>128：在半界 (n/2) 向下对齐到 8 处折半递归，两份结果再相加。
//
// 实测这台机器上的 291 枚行框里，keep 筛下来最多 104 枚概率，所以第三段在基准上走不到
// （台账里登记为「夹具取值域退化」），但它是 numpy 的形状本身，照抄不改。
//
// 第一段的 `n < 8` **不是装饰**：L6 的阅读顺序把 n×n 代价矩阵也喂进这里（n 取到 7），
// 改窄它就落进八车道并越界。分界与分组序各由台账的 CTRL6 与 T18 钉着。
func indraPairwiseSum32(a []float32) float32 {
	n := len(a)
	if n < 8 {
		r := a[0]
		for i := 1; i < n; i++ {
			r += a[i]
		}
		return r
	}
	if n <= indraPairwiseBlock {
		var r [8]float32
		copy(r[:], a[:8])
		i := 8
		for ; i+8 <= n; i += 8 {
			for j := 0; j < 8; j++ {
				r[j] += a[i+j]
			}
		}
		res := ((r[0] + r[1]) + (r[2] + r[3])) + ((r[4] + r[5]) + (r[6] + r[7]))
		for ; i < n; i++ {
			res += a[i]
		}
		return res
	}
	n2 := (n / 2) &^ 7
	return indraPairwiseSum32(a[:n2]) + indraPairwiseSum32(a[n2:])
}

// indraPairwiseBlock 是 numpy pairwise_sum 的块大小（loops.c 的 PW_BLOCKSIZE=128）。
const indraPairwiseBlock = 128

// indraMean32 是 numpy 的 float32 数组求平均（源:pipeline.py:486 那句 pm[keep].mean()）。
// 先按 pairwise 形状求和，再用 float32 除枚数——除法也在 float32 上做，别升 double 再降回来。
// v 非空由调用侧保证（源里 keep 全假时压根不求平均，直接给 0.0）。
func indraMean32(v []float32) float32 {
	return indraPairwiseSum32(v) / float32(len(v))
}

// indraCtcCollapse 把一枚行带的 greedy 输出折叠成 token 序列（源:pipeline.py:478-486）。
//
// seq 是每步的 argmax 类别、pmax 是每步的最大概率（两者长度都是 n=lengths[k]，
// 后面的补齐部分不参与：源:476 先按 n 切了一刀）。两条口径：
//   - 空白类（0）不进序列；
//   - 与前一步同类的那步丢掉（CTC 的重复折叠），所以第 0 步只要不是空白就一定留。
//
// 返回留下来的**时间步下标**（源:484 的 np.nonzero(keep)）、那些步上的类别、以及那些步上概率的平均
// （升成 float64 是源:486 那句 float(...) 的作为）。一枚都没留下来时 conf=0（源:486 的 else 分支）。
//
// 那句 `i > 0` 是「第 0 步没有前一步，所以不是空白就一定留」：实测 14 页 329 次读取里第 0 枚时间步**全是空白**
// （probe_domain2.py 的 STEP0_NOT_BLANK=0），所以这条特判在基准上从不落空——台账把「改成 i > 1」设成对照格 CTRL12，
// 取值域哪天动了它就会红。
func indraCtcCollapse(seq []int64, pmax []float32) (steps []int64, ids []int64, conf float64) {
	kept := make([]float32, 0, len(seq))
	for i, id := range seq {
		if id == indraBlankClass {
			continue
		}
		if i > 0 && id == seq[i-1] {
			continue
		}
		steps = append(steps, int64(i))
		ids = append(ids, id)
		kept = append(kept, pmax[i])
	}
	if len(kept) == 0 {
		return steps, ids, 0
	}
	return steps, ids, float64(indraMean32(kept))
}

// indraCtcXs 把留下来的时间步映回页上的 x（源:pipeline.py:480-486 与 501）。
//
// 尺子有三段，全在 float64 上：
//   - ix0 = floor(x0 - PAD_X*h)、cw = ceil(x1 + PAD_X*h) - ix0，h = max(1, y1-y0)
//     （和 indraCropLine 那侧的外扩同一条式子，源:481-482 特意没取整成 int）；
//   - f = cw / 单行裁切出来的宽（源:483，用的是 window=1 那枚的宽，不是喂进会话的那枚）；
//   - stride = 补白后的批宽 / max(时间步数,1)（源:474），
//     每枚 token 的 x = ix0 + (t+0.5)*stride*f，结合顺序从左到右。
//
// box 只有前四枚被读；cropW 是那枚单行裁切的宽，wm 是 pad_batch 补出来的 Wm，ts 是 ids 数组的列数。
func indraCtcXs(steps []int64, box [4]float32, cropW, wm, ts int) []float64 {
	x0, y0 := float64(box[0]), float64(box[1])
	x1, y1 := float64(box[2]), float64(box[3])
	h := math.Max(1.0, y1-y0)
	ix0 := math.Floor(x0 - indraPadX*h)
	cw := math.Ceil(x1+indraPadX*h) - ix0
	stride := float64(wm) / math.Max(1.0, float64(ts))
	f := cw / float64(cropW)
	xs := make([]float64, len(steps))
	for i, s := range steps {
		xs[i] = ix0 + (float64(s)+0.5)*stride*f
	}
	return xs
}

// indraToken 是一枚带页坐标的读出单元（源:pipeline.py:496-499 那个 (token, x) 的元组）。
//
// 两种取值按源里的 as_chars 分：基识别器交**词表下标**（IsChar=false，ID 有值，Char 空），
// 分组识别器交**字符本身**（IsChar=true，Char 有值）。下游（分词、断列、阅读顺序）就靠这个
// 分野决定走 vocab.decode 还是直接拼字符（源:586-600）。
type indraToken struct {
	Char   string
	ID     int64
	IsChar bool
	X      float64
}

// indraReading 是一枚行框最后留下的读法（源:pipeline.py:494 那个 out[j] 三元组）。
//
// 低置信度（conf < indraMinConf）时按源里的样子「框留着、文字与 token 清空」，但 Conf 照旧记账，
// 所以 Text="" 有两种来源：这页压根没行框（进不来这里）与这行读不出来。
type indraReading struct {
	Text string
	Conf float64
	Toks []indraToken
}

// indraTakeReading 是源:pipeline.py:509-514 那四行：同一枚行框被几组识别器读过时怎么择路。
//
//   - conf 不比已留下的高就整条丢弃（<= 不是 <：恰好相等时**先读的那组赢**，
//     而组序就是 meta.json 里 vocab_<组> 的键序）。实测 14 页 329 次读取里换读法 11 次、
//     两枚置信度逐位恰好相等的 0 笔，所以这条平手规则在基准上从不落空（台账对照格 CTRL9 钉着）；
//   - 换了新的就把 bestConf 一起更新；
//   - 只有 conf >= indraMinConf 才把文本与 token 记账，否则清空文本只留置信度（源:513-514）。
//
// asChars 决定 token 交字符还是交下标；交字符时按 ids 直接查表（源:496 那句 vocab.chars[i-1] 没有
// 值域过滤——实测 14 页 291 枚行框里越界下标 0 枚，因为 ids 是会话在 n_classes 上取的 argmax）。
// 返回是不是真的换下了旧读法。
func indraTakeReading(cur *indraReading, bestConf *float64, conf float64, v indraVocab, ids []int64, xs []float64, asChars bool) bool {
	if conf <= *bestConf {
		return false
	}
	*bestConf = conf
	toks := make([]indraToken, len(ids))
	for i, id := range ids {
		if asChars {
			toks[i] = indraToken{Char: v.chars[id-1], IsChar: true, X: xs[i]}
		} else {
			toks[i] = indraToken{ID: id, X: xs[i]}
		}
	}
	if conf >= indraMinConf {
		*cur = indraReading{Text: v.indraDecode(ids), Conf: conf, Toks: toks}
	} else {
		*cur = indraReading{Conf: conf}
	}
	return true
}
