//go:build cgo

// L6 阅读顺序这一层的差分账：期望值全部来自 scratch/indra/goldens/ 里真实现记下的记录，
// 本文件一个期望值都没手写。
//
// 两本账的分工是**数出来的**（不是猜）：
//   - goldens/<页>/stages.jsonl 里这一族只有四支被夹具走到过：order.xycut 118 笔（13 页，blank 那页 0 枚框所以一笔没有）、
//     order.decode_order 13 笔、ocr.reading_order 14 页各一笔（整条主路的出参）、run:order 13 笔
//     （那次会话真收到的 in:feats，拿来当 line_features 的期望）。为什么真 line_features / _cluster /
//     decode_blocks_order / order_top_down / xycut_blocks 五族在 stages 里一枚都没有：golden.py 只给
//     order_post 的函数套了壳，而 pipeline.py 用 `from .order_post import (...)` 直接绑名，
//     所以 pipeline 里那两处调用走的是**没套壳的原函数**——只有 order_post 内部互调的那两支留了账。
//   - goldens/order_boundary.jsonl 69 笔（features 13 / top_down 8 / xycut 9 / blocks 6 / cluster 9 /
//     decode_order 7 / blocks_order 9 / dispatch 8）由 scratch/indra/ordergolden.py 现调真实现记的，
//     盖夹具够不到的取值：全角与谚文的 display_len、² ① 与 Ⅳ/ǅ 那两族非 ASCII 码位、十一种句末字符、
//     横竖缝**恰好等宽**、gap 恰好等于 min_gap×中位行高、聚类均值恰好 0、改善量卡在 1e-6、
//     组大小与「少并一份和」决定下一次并谁（size_scales_next_pick / sum_drops_own_part）、
//     三块且成员数不齐时块间均值矩阵的分母（three_blocks_uneven_den）、
//     cls 的三类网格标签与 cls=None、cy/step 恰好 .5 的平局取偶、以及调用闸门两支持票的差分。
//
// 三条口径：
//  1. 逐位比，只有 line_features 里那两枚 np.log（源:48 与 :49，零基列号 7 与 8）容 2 ulp：
//     14 页 4656 枚里实测差 160 枚、最大 2 ulp，且**只在这两列**（scratch/indra/probe_feats_ulp.py）。
//     numpy 的 float32 log 走它自己的 SIMD 循环、结果随 CPU 指令集变，逐位相同本来就不是定得下来的目标。
//     其余十四列照旧逐位——加了全局容差等于作废「逐位复刻」那条承诺。
//  2. 序一律逐枚比，不是比集合：XY-cut 的递归切点错一层、插入式搜索多挪一枚，集合照样相同而读序已经变了。
//     每笔先现查「账里的期望确实是 0..n-1 的一个排列」，账自己坏了就 Fatalf，不许把坏账读成绿。
//  3. 平局不在契约内：np.argsort 缺省是不稳定 introsort，实测 7 枚带重复键的 lo 给 [6 1 4 2 3 0 5]
//     而 kind=stable 给 [6 1 2 4 3 0 5]（scratch/indra/probe_order_sem.py 第 12 条），Go 侧只能选一种
//     （这里按「值同则原索引升序」）。真数据那本上这条无后果——118 笔 xycut 与 13 笔 decode_order 的
//     argsort 键**一枚重复都没有**（probe_order_ties.py 现量）；边界账里带重复键的笔由 dup_* 旗点名。

package onnx

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// indraOrderBoundaryRel 是 L6 边界账相对 golden 根目录的位置。
const indraOrderBoundaryRel = "order_boundary.jsonl"

// indraFeatLogCols 是 line_features 里那两列走 np.log 的零基列号（源:48 的 log(h/med_h) 与
// 源:49 的 log(w/h)/4.0）。只有这两列进 ulp 容差，其余十四列逐位。
const (
	indraFeatLogColA   = 7
	indraFeatLogColB   = 8
	indraFeatUlpTol    = 2
	indraOrderXycutAll = 118
)

