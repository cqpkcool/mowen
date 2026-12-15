package pptxview

import (
	"fmt"
	"math"
	"path"
	"sort"
	"strings"
	"unicode/utf8"
)

// renderShape 一枚形状。版面框读不到时**一枚像素都不画**，只在提示条里点名——
// 画在原点会凭空多出一枚叠在左上角的形状，那比少一枚难查得多。
func (r *Reader) renderShape(out *strings.Builder, part string, host *xnode, layoutXfrm map[string]*xnode) {
	name := shapeName(host)
	xf, inherited := r.shapeXfrm(host, layoutXfrm)
	if xf == nil {
		r.warn("形状「" + name + "」在本张与版式继承链上都没写版面框，预览里不画它")
		return
	}
	off, ext := child(xf, "off"), child(xf, "ext")
	if off == nil || ext == nil {
		r.warn("形状「" + name + "」的版面框缺 a:off/a:ext，预览里不画它")
		return
	}
	x, y := emu2px(num(off, "x")), emu2px(num(off, "y"))
	w, h := emu2px(num(ext, "cx")), emu2px(num(ext, "cy"))
	isLine := host.name == "cxnSp"
	if w < 0 || h < 0 || (!isLine && (w <= 0 || h <= 0)) || (isLine && w == 0 && h == 0) {
		r.warn("形状「" + name + "」的宽或高为 0，预览里不画它")
		return
	}
	boxW, boxH := w, h
	if isLine {
		boxW, boxH = math.Max(boxW, 1), math.Max(boxH, 1)
	}
	rot := rot2deg(num(xf, "rot"))
	if inherited {
		r.warn("形状「" + name + "」的版面框是从版式占位符继承来的")
	}

	var style strings.Builder
	fmt.Fprintf(&style, "left:%.1fpx;top:%.1fpx;width:%.1fpx;height:%.1fpx", x, y, boxW, boxH)
	cls := "pv-shape pv-shape-" + host.name
	if isPlaceholder(host) {
		cls += " pv-ph"
	}

	spPr := child(host, "spPr")
	if spPr != nil {
		if fill := solidColor(spPr, r.theme); fill != "" {
			style.WriteString(";background:" + esc(fill))
		}
		// 连接线的 a:ln 是线本身，不是框的描边：给它加 border 会多画一个矩形。
		if ln := child(spPr, "ln"); ln != nil && !isLine {
			if lw := emu2px(num(ln, "w")); lw > 0 {
				col := solidColor(ln, r.theme)
				if col == "" {
					col = "#777"
				}
				style.WriteString(fmt.Sprintf(";border:%.1fpx solid %s", lw, esc(col)))
			}
		}
		if geom := child(spPr, "prstGeom"); geom != nil {
			switch attr(geom, "prst") {
			case "ellipse":
				style.WriteString(";border-radius:50%")
			case "roundRect":
				style.WriteString(";border-radius:12%")
			}
		}
	}
	// 线（p:cxnSp）把 rot 吃进端点里，不在外层再套一次 CSS rotate；其余形状统一转一次。
	if isLine {
		col, lw := strokeOf(spPr, r.theme)
		r.writeConnector(out, cls, style.String(), w, h, boxW, boxH, rot, col, lw)
		return
	}
	if rot != 0 {
		fmt.Fprintf(&style, ";transform:rotate(%.2fdeg)", rot)
	}
	out.WriteString(`<div class="` + cls + `" style="` + esc(style.String()) + `">`)
	switch host.name {
	case "pic":
		r.writePicture(out, part, host, name)
	case "graphicFrame":
		r.writeFrame(out, part, host, name)
	case "sp":
		r.writeTextBox(out, host)
	}
	out.WriteString(`</div>`)
}

