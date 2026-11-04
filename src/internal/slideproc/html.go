// 出口：把一张幻灯片的读数画成带内联样式的 HTML。
//
// 与 docx / xlsx 那一族同一条理由用内联而不是 class：这段要插进预览页那棵既有 DOM，
// 而那里的样式表属于整个应用；为这几枚元素再往全局 CSS 加一族选择子，
// 就把「改预览」变成了「改全站样式」。CSS 分片只负责 chrome（画布外的滚动区、
// 占位框的虚线、那一条绝对定位的轴），文件里读出来的数一律住在这段字节里。
// 张的名单不在 CSS 里另开一族：它复用版式那一格左边的大纲栏（23-doc-nav.css 的 .fm-outline-item）。
//
// 绝对定位是这一族的形状本身决定的：幻灯片的每一枚形状在文件里写的就是
// 「离画布左上角多少 EMU」，把它折成流式布局就要替 PowerPoint 猜版面，
// 而猜出来的那一版和放映对不上时，没人说得清是文件的问题还是我们的。
package slideproc

import (
	"encoding/base64"
	"fmt"
	"html"
	"math"
	"strings"
)

// slideHTML 画一张幻灯片，同时把它的概况与撞闸的说法记进 out。
func slideHTML(m *slideModel, d *deck, out *Viewed) string {
	brief := SlideBrief{No: m.no, Part: m.part, Hidden: m.hidden, Shapes: m.drawn, Title: m.title,
		Named: m.title != ""}
	if m.truncAt > 0 {
		brief.Truncated = true
		brief.TruncAt = m.truncAt
		out.Warn("第 %d 张的形状超过一张画全的闸（%d 枚）：自第 %d 枚起没画，画布上没有它们。"+
			"要看全部就把这一张上的形状分到别的张。", m.no, d.maxShapes, m.truncAt)
	}
	out.Slides = append(out.Slides, brief)

	var b strings.Builder
	st := style{}
	st.force("width", ptCSS(d.wPt))
	st.force("height", ptCSS(d.hPt))
	if m.bg != "" {
		st.add("background", m.bg)
	}
	cls := "ws-slide"
	if m.hidden {
		cls += " ws-slide-hidden"
	}
	fmt.Fprintf(&b, `<div class="%s" data-slide="%d" style="%s">`, cls, m.no, st.String())
	for _, sh := range m.shapes {
		b.WriteString(shapeHTML(sh, d))
	}
	b.WriteString(`</div>`)
	return b.String()
}

