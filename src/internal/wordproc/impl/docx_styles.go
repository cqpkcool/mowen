package impl

// 命名样式这一层：整张样式表，加上 basedOn 链的取层。
//
// 取层次序照抄 ECMA-376 §17.7.2 与 wordcraft 的实现（crates/doc/src/resolve.rs）：
// 文档默认值（docDefaults）→ 段落样式的 basedOn 链 → 字符样式的 basedOn 链 → 直接格式。
// 这一层补掉的是真实文档最大的一片：中文 Word 文档几乎不往段落上写直接格式，
// 标题的字号、加粗、居中与段前距全住在 styles.xml 里，不读它就只会画出 Normal 的样子。
//
// 为什么这里只叠稀疏补丁、不另造一套 resolved 结构：读侧与写侧必须走同一条覆盖语义
// （spi.OverlayPara/OverlayChar），否则「读」里继承得到、「写」里继承不到的那类分叉
// 又会回来一次——上一次它是靠「合并复用 Overlay*」这条裁定堵掉的。
//
// 一次 Measure 只解一遍 styles.xml：这一层把 docDefaults 与命名样式在**同一趟**装载里读出来。
// 分两趟的话，同一份样式表在两处有不同的「读不出来」判据（一处报错、一处当空），
// 而那种分叉表现为「标题字号对、整篇默认字号不对」，最难查。

import (
	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
	"github.com/mowen/mowen-go/src/internal/wordproc/wml"
)

// w:style 的 w:type 取值。表外（含缺席）按段落样式收：schema 里 w:type 的缺省就是 paragraph。
// 出处：wordcraft crates/docx/src/read/mod.rs:761-766。
const (
	styleKindPara = "paragraph"
	styleKindChar = "character"
)

// basedOn 链的深度上限。出处：wordcraft crates/doc/src/styles.rs:438（out.len() >= 32 就断）。
// 一个环在这里必须断得掉，不是因为 Word 允许写环，而是因为它允许写而照样打得开——
// 读数卡死在这种文件上，代价是整个预览。
const styleChainMax = 32

// styleEntry 一条命名样式里参与版式的那两族属性。
//
// 属性住在 w:style/w:pPr 与 w:style/w:rPr（也就是 CT_Style 自己那一层），
// **不是** w:style/w:pPr/w:rPr——后者是「段末标记」的格式，正文里那一段的段末标记
// 已经由 MarkSizePt 单独走一条链，两处混起来会让标题段落的空行高跟着标题字号跑。
// 出处：wordcraft crates/docx/src/read/mod.rs:783-788（s.Child("w:pPr") / s.Child("w:rPr")）。
type styleEntry struct {
	id      string
	kind    string
	basedOn string
	// next 该样式的 w:next：回车后落到哪条样式。
	// 之前没读它，是因为预览与取层都用不上；模板复刻要用得上——
	// 中文模板里「标题 1 回车落到正文」就是这一条，丢了它就变成「再按一次样式」。
	next string
	// name 该样式的 w:name。内置样式认名字不认 id：id 是模板自己起的
	// （这份文档里 Hyperlink 的 id 是 "a6"），而 Word 的显示规则住在那条样式里，
	// 判据只能拿 name 去对（见 docx_fields.go 的 runCharStyle）。
	name string
	para spi.ParaPatch
	char spi.CharPatch
	// num 该样式 w:pPr 里写的那枚编号引用（没有则 nil）。
	//
	// 为什么单独一枚而不是并进 para：spi.ParaPatch 是**写侧**的可选集——每一枚字段都要
	// 配一枚发射器与一条校验，而写侧这一族目前根本没有 w:numPr 的发射器（「给一段套上编号」
	// 不在办公窗的旋钮清单里）。读侧要的只是「这一段该带哪个编号实例」，
	// 那是 numbering.xml 的入口，不是可改的版式值。
	//
	// 为什么样式表里这一枚必须读：Word 写「列表」样式（List Paragraph / 列表段落）时，
	// numPr 就住在样式里而正文段落只写 w:pStyle——不在这里接住，那一整份文档的列表
	// 会一个标记都不画，而段落自己的 pPr 上确实一个字都没写。
	num *wml.NumRef
	// tabs 该样式 w:pPr/w:tabs 写的那几枚制表位。它与 para 分开走（见 docx_tabs.go 顶部
	// 那条「不进 ParaPatch」的裁定），但取层次序完全跟着 para 那一条链。
	tabs []spi.TabStop
}

