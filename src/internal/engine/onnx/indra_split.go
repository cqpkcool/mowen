//go:build cgo

// Indra 整页流水入口里「recognize 之后、阅读顺序之前」那四道算式：解码、栏沟、切行、清理。
// 逐条对照 scratch/indra/venv2/Lib/site-packages/indra_ocr/pipeline.py 的
// `_is_space:586`、`_decode:589-600`、`gutter_cuts:563-582`、`split_line:602-636`、
// `tidy_lines:928-992` 与那五枚常量（SPLIT_GAP/CELL_GAP/GUTTER_GAP/GUTTER_EDGES/MARKER_GAP）。
//
// 谁调这些：`assemble:775-913` 那一页里，每枚行框的读法先过 gutter_cuts 找栏沟切点、
// 再过 split_line 按间隙切成段、所有段一起进 tidy_lines 丢引导符行并孤立记号、
// 最后才轮到 reading_order。这四道都不碰 ONNX 会话，只看 token 清单与行框。
//
// 三条容易看漏的口径（都是账里点名钉着的）：
//   - **主字表的下标才算「空白」**：`_is_space` 拿 token 的值同时跟「一枚空格字符」和
//     `vocab.index.get(" ")` 比（源:586），而 `index` 是 dict comprehension，同名 token 出现两次时
//     **最后一次**赢（vocab.py:161），不是第一次。分组识别器交回的是字符 token，它那一套字表
//     跟这里无关——这里只看主字表（assemble:816 传的就是 `self.vocab.index.get(" ")`）。
//   - **行框是 float32、token 的 x 是 float64**：detect 出来的 boxes 落成 np.float32 数组，
//     而 token 的 x 来自 `(ix0 + (t+0.5)*stride*f).tolist()`（源:501）即 float64。
//     于是同一个算式里两种精度混着走：`b[3]-b[1]` 是 float32 减法，`c - a <= GUTTER_GAP*h` 是
//     float64；numpy 那句 `np.abs(rights - gl) < 0.5*h` 里 float32 数组减 Python 标量**仍是
//     float32**（标量先落到数组的 dtype），所以下面凡是对 boxes 列做的比较都按 float32 写。
//   - **切段只看原始 x，页的基向不参与几何**：split_line 的切点、外扩、夹回全都用 token 的原始
//     x；RTL 页的镜像是 assemble 里 `geo()` 那一步（源:797-802）干的。账里的
//     split:rtl_page_forced_flip 与 split:ltr_page_same_geometry 用同一枚行框在两枚取值下各记一笔，
//     **框逐枚相同、文本按各自的强制基向翻转**，钉的就是这一条。
//
// 刻意不搬的那一支：`_decode` 里「token 是三元组」那条 PDF 文字层支路（源:595 的 `len(toks[0]) == 2`
// 为假、以及 tidy_lines:980 那句 `(sp, x, *toks[-1][2:])` 带出来的第三枚）。文字层整条链按移植裁定
// 整删，本仓的 indraToken 天生只有「字符 + x」或「下标 + x」两元，所以账里也没有它的任何一笔。
//
// 判据是 scratch/indra/goldens/split_boundary.jsonl（splitgolden.py 现调真实现记的六族账：
// 常量对照、真 _is_space、真 _decode、真 gutter_cuts、真 split_line、真 tidy_lines；
// 每族的笔数由判据里的家族账面钉死，账与账面不同批改就当场红）。

package onnx

import (
	"math"
	"regexp"
	"strings"
	"unicode/utf8"
)

// 行切分与清理的五枚阈值（源:50-53 与 916-925 的模块级常量）。
// 取值对照由账里的 consts:gaps 那一笔现量（改源侧的数不改这里，判据当场红）。
const (
	indraSplitGap    = 3.0 // 检测器把两枚单元格并成一行的间隙下限（行高的倍数）
	indraCellGap     = 1.8 // 表格行按更小的间隙切成单元格
	indraGutterGap   = 1.6 // 有别行边对齐时，更小的间隙也算栏沟
	indraGutterEdges = 3   // 要几枚别行的边对齐（半边落在半行高窗内）
	indraMarkerGap   = 2.5 // 列表记号与它那一项目的最远距离（行高的倍数）
)

