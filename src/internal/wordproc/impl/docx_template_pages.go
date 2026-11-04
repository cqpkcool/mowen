package impl

// 模板快照的另外两半：这份文档由哪几类页面拼起来，以及页眉页脚长什么样。
//
// 与 docx_template.go 的分工：那一份读的是 styles.xml（命名样式表），回答「一段套哪条样式时
// 长什么样」；这一份读的是正文的 w:sectPr 与 header/footer 部件，回答「这份模板分成几种页面、
// 每种页面用什么纸、页眉页脚写了什么」。两者同属一份 StyleTemplate，因为上传那一刻只解一次包。
//
// 三条承重口径，改这一层前先读：
//  1. 页型是**判**出来的，所以每条都带判据与确定度（spi.PageCertain / spi.PageGuess）。
//     判据只认文件里真有的东西：TOC 域、分节符、显式分页符、居中段数、字号倍数、段数。
//     不带判据的结论在模板换了形状之后只会显得像胡说；确定与推测混成一档就等于拿推测冒充事实。
//  2. 以「段落区间」而不是「页」为单位：Go 侧没有字体度量，算不出物理页边界（与 docx_page.go
//     顶部那条「不算行、不算页」同一条裁定）。能确定的只有分节符与显式分页符切出来的块。
//  3. 页眉页脚读到、但写侧一个旋钮都没有。那**不是**不读的理由（不读就永远不知道模板的页眉
//     有没有下边线、页码在哪一侧），而是必须在快照里如实交出、由调用方点名边界的事。
//
// 复用而不是另造的两处：段落读数走同一个 measureParas（页眉部件是 Word 里独立的故事，
// 但取层次序与正文完全同一条）；页面设置走同一个 wml.ReadSectPr + pageDense。
// 各写一份的话，「同一节在预览里是 A4、在模板清单里是 Letter」这种分叉迟早会来。

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
	"github.com/mowen/mowen-go/src/internal/wordproc/wml"
)

// pageSpan 一块连续内容：同一节里、被分节符或显式分页符切出来的一段段落区间。
type pageSpan struct {
	from, to, section int
}

// readPageKinds 判这份模板由哪几类页面拼起来。
//
// 正文段落读数失败时**不报错也不静默**：样式表那一半已经读成功了，页型只是附加事实，
// 于是回 nil 并记一条说明——调用方看得见「这一趟没判页型，因为正文读不出来」，
// 而不是拿到一张空表以为「这份文档没有页面」。
func readPageKinds(d *document, ss *styleSheet, t *spi.StyleTemplate) []spi.PageKind {
	if len(d.paras) == 0 {
		t.Warn("页面类型没判：正文里一个段落都没有。")
		return nil
	}
	lay := &spi.Layout{Format: "docx", Engine: "docx"}
	paraAt := make(map[int64]int, len(d.paras))
	for i, p := range d.paras {
		paraAt[p.Start] = i
	}
	objs := newObjectsReader(d)
	objs.buildImages(paraAt)
	paras, err := measureParas(d, ss, loadNumbering(d), lay, objs)
	if err != nil {
		t.Warn("页面类型没判：正文段落读数失败（%s）。", err)
		return nil
	}
	// 读数那趟的说明原样合并（去重）：它们是「哪些数是替 Word 补的」这一层真话，
	// 页型判据里有字号倍数，补出来的字号在哪里出现过必须说得出。
	for _, w := range lay.Warnings {
		warnOnce(t, w)
	}
	secOf := paraSection(d)
	spans := pageSpans(d, paras, secOf)
	toc := tocFieldRanges(d)
	body := bodySizePt(ss)
	secs := d.sections()
	out := make([]spi.PageKind, 0, len(spans))
	for i, sp := range spans {
		pk := pageKindOf(d, ss, paras, sp, i == 0, toc, body)
		// 页面设置与页眉页脚引用按这一块的节号取：封面与正文各占一节时，正是这两处不同。
		// 节号越界（文件里没有 sectPr、或段落数与节数对不上）时整块都不填——不替 Word 猜
		// 一个「大概是一节」的编号，那会让调用方照着一个不存在的节去发 page 参数。
		if sp.section >= 0 && sp.section < len(secs) {
			p := wml.ReadSectPr(d.raw, secs[sp.section])
			pk.Page = pageDense(p)
			pk.TitlePage = derefB(p.TitlePage)
			pk.HfRefs = hfRefLabels(d, secs[sp.section])
			// 缺项是替 Word 补的：与 measureSections 那条警告同一判据（纸张/四边距/页眉页脚距离），
			// 这里只报「补过」而不重复念一遍补了哪些——那几句警告已经进快照的 Warnings。
			pk.PageFallback = p.PageWPt == nil || p.PageHPt == nil || p.MarginTopPt == nil ||
				p.MarginBottomPt == nil || p.MarginLeftPt == nil || p.MarginRightPt == nil ||
				p.HeaderPt == nil || p.FooterPt == nil
		}
		out = append(out, pk)
	}
	return out
}

