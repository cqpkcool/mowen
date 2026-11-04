package impl

// 列表编号：把 `w:numPr` 那枚引用解成画面上真实存在的那一串标记，并把它自带的缩进
// 放进与版式同一条取层链里。
//
// 这一层为什么必须存在（而不是「段落有 numPr 就画一个 •」）：标记的三个要素
// ——字符、起始值、缩进——一件都不在正文里。正文只写「我属于编号实例 10 的第 0 级」，
// 而「第 0 级长什么样」住在同一包的 `word/numbering.xml`：那里才是 w:numFmt（decimal／
// lowerLetter／lowerRoman／bullet…）、w:lvlText（`%1.`／`%2)`／`•`）、w:start、
// w:lvlRestart、w:suff 与这一级自带的 w:ind 的住处。只画一枚通用圆点的预览，
// 在中文协议文档那种九级混排（十进制＋小写字母＋罗马数字同表）的列表上会整篇数错。
//
// 源: ECMA-376 §17.3.1（numbering 部件的结构：w:abstractNum / w:num / w:lvl）、
// §17.3.2.26（ST_NumberFormat 的取值表）、§17.3.2.16（w:lvlText 的 %1…%9 引用同一套
// abstractNum 的层级）、§17.3.1.25（w:startOverride 只改这一实例的起点）、
// §17.3.1.12（w:lvlRestart）、§17.3.2.31（w:suff 的 tab／space／nothing，缺省 tab）。
// 编号层在取层链里的位置照 MS-ONESTATE：**docDefaults → 命名样式 → 编号层级 → 该段自己的
// 直接格式**——所以这里的叠法是 OverlayPara(OverlayPara(base, 层级那一份), own)，
// 段自己写的 w:ind 永远顶得住编号给的那一份（Word 里「手动拖过标尺」就是这个形状）。
//
// 计数器的家：**一枚 w:num（一个 numId）就是一套计数器**，不是每段一套、也不是每个
// abstractNum 一套。这与 Word 的可观察行为一致，也不是随手定的：本机三份真机文件里
// `8种AI Agent Loop调研报告.docx` 用 numId 10／11／12 三条实例各自引用同一份圆点定义，
// 三条列表各自独立——按 abstractNum 数就会把三条并成一条。

import (
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
	"github.com/mowen/mowen-go/src/internal/wordproc/wml"
)

// numLevelCount 一层编号的层级上限（ilvl 取 0..8）。
// 出处：ECMA-376 §17.3.1.14 的 w:lvl@w:ilvl 与 §17.3.2.16 的 w:lvlText 里只允许 %1…%9。
// 它同时是计数器数组的长度，所以判据里那些 `for j < numLevelCount` 必须现量这一枚。
const numLevelCount = 9

// numberingRelTail 关系类型串的尾巴（完整的是一长串 namespace URI）。
// 按尾巴比对的理由与 docx_theme.go 那一条相同：命名空间的年份段会随版本变，最后那个词不会。
const numberingRelTail = "/relationships/numbering"

// numberingPartWord 关系表查不到时的回退路径（手改过的包常只有部件没有关系条目）。
const numberingPartWord = "word/numbering.xml"