func shapeName(host *xnode) string {
	nv := child(host, "nvSpPr")
	if nv == nil {
		nv = child(host, "nvPicPr")
	}
	if nv == nil {
		nv = child(host, "nvGraphicFramePr")
	}
	if nv == nil {
		nv = child(host, "nvCxnSpPr")
	}
	if c := descendant(nv, "cNvPr"); c != nil {
		if n := attr(c, "name"); n != "" {
			return n
		}
	}
	return host.name
}

func isPlaceholder(host *xnode) bool {
	if host.name != "sp" {
		return false
	}
	return descendant(child(host, "nvSpPr"), "ph") != nil
}

// shapeXfrm 找版面框：graphicFrame 的 <p:xfrm> 与外壳同级，sp/pic/cxnSp 的在 <p:spPr> 里。
// 本张没写、且这枚是占位符时，按 type/idx 去版式那张表补。
func (r *Reader) shapeXfrm(host *xnode, layoutXfrm map[string]*xnode) (*xnode, bool) {
	var xf *xnode
	if host.name == "graphicFrame" {
		xf = child(host, "xfrm")
	} else if spPr := child(host, "spPr"); spPr != nil {
		xf = child(spPr, "xfrm")
	}
	if xf != nil {
		return xf, false
	}
	if host.name != "sp" {
		return nil, false
	}
	ph := descendant(child(host, "nvSpPr"), "ph")
	if ph == nil {
		return nil, false
	}
	key := strings.ToLower(attr(ph, "type"))
	if key == "" {
		key = "body"
	}
	key += "/" + attr(ph, "idx")
	return layoutXfrm[key], true
}

func strokeOf(spPr *xnode, theme map[string]string) (string, float64) {
	if spPr == nil {
		return "#777", 1
	}
	ln := child(spPr, "ln")
	if ln == nil {
		return "#777", 1
	}
	col := solidColor(ln, theme)
	if col == "" {
		col = "#777"
	}
	w := emu2px(num(ln, "w"))
	if w <= 0 {
		w = 1
	}
	return col, w
}