// indraOrderCase 是边界账里的一条：layer 分八族，字段各用一半。
// 数组一律展平（行数最多 44，矩阵直接进 json，不落 .npy）。
type indraOrderCase struct {
	Layer string `json:"layer"`
	Case  string `json:"case"`
	N     int    `json:"n"`
	// features 那一族：页宽高与文案（texts 为 null 就是源里 texts=None 那一支）。
	Wh       []int    `json:"wh"`
	Texts    []string `json:"texts"`
	OutShape []int    `json:"out_shape"`
	// 五族共用的展平框 [n][4]（blocks_order 之外再加 dispatch）。
	Boxes []float64 `json:"boxes"`
	// Out 的形状按族三种：整数列（top_down/xycut/decode_order/blocks_order/dispatch）、
	// 整数列的列（blocks/cluster）、浮点列（features）。所以留 RawMessage 再按族解。
	Out json.RawMessage `json:"out"`
	// blocks 那一族：缝宽闸与账里现量的中位行高（只用来把入参形状钉住，不参与判定）。
	MinGap  float64 `json:"min_gap"`
	MedianH float64 `json:"median_h"`
	// cluster / decode_order / blocks_order / dispatch 的入参矩阵（展平 [n][n]）与 cls（[n][10]，可为 null）。
	Same []float64       `json:"same"`
	A    []float64       `json:"a"`
	Cls  json.RawMessage `json:"cls"`
	// decode_order 那一族的 sweeps（源里缺省 4，账里另记了一笔 1）。
	Sweeps int `json:"sweeps"`
	// dispatch 那一族：源:643 那道闸的取值（1=order.onnx 在盘上），以及**现量**的「两支输出是否真的不同」。
	HasOrder       int `json:"has_order"`
	BranchesDiffer int `json:"branches_differ"`
	// 四枚平局旗：这一笔的 argsort/argmax 键里到底有没有重复，以及 ±1e-5 扰动后真实现的序稳不稳。
	DupLo   int `json:"dup_lo"`
	DupTop  int `json:"dup_top"`
	DupMax  int `json:"dup_max"`
	DupSeed int `json:"dup_seed"`
	Robust  int `json:"robust"`
}

// orderInts 按「整数列」解出期望（top_down / xycut / decode_order / blocks_order 四族）。
func (c indraOrderCase) orderInts(t *testing.T) []int {
	t.Helper()
	var v []int
	if err := json.Unmarshal(c.Out, &v); err != nil {
		t.Fatalf("%s：这一笔的 out 不是整数列: %v", c.Case, err)
	}
	return v
}

// groups 按「整数列的列」解出期望（blocks / cluster 两族）。
func (c indraOrderCase) groups(t *testing.T) [][]int {
	t.Helper()
	var v [][]int
	if err := json.Unmarshal(c.Out, &v); err != nil {
		t.Fatalf("%s：这一笔的 out 不是分组列: %v", c.Case, err)
	}
	return v
}

// featFloats 按浮点列解出期望（features 那一族）。
func (c indraOrderCase) featFloats(t *testing.T) []float32 {
	t.Helper()
	var raw []float64
	if err := json.Unmarshal(c.Out, &raw); err != nil {
		t.Fatalf("%s：这一笔的 out 不是浮点列: %v", c.Case, err)
	}
	return f64sToF32s(raw)
}

// boxesFlat 把账里展平的 [n][4] 框换成 float32；枚数与 n 对不上就是账与形状读错了。
func (c indraOrderCase) boxesFlat(t *testing.T) []float32 {
	t.Helper()
	if len(c.Boxes) != c.N*4 {
		t.Fatalf("%s：boxes 是 %d 枚，n=%d 该是 %d 枚", c.Case, len(c.Boxes), c.N, c.N*4)
	}
	return f64sToF32s(c.Boxes)
}

// clsFlat 把账里的版面类头 [n][10] 换成 float32；cls 为 null（源里 texts/heads 缺席那一支）就回 nil。
func (c indraOrderCase) clsFlat(t *testing.T) []float32 {
	t.Helper()
	if string(c.Cls) == "null" || len(c.Cls) == 0 {
		return nil
	}
	var raw []float64
	if err := json.Unmarshal(c.Cls, &raw); err != nil {
		t.Fatalf("%s：cls 解不开: %v", c.Case, err)
	}
	if len(raw) != c.N*indraFeatClassCols {
		t.Fatalf("%s：cls 是 %d 枚，n=%d 该是 %d 枚", c.Case, len(raw), c.N, c.N*indraFeatClassCols)
	}
	return f64sToF32s(raw)
}

// f64sToF32s 把 json 里的浮点列窄回 float32。
// 账里每一枚都是 float32 数组的 tolist()（精确的 double 像），所以这一窄无损。
func f64sToF32s(v []float64) []float32 {
	out := make([]float32, len(v))
	for i, x := range v {
		out[i] = float32(x)
	}
	return out
}

