//go:build cgo

// Indra 装配段的**行输出路**：assemble 里从「行框 + 读法」走到 page.lines 的那一小段
// （源:pipeline.py 的 assemble:775-863 里的 792-795、797-803、806-818、819-824、853-863）。
//
// 逐条对照：
//   - 792-794 页面基向：整页字母里 RTL 的**比非 RTL 的多**才算 RTL 页（严格大于 ⇒ 平局与空页都留 LTR），
//     字母的判定是 str.isalpha()（= Go 的 unicode.IsLetter，只认 L*，不含附加符号 Mn 与数字字母 Nl）；
//   - 795 与 797-803 geo()：LTR 页原样返回同一枚数组，RTL 页交一份**左右镜像的 float32 副本**
//     （右式两枚都从原数组取值，赋值不会互相污染；宽度是 wh[0] 的 float）；
//   - 806-816 栏沟切点 → 逐行切段 → tidy_lines（切段框在 `np.array(nb, np.float32)` 那一步落回 float32，
//     所以切分那层的 float64 段框到这里才舍一次；源里也是这样，段框的账记在 split 那一族）；
//   - 817-818 文本清单 + 阅读顺序（顺序模型吃的就是**镜像后**的框）；
//   - 819-824 竖排支：`vertical` 且顺序模型带布局头时，行序改由 xycut_blocks 的块序给出（源:823-824）；
//   - 853 注解只认 `vertical` 这一枚开关（竖排就是 "order=xycut"，与 layout 在不在无关）；
//   - 856-863 收尾：按 order 取行，框四位各 round 到一位小数、置信度 round 到四位、文本原样。
//
// **刻意不搬的两段**（都不是遗漏，是这套模型走不到）：
//   - 832-852 的 `elif layout is not None and layout[2] is not None:`：那段要 table 头的输出（outs[3]），
//     而源:655 的 `tab = outs[3][0] if len(outs) > 3 and self.table_heads else None` 里
//     `table_heads` 出厂是 False（源:262 的字段缺省）⇒ layout[2] 恒为 None，整段是死支；
//   - 831 与 862 之后那半段（page_blocks/page_markdown 与 pictures）：markdown 不在本移植的出口里
//     （产品的 OCR 出口只交行），所以 819-831 里**只留下对 order 的那两行**——same/cls 只喂给
//     page_blocks/page_markdown，这里没有读者，不搬它们也就没有空转的矩阵构造。
//
// 判据是 goldens/assemble_boundary.jsonl 的 17 笔（由 scratch/indra/assemblegolden.py 起真 assemble
// 现跑现记：六笔基向、三笔切分与清理的后果、三笔舍入边界、三笔竖排、一笔空页、一笔读法截断）。
// 那本账把阅读顺序换成桩函数，桩把**交给它的那枚数组**一并记账——所以 geo 的镜像与 dtype 也是判据的一部分。

package onnx

import "unicode"

// indraPageLine 是 page.lines 里的一行（源:856-863 的 Line）：框的四位各 round 到一位小数、
// 置信度 round 到四位、文本原样。框是**镜像之前**的那枚（页上的真实坐标），RTL 页不翻。
type indraPageLine struct {
	Box  [4]float64
	Text string
	Conf float64
}

// indraOrderFn 是装配段与外界的接缝，对应源:818 那句 `self.reading_order(geo(boxes), texts, wh)`。
//
// 入参 boxes 是拍平的行主序 float32（RTL 页已镜像）、texts 与之一一对应、wh 是 (宽, 高)。
// 出参 order 是行号序（长度应与行数相同）、hasLayout 是让「顺序模型返回了布局头」这件事穿出来
// （源里就是 `layout is not None`）——竖排支只认它。boxes 归调用方所有，接缝不许改它。
type indraOrderFn func(boxes []float32, texts []string, wh [2]int) (order []int, hasLayout bool)

// indraPageRTL 判整页基向（源:792-794）：数整页**字母**（str.isalpha() = L* 类）里的 RTL 数，
// 严格大于一半才算 RTL 页。平局留 LTR、空页留 LTR——这两态各有一笔账（tie_stays_ltr 与 no_letters）。
//
// 附加符号不算字母：希伯来文的 niqqud（Mn）自身确实是 RTL 码位，但 str.isalpha() 对它判假，
// 把它们数进来就会把整页翻向（marks_not_counted 那一笔量的就是这件事：若不过滤，4/6 是 RTL ⇒ 镜像）。
func indraPageRTL(rec []indraReading) bool {
	letters, nrtl := 0, 0
	for _, r := range rec {
		for _, c := range r.Text {
			if !unicode.IsLetter(c) {
				continue
			}
			letters++
			if indraRtlIsRtl(c) {
				nrtl++
			}
		}
	}
	return nrtl > letters-nrtl
}