// styleSheet 一张样式表：文档默认值那一层，加上全部命名样式。
type styleSheet struct {
	def defaultLayer
	// byID 样式表里定义过的样式。同名重复按先出现的那条算，与 knownStyles 同口径
	// （出处 wordcraft crates/docx/src/read/mod.rs:758-760：get(&id).is_some() 就 continue）。
	byID map[string]styleEntry
	// order 样式在 styles.xml 里出现的先后（byID 是 map，走一遍拿不到顺序）。
	// 只有一处吃它：递给预览的样式清单要一个稳定次序，而「文件里谁先写」是唯一
	// 不需要我再发明一套规则的次序——按名字排会把「标题 10」排在「标题 2」前面。
	order []string
	// normalID 没写 w:pStyle 的段落落到哪条样式。
	// Word 落到它的**默认段落样式**，而文件里那一条的 id 未必叫 Normal（中文模板常是 "a"）。
	// 出处：wordcraft crates/docx/src/read/mod.rs:733-741——没有字面 "Normal" 时，
	// 把带 w:default="1" 的那条段落样式当 Normal。
	normalID string
	// theme 这份文档的主题两枚面（docx_theme.go）。样式链上每一层的 `*Theme` 记号都靠它解，
	// 所以装载一次、整条链共用——分成两趟读就会出现「docDefaults 那层解得出、命名样式那层解不出」
	// 那种半边生效的形状。
	//
	// 这一枚值参与 Defaults 那一格的读数：主题记号不是「没写」，写的是「跟着主题走」，
	// 报出解出来的面名才是那句真话（与上面那条「不替 Word 补内置缺省」不冲突——
	// 补缺省是替文件编一个它没写的值，解记号是把文件写的引用换成它自己给的名称）。
	theme themeFaces
}

// defaultLayer 文档默认值的两种形状：稀疏补丁给合并用，稠密读数给回执与预览的「整篇默认」那一行。
type defaultLayer struct {
	char spi.CharPatch
	para spi.ParaPatch
	read spi.DefaultsRead
	// num 与 styleEntry.num 同一族：docDefaults 的 w:pPrDefault 里理论上可以写一枚 numPr，
	// 那时它是整张链的底（段落自己与命名样式都没写才轮到它）。
	num  *wml.NumRef
	tabs []spi.TabStop
}

