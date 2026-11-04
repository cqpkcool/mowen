// 契约：接口分层、操作形状、读数结构与哨兵错误。
//
// 定位记法不在这里另立一份：解析走 docproc/spi.ParseBlockAnchor，
// 「哪个元素算一块」走 docproc/ooxml.WordBlocks。理由很硬：doc_read 报给模型的锚点与
// wordproc 落盘时数的锚点只要差一段，改写就会打到隔壁段落上，
// 而它自己不报错、文件照样能打开，用户只会看见「改错了另一段」。
// 本包只额外提供 ParseAnchor——把同一枚锚点解析成下面那个带行内偏移的 Target。
package spi

import (
	"errors"
	"fmt"

	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// 哨兵错误。调用方靠 errors.Is 分流，各族的话术不同，不能混成一个「失败」。
var (
	// ErrUnsupportedExt 这个扩展名不归本模块管（只有 .docx 有可寻址的版式）。
	ErrUnsupportedExt = dpi.ErrUnsupportedExt
	// ErrTargetNotFound 锚点在当前文档里不存在（文档被换过，或序号算错）。
	ErrTargetNotFound = dpi.ErrAnchorNotFound
	// ErrTargetStale 锚点在，但当前文字与 old_text 不符——文档已被别处改过。
	// 拒改而不是照改：定点改写没有结构可校验，文本不符就是唯一的安全边界。
	ErrTargetStale = dpi.ErrAnchorStale
	// ErrNothingToApply 补丁里一个字段都没给。当场说清楚，
	// 而不是产出一份「时间戳变了、内容一个字节没变」的文档。
	ErrNothingToApply = errors.New("wordproc: 本次操作没有给出任何要改的字段")
	// ErrNoSection 文档里没有 w:sectPr。没有节就没有页面，页面设置无处可写。
	ErrNoSection = errors.New("wordproc: 该文档没有节（w:sectPr），无法设定页面")
	// ErrStyleNotFound 指定的样式 id 不在 styles.xml 里。
	// 不自动新建：套用一条不存在的样式在 Word 里会静默回落到 Normal，
	// 模型看到「设置成功」而用户看到「没变」。
	ErrStyleNotFound = errors.New("wordproc: 指定的样式不在该文档的样式表里")
)

// TextEdit 换掉一处文字。Anchor 支持 p:N（整段合并进一个 run）与 p:N.r:M（只动那个 run）。
type TextEdit struct {
	Anchor  string
	OldText string // 空＝不校验；非空则当前文字必须逐字相等
	NewText string
}

// ParaInsert 在某个锚点的前或后插一段。
//
// 段落序号会因插入而整体后移，所以这一批全部按**插入前**的编号定位，
// 落地时由字节拼接从后往前应用——顺序写反了就会把第 6 段插进第 3 段的位置。
type ParaInsert struct {
	Anchor string
	Before bool // true＝插在该段之前；false＝之后
	Text   string
	Para   *ParaPatch
	Char   *CharPatch
	Break  string // ""/line/page/column：段前先来一次换页，等价于分节的最小形状
}

// StructRequest 一次结构编辑。
type EditRequest struct {
	Texts   []TextEdit
	Inserts []ParaInsert
	Deletes []ParaDelete
}

// ParaDelete 删整段。OldText 同样是不校验即空操作的保险。
type ParaDelete struct {
	Anchor  string
	OldText string
}

// CharEdit 给一处文字套字符格式。Anchor 带 .r: 只动那个 run，不带就动整段所有 run。
type CharEdit struct {
	Anchor string
	Patch  CharPatch
}

// ParaEdit 给一段（或一段到另一段）套段落格式。
// Through 为空＝只动 Anchor 那一段；带 Through 就是闭区间，两端都含。
type ParaEdit struct {
	Anchor  string
	Through string
	Patch   ParaPatch
}

// FormatRequest 一次格式改动：字符与段落两族合在一趟读写里。
type FormatRequest struct {
	Chars []CharEdit
	Paras []ParaEdit
}

// DefaultsPatch 文档默认值（styles.xml 的 w:docDefaults）。
// 这是「一次改整篇」最便宜的一条路：没有 pPr 的段落全部跟着动。
type DefaultsPatch struct {
	Char CharPatch
	Para ParaPatch
}

// TypesetRequest 一次排版操作。
//
// Section 是要改的节序号，-1 表示最后一节（一份普通文档就只有一节）。
// 中间节的 sectPr 住在该节最后一段的 w:pPr 里，不是文件末尾——
// 把这个位置搞错，页面设置就会只作用于文档最后一段。
type TypesetRequest struct {
	Section  int
	Page     *PagePatch
	Defaults *DefaultsPatch
	Styles   []StyleDef
}

// Report 逐条判决。跳过的必须带原因，且不静默。
type Report struct {
	Applied  []string
	Skipped  []SkippedOp
	Warnings []string
	// Sections/Styles 等背景事实，供调用方回执里说明「改了哪一节」。
	Notes []string
}

// SkippedOp 一条没落地的操作。
type SkippedOp struct {
	Anchor string
	Reason string
}

func (r *Report) Apply(anchor string) { r.Applied = append(r.Applied, anchor) }

func (r *Report) Skip(anchor, reason string) {
	r.Skipped = append(r.Skipped, SkippedOp{Anchor: anchor, Reason: reason})
}

func (r *Report) Warn(f string, args ...any) {
	r.Warnings = append(r.Warnings, fmt.Sprintf(f, args...))
}

// Note 记一条背景事实（不是警告，也不是判决）。
func (r *Report) Note(f string, args ...any) {
	r.Notes = append(r.Notes, fmt.Sprintf(f, args...))
}

// PageSetup 一节解析后的版面读数（磅）。写侧的读者：写进去的数能不能原样读回来，
// 是这里唯一能自动化验证的形状。
type PageSetup struct {
	PageWPt            float64
	PageHPt            float64
	Landscape          bool
	MarginTopPt        float64
	MarginRightPt      float64
	MarginBottomPt     float64
	MarginLeftPt       float64
	GutterPt           float64
	HeaderPt           float64
	FooterPt           float64
	ColumnCount        int
	ColumnSpacePt      float64
	ColumnSep          bool
	SectionStart       string
	PageNumStart       int
	PageNumFmt         string
	VerticalAlign      string
	TitlePage          bool
	HasDocGrid         bool
	DocGridType        string
	DocGridLinePitchPt float64
	DocGridCharSpace   int
}

// TextWidthPt 版心宽度：左右边距加装订线之后的可用宽度。
// 分栏时单栏宽要靠它算，所以这个数是「缩进超没超界」的第一依据。
func (p PageSetup) TextWidthPt() float64 {
	w := p.PageWPt - p.MarginLeftPt - p.MarginRightPt - p.GutterPt
	if w < 0 {
		return 0
	}
	return w
}

// TextHeightPt 版心高度。上下边距之和超过页高时回 0 并让调用方去警告，
// 而不是回一个负数——负数一路乘进 CSS 就是一片空白页。
func (p PageSetup) TextHeightPt() float64 {
	h := p.PageHPt - p.MarginTopPt - p.MarginBottomPt
	if h < 0 {
		return 0
	}
	return h
}

// CharLayout 一个 run 的字符读数。
type CharLayout struct {
	Anchor       string
	Extent       int
	Text         string
	Font         string
	FontEastAsia string
	SizePt       float64
	Bold         bool
	Italic       bool
	Strike       bool
	Underline    string
	Color        string
	Highlight    string
	VertAlign    string
	// Shade 是 w:rPr/w:shd@fill 那枚**任意色**的字符底纹（六位十六进制，不带 #；空＝文件没说）。
	// 它和 Highlight 是两枚不同的东西：highlight 只能从 Word 那 16 枚具名色里挑，
	// 而 w:shd 写的是任意色号——中文模板常用后者，只读前者的话那一层底色在预览里凭空消失。
	// 只认实色（口径见 wml.ShadeFill）；样式表那一层写的底纹不参与，笔数由 Layout 的聚合警告说。
	Shade string
	// Href 只装关系表里 TargetMode="External" 的那类目标。
	// 段内书签（w:anchor）**故意不进这一位**：预览页没有书签宿主，href="#x" 是一条点了不动的死链，
	// 把死链画成蓝色下划线文字，比画成普通文字更骗人。缺席的条数由 Layout 那条聚合警告说明。
	Href string
	// Cmt 这一段文字被哪几枚批注的范围盖住（**root id**，按锚点起点次序；空＝没被批注）。
	//
	// 为什么存 id 而不存正文：正文与作者住在批注部件里，一份文档里同一枚批注可以盖住几十枚 run，
	// 把文字抄进每一枚 run 就是把同一份事实存几十遍——而它一旦与 comments.xml 分叉，
	// 高亮与气泡就会各说一套。参考侧同样是「坐标侧只带 comment_id、文本侧按 id 关联」
	// （crates/doc-core/src/session.rs:3249-3254 那句「两者用 comment_id 关联，调用方自行拼装」）。
	//
	// 为什么是 root id：Word 的回复与父批注共用锚点区间的形状，参考侧在拼装那一步
	// 就把命中里的回复 id 映射回根 id 并按根去重（crates/slint-shell/src/main.rs:2583-2597），
	// 这一位沿用同一个归法，出口因此不需要再造第二次去重。
	Cmt []string
}

// ImageLayout 段内一张图的读数。图本身不进这里——那属于一次渲染的产物，
// 而读数是给回执与预览共用的那份事实，把 base64 塞进契约等于让每个读者都背一份字节。
type ImageLayout struct {
	// BeforeRun 这张图插在第几个 run 之前（len(Runs)＝挂在段尾）。
	// 判据是**字节偏移**：图与 run 同源于一次 Scan，所以这个先后就是文件里的先后。
	BeforeRun int
	// Part 包内路径（word/media/image1.png）。空＝正文写了 r:id 但关系表里查不到目标。
	Part string
	// Name wp:docPr 的 w:name（Word 里那枚「图片 3」或作者写的替代文字），画不进时点名用。
	Name     string
	WidthPt  float64 // wp:extent 的 cx（EMU 换算），0＝文件没写
	HeightPt float64
}

// Border 一枚 OOXML 边框线的文件事实（CT_Border 的一枚）。
// 存原单位而不是 CSS：与 Align/StyleID 同一条理由——spi 记的是文件里写了什么，
// 怎么摊到 CSS 上属于出口那一层，两层各存一遍就要修两处。
type Border struct {
	Val        string  // w:val：single / double / thick / dashed / dotted / none / …（空＝这一边文件没写）
	SzEighthPt float64 // w:sz：单位是 1/8 磅
	Color      string  // w:color：RRGGBB、"auto"、或主题色名
}

// TableCell 表格里的一格。
type TableCell struct {
	From, To int     // 本格自己的段落锚点区间（含嵌套表里的那些段落）
	ColSpan  int     // w:gridSpan，1 起
	Merge    string  // "" / "restart"（跨行起点）/ "continue"（被上一格接管，不该再出 td）
	RowSpan  int     // 本格纵向接管几行（含自己）；1＝没合并
	WidthPt  float64 // w:tcW 且 type＝dxa 时才有值；pct/auto 留 0 并由 ColWidthsPt 那条判据处理
	// Shade 是 w:tcPr/w:shd@fill 那枚格底实色（六位十六进制，不带 #；空＝文件没说）。
	// 表头那几格的底色十有八九就在这儿——不读它，预览里的表格只剩线框。
	Shade                                            string
	BorderTop, BorderBottom, BorderLeft, BorderRight Border
}

// TableRow 一行。
type TableRow struct {
	Cells  []TableCell
	Header bool // w:trPr/w:tblHeader——Word 的「标题行」，不是「第一行」
}

// TableLayout 一张表的结构。嵌套表**单独成一条**（它自己的 From..To 落在宿主格的那段里），
// 于是出口递归走段落序列时自然一层层画出来，不需要第二套嵌套模型。
//
// 单元格边框给的是**已经按内外线补完**的那一份：w:tcBorders 缺哪条边就用 w:tblBorders 的
// insideH/insideV 顶上（Word 正是这么画的），补完之后的缺席才是「文件真没写这条线」。
// 表格级的那两条线因此不进契约——它们在这里只有「补别处」一个用途，留在读数里就是两枚没人读的字段。
//
// RowSpan 也在这层算完而不是留给出口：合并格按「列轨」配对，那份算术要吃整张表的 gridSpan 累计，
// 放在出口里就是让 CSS 那层兼做结构解析——而读数说「这格跨 3 行」和「这格跨几行」是同一件事，
// 只该有一处能算错。
type TableLayout struct {
	From, To int // 本格序列里属于这张表的段落区间（首格的首段到末格的末段）
	Rows     []TableRow
	// ColWidthsPt 是 w:tblGrid 的列轨宽度（磅），Word 自己排版就吃这一串。
	// 空＝文件没写 tblGrid；出口据此决定要不要 <colgroup>，而不是拿首格宽度去猜列宽。
	ColWidthsPt []float64
}

// TabStop 一枚制表位：落点、对齐与前导。
//
// PosPt 的起算点是**版心左缘**（页面左边缘＋左边距），不是该段的缩进位置——这与 Word
// 标尺上的刻度同一根轴，也与 w:tab/@w:pos 的原始单位（twips，从版心左缘起算）同口径。
// 出处：wordcraft crates/layout/src/para.rs:1519-1700 的 next_tab 拿 rp.tabs 里的 pos
// 与「行内当前 x」直接比大小，而那个 x 就是从版心左缘算起的列坐标（行的起点是
// indent_left＋indent_first，而不是 0）。这一条起算点认错就差一枚缩进的量，
// 而症状是「目录的页码没有贴到右边」这种看不出根因的偏移。
type TabStop struct {
	PosPt  float64
	Align  string // left / center / right / end / decimal / bar（表外按 left；end 是 right 的同义写法）
	Leader string // 空 / dot / hyphen / underscore / heavy / middleDot
}

// ParaLayout 一段的段落读数。它是「Word 会怎么显示这一段」：按 ECMA-376 §17.7.2 取层
// （docDefaults → w:pStyle / w:rStyle 的 basedOn 链 → 该段自己的直接格式）叠出来的结果，
// 不是该段 XML 里写了什么——那份稀疏形状由 doc_read 与 word_format 那条路给，
// 两边混起来就会去改一条文件里根本没有的直接属性。
// 「哪一层给的」不单独报，只报样式表整体不参与的那几层（见 Layout 的 Warnings）。
//
// 唯一的例外是 OutlineLevel/HasOutline 这一对：它们只认该段**直接**写的 w:outlineLvl，
// 因为它们是稀疏读数的形状、要递给改格式那一路。导航那一对（下面那两枚）才吃样式链。
type ParaLayout struct {
	Anchor           string
	Kind             string // paragraph / heading / list / tableCell / sectionBreak
	StyleID          string
	Align            string
	IndentLeftPt     float64
	IndentRightPt    float64
	IndentFirstPt    float64
	IndentLeftChars  float64
	IndentFirstChars float64
	Line             *LineSpacing
	SpaceBeforePt    float64
	SpaceAfterPt     float64
	HasSpacing       bool
	KeepNext         bool
	KeepLines        bool
	WidowControl     bool
	OutlineLevel     int
	HasOutline       bool
	// HasNavLevel / NavLevel 这一段在**导航大纲**里的层级（0＝1 级标题…8＝9 级标题）。
	//
	// 与上面那对的区别只有一个，但必须分开写：**这个数是谁写的**。
	// OutlineLevel/HasOutline 只认文件里**直接**写的 w:outlineLvl——那是「改格式」要用的稀疏读数，
	// 与 word_format 的 outline_level 字段同一出处。这一对是「导航面板该把它缩进到第几级」：
	// 直接写了就用直接的；直接没写，就看该段的样式链（w:pStyle 那条加上它 basedOn 的祖先）
	// 声明的 outlineLvl——这一路现在与版式取层是同一条链，所以「导航里是 3 级」与
	// 「画出来是 3 级标题的样子」不会各说一套。
	//
	// 为什么要这一路回退：实测一份中文 Word 文档（.mowen/workspace/WENDANGGUANLI/颖网科技WOS
	// 多媒体系统对接协议.docx）的正文里**一处** w:outlineLvl 都没有——层级全写在样式表里
	// （w:styleId="1" w:name="heading 1" + w:pPr/w:outlineLvl w:val="0"）。
	// 不回退，导航面板在真实文档上永远是空的，而「空面板」与「这份文档没有标题」在界面上长得一样。
	//
	// 反过来也有：直接写了 9（升为正文文本）＝**显式退出大纲**，这时不再回退到样式——
	// 那是作者把某一段从导航里摘出去的唯一写法，回退就等于无视它。
	HasNavLevel bool
	NavLevel    int
	Text        string
	Runs        []CharLayout
	Images      []ImageLayout
	IsTable     bool
	// MarkSizePt 段末标记（w:pPr/w:rPr）的字号，磅。docDefaults 打底、谁都没写按内置缺省补，
	// 与 run 字号同一套补法（补了哪条由 Layout 的警告点名）。空段在画面上那行的「字」
	// 就是这个标记——Word 里空行多高由它说了算，预览的空行高度因此必须跟着它走。
	MarkSizePt float64
	// PageBreakBefore 这一段之前要翻页：该段写了 w:pageBreakBefore，或它的样式链里那条写了。
	// w:val="0" 的显式关闭不算（链上「关掉」同样能盖住祖先的「打开」）。
	PageBreakBefore bool
	// HasPageBreak 段内某个 run 写了 <w:br w:type="page"/>（手工分页符）。
	// 断点在文件里的位置可能在段中间；预览的近似是「整段归到新页那一侧」，
	// br 前没有文字时（Word 自己生成的分页几乎都是这个形状）恰好精确。
	HasPageBreak bool
	// SnapToGridOff 段属性显式写了 w:snapToGrid w:val="0"——这一段不吸行网格。
	// 缺席＝吸（Word 的默认），显式关闭才进读数，与 HasSpacing 同一条「在场标记」口径。
	SnapToGridOff bool
	// TabStops 该段生效的制表位，按 PosPt 升序：docDefaults → 段落样式 basedOn 链 → 该段自己的
	// w:tabs，沿链**累加**而不是覆盖（wordcraft crates/doc/src/resolve.rs:284-288），
	// 同一位置 0.5pt 之内算同一枚，后写的顶掉先写的。
	//
	// w:val="clear" 的那几枚在这里看不到：它的职责是「把链上同位的那一枚撤掉」（Word 的
	// 目录样式自带右制表位，正文段要清掉它就写一枚 clear），撤完它自己就不是落点了。
	//
	// 为什么不进 ParaPatch（与 IndentLeftPt 那几枚不同）：ParaPatch 是**写侧**的可选集，
	// 每一枚字段都要配一枚发射器和一条校验，而「改某段的制表位」不在这条链的需求里。
	// 制表位是只递到预览的一份事实，走自己的类型。
	TabStops []TabStop
	// TabMarks 段内每一枚 <w:tab/> 落在第几个 run 之前，与 ImageLayout.BeforeRun 同一口径。
	// 长度就是段内 tab 字符的个数。两者必须分开：制表位是「可以落到哪儿」（样式链给的、
	// 段内可能一个 tab 都没有），tab 字符才是「真的跳了一次」——预览只有把这两份对上，
	// 才知道该把哪一段文字推到哪一枚位上。
	TabMarks []int
	// 段落边框四边（w:pBdr），叠完样式链的那一份。取值形状与 TableCell 的四边一致：
	// Val=="" 才是「文件没写这条边」，而 w:val="none" 是「写了、且写的是没线」——
	// 画不画由出口那一条 borderVisible 判，不在读数层判（读数要报的是文件里的事实）。
	//
	// 为什么这一族必须进来：**中文模板的页眉底线不住在页眉那一段里**。实测颖网科技WOS
	// 多媒体系统对接协议.docx：word/header1.xml 的段除了 <w:pStyle w:val="a3"/> 一个字没写，
	// 那条 <w:pBdr><w:bottom w:val="single" w:sz="6" w:space="1" w:color="auto"/></w:pBdr>
	// 全在 a3（w:name="header"）那枚样式上。不叠链就永远读不到，预览的每张纸于是少一条
	// 页眉下方的横线——而 Word 的截图里它有。
	// Shade 是 w:pPr/w:shd@fill 那枚段底实色（六位十六进制，不带 #；空＝文件没说）。
	// 只认该段自己写的那一枚：docDefaults 与命名样式那两层的底纹不参与，原因见 wml.ShadeFill。
	Shade string
	// NumMarker 这一段在画面上应该带的那个编号标记（`1.`／`a)`／`•`…，%N 已经换成真数字）。
	// 空＝不画：文件没写 numPr、numId="0"（明说不要编号）、w:numFmt="none"，
	// 或引用解不开（那种情况由 Layout 的警告点名，不在这里沉默）。
	//
	// 为什么它是**读数**而不是前端自己按「第几段」数出来的：同一个列表在 Word 里数几号，
	// 由 w:numId（哪一套计数器）、w:start、w:lvlRestart、w:startOverride 与段落的层级
	// 共同决定，而这些全在 numbering.xml 里；前端只知道 DOM 里谁在谁后面。让出口自己数，
	// 数出来的「第 3 条」会与 Word 报的第 5 条同时出现在两个地方，且没有任何一处会报错。
	// 数数的这一趟在 impl 侧按文档顺序走一遍（docx_numbering.go 的 numWalker）。
	NumMarker string
	// NumSuff 标记与正文之间的那一段连接：tab（缺省）／space／nothing。
	// 出处 ECMA-376 §17.3.2.31。它决定出口给标记多宽的盒子（tab 要顶到左缩进），
	// 所以必须与标记一起递出来，不能让出口猜——猜成 space 的列表每行正文都不对齐。
	NumSuff string
	// CmtOpens 在这一段里**开头**的批注（root id）。气泡就挂在这些段的后面：
	// 批注的锚点范围可以横跨几十段（实测 pandoc 的 comments.docx 里 w:id="1" 就是
	// 一段「A comment across paragraphs.」跨了两段），而一份批注在页面上只该出现一枚气泡，
	// 「开在哪一段」就是唯一的那个出现处——参考侧的锚点同样是范围起点那一行
	// （crates/slint-shell/src/main.rs:2598 的 line_top_pt 取自命中区间的起始行）。
	// 覆盖到本段的其余批注不在这里出现，它们在 CharLayout.Cmt 那一位上。
	CmtOpens                                         []string
	BorderTop, BorderBottom, BorderLeft, BorderRight Border
	// w:pBdr 的另外两枚（w:tl2br / w:tr2bl 斜线）与 w:space（线与文字的间距，本仓文档里
	// 都是 0～1pt）不参与：CSS 的 border 画不出对角斜线，1pt 的间隙量不出可见差别。
}

// Layout 一份文档的版式读数。
type Layout struct {
	Format   string
	Engine   string
	Sections []SectionLayout
	Defaults DefaultsRead
	Paras    []ParaLayout
	Tables   []TableLayout
	// ParaStyles 这份文档自己定义的段落样式清单（预览页「段落样式」那一枚下拉的选项）。
	// 为什么必须由读数递出来：中文模板里样式的 **id 是模板自己起的**（a3、1、2 这种），
	// 用户在 Word 里看到的是 w:name（「标题 1」「正文文本缩进」）。前端手上只有
	// 段落上的 data-style＝id，拿它填下拉就会给用户一排乱码代号；而让它再去解一遍
	// styles.xml 就是第二把尺子——它与读数那把分叉时，下拉里会列出这份文档根本没有的样式。
	ParaStyles []StyleBrief
	Warnings   []string
}

// Warn 记一条读数层面的说明：哪些数是替 Word 补的、哪一层没参与。
//
// 必须有这个方法：补默认值这件事不写出来就是假的读数（用户以为文件里真写着 612pt），
// 而调用方只有 Layout 这一个对象可看，警告没地方去就等于没说。
func (l *Layout) Warn(f string, args ...any) {
	l.Warnings = append(l.Warnings, fmt.Sprintf(f, args...))
}

// SectionLayout 一节及其页码/节序号。
type SectionLayout struct {
	Index        int
	To           int
	Page         PageSetup
	HasHeaderRef bool
	HasFooterRef bool
	// HeaderHTML / FooterHTML 这一节页眉页脚部件按正文同一套读数画成的 inline HTML（空串＝没有或读不出）。
	// 与正文同源的理由同 docx_html.go 顶部那条裁定：预览里看到的字号与读侧报给模型的字号不能分叉。
	// 住在页眉页脚里的文字（公司抬头、页码域结果）因此能随纸面显示，而不是只在 Word 里看得见。
	HeaderHTML string
	FooterHTML string
}

// DefaultsRead 文档默认值读回来的形状（磅）。
type DefaultsRead struct {
	Char CharLayout
	Para ParaLayout
}

// StyleBrief 一条命名段落样式递给预览的形状：只到「认得出、选得中」为止。
//
// 与写侧的 StyleDef 不是一份东西：StyleDef 带着整条补丁，是「要改成什么样」；
// 这一枚是「文件里有哪些可选」，所以它不复制 para/char 那些读数——复制了就会有人
// 拿它当样式表的本体去算事，而它连 basedOn 链都没叠。
type StyleBrief struct {
	ID   string // w:styleId，发回写侧时是 style_id 的取值
	Name string // w:name；空＝文件没写（Word 显示成 id）
	// Default 该文档的缺省段落样式（没写 pStyle 的段落落到它）。
	// 判据与读数同一处：不是字面 id=="Normal"，而是那条 w:default="1"。
	Default bool
	// Outline 该样式给的导航层级，-1＝样式没写（这一段是不是标题由链上别处决定，
	// 这里只报样式自己那一条，免得下拉上出现「1 级」而套上去没变）。
	Outline int
}

// DefaultRenderMax 版式 HTML 的默认段落上限（RenderOptions.MaxParagraphs=0 时用它）。
//
// 取 800 是给「一次同步响应」设的体积闸，不是对文档长度的判断：超限后实现会在
// Warnings 里点名从哪一段起没画，绝不静默截断。
const DefaultRenderMax = 800

// RenderOptions 版式 HTML 的产出选项。
type RenderOptions struct {
	// MaxParagraphs 上限。0＝用 DefaultRenderMax。
	// 必须有这道闸：千页文档的版式 HTML 是一次同步渲染，没有上限就是把整份文档塞进一个响应。
	MaxParagraphs int
}

// Rendered 一次版式渲染的产出。
type Rendered struct {
	HTML     string
	Blocks   int
	Sections int
	Warnings []string
	// ParaStyles 原样抄自读数那一份（见 Layout.ParaStyles 那段「为什么必须由读数递出来」）。
	// 预览页只拿得到 Rendered，样式清单不给它就得自己去解 styles.xml。
	ParaStyles []StyleBrief
	// Pages 每一节的版面读数，下标与 Sections 对齐（第 i 节就是 Pages[i]）。
	//
	// 为什么由渲染层递出来，而不是让调用方再跑一次 Measure：RenderHTML 手上本来就有整份 Layout
	// （docx_html.go 那个循环就是在遍历 lay.Sections），不递就等于逼调用方把同一份文件装载两遍。
	// 前端那排「布局」下拉要的正是这份读数——不给它，前端只剩一条坏路：自己抄一张缺省页边距表，
	// 而那张表在用户改过页面设置之后会继续说旧值，成了第二把尺子。
	Pages []PageSetup
	// Defaults 文档默认值那一格（styles.xml 的 w:docDefaults）自己的读数。
	//
	// 与 Pages 同一条理由：办公窗「设计」那一页画的是默认字体与默认段落间距，每一枚控件都得先指着
	// 文件里真写了的那一档，而调用方只拿得到这一份产出。
	//
	// 与 Pages 不同的一件事：这一格**只报样式表里真写了的那些**（读数侧 builtin=false 那一条），
	// 没写的就是零值。缺省字号 11pt、缺省段后 0 是 Word 的行为，不是这份文件写的内容——
	// 把行为当内容递出去，页面上就会说「文件里写着 11pt」，那是句假话。
	Defaults DefaultsRead
}

// Warn 记一条渲染层面的说明（截断从哪一段起、哪个取值没法进 CSS）。
//
// 与 Layout.Warn 同一个理由：预览页只拿得到这一份产出，警告没地方去就等于没说。
func (r *Rendered) Warn(f string, args ...any) {
	r.Warnings = append(r.Warnings, fmt.Sprintf(f, args...))
}

// Editor 编辑：文字替换与段落增删。
type Editor interface {
	Edit(fileAbs string, req *EditRequest) (*Report, error)
}

// Formatter 修改：字符与段落格式。
type Formatter interface {
	Format(fileAbs string, req *FormatRequest) (*Report, error)
}

// Typesetter 排版：页面设置、文档默认值与命名样式。
type Typesetter interface {
	Type(fileAbs string, req *TypesetRequest) (*Report, error)
}

// LayoutReader 版式读数：写侧的读者，也是预览的同一份出处。
type LayoutReader interface {
	Measure(fileAbs string) (*Layout, error)
}

// HTMLRenderer 按读数产出带版式的 HTML（预览页那一条）。
type HTMLRenderer interface {
	RenderHTML(fileAbs string, o RenderOptions) (*Rendered, error)
}

// StyleReader 模板样式读侧：把一份 .docx 的 styles.xml 读成「搬得走的那一张表」。
//
// 与 LayoutReader 的分工：Measure 回的是「这一段现在长什么样（链已经折叠）」，
// 这一档回的是「模板自己写了哪些样式、每条写了什么」——稀疏、不折链、键名与写侧同源。

// 只有 docx 实现得了它：.doc 的样式住在 FIB/STSH 那套二进制表里，没有可寻址的 pPr
// 可以原样发回一份 .docx，因此这一档能力不进 Engine 聚合接口（见 Engine 那段）。
type StyleReader interface {
	ReadStyles(fileAbs string) (*StyleTemplate, error)
}

// TemplateApplier 套用模板：把一份模板文档的实测样式表整批套到另一份已生成的 .docx 上，
// 让交付件版式与模板纸面一致（见 docxEngine.ApplyTemplate）。
//
// 与 StyleReader 同一条路：不进 Engine 聚合接口，按类型断言挑实现——.doc 那族既没有可寻址的
// pPr 也读不了样式表，硬塞进接口就是逼每条实现装一个「我做不了」的空方法。读侧把直接格式按样式
// 分组实测出来后，套用这一档把它并进对应命名样式再发，目标是让「套用模板」成为一次确定性调用，
// 而不是让模型照着手抄一份样式清单（空壳样式会被照单全发，纸面与模板截然不同）。
type TemplateApplier interface {
	ApplyTemplate(targetAbs, templateAbs string) (*Report, error)
}

// Engine 一档实现。五个方法各自属于一个窄接口，聚合在这里只为了注册表能一次挂上。
type Engine interface {
	Editor
	Formatter
	Typesetter
	LayoutReader
	HTMLRenderer
	// Name 实现标识，进 Layout.Engine。回退/分派必须记账，否则「同一文件两次结果不同」无从解释。
	Name() string
	// Ext 本实现负责的扩展名。
	Ext() dpi.Ext
	// Available 现在能不能用。纯 Go 实现恒真，留这一道是给将来那条外部兜底实现。
	Available() bool
}
