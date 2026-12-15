package docxview

import (
	"fmt"
	"strings"
)

// Reader 一次读取的全部上下文。
type Reader struct {
	parts     map[string][]byte
	images    *imageBank
	styles    map[string]*xnode // styleId → w:style
	defaults  *xnode            // w:docDefaults
	numbering bool
	words     int
	warns     []string
}

// Read 读一份 docx，产出白底 Word 纸面 HTML。入口只做四件事：拆包、建样式表、遍历 body、收尾。
func Read(path string) (Result, error) {
	parts, warns, err := readParts(path)
	if err != nil {
		return Result{}, err
	}
	doc, derr := parseXML(string(parts["word/document.xml"]))
	if derr != nil {
		return Result{}, fmt.Errorf("word/document.xml 不是有效 XML: %w", derr)
	}
	r := &Reader{parts: parts, images: newImageBank(parts), warns: warns}
	r.readStyles()
	body := descendant(doc, "body")
	if body == nil {
		return Result{}, fmt.Errorf("word/document.xml 里没有 w:body")
	}

	var out strings.Builder
	out.WriteString(`<div class="dv-doc">`)
	r.renderBody(&out, body)
	out.WriteString(`</div>`)

	res := Result{
		HTML:     out.String(),
		Page:     r.readPage(body),
		Words:    r.words,
		Font:     r.defaultFont(),
		Size:     r.defaultSize(),
		Warnings: append(r.warns, r.images.warns...),
	}
	return res, nil
}

func (r *Reader) readStyles() {
	r.styles = map[string]*xnode{}
	data := r.parts["word/styles.xml"]
	if len(data) == 0 {
		r.warns = append(r.warns, "缺少 word/styles.xml：标题层级与默认字体按内置值兜底")
		return
	}
	root, err := parseXML(string(data))
	if err != nil {
		r.warns = append(r.warns, "word/styles.xml 解析失败：标题层级与默认字体按内置值兜底")
		return
	}
	r.defaults = child(root, "docDefaults")
	for _, st := range children(root, "style") {
		if id := attr(st, "styleId"); id != "" {
			r.styles[id] = st
		}
	}
	r.numbering = r.parts["word/numbering.xml"] != nil
}

func (r *Reader) defaultFont() string {
	if r.defaults != nil {
		if f := descendant(r.defaults, "rFonts"); f != nil {
			for _, k := range []string{"eastAsia", "ascii", "hAnsi"} {
				if v := strings.TrimSpace(attr(f, k)); v != "" {
					return v
				}
			}
		}
	}
	return "等线 (中文正文)"
}

func (r *Reader) defaultSize() float64 {
	if r.defaults != nil {
		if sz := descendant(r.defaults, "sz"); sz != nil {
			if v := num(sz, "val"); v > 0 {
				return v / 2
			}
		}
	}
	return 11
}

// readPage 从 body 末尾（或第一条）sectPr 读纸张与页边距。缺省 A4 + 2.54cm 四边。
func (r *Reader) readPage(body *xnode) Page {
	p := Page{W: 794, H: 1123, MT: 96, MR: 96, MB: 96, ML: 96} // A4 @96dpi
	sec := descendant(body, "sectPr")
	if sec == nil {
		return p
	}
	if sz := child(sec, "pgSz"); sz != nil {
		if w := num(sz, "w"); w > 0 {
			p.W = twips2px(w)
		}
		if h := num(sz, "h"); h > 0 {
			p.H = twips2px(h)
		}
	}
	if mar := child(sec, "pgMar"); mar != nil {
		p.MT = twips2px(num(mar, "top"))
		p.MR = twips2px(num(mar, "right"))
		p.MB = twips2px(num(mar, "bottom"))
		p.ML = twips2px(num(mar, "left"))
	}
	return p
}

// renderBody 按文档顺序画块：段落、表格；sectPr 只用于取纸张，不画。
func (r *Reader) renderBody(out *strings.Builder, body *xnode) {
	for _, k := range body.kids {
		switch k.name {
		case "p":
			r.renderPara(out, k, false)
		case "tbl":
			r.renderTable(out, k)
		}
	}
}

// pPr 解析后的段落版式。
type paraStyle struct {
	align     string
	styleID   string
	outline   int // -1 = 无
	before    float64
	after     float64
	line      float64
	left      float64
	firstLine float64
	numID     string
	numLvl    int
	pageBreak bool
	shade     string
	border    bool
}

