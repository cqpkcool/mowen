package pptxview

import (
	"fmt"
	"strings"
)

// Reader 一次读取的全部上下文。canvas 是整个演示文稿共用的一副画布刻度，
// slide 是当前正在画的第几张（1 起），warns 里每一条都带张号，页面提示条原样展示。
type Reader struct {
	parts  map[string][]byte
	pkg    *opcPackage
	canvas Canvas
	theme  map[string]string
	slide  int
	words  int
	warns  []string
}

// Read 读一份 pptx，产出白底 PowerPoint 画布的 HTML。
// 只走一条独立链：解 OPC 包 → presentation.xml 的张名单 → 每张的 spTree → 绝对定位的形状。
// 既不复用 slideproc，也不带任何写侧；版式/母版只用来补背景色与占位符版面框。
func Read(filePath string) (Result, error) {
	parts, warns, err := readParts(filePath)
	if err != nil {
		return Result{}, err
	}
	pres, perr := parseXML(string(parts["ppt/presentation.xml"]))
	if perr != nil {
		return Result{}, fmt.Errorf("ppt/presentation.xml 不是有效 XML: %w", perr)
	}
	r := &Reader{parts: parts, pkg: newPackage(parts), warns: warns}
	r.theme = themeColors(parts, r.pkg)
	r.canvas = readCanvas(pres)
	ids := children(child(pres, "sldIdLst"), "sldId")

	var out strings.Builder
	out.WriteString(`<div class="pv-deck">`)
	for i, sid := range ids {
		r.slide = i + 1
		// p:sldId 上 id 与 r:id 的本地名相同，关系那一份只认 r: 前缀（见 xml.go）。
		part := r.pkg.target("ppt/presentation.xml", attr(sid, "r:id"))
		show := strings.ToLower(strings.TrimSpace(attr(sid, "show")))
		hidden := show == "0" || show == "false"
		r.renderSlide(&out, part, hidden)
	}
	out.WriteString(`</div>`)

	if len(ids) == 0 {
		r.warn("张名单是空的：presentation.xml 里一枚 p:sldId 都没有")
	}
	return Result{
		HTML:     out.String(),
		Canvas:   r.canvas,
		Slides:   len(ids),
		Words:    r.words,
		Warnings: append(r.warns, r.pkg.warns...),
	}, nil
}

// readCanvas 从 p:sldSz 读画布（EMU→px）。缺省 16:9 的 12192000×6858000 EMU = 1280×720px。
func readCanvas(pres *xnode) Canvas {
	c := Canvas{W: 1280, H: 720}
	if sz := child(pres, "sldSz"); sz != nil {
		if w := emu2px(num(sz, "cx")); w > 0 {
			c.W = w
		}
		if h := emu2px(num(sz, "cy")); h > 0 {
			c.H = h
		}
	}
	return c
}

// warn 带张号记一条：页面提示条要能指回是哪一张出的状况。
func (r *Reader) warn(msg string) {
	r.warns = appendOnce(r.warns, fmt.Sprintf("第 %d 张：%s", r.slide, msg))
}

func appendOnce(xs []string, s string) []string {
	for _, x := range xs {
		if x == s {
			return xs
		}
	}
	return append(xs, s)
}

// renderSlide 一张幻灯片：背景 → spTree 里的形状逐枚绝对定位 → 收尾。
func (r *Reader) renderSlide(out *strings.Builder, part string, hidden bool) {
	out.WriteString(`<section class="pv-slide" data-pv-n="` + fmt.Sprintf("%d", r.slide) + `"`)
	if hidden {
		out.WriteString(` data-pv-hidden="1"`)
	}
	out.WriteString(`>`)
	defer out.WriteString(`</section>`)

	if part == "" || len(r.parts[part]) == 0 {
		r.warn("张名单指的那枚幻灯片部件在包里读不到，预览按一张空白画布画出它")
		out.WriteString(`<div class="pv-slide-note">这一张的部件读不到</div>`)
		return
	}
	root, err := parseXML(string(r.parts[part]))
	if err != nil {
		r.warn("幻灯片 XML 解析失败，预览按一张空白画布画出它")
		out.WriteString(`<div class="pv-slide-note">这一张解析失败</div>`)
		return
	}
	cSld := child(root, "cSld")
	if cSld == nil {
		r.warn("没有 p:cSld，预览按一张空白画布画出它")
		out.WriteString(`<div class="pv-slide-note">这一张没有画布</div>`)
		return
	}
	if bg := slideBackground(r, part, cSld); bg != "" {
		out.WriteString(`<div class="pv-bg" style="background:` + esc(bg) + `"></div>`)
	}
	tree := descendant(cSld, "spTree")
	if tree == nil {
		r.warn("没有 p:spTree，这一张没有可画的形状")
		return
	}
	r.renderTree(out, part, tree)
}

