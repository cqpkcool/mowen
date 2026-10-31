//go:build cgo

// RTL 视觉序这一族的差分账：期望值全部来自 scratch/indra/goldens/rtl_boundary.jsonl
// （rtlgolden.py 现调真实现 indra_ocr.rtl 记的 54 笔），本文件一个期望值都没手写。
//
// 四族的分工：
//   - segments：四张码位表（R/AL、L/EN/AN、只有 L、Mn/Me）在产出 golden 那枚运行时里的**完整闭区间清单**。
//     表由 mk_rtl_tables.py 生成，这一族钉的是「生成之后没被手改、也没换 Unicode 版本」——
//     后面三族全都踩在它上面，所以它先跑；
//   - flip：真 flip 的 35 笔，**连中间量一起比**（clusters、每枚 cluster 的类、两支 _runs 的跨度）。
//     只比最终串会放过「两处一起错而互相抵消」那一族改动：比如 _runs 的哨兵丢了结尾段、
//     同时倒序循环多跑一格，落点照样相同（斜角那本账的 trace 口径，同一条尺子）；
//   - runs：真 _runs 直接调的 11 笔，盖 kinds + ["#"] 那枚哨兵、N 落在两段 L 之间不算 stop、
//     stop 集在开头、空 kinds；
//   - mirror：_MIRROR 的十对，以及「镜像只作用于 cluster 的第一枚」那三笔（每笔都带一枚结合码位）。
//
// 两条口径：
//  1. 文案一律按**码位串**逐字节比，不做大小写/宽度归一，也不裁尾空白；
//  2. base_rtl 是三枚取值（null / true / false），账里 null 就是源里 `self._page_rtl or None`
//     那一条走不到的第三态，但 flip(tie_forced_ltr) 走到它，所以判据按账点名，不合并成 bool。

package onnx

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// indraRtlBoundaryRel 是 RTL 边界账相对 golden 根目录的位置。
const indraRtlBoundaryRel = "rtl_boundary.jsonl"

// indraRtlFamilyCounts 是四族各自的笔数（账面）。改账必须同批改这里，
// 也要同改 scratch/indramut/run_all.py 里那本账现量的那一行——两处不齐判据当场红。
var indraRtlFamilyCounts = map[string]int{
	"segments": 4, "flip": 35, "runs": 11, "mirror": 4,
}

// indraRtlCase 是边界账里的一条：layer 分四族，字段各用一半，out 留到各族自己解。
type indraRtlCase struct {
	Layer string `json:"layer"`
	Case  string `json:"case"`

	// segments 族
	N          int       `json:"n"`
	Codepoints int       `json:"codepoints"`
	Segments   [][2]rune `json:"segments"`

	// flip 族
	Text     string   `json:"text"`
	BaseRtl  *bool    `json:"base_rtl"`
	Mirror   bool     `json:"mirror"`
	HasRtl   bool     `json:"has_rtl"`
	RtlBase  bool     `json:"rtl_base"`
	Clusters []string `json:"clusters"`
	Kinds    string   `json:"kinds"`
	SpansL   [][2]int `json:"spans_l"`
	SpansR   [][2]int `json:"spans_r"`

	// runs 族
	Strong string `json:"strong"`
	Stop   string `json:"stop"`

	// mirror 族
	Src string `json:"src"`
	In  string `json:"in"`

	// 三族各自的出参形状不同（串 / 串清单 / 跨度清单），按族现解。
	Out json.RawMessage `json:"out"`
}

// indraRtlBoundaryCases 读账并按族数自证：族名不在账面里、族内一笔都没有、
// 或笔数与账面不符都直接红（理由同 L6 那本：账面落后于账是最常见的一类坏法）。
func indraRtlBoundaryCases(t *testing.T, layer string) []indraRtlCase {
	t.Helper()
	root := indraGoldenRoot(t)
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(indraRtlBoundaryRel)))
	if err != nil {
		t.Fatalf("读 RTL 边界账（先跑 scratch/indra/rtlgolden.py）: %v", err)
	}
	var out []indraRtlCase
	for _, line := range indraSplitLines(b) {
		if len(line) == 0 {
			continue
		}
		var c indraRtlCase
		if err := json.Unmarshal(line, &c); err != nil {
			t.Fatalf("解 RTL 边界账一行: %v", err)
		}
		if _, known := indraRtlFamilyCounts[c.Layer]; !known {
			t.Fatalf("账里冒出没有账面的族 %q —— 先补 indraRtlFamilyCounts 与它的格子靶子", c.Layer)
		}
		if c.Layer == layer {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		t.Fatalf("RTL 边界账里没有 layer=%q 的记录", layer)
	}
	want := indraRtlFamilyCounts[layer]
	if len(out) != want {
		t.Fatalf("%s 那一族账里 %d 笔，账面 %d 笔 —— 账与账面必须同批改", layer, len(out), want)
	}
	return out
}

