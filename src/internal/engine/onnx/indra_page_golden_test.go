//go:build cgo

// 页级转正这一层的差分账：期望值全部来自 scratch/indra/goldens/ 里真实现记下的记录，
// 本文件一个期望值都没手写。
//
// 两本账各管一段：
//   - goldens/<页>/stages.jsonl 里的 page.preview（14 页各一笔）与 page.unrotate_box
//     （27 笔，全在 tilt5 那一页、全是同一枚 degrees）——14 页真数据；
//   - goldens/page_boundary.jsonl 里 preview / rot90 / unrotate / vertical_back / turn 五族
//     ——由 scratch/indra/pagegolden.py 调真 preview、真 np.rot90、真 unrotate_box 与真 _turn
//     现跑现记的边界账（夹具那 14 笔**一枚都够不到**：每页最长边都小于 1600，
//     缩图那一支一次没跳过；14 枚方向类号里没有一枚落在 1/2/3，转三圈那一支也没走到过）。
//
// 所以「缩图写坏了」「转错一圈」这类改法在 stages 那本上无从判红，只能靠边界那本。
// 两本都是逐枚比，不做容差：unrotate 那一路的期望值本身就是 round(·,1) 之后的数，
// 再加容差等于把「逐位复刻 Python 的浮点十位取整」这条承诺作废。

package onnx

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// indraPageBoundaryRel 是页级边界账相对 golden 根目录的位置。
const indraPageBoundaryRel = "page_boundary.jsonl"

// indraPageCase 是边界账里的一条：layer 分 preview、rot90、unrotate、vertical_back 与 turn 五种，
// 字段各用一半（数组一律展平成 int 收下，夹具全是几十像素的小页）。
type indraPageCase struct {
	Layer string `json:"layer"`
	Case  string `json:"case"`
	// preview / rot90 / turn 共用：输入页与输出页。
	Side int   `json:"side"`
	K    int   `json:"k"`
	H    int   `json:"h"`
	W    int   `json:"w"`
	Gray []int `json:"gray"`
	Oh   int   `json:"oh"`
	Ow   int   `json:"ow"`
	// Out 是这一笔的返回值：preview/rot90/turn 那三族是 uint8 页（展平成整数列），
	// unrotate 那一族是四枚 float。同一枚 json 字段两种形状，所以收下 RawMessage 再按族解。
	Out json.RawMessage `json:"out"`
	// Identity 只在 layer=preview 有意义：s>=1 时源里 return gray 是**同一枚数组**。
	Identity bool `json:"identity"`
	// RetK / RetA 只在 layer=turn 有值：_turn 返回的那三元组里除页之外的两枚。
	RetK int     `json:"ret_k"`
	RetA float64 `json:"ret_a"`
	// unrotate 那一族：框与页尺寸（wh 在源里是 (w, h) 的顺序）；degrees 复用 K 之外的字段。
	Box     []float64 `json:"box"`
	Degrees float64   `json:"degrees"`
	// vertical_back 那一族：转正页上的框、原页上的框，以及 W（=转正页的**高**）。
	RotBox  []int `json:"rot_box"`
	OrigBox []int `json:"orig_box"`
}

// outInts 按 uint8 页的形状解出返回值（preview / rot90 / turn 三族用）。
func (c indraPageCase) outInts(t *testing.T) []int {
	t.Helper()
	var v []int
	if err := json.Unmarshal(c.Out, &v); err != nil {
		t.Fatalf("%s：这一笔的 out 不是整数列: %v", c.Case, err)
	}
	return v
}

// outFloats 按四枚 float 的形状解出返回值（unrotate 那一族用）。
func (c indraPageCase) outFloats(t *testing.T) []float64 {
	t.Helper()
	var v []float64
	if err := json.Unmarshal(c.Out, &v); err != nil {
		t.Fatalf("%s：这一笔的 out 不是浮点列: %v", c.Case, err)
	}
	return v
}

