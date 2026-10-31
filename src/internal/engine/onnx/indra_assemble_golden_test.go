//go:build cgo

// assemble 行输出路的差分判据：goldens/assemble_boundary.jsonl 的 17 笔由 scratch/indra/assemblegolden.py
// 起真 assemble（真 gutter_cuts/split_line/tidy_lines、真 geo、真 round）现跑现记，阅读顺序换成桩函数。
//
// 三条自证与本目录其它账同一套：
//  1. 每笔的 `out.geo_dtype` 必须是 float32 —— 那是桩收到的数组类型（Go 侧本来就是 float32，
//     这一枚钉的是**记账脚本**，哪天真 assemble 把它换宽了这里才该跟着改）；
//  2. 那一族的笔数由 indraAssembleFamilyCounts 钉死，账与账面必须同批改；
//  3. 桩必须真被问过一次（没见过就红）：装配段的顺序不是自己算的，是接缝给的。

package onnx

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// indraAssembleBoundaryRel 是装配边界账相对 golden 根目录的位置。
const indraAssembleBoundaryRel = "assemble_boundary.jsonl"

// indraAssembleFamilyCounts 是这一族的笔数（账面）。
var indraAssembleFamilyCounts = map[string]int{"assemble": 17}

// indraAssembleCase 是装配边界账里的一条：入参是行框、读法（文本/置信度/token）、页宽高与两枚开关，
// 出参是页面基向、桩收到的那份数组、收尾后的行与 note。
type indraAssembleCase struct {
	Layer string `json:"layer"`
	Case  string `json:"case"`
	// WH 是页宽高（源里 wh = (gray.shape[1], gray.shape[0])）。
	WH [2]int `json:"wh"`
	// Boxes 是检测器交回的行框 [[x0,y0,x1,y1],…]（float32 加宽后写进账）。
	Boxes json.RawMessage `json:"boxes"`
	// Rec 是读法清单 [{text,conf,toks}]，toks 形如 [[值, x],…]。
	Rec json.RawMessage `json:"rec"`
	// Vertical 是 `k == VERTICAL` 那一枚（源:749），HasLayout 是顺序模型回了布局头（源:819 的 layout is not None）。
	Vertical  bool `json:"vertical"`
	HasLayout bool `json:"has_layout"`

	Out json.RawMessage `json:"out"`
}

// indraAssembleBoundaryCases 读账并按族数自证（族名/空族/笔数不符都直接红）。
func indraAssembleBoundaryCases(t *testing.T, layer string) []indraAssembleCase {
	t.Helper()
	root := indraGoldenRoot(t)
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(indraAssembleBoundaryRel)))
	if err != nil {
		t.Fatalf("读装配边界账（先跑 scratch/indra/assemblegolden.py）: %v", err)
	}
	var out []indraAssembleCase
	for _, line := range indraSplitLines(b) {
		if len(line) == 0 {
			continue
		}
		var c indraAssembleCase
		if err := json.Unmarshal(line, &c); err != nil {
			t.Fatalf("解装配边界账一行: %v", err)
		}
		if _, known := indraAssembleFamilyCounts[c.Layer]; !known {
			t.Fatalf("账里冒出没有账面的族 %q —— 先补 indraAssembleFamilyCounts", c.Layer)
		}
		if c.Layer == layer {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		t.Fatalf("装配边界账里没有 layer=%q 的记录", layer)
	}
	if want := indraAssembleFamilyCounts[layer]; len(out) != want {
		t.Fatalf("%s 那一族账里 %d 笔，账面 %d 笔 —— 账与账面必须同批改", layer, len(out), want)
	}
	return out
}

// indraAssembleOut 是账里的出参：基向、桩收到的数组（形状=行数×4）与它的 dtype、页宽高、
// 收尾后的行 [[框],[文本],置信度] 与 note。
type indraAssembleOut struct {
	PageRTL  bool                `json:"page_rtl"`
	GeoDtype string              `json:"geo_dtype"`
	Geo      [][]float64         `json:"geo"`
	Lines    [][]json.RawMessage `json:"lines"`
	Note     string              `json:"note"`
}

// indraParseAssembleRec 解本账的读法清单：[{text,conf,toks}, …]。
// 行切分那本账的 tidy 族用的是三元组行（[文本,置信度,token]），两处形状不同，别复用那一支。
func indraParseAssembleRec(t *testing.T, caseName string, raw json.RawMessage) []indraReading {
	t.Helper()
	if len(raw) == 0 {
		return nil
	}
	var rows []struct {
		Text string          `json:"text"`
		Conf float64         `json:"conf"`
		Toks json.RawMessage `json:"toks"`
	}
	indraSplitWant(t, caseName, "assemble 的读法清单", raw, &rows)
	out := make([]indraReading, 0, len(rows))
	for _, r := range rows {
		out = append(out, indraReading{Text: r.Text, Conf: r.Conf,
			Toks: indraParseSplitToks(t, caseName, r.Toks)})
	}
	return out
}

