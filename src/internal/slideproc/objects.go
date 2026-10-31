// 三类内容的读法：文字形状、图片、图框（表格与画不出的那几族）。
//
// 三者的共同形状是「版面框 + 衣服 + 内容」，所以共用 emit 那一处名额与锚点发放。
// 图片与表格都可能有**关系**（r:embed / r:link），目标一律按 docproc 那条 rels 折成 part 名：
// 一张图在 .pptx 与 .docx 里是同一种东西，路径折法只许有一份。
package slideproc

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
)

// 单图与总量的字节闸：与 wordproc/impl/docx_html.go 那两条**同值**，
// 由 html_test.go 的数值围栏钉住（那边是包私有常量，这一族拿不到，只能各写一份并钉值）。
const (
	maxPicBytesOne   = 1 << 20
	maxPicBytesTotal = 3 << 20
)

// uriOf 一枚 a:graphicData 装的是什么。uri 是全限定名，只认结尾那一段。
func uriOf(gd *ooxml.Node) string {
	u := strings.ToLower(strings.TrimSpace(gd.Attr("uri")))
	if i := strings.LastIndexByte(u, '/'); i >= 0 {
		return u[i+1:]
	}
	return u
}

// textShape 一枚 p:sp 或 p:cxnSp。
func (r *reader) textShape(n *ooxml.Node, stack []coord, ownSlide bool) {
	spPr := n.FirstChild("spPr")
	sel, isPh := phSelOf(n)
	// 装饰形状（来自版式与母版）永远不是占位符——splitTree 就是把占位符挑出去那几枚才留下的，
	// 所以这里不必按 ownSlide 分叉，isPh 自己就把两拨分开了。
	phPath := r.d.phChain(r.lay, sel, isPh)
	f, ok := r.geomOf(spPr.FirstChild("xfrm"), phPath, stack, isPh)
	if !ok {
		r.d.noGeom++
		return
	}
	kind, radius := geomShape(spPr, f.w, f.h, r.d)
	if n.Local == "cxnSp" && kind == "rect" {
		kind = "line" // 连接线的几何名可能是 rect（老文件），而它的画法只有一条线
	}
	if kind == "line" {
		radius = ""
	}
	fill, line, lineW := r.clothes(spPr, n.FirstChild("style"), phPath, r.pal, f.w, f.h)
	tb := n.FirstChild("txBody")
	var paras []paraRes
	var box txBox
	if tb != nil {
		paras, box = r.textOf(tb, r.part, phPath, isPh, textKindOf(sel, isPh), r.pal,
			themeFont(n.FirstChild("style"), phPath, r.pal))
	}
	sh := shape{
		name: shapeName(n), kind: contentKind(kind, paras), ph: sel.typ, offSlide: offCanvas(f, r.d),
		frm: f, fill: fill, line: line, lineW: lineW, radius: radius,
		paras: paras, tx: box,
	}
	if !isPh {
		sh.ph = ""
	}
	r.emit(sh, ownSlide)
}

// contentKind 有文字就叫 text（HTML 侧要按文本框排内边距与锚定），否则按轮廓型。
func contentKind(geom string, paras []paraRes) string {
	if len(paras) > 0 {
		return "text"
	}
	if geom == "line" {
		return "line"
	}
	return "geom"
}

// textKindOf 这枚形状吃母版 txStyles 的哪一节：占位符按 type，普通形状按 otherStyle。
func textKindOf(sel phSel, isPh bool) string {
	if !isPh {
		return "other"
	}
	if isTitleType(sel.typ) {
		return "title"
	}
	return "body"
}

// shapeName 形状在 PowerPoint 界面里的那个名字（选窗格与 Alt 文本用同一个）。
func shapeName(n *ooxml.Node) string {
	for _, nvName := range []string{"nvSpPr", "nvPicPr", "nvCxnSpPr", "nvGraphicFramePr", "nvGrpSpPr"} {
		if nv := n.FirstChild(nvName); nv != nil {
			if c := nv.FirstChild("cNvPr"); c != nil {
				return c.Attr("name")
			}
		}
	}
	return ""
}

// offCanvas 整枚是否在画布外（PowerPoint 里放映看不见，但形状确实存在）。
// 页面上仍按文件的位置画、由画布的 overflow 裁掉：静默丢掉才是替文件改了内容。
func offCanvas(f frame, d *deck) bool {
	return f.x+f.w <= 0 || f.y+f.h <= 0 || f.x >= d.wPt || f.y >= d.hPt
}

