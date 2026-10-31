//go:build cgo

// Indra 斜角搜索这一层的差分账：期望值全部来自 scratch/indra/goldens/skew_boundary.jsonl，
// 那本 105 笔的账由 scratch/indra/skewgolden.py 调真 indra_ocr 与真 cv2 5.0.0 现跑现记，
// 本文件一个期望值都没手写。
//
// 六族各管一段：
//   - arange(21)：np.arange 的 double 填法。这本账**只有那一支填法能过**——
//     12 笔里「start+i*step」与真值不等、1 笔里逐项累加与真值不等（两枚旗子由记录侧现算，
//     判据收尾要的是「至少各有一笔」，全 0 就是这一族谁都过、等于没钉）；
//   - ink_thumb(6)：墨度缩略，含一笔放大（side 大于页的最长边）——_ink_thumb 没有 preview
//     那句 s>=1 提前返回，那一支在源里真的会跑到；
//   - warp(29)：整页仿射，mode 分 sharp（缺省 BORDER_CONSTANT）与 page（BORDER_REPLICATE），
//     两种都必须出现，否则换边界那一支就是空转；其中 tie_* 那 8 笔专门踩 .5 平局，
//     为的是 indraSaturateU8 那条「平局取偶」（账里每笔带 tie_pixels，判据收尾要求两种边界各非零）——
//     这批角度（±90/270）在搜索范围 ±45 之外，产品不会拿它们调进来，钉的是 saturate_cast
//     这一条与角度无关的收尾规则本身：搜索范围内的 17 笔一枚平局都没有（最窄的离 .5 还有 2.289e-05，
//     scratch/indra/probe_saturate_tie.py 现数），所以不加这批账，那条规则就永远量不到；
//     另有两组 150×200/150×208 的噪声页：AVX2 那支把整行切成「前 w-w%16 列走向量支（v_fma）、
//     后 w%16 列走标量支（两次舍入）」，其余各笔最宽 33 列且都是平滑图案、两段逐枚同判，
//     所以「尾列也走向量支」（SK29）与「分块 16 改 32」（SK30）曾在这本账上活过两轮——
//     w=200 的两笔只分得开前者（200%16 == 200%32 == 8），w=208 的两笔才分得开后者（0 对 16）；
//   - sharpness(8)：行锐度打分（逐位比，分数是整数平方和，落在 2^53 之内）；
//   - estimate_skew(34)：整条三层搜索的落点角，其中 14 笔是真页（像素现读 gray.npy，
//     所以那一条判据在 golden 目录不在盘上时 Skip）；同一族的 trace 字段再由
//     TestIndraSkewTraceGolden 逐段比「粗搜/精修/定角各评过哪些角度」——只比落点角的话，
//     栅格少一枚尾角、少一枚右端点、清单丢了 0.0 这四改一笔都惊不动（实测 SK18~SK21 全 SURVIVED）；
//   - turn_skew(7)：_turn 那一圈转完之后的整页像素与那枚 ret_a。
//
// 三把尺子都量过才写成零容差，不是假设：
//   - warp 那 29 笔与真实现**逐枚相同**（旧 17 笔由 scratch/indra/probe_warp_v4.py 量出
//     worst_pixel=0，tie_* 那 8 笔由本判据现跑现比；那批平局像素上真实现给的全是取偶，
//     scratch/indra/probe_tie_reach.py 现数 1889 枚平局 half_even 全中、half_up 只对上一半）、
//     estimate_skew 那 31 笔非空白落点**逐位相同**（同一把 probe_warp_v4.py 的 ANGLE：mismatch=0）；
//   - turn_skew 那 7 笔的输出页也逐枚相同，含唯一的真页那一笔（80×60 的斜页，
//     scratch/indra/probe_turnwarp.py：warped=2 diff_cells=0 worst_pixel=0）。
//
// 两处平局不在契约内（源里那两处的顺序都是隐式的），账里由 winner_unique 一旗管着：
// np.argsort 的不稳定 introsort 与 starts 那枚 Python set 的迭代序，只在「精修段有不同角度
// 并列第一」时才会改变落点。账里 31 笔非空白全是 unique=1，所以本契约在这些页上是确定的；
// 哪一笔的旗子倒下，判据就 Skip 那一笔并在收尾报数，不硬对。
// 台账里 SK22/SK23（粗搜前两名的并列取法、精修段首个最大值取第一枚还是最后一枚）因此登记成
// **对照**而不是漏格：取值域由 scratch/indra/probe_coarse_tie.py（25 种页型 ×46 枚粗搜分数，
// 次高与第三高最小差 3816）与 probe_fine_tie.py（20 种页型的精修段最大值出现次数恒为 1）现算，
// 而真并列时期望本身就定不下来——所以那两格活着是这条闸在本夹具上无后果的证据，哪天变红就是取值域动了。

