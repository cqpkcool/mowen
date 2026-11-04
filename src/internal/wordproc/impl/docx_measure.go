package impl

// 读数：一份 docx 现在的版式（稠密形状）。
//
// 与 docx_props.go 那条稀疏读侧的分工要说死：那条给写侧用——「只改行距」绝不能把
// 该段的段前段后距顺手抹成「没写」，所以它必须能表达「没意见」。
// 这条给读者用：预览页与回执要的是「现在是什么」，那里没有「没意见」这一态，
// 于是缺的那些只能由我替 Word 补成它的内置默认值。补了哪几条必须写进 Warnings，
// 否则读数就成了「文件里真写着这些数」的假证词。
//
// 补的数一律抄自 wordcraft 的实现而不是我对 OOXML 的复述（每条都带 file:line）：
// 复述出来的默认值会和我的代码共享同一个错，两边一起绿，谁也不响。

import (
	"strings"
	"unicode/utf8"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
	"github.com/mowen/mowen-go/src/internal/wordproc/wml"
)

// 一节里文件没写的那些版面量。
//
// 出处：wordcraft crates/doc/src/section.rs:700-716 的 Default for SectionProps
// ——注释原话是「Word's default: US Letter, 1" margins, 0.5" header/footer distance」。
// 分栏缺省同文件 :549-553（count 1、栏间距 36pt、无分隔线）。
const (
	wordPageWPt        = 612.0
	wordPageHPt        = 792.0
	wordMarginPt       = 72.0
	wordHeaderFooterPt = 36.0
	wordColumnCount    = 1
	wordColumnSpacePt  = 36.0
	wordSectionStart   = "nextPage"
	wordPageNumFmt     = "decimal"
	wordVerticalAlign  = "top"
	wordDocGridType    = "default"
)

// 字符属性一处都没写时的缺省字号。
//
// 出处：crates/doc/src/resolve.rs:74（size.unwrap_or(11.0).clamp(1.0, 1638.0)）。
// 字体**故意留空**：wordcraft 那边回落的是 BODY_FONT（crates/doc/src/styles.rs:156，值 "Aptos"），
// 而那是它自带空白模板的选择，不是「文件里没写字体时 Word 显示什么」的答案——
// 同一库里 styles.rs:177 的 default_chr 又写 12.0，两处本就不一致。
// 我挑一个填进读数就是把猜测说成文件内容，所以只填字号，字体留空并由警告说明。
const wordCharSizePt = 11.0

// 读数的 Kind 五个取值，字面来自 spi.ParaLayout.Kind 的注释。
const (
	kindParagraph  = "paragraph"
	kindHeading    = "heading"
	kindList       = "list"
	kindTableCell  = "tableCell"
	kindSectionCut = "sectionBreak"
)

// Measure 读回整份文档的版式。
//
// 取层次序是 ECMA-376 §17.7.2 那一条（docDefaults → 命名样式 basedOn 链 → 直接格式），
// 实现见 docx_styles.go。读数到此是「Word 会怎么显示这一段」，不是「这一段的 XML 里写了什么」——
// 后者是 docx_props.go 那条稀疏读侧的活儿，改格式要用它才改得准。
func (e *docxEngine) Measure(fileAbs string) (*spi.Layout, error) {
	lay, _, err := e.measureWithDoc(fileAbs)
	return lay, err
}

