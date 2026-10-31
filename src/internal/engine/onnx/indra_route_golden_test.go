//go:build cgo

// 页级方向与行级分派这两层的差分账：期望值全部来自 scratch/indra/goldens/ 里
// 真实现（隔离 venv 的 indra_ocr 1.1.2）记下的记录，本文件一个期望值都没手写。
//
// 四本账：
//   - page.orient_input → indraOrientInput（同页 uint8 → 768×768 float32 墨度图，逐枚比）
//   - run:orient 的 out:0:p → indraOrientation，再拿同目录 page.json 的 rotation/vertical
//     独立回问一遍（那是整趟流水线用掉这个类号之后落在页上的数）
//   - 每一批 run:script 的 out:0:p → indraLineGroups，比 ocr.line_groups 的返回值
//     （组名数组与确定旗数组，逐枚比）
//   - ocr.line_groups 之后的那串 rec.width_batches 入参 → indraRouteGroups 的各路成员，
//     按组序映射成宽度向量逐枚比（组员、组序、组数三样一起钉，走的都是 14 页真实数据）
//   - goldens/route_boundary.jsonl → 上面几枚纯函数在**夹具盖不到的取值**上的边界账
//     （平票、恰好 float32(0.95)、组名没有对应识别器、多批散点写回、二分类那一支，
//     以及竖排页整页给谁 / 分组名的文档序不等于类序 / 没有 script.onnx 时整页给基识别器），
//     那本表由 scratch/indra/routegolden.py 挂替身会话调 orientation、line_groups 与
//     recognize 三段真实现生成。

package onnx

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// indraRouteBoundaryRel 是边界账相对 golden 根目录的位置。
const indraRouteBoundaryRel = "route_boundary.jsonl"

// indraBoundaryCase 是边界账里的一条：layer 分 orient、lines 与 route 三种，字段各用一半。
// 两种 layer 的 "p" 一枚是平的概率向量、一枚是按行排的二维，所以只能收 RawMessage 再按 layer 解；
// lines 里 binary=true 时 p 又是一维（每枚行带一个标量，源:552 那句 p.ndim == 1）。
type indraBoundaryCase struct {
	Layer string          `json:"layer"`
	Case  string          `json:"case"`
	P     json.RawMessage `json:"p"`
	K     int             `json:"k"`
	// 以下只在 layer=lines 时有值。
	Widths      []int             `json:"widths"`
	Parts       [][]int           `json:"parts"`
	Groups      []string          `json:"groups"`
	ScriptGroup []string          `json:"script_groups"`
	POrder      []int             `json:"p_order"`
	Out         []json.RawMessage `json:"out"`
	// Binary 是这一条走的是二分类那一支（p 是一维）。
	Binary bool `json:"binary"`
	// 以下只在 layer=route 时有值：真 recognize 实际点开的会话序列。
	Vertical    bool                `json:"vertical"`
	HasScript   bool                `json:"has_script"`
	Names       []string            `json:"names"`
	Sure        []bool              `json:"sure"`
	RawRuns     [][]json.RawMessage `json:"runs"`
	ScriptCalls int                 `json:"script_calls"`
}

// indraPageFacts 是 page.json 里被方向这一层钉住的那几枚字段。
type indraPageFacts struct {
	Rotation int  `json:"rotation"`
	Vertical bool `json:"vertical"`
}

// indraPageJson 读一页的 page.json（真实现整趟流水线的落点，独立于逐层账）。
func indraPageJson(t *testing.T, root, page string) indraPageFacts {
	t.Helper()
	path := filepath.Join(root, page, "page.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s：读 page.json: %v", page, err)
	}
	var f indraPageFacts
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatalf("%s：解 page.json: %v", page, err)
	}
	return f
}

// indraStageIndexes 按 tag 列出记录下标（账里的段落要靠先后位置切，光靠 tag 名不够）。
func indraStageIndexes(stages []indraStage, tag string) []int {
	var out []int
	for i, r := range stages {
		if r.Tag == tag {
			out = append(out, i)
		}
	}
	return out
}

// indraRunNpz 取一笔 run:* 记录里那枚 npz 的绝对路径（路径在账里是**页内相对**的）。
func indraRunNpz(t *testing.T, root, page string, r indraStage) string {
	t.Helper()
	if r.File == "" {
		t.Fatalf("%s：这一笔没记 npz 路径", r.Tag)
	}
	return filepath.Join(root, page, filepath.FromSlash(r.File))
}