// 间隙边与切段外扩用的那两枚系数：源里是裸字面量 0.35 与 0.5（gutter_cuts:574、split_line:632、
// tidy_lines:965 与 968）。提成名字只为了让各处的 0.35/0.5 各归各的：换框时外扩的是 0.35 行高，
// 栏沟边内缩的也是 0.35 行高，但它们是独立算式，别当一枚旋钮一起改。
const (
	indraGapEdgeFrac = 0.35 // 间隙边内缩 / 切段外扩的行高比例
	indraAlignFrac   = 0.5  // 「别行的边对齐」与「同行重叠」的窗宽（行高的倍数）
	indraMarkerLow   = -0.3 // 记号与项目可以重叠到这个项目里这么深（行高的倍数）
)

// indraMinLineH 是源里 `max(1.0, float(b[3]-b[1]))` 那枚 1.0：一行的行高再矮也按 1 算，
// 否则 0.2 高的薄片会让所有阈值（1.6h/3h/0.5h 窗）一起缩到没有。账里 gutter:tiny_height_clamped
// 与 split:tiny_line_height 两笔各量到一个后果。
const indraMinLineH = 1.0

// indraLeaderChars 是纯引导符那枚集合（源:916 的 LEADER_CHARS，点线、下划线、破折号一类）。
var indraLeaderChars = map[rune]bool{
	'.': true, '·': true, '…': true, '‥': true, '_': true,
	'-': true, '–': true, '—': true, '=': true,
}

// indraDashChars 是破折号那一小撮（源:917 的 DASHES）：单独的短横可能是空表格单元，别丢。
var indraDashChars = map[rune]bool{'-': true, '–': true, '—': true}

// indraTidyBulletChars 是列表记号那枚集合（源:918 的 BULLETS，不含破折号）。
// 名字带 tidy 是为了和 indra_order.go 里那串 `indraBulletChars`（reading_order 的特征列用）分开：
// 两串字符互不相同，混用会让版面特征列与记号清理各拿错一套。
var indraTidyBulletChars = map[rune]bool{
	'•': true, '◦': true, '▪': true, '▫': true, '●': true, '○': true,
	'■': true, '□': true, '‣': true, '⁃': true, '∙': true, '*': true,
}

// indraEnumeratorRe 是源:920-922 那枚 ENUMERATOR。
//
// 两处口径要钉：
//   - Python 用 fullmatch，所以这里显式加 `^…$`（Go 的 `$` 缺省就是全文末尾，不是「行尾」）；
//   - Python 的 `\d` 在 str 模式按 Unicode Nd 走（含阿拉伯-印度数字、全角数字），
//     Go 的 `\d` 只是 [0-9]，所以这里写 `\p{Nd}`，否则「一枚阿拉伯-印度数字加句点」两边判据不同。
var indraEnumeratorRe = regexp.MustCompile(
	`^(?:(?:\p{Nd}{1,3}|[A-Za-z])[.)]|\((?:\p{Nd}{1,3}|[A-Za-z]|[ivxlcIVXLC]{1,5})\))$`)

// indraSegment 是 split_line 交出的一段（源:602 那句返回的 (box, text, tokens) 三元组）。
//
// Box 是 [4]float64 而不是 [4]float32：源里返回的是 Python 清单，元素**谁的类型就交谁的**——
// box[1]/box[3] 那两枚原样从行框来（float32 精确加宽），而按 token 外扩再夹回的那两枚是
// float64 算式的结果（没舍到 float32）。落到 assemble:805 的 np.array(nb, np.float32) 才统一，
// 所以切分这一步的账记的是**加宽前的值**（split:tiny_line_height 那笔的 0.30000001192092896 就是证据）。
type indraSegment struct {
	Box  [4]float64
	Text string
	Toks []indraToken
}

// indraReadCtx 是这四道算式要的两枚会话外字段：主字表与页面基向（源里就是 self.vocab 与 self._page_rtl）。
type indraReadCtx struct {
	vocab indraVocab
	// spaceID/hasSpace 是 `vocab.index.get(" ")` 的两态（这套字表没空格 token 时 Python 拿到 None）。
	spaceID  int64
	hasSpace bool
	// pageRTL 由 assemble:794 现算，_decode 的强制基向读它。
	pageRTL bool
}