// indraRtlOutStr 解「一串文案」那种出参（flip 与 mirror 的 cluster_head_only）。
func (c indraRtlCase) indraRtlOutStr(t *testing.T) string {
	t.Helper()
	var s string
	if err := json.Unmarshal(c.Out, &s); err != nil {
		t.Fatalf("%s：出参不是串：%s", c.Case, c.Out)
	}
	return s
}

// indraRtlOutSpans 解「跨度清单」那种出参（runs 与 flip 的两支中间量同形）。
func indraRtlOutSpans(t *testing.T, raw json.RawMessage, caseName string) [][2]int {
	t.Helper()
	var sp [][2]int
	if err := json.Unmarshal(raw, &sp); err != nil {
		t.Fatalf("%s：跨度不是 [[a,b],…]：%s", caseName, raw)
	}
	return sp
}

// indraRtlOutStrs 解「串清单」那种出参（mirror:pairs 的逐枚镜像结果）。
func (c indraRtlCase) indraRtlOutStrs(t *testing.T) []string {
	t.Helper()
	var ss []string
	if err := json.Unmarshal(c.Out, &ss); err != nil {
		t.Fatalf("%s：出参不是串清单：%s", c.Case, c.Out)
	}
	return ss
}

// indraRtlTable 按族名取 Go 侧那张生成的码位表；名字对不上就红（账里的族名是唯一出处）。
func indraRtlTable(name string) ([][2]rune, bool) {
	switch name {
	case "rtl_bidi":
		return indraRtlBidiRunes, true
	case "ltr_bidi":
		return indraLtrBidiRunes, true
	case "strong_l":
		return indraStrongLRunes, true
	case "combining":
		return indraCombiningRunes, true
	}
	return nil, false
}

// TestIndraRtlSegmentsGolden 差分四张码位表：段数、逐段的闭区间、以及**码位总数**都要比。
//
// 码位总数那一枚不是冗余：把一段的右端点改 1 会同时改变相邻两段的长度而段数不变，
// 只比清单长度就能放过它（这里比的是逐段，所以它已经红；总数是第二道闸，
// 钉的是「有人重排了清单却没改集合」那种坏法）。
func TestIndraRtlSegmentsGolden(t *testing.T) {
	// 先跑这一族：后面三族踩在它上面，表错了留着它红一条就够，别让 35 笔 flip 一起淹掉信号。
	for _, c := range indraRtlBoundaryCases(t, "segments") {
		table, ok := indraRtlTable(c.Case)
		if !ok {
			t.Fatalf("账里点名 %q，Go 侧没有这张表", c.Case)
		}
		if len(table) != c.N {
			t.Fatalf("%s：Go 表 %d 段，账里 %d 段", c.Case, len(table), c.N)
		}
		got := 0
		for i, seg := range table {
			if seg != c.Segments[i] {
				t.Fatalf("%s：第 %d 段 Go 是 [%X,%X]，账里是 [%X,%X]",
					c.Case, i+1, seg[0], seg[1], c.Segments[i][0], c.Segments[i][1])
			}
			got += int(seg[1] - seg[0] + 1)
		}
		if got != c.Codepoints {
			t.Fatalf("%s：Go 表覆盖 %d 枚码位，账里 %d 枚", c.Case, got, c.Codepoints)
		}
	}
}

