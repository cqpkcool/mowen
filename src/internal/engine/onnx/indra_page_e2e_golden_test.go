//go:build cgo

// Indra 整页入口的差分判据：14 页真图跑一次 indraSessions.readPage（__call__ + _read 整条链），
// 逐页对 scratch/indra/goldens/<页>/page.json —— 行清单（文本、框四位、置信度四位）与
// rotation / skew / vertical 三枚页级字段。
//
// 这一本与本文件另两本（强行竖排那本、tilt60 那本）是**开真会话**的判据（onnxruntime.dll +
// .mowen/models/indra/ 九枚文件）；模型或基准不在盘上就 Skip，台账 preflight 要求每把闸门都打
// `--- PASS:`，所以 Skip 不会变成假绿。
//
// 期望值只来自真实现：page.json 由 scratch/indra/golden.py 套壳 indra_ocr==1.1.2 的
// OrtOCR.__call__ 现跑现记（turn=True）。框与置信度在源里已经过 round(1)/round(4)，
// 两边都是「十进制串 → 最近的 double」，所以这里逐位比，不留容差。
//
// page.json 里的 blocks 与 markdown 不在本移植的出口（见 indra_assemble.go 头部），不比。

package onnx

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// indraPageGolden 是 page.json 里本判据读的那几项（blocks 与 image/source 不读）。
type indraPageGolden struct {
	Height   int     `json:"height"`
	Width    int     `json:"width"`
	Rotation int     `json:"rotation"`
	Skew     float64 `json:"skew"`
	Vertical bool    `json:"vertical"`
	Lines    []struct {
		Box  [4]float64 `json:"box"`
		Text string     `json:"text"`
		Conf float64    `json:"conf"`
	} `json:"lines"`
}

// TestIndraPageE2EGolden 跑整页入口对 14 页 page.json。
//
// 覆盖到的支：preview 缩小与「原样返回」（tiny/blank 那两页长边不足 1600）、斜角搜索的真页落点、
// orient 的四档（0/90/180/270，没有任何一页是竖排——那条支由 assemble 的边界账钉）、
// det 的自适应重检（micro/tiny 那几页）、分派与逐批解码、装配段的切段与阅读顺序。
func TestIndraPageE2EGolden(t *testing.T) {
	root := indraGoldenRoot(t)
	dir, err := indraModelsDir()
	if err != nil {
		t.Skipf("Indra 模型不在盘上（%v）：这一本要真会话，先按 README 放好 .mowen/models/indra/", err)
	}
	s, err := openIndraSessions(dir, 4)
	if err != nil {
		t.Fatalf("开 Indra 会话失败: %v", err)
	}
	defer s.Close()

	pages := indraGoldenPages(t, root)
	total, nonBlank := 0, 0
	for _, page := range pages {
		shape, gray := indraNpyU8(t, filepath.Join(root, page, "gray.npy"))
		if len(shape) != 2 {
			t.Fatalf("%s：gray.npy 是 %v，该是二维灰度图", page, shape)
		}
		gh, gw := shape[0], shape[1]
		raw, err := os.ReadFile(filepath.Join(root, page, "page.json"))
		if err != nil {
			t.Fatalf("%s：读 page.json 失败: %v", page, err)
		}
		var want indraPageGolden
		if err := json.Unmarshal(raw, &want); err != nil {
			t.Fatalf("%s：page.json 解不开: %v", page, err)
		}
		if want.Width != gw || want.Height != gh {
			t.Fatalf("%s：page.json 记的是 %dx%d，gray.npy 是 %dx%d", page, want.Width, want.Height, gw, gh)
		}

		got, err := s.readPage(gray, gw, gh, true)
		if err != nil {
			t.Fatalf("%s：整页读法失败: %v", page, err)
		}
		indraPageSame(t, page, got, want)
		total += len(want.Lines)
		if len(want.Lines) > 0 {
			nonBlank++
		}
	}
	// 14 页里有一页是空白（0 行），其余都该有行；一条都没有说明这条链根本没跑起来。
	if total == 0 || nonBlank == 0 {
		t.Fatalf("%d 页合计 %d 行、非空页 %d —— 整页入口空转", len(pages), total, nonBlank)
	}
	t.Logf("整页入口对齐：%d 页 / %d 行（非空页 %d）", len(pages), total, nonBlank)
}