// numLevel 一级编号的定义（w:abstractNum/w:lvl 的那一份）。
type numLevel struct {
	// start 这一级的起点（w:start@w:val）。文件没写按 1——这一枚**是** ECMA-376 的缺省值
	// （§17.3.2.24 ST_DecimalNumber 的 defaultValue），不是替文件编一个数。
	start int
	// fmt w:numFmt@w:val 的字面值（decimal／lowerLetter／bullet／…）。空＝文件没写。
	fmt string
	// lvlText w:lvlText@w:val 的字面值，含 %1…%9 的占位。取值是**逐字**照文件，
	// 本仓三份真机文件里出现过的形状有 `%1.`、`%2)`、`%1）`（全角括号）、`•`。
	lvlText string
	// suff w:suff@w:val：tab（文件没写时的缺省）／space／nothing。
	// 本机三份真机文件里一处都没写（实测 grep 计数 0），所以这一族的取值只有规范可依。
	suff string
	// restart w:lvlRestart@w:val；nil＝文件没写这一枚。同样在本机三份真机文件里计数 0。
	restart *int
	// para 这一级自带的 w:pPr（主要吃它的 w:ind）。真机文件里**每一枚** w:lvl 都带一份 w:ind
	// （实测 6/6 与 54/54），所以「列表缩进」在真实文档里总是由这里给的，正文不写一个字节。
	// 但递增量按模板各不一样：调研报告那份是 left 720/1440/2160 配 hanging 360，
	// 协议那份是 360 起、然后 840/1260/1680…（第一步 +480、之后 +420）配 hanging 360/420——所以这里的数只能是现读的数，
	// 编一个「每级 0.5 英寸」之类的常量就会在所有非 Word 默认模板上错位。
	para spi.ParaPatch
	// picBullet 这一级的标记是一张图片（w:numPicBulletId）：本层画不出，点名进警告。
	picBullet bool
	// symbolFace 该级的 w:rPr/w:rFonts 指向 Symbol 或 Wingdings。
	// 这两支字体把常规字母重新映射成图形（Word 的「勾形项目符号」就走这里），
	// 本层只拿到 lvlText 的字面码位，画不出那套字形——所以它唯一的用途是把缺口报出来，
	// 而不是假装码位就是图形。本机三份真机文件里这一族**没有样本**：圆点全是字面 U+2022，
	// 而 w:lvl 上那 10 枚 rFonts（全在协议那份里）取值是 Times New Roman／宋体或只写 w:hint，
	// 没有一枚指过去（逐条实测见 docs/docx-numbering-read-side.md）。
	symbolFace bool
}

// numInstance 一枚 w:num：它指向哪份定义，以及这一实例自己的起点改写。
type numInstance struct {
	absID string
	// startOv w:lvlOverride/w:startOverride：ilvl → 起点。只改写**这一实例**，
	// 同一份 abstractNum 的别的实例不受影响（这就是 Word 里「编号从 5 开始」的写法）。
	startOv map[int]int
}

// numbering 一份 word/numbering.xml。present=false＝这份文档根本没有该部件，
// 结构照样可用（空表），于是所有 w:numPr 都落到「悬空引用」那一族警告里，读数不至于报错。
type numbering struct {
	abs     map[string]map[int]numLevel
	inst    map[string]numInstance
	present bool
	// declaredNums 该部件里定义过的 w:num 枚数（只为警告报数用：0 枚与「没有部件」是两句话）。
	declaredNums int
}

// numMark 一段解出来的编号事实。
type numMark struct {
	// lvl 解到了某一级（哪怕那一级的答案是「不画标记」）。
	// 它管的是**缩进那一层要不要叠**：fmt=none 的级照样带 w:ind，Word 里那些段照样缩进去。
	lvl bool
	// on 这一段真的带一个要画的标记。w:numId="0"、格式 none、解不出的一律 false。
	on bool
	// marker 画面上那一串字符（已把 %N 换成真数字）。
	marker string
	// suff 标记与正文之间的连接方式（tab／space／nothing；缺省 tab）。
	suff string
	// para 这一级自带的段落补丁，由调用方叠在样式链之后、该段直接格式之前。
	para spi.ParaPatch
}