package onnx

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// indraSkewBookRel 是斜角层边界账相对 golden 根目录的位置。
const indraSkewBookRel = "skew_boundary.jsonl"

// indraSkewCase 是一本账六种 layer 共用的形状：每族只填自己那几枚字段。
// 数组一律展平成 int 收下（本账的页全是几枚到几百枚，逐枚 inline 得起）；
// out 留 RawMessage 是按族解的——整数列（ink_thumb/warp/turn_skew）、浮点列（arange）、
// 标量 float（sharpness/estimate_skew）共用同一枚 json 字段名。
type indraSkewCase struct {
	Layer string          `json:"layer"`
	Case  string          `json:"case"`
	Out   json.RawMessage `json:"out"`
	// arange 那一族：三元组，外加两枚「换个写法就会不等」的旗子（记录侧现算）。
	Start        float64 `json:"start"`
	Stop         float64 `json:"stop"`
	Step         float64 `json:"step"`
	NaiveDiffers int     `json:"naive_differs"`
	AccumDiffers int     `json:"accum_differs"`
	// 输入页：gray 是缩略与搜索的入口，img 是仿射与打分的入口，
	// small 是 _turn 重测角用的那一页 preview（源:713 传进来的那枚）。
	Side  int   `json:"side"`
	W     int   `json:"w"`
	H     int   `json:"h"`
	Gray  []int `json:"gray"`
	Img   []int `json:"img"`
	Small []int `json:"small"`
	Ow    int   `json:"ow"`
	Oh    int   `json:"oh"`
	// warp 那一族：mode 只有 sharp 与 page 两个取值，各对一种边界。
	// tie_pixels 是这一笔里正好落在 .5 平局上的像素枚数（记录侧用 Go 那支的 V4 形状现算），
	// 只当覆盖旗用——期望字节永远是**真 cv2** 给的，见 TestIndraWarpGolden 末尾那条总数闸。
	Mode      string  `json:"mode"`
	TiePixels int     `json:"tie_pixels"`
	Degrees   float64 `json:"degrees"`
	// estimate_skew 那一族：真页的像素不 inline，记的是 .npy 相对 scratch/indra/ 的路径；
	// 两枚旗子分别是「空白页那道闸过没过」与「精修段的最大值是否唯一」。
	Source       string `json:"source"`
	BlankGate    int    `json:"blank_gate"`
	WinnerUnique int    `json:"winner_unique"`
	// turn_skew 那一族：方向类号，与 _turn 返回三元组里除页之外的两枚。
	K    int     `json:"k"`
	RetK int     `json:"ret_k"`
	RetA float64 `json:"ret_a"`
	// estimate_skew 那一族：搜索三段的候选清单（真 estimate_skew 跑的过程中现记的）。
	// 过了空白闸那一支的清单是空列，所以这一枚用「有没有段」来分两支。
	Trace []indraSkewTracePhase `json:"trace"`
}

// indraSkewTracePhase 是一段的清单：phase 取 coarse/fine/last，angles 是那段评过的角度
// （coarse/last 按 np.arange 的次序原样记下，fine 是记录侧排过序的集合——它的次序跟着
// 源:138 那枚 Python set 的迭代序走，不在契约内）。
type indraSkewTracePhase struct {
	Phase  string    `json:"phase"`
	Angles []float64 `json:"angles"`
}

