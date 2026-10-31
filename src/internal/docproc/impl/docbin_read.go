package impl

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/docbin"
	"github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// docEngine Word 97-2003 二进制 .doc 的只读实现：docbin 交出一份扁平段落序列，这里摊成 Markdown。
//
// Write/Patch 一律显式拒：.doc 是复合文档，piece 表把每次改动的字节撒进流的空闲处，
// 没有「只换这一处文字、其余一个字节不动」的写法。docx 一族靠 CapPatch 保版式，
// 这一族保不住，所以明说不做，而不是产出一份 Word 打不开的文件。
type docEngine struct{ *spi.BaseEngine }

// NewDocEngine 只挂 CapRead 一档。
func NewDocEngine() spi.Engine {
	return &docEngine{BaseEngine: spi.NewBaseEngine("native-docbin",
		[]spi.Ext{spi.ExtDoc},
		[]spi.Capability{spi.CapRead},
		nil)}
}

func (e *docEngine) Write(md string, dstAbs string, o spi.WriteOptions) error {
	return spi.UnsupportedCap(spi.CapWrite, spi.ExtDoc)
}

func (e *docEngine) Patch(fileAbs string, edits []spi.Edit) (*spi.PatchReport, error) {
	return nil, spi.UnsupportedCap(spi.CapPatch, spi.ExtDoc)
}

// docStyles .doc 的样式表折进 docx 那一份判据容器。
//
// 键用**样式原名**：.doc 没有 w:styleId，段落标记上的 istd 查出来的就是名字。
// ID 与 Name 因此是同一个字符串，而 HeadingLevel／StyleKind 两条判据（大纲优先于名字、
// 中文名与罗马数字、basedOn 一跳）全仓只有 docx_model 这一个出处——两族共用它，
// 「同一个标题在两个入口里降级成不同形状」就无从发生。
func docStyles(entries []docbin.StyleEntry) styles {
	out := styles{}
	for _, e := range entries {
		out[e.Name] = styleInfo{
			ID:         e.Name,
			Name:       e.Name,
			OutlineLvl: e.OutlineLvl,
			HasOutline: e.HasOutline,
			BasedOn:    e.BasedOn,
			Type:       e.Type,
		}
	}
	return out
}

// Read .doc → Markdown。块形状与 docx 同一个出口（mdSink），差别只在段落序列的出处。
func (e *docEngine) Read(path string, o spi.ReadOptions) (*spi.ReadResult, error) {
	d, err := docbin.Read(path)
	if err != nil {
		return nil, err
	}
	return e.render(d, o), nil
}

// render 交出的这份段落序列 → Markdown。
//
// 与 Read 分开一步只为了测试能从内存里的 Doc 驱动同一条链：合成夹具造 .doc 二进制
// 只能钉住 docbin 那一边，这一边的表格还原、上限截断这些形状得有真的会跑的判据。
func (e *docEngine) render(d *docbin.Doc, o spi.ReadOptions) *spi.ReadResult {
	r := &docRenderer{
		doc:    d,
		st:     docStyles(d.Styles),
		mdSink: mdSink{opt: o, onWarn: func(msg string) { d.Warnings = append(d.Warnings, msg) }},
	}
	r.run()
	return &spi.ReadResult{
		Markdown: strings.TrimRight(r.b.String(), "\n") + "\n",
		Engine:   e.Name(),
		Meta: spi.DocMeta{
			Format:   "doc",
			Blocks:   r.blocks,
			Warnings: d.Warnings,
		},
	}
}

// docRenderer 扁平段落序列 → Markdown。
//
// 只管 .doc 的这一棵树怎么摊：谁领号、表格的行列从段落标记里怎么还原、大纲级别读哪一份。
// Markdown 的形状本身在 mdSink，与 docx 共用。
type docRenderer struct {
	mdSink
	doc       *docbin.Doc
	st        styles
	curListID int // 当前列表实例：换 ilfo 才断开（与 docx 的 curNumID 同规则）
}

func (r *docRenderer) run() {
	for i := 0; i < len(r.doc.Paras); {
		if r.doc.Paras[i].InTable {
			j := i
			for j < len(r.doc.Paras) && r.doc.Paras[j].InTable {
				j++
			}
			r.table(r.doc.Paras[i:j])
			i = j
		} else {
			r.paragraph(r.doc.Paras[i])
			i++
		}
		// 上限一旦触发就整篇停笔（docx 的 run 同一条）：表格那一路不逐段判 overMax，
		// 不在这儿收住的话，一份挤满表格的文档会把「截断」那把闸整个绕过去。
		if r.stopped {
			break
		}
	}
	r.endCode() // 正文以代码样式收尾时围栏必须合上，同 docx
}

// paragraph 一个段落标记：先领锚点号，再决定渲染成标题/列表项/引用/代码/普通段。
//
// 上限触发时号**照样已经领走**（见 mdSink.takeAnchor）。
func (r *docRenderer) paragraph(p docbin.Para) {
	idx := r.takeAnchor()
	if r.overMax(idx) {
		return
	}
	r.blocks++
	text := r.inlineText(p)
	if lvl, ok := r.headingLevel(p); ok {
		r.heading(idx, lvl, text)
		r.sectionBreak(p)
		return
	}
	if p.ListID != 0 {
		r.listItem(p, text, idx)
		r.sectionBreak(p)
		return
	}
	switch r.st.StyleKind(p.StyleName) {
	case KindCode:
		r.codeLine(idx, text)
	case KindQuote:
		r.quote(idx, text)
	default:
		r.plain(idx, text)
	}
	r.sectionBreak(p)
}