// indraPageBoundaryCases 读边界账并按 layer 挑出某一族。
func indraPageBoundaryCases(t *testing.T, layer string) []indraPageCase {
	t.Helper()
	root := indraGoldenRoot(t)
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(indraPageBoundaryRel)))
	if err != nil {
		t.Fatalf("读页级边界账（先跑 scratch/indra/pagegolden.py）: %v", err)
	}
	var out []indraPageCase
	for _, line := range indraSplitLines(b) {
		if len(line) == 0 {
			continue
		}
		var c indraPageCase
		if err := json.Unmarshal(line, &c); err != nil {
			t.Fatalf("解边界账一行: %v", err)
		}
		if c.Layer == layer {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		t.Fatalf("边界账里没有 layer=%q 的记录 —— 这本账空转就是假绿", layer)
	}
	return out
}

// indraGrayFromFlat 把账里展平的 uint8 页还原成 Go 的按行字节片（行主序，宽 w 高 h）。
func indraGrayFromFlat(t *testing.T, v []int, w, h int) []byte {
	t.Helper()
	if len(v) != w*h {
		t.Fatalf("这一笔的数组是 %d 枚，页 %dx%d 该是 %d 枚 —— 账与尺寸对不上", len(v), w, h, w*h)
	}
	b := make([]byte, w*h)
	for i, x := range v {
		if x < 0 || x > 255 {
			t.Fatalf("第 %d 枚是 %d，不是 uint8", i, x)
		}
		b[i] = byte(x)
	}
	return b
}

// TestIndraPreviewGolden 差分 indraPreview 在 14 页真实数据上的那一支：s>=1 原样返回。
//
// 每一页取 page.preview 那一笔：a0 是真实现喂给它的 uint8 页，out 是返回值
// （账里两枚指向同一个 .npy，因为源里那句就是 return gray）。
// 这一本只可能盖到「不缩」那一支——14 页最长边全都小于 1600，这是实测不是假设
// （要盖缩小那一支请看 TestIndraPreviewBoundaryGolden）。
func TestIndraPreviewGolden(t *testing.T) {
	root := indraGoldenRoot(t)
	pages := indraGoldenPages(t, root)
	checked := 0
	for _, page := range pages {
		stages := indraStages(t, filepath.Join(root, page, "stages.jsonl"))
		var recs []*indraStage
		for i := range stages {
			if stages[i].Tag == "page.preview" {
				recs = append(recs, &stages[i])
			}
		}
		if len(recs) != 1 {
			t.Fatalf("%s：page.preview 记了 %d 笔，每页该是一笔", page, len(recs))
		}
		r := recs[0]
		inShape, gray := indraNpyU8(t, filepath.Join(root, page, filepath.FromSlash(r.Files["a0"])))
		outShape, want := indraNpyU8(t, filepath.Join(root, page, filepath.FromSlash(r.Files["out"])))
		gh, gw := inShape[0], inShape[1]
		got, nw, nh := indraPreview(gray, gw, gh, indraPreviewSide)
		if nw != outShape[1] || nh != outShape[0] {
			t.Errorf("%s：缩出 %dx%d，账里是 %dx%d", page, nw, nh, outShape[1], outShape[0])
		}
		if len(got) != len(want) {
			t.Fatalf("%s：返回 %d 枚，账里 %d 枚", page, len(got), len(want))
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%s：第 %d 枚是 %d，账里 %d", page, i, got[i], want[i])
				break
			}
		}
		checked++
	}
	if checked != len(pages) {
		t.Fatalf("只有 %d 页量到 page.preview，夹具共 %d 页", checked, len(pages))
	}
}

// TestIndraPreviewBoundaryGolden 差分缩小那一支：真 cv2.resize(INTER_AREA) 的逐枚读数。
//
// 夹具那 14 笔全在原样返回那一支上，所以「缩小那一支算错尺寸」或「面积法写成邻近法」
// 在这本账之前无处可红。半取偶平局那一条（w*s 恰好 .5）是专门盯着 indraRoundHalfEven 的。
func TestIndraPreviewBoundaryGolden(t *testing.T) {
	n := 0
	for _, c := range indraPageBoundaryCases(t, "preview") {
		gray := indraGrayFromFlat(t, c.Gray, c.W, c.H)
		want := c.outInts(t)
		got, gw, gh := indraPreview(gray, c.W, c.H, c.Side)
		if gw != c.Ow || gh != c.Oh {
			t.Errorf("%s：缩出 %dx%d，账里 %dx%d", c.Case, gw, gh, c.Ow, c.Oh)
			continue
		}
		if len(got) != len(want) {
			t.Errorf("%s：返回 %d 枚，账里 %d 枚", c.Case, len(got), len(want))
			continue
		}
		for i := range want {
			if int(got[i]) != want[i] {
				t.Errorf("%s：第 %d 枚是 %d，账里 %d", c.Case, i, got[i], want[i])
				break
			}
		}
		// 原样返回那一支连「复制一枚新页」都要算改法：源里 return gray 是同一枚数组，
		// 而下游拿它当缩略图复用，多一次复制只是多花一次内存。
		if c.Identity && &gray[0] != &got[0] {
			t.Errorf("%s：s>=1 那一支应当原样返回同一枚页，这里另起了一份", c.Case)
		}
		n++
	}
	if n == 0 {
		t.Fatal("preview 那一族一条都没跑")
	}
}

