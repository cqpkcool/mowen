//go:build cgo

// 行切分与清理这一族的差分账：期望值全部来自 scratch/indra/goldens/split_boundary.jsonl
// （splitgolden.py 现调真实现 OrtOCR.gutter_cuts / OrtOCR.split_line / OrtOCR._decode /
// 模块级 tidy_lines 记的账），本文件一个期望值都没手写。
//
// 取的是**替身会话**：那四道算式只读 self.vocab 与 self._page_rtl，不碰 ONNX，
// 所以脚本里 `OrtOCR.__new__` 挂上出厂 meta.json 的真字表就能直接调本体（同 routegolden.py 的口径：
// 替身只补会话字段，不补判据）。这也是这一本能盖边界的原因——真页流水里凑不出「一枚记号离项目
// 恰好 2.5 行高」那种落点，替身可以。
//
// 六族分工：
//   - consts：五枚阈值 + 三枚码位集合 + 主字表那枚空格下标，Go 的常量与表漂移当场红；
//   - is_space：真 _is_space 的七笔（字符空格、字符非空格、下标空格、下标非空格、越界下标，
//     外加两笔**合成字表**的「同名 token 取哪一次」——出厂表只有一枚空格，这两笔是那条口径的唯一读者）；
//   - decode：真 _decode 的 12 笔（两支分派各半、空白折叠、谚文 NFC、页面基向那枚 `or None`）；
//   - gutter：真 gutter_cuts 的 14 笔（阈值与**恰等于阈值**那一笔、两半对齐窗与窗沿恰相等那一笔、
//     本行边排除、够几枚、一笔里两个切点、矮行钳高）；
//   - split：真 split_line 的 18 笔（两条形各自的边界、`at` 恰压在 prev 或 x 上的两笔、
//     空白不移动 prev、空白跟着前段、码位段自带的尾部空白只在 strip 才没掉那一笔、
//     切后的外扩与夹回、gap 取 SPLIT_GAP 与 CELL_GAP 之差、
//     RTL 页只翻文本不翻几何、空 token 清单）；
//   - tidy：真 tidy_lines 的 37 笔（引导符三条支、破折号豁免、记号并框的正负边界、
//     行重叠恰等于 0.5 倍较矮行高那一笔、最近那枚怎么挑与**平局取下标小的**、
//     并 token 的四态：字符/码位/字表没空格/被并方 token 清单空、被并方文本空或已被丢、
//     项目文本自带首尾空白、ENUMERATOR 那枚正则的七段形状）。
//
// 三条口径：
//  1. 数一律**逐位相等**比：切点与段框都是 float64，行框是 float32 精确加宽，两边同形状算就没必要留容差；
//  2. 每族的笔数由下面那张家族账面钉死，改账必须同批改这里、并改 scratch/indramut/run_all.py 里
//     这本账现量的那一行——两处不齐判据当场红；
//  3. 账里的 token 值是「字符串就是字符 token、数就是码位下标」，与源里那句 isinstance(toks[0][0], str)
//     同一枚分野；字符 token 的值可以是多枚码位的一串（_decode 那一支只管 concat，与长度无关），
//     所以判据不按长度挑剔，只按类型分派。

package onnx

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// indraSplitBoundaryRel 是切分边界账相对 golden 根目录的位置。
const indraSplitBoundaryRel = "split_boundary.jsonl"

// indraSplitFamilyCounts 是六族各自的笔数（账面）。
var indraSplitFamilyCounts = map[string]int{
	"consts": 1, "is_space": 7, "decode": 12, "gutter": 14, "split": 18, "tidy": 37,
}

