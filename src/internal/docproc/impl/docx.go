package impl

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// docxEngine docx 的原生实现：读成 Markdown、由 Markdown 新建、包内定点改写。
type docxEngine struct{ *spi.BaseEngine }

// NewDocxEngine 挂载 docx 的三档能力。
func NewDocxEngine() spi.Engine {
	return &docxEngine{BaseEngine: spi.NewBaseEngine("native-docx",
		[]spi.Ext{spi.ExtDocx},
		[]spi.Capability{spi.CapRead, spi.CapWrite, spi.CapPatch},
		nil)}
}

// docPart 正文所在 part。锚点全部相对它算；页眉页脚是别的 part，本模块 v1 不碰。
const docPart = "word/document.xml"

// docxDoc 装载好的文档：正文树 + 三份旁证 part + 规范段落序列。
type docxDoc struct {
	root     *ooxml.Node
	body     *ooxml.Node
	styles   styles
	numb     numbering
	rels     rels
	paras    []ooxml.Element // 规范锚点序列：p:N 就是这里的第 N 项
	warnings []string
}

func (d *docxDoc) warn(f string, args ...any) {
	d.warnings = append(d.warnings, fmt.Sprintf(f, args...))
}

// loadDocx 打开包并装载。关系表取正文自己那份（word/_rels/document.xml.rels），
// 不是包级 _rels/.rels：正文里的 r:id 只在它自己的关系表里有定义。
func loadDocx(path string) (*docxDoc, *ooxml.Archive, error) {
	a, err := ooxml.Open(path)
	if err != nil {
		return nil, nil, err
	}
	raw, ok := a.Data(docPart)
	if !ok {
		return nil, nil, fmt.Errorf("该 docx 里没有 %s（文件残缺，或它不是 WordprocessingML）", docPart)
	}
	root, err := ooxml.ParseTree(raw)
	if err != nil {
		return nil, nil, err
	}
	paras, _, err := docxParagraphs(raw)
	if err != nil {
		return nil, nil, err
	}
	d := &docxDoc{root: root, body: root.FirstChild("body"), paras: paras, styles: styles{}, rels: rels{}}
	if s, ok := a.Data("word/styles.xml"); ok {
		d.styles = parseStyles(s)
	} else {
		d.warn("缺 word/styles.xml：全部段落按普通段落处理")
	}
	if n, ok := a.Data("word/numbering.xml"); ok {
		d.numb = parseNumbering(n)
	}
	if r, ok := a.Data("word/_rels/document.xml.rels"); ok {
		d.rels = parseRels(r)
	} else {
		d.warn("缺 word/_rels/document.xml.rels：超链接与图片只留文字，不产出目标地址")
	}
	if d.body == nil {
		d.warn("没有 w:body：文档正文按空处理")
	}
	return d, a, nil
}

// docxParagraphs 规范锚点序列：**文档顺序的每一个 w:p，含表格单元格与嵌套控件里的段落**。
//
// reader 与 patcher 必须共用这一个出处。两处各自枚举时，只要有一处对
// 「跳不跳空段落」「进不进 sdt」的判断不同，锚点就整体错位——
// 而错位后的改写照样成功落盘、照样不报错，用户只看到「改错了另一段」。
func docxParagraphs(raw []byte) ([]ooxml.Element, []ooxml.TextRun, error) {
	elems, runs, err := ooxml.Scan(raw, ooxml.LocalNames("t"))
	if err != nil {
		return nil, nil, err
	}
	return ooxml.Filter(elems, "p"), runs, nil
}

// docxAnchor 段落锚点串；run 级锚点在它后面接 .r:M。
func docxAnchor(idx int) string { return fmt.Sprintf("p:%d", idx) }

// Read docx → Markdown。
func (e *docxEngine) Read(path string, o spi.ReadOptions) (*spi.ReadResult, error) {
	d, a, err := loadDocx(path)
	if err != nil {
		return nil, err
	}
	r := &docxRenderer{doc: d, arc: a, opt: o}
	r.run()
	if got, want := r.paraIdx, len(d.paras); got != want {
		// 两条枚举一旦不等长，锚点就从某一处开始全体错位。这里不许静默：
		// 把偏差写进 warnings，前端芯片与工具结果都看得见，排查才有落点。
		d.warn("锚点计数与文档段落数不一致（树遍历走到 %d，字节扫描到 %d）：其后的锚点可能错位", got, want)
	}
	return &spi.ReadResult{
		Markdown: strings.TrimRight(r.b.String(), "\n") + "\n",
		Engine:   e.Name(),
		Meta: spi.DocMeta{
			Format:    "docx",
			Blocks:    r.blocks,
			MediaRefs: r.media,
			Warnings:  d.warnings,
		},
	}, nil
}