// measureWithDoc 同上，另外把装载好的那份正文一起交出去。
//
// 只有版式 HTML 那一层用得上：图片的字节就在同一个归档里，拿现成的 Archive 读一次就够。
// 让出口自己再 Open 一遍的话，一次渲染要解两遍 zip，而两遍之间文件可能被改过——
// 于是锚点指着一段已经不存在的文字。
func (e *docxEngine) measureWithDoc(fileAbs string) (*spi.Layout, *document, error) {
	d, err := loadDocument(fileAbs)
	if err != nil {
		return nil, nil, err
	}
	out := &spi.Layout{Format: "docx", Engine: e.Name()}
	// 段落锚点序号表只建一次，递给三处按偏移回问段落号的地方（节、图、表）。
	// 各建一份的话，「第 N 段」在节边界与在表格范围上是两套编号——两套编号迟早分叉。
	paraAt := make(map[int64]int, len(d.paras))
	for i, p := range d.paras {
		paraAt[p.Start] = i
	}
	ss := readStyleSheet(d, out)
	out.Defaults = ss.def.read
	// 段落样式清单随读数一起走（预览页那枚下拉吃它）：样式表已经在这趟里解过一遍，
	// 让出口自己去读 styles.xml 就是第二把尺子。
	out.ParaStyles = ss.paraBrief()
	// 样式表提到 sections 之前算：页眉页脚要复用同一张样式表（Header/Footer 那两条样式
	// 给的就是页眉居中和那条下边线），而读数那遍还要回写 out.Warnings。
	out.Sections = measureSections(d, ss, paraAt, out)
	objs := newObjectsReader(d)
	objs.buildImages(paraAt)
	paras, err := measureParas(d, ss, loadNumbering(d), out, objs)
	if err != nil {
		return nil, nil, err
	}
	out.Paras = paras
	out.Tables = objs.tables(paraAt)
	objs.warn(out)
	// 批注这一族的三句话（部件读不出／引到了却没那条／只写了开锚点没写收尾）在这里说一次。
	// 挂在 measureWithDoc 而不是 measureParas：后者被正文、页眉、页脚、模板页型各走一遍，
	// 同一句话会在一份文档的警告里出现四遍；挂在这里则正文 part 只走一次（d.comments() 惰性，
	// 一份 part 只解一遍），而且 RenderHTML 本就继承了 lay.Warnings——
	// 读数与预览拿到的是同一句话，不必两处各写一遍。
	for _, w := range d.comments().cmtWarnTexts() {
		out.Warn("%s", w)
	}
	// 样式链已经参与，剩下的那几层必须每次点名：预览与 Word 的差眼下全都住在这几层里，
	// 不说就会被报成「读数错了」，而这一句是这一层唯一能给出的定位。
	out.Warn("段落与 run 的版式读数按 ECMA-376 §17.7.2 取层：" +
		"docDefaults → 命名样式（w:pStyle / w:rStyle 的 basedOn 链）→ 编号那一级的 w:pPr → 该段自己的直接格式；" +
		"导航层级（data-outline）走同一条链，所以它与版式不会各说一套。" +
		"编号那一族现在参与（w:numPr 与 numbering.xml 一起解）：标记里的 %%1…%%9 换成真数字、" +
		"起点（w:start 与实例级的 w:startOverride）、层级重置（w:lvlRestart）与标记到正文的连接（w:suff），" +
		"加上那一级自带的缩进——它按 MS-ONESTATE 坐在样式链之后、段自己的直接格式之前，" +
		"所以在 Word 里手动拖过标尺的那些段不会被编号盖回去。" +
		"仍不参与的三层：表格样式（w:tblStyle 及其条件格式）、缺省制表位格线（settings.xml 的 w:defaultTabStop——" +
		"显式制表位用尽时预览按 Word 内置的 36pt 落，而中文模板常写 420 twips＝21pt）、" +
		"以及主题字体里**只有西文那两支**参与（w:asciiTheme / w:hAnsiTheme 按 theme1.xml 的" +
		" fontScheme 的 major/minor 前缀解成面名，见 docx_theme.go）：" +
		"中日韩那一支仍只认字面 w:eastAsia，因为真机主题的 <a:ea typeface=\"\"> 是空串、" +
		"中文面孔住在逐字种的 <a:font script=\"Hans\"> 清单里，选哪一条要看这个 run 的语种，" +
		"而语种不参与；复杂文种（w:cs / w:cstheme）同样不参与。")
	return out, d, nil
}

// ──── 节 ────