// shapeHTML 一枚形状。
func shapeHTML(sh shape, d *deck) string {
	st := style{}
	st.force("left", ptCSS(sh.frm.x))
	st.force("top", ptCSS(sh.frm.y))
	// 版面框的宽高是文件里写的数，必须落笔：abs 定位的元素没尺寸就塌成 0，
	// 症状是「形状全成了一个点」——而没有下面那条 duplicatePropNames 的判据时，
	// 这一处很容易被当成「表格自己会补」而漏掉（表格那一支原本就写了一遍）。
	st.force("width", ptCSS(sh.frm.w))
	st.force("height", ptCSS(sh.frm.h))
	st.add("background", sh.fill)
	if sh.line != "" && sh.kind != "line" && sh.kind != "hole" {
		// ptCSS 自己带单位，这里不能再补一枚：写成 +"pt solid" 出来是「1ptpt」，
		// 整条 border 声明被浏览器当场作废——症状不是「线细了一点」而是「描边整个没了」。
		st.force("border", ptCSS(sh.lineW)+" solid "+sh.line)
	}
	if sh.radius != "" {
		st.add("border-radius", sh.radius)
	}

	// rot 与翻转是**版面框**的属性，五种出口都成立，所以这一条必须落在按 kind 分派之前：
	// pic 与 table 各自收走这枚 style 再往外拼，写在那句 switch 之后就等于只给矩形一族发了旋转。
	transform := rotateCSS(sh.frm)
	if transform != "" {
		st.force("transform", transform)
	}

	switch sh.kind {
	case "hole":
		return holeHTML(sh)
	case "pic":
		return picHTML(sh, st)
	case "table":
		return tableHTML(sh, st)
	case "line":
		return lineHTML(sh, d)
	}

	// ── 文字那一层 ──
	if len(sh.paras) > 0 {
		st.force("display", "flex")
		st.force("flex-direction", "column")
		st.force("justify-content", anchorCSS(sh.tx.anchor))
		st.force("padding", fmt.Sprintf("%s %s %s %s",
			ptCSS(sh.tx.tIns), ptCSS(sh.tx.rIns), ptCSS(sh.tx.bIns), ptCSS(sh.tx.lIns)))
		if sh.tx.nowrap {
			st.force("white-space", "nowrap")
		}
		st.force("overflow", "hidden")
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<div class="ws-sh ws-sh-%s"%s%s style="%s">`,
		sh.kind, shapeAttr(sh), nameAttr(sh), st.String())
	if len(sh.paras) > 0 {
		b.WriteString(parasHTML(sh.paras, sh.tx))
	}
	b.WriteString(`</div>`)
	return b.String()
}

// shapeAttr 本张形状的序号。版式与母版带来的装饰不领号（emit 只给本张的发号），
// 所以它们这里什么都不写：写一枚 data-shape="0" 会让前端以为画布上有个第 0 枚本张形状，
// 而「这一张只有装饰」和「撞闸后一枚没画」在那边就读不出来了。
func shapeAttr(sh shape) string {
	if sh.no == 0 {
		return ""
	}
	return fmt.Sprintf(` data-shape="%d"`, sh.no)
}

// nameAttr 形状号与名字给前端做「点了这枚形状说得出是什么」用。名字来自文件（cNvPr@name），
// 没读到就不写这一条，而不是写一枚「形状 3」——那是我们替文件编的名字。
func nameAttr(sh shape) string {
	var s strings.Builder
	if sh.ph != "" {
		fmt.Fprintf(&s, ` data-ph="%s"`, html.EscapeString(sh.ph))
	}
	if sh.name != "" {
		fmt.Fprintf(&s, ` data-name="%s"`, html.EscapeString(sh.name))
	}
	return s.String()
}

// anchorCSS 竖排锚定：DrawingML 的 t/ctr/b 三档 → flex 的 justify-content。
func anchorCSS(a string) string {
	switch a {
	case "ctr":
		return "center"
	case "b":
		return "flex-end"
	default:
		return "flex-start"
	}
}

// valignCSS 同一份三档枚举的另一套 CSS 词汇：表格的格子不是 flex 容器，
// 那里对应的是 td 的 vertical-align。两个名字分开着是因为它们谁也不许去管对方那一种元素。
func valignCSS(a string) string {
	switch a {
	case "ctr":
		return "middle"
	case "b":
		return "bottom"
	default:
		return "top"
	}
}

// rotateCSS 旋转与翻转。翻转只有镜像可依据：a:flipH 说的是「这枚形状自己左右翻」，
// 而文件里没有翻后的内容，画成 scaleX(-1) 正是 PowerPoint 干的事。
func rotateCSS(f frame) string {
	var parts []string
	if a := f.rot; a != 0 {
		parts = append(parts, "rotate("+degCSS(a)+")")
	}
	if f.flipH {
		parts = append(parts, "scaleX(-1)")
	}
	if f.flipV {
		parts = append(parts, "scaleY(-1)")
	}
	return strings.Join(parts, " ")
}

// holeHTML 画不出的那一族：按文件的版面框留一个虚线占位框，里面点名。
// 位置与尺寸照文件——用户要的是「这里有一张图表，多大、在哪」，那两样我们真读得到。
func holeHTML(sh shape) string {
	// transform 由占位框自己拼：它不经 shapeHTML 那枚 style，而 rot 是版面框的属性——
	// 框斜着的话「这里有一张图表，多大、在哪」那句话才指得准。
	extra := ""
	if tf := rotateCSS(sh.frm); tf != "" {
		extra = ";transform:" + tf
	}
	return fmt.Sprintf(
		`<div class="ws-hole"%s style="left:%s;top:%s;width:%s;height:%s%s"><span>%s</span></div>`,
		shapeAttr(sh), ptCSS(sh.frm.x), ptCSS(sh.frm.y), ptCSS(sh.frm.w), ptCSS(sh.frm.h), extra,
		html.EscapeString(sh.label))
}

// lineHTML 一条线：文件的版面框是它的**外接框**，线本身走对角，然后整根按 a:xfrm@rot 转过去。
//
// 为什么要现算长度与角度而不是摆一个矩形：把 w×h 的框画成两条边就凭空多出一笔，
// 而 hypot/atan2 算出来的那一根正是 PowerPoint 画的那一根（它同样是按端点画的）。
// 端点那一式照搬参考实现（roe-desktop/crates/slint-shell/src/geom.rs:141 line_endpoints）：
// 先按 flipH/flipV 取那一对角、再绕**自身中心**转 rot。次序不是风格问题——参考 :140 那句注释
// 写明「先翻转后旋转（与后端渲染一致）」，换序后起点与角度各差出去一大截（数字在判据那条注释里）。
func lineHTML(sh shape, d *deck) string {
	// 未旋转时线就是外接框的那一对角线（flipH/flipV 决定哪一对），旋转绕框自己的中心。
	// 于是端点＝中心 + R(rot)·(符号 · 半框对角)：先乘翻转符号、再乘旋转矩阵，与参考同序。
	f := sh.frm
	cx, cy := f.x+f.w/2, f.y+f.h/2
	sx, sy := 1.0, 1.0
	if f.flipH {
		sx = -1
	}
	if f.flipV {
		sy = -1
	}
	th := f.rot * mathPI / 180
	cos, sin := math.Cos(th), math.Sin(th)
	ax, ay := -f.w/2*sx, -f.h/2*sy
	bx, by := f.w/2*sx, f.h/2*sy
	x0 := cx + ax*cos - ay*sin
	y0 := cy + ax*sin + ay*cos
	x1 := cx + bx*cos - by*sin
	y1 := cy + bx*sin + by*cos
	length := math.Hypot(x1-x0, y1-y0)
	ang := math.Atan2(y1-y0, x1-x0) * 180 / mathPI
	w := sh.lineW
	if w == 0 {
		w = 1
	}
	st := style{}
	st.force("left", ptCSS(x0))
	st.force("top", trimNum(y0-w/2)+"pt")
	st.force("width", ptCSS(length))
	st.force("height", ptCSS(w))
	if sh.line != "" {
		st.force("background", sh.line)
	} else {
		st.force("background", "currentColor") // 描边没解出来时至少留一条看得见的线
	}
	st.force("transform", fmt.Sprintf("rotate(%s)", trimNum(ang)+"deg"))
	st.force("transform-origin", "0 50%")
	return fmt.Sprintf(`<div class="ws-sh ws-sh-line"%s%s style="%s"></div>`,
		shapeAttr(sh), nameAttr(sh), st.String())
}

// picHTML 一张图：内联 data URI，或画不出来时按名字留占位。
//
// 内联而不是给一条媒体路径，是这台产品的边界：本机所有文档端点都不鉴权，
// 多开一条按 part 名取字节的 HTTP 路就等于把「谁的包里有这张图」变成公开接口。
// 于是字节只能住在这段 HTML 里，也就必须带字节闸（见 objects.go 那两条常量）。
func picHTML(sh shape, st style) string {
	p := sh.pic
	// overflow 在拼 style 串**之前**落下：st 是按值递进来的，写在那条 Fprintf 之后
	// 就等于没写——症状是裁切后的图溢出版面框，把旁边的形状盖住。
	st.force("overflow", "hidden")
	var b strings.Builder
	fmt.Fprintf(&b, `<div class="ws-sh ws-sh-pic"%s%s style="%s`,
		shapeAttr(sh), nameAttr(sh), st.String())
	if p != nil && p.data != nil {
		// 裁切用「放大 + 位移」表达：源图被切掉 l%/t%/r%/b%，剩下的那一块铺满这枚版面框。
		// 这正是 CSS 里没有 object-view-box 时唯一不改像素的写法——而它需要**四个**数：
		// 放大倍数（剩下的占比 fx/fy）与位移起点（切掉的那一截 ox/oy）。少发后两个的话，
		// 位移那条 CSS 只能取缺省 0，于是「切掉左边 30%」画成「切掉右边 30%」——
		// 图还在、框也对，只有内容是错的那一块，比整张图没画出来更难被发现。
		fw := 1 - float64(p.cropL+p.cropR)/100000
		fh := 1 - float64(p.cropT+p.cropB)/100000
		if fw > 0 && fw < 1 {
			fmt.Fprintf(&b, ";--ws-fx:%s", trimNum(fw))
			// 起点为 0 时不落笔：CSS 那一条写的是 var(--ws-ox, 0)，缺省就是同一个数，
			// 写出来等于给每张只切右边的图多带一段「0」。
			if p.cropL > 0 {
				fmt.Fprintf(&b, ";--ws-ox:%s", trimNum(float64(p.cropL)/100000))
			}
		}
		if fh > 0 && fh < 1 {
			fmt.Fprintf(&b, ";--ws-fy:%s", trimNum(fh))
			if p.cropT > 0 {
				fmt.Fprintf(&b, ";--ws-oy:%s", trimNum(float64(p.cropT)/100000))
			}
		}
		b.WriteString(`">`)
		fmt.Fprintf(&b, `<img src="data:%s;base64,%s" alt="">`, html.EscapeString(p.mime),
			base64.StdEncoding.EncodeToString(p.data))
		b.WriteString(`</div>`)
		return b.String()
	}
	b.WriteString(`">`)
	label := "图片"
	if p != nil && p.name != "" {
		label = p.name + "（" + p.why + "）"
	} else if p != nil {
		label = "图片（" + p.why + "）"
	}
	fmt.Fprintf(&b, `<span class="ws-pic-hole">%s</span>`, html.EscapeString(label))
	b.WriteString(`</div>`)
	return b.String()
}

