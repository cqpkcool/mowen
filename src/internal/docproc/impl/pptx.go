// pptx → Markdown：每张幻灯片一节，形状文字按文档顺序落出。
package impl

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/docproc/spi"
)

const (
	pptxPartPresentation = "ppt/presentation.xml"
	pptxPartPresRels     = "ppt/_rels/presentation.xml.rels"
)

type pptxEngine struct{ *spi.BaseEngine }

// NewPptxEngine 挂载 pptx 的读取与定点改写两档。
func NewPptxEngine() spi.Engine {
	return &pptxEngine{spi.NewBaseEngine("native-pptx",
		[]spi.Ext{spi.ExtPptx},
		[]spi.Capability{spi.CapRead, spi.CapPatch},
		nil)}
}

// Write 显式不支持：新建一份能开的演示文稿要母版、版式、主题三件套底包，
// 手写 PresentationML 在没有 PowerPoint 的机器上无法验收。宁可明说，也不产出一份「只有我们能读」的文件。
func (e *pptxEngine) Write(md, dstAbs string, o spi.WriteOptions) error {
	return spi.UnsupportedCap(spi.CapWrite, spi.ExtPptx)
}

// pptxSlideParts 按放映顺序给出每张幻灯片的 part 名。
//
// 顺序只能问 presentation.xml 的 sldIdLst：part 名里的数字是历史遗留
// （删过、插过、从别家文稿复制过来都会让它与放映序不一致），按文件名排序会把第 3 张放到第 1 张前面。
func pptxSlideParts(a *ooxml.Archive) []string {
	raw, ok := a.Data(pptxPartPresentation)
	if !ok {
		return nil
	}
	root, err := ooxml.ParseTree(raw)
	if err != nil {
		return nil
	}
	rs := parseRels(mustPart(a, pptxPartPresRels))
	lst := root.FirstChild("sldIdLst")
	if lst == nil {
		return nil
	}
	var out []string
	for _, s := range lst.All("sldId") {
		// 按 local 取：ParseTree 让带命名空间的 r:id 占住 "id" 这个键，
		// 写成 Attr("r:id") 永远取不到（Go 给的 Space 是 URI 而不是前缀），
		// 于是放映序整条为空，错误信息还指向「这份 pptx 缺 presentation.xml」。
		rid := s.Attr("id")
		target, mode := rs.Target(rid)
		if target == "" || mode == "External" {
			continue
		}
		out = append(out, ooxml.RelPart("ppt", target))
	}
	return out
}

func mustPart(a *ooxml.Archive, name string) []byte {
	d, _ := a.Data(name)
	return d
}

// pptxParagraphs 一枚 slide part 里可寻址的段落与其文本节点，均为文档顺序。
//
// 三条排除，读取侧与改写侧共用这一份判据：
//   - a:tbl 里的段落：表格按网格渲染，单元格没有 run 级锚点，算进来会让段落号与网格对不上；
//   - mc:Fallback 里的段落：那是同一份文字给「读不懂 Choice 的旧程序」准备的副本，
//     算进来每个段落领两次号，改写会打到放映时看不见的那一份上；
//   - a:extLst 里的段落：扩展列表是附加数据，PowerPoint 不把它当正文渲染。
func pptxParagraphs(raw []byte) ([]ooxml.Element, []ooxml.TextRun, error) {
	elems, runs, err := ooxml.Scan(raw, ooxml.LocalNames("t"))
	if err != nil {
		return nil, nil, err
	}
	var paras []ooxml.Element
	for _, p := range ooxml.Filter(elems, "p") {
		if pptxAddressable(elems, p) {
			paras = append(paras, p)
		}
	}
	var keep []ooxml.TextRun
	for _, p := range paras {
		keep = append(keep, ooxml.RunsInSpan(runs, p.Start, p.End)...)
	}
	return paras, keep, nil
}

// pptxAddressable 该段落是否进锚点体系（判据见 pptxParagraphs 的三条排除）。
func pptxAddressable(elems []ooxml.Element, p ooxml.Element) bool {
	for _, e := range elems {
		switch e.Local {
		case "tbl", "extLst", "Fallback":
			if e.Start <= p.Start && p.End <= e.End {
				return false
			}
		}
	}
	return true
}