// measureSections 按文档顺序读每一节，并把节序号对到它收尾的那个段落锚点。
// 同时把每节引用的页眉页脚部件（w:headerReference / w:footerReference → r:id → part）
// 按正文同一套读数画成 inline HTML，挂在段落读数之外——它们不住在正文流里。
//
// To 的口径与 TypesetRequest.Section 一致（两套编号并存就会有人数错）：
// 中间节的 sectPr 住在该节最后一段的 w:pPr 里，那一段就是本节的 To；
// body 末尾那份挂不到具体段落上，包住剩下的一切。
func measureSections(d *document, ss *styleSheet, paraAt map[int64]int, out *spi.Layout) []spi.SectionLayout {
	secs := d.sections()
	if len(secs) == 0 {
		out.Warn("该文档一个 w:sectPr 都没有，页面按 Word 新建文档的缺省显示（612×792pt、四边距 72pt）；" +
			"这种文档改页面会直接报错，因为没处可写。")
		return []spi.SectionLayout{{Index: 0, To: len(d.paras) - 1, Page: pageDense(spi.PagePatch{})}}
	}
	// 文档关系表（word/_rels/document.xml.rels）：sectPr 里的 r:id 指向哪个页眉页脚 part。
	// 与正文图的关系解析同源（ooxml.ParseRels + RelPart），避免两套解析分叉把同一枚 r:id 指到不同 part。
	rels := ooxml.Rels{}
	if raw, ok := d.a.Data(ooxml.RelPartPath(ooxml.PartDocument)); ok {
		rels = ooxml.ParseRels(raw)
	}
	res := make([]spi.SectionLayout, 0, len(secs))
	for i, s := range secs {
		to := len(d.paras) - 1
		if pp := s.Parent; pp != nil && pp.Parent != nil {
			if idx, ok := paraAt[pp.Parent.Start]; ok {
				to = idx
			}
		}
		p := wml.ReadSectPr(d.raw, s)
		if p.PageWPt == nil || p.PageHPt == nil || p.MarginTopPt == nil ||
			p.HeaderPt == nil || p.FooterPt == nil {
			out.Warn("第 %d 节没写全纸张尺寸、四边距或页眉页脚距离，缺的按 Word 内置缺省补成 "+
				"612×792pt、72pt、页眉页脚 36pt——Word 实际用的是它那份模板的数，"+
				"不必把这里的读数当文件内容。", i)
		}
		sec := spi.SectionLayout{
			Index:        i,
			To:           to,
			Page:         pageDense(p),
			HasHeaderRef: s.Child("headerReference") != nil,
			HasFooterRef: s.Child("footerReference") != nil,
		}
		// 页眉优先取 type="default" 的那枚；引用存在但解析不出目标/部件缺失时记一条警告，
		// 留白不静默——否则「抬头/页码哪去了」无从查。水印（VML）仍不重画，那是另一块。
		if sec.HasHeaderRef {
			sec.HeaderHTML = pickSectionHf(d, s, "headerReference", rels, ss, out, i)
		}
		if sec.HasFooterRef {
			sec.FooterHTML = pickSectionHf(d, s, "footerReference", rels, ss, out, i)
		}
		res = append(res, sec)
	}
	return res
}

// pickSectionHf 解一节里某一类页眉/页脚引用：取 type="default" 的（没有就取第一枚存在的），
// 按 r:id 在关系表里找到部件路径，画成 inline HTML。引用在却解析不出目标/部件读不出时回空串并记警告。
//
// 口径与 wordcraft crates/docx/src/read/props.rs:570 的 sectpr() 同一条：headerReference / footerReference
// 带 w:type 与 r:id 两枚属性，先按 type 选默认那一枚，再拿 r:id 去关系表换 part。
func pickSectionHf(d *document, s *wml.Node, local string, rels ooxml.Rels, ss *styleSheet, out *spi.Layout, secIdx int) string {
	var first, def *wml.Node
	for _, c := range s.Children {
		if c.Local != local {
			continue
		}
		n := d.index[c.Start]
		if n == nil || n.End != c.End {
			continue
		}
		if first == nil {
			first = n
		}
		if wml.AttrsOf(d.raw, n.Element).Get("type") == "default" {
			def = n
		}
	}
	ref := def
	if ref == nil {
		ref = first
	}
	if ref == nil {
		return ""
	}
	rid := wml.AttrsOf(d.raw, ref.Element).Get("id")
	if rid == "" {
		return ""
	}
	target := rels.TargetOf(rid).Target
	if target == "" {
		out.Warn("第 %d 节的%s引用（rId=%s）在关系表里查不到目标，这一节不画%s。",
			secIdx, kindName(local), rid, kindName(local))
		return ""
	}
	part := ooxml.RelPart(ooxml.PartDir(ooxml.PartDocument), target)
	if !d.a.Has(part) {
		out.Warn("第 %d 节的%s引用指向的部件 %s 在包里不存在，这一节不画%s。",
			secIdx, kindName(local), part, kindName(local))
		return ""
	}
	return renderHfStory(part, d, ss, out)
}

