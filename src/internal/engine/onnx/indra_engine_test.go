//go:build cgo

// Indra 会话层的胶水判据：det 的自适应复检判据、÷scale 与夹页、会话表与字表的取值域，
// 以及模型目录/目录内容不对时的显式错误。
//
// 这一本**不开真会话**（不需要 onnxruntime.dll 与模型文件），只钉 indra_engine.go 里
// 能脱离前向跑的那些算式。真会话那层（Open/Run/Close）由整页 golden 钉（任务 #16）。
//
// 期望值不是 Go 侧自证：float32 除法那两枚小数由 numpy 量出
// （np.float32(100.1)/np.float32(3) 与 np.float32(33.3)/np.float32(3)），
// 正是源里 `boxes[:, :4] /= s` 在 float32 数组上走的那一步。

package onnx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	ort "github.com/yalue/onnxruntime_go"
)

// indraBoxesWithHeight 造 n 枚高为 h 的行框（x 区间随便给 10，判据只读 y 的差）。
func indraBoxesWithHeight(n int, h float64) []indraDetBox {
	boxes := make([]indraDetBox, n)
	for i := range boxes {
		boxes[i] = indraDetBox{0, 0, 10, h, 1}
	}
	return boxes
}

// TestIndraEngineGlue 是会话层胶水那一族的单一入口（台账里一格一个变异，判据都跑这一本）。
func TestIndraEngineGlue(t *testing.T) {
	t.Run("median", func(t *testing.T) {
		cases := []struct {
			name  string
			boxes []indraDetBox
			want  float32
		}{
			{"odd", []indraDetBox{{0, 0, 1, 4, 0}, {0, 10, 1, 20, 0}, {0, 0, 1, 7, 0}}, 7},
			{"even_mean", []indraDetBox{{0, 0, 1, 4, 0}, {0, 0, 1, 6, 0}}, 5},
			{"even_half", []indraDetBox{{0, 0, 1, 4, 0}, {0, 0, 1, 7, 0}}, 5.5},
			// 差在 float32 上算：0.3-0.1 的差是 0.20000001788139343，不是 double 的 0.19999999999999998。
			{"float32_diff", []indraDetBox{{0, 0.1, 1, 0.3, 0}}, 0.20000001788139343},
		}
		for _, c := range cases {
			if got := indraMedianBoxHeight(c.boxes); got != c.want {
				t.Errorf("%s：中位行高 Go %v，numpy 口径是 %v", c.name, got, c.want)
			}
		}
	})

	t.Run("adaptive", func(t *testing.T) {
		cases := []struct {
			name     string
			n        int
			h        float64
			longSide int
			want     int
		}{
			{"fewer_than_8", 7, 5, 1024, 0},
			{"median_exactly_9", 8, 9, 1024, 0},
			{"exactly_8", 8, 8, 1024, 1536},
			// 中位行高 0.5 谷底：分母取 max(med,1) 则 64×12/1=768，直接取 med 则 1536。
			{"denominator_floor", 8, 0.5, 64, 768},
			// 现长边 1024、中位 0.5：不封顶是 24576，封顶 2048。
			{"cap_2048", 8, 0.5, 1024, 2048},
			// 1024×12/7=1755.43 → 截断 1755 → 向下取 32 的倍数 1728（截断后不取整是 1755、向上取整是 1760）。
			{"floor_to_32", 8, 7, 1024, 1728},
			// 封顶后恰等于现长边：源里是严格大于才复检（`ls > longSide`）。
			{"cap_equals_current", 9, 0.5, 2048, 0},
		}
		for _, c := range cases {
			if got := indraAdaptiveLongSide(indraBoxesWithHeight(c.n, c.h), c.longSide); got != c.want {
				t.Errorf("%s：复检长边 Go %d，源口径是 %d", c.name, got, c.want)
			}
		}
	})

	t.Run("boxes_to_page", func(t *testing.T) {
		boxes := []indraDetBox{
			{100.1, 33.3, 180, 180, 0.9},
			{-5, -2, 120, 60, 0.8},
			// 四枚都落在 (页高, 页宽] 之间：左右沿该夹到宽 100、上下沿该夹到高 50。
			{300, 300, 300, 300, 0.7},
		}
		indraBoxesToPage(boxes, 3, 100, 50)
		want := [][4]float64{
			// 前两枚是 numpy 的 float32 除法（100.1/3、33.3/3）；右/下沿 60 超出行高 50 被夹。
			{33.36666488647461, 11.09999942779541, 60, 50},
			{0, 0, 40, 20},
			{100, 50, 100, 50},
		}
		confs := []float64{0.9, 0.8, 0.7}
		for i, w := range want {
			for k := 0; k < 4; k++ {
				if boxes[i][k] != w[k] {
					t.Errorf("第 %d 枚第 %d 列 Go %.17g，源口径是 %.17g", i+1, k+1, boxes[i][k], w[k])
				}
			}
			if boxes[i][4] != confs[i] {
				t.Errorf("第 %d 枚的置信度被改了: %v", i+1, boxes[i][4])
			}
		}
	})

	t.Run("recognizers", func(t *testing.T) {
		s := &indraSessions{
			meta: indraMeta{Groups: []indraGroupVocab{{Name: "cjk"}, {Name: "rtl"}, {Name: "world"}}},
			groups: map[string]*ort.DynamicAdvancedSession{
				"rtl": new(ort.DynamicAdvancedSession),
			},
		}
		r := s.recognizers()
		if !indraSameStrs(r.GroupNames, []string{"rtl"}) {
			t.Errorf("组名该按 meta 键序只收开盘上的那一组，Go 给的是 %v", r.GroupNames)
		}
		if len(r.HasGroup) != 1 || !r.HasGroup["rtl"] || r.HasGroup["cjk"] {
			t.Errorf("HasGroup 该只有 rtl，Go 给的是 %v", r.HasGroup)
		}
		if r.Script {
			t.Error("script 会话没开，Script 却是真")
		}
		s.script = new(ort.DynamicAdvancedSession)
		if !s.recognizers().Script {
			t.Error("script 会话开了，Script 却是假")
		}
	})

	t.Run("vocab_for_label", func(t *testing.T) {
		m := indraMeta{
			Base:   indraVocab{chars: []string{"a"}},
			Groups: []indraGroupVocab{{Name: "cjk", Vocab: indraVocab{chars: []string{"b"}}}},
		}
		if v, ok := vocabForLabel(m, indraRecBaseLabel); !ok || v.chars[0] != "a" {
			t.Errorf("基识别器该拿 meta.Base，Go 给的是 %v/%v", v.chars, ok)
		}
		if v, ok := vocabForLabel(m, "rec_cjk"); !ok || v.chars[0] != "b" {
			t.Errorf("rec_cjk 该拿 vocab_cjk，Go 给的是 %v/%v", v.chars, ok)
		}
		if _, ok := vocabForLabel(m, "rec_world"); ok {
			t.Error("meta 里没有 vocab_world，vocabForLabel 却说有")
		}
	})

	t.Run("models_dir", func(t *testing.T) {
		root := t.TempDir()
		sub := filepath.Join(root, "indra")
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatalf("建临时的 indra 目录: %v", err)
		}
		t.Setenv("NUPHUS_MODELS_DIR", root)
		got, err := indraModelsDir()
		if err != nil {
			t.Fatalf("模型根在盘上却报错: %v", err)
		}
		if got != sub {
			t.Errorf("模型目录该是 %s，Go 给的是 %s", sub, got)
		}
		// 根在、indra 子目录不在：裁定 ④ 要的显式错误（绝不回落别的档）。
		bare := t.TempDir()
		t.Setenv("NUPHUS_MODELS_DIR", bare)
		_, err = indraModelsDir()
		if err == nil || !strings.Contains(err.Error(), "Indra 模型不在盘上") {
			t.Errorf("indra 子目录缺席时该报「Indra 模型不在盘上」，Go 给的是 %v", err)
		}
	})

	t.Run("open_errors", func(t *testing.T) {
		dir := t.TempDir()
		mask := filepath.Join(dir, "mask.onnx")
		if err := os.WriteFile(mask, []byte("x"), 0o644); err != nil {
			t.Fatalf("铺 mask.onnx: %v", err)
		}
		if _, err := openIndraSessions(dir, 1); err == nil || !strings.Contains(err.Error(), "CenterMask") {
			t.Errorf("盘上有 mask.onnx 时该直接报 CenterMask 没搬，Go 给的是 %v", err)
		}
		if err := os.Remove(mask); err != nil {
			t.Fatalf("撤 mask.onnx: %v", err)
		}
		// 没有 meta.json：目录不全的错误必须先于 onnxruntime 初始化给出（没装库的机器也要判得出）。
		if _, err := openIndraSessions(dir, 1); err == nil || !strings.Contains(err.Error(), "meta.json") {
			t.Errorf("缺 meta.json 时该报读 meta.json 失败，Go 给的是 %v", err)
		}
	})
}

// indraSameStrs 比两组字符串（组名顺序是契约，不能用集合比）。
func indraSameStrs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
