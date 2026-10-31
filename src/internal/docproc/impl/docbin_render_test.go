package impl

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc/docbin"
	"github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// 这一份是 .doc 渲染那一边的白盒判据：直接从内存里的 docbin.Doc 驱动 docRenderer。
//
// 为什么不能只靠 docbin 包里的合成夹具：那些夹具钉的是「字节 → 段落序列」那一段，
// 而「扁平段落序列 → Markdown 的行列形状」这条还原链（表格、合并补格、嵌套降级、上限）
// 只有引擎这边能判。为什么不走 Read 而要走 render：真机 .doc 不在仓库里，
// 那条链在 CI 上是跳过的（TestDocEngineOnARealDoc 需要环境变量），
// 也就是说这些形状今天没有任何会跑的判据。
//
// 期望值全部是**当前实现吐出来的字符串**，逐条对着 mdSink 与各 render 分支核过形状，
// 不是从规范复述来的；改形状时这里会红，那正是想要的反应。

// renderDocbin 驱动与 Read 同一条渲染链，只是段落序列来自内存。
func renderDocbin(t *testing.T, d *docbin.Doc, o spi.ReadOptions) *spi.ReadResult {
	t.Helper()
	e, ok := NewDocEngine().(*docEngine)
	if !ok {
		t.Fatal("NewDocEngine 返回的不是 *docEngine，render 这一步没法从测试驱动")
	}
	return e.render(d, o)
}

// para 造一段只有文字的段落，其余字段由调用方按需填。
func para(text string) docbin.Para {
	return docbin.Para{Runs: []docbin.Run{{Text: text}}}
}

func docWith(paras ...docbin.Para) *docbin.Doc {
	return &docbin.Doc{Paras: paras}
}

// TestDocbinTableFromFlatMarks 表格的行列从**段落标记**还原：首行当表头、行宽补齐、
// 单元格里的竖线必须转义，否则整张表在 Markdown 渲染器里散架。
func TestDocbinTableFromFlatMarks(t *testing.T) {
	d := docWith(
		withMark(para("表头甲"), func(p *docbin.Para) { p.InTable, p.CellMark = true, true }),
		withMark(para("表头乙"), func(p *docbin.Para) { p.InTable, p.CellMark, p.RowEnd = true, true, true }),
		withMark(para("含|竖线的一格"), func(p *docbin.Para) { p.InTable, p.CellMark, p.RowEnd = true, true, true }),
		para("表外的段落"),
	)
	res := renderDocbin(t, d, spi.ReadOptions{Anchors: true})

	want := "| <!--p:0-->表头甲 | <!--p:1-->表头乙 |\n" +
		"| --- | --- |\n" +
		"| <!--p:2-->含\\|竖线的一格 |  |\n" +
		"\n" +
		"<!--p:3-->表外的段落\n"
	if res.Markdown != want {
		t.Errorf("表格形状不对\n实得:\n%s\n期望:\n%s", res.Markdown, want)
	}
	// 单元格里的段落同样领号：表格里少领一个号，其后每个 p:N 都错位一格，
	// 而错位后的锚点看着完全正常（只是指向别的段落）。锚点尺子复用包里的 anchorRe。
	if hits := anchorRe.FindAllString(res.Markdown, -1); len(hits) != len(d.Paras) {
		t.Errorf("锚点 %d 枚，段落 %d 段：两者必须逐一对上（%q）", len(hits), len(d.Paras), res.Markdown)
	}
	if res.Meta.Blocks != 2 {
		t.Errorf("块数=%d，应为 2（一张表算一块 + 表外一段）", res.Meta.Blocks)
	}
}

// TestDocbinTableKeepsRowWithoutEndMark 畸形表格的收尾：最后一行没有行末标记（甚至没有格末标记）时，
// 残留的那一格与那段文字仍要落进表。丢掉这一路的表现是「表格里少了一行」，
// 而 Markdown 看着本来就这么少——那是最难发现的一类丢数据。
func TestDocbinTableKeepsRowWithoutEndMark(t *testing.T) {
	d := docWith(
		withMark(para("甲"), func(p *docbin.Para) { p.InTable, p.CellMark, p.RowEnd = true, true, true }),
		withMark(para("乙"), func(p *docbin.Para) { p.InTable = true }),
	)
	res := renderDocbin(t, d, spi.ReadOptions{})
	want := "| 甲 |\n| --- |\n| 乙 |\n"
	if res.Markdown != want {
		t.Errorf("缺行末标记的那一行没落进表\n实得:\n%s\n期望:\n%s", res.Markdown, want)
	}
	if res.Meta.Blocks != 1 {
		t.Errorf("块数=%d，应为 1（残留那格不该另立一块）", res.Meta.Blocks)
	}
}