// newIndraReadCtx 按源:794 那一步建上下文：pageRTL 是「整页字母里 RTL 比非 RTL 多」的结果，
// 由 assemble 现算后交进来（本层不自己数，免得和 geo() 那一步分家）。
func newIndraReadCtx(v indraVocab, pageRTL bool) indraReadCtx {
	id, ok := indraVocabSpaceID(v)
	return indraReadCtx{vocab: v, spaceID: id, hasSpace: ok, pageRTL: pageRTL}
}

// indraVocabSpaceID 取主字表里那枚空格的**下标**（源:587 的 `vocab.index.get(" ")`）。
//
// 返回 false 表示这套字表压根没有空格 token（Python 拿到 None）：这时 _is_space 对码位 token 恒假，
// tidy_lines 也不会往清单里插空白。下标按「最后一次出现」算，因为源里的 index 是 dict comprehension
// （vocab.py:161），同名 token 后写的赢。
func indraVocabSpaceID(v indraVocab) (int64, bool) {
	found := false
	var id int64
	for i, c := range v.chars {
		if c == " " {
			id, found = int64(i+1), true
		}
	}
	return id, found
}

// indraIsSpace 判一枚 token 是不是空白（源:586 `_is_space`）。
//
// 按 token 的**值**判，两种 token 各比各的那一枚：字符 token 比空格字符，码位 token 比空格下标。
// 源里是一句 `tok == " " or tok == space`，两类值不会互相撞上（字符串永远不等于整数下标），
// 所以这里按 IsChar 分派是等价的写法。字表没空格时码位那一支恒假（源里是跟 None 比）。
func (c indraReadCtx) indraIsSpace(t indraToken) bool {
	if t.IsChar {
		return t.Char == " "
	}
	return c.hasSpace && t.ID == c.spaceID
}

// indraDecode 读出一串 token 的文本（源:589-600 `_decode`）。
//
// 两支按**第一枚** token 的形态分（源:593 那句 `isinstance(toks[0][0], str)`）：
//   - 字符 token：连起来、按空白折成单空格（源:594 的 `" ".join("".join(...).split())`，
//     首尾空白就此没掉），过 NFC 把拆开的谚文字母合回音节，行里有 RTL 字母就 flip
//     （基向：`self._page_rtl or None` —— 页不是 RTL 时交 None 让 flip 自己数，账里
//     decode:char_mixed_majority_ltr_auto/forced 两笔钉的就是这一枚或运算）；
//   - 码位 token：交主字表 decode（源:600，含空白下标的取舍与命令 token 后补空格那几条，
//     都在 indra_vocab.go 的 indraDecode 里，账是 vocab_decode.jsonl 那本）。
//
// 空清单走第二支并返回空串（源:593 的 `if toks` 短路），split_line 对低置信度那枚 ("", conf, [])
// 的读法就落到这里（decode:empty_toks、split:empty_toks 两笔）。
func (c indraReadCtx) indraDecode(toks []indraToken) string {
	if len(toks) > 0 && toks[0].IsChar {
		var sb strings.Builder
		for _, t := range toks {
			sb.WriteString(t.Char)
		}
		text := strings.Join(strings.Fields(sb.String()), " ")
		text = indraNFC(text)
		if indraRtlHasRtl(text) {
			var base *bool
			if c.pageRTL {
				t := true
				base = &t
			}
			text = indraRtlFlip(text, true, base)
		}
		return text
	}
	ids := make([]int64, len(toks))
	for i, t := range toks {
		ids[i] = t.ID
	}
	return c.vocab.indraDecode(ids)
}

// indraLineH 是一行的计算行高（源里三处都写 `max(1.0, float(b[3]-b[1]))`）。
// 减法按 float32 走（b 是 np.float32 数组的一行），再加宽成 float64。
func indraLineH(box []float32) float64 {
	return max(indraMinLineH, float64(box[3]-box[1]))
}