// indraOrderFamilyCounts 是边界账里每一族的**笔数账面**（合计 69）。
//
// 为什么要进代码而不是只写在注释里：那八行族数注释是本层唯一的「账有多宽」的读数，
// 手抄必然落后（ordergolden.py 加一笔就没人回头改注释）。把它摆成判据，账与账面不齐就当场红——
// 少一笔是漏读，多一笔是没登记的新族（那一族的取值就没进任何一格的靶子清单）。
var indraOrderFamilyCounts = map[string]int{
	"features": 13, "top_down": 8, "xycut": 9, "blocks": 6, "cluster": 9,
	"decode_order": 7, "blocks_order": 9, "dispatch": 8,
}

// indraOrderBoundaryCases 读边界账并按 layer 挑出某一族；那一族为空、或笔数与账面不齐都红。
func indraOrderBoundaryCases(t *testing.T, layer string) []indraOrderCase {
	t.Helper()
	root := indraGoldenRoot(t)
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(indraOrderBoundaryRel)))
	if err != nil {
		t.Fatalf("读 L6 边界账（先跑 scratch/indra/ordergolden.py）: %v", err)
	}
	var out []indraOrderCase
	for _, line := range indraSplitLines(b) {
		if len(line) == 0 {
			continue
		}
		var c indraOrderCase
		if err := json.Unmarshal(line, &c); err != nil {
			t.Fatalf("解边界账一行: %v", err)
		}
		if _, known := indraOrderFamilyCounts[c.Layer]; !known {
			t.Fatalf("账里冒出没有账面的族 %q —— 先补 indraOrderFamilyCounts 与它的格子靶子", c.Layer)
		}
		if c.Layer == layer {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		t.Fatalf("边界账里没有 layer=%q 的记录", layer)
	}
	want := indraOrderFamilyCounts[layer]
	if len(out) != want {
		t.Fatalf("%s 那一族账里 %d 笔，账面 %d 笔 —— 账与账面必须同批改", layer, len(out), want)
	}
	return out
}

// indraOrdered32 把一枚 float32 映到「有序位形」的整数上：负数翻到负半轴，
// 于是两枚之间的高低差就是它们之间的 ulp 个数（跨 0 也算得对）。
func indraOrdered32(f float32) int64 {
	b := int32(math.Float32bits(f))
	if b < 0 {
		return int64(math.MinInt32) - int64(b)
	}
	return int64(b)
}

// indraUlp32Diff 是两枚 float32 之间的 ulp 距离。
func indraUlp32Diff(a, b float32) int64 {
	oa, ob := indraOrdered32(a), indraOrdered32(b)
	if oa > ob {
		oa, ob = ob, oa
	}
	return ob - oa
}

// indraCheckFeatRows 逐枚比 n×16 的特征：np.log 那两列容 2 ulp，其余十四列逐位。
func indraCheckFeatRows(t *testing.T, label string, got, want []float32, n int) {
	t.Helper()
	if len(want) != n*indraFeatCols {
		t.Fatalf("%s：账里 %d 枚，%d 行该是 %d 枚", label, len(want), n, n*indraFeatCols)
	}
	if len(got) != len(want) {
		t.Fatalf("%s：Go 给 %d 枚，账里 %d 枚", label, len(got), len(want))
	}
	for i := range want {
		col := i % indraFeatCols
		if col == indraFeatLogColA || col == indraFeatLogColB {
			if d := indraUlp32Diff(got[i], want[i]); d > indraFeatUlpTol {
				t.Errorf("%s：第 %d 枚（第 %d 列，np.log 那一列）差 %d ulp，超了容差 %d（Go %v 账里 %v）",
					label, i, col, d, indraFeatUlpTol, got[i], want[i])
			}
			continue
		}
		if math.Float32bits(got[i]) != math.Float32bits(want[i]) {
			t.Errorf("%s：第 %d 枚（第 %d 列）Go 是 %v（位形 %08x），账里 %v（位形 %08x）",
				label, i, col, got[i], math.Float32bits(got[i]), want[i], math.Float32bits(want[i]))
		}
	}
}

// indraCheckOrderSeq 逐枚比一串行序，并先现查「账里的期望确实是 0..n-1 的一个排列」。
// 坏账（少一枚、多一枚、越界）走 Fatalf：把坏账读成绿是最坏的失败方式。
func indraCheckOrderSeq(t *testing.T, label string, n int, got, want []int) {
	t.Helper()
	seen := make([]bool, n)
	for _, v := range want {
		if v < 0 || v >= n || seen[v] {
			t.Fatalf("%s：账里的期望本身就不是 0..%d 的排列（%v）—— 先修账", label, n-1, want)
		}
		seen[v] = true
	}
	if len(got) != len(want) {
		t.Fatalf("%s：Go 给 %d 枚，账里 %d 枚（框 %d 枚）", label, len(got), len(want), n)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s：第 %d 枚是 %d，账里 %d（Go 全序 %v，账 %v）", label, i, got[i], want[i], got, want)
			return
		}
	}
}

