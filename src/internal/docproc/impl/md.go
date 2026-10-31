package impl

import (
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

// mdBlock Markdown 解析后的一个块。三种格式的 Write 都从这份模型出发，
// 于是「Markdown 认什么」只在这里定义一次，各写手不必各自再解析一遍原文。
type mdBlock struct {
	// Kind 块类型：heading / para / list / code / quote / table / toc。
	//
	// toc 是目录记号（单独一行的 [TOC]）落下来的那一格：它不是一段文字，
	// 而是一枚要交给 Word 执行的域，所以从解析起就不许和正文混在一起。
	Kind    string
	Level   int    // heading 级别
	Lang    string // code 语言
	Code    string
	Items   []mdListItem
	Rows    [][]string // table：首行是表头
	Inlines []mdInline
}

// mdListItem 一个列表项。
type mdListItem struct {
	Depth   int
	Ordered bool
	Number  int
	Inlines []mdInline
}

// mdInline 一段内联文本与其样式。
type mdInline struct {
	Text   string
	Bold   bool
	Italic bool
	Code   bool
	Strike bool
	Link   string
	// Image 非空时 Text 是替代文字、Image 是资源路径。
	Image string
}

// TocBlockKind 目录记号那一格的块类型名，以及触发它的字面记号。
//
// 导出给 docx 写手用（同一包内的两份文件各写一遍会分叉），记号刻意选纯 ASCII：
// 它既不是 Word 会产出的文本，也不含任何会被 Markdown 重新解释的结构。
const (
	TocBlockKind = "toc"
	TocMarker    = "[TOC]"
)

// isTocMarker 这一段是不是「整段就是目录记号」。
//
// 判据取段落的**源码行**，不取解析出来的内联片段。两条实测理由（都在 goldmark 上量过）：
//   - 普通写法 [TOC] 会被拆成 "[" "TOC" "]" 三枚内联节点（它先当链接候选试了一遍），
//     按内联判的话最常见的写法一次也认不出；
//   - 反过来，作者加了转义（想让这四个字符只当字面文本）时内联却是完整的一枚，
//     按内联判正好认反——那是把「明确不要目录」读成了「要目录」。
// 按源码判就不必猜：源码逐字等于记号才算，被反引号包住、被转义、或夹在句子里的都不沾。
func isTocMarker(v *ast.Paragraph, src []byte) bool {
	ls := v.Lines()
	var sb strings.Builder
	for i := 0; i < ls.Len(); i++ {
		se := ls.At(i)
		sb.Write(se.Value(src))
	}
	return strings.TrimSpace(sb.String()) == TocMarker
}

// parseMarkdown 把 Markdown 拆成块序列。
//
// 表格扩展必须开：读取侧产出 pipe table，不开的话「读出来的 md 再写回去」
// 会在表格这里断掉，而断掉的表现是表格整块消失——静默丢数据里最难查的一种。
func parseMarkdown(src string) []mdBlock {
	md := goldmark.New(
		goldmark.WithExtensions(extension.Table, extension.TaskList, extension.Strikethrough),
		goldmark.WithParserOptions(parser.WithAutoHeadingID()),
	)
	doc := md.Parser().Parse(text.NewReader([]byte(src)))
	var out []mdBlock
	for n := doc.FirstChild(); n != nil; n = n.NextSibling() {
		if b, ok := toBlock(n, []byte(src)); ok {
			out = append(out, b)
		}
	}
	return out
}

func toBlock(n ast.Node, src []byte) (mdBlock, bool) {
	switch v := n.(type) {
	case *ast.Heading:
		return mdBlock{Kind: "heading", Level: v.Level, Inlines: inlineNodes(v, src)}, true
	case *ast.Paragraph:
		// 目录记号必须**整段就是它**才算（判据见 isTocMarker）：转义写法、包成代码的写法、
		// 以及句子里顺带提到这四个字符，都落不到这一格里——那三种都是作者明说要的是字面文本。
		if isTocMarker(v, src) {
			return mdBlock{Kind: TocBlockKind}, true
		}
		return mdBlock{Kind: "para", Inlines: inlineNodes(v, src)}, true
	case *ast.CodeBlock:
		return mdBlock{Kind: "code", Code: segmentsText(v.Lines(), src)}, true
	case *ast.FencedCodeBlock:
		return mdBlock{Kind: "code", Lang: string(v.Language(src)), Code: segmentsText(v.Lines(), src)}, true
	case *ast.Blockquote:
		return mdBlock{Kind: "quote", Inlines: quoteInline(v, src)}, true
	case *ast.List:
		return mdBlock{Kind: "list", Items: listItems(v, src)}, true
	case *extast.Table:
		return mdBlock{Kind: "table", Rows: tableRows(v, src)}, true
	}
	return mdBlock{}, false
}

// segmentsText 取一个块的全部原始文本。
func segmentsText(segs *text.Segments, src []byte) string {
	var b strings.Builder
	for i := 0; i < segs.Len(); i++ {
		seg := segs.At(i)
		b.Write(seg.Value(src))
	}
	return strings.TrimRight(b.String(), "\n")
}

func quoteInline(v *ast.Blockquote, src []byte) []mdInline {
	var out []mdInline
	for c := v.FirstChild(); c != nil; c = c.NextSibling() {
		out = append(out, inlineNodes(c, src)...)
	}
	return out
}

// inlineNodes 递归收内联样式。样式作为参数往下传而不是用闭包变量翻开关：
// 嵌套同种强调（**粗 *粗+斜* 粗**）在翻开关的写法下会在内层结束时把外层一起关掉。
func inlineNodes(parent ast.Node, src []byte) []mdInline {
	var out []mdInline
	var walk func(ast.Node, mdInline)
	walk = func(cur ast.Node, st mdInline) {
		switch v := cur.(type) {
		case *ast.Emphasis:
			next := st
			if v.Level >= 2 {
				next.Bold = true
			} else {
				next.Italic = !next.Italic
			}
			walkChildren(v, next, walk)
			return
		case *ast.CodeSpan:
			n := st
			n.Code = true
			walkChildren(v, n, walk)
			return
		case *extast.Strikethrough:
			n := st
			n.Strike = true
			walkChildren(v, n, walk)
			return
		case *ast.Link:
			n := st
			n.Link = string(v.Destination)
			walkChildren(v, n, walk)
			return
		case *ast.Image:
			out = append(out, mdInline{Image: string(v.Destination),
				Text: strings.TrimSpace(plainText(v, src))})
			return
		case *ast.Text:
			if t := string(v.Segment.Value(src)); t != "" {
				s := st
				s.Text = t
				out = append(out, s)
			}
			if v.SoftLineBreak() || v.HardLineBreak() {
				out = append(out, mdInline{Text: "\n"})
			}
			return
		case *extast.TaskCheckBox:
			box := "☐ "
			if v.IsChecked {
				box = "☑ "
			}
			s := st
			s.Text = box
			out = append(out, s)
			return
		}
		walkChildren(cur, st, walk)
	}
	walkChildren(parent, mdInline{}, walk)
	return out
}

func walkChildren(n ast.Node, st mdInline, walk func(ast.Node, mdInline)) {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		walk(c, st)
	}
}