// indraSplitCase 是边界账里的一条：layer 分六族，字段各用一半，形状不同的入出参留到各族自己解。
type indraSplitCase struct {
	Layer string `json:"layer"`
	Case  string `json:"case"`

	// is_space 族：账里记的是 token 的**值**（字符串=字符，数=码位下标）。
	Tok json.RawMessage `json:"tok"`
	// is_space 族的合成字表（只有「同名 token 取哪一次」那两笔带它）：非空时上下文吃这张表，
	// 不吃出厂 meta.json 的那一套——出厂表里 U+0020 只有一枚，第一次与最后一次逐字同形。
	Vocab []string `json:"vocab"`

	// decode/split/gutter 共用的页面基向（源里的 self._page_rtl）。
	PageRTL bool `json:"page_rtl"`

	// decode 与 split 族的入参 token 清单；gutter 族是「按行分组」的同形清单。
	Toks json.RawMessage `json:"toks"`
	// gutter 与 tidy 族的行框清单 [[x0,y0,x1,y1],…]。
	Boxes json.RawMessage `json:"boxes"`
	// split 族的单枚行框、间隙阈值与栏沟切点。
	Box json.RawMessage `json:"box"`
	Gap float64         `json:"gap"`
	At  json.RawMessage `json:"at"`
	// tidy 族的三枚入参。
	RTL   bool            `json:"rtl"`
	Space json.RawMessage `json:"space"`
	Rec   json.RawMessage `json:"rec"`

	Out json.RawMessage `json:"out"`
}

// indraSplitBoundaryCases 读账并按族数自证：族名没有账面、族内一笔都没有、
// 或笔数与账面不符都直接红（理由同 RTL 那本：账面落后于账是最常见的一类坏法）。
func indraSplitBoundaryCases(t *testing.T, layer string) []indraSplitCase {
	t.Helper()
	root := indraGoldenRoot(t)
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(indraSplitBoundaryRel)))
	if err != nil {
		t.Fatalf("读切分边界账（先跑 scratch/indra/splitgolden.py）: %v", err)
	}
	var out []indraSplitCase
	for _, line := range indraSplitLines(b) {
		if len(line) == 0 {
			continue
		}
		var c indraSplitCase
		if err := json.Unmarshal(line, &c); err != nil {
			t.Fatalf("解切分边界账一行: %v", err)
		}
		if _, known := indraSplitFamilyCounts[c.Layer]; !known {
			t.Fatalf("账里冒出没有账面的族 %q —— 先补 indraSplitFamilyCounts 与它的格子靶子", c.Layer)
		}
		if c.Layer == layer {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		t.Fatalf("切分边界账里没有 layer=%q 的记录", layer)
	}
	want := indraSplitFamilyCounts[layer]
	if len(out) != want {
		t.Fatalf("%s 那一族账里 %d 笔，账面 %d 笔 —— 账与账面必须同批改", layer, len(out), want)
	}
	return out
}

// indraSplitWant 解一层 JSON，失败就带着用例名红（不给「解不开就当空」的机会）。
func indraSplitWant(t *testing.T, caseName, what string, raw json.RawMessage, dst interface{}) {
	t.Helper()
	if len(raw) == 0 {
		t.Fatalf("%s：%s 账里没记", caseName, what)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		t.Fatalf("%s：%s 解不开（%s）: %v", caseName, what, raw, err)
	}
}

// indraParseSplitToken 解账里的一枚 token：值是字符串就是字符 token，是数就是码位下标。
// 两种 token 在源里就是「元组第一枚的类型」分的（pipeline.py:592），账里保持同一枚分野。
//
// 字符 token 的**长度不管**：_decode 那一支是把值逐个 concat 起来，账里的夹具可以把一整串 RTL
// 字母记成一枚 token（decode:char_rtl_* 那两笔就是这么记的）；源里 _is_space 对这种值判假，
// 与「是不是单字符」无关。
func indraParseSplitToken(t *testing.T, caseName string, pair json.RawMessage) indraToken {
	t.Helper()
	var elems []json.RawMessage
	indraSplitWant(t, caseName, "一枚 token", pair, &elems)
	if len(elems) != 2 {
		t.Fatalf("%s：token 不是 [值, x] 两枚：%s", caseName, pair)
	}
	var x float64
	indraSplitWant(t, caseName, "token 的 x", elems[1], &x)
	return indraSplitTokenValue(t, caseName, elems[0], x)
}