// docxRenderer body 块序列 → Markdown，同时推进锚点计数与列表计数器。
// docxRenderer 只有一个段落计数器 paraIdx：所有路径（正文块、表格单元格、
// 认不出来的兜底块、被 max_blocks 截断的段落）都经 takeAnchor 领号。
type docxRenderer struct {
	doc       *docxDoc
	arc       *ooxml.Archive
	opt       spi.ReadOptions
	b         strings.Builder
	blocks    int
	media     []string
	listCount map[int]int
	curNumID  int // 当前列表实例：换 numId 才重新计数（见 listItem）
	inCode    bool
	afterList bool
	paraIdx   int // 已走过的 w:p 个数＝下一个段落的锚点号
	stopped   bool
}

func (r *docxRenderer) run() {
	r.listCount = map[int]int{}
	r.curNumID = -1
	if r.doc.body == nil {
		return
	}
	for _, n := range r.doc.body.Children {
		r.block(n)
		if r.stopped {
			break
		}
	}
	r.endCode() // 正文以代码样式收尾时围栏必须合上，否则 Markdown 里那段永远处于未闭合状态
}

// block 一个顶层块。容器类（内容控件、分组）递归进去但**不重置锚点计数**——
// 里面的段落照样占自己的 p:N。
func (r *docxRenderer) block(n *ooxml.Node) {
	switch n.Local {
	case "p":
		r.paragraph(n)
	case "tbl":
		r.openBlock()
		r.table(n)
	case "sdt":
		content := n.FirstChild("sdtContent")
		if content == nil {
			return
		}
		for _, c := range content.Children {
			r.block(c)
			if r.stopped {
				return
			}
		}
	default:
		// w:sectPr 也走这里并原样落空：body 末尾那枚是**整份文档**的节属性，不是分节符，
		// 把它映射成 --- 会让每一篇读出来的 Markdown 都凭空多一条尾部分隔线。
		// 真正的分节符挂在段落自己的 pPr 里，由 renderParagraph 负责标出。
		r.textFallback(n)
	}
}

// textFallback 认不出的顶层块：拼出其文本并记 warning。
// 静默丢弃会让一整节内容消失，而 Markdown 看着「本来就这么多」——那是最难发现的一类丢数据。
func (r *docxRenderer) textFallback(n *ooxml.Node) {
	ps := docParagraphNodes(n)
	if len(ps) == 0 {
		return
	}
	r.doc.warn("顶层元素 <%s> 无法识别，其内 %d 个段落已按普通段落并入输出", n.Local, len(ps))
	r.openBlock()
	for _, p := range ps {
		idx := r.takeAnchor()
		r.renderParagraph(p, r.inlineRuns(p), idx)
	}
}

// paragraph 一个 w:p：先领锚点号，再决定渲染成标题/列表项/引用/代码/普通段。
//
// 上限触发时锚点号**照样已经领走**——退回它会让后续 p:N 全体错位一位。
func (r *docxRenderer) paragraph(n *ooxml.Node) {
	idx := r.takeAnchor()
	if r.opt.MaxBlocks > 0 && r.blocks >= r.opt.MaxBlocks {
		if !r.stopped {
			r.doc.warn("已达 max_blocks=%d 上限，自 %s 起后续内容未输出", r.opt.MaxBlocks, docxAnchor(idx))
			r.stopped = true
		}
		return
	}
	r.renderParagraph(n, r.inlineRuns(n), idx)
}

