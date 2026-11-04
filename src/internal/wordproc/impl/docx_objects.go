package impl

// 内联对象的读侧：链接的目标、段里的图、表格的结构与边框。
//
// 三类对象住在三个完全不同的形状里（关系表 / DrawingML+OPC 媒体 part / w:tbl 树），
// 收在同一趟 Measure 里只有一个理由：**都吃这一次 Scan 建好的那棵树**。
// 各开一趟扫描的话偏移就分家了——图挂到隔壁段落、链接裹住错的那半行字，
// 这类错位不报错，只在预览里表现为「画出来了，但位置不对」。
//
// 只读、绝不写：这一族的改动（换链接目标、删图）走的是 docproc 那一侧。
// 版式侧要写图就得再造一整套 DrawingML 发射器，而属性级裁定不覆盖它。

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
	"github.com/mowen/mowen-go/src/internal/wordproc/wml"
)

// hrefSchemes 预览页允许点出去的协议。
//
// 这份名单是安全边界而不是格式偏好：这段 HTML 要插进应用自己的页面，
// 而文档里写的目标完全由文档作者控制。放行 javascript: 就等于让一份别人发来的 docx
// 在本应用的上下文里执行脚本——链接文字看着正常，点下去做的是另一回事。
// file:// 也一并挡掉：本机路径在预览页里点不开，却会把你机器上「这文件在哪」说出去。
var hrefSchemes = []string{"http://", "https://", "mailto:", "ftp://", "ftps://", "tel:"}

// hrefAllowed 判一枚关系目标能不能进 href。
func hrefAllowed(target string) bool {
	l := strings.ToLower(strings.TrimSpace(target))
	for _, p := range hrefSchemes {
		if strings.HasPrefix(l, p) {
			return true
		}
	}
	return false
}

// rawImage 一张图的读数加上它在文件里的起始偏移：BeforeRun 要靠偏移与 run 比先后。
type rawImage struct {
	img spi.ImageLayout
	at  int64
}

// objectsReader 一趟 Measure 里这三类对象的读者，兼聚合计数。
type objectsReader struct {
	d    *document
	rels ooxml.Rels
	// byPara 段落锚点序号 → 该段里的图。一次全文扫描建好：
	// 逐段再筛一遍元素序列的话，千段文档就是千次全表遍历，而 Measure 在同步响应里跑。
	byPara map[int][]rawImage

	anchorLinks int // 只写了 w:anchor 的段内链接：预览页没书签宿主，故不画成链接
	deadLinks   int // 写了 r:id 而关系表查不到，或那条不是包外目标
	schemeLinks int // 包外目标，但协议不在允许名单里
	imgNoRef    int // 图根本没有 r:embed/r:id 引用
	imgNoPart   int // 引用与关系都在，包里却没有那个 part
	imgExternal int // 图的关系指向包外地址：不取字节，也不让预览页去访问
	skippedTbl  int // 结构枚举不出「逐格无缝覆盖」的那张表，整张退回普通段落画
}

func newObjectsReader(d *document) *objectsReader {
	o := &objectsReader{d: d, rels: ooxml.Rels{}, byPara: map[int][]rawImage{}}
	raw, ok := d.a.Data(ooxml.RelPartPath(d.part))
	if ok {
		o.rels = ooxml.ParseRels(raw)
	}
	return o
}

// ──── 链接 ────

// hrefOf 这个 run 若被一枚 w:hyperlink 裹着，回它能点出去的目标；否则回空串。
//
// w:hyperlink 是 run 的**容器**而不是属性，所以判据在树上而不在 rPr 里：
// 从该 run 的元素往上找第一枚 w:hyperlink 祖先。
func (o *objectsReader) hrefOf(tr ooxml.TextRun) string {
	n := o.d.index[tr.Start]
	if n == nil {
		return ""
	}
	hl := n.Ancestor("hyperlink")
	if hl == nil {
		return ""
	}
	a := wml.AttrsOf(o.d.raw, hl.Element)
	rid := a.Get("id") // r:id 的 local 名就是 id，前缀在 attrsOf 里已经剥掉
	if rid == "" {
		if a.Get("anchor") != "" {
			o.anchorLinks++
		}
		return ""
	}
	rel := o.rels.TargetOf(rid)
	if rel.Target == "" || !strings.EqualFold(rel.Mode, "External") {
		o.deadLinks++
		return ""
	}
	if !hrefAllowed(rel.Target) {
		o.schemeLinks++
		return ""
	}
	return rel.Target
}