// tableHTML 一张 DrawingML 表格。宽高已在 shapeHTML 落笔，这里只补表格自己那两条。
func tableHTML(sh shape, st style) string {
	t := sh.tbl
	st.force("table-layout", "fixed")
	var b strings.Builder
	fmt.Fprintf(&b, `<table class="ws-tbl"%s%s style="%s">`, shapeAttr(sh), nameAttr(sh), st.String())
	if len(t.cols) > 0 {
		b.WriteString(`<colgroup>`)
		for _, c := range t.cols {
			fmt.Fprintf(&b, `<col style="width:%s">`, trimNum(c*100)+"%")
		}
		b.WriteString(`</colgroup>`)
	}
	for _, row := range t.rows {
		fmt.Fprintf(&b, `<tr style="height:%s">`, ptCSS(row.h))
		for _, cell := range row.cells {
			if cell.hMerge || cell.vMerge {
				continue // 被起点格接管的那几格：画出来就是同一格画两遍
			}
			cs := style{}
			cs.add("background", cell.bg)
			// 竖排锚定必须显式落笔：链上没人写 anchor 时读数是 t，而浏览器 td 的缺省是 middle，
			// 少写这一条就是把「文件说顶着」画成居中，且症状被缺省盖着看不出来。
			cs.force("vertical-align", valignCSS(cell.tx.anchor))
			if len(cell.paras) > 0 {
				cs.force("padding", fmt.Sprintf("%s %s %s %s",
					ptCSS(cell.tx.tIns), ptCSS(cell.tx.rIns), ptCSS(cell.tx.bIns), ptCSS(cell.tx.lIns)))
			}
			attrs := ""
			if cell.colSpan > 1 {
				attrs += fmt.Sprintf(` colspan="%d"`, cell.colSpan)
			}
			if cell.rowSpan > 1 {
				attrs += fmt.Sprintf(` rowspan="%d"`, cell.rowSpan)
			}
			fmt.Fprintf(&b, `<td%s style="%s">%s</td>`, attrs, cs.String(), parasHTML(cell.paras, cell.tx.box()))
		}
		b.WriteString(`</tr>`)
	}
	b.WriteString(`</table>`)
	return b.String()
}