// readStyleSheet 装载 styles.xml 并读回整张样式表。
//
// 读不到样式表**不是**错误：那种文档在 Word 里照样打得开，只是没有任何命名样式参与，
// 于是这里回一张只剩缺省 id 的空表。三条「读不出来」的路径各记一条警告，
// 报完就往下走——读数照旧给，缺了哪一层由警告说。
func readStyleSheet(d *document, out *spi.Layout) *styleSheet {
	ss := &styleSheet{byID: map[string]styleEntry{}, normalID: "Normal"}
	// 主题那两枚面在**任何一条早退之前**就装好：样式表缺失的文档照样可能有主题，
	// 而正文的直接格式里那枚 `w:asciiTheme` 必须解得开——早退时才没解，就是
	// 「同一枚记号在有没有 styles.xml 的两种文件里给出两种字体」那种分叉。
	// 关系表按 `d.part`（正文那份）查，不按样式表那份：theme 挂在 document.xml.rels 上。
	ss.theme = readThemeFaces(d.a, d.part)
	if !d.a.Has(ooxml.PartStyles) {
		out.Warn("该文档没有 %s，整篇没有文档默认值可读；未写直接格式的段落按 Word 的内置缺省显示。", ooxml.PartStyles)
		return ss
	}
	sd, err := loadPart(d.a, ooxml.PartStyles)
	if err != nil {
		out.Warn("样式表 %s 读不出结构（%s），文档默认值与命名样式都不参与。", ooxml.PartStyles, err)
		return ss
	}
	root := stylesRootNode(sd)
	if root == nil {
		out.Warn("%s 里没有 w:styles 根元素，文档默认值与命名样式都不参与。", ooxml.PartStyles)
		return ss
	}
	// 文档默认值那两族的下钻路径见 wml/sheet.go 的 DefaultsCharChain/DefaultsParaChain：
	// 读侧与写侧（styleedit）走的是同一条链，两份清单就会有两份「默认值住在哪」的答案。
	defPara := wml.Descend(root, wml.DefaultsParaChain)
	ss.def = defaultLayer{
		char: wml.ReadCharPrTheme(sd.raw, wml.Descend(root, wml.DefaultsCharChain), ss.theme.latinOf),
		para: wml.ReadParaPr(sd.raw, defPara),
		num:  numRefIn(sd.raw, defPara),
		tabs: readTabs(sd.raw, defPara),
	}
	// Defaults 那一格只报「样式表里真写了什么」，不替 Word 补内置缺省：
	// 补进去就成了「样式表写着 11pt」这句假证词，而缺省警告是文档级的、指不到这一格。
	ss.def.read = spi.DefaultsRead{
		Char: charDense("", "", ss.def.char, false),
		Para: paraDense("", "", ss.def.para),
	}
	// 先收齐再算链：basedOn 指向的样式可能排在引用它的那条**后面**（Word 按 id 排序写，
	// 不保证拓扑序），边扫边算的话后者永远继承不到前者。
	hasNormal := false
	for _, c := range root.Children {
		if c.Local != "style" {
			continue
		}
		a := wml.AttrsOf(sd.raw, c.Element)
		id := a.Get("styleId")
		if id == "" {
			continue // 空 styleId 不算定义，出处同 knownStyles（read/mod.rs:756）
		}
		if _, dup := ss.byID[id]; dup {
			continue
		}
		kind := a.Get("type")
		if kind == "" {
			kind = styleKindPara
		}
		if id == "Normal" {
			hasNormal = true
		}
		name := ""
		if a, ok := wml.ChildAttrs(sd.raw, c, "name"); ok {
			name = a.Get("val")
		}
		pPr := c.Child("pPr")
		ss.byID[id] = styleEntry{
			id:      id,
			kind:    kind,
			basedOn: styleRefOf(sd.raw, c, "basedOn"),
			next:    styleRefOf(sd.raw, c, "next"),
			name:    name,
			para:    wml.ReadParaPr(sd.raw, pPr),
			num:     numRefIn(sd.raw, pPr),
			char:    wml.ReadCharPrTheme(sd.raw, c.Child("rPr"), ss.theme.latinOf),
			tabs:    readTabs(sd.raw, pPr),
		}
		ss.order = append(ss.order, id)
		// 默认段落样式：Word 用它兜住所有没写 pStyle 的段落。
		if kind == styleKindPara && (a.Get("default") == "1" || a.Get("default") == "true") {
			ss.normalID = id
		}
	}
	if hasNormal {
		ss.normalID = "Normal"
	}
	return ss
}

// paraBrief 段落样式清单，给预览页那枚「段落样式」下拉。
//
// 三条判断：
//
//	① 只收段落样式（w:type="paragraph"）：字符样式不能填进 w:pStyle，列出来就是
//	   一枚按下去会被后端跳过并回一句「样式不存在」的假旋钮。
//	② 次序按文件里的出现顺序（见 styleSheet.order 那段），不按名字排。
//	③ 不过滤 w:semiHidden / w:hidden：那两枚只决定「Word 的样式库画廊里显不显示」，
//	   而这一格要回答的是「这份文档里有哪些样式可以套」——按 Word 的观感过滤掉的那几条，
//	   恰恰是文档里真在用的（公文模板常把「正文文本缩进」藏起来却满篇都是它）。
func (ss *styleSheet) paraBrief() []spi.StyleBrief {
	var out []spi.StyleBrief
	for _, id := range ss.order {
		e := ss.byID[id]
		if e.kind != styleKindPara {
			continue
		}
		lvl := -1
		if e.para.OutlineLevel != nil {
			lvl = *e.para.OutlineLevel
		}
		out = append(out, spi.StyleBrief{
			ID: id, Name: e.name, Default: id == ss.normalID, Outline: lvl,
		})
	}
	return out
}