// pptxParagraphNodes 子树里全部可寻址的 a:p（文档顺序）。
//
// 排除分支必须与 pptxAddressable 逐条对应：读取侧发号走这里，改写侧定位走那边，
// 两边只要差一种容器（少排一个 Fallback、或多排一个 tbl），锚点就从那一处开始全体错位，
// 而错位后的改写照样落盘、照样不报错。
func pptxParagraphNodes(n *ooxml.Node) []*ooxml.Node {
	var out []*ooxml.Node
	var walk func(*ooxml.Node)
	walk = func(cur *ooxml.Node) {
		for _, c := range cur.Children {
			switch c.Local {
			case "Fallback", "extLst", "tbl":
				continue
			}
			if c.Local == "p" {
				out = append(out, c)
				walk(c) // 段落里还能嵌表；表里的段落被上面那行挡掉，不领号
				continue
			}
			walk(c)
		}
	}
	walk(n)
	return out
}

// Read 每张幻灯片一节；树遍历与字节扫描两套枚举必须等长，不等长就写进 warnings。
func (e *pptxEngine) Read(path string, o spi.ReadOptions) (*spi.ReadResult, error) {
	a, err := ooxml.Open(path)
	if err != nil {
		return nil, err
	}
	parts := pptxSlideParts(a)
	if len(parts) == 0 {
		return nil, fmt.Errorf("该 pptx 里排不出放映顺序（缺 %s 或其关系表，或 sldIdLst 为空）", pptxPartPresentation)
	}
	var d noteBag
	var b strings.Builder
	blocks := 0
	stoppedEarly := false
	for i, part := range parts {
		raw, ok := a.Data(part)
		if !ok {
			d.warn("第 %d 张幻灯片的 part %s 不在这份包里", i+1, part)
			continue
		}
		root, err := ooxml.ParseTree(raw)
		if err != nil {
			d.warn("第 %d 张幻灯片解析失败：%s", i+1, err)
			continue
		}
		paras, _, err := pptxParagraphs(raw)
		if err != nil {
			d.warn("第 %d 张幻灯片段落枚举失败：%s", i+1, err)
			continue
		}
		b.WriteString(pptxSlideHeader(i + 1))
		s := &pptxSlide{opt: o, d: &d, slideNo: i + 1, b: &b, stopped: stoppedEarly}
		root.Walk(s.visit)
		s.flushList()
		blocks += s.done
		if s.truncated {
			// 截断发生在哪一张，后面的张就整张不输出，但段落号照数：
			// 断在这儿而不把 stopped 传下去，下一张会从 1 重新发号，锚点就指到别的段落上。
			stoppedEarly = true
		}
		if s.paraIdx != len(paras) {
			// 两条枚举一旦不等长，锚点就从某一处开始全体错位。这里不许静默：
			// 写进 warnings 后前端芯片与工具结果都看得见，排查才有落点。
			d.warn("第 %d 张的锚点计数与段落枚举不一致（遍历到 %d，扫描到 %d）：其后的锚点可能错位",
				i+1, s.paraIdx, len(paras))
		}
		if s.pics > 0 && s.paraIdx == 0 {
			d.warn("第 %d 张只有图片/图表（%d 处）没有文字层：图里的文字需要 OCR，本模块不做", i+1, s.pics)
		}
		if s.tableSaid {
			d.warn("第 %d 张的表格文字按网格输出，不在 s:N.p:M 锚点体系里：那些文字定点改不到", i+1)
		}
		b.WriteString("\n")
	}
	if hasPptxNotes(a) {
		d.warn("演讲者备注（notesSlides）没有并入本视图：它不在幻灯片的锚点体系里")
	}
	return &spi.ReadResult{
		Markdown: strings.TrimRight(b.String(), "\n") + "\n",
		Engine:   e.Name(),
		Meta: spi.DocMeta{
			Format:   "pptx",
			Blocks:   blocks,
			Slides:   len(parts),
			Warnings: d.warnings,
		},
	}, nil
}

func pptxSlideHeader(n int) string { return fmt.Sprintf("## 幻灯片 %d\n\n", n) }

// hasPptxNotes 包里有没有备注页 part（只判存在，不取内容）。
func hasPptxNotes(a *ooxml.Archive) bool {
	for _, n := range a.Names() {
		if strings.HasPrefix(n, "ppt/notesSlides/notesSlide") {
			return true
		}
	}
	return false
}

// pptxSlide 一张幻灯片的渲染状态。
type pptxSlide struct {
	opt     spi.ReadOptions
	d       *noteBag
	b       *strings.Builder
	slideNo int
	// paraIdx 已发放的段落号。1 基：幻灯片编号与段落编号都跟 PowerPoint 界面对齐，
	// 用户说「第 2 张第 3 段」时 s:2.p:3 就是那一段，不需要谁再去减一。
	paraIdx int
	done    int // 实际输出的块数（MaxBlocks 只管这个，不管 paraIdx）
	autoNum map[int]int
	kind    string // title / meta / body：当前形状的文字身份
	after   bool   // 上一条是列表项
	pics    int
	stopped    bool
	truncated  bool
	tableSaid  bool
}

