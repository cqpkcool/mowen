package impl

// 版式 HTML：把 spi.Layout 那份额数画成一段带内联样式的 HTML。
//
// 为什么内联而不是 class：这段要插进预览页那棵既有 DOM，而那里的样式表属于整个应用——
// 为这几枚元素再往全局 CSS 加一族选择子，就把「改预览」变成了「改全站样式」，
// 分片体系那 1,000 行围栏也盯在那儿。换来的是这块 HTML 搬到哪儿都长一个样：
// 预览页、单测、回执看的是同一串字节。
//
// 为什么这里不算行、不算页：与 docx_page.go 顶部那条裁定同一条深度线——属性级。
// 只把读数里真有的数摊到 CSS 上。「共 N 页」在 Go 侧没有字体度量可依据，
// 而猜出来的数字一旦印到预览上就被当成事实。
//
// 稠密读数的一处固有代价要说明白：ParaLayout 的数值分不开「文件写了 0」与「文件没写」，
// 所以磅与「字符」两套缩进同时在场时，这里按非 0 的那套画。
// Word 的优先序只在「显式写 0 且另一套非 0」这一种手工文件上与此不同，
// 那种文件在 Word 里本来就只有作者自己知道想干什么。

import (
	"encoding/base64"
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
	"github.com/mowen/mowen-go/src/internal/wordproc/wml"
)

// RenderHTML 产出带版式的 HTML。上限见 spi.DefaultRenderMax。
//
// 与预览的关系是「同一份出处」：这里只吃 Measure 的读数，不另开一条读文件的通路。
// 于是「预览里看到的字号」与「doc_layout 报给模型的字号」结构上不可能分叉——
// 分叉过一次就要修两处，而第二次没人会想起先修读数。
func (e *docxEngine) RenderHTML(fileAbs string, o spi.RenderOptions) (*spi.Rendered, error) {
	lay, d, err := e.measureWithDoc(fileAbs)
	if err != nil {
		return nil, err
	}
	max := o.MaxParagraphs
	if max <= 0 {
		max = spi.DefaultRenderMax
	}
	out := &spi.Rendered{Sections: len(lay.Sections), ParaStyles: lay.ParaStyles, Defaults: lay.Defaults}
	out.Warnings = append(out.Warnings, lay.Warnings...)
	// 每节的版面读数单独一趟：下面画纸那一圈会因为「空节 continue」「上限 break」而漏掉节，
	// 而 Pages 的下标必须与 Sections 对齐（第 i 节就是 Pages[i]），漏一节就把后面全部错一位。
	for _, sec := range lay.Sections {
		out.Pages = append(out.Pages, sec.Page)
	}
	rc := &renderCtx{lay: lay, d: d, out: out, tblAt: map[int]int{}, cmt: d.comments()}
	for i, t := range lay.Tables {
		rc.tblAt[t.From] = i // 两张表不会共用同一段落号：From 取自各表自己的首段
	}

	var b strings.Builder
	b.WriteString(`<div class="wp-doc">`)
	// 每节从「上一节的 To＋1」起画：SectionLayout.To 就是该节收尾的那个段落锚点，
	// 所以节的边界与排版侧数的是同一套序号，不会出现预览切在一节中间。
	from := 0
	for _, sec := range lay.Sections {
		to := sec.To
		if to > len(lay.Paras)-1 {
			to = len(lay.Paras) - 1
		}
		if from > to {
			continue // 空节：该节的 sectPr 就挂在最后一段上，这里一段都不剩
		}
		// 上限切的是**段落数**，表也按段落计入同一笔账：一张 200 格的表就是 200 段。
		truncated := false
		if left := max - out.Blocks; to-from+1 > left {
			if left <= 0 {
				out.Warn("段落上限 %d 已到：从锚点 %s 起未画进本版式。这一格不做逐段拉取——"+
					"要看全部就把这份文档拆小。",
					max, lay.Paras[out.Blocks].Anchor)
				break
			}
			to, truncated = from+left-1, true
		}
		b.WriteString(sectionHTML(rc, sec, from, to))
		out.Blocks += to - from + 1
		if truncated {
			out.Warn("段落上限 %d 已到：从锚点 %s 起未画进本版式。这一格不做逐段拉取——"+
				"要看全部就把这份文档拆小。",
				max, lay.Paras[to+1].Anchor)
			break
		}
		from = sec.To + 1
	}
	b.WriteString(`</div>`)
	if rc.mergedText > 0 {
		out.Warn("%d 处被合并接管（w:vMerge 接续）的格名下写着文字，预览没画它：Word 合并时把这些文字"+
			"搬进了起点那一格，接管的格本身就只剩占位段落。真要找回它们得在 Word 里拆合并。",
			rc.mergedText)
	}
	// 页眉页脚的文字层（公司抬头、页码域结果）现在随纸面画出（见 sectionHTML 的 wp-hf）；
	// 只剩水印——那住在 VML/DrawingML 形状里，这一层不重画。不补这句，「水印怎么没了」会被当成丢东西。
	for _, sec := range lay.Sections {
		if sec.HasHeaderRef || sec.HasFooterRef {
			out.Warn("页眉页脚里的文字（公司抬头、页码）已画进版式预览；但页眉页脚部件里的水印（VML 形状）这一层不重画。")
			break
		}
	}
	// 批注那一族的缺口话不在这里重复：它们随 lay.Warnings 一起进来（measureWithDoc 里一处出处）。
	out.HTML = b.String()
	return out, nil
}

// ──── 一次渲染的状态 ────