// indraSkewPhaseOf 把账里的段名换成产品侧的段号；认不出的段名算红（别把换了形状的账当空账跑）。
func indraSkewPhaseOf(t *testing.T, name string) int {
	t.Helper()
	switch name {
	case "coarse":
		return indraSkewPhaseCoarse
	case "fine":
		return indraSkewPhaseFine
	case "last":
		return indraSkewPhaseLast
	}
	t.Fatalf("账里的段名是 %q，不在 coarse/fine/last 之内 —— 判据得跟着改", name)
	return -1
}

// outInts 按 uint8 页的形状解出返回值（ink_thumb / warp / turn_skew 三族用）。
func (c indraSkewCase) outInts(t *testing.T) []int {
	t.Helper()
	var v []int
	if err := json.Unmarshal(c.Out, &v); err != nil {
		t.Fatalf("%s：这一笔的 out 不是整数列: %v", c.Case, err)
	}
	return v
}

// outFloats 按浮点列的形状解出返回值（arange 那一族用）。
func (c indraSkewCase) outFloats(t *testing.T) []float64 {
	t.Helper()
	var v []float64
	if err := json.Unmarshal(c.Out, &v); err != nil {
		t.Fatalf("%s：这一笔的 out 不是浮点列: %v", c.Case, err)
	}
	return v
}

// outScalar 按单枚 float 的形状解出返回值（sharpness 与 estimate_skew 两族用）。
func (c indraSkewCase) outScalar(t *testing.T) float64 {
	t.Helper()
	var v float64
	if err := json.Unmarshal(c.Out, &v); err != nil {
		t.Fatalf("%s：这一笔的 out 不是单枚浮点: %v", c.Case, err)
	}
	return v
}