// picture 一枚 p:pic：版面框 + 那条 r:embed 关系折成的媒体 part。
func (r *reader) picture(n *ooxml.Node, stack []coord, ownSlide bool) {
	spPr := n.FirstChild("spPr")
	sel, isPh := phSelOf(n)
	phPath := r.d.phChain(r.lay, sel, isPh)
	f, ok := r.geomOf(spPr.FirstChild("xfrm"), phPath, stack, isPh)
	if !ok {
		r.d.noGeom++
		return
	}
	p := &picRes{name: shapeName(n)}
	blip := n.FirstChild("blipFill").FirstChild("blip")
	rid := blip.Attr("embed") // r:embed 的 local 名是 embed（前缀在 ParseTree 里已剥掉）
	if rid == "" {
		// r:link 也是一枚关系号：链接的图十之八九在包外，但「在包外」要由那条关系的
		// TargetMode/绝对地址来定，不能在这里替它先记一笔账——先记了，走到底又是包外那一档时
		// 同一张图就被点名的两本账各算了一次，页面上的「外链 N 张」比真数大一倍。
		rid = strings.TrimSpace(blip.Attr("link"))
	}
	if rid == "" {
		p.why = "没有媒体引用"
		r.d.picNoRef++
	} else if p.data == nil {
		target := r.d.rels(r.part).TargetOf(rid).Target
		if target == "" {
			p.why = "关系查不到目标"
			r.d.picNoRef++
		} else if strings.EqualFold(r.d.rels(r.part).TargetOf(rid).Mode, "External") || ooxml.IsAbsoluteURL(target) {
			// 与 docx 那一族同一条边界：包外地址既不取字节，也不让预览页去访问它。
			p.why = "目标在包外"
			r.d.picExternal++
		} else {
			part := ooxml.RelPart(ooxml.PartDir(r.part), target)
			raw, has := r.d.a.Data(part)
			switch {
			case !has:
				p.why = "包里没有那个 part"
				r.d.picNoPart++
			case ooxml.MediaMIME(part) == "":
				p.why = "类型不内联"
				r.d.picType++
			case len(raw) > maxPicBytesOne || r.d.bytes+len(raw) > maxPicBytesTotal:
				p.why = "超过字节闸"
				r.d.picTooBig++
			default:
				p.data = raw
				p.mime = ooxml.MediaMIME(part)
				r.d.bytes += len(raw)
			}
		}
	}
	// 裁切：srcRect 的四条边是「源图被切掉的千分比×100」。
	sr := n.FirstChild("blipFill").FirstChild("srcRect")
	p.cropL, p.cropT, p.cropR, p.cropB = ints0(sr.Attr("l"), 0), ints0(sr.Attr("t"), 0),
		ints0(sr.Attr("r"), 0), ints0(sr.Attr("b"), 0)

	fill, line, lineW := r.clothes(spPr, n.FirstChild("style"), phPath, r.pal, f.w, f.h)
	sh := shape{
		name: p.name, kind: "pic", offSlide: offCanvas(f, r.d), frm: f,
		fill: fill, line: line, lineW: lineW, pic: p,
	}
	r.emit(sh, ownSlide)
}

// graphicFrame 一枚 p:graphicFrame：表格真画，其余五族按占位框点名。
func (r *reader) graphicFrame(n *ooxml.Node, stack []coord, ownSlide bool) {
	sel, isPh := phSelOf(n)
	phPath := r.d.phChain(r.lay, sel, isPh)
	f, ok := r.geomOf(n.FirstChild("xfrm"), phPath, stack, isPh)
	if !ok {
		r.d.noGeom++
		return
	}
	gd := n.FirstChild("graphic").FirstChild("graphicData")
	switch uriOf(gd) {
	case "table":
		r.tableShape(gd, f, phPath, isPh, n, ownSlide)
	case "chart":
		r.d.charts++
		r.hole("图表", f, ownSlide)
	case "diagram":
		r.d.diagrams++
		r.hole("SmartArt 图形", f, ownSlide)
	case "media", "video":
		r.d.media++
		r.hole("音频/视频", f, ownSlide)
	case "ole":
		// 认的是 uri 的**尾巴**（uriOf），所以这一支写的是 "ole" 而不是元素名 oleObj：
		// 真文件的写法是 uri="…/presentationml/2006/ole" 里面装 <p:oleObj>。
		// 照元素名写分支的后果不是报错，是这一族掉进 default ⇒ 占位框说「图框（ole）」、
		// 页面上那条「嵌入对象没画」的账永远是 0。
		r.d.ole++
		r.hole("嵌入对象", f, ownSlide)
	case "math":
		r.d.math++
		r.hole("公式", f, ownSlide)
	default:
		// 认不出的图框类型不编一个名字给它：占位框上写文件里那串 uri 的尾巴。
		r.hole("图框（"+uriOf(gd)+"）", f, ownSlide)
	}
}

// hole 画不出的那一族：按文件的版面框留一个虚线占位，里面点名是什么。
func (r *reader) hole(label string, f frame, ownSlide bool) {
	r.emit(shape{
		name: label, kind: "hole", label: label, offSlide: offCanvas(f, r.d), frm: f,
	}, ownSlide)
}