// loadNumbering 装载该文档的编号部件。任何一步落空都回一份空表（present 该说的还说），
// 因为「这份 docx 没有 numbering.xml」在 Word 里照样打得开——它是读数级别的缺口，不是错误。
func loadNumbering(d *document) *numbering {
	nm := &numbering{abs: map[string]map[int]numLevel{}, inst: map[string]numInstance{}}
	name, ok := numberingPartName(d.a, d.part)
	if !ok {
		return nm
	}
	nm.present = true
	// 装载走那唯一的一份（loadPart → wml.LoadSheet）：自己扫一遍就又有第二套偏移口径，
	// 而树上的偏移与正文那棵树一混就是一次跨 part 的字节改写。
	nd, err := loadPart(d.a, name)
	if err != nil || nd == nil {
		// 部件在包里、结构读不出：交给「没有可解的定义」那一条警告，别在这里报错，
		// 否则整份预览会因为一份它根本不需要的部件而打不开。
		return nm
	}
	root := wml.RootOf(nd.elems, nd.index, "numbering")
	if root == nil {
		return nm
	}
	for _, c := range root.Children {
		switch c.Local {
		case "abstractNum":
			a := wml.AttrsOf(nd.raw, c.Element)
			id := a.Get("abstractNumId")
			if id == "" {
				continue
			}
			lv := map[int]numLevel{}
			for _, lc := range c.Children {
				if lc.Local != "lvl" {
					continue
				}
				la := wml.AttrsOf(nd.raw, lc.Element)
				ilvl := 0
				if v, ok2 := la.IntOK("ilvl"); ok2 {
					ilvl = v
				}
				if ilvl < 0 || ilvl >= numLevelCount {
					continue // 越界的层级不参与：数组长度就是这一枚常量（见 numLevelCount）
				}
				lv[ilvl] = readNumLevel(nd.raw, lc)
			}
			nm.abs[id] = lv
		case "num":
			a := wml.AttrsOf(nd.raw, c.Element)
			id := a.Get("numId")
			if id == "" {
				continue
			}
			nm.declaredNums++
			if _, dup := nm.inst[id]; dup {
				continue // 同一枚 numId 定义两遍：按先出现的那条算，与样式表同口径
			}
			inst := numInstance{startOv: map[int]int{}}
			for _, lc := range c.Children {
				switch lc.Local {
				case "abstractNumId":
					inst.absID = wml.AttrsOf(nd.raw, lc.Element).Get("val")
				case "lvlOverride":
					la := wml.AttrsOf(nd.raw, lc.Element)
					ilvl := 0
					if v, ok2 := la.IntOK("ilvl"); ok2 {
						ilvl = v
					}
					if so := lc.Child("startOverride"); so != nil {
						if v, ok2 := wml.AttrsOf(nd.raw, so.Element).IntOK("val"); ok2 {
							inst.startOv[ilvl] = v
						}
					}
				}
			}
			nm.inst[id] = inst
		}
	}
	return nm
}

// readNumLevel 一枚 w:lvl 的定义。
func readNumLevel(raw []byte, lvl *wml.Node) numLevel {
	out := numLevel{start: 1}
	for _, c := range lvl.Children {
		a := wml.AttrsOf(raw, c.Element)
		switch c.Local {
		case "start":
			if v, ok := a.IntOK("val"); ok {
				out.start = v
			}
		case "numFmt":
			out.fmt = a.Get("val")
		case "lvlText":
			out.lvlText = a.Get("val")
		case "suff":
			out.suff = a.Get("val")
		case "lvlRestart":
			if v, ok := a.IntOK("val"); ok {
				out.restart = &v
			}
		case "numPicBulletId":
			out.picBullet = true
		case "rPr":
			// 只看这一级的字体是不是 Symbol／Wingdings（那两支把常规字母重映射成图形）。
			// 认法按子串而不是整串：真机上 Word 写的是 `w:ascii="Symbol" w:hAnsi="Symbol" w:hint="default"`，
			// 而别的生成器会只写其中一支——三支里任何一支指过去，这一级的码位就不是它的面目。
			if fa, ok := wml.ChildAttrs(raw, c, "rFonts"); ok {
				for _, v := range []string{fa.Get("ascii"), fa.Get("hAnsi"), fa.Get("eastAsia")} {
					if strings.EqualFold(strings.TrimSpace(v), "Symbol") ||
						strings.EqualFold(strings.TrimSpace(v), "Wingdings") {
						out.symbolFace = true
					}
				}
			}
		case "pPr":
			out.para = wml.ReadParaPr(raw, c)
		}
	}
	return out
}

// numberingPartName 编号部件在归档里的路径：先按该文档的关系查，查不到按 word/numbering.xml 取。
//
// 回的是**路径**而不是字节：装载必须走 loadPart 那唯一的一份（它建出树与索引），
// 而关系查到的路径可能不是那个字面名——手改过的包常把它挪去别的文件名，
// 按字节读能读到、装载却会去打开另一个地方。
//
// 与 theme 那一份唯一的回退差别：numbering 的包内路径是**封闭取值**（OPC 与 Word 都写死
// `word/numbering.xml`），所以精确路径就够；theme 那份必须扫目录，因为文件名是
// theme1.xml、theme2.xml… 会跟着关系条数长。
func numberingPartName(a *ooxml.Archive, docPart string) (string, bool) {
	if relRaw, ok := a.Data(ooxml.RelPartPath(docPart)); ok {
		want := ooxml.PartDir(docPart)
		for _, r := range ooxml.ParseRels(relRaw) {
			if !strings.HasSuffix(r.Type, numberingRelTail) || r.Mode == "External" {
				continue
			}
			if p := ooxml.RelPart(want, r.Target); a.Has(p) {
				return p, true
			}
		}
	}
	if a.Has(numberingPartWord) {
		return numberingPartWord, true
	}
	return "", false
}