// indraSplitTokenValue 按 JSON 类型分派 token 的值（字符串=字符 token，数=码位下标）。
// is_space 族账里记的就是裸值（_is_space 吃的是值本身，不是 [值, x] 那一对），所以单独拆出来。
func indraSplitTokenValue(t *testing.T, caseName string, raw json.RawMessage, x float64) indraToken {
	t.Helper()
	var ch string
	if err := json.Unmarshal(raw, &ch); err == nil {
		return indraToken{Char: ch, IsChar: true, X: x}
	}
	var id int64
	indraSplitWant(t, caseName, "token 的下标", raw, &id)
	return indraToken{ID: id, X: x}
}

// indraParseSplitToks 解一串 token（空清单合法：低置信度那枚行框交回来的就是它）。
func indraParseSplitToks(t *testing.T, caseName string, raw json.RawMessage) []indraToken {
	t.Helper()
	if len(raw) == 0 {
		return nil
	}
	var pairs []json.RawMessage
	indraSplitWant(t, caseName, "token 清单", raw, &pairs)
	out := make([]indraToken, 0, len(pairs))
	for _, p := range pairs {
		out = append(out, indraParseSplitToken(t, caseName, p))
	}
	return out
}

// indraParseSplitLines 解「按行分组的 token 清单」（gutter 族那一枚 toks）。
func indraParseSplitLines(t *testing.T, caseName string, raw json.RawMessage) [][]indraToken {
	t.Helper()
	var lines []json.RawMessage
	indraSplitWant(t, caseName, "按行分组的 token", raw, &lines)
	out := make([][]indraToken, 0, len(lines))
	for _, l := range lines {
		out = append(out, indraParseSplitToks(t, caseName, l))
	}
	return out
}

// indraParseBoxRows 解 [[x0,y0,x1,y1],…] 并落成源里那枚 float32 数组（摊平、行主序）。
// 记账时 Python 把 float32 加宽成 float64 再写 JSON，所以这里窄回 float32 是无损的。
func indraParseBoxRows(t *testing.T, caseName string, raw json.RawMessage) []float32 {
	t.Helper()
	var rows [][]float64
	indraSplitWant(t, caseName, "行框清单", raw, &rows)
	out := make([]float32, 0, 4*len(rows))
	for _, r := range rows {
		if len(r) != 4 {
			t.Fatalf("%s：行框不是四枚坐标：%v", caseName, r)
		}
		for _, v := range r {
			out = append(out, float32(v))
		}
	}
	return out
}

// indraParseRow3 解 tidy 族那枚「[文本, 置信度, token 清单]」（源里就是 Line 的三元组）。
// split 族的段是「[框, 文本, token]」，字段序完全不同，由那一族自己逐枚解，别复用这里。
// 返回的 token 清单留 RawMessage，由调用点决定何时解（同一枚 token 解一次的开销不值得为它建中间结构）。
func indraParseRow3(t *testing.T, caseName, what string, raw json.RawMessage) (string, float64, json.RawMessage) {
	t.Helper()
	var elems []json.RawMessage
	indraSplitWant(t, caseName, what, raw, &elems)
	if len(elems) != 3 {
		t.Fatalf("%s：%s 不是 [文本, 置信度, token] 三枚：%s", caseName, what, raw)
	}
	var text string
	indraSplitWant(t, caseName, what+" 的文本", elems[0], &text)
	var conf float64
	indraSplitWant(t, caseName, what+" 的置信度", elems[1], &conf)
	return text, conf, elems[2]
}

