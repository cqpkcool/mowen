//go:build cgo

// Indra 识别层「CTC 解码」这一族的差分判据：字表解码、置信度平均、token 的页坐标、多条读法的择路。
//
// 两本账：
//   - TestIndraVocabDecodeGolden 拿 scratch/indra/goldens/vocab_decode.jsonl（957 行）对 Vocab.decode。
//     那本表的期望值全部由**真 Vocab.decode 现算**（scratch/indra/vocabgolden.py 只铺输入，不写答案）；
//     为什么流水线那本账不够：14 页 291 枚行框里没有一枚带 LaTeX 命令 token（实测全部文本里
//     反斜杠 0 枚、美元号 0 枚），源:vocab.py:229-236 那条「命令后紧跟字母补空格」的律与
//     「越界下标丢掉」的过滤在页级账上天生走不到，非另开一本把输入域铺开不可。
//   - TestIndraRecognizeDecodeGolden 端到端对 ocr.recognize：拿 runs/*_rec*.npz 里记好的会话输出
//     （ids/conf/lengths）+ 记好的分组路由（ocr.line_groups），在 Go 侧走一遍源:466-514 那段，
//     比每枚行框的最终三元组（文本、置信度位形、token 序列）。**不重跑模型，也不重算规范。**
//
// 这一本还钉住三处只有整条链才露得出来的口径：批的归属（npz 的 in:widths 逐枚对上）、
// 组序（同一枚行框被几组读过时留哪一条），以及低置信度「保框清文」那一支。

package onnx

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/text/unicode/norm"
)

// indraMetaRel 是出厂 meta.json 相对 src/internal/engine/onnx/ 的位置（字表与几何数的唯一出处）。
const indraMetaRel = "../../../../.mowen/models/indra/meta.json"

// indraVocabTableRel 是字表差分账相对 golden 根目录的位置。
const indraVocabTableRel = "vocab_decode.jsonl"

// indraTestMeta 读出厂 meta.json。golden 根在盘上却没有它，算半套基准：直接红，别 Skip。
func indraTestMeta(t *testing.T) indraMeta {
	t.Helper()
	path, err := filepath.Abs(indraMetaRel)
	if err != nil {
		t.Fatalf("meta.json 的路径算不出来: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 %s: %v（字表与 rec_height/rec_window 都从这份出厂 meta.json 取）", path, err)
	}
	m, err := indraParseMeta(raw)
	if err != nil {
		t.Fatalf("解 %s: %v", path, err)
	}
	if m.RecHeight == 0 || m.RecWindow == 0 {
		t.Fatalf("%s 里 rec_height/rec_window 是 %d/%d，至少一枚为 0", path, m.RecHeight, m.RecWindow)
	}
	return m
}

// indraRunShape 取一笔 run:* 记录里某枚张量的形状（Shapes 的值形如 [[维度...], "dtype"]）。
func indraRunShape(t *testing.T, r indraStage, member string) []int {
	t.Helper()
	raw, ok := r.Shapes[member]
	if !ok {
		var names []string
		for k := range r.Shapes {
			names = append(names, k)
		}
		t.Fatalf("%s：%s 的形状没记（有 %v）", r.Tag, member, names)
	}
	var pair []json.RawMessage
	if err := json.Unmarshal(raw, &pair); err != nil || len(pair) != 2 {
		t.Fatalf("%s：%s 的形状不是 [维度, dtype]：%s", r.Tag, member, raw)
	}
	var dims []int
	if err := json.Unmarshal(pair[0], &dims); err != nil {
		t.Fatalf("%s：%s 的维度解不开：%s", r.Tag, member, pair[0])
	}
	return dims
}

// indraWantToken 是账里的一枚 token：基识别器记的是词表下标（JSON 数），分组识别器记的是字符。
type indraWantToken struct {
	Char   string
	ID     int64
	IsChar bool
	X      float64
}