// kindName 页眉页脚引用本地名 → 中文名（只用进警告文案）。
func kindName(local string) string {
	if local == "footerReference" {
		return "页脚"
	}
	return "页眉"
}

// pageDense 把稀疏的节补丁补成稠密读数，没写的槽位填上面那组内置缺省。
func pageDense(p spi.PagePatch) spi.PageSetup {
	return spi.PageSetup{
		PageWPt:            pickF(p.PageWPt, wordPageWPt),
		PageHPt:            pickF(p.PageHPt, wordPageHPt),
		Landscape:          derefB(p.Landscape),
		MarginTopPt:        pickF(p.MarginTopPt, wordMarginPt),
		MarginRightPt:      pickF(p.MarginRightPt, wordMarginPt),
		MarginBottomPt:     pickF(p.MarginBottomPt, wordMarginPt),
		MarginLeftPt:       pickF(p.MarginLeftPt, wordMarginPt),
		GutterPt:           derefF(p.GutterPt),
		HeaderPt:           pickF(p.HeaderPt, wordHeaderFooterPt),
		FooterPt:           pickF(p.FooterPt, wordHeaderFooterPt),
		ColumnCount:        pickI(p.ColumnCount, wordColumnCount),
		ColumnSpacePt:      pickF(p.ColumnSpacePt, wordColumnSpacePt),
		ColumnSep:          derefB(p.ColumnSep),
		SectionStart:       pickS(p.SectionStart, wordSectionStart),
		PageNumStart:       derefI(p.PageNumStart), // 0＝没写，即「接着上一节编号」
		PageNumFmt:         pickS(p.PageNumFmt, wordPageNumFmt),
		VerticalAlign:      pickS(p.VerticalAlign, wordVerticalAlign),
		TitlePage:          derefB(p.TitlePage),
		HasDocGrid:         p.DocGridType != nil,
		DocGridType:        pickS(p.DocGridType, wordDocGridType),
		DocGridLinePitchPt: derefF(p.DocGridLinePitchPt),
		DocGridCharSpace:   derefI(p.DocGridCharSpace),
	}
}

// ──── 段落与 run ────