// indraPageSame 把一页的整页结果逐字段对账：三枚页级字段 + 行数 + 每行的文本/置信度/框。
// 两本判据（__call__ 那本与强行竖排那本）共用这一段，免得「哪本宽一点」这种漂移。
func indraPageSame(t *testing.T, page string, got indraPage, want indraPageGolden) {
	t.Helper()
	if got.Rotation != want.Rotation {
		t.Errorf("%s：rotation 是 %d，真实现 %d", page, got.Rotation, want.Rotation)
	}
	if got.Skew != want.Skew {
		t.Errorf("%s：skew 是 %.17g，真实现 %.17g", page, got.Skew, want.Skew)
	}
	if got.Vertical != want.Vertical {
		t.Errorf("%s：vertical 是 %v，真实现 %v", page, got.Vertical, want.Vertical)
	}
	if len(got.Lines) != len(want.Lines) {
		t.Fatalf("%s：行数 %d，真实现 %d", page, len(got.Lines), len(want.Lines))
	}
	for i, w := range want.Lines {
		g := got.Lines[i]
		if g.Text != w.Text {
			t.Errorf("%s 第 %d 行：文本 %q，真实现 %q", page, i+1, g.Text, w.Text)
		}
		if g.Conf != w.Conf {
			t.Errorf("%s 第 %d 行：置信度 %.17g，真实现 %.17g", page, i+1, g.Conf, w.Conf)
		}
		if g.Box != w.Box {
			t.Errorf("%s 第 %d 行：框 %v，真实现 %v", page, i+1, g.Box, w.Box)
		}
	}
}

// TestIndraPageVerticalGolden 钉竖排（k=indraVertical）那一支：14 页夹具里没有竖排页，
// orient.onnx 对合成竖排页最高只到 0.72（< ORIENT_MIN=0.95，见 scratch/indra/verticalgolden.py 头部），
// 所以这里绕开 __call__，直接按真实现的 _read(gray, VERTICAL, 0.0, preview(gray)) 的记账对拍。
//
// 这条支真正承重的三处：_turn 的 rot90 一圈 + 在转过的缩略图上重测角、recognize 的「整页只交 cjk」、
// 以及 _read 收尾那两条**只有竖排才走**的规则（rotation 记 0、框按 (x,y)->(W-y,x) 回映）。
func TestIndraPageVerticalGolden(t *testing.T) {
	root := indraGoldenRoot(t)
	dir, err := indraModelsDir()
	if err != nil {
		t.Skipf("Indra 模型不在盘上（%v）：这一本要真会话，先按 README 放好 .mowen/models/indra/", err)
	}
	s, err := openIndraSessions(dir, 4)
	if err != nil {
		t.Fatalf("开 Indra 会话失败: %v", err)
	}
	defer s.Close()

	raw, err := os.ReadFile(filepath.Join(root, "page_vertical.json"))
	if err != nil {
		t.Fatalf("读 page_vertical.json 失败: %v", err)
	}
	total := 0
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var want struct {
			indraPageGolden
			Case string `json:"case"`
			K    int    `json:"k"`
		}
		if err := json.Unmarshal([]byte(line), &want); err != nil {
			t.Fatalf("page_vertical.json 解不开: %v", err)
		}
		if want.K != indraVertical {
			t.Fatalf("%s：账里的 k 是 %d，不是竖排那一档 %d", want.Case, want.K, indraVertical)
		}
		shape, gray := indraNpyU8(t, filepath.Join(root, want.Case, "gray.npy"))
		gh, gw := shape[0], shape[1]
		if want.Width != gw || want.Height != gh {
			t.Fatalf("%s：账里记的是 %dx%d，gray.npy 是 %dx%d", want.Case, want.Width, want.Height, gw, gh)
		}
		// 源:_read 的 small 就是 __call__ 那一步的 preview；_turn 在 k=VERTICAL 时拿它转 1/4 圈重测角。
		small, pw, ph := indraPreview(gray, gw, gh, indraPreviewSide)
		got, err := s.readTurned(gray, gw, gh, want.K, 0, small, pw, ph)
		if err != nil {
			t.Fatalf("%s：竖排整页读法失败: %v", want.Case, err)
		}
		if !got.Vertical {
			t.Fatalf("%s：竖排那一支没落成 vertical（这条判据会变成空转）", want.Case)
		}
		indraPageSame(t, want.Case, got, want.indraPageGolden)
		total += len(want.Lines)
	}
	if total == 0 {
		t.Fatalf("page_vertical.json 里一行都没有 —— 这条判据空转")
	}
	t.Logf("竖排入口对齐：%d 例 / %d 行", len(strings.Split(strings.TrimSpace(string(raw)), "\n")), total)
}