// indraParseWantTokens 解 [[token, x], ...]：token 是字符串就当字符，是数就当词表下标。
func indraParseWantTokens(t *testing.T, page string, hit int, raw json.RawMessage) []indraWantToken {
	t.Helper()
	var pairs [][]json.RawMessage
	if err := json.Unmarshal(raw, &pairs); err != nil {
		t.Fatalf("%s：第 %d 枚行框的 token 列表解不开：%s", page, hit, raw)
	}
	out := make([]indraWantToken, 0, len(pairs))
	for k, p := range pairs {
		if len(p) != 2 {
			t.Fatalf("%s：第 %d 枚行框的第 %d 枚 token 不是 [token, x] 两元：%s", page, hit, k, p)
		}
		var tok indraWantToken
		if err := json.Unmarshal(p[1], &tok.X); err != nil {
			t.Fatalf("%s：第 %d 枚行框的第 %d 枚 token 的 x 不是数：%s", page, hit, k, p[1])
		}
		var s string
		if err := json.Unmarshal(p[0], &s); err == nil {
			tok.IsChar, tok.Char = true, s
			out = append(out, tok)
			continue
		}
		var f float64
		if err := json.Unmarshal(p[0], &f); err != nil {
			t.Fatalf("%s：第 %d 枚行框的第 %d 枚 token 既不是字符也不是数：%s", page, hit, k, p[0])
		}
		if f != math.Trunc(f) {
			t.Fatalf("%s：第 %d 枚行框的第 %d 枚 token 的下标不是整数：%v", page, hit, k, f)
		}
		tok.ID = int64(f)
		out = append(out, tok)
	}
	return out
}

// indraJoinTokens 把下标按源:224 的过滤连起来（**不过 NFC、不补空格**），只用来数「文本变没变」。
func indraJoinTokens(v indraVocab, ids []int64) string {
	var sb strings.Builder
	for _, i := range ids {
		if i > 0 && i <= int64(len(v.chars)) {
			sb.WriteString(v.chars[i-1])
		}
	}
	return sb.String()
}

// indraCountKept 数有几枚下标落在值域内（源:224 那句过滤留下的枚数）。
func indraCountKept(v indraVocab, ids []int64) int {
	k := 0
	for _, i := range ids {
		if i > 0 && i <= int64(len(v.chars)) {
			k++
		}
	}
	return k
}