// stylesRootNode 样式表的根元素节点。
//
// 与写侧那位 stylesRoot（docx_page.go:171）的**唯一**差别是对空壳 <w:styles/> 的态度：
// 那位直接报错，理由是「往它里面写会撞上同趟别的改写」；读数不写任何东西，
// 空壳只是「没有默认值也没有命名样式」，照搬那条错误会把一份 Word 打得开的文档判成读不出来。
func stylesRootNode(sd *document) *wml.Node { return wml.RootOf(sd.elems, sd.index, "styles") }

// styleRefOf 一条样式上「指向另一条样式」的那枚引用（w:basedOn 与 w:link 同一种形状）。
//
// 自指不在这里丢：wordcraft 在装载时 filter 掉了它（read/mod.rs:773），本模块只在一处断环
// （chainOf 的按 id 去重），两处都做就是两条规则做一件事，而多出来的那一条在测试里杀不掉。
func styleRefOf(raw []byte, style *wml.Node, local string) string {
	a, ok := wml.ChildAttrs(raw, style, local)
	if !ok {
		return ""
	}
	return a.Get("val")
}

// chainOf 从最祖先到自己那一条 basedOn 链（先祖先、后自己，叠的时候就是后叠的赢）。
//
// 出处：wordcraft crates/doc/src/styles.rs:434-446——顺 basedOn 往上收集、按 id 去重断环、
// 32 层封顶、最后 reverse。指到没定义的 id 就停：那是「没有更多层」，不是错误，
// Word 对悬空 basedOn 也是静默当作没有。
// 去重这一处同时管两种坏链：互相 basedOn 的环，以及自己指自己（后者走同一条判据，
// 装载时不必先丢——丢了也只是少转一圈，读数一模一样）。
func (s *styleSheet) chainOf(id string) []styleEntry {
	var out []styleEntry
	for cur := id; cur != "" && len(out) < styleChainMax; {
		e, ok := s.byID[cur]
		if !ok {
			break
		}
		seen := false
		for _, o := range out {
			if o.id == e.id {
				seen = true
				break
			}
		}
		if seen {
			break // 环：这一条已经收过，再走下去就是无限层
		}
		out = append(out, e)
		cur = e.basedOn
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// paraChain 段落样式链：kind 不是段落的那几条被丢掉（表样式那一族仍不参与，
// 它的取层与条件格式在 Layout 的警告里点名；编号**定义**不走这条链，
// 它由 numRefOf 在链上找最近的一枚 w:numPr，再去 numbering.xml 里取那一级的定义）。
func (s *styleSheet) paraChain(styleID string) []styleEntry {
	full := s.chainOf(styleID)
	out := make([]styleEntry, 0, len(full))
	for _, e := range full {
		if e.kind == styleKindPara {
			out = append(out, e)
		}
	}
	return out
}

// paraBase 段落这一层的基线：docDefaults 叠上段落样式的 basedOn 链。
// 返回的段落补丁**不带 StyleID**，字符补丁是这条链给 run 的基线
// （标题自己写的字号加粗就住在这里），制表位是这条链累加出来的那一份。
//
// 出处：wordcraft crates/doc/src/resolve.rs:279-295。三处照抄：
//   - 只有 kind 为段落的样式参与（:281）——链上混进来的字符样式不贡献段落属性；
//   - 段末标记在样式表里那一份（w:pPr/w:rPr）不参与：那是「这段的空行多高」，
//     与「这段的文字长什么样」是两件事，正文侧已经按段落自己的那枚读过；
//   - 制表位**沿链累加**而不是覆盖（:284-288）：这一步是段落属性里唯一一个「列表族」，
//     所以它不走 OverlayPara，判据在 docx_tabs.go 的 mergeTabs。
//
// wordcraft 在叠完还有一句 `pp.style = None`（:293），我们这里没有对应物要清：
// 样式自己的 w:pPr 是 CT_PPrBase，schema 里就没有 w:pStyle 这一枚，链上从来不带 id，
// 读数里的 StyleID 只能是该段自己写的那一条。
func (s *styleSheet) paraBase(styleID string) (spi.ParaPatch, spi.CharPatch, []spi.TabStop) {
	pp, cp, tb := s.def.para, s.def.char, s.def.tabs
	for _, e := range s.paraChain(styleID) {
		pp = spi.OverlayPara(pp, e.para)
		cp = spi.OverlayChar(cp, e.char)
		tb = mergeTabs(tb, e.tabs)
	}
	return pp, cp, tb
}

// charBase run 这一层的基线：段落样式链给字符的那一份，再叠字符样式的 basedOn 链。
//
// 出处：wordcraft crates/doc/src/resolve.rs:339-356。两处照抄：
//   - 段落样式链那一路用 ParaProps 从零起、只收字符属性（:344），所以复用 paraBase
//     返回的第二份，不重新走一遍链；
//   - 字符样式链上 kind 为 Character **或** Paragraph 的都叠（:347）——
//     段落样式自己也带字符属性，链上出现它是 basedOn 跨了类型，Word 照收。
func (s *styleSheet) charBase(paraStyleID, charStyleID string) spi.CharPatch {
	_, cp, _ := s.paraBase(paraStyleID)
	for _, e := range s.chainOf(charStyleID) {
		if e.kind == styleKindChar || e.kind == styleKindPara {
			cp = spi.OverlayChar(cp, e.char)
		}
	}
	return cp
}

// resolveParaStyle 该段的样式链入口：没写 pStyle 时落到默认段落样式（normalID），
// 写了指向不存在的 id 时**不**回落到 Normal（链直接空，只剩 docDefaults）。
// 与 wordcraft 一致（resolve.rs:308 只对「没写」做 unwrap_or("Normal")），
// 也与本模块既有的那条判据一致：指到不存在的样式，不该被当成它给了什么版式。
func (s *styleSheet) resolveParaStyle(own spi.ParaPatch) string {
	if id := derefS(own.StyleID); id != "" {
		return id
	}
	return s.normalID
}

// styleName 一条样式的 w:name（未定义或没写 name 回 ""）。
//
// 只有内置样式的显示规则用它来认（Hyperlink 那一条，见 docx_fields.go）；
// 用户自己起的样式名一律不参与判据，所以这里不查别名、不查 uiName。
func (s *styleSheet) styleName(id string) string {
	return s.byID[id].name
}

// charStyleOf 一个 rPr 里 w:rStyle 指向的字符样式 id（没有回 ""）。
//
// 为什么不并进 spi.CharPatch：那个补丁是**写侧**的可选集，加一个字段就得同时加
// 一枚 w:rStyle 的发射器与它的校验，而「按锚点给一个 run 套字符样式」不在这一轮的需求里。
// 读侧要的只是取层时知道该往链顶上放哪条样式。
//
// 这一枚值的来源就是超链接的样子：Word 写的是
// <w:hyperlink><w:r><w:rPr><w:rStyle w:val="Hyperlink"/></w:rPr><w:t>…，
// 蓝色带下划线住在 Hyperlink 那条字符样式里，不读 rStyle 就永远画不出来。
func charStyleOf(raw []byte, rPr *wml.Node) string {
	a, ok := wml.ChildAttrs(raw, rPr, "rStyle")
	if !ok {
		return ""
	}
	return a.Get("val")
}