// TestIndraOrientInputGolden 差分 indraOrientInput（源:pipeline.py:204-213）。
//
// 每页取 page.orient_input 那一笔：a0 是真实现喂给它的 uint8 页（已经按 skew 转正过，
// 所以这一本不问 skew，只问「给它同一枚页，Go 能不能算出同一张 768×768 墨度图」），
// out 是它的返回值。逐枚 float32 按位比，不做容差。
func TestIndraOrientInputGolden(t *testing.T) {
	root := indraGoldenRoot(t)
	shrunk, enlarged := 0, 0
	cells := 0
	for _, page := range indraGoldenPages(t, root) {
		page := page
		t.Run(page, func(t *testing.T) {
			stages := indraStages(t, filepath.Join(root, page, "stages.jsonl"))
			oi := indraStageIndexes(stages, "page.orient_input")
			if len(oi) != 1 {
				t.Fatalf("%s：page.orient_input 记了 %d 笔，每页该正好一笔（方向模型只读一页一次）", page, len(oi))
			}
			r := stages[oi[0]]
			sh, gray := indraNpyU8(t, filepath.Join(root, page, r.Files["a0"]))
			if len(sh) != 2 {
				t.Fatalf("%s：orient_input 收到的页该是二维 [h,w]，账里是 %v", page, sh)
			}
			gh, gw := sh[0], sh[1]
			outSh, want := indraNpyF32(t, filepath.Join(root, page, r.Files["out"]))
			if len(outSh) != 2 || outSh[0] != indraOrientSide || outSh[1] != indraOrientSide {
				t.Fatalf("%s：orient_input 的返回值该是 [%d,%d]，账里是 %v",
					page, indraOrientSide, indraOrientSide, outSh)
			}
			got := indraOrientInput(gray, gw, gh, indraOrientSide)
			if len(got) != len(want) {
				t.Fatalf("%s：%d 枚对 %d 枚，Go 算出的墨度图长度就不对", page, len(got), len(want))
			}
			for i := range want {
				if math.Float32bits(got[i]) != math.Float32bits(want[i]) {
					t.Fatalf("%s：第 %d 枚（第 %d 行第 %d 列）墨度是 %v，账里是 %v",
						page, i, i/indraOrientSide, i%indraOrientSide, got[i], want[i])
				}
			}
			cells += len(want)
			if max(gh, gw) > indraOrientSide {
				shrunk++
			} else {
				enlarged++
			}
		})
	}
	// 放大那一支（OpenCV 的 INTER_AREA 在 s>1 时退化成最近邻）必须有页走到，
	// 否则这本账只对了缩小的一半，indraResize8U 里那条分支换没换掉都无人报警。
	if shrunk == 0 || enlarged == 0 {
		t.Fatalf("夹具里缩小 %d 页、放大 %d 页：两条分支各至少要有一页", shrunk, enlarged)
	}
	t.Logf("orient_input 对齐：%d 枚取值，其中 %d 页走缩小、%d 页走放大", cells, shrunk, enlarged)
}