// TestIndraVocabDecodeGolden 逐行对字表解码（源:vocab.py:223-236）。
//
// 判据是「文本逐字节相同」：这本表每一行的期望值都是真 Vocab.decode 的返回值，
// 输入的下标序列由 vocabgolden.py 从字表自己铺开（每条命令 token 配字母/数字/命令/收尾四种邻居、
// 两字符记号配字母、越界下标、整表顺序一遍、谚文 jamo 组）。
//
// 末尾四处 self-check 不许省：这张表里必须真有「补了空格」的行、真有「NFC 改变了字符串」的行、
// 真有「摘掉 x/text 插进来的 U+034F」的行、真有「越界下标被丢掉」的行——重新生成时把输入铺窄了
// （比如字表换了版），这些格子会先变成空账，那时宁可红，不许悄悄把判据降成「全都等于纯 join」。
func TestIndraVocabDecodeGolden(t *testing.T) {
	root := indraGoldenRoot(t)
	path := filepath.Join(root, indraVocabTableRel)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 %s: %v（先跑 scratch/indra/vocabgolden.py 生成这本字表账）", path, err)
	}
	meta := indraTestMeta(t)
	byName := map[string]indraVocab{"base": meta.Base}
	var known []string
	for _, g := range meta.Groups {
		byName[g.Name] = g.Vocab
		known = append(known, g.Name)
	}

	n := 0
	perVocab := map[string]int{}
	// indraNFC 那条「输出里多出来的 U+034F 一定是插进来的」的前提：四套字表里没有任何一枚 token 自己就是它。
	// 出厂模型换了字表、带进这一枚 token 时，这里先红，别让摘字符那段变成没有前提的默认行为。
	for name, v := range byName {
		for k, c := range v.chars {
			if strings.ContainsRune(c, 0x34F) {
				t.Fatalf("字表 %s 的第 %d 枚 token 含 U+034F，indraNFC 的摘除前提不成立", name, k+1)
			}
		}
	}
	spaceFired := 0
	nfcFired := 0
	cgjFired := 0
	dropped := 0
	for i, line := range indraSplitLines(b) {
		if len(line) == 0 {
			continue
		}
		var r struct {
			Vocab string  `json:"vocab"`
			Ids   []int64 `json:"ids"`
			Text  string  `json:"text"`
			Why   string  `json:"why"`
		}
		if err := json.Unmarshal(line, &r); err != nil {
			t.Fatalf("%s 第 %d 行解析不了: %v", path, i+1, err)
		}
		v, ok := byName[r.Vocab]
		if !ok {
			t.Fatalf("%s 第 %d 行的字表名 %q 在 meta.json 里没有（分组有 %v）", path, i+1, r.Vocab, known)
		}
		n++
		perVocab[r.Vocab]++
		got := v.indraDecode(r.Ids)
		if got != r.Text {
			t.Fatalf("%s 第 %d 行（%s 的 %s，%d 枚下标）Go 解出 %q，golden 是 %q",
				path, i+1, r.Vocab, r.Why, len(r.Ids), got, r.Text)
		}
		// 摘 CGJ 那一支必须真被走到：同一串只过 norm.NFC（不摘）的结果要跟账里不一样，
		// 否则这行就在自证一条「两边都碰不到」的规则（谚文长串才会触发 x/text 的 Stream-Safe 插入）。
		// 输入侧不用再看有没有 U+034F：上面那段前提已经把「字表里带这一枚 token」判成 Fatal 了。
		if v.jamo {
			if norm.NFC.String(indraJoinTokens(v, r.Ids)) != got {
				cgjFired++
			}
		}
		// 三处非空自证：拿输入侧能算出来的东西（纯 join、值域内的枚数）跟账里的文本对照。
		if indraJoinTokens(v, r.Ids) != r.Text {
			if v.jamo {
				nfcFired++
			} else {
				spaceFired++
			}
		}
		if indraCountKept(v, r.Ids) != len(r.Ids) {
			dropped++
		}
	}
	if n == 0 {
		t.Fatalf("%s 是空的", path)
	}
	if spaceFired == 0 {
		t.Fatal("字表账退化：没有一行触发补空格那条律（这本表就成了纯 join 的自证，判据是空的）")
	}
	if nfcFired == 0 {
		t.Fatal("字表账退化：没有一行让 NFC 改变过字符串（谚文那支合成没被走到）")
	}
	if cgjFired == 0 {
		t.Fatal("字表账退化：没有一行走到「摘掉 x/text 插进来的 U+034F」（indraNFC 那条前提没人验，见其注释）")
	}
	if dropped == 0 {
		t.Fatal("字表账退化：没有一行丢过越界下标（源:224 那句过滤没被走到）")
	}
	t.Logf("vocab.decode 逐字节对齐：%d 行，分布 %v（补空格 %d 行、NFC 改变 %d 行、摘掉插入的 CGJ %d 行、滤掉越界 %d 行）",
		n, perVocab, spaceFired, nfcFired, cgjFired, dropped)
}

// indraReplayScript 是账里一笔 run:script 的期望：这批在整页行框里的下标与那枚 npz。
// 分类器这一跳由产品侧 indraRecognize 自己发起（源:543-547），所以下标只能从
// rec.width_batches 的返回值（那批的位置，直接就是页下标）反推。
type indraReplayScript struct {
	idx   []int
	stage indraStage
}

// indraReplayRec 是账里一笔 run:rec* 的期望：会话名、这批在整页行框里的下标、以及那枚 npz。
// 分组批的位置是「组内位置」，要经 indraRouteGroups 的 Sel 才落到页下标。
type indraReplayRec struct {
	label string
	idx   []int
	stage indraStage
}