// TestDocbinTableCellFoldAndMerge 三件还原细节：同格多段用 <br> 相连、
// 嵌套表格（Depth>=2）里的段落并进所在格而不另开行、横向合并补出来的空格让列号对得上。
func TestDocbinTableCellFoldAndMerge(t *testing.T) {
	d := docWith(
		withMark(para("甲"), func(p *docbin.Para) {
			p.InTable, p.CellMark, p.Merges = true, true, []docbin.Merge{{First: 0, Lim: 2}}
		}),
		withMark(para("乙"), func(p *docbin.Para) { p.InTable, p.CellMark, p.RowEnd = true, true, true }),
		// 第二行第一格：两段同属一格（前一段不带格末标记）。
		withMark(para("上半"), func(p *docbin.Para) { p.InTable = true }),
		withMark(para("下半"), func(p *docbin.Para) { p.InTable, p.CellMark = true, true }),
		// 嵌套表格里的段落：不另开行也不另开格。
		withMark(para("嵌套"), func(p *docbin.Para) { p.InTable, p.CellMark, p.Depth = true, true, 2 }),
		withMark(para("丙"), func(p *docbin.Para) { p.InTable, p.CellMark, p.RowEnd = true, true, true }),
	)
	res := renderDocbin(t, d, spi.ReadOptions{})

	want := "| 甲 |  | 乙 |\n" +
		"| --- | --- | --- |\n" +
		"| 上半<br>下半 | 嵌套<br>丙 |  |\n"
	if !strings.HasPrefix(res.Markdown, want) {
		t.Errorf("还原出的表形状不对\n实得:\n%s\n期望以这些行开头:\n%s", res.Markdown, want)
	}
	// 一张两行的表在 Markdown 里就是三行（表头 + 分隔行 + 数据行）：
	// 多出任何一行都说明嵌套段落另开了行，或者合并补出来的空格没落在格子里。
	if got := strings.Count(strings.TrimRight(res.Markdown, "\n"), "\n"); got != 2 {
		t.Errorf("表的行数=%d，应为 2 换行（三行文本），实得:\n%s", got, res.Markdown)
	}
	if !hasWarning(res, "1 处横向合并") {
		t.Errorf("合并必须点名数量，warnings=%q", res.Meta.Warnings)
	}
}