// indraGutterCuts 数出每行里「坐在栏沟上」的那些间隙中点（源:563-582）。
//
// 一道间隙要同时过三关：
//   - 比 GUTTER_GAP 行高还宽；
//   - 间隙的两条边（各内缩 0.35 行高）上，别行的**右沿对齐左边**或**左沿对齐右边**，
//     半边落在 0.5 行高窗内；本行自己的边不算（源:578 那句 `near[i] = False`，
//     账里 gutter:self_edge_excluded 就是量它——去掉这句那一笔会多出一个切点）；
//   - 齐的边 >= GUTTER_EDGES 枚。
//
// 返回的长度永远是行数（没切点的行留空清单），源里逐行 append 到 cuts 就是这个形状。
// 栏沟边的比较按 float32 走（rights/lefts 是 float32 数组，numpy 把 Python 标量落到数组的 dtype 再算）。
func (c indraReadCtx) indraGutterCuts(boxes []float32, lines [][]indraToken) [][]float64 {
	n := len(boxes) / 4
	cuts := make([][]float64, n)
	for i := 0; i < n; i++ {
		b := boxes[i*4 : i*4+4]
		h := indraLineH(b)
		xs := make([]float64, 0, len(lines[i]))
		for _, t := range lines[i] {
			if !c.indraIsSpace(t) {
				xs = append(xs, t.X)
			}
		}
		mine := []float64{}
		win := float32(indraAlignFrac * h)
		for k := 0; k+1 < len(xs); k++ {
			a, cc := xs[k], xs[k+1]
			if cc-a <= indraGutterGap*h {
				continue
			}
			gl, gr := float32(a+indraGapEdgeFrac*h), float32(cc-indraGapEdgeFrac*h)
			edges := 0
			for j := 0; j < n; j++ {
				if j == i {
					continue
				}
				if math.Abs(float64(boxes[j*4+2]-gl)) < float64(win) ||
					math.Abs(float64(boxes[j*4]-gr)) < float64(win) {
					edges++
				}
			}
			if edges >= indraGutterEdges {
				mine = append(mine, (a+cc)/2)
			}
		}
		cuts[i] = mine
	}
	return cuts
}

// indraSplitLine 把一行按间隙（或栏沟切点）切成段（源:602-636）。
//
// 切判定只有两条形：`x-prev > gap*h`、以及 `at` 里有落点严格夹在 prev 与 x 之间（`prev < c < x`，
// 两端都不含）。两枚阈值各钉各的账：split:gap_exactly_at_threshold 与 split:gap_just_over_threshold
// 是同一枚行框只差 1，split:at_outside_gap_ignored 量「夹在外面不切」。
// 源里那句 `at = sorted(at or [])` 只是排个序，判定是 any(...)，与序无关，所以这里不再排序。
//
// 空白 token 不参与这两条形，也不移动 prev（源:614 那句在 `not _is_space` 里面），
// 但它**跟着当前段**进清单（split:spaces_ride_with_previous_segment：两段里第一段带着两枚空白，
// 而外扩用的 xs 又把空白摘掉）。
//
// 没切开时原样交回（源:623：框就是 `list(box[:4])`，文本是整串 _decode 不 strip）；
// 切开才逐段 strip 并按 token 的 x 外扩 0.35 行高、再夹回原框（源:625-635）。
// 那道 `if text and xs` 守卫照源保留，但它在这套切分形状下走不到（每段都以一枚非空白 token 开头），
// 所以账里没有它的笔，台账也不给它格子。
func (c indraReadCtx) indraSplitLine(box [4]float32, toks []indraToken, gap float64, at []float64) []indraSegment {
	h := indraLineH(box[:])
	segs := [][]indraToken{{}}
	var prev *float64
	for _, t := range toks {
		x := t.X
		if !c.indraIsSpace(t) {
			if prev != nil && (x-*prev > gap*h || indraAnyBetween(at, *prev, x)) {
				segs = append(segs, nil)
			}
			v := x
			prev = &v
		}
		segs[len(segs)-1] = append(segs[len(segs)-1], t)
	}
	if len(segs) == 1 {
		return []indraSegment{{
			Box:  [4]float64{float64(box[0]), float64(box[1]), float64(box[2]), float64(box[3])},
			Text: c.indraDecode(toks),
			Toks: toks,
		}}
	}
	var out []indraSegment
	for _, sg := range segs {
		text := strings.TrimSpace(c.indraDecode(sg))
		xs := make([]float64, 0, len(sg))
		for _, t := range sg {
			if !c.indraIsSpace(t) {
				xs = append(xs, t.X)
			}
		}
		if text == "" || len(xs) == 0 {
			continue
		}
		out = append(out, indraSegment{
			Box: [4]float64{
				max(float64(box[0]), indraMinF64(xs)-indraGapEdgeFrac*h),
				float64(box[1]),
				min(float64(box[2]), indraMaxF64(xs)+indraGapEdgeFrac*h),
				float64(box[3]),
			},
			Text: text,
			Toks: sg,
		})
	}
	return out
}