// TestIndraRecognizeDecodeGolden 端到端对 ocr.recognize（源:pipeline.py:466-514）。
//
// 跑的是**产品码**：indraRecognize 接两枚替身会话（scriptReplay / recReplay），它们不回放模型，
// 只按账里 rec.width_batches / run:script / run:rec* 的先后顺序把 npz 里的 ids/conf/lengths 交回去。
// 所以这本账同时钉住四件事：深浅裁切与分派是产品码算的、分箱成员与组序（idx 与 label 逐批对）、
// 每批的 in:widths 逐枚对上账里记的真有效宽度，以及每枚行框的最终三元组（文本、置信度位形、token）。
//
// 夹具闸：至少有枚行框被两组读过——「信度高的读法赢」（源:509-512）那条择路才被走到。
func TestIndraRecognizeDecodeGolden(t *testing.T) {
	root := indraGoldenRoot(t)
	meta := indraTestMeta(t)
	linesCompared := 0
	lowConf := 0
	multiRead := 0
	scriptCalls := 0
	recCalls := 0
	readByGroup := map[string]int{}
	for _, page := range indraGoldenPages(t, root) {
		page := page
		t.Run(page, func(t *testing.T) {
			stages := indraStages(t, filepath.Join(root, page, "stages.jsonl"))
			recIdx, lgIdx := -1, -1
			for i, r := range stages {
				switch r.Tag {
				case "ocr.recognize":
					recIdx = i
				case "ocr.line_groups":
					lgIdx = i
				}
			}
			if recIdx < 0 {
				t.Fatalf("%s：账里没有 ocr.recognize 这一笔", page)
			}
			rec := stages[recIdx]
			if bv, ok := rec.Kwargs["vertical"].(bool); ok && bv {
				t.Fatalf("%s：竖排页的 recognize 走「整页交给 cjk 一组」那条分派（源:441-446），"+
					"这一本只钉解码段；14 页夹具里竖排 0 页，要接这支配方向的分派请先动 #4", page)
			}
			grayShape, gray := indraNpyU8(t, filepath.Join(root, page, rec.Files["a1"]))
			boxShape, boxes := indraNpyF32(t, filepath.Join(root, page, rec.Files["a2"]))
			if len(boxShape) != 2 || boxShape[1] != 5 {
				t.Fatalf("%s：recognize 收到的行框该是 [N,5]，golden 记的是 %v", page, boxShape)
			}
			n := boxShape[0]
			var wantRows []json.RawMessage
			if err := json.Unmarshal(rec.Out, &wantRows); err != nil {
				t.Fatalf("%s：ocr.recognize 的返回值不是列表：%s", page, rec.Out)
			}
			if len(wantRows) != n {
				t.Fatalf("%s：%d 枚行框，账里记了 %d 条读法", page, n, len(wantRows))
			}
			boxOf := func(j int) [4]float32 {
				return [4]float32{boxes[j*5], boxes[j*5+1], boxes[j*5+2], boxes[j*5+3]}
			}
			if n == 0 {
				return
			}
			if lgIdx < 0 {
				t.Fatalf("%s：%d 枚行框却没有 ocr.line_groups 这一笔——夹具里 n>0 的页都装了 script.onnx，"+
					"缺这一笔说明基准变了（无分类器那条分派不在这一本账里）", page, n)
			}

			// 单行裁出的宽既是分派的入参、也是页坐标的尺子（源:483），深浅判据同理（源:429-438）。
			// 产品的裁切在 indraRecognize 里现做；这里算一遍宽度，只为了对账里 rec.width_batches 的入参。
			cropW := make([]int, n)
			for j := 0; j < n; j++ {
				bx := boxOf(j)
				dark := indraIsDarkLine(gray, grayShape[1], grayShape[0], bx)
				_, _, cropW[j] = indraCropLine(gray, grayShape[1], grayShape[0], bx, meta.RecHeight, 1, dark)
			}

			names, sure := indraWantLineGroups(t, page, stages, lgIdx, n)
			// 组列表由产品码算（indraRouteGroups：源:440-460），这本账负责拿它跟真实现随后的
			// rec.width_batches / run:rec* 序列对——组序、组员、会话名三样都靠那两笔钉。
			// 分类器那条分派（names/sure 的真值）不在这一本账里，见 route_golden_test.go。
			recognizers := indraRecognizerSet{
				GroupNames: indraGroupNamesOf(meta),
				HasGroup:   indraHasGroupOf(meta),
				Script:     true, // 上面那道 lgIdx 闸钉着：14 页里 n>0 的每一页都装了 script.onnx
			}
			routes := indraRouteGroups(n, false, recognizers, names, sure)

			// 分派段：script.onnx 的批与 run:script 一笔一笔对（源:543-547）。
			// 这一段的 rec.width_batches 只有一笔（整页 cropW 一起分箱），返回值直接就是页下标。
			var swb []indraStage
			for i := 0; i < lgIdx; i++ {
				if stages[i].Tag == "rec.width_batches" {
					swb = append(swb, stages[i])
				}
			}
			var srun []indraStage
			for i := 0; i < recIdx; i++ {
				if stages[i].Tag == "run:script" {
					srun = append(srun, stages[i])
				}
			}
			if len(swb) != 1 {
				t.Fatalf("%s：分派段记了 %d 笔 rec.width_batches，该是 1 笔（script 那一跳只分一次箱）", page, len(swb))
			}
			sparts := indraOutBatches(t, swb[0])
			if len(sparts) != len(srun) {
				t.Fatalf("%s：script 分了 %d 批，账里有 %d 笔 run:script", page, len(sparts), len(srun))
			}
			wantScript := make([]indraReplayScript, 0, len(sparts))
			for k := range sparts {
				wantScript = append(wantScript, indraReplayScript{idx: sparts[k], stage: srun[k]})
			}

			var wbs []indraStage
			var runs []indraStage
			for i := lgIdx + 1; i < recIdx; i++ {
				switch {
				case stages[i].Tag == "rec.width_batches":
					wbs = append(wbs, stages[i])
				case strings.HasPrefix(stages[i].Tag, "run:rec"):
					runs = append(runs, stages[i])
				}
			}
			if len(wbs) != len(routes) {
				t.Fatalf("%s：recognize 这一段记了 %d 笔 rec.width_batches，Go 的分派要开 %d 组（组序或组员对不上）",
					page, len(wbs), len(routes))
			}
			wantRec := make([]indraReplayRec, 0, len(runs))
			rp := 0
			for gi, rt := range routes {
				widths := make([]int, len(rt.Sel))
				for k, j := range rt.Sel {
					widths[k] = cropW[j]
				}
				if got := indraArgInts(t, wbs[gi], 0); !indraSameInts(got, widths) {
					t.Fatalf("%s：第 %d 组（%s）进来的宽度 Go 是 %v，golden 记的是 %v", page, gi+1, rt.Label, widths, got)
				}
				parts := indraOutBatches(t, wbs[gi])
				for _, part := range parts {
					if rp >= len(runs) {
						t.Fatalf("%s：第 %d 组（%s）分了 %d 批，账里只剩 %d 笔会话调用",
							page, gi+1, rt.Label, len(parts), len(runs)-rp)
					}
					rr := runs[rp]
					rp++
					if rr.Tag != "run:"+rt.Label {
						t.Fatalf("%s：第 %d 组该走 %s，账里下一笔会话是 %s（批序对不上）", page, gi+1, rt.Label, rr.Tag)
					}
					idx := make([]int, len(part))
					for k, pos := range part {
						idx[k] = rt.Sel[pos]
					}
					wantRec = append(wantRec, indraReplayRec{label: rt.Label, idx: idx, stage: rr})
				}
			}
			if rp != len(runs) {
				t.Fatalf("%s：账里 %d 笔 run:rec*，分派只用掉 %d 笔（多出来的批没有组认领）", page, len(runs), rp)
			}

			// 两枚替身会话：按账里的先后把 npz 交回去，其余一概由产品码现算。
			sp, rq := 0, 0
			scriptReplay := func(idx []int, x []float32, batch, rows, wm int, widths []int64) ([]float32, bool, error) {
				if sp >= len(wantScript) {
					t.Fatalf("%s：产品多跑了第 %d 批 script（账里只有 %d 批）", page, sp+1, len(wantScript))
				}
				w := wantScript[sp]
				sp++
				if !indraSameInts(idx, w.idx) {
					t.Fatalf("%s：第 %d 批 script 的行框 Go 是 %v，golden 是 %v", page, sp, idx, w.idx)
				}
				npz := filepath.Join(root, page, w.stage.File)
				if wantW := indraNpzI64(t, npz, "in:widths"); !indraSameI64(widths, wantW) {
					t.Fatalf("%s：第 %d 批 script 的真实宽度 Go 是 %v，npz 是 %v", page, sp, widths, wantW)
				}
				inXShape := indraRunShape(t, w.stage, "in:x")
				if len(inXShape) != 4 || inXShape[0] != batch || inXShape[2] != rows || inXShape[3] != wm {
					t.Fatalf("%s：第 %d 批 script 的输入形状 npz 记 %v，Go 补出 [%d,1,%d,%d]", page, sp, inXShape, batch, rows, wm)
				}
				if len(x) != batch*rows*wm {
					t.Fatalf("%s：第 %d 批 script 的张量长度 %d != %v", page, sp, len(x), inXShape)
				}
				pShape, p := indraNpzF32(t, npz, "out:0:p")
				switch {
				case len(pShape) == 1 && pShape[0] == batch:
					return p, true, nil // 源:552 的 p.ndim == 1：这一版只出 cjk 一枚概率
				case len(pShape) == 2 && pShape[0] == batch:
					return p, false, nil
				default:
					t.Fatalf("%s：第 %d 批 script 的输出该是 [%d] 或 [%d,类数]，npz 记的是 %v", page, sp, batch, batch, pShape)
				}
				return nil, false, nil
			}
			recReplay := func(label string, idx []int, x []float32, batch, rows, wm int, widths []int64) (indraRecOutput, error) {
				if rq >= len(wantRec) {
					t.Fatalf("%s：产品多跑了第 %d 笔 %s（账里只有 %d 笔 run:rec*）", page, rq+1, label, len(wantRec))
				}
				w := wantRec[rq]
				rq++
				if label != w.label {
					t.Fatalf("%s：第 %d 笔会话 Go 走 %s，golden 是 %s（批序对不上）", page, rq, label, w.label)
				}
				if !indraSameInts(idx, w.idx) {
					t.Fatalf("%s：第 %d 笔 %s 的行框 Go 是 %v，golden 是 %v", page, rq, label, idx, w.idx)
				}
				rr := w.stage
				npz := filepath.Join(root, page, rr.File)
				if wantW := indraNpzI64(t, npz, "in:widths"); !indraSameI64(widths, wantW) {
					t.Fatalf("%s：第 %d 笔 %s 的真实宽度 Go 是 %v，npz 是 %v（这一批的行框是 %v）",
						page, rq, label, widths, wantW, idx)
				}
				inXShape := indraRunShape(t, rr, "in:x")
				if len(inXShape) != 4 || inXShape[0] != batch || inXShape[2] != rows || inXShape[3] != wm {
					t.Fatalf("%s：第 %d 笔 %s 的输入形状 npz 记 %v，Go 补出 [%d,1,%d,%d]",
						page, rq, label, inXShape, batch, rows, wm)
				}
				if len(x) != batch*rows*wm {
					t.Fatalf("%s：第 %d 笔 %s 的张量长度 %d != %v", page, rq, label, len(x), inXShape)
				}
				idsShape := indraRunShape(t, rr, "out:0:ids")
				if len(idsShape) != 2 || idsShape[0] != batch {
					t.Fatalf("%s：第 %d 笔 %s 的 ids 该是 [%d,T]，npz 记的是 %v", page, rq, label, batch, idsShape)
				}
				ts := idsShape[1]
				allIDs := indraNpzI64(t, npz, "out:0:ids")
				confShape, allConf := indraNpzF32(t, npz, "out:1:conf")
				if len(confShape) != 2 || confShape[0] != batch || confShape[1] != ts {
					t.Fatalf("%s：第 %d 笔 %s 的 conf 该是 [%d,%d]，npz 记的是 %v", page, rq, label, batch, ts, confShape)
				}
				lens := indraNpzI64(t, npz, "out:2:lengths")
				if len(lens) != batch {
					t.Fatalf("%s：第 %d 笔 %s 的 lengths 有 %d 枚，批大小是 %d", page, rq, label, len(lens), batch)
				}
				return indraRecOutput{TS: ts, IDs: allIDs, Conf: allConf, Lens: lens}, nil
			}

			detBoxes := make([]indraDetBox, n)
			for j := 0; j < n; j++ {
				detBoxes[j] = indraDetBox{
					float64(boxes[j*5]), float64(boxes[j*5+1]),
					float64(boxes[j*5+2]), float64(boxes[j*5+3]),
					float64(boxes[j*5+4]),
				}
			}
			out, err := indraRecognize(gray, grayShape[1], grayShape[0], detBoxes, meta, false, recognizers, scriptReplay, recReplay)
			if err != nil {
				t.Fatalf("%s：indraRecognize 报错: %v", page, err)
			}
			if sp != len(wantScript) {
				t.Fatalf("%s：Go 跑了 %d 批 script，账里有 %d 批", page, sp, len(wantScript))
			}
			if rq != len(wantRec) {
				t.Fatalf("%s：Go 跑了 %d 笔 run:rec*，账里有 %d 笔", page, rq, len(wantRec))
			}
			scriptCalls += sp
			recCalls += rq
			reads := make([]int, n)
			for _, w := range wantRec {
				for _, j := range w.idx {
					reads[j]++
				}
				readByGroup[w.label] += len(w.idx)
			}
			for j := 0; j < n; j++ {
				if reads[j] > 1 {
					multiRead++
				}
			}
			for j := 0; j < n; j++ {
				if reads[j] == 0 {
					t.Fatalf("%s：第 %d 枚行框一次都没被读过（组名 %q、确定旗 %v）", page, j+1, names[j], sure[j])
				}
				var row []json.RawMessage
				if err := json.Unmarshal(wantRows[j], &row); err != nil || len(row) != 3 {
					t.Fatalf("%s：第 %d 枚行框的记账不是 [文本, conf, token] 三元：%s", page, j+1, wantRows[j])
				}
				var wantText string
				if err := json.Unmarshal(row[0], &wantText); err != nil {
					t.Fatalf("%s：第 %d 枚行框的文本不是字符串：%s", page, j+1, row[0])
				}
				var wantConf float64
				if err := json.Unmarshal(row[1], &wantConf); err != nil {
					t.Fatalf("%s：第 %d 枚行框的置信度不是数：%s", page, j+1, row[1])
				}
				wantToks := indraParseWantTokens(t, page, j+1, row[2])
				got := out[j]
				hit := j + 1
				if got.Text != wantText {
					t.Fatalf("%s：第 %d 枚行框（组 %q 被读 %d 次，conf %.9g）Go 解出 %q，golden 是 %q",
						page, hit, names[j], reads[j], got.Conf, got.Text, wantText)
				}
				if math.Float64bits(got.Conf) != math.Float64bits(wantConf) {
					t.Fatalf("%s：第 %d 枚行框的置信度位形不同（Go %.17g，golden %.17g；行框 %v）",
						page, hit, got.Conf, wantConf, boxOf(j))
				}
				if len(got.Toks) != len(wantToks) {
					t.Fatalf("%s：第 %d 枚行框的 token 枚数 Go %d != golden %d（文本 %q）",
						page, hit, len(got.Toks), len(wantToks), wantText)
				}
				for k := range got.Toks {
					gt, wt := got.Toks[k], wantToks[k]
					if gt.IsChar != wt.IsChar {
						t.Fatalf("%s：第 %d 枚行框的第 %d 枚 token 一边交字符一边交下标（as_chars 走反了？Go %v）",
							page, hit, k+1, gt)
					}
					if gt.IsChar && gt.Char != wt.Char {
						t.Fatalf("%s：第 %d 枚行框的第 %d 枚 token 字符 Go %q != golden %q", page, hit, k+1, gt.Char, wt.Char)
					}
					if !gt.IsChar && gt.ID != wt.ID {
						t.Fatalf("%s：第 %d 枚行框的第 %d 枚 token 下标 Go %d != golden %d", page, hit, k+1, gt.ID, wt.ID)
					}
					if math.Float64bits(gt.X) != math.Float64bits(wt.X) {
						t.Fatalf("%s：第 %d 枚行框的第 %d 枚 token 的页坐标 Go %.17g != golden %.17g",
							page, hit, k+1, gt.X, wt.X)
					}
				}
				linesCompared++
				if wantText == "" && got.Conf > 0 {
					lowConf++
				}
			}
		})
	}
	if linesCompared == 0 {
		t.Fatal("一枚行框的读法都没对上：golden 目录改名了？")
	}
	if lowConf == 0 {
		t.Fatal("没有一枚行框走过「保框清文」那一支（conf 全高于 indraMinConf？这本账的夹具退化了）")
	}
	if multiRead == 0 {
		t.Fatal("没有一枚行框被两组读过（源:509 那条「信度高的读法赢」没被走到）")
	}
	t.Logf("ocr.recognize 对齐：%d 枚行框（script %d 批、rec %d 批），保框清文 %d 枚、多组重读 %d 枚，各组行数 %v",
		linesCompared, scriptCalls, recCalls, lowConf, multiRead, readByGroup)
}