// hfRefLabels 一节引用了哪些页眉页脚，形如「页眉（默认）」。
//
// 只报「引用存在」而不报部件内容：内容在 HfStyles 里逐枚存着，这里重复一遍就等于
// 同一段文字在面板上出现两次。读者要的是「这一节有没有页眉」这一句。
func hfRefLabels(d *document, s *wml.Node) []string {
	var out []string
	for _, c := range s.Children {
		if c.Local != "headerReference" && c.Local != "footerReference" {
			continue
		}
		n := d.index[c.Start]
		if n == nil || n.End != c.End {
			continue
		}
		kind := "页眉"
		if c.Local == "footerReference" {
			kind = "页脚"
		}
		out = append(out, kind+"（"+hfScopeName(wml.AttrsOf(d.raw, n.Element).Get("type"))+"）")
	}
	return out
}

// paraSection 每个段落属于第几节（0 起）。
//
// 一节在它最后一枚段落里的 w:pPr/w:sectPr 处结束；body 末尾那份 sectPr 挂不到段落上，
// 包住剩下的一切。与 TypesetRequest.Section 的编号同一套——两套编号并存就会有人数错。
func paraSection(d *document) map[int]int {
	out := make(map[int]int, len(d.paras))
	k := 0
	for i := range d.paras {
		out[i] = k
		n, _, err := d.paraNode(i)
		if err != nil || n == nil {
			continue
		}
		if pPr := n.Child("pPr"); pPr != nil && pPr.Child("sectPr") != nil {
			k++
		}
	}
	return out
}

// pageSpans 切块：分节符（一节结束）与显式分页符（段前分页、段内分页符）都是文件里写明的边界。
//
// 只认显式边界，不猜「这一段太长了大概翻页了」：猜出来的块与物理页对不上，
// 而块一旦被当成「这一页」，后面的判据全跟着错。
func pageSpans(d *document, paras []spi.ParaLayout, secOf map[int]int) []pageSpan {
	var out []pageSpan
	cur := 0
	for i := range paras {
		if i > cur && (paras[i].PageBreakBefore || (i > 0 && paras[i-1].HasPageBreak)) {
			out = append(out, pageSpan{from: cur, to: i - 1, section: secOf[cur]})
			cur = i
		}
		n, _, err := d.paraNode(i)
		ends := false
		if err == nil && n != nil {
			if pPr := n.Child("pPr"); pPr != nil && pPr.Child("sectPr") != nil {
				ends = true
			}
		}
		if ends {
			out = append(out, pageSpan{from: cur, to: i, section: secOf[i]})
			cur = i + 1
		}
	}
	if cur < len(paras) {
		out = append(out, pageSpan{from: cur, to: len(paras) - 1, section: secOf[cur]})
	}
	return out
}