// levelOf 一份定义里某一级的定义（没有回 ok=false）。
func (nm *numbering) levelOf(absID string, ilvl int) (numLevel, bool) {
	if nm == nil {
		return numLevel{}, false
	}
	l, ok := nm.abs[absID][ilvl]
	return l, ok
}

// numWalker 一趟正文走到底的计数器。它天生**有状态**：同一个 numId 的连续段落是一套数，
// 所以每一段必须按文档顺序问一次，不能挑着问（跳着数出来的「第 3 条」会落在别的段上）。
type numWalker struct {
	nm  *numbering
	st  map[string]*numState
	gap numWarn
}

// numState 一枚编号实例（一个 numId）的计数器。
type numState struct {
	absID string
	// cnt 每一级当前的计数；0＝这一级「还没数过」。用 0 当未定义是因为 w:start 的最小合法值
	// 是 1（ECMA-376 §17.3.2.24），于是 0 天然没人占。
	cnt [numLevelCount]int
	// last 上一段落落在哪一级；-1＝这个实例刚出现。深一级与浅一级要走的两条规则不同（见 step）。
	last int
	// startOv 这一实例的起点改写（从 numInstance 拷来，之后不再查表）。
	startOv map[int]int
}

// numWarn 这一趟攒下的、只在文档级点名一次的缺口。
// 三份集合都保持**首次出现**的次序：警告串要进快照与 e2e 的逐字判据，
// map 的随机遍历次序会让同一份文件两次跑出两种话。
type numWarn struct {
	dangling   []string // 正文引用了、部件里没定义的 numId
	fmts       []string // 认不出的 w:numFmt 字面值
	picBullet  bool     // 至少有一级用图片当标记
	symbolFace bool     // 至少有一枚 bullet 层级的字体是 Symbol／Wingdings
}

func (w *numWarn) add(list *[]string, v string) {
	if v == "" {
		return
	}
	for _, s := range *list {
		if s == v {
			return
		}
	}
	*list = append(*list, v)
}

// newNumWalker 起一趟计数器。nm 为空表（该文档没有 numbering.xml）也照起：
// 那时每一次 step 都会把 numId 记成悬空引用，由 warn 那一条报出来。
func newNumWalker(nm *numbering) *numWalker {
	return &numWalker{nm: nm, st: map[string]*numState{}}
}

// warn 把这一趟攒下的缺口各报一条（一条都不许多报：警告是文档级的，指不到具体某一段）。
//
// 为什么必须有这几条：标记画不出来时，页面上「列表没有号」与「这份文档本来就没编号」
// 是同一种形状。补值与猜测都会写成假证词，唯一诚实的做法是把缺的那一层点名说出。
func (w *numWalker) warn(out *spi.Layout) {
	if !w.nm.present && len(w.gap.dangling) > 0 {
		out.Warn("正文有 %d 个 w:numPr 引用的编号实例，而这份文档没有 %s 部件，解不出列表标记"+
			"（Word 打开同一份文件时看得见它们）。", len(w.gap.dangling), numberingPartWord)
	} else if len(w.gap.dangling) > 0 {
		out.Warn("正文引用了 %s 部件里没定义的 w:numId（%s）——那些段不画标记，读数也不替文件编一个编号。",
			numberingPartWord, strings.Join(w.gap.dangling, "、"))
	}
	if len(w.gap.fmts) > 0 {
		out.Warn("这一层认得并渲染的 w:numFmt 只有 decimal／decimalZero／lowerLetter／upperLetter／"+
			"lowerRoman／upperRoman／ordinal，加上按字面出字符的 bullet 与明说不要标记的 none；"+
			"这份文档里出现的 %s 不在其中，那些段只画缩进、不画标记（猜一套排字规则会在页面上写出没人核对得出的字）。",
			strings.Join(w.gap.fmts, "、"))
	}
	if w.gap.picBullet {
		out.Warn("用图片当项目符号的层级（w:numPicBulletId）不参与：预览只画那一级的缩进。")
	}
	if w.gap.symbolFace {
		out.Warn("bullet 这一族的标记按 w:lvlText 的字面码位出字符（本机三份真机文件里是 U+2022），" +
			"而该级 w:rPr 指向 Symbol／Wingdings 时的那套**字形**不参与——同一枚码位在那两种字体里是另一个图形。")
	}
}