// indraCheckGroups 逐组逐枚比分块结果（xycut_blocks 与 _cluster 两族），组数与每组成员都算。
func indraCheckGroups(t *testing.T, label string, n int, got, want [][]int) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s：Go 分出 %d 块，账里 %d 块（行 %d 枚）", label, len(got), len(want), n)
	}
	for k := range want {
		if len(got[k]) != len(want[k]) {
			t.Errorf("%s：第 %d 块 Go 是 %d 枚，账里 %d 枚", label, k, len(got[k]), len(want[k]))
			continue
		}
		for i := range want[k] {
			if got[k][i] != want[k][i] {
				t.Errorf("%s：第 %d 块第 %d 枚是 %d，账里 %d（Go %v，账 %v）",
					label, k, i, got[k][i], want[k][i], got[k], want[k])
				break
			}
		}
	}
}

// indraIntList 把账里一枚「整数列」解出来。
func indraIntList(t *testing.T, raw json.RawMessage) []int {
	t.Helper()
	var v []int
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("这一笔的返回值不是整数列: %v（原文 %s）", err, raw)
	}
	return v
}

// indraStageOf 按 tag 取某一页的**唯一**一笔记录；零笔或多笔都红（这本账的形状是每页一笔）。
func indraStageOf(t *testing.T, stages []indraStage, page, tag string) indraStage {
	t.Helper()
	var hits []indraStage
	for i := range stages {
		if stages[i].Tag == tag {
			hits = append(hits, stages[i])
		}
	}
	if len(hits) != 1 {
		t.Fatalf("%s：%s 记了 %d 笔，每页该是一笔", page, tag, len(hits))
	}
	return hits[0]
}

// indraReadingOrderArgs 是一笔 ocr.reading_order 的入参：源里的签名是 (boxes, texts, wh)。
type indraReadingOrderArgs struct {
	Boxes []float32
	N     int
	Texts []string
	W     int
	H     int
}

// indraReadReadingOrderArgs 解出那一笔的三枚入参（第一枚是 self，跳过）。
func indraReadReadingOrderArgs(t *testing.T, root, page string, r indraStage) indraReadingOrderArgs {
	t.Helper()
	a := indraArgs(t, r)
	if len(a) != 4 {
		t.Fatalf("%s：reading_order 记了 %d 枚入参，源里的签名是 (self, boxes, texts, wh) 四枚", page, len(a))
	}
	var texts []string
	if err := json.Unmarshal(a[2], &texts); err != nil {
		t.Fatalf("%s：texts 那枚入参解不开: %v", page, err)
	}
	var wh []int
	if err := json.Unmarshal(a[3], &wh); err != nil || len(wh) != 2 {
		t.Fatalf("%s：wh 那枚入参该是 [w,h] 两枚，实际 %s", page, a[3])
	}
	shape, boxes := indraNpyF32(t, filepath.Join(root, page, filepath.FromSlash(indraStageFile(t, r, "a1"))))
	if len(shape) != 2 || shape[1] != 4 {
		t.Fatalf("%s：boxes 该是 [n,4]，账里是 %v", page, shape)
	}
	return indraReadingOrderArgs{Boxes: boxes, N: shape[0], Texts: texts, W: wh[0], H: wh[1]}
}