// TestDocbinListIndentAndInstanceBreak 列表：缩进按层级、换列表实例必须空一行、
// 列表后紧跟的普通段落也必须空一行（否则 Markdown 把它认成上一项的延续内容）。
func TestDocbinListIndentAndInstanceBreak(t *testing.T) {
	d := docWith(
		withMark(para("甲"), func(p *docbin.Para) { p.ListID = 1 }),
		withMark(para("乙"), func(p *docbin.Para) { p.ListID, p.ListLevel = 1, 2 }),
		withMark(para("丙"), func(p *docbin.Para) { p.ListID = 2 }),
		para("列表之后的普通段落"),
	)
	res := renderDocbin(t, d, spi.ReadOptions{})
	want := "- 甲\n    - 乙\n\n- 丙\n\n列表之后的普通段落\n"
	if res.Markdown != want {
		t.Errorf("列表形状不对\n实得:\n%s\n期望:\n%s", res.Markdown, want)
	}
	// 块数按**实测**扣在 docx 那一边：同一份形状（三枚列表项 + 一段普通段落）在 docx 读出来
	// 也是 7（段落记一块、列表项再记一块）。这里钉的是两族同一条计数口径，
	// 不是「4 才是对的」——上限的预算按同一把尺子花，两族才不会一边截在列表里、一边截在列表外。
	if res.Meta.Blocks != 7 {
		t.Errorf("块数=%d，应为 7", res.Meta.Blocks)
	}
	same := writeDocx(t, "- 甲\n- 乙\n- 丙\n\n列表之后的普通段落\n")
	dx, err := NewDocxEngine().Read(same, spi.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if dx.Meta.Blocks != res.Meta.Blocks {
		t.Errorf("同样的列表形状 docx 记 %d 块、.doc 记 %d 块：两族必须同一条计数口径", dx.Meta.Blocks, res.Meta.Blocks)
	}
	// 层级夹住：sprmPIlvl 可以给出比 Markdown 能画的更深的层级，夹到 maxListDepth。
	deep := renderDocbin(t, docWith(withMark(para("过深"), func(p *docbin.Para) {
		p.ListID, p.ListLevel = 1, maxListDepth+3
	})), spi.ReadOptions{})
	if !strings.HasPrefix(deep.Markdown, strings.Repeat("  ", maxListDepth)+"- 过深") {
		t.Errorf("深层级应夹到 maxListDepth=%d，实得 %q", maxListDepth, deep.Markdown)
	}
}

// TestDocbinHeadingJudgesMarkBeforeStyle 标题判据的顺序：段落标记上的大纲级别赢过样式链上的级别，
// 而级别 8 是**正文级**——它只说「这段不进大纲」，不否决样式那一条判据（与 docx 里样式自己
// 设了正文级、名字却叫「标题 1」仍算标题同一条理由）。样式没带级别时顺 basedOn 一跳。
func TestDocbinHeadingJudgesMarkBeforeStyle(t *testing.T) {
	d := &docbin.Doc{
		Styles: []docbin.StyleEntry{
			{Name: "正文", Type: "paragraph", HasOutline: true, OutlineLvl: 8},
			{Name: "章标题", Type: "paragraph", BasedOn: "标题 2"},
			{Name: "标题 2", Type: "paragraph", HasOutline: true, OutlineLvl: 1},
		},
		Paras: []docbin.Para{
			withMark(para("标记说了算"), func(p *docbin.Para) {
				p.StyleName, p.HasOutline, p.OutlineLvl = "正文", true, 0
			}),
			{Runs: []docbin.Run{{Text: "样式是正文级，不算标题"}}, StyleName: "正文"},
			{Runs: []docbin.Run{{Text: "顺着 basedOn 找到标题 2"}}, StyleName: "章标题"},
			withMark(para("标记是正文级但样式是标题"), func(p *docbin.Para) {
				p.StyleName, p.HasOutline, p.OutlineLvl = "标题 2", true, 8
			}),
		},
	}
	res := renderDocbin(t, d, spi.ReadOptions{})
	want := "# 标记说了算\n\n样式是正文级，不算标题\n\n## 顺着 basedOn 找到标题 2\n\n## 标记是正文级但样式是标题\n"
	if res.Markdown != want {
		t.Errorf("标题判据不对\n实得:\n%s\n期望:\n%s", res.Markdown, want)
	}
}

// TestDocbinCodeQuoteAndSection 代码样式共用一个围栏（一段一围栏会把十行代码切成十块）、
// 围栏在正文结束时必须合上、引用用 >、节结束标记落成 ---。
func TestDocbinCodeQuoteAndSection(t *testing.T) {
	st := []docbin.StyleEntry{{Name: "代码"}, {Name: "引用"}}
	d := &docbin.Doc{
		Styles: st,
		Paras: []docbin.Para{
			{Runs: []docbin.Run{{Text: "第一行代码"}}, StyleName: "代码"},
			{Runs: []docbin.Run{{Text: "第二行代码"}}, StyleName: "代码"},
			{Runs: []docbin.Run{{Text: "一句引用"}}, StyleName: "引用"},
			withMark(para("本节到此结束"), func(p *docbin.Para) { p.SectionEnd = true }),
		},
	}
	res := renderDocbin(t, d, spi.ReadOptions{})
	// 段落自己那两行空行 + 分隔线前面那一行是 docx 那一路的同一个 writer 形状
	// （sectionBreak 落的字面量两族共用），多出来的那行空行不是这里的锅。
	want := "```\n第一行代码\n第二行代码\n```\n\n> 一句引用\n\n本节到此结束\n\n\n---\n"
	if res.Markdown != want {
		t.Errorf("代码/引用/分隔线形状不对\n实得:\n%s\n期望:\n%s", res.Markdown, want)
	}

	// 正文以代码样式收尾：围栏必须合上，否则 Markdown 里后面什么都没有也被吞进代码块。
	end := renderDocbin(t, &docbin.Doc{Styles: st,
		Paras: []docbin.Para{{Runs: []docbin.Run{{Text: "只剩代码"}}, StyleName: "代码"}}}, spi.ReadOptions{})
	if !strings.HasSuffix(end.Markdown, "```\n") {
		t.Errorf("收尾没合上围栏：%q", end.Markdown)
	}
}

// TestDocbinMaxBlocksStopsTheTablePath 上限必须也在表格入口收一次：
// 一张表只记一块，段内不判上限，不在这儿收住的话一张千行的表会整张越过上限落进预览页。
func TestDocbinMaxBlocksStopsTheTablePath(t *testing.T) {
	var paras []docbin.Para
	paras = append(paras, para("第一块"))
	for i := 0; i < 200; i++ {
		paras = append(paras, withMark(para("格"), func(p *docbin.Para) {
			p.InTable, p.CellMark, p.RowEnd = true, true, i%2 == 1
		}))
	}
	res := renderDocbin(t, docWith(paras...), spi.ReadOptions{MaxBlocks: 1})
	if strings.Contains(res.Markdown, "|") {
		t.Errorf("上限=1 时表格整张被输出了：%q", res.Markdown)
	}
	if res.Meta.Blocks != 1 {
		t.Errorf("块数=%d，应恰好等于上限 1", res.Meta.Blocks)
	}
	if !hasWarning(res, "max_blocks=1") || !hasWarning(res, "p:1") {
		t.Errorf("截断必须点名从哪一块起没输出，warnings=%q", res.Meta.Warnings)
	}
}

// TestDocbinMaxBlocksGateSameShapeInDocx docx 那一路同一条闸：两族共用 mdSink，
// 上限在一个入口生效、另一个入口漏掉整张表，就是「同一份内容在两个入口形状不一样」。
func TestDocbinMaxBlocksGateSameShapeInDocx(t *testing.T) {
	md := "第一段\n\n| 名称 | 数量 |\n| --- | --- |\n| 苹果 | 3 |\n| 梨 | 5 |\n"
	path := writeDocx(t, md)
	res, err := NewDocxEngine().Read(path, spi.ReadOptions{MaxBlocks: 1})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Markdown, "|") {
		t.Errorf("docx 那边上限=1 时表格仍被整张输出：%q", res.Markdown)
	}
	if res.Meta.Blocks != 1 {
		t.Errorf("docx 块数=%d，应恰好等于上限 1", res.Meta.Blocks)
	}
	if !hasWarning(res, "max_blocks=1") {
		t.Errorf("截断必须点名，warnings=%q", res.Meta.Warnings)
	}
}

