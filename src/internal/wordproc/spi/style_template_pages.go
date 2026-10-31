package spi

// 页面类型与页眉页脚：模板不只有一张样式表。
//
// 为什么这两族要和 Styles 住在同一份 StyleTemplate 里：它们回答的是同一个问题的另外两半——
// 「照这份模板排版」不只是「段落用哪条样式」，还包括「这份文档由哪几类页面拼起来」
// （封面、目录、正文常常各自一节、各有自己的纸张与页眉页脚）以及「页眉页脚长什么样」。
// 分三份快照的话，上传那一刻读一次的东西要存三格，节点执行时要解三次，
// 而其中一份缺失时的表现是「样式对、页面全按 Word 缺省」这种查不到北的半对。
//
// 两条口径与样式表那一族同源（见 style_template.go 顶部）：
//  1. 判据只认文件里真有的东西，并且**逐条写出来**（PageKind.Evidence）。页型是判出来的，
//     不是文件里写着的，所以它必须带上「凭什么这么判」——不带判据的结论在模板换了形状以后
//     只会显得像胡说。确定与推测分两档（PageKind.Certainty），推测的绝不冒充事实。
//  2. 读到但写不出去的，绝不静默。页眉页脚的内容与它自己的直接格式，当前写侧（word_typeset）
//     一个旋钮都没有——那几层要由 HfStyle 如实交出并由调用方点名「这一层只能对齐位置不能复刻」，
//     而不是干脆不读。读不到与写不出是两件事，混成一件就没人知道边界在哪儿。

// PageKind.Kind 的取值。只收这四档：多出来的档（封底、附录…）没有可靠判据，
// 硬加就会把「猜错」写进模板快照。
const (
	PageKindCover = "封面"
	PageKindTOC   = "目录"
	PageKindBody  = "正文"
	PageKindBlank = "空白页"
)

// PageKind.Certainty 的取值。
const (
	PageCertain = "确定" // 判据是文件里写明的事实（TOC 域、分节符）
	PageGuess   = "推测" // 判据是版式特征（居中、字号、段数）推的
)

// PageKind 一份模板里的一类页面：连续的若干段（在同一节里），带它的版式与判据。
//
// 为什么以「段」而不是「页」为单位：Go 侧没有字体度量，算不出物理页边界（这一点与
// docx_page.go 顶部那条「不算行、不算页」是同一条裁定）。能确定的只有文件里的分节符与
// 显式分页符——于是 From..To 报的是「这两处之间那一段内容」，Label 里也一样说「第 N 节、
// 第 a–b 段」，不写「第 3 页」。
type PageKind struct {
	// Kind 封面 / 目录 / 正文 / 空白页。
	Kind string
	// Section 所属节序号（从 0 起，与 TypesetRequest.Section 同一套编号）。
	Section int
	// From, To 本块的段落锚点区间（含两端，0 起，与 p:N 同一套编号）。
	From int
	To   int
	// Certainty 确定 / 推测（取值见 PageCertain/PageGuess）。
	Certainty string
	// Evidence 判定依据，逐条一句。确定档写的是文件事实（「第 3–12 段落在 TOC 域里」），
	// 推测档写的是版式特征（「5 段里有 4 段居中」「最大字号 26pt，是正文 10.5pt 的 2.5 倍」）。
	Evidence []string
	// Page 这一节的页面设置读数（纸张、边距、页眉页脚距离、分栏、页码…）。
	Page PageSetup
	// PageFallback 这一节没把纸张尺寸、四边距或页眉页脚距离写全，Page 里缺的那几项是**替 Word 补的**。
	//
	// 必须单独报：读数与文件内容在这一格上是两件事（同 Layout.Warnings 那条「补了默认值不写出来
	// 就是假读数」）。调用方据此才能说「这里的 2.54cm 是缺省，不是模板写的」。
	PageFallback bool
	// TitlePage 这一节写了 w:titlePg（首页页眉页脚不同）。
	TitlePage bool
	// HfRefs 这一节引用了哪些页眉页脚，形如「页眉（默认）」。
	// 与 HfStyle.Sections 对得上：那边说「这枚页眉被哪几节用」，这边说「这一节用哪几枚页眉」。
	HfRefs []string
	// Paras 本块的段落数；TextParas 其中有文字的段数（空段是封面把内容顶到页中的主要手段，
	// 所以这两个数必须分开报）。
	Paras     int
	TextParas int
	// MaxSizePt 本块里最大的 run 字号；BodySizePt 这份文档的默认字号（模板没写时按 11pt）。
	MaxSizePt  float64
	BodySizePt float64
	// StyleUses 本块用到的段落样式名（按出现先后去重，最多 8 条）。
	StyleUses []string
	// Sample 本块头几段的文字（截 80 字），用来核对「这一块到底是封面还是正文」。
	Sample string
}

// HfStyle 一枚页眉/页脚部件读到的东西。
//
// 与 SectionLayout.HeaderHTML 不是一个用途：那一枚是给预览画的 inline HTML，这一枚是给
// 模型与面板看的读数（谁、在哪几节、什么位置、每段长什么样）。两处都从同一份 measureParas
// 出来，只是投影不同——不各读一遍。
type HfStyle struct {
	// Kind 页眉 / 页脚。
	Kind string
	// Scope 默认 / 首页 / 偶数页（w:type＝default/first/even；缺席按默认）。
	Scope string
	// Part 包内路径（word/header1.xml）：同一节引用了两枚同名页眉时，靠它才分得清。
	Part string
	// Sections 引用了这一枚部件的节序号（多节常共用一枚：首页不同、后续各节接着用）。
	Sections []int
	// OffsetPt 距边界（页眉距上边界、页脚距下边界），取首个引用它的那一节的 w:header / w:footer。
	// 写侧只有这一枚能对齐（word_typeset 的 page.header_pt / page.footer_pt）。
	OffsetPt  float64
	HasOffset bool
	// Lines 部件里每一段的样子（见 HfLine）。空 = 这枚部件里没有段落。
	Lines []HfLine
	// Notes 读这一枚部件时的说明（部件缺失、结构读不出、段落数对不上…）。空＝一切正常。
	Notes []string
}

// HfLine 页眉/页脚里一段的读数。字段是 ParaLayout 的一个子集：只留「复刻与核对用得上」的那几枚。
//
// 为什么是子集而不是整份 ParaLayout：页眉页脚的 Anchor/Runs/Images 对读者没有意义，
// 而整份投进模板快照会让每枚页眉多出几 KB 的锚点与 run 读数——那些值在页眉这一层
// 既改不了也复刻不了（写侧压根不碰页眉页脚部件）。
type HfLine struct {
	Text             string
	StyleID          string
	Align            string
	Font             string
	FontEastAsia     string
	SizePt           float64
	Bold             bool
	Italic           bool
	Color            string
	Underline        string
	Line             *LineSpacing
	SpaceBeforePt    float64
	SpaceAfterPt     float64
	IndentFirstPt    float64
	IndentFirstChars float64
	TabStops         []TabStop
	// BorderBottom 下边线：中文模板的页眉横线几乎全住在这里（段自己一个字都没写，
	// 全在名为 Header 的段落样式上）。Val 为空才是「没这条线」。
	BorderBottom Border
	// PageField 这一段里有页码那一族的域（PAGE / NUMPAGES / SECTIONPAGES / PAGEREF）。
	// 有它才知道「这枚页脚是页码」，而页码能不能续着上一节编号要看 Page.PageNumStart。
	PageField bool
}