// pageKindOf 判一块是什么页面，并把判据逐条写下来。
//
// 判定次序就是优先级：目录（文件里有 TOC 域，最硬的判据）→ 空白页（一个字都没有）
// → 封面（文档开头那块：居中 + 大字号 + 字少）→ 正文（排除法）。
//
// 封面判据刻意定得紧（三条同时成立）：中文模板的正文开头也常有一枚居中大标题，
// 只按「居中 + 大字号」判会把整节正文标成封面。宁可漏判成正文让读者自己去认，
// 也不要把正文标成封面——后者会让模型把正文按封面版式排（通常意味着整节居中）。
func pageKindOf(d *document, ss *styleSheet, paras []spi.ParaLayout, sp pageSpan,
	first bool, toc []fieldRange, bodySize float64) spi.PageKind {
	pk := spi.PageKind{
		Section:    sp.section,
		From:       sp.from,
		To:         sp.to,
		Paras:      sp.to - sp.from + 1,
		BodySizePt: bodySize,
	}
	var (
		centeredText int
		maxSize      float64
		sample       []string
		styleSeen    = map[string]bool{}
	)
	for i := sp.from; i <= sp.to && i < len(paras); i++ {
		p := paras[i]
		hasText := strings.TrimSpace(p.Text) != ""
		if hasText {
			pk.TextParas++
			if len(sample) < 3 {
				sample = append(sample, strings.TrimSpace(p.Text))
			}
		}
		// centeredText 只计「有文字且居中」的段：收节的空段常带着 w:jc=center，
		// 把它算进「居中占过半」会让封面判据被空段抬过线；证据文案写的是
		// 「有文字的 N 段里有 M 段居中」，所以 M 必须是 centeredText。
		if hasText && p.Align == "center" {
			centeredText++
		}
		for _, r := range p.Runs {
			if r.SizePt > maxSize {
				maxSize = r.SizePt
			}
		}
		if maxSize == 0 && p.MarkSizePt > maxSize {
			maxSize = p.MarkSizePt
		}
		if nm := styleUseLabel(ss, p.StyleID); nm != "" && !styleSeen[nm] && len(pk.StyleUses) < 8 {
			styleSeen[nm] = true
			pk.StyleUses = append(pk.StyleUses, nm)
		}
	}
	pk.MaxSizePt = maxSize
	pk.Sample = clipRunes(strings.Join(sample, " / "), 80)

	// ① 目录：TOC 域是文件里写明的事实，不是推断。
	if n := tocParasOf(d, toc, sp); n > 0 {
		pk.Kind, pk.Certainty = spi.PageKindTOC, spi.PageCertain
		pk.Evidence = append(pk.Evidence,
			"第 "+strconv.Itoa(sp.from)+"–"+strconv.Itoa(sp.to)+" 段里有 "+strconv.Itoa(n)+
				" 段落在 TOC 目录域里（文件里写明的目录域，不是按标题猜的）")
		return pk
	}
	// ② 空白页：一个字的正文都没有。
	if pk.TextParas == 0 {
		pk.Kind, pk.Certainty = spi.PageKindBlank, spi.PageCertain
		pk.Evidence = append(pk.Evidence, "这 "+strconv.Itoa(pk.Paras)+" 段全是空段，没有任何文字")
		return pk
	}
	// ③ 封面：文档最前面那一块，且「居中占过半 + 显著大于正文 + 字少」三条同时成立。
	//
	// 「居中占过半」这条不能省：正文开头也常有一枚居中大标题，只按「有居中 + 字号大」判，
	// 整节正文会被标成封面（模型随后的动作是按封面版式排——通常意味着整节居中）。
	// 封面里除了标题与副标题几乎不剩别的，所以「有文字的段里过半居中」在真封面上恒成立，
	// 在「一个标题 + 三段正文」这种形状上恒不成立。
	if first && centeredText > 0 && centeredText*2 >= pk.TextParas && pk.TextParas <= 12 && maxSize > bodySize*1.5 {
		pk.Kind, pk.Certainty = spi.PageKindCover, spi.PageGuess
		pk.Evidence = append(pk.Evidence,
			"它排在文档最前面（第 "+strconv.Itoa(sp.from)+"–"+strconv.Itoa(sp.to)+" 段）",
			"有文字的 "+strconv.Itoa(pk.TextParas)+" 段里有 "+strconv.Itoa(centeredText)+" 段居中（过半）",
			fmt.Sprintf("最大字号 %s，是正文 %s 的 %.1f 倍", ptNum(maxSize), ptNum(bodySize), maxSize/bodySize),
			"有文字的只有 "+strconv.Itoa(pk.TextParas)+" 段（封面通常字少）")
		return pk
	}
	// ④ 正文：排除法。判据照实写成排除，不假装是正面认出来的。
	pk.Kind, pk.Certainty = spi.PageKindBody, spi.PageCertain
	why := "既没有 TOC 域、也不是全空"
	if first {
		why += "，且不满足封面那三条（居中／字号大于正文 1.5 倍／有文字的段数 ≤ 12）"
	}
	pk.Evidence = append(pk.Evidence, why+"，按排除法归正文；共 "+strconv.Itoa(pk.Paras)+
		" 段，其中 "+strconv.Itoa(pk.TextParas)+" 段有文字")
	return pk
}