// indraParseRecRows 解 tidy 族的读法清单（入参与出参同形）。
func indraParseRecRows(t *testing.T, caseName, what string, raw json.RawMessage) []indraReading {
	t.Helper()
	var rows []json.RawMessage
	indraSplitWant(t, caseName, what, raw, &rows)
	out := make([]indraReading, 0, len(rows))
	for _, r := range rows {
		text, conf, toks := indraParseRow3(t, caseName, what, r)
		out = append(out, indraReading{Text: text, Conf: conf,
			Toks: indraParseSplitToks(t, caseName, toks)})
	}
	return out
}

// indraCheckTokens 逐枚比 token 清单（值按类型比、x 逐位比）。
func indraCheckTokens(t *testing.T, caseName, what string, got, want []indraToken) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s：%s Go 给出 %d 枚，账里 %d 枚", caseName, what, len(got), len(want))
	}
	for i := range got {
		if got[i].IsChar != want[i].IsChar || got[i].Char != want[i].Char ||
			got[i].ID != want[i].ID || got[i].X != want[i].X {
			t.Fatalf("%s：%s 第 %d 枚 Go 是 %+v，账里是 %+v", caseName, what, i+1, got[i], want[i])
		}
	}
}

// TestIndraSplitConstsGolden 差分五枚阈值、三枚码位集合与主字表那枚空格下标。
//
// 空格下标那一枚比两样：账里记的是**产出 golden 那套字表**的取值，Go 侧现读出厂 meta.json，
// 两边都要在、且相等。字表换了（模型目录不是产出基准那一份）这一笔就该红，别改成「各读各的就放过」。
func TestIndraSplitConstsGolden(t *testing.T) {
	base := indraTestMeta(t).Base
	c := indraSplitBoundaryCases(t, "consts")[0]
	var got struct {
		SplitGap    float64  `json:"SPLIT_GAP"`
		CellGap     float64  `json:"CELL_GAP"`
		GutterGap   float64  `json:"GUTTER_GAP"`
		GutterEdges int      `json:"GUTTER_EDGES"`
		MarkerGap   float64  `json:"MARKER_GAP"`
		SpaceID     *int64   `json:"space_id"`
		SpaceOccurs int      `json:"space_occurrences"`
		Leader      []string `json:"LEADER"`
		Dashes      []string `json:"DASHES"`
		Bullets     []string `json:"BULLETS"`
	}
	indraSplitWant(t, c.Case, "consts 那一笔", c.Out, &got)
	for _, p := range []struct {
		name     string
		want, at float64
	}{
		{"SPLIT_GAP", got.SplitGap, indraSplitGap},
		{"CELL_GAP", got.CellGap, indraCellGap},
		{"GUTTER_GAP", got.GutterGap, indraGutterGap},
		{"MARKER_GAP", got.MarkerGap, indraMarkerGap},
	} {
		if p.at != p.want {
			t.Fatalf("%s：Go 是 %v，账里是 %v", p.name, p.at, p.want)
		}
	}
	if indraGutterEdges != got.GutterEdges {
		t.Fatalf("GUTTER_EDGES：Go 是 %d，账里是 %d", indraGutterEdges, got.GutterEdges)
	}
	for _, p := range []struct {
		name string
		want []string
		at   []rune
	}{
		{"LEADER_CHARS", got.Leader, indraRuneSetSorted(indraLeaderChars)},
		{"DASHES", got.Dashes, indraRuneSetSorted(indraDashChars)},
		{"BULLETS", got.Bullets, indraRuneSetSorted(indraTidyBulletChars)},
	} {
		if len(p.at) != len(p.want) {
			t.Fatalf("%s：Go 有 %d 枚，账里有 %d 枚", p.name, len(p.at), len(p.want))
		}
		for i, s := range p.want {
			r := []rune(s)
			if len(r) != 1 {
				t.Fatalf("%s 的第 %d 枚不是单码位：%q", p.name, i+1, s)
			}
			if r[0] != p.at[i] {
				t.Fatalf("%s：第 %d 枚 Go 是 %q（U+%X），账里是 %q（U+%X）",
					p.name, i+1, p.at[i], p.at[i], r[0], r[0])
			}
		}
	}
	// 「同名 token 取哪一次」这条口径的**取值域自证**：出厂表里 U+0020 只有一枚时，
	// 「第一次赢」与「最后一次赢」在真表上逐字同形，那条闸就只能由带合成表的那两笔当读者。
	// 合成两笔没了（族名查不到）而枚数仍是 1，这一笔当场红——免得下一个人把 indraVocabSpaceID 改成
	// 找到就 break，账上还全绿。
	occurs := 0
	for _, ch := range base.chars {
		if ch == " " {
			occurs++
		}
	}
	if occurs != got.SpaceOccurs {
		t.Fatalf("主字表里空格 token 的枚数：Go 数出 %d，账里 %d", occurs, got.SpaceOccurs)
	}
	if got.SpaceOccurs <= 1 {
		have := map[string]bool{}
		for _, c := range indraSplitBoundaryCases(t, "is_space") {
			have[c.Case] = true
		}
		for _, nm := range []string{"id_space_first_write", "id_space_last_write"} {
			if !have[nm] {
				t.Fatalf("出厂主字表只有 %d 枚空格，账里却没有合成表那一笔 %q —— 「最后一次赢」这条口径就没读者了",
					got.SpaceOccurs, nm)
			}
		}
	}
	id, ok := indraVocabSpaceID(base)
	if got.SpaceID == nil {
		if ok {
			t.Fatalf("账里主字表没有空格 token，Go 从出厂 meta.json 却读出 %d", id)
		}
		return
	}
	if !ok {
		t.Fatal("账里主字表有空格 token，Go 从出厂 meta.json 却读不出来")
	}
	if *got.SpaceID != id {
		t.Fatalf("空格下标：Go 读出 %d，账里 %d（源:586 读的就是这一枚）", id, *got.SpaceID)
	}
}