func listItems(v *ast.List, src []byte) []mdListItem {
	var out []mdListItem
	i := 0
	for c := v.FirstChild(); c != nil; c = c.NextSibling() {
		it, ok := c.(*ast.ListItem)
		if !ok {
			continue
		}
		i++
		number := 0
		if v.IsOrdered() {
			number = v.Start + i - 1
		}
		out = append(out, mdListItem{
			Depth:   listDepth(v),
			Ordered: v.IsOrdered(),
			Number:  number,
			Inlines: inlineNodes(it, src),
		})
	}
	return out
}

// listDepth 这层列表外面套了几层列表。
func listDepth(l *ast.List) int {
	d := 0
	for p := l.Parent(); p != nil; p = p.Parent() {
		if _, ok := p.(*ast.List); ok {
			d++
		}
	}
	return d
}

// tableRows GFM 表格的 children 形状：表头那枚是 TableHeader，正文每行是 TableRow。
//
// goldmark 的 NewTableHeader 把外面那层 TableRow **拆掉了**——TableHeader 的直接子节点
// 是若干 TableCell。所以按「TableHeader 里找 TableRow」去收表头会一行都收不到，
// 表头整行静默消失，回写成 Word 时列名就没了。
func tableRows(v *extast.Table, src []byte) [][]string {
	var rows [][]string
	for c := v.FirstChild(); c != nil; c = c.NextSibling() {
		switch c.(type) {
		case *extast.TableHeader, *extast.TableRow:
			rows = append(rows, tableCells(c, src))
		}
	}
	return rows
}

func tableCells(row ast.Node, src []byte) []string {
	var cells []string
	for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
		if tc, ok := cell.(*extast.TableCell); ok {
			cells = append(cells, strings.TrimSpace(plainText(tc, src)))
		}
	}
	return cells
}

// plainText 子树里的纯文本（表格单元格与图片替代文字用它，样式在这两处一律丢掉）。
func plainText(n ast.Node, src []byte) string {
	var b strings.Builder
	var walk func(ast.Node)
	walk = func(cur ast.Node) {
		if t, ok := cur.(*ast.Text); ok {
			b.Write(t.Segment.Value(src))
			if t.SoftLineBreak() {
				b.WriteString(" ")
			}
			return
		}
		for c := cur.FirstChild(); c != nil; c = c.NextSibling() {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}
