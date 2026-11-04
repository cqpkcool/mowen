package ooxml

// PresentationML 的两条低层事实：放映序与媒体类型。
//
// 为什么住这一层而不是各家引擎里：放映序现在有**两个读者**——docproc 的
// s:N 锚点编号（读侧与定点改写都吃它）与版式侧的逐张渲染。两边各数一遍的话，
// 「按 part 名排序」这种错法只要在一边冒头，预览上的第 2 张与锚点里的 s:2 就不是
// 同一张，而改写照样落盘、照样不报错。words.go 里那条 w:p 规则是同一个道理。
//
// 媒体类型同理：一份 .pptx 里的图与一份 .docx 里的图是同一种东西，
// 「哪种扩展名允许内联成 data: URI」是安全边界而不是格式偏好，只许有一份名单。

import "strings"

// PartPresentation 演示文稿主 part 的路径。
const PartPresentation = "ppt/presentation.xml"

// PresentationSlide 放映序列里的一张幻灯片。
type PresentationSlide struct {
	// Part 包内 part 名（ppt/slides/slide7.xml 这类）。它与放映序**不一定**对得上：
	// 删过页、插过页、从别家文稿复制过页都会让 slideN 的 N 与放映位置脱钩。
	Part string
	// Hidden 在 PowerPoint 的放映里被跳过（p:sld@state="hidden" 或 sldId@show="0"）。
	// 两者是两条独立开关，任一为「不放映」就算不放映。
	Hidden bool
}

// PresentationSlides 按放映顺序给出全部幻灯片 part。
//
// 顺序只认 presentation.xml 的 sldIdLst，不认 part 名、也不认 zip 里的 entry 顺序：
// 后者跟着打包工具的写入次序走，同一份文稿换个编辑器重存一次就会变。
// 排不出（缺 presentation.xml、缺关系表、sldIdLst 为空）时回 nil，
// 由调用方决定怎么把「排不出」说给用户——这一层不替它编错误文案。
func PresentationSlides(a *Archive) []PresentationSlide {
	raw, ok := a.Data(PartPresentation)
	if !ok {
		return nil
	}
	root, err := ParseTree(raw)
	if err != nil {
		return nil
	}
	rels := ParseRels(mustBytes(a, RelPartPath(PartPresentation)))
	lst := root.FirstChild("sldIdLst")
	if lst == nil {
		return nil
	}
	var out []PresentationSlide
	for _, s := range lst.All("sldId") {
		// 按 local 取：ParseTree 让带命名空间的 r:id 占住 "id" 这个键，
		// 写成 Attr("r:id") 永远取不到（Go 给的 Space 是 URI 而不是前缀），
		// 于是放映序整条为空，错误信息还指向「这份 pptx 缺 presentation.xml」。
		rel := rels.TargetOf(s.Attr("id"))
		if rel.Target == "" || strings.EqualFold(rel.Mode, "External") {
			continue
		}
		part := RelPart("ppt", rel.Target)
		out = append(out, PresentationSlide{
			Part:   part,
			Hidden: s.Attr("show") == "0" || slideStateHidden(a, part),
		})
	}
	return out
}

// slideStateHidden 该 slide part 自己有没有写着 state="hidden"。
// part 读不到时按「不隐藏」处理：宁可多画一张，也不静默少画（与 sheetproc 同一条取舍）。
func slideStateHidden(a *Archive, part string) bool {
	raw, ok := a.Data(part)
	if !ok {
		return false
	}
	root, err := ParseTree(raw)
	if err != nil {
		return false
	}
	return root.Local == "sld" && strings.EqualFold(root.Attr("state"), "hidden")
}

func mustBytes(a *Archive, name string) []byte {
	d, _ := a.Data(name)
	return d
}