// measureParas 逐段读数：docDefaults 打底，命名样式链叠上去，该段自己的 pPr/rPr 顶在最后。
//
// 合并复用 spi.OverlayPara/OverlayChar 而不是另写一套：读侧与写侧走同一条覆盖语义，
// 才不会出现在「读」里继承得到、在「写」里继承不到的那类分叉。链的叠法见 docx_styles.go。
//
// objs 递进来而不是让 measureParas 自己找关系表：链接与图的宿主段落就是这里正在走的这一段，
// 偏移与 run 序列在这一趟里同源，另开一趟数出来的「第几个 run」会和锚点 p:N.r:M 分家。
func measureParas(d *document, ss *styleSheet, nm *numbering, out *spi.Layout, objs *objectsReader) ([]spi.ParaLayout, error) {
	res := make([]spi.ParaLayout, 0, len(d.paras))
	fellBackToWordSize := false
	// 目录域的边界：一趟一遍，因为条目里的 run 要靠它判「这枚超链接摘不摘样式」（见 docx_fields.go）。
	toc := tocFieldRanges(d)
	// 段内的跳位字符同样一趟取完：段落区间与元素序列都按文档顺序，游标只往前走（takeTabs）。
	runTabsAll := runTabs(d)
	ti := 0
	// 编号的计数器必须与这一段**同趟**推进：它按文档顺序数同一个 numId 的第几次出现，
	// 另开一趟的话两趟对「第 3 段属于哪个实例」的判断只要有一处口径不同，
	// 画面上就会是「1. 2. 4.」。
	numWalk := newNumWalker(nm)
	// 批注这一族与本趟同源于同一个 document：锚点区间比的是字节偏移，而偏移只有在这一趟里
	// 才是「与 d.paras/d.runs 同一份扫描」——另开一趟就会指到隔壁那一段，与编号那一条同理由。
	cmts := d.comments()
	for i := range d.paras {
		n, p, err := d.paraNode(i)
		if err != nil {
			return nil, err
		}
		pPr := n.Child("pPr")
		own := wml.ReadParaPr(d.raw, pPr)
		paraStyle := ss.resolveParaStyle(own)
		base, charBase, tabBase := ss.paraBase(paraStyle)
		// 编号引用两层各找一次：段自己写的 w:numPr 优先，没写才问样式链
		// （Word 的「列表段落」样式把 numPr 全住在样式里，正文一个字不写）。
		ref, hasRef := wml.NumPrOf(d.raw, pPr)
		if !hasRef {
			ref, hasRef = ss.numRefOf(paraStyle)
		}
		mk := numMark{}
		if hasRef {
			mk = numWalk.step(ref)
		}
		// 取层次序：docDefaults → 命名样式链 → 编号那一级的 w:pPr → 该段自己的直接格式。
		// 最后一步必须是段自己的，否则「在 Word 里手动拖过标尺」的那些段会被编号的缩进盖回去。
		merged := base
		if mk.lvl {
			merged = spi.OverlayPara(merged, mk.para)
		}
		merged = spi.OverlayPara(merged, own)
		// 大纲级别这一对**只**报该段直接写的 w:outlineLvl：它是稀疏读数的形状，
		// 与 doc_read 递给 word_format 的那一枚同源——把样式链给的层级混进这一对，
		// 「改这一段的outline_level」就会去写一条文件里根本没有的直接属性，
		// 而那种改写看不出错，只是改了没反应（判据见 docx_nav_test.go）。
		denseIn := merged
		denseIn.OutlineLevel = own.OutlineLevel
		pl := paraDense(spi.BlockOnly(i).String(), d.paragraphText(p), denseIn)
		pl.Shade = wml.ShadeFill(d.raw, pPr)
		// 编号标记：解出来才算画。marker 为空的一切情形（numId=0、fmt=none、解不开）
		// 都留空串，出口就不会画那一格——「没画」与「画了个空的」在页面上是同一张脸，
		// 但解不开的那些由 numWalk.warn 在文档级点名，不会没人知道。
		if mk.on {
			pl.NumMarker, pl.NumSuff = mk.marker, mk.suff
		}
		navLvl, hasNav := navLevelOf(own, merged)
		pl.HasNavLevel, pl.NavLevel = hasNav, navLvl
		pl.Kind = paraKind(n, own, hasNav)
		pl.IsTable = n.Ancestor("tc") != nil
		// 段末标记的字号：空段那一行的「字」就是它，Word 里空行多高由它说了算。
		// 补法与 run 完全同一套（同一层基线打底、谁都没写按内置缺省并警告），
		// 两套补法一分叉，「读数说的空行高」和「预览画的空行高」就会各长各的。
		// 段末标记没有 w:rStyle 那一路：它在 Word 的界面里就是「这一段的段落标记」，
		// 字符样式套不上去，所以基线用段落链那份而不是再走一次字符链。
		markOwn := wml.ReadCharPrTheme(d.raw, pPr.Child("rPr"), ss.theme.latinOf)
		markMerged := spi.OverlayChar(charBase, markOwn)
		if markMerged.SizePt == nil {
			pl.MarkSizePt = wordCharSizePt
			fellBackToWordSize = true
		} else {
			pl.MarkSizePt = derefF(markMerged.SizePt)
		}
		// 分页与网格吸线的段级事实：w:pageBreakBefore、段内 <w:br w:type="page"/>、
		// 显式 w:snapToGrid w:val="0"。前两条是翻页的依据，第三条是行高对齐网格的豁免。
		// 两条都取**叠完链**的那一份：Word 的标题样式常自带段前分页，
		// 只认段自己写的那枚就会少翻一页，而「少一页」在预览里是整篇内容错位。
		pl.PageBreakBefore = derefB(merged.PageBreakBefore)
		pl.SnapToGridOff = merged.SnapToGrid != nil && !derefB(merged.SnapToGrid)
		if has, before := paraPageBreak(n, d.raw); has {
			if before {
				pl.HasPageBreak = true // 断点在段中：预览近似成「整段归新页那一侧」
			} else {
				pl.PageBreakBefore = true // br 在段首：断点就在这段之前，与 pageBreakBefore 同一侧
			}
		}
		runs := d.runsIn(p)
		pl.Runs = make([]spi.CharLayout, 0, len(runs))
		for m, tr := range runs {
			var rPr *wml.Node
			if owner := d.runOwner(tr); owner != nil {
				rPr = owner.Child("rPr")
			}
			runOwn := wml.ReadCharPrTheme(d.raw, rPr, ss.theme.latinOf)
			runMerged := spi.OverlayChar(ss.charBase(paraStyle, runCharStyle(d, ss, toc, tr, rPr)), runOwn)
			cl := charDense(spi.Target{Block: i, Run: m}.String(), tr.Text, runMerged, true)
			cl.Href = objs.hrefOf(tr)
			cl.Shade = wml.ShadeFill(d.raw, rPr)
			// 批注覆盖：这一枚 run 的起点落在哪几枚批注的区间里（比的是字节偏移，
			// 与图/跳位同一把尺子）。区间可以跨段，所以这里不能按「这一段有没有开锚点」判。
			cl.Cmt = cmts.covering(tr.Start)
			// 三层都没写字号才用到内置缺省——写侧的校验保证真写过的字号不可能是 0，
			// 所以这里判 nil 而不是判数值，免得把「文件写着 0」这种非法值也算成缺省。
			fellBackToWordSize = fellBackToWordSize || runMerged.SizePt == nil
			pl.Runs = append(pl.Runs, cl)
		}
		// 制表位这一族的两份读数，缺一不可：TabStops 是「可以落到哪儿」（docDefaults→链→段自己
		// 那一条累加出来的落点表），TabMarks 是「这一真的跳了」（段内的 <w:tab/>）。
		// 预览要把第 k 枚跳位推到第 k 次命中的那枚位上，靠的就是这两份对上——
		// 只给位不给跳，就把没有 tab 的段落也拉出点线；只给跳不给位，页码就永远贴不到右边缘。
		segTabs, next := takeTabs(runTabsAll, ti, p.Start, p.End)
		ti = next
		pl.TabStops = resolveTabs(mergeTabs(tabBase, readTabs(d.raw, pPr)))
		pl.TabMarks = tabMarksIn(segTabs, runs)
		pl.Images = objs.imagesFor(i, runs)
		// 这一段开了哪几枚批注：气泡的唯一出现处（一份批注在页面上只该有一枚，
		// 而它的覆盖范围可以横跨几十段——那些段只带高亮，见 CharLayout.Cmt）。
		pl.CmtOpens = cmts.opensIn(p.Start, p.End)
		res = append(res, pl)
	}
	if fellBackToWordSize {
		out.Warn("有 run 或段末标记既没写字号、docDefaults 也没写，读数按 wordcraft 解析层的缺省填 11pt" +
			"（crates/doc/src/resolve.rs:74）；Word 用的是它模板里的字号，两处可以不一致。")
	}
	// 编号那一趟攒下的缺口（没有部件、悬空 numId、认不出的 numFmt、图片标记）在这里一次报完。
	numWalk.warn(out)
	return res, nil
}