// visit 深度优先的走法判定。返回 false 表示不再下探（该子树由本函数自己处理完了）。
func (s *pptxSlide) visit(n *ooxml.Node) bool {
	switch n.Local {
	case "Fallback", "extLst":
		return false // 与 pptxAddressable 同一条排除：两边必须走同一套判据
	case "sp", "cxnSp":
		s.shape(n)
		return false
	case "graphicFrame":
		s.frame(n)
		return false
	case "pic":
		// p:pic 没有 txBody（替代文字在 a:docPr 的属性里），下来也找不到可寻址段落。
		s.pics++
		return false
	}
	return true
}

func (s *pptxSlide) shape(n *ooxml.Node) {
	s.kind = pptxPlaceholderKind(n)
	s.autoNum = map[int]int{}
	for _, tb := range n.All("txBody") {
		s.paragraphs(tb)
	}
}

// frame 图形框：只有表格里承载正文，图表交给 pics 计数由 warnings 说明。
func (s *pptxSlide) frame(n *ooxml.Node) {
	tbl := n.FindDesc("tbl")
	if len(tbl) == 0 {
		s.pics++
		return
	}
	s.table(tbl[0])
}

func (s *pptxSlide) paragraphs(tb *ooxml.Node) {
	for _, p := range pptxParagraphNodes(tb) {
		s.paragraph(p)
	}
}

func (s *pptxSlide) paragraph(p *ooxml.Node) {
	idx := s.paraIdx + 1
	s.paraIdx++
	if s.stopped {
		return // 已达上限：号照领、字不输出（见 Read 里 stoppedEarly 那段）
	}
	if s.opt.MaxBlocks > 0 && s.done >= s.opt.MaxBlocks {
		// 上限到了也要把号领掉（上面那次 ++ 不受这条分支影响）：不领号的话后面每段
		// 从这一处开始全体错位，而那正是这套锚点唯一防不住的错。
		s.stopped = true
		s.truncated = true
		s.d.warn("已达 max_blocks=%d 上限，自 %s 起后续内容未输出（锚点仍按原文顺序计号）",
			s.opt.MaxBlocks, pptxAnchor(s.slideNo, idx))
		return
	}
	s.done++
	depth := 0
	if pPr := p.FirstChild("pPr"); pPr != nil {
		depth = pptxLevel(pPr.Attr("lvl"))
	}
	inline := pptxInlineText(p)
	marker := ""
	// 空段落不挂符号：挂了就在 Markdown 里留一枚「- 」空项，而它在文档里本来只是空一行。
	if s.kind == "body" && inline != "" {
		marker = s.marker(p)
	}
	if marker == "" {
		// 只在「列表组结束」时补空行：连着写的列表项之间空一行会被 Markdown 认成
		// 两条列表，编号从 1 重新开始，于是 Markdown 里的序号与幻灯片里的对不上。
		s.flushList()
	}
	if s.opt.Anchors {
		fmt.Fprintf(s.b, "<!--s:%d.p:%d-->", s.slideNo, idx)
	}
	if s.kind == "title" {
		fmt.Fprintf(s.b, "### %s\n\n", inline)
		return
	}
	if marker == "" {
		fmt.Fprintf(s.b, "%s%s\n\n", strings.Repeat("  ", depth), inline)
		return
	}
	fmt.Fprintf(s.b, "%s%s%s\n", strings.Repeat("  ", depth), marker, inline)
	s.after = true
}

// flushList 列表组结束：Markdown 里连着写的列表项与下一个块之间必须空一行，
// 否则下一块会被认成同一枚列表的延续。
func (s *pptxSlide) flushList() {
	if s.after {
		s.b.WriteString("\n")
		s.after = false
	}
}

// marker 该段的列表记号。
//
// 没有 bu* 时按项目符号处理：正文占位符的默认样式带符号。
// 反过来 buNone 是显式「不要符号」，写成 "- " 会让一段普通正文变成列表项，
// 而 Markdown 写回时它就真的成了列表。
func (s *pptxSlide) marker(p *ooxml.Node) string {
	pPr := p.FirstChild("pPr")
	if pPr == nil {
		return "- "
	}
	if pPr.FirstChild("buNone") != nil {
		return ""
	}
	lvl := pptxLevel(pPr.Attr("lvl"))
	if auto := pPr.FirstChild("buAutoNum"); auto != nil {
		s.autoNum[lvl]++
		return itoaLocal(s.autoNum[lvl]) + ". "
	}
	return "- "
}