// indraAnyBetween 是源:616 那句 `any(prev < c < x for c in at)`：严格夹在两段之间才算。
func indraAnyBetween(at []float64, prev, x float64) bool {
	for _, c := range at {
		if c > prev && c < x {
			return true
		}
	}
	return false
}

// indraMinF64/indraMaxF64 是一串 float64 的两极（源里的内置 min/max，清单非空由调用点保证）。
func indraMinF64(v []float64) float64 {
	m := v[0]
	for _, x := range v[1:] {
		m = min(m, x)
	}
	return m
}

func indraMaxF64(v []float64) float64 {
	m := v[0]
	for _, x := range v[1:] {
		m = max(m, x)
	}
	return m
}

// indraTidyLines 丢掉纯引导符的行、把孤立的列表记号并回它那一项目（源:928-992）。
//
// 两趟扫描按源里的顺序：
//   - 第一趟判「整行只剩引导符」：去掉空格后的每一枚都在 LEADER 里，且满足
//     枚数 >= 3、或框宽 >= 3 倍行高（CTC 把一条点线读成一枚 "."）、或一枚破折号都没有
//     这三条之一，才丢；孤零零一枚短横留着——它可能是个空表格单元。
//   - 第二趟只处理**还留着**的孤立记号（BULLETS 里的单字符，或整枚匹配 ENUMERATOR 的编号），
//     在同项目里挑「行重叠 >= 0.5 倍较矮那枚行高、且间距在 [indraMarkerLow*h, MARKER_GAP*较高那枚] 里」
//     的**最近**一枚（gap 在 LTR 页从记号右沿往右量，RTL 页从左沿往左量），把文本并过去
//     （`f"{t} {tj.strip()}"`，中间恒一枚空格）并把两枚框并成外接框。
//     只有 LTR 页才同时并 token（源:979 那句 `not rtl`），插的那枚空白跟着被并方：
//     字符 token 用 " "，码位 token 用主字表的空格下标，**字表没空格时不并 token**
//     （账里 tidy:marker_space_none_skips_token_join 走的就是这一支）；
//     两边 token 不同类时也只并文本（tidy:marker_mixed_kinds_no_token_join）。
//
// 三处形状别「优化」：h/w 在开头一次性按 float32 数组算好（记号并框之后不重算）；
// 选最近那枚用的是 `gap < best_gap`，**恰好相等时先扫到的那枚赢**（下标小的）；
// 并框写回的是 float32 数组，所以后面的记号看到的是并好之后的外接框（tidy:two_markers_two_items
// 那一笔里第二枚记号就是对着已经变宽的第一项目量的）。
func indraTidyLines(boxes []float32, rec []indraReading, rtl bool, spaceID int64, hasSpace bool) ([]float32, []indraReading) {
	n := len(rec)
	keep := make([]bool, n)
	for i := range keep {
		keep[i] = true
	}
	out := make([]indraReading, n)
	copy(out, rec)
	b := make([]float32, len(boxes))
	copy(b, boxes)

	h := make([]float32, n)
	w := make([]float32, n)
	for i := 0; i < n; i++ {
		h[i] = b[i*4+3] - b[i*4+1]
		w[i] = b[i*4+2] - b[i*4]
	}
	for i := 0; i < n; i++ {
		core := strings.ReplaceAll(out[i].Text, " ", "")
		if core == "" || !indraAllInSet(indraLeaderChars, core) {
			continue
		}
		wide := w[i] >= 3*h[i]
		if utf8.RuneCountInString(core) >= 3 || wide || !indraAnyInSet(indraDashChars, core) {
			keep[i] = false
		}
	}
	for i := 0; i < n; i++ {
		t := strings.TrimSpace(out[i].Text)
		if !keep[i] || !indraIsLoneMarker(t) {
			continue
		}
		best, bestGap := -1, float32(0)
		for j := 0; j < n; j++ {
			if j == i || !keep[j] || strings.TrimSpace(out[j].Text) == "" {
				continue
			}
			ov := min(b[i*4+3], b[j*4+3]) - max(b[i*4+1], b[j*4+1])
			if ov < indraAlignFrac*min(h[i], h[j]) {
				continue
			}
			var gap float32
			if rtl {
				gap = b[i*4] - b[j*4+2]
			} else {
				gap = b[j*4] - b[i*4+2]
			}
			low, high := indraMarkerLow*h[i], indraMarkerGap*max(h[i], h[j])
			if low <= gap && gap <= high && (best < 0 || gap < bestGap) {
				best, bestGap = j, gap
			}
		}
		if best < 0 {
			continue
		}
		tj, cj, kj := out[best].Text, out[best].Conf, out[best].Toks
		// 源:976 那枚 `chars = bool(kj) and isinstance(kj[0][0], str)`：被并方有没有 token、是不是字符 token。
		kjIsChar := len(kj) > 0 && kj[0].IsChar
		var sp *indraToken
		if kjIsChar {
			sp = &indraToken{Char: " ", IsChar: true}
		} else if hasSpace {
			sp = &indraToken{ID: spaceID}
		}
		if !rtl && len(out[i].Toks) > 0 && len(kj) > 0 && sp != nil && out[i].Toks[0].IsChar == kjIsChar {
			// 源:980：把记号自己的 token 全带上、再补一枚空白，然后接项目的 token。
			x := float64(b[i*4+2]+b[best*4]) / 2
			spt := *sp
			spt.X = x
			joined := make([]indraToken, 0, len(out[i].Toks)+1+len(kj))
			joined = append(joined, out[i].Toks...)
			joined = append(joined, spt)
			joined = append(joined, kj...)
			kj = joined
		}
		out[best] = indraReading{Text: t + " " + strings.TrimSpace(tj), Conf: cj, Toks: kj}
		b[best*4] = min(b[i*4], b[best*4])
		b[best*4+1] = min(b[i*4+1], b[best*4+1])
		b[best*4+2] = max(b[i*4+2], b[best*4+2])
		b[best*4+3] = max(b[i*4+3], b[best*4+3])
		keep[i] = false
	}
	var gb []float32
	var gr []indraReading
	for i := 0; i < n; i++ {
		if !keep[i] {
			continue
		}
		gb = append(gb, b[i*4], b[i*4+1], b[i*4+2], b[i*4+3])
		gr = append(gr, out[i])
	}
	return gb, gr
}