// slideBackground 背景色按「本张 → 版式 → 母版」这条链找，找到第一枚实色就回。
// 三层都没写时返回空并点名：不许静默补一个底色，那会把「文件里没写」伪装成「文件里写了白色」。
func slideBackground(r *Reader, part string, cSld *xnode) string {
	if bg := child(cSld, "bg"); bg != nil {
		if v := solidColor(descendant(bg, "bgPr"), r.theme); v != "" {
			return v
		}
	}
	layout := r.relatedByType(part, "/slideLayout")
	if layout != "" {
		if data := r.parts[layout]; len(data) > 0 {
			if root, err := parseXML(string(data)); err == nil {
				if cs := child(root, "cSld"); cs != nil {
					if v := solidColor(descendant(child(cs, "bg"), "bgPr"), r.theme); v != "" {
						return v
					}
				}
			}
			master := r.relatedByType(layout, "/slideMaster")
			if master != "" {
				if md := r.parts[master]; len(md) > 0 {
					if mr, err := parseXML(string(md)); err == nil {
						if cs := child(mr, "cSld"); cs != nil {
							if v := solidColor(descendant(child(cs, "bg"), "bgPr"), r.theme); v != "" {
								return v
							}
						}
					}
				}
			}
		}
	} else {
		r.warn("幻灯片没写背景色，包里也没有版式/母版这条继承链；预览按白底，不替文件补色")
	}
	return ""
}

// relatedByType 按关系类型找一条：/slideLayout、/slideMaster 都走这一句。
func (r *Reader) relatedByType(from, typeSuffix string) string {
	tbl := r.pkg.table(from)
	suffix := strings.ToLower(typeSuffix)
	for rid, e := range tbl {
		if strings.HasSuffix(strings.ToLower(e.typ), suffix) {
			return r.pkg.target(from, rid)
		}
	}
	return ""
}

// renderTree 按文档顺序画 spTree 的直接子形状；grpSp 递归下钻（组自己的版面框只作提示，不套第二层定位）。
func (r *Reader) renderTree(out *strings.Builder, part string, tree *xnode) {
	layoutXfrm := r.layoutPlaceholders(part)
	for _, k := range tree.kids {
		switch k.name {
		case "sp", "pic", "graphicFrame", "cxnSp":
			r.renderShape(out, part, k, layoutXfrm)
		case "grpSp":
			for _, sub := range k.kids {
				switch sub.name {
				case "sp", "pic", "graphicFrame", "cxnSp":
					r.renderShape(out, part, sub, layoutXfrm)
				}
			}
		}
	}
}

// layoutPlaceholders 从版式里收「占位符 → 版面框」：本张写了占位符却没写 xfrm 时按类型/idx 补。
// 键是 ph 的 type（缺省 body）+ "/" + idx（缺省 0）。
func (r *Reader) layoutPlaceholders(part string) map[string]*xnode {
	out := map[string]*xnode{}
	layout := r.relatedByType(part, "/slideLayout")
	if layout == "" || len(r.parts[layout]) == 0 {
		return out
	}
	root, err := parseXML(string(r.parts[layout]))
	if err != nil {
		return out
	}
	tree := descendant(root, "spTree")
	if tree == nil {
		return out
	}
	for _, sp := range children(tree, "sp") {
		ph := descendant(child(sp, "nvSpPr"), "ph")
		if ph == nil {
			continue
		}
		xf := child(child(sp, "spPr"), "xfrm")
		if xf == nil {
			continue
		}
		key := strings.ToLower(attr(ph, "type"))
		if key == "" {
			key = "body"
		}
		key += "/" + attr(ph, "idx")
		out[key] = xf
	}
	return out
}