// indraWantLineGroups 取记好的分组路由：组名与「分类器确定」旗（源:539-561 的返回值）。
// 分派本身（script.onnx 的 argmax 与 ROUTE_SURE）不在这一本账里，所以这里只把账读回来当入参用。
func indraWantLineGroups(t *testing.T, page string, stages []indraStage, lgIdx, n int) (names []string, sure []bool) {
	t.Helper()
	names = make([]string, n)
	sure = make([]bool, n)
	for i := range names {
		names[i] = "base"
		sure[i] = true
	}
	if lgIdx < 0 {
		return names, sure
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(stages[lgIdx].Out, &rows); err != nil || len(rows) != 2 {
		t.Fatalf("%s：ocr.line_groups 的返回值该是 [组名列表, 确定旗列表]：%s", page, stages[lgIdx].Out)
	}
	if err := json.Unmarshal(rows[0], &names); err != nil {
		t.Fatalf("%s：组名列表解不开：%s", page, rows[0])
	}
	if err := json.Unmarshal(rows[1], &sure); err != nil {
		t.Fatalf("%s：确定旗列表解不开：%s", page, rows[1])
	}
	if len(names) != n || len(sure) != n {
		t.Fatalf("%s：%d 枚行框，路由记了 %d 个组名与 %d 面旗", page, n, len(names), len(sure))
	}
	return names, sure
}

// indraSameInts 比两组整数（分派的宽度向量与批的下标都用它）。
func indraSameInts(a, b []int) bool {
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

// indraSameI64 比两组 int64（替代会话交回去的 in:widths 与 npz 记的那枚逐枚对）。
func indraSameI64(a, b []int64) bool {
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