// TestIndraOrientationGolden 差分 indraOrientation（源:pipeline.py:660-674）。
//
// 两处独立回问：run:orient 的 out:0:p 算出的类号，必须与 page.json 里那页最终落下的
// rotation/vertical 相合（源:755 那句 page.rotation = 0 if vertical else 90*k）。
// 只比类号本身是不够的：它得真的驱动过那一页，否则改错了分派也照样绿。
func TestIndraOrientationGolden(t *testing.T) {
	root := indraGoldenRoot(t)
	turned, upright, below := 0, 0, 0
	for _, page := range indraGoldenPages(t, root) {
		page := page
		t.Run(page, func(t *testing.T) {
			stages := indraStages(t, filepath.Join(root, page, "stages.jsonl"))
			or := indraStageIndexes(stages, "run:orient")
			if len(or) != 1 {
				t.Fatalf("%s：run:orient 记了 %d 笔，每页该正好一笔", page, len(or))
			}
			r := stages[or[0]]
			sh, p := indraNpzF32(t, indraRunNpz(t, root, page, r), "out:0:p")
			if len(sh) != 2 || sh[0] != 1 {
				t.Fatalf("%s：orient 的输出该是 [1,类数]，账里是 %v", page, sh)
			}
			k, err := indraOrientation(p[:sh[1]])
			if err != nil {
				t.Fatalf("%s：收成类号失败：%s", page, err)
			}
			if float64(maxF32(p[:sh[1]])) <= indraOrientMin {
				below++
			}
			facts := indraPageJson(t, root, page)
			if indraVerticalPage(k) {
				if !facts.Vertical || facts.Rotation != 0 {
					t.Fatalf("%s：类号算出竖排，页上记的却是 vertical=%v rotation=%d",
						page, facts.Vertical, facts.Rotation)
				}
			} else {
				if facts.Vertical {
					t.Fatalf("%s：类号 %d 不是竖排，页上却记着 vertical=true", page, k)
				}
				if facts.Rotation != 90*k {
					t.Fatalf("%s：类号 %d 该对应 rotation=%d，页上记的是 %d", page, k, 90*k, facts.Rotation)
				}
			}
			if k == 0 {
				upright++
			} else {
				turned++
			}
		})
	}
	// 三页整圈转（rot90/rot180/rot270）与十一页正放都在夹具里，两边都得有：
	// 只剩一边的话「argmax 取到哪一档」改成任何常数都不会红。
	if turned == 0 || upright == 0 {
		t.Fatalf("夹具里转了 %d 页、正放 %d 页：两边各至少要有一页", turned, upright)
	}
	// 说清一件事：没过线的那几页夹具里 argmax 都恰好是 0，所以「关掉闸」与「开着闸」
	// 在这 14 页上算出同一个类号。真正把那条分支走出血的是边界账（TestIndraRouteBoundaryGolden）。
	t.Logf("orientation 对齐：转了 %d 页、正放 %d 页，其中 %d 页的最高类没过 %.2f",
		turned, upright, below, indraOrientMin)
}

// maxF32 是一枚概率向量里的最大值（只为统计「几页没过线」用，不进判据）。
func maxF32(v []float32) float32 {
	m := v[0]
	for _, x := range v[1:] {
		if x > m {
			m = x
		}
	}
	return m
}

// indraCropArgWidths 取 ocr.line_groups 那一笔里第 1 枚参数（行带列表）每枚的宽。
// 账里它记成一串数组引用（{"__array__": [32, 宽], "dtype": "float32"}），宽就是源:545 那句 c.shape[1]。
func indraCropArgWidths(t *testing.T, r indraStage) []int {
	t.Helper()
	a := indraArgs(t, r)
	if len(a) < 2 {
		t.Fatalf("%s：line_groups 的 args 只有 %d 枚，该是 [self, 行带列表]", r.Tag, len(a))
	}
	var refs []indraRef
	if err := json.Unmarshal(a[1], &refs); err != nil {
		t.Fatalf("%s：行带列表解不开：%s", r.Tag, a[1])
	}
	widths := make([]int, len(refs))
	for i, ref := range refs {
		if ref.Array == nil || len(ref.Array) != 2 {
			t.Fatalf("%s：第 %d 枚行带不是 [高,宽] 的数组引用：%v", r.Tag, i, ref.Array)
		}
		widths[i] = ref.Array[1]
	}
	return widths
}