// TestIndraSplitIsSpaceGolden 差分真 _is_space 的七笔：五笔走出厂主字表，
// 两笔走账里带的那张合成表（「同名 token 取最后一次」这条口径在出厂表上量不到，见 consts 那笔的 occurrences）。
func TestIndraSplitIsSpaceGolden(t *testing.T) {
	base := indraTestMeta(t).Base
	for _, c := range indraSplitBoundaryCases(t, "is_space") {
		v := base
		if len(c.Vocab) > 0 {
			v = indraNewVocab(c.Vocab)
		}
		var want bool
		indraSplitWant(t, c.Case, "is_space 的出参", c.Out, &want)
		got := newIndraReadCtx(v, false).indraIsSpace(indraSplitTokenValue(t, c.Case, c.Tok, 0))
		if got != want {
			t.Fatalf("%s：Go 判 %v，账里判 %v", c.Case, got, want)
		}
	}
}

// TestIndraSplitDecodeGolden 差分真 _decode 的 12 笔（两支分派各半，页面基向两态各走）。
func TestIndraSplitDecodeGolden(t *testing.T) {
	base := indraTestMeta(t).Base
	for _, c := range indraSplitBoundaryCases(t, "decode") {
		var want string
		indraSplitWant(t, c.Case, "decode 的出参", c.Out, &want)
		got := newIndraReadCtx(base, c.PageRTL).indraDecode(indraParseSplitToks(t, c.Case, c.Toks))
		if got != want {
			t.Fatalf("%s：Go 读回 %q，账里 %q（page_rtl=%v）", c.Case, got, want, c.PageRTL)
		}
	}
}