// paraKind 判这一段属于五个 kind 里的哪一个，顺序就是优先级。
//
// 判据只用文件里真有的东西：sectPr 在不在该段名下、宿主是不是 w:tc、numPr 在不在。
// 「标题」这一档认两处：一是 hasNav（层级读出来了，见 navLevelOf——该段直接写的
// w:outlineLvl，或它的样式链上那一条声明的 outlineLvl），二是 styleId 的字面前缀 "heading"
// （这条是兜底：样式表读不动、或 id 起名规范但整条链没声明层级的文件，靠它还能认出标题）。
func paraKind(n *wml.Node, own spi.ParaPatch, hasNav bool) string {
	pPr := n.Child("pPr")
	if pPr != nil && pPr.Child("sectPr") != nil {
		return kindSectionCut
	}
	if n.Ancestor("tc") != nil {
		return kindTableCell
	}
	if hasNav {
		return kindHeading
	}
	if strings.HasPrefix(strings.ToLower(derefS(own.StyleID)), "heading") {
		return kindHeading
	}
	if pPr != nil && pPr.Child("numPr") != nil {
		return kindList
	}
	return kindParagraph
}

// navLevelOf 这一段在导航大纲里的层级，以及「到底有没有」。
//
// 三处按优先级，两条边界的理由都写在 spi.ParaLayout.HasNavLevel 上：
//  1. 段属性直接写的 w:outlineLvl（0…8）——文件里写明的事实，最高优先。
//  2. 直接写了 9（升为正文文本）＝显式退出大纲，**不再**回退到样式：那是作者把这一段
//     从导航里摘出去的唯一写法，回退就等于无视它。
//  3. 样式链叠出来的那一份（merged 里除了该段自己写的那一枚，剩下的都来自链）。
//
// 第三处现在只有一条来源：版式的取层（docx_styles.go）。以前这里另有一条只查
// outlineLvl 一个数的样式表回退（d.navLevels），它与版式那条链各数各的——
// 同一段落会「导航里有 3 级、版式却没跟着变大」，而基于 basedOn 继承的层级
// （Heading 3 挂在 Heading 2 上自己不再写）那条回退根本看不见。合成一条以后，
// 「是不是标题」与「标题长什么样」在结构上不可能分叉。
//
// 三处都没有＝不在大纲里。
func navLevelOf(own, merged spi.ParaPatch) (int, bool) {
	if own.OutlineLevel != nil {
		if lvl := *own.OutlineLevel; lvl >= 0 && lvl <= 8 {
			return lvl, true
		}
		return 0, false
	}
	if merged.OutlineLevel != nil {
		if lvl := *merged.OutlineLevel; lvl >= 0 && lvl <= 8 {
			return lvl, true
		}
	}
	return 0, false
}