// TestIndraRot90BoundaryGolden 差分 indraRot90 与真 numpy.rot90：逐枚比，且负 k 与超过一圈的 k 都在账里。
//
// 夹具给的是每枚像素值都不同的非方页，所以转错圈数、翻错轴、行列写反都会当场逐枚对上不上；
// k=5 与 k=-5 那两条专门盯 ((k%4)+4)%4 那道绕回（Go 的 % 跟着被除数符号走，写错了负的那两条会红）。
func TestIndraRot90BoundaryGolden(t *testing.T) {
	for _, c := range indraPageBoundaryCases(t, "rot90") {
		gray := indraGrayFromFlat(t, c.Gray, c.W, c.H)
		want := c.outInts(t)
		got, gw, gh := indraRot90(gray, c.W, c.H, c.K)
		if gw != c.Ow || gh != c.Oh {
			t.Errorf("%s：转完 %dx%d，账里 %dx%d", c.Case, gw, gh, c.Ow, c.Oh)
			continue
		}
		if len(got) != len(want) {
			t.Errorf("%s：返回 %d 枚，账里 %d 枚", c.Case, len(got), len(want))
			continue
		}
		for i := range want {
			if int(got[i]) != want[i] {
				t.Errorf("%s：第 %d 枚是 %d，账里 %d", c.Case, i, got[i], want[i])
				break
			}
		}
	}
}

// TestIndraTurnGolden 差分 indraTurnRot：真 _turn 在那一圈里到底调了 rot90(m, 几)。
//
// 这一条把「档位 k → 圈数」那张对应表钉死（竖排给 +1、其余给 -k、k==0 一整圈都不调）。
// 账里 estimate_skew 被钉成 0.0，所以 rotate_page 那一步没参与（它要逐位复刻 cv2.warpAffine，
// 是下一批的账），这一族量的就是纯置换那一层。
func TestIndraTurnGolden(t *testing.T) {
	for _, c := range indraPageBoundaryCases(t, "turn") {
		gray := indraGrayFromFlat(t, c.Gray, c.W, c.H)
		want := c.outInts(t)
		got, gw, gh := indraRot90(gray, c.W, c.H, indraTurnRot(c.K))
		if gw != c.Ow || gh != c.Oh {
			t.Errorf("%s（k=%d）：转完 %dx%d，真 _turn 是 %dx%d", c.Case, c.K, gw, gh, c.Ow, c.Oh)
			continue
		}
		for i := range want {
			if int(got[i]) != want[i] {
				t.Errorf("%s（k=%d）：第 %d 枚是 %d，真 _turn %d", c.Case, c.K, i, got[i], want[i])
				break
			}
		}
		if c.RetK != c.K {
			t.Errorf("%s：_turn 回传的类号是 %d，喂进去的是 %d", c.Case, c.RetK, c.K)
		}
		if c.RetA != 0 {
			t.Errorf("%s：这一族是把 estimate_skew 钉成 0 记的，回传的斜角应当是 0，账里是 %v", c.Case, c.RetA)
		}
	}
}

// indraUnrotateArgs 是一笔 page.unrotate_box 的入参：源里的签名是 (box, degrees, (w, h))。
type indraUnrotateArgs struct {
	Box [4]float64
	Deg float64
	Wh  [2]int
}