// indraGeoMirror 是源:797-803 的 geo() 在 RTL 页上的那支：把每行的左右沿按页宽翻过来
// （x0' = W - x2、x2' = W - x0），y 两位原样。LTR 页不调它（源里是原样返回同一枚数组）。
//
// 两条别「优化」：
//   - 两枚右式都从**原数组**取（源:801 的元组赋值是一次求值）——先写 m[0] 再拿 m[0] 算 m[2] 会翻两次；
//   - 算式按 float32 走：源里是 numpy 的弱标量提升（Python 的 float 宽度落到数组的 float32 再算）。
//     与「先按 float64 算完再舍回 float32」在页坐标量级上恒同（两枚 float32 的差在 float64 里精确、
//     float32 的加减又是精确差的一次正确舍入），所以这里直接用 float32 减法，省一次转换。
//     账里 mirror_float32 那一笔（宽 1001、右沿 33.3）钉的就是这次舍入的结果 967.7000122070312。
func indraGeoMirror(boxes []float32, width float32) []float32 {
	m := make([]float32, len(boxes))
	copy(m, boxes)
	for i := 0; i+3 < len(boxes); i += 4 {
		m[i] = width - boxes[i+2]
		m[i+2] = width - boxes[i]
	}
	return m
}

// indraAssemble 是装配段的行输出路（源:775-863）：页面基向 → 切段 → 清理 → 阅读顺序（含竖排支）→
// 收尾成行。返回行清单与 note（"order=model" 或 "order=xycut"）。
//
// 三处形状照源别改：
//   - 源:807 的 `zip(boxes, rec, cuts)` 是**三路截断**：读法与行框数不一致时按短的算（conf_rounding
//     那一笔一半的框数就是这么丢的），所以这里也按 min(len(boxes)/4, len(rec), len(cuts)) 走；
//   - 源:806 的 `if len(boxes)`：行框为空时连 gutter_cuts 都不调；
//   - 源:812 的 `np.array(nb, np.float32)`：段框的 float64 在这一步才落回 float32（切分那层的账
//     记的是加宽前的值），所以这里是段框唯一的舍入点。
func indraAssemble(
	v indraVocab, wh [2]int, boxes []float32, rec []indraReading, vertical bool, read indraOrderFn,
) ([]indraPageLine, string) {
	rtl := indraPageRTL(rec)
	ctx := newIndraReadCtx(v, rtl)

	n := len(boxes) / 4
	rows := n
	if len(rec) < rows {
		rows = len(rec)
	}
	// 栏沟只数行框，不看读法；读法比框少时后面那几行的 token 清单是空的（zip 本来就截在 rows）。
	var cuts [][]float64
	if n != 0 {
		lines := make([][]indraToken, n)
		for i := 0; i < rows; i++ {
			lines[i] = rec[i].Toks
		}
		cuts = ctx.indraGutterCuts(boxes, lines)
	}

	segBoxes := make([]float32, 0, n*4)
	segRec := make([]indraReading, 0, n)
	for i := 0; i < rows && i < len(cuts); i++ {
		box := [4]float32{boxes[i*4], boxes[i*4+1], boxes[i*4+2], boxes[i*4+3]}
		for _, s := range ctx.indraSplitLine(box, rec[i].Toks, indraSplitGap, cuts[i]) {
			for k := 0; k < 4; k++ {
				segBoxes = append(segBoxes, float32(s.Box[k]))
			}
			segRec = append(segRec, indraReading{Text: s.Text, Conf: rec[i].Conf, Toks: s.Toks})
		}
	}
	spaceID, hasSpace := indraVocabSpaceID(v)
	boxes, rec = indraTidyLines(segBoxes, segRec, rtl, spaceID, hasSpace)

	texts := make([]string, len(rec))
	for i := range rec {
		texts[i] = rec[i].Text
	}
	geo := boxes
	if rtl {
		geo = indraGeoMirror(boxes, float32(wh[0]))
	}
	order, hasLayout := read(geo, texts, wh)
	if vertical && hasLayout {
		// 源:823-824：块序摊平。交进去的是**没镜像**的 boxes（源:823 写的也是 boxes[:, :4]，
		// 不是上面 geo() 过的那枚），min_gap 吃 xycut_blocks 的缺省 1.0。
		flat := make([]int, 0, len(boxes)/4)
		for _, blk := range indraXycutBlocks(boxes, 1) {
			flat = append(flat, blk...)
		}
		order = flat
	}
	note := "order=model"
	if vertical {
		note = "order=xycut"
	}

	lines := make([]indraPageLine, 0, len(order))
	for _, i := range order {
		lines = append(lines, indraPageLine{
			Box: [4]float64{
				indraRoundPy(float64(boxes[i*4]), 1),
				indraRoundPy(float64(boxes[i*4+1]), 1),
				indraRoundPy(float64(boxes[i*4+2]), 1),
				indraRoundPy(float64(boxes[i*4+3]), 1),
			},
			Text: rec[i].Text,
			Conf: indraRoundPy(rec[i].Conf, 4),
		})
	}
	return lines, note
}