// TestIndraLineGroupsGolden 差分 indraLineGroups（源:pipeline.py:539-561）。
//
// 每页的走法：切出 ocr.line_groups 之前那一段（最后一笔 mask.crop_lines 之后）的
// rec.width_batches 与 run:script，逐批拿真实现喂进去的 in:widths 与拿到的 out:0:p，
// 用 Go 的 indraWidthBatches 复算一遍分批（分批本身是 #3 那本账的判据，这里当作前提），
// 再调 indraLineGroups 比组名数组与确定旗数组。
//
// 三条前提也钉住：每批的 in:widths 逐枚等于那枚行带的宽（批的成员靠它）；
// 盘上每套分组字表都有对应的 rec_<组>.onnx（生成 golden 的那台环境如此）；
// 没有 ocr.line_groups 那一笔的页，行框数必须为 0（源:446 那句 and crops）。
func TestIndraLineGroupsGolden(t *testing.T) {
	root := indraGoldenRoot(t)
	meta := indraTestMeta(t)
	indraRequireGroupModels(t, meta)
	// 类序与识别器是两件事：argmax 的档位表是 meta.json 的 script_groups（出厂四档，含 base），
	// 而「哪几档有 rec_<组>.onnx」是 vocab_<组> 那几套字表（出厂三档，base 不在里头）。
	groupNames := meta.ScriptGroups
	if len(groupNames) == 0 {
		t.Fatalf("meta.json 的 script_groups 是空的")
	}
	hasGroup := indraHasGroupOf(meta)
	rows, sureTrue, sureFalse := 0, 0, 0
	nameHist := map[string]int{}
	for _, page := range indraGoldenPages(t, root) {
		page := page
		t.Run(page, func(t *testing.T) {
			stages := indraStages(t, filepath.Join(root, page, "stages.jsonl"))
			lg := indraStageIndexes(stages, "ocr.line_groups")
			rec := indraStageIndexes(stages, "ocr.recognize")
			if len(rec) != 1 {
				t.Fatalf("%s：ocr.recognize 记了 %d 笔，每页该正好一笔", page, len(rec))
			}
			sh, _ := indraNpyF32(t, filepath.Join(root, page, stages[rec[0]].Files["a2"]))
			if len(sh) != 2 || sh[1] != 5 {
				t.Fatalf("%s：recognize 收到的行框该是 [N,5]，账里是 %v", page, sh)
			}
			n := sh[0]
			if len(lg) == 0 {
				if n != 0 {
					t.Fatalf("%s：%d 枚行框却没有 ocr.line_groups 这一笔（源里只有空页才不调它）", page, n)
				}
				if got := indraStageIndexes(stages, "run:script"); len(got) != 0 {
					t.Fatalf("%s：空页却调了 %d 批 script.onnx", page, len(got))
				}
				return
			}
			if len(lg) != 1 {
				t.Fatalf("%s：ocr.line_groups 记了 %d 笔，每页该正好一笔", page, len(lg))
			}
			lgIdx := lg[0]
			cropSh := indraStageIndexes(stages, "mask.crop_lines")
			anchor := -1
			for _, i := range cropSh {
				if i < lgIdx {
					anchor = i
				}
			}
			if anchor < 0 {
				t.Fatalf("%s：ocr.line_groups 之前没有 mask.crop_lines，切不出哪几批 script 属于它", page)
			}
			var wbs, runs []indraStage
			for i := anchor + 1; i < lgIdx; i++ {
				switch stages[i].Tag {
				case "rec.width_batches":
					wbs = append(wbs, stages[i])
				case "run:script":
					runs = append(runs, stages[i])
				}
			}
			if len(wbs) != 1 {
				t.Fatalf("%s：line_groups 这一段记了 %d 笔 rec.width_batches，该是一笔", page, len(wbs))
			}
			widths := indraCropArgWidths(t, stages[lgIdx])
			if len(widths) != n {
				t.Fatalf("%s：%d 枚行框，line_groups 的入参却记了 %d 枚宽", page, n, len(widths))
			}
			parts := indraWidthBatches(widths, indraMaxBatch, indraMaxRatio, indraMinBucket, indraMaxArea)
			var wantParts [][]int
			if err := json.Unmarshal(wbs[0].Out, &wantParts); err != nil {
				t.Fatalf("%s：rec.width_batches 的返回值不是下标列表的列表：%s", page, wbs[0].Out)
			}
			if !indraSameBatchParts(parts, wantParts) {
				t.Fatalf("%s：Go 复算的分批与账里的不是一条：%v 对 %v", page, parts, wantParts)
			}
			if len(runs) != len(parts) {
				t.Fatalf("%s：分了 %d 批，却记了 %d 笔 run:script", page, len(parts), len(runs))
			}
			batches := make([]indraScriptBatch, len(parts))
			for bi, part := range parts {
				npz := indraRunNpz(t, root, page, runs[bi])
				ws := indraNpzI64(t, npz, "in:widths")
				if len(ws) != len(part) {
					t.Fatalf("%s 第 %d 批：会话收到 %d 枚宽度，分批给的是 %d 枚", page, bi, len(ws), len(part))
				}
				for k, j := range part {
					if int(ws[k]) != widths[j] {
						t.Fatalf("%s 第 %d 批第 %d 枚：会话的宽度是 %d，第 %d 枚行带的宽是 %d",
							page, bi, k, ws[k], j, widths[j])
					}
				}
				psh, p := indraNpzF32(t, npz, "out:0:p")
				if len(psh) != 2 || psh[0] != len(part) || psh[1] != len(groupNames) {
					t.Fatalf("%s 第 %d 批：script 的输出是 %v，该是 [%d,%d]",
						page, bi, psh, len(part), len(groupNames))
				}
				batches[bi] = indraScriptBatch{Sel: part, P: p}
				rows += len(part)
			}
			gotNames, gotSure, err := indraLineGroups(n, batches, groupNames, hasGroup)
			if err != nil {
				t.Fatalf("%s：分派算不出：%s", page, err)
			}
			var out [2]json.RawMessage
			if err := json.Unmarshal(stages[lgIdx].Out, &out); err != nil {
				t.Fatalf("%s：ocr.line_groups 的返回值不是 [组名数组, 确定旗数组]：%s", page, stages[lgIdx].Out)
			}
			var wantNames []string
			var wantSure []bool
			if err := json.Unmarshal(out[0], &wantNames); err != nil {
				t.Fatalf("%s：组名数组解不开：%s", page, out[0])
			}
			if err := json.Unmarshal(out[1], &wantSure); err != nil {
				t.Fatalf("%s：确定旗数组解不开：%s", page, out[1])
			}
			if len(wantNames) != n || len(wantSure) != n {
				t.Fatalf("%s：%d 枚行框，账里记了 %d 个组名与 %d 面旗", page, n, len(wantNames), len(wantSure))
			}
			for j := 0; j < n; j++ {
				if gotNames[j] != wantNames[j] {
					t.Fatalf("%s：第 %d 枚行带分给 %q，账里是 %q", page, j, gotNames[j], wantNames[j])
				}
				if gotSure[j] != wantSure[j] {
					t.Fatalf("%s：第 %d 枚行带（分给 %q，script 最高类 %v）的确定旗是 %v，账里是 %v",
						page, j, wantNames[j], batchesPRow(batches, j), gotSure[j], wantSure[j])
				}
				nameHist[wantNames[j]]++
				if wantSure[j] {
					sureTrue++
				} else {
					sureFalse++
				}
			}

			// 分派的下游：recognize 按这份路由给每路识别器各点一次批（源:462-463）。
			// 那几笔 rec.width_batches 的**入参宽度向量**就是「这一路吃了哪几枚行带」的真值，
			// 所以拿 indraRouteGroups 的结果按组序映射成宽度向量逐枚比（组员、组序、组数三样一起钉）。
			routes := indraRouteGroups(n, false, indraRecognizerSet{
				// 分组名的顺序是 meta.json 里 vocab_<组> 的键序（源:459 遍历 self.groups 用的就是它），
				// 不是上面那串 script_groups 的类序——两串在同一份 meta.json 里各自存在，别拿错。
				GroupNames: indraGroupNamesOf(meta),
				HasGroup:   hasGroup,
				Script:     true, // 有 ocr.line_groups 这一笔，就等于源:446 那句 self.script is not None
			}, wantNames, wantSure)
			groupOrder := indraGroupNamesOf(meta)
			var afterWB []indraStage
			for i := lgIdx + 1; i < len(stages); i++ {
				if stages[i].Tag == "rec.width_batches" {
					afterWB = append(afterWB, stages[i])
				}
			}
			if len(routes) != len(afterWB) {
				t.Fatalf("%s：Go 的分派要开 %d 路读取，账里 ocr.line_groups 之后却有 %d 笔 rec.width_batches",
					page, len(routes), len(afterWB))
			}
			for ri, rt := range routes {
				wantW := make([]int, len(rt.Sel))
				for k, j := range rt.Sel {
					wantW[k] = widths[j]
				}
				gotW := indraArgInts(t, afterWB[ri], 0)
				if !indraSameInts(gotW, wantW) {
					t.Fatalf("%s：第 %d 路（%s）吃进去的宽度 Go 是 %v，账里是 %v", page, ri+1, rt.Label, wantW, gotW)
				}
				if ri == 0 {
					if rt.Label != indraRecBaseLabel || rt.AsChars {
						t.Fatalf("%s：第一路该是基识别器（%s，token 交下标），Go 给的是 %s（asChars=%v）",
							page, indraRecBaseLabel, rt.Label, rt.AsChars)
					}
				} else if rt.Label != "rec_"+groupOrder[ri-1] || !rt.AsChars {
					t.Fatalf("%s：第 %d 路该是 %s（token 交字符），Go 给的是 %s（asChars=%v）",
						page, ri+1, "rec_"+groupOrder[ri-1], rt.Label, rt.AsChars)
				}
			}
		})
	}
	if rows == 0 {
		t.Fatal("一枚 script.onnx 的行概率都没比过：golden 目录改名了？")
	}
	if sureTrue == 0 || sureFalse == 0 {
		t.Fatalf("确定旗的取值退化了：真 %d 面、假 %d 面，两态各至少要有一枚", sureTrue, sureFalse)
	}
	// 四档组名都得在夹具里真的被分出去过，否则某一档改了 argmax 的取法也没人报警。
	for _, g := range append(append([]string{}, indraGroupBase), groupNames...) {
		if nameHist[g] == 0 {
			t.Fatalf("组名 %q 一次都没被分到（有 %v）", g, nameHist)
		}
	}
	t.Logf("line_groups 对齐：%d 行概率，组名分布 %v，确定旗真 %d 假 %d", rows, nameHist, sureTrue, sureFalse)
}