// box 把一格的内边距/折行装成 txBox 复用段落那一条画法（缩放与锚定的算法只有一份）。
func (c cellTx) box() txBox {
	return txBox{anchor: c.anchor, nowrap: c.nowrap, lIns: c.lIns, tIns: c.tIns, rIns: c.rIns, bIns: c.bIns}
}

// parasHTML 段落序列。scale 已在读数阶段乘进字号，这里不再动字号。
func parasHTML(paras []paraRes, box txBox) string {
	var b strings.Builder
	for _, p := range paras {
		st := style{}
		// 段落自己也要带字号：这一段里可能有没写 sz 的 run，项目符号那一枚更是永远不写。
		// 不给 <p> 定字号，它们就吃到预览页自己的缺省字号——40 磅标题旁边的圆点会长成 14 磅。
		if p.defSize > 0 {
			st.add("font-size", ptCSS(p.defSize*boxFontScale(box)))
		}
		st.add("text-align", p.align)
		if p.lnPct > 0 {
			if p.lnPctPts {
				st.add("line-height", ptCSS(p.lnPct))
			} else {
				st.add("line-height", trimNum(p.lnPct)+"%")
			}
		}
		if p.spcBef != 0 {
			st.add("margin-top", spacingCSS(p.spcBef, p.spcBefPts))
		}
		if p.spcAft != 0 {
			st.add("margin-bottom", spacingCSS(p.spcAft, p.spcAftPts))
		}
		if p.marL != 0 {
			st.add("padding-left", ptCSS(p.marL))
		}
		if p.indent != 0 {
			// 悬挂缩进：PowerPoint 的 marL 是「整段左边界」，indent 是「首行相对它凸出多少」，
			// 负值就是项目符号那一列。CSS 的 text-indent 正是同一条语义。
			st.add("text-indent", ptCSS(p.indent))
		}
		anchor := ""
		if p.anchor != "" {
			anchor = ` data-anchor="` + html.EscapeString(p.anchor) + `"`
		}
		fmt.Fprintf(&b, `<p class="ws-p"%s style="%s">`, anchor, st.String())
		if p.bullet != "" {
			bu := style{}
			bu.add("color", p.buColor)
			fmt.Fprintf(&b, `<span class="ws-bu" style="%s">%s</span>`, bu.String(),
				html.EscapeString(p.bullet))
		}
		for _, r := range p.runs {
			if r.br {
				b.WriteString(`<br>`)
				continue
			}
			rs := style{}
			if r.size > 0 {
				rs.add("font-size", ptCSS(r.size*boxFontScale(box)))
			}
			if r.bold {
				rs.force("font-weight", "700")
			}
			if r.ital {
				rs.force("font-style", "italic")
			}
			var deco []string
			if r.under {
				deco = append(deco, "underline")
			}
			if r.strike {
				deco = append(deco, "line-through")
			}
			if len(deco) > 0 {
				rs.force("text-decoration", strings.Join(deco, " "))
			}
			rs.add("color", r.color)
			rs.add("font-family", quoteFamily(r.family))
			fmt.Fprintf(&b, `<span style="%s">%s</span>`, rs.String(), html.EscapeString(nonEmptySpace(r.text)))
		}
		if len(p.runs) == 0 {
			b.WriteString(`<br>`) // 空段也要占一行：PowerPoint 里它就是一条空行，吞掉会让整框上移
		}
		b.WriteString(`</p>`)
	}
	return b.String()
}