// TestIndraGutterCutsGolden 差分真 gutter_cuts 的 14 笔：切点逐位比，且**每行的清单长度**也要比
// （源里的形状是「一行一串切点」，少给一行就会让下游 zip 错位）。
func TestIndraGutterCutsGolden(t *testing.T) {
	base := indraTestMeta(t).Base
	for _, c := range indraSplitBoundaryCases(t, "gutter") {
		boxes := indraParseBoxRows(t, c.Case, c.Boxes)
		lines := indraParseSplitLines(t, c.Case, c.Toks)
		if len(boxes)/4 != len(lines) {
			t.Fatalf("%s：账里行框与 token 行不成对（%d 框 / %d 行）", c.Case, len(boxes)/4, len(lines))
		}
		var want [][]float64
		indraSplitWant(t, c.Case, "gutter 的出参", c.Out, &want)
		got := newIndraReadCtx(base, c.PageRTL).indraGutterCuts(boxes, lines)
		if len(got) != len(want) {
			t.Fatalf("%s：Go 给出 %d 行切点，账里 %d 行", c.Case, len(got), len(want))
		}
		for i := range got {
			if len(got[i]) != len(want[i]) {
				t.Fatalf("%s：第 %d 行 Go 有 %d 枚切点，账里 %d 枚", c.Case, i+1, len(got[i]), len(want[i]))
			}
			for k := range got[i] {
				if got[i][k] != want[i][k] {
					t.Fatalf("%s：第 %d 行第 %d 枚切点 Go 是 %v，账里 %v", c.Case, i+1, k+1, got[i][k], want[i][k])
				}
			}
		}
	}
}

// TestIndraSplitLineGolden 差分真 split_line 的 18 笔：框、文本、token 清单三样都比。
//
// 文本与 token 都比是刻意的：只比文本会放过「切错了段又靠 _decode 的空白折叠抹平」那种改动；
// 只比框会放过「切对了但把空白 token 丢了」那种改动。
// rtl_page_forced_flip 与 ltr_page_same_geometry 两笔用同一枚行框，Go 侧还要现证**框逐枚相同**
// （几何不吃页面基向，只有文本吃）。
func TestIndraSplitLineGolden(t *testing.T) {
	base := indraTestMeta(t).Base
	byCase := map[string][]indraSegment{}
	for _, c := range indraSplitBoundaryCases(t, "split") {
		var rawBox []float64
		indraSplitWant(t, c.Case, "split 的行框", c.Box, &rawBox)
		if len(rawBox) != 4 {
			t.Fatalf("%s：行框不是四枚坐标：%v", c.Case, rawBox)
		}
		var box [4]float32
		for i, v := range rawBox {
			box[i] = float32(v)
		}
		var at []float64
		if len(c.At) > 0 && string(c.At) != "null" {
			indraSplitWant(t, c.Case, "split 的栏沟切点", c.At, &at)
		}
		var wantRows []json.RawMessage
		indraSplitWant(t, c.Case, "split 的出参", c.Out, &wantRows)
		got := newIndraReadCtx(base, c.PageRTL).indraSplitLine(
			box, indraParseSplitToks(t, c.Case, c.Toks), c.Gap, at)
		if len(got) != len(wantRows) {
			t.Fatalf("%s：Go 切出 %d 段，账里 %d 段", c.Case, len(got), len(wantRows))
		}
		for i, r := range wantRows {
			var elems []json.RawMessage
			indraSplitWant(t, c.Case, "split 的一段", r, &elems)
			if len(elems) != 3 {
				t.Fatalf("%s：第 %d 段不是 [框, 文本, token] 三枚：%s", c.Case, i+1, r)
			}
			var rawB []float64
			indraSplitWant(t, c.Case, "段框", elems[0], &rawB)
			var wantBox [4]float64
			copy(wantBox[:], rawB)
			if got[i].Box != wantBox {
				t.Fatalf("%s：第 %d 段框 Go 是 %v，账里 %v", c.Case, i+1, got[i].Box, wantBox)
			}
			text, toksRaw := "", elems[2]
			indraSplitWant(t, c.Case, "split 的段文本", elems[1], &text)
			if got[i].Text != text {
				t.Fatalf("%s：第 %d 段文本 Go 是 %q，账里 %q", c.Case, i+1, got[i].Text, text)
			}
			indraCheckTokens(t, c.Case, "段内 token", got[i].Toks,
				indraParseSplitToks(t, c.Case, toksRaw))
		}
		byCase[c.Case] = got
	}
	// 那一对同框两向的账：几何必须逐枚相同，文本必须**不同**（不然这一对就没量到东西）。
	a, okA := byCase["rtl_page_forced_flip"]
	b, okB := byCase["ltr_page_same_geometry"]
	if !okA || !okB {
		t.Fatal("账里没有配对的那两笔（rtl_page_forced_flip / ltr_page_same_geometry）")
	}
	if len(a) != len(b) {
		t.Fatalf("同框两向切出的段数不同：%d vs %d", len(a), len(b))
	}
	sameGeometry, differText := true, false
	for i := range a {
		if a[i].Box != b[i].Box || len(a[i].Toks) != len(b[i].Toks) {
			sameGeometry = false
		}
		if a[i].Text != b[i].Text {
			differText = true
		}
	}
	if !sameGeometry {
		t.Fatal("同一枚行框在 page_rtl 两枚取值下切出的几何不同 —— 镜像应在 assemble 的 geo()，不该在切分里")
	}
	if !differText {
		t.Fatal("同一枚行框在 page_rtl 两枚取值下文本一模一样 —— 这一对钉不住 _page_rtl 那枚强制基向的闸")
	}
}