// TestIndraLineFeaturesGolden 差分 line_features 在 13 页真文案上的读数。
//
// 期望值是**那次会话真收到的输入张量**（runs/*_order.npz 里的 in:feats），不是另行记的一份副本，
// 所以这一条同时钉住「Go 侧算出的特征喂进会话前长得和源里一模一样」。
// blank 那一页压根没调会话（不足两枚框），这里现查它确实是 0 枚——别让「账没记全」混成「本该如此」。
func TestIndraLineFeaturesGolden(t *testing.T) {
	root := indraGoldenRoot(t)
	pages := indraGoldenPages(t, root)
	checked, noSession := 0, 0
	for _, page := range pages {
		stages := indraStages(t, filepath.Join(root, page, "stages.jsonl"))
		ro := indraStageOf(t, stages, page, "ocr.reading_order")
		runs := indraStageIndexes(stages, "run:order")
		if len(runs) == 0 {
			if shape := indraArgShape(t, ro, 1); shape[0] >= 2 {
				t.Fatalf("%s：有 %d 枚框却没有 run:order 那笔 —— 会话的账缺了", page, shape[0])
			}
			noSession++
			continue
		}
		if len(runs) != 1 {
			t.Fatalf("%s：run:order 记了 %d 笔，一页该只调一次会话", page, len(runs))
		}
		args := indraReadReadingOrderArgs(t, root, page, ro)
		got := indraLineFeatures(args.Boxes, args.W, args.H, args.Texts)
		npz := filepath.Join(root, page, filepath.FromSlash(stages[runs[0]].File))
		wantShape, want := indraNpzF32(t, npz, "in:feats")
		if len(wantShape) != 3 || wantShape[0] != 1 || wantShape[2] != indraFeatCols {
			t.Fatalf("%s：会话输入的 feats 该是 [1,n,16]，npz 记的是 %v", page, wantShape)
		}
		if wantShape[1] != args.N {
			t.Fatalf("%s：feats 的 %d 行与框的 %d 枚不齐", page, wantShape[1], args.N)
		}
		indraCheckFeatRows(t, page, got, want, args.N)
		checked++
	}
	if checked != 13 || noSession != 1 {
		t.Fatalf("feats 量了 %d 页、跳过会话 %d 页，夹具共 %d 页（该是 13+1）", checked, noSession, len(pages))
	}
}

// TestIndraOrderXycutGolden 差分 indraOrderXycut 在真数据上的 118 笔（14 页里 13 页各若干笔）。
//
// 这一支是 order.onnx 不在盘上时整页唯一的那条活路，也是主路里「块内定序」用的那一位，
// 所以它是 L6 里最需要真页覆盖的一族。
func TestIndraOrderXycutGolden(t *testing.T) {
	root := indraGoldenRoot(t)
	checked := 0
	for _, page := range indraGoldenPages(t, root) {
		stages := indraStages(t, filepath.Join(root, page, "stages.jsonl"))
		for i := range stages {
			r := stages[i]
			if r.Tag != "order.xycut" {
				continue
			}
			shape, boxes := indraNpyF32(t, filepath.Join(root, page, filepath.FromSlash(indraStageFile(t, r, "a0"))))
			if len(shape) != 2 || shape[1] != 4 {
				t.Fatalf("%s：xycut 的入参该是 [n,4]，账里是 %v", page, shape)
			}
			want := indraIntList(t, r.Out)
			indraCheckOrderSeq(t, page+"#"+strconv.Itoa(i), shape[0], indraOrderXycut(boxes), want)
			checked++
		}
	}
	if checked != indraOrderXycutAll {
		t.Fatalf("xycut 量了 %d 笔，账里共 %d 笔 —— 少的那几笔是没被循环读到", checked, indraOrderXycutAll)
	}
}

// TestIndraDecodeOrderGolden 差分 indraDecodeOrder 在真数据上的 13 笔（每页一笔，来自主路块间定序）。
//
// 账里的入参是 order.onnx 那一枚 [n,n] 的成对 logit，期望是真 decode_order 的行序。
// sweeps 一律取源里的缺省 4（13 笔的 kwargs 全是 None，这里由 indraStage.Kwargs 为 nil 现证）。
func TestIndraDecodeOrderGolden(t *testing.T) {
	root := indraGoldenRoot(t)
	checked := 0
	for _, page := range indraGoldenPages(t, root) {
		stages := indraStages(t, filepath.Join(root, page, "stages.jsonl"))
		for i := range stages {
			r := stages[i]
			if r.Tag != "order.decode_order" {
				continue
			}
			if r.Kwargs != nil {
				t.Fatalf("%s：这一笔带了 kwargs（%v），本账只按缺省 sweeps=4 记", page, r.Kwargs)
			}
			shape, a := indraNpyF32(t, filepath.Join(root, page, filepath.FromSlash(indraStageFile(t, r, "a0"))))
			if len(shape) != 2 || shape[0] != shape[1] {
				t.Fatalf("%s：decode_order 的入参该是 [n,n]，账里是 %v", page, shape)
			}
			got := indraDecodeOrder(a, shape[0], indraDecodeSweeps)
			indraCheckOrderSeq(t, page+"#"+strconv.Itoa(i), shape[0], got, indraIntList(t, r.Out))
			checked++
		}
	}
	if checked != 13 {
		t.Fatalf("decode_order 量了 %d 笔，夹具该是 13 笔", checked)
	}
}