// TestIndraAssembleGolden 差分真 assemble 的 17 笔。
func TestIndraAssembleGolden(t *testing.T) {
	base := indraTestMeta(t).Base
	for _, c := range indraAssembleBoundaryCases(t, "assemble") {
		boxes := indraParseBoxRows(t, c.Case, c.Boxes)
		rec := indraParseAssembleRec(t, c.Case, c.Rec)
		var want indraAssembleOut
		indraSplitWant(t, c.Case, "assemble 的出参", c.Out, &want)
		if want.GeoDtype != "float32" {
			t.Fatalf("%s：账里桩收到的 dtype 是 %q，应为 float32（记账脚本改坏了？）", c.Case, want.GeoDtype)
		}

		// 基向单独比一次：它是 geo 与 tidy 的分岔点，账里为它留了一枚字段。
		if got := indraPageRTL(rec); got != want.PageRTL {
			t.Fatalf("%s：Go 判 page_rtl=%v，账里 %v", c.Case, got, want.PageRTL)
		}

		// 桩：记下交给它的数组/文本/wh，回下标序（竖排支会把序换掉，所以下标序是「明显不同」的对照）。
		var sawGeo []float32
		var sawTexts []string
		var sawWH [2]int
		asked := false
		read := func(bs []float32, texts []string, wh [2]int) ([]int, bool) {
			asked = true
			sawGeo = append([]float32(nil), bs...)
			sawTexts = append([]string(nil), texts...)
			sawWH = wh
			order := make([]int, len(bs)/4)
			for i := range order {
				order[i] = i
			}
			return order, c.HasLayout
		}

		got, note := indraAssemble(base, c.WH, boxes, rec, c.Vertical, read)
		if !asked {
			t.Fatalf("%s：装配段没有问过阅读顺序", c.Case)
		}
		if sawWH != c.WH {
			t.Fatalf("%s：桩收到的页宽高是 %v，账里 %v", c.Case, sawWH, c.WH)
		}
		if note != want.Note {
			t.Fatalf("%s：note 是 %q，账里 %q", c.Case, note, want.Note)
		}

		// geo：账里是 float32 加宽成 float64 的精确值，窄回 float32 逐位比。
		wantGeo := make([]float32, 0, 4*len(want.Geo))
		for _, r := range want.Geo {
			if len(r) != 4 {
				t.Fatalf("%s：桩收到的行框不是四枚坐标：%v", c.Case, r)
			}
			for _, v := range r {
				wantGeo = append(wantGeo, float32(v))
			}
		}
		if len(sawGeo) != len(wantGeo) {
			t.Fatalf("%s：桩收到 %d 枚坐标，账里 %d 枚", c.Case, len(sawGeo), len(wantGeo))
		}
		for i := range sawGeo {
			if math.Float32bits(sawGeo[i]) != math.Float32bits(wantGeo[i]) {
				t.Fatalf("%s：第 %d 枚坐标桩收到 %v，账里 %v", c.Case, i+1, sawGeo[i], wantGeo[i])
			}
		}
		// texts 与行框一一对应（源:817 那句的同长）。
		if len(sawTexts) != len(want.Geo) {
			t.Fatalf("%s：桩收到 %d 段文本，账里 %d 行框", c.Case, len(sawTexts), len(want.Geo))
		}

		if len(got) != len(want.Lines) {
			t.Fatalf("%s：Go 交出 %d 行，账里 %d 行", c.Case, len(got), len(want.Lines))
		}
		for i, row := range want.Lines {
			if len(row) != 3 {
				t.Fatalf("%s：第 %d 行不是 [框, 文本, 置信度] 三枚：%s", c.Case, i+1, row)
			}
			var box []float64
			indraSplitWant(t, c.Case, "行的框", row[0], &box)
			if len(box) != 4 {
				t.Fatalf("%s：第 %d 行的框不是四枚坐标：%v", c.Case, i+1, box)
			}
			for k := 0; k < 4; k++ {
				if got[i].Box[k] != box[k] {
					t.Fatalf("%s：第 %d 行第 %d 枚坐标 Go 是 %v，账里 %v", c.Case, i+1, k+1, got[i].Box[k], box[k])
				}
			}
			var text string
			indraSplitWant(t, c.Case, "行的文本", row[1], &text)
			if got[i].Text != text {
				t.Fatalf("%s：第 %d 行文本 Go 是 %q，账里 %q", c.Case, i+1, got[i].Text, text)
			}
			var conf float64
			indraSplitWant(t, c.Case, "行的置信度", row[2], &conf)
			if got[i].Conf != conf {
				t.Fatalf("%s：第 %d 行置信度 Go 是 %v，账里 %v", c.Case, i+1, got[i].Conf, conf)
			}
		}
	}
}