// ──── 图片 ────

// buildImages 一次扫完全文，把每张图按宿主段落归类。
//
// 与 run 的先后用**字节偏移**比，不比「第几枚元素」：元素序号跟着嵌套层级变，
// 而偏移就是文件里那条不变的线。
func (o *objectsReader) buildImages(paraAt map[int64]int) {
	for _, e := range o.d.elems {
		if e.Local != "blip" && e.Local != "imagedata" {
			continue
		}
		n := o.d.index[e.Start]
		if n == nil || n.End != e.End {
			continue
		}
		// mc:Fallback 里那份是同一张图的兼容副本：两张都画就成了「Word 里一张、预览里两张」。
		if n.Ancestor("Fallback") != nil {
			continue
		}
		pn := n.Ancestor("p")
		if pn == nil {
			continue // 页眉页脚里的图住在另一个 part，正文这棵树里没有它的段落锚点
		}
		pi, ok := paraAt[pn.Start]
		if !ok {
			continue
		}
		o.byPara[pi] = append(o.byPara[pi], rawImage{img: o.oneImage(n, e), at: e.Start})
	}
}

// oneImage 一张图的读数。Part 为空就是「取不到字节」，四种原因分别计数。
func (o *objectsReader) oneImage(n *wml.Node, e ooxml.Element) spi.ImageLayout {
	im := spi.ImageLayout{Name: o.imageName(n)}
	a := wml.AttrsOf(o.d.raw, e)
	rid := a.Get("embed") // a:blip 的 r:embed
	if rid == "" {
		rid = a.Get("id") // VML 的 v:imagedata 用 r:id
	}
	if host := upTo(n, "inline", "anchor"); host != nil {
		// wp:extent 是这一图的**版面框**（Word 排版就吃这一对数），单位 EMU。
		if ext := host.Child("extent"); ext != nil {
			ea := wml.AttrsOf(o.d.raw, ext.Element)
			if v, ok := ea.NumOK("cx"); ok {
				im.WidthPt = spi.PtFromEmu(int64(v))
			}
			if v, ok := ea.NumOK("cy"); ok {
				im.HeightPt = spi.PtFromEmu(int64(v))
			}
		}
	}
	if rid == "" {
		o.imgNoRef++
		return im
	}
	target := o.rels.TargetOf(rid).Target
	if target == "" {
		o.imgNoRef++
		return im
	}
	// 包外的图不取字节、也不写进 Part：那等于让预览页去访问文档作者给的地址，
	// 一台机器上的「谁在看这份文档」就随那次请求出去了。这一条与 href 名单同一条边界。
	if ooxml.IsAbsoluteURL(target) {
		o.imgExternal++
		return im
	}
	part := ooxml.RelPart(ooxml.PartDir(o.d.part), target)
	if !o.d.a.Has(part) {
		o.imgNoPart++
		return im
	}
	im.Part = part
	return im
}

// imageName 取 wp:docPr 的 w:name（Word 里那枚「图片 3」，或作者写的替代文字）。
// 从这枚 blip 往上走到它自己的宿主再往下找，而不是全文搜第一枚 docPr：
// 名字必须属于这张图，否则画不进时点名的就是别处的图。
func (o *objectsReader) imageName(n *wml.Node) string {
	host := upTo(n, "inline", "anchor")
	if host == nil {
		return ""
	}
	if dp := host.Child("docPr"); dp != nil {
		return wml.AttrsOf(o.d.raw, dp.Element).Get("name")
	}
	return ""
}

// imagesFor 某段里的图，插在第几个 run 之前。runs 就是该段 measureParas 用到的那份。
func (o *objectsReader) imagesFor(pi int, runs []ooxml.TextRun) []spi.ImageLayout {
	list := o.byPara[pi]
	if len(list) == 0 {
		return nil
	}
	out := make([]spi.ImageLayout, 0, len(list))
	for _, ri := range list {
		before := len(runs)
		for m, tr := range runs {
			if ri.at < tr.Start {
				before = m
				break
			}
		}
		im := ri.img
		im.BeforeRun = before
		out = append(out, im)
	}
	return out
}

// ──── 表格 ────

// maxTableCols / maxTableRows 与 wordcraft 读侧同两个上界，超出部分不进读数：
// 出处 crates/doc/src/table.rs:59-60（MAX_ROWS 32767、MAX_COLS 63）与
// crates/docx/src/read/story.rs:1391-1393（grid 列 take(MAX_COLS)）。
// 不裁的话一份坏文件就能把一次同步渲染撑爆，而 63 列以外 Word 本来也不认。
const (
	maxTableCols = 63
	maxTableRows = 32767
)