// TestIndraReadingOrderGolden 差分整条主路：由记录的四个头出值，落到最终页序。
//
// 这一条是 L6 唯一端到端的一笔：cls/same/a 三枚头都从账里读（out10/out11/out2），
// boxes 用 det 真框，走 indraReadingOrder 的那道闸与 decode_blocks_order 那条路，
// 期望是 ocr.reading_order 记下的 out[0]。blank 那一页走的是「不足两枚框」那一支，
// 账里 out[1] 与 out[2] 都是 null（源里那句 return order, None, None），这里一并现查。
func TestIndraReadingOrderGolden(t *testing.T) {
	root := indraGoldenRoot(t)
	checked, fallback := 0, 0
	for _, page := range indraGoldenPages(t, root) {
		stages := indraStages(t, filepath.Join(root, page, "stages.jsonl"))
		r := indraStageOf(t, stages, page, "ocr.reading_order")
		args := indraReadReadingOrderArgs(t, root, page, r)
		// 源里的返回值是三元组 (行序, 三头读数或 None, 成对 logit 或 None)。
		var outList []json.RawMessage
		if err := json.Unmarshal(r.Out, &outList); err != nil || len(outList) != 3 {
			t.Fatalf("%s：reading_order 的返回值该是三元组，实际 %s", page, r.Out)
		}
		want := indraIntList(t, outList[0])
		if len(want) != args.N {
			t.Fatalf("%s：期望行序 %d 枚，框 %d 枚", page, len(want), args.N)
		}
		if args.N < 2 {
			// 回退那一支：三枚头的落盘路径都该缺席（会话压根没调）。
			for _, key := range []string{"out2", "out10", "out11"} {
				if _, ok := r.Files[key]; ok {
					t.Fatalf("%s：%d 枚框却记了 %q —— 这一页应当走回退支", page, args.N, key)
				}
			}
			for i := 1; i < 3; i++ {
				var probe any
				if err := json.Unmarshal(outList[i], &probe); err != nil || probe != nil {
					t.Fatalf("%s：回退支第 %d 枚返回值该是 null，实际 %s", page, i, outList[i])
				}
			}
			indraCheckOrderSeq(t, page, args.N, indraReadingOrder(args.Boxes, nil, nil, nil, false), want)
			fallback++
			continue
		}
		_, a := indraNpyF32(t, filepath.Join(root, page, filepath.FromSlash(indraStageFile(t, r, "out2"))))
		_, same := indraNpyF32(t, filepath.Join(root, page, filepath.FromSlash(indraStageFile(t, r, "out11"))))
		_, cls := indraNpyF32(t, filepath.Join(root, page, filepath.FromSlash(indraStageFile(t, r, "out10"))))
		indraCheckOrderSeq(t, page, args.N, indraReadingOrder(args.Boxes, a, same, cls, true), want)
		checked++
	}
	if checked != 13 || fallback != 1 {
		t.Fatalf("主路量了 %d 页、回退支 %d 页，夹具共 14 页（该是 13+1）", checked, fallback)
	}
}

// TestIndraFeaturesBoundaryGolden 差分 features 那一族 13 笔边界账。
//
// 盖的是夹具一枚都够不到的取值：全角与谚文的 display_len、² ³ ① 那一类 isdigit 与 Ⅳ 那一类
// isupper（Other_Uppercase，Go 的 Is(Lu) 会漏）、ǅ 那种 Lt（Go 的 IsUpper 会多收）、
// 十一种句末字符、项目符前导与「12.5 x」那两支、连字符结尾、纯空白整行跳过、
// 宽高夹到 1e-3、med_h 那第 10 列（源里是 float64 再窄回）、以及 1×1 的页。
func TestIndraFeaturesBoundaryGolden(t *testing.T) {
	n := 0
	for _, c := range indraOrderBoundaryCases(t, "features") {
		if len(c.Wh) != 2 {
			t.Fatalf("%s：wh 该是两枚，账里是 %v", c.Case, c.Wh)
		}
		if len(c.OutShape) != 2 || c.OutShape[1] != indraFeatCols {
			t.Fatalf("%s：out_shape 该是 [n,16]，账里是 %v", c.Case, c.OutShape)
		}
		got := indraLineFeatures(c.boxesFlat(t), c.Wh[0], c.Wh[1], c.Texts)
		indraCheckFeatRows(t, c.Case, got, c.featFloats(t), c.N)
		n++
	}
	if n == 0 {
		t.Fatal("features 那一族一条都没跑")
	}
}