// step 走过一段：返回它的标记与这一级的段落补丁。
//
// ref 的来路由调用方管（段自己写的 → 段落样式链上最近那条写的），这里只负责数数。
func (w *numWalker) step(ref wml.NumRef) numMark {
	// w:numId="0"：文件明说这一段不要编号。它不是悬空引用，也不该报警。
	if ref.NumID == "0" {
		return numMark{}
	}
	inst, ok := w.nm.inst[ref.NumID]
	if !ok {
		// 悬空：正文写着 numId=N，部件里没有 N。Word 的处理是不画标记；
		// 这里把它记进警告，因为「列表看不见编号」只有这句话能解释。
		w.gap.add(&w.gap.dangling, ref.NumID)
		return numMark{}
	}
	st := w.st[ref.NumID]
	if st == nil {
		st = &numState{absID: inst.absID, last: -1, startOv: inst.startOv}
		w.st[ref.NumID] = st
	}
	ilvl := ref.Ilvl
	if ilvl < 0 || ilvl >= numLevelCount {
		return numMark{} // 越界层级：没有这一级，也不替文件补一级
	}
	lvl, hasLvl := w.nm.levelOf(st.absID, ilvl)

	// w:lvlRestart：出现「比它更浅或同级」的段落时，这一级作废（下一次从起点重来）。
	// 先清再数，所以「本级自己」也能被自己的 restart 清掉——那是这一枚的用途本身。
	for j := 0; j < numLevelCount; j++ {
		lj, ok2 := w.nm.levelOf(st.absID, j)
		if !ok2 || lj.restart == nil || ilvl > *lj.restart {
			continue
		}
		st.cnt[j] = 0
	}
	switch {
	case st.last < 0 || ilvl > st.last:
		// 更深一级（或这个实例第一次出现）：从起点起，**不加**。
		// Word 的可观察形状是 1. → a. → b.：进子表那一步不会把父级也顶一号。
		st.cnt[ilvl] = w.startOf(st, lvl, ilvl)
		// 更浅的级里从没数过的那几级补上起点：lvlText 常写 `%1.%2`，父级没有值就渲染不出。
		for j := 0; j < ilvl; j++ {
			if st.cnt[j] == 0 {
				lj, ok2 := w.nm.levelOf(st.absID, j)
				if ok2 {
					st.cnt[j] = w.startOf(st, lj, j)
				} else {
					st.cnt[j] = w.startOf(st, numLevel{start: 1}, j)
				}
			}
		}
	default:
		// 同级（继续数）或更浅一级（父级续号、子级已在上面全部作废）。
		// 计数为 0 只可能是上面那道 w:lvlRestart 刚清掉的，而「清掉」在 MS-ONESTATE 里的意思
		// 就是下一次回到起点——所以这里落回 startOf，不加那一号。两条分岔只在 w:start≠1 时
		// 才看得见（起点为 1 时 0+1 恰好等于起点），本机真文件里 lvlRestart 一枚都没有，
		// 这一档只有规范可依，取值就必须按它的字面语义来，不能挑「两侧相同」那一侧蒙过去。
		if st.cnt[ilvl] == 0 {
			st.cnt[ilvl] = w.startOf(st, lvl, ilvl)
		} else {
			st.cnt[ilvl]++
		}
	}
	for j := ilvl + 1; j < numLevelCount; j++ {
		st.cnt[j] = 0 // 回到浅级时，所有深级的计数作废
	}
	st.last = ilvl

	if !hasLvl {
		return numMark{} // 引用了定义里没有的一级：没有格式可照，也不替文件补一级
	}
	if lvl.picBullet {
		w.gap.picBullet = true
		return numMark{lvl: true, para: lvl.para}
	}
	marker, ok2 := w.renderMarker(st, ilvl, lvl)
	if !ok2 {
		return numMark{lvl: true, para: lvl.para}
	}
	suff := lvl.suff
	if suff == "" {
		suff = "tab" // ECMA-376 §17.3.2.31 的缺省值
	}
	return numMark{lvl: true, on: marker != "", marker: marker, suff: suff, para: lvl.para}
}