// tables 全文每张表的结构，按文档顺序（嵌套表排在宿主表之后，出口据此递归）。
func (o *objectsReader) tables(paraAt map[int64]int) []spi.TableLayout {
	// 每格自己的段落序列：一次遍历全文段落，按「最近的 w:tc 祖先」归类。
	// 用最近而不是任意祖先，嵌套表才分得开——外层格的范围按 min..max 天然把内层那段包住。
	cellParas := map[int64][]int{}
	ownByTbl := map[int64][]int{}
	for _, p := range o.d.paras {
		n := o.d.index[p.Start]
		if n == nil || n.End != p.End {
			continue
		}
		tc := n.Ancestor("tc")
		if tc == nil {
			continue
		}
		pi := paraAt[p.Start]
		cellParas[tc.Start] = append(cellParas[tc.Start], pi)
		if tbl := n.Ancestor("tbl"); tbl != nil {
			ownByTbl[tbl.Start] = append(ownByTbl[tbl.Start], pi)
		}
	}

	var res []spi.TableLayout
	for _, e := range ooxml.Filter(o.d.elems, "tbl") {
		tbl := o.d.index[e.Start]
		if tbl == nil || tbl.End != e.End {
			continue
		}
		own := ownByTbl[e.Start]
		if len(own) == 0 {
			continue // 这层一个自己的段落都没有（内容全在嵌套表里）：没有可画的首尾
		}
		from, to := own[0], own[len(own)-1]
		rows, ok := o.tableRows(tbl, cellParas, tableBordersOf(o.d.raw, tbl))
		if !ok || !tiles(rows, from, to) {
			o.skippedTbl++
			continue
		}
		res = append(res, spi.TableLayout{
			From: from, To: to, Rows: rows, ColWidthsPt: gridCols(o.d.raw, tbl),
		})
	}
	return res
}

// tableRows 逐行逐格建结构；第二个返回值＝每格都取到了自己的段落（枚举完整）。
func (o *objectsReader) tableRows(tbl *wml.Node, cellParas map[int64][]int, tb tblBorders) ([]spi.TableRow, bool) {
	var rows []spi.TableRow
	trs := childrenOf(tbl, "tr")
	if len(trs) > maxTableRows {
		trs = trs[:maxTableRows]
	}
	for _, tr := range trs {
		row := spi.TableRow{Header: rowHeader(o.d.raw, tr)}
		for _, tc := range childrenOf(tr, "tc") {
			idx := cellParas[tc.Start]
			if len(idx) == 0 {
				return nil, false
			}
			c := spi.TableCell{From: idx[0], To: idx[len(idx)-1], ColSpan: 1, RowSpan: 1}
			var cb cellBorders
			if tcPr := tc.Child("tcPr"); tcPr != nil {
				c.WidthPt = cellWidthPt(o.d.raw, tcPr)
				if a, ok := wml.ChildAttrs(o.d.raw, tcPr, "gridSpan"); ok {
					if v, ok2 := a.IntOK("val"); ok2 && v >= 1 {
						c.ColSpan = min(v, maxTableCols)
					}
				}
				c.Merge = vmergeOf(o.d.raw, tcPr)
				cb = cellBordersOf(o.d.raw, tcPr)
				c.Shade = wml.ShadeFill(o.d.raw, tcPr)
			}
			// 格边缺位时由表格的两条内线顶上，补完之后的缺席才是「文件真没写这条线」。
			c.BorderTop, c.BorderBottom = borderOr(cb.top, tb.h), borderOr(cb.bottom, tb.h)
			c.BorderLeft, c.BorderRight = borderOr(cb.left, tb.v), borderOr(cb.right, tb.v)
			row.Cells = append(row.Cells, c)
		}
		rows = append(rows, row)
	}
	applyRowSpans(rows)
	return rows, true
}

// cellWidthPt 一枚 w:tcW 的磅值。
// 只认 dxa（和不写 type，wordcraft 同一条：read/props.rs:524 的 None|Some("dxa") 并成一支）；
// pct 是「占版心百分之几」，那要拿页面宽度现算，属性级读数不为这一条造机制，留 0。
func cellWidthPt(raw []byte, tcPr *wml.Node) float64 {
	a, ok := wml.ChildAttrs(raw, tcPr, "tcW")
	if !ok {
		return 0
	}
	t := a.Get("type")
	if t == "pct" || t == "auto" {
		return 0
	}
	v, ok := a.NumOK("w")
	if !ok || v <= 0 {
		return 0
	}
	return spi.PtFromTwips(int64(v))
}