// TestIndraRtlFlipGolden 差分真 flip 的 35 笔：判据两旗 + 三层中间量 + 落点串。
func TestIndraRtlFlipGolden(t *testing.T) {
	n := 0
	for _, c := range indraRtlBoundaryCases(t, "flip") {
		if got := indraRtlHasRtl(c.Text); got != c.HasRtl {
			t.Fatalf("%s：has_rtl Go 给 %v，账里 %v", c.Case, got, c.HasRtl)
		}
		if got := indraRtlBase(c.Text); got != c.RtlBase {
			t.Fatalf("%s：rtl_base Go 给 %v，账里 %v（平局按 LTR 基向，源:52 是 > 不是 >=）",
				c.Case, got, c.RtlBase)
		}
		cls := indraRtlClusters(c.Text)
		if len(cls) != len(c.Clusters) {
			t.Fatalf("%s：clusters Go 切出 %d 枚，账里 %d 枚", c.Case, len(cls), len(c.Clusters))
		}
		kinds := make([]byte, len(cls))
		for i, cl := range cls {
			if got := string(cl); got != c.Clusters[i] {
				t.Fatalf("%s：第 %d 枚 cluster Go 是 %q，账里 %q", c.Case, i+1, got, c.Clusters[i])
			}
			kinds[i] = indraRtlKind(cl)
		}
		if string(kinds) != c.Kinds {
			t.Fatalf("%s：kinds Go 是 %q，账里 %q", c.Case, string(kinds), c.Kinds)
		}
		// 两支 _runs 都问：源里只走其中一支，比两支才能证明「走的是哪一支、另一支长什么样」。
		lGot := indraRtlRuns(string(kinds), 'L', "R")
		rGot := indraRtlRuns(string(kinds), 'R', "L")
		indraCheckRtlSpans(t, c.Case, "spans_l", lGot, indraRtlOutSpans(t, json.RawMessage(mustRaw(t, c.SpansL)), c.Case))
		indraCheckRtlSpans(t, c.Case, "spans_r", rGot, indraRtlOutSpans(t, json.RawMessage(mustRaw(t, c.SpansR)), c.Case))
		if got := indraRtlFlip(c.Text, c.Mirror, c.BaseRtl); got != c.indraRtlOutStr(t) {
			t.Fatalf("%s：flip Go 给 %q，账里给 %q", c.Case, got, c.indraRtlOutStr(t))
		}
		n++
	}
	if n == 0 {
		t.Fatal("flip 那一族一条都没跑")
	}
}

// mustRaw 把已经解出来的跨度清单再编码一次，只为复用同一个比对函数（账里 out 与中间量同形）。
func mustRaw(t *testing.T, v interface{}) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("中间量回编码: %v", err)
	}
	return b
}

// indraCheckRtlSpans 逐枚比跨度清单（先比长度，再按序比 [start,end)）。
func indraCheckRtlSpans(t *testing.T, caseName, what string, got, want [][2]int) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s：%s Go 给出 %d 段，账里 %d 段", caseName, what, len(got), len(want))
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("%s：%s 第 %d 段 Go 是 %v，账里 %v", caseName, what, i+1, got[i], want[i])
		}
	}
}

// TestIndraRtlRunsGolden 差分真 _runs 的 11 笔：哨兵关尾段、N 不切断 L、stop 在开头、空 kinds。
func TestIndraRtlRunsGolden(t *testing.T) {
	n := 0
	for _, c := range indraRtlBoundaryCases(t, "runs") {
		if len(c.Strong) != 1 || len(c.Stop) == 0 {
			t.Fatalf("%s：strong/stop 的形状不是单字符与字符集（%q / %q）", c.Case, c.Strong, c.Stop)
		}
		got := indraRtlRuns(c.Kinds, c.Strong[0], c.Stop)
		indraCheckRtlSpans(t, c.Case, "runs", got, indraRtlOutSpans(t, c.Out, c.Case))
		n++
	}
	if n == 0 {
		t.Fatal("runs 那一族一条都没跑")
	}
}

// TestIndraRtlMirrorGolden 差分 _MIRROR 的十对与「镜像只作用于 cluster 第一枚」那三笔。
//
// 那三笔每一枚的尾部都带结合码位：写成「整枚 cluster 逐个换」的话，
// 结合码位会拿去查表（表里没有所以原样）——看不出差别？**只有当 cluster 首枚也在表里时**才看得出，
// 所以三笔里两笔首枚是括号、一笔首枚是阿拉伯基字，两种边界各有读者。
func TestIndraRtlMirrorGolden(t *testing.T) {
	pairs := indraRtlBoundaryCases(t, "mirror")
	var head []indraRtlCase
	for _, c := range pairs {
		if c.Case == "pairs" {
			src := []rune(c.Src)
			want := c.indraRtlOutStrs(t)
			if len(src) != len(want) {
				t.Fatalf("pairs：入参 %d 枚、结果 %d 枚", len(src), len(want))
			}
			for i, r := range src {
				got := r
				if m, ok := indraRtlMirrorPairs[r]; ok {
					got = m
				}
				if string(got) != want[i] {
					t.Fatalf("pairs：第 %d 对 Go 给 %q，账里 %q", i+1, got, want[i])
				}
			}
			continue
		}
		head = append(head, c)
	}
	if len(head) != 3 {
		t.Fatalf("cluster_head_only 那族账面 3 笔，账里 %d 笔", len(head))
	}
	for _, c := range head {
		got := string(indraRtlMirrorHead([]rune(c.In)))
		if got != c.indraRtlOutStr(t) {
			t.Fatalf("%s：镜像首枚 Go 给 %q，账里 %q", c.Case, got, c.indraRtlOutStr(t))
		}
	}
}
