package docbin

// charFlags 一个字符在 Markdown 里还剩得下的那几项强调样式。
//
// 刻意不是 wordcraft 那份 CharProps 的全集：颜色、字号、高亮、上下标负值在小游戏外的
// 这份出口里没有对应的形状（Markdown 没有着色，预览页也不读字号）。
// 少一项不是漏——是这条链上没人消费它；等真有消费者再往两边同时加。
//
// 判据逐字抄自 wordcraft crates/docbin/src/fmt.rs:118-188（apply_char）。
type charFlags struct {
	bold        bool
	italic      bool
	underline   bool
	strike      bool
	superscript bool
	// font 只带原名，不参与 Markdown 形状：它是 styleOf 那头等宽判据的输入，
	// 判「是不是代码字体」的规矩全仓只有 impl.monoFont 一处（两族共用）。
	font string
}

// setToggle 开关型操作数的四种落法：开、关、按 base 取反、保持不变（fmt.rs:107-114）。
//
// 0x80/0x81 这两支不是装饰：Word 的「取消加粗」在 grpprl 里就是往继承值上打一个 invert，
// 只认 0/1 的话，一份手动取消过加粗的老文档会整篇粗体回来。
func setToggle(p *bool, t toggleKind, base bool) {
	switch t {
	case toggleOn:
		*p = true
	case toggleOff:
		*p = false
	case toggleInvert:
		*p = !base
	case toggleKeep:
	}
}

// u16Of 操作数前两字节（不足给 0,false）——和 Rust 那边 `match p.operand { [b0,b1,..] }` 同口径。
func u16Of(p prl) (uint16, bool) {
	if len(p.operand) < 2 {
		return 0, false
	}
	return u16le(p.operand, 0), true
}

// firstByte 操作数第一字节，缺失给 0（apply_char 里的 unwrap_or(0)）。
func firstByte(p prl) byte {
	if len(p.operand) == 0 {
		return 0
	}
	return p.operand[0]
}

// applyChar 把一条字符类 sprm 打到 p 上；base 是样式链给出的值，供 invert 用。
func applyChar(p *charFlags, prl prl, base charFlags, fonts []string) {
	switch prl.op {
	case opCBold:
		setToggle(&p.bold, toggleOf(prl), base.bold)
	case opCItalic:
		setToggle(&p.italic, toggleOf(prl), base.italic)
	case opCStrike:
		setToggle(&p.strike, toggleOf(prl), base.strike)
	case opCKul:
		// Kul 是「下划线画法」而不是开关：0 表示没有下划线（fmt.rs:127-146 的整张表里，
		// 对 Markdown 只有「有线/没线」两种结果）。
		p.underline = firstByte(prl) != 0
	case opCHpsPos:
		// sprmCFPos 以半点计：正数上标、负数下标、0 回基线（fmt.rs:166-174）。
		// 下标在 Markdown 里没有不吞字的写法，按「不是上标」处理。
		if v, ok := u16Of(prl); ok {
			p.superscript = int16(v) > 0
		}
	case opCFtc0:
		// 操作数是**字体表下标**，不是字体名（fmt.rs:175-179）：下标越界就当没设。
		if i, ok := u16Of(prl); ok && int(i) < len(fonts) {
			p.font = fonts[i]
		}
	case opCIstd:
		// 字符样式（sprmCISTD）不在这里解：wordcraft 同样留空（fmt.rs:185
		// 「resolved separately through the style table」），而本仓的样式判据在 impl 那一侧。
	}
}

// charProps 一条 grpprl 打到 base 上（lib.rs:634-642 的 char_props）。
//
// sgc==2 那道过滤是**承重**的：ChpxFkp 页里偶尔混进段落类 sprm（写手把两份 grpprl 拼在一处），
// 不过滤就会拿一条 sprmPInTable 去改字符属性，而它撞在上标的 opcode 上。
func charProps(grpprl []byte, fonts []string, base charFlags) charFlags {
	p := base
	for _, prl := range iterSprm(grpprl) {
		if prl.sgc() == 2 {
			applyChar(&p, prl, base, fonts)
		}
	}
	return p
}