// vmergeOf 读一枚 w:vMerge。
//
// 这里**不能**用 onOffOf：那条规则是「没写 w:val 就是开」，而 w:vMerge 正相反——
// 不带 val 就是「接续上一格」。出处 wordcraft crates/docx/src/read/props.rs:537
// （`if k.attr("w:val") == Some("restart") { Restart } else { Continue }`）。
// 按开关读会把 Word 里的合并格画成一列各自独立的空格。
func vmergeOf(raw []byte, tcPr *wml.Node) string {
	c := tcPr.Child("vMerge")
	if c == nil {
		return ""
	}
	if wml.AttrsOf(raw, c.Element).Get("val") == "restart" {
		return "restart"
	}
	return "continue"
}

// applyRowSpans 按列轨把 restart/continue 配对成 RowSpan。
//
// 列轨位置要累计 gridSpan：跨两列的格之后那格起点是 +2 而不是 +1。按「第几枚格」配对的话，
// 合并一旦带跨列就接错格——而接错了照样画得出来，只是行数不对。
func applyRowSpans(rows []spi.TableRow) {
	open := map[int]int{} // 列轨起点 → 那枚 restart 格所在行号
	for r := range rows {
		x := 0
		for ci := range rows[r].Cells {
			c := &rows[r].Cells[ci]
			switch c.Merge {
			case "continue":
				if pr, ok := open[x]; ok {
					rows[pr].Cells[colAt(rows, pr, x)].RowSpan++
				}
			case "restart":
				open[x] = r
			default:
				delete(open, x) // 普通格终结这一列轨上的那一段合并
			}
			x += c.ColSpan
		}
	}
}

// colAt 某行里列轨起点为 x 的那枚格的下标。
func colAt(rows []spi.TableRow, r, x int) int {
	c := 0
	for i := range rows[r].Cells {
		if c == x {
			return i
		}
		c += rows[r].Cells[i].ColSpan
	}
	return 0
}

// tiles 判各行各格是否**无缝**覆盖 from..to。
//
// 这条闸必须有：行若被 w:sdt 内容控件包着，直接子元素里就数不到它，于是表里少几格。
// 少掉的那几段仍落在这张表的 from..to 里，会被一起吞掉——症状是「表格里的字在预览里不见了」，
// 而文字消失比「这张表退回普通段落」难查得多。覆盖不上就整张退回，一条警告说明。
func tiles(rows []spi.TableRow, from, to int) bool {
	want := from
	for _, row := range rows {
		if len(row.Cells) == 0 {
			return false
		}
		for _, c := range row.Cells {
			if c.From != want {
				return false
			}
			want = c.To + 1
		}
	}
	return want == to+1
}

// gridCols w:tblGrid 的列轨宽度（磅）。单位 dxa（1/20 磅），负数按 0 收——
// 同 wordcraft read/story.rs:1389-1393 那条 clamp(0.0, …)。
func gridCols(raw []byte, tbl *wml.Node) []float64 {
	g := tbl.Child("tblGrid")
	if g == nil {
		return nil
	}
	var out []float64
	for _, c := range childrenOf(g, "gridCol") {
		if len(out) >= maxTableCols {
			break
		}
		v := wml.AttrsOf(raw, c.Element).Num("w")
		if v < 0 {
			v = 0
		}
		out = append(out, spi.PtFromTwips(int64(v)))
	}
	return out
}

// rowHeader 「标题行」那枚标记：w:trPr/w:tblHeader，没写 val 按「开」读（开关族那条规则）。
func rowHeader(raw []byte, tr *wml.Node) bool {
	trPr := tr.Child("trPr")
	if trPr == nil {
		return false
	}
	a, ok := wml.ChildAttrs(raw, trPr, "tblHeader")
	return ok && derefB(wml.OnOffOf(a))
}

// ──── 边框 ────

// cellBorders 一枚 w:tcBorders 里的四条边。
type cellBorders struct{ top, bottom, left, right spi.Border }

// tblBorders 表格级两条内线：横向补上下边，纵向补左右边。
type tblBorders struct{ h, v spi.Border }