// tocParasOf 这一块里有几个段落落在 TOC 域内。
func tocParasOf(d *document, toc []fieldRange, sp pageSpan) int {
	if len(toc) == 0 {
		return 0
	}
	n := 0
	for i := sp.from; i <= sp.to; i++ {
		if i < 0 || i >= len(d.paras) {
			continue
		}
		if inFieldRange(toc, d.paras[i].Start) {
			n++
		}
	}
	return n
}

// styleUseLabel 一条样式 id 在「用到了哪些样式」那一行里的名字：优先 w:name（中文模板的 id 是
// 模板自己起的短名），没写名字才回落 id。空 id 回空串（没引用样式不算「用到」）。
func styleUseLabel(ss *styleSheet, id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	if ss != nil {
		if nm := strings.TrimSpace(ss.byID[id].name); nm != "" {
			return nm
		}
	}
	return id
}

// bodySizePt 这份文档的默认字号（模板没写时按引擎缺省的 11pt，与 measureParas 那条补法同源）。
func bodySizePt(ss *styleSheet) float64 {
	if ss != nil && ss.def.char.SizePt != nil && *ss.def.char.SizePt > 0 {
		return *ss.def.char.SizePt
	}
	return wordCharSizePt
}

// ptNum 磅数念成人话：整数不带小数，其余保留一位（26pt / 10.5pt）。
func ptNum(v float64) string {
	if v == float64(int64(v)) {
		return strconv.FormatFloat(v, 'f', -1, 64) + "pt"
	}
	return strconv.FormatFloat(v, 'f', 1, 64) + "pt"
}

// clipRunes 按字符截断（按字节截会把中文切出半个字）。
func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// warnOnce 同一条说明只记一次：页眉页脚是逐枚部件读的，「缺省字号」那条会对每一枚都触发，
// 二十条一样的提示会把真正不一样的那一条淹掉。
func warnOnce(t *spi.StyleTemplate, msg string) {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return
	}
	for _, w := range t.Warnings {
		if w == msg {
			return
		}
	}
	t.Warnings = append(t.Warnings, msg)
}

// ──── 页眉页脚 ────

// hfScopeName w:type → 给人看的名字。表外（含缺席）按默认：schema 里 headerReference 的
// w:type 缺省就是 default（ECMA-376 §17.10.5）。
func hfScopeName(t string) string {
	switch t {
	case "first":
		return "首页"
	case "even":
		return "偶数页"
	default:
		return "默认"
	}
}

// readHfStyles 逐节读页眉页脚部件。
//
// 去重按（页眉/页脚 + 部件路径）：Word 常让好几节共用同一枚页眉（首页不同、后续各节接着用），
// 逐节各存一份的话，面板上同一段文字会重复出现七八次，而读者会以为模板里真有七八枚页眉。
// 共用这件事记进 Sections（「第 0、1、2 节都用它」），信息一点没丢。
func readHfStyles(d *document, ss *styleSheet, t *spi.StyleTemplate) []spi.HfStyle {
	secs := d.sections()
	if len(secs) == 0 {
		return nil
	}
	rels := ooxml.Rels{}
	if raw, ok := d.a.Data(ooxml.RelPartPath(ooxml.PartDocument)); ok {
		rels = ooxml.ParseRels(raw)
	}
	var (
		out []spi.HfStyle
		by  = map[string]int{}
		lay = &spi.Layout{Format: "docx", Engine: "docx"}
	)
	for si, s := range secs {
		page := wml.ReadSectPr(d.raw, s)
		for _, local := range []string{"headerReference", "footerReference"} {
			for _, c := range s.Children {
				if c.Local != local {
					continue
				}
				n := d.index[c.Start]
				if n == nil || n.End != c.End {
					continue
				}
				a := wml.AttrsOf(d.raw, n.Element)
				kind := "页眉"
				offset, hasOffset := page.HeaderPt, page.HeaderPt != nil
				if local == "footerReference" {
					kind = "页脚"
					offset, hasOffset = page.FooterPt, page.FooterPt != nil
				}
				part, note := hfPartOf(d, rels, a.Get("id"))
				if part == "" {
					warnOnce(t, "第 "+strconv.Itoa(si)+" 节的"+kind+"引用解析不出部件："+note)
					continue
				}
				key := kind + "|" + part
				if idx, ok := by[key]; ok {
					out[idx].Sections = append(out[idx].Sections, si)
					continue
				}
				hf := spi.HfStyle{
					Kind: kind, Scope: hfScopeName(a.Get("type")), Part: part, Sections: []int{si},
				}
				if hasOffset && offset != nil {
					hf.OffsetPt, hf.HasOffset = *offset, true
				}
				hf.Lines, hf.Notes = hfLinesOf(d, ss, part, lay)
				for _, w := range lay.Warnings {
					warnOnce(t, w)
				}
				lay.Warnings = nil
				by[key] = len(out)
				out = append(out, hf)
			}
		}
	}
	return out
}