// tableShape 一张 DrawingML 表格。
//
// 列宽吃 a:gridCol 的**比例**而不是绝对磅值：文件里那几列加起来可以比版面框宽（PowerPoint
// 会按比例塞进框里），照抄磅值就会画出一张比框宽的表。
func (r *reader) tableShape(gd *ooxml.Node, f frame, phPath []placeholder, isPh bool, n *ooxml.Node, ownSlide bool) {
	tbl := gd.FirstChild("tbl")
	if tbl == nil {
		r.d.noGeom++
		return
	}
	grid := tbl.FirstChild("tblGrid").All("gridCol")
	var total int64
	var wpts []float64
	for _, g := range grid {
		v, _ := ints(g.Attr("w"))
		if v < 0 {
			v = 0
		}
		total += v
		wpts = append(wpts, float64(v))
	}
	cols := make([]float64, len(wpts))
	if total > 0 {
		for i, w := range wpts {
			cols[i] = w / float64(total)
		}
	} else if len(wpts) > 0 {
		for i := range cols {
			cols[i] = 1 / float64(len(cols))
		}
	}
	var rows []tableRow
	for _, tr := range tbl.All("tr") {
		h, _ := ints(tr.Attr("h"))
		row := tableRow{h: emuToPt(h)}
		for _, tc := range tr.All("tc") {
			c := tableCell{}
			c.paras, c.tx = r.cellText(tc.FirstChild("txBody"), phPath, isPh)
			// 跨列/跨行与「延续上一格/上一行」写在 **a:tc 自己**的属性上（CT_TableCell 的属性），
			// 不在 a:tcPr 里。本机那份稿子 slide19.xml 的 11 处 gridSpan="2" 与 11 处 hMerge="1"
			// 全挂在 <a:tc> 上，而紧挨着它的那枚 <a:tcPr/> 是空的。从 tcPr 取这一族的后果不是报错，
			// 是合并整族静默失效：跨两列的格画成一列宽，被起点格接管的那几格又各画一遍空格。
			c.rowSpan = max(1, ints0(tc.Attr("rowSpan"), 1))
			c.colSpan = max(1, ints0(tc.Attr("gridSpan"), 1))
			c.hMerge = flipOf(tc.Attr("hMerge"))
			c.vMerge = flipOf(tc.Attr("vMerge"))
			if tcPr := tc.FirstChild("tcPr"); tcPr != nil {
				// 锚定与内边距才是 a:tcPr 的属性（CT_TableCellProperties）。格里的 a:bodyPr 在表格里
				// 恒是空的（那份稿子 64 枚格全是 <a:bodyPr/>），所以「这格的字居中还是顶着」只有
				// 这一个出处；漏掉它时整张表全沉到顶上，而浏览器 td 的缺省 vertical-align 又是 middle，
				// 于是「文件写 ctr、页面画 top」这一条会被 td 的缺省盖成「看着还行」。
				if a := tcPr.Attr("anchor"); a != "" {
					c.tx.anchor = a
				}
				// 四边内距同一律：写过才覆盖，没写的那一边沿用 bodyPr 那一链（规范缺省 91440/45720 EMU）。
				if v, ok := ints(tcPr.Attr("marL")); ok {
					c.tx.lIns = emuToPt(v)
				}
				if v, ok := ints(tcPr.Attr("marR")); ok {
					c.tx.rIns = emuToPt(v)
				}
				if v, ok := ints(tcPr.Attr("marT")); ok {
					c.tx.tIns = emuToPt(v)
				}
				if v, ok := ints(tcPr.Attr("marB")); ok {
					c.tx.bIns = emuToPt(v)
				}
				if fl := fillOf(tcPr); fl != nil {
					c.bg = r.pal.fillCSS(fl, &r.d.tally)
				}
			}
			row.cells = append(row.cells, c)
		}
		rows = append(rows, row)
	}
	if tbl.FirstChild("tblPr").FirstChild("tableStyleId") != nil {
		// 只点名、不套用：那一套表样式住在 ppt/tableStyles.xml 的清单里（还要顺 theme 的 tblStyleLst），
		// 这一层不读它。数出来是为了页面上说得出「这张表为什么没有斑马纹与表头底色」。
		r.d.tableStyle++
	}
	sh := shape{
		name: shapeName(n), kind: "table", offSlide: offCanvas(f, r.d), frm: f,
		tbl: &tableRes{cols: cols, rows: rows},
	}
	r.emit(sh, ownSlide)
}

// cellText 一格的文字。表里的段落**不领锚点**（docproc 的排除判据里就有 a:tbl 那一条），
// 所以这里传进去的段落 anchor 一律为空——预览上不会出现改得到的锚点，也不会与那边错位。
//
// fontRef 传空串是有意的：表里的字体由 a:tblPr/a:tableStyleId 指向的表样式决定，
// 而那一族样式这一层不读（见 tableShape 里对 style 只记账不应用）。
// 拿外框的 p:style 去填会画出一套「看着像主题字体」的 faces，而文件说的其实是另一套。
func (r *reader) cellText(tb *ooxml.Node, phPath []placeholder, isPh bool) ([]paraRes, cellTx) {
	paras, box := r.textOf(tb, r.part, phPath, isPh, "other", r.pal, "")
	return paras, cellTx{anchor: box.anchor, nowrap: box.nowrap,
		lIns: box.lIns, tIns: box.tIns, rIns: box.rIns, bIns: box.bIns}
}