// indraSameBatchParts 比两组分批（每批内部按序比，批的先后也比）。
func indraSameBatchParts(a, b [][]int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !indraSameInts(a[i], b[i]) {
			return false
		}
	}
	return true
}

// batchesPRow 取第 j 枚行带那一行的类概率（只在报错文案里用，把「为什么旗不对」说出来）。
func batchesPRow(batches []indraScriptBatch, j int) []float32 {
	for _, b := range batches {
		for k, idx := range b.Sel {
			if idx == j {
				ncols := len(b.P) / len(b.Sel)
				return b.P[k*ncols : (k+1)*ncols]
			}
		}
	}
	return nil
}

// indraModelsDirOf 给出厂模型目录（从 indraMetaRel 那枚相对路径推，与 indraTestMeta 同一处）。
func indraModelsDirOf(t *testing.T) string {
	t.Helper()
	path, err := filepath.Abs(indraMetaRel)
	if err != nil {
		t.Fatalf("模型目录算不出来: %v", err)
	}
	return filepath.Dir(path)
}

// indraGroupNamesOf 是 meta.json 里 vocab_<组> 的键序（源:459 遍历 self.groups 用的就是这个序，
// 它决定同一枚行框被两组读到时谁先落账）。
func indraGroupNamesOf(meta indraMeta) []string {
	out := make([]string, len(meta.Groups))
	for i, g := range meta.Groups {
		out[i] = g.Name
	}
	return out
}