// hfPartOf r:id → 包内部件路径。解析不出来时回空串与一句原因（由调用方记进警告）。
func hfPartOf(d *document, rels ooxml.Rels, rid string) (string, string) {
	if rid == "" {
		return "", "引用上没有 r:id"
	}
	rel := rels.TargetOf(rid)
	if rel.Target == "" {
		return "", "关系表里查不到 rId=" + rid
	}
	part := ooxml.RelPart(ooxml.PartDir(ooxml.PartDocument), rel.Target)
	if !d.a.Has(part) {
		return "", "包内没有部件 " + part
	}
	return part, ""
}

// hfLinesOf 把一枚页眉/页脚部件的段落读数投影成 HfLine。
//
// 投影而不是整份交出：页眉页脚在写侧一个字节都改不了，Anchor/Runs/Images 那些给写侧用的坐标
// 在这里没有读者，留在快照里只是把它撑大。要读的东西一样不少——文字、样式、对齐、字体字号、
// 行距段距、制表位、下边线与页码域都在。
func hfLinesOf(d *document, ss *styleSheet, part string, lay *spi.Layout) ([]spi.HfLine, []string) {
	hd, err := loadPart(d.a, part)
	if err != nil {
		return nil, []string{"这一枚部件读不出结构（" + err.Error() + "），只留路径"}
	}
	objs := newObjectsReader(hd)
	paras, err := measureParas(hd, ss, loadNumbering(d), lay, objs)
	if err != nil {
		return nil, []string{"这一枚部件的段落读数失败（" + err.Error() + "）"}
	}
	out := make([]spi.HfLine, 0, len(paras))
	for i, p := range paras {
		line := spi.HfLine{
			Text: p.Text, StyleID: p.StyleID, Align: p.Align, Line: p.Line,
			SpaceBeforePt: p.SpaceBeforePt, SpaceAfterPt: p.SpaceAfterPt,
			IndentFirstPt: p.IndentFirstPt, IndentFirstChars: p.IndentFirstChars,
			TabStops: p.TabStops, BorderBottom: p.BorderBottom,
		}
		// 字符属性取段内第一个 run 作代表：页眉页脚通常整段一枚 run（公司抬头、页码域），
		// 逐 run 交出会让同一段在面板上重复好几行而每行字号一样。
		if len(p.Runs) > 0 {
			r := p.Runs[0]
			line.Font, line.FontEastAsia, line.SizePt = r.Font, r.FontEastAsia, r.SizePt
			line.Bold, line.Italic, line.Color, line.Underline = r.Bold, r.Italic, r.Color, r.Underline
		}
		if line.SizePt == 0 {
			line.SizePt = p.MarkSizePt
		}
		if i < len(hd.paras) {
			line.PageField = paraHasPageField(hd, hd.paras[i])
		}
		out = append(out, line)
	}
	return out, nil
}

// pageFieldWords 页码那一族的域指令首词。PAGEREF 也算：目录条目里的页码链接用的就是它。
var pageFieldWords = map[string]bool{
	"PAGE": true, "NUMPAGES": true, "SECTIONPAGES": true, "PAGEREF": true,
}

// paraHasPageField 这一段里有没有页码族的域。
//
// 为什么值得单独报：页脚的页码是「这一枚页脚是不是页码」的唯一线索，而页码要不要续着上一节
// 编号看的是同一节的 PageNumStart——两件事对不上时（页脚写着页码、这一节又从 1 重新起）
// 在 Word 里看不见、在交付件里就是页码跳回 1。
func paraHasPageField(d *document, p ooxml.Element) bool {
	for _, e := range d.elems {
		if e.Start < p.Start {
			continue
		}
		if e.Start > p.End {
			break
		}
		if e.Local != "instrText" && e.Local != "fldSimple" {
			continue
		}
		instr := elemInnerText(d.raw, e)
		if e.Local == "fldSimple" {
			instr = wml.AttrsOf(d.raw, e).Get("instr")
		}
		if f := strings.Fields(instr); len(f) > 0 && pageFieldWords[strings.ToUpper(f[0])] {
			return true
		}
	}
	return false
}