// TestIndraOrderTopDownBoundaryGolden 差分 top_down 那一族 8 笔：真 CPython sorted 的读数。
//
// 平局那一支（tie_x0 三枚 x0 全同）与「半行高把两枚算成同行」的边界都只有这里量得到；
// tie_half_even 管的是 cy/step 恰好落在 .5 上——CPython 的 round 平局取偶给 (2,2,4)，
// 平局向上会给 (3,2,4)，所以「Go 侧用 math.RoundToEven 还是 math.Round」只有这一笔分得开。
func TestIndraOrderTopDownBoundaryGolden(t *testing.T) {
	n := 0
	for _, c := range indraOrderBoundaryCases(t, "top_down") {
		indraCheckOrderSeq(t, c.Case, c.N, indraOrderTopDown(c.boxesFlat(t)), c.orderInts(t))
		n++
	}
	if n == 0 {
		t.Fatal("top_down 那一族一条都没跑")
	}
}

// TestIndraXycutBoundaryGolden 差分 xycut 那一族 9 笔：两栏 / 两行 / 无缝落回 /
// 横竖缝恰好等宽（源:151 的 gy >= gx）/ 嵌套后再平 / 重复键。
//
// dup_lo 与 dup_top 是账里现量好的旗：这一族的 argsort 键有重复时，真实现走的是不稳定的
// introsort，平局序本来就不在契约内（见文件头第 3 条）。所以带旗的那几笔逐枚比**只在
// 现算确认与 stable 口径同序时才成立**——这里不预先 Skip，而是把「旗倒且逐枚对上」当证据：
// 哪天 numpy 的 introsort 换了实现，那一笔会红，红得有名有姓。
func TestIndraXycutBoundaryGolden(t *testing.T) {
	n := 0
	for _, c := range indraOrderBoundaryCases(t, "xycut") {
		label := c.Case
		if c.DupLo == 1 || c.DupTop == 1 {
			label += "(dup)"
		}
		indraCheckOrderSeq(t, label, c.N, indraOrderXycut(c.boxesFlat(t)), c.orderInts(t))
		n++
	}
	if n == 0 {
		t.Fatal("xycut 那一族一条都没跑")
	}
}

// TestIndraXycutBlocksBoundaryGolden 差分 blocks 那一族 6 笔：缝宽闸的两枚卡点。
//
// gap_exactly_min 与 gap_just_under_min 是一对：源:184 那句 `gap >= min_gap * h` 带等号，
// 把 >= 写成 > 只有前一笔能判红；min_gap=0 那一笔管的是「闸全开时也不许切成空块」。
func TestIndraXycutBlocksBoundaryGolden(t *testing.T) {
	n := 0
	for _, c := range indraOrderBoundaryCases(t, "blocks") {
		got := indraXycutBlocks(c.boxesFlat(t), float32(c.MinGap))
		indraCheckGroups(t, c.Case, c.N, got, c.groups(t))
		n++
	}
	if n == 0 {
		t.Fatal("blocks 那一族一条都没跑")
	}
}

// TestIndraClusterBoundaryGolden 差分 cluster 那一族 9 笔：均值恰 0（源里 `<= 0` 就停）/
// 链式合并 / 全负 / 0 与 1 行 / 两枚并列第一 / 组大小决定下一跳 / 少并一份和决定下一跳。
//
// all_zero_no_merge 那一笔钉的是「均值 0（概率恰一半）不算同块」——写成 < 0 就会把所有行并成一块。
// size_scales_next_pick 与 sum_drops_own_part 两笔钉的是合并后的**算术**（分母与和）：
// 其余各笔组大小齐整、或少掉一份仍同侧过 0 那道闸，两支同答。
func TestIndraClusterBoundaryGolden(t *testing.T) {
	n := 0
	for _, c := range indraOrderBoundaryCases(t, "cluster") {
		if len(c.Same) != c.N*c.N {
			t.Fatalf("%s：same 是 %d 枚，n=%d 该是 %d 枚", c.Case, len(c.Same), c.N, c.N*c.N)
		}
		got := indraClusterSame(f64sToF32s(c.Same), c.N)
		want := c.groups(t)
		// 账里的每一块都是源里那句 sorted(members[i]) 出来的升序，所以组内也逐枚比。
		indraCheckGroups(t, c.Case, c.N, got, want)
		n++
	}
	if n == 0 {
		t.Fatal("cluster 那一族一条都没跑")
	}
}