// ──── 布尔段属性的读法 ────

// paraPageBreak 段内有没有 <w:br w:type="page"/>，以及它前面还有没有文字。
// br 不是文本节点，runsIn 那条锚点口径看不到它——它在元素树上，按树的中序走：
// 碰到 page br 之前先见过 w:t，断点就在段中间（预览只能近似成「整段归新页」）；
// 一个字都没见过，断点就在段前，等价于 pageBreakBefore。
func paraPageBreak(n *wml.Node, raw []byte) (has, beforeText bool) {
	var walk func(ns []*wml.Node) bool
	walk = func(ns []*wml.Node) bool {
		for _, c := range ns {
			if c.Local == "br" && wml.AttrsOf(raw, c.Element).Get("type") == "page" {
				has = true
				return true
			}
			if c.Local == "t" {
				beforeText = true
			}
			if walk(c.Children) {
				return true
			}
		}
		return false
	}
	walk(n.Children)
	return has, beforeText
}

// paraDense 把合并后的段落补丁摊成读数形状。
//
// 两套缩进单位都原样给出（磅与「字符」），谁生效由读者判：Word 认 *Chars，
// 而这里丢掉一套就等于替用户改过版式。
func paraDense(anchor, text string, p spi.ParaPatch) spi.ParaLayout {
	out := spi.ParaLayout{
		Anchor:           anchor,
		Kind:             kindParagraph,
		StyleID:          derefS(p.StyleID),
		Align:            derefS(p.Align),
		IndentLeftPt:     derefF(p.IndentLeftPt),
		IndentRightPt:    derefF(p.IndentRightPt),
		IndentFirstPt:    derefF(p.IndentFirstPt),
		IndentLeftChars:  derefF(p.IndentLeftChars),
		IndentFirstChars: derefF(p.IndentFirstChars),
		SpaceBeforePt:    derefF(p.SpaceBeforePt),
		SpaceAfterPt:     derefF(p.SpaceAfterPt),
		KeepNext:         derefB(p.KeepNext),
		KeepLines:        derefB(p.KeepLines),
		WidowControl:     derefB(p.WidowControl),
		OutlineLevel:     derefI(p.OutlineLevel),
		Text:             text,
		// 在场标记按「合并后有没有值」判：docDefaults 写过段后距时，没写任何间距的段落
		// 确实带着那个间距，这就是它的版式；「哪一层给的」由 Defaults 那一格自己报。
		HasSpacing: p.SpaceBeforePt != nil || p.SpaceAfterPt != nil || p.Line != nil,
		HasOutline: p.OutlineLevel != nil,
	}
	if p.Line != nil {
		l := p.Line.Normalized()
		out.Line = &l
	}
	// 段落边框：叠完链的结果摊成值形状。nil 留成零值 Border（Val==""＝这一边没人写过），
	// 出口据此判「文件没写」；写了 w:val="none" 的那一边是**在场**的，指针非 nil，
	// 由出口的 borderVisible 判成不画——两者在画面上同形，但在契约里不是同一件事。
	if p.BorderTop != nil {
		out.BorderTop = *p.BorderTop
	}
	if p.BorderBottom != nil {
		out.BorderBottom = *p.BorderBottom
	}
	if p.BorderLeft != nil {
		out.BorderLeft = *p.BorderLeft
	}
	if p.BorderRight != nil {
		out.BorderRight = *p.BorderRight
	}
	return out
}