// applyPrm 把 piece 自带的 Prm 打进字符属性（lib.rs:610-631）。
//
// 少了这一头的表现是「Word 里粗体的整句，预览里是正文」：老写入器偏爱在 piece 级设格式。
func (pt *pieceTable) applyPrm(p *charFlags, cp uint32, fonts []string, base charFlags) {
	isprm, val, grpprl, has := pt.piecePrm(cp)
	if !has {
		return
	}
	if grpprl == nil {
		op, ok := fromPrm0(isprm)
		if !ok {
			return
		}
		prl := prl{op: op, operand: []byte{val}}
		if prl.sgc() == 2 {
			applyChar(p, prl, base, fonts)
		}
		return
	}
	for _, x := range iterSprm(grpprl) {
		if x.sgc() == 2 {
			applyChar(p, x, base, fonts)
		}
	}
}

// paraFacts 段落标记的 PAPX 折出来的事实：形状判据（大纲、列表）+ 表格成员关系。
type paraFacts struct {
	outlineLvl int // 原样存 0..8（8 = 正文级，不是标题）；判「几级标题」在 impl.styles 那一份
	hasOutline bool
	inTable    bool
	ttp        bool // 这一段的标记同时是行末标记
	cellMark   bool // 标记本身是 0x07（单元格结束），由 walker 置
	sectionEnd bool // 标记本身是 0x0C（这一节到此结束），由 walker 置
	depth      int  // sprmPItap：表格嵌套深度，>1 时上层降级成普通段落
	merges     []mergeRange
	listLevel  int
	listID     int // 0 = 不在列表里
}

// mergeRange 横向合并覆盖的格号区间 [first, lim)（[MS-DOC] sprmTMerge）。
type mergeRange struct {
	first, lim uint8
}

// decodePara 读一段 PAPX（lib.rs:370-392 与 table.rs:78-104 的合并版）。
//
// 两处原本各走一遍同一条 grpprl：walker 取 ilvl/ilfo/大纲，table::decode 取成员关系。
// 这里一趟走完，因为对本模块而言它们是同一次「这个标记说明了什么」。
func decodePara(papx []byte) paraFacts {
	var f paraFacts
	for _, prl := range iterSprm(papx) {
		switch prl.op {
		case opPInTable:
			f.inTable = firstByte(prl) != 0
		case opPTtp:
			f.ttp = firstByte(prl) != 0
		case opPItap:
			// 4 字节带符号；负数按 0（table.rs:91 的 .max(0)）。
			if len(prl.operand) >= 4 {
				if v := int32(u32le(prl.operand, 0)); v > 0 {
					f.depth = int(v)
				}
			}
		case opTMerge:
			// 操作数是一对格号 (itcFirst, itcLim)，b>a 才算一次合并（table.rs:110-115）。
			if len(prl.operand) >= 2 {
				a, b := prl.operand[0], prl.operand[1]
				if b > a {
					f.merges = append(f.merges, mergeRange{first: a, lim: b})
				}
			}
		case opPOutlvl:
			// 8 是正文级不是第八级标题——这一条留给 styles.HeadingLevel 判，
			// 两边（docx 的 w:outlineLvl 与这里的 sprmPOutLvl）都在同一个数上表示正文。
			f.outlineLvl, f.hasOutline = int(min(firstByte(prl), byte(8))), true
		case opPIlvl:
			f.listLevel = int(min(firstByte(prl), byte(8)))
		case opPIlfo:
			if v, ok := u16Of(prl); ok {
				f.listID = inListOf(int(int16(v)))
			}
		}
	}
	return f
}

// inListOf sprmPIlfo 的操作数 → 列表编号（lib.rs:574-579 的 num_of）。
//
// 0x0001..0x07FE 是 1 起的 LFO 下标，-0x07FE..-1 是它的取负写法（那种写法要求保留段落自己的
// 缩进）；0 与 -0x07FF 表示不在列表里。两路都交给同一个正数，缩进差异在本出口里没有落点。
func inListOf(ilfo int) int {
	if (ilfo >= 0x0001 && ilfo <= 0x07FE) || (ilfo >= -0x07FE && ilfo <= -1) {
		if ilfo < 0 {
			return -ilfo
		}
		return ilfo
	}
	return 0
}

// styleAt 一条样式对 walker 有用的部分：它的名字（也是本模块的键）。
type styleAt struct {
	name string
}