// TestIndraPageTilt60Golden 钉「先按行角转正、再读 orient」那三行（源:721-726 与 :660-674）。
//
// 为什么单开一本：14 页夹具里唯一够得到 DESKEW_MIN 的是 tilt5，而它转不转正对 orient 的读数
// 没有后果（实测两种输入的最大类概率差 5.31e-06、argmax 与 k 都是 0）⇒ 那三行在整页那本上
// 一枚读者都没有。tilt60 是搜索范围**之外**的一档：estimate_skew 只搜到 ±45，落点 +30，
// 于是转正后的缩略图是 -30 度、orient 读 1，而未转正读 0——k 与整页结果都跟着变。
//
// 期望值由 scratch/indra/tilt60golden.py 调真 OrtOCR.__call__(turn=True) 现跑现记；
// gray.npy 在 goldens/tilt60/ 这一格，**不在 manifest.json 里**（其余各本按 14 页数账）。
func TestIndraPageTilt60Golden(t *testing.T) {
	root := indraGoldenRoot(t)
	dir, err := indraModelsDir()
	if err != nil {
		t.Skipf("Indra 模型不在盘上（%v）：这一本要真会话，先按 README 放好 .mowen/models/indra/", err)
	}
	s, err := openIndraSessions(dir, 4)
	if err != nil {
		t.Fatalf("开 Indra 会话失败: %v", err)
	}
	defer s.Close()

	raw, err := os.ReadFile(filepath.Join(root, "page_tilt60.jsonl"))
	if err != nil {
		t.Fatalf("读 page_tilt60.jsonl 失败: %v", err)
	}
	var want struct {
		indraPageGolden
		Case string `json:"case"`
	}
	line := strings.TrimSpace(string(raw))
	if err := json.Unmarshal([]byte(line), &want); err != nil {
		t.Fatalf("page_tilt60.jsonl 解不开: %v", err)
	}
	if want.Rotation == 0 {
		t.Fatalf("%s：账里 rotation 是 0 —— 这一页该是「转正之后 orient 才读得出 90 度」那一档，"+
			"期望成 0 说明记账或夹具退化了", want.Case)
	}
	shape, gray := indraNpyU8(t, filepath.Join(root, "tilt60", "gray.npy"))
	gh, gw := shape[0], shape[1]
	if want.Width != gw || want.Height != gh {
		t.Fatalf("%s：账里记的是 %dx%d，gray.npy 是 %dx%d", want.Case, want.Width, want.Height, gw, gh)
	}
	got, err := s.readPage(gray, gw, gh, true)
	if err != nil {
		t.Fatalf("%s：整页读法失败: %v", want.Case, err)
	}
	indraPageSame(t, want.Case, got, want.indraPageGolden)
	t.Logf("tilt60 入口对齐：%d 行，rotation=%d skew=%g", len(got.Lines), got.Rotation, got.Skew)
}