// renderCtx 一次 RenderHTML 的随行状态：读数、装载好的正文（只为取图片字节）、警告出口。
//
// 为什么要 tblAt 这张表：画到第 i 段时要立刻知道「这一段是不是某张表的开头」，
// 每次线性扫一遍 Tables 的话，表多的文档就是 O(段数×表数)，而这张表本来就是按段落号排的。
type renderCtx struct {
	lay   *spi.Layout
	d     *document
	out   *spi.Rendered
	tblAt map[int]int
	used  int // 已经内联进本版式的图片字节（解码前）
	// mergedText 被合并接管的格里有文字的那几格：Word 在合并时把文字搬进起点格，
	// 所以预览不画它是对的，但一条都不说就成「预览吞了字」而无从查。
	mergedText int
	// cmt 本 part 的批注读数：正文那一段圈与页眉页脚那一段圈各拿自己那份（谁装载的 d 就问谁要），
	// 两圈共用一份就是把页眉里的批注画进正文、或反过来。
	cmt *commentStore
}

// imageBytes 一张图的字节与它作为 data: URI 时的 MIME。
// 取不到就回 why（说明为什么画不成图、只能留占位），这条理由必须进警告：
// 「图片不见了」与「图片太大没内联」是两件事，混成一句就都没法查。
func (rc *renderCtx) imageBytes(im spi.ImageLayout) (data []byte, mime, why string) {
	if im.Part == "" {
		return nil, "", "关系表里取不到媒体 part（原因见读数那几条警告）"
	}
	raw, ok := rc.d.a.Data(im.Part)
	if !ok {
		return nil, "", "包里已经没有这个 part"
	}
	mime = imageMIME(im.Part)
	if mime == "" {
		return nil, "", "该媒体类型不内联（只认 png/jpg/gif/bmp/tiff/webp/svg）"
	}
	if len(raw) > maxImageBytesOne {
		return nil, "", "单张超过 " + itoa(maxImageBytesOne>>10) + "KB 上限"
	}
	if rc.used+len(raw) > maxImageBytesTotal {
		return nil, "", "本次渲染的图片总量已到 " + itoa(maxImageBytesTotal>>20) + "MB 上限"
	}
	rc.used += len(raw)
	return raw, mime, ""
}

// maxImageBytesOne / maxImageBytesTotal 内联图片的字节闸。
//
// 必须有：版式 HTML 是一次同步响应，而图片走 data: URI（预览页与后端同源，
// 给文档里的媒体新开一条可访问路径是把整个应用暴露出去——本机所有接口都不鉴权）。
// base64 还要再涨四分之三，所以闸量在解码前的字节上。超限的图不静默丢：留占位并警告点名。
const (
	maxImageBytesOne   = 1 << 20
	maxImageBytesTotal = 3 << 20
)

func itoa(n int) string { return strconv.Itoa(n) }

// imageMIME 按包内扩展名给 MIME。认不出回空串＝不内联。
// 名单住在 ooxml.MediaMIME：pptx 的图与 docx 的图是同一种东西，
// 「哪种扩展名允许进 data: URI」是安全边界，只许有一份。
func imageMIME(part string) string { return ooxml.MediaMIME(part) }

// cellText 这枚格名下的全部文字（判「合并吞掉的到底是空格还是有字」用）。
func (rc *renderCtx) cellText(c spi.TableCell) string {
	var b strings.Builder
	for i := c.From; i <= c.To && i < len(rc.lay.Paras); i++ {
		b.WriteString(rc.lay.Paras[i].Text)
	}
	return b.String()
}

// ──── 一节就是一张页面 ────

// renderHfStory 把一枚页眉/页脚部件按正文同一套读数画成 HTML 串（inline style）。
//
// 与正文复用 paragraphHTML 的理由同 RenderHTML 顶部那条裁定：预览里看到的字号、
// 字体与对齐与 doc_read / word_format 改的那条读数必须同源，否则「模型改了字体、预览没变」
// 要查两处。部件里的字（公司抬头、页码域结果）本就住在页眉页脚部件里，
// 不画它就只剩 Word 里看得见、预览里消失——用户框出来报「数据没显示」的正是这块。
//
// 样式表用的是**正文那份**（调用方递进来的 ss，而不是按部件自己再解一遍）：
// 页眉「居中带一条下边线」那件事住在名为 Header 的段落样式里，而部件与正文同属一个包，
// 样式表只有一张。各解一遍的话，两处对同一张表的理解会分叉——分叉的现场就是页眉居中、正文不居中。
//
// 部件里通常没有图与链接：图片与水印是 VML/DrawingML，这一层不替 Word 重画水印，
// 只把文字层搬过来；读不出部件结构（部件缺失或 XML 坏了）就回空串并由调用方记警告。
func renderHfStory(part string, d *document, ss *styleSheet, out *spi.Layout) string {
	hd, err := loadPart(d.a, part)
	if err != nil {
		out.Warn("页眉页脚部件 %s 读不出结构（%s），这一节不画它，只留正文。", part, err)
		return ""
	}
	// 页眉页脚是 Word 里独立的故事，不继承正文各段的直接格式；
	// 但取层次序与正文完全同一条（docDefaults → 命名样式链 → 部件里自己的直接格式），
	// 所以走的是同一个 measureParas，不写第二套读数。
	objs := newObjectsReader(hd)
	paras, err := measureParas(hd, ss, loadNumbering(d), out, objs)
	if err != nil {
		out.Warn("页眉页脚部件 %s 段落读数失败（%s），这一节不画它。", part, err)
		return ""
	}
	if len(paras) == 0 {
		return ""
	}
	lay := &spi.Layout{Paras: paras}
	// renderCtx.out 是 *spi.Rendered（paragraphHTML/imageHTML 写渲染期警告用），
	// 与 measureParas 要的 *spi.Layout 不是同一个；这一层的渲染期警告并回调用方的 out。
	rendered := &spi.Rendered{}
	rc := &renderCtx{lay: lay, d: hd, out: rendered, cmt: hd.comments()}
	var b strings.Builder
	for i := range paras {
		rc.paragraphHTML(&b, i)
	}
	out.Warnings = append(out.Warnings, rendered.Warnings...)
	return b.String()
}