// indraHasGroupOf 是「哪几档有对应的分组识别器」这张表（源:331-338 建 self.groups 的那几行）。
func indraHasGroupOf(meta indraMeta) map[string]bool {
	out := make(map[string]bool, len(meta.Groups))
	for _, g := range meta.Groups {
		out[g.Name] = true
	}
	return out
}

// indraGroupVocabOf 按组名取字表。组名是产品码拼出来的（"rec_<组>" 去掉前缀那一截），
// 对不上就说明分派发出了一个 meta.json 里没有的组名，直接红。
func indraGroupVocabOf(t *testing.T, meta indraMeta, name string) indraVocab {
	t.Helper()
	for _, g := range meta.Groups {
		if g.Name == name {
			return g.Vocab
		}
	}
	t.Fatalf("分派发给了组 %q，但 meta.json 的 vocab_<组> 里没有这一套字表（有 %v）",
		name, indraGroupNamesOf(meta))
	return indraVocab{}
}

// indraRequireGroupModels 现查出厂模型目录：每套分组字表都得有对应的 rec_<组>.onnx，
// script.onnx 也得在盘上。否则 hasGroup 与生成 golden 的那台环境不是同一台，
// 这本账里「组名没有识别器就退回 base」那一支就无从对起。
func indraRequireGroupModels(t *testing.T, meta indraMeta) {
	t.Helper()
	dir := indraModelsDirOf(t)
	for _, g := range meta.Groups {
		path := filepath.Join(dir, "rec_"+g.Name+".onnx")
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("分组 %q 的字表在 meta.json 里，但盘上没有 %s：%s（golden 是在四套识别器齐全的环境生成的）",
				g.Name, path, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, indraScriptFile)); err != nil {
		t.Fatalf("盘上没有 %s：%s（分派这本账要的就是它生成的输出）", indraScriptFile, err)
	}
}