// charDense 把合并后的字符补丁摊成读数形状。
//
// builtin=false 用于 Defaults 那一格：它要报的是「样式表里真写了什么」，
// 补进去的内置缺省在那一格上是伪造文件内容。
func charDense(anchor, text string, p spi.CharPatch, builtin bool) spi.CharLayout {
	size := derefF(p.SizePt)
	if builtin && p.SizePt == nil {
		size = wordCharSizePt
	}
	return spi.CharLayout{
		Anchor:       anchor,
		Extent:       utf8.RuneCountInString(text),
		Text:         text,
		Font:         derefS(p.Font),
		FontEastAsia: derefS(p.FontEastAsia),
		SizePt:       size,
		Bold:         derefB(p.Bold),
		Italic:       derefB(p.Italic),
		Strike:       derefB(p.Strike),
		Underline:    derefS(p.Underline),
		Color:        derefS(p.Color),
		Highlight:    derefS(p.Highlight),
		VertAlign:    derefS(p.VertAlign),
	}
}

// ──── 稠密化的取值器：nil 就是「没写」，读数里按各字段的缺省给 ────

func derefF(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}

func derefB(p *bool) bool {
	if p == nil {
		return false
	}
	return *p
}

func derefS(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func derefI(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

// pick* 是「没写就用 Word 的内置缺省」，与被补上的那一族缺省一起由警告点名。
func pickF(p *float64, def float64) float64 {
	if p == nil {
		return def
	}
	return *p
}

func pickS(p *string, def string) string {
	if p == nil || *p == "" {
		return def
	}
	return *p
}

func pickI(p *int, def int) int {
	if p == nil {
		return def
	}
	return *p
}