func sectionHTML(rc *renderCtx, sec spi.SectionLayout, from, to int) string {
	var s style
	s.pt("width", sec.Page.PageWPt)
	s.pt("min-height", sec.Page.PageHPt)
	s.add("box-sizing", "border-box")
	s.pt("padding-top", sec.Page.MarginTopPt)
	s.pt("padding-right", sec.Page.MarginRightPt)
	s.pt("padding-bottom", sec.Page.MarginBottomPt)
	// 装订线加在靠装订那一侧（w:gutter 的默认落点），所以左内边距是边距＋装订线。
	// 漏加的那一截在预览里就是「比 Word 宽一截」，而没人会怀疑到装订线头上。
	s.pt("padding-left", sec.Page.MarginLeftPt+sec.Page.GutterPt)
	if sec.Page.ColumnCount > 1 {
		s.num("column-count", sec.Page.ColumnCount)
		s.pt("column-gap", sec.Page.ColumnSpacePt)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<section class="wp-sec" data-section="%d"`, sec.Index)
	// 页高与行网格间距以 data 属性随纸面走：把一块内容搬到新的一页、把行高吸到网格线上，
	// 都要在「纸有多大、格有多宽」的现场做——那是读者（预览页）的事，量得出真行高；
	// 这里只把文件里写的两个数递过去，不在 Go 侧替浏览器算它自己能量出来的东西。
	fmt.Fprintf(&b, ` data-page-h="%s"`, ptText(sec.Page.PageHPt))
	if pitch := lineGridPitchPt(sec.Page); pitch > 0 {
		fmt.Fprintf(&b, ` data-grid="%s"`, ptText(pitch))
	}
	fmt.Fprintf(&b, ` style="%s">`, s.String())
	rc.blocksHTML(&b, from, to, -1)
	// 页眉页脚：绝对定位在纸张上边距区（顶）与下边距区（底），不参与正文翻页流——
	// 每页都带一份（前端克隆纸面时连同这一块一起拷）。左右内边距与版心对齐，
	// 用本节自己的左右页边距（含装订线）套，免得页眉比正文宽出去一截。
	rc.hfHTML(&b, "wp-header", sec.HeaderHTML, sec.Page.MarginLeftPt+sec.Page.GutterPt, sec.Page.MarginRightPt)
	rc.hfHTML(&b, "wp-footer", sec.FooterHTML, sec.Page.MarginLeftPt+sec.Page.GutterPt, sec.Page.MarginRightPt)
	b.WriteString(`</section>`)
	return b.String()
}

// hfHTML 一枚页眉页脚盒子：空串不画（没有引用、或读不出）。盒子自身只定位（abs + 左右内边距），
// 里面每段各自的字号/字体/对齐由 paragraphHTML 的 inline style 撑着——这里再写一条 font-size
// 就成了第二个出处，同一份文档在预览与 Word 里会各长各的。
func (rc *renderCtx) hfHTML(b *strings.Builder, cls, html string, padL, padR float64) {
	if html == "" {
		return
	}
	fmt.Fprintf(b, `<div class="wp-hf %s" style="padding-left:%s;padding-right:%s">%s</div>`,
		cls, ptText(padL), ptText(padR), html)
}

// ──── 一段序列，其中有些段属于某张表 ────

// lineGridPitchPt 这一节行网格的间距（磅）；行不对齐网格就回 0。
//
// Word 的 w:docGrid 写了 lines 一族（lines / linesAndChars / snapToChars）时，
// 每一行都被吸到网格线上：一个 15pt 的空行天然行高约 19pt，吸上去就是两格 15.6pt——
// 封面靠空行把标题顶到页中的文档，差掉这一步整个封面就缩到页顶去了。
// type="default"（或不写）＝没开行网格，不吸。
func lineGridPitchPt(p spi.PageSetup) float64 {
	if !p.HasDocGrid {
		return 0
	}
	switch p.DocGridType {
	case "lines", "linesAndChars", "snapToChars":
	default:
		return 0
	}
	if p.DocGridLinePitchPt <= 0 {
		return 0
	}
	return p.DocGridLinePitchPt
}

// blocksHTML 逐段画；撞上某张表的首段就整张画完再跳到它的末段之后。
//
// 「表由它自己的段落范围定义、出口按范围递归下探」这一条是读数契约定的（spi.TableLayout）：
// 嵌套表因此不需要第二套模型——外层格的范围按 min..max 把内层那段包住，
// 走到那里自然又命中内层那张表。
//
// 范围不全在本节里的表不画成表（to 那道判据）：半张表的 <table> 会吞掉后面的段落，
// 那比「这几格退回普通段落」糟得多。
//
// self 是「正在画的这张表的下标」，走它自己的格时必须排除：首格的范围就是从表的 From 起的，
// 不排除就会在同一枚段落号上再画一次自己——那是无限递归，实测把进程撑到 stack overflow。
func (rc *renderCtx) blocksHTML(b *strings.Builder, from, to, self int) {
	for i := from; i <= to; i++ {
		if ti, ok := rc.tblAt[i]; ok && ti != self {
			t := rc.lay.Tables[ti]
			if t.To <= to {
				rc.tableHTML(b, ti, t)
				i = t.To
				continue
			}
		}
		rc.paragraphHTML(b, i)
	}
}

// ──── 一张表 ────

func (rc *renderCtx) tableHTML(b *strings.Builder, self int, t spi.TableLayout) {
	var s style
	// collapse 是必须的：Word 的表格网格是相邻格共用一条线，而 CSS 默认的 separated
	// 会在每条内线上留一道缝，画出来就成了双线。
	s.add("border-collapse", "collapse")
	// 一张比版心还宽的表在预览里会溢出纸面：Word 的做法是把列压回去，这里用 max-width 换到
	// 同样的观感。它属于预览自身的约束（不是文件里的数），与 <img> 上那条同理。
	s.add("max-width", "100%")
	if len(t.ColWidthsPt) > 0 {
		// 有列轨才锁 fixed：CSS 默认的 auto 布局按内容撑开，那样 w:tblGrid 就白读了。
		s.add("table-layout", "fixed")
	}
	if !tableHasBorder(t) {
		// 整张表一条线都没读到时给一条预览自身的虚线框。
		// 方向要说清：这不是 Word 画的那条线（那类线只从读数来），
		// 但一张看不见边的表在预览里就是「表格没了」，那条假线换回的是结构可见性。
		// 为什么线在这里内联而不是在站点样式表里：这段 HTML 搬到哪儿都要长一个样。
		s.add("border", "1px dashed "+previewHairlineColor)
	}
	anchor := ""
	if t.From < len(rc.lay.Paras) {
		anchor = rc.lay.Paras[t.From].Anchor
	}
	fmt.Fprintf(b, `<table class="wp-tbl" data-anchor="%s" style="%s">`, wml.EscapeAttr(anchor), s.String())
	if len(t.ColWidthsPt) > 0 {
		// 列轨宽度是文件自己写的（w:tblGrid），fixed 布局才按它排而不是按内容撑开。
		b.WriteString(`<colgroup>`)
		for _, w := range t.ColWidthsPt {
			cs := style{}
			cs.pt("width", w)
			fmt.Fprintf(b, `<col style="%s">`, cs.String())
		}
		b.WriteString(`</colgroup>`)
	}
	b.WriteString(`<tbody>`)
	for _, row := range t.Rows {
		if row.Header {
			// 只标结构、不加粗不居中：Word 里「标题行」的观感来自表格样式的 firstRow 区域，
			// 而表格样式那一层还不参与（见 Measure 那条警告点名的四层）。
			// 把 UA 默认的 <th> 观感拿来冒充它就是说谎。
			fmt.Fprintf(b, `<tr data-header="1">`)
		} else {
			b.WriteString(`<tr>`)
		}
		for _, c := range row.Cells {
			if c.Merge == "continue" {
				// 这一格已被上一行的合并格接管：td 都不出，才不占列。
				// 它名下的段落因此不画——Word 也不画（合并时文字被搬进起点那格）。
				// 但文件里真写着字的话要说出来，否则那就是「预览吞了字」而不明原因。
				if rc.cellText(c) != "" {
					rc.mergedText++
				}
				continue
			}
			var cs style
			if c.WidthPt > 0 {
				cs.pt("width", c.WidthPt)
			}
			borderCSS(&cs, "top", c.BorderTop)
			borderCSS(&cs, "bottom", c.BorderBottom)
			borderCSS(&cs, "left", c.BorderLeft)
			borderCSS(&cs, "right", c.BorderRight)
			// 格内留白是预览自己的呼吸感，不是读数：Word 的缺省单元格边距住在表格样式里，
			// 而样式链不参与。与空段那枚 &#160; 同一条理由——没有它就没法看，而不是它属于文档。
			if hex := cssHexColor(c.Shade); hex != "" {
				cs.add("background-color", hex)
			}
			cs.add("padding", "1pt 3pt")
			fmt.Fprintf(b, `<td style="%s"`, cs.String())
			if c.ColSpan > 1 {
				fmt.Fprintf(b, ` colspan="%d"`, c.ColSpan)
			}
			if c.RowSpan > 1 {
				fmt.Fprintf(b, ` rowspan="%d"`, c.RowSpan)
			}
			b.WriteString(`>`)
			rc.blocksHTML(b, c.From, c.To, self)
			b.WriteString(`</td>`)
		}
		b.WriteString(`</tr>`)
	}
	b.WriteString(`</tbody></table>`)
}

// previewHairlineColor 预览自身那条虚线的颜色（不属于任何读数）。
const previewHairlineColor = "#8a94a6"

// tableHasBorder 这张表里是否至少有一条线是文件写的。
func tableHasBorder(t spi.TableLayout) bool {
	for _, row := range t.Rows {
		for _, c := range row.Cells {
			for _, b := range []spi.Border{c.BorderTop, c.BorderBottom, c.BorderLeft, c.BorderRight} {
				if borderVisible(b) {
					return true
				}
			}
		}
	}
	return false
}

// borderCSS 一枚边框（单元格的一条边、或段落 w:pBdr 的一条边）→ CSS 的一条 border-*- 声明。
// 画不出来的（none/hidden/space，或三线宽全缺）整条不落，与「颜色只认 RRGGBB」同一取向：
// 宁可少一条声明，也不把文档内容变成样式表里的一段任意文本。
func borderCSS(s *style, side string, b spi.Border) {
	if !borderVisible(b) {
		return
	}
	// 1/8 磅 → 至少 1px：Word 的 hairline（sz=2，即 0.25pt）在屏幕上直接按 0 画就是「线不见了」。
	w := "1px"
	if pt := b.SzEighthPt / 8; pt >= 1 {
		w = ptText(pt)
	}
	kind := borderKind(b.Val)
	if kind == "" {
		return
	}
	decl := w + " " + kind
	if hex := cssHexColor(b.Color); hex != "" {
		decl += " " + hex
	}
	s.add("border-"+side, decl)
}

// cssHexColor 一条颜色读数 → 能进 CSS 的写法；落不进就返回空串（调用方整条不写色）。
//
// 为什么不能直接用 validate.go 里的 isColorVal：那把尺量的是「这个字符串能不能当 w:color 写进文件」，
// 而 "auto" 在 OOXML 里恰好是合法取值（它是 TextColor::Auto 的字面写法，见 validate.go:83 那一条）。
// 拿它当 CSS 的闸，边框就会落出一条 `1px solid #auto`——浏览器判定整条声明非法，
// **整条线都不画**，比省掉颜色糟得多（省色时 CSS 按 currentColor，那正是 Word「自动」的意思）。
// 实测踩中的形状：w:color="auto" 是 Word 存 pBdr 与 tcBorders 时的缺省写法，
// 页眉那条底线与文档里的表格框线都带它。
//
// 挡住 "auto" 的是「必须正好六位」这一道，不是再点名一次 auto：
// 加一条 s=="auto" 的保护是冗余（它四位就过不了长度闸），而冗余保护在变异测试里杀不掉，
// 只会让人以为这里有两道闸。
func cssHexColor(s string) string {
	if len(s) != 6 || !spi.IsColorVal(s) {
		return ""
	}
	return "#" + s
}

// borderVisible 这条线要不要画。
func borderVisible(b spi.Border) bool {
	switch b.Val {
	case "", "nil", "none", "hidden", "space":
		return false
	}
	return borderKind(b.Val) != ""
}

// borderKind OOXML 线型 → CSS 的 border-style。
//
// 取值表抄 wordcraft crates/doc/src/props.rs:567-579 的 from_ooxml，两处偏离都写在名字上：
//  1. 它的兜底是「认不出的都按 single」（那是把二十多档收成九档的代价）。这里照旧：
//     inset/outset/各种 mesh 在 CSS 里没有对应形状，画成实线只是少画花样，不改内容。
//  2. "hidden"/"space" 却必须归到「不画」——这两档在 schema 里写的就是「这里没有线」，
//     跟着兜底走会在 Word 没线的地方凭空多出一条来。
//
// triple 归 double、dotDash/dotDotDash 归 dashed：与下面 underlineOf 同一条近似方向。
func borderKind(val string) string {
	switch val {
	case "double", "triple":
		return "double"
	case "dotted":
		return "dotted"
	case "dashed", "dashSmallGap", "dotDash", "dotDotDash":
		return "dashed"
	case "wave", "doubleWave":
		return "wavy"
	case "nil", "none", "hidden", "space":
		return ""
	}
	return "solid" // single/thick 与一切认不出的线型
}

// ──── 一段 ────

func (rc *renderCtx) paragraphHTML(b *strings.Builder, i int) {
	p := rc.lay.Paras[i]
	var s style
	// 对齐：OOXML 的 both 就是两端对齐，CSS 叫 justify。
	// distribute（分散对齐）在 CSS 里没有对应物，画成 justify 是最接近的现有形状，
	// 不是等价——所以这一条只落 CSS，不反过来声称读数是错的。
	switch p.Align {
	case "left", "start":
		s.add("text-align", "left")
	case "right", "end":
		s.add("text-align", "right")
	case "center":
		s.add("text-align", "center")
	case "both", "distribute":
		s.add("text-align", "justify")
	}
	// 段前段后一定落地，哪怕值是 0：不写就换成浏览器给 <p> 的默认外边距，
	// 那大约是 1em，会被读成「这份文档设了段后距」。
	s.force("margin-top", ptText(p.SpaceBeforePt))
	s.force("margin-bottom", ptText(p.SpaceAfterPt))
	if p.Line != nil {
		if v := lineHeightCSS(*p.Line); v != "" {
			s.add("line-height", v)
		}
	}
	// 段落的基准字号取段末标记（w:pPr/w:rPr）：Word 里每行的高度下限就是它撑出来的那根支柱，
	// 空段的整行高度更是全靠它。不落这一条，浏览器按宿主页面自己的字号当支柱，
	// 封面上十几枚 15pt 的空行就塌成一指宽——标题从页中被拽到页顶。
	s.pt("font-size", p.MarkSizePt)
	s.add("margin-left", indentCSS(p.IndentLeftChars, p.IndentLeftPt))
	s.add("margin-right", ptOrNil(p.IndentRightPt))
	s.add("text-indent", indentCSS(p.IndentFirstChars, p.IndentFirstPt))
	// 段落边框四边。中文模板的页眉下方那条横线就走这一族，而且它**不写在页眉那一段上**——
	// 它写在段落自己的 w:pStyle 指向的 header 样式里（见 spi.ParaLayout 那四枚的注释），
	// 所以这一族必须吃叠完样式链的读数：只认段自己的 pPr，每张纸就少一条线，
	// 而对拍基准图里它有。
	borderCSS(&s, "top", p.BorderTop)
	borderCSS(&s, "bottom", p.BorderBottom)
	borderCSS(&s, "left", p.BorderLeft)
	borderCSS(&s, "right", p.BorderRight)
	// 段底实色：与边框同一处声明，取值还是同一把尺（cssHexColor）。
	if hex := cssHexColor(p.Shade); hex != "" {
		s.add("background-color", hex)
	}

	fmt.Fprintf(b, `<p data-anchor="%s" data-kind="%s"`, wml.EscapeAttr(p.Anchor), wml.EscapeAttr(p.Kind))
	// 翻页与网格豁免是文件里写明的事实，以 data 属性递给预览页：
	// 哪一侧翻页（-before＝这段之前）由读侧判好，这里不重复那套判据。
	if p.PageBreakBefore {
		b.WriteString(` data-page-break-before="1"`)
	}
	if p.HasPageBreak {
		b.WriteString(` data-page-break="1"`)
	}
	if p.SnapToGridOff {
		b.WriteString(` data-nosnap="1"`)
	}
	// 制表位表：落点的位置、对齐与前导（口径与为什么不进写侧补丁见 spi.ParaLayout.TabStops）。
	// 浏览器只在真的挂着 .wp-tab 的那一段上读它；一段没有跳位字符时这一串不参与任何计算，
	// 但它是文件里写明的事实，不该由出口替 Word 判「用不上就不说」。
	if len(p.TabStops) > 0 {
		fmt.Fprintf(b, ` data-tabs="%s"`, wml.EscapeAttr(tabStopsAttr(p.TabStops)))
	}
	if p.StyleID != "" {
		fmt.Fprintf(b, ` data-style="%s"`, wml.EscapeAttr(p.StyleID))
	}
	// 导航层级：预览页据此建左侧大纲栏（缩进与「点哪一段」都靠它）。
	// 与 data-kind="heading" 不是一回事——kind 只说「这是标题」，这一枚说的是「它是第几级」，
	// 而层级可能来自样式表（见 spi.ParaLayout.HasNavLevel）。缺了这一枚，大纲只有一个平层。
	if p.HasNavLevel {
		fmt.Fprintf(b, ` data-outline="%d"`, p.NavLevel)
	}
	if s.Empty() {
		b.WriteString(`>`)
	} else {
		fmt.Fprintf(b, ` style="%s">`, s.String())
	}
	if len(p.Images) == 0 && strings.TrimSpace(p.Text) == "" {
		// 空段（包括只写了空格的段——Word 里那也是实打实的一行）也要占一行高：
		// 没有这枚不换行空格，浏览器把纯空白折叠成零高的空行盒，连续空段会在预览里塌成一条缝，
		// 而用户在 Word 里看得见那些空行。行高由段末标记的字号撑（见上面 font-size 那条）。
		b.WriteString("&#160;")
	}
	// 编号标记排在正文之前、空段的 &#160; 之后：那一枚不换行空格只是「这一行有高度」，
	// 而 Word 里空列表行的样子就是「标记 + 空的正文」，标记必须在它前面才看得见。
	b.WriteString(numMarkerHTML(p))
	// 图按 BeforeRun 插进 run 序列：那个位置是读数按字节偏移量出来的，
	// 图与文字的前后在 Word 里就是这个前后。跳位字符同一口径（TabMarks），两串各自独立推进。
	next := 0
	nt := 0
	for m, r := range p.Runs {
		for next < len(p.Images) && p.Images[next].BeforeRun <= m {
			rc.imageHTML(b, p.Images[next])
			next++
		}
		for nt < len(p.TabMarks) && p.TabMarks[nt] <= m {
			b.WriteString(tabHTML)
			nt++
		}
		// 批注底色：这一枚 run 被哪几串盖住就描哪一层（覆盖关系在读数里算好，这里只画）。
		body := runHTML(r)
		if len(r.Cmt) > 0 {
			body = cmtHighlightHTML(r.Cmt, body, rc.cmt.colorOf(r.Cmt[0]))
		}
		b.WriteString(body)
	}
	for ; next < len(p.Images); next++ {
		rc.imageHTML(b, p.Images[next])
	}
	for ; nt < len(p.TabMarks); nt++ {
		b.WriteString(tabHTML)
	}
	// 批注气泡：在这一段开头的每一串都在这里画一枚（一份批注只此一枚气泡，
	// 跨到别段的其余部分只带底色）。引到了但部件里没那条的画不出来——返回空串。
	for _, id := range p.CmtOpens {
		b.WriteString(cmtBubbleHTML(rc.cmt.thread(id), rc.cmt.colorOf(id), p.Anchor))
	}
	b.WriteString(`</p>`)
}

// tabHTML 段内一枚跳位字符的占位。
//
// 它天生是零宽、无内容的：宽度要现场量才知道推多远（落点减去当前 x），
// 点线要按实际空隙数着填（少一枚就断线，多一枚被 overflow 裁掉）。
// 所以这一族只有 Go 侧的「跳了几次、可以落到哪儿」两份事实，最后一公里在浏览器里算
// ——与行网格、翻页同一分工：Go 没有字体度量，量出来的宽度是猜的。
//
// 样式全写在 inline：这一族不许往全局 CSS 写 .wp- 选择子（见 20-doc-layout.css 顶部那条裁定），
// 否则同一份文档在预览与导出里会因全局样式改动而分叉。.wp-tab 这个类名只给查询用。
const tabHTML = `<span class="wp-tab" style="display:inline-block;width:0;white-space:nowrap;overflow:hidden"></span>`

// numMarkerHTML 一段的编号标记（`1.`／`a)`／`•`…），坐在正文之前。
//
// 盒子宽度取这一段的**悬挂量**（hanging，磅或「字符」按 indentCSS 那同一条取舍）：
// Word 把标记放在「左缩进 − 悬挂」处，然后一步制表走到左缩进，正文的第一枚字就落在那儿。
// 把标记做成恰好那么宽的一个 inline-block，同一形状不需要字体度量——宽度是文件里写的数，
// 不是量出来的（与 .wp-tab 那一族「最后一公里在浏览器里算」正相反：这里没有最后一公里）。
//
// 取值域是读数里那两枚缩进，所以判据跟着 w:suff 的三档走（ECMA-376 §17.3.2.31）：
//
//	· tab（缺省）＋有悬挂 → 定宽盒子，正文落在左缩进上；
//	· space → 标记后跟一枚真空格，正文紧接其后（Word 的「空格」档就是这个观感）；
//	· nothing → 什么都不加，正文贴着标记。
//
// tab 而没有悬挂时不补盒子：那时「制表走到哪」由这份文档的制表位表决定，而本行没有位可落，
// 硬造一个宽度就是替文件编一个它没写的数——留白比编数好，缺口由读数的警告说。
//
// 类名 .wp-num 是前端那两把尺子（字数与查找）的豁免标记：它不是正文写的字，
// 与 .wp-hf（页眉页脚）和 .wp-tab（点线占位）同族。样式全写在 inline——这一族不许
// 往全局 CSS 写 .wp- 选择子（见 20-doc-layout.css 顶部那条裁定）。
func numMarkerHTML(p spi.ParaLayout) string {
	if p.NumMarker == "" {
		return ""
	}
	txt := wml.EscapeAttr(p.NumMarker)
	// 悬挂量与它的单位：字符那一套在场就按字符判（indentCSS 同一取舍，两处不能各判一套），
	// 否则看磅那一套。em 是「当前字号的一字宽」，与 w:*Chars 同轴。
	hang, unit := "", ""
	if p.IndentFirstChars != 0 {
		if p.IndentFirstChars < 0 {
			hang, unit = strconv.FormatFloat(-p.IndentFirstChars, 'f', -1, 64), "em"
		}
	} else if p.IndentFirstPt < 0 {
		hang, unit = strconv.FormatFloat(-p.IndentFirstPt, 'f', -1, 64), "pt"
	}
	switch p.NumSuff {
	case "space":
		return `<span class="wp-num" style="white-space:pre">` + txt + " </span>"
	case "nothing":
		return `<span class="wp-num">` + txt + `</span>`
	}
	if hang == "" {
		return `<span class="wp-num">` + txt + `</span>`
	}
	return `<span class="wp-num" style="display:inline-block;width:` + hang + unit + `">` + txt + `</span>`
}

// tabStopsAttr 制表位表压成一串属性值：每枚「位置,对齐,前导」，枚之间分号分隔。
//
// 手拼而不是 encoding/json：三枚值全 ASCII 且住在一个封闭取值表里（见 tabAlignOf），
// JSON 会把引号带进属性值，那正是本文件其余部分一路避开的形状。
// 位置用最短可还原写法（-1 精度）：8296 twips 就是 414.8pt，写成 414.80000000000007
// 会让这一串进快照对比与文档围栏的逐字判据。
func tabStopsAttr(stops []spi.TabStop) string {
	parts := make([]string, 0, len(stops))
	for _, t := range stops {
		parts = append(parts, strings.Join([]string{strconv.FormatFloat(t.PosPt, 'f', -1, 64), t.Align, t.Leader}, ","))
	}
	return strings.Join(parts, ";")
}

// ──── 一张图 ────

// imageHTML 一张图：能取到字节就内联成 data: URI，取不到就留一枚看得见的占位。
//
// 为什么走 data: 而不是给媒体开一条 HTTP 路径：本机的接口全都不鉴权，
// 「按路径取文档里的图片」等于把worker 数据根里的任意 part 变成谁能都能读的公开文件。
// 代价就是这道字节闸，而超限的那张必须点名——「图片不见了」和「图片没内联」是两个结论。
func (rc *renderCtx) imageHTML(b *strings.Builder, im spi.ImageLayout) {
	name := im.Name
	if name == "" {
		name = path.Base(im.Part)
	}
	if name == "." || name == "/" {
		name = "图片"
	}
	var s style
	// 版面框按读数落：Word 里这张图就占这么大。同时限住 max-width，
	// 因为一张比版心还宽的图在预览里会把整页撑出去——那是溢出不是版式。
	if im.WidthPt > 0 {
		s.pt("width", im.WidthPt)
		s.add("max-width", "100%")
	}
	if im.HeightPt > 0 {
		s.pt("height", im.HeightPt)
	}
	data, mime, why := rc.imageBytes(im)
	if why != "" {
		rc.out.Warn("图片 %s 没画出来（%s）：这里留的是名字占位。", name, why)
		fmt.Fprintf(b, `<span class="wp-img-skip">%s</span>`, wml.EscapeAttr(name))
		return
	}
	s.add("display", "inline-block")
	fmt.Fprintf(b, `<img class="wp-img" src="data:%s;base64,%s" alt="%s"`, mime,
		base64.StdEncoding.EncodeToString(data), wml.EscapeAttr(name))
	if s.Empty() {
		b.WriteString(`>`)
	} else {
		fmt.Fprintf(b, ` style="%s">`, s.String())
	}
}

// ──── 一个 run ────

func runHTML(c spi.CharLayout) string {
	var s style
	if f := fontStack(c.Font, c.FontEastAsia); f != "" {
		s.add("font-family", f)
	}
	if c.SizePt > 0 {
		s.pt("font-size", c.SizePt)
	}
	if c.Bold {
		s.add("font-weight", "bold")
	}
	if c.Italic {
		s.add("font-style", "italic")
	}
	if c.Strike || c.Underline != "" {
		// 两条线合成一次声明：CSS 里同名属性写两遍只有最后一遍生效，
		// 分开 add 的话「又加粗又下划线」会顺手把删除线吃掉。
		var lines []string
		if c.Strike {
			lines = append(lines, "line-through")
		}
		styleName := ""
		if u := underlineOf(c.Underline); u != "" {
			lines = append(lines, "underline")
			styleName = u
		}
		if len(lines) > 0 {
			s.add("text-decoration-line", strings.Join(lines, " "))
			s.add("text-decoration-style", styleName)
		}
	}
	// 颜色只认 RRGGBB：值里带别的东西（比如 "auto" 或坏掉的字符串）就整条不落，
	// 宁可少画一条声明，也不让文档内容变成样式表里的任意一段文本。
	// 与边框那一路共用同一把尺（cssHexColor），两处不许对 "auto" 各判一次。
	if hex := cssHexColor(c.Color); hex != "" {
		s.add("color", hex)
	}
	if rgb, ok := spi.HighlightRGB(c.Highlight); ok {
		s.add("background-color", fmt.Sprintf("#%06X", rgb))
	}
	// w:shd 的任意色底纹排在具名突出色之后：CSS 里同名属性后写的赢，而 Word 画的也是
	// 底纹盖在突出色上头。两处各判一次「什么算合法色号」就会分叉，所以共用 cssHexColor。
	if hex := cssHexColor(c.Shade); hex != "" {
		s.add("background-color", hex)
	}
	// 上/下标只挪基线、不缩字号：缩一号会与读数里的字号打架，
	// 而「这段是 12pt 的上标」在 Word 里本来就不是靠字号表达的。
	switch c.VertAlign {
	case "superscript":
		s.add("vertical-align", "super")
	case "subscript":
		s.add("vertical-align", "sub")
	}

	text := wml.EscapeAttr(c.Text)
	if text == "" {
		return "" // 只有换页/图片的那类 run 没有文字，画出来就是一枚空 span，纯属噪音
	}
	inner := text
	if !s.Empty() {
		inner = fmt.Sprintf(`<span style="%s">%s</span>`, s.String(), text)
	}
	if c.Href == "" {
		return inner
	}
	// <a> 本身不挂任何样式：那一串蓝与下划线来自文件里的 Hyperlink 字符样式，
	// 而它现在**确实**参与取层（run 上的 w:rStyle → docx_styles.go 的字符链），
	// 于是内层那枚 span 带的就是文件自己写的颜色与线型。这里再补一条 UA 默认样式，
	// 就等于在样式表里那一条不存在（或读不出）的文档上假称「文件写着蓝色」。
	//
	// target/rel 这两条沿用正文 Markdown 链接已有的写法（app.js/05 那枚渲染器同一条）：
	// 不带 _blank 的话，在浏览器里点一下就把应用这一整页换成了别人的网站，
	// 而在桌面壳里由 12d 那个捕获阶段的委托接管、交回系统浏览器。
	return fmt.Sprintf(`<a href="%s" target="_blank" rel="noopener noreferrer">%s</a>`, wml.EscapeAttr(c.Href), inner)
}

// fontStack 中西文字体排前、中日韩字体排后。
//
// 这个顺序不是随手排的：西文字体没有中日韩字形，浏览器遇到那些字形会自动往后找一家，
// 于是「西文 Times、中文宋体」正好是 Word 按 ascii/eastAsia 分派出来的同一眼效果。
// 反过来的话，中文字体自带的那些西文字形会把英文一起接管，看着就像「西文字体没设上」。
//
// 引号用单引号而不是双引号：整串要塞进 style="…" 这一枚双引号属性里，
// 用双引号就是自己把属性截断——CSS 认单引号，两边都合法。
// 名字里剩下的引号一律去掉：字体名带引号不是合法输入，留着只会让整条声明失效，
// 而那正是「样式表明明写了字体、预览没变」最难查的一种形状。
func fontStack(ascii, eastAsia string) string {
	a, e := cssName(ascii), cssName(eastAsia)
	switch {
	case a != "" && e != "":
		return "'" + a + "','" + e + "'"
	case a != "":
		return "'" + a + "'"
	case e != "":
		return "'" + e + "'"
	}
	return ""
}

// cssName 把一个来自文档的字体名收成能进 CSS 的形状。
func cssName(s string) string {
	if s == "" {
		return ""
	}
	s = strings.NewReplacer(`"`, "", `'`, "", `\`, "", ";", "", "(", "", ")", "").Replace(s)
	return wml.EscapeAttr(strings.TrimSpace(s))
}

// underlineOf OOXML 的线型 → CSS 的 text-decoration-style；认不出或不画的那档回 ""。
//
// 表的取值域与 spi.Underline 一致（那 11 枚，出处 wordcraft crates/doc/src/props.rs:102）。
// 两处近似：words 在 CSS 里没有「只划单词」的现有形状，按整条实线画；
// dotDash 与 dotDotDash 都归到 dashed。近似的方向是「少画一点花样」，不是改内容。
func underlineOf(u string) string {
	if u == "none" || u == "" {
		return ""
	}
	switch u {
	case "single", "words", "thick":
		return "solid"
	case "double":
		return "double"
	case "dotted":
		return "dotted"
	case "dash", "dotDash", "dotDotDash":
		return "dashed"
	case "wave", "wavyDouble":
		return "wavy"
	}
	return ""
}

// lineHeightCSS 行距：auto 那档的 Value 是倍数，直接进 CSS 的无单位 line-height；
// atLeast/exact 是磅。exact 在 CSS 里不裁切超出部分——属性级预览不为这一条补机制。
func lineHeightCSS(l spi.LineSpacing) string {
	switch l.Rule {
	case spi.LineRuleAtLeast:
		return ptText(l.Value)
	case spi.LineRuleExact:
		return ptText(l.Value)
	default:
		if l.Value <= 0 {
			return ""
		}
		return strconv.FormatFloat(l.Value, 'f', -1, 64)
	}
}

// indentCSS 两套缩进单位里挑一套：字符那套非 0 就用它（Word 也认这套），否则用磅。
// em 是「当前字号的一字宽」，与 w:*Chars 的定义同轴，所以「首行缩进 2 字符」就是 2em。
func indentCSS(chars, pt float64) string {
	if chars != 0 {
		return strconv.FormatFloat(chars, 'f', -1, 64) + "em"
	}
	return ptOrNil(pt)
}

// ptOrNil 0 不落地：CSS 里 0 就是「没有」，写出来只是噪音。
func ptOrNil(v float64) string {
	if v == 0 {
		return ""
	}
	return ptText(v)
}

// ptText 最短往返记法：22.5 不写成 22.500000，而 71.99999 也不能缩成 72。
func ptText(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64) + "pt"
}

// ──── 一枚内联样式表 ────

type style struct{ parts []string }

func (s *style) add(prop, val string) {
	if val == "" {
		return
	}
	s.parts = append(s.parts, prop+":"+val)
}

// force 明知值可能是 0 也必须写出来（见 paragraphHTML 里段前段后那两行）。
func (s *style) force(prop, val string) { s.parts = append(s.parts, prop+":"+val) }

func (s *style) pt(prop string, v float64) { s.add(prop, ptOrNil(v)) }
func (s *style) num(prop string, n int) {
	if n != 0 {
		s.add(prop, strconv.Itoa(n))
	}
}
func (s *style) Empty() bool    { return len(s.parts) == 0 }
func (s *style) String() string { return strings.Join(s.parts, ";") }