// writeConnector 一根线：端点按 rot 绕框心转一遍后写进 SVG，外层不再 rotate（转一遍不转两遍）。
// 直/横线允许 cx 或 cy 为 0；盒子和 SVG 仍留 1px，靠 overflow:visible 把整根线画出来。
func (r *Reader) writeConnector(out *strings.Builder, cls, style string, w, h, boxW, boxH, rot float64, col string, width float64) {
	rad := rot * math.Pi / 180
	cos, sin := math.Cos(rad), math.Sin(rad)
	cx, cy := w/2, h/2
	rotPt := func(px, py float64) (float64, float64) {
		dx, dy := px-cx, py-cy
		return cx + dx*cos - dy*sin, cy + dx*sin + dy*cos
	}
	x1, y1 := rotPt(0, 0)
	x2, y2 := rotPt(w, h)
	out.WriteString(`<div class="` + cls + ` pv-line" style="` + esc(style) + `">`)
	fmt.Fprintf(out, `<svg width="%.1f" height="%.1f" viewBox="0 0 %.1f %.1f" aria-hidden="true">`, boxW, boxH, boxW, boxH)
	fmt.Fprintf(out, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="%.1f"/>`,
		x1, y1, x2, y2, esc(col), width)
	out.WriteString(`</svg></div>`)
}

// writePicture 按 slideN.xml.rels 里的 rId 取包内图字节，内联成 data URI。
func (r *Reader) writePicture(out *strings.Builder, part string, host *xnode, name string) {
	rid := ""
	if blip := descendant(host, "blip"); blip != nil {
		rid = attr(blip, "r:embed")
		if rid == "" {
			rid = attr(blip, "embed")
		}
	}
	if rid == "" {
		if vml := descendant(host, "imagedata"); vml != nil {
			rid = attr(vml, "id")
		}
	}
	uri := r.pkg.imageURI(part, rid)
	if uri == "" {
		r.warn("图片「" + name + "」的引用或包内字节读不到（rId=" + rid + "），预览里画一枚占位框")
		out.WriteString(`<div class="pv-hole">图片（读不到）</div>`)
		return
	}
	out.WriteString(`<img class="pv-img" alt="" src="` + uri + `">`)
}

// writeFrame 图框那一族：a:tbl 画表，diagram 按 PowerPoint 缓存的 drawingN.xml 画 SmartArt，
// 其余（图表/OLE）画一枚占位框并点名。
func (r *Reader) writeFrame(out *strings.Builder, slidePart string, host *xnode, name string) {
	gd := descendant(host, "graphicData")
	uri := attr(gd, "uri")
	if strings.HasSuffix(strings.ToLower(uri), "/table") {
		if tbl := descendant(gd, "tbl"); tbl != nil {
			r.writeTable(out, tbl)
			return
		}
	}
	isDiagram := strings.HasSuffix(strings.ToLower(uri), "/diagram")
	if isDiagram && r.writeDiagram(out, slidePart, gd, name) {
		return
	}
	kind := uri
	if i := strings.LastIndex(uri, "/"); i >= 0 {
		kind = uri[i+1:]
	}
	if kind == "" {
		kind = "对象"
	}
	if isDiagram {
		r.warn("图框「" + name + "」是 diagram，但缓存绘制部件读不到或解析失败，预览只画占位框")
	} else {
		r.warn("图框「" + name + "」是 " + kind + "，预览只画占位框（这一族不还原）")
	}
	out.WriteString(`<div class="pv-hole">` + esc(kind) + `（预览不还原）</div>`)
}

// writeDiagram 把一份 SmartArt 的缓存绘制部件摊成绝对定位的形状，返回是否真的画出了内容。
// 坐标按 dsp:spTree 的 chOff/chExt 折成百分比，外层 graphicFrame 的尺寸变了也不另算一遍。
func (r *Reader) writeDiagram(out *strings.Builder, slidePart string, gd *xnode, name string) bool {
	part := r.diagramDrawingPart(slidePart, gd)
	if part == "" || len(r.parts[part]) == 0 {
		return false
	}
	root, err := parseXML(string(r.parts[part]))
	if err != nil || root == nil {
		return false
	}
	tree := descendant(root, "spTree")
	xf := child(descendant(root, "grpSpPr"), "xfrm")
	if tree == nil || xf == nil {
		return false
	}
	ext, chOff, chExt := child(xf, "ext"), child(xf, "chOff"), child(xf, "chExt")
	spanX, spanY := num(chExt, "cx"), num(chExt, "cy")
	if spanX <= 0 {
		spanX = num(ext, "cx")
	}
	if spanY <= 0 {
		spanY = num(ext, "cy")
	}
	if spanX <= 0 || spanY <= 0 {
		return false
	}
	originX, originY := num(chOff, "x"), num(chOff, "y")

	var inner strings.Builder
	wordsBefore, missingImages, drawn := r.words, 0, 0
	var walk func(*xnode)
	walk = func(n *xnode) {
		for _, k := range n.kids {
			switch k.name {
			case "sp", "pic", "cxnSp":
				if r.writeDiagramShape(&inner, part, k, originX, originY, spanX, spanY, &missingImages) {
					drawn++
				}
			case "grpSp":
				walk(k)
			}
		}
	}
	walk(tree)
	if drawn == 0 {
		r.words = wordsBefore
		return false
	}
	out.WriteString(`<div class="pv-diagram">` + inner.String() + `</div>`)
	if missingImages > 0 {
		r.warn(fmt.Sprintf("图框「%s」的 SmartArt 缓存图有 %d 枚图片部件读不到，预览只画形状与文字", name, missingImages))
	}
	return true
}

// diagramDrawingPart 先认 dgm:relIds 上的绘图关系，再按 dataN.xml ↔ drawingN.xml 的编号配对，
// 免得一张幻灯片有多枚 SmartArt 时从 map 里随手挑错一份缓存。
func (r *Reader) diagramDrawingPart(slidePart string, gd *xnode) string {
	relIds := descendant(gd, "relIds")
	for _, key := range []string{"r:dg", "dg"} {
		if rid := attr(relIds, key); rid != "" {
			if part := r.pkg.target(slidePart, rid); part != "" {
				return part
			}
		}
	}
	dataRID := attr(relIds, "r:dm")
	if dataRID == "" {
		dataRID = attr(relIds, "dm")
	}
	dataPart := r.pkg.target(slidePart, dataRID)
	var candidates []string
	for rid, e := range r.pkg.table(slidePart) {
		if !strings.HasSuffix(strings.ToLower(e.typ), "/diagramdrawing") {
			continue
		}
		if part := r.pkg.target(slidePart, rid); part != "" {
			candidates = append(candidates, part)
		}
	}
	sort.Strings(candidates)
	if len(candidates) == 1 {
		return candidates[0]
	}
	key := diagramPartKey(dataPart)
	for _, part := range candidates {
		if key != "" && diagramPartKey(part) == key {
			return part
		}
	}
	return ""
}

// diagramPartKey 取 dataN/drawingN 的编号，用于同一张幻灯片多枚 SmartArt 的缓存配对。
func diagramPartKey(part string) string {
	base := strings.TrimSuffix(path.Base(part), path.Ext(part))
	lower := strings.ToLower(base)
	for _, prefix := range []string{"data", "drawing"} {
		if strings.HasPrefix(lower, prefix) {
			return base[len(prefix):]
		}
	}
	return base
}

// writeDiagramShape 画缓存里的一枚形状：版面框、配色、几何、图片与文字都从 dsp:sp 自己读。
func (r *Reader) writeDiagramShape(out *strings.Builder, drawingPart string, shape *xnode,
	originX, originY, spanX, spanY float64, missingImages *int) bool {
	if cnv := descendant(shape, "cNvPr"); cnv != nil && truth(attr(cnv, "hidden")) {
		return false
	}
	spPr := child(shape, "spPr")
	xf := child(spPr, "xfrm")
	off, ext := child(xf, "off"), child(xf, "ext")
	if off == nil || ext == nil {
		return false
	}
	x, y := (num(off, "x")-originX)/spanX*100, (num(off, "y")-originY)/spanY*100
	w, h := num(ext, "cx")/spanX*100, num(ext, "cy")/spanY*100
	if w <= 0 || h <= 0 {
		return false
	}
	styles := []string{fmt.Sprintf("left:%.3f%%;top:%.3f%%;width:%.3f%%;height:%.3f%%", x, y, w, h)}
	styleNode := child(shape, "style")
	var fill, line string
	// OOXML 的次序：spPr 自己声明了任何一种填充（solidFill/blipFill/gradFill/pattFill/grpFill/noFill），
	// dsp:style 的 fillRef 就不再生效。SmartArt 的图标那一族全靠这条——否则一枚不透明的淡色底
	// 会盖在整条列表的文字头上（真件「服务介绍.pptx」第 6/7 页实测）。
	ownFill := diagramHasOwnFill(spPr)
	if child(spPr, "noFill") == nil && !ownFill {
		fill = refColor(styleNode, "fillRef", r.theme)
	} else {
		fill = solidColor(spPr, r.theme)
	}
	if fill != "" {
		styles = append(styles, "background:"+fill)
	}
	ln := child(spPr, "ln")
	if ln == nil || child(ln, "noFill") == nil {
		line = solidColor(ln, r.theme)
		if line == "" {
			line = refColor(styleNode, "lnRef", r.theme)
		}
		if line != "" {
			styles = append(styles, "border:1px solid "+line)
		}
	}
	if textColor := refColor(styleNode, "fontRef", r.theme); textColor != "" {
		styles = append(styles, "color:"+textColor)
	}
	if geom := child(spPr, "prstGeom"); geom != nil {
		switch strings.ToLower(attr(geom, "prst")) {
		case "ellipse", "gear9", "circularArrow":
			styles = append(styles, "border-radius:50%")
		case "roundRect":
			styles = append(styles, "border-radius:12%")
		}
	}
	if clip := diagramClipPath(spPr); clip != "" {
		styles = append(styles, clip)
	}
	if rot := rot2deg(num(xf, "rot")); rot != 0 {
		styles = append(styles, fmt.Sprintf("transform:rotate(%.2fdeg)", rot), "transform-origin:center center")
	}
	// 先攒内容再决定画不画：缓存里那种「只挂着一枚读不到的图标」的形状本身一件可画的都没有，
	// 而空 div 压在文字上方会把命中测试让给自己——这种形状整枚不画，只在 missingImages 里记数。
	var inner strings.Builder
	pictureUnreadable := false
	if blip := descendant(spPr, "blip"); blip != nil {
		rid := attr(blip, "r:embed")
		if rid == "" {
			rid = attr(blip, "embed")
		}
		if uri := r.pkg.imageURI(drawingPart, rid); uri == "" {
			*missingImages = *missingImages + 1
			pictureUnreadable = true
		} else {
			inner.WriteString(`<img class="pv-diagram-img" alt="" src="` + esc(uri) + `">`)
		}
	}
	if body := child(shape, "txBody"); body != nil && diagramHasText(body) {
		r.writeDiagramText(&inner, body)
	}
	// 整枚内容只是一张读不到的图标时连描边都不画：那圈线会横切底下的文字（真件第 6/7 页实测）。
	if pictureUnreadable && inner.Len() == 0 {
		return false
	}
	if fill == "" && line == "" && inner.Len() == 0 {
		return false
	}
	out.WriteString(`<div class="pv-diagram-shape" style="` + esc(strings.Join(styles, ";")) + `">` + inner.String() + `</div>`)
	return true
}

// diagramHasText 判 txBody 里有没有真的字：缓存常给节点挂一枚空文字框，画出来是空段落。
func diagramHasText(body *xnode) bool {
	var find func(*xnode) bool
	find = func(n *xnode) bool {
		if n == nil {
			return false
		}
		if n.name == "t" && strings.TrimSpace(n.text) != "" {
			return true
		}
		for _, k := range n.kids {
			if find(k) {
				return true
			}
		}
		return false
	}
	return find(body)
}

// diagramHasOwnFill 判 spPr 自己有没有声明填充（任何一种，含 noFill 与图片填充）。
// 声明过，dsp:style 的 fillRef 就让位——这是 SmartArt 图标不遮住底层文字的那条规则。
func diagramHasOwnFill(spPr *xnode) bool {
	for _, name := range []string{"solidFill", "blipFill", "gradFill", "pattFill", "grpFill", "noFill"} {
		if child(spPr, name) != nil {
			return true
		}
	}
	return false
}

// refColor 从 dsp:style 的 fillRef/lnRef/fontRef 里取那枚颜色，主题色修整沿用 colorFromTag。
func refColor(style *xnode, name string, theme map[string]string) string {
	ref := child(style, name)
	if ref == nil {
		return ""
	}
	for _, c := range ref.kids {
		if v := colorFromTag(c, theme); v != "" {
			return v
		}
	}
	return ""
}

// diagramClipPath 把 a:custGeom 的第一条直线路径折成 CSS polygon；曲线路径留给后续扩展。
func diagramClipPath(spPr *xnode) string {
	p := descendant(spPr, "path")
	if p == nil {
		return ""
	}
	w, h := num(p, "w"), num(p, "h")
	if w <= 0 || h <= 0 {
		return ""
	}
	var pts []string
	var collect func(*xnode)
	collect = func(n *xnode) {
		if n == nil {
			return
		}
		if n.name == "pt" {
			pts = append(pts, fmt.Sprintf("%.3f%% %.3f%%", num(n, "x")/w*100, num(n, "y")/h*100))
		}
		for _, k := range n.kids {
			collect(k)
		}
	}
	collect(p)
	if len(pts) < 3 {
		return ""
	}
	return "clip-path:polygon(" + strings.Join(pts, ",") + ")"
}

// writeDiagramText 画缓存形状里的文字：段落样式补 lvlNpPr 的对齐，run 仍走共用的 writeParaRuns。
func (r *Reader) writeDiagramText(out *strings.Builder, body *xnode) {
	out.WriteString(`<div class="pv-text`)
	if strings.ToLower(attr(child(body, "bodyPr"), "anchor")) == "ctr" {
		out.WriteString(` pv-vcenter`)
	}
	// 缓存把节点的缩进写成 a:t 里的前导空格（真件第 6/7 页每行三枚），HTML 默认会把它们吃掉。
	out.WriteString(`" style="white-space:pre-wrap"`)
	for _, p := range children(body, "p") {
		out.WriteString(`<p class="pv-para"`)
		if css := diagramParaCSS(p, body); css != "" {
			out.WriteString(` style="` + esc(css) + `"`)
		}
		out.WriteString(`>`)
		r.writeParaRuns(out, p)
		out.WriteString(`</p>`)
	}
	out.WriteString(`</div>`)
}

// diagramParaCSS 补出 dsp:txBody 里写在 lstStyle 的对齐；run 自带的字号/颜色仍由 runCSS 覆盖。
func diagramParaCSS(p, body *xnode) string {
	var css []string
	if base := paraCSS(p); base != "" {
		css = append(css, base)
	}
	pr := child(p, "pPr")
	if attr(pr, "algn") == "" {
		lvl := int(num(pr, "lvl")) + 1
		if lvl < 1 || lvl > 9 {
			lvl = 1
		}
		if lp := child(child(body, "lstStyle"), fmt.Sprintf("lvl%dpPr", lvl)); lp != nil {
			if align := alignCSS(attr(lp, "algn")); align != "" {
				css = append(css, align)
			}
		}
	}
	return strings.Join(css, ";")
}

// alignCSS 把 DrawingML 的 algn 翻成 CSS；未写的方向由浏览器默认左对齐承担。
func alignCSS(algn string) string {
	switch strings.ToLower(algn) {
	case "ctr":
		return "text-align:center"
	case "r":
		return "text-align:right"
	case "just":
		return "text-align:justify"
	}
	return ""
}

// writeTable 一张 a:tbl：行/格照文件里的次序画，格内文字从 a:t 取。
func (r *Reader) writeTable(out *strings.Builder, tbl *xnode) {
	out.WriteString(`<table class="pv-tbl"><tbody>`)
	for _, tr := range children(tbl, "tr") {
		out.WriteString(`<tr>`)
		for _, tc := range children(tr, "tc") {
			out.WriteString(`<td class="pv-td">`)
			body := child(tc, "txBody")
			var txt strings.Builder
			r.walkText(&txt, body)
			if txt.Len() == 0 {
				out.WriteString(`&nbsp;`)
			} else {
				out.WriteString(txt.String())
			}
			out.WriteString(`</td>`)
		}
		out.WriteString(`</tr>`)
	}
	out.WriteString(`</tbody></table>`)
}

// writeTextBox 一枚 p:sp 的文字：a:p 一段一段画，段落与 run 的版式都收成 inline style。
func (r *Reader) writeTextBox(out *strings.Builder, host *xnode) {
	body := child(host, "txBody")
	if body == nil {
		return
	}
	if isPlaceholder(host) && descendant(body, "t") == nil {
		out.WriteString(placeholderHint(host))
		return
	}
	anchor := strings.ToLower(attr(child(body, "bodyPr"), "anchor"))
	out.WriteString(`<div class="pv-text`)
	if anchor == "ctr" {
		out.WriteString(` pv-vcenter`)
	}
	out.WriteString(`">`)
	for _, p := range children(body, "p") {
		out.WriteString(`<p class="pv-para"`)
		if css := paraCSS(p); css != "" {
			out.WriteString(` style="` + esc(css) + `"`)
		}
		out.WriteString(`>`)
		r.writeParaRuns(out, p)
		out.WriteString(`</p>`)
	}
	out.WriteString(`</div>`)
}

func placeholderHint(host *xnode) string {
	typ := strings.ToLower(attr(descendant(child(host, "nvSpPr"), "ph"), "type"))
	hint := "幻灯片文本"
	if typ == "title" || typ == "ctrtitle" {
		hint = "幻灯片标题"
	}
	return `<div class="pv-text pv-vcenter pv-hint"><p class="pv-para">` + esc(hint) + `</p></div>`
}

func paraCSS(p *xnode) string {
	pr := child(p, "pPr")
	if pr == nil {
		return ""
	}
	var s []string
	switch strings.ToLower(attr(pr, "algn")) {
	case "ctr":
		s = append(s, "text-align:center")
	case "r":
		s = append(s, "text-align:right")
	case "just":
		s = append(s, "text-align:justify")
	}
	if pct := descendant(pr, "spcPct"); pct != nil {
		if v := num(pct, "val") / 100000; v > 0 {
			s = append(s, fmt.Sprintf("line-height:%.3f", v))
		}
	}
	if pts := descendant(pr, "spcPts"); pts != nil {
		if v := pt2px(num(pts, "val")); v > 0 {
			s = append(s, fmt.Sprintf("margin-top:%.1fpx", v))
		}
	}
	return strings.Join(s, ";")
}

// writeParaRuns 一段里的 r / br / fld，一律下钻到 a:t。
func (r *Reader) writeParaRuns(out *strings.Builder, p *xnode) {
	for _, k := range p.kids {
		switch k.name {
		case "r", "fld":
			pr := child(k, "rPr")
			css := runCSS(pr, r.theme)
			var body strings.Builder
			r.walkText(&body, k)
			if body.Len() == 0 {
				continue
			}
			if css != "" {
				out.WriteString(`<span style="` + esc(css) + `">`)
			}
			out.WriteString(body.String())
			if css != "" {
				out.WriteString(`</span>`)
			}
		case "br":
			out.WriteString(`<br>`)
		}
	}
}

// walkText 收集一枚节点（含它自己）下所有 a:t 的正文并数字数。
func (r *Reader) walkText(out *strings.Builder, n *xnode) {
	if n == nil {
		return
	}
	if n.name == "t" && n.text != "" {
		r.words += utf8.RuneCountInString(n.text)
		out.WriteString(esc(n.text))
	}
	for _, k := range n.kids {
		r.walkText(out, k)
	}
}

func runCSS(pr *xnode, theme map[string]string) string {
	if pr == nil {
		return ""
	}
	var s []string
	if sz := num(pr, "sz"); sz > 0 {
		s = append(s, fmt.Sprintf("font-size:%.1fpx", pt2px(sz)))
	}
	if truth(attr(pr, "b")) {
		s = append(s, "font-weight:700")
	}
	if truth(attr(pr, "i")) {
		s = append(s, "font-style:italic")
	}
	if truth(attr(pr, "u")) {
		s = append(s, "text-decoration:underline")
	}
	if c := solidColor(pr, theme); c != "" {
		s = append(s, "color:"+c)
	}
	for _, tag := range []string{"latin", "ea", "cs"} {
		if f := child(pr, tag); f != nil {
			if v := strings.TrimSpace(attr(f, "typeface")); v != "" {
				s = append(s, "font-family:"+v)
				break
			}
		}
	}
	return strings.Join(s, ";")
}