// PptxAddressableParas 子树里全部**可寻址**的 a:p，按文档顺序（不含 n 自身）。
//
// 三条排除，读取侧发号与版式侧编号共用这一份判据：
//   - a:tbl 里的段落：表格按网格渲染，单元格没有 run 级锚点，算进来会让段落号与网格对不上；
//   - mc:Fallback 里的段落：那是同一份文字给「读不懂 Choice 的旧程序」准备的副本，
//     算进来每个段落领两次号，改写会打到放映时看不见的那一份上；
//   - a:extLst 里的段落：扩展列表是附加数据，PowerPoint 不把它当正文渲染。
//
// 为什么搬进低层：s:N.p:M 的号现在有三个读者——docproc 的读取侧发号、docproc 的定点改写定位、
// 版式侧预览的 data-anchor。各自在自家写一遍排除清单，只要有一处对「表里的段落算不算」判断不同，
// 锚点就整体错位；错位之后读还能读、写也能写，就是不报错，用户只看见「改错了另一段」。
// 这与 words.go 里那条 w:p 规则同一条理由。
//
// 注意段落里还能嵌表：命中 p 之后仍要往里走一层，而表里那几段被上面第一行挡掉，不领号。
func PptxAddressableParas(n *Node) []*Node {
	var out []*Node
	var walk func(*Node)
	walk = func(cur *Node) {
		for _, c := range cur.Children {
			switch c.Local {
			case "Fallback", "extLst", "tbl":
				continue
			}
			if c.Local == "p" {
				out = append(out, c)
				walk(c)
				continue
			}
			walk(c)
		}
	}
	walk(n)
	return out
}

// PptxAddressableParaSpans 同一份判据的**扫描侧**产出：可寻址段落与其文本节点，带字节偏移。
//
// 为什么两套枚举都要有：树侧（上面那枚）够读——「这一段写着什么、穿什么衣服」不需要偏移；
// 而定点改写与样式写侧必须知道那一段占 raw 的哪一段字节，才不会走 decode→改→encode
// 那条把命名空间前缀重排、让 PowerPoint 判定文件损坏的路（见 scan.go 顶部那条不变量）。
// 两边各数一遍就是给「锚点错位」留门：树侧第 3 段与字节侧第 3 段不是同一段时，
// 读、写、预览三处各自都还能跑，只有用户看见改错了段落。
//
// 排除的**写法**与树侧不同而**判据**相同：这里是「该 p 整体落在 a:tbl／a:extLst／mc:Fallback
// 的 span 里」，树侧是「走到那三种容器就停住不下探」。两种写法由两处测试共同钉住——
// impl 的 Read 在两条枚举不等长时写 warnings，slideproc 的 TestRenderedRefsMatchDocprocAnchors
// 拿预览的 data-anchor 对 docproc 的锚点。改了这里而没红那两处，说明那两处量的不是同一件事。
//
// 返回的 runs 只含落在可寻址段落里的那些：表格里那几段的文字同样有 a:t，
// 但它们不在锚点体系里，递出去就会让按序取第 K 个 run 的调用方打到别人的段落上。
func PptxAddressableParaSpans(raw []byte) (paras []Element, runs []TextRun, err error) {
	elems, allRuns, err := Scan(raw, LocalNames("t"))
	if err != nil {
		return nil, nil, err
	}
	for _, p := range Filter(elems, "p") {
		if pptxParaExcluded(elems, p) {
			continue
		}
		paras = append(paras, p)
	}
	var keep []TextRun
	for _, p := range paras {
		keep = append(keep, RunsInSpan(allRuns, p.Start, p.End)...)
	}
	return paras, keep, nil
}

// pptxParaExcluded 这一段是否被那三种容器整段包住（判据见 PptxAddressableParaSpans）。
func pptxParaExcluded(elems []Element, p Element) bool {
	for _, e := range elems {
		switch e.Local {
		case "tbl", "extLst", "Fallback":
			if e.Start <= p.Start && p.End <= e.End {
				return true
			}
		}
	}
	return false
}

// mediaMIME 表：包内媒体 part 的扩展名 → 允许内联的 MIME。
// 名单外的（emf/wmf 这一族 PowerPoint 矢量格式尤其常见）一律回空串＝不内联：
// 浏览器画不了它，而「先猜一个类型再写进 data: URI」等于把猜的类型当成可信声明。
var mediaMIME = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".bmp":  "image/bmp",
	".tif":  "image/tiff",
	".tiff": "image/tiff",
	".webp": "image/webp",
	// SVG 在 <img> 里走的是浏览器的「静态安全模式」，脚本不执行；
	// 换成 <object> 或直接内联那段 SVG 才会——这里只有前一种写法。
	".svg": "image/svg+xml",
}

// MediaMIME 按 part 名的扩展名给 MIME；认不出回空串＝不内联。
// 只按扩展名而不嗅探字节：文档作者能完全控制 part 的内容与名字。
func MediaMIME(part string) string {
	i := strings.LastIndexByte(part, '.')
	if i < 0 {
		return ""
	}
	return mediaMIME[strings.ToLower(part[i:])]
}