func (r *Reader) paraProps(p *xnode) paraStyle {
	ps := paraStyle{outline: -1, numLvl: 0}
	pr := child(p, "pPr")
	if pr == nil {
		return ps
	}
	if st := child(pr, "pStyle"); st != nil {
		ps.styleID = attr(st, "val")
	}
	if jc := child(pr, "jc"); jc != nil {
		ps.align = attr(jc, "val")
	}
	if sp := child(pr, "spacing"); sp != nil {
		ps.before = twips2px(num(sp, "before"))
		ps.after = twips2px(num(sp, "after"))
		if ln := num(sp, "line"); ln > 0 {
			// line=240 是单倍（240 twips = 1 line）。lineRule=auto 时按倍数，exact/atLeast 时按绝对长度。
			if strings.EqualFold(attr(sp, "lineRule"), "exact") || strings.EqualFold(attr(sp, "lineRule"), "atLeast") {
				ps.line = twips2px(ln)
			} else {
				ps.line = ln / 240
			}
		}
	}
	if ind := child(pr, "ind"); ind != nil {
		ps.left = twips2px(num(ind, "left"))
		ps.firstLine = twips2px(num(ind, "firstLine"))
		if h := num(ind, "hanging"); h > 0 {
			ps.firstLine = -twips2px(h)
		}
	}
	if numPr := child(pr, "numPr"); numPr != nil {
		if ni := child(numPr, "numId"); ni != nil {
			ps.numID = attr(ni, "val")
		}
		if lv := child(numPr, "ilvl"); lv != nil {
			ps.numLvl = int(num(lv, "val"))
		}
	}
	if shd := child(pr, "shd"); shd != nil {
		ps.shade = cssColor(attr(shd, "fill"))
	}
	if child(pr, "pBdr") != nil {
		ps.border = true
	}
	ps.pageBreak = child(pr, "pageBreakBefore") != nil
	if ol := child(pr, "outlineLvl"); ol != nil {
		ps.outline = int(num(ol, "val"))
	}
	// 样式链补缺：段自己没写的 jc / 大纲层级 / 行距，往 pStyle 指的那条样式里找。
	r.mergeParaStyle(&ps)
	return ps
}

func (r *Reader) mergeParaStyle(ps *paraStyle) {
	st := r.styles[ps.styleID]
	if st == nil {
		return
	}
	if pr := child(st, "pPr"); pr != nil {
		if ps.align == "" {
			if jc := child(pr, "jc"); jc != nil {
				ps.align = attr(jc, "val")
			}
		}
		if ps.outline < 0 {
			if ol := child(pr, "outlineLvl"); ol != nil {
				ps.outline = int(num(ol, "val"))
			}
		}
		if ps.numID == "" {
			if np := child(pr, "numPr"); np != nil {
				if ni := child(np, "numId"); ni != nil {
					ps.numID = attr(ni, "val")
				}
			}
		}
	}
}

// paraCSS 把段落版式收成一条 inline style。
func (r *Reader) paraCSS(ps paraStyle) string {
	var s []string
	switch ps.align {
	case "center":
		s = append(s, "text-align:center")
	case "right", "end":
		s = append(s, "text-align:right")
	case "both", "distribute":
		s = append(s, "text-align:justify")
	}
	if ps.before > 0 {
		s = append(s, fmt.Sprintf("margin-top:%.1fpx", ps.before))
	}
	if ps.after > 0 {
		s = append(s, fmt.Sprintf("margin-bottom:%.1fpx", ps.after))
	}
	if ps.line > 0 {
		if ps.line > 8 { // 绝对 px
			s = append(s, fmt.Sprintf("line-height:%.1fpx", ps.line))
		} else {
			s = append(s, fmt.Sprintf("line-height:%.3f", ps.line))
		}
	}
	if ps.left > 0 {
		s = append(s, fmt.Sprintf("margin-left:%.1fpx", ps.left))
	}
	if ps.firstLine != 0 {
		s = append(s, fmt.Sprintf("text-indent:%.1fpx", ps.firstLine))
	}
	if ps.shade != "" {
		s = append(s, "background:"+ps.shade)
	}
	if ps.border {
		s = append(s, "border:1px solid #b0b0b0;padding:2px 4px")
	}
	return strings.Join(s, ";")
}