// spacingCSS 段前/段后距落 CSS。绝对磅值直接写 pt；百分比那一档换成 **em**，不能写 %：
// CSS 里 margin 的百分比（上下两条也一样）按 containing block 的**宽度**算，
// 于是「段前 20%」在 700 磅宽的文本框里会变成 140 磅的空隙——而文件里那一个数说的是这一行文字的两成。
// em 按这一段自己的字号算，正是那一条语义。
func spacingCSS(v float64, pts bool) string {
	if pts {
		return ptCSS(v)
	}
	return trimNum(v/100.0) + "em"
}

// boxFontScale 文件里写好的 autofit 比例：PowerPoint 已经折过的那一版就是它落进
// normAutofit@fontScale 的那个数，照它乘，而不是再猜一版。
// 回 1＝链上没人写过 normAutofit。
func boxFontScale(box txBox) float64 {
	if box.scale > 0 && box.scale < 1 {
		return box.scale
	}
	return 1
}

// quoteFamily 字体名落 CSS。含空格或连字符的家族（"Microsoft YaHei" 这类）必须加引号，
// 否则浏览器只认第一个词，静默回退到默认字体。
//
// 用**单引号**而不是双引号：这一串是塞进 style="……" 那个属性里的，
// 双引号会当场把属性截断——后面的每条声明都读不成样式，那一枚形状的位置与颜色一起丢。
func quoteFamily(f string) string {
	if f == "" {
		return ""
	}
	if strings.ContainsAny(f, " -") && !strings.HasPrefix(f, `"`) && !strings.HasPrefix(f, "'") {
		return "'" + f + "'"
	}
	return f
}

// nonEmptySpace 全空格的文本节点在 HTML 里会被折叠成看不见：
// 文件里那一段确实写着空格，画面上就得占那点宽度。
func nonEmptySpace(s string) string {
	if s == "" {
		return s
	}
	if strings.Trim(s, " \t") == "" {
		return strings.ReplaceAll(s, " ", " ")
	}
	return s
}