// startOf 这一级在这一实例里的起点：w:startOverride 顶住 w:start，两者都没写按 1。
func (w *numWalker) startOf(st *numState, lvl numLevel, ilvl int) int {
	if v, ok := st.startOv[ilvl]; ok {
		return v
	}
	if lvl.start != 0 {
		return lvl.start
	}
	return 1
}

// renderMarker 把 w:lvlText 的 %N 换成数字。
//
// %N 指的是**同一份定义里**的第 N 级（N 是 1 起的，ilvl 是 0 起的，所以这里唯一的换算是 N-1），
// 数字的**格式取那一级自己的 w:numFmt**——所以 `%1.%2` 在小写字母的二级上会渲染成 `1.a`，
// 而不是把两个数都按本级格式渲染。出处：ECMA-376 §17.3.2.16。
// 回 ok=false 时调用方不画标记（格式认不出、或那一级的格式认不出）。
func (w *numWalker) renderMarker(st *numState, ilvl int, lvl numLevel) (string, bool) {
	switch lvl.fmt {
	case "none":
		return "", true // 明说不要标记：这是「解出来了、答案是没有」，不是失败
	case "bullet":
		// 项目符号：lvlText 就是那个字符，里面没有 %N 可换（本机三份真机文件里的圆点
		// 都是字面 U+2022，见 docs/docx-numbering-read-side.md 的实测）。
		if lvl.symbolFace {
			w.gap.symbolFace = true // 字形那一层不参与，由 warn 点名
		}
		return lvl.lvlText, true
	}
	if lvl.fmt != "" {
		if _, ok := formatNum(1, lvl.fmt); !ok {
			w.gap.add(&w.gap.fmts, lvl.fmt)
			return "", false
		}
	}
	var b strings.Builder
	rs := []rune(lvl.lvlText)
	for k := 0; k < len(rs); k++ {
		if rs[k] != '%' || k+1 >= len(rs) || rs[k+1] < '1' || rs[k+1] > '9' {
			b.WriteRune(rs[k])
			continue
		}
		j := int(rs[k+1]-'0') - 1
		k++
		n := st.cnt[j]
		ref, ok := w.nm.levelOf(st.absID, j)
		if !ok {
			ref = numLevel{fmt: "decimal", start: 1} // 引用的级没定义：那一级只能按十进制出数
		}
		if n <= 0 {
			n = w.startOf(st, ref, j)
		}
		s, ok2 := formatNum(n, ref.fmt)
		if !ok2 {
			w.gap.add(&w.gap.fmts, ref.fmt)
			return "", false
		}
		b.WriteString(s)
	}
	return b.String(), true
}

// numFmtSupported 本层认得的 w:numFmt 取值（封闭集，出处：ECMA-376 §17.3.2.26 的那张表）。
// 表外的那一律**不猜**：中文序号（chineseCounting 一族）、天城文、来文、泰文那一族的
// 排字规则都不在这一层里，硬编一套就会在页面上写出一串没人能核对的假字。
var numFmtSupported = map[string]bool{
	"decimal":     true,
	"decimalZero": true,
	"lowerLetter": true,
	"upperLetter": true,
	"lowerRoman":  true,
	"upperRoman":  true,
	"ordinal":     true,
}