// indraSkewCases 读斜角边界账并按 layer 挑出某一族。
// 某一族一条都没有算红：这本账是六族合写的一本，缺族就是记录侧断了链。
func indraSkewCases(t *testing.T, layer string) []indraSkewCase {
	t.Helper()
	root := indraGoldenRoot(t)
	b, err := os.ReadFile(filepath.Join(root, indraSkewBookRel))
	if err != nil {
		t.Fatalf("读斜角边界账（先跑 scratch/indra/skewgolden.py）: %v", err)
	}
	var out []indraSkewCase
	for _, line := range indraSplitLines(b) {
		if len(line) == 0 {
			continue
		}
		var c indraSkewCase
		if err := json.Unmarshal(line, &c); err != nil {
			t.Fatalf("解斜角账一行: %v", err)
		}
		if c.Layer == layer {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		t.Fatalf("斜角账里没有 layer=%q 的记录 —— 这一族空转就是假绿", layer)
	}
	return out
}

// indraDiffU8 找两列字节第一处不同的下标；没有就返回 -1。长度不等时返回公共长度之后那一枚。
func indraDiffU8(got, want []byte) int {
	n := min(len(got), len(want))
	for i := 0; i < n; i++ {
		if got[i] != want[i] {
			return i
		}
	}
	if len(got) != len(want) {
		return n
	}
	return -1
}

// indraDiff64 找两列 float64 第一处**位形**不同的下标（-0.0 与 0.0 算不同，栅格值就靠这个钉）。
// 没有就返回 -1；长度不等时返回公共长度之后那一枚。
func indraDiff64(got, want []float64) int {
	n := min(len(got), len(want))
	for i := 0; i < n; i++ {
		if math.Float64bits(got[i]) != math.Float64bits(want[i]) {
			return i
		}
	}
	if len(got) != len(want) {
		return n
	}
	return -1
}

// indraSkewPage 把账里展平的输入页还原成字节片（w 是宽、h 是高，行主序）。
func indraSkewPage(t *testing.T, c indraSkewCase, v []int) []byte {
	t.Helper()
	if c.W <= 0 || c.H <= 0 {
		t.Fatalf("%s：页尺寸是 %dx%d，账读坏了", c.Case, c.W, c.H)
	}
	return indraGrayFromFlat(t, v, c.W, c.H)
}

// TestIndraArangeGolden 差分 indraArange 对 np.arange（double 那一支）的复刻。
//
// 这一族钉的是「角度栅格本身的值」，不是搜索的结果：栅格里第 5 枚那枚
// -1.1102230246251565e-16（而不是 0.0）就是从这里进来的，而 14 页夹具里有 12 页
// 落在它上面（见 indraEstimateSkewPageGolden）。逐位比，不做容差。
func TestIndraArangeGolden(t *testing.T) {
	cases := indraSkewCases(t, "arange")
	naive, accum := 0, 0
	for _, c := range cases {
		want := c.outFloats(t)
		got := indraArange(c.Start, c.Stop, c.Step)
		if len(got) != len(want) {
			t.Fatalf("%s：(%.17g,%.17g,%.17g) 给出 %d 枚，np.arange 是 %d 枚",
				c.Case, c.Start, c.Stop, c.Step, len(got), len(want))
		}
		if i := indraDiff64(got, want); i >= 0 {
			t.Fatalf("%s：第 %d 枚是 %.17g，np.arange 是 %.17g", c.Case, i, got[i], want[i])
		}
		naive += c.NaiveDiffers
		accum += c.AccumDiffers
	}
	if naive == 0 || accum == 0 {
		t.Fatalf("账里 naive_differs 合计 %d、accum_differs 合计 %d —— 全 0 就是这一族换哪种填法都能过，等于没钉住 np.arange", naive, accum)
	}
	t.Logf("arange cases=%d 换个写法会红的笔数：naive=%d accum=%d", len(cases), naive, accum)
}

// TestIndraInkThumbGolden 差分 indraInkThumb 对 _ink_thumb（源:102-110）的复刻。
//
// 墨度缩略是搜索的输入，错一枚墨点就错一整页的分数，所以逐枚比。
// 这一族里必须有一笔 side 大于页的最长边：那是「_ink_thumb 没有 s>=1 提前返回」这条
// 与 indraPreview 唯一的差别，没有那一笔就等于没盖到放大分支。
func TestIndraInkThumbGolden(t *testing.T) {
	cases := indraSkewCases(t, "ink_thumb")
	upscaled := 0
	for _, c := range cases {
		got, gw, gh := indraInkThumb(indraSkewPage(t, c, c.Gray), c.W, c.H, c.Side)
		if gw != c.Ow || gh != c.Oh {
			t.Fatalf("%s：缩出来 %dx%d，真实现 %dx%d", c.Case, gw, gh, c.Ow, c.Oh)
		}
		want := indraGrayFromFlat(t, c.outInts(t), c.Ow, c.Oh)
		if len(got) != len(want) {
			t.Fatalf("%s：缩出 %d 枚，真实现 %d 枚", c.Case, len(got), len(want))
		}
		if i := indraDiffU8(got, want); i >= 0 {
			t.Fatalf("%s：第 %d 枚墨度是 %d，真实现是 %d", c.Case, i, got[i], want[i])
		}
		if c.Side > max(c.W, c.H) {
			upscaled++
		}
	}
	if upscaled == 0 {
		t.Fatalf("这 %d 笔里没有一笔 side 大于页的最长边 —— 放大那一支（INTER_AREA 退化成最近邻）没盖到", len(cases))
	}
	t.Logf("ink_thumb cases=%d 放大那档=%d", len(cases), upscaled)
}

// TestIndraWarpGolden 差分 indraWarpAffine8U 对 cv2.warpAffine（INTER_LINEAR）的复刻。
//
// 两种边界各对一个调用点：mode=sharp 是 _row_sharpness:117 的缺省 BORDER_CONSTANT，
// mode=page 是 rotate_page:185 的 BORDER_REPLICATE。两族都必须出现——只测一种时
// 「换边界那一支写错」是抓不到的。逐枚比（probe_warp_v4.py 实测旧 17 笔 worst_pixel=0，
// tie_* 那 8 笔由这一本现跑现比——它们带来的正是「平局取偶」那唯一一条量得到的规则）。
func TestIndraWarpGolden(t *testing.T) {
	cases := indraSkewCases(t, "warp")
	byMode := map[string]int{}
	for _, c := range cases {
		var border int
		switch c.Mode {
		case "sharp":
			border = indraBorderConstant
		case "page":
			border = indraBorderReplicate
		default:
			t.Fatalf("%s：mode=%q 不在 sharp/page 之内 —— 账换了形状，判据得跟着改", c.Case, c.Mode)
		}
		byMode[c.Mode]++
		got := indraWarpAffine8U(indraSkewPage(t, c, c.Img), c.W, c.H, c.Degrees, border)
		want := indraGrayFromFlat(t, c.outInts(t), c.Ow, c.Oh)
		if len(got) != len(want) {
			t.Fatalf("%s：输出 %d 枚，真实现 %d 枚", c.Case, len(got), len(want))
		}
		if i := indraDiffU8(got, want); i >= 0 {
			t.Fatalf("%s（degrees=%.17g）：第 %d 枚是 %d，真实现是 %d", c.Case, c.Degrees, i, got[i], want[i])
		}
	}
	if byMode["sharp"] == 0 || byMode["page"] == 0 {
		t.Fatalf("边界取法只出现了 %v —— 两族都要有，否则另一支是空转", byMode)
	}
	// 「平局取偶」那条规则只在 .5 像素上才量得到，而 .5 只在贴近轴对齐的角度成批出现
	// （probe_saturate_tie.py 实测：其余角度最窄的一枚离平局还有 2.289e-05）。
	// 所以平局那批账必须**两种边界各都踩到**，否则把 RoundToEven 换成 Round 是抓不到的
	// （台账格子 SK10：只有一本 tie_pixels=0 的账时它活了一整轮）。
	ties := map[string]int{}
	for _, c := range cases {
		ties[c.Mode] += c.TiePixels
	}
	if ties["sharp"] == 0 || ties["page"] == 0 {
		t.Fatalf("平局像素只出现在 %v —— 两种边界都要有，saturate_cast 的平局取偶就没判据", ties)
	}
	t.Logf("warp cases=%d sharp=%d page=%d tie_pixels sharp=%d page=%d",
		len(cases), byMode["sharp"], byMode["page"], ties["sharp"], ties["page"])
}

// TestIndraRowSharpnessGolden 差分 indraRowSharpness 对 _row_sharpness（源:113-121）的复刻。
//
// 比的是**位形**而不是容差：这一路的每一项都是整数，平方和的上限实测在 3.3e13（< 2^53），
// 所以求和顺序不影响结果，真实现给的那枚 double 就是唯一的那个值。
func TestIndraRowSharpnessGolden(t *testing.T) {
	cases := indraSkewCases(t, "sharpness")
	for _, c := range cases {
		got := indraRowSharpness(indraSkewPage(t, c, c.Img), c.W, c.H, c.Degrees)
		want := c.outScalar(t)
		if math.Float64bits(got) != math.Float64bits(want) {
			t.Fatalf("%s：分数是 %.17g，真实现是 %.17g", c.Case, got, want)
		}
	}
	t.Logf("sharpness cases=%d", len(cases))
}

// indraSkewBranchCount 收 estimate_skew 两族的分支覆盖数（空白闸与平局旗）。
type indraSkewBranchCount struct {
	checked, blank, skipped int
}

// indraSkewRunCases 跑一族 estimate_skew 账：平局那一笔 Skip 掉（不在契约内），
// 其余逐位比落点角，并按 blank_gate 分账两条分支。
func indraSkewRunCases(t *testing.T, cases []indraSkewCase, grayOf func(indraSkewCase) []byte) indraSkewBranchCount {
	t.Helper()
	var n indraSkewBranchCount
	for _, c := range cases {
		// :138 那枚 set 的迭代序与 :143 max 的「第一个最大值」只在平局时才有影响。
		if c.WinnerUnique == 0 {
			n.skipped++
			continue
		}
		got := indraEstimateSkew(grayOf(c), c.W, c.H, c.Side)
		want := c.outScalar(t)
		if c.BlankGate == 1 {
			n.blank++
			if math.Abs(want) != 0 {
				t.Fatalf("%s：账说这一页过了空白闸（blank_gate=1），期望落点却不是 0（%.17g）", c.Case, want)
			}
		} else {
			n.checked++
		}
		if math.Float64bits(got) != math.Float64bits(want) {
			t.Fatalf("%s：落点角是 %.17g，真实现是 %.17g", c.Case, got, want)
		}
	}
	return n
}

// indraSkewRequireBranches 收尾闸门：两分支与平局跳过都得报数，全空白或全不空白都算红。
func indraSkewRequireBranches(t *testing.T, layer string, n indraSkewBranchCount) {
	t.Helper()
	if n.checked == 0 || n.blank == 0 {
		t.Fatalf("%s：搜索那一路跑了 %d 笔、空白闸挡下 %d 笔 —— 两支都要有，否则少写那一句 return 0.0 也照样绿",
			layer, n.checked, n.blank)
	}
	t.Logf("%s 非空白=%d 空白=%d 平局跳过=%d", layer, n.checked, n.blank, n.skipped)
}

// TestIndraEstimateSkewInlineGolden 差分 indraEstimateSkew 在 20 笔 inline 小页上的落点角。
//
// 这一族盖的是「页比 side 短得多」那一支（36×48 的页配 side=56，全程放大）与
// 卡在 0.003*255 那道闸两侧的兄弟两页（gate_just_under/gate_just_over，只差一枚像素）。
// 期望值是 record 里 estimate_skew 真跑出来的那枚 double，逐位比。
func TestIndraEstimateSkewInlineGolden(t *testing.T) {
	cases := indraSkewCases(t, "estimate_skew")
	var inline []indraSkewCase
	for _, c := range cases {
		if c.Source != "" {
			continue
		}
		if len(c.Gray) == 0 {
			t.Fatalf("%s：既没有 source 也没有 gray —— 这一笔喂不出输入", c.Case)
		}
		inline = append(inline, c)
	}
	if len(inline) == 0 {
		t.Fatalf("estimate_skew 那一族没有一笔 inline 账 —— 真页都在 .npy 里，这一族空转就是假绿")
	}
	indraSkewRequireBranches(t, "estimate_skew(inline)",
		indraSkewRunCases(t, inline, func(c indraSkewCase) []byte { return indraSkewPage(t, c, c.Gray) }))
}

// TestIndraEstimateSkewPageGolden 差分 indraEstimateSkew 在 14 页真实数据上的落点角（side=800）。
//
// 页像素现读 goldens/<页>/gray.npy（那 167MB 不入库，目录不在盘上整条 Skip）。
// 这一族才是「搜索在真页上到底落哪」的账：其中 12 页落在那枚 -1.1102230246251565e-16，
// 也就是**只有 arange 的填法复刻到位才会逐位相同**的那一枚——落在 0.0 上是过不了这条的。
func TestIndraEstimateSkewPageGolden(t *testing.T) {
	root := indraGoldenRoot(t)
	var pages []indraSkewCase
	for _, c := range indraSkewCases(t, "estimate_skew") {
		if c.Source != "" {
			pages = append(pages, c)
		}
	}
	if len(pages) == 0 {
		t.Fatalf("estimate_skew 那一族没有一笔真页账")
	}
	indraSkewRequireBranches(t, "estimate_skew(真页)",
		indraSkewRunCases(t, pages, func(c indraSkewCase) []byte {
			shape, v := indraNpyU8(t, filepath.Join(root, filepath.FromSlash(
				strings.TrimPrefix(c.Source, "goldens/"))))
			if len(shape) != 2 || shape[0] != c.H || shape[1] != c.W {
				t.Fatalf("%s：gray.npy 是 %v，账里写的是 %dx%d", c.Case, shape, c.H, c.W)
			}
			return v
		}))
}

// TestIndraTurnSkewGolden 差分 indraTurnPage 对 _turn（源:691-713）的整条链。
//
// 起点角一律是 0.0（记录侧就是这么调的），所以 k 在 1/3/indraVertical 那三档必然重测一次角，
// 另两档（0 与 2，转整圈）不动那枚 0——两支都在这 7 笔里。
// 两枚判据：ret_a 逐位（那是 page.skew 记进去的那个数），输出页逐枚
// （probe_turnwarp.py 实测 7 笔里真过仿射的 2 笔 worst_pixel=0，含唯一的真页那一笔 80×60）。
// ret_k 只用来钉住「_turn 把类号原样还回来」这一条：Go 侧因此不回 k，只回转完那一圈后的页尺寸。
func TestIndraTurnSkewGolden(t *testing.T) {
	cases := indraSkewCases(t, "turn_skew")
	warped := 0
	for _, c := range cases {
		if c.RetK != c.K {
			t.Fatalf("%s：_turn 还回的类号是 %d，进来的是 %d —— 那一步不是恒等，Go 侧的形状得改", c.Case, c.RetK, c.K)
		}
		gray := indraSkewPage(t, c, c.Gray)
		small := indraGrayFromFlat(t, c.Small, c.W, c.H)
		got, gw, gh, a := indraTurnPage(gray, c.W, c.H, c.K, 0.0, small, c.W, c.H)
		if gw != c.Ow || gh != c.Oh {
			t.Fatalf("%s（k=%d）：转完那一圈是 %dx%d，真实现 %dx%d", c.Case, c.K, gw, gh, c.Ow, c.Oh)
		}
		if math.Float64bits(a) != math.Float64bits(c.RetA) {
			t.Fatalf("%s（k=%d）：page.skew 那枚角是 %.17g，真实现是 %.17g", c.Case, c.K, a, c.RetA)
		}
		want := indraGrayFromFlat(t, c.outInts(t), c.Ow, c.Oh)
		if len(got) != len(want) {
			t.Fatalf("%s（k=%d）：输出 %d 枚，真实现 %d 枚", c.Case, c.K, len(got), len(want))
		}
		if i := indraDiffU8(got, want); i >= 0 {
			t.Fatalf("%s（k=%d，a=%.17g）：第 %d 枚是 %d，真实现是 %d", c.Case, c.K, a, i, got[i], want[i])
		}
		if math.Abs(a) >= indraSkewMin {
			warped++
		}
	}
	if warped == 0 {
		t.Fatalf("这 %d 笔没有一笔过得了 indraSkewMin —— 「转完还要整页仿射」那一支没盖到", len(cases))
	}
	t.Logf("turn_skew cases=%d 过了仿射=%d", len(cases), warped)
}

// indraSkewTraceOf 挂上观察钩子跑一次搜索，按段号收三段各评过的角度。
// 钩子是包级的、只在这一条判据里非 nil，跑完立刻摘掉（同包用例串行，不会串账）。
func indraSkewTraceOf(gray []byte, w, h, side int) map[int][]float64 {
	byPhase := map[int][]float64{}
	indraSkewTrace = func(phase int, angle float64) {
		byPhase[phase] = append(byPhase[phase], angle)
	}
	defer func() { indraSkewTrace = nil }()
	indraEstimateSkew(gray, w, h, side)
	return byPhase
}

// TestIndraSkewTraceGolden 差分整条搜索的**候选清单**，不止比最终那枚角。
//
// 为什么要有这一条：只比落点角的话，「粗搜栅格少一枚尾角」「精修段每个起点少一枚右端点」
// 「定角段 11 枚变 10 枚」「starts 里那枚 0.0 没了」这四改在 34 笔账上一笔都惊不动落点
// （实测：SK18~SK21 只比最终角时全部 SURVIVED）。账里的 trace 三段是 skewgolden.py 包住
// 真 _row_sharpness、在真 estimate_skew 跑的过程中现记的，所以这一段判据仍然一个期望值都没手写。
//
// 三段的比法各不相同，各按源里那一段的**次序是否确定**来定：
//   - coarse（源:135-137）与 last（源:144-146）走的是 np.arange 的次序，逐笔按位比；
//   - fine（源:138-143）的次序跟着 :138 那枚 Python set 的迭代序走（实测 8 组里 3 组不是
//     [0.0, A, B]，probe_skew_order.py），**不在契约内**，所以两份清单各排升序再逐位比——
//     比的是「评过哪些角度」这一张集合，不是次序；
//   - 过了空白闸那几页（blank_gate=1）源里什么都不会调，账里 trace 是空列 —— 这一笔
//     钉的就是「那道闸在搜索**之前**」（源:132-134），把闸挪到粗搜之后这里就红。
//
// 分数不在本契约内（账里也只记角度）：可移植的逐步 float32 与本机 AVX2 那支在最里层差最后一位，
// 一页最多差一枚像素，而一枚像素就让所在行的行和差 1、平方和那笔分数量级地动（实测 ruled_flat
// 在 -39 度差 334）。分数本身由 sharpness 那一族逐位钉着，落点角由 estimate_skew 两族钉着。
func TestIndraSkewTraceGolden(t *testing.T) {
	cases := indraSkewCases(t, "estimate_skew")
	traced, blank, listed := 0, 0, 0
	for _, c := range cases {
		if c.WinnerUnique == 0 {
			continue // 平局那几笔连落点都不在契约内，清单的次序更不必说
		}
		var gray []byte
		if c.Source != "" {
			root := indraGoldenRoot(t)
			_, v := indraNpyU8(t, filepath.Join(root, filepath.FromSlash(
				strings.TrimPrefix(c.Source, "goldens/"))))
			gray = v
		} else {
			gray = indraSkewPage(t, c, c.Gray)
		}
		got := indraSkewTraceOf(gray, c.W, c.H, c.Side)
		if c.BlankGate == 1 {
			blank++
			if len(c.Trace) != 0 {
				t.Fatalf("%s：账说这一页过了空白闸（blank_gate=1），却记了 %d 段清单", c.Case, len(c.Trace))
			}
			if n := len(got[indraSkewPhaseCoarse]) + len(got[indraSkewPhaseFine]) + len(got[indraSkewPhaseLast]); n != 0 {
				t.Fatalf("%s：空白页该在搜索之前直接返回 0.0，Go 侧却评了 %d 枚角度", c.Case, n)
			}
			continue
		}
		if len(c.Trace) != 3 {
			t.Fatalf("%s：这一笔的 trace 是 %d 段，不是 coarse/fine/last 三段 —— 账换了形状，判据得跟着改", c.Case, len(c.Trace))
		}
		traced++
		for _, ph := range c.Trace {
			want := ph.Angles
			phase := indraSkewPhaseOf(t, ph.Phase)
			gotPhase := got[phase]
			listed += len(want)
			if ph.Phase == "fine" {
				// 去重段的次序不在契约内：两份各排升序，逐位比「评过哪些角度」。
				want = append([]float64(nil), want...)
				sort.Float64s(want)
				gotPhase = append([]float64(nil), gotPhase...)
				sort.Float64s(gotPhase)
			}
			if len(gotPhase) != len(want) {
				t.Fatalf("%s/%s：Go 侧评了 %d 枚角度，真实现 %d 枚 —— 候选清单正是这一族要钉的东西",
					c.Case, ph.Phase, len(gotPhase), len(want))
			}
			for i, a := range want {
				if math.Float64bits(gotPhase[i]) != math.Float64bits(a) {
					t.Fatalf("%s/%s：第 %d 枚角度是 %.17g，真实现是 %.17g",
						c.Case, ph.Phase, i, gotPhase[i], a)
				}
			}
		}
	}
	if traced == 0 || blank == 0 {
		t.Fatalf("搜索清单：非空白 %d 笔、空白 %d 笔 —— 两支都要有，否则那道闸的位置没人钉", traced, blank)
	}
	t.Logf("skew trace 非空白=%d 空白=%d 清单角度数=%d", traced, blank, listed)
}