// renderParagraph 已知内联文本时的形状判定。
func (r *docxRenderer) renderParagraph(n *ooxml.Node, inline string, idx int) {
	r.blocks++
	pPr := n.FirstChild("pPr")
	styleID := ""
	if pPr != nil {
		if ps := pPr.FirstChild("pStyle"); ps != nil {
			styleID = ps.Attr("val")
		}
	}
	if lvl, ok := r.doc.styles.HeadingLevel(styleID, 0); ok {
		r.openBlock()
		r.anchor(idx)
		r.b.WriteString(strings.Repeat("#", clampLevel(lvl)) + " " + inline + "\n\n")
		r.sectionBreak(pPr)
		return
	}
	if pPr != nil {
		if numPr := pPr.FirstChild("numPr"); numPr != nil {
			r.listItem(numPr, inline, idx)
			r.sectionBreak(pPr)
			return
		}
	}
	if r.doc.styles.StyleKind(styleID) == KindCode {
		r.codeLine(idx, inline)
		return
	}
	r.openBlock()
	r.anchor(idx)
	switch r.doc.styles.StyleKind(styleID) {
	case KindQuote:
		for _, line := range strings.Split(inline, "\n") {
			r.b.WriteString("> " + line + "\n")
		}
		r.b.WriteString("\n")
	default:
		if strings.TrimSpace(inline) == "" {
			// 空段落也要落锚点并占一行：省掉它会让其后所有 p:N 全体前移一位。
			r.b.WriteString("\n\n")
			r.sectionBreak(pPr)
			return
		}
		r.b.WriteString(inline + "\n\n")
	}
	r.sectionBreak(pPr)
}

// sectionBreak 段落自带 w:sectPr＝这一段落结束了一节，在 Markdown 里标成分隔线。
// 只有 body 末尾那枚不算（那是文档级节属性），见 block 里的注释。
func (r *docxRenderer) sectionBreak(pPr *ooxml.Node) {
	if pPr == nil || pPr.FirstChild("sectPr") == nil {
		return
	}
	r.b.WriteString("\n---\n\n")
}

// openBlock 非列表项、非代码行的块开始前必须过这里：
// 关掉还开着的代码围栏，并补上列表后面那个必须存在的空行
// （列表项行与下一块之间不空行时，下一块会被 Markdown 认成上一个列表项的延续内容）。
func (r *docxRenderer) openBlock() {
	r.endCode()
	r.breakList()
}

func (r *docxRenderer) endCode() {
	if !r.inCode {
		return
	}
	r.b.WriteString("```\n\n")
	r.inCode = false
}

func (r *docxRenderer) breakList() {
	if !r.afterList {
		return
	}
	r.b.WriteString("\n")
	r.afterList = false
}

// codeLine 代码样式段落并入当前围栏。
//
// 一段一围栏会让一份十行代码在 Markdown 里变成十个围栏，读的人会以为那份代码本来
// 就被切得七零八落。围栏一直开到第一个非代码块为止。
func (r *docxRenderer) codeLine(idx int, inline string) {
	r.breakList()
	if !r.inCode {
		r.b.WriteString("```\n")
		r.inCode = true
	}
	r.anchor(idx)
	r.b.WriteString(inline + "\n")
}

// takeAnchor 领下一个段落号。表格与兜底路径都走这里，保证只有一个计数器。
func (r *docxRenderer) takeAnchor() int {
	i := r.paraIdx
	r.paraIdx++
	return i
}

func (r *docxRenderer) anchor(idx int) {
	if r.opt.Anchors {
		fmt.Fprintf(&r.b, "<!--%s-->", docxAnchor(idx))
	}
}

// anchorText 给表格单元格用的锚点前缀（块级直接写进 builder，单元格只能拼进文本）。
func (r *docxRenderer) anchorText(idx int) string {
	if !r.opt.Anchors {
		return ""
	}
	return "<!--" + docxAnchor(idx) + "-->"
}

func (r *docxRenderer) listItem(numPr *ooxml.Node, inline string, idx int) {
	depth, _ := atoiAttr(numPr.FirstChild("ilvl"))
	numID, _ := atoiAttr(numPr.FirstChild("numId"))
	r.endCode()
	if numID != r.curNumID {
		// 换了 numId 就是换了列表实例：计数从头开始，两个列表之间还得空一行
		// （Markdown 里连着写的两枚列表不空行会被认成同一枚列表的延续）。
		// 反过来，同一枚 numId 被正文隔开再出现时**继续往下数**——那正是 Word 的编号语义，
		// 也是写手给每个 Markdown 列表各开一枚 numId + startOverride 的原因。
		r.resetList()
		r.breakList()
		r.curNumID = numID
	}
	// 层级回退时把更深层计数清零：从二级列表退回一级之后，
	// 二级里残留的旧计数会让下一个二级项编号接着往上跳。
	for l := depth + 1; l <= maxListDepth; l++ {
		delete(r.listCount, l)
	}
	r.listCount[depth]++
	marker := "- "
	if l, ok := r.doc.numb.Level(numID, depth); ok && !l.IsBullet() {
		if m, ok2 := l.Marker(func(i int) int { return r.countAt(i, depth) }); ok2 {
			marker = m + " "
		}
	}
	r.blocks++
	r.anchor(idx)
	r.b.WriteString(strings.Repeat("  ", depth) + marker + inline + "\n")
	r.afterList = true
}