// pptxInlineText 一段的全部文字，带粗体/斜体记号。
//
// 记号只加在 a:r 的渲染上，不进改写侧的「整段当前文本」（那边是纯 a:t 拼接）。
// 这是段内格式在 Markdown 里的唯一可见形态，也是工具层要求按 run 级锚点改的理由。
func pptxInlineText(p *ooxml.Node) string {
	var b strings.Builder
	pptxRuns(p, func(t string, bold, ital bool) {
		if t == "" {
			return
		}
		if bold {
			t = "**" + t + "**"
		}
		if ital {
			t = "*" + t + "*"
		}
		b.WriteString(t)
	})
	return b.String()
}

// pptxRuns 按文档顺序回调段落里每个 a:t 的文字与其样式开关。
//
// a:br 不落字符：改写侧的 a:t 序列同样没有它，两侧口径必须一致，
// 否则按读出来的样子抄 OldText 会被判成过期。
// 开关自里向外叠加：run 上的 a:rPr 优先，其次段落默认 a:pPr/a:defRPr。
func pptxRuns(p *ooxml.Node, fn func(t string, bold, ital bool)) {
	var walk func(*ooxml.Node, bool, bool)
	walk = func(cur *ooxml.Node, bold, ital bool) {
		for _, c := range cur.Children {
			switch c.Local {
			case "t":
				fn(c.Text, bold, ital)
				continue
			case "r":
				pr := c.FirstChild("rPr")
				walk(c, bold || pptxOn(pr.Attr("b")), ital || pptxOn(pr.Attr("i")))
				continue
			case "rPr", "endParaRPr", "extLst":
				continue
			case "pPr":
				d := c.FirstChild("defRPr")
				walk(c, bold || pptxOn(d.Attr("b")), ital || pptxOn(d.Attr("i")))
				continue
			}
			walk(c, bold, ital)
		}
	}
	walk(p, false, false)
}

// pptxOn DrawingML 的开关属性：缺省或 "0"/"false"/"none" 为关，其余为开。
func pptxOn(v string) bool {
	switch strings.TrimSpace(strings.ToLower(v)) {
	case "", "0", "false", "none", "off":
		return false
	}
	return true
}

func pptxLevel(attr string) int {
	n, err := strconv.Atoi(strings.TrimSpace(attr))
	if err != nil || n < 0 {
		return 0
	}
	if n > maxListDepth {
		return maxListDepth
	}
	return n
}

// pptxPlaceholderKind 占位符的文字身份。
//
// ph 挂在 nvSpPr/nvPr 下，不在 nvSpPr 的直接子级里——写成两层 FirstChild 会恒为 nil，
// 于是标题也挂上列表符号，而标题根本没有符号，读出来就成了「这页标题是个列表项」。
func pptxPlaceholderKind(sp *ooxml.Node) string {
	ph := sp.FirstChild("nvSpPr").FirstChild("nvPr").FirstChild("ph")
	if ph == nil {
		return "body"
	}
	switch ph.Attr("type") {
	case "title", "ctrTitle":
		return "title"
	case "dt", "ftr", "sldNum":
		return "meta"
	}
	return "body"
}

// table 一张 DrawingML 表格 → pipe table，首行为表头。
//
// 单元格段落不领锚点（pptxParagraphNodes 在 tbl 处停住），所以这里的文字改不到，
// 由 Read 里那条 warning 明说。
func (s *pptxSlide) table(tbl *ooxml.Node) {
	var rows [][]string
	width := 0
	for _, tr := range tbl.All("tr") {
		var cells []string
		for _, tc := range tr.All("tc") {
			var parts []string
			for _, p := range pptxParagraphNodes(tc.FirstChild("txBody")) {
				if t := pptxInlineText(p); t != "" {
					parts = append(parts, t)
				}
			}
			cells = append(cells, escapePipe(strings.Join(parts, "<br>")))
			s.tableSaid = true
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
	s.flushList()
	s.b.WriteString("| " + strings.Join(rows[0], " | ") + " |\n")
	s.b.WriteString("|" + strings.Repeat(" --- |", width) + "\n")
	for _, row := range rows[1:] {
		s.b.WriteString("| " + strings.Join(row, " | ") + " |\n")
	}
	s.b.WriteString("\n")
}