// TestIndraRouteBoundaryGolden 差分「夹具盖不到的取值」那本边界账。
//
// 表里每条的期望都由真实现算出（scratch/indra/routegolden.py 把 OrtOCR.orientation 与
// OrtOCR.line_groups 挂上替身会话直接调），这个测试只负责按同一枚输入重放并逐枚比：
//   - orient：平票取靠前、恰好 float32(0.95) 算没过线、第 4 类（竖排）过线与没过线；
//   - lines：同两条口径，加「argmax 落到没有识别器的那一档就退回 base」与多批散点写回。
func TestIndraRouteBoundaryGolden(t *testing.T) {
	root := indraGoldenRoot(t)
	path := filepath.Join(root, indraRouteBoundaryRel)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读边界账 %s: %v（先跑 scratch/indra/routegolden.py 生成）", path, err)
	}
	cases := 0
	for _, line := range indraSplitLines(b) {
		if len(line) == 0 {
			continue
		}
		var c indraBoundaryCase
		if err := json.Unmarshal(line, &c); err != nil {
			t.Fatalf("边界账有一行解不开：%s", err)
		}
		cases++
		t.Run(c.Layer+"/"+c.Case, func(t *testing.T) {
			switch c.Layer {
			case "orient":
				var p []float32
				if err := json.Unmarshal(c.P, &p); err != nil {
					t.Fatalf("%s：概率向量解不开：%s", c.Case, c.P)
				}
				k, err := indraOrientation(p)
				if err != nil {
					t.Fatalf("%s：%s", c.Case, err)
				}
				if k != c.K {
					t.Fatalf("%s：概率 %v 算出类号 %d，真实现记的是 %d", c.Case, p, k, c.K)
				}
			case "lines":
				n := len(c.Widths)
				var rows [][]float32
				var oneDim []float32
				if c.Binary {
					if err := json.Unmarshal(c.P, &oneDim); err != nil {
						t.Fatalf("%s：一维概率解不开：%s", c.Case, c.P)
					}
					if len(oneDim) != n {
						t.Fatalf("%s：%d 枚宽对 %d 枚概率", c.Case, n, len(oneDim))
					}
				} else if err := json.Unmarshal(c.P, &rows); err != nil {
					t.Fatalf("%s：按行的概率解不开：%s", c.Case, c.P)
				} else if len(rows) != n {
					t.Fatalf("%s：%d 枚宽对 %d 行概率", c.Case, n, len(rows))
				}
				flat := []int{}
				for _, part := range c.Parts {
					flat = append(flat, part...)
				}
				if !indraSameInts(flat, c.POrder) {
					t.Fatalf("%s：各批下标串起来是 %v，账里替身按 %v 的行序吐的 p", c.Case, flat, c.POrder)
				}
				hasGroup := map[string]bool{}
				for _, g := range c.Groups {
					hasGroup[g] = true
				}
				batches := make([]indraScriptBatch, len(c.Parts))
				if len(c.Out) != 2 {
					t.Fatalf("%s：返回值该是 [组名数组, 确定旗数组]，账里是 %d 段", c.Case, len(c.Out))
				}
				for bi, part := range c.Parts {
					var p []float32
					if c.Binary {
						p = make([]float32, 0, len(part))
						for _, j := range part {
							p = append(p, oneDim[j])
						}
					} else {
						p = make([]float32, 0, len(part)*len(c.ScriptGroup))
						for _, j := range part {
							p = append(p, rows[j]...)
						}
					}
					batches[bi] = indraScriptBatch{Sel: part, P: p, Binary: c.Binary}
				}
				gotNames, gotSure, err := indraLineGroups(n, batches, c.ScriptGroup, hasGroup)
				if err != nil {
					t.Fatalf("%s：%s", c.Case, err)
				}
				var wantNames []string
				var wantSure []bool
				if err := json.Unmarshal(c.Out[0], &wantNames); err != nil {
					t.Fatalf("%s：组名数组解不开：%s", c.Case, c.Out[0])
				}
				if err := json.Unmarshal(c.Out[1], &wantSure); err != nil {
					t.Fatalf("%s：确定旗数组解不开：%s", c.Case, c.Out[1])
				}
				for j := 0; j < n; j++ {
					if gotNames[j] != wantNames[j] {
						t.Fatalf("%s：第 %d 枚分给 %q，真实现记的是 %q", c.Case, j, gotNames[j], wantNames[j])
					}
					if gotSure[j] != wantSure[j] {
						t.Fatalf("%s：第 %d 枚的确定旗是 %v，真实现记的是 %v", c.Case, j, gotSure[j], wantSure[j])
					}
				}
			case "route":
				n := len(c.Widths)
				hasGroup := map[string]bool{}
				for _, g := range c.Groups {
					hasGroup[g] = true
				}
				// 没有 script.onnx 时源里根本不算 names/sure（源:440 那条初值直接给基识别器），
				// 账里那两枚数组就是空的 —— 只有真跑了 line_groups 的条目才要求它与行框数对齐。
				if c.HasScript && (len(c.Names) != n || len(c.Sure) != n) {
					t.Fatalf("%s：%d 枚行带，账里记了 %d 个组名与 %d 面旗", c.Case, n, len(c.Names), len(c.Sure))
				}
				routes := indraRouteGroups(n, c.Vertical, indraRecognizerSet{
					GroupNames: c.Groups, // 账里的序就是替身建 self.groups 时的插入序（源:331-338）
					HasGroup:   hasGroup,
					Script:     c.HasScript,
				}, c.Names, c.Sure)
				// 把 Go 的路由摊成「哪一路、第几批、吃了哪几枚宽度」的会话调用序列，
				// 与账里真 recognize 点开的调用序逐笔比：路数、路序、每路的分批三样一起钉。
				var got []indraRouteCall
				for _, rt := range routes {
					ws := make([]int, len(rt.Sel))
					for k, j := range rt.Sel {
						ws[k] = c.Widths[j]
					}
					for _, part := range indraWidthBatches(ws, indraMaxBatch, indraMaxRatio, indraMinBucket, indraMaxArea) {
						b := make([]int, len(part))
						for k, pos := range part {
							b[k] = ws[pos]
						}
						got = append(got, indraRouteCall{Label: rt.Label, Widths: b})
					}
					// 基识别器交出词表下标、分组识别器交出字符（源:440 与 :458 那两枚 as_chars）。
					if asChars := rt.Label != indraRecBaseLabel; asChars != rt.AsChars {
						t.Fatalf("%s：%s 这一路的 as_chars 是 %v，按路名该是 %v", c.Case, rt.Label, rt.AsChars, asChars)
					}
				}
				want := indraWantRouteCalls(t, c)
				if len(got) != len(want) {
					t.Fatalf("%s：Go 点开 %d 笔会话，真实现点了 %d 笔", c.Case, len(got), len(want))
				}
				for i := range want {
					if got[i].Label != want[i].Label || !indraSameInts(got[i].Widths, want[i].Widths) {
						t.Fatalf("%s：第 %d 笔 Go 是 %s %v，账里是 %s %v",
							c.Case, i+1, got[i].Label, got[i].Widths, want[i].Label, want[i].Widths)
					}
				}
				if c.HasScript && c.ScriptCalls == 0 && !c.Vertical {
					t.Fatalf("%s：非竖排却一次都没跑 script.onnx，这本账就白跑了", c.Case)
				}
			default:
				t.Fatalf("边界账里冒出没准备的 layer=%q", c.Layer)
			}
		})
	}
	if cases < 20 {
		t.Fatalf("边界账只有 %d 条，盖不住平票/阈值/退回 base/多批/竖排/路序这几族：先重跑 routegolden.py", cases)
	}
}

// indraRouteCall 是一笔识别会话调用：哪一路、这一批吃了哪几枚宽度。
type indraRouteCall struct {
	Label  string
	Widths []int
}

// indraWantRouteCalls 把边界账里的 runs（[["rec",[40,64]], …]）解成同一形状好逐笔比。
func indraWantRouteCalls(t *testing.T, c indraBoundaryCase) []indraRouteCall {
	t.Helper()
	out := make([]indraRouteCall, 0, len(c.RawRuns))
	for _, one := range c.RawRuns {
		if len(one) != 2 {
			t.Fatalf("%s：账里一笔调用该是 [路名, 宽度数组]，实际是 %d 段", c.Case, len(one))
		}
		var label string
		var ws []int
		if err := json.Unmarshal(one[0], &label); err != nil {
			t.Fatalf("%s：路名解不开：%s", c.Case, one[0])
		}
		if err := json.Unmarshal(one[1], &ws); err != nil {
			t.Fatalf("%s：宽度数组解不开：%s", c.Case, one[1])
		}
		out = append(out, indraRouteCall{Label: label, Widths: ws})
	}
	return out
}