func (r *docxRenderer) countAt(i, depth int) int {
	if i == depth {
		return r.listCount[depth]
	}
	if c, ok := r.listCount[i]; ok && c > 0 {
		return c
	}
	return 1
}

func (r *docxRenderer) resetList() { r.listCount = map[int]int{} }

const maxListDepth = 8

// table 一张表 → pipe table，首行为表头。
//
// 单元格里的段落照样领锚点（拼在单元格文本前缀），这样表格里的一段也能被 p:N 定点改到。
//
// 行与格必须走 All（只收**直接子节点**的那枚）而不是 FindDesc（递归收全部后代）：
// 换成递归就会把嵌套表格里的行也捞进来，内层段落被领两次号，表后每个块的 p:N 全体错位——
// 而改写照样落盘、照样不报错。嵌套表格里的段落仍然出现（经单元格的 docParagraphNodes
// 一次遍历收进来），一个都不丢。TestDocxNestedTableAnchorInvariant 钉的就是这两头。
func (r *docxRenderer) table(tn *ooxml.Node) {
	var rows [][]string
	width := 0
	for _, tr := range tn.All("tr") {
		var cells []string
		for _, tc := range tr.All("tc") {
			var parts []string
			for _, p := range docParagraphNodes(tc) {
				idx := r.takeAnchor()
				s := strings.TrimSpace(r.inlineRuns(p))
				parts = append(parts, r.anchorText(idx)+s)
			}
			cells = append(cells, escapePipe(strings.Join(parts, "<br>")))
		}
		if len(cells) > width {
			width = len(cells)
		}
		rows = append(rows, cells)
	}
	if len(rows) == 0 || width == 0 {
		return
	}
	for i := range rows {
		for len(rows[i]) < width {
			rows[i] = append(rows[i], "")
		}
	}
	r.blocks++
	r.b.WriteString("| " + strings.Join(rows[0], " | ") + " |\n")
	r.b.WriteString("|" + strings.Repeat(" --- |", width) + "\n")
	for _, row := range rows[1:] {
		r.b.WriteString("| " + strings.Join(row, " | ") + " |\n")
	}
	r.b.WriteString("\n")
}

// docParagraphNodes 一个子树里全部 w:p（文档顺序，含直接子级与任意深度）。
// 必须与 ooxml.Scan 得到的段落序列同构，否则锚点错位——上面 Read 里那条不等长 warning 就是它的闸。
func docParagraphNodes(n *ooxml.Node) []*ooxml.Node {
	var out []*ooxml.Node
	var walk func(*ooxml.Node)
	walk = func(cur *ooxml.Node) {
		for _, c := range cur.Children {
			if c.Local == "p" {
				out = append(out, c)
				walk(c) // 段落里还能嵌表（表格单元格里再有段落），必须继续往下走
				continue
			}
			walk(c)
		}
	}
	walk(n)
	return out
}

func clampLevel(l int) int {
	if l < 1 {
		return 1
	}
	if l > 6 {
		return 6
	}
	return l
}

func escapePipe(s string) string { return strings.ReplaceAll(s, "|", "\\|") }

// atoiAttr 读一个 <w:ilvl w:val="2"/> 式节点的整数属性；缺失或非法返回 (0,false)，
// 由调用方决定默认层级，这里不猜。
func atoiAttr(n *ooxml.Node) (int, bool) {
	if n == nil {
		return 0, false
	}
	v := strings.TrimSpace(n.Attr("val"))
	if v == "" {
		return 0, false
	}
	i, err := strconv.Atoi(v)
	if err != nil {
		return 0, false
	}
	return i, true
}