// sheet 样式表算完的结果。
//
// **键用样式名**而不是 wordcraft 的 style_id(name)：那份转换（"heading 1"→"Heading 1"）
// 存在的全部理由是它的 docx reader 拿 w:styleId 当键。本仓的样式表 impl.styles 也拿 styleId，
// 而 .doc 根本没有 styleId 这个东西——只有名字。多抄那三十行转换，只会让
// 「同一个键在两条链上是怎么来的」多一个要说清的地方，判据一条都没多。
type sheet struct {
	byIndex []styleAt // 下标 = istd，越界由调用方夹掉
	entries []StyleEntry
}

func (s sheet) at(istd uint16) (styleAt, bool) {
	i := int(istd)
	if i < 0 || i >= len(s.byIndex) || s.byIndex[i].name == "" {
		return styleAt{}, false
	}
	return s.byIndex[i], true
}

// maxStyleDepth 样式链最多跟多少跳；更长的链来自损坏文件（fmt.rs:371）。
const maxStyleDepth = 16

// buildSheet 把 STD 记录摊成链算好的样式表（fmt.rs:333-368 的 stylesheet 的裁剪版）。
//
// 链上的**字符格式这里不算**：wordcraft 的 walker 也拿不到它——段落样式是在段落标记上才读到的
// （lib.rs:367），而那一瞬间这一段的所有文字已经推完、累积器也归零了（lib.rs:395），
// 所以 run 的直接格式一律从「无样式」起算。本仓的 docx 一族同口径（styleOf 只看 w:rPr，
// 不看样式继承）。留在这里只会多一条谁都不读的链。
func buildSheet(raw []rawStyle) sheet {
	s := sheet{byIndex: make([]styleAt, len(raw))}
	for istd, st := range raw {
		// 无名样式占一格但不导出：wordcraft 也是 `if st.name.is_empty() { continue }`。
		if st.name == "" {
			continue
		}
		s.byIndex[istd] = styleAt{name: st.name}
		e := StyleEntry{Name: st.name, Type: styleType(st.stk)}
		// 大纲级别顺着链找（父样式设了级别、子样式没设时，Word 里子样式仍算那个级别），
		// 链是根在前，所以后写覆盖先写＝自己的设置赢（fmt.rs:355-357 同一走法）。
		for _, i := range styleChain(raw, istd) {
			if l, ok := outlineOf(raw[i].papx); ok {
				e.OutlineLvl, e.HasOutline = l, true
			}
		}
		if b, ok := baseOf(raw, istd); ok {
			e.BasedOn = raw[b].name
		}
		s.entries = append(s.entries, e)
	}
	return s
}

// outlineOf 一段 grpprl 里的 sprmPOutLvl（样式链用它取大纲级别，fmt.rs:322-326）。
func outlineOf(grpprl []byte) (int, bool) {
	lvl := -1
	for _, prl := range iterSprm(grpprl) {
		if prl.sgc() == 1 && prl.op == opPOutlvl {
			lvl = int(min(firstByte(prl), byte(8)))
		}
	}
	if lvl < 0 {
		return 0, false
	}
	return lvl, true
}

// styleType stk → impl 那边用的类型名（fmt.rs:345-349）。
func styleType(stk uint8) string {
	switch stk {
	case 2:
		return "character"
	case 3:
		return "table"
	case 4:
		return "numbering"
	}
	return "paragraph"
}

// baseOf 样式 istd 的父亲（fmt.rs:375-379）：
// istdBase 指向的必须存在且**有名**，0x0FFF 与自己都算没有父亲。
func baseOf(raw []rawStyle, istd int) (int, bool) {
	if istd < 0 || istd >= len(raw) {
		return 0, false
	}
	b := int(raw[istd].istdBase)
	if b == 0x0FFF || b == istd || b >= len(raw) || raw[b].name == "" {
		return 0, false
	}
	return b, true
}

// styleChain 自己与所有祖先，根在前、自己在后；成环或超深就剪断（fmt.rs:383-396）。
func styleChain(raw []rawStyle, istd int) []int {
	chain := []int{istd}
	cur := istd
	for len(chain) < maxStyleDepth {
		b, ok := baseOf(raw, cur)
		if !ok {
			break
		}
		saw := false
		for _, x := range chain {
			if x == b {
				saw = true
				break
			}
		}
		if saw {
			break
		}
		chain = append(chain, b)
		cur = b
	}
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain
}