// borderOr 这条边没写（Val 为空＝文件没写它）时用补的那条。
// 出处 wordcraft crates/doc/src/styles.rs:60 的注释——between/inside_v 说的就是
// 「格与格之间那两条线」，Word 画单元格时正是拿它们补位。
//
// 写成函数而不是 spi.Border 的方法：spi 是契约层，「怎么补位」属于读侧的判断，
// 而 Go 本来也不许在非本地类型上挂方法——这条编译错误正好把分层说清楚了。
func borderOr(b, fb spi.Border) spi.Border {
	if b.Val != "" {
		return b
	}
	return fb
}

func cellBordersOf(raw []byte, tcPr *wml.Node) cellBorders {
	var cb cellBorders
	e := tcPr.Child("tcBorders")
	if e == nil {
		return cb
	}
	for _, k := range e.Children {
		b := wml.BorderOf(wml.AttrsOf(raw, k.Element))
		switch k.Local {
		case "top":
			cb.top = b
		case "bottom":
			cb.bottom = b
		case "left", "start":
			cb.left = b
		case "right", "end":
			cb.right = b
		}
	}
	return cb
}

// tableBordersOf 读 w:tblPr/w:tblBorders 里补位要用的那两条内线。
// 表格四边不进读数：给整张表套线属于 CSS 那一层，收进来就是没人读的字段。
func tableBordersOf(raw []byte, tbl *wml.Node) tblBorders {
	var tb tblBorders
	pr := tbl.Child("tblPr")
	e := pr.Child("tblBorders")
	if e == nil {
		return tb
	}
	for _, k := range e.Children {
		b := wml.BorderOf(wml.AttrsOf(raw, k.Element))
		switch k.Local {
		case "between", "insideH":
			tb.h = b
		case "insideV":
			tb.v = b
		}
	}
	// 两条内线通常成对写出；只写了一条时按那条补两边——Word 里那正是四边一体的框。
	if tb.h.Val == "" {
		tb.h = tb.v
	}
	if tb.v.Val == "" {
		tb.v = tb.h
	}
	return tb
}

// ──── 聚合警告 ────

// warn 把计数摊成几条说明。逐条报会把几百段的文档刷成几百行，
// 而「少了三条链接」与「每条链接都少了」是两个结论，条数就是那把尺。
func (o *objectsReader) warn(out *spi.Layout) {
	if o.anchorLinks > 0 {
		out.Warn("%d 处链接只写了段内书签（w:anchor），预览里画成普通文字：那是跳到本文另一处的内部锚，"+
			"这一层没有书签宿主可指，画成蓝色下划线反而像一条点了不动的死链。", o.anchorLinks)
	}
	if o.deadLinks > 0 {
		out.Warn("%d 处链接的关系查不到目标，或不是包外（TargetMode 不为 External），只留文字。", o.deadLinks)
	}
	if o.schemeLinks > 0 {
		out.Warn("%d 处包外目标因协议不在允许名单（http/https/mailto/ftp/ftps/tel）既没画成链接也没取字节："+
			"预览页与应用同源，文档作者写的协议不能变成脚本入口或本机路径。", o.schemeLinks)
	}
	if o.imgNoRef > 0 || o.imgNoPart > 0 || o.imgExternal > 0 {
		out.Warn("%d 张图画不出字节（无媒体引用 %d、包内没有那个 part %d、目标在包外 %d）；预览里按名字留占位。",
			o.imgNoRef+o.imgNoPart+o.imgExternal, o.imgNoRef, o.imgNoPart, o.imgExternal)
	}
	if o.skippedTbl > 0 {
		out.Warn("%d 张表无法逐格枚举完整（多是行被 w:sdt 内容控件包着），退回按普通段落画："+
			"文字一段不少，但看不出那是表格。", o.skippedTbl)
	}
}

// ──── 树上找元素的几种走法（本族专用，都只走已有那棵树）────

// upTo 从 n 往上找第一枚命中名单里任一 local 名的祖先（与 ancestor 同一条「不含自身」）。
func upTo(n *wml.Node, names ...string) *wml.Node {
	for c := n.Parent; c != nil; c = c.Parent {
		for _, want := range names {
			if c.Local == want {
				return c
			}
		}
	}
	return nil
}

// childrenOf 某节点全部叫这个名字的直接子节点，按文档顺序。
//
// 只认直接子节点是刻意的：行、格、列轨都必须属于**这一层**那张表。
// 往深处找的话，嵌套表的第一行会被外层表数进去，同一格就画了两遍。
func childrenOf(n *wml.Node, local string) []*wml.Node {
	var out []*wml.Node
	for _, c := range n.Children {
		if c.Local == local {
			out = append(out, c)
		}
	}
	return out
}