// TestIndraTidyLinesGolden 差分真 tidy_lines 的 37 笔：留下的行框、文本、置信度、token 清单四样都比。
func TestIndraTidyLinesGolden(t *testing.T) {
	for _, c := range indraSplitBoundaryCases(t, "tidy") {
		boxes := indraParseBoxRows(t, c.Case, c.Boxes)
		rec := indraParseRecRows(t, c.Case, "tidy 的读法清单", c.Rec)
		var space *int64
		if len(c.Space) > 0 && string(c.Space) != "null" {
			var id int64
			indraSplitWant(t, c.Case, "tidy 的 space", c.Space, &id)
			space = &id
		}
		var out struct {
			Boxes json.RawMessage `json:"boxes"`
			Rec   json.RawMessage `json:"rec"`
		}
		indraSplitWant(t, c.Case, "tidy 的出参", c.Out, &out)
		wantBoxes := indraParseBoxRows(t, c.Case, out.Boxes)
		wantRec := indraParseRecRows(t, c.Case, "tidy 的出参读法", out.Rec)

		spaceID := int64(-1)
		if space != nil {
			spaceID = *space
		}
		gotBoxes, gotRec := indraTidyLines(boxes, rec, c.RTL, spaceID, space != nil)
		if len(gotBoxes) != len(wantBoxes) {
			t.Fatalf("%s：Go 留下 %d 枚坐标，账里 %d 枚", c.Case, len(gotBoxes), len(wantBoxes))
		}
		for i := range gotBoxes {
			if math.Float32bits(gotBoxes[i]) != math.Float32bits(wantBoxes[i]) {
				t.Fatalf("%s：第 %d 枚坐标 Go 是 %v，账里 %v", c.Case, i+1, gotBoxes[i], wantBoxes[i])
			}
		}
		if len(gotRec) != len(wantRec) {
			t.Fatalf("%s：Go 留下 %d 行，账里 %d 行", c.Case, len(gotRec), len(wantRec))
		}
		for i, w := range wantRec {
			if gotRec[i].Text != w.Text {
				t.Fatalf("%s：第 %d 行文本 Go 是 %q，账里 %q", c.Case, i+1, gotRec[i].Text, w.Text)
			}
			if gotRec[i].Conf != w.Conf {
				t.Fatalf("%s：第 %d 行置信度 Go 是 %v，账里 %v", c.Case, i+1, gotRec[i].Conf, w.Conf)
			}
			indraCheckTokens(t, c.Case, "行内 token", gotRec[i].Toks, w.Toks)
		}
	}
}