// TestIndraDecodeOrderBoundaryGolden 差分 decode_order 那一族 7 笔：n<=1 / 全零（并列取谁）/
// 一次挪远那一支 / 改善量卡在 1e-6 那道闸 / sweeps=1。
//
// robust 旗由 ordergolden.py 现量（入参各 ±1e-5 再喂真实现，序不变才算稳）：
// 这一族的 lp 是 numpy 自己的 float32 SIMD log，与 Go 的 math.Log1p 实测差 ≤2 ulp，
// 所以只有 robust=1 的笔能把「收益比较」当契约；dup_seed 点名的两笔是行和排名里有并列。
func TestIndraDecodeOrderBoundaryGolden(t *testing.T) {
	n := 0
	for _, c := range indraOrderBoundaryCases(t, "decode_order") {
		if len(c.A) != c.N*c.N {
			t.Fatalf("%s：a 是 %d 枚，n=%d 该是 %d 枚", c.Case, len(c.A), c.N, c.N*c.N)
		}
		if c.Robust != 1 {
			t.Skipf("%s：真实现对 ±1e-5 的扰动都给出不同序（robust=0），这一笔的落点不在契约内", c.Case)
		}
		label := c.Case
		if c.DupSeed == 1 {
			label += "(dup_seed)"
		}
		indraCheckOrderSeq(t, label, c.N, indraDecodeOrder(f64sToF32s(c.A), c.N, c.Sweeps), c.orderInts(t))
		n++
	}
	if n == 0 {
		t.Fatal("decode_order 那一族一条都没跑")
	}
}

// TestIndraBlocksOrderBoundaryGolden 差分 blocks_order 那一族 8 笔：cls 的 Table/Form/TOC 三支
// （块内走行序）、Text 类走 XY-cut、cls=None、块间由 order 头定序、n<=1。
//
// 三枚网格类下标（5/8/9）在夹具的 14 页上**一枚都没被 argmax 选中过**，
// 也就是说「把 indraGridClass 写成只认 5」在真数据那本上无从判红——只有这一族分得开。
func TestIndraBlocksOrderBoundaryGolden(t *testing.T) {
	n := 0
	for _, c := range indraOrderBoundaryCases(t, "blocks_order") {
		if len(c.A) != c.N*c.N || len(c.Same) != c.N*c.N {
			t.Fatalf("%s：a 与 same 该各 %d 枚，账里是 %d 与 %d", c.Case, c.N*c.N, len(c.A), len(c.Same))
		}
		got := indraDecodeBlocksOrder(f64sToF32s(c.A), f64sToF32s(c.Same), c.boxesFlat(t), c.clsFlat(t), c.N)
		indraCheckOrderSeq(t, c.Case, c.N, got, c.orderInts(t))
		n++
	}
	if n == 0 {
		t.Fatal("blocks_order 那一族一条都没跑")
	}
}

// TestIndraReadingOrderDispatchBoundaryGolden 差分调用闸门那一族 8 笔（4 个案例 × 闸门两枚取值）：
// 同一批入参各记一次真 order_xycut 与真 decode_blocks_order，落点由账里的 has_order 决定读哪一支。
//
// 这一族是 indraReadingOrder 里 `!hasOrder` 那半支**唯一的读者**：goldens/* 的 14 页每页盘上都有
// order.onnx，真数据那本从来没走过这一支，所以「模型不在盘上」那条裁定（不许静默回退到别的引擎，
// 只能走几何基线）在真数据上无从判红。
// branches_differ 是 ordergolden.py 现量的：disagrees 那一笔（=1）把「模型缺席也照读会话头」判红；
// agrees 与 n<=1 那三笔（=0）是台账 CONTROLS 的证据——两支返回值恒同的格子上，任何只改闸门的变异体
// 都无从判红，那里活着是「本夹具无后果」，不是覆盖漏了（同文件头第 3 条的平局口径）。
func TestIndraReadingOrderDispatchBoundaryGolden(t *testing.T) {
	n, differ := 0, 0
	for _, c := range indraOrderBoundaryCases(t, "dispatch") {
		if len(c.A) != c.N*c.N || len(c.Same) != c.N*c.N {
			t.Fatalf("%s：a 与 same 该各 %d 枚，账里是 %d 与 %d", c.Case, c.N*c.N, len(c.A), len(c.Same))
		}
		got := indraReadingOrder(c.boxesFlat(t), f64sToF32s(c.A), f64sToF32s(c.Same),
			c.clsFlat(t), c.HasOrder == 1)
		indraCheckOrderSeq(t, c.Case+"(has_order="+strconv.Itoa(c.HasOrder)+")",
			c.N, got, c.orderInts(t))
		differ += c.BranchesDiffer
		n++
	}
	// 这一族的存在意义就是那一枚 differ=1 的格子；账哪天把它洗成 0，本条要当场说出口。
	if differ == 0 || n != 8 {
		t.Fatalf("dispatch 跑了 %d 笔、其中两支输出真不同的 %d 笔（该是 8 笔与 >=1）", n, differ)
	}
}