// formatNum 一个数在某种格式下的写法；认不出格式回 ok=false（调用方报警并放弃这一枚标记）。
//
// bullet／none 到不了这里：它们在 renderMarker 上面就分派走了。
func formatNum(n int, f string) (string, bool) {
	if f == "" {
		f = "decimal" // 文件没写 w:numFmt：按十进制，与 Word 的缺省一致
	} else if !numFmtSupported[f] {
		return "", false
	}
	switch f {
	case "decimalZero":
		// 至少两位（1→01，10→10）。出处：ECMA-376 对 decimalZero 的定义就是「补零到两位」。
		if n < 10 {
			return "0" + strconv.Itoa(n), true
		}
		return strconv.Itoa(n), true
	case "lowerLetter", "upperLetter":
		base := 'a'
		if f == "upperLetter" {
			base = 'A'
		}
		return letterNum(n, base), true
	case "lowerRoman", "upperRoman":
		s := romanNum(n)
		if s == "" {
			return "", false // 罗马数字只造到 3999；再大的数不硬编一串没人核过的记号
		}
		if f == "upperRoman" {
			return strings.ToUpper(s), true
		}
		return s, true
	case "ordinal":
		return strconv.Itoa(n) + ordinalSuffix(n), true
	default:
		return strconv.Itoa(n), true
	}
}

// letterNum 第 n 个字母（1→a…26→z，27→aa）。
// 26 之后的进位规则 ECMA-376 没有定义，这里取「双射 26 进制」（a…z,aa…zz,aaa…）——
// 这一条是本仓的裁定，写进 docs/docx-numbering-read-side.md，不许在别处再算一套。
func letterNum(n int, base rune) string {
	if n <= 0 {
		return ""
	}
	var rs []rune
	for n > 0 {
		n--
		rs = append([]rune{rune(int(base) + n%26)}, rs...)
		n /= 26
	}
	return string(rs)
}

// romanTable 罗马数字的加减表（从大到小贪心）。4000 以上回空串：
// Word 靠带上横线表示千倍，CSS 与这份读数都表达不了，所以这里宁可不画也不编。
var romanTable = []struct {
	v int
	s string
}{
	{1000, "m"}, {900, "cm"}, {500, "d"}, {400, "cd"}, {100, "c"}, {90, "xc"},
	{50, "l"}, {40, "xl"}, {10, "x"}, {9, "ix"}, {5, "v"}, {4, "iv"}, {1, "i"},
}

func romanNum(n int) string {
	if n <= 0 || n > 3999 {
		return ""
	}
	var b strings.Builder
	for _, r := range romanTable {
		for n >= r.v {
			b.WriteString(r.s)
			n -= r.v
		}
	}
	return b.String()
}

// ordinalSuffix 英文序数词的后缀（1st/2nd/3rd/4th，11th/12th/13th，21st）。
// 出处：英文本身的那条规则——11～13 一律 th，其余看个位。ordinalText／cardinalText
// 那一族（整 spelled-out）不在支持集里，所以这里不需要更大的数。
func ordinalSuffix(n int) string {
	if n%100 >= 11 && n%100 <= 13 {
		return "th"
	}
	switch n % 10 {
	case 1:
		return "st"
	case 2:
		return "nd"
	case 3:
		return "rd"
	}
	return "th"
}

// numRefOf 段落样式链上「最近的那一条」写的 w:numPr，链底是 docDefaults。
//
// 为什么是最近的一条而不是最靠外的：basedOn 链的语义是「后写的顶住先写的」，
// 段落自己的样式在链尾（见 chainOf 的 reverse），它带的 numPr 就是它对编号的那份意见。
// 一条链上多级样式各带不同 numId 时，Word 显示的也是段落那一枚。
func (s *styleSheet) numRefOf(styleID string) (wml.NumRef, bool) {
	if s == nil {
		return wml.NumRef{}, false
	}
	full := s.paraChain(styleID)
	for i := len(full) - 1; i >= 0; i-- {
		if full[i].num != nil {
			return *full[i].num, true
		}
	}
	if s.def.num != nil {
		return *s.def.num, true
	}
	return wml.NumRef{}, false
}

// numRefIn 一枚 pPr 里写的 w:numPr（样式表与 docDefaults 那两层用）。
// 与正文那一路共用 wml.NumPrOf：两处各判各的「写没写」就会出现两层语义分叉。
func numRefIn(raw []byte, pPr *wml.Node) *wml.NumRef {
	ref, ok := wml.NumPrOf(raw, pPr)
	if !ok {
		return nil
	}
	return &ref
}