// TestIndraUnrotateBoxGolden 差分 indraUnrotateBox：先量 14 页真数据里那 27 枚（tilt5 那一页），
// 再量边界账那 14 枚（degrees=0、±0.3、89.9、180、-179.9 与四种夹法）。
//
// 两本一起才够：真数据那 27 枚全是同一枚角度、且没有一枚被夹过界，
// 「夹进页内」与「先取四角外接再逐轴夹」的次序改坏了在这一本上看不出来。
func TestIndraUnrotateBoxGolden(t *testing.T) {
	root := indraGoldenRoot(t)
	fromPages := 0
	for _, page := range indraGoldenPages(t, root) {
		stages := indraStages(t, filepath.Join(root, page, "stages.jsonl"))
		for _, r := range stages {
			if r.Tag != "page.unrotate_box" {
				continue
			}
			var raw []json.RawMessage
			if err := json.Unmarshal(r.Args, &raw); err != nil || len(raw) != 3 {
				t.Fatalf("%s：这笔 unrotate_box 的入参解不开（%v），应当是 [box, degrees, [w,h]]", page, err)
			}
			var a indraUnrotateArgs
			if err := json.Unmarshal(raw[0], &a.Box); err != nil {
				t.Fatalf("%s：box 解不开: %v", page, err)
			}
			if err := json.Unmarshal(raw[1], &a.Deg); err != nil {
				t.Fatalf("%s：degrees 解不开: %v", page, err)
			}
			if err := json.Unmarshal(raw[2], &a.Wh); err != nil {
				t.Fatalf("%s：wh 解不开: %v", page, err)
			}
			var want [4]float64
			if err := json.Unmarshal(r.Out, &want); err != nil {
				t.Fatalf("%s：返回值解不开: %v", page, err)
			}
			got := indraUnrotateBox(a.Box, a.Deg, a.Wh[0], a.Wh[1])
			if got != want {
				t.Errorf("%s：box=%v deg=%v 页 %dx%d，Go 给 %v，真实现 %v",
					page, a.Box, a.Deg, a.Wh[0], a.Wh[1], got, want)
			}
			fromPages++
		}
	}
	if fromPages == 0 {
		t.Fatal("14 页里没有一笔 page.unrotate_box —— 这本账空转")
	}

	n := 0
	for _, c := range indraPageBoundaryCases(t, "unrotate") {
		if len(c.Box) != 4 {
			t.Fatalf("%s：box 应当 4 枚，账里是 %d", c.Case, len(c.Box))
		}
		wantF := c.outFloats(t)
		if len(wantF) != 4 {
			t.Fatalf("%s：return 应当 4 枚，账里是 %d", c.Case, len(wantF))
		}
		var box [4]float64
		copy(box[:], c.Box)
		got := indraUnrotateBox(box, c.Degrees, c.W, c.H)
		for i := range got {
			if got[i] != wantF[i] {
				t.Errorf("%s：box=%v deg=%v 页 %dx%d，第 %d 枚是 %v，账里 %v",
					c.Case, c.Box, c.Degrees, c.W, c.H, i, got[i], wantF[i])
				break
			}
		}
		n++
	}
	if n == 0 {
		t.Fatal("unrotate 那一族一条都没跑")
	}
}

// TestIndraVerticalBackGolden 差分 indraVerticalBackBox：竖排页转正之后那页上的框映回原页。
//
// 期望值不是把源里那两行抄一遍：账里两枚框都由真 numpy 现量（同一枚印记像素块，
// 在 np.rot90(gray,1) 之前与之后各量一次外接），所以这一族量的是
// 「(x, y) -> (W - y, x) 这一式在像素索引下差不差一」。实测：四枚全不差（含贴边与单枚像素）。
func TestIndraVerticalBackGolden(t *testing.T) {
	n := 0
	for _, c := range indraPageBoundaryCases(t, "vertical_back") {
		if len(c.RotBox) != 4 || len(c.OrigBox) != 4 {
			t.Fatalf("%s：两枚框应当各 4 条边，账里是 %v 与 %v", c.Case, c.RotBox, c.OrigBox)
		}
		var box [4]float64
		for i := range c.RotBox {
			box[i] = float64(c.RotBox[i])
		}
		got := indraVerticalBackBox(box, c.W)
		for i := range got {
			if got[i] != float64(c.OrigBox[i]) {
				t.Errorf("%s：转正页框 %v 映回给 %v，真实现那页上的框是 %v（W=%d）",
					c.Case, c.RotBox, got, c.OrigBox, c.W)
				break
			}
		}
		n++
	}
	if n == 0 {
		t.Fatal("vertical_back 那一族一条都没跑")
	}
}