// TestDocbinInlineEmphasisLinkAndMono 内联形状：相邻同样式必须先并再包标记
// （逐片加粗产出的是 **重****要** 那种碎片）、链接单独成段不被并进外层、
// 等宽字体判据与 docx 同一个出处（monoFont）。
func TestDocbinInlineEmphasisLinkAndMono(t *testing.T) {
	d := docWith(docbin.Para{Runs: []docbin.Run{
		{Text: "重要", Bold: true},
		{Text: "提示", Bold: true},
		{Text: "普通"},
		{Text: "点我", Link: "https://example.com/a"},
		{Text: "npm install", Font: "Consolas"},
	}})
	res := renderDocbin(t, d, spi.ReadOptions{})
	want := "**重要提示**普通[点我](https://example.com/a)`npm install`\n"
	if res.Markdown != want {
		t.Errorf("内联形状不对\n实得 %q\n期望 %q", res.Markdown, want)
	}
	if strings.Contains(res.Markdown, "****重要") || strings.Count(res.Markdown, "**") != 2 {
		t.Errorf("粗体被切成碎片了：%q", res.Markdown)
	}
}

// withMark 造夹具用的写法糖：改一段的几个标记字段。
func withMark(p docbin.Para, set func(*docbin.Para)) docbin.Para {
	set(&p)
	return p
}