// headingLevel 这一段是不是标题、几级。
//
// 判据顺序与 docx 一致：段落标记上的大纲级别优先，其次样式自己的级别，最后才是样式名。
// .doc 的两份级别可能来自不同处——直接格式（sprmPOutLvl 打在标记上）与样式链——
// 直接格式赢，这和 Word 里显示的样子一致。
func (r *docRenderer) headingLevel(p docbin.Para) (int, bool) {
	if p.HasOutline {
		if lvl, ok := outlineHeadingLevel(p.OutlineLvl); ok {
			return lvl, true
		}
	}
	return r.st.HeadingLevel(p.StyleName, 0)
}

// listItem 列表项。
//
// 只画项目符号，不还原编号：.doc 的编号画法是另一条链（LFO → FFI → PICF 里的数制与前缀），
// 本模块没读它。造一个「1. 2. 3.」出来会在 Markdown 里凭空立起一份并不存在的有序清单，
// 而 `-` 只是不够精确——这个取舍与 numLevel.IsBullet 认不出来时按项目符号走同一条理由。
func (r *docRenderer) listItem(p docbin.Para, text string, idx int) {
	r.endCode()
	if p.ListID != r.curListID {
		r.breakList()
		r.curListID = p.ListID
	}
	depth := min(p.ListLevel, maxListDepth)
	r.blocks++
	r.anchor(idx)
	r.b.WriteString(strings.Repeat("  ", depth) + "- " + text + "\n")
	r.afterList = true
}

// table 一段连续的表格段落 → pipe table。
//
// .doc 的表格没有元素树，行列全由**段落标记**说明：0x07 结束一格，标记同时带 sprmPTtp
// 的那一格结束一行，sprmPItap 说这一格嵌在第几层。所以这里从扁平序列还原形状。
// 还原只在这一个出口做，docx 的 w:tbl 走的是另一棵树的同一个 mdSink.table——
// 两处各拼一份就会各错一种（嵌套表格尤其如此）。
func (r *docRenderer) table(paras []docbin.Para) {
	// 整张表只在 mdSink.table 那一次记块，段内不判上限——所以闸必须在这里也收一次。
	// 不收的话，一张千行的表会整张越过 max_blocks 落进预览页，而上限的用途正是挡这个。
	// 报的号是这张表第一个单元格的段落号，与它后面真正会输出的那一块同一个号。
	if r.overMax(r.paraIdx) {
		return
	}
	var rows [][]string
	var cells, parts []string
	merged := 0
	for _, p := range paras {
		idx := r.takeAnchor()
		s := strings.TrimSpace(r.inlineText(p))
		parts = append(parts, r.anchorText(idx)+s)
		if p.Depth >= 2 {
			// 嵌套表格里的段落并进所在单元格的文本，不另开行与格（docx 的单元格递归同口径）。
			continue
		}
		if !p.CellMark && !p.RowEnd {
			continue
		}
		cells = append(cells, escapePipe(strings.Join(parts, "<br>")))
		parts = nil
		if span := mergeSpan(p.Merges); span > 0 {
			// 合并区在 Markdown 里画不成一格：首格留文字、其余格补空，
			// 补出来的空格让后面几列的**列号**与 Word 里对得上，否则整张表错位。
			cells = append(cells, make([]string, span)...)
			merged++
		}
		if p.RowEnd {
			rows = append(rows, cells)
			cells = nil
		}
	}
	// 收尾：行末标记缺失的畸形表格，残留的格与文字仍要落进表——
	// 丢掉的话表现是「表格里少了一行」，而 Markdown 看着本来就这么少。
	if len(parts) > 0 {
		cells = append(cells, escapePipe(strings.Join(parts, "<br>")))
	}
	if len(cells) > 0 {
		rows = append(rows, cells)
	}
	r.mdSink.table(rows)
	if merged > 0 {
		r.warn("表格里有 %d 处横向合并的单元格：Markdown 没有合并语法，已摊成「首格有字、其余格为空」", merged)
	}
}

// mergeSpan 一格合并占了几列，超出「本身这一列」的那几列要补几个空格。
// sprmTMerge 给的是网格列号区间 [first, lim)，lim-first 即占列数。
func mergeSpan(ms []docbin.Merge) int {
	out := 0
	for _, m := range ms {
		if m.Lim > m.First {
			out += int(m.Lim) - int(m.First) - 1
		}
	}
	return out
}

// inlineText 一段的内联片段序列 → 带 Markdown 标记的文字。
//
// 相邻同样式必须先并再包标记（mergeInline），理由写在 docx_inline.go：老格式按格式边界切段，
// 一段里连着切出十几片是常态，逐片加粗产出的是 **重****要** 那种碎片。
func (r *docRenderer) inlineText(p docbin.Para) string {
	var segs []inline
	for _, run := range p.Runs {
		if run.Text == "" {
			continue
		}
		if run.Link != "" {
			// 链接内层单独成段：并进外层会把前后普通文字一起吃进方括号（docx 同规则）。
			t := strings.TrimSpace(run.Text)
			if t == "" {
				continue
			}
			segs = append(segs, inline{text: fmt.Sprintf("[%s](%s)", t, run.Link)})
			continue
		}
		segs = append(segs, inline{
			text:        run.Text,
			bold:        run.Bold,
			italic:      run.Italic,
			underline:   run.Underline,
			strike:      run.Strike,
			superscript: run.Superscript,
			mono:        monoFont(run.Font),
		})
	}
	return renderSegments(mergeInline(segs))
}

// sectionBreak 这一段的标记是 0x0C（节结束）时标成分隔线，与 docx 的 w:sectPr 同形状。
func (r *docRenderer) sectionBreak(p docbin.Para) {
	if !p.SectionEnd {
		return
	}
	r.b.WriteString("\n---\n\n")
}