// indraAllInSet/indraAnyInSet 是源里那两句 `set(core) <= LEADER_CHARS` 与 `set(core) & DASHES`：
// 按码位判，空串两边都判假（前者是「每一枚都在」，后者是「有一枚在」；调用点已先排除空串）。
func indraAllInSet(set map[rune]bool, s string) bool {
	for _, r := range s {
		if !set[r] {
			return false
		}
	}
	return true
}

func indraAnyInSet(set map[rune]bool, s string) bool {
	for _, r := range s {
		if set[r] {
			return true
		}
	}
	return false
}

// indraIsLoneMarker 判一行文本是不是孤立的列表记号（源:959 那句 `t in BULLETS or ENUMERATOR.fullmatch(t)`）。
// 枚数按码位：多字符的串在源里对 set 恒假，所以只有恰一枚码位才可能进 BULLETS 那一支。
func indraIsLoneMarker(t string) bool {
	if t == "" {
		return false
	}
	if r := []rune(t); len(r) == 1 && indraTidyBulletChars[r[0]] {
		return true
	}
	return indraEnumeratorRe.MatchString(t)
}

// indraRuneSetSorted 把一枚码位集合摊成升序清单，给判据比账里那三行 sorted(...)。
func indraRuneSetSorted(set map[rune]bool) []rune {
	out := make([]rune, 0, len(set))
	for r := range set {
		out = append(out, r)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}
