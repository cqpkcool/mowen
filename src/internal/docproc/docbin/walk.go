package docbin

import "strings"

// 遍历正文要认的几个控制字符（[MS-DOC] §2.9，wordcraft crates/docbin/src/lib.rs:360-487）。
const (
	chCellMark = 0x07 // 单元格结束
	chSectMark = 0x0C // 节结束（同时是那一节最后一段的段落标记）
	chFieldBeg = 0x13 // 域开始
	chFieldSep = 0x14 // 域代码 / 域结果分界
	chFieldEnd = 0x15 // 域结束
	chLineBrk  = 0x0B // 软换行
	chTab      = '\t' // 0x09 制表符：不是要丢的控制字符，是排版
	chPicture  = 0x01 // 内联图片锚点
	chNoteRef  = 0x02 // 脚注/尾注引用
	chDrawn    = 0x08 // 浮动对象锚点
	chNoBrkHy  = 0x1E // 不换行连字符
	chSoftHy   = 0x1F // 软连字符
)

// runBuild 正在累积的一段文字：同样的 charFlags 一路并进同一个 builder。
//
// 逐字符拼装必须用 builder：一份三千字的段落若按 string += 累积是九千万字节的重复拷贝，
// 而 .doc 里这种整篇没有格式变化的段落非常常见。
type runBuild struct {
	b    strings.Builder
	f    charFlags
	link string
}

// paraBuild 正在累积的段落。
//
// 这里**没有**「本段样式的字符格式」当起点：段落样式是在段落标记上才读到的，
// 而那一刻这一段的字符早已推完（wordcraft lib.rs:367 与 :395 的先后顺序如此），
// docx 一族同口径（styleOf 只看 w:rPr）。起点恒为零值这条判据写在 pushChar 里。
type paraBuild struct {
	runs []runBuild
}

// push 打一个字符；格式变了才起新的一段（lib.rs:301-317 的 ParaBuild::push）。
func (pb *paraBuild) push(c rune, f charFlags, link string) {
	if n := len(pb.runs); n > 0 && pb.runs[n-1].f == f && pb.runs[n-1].link == link {
		pb.runs[n-1].b.WriteRune(c)
		return
	}
	pb.runs = append(pb.runs, runBuild{f: f, link: link})
	pb.runs[len(pb.runs)-1].b.WriteRune(c)
}

// text 累积到的可见文本（判「这一段是不是空的」用）。
func (pb *paraBuild) text() string {
	var total int
	for i := range pb.runs {
		total += pb.runs[i].b.Len()
	}
	if total == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(total)
	for i := range pb.runs {
		b.WriteString(pb.runs[i].b.String())
	}
	return b.String()
}

// fieldBuild 域累积状态（lib.rs:504-508）：instr 收分隔符之前的域代码，
// result 收之后的域结果——**结果才是用户在 Word 里看见的东西**。
type fieldBuild struct {
	depth  int
	instr  strings.Builder
	result []fieldChar
	sep    bool
}

type fieldChar struct {
	c rune
	f charFlags
}

// walk 走一段 CP 区间，产出段落序列（lib.rs:328-500 的 walk）。
//
// 区间上界夹到最后一枚 piece 的 CP：畸形 FIB 自称有几亿字符时，这里走的是**真实存在**
// 的文字量而不是那个数字。读不通的整段（piece 之间的空洞、被截断的 piece）按 next 一次跳掉。
func (r *reader) walk(cpStart, cpEnd uint32) []Para {
	cpEnd = min(cpEnd, r.pieces.cpEnd())
	var out []Para
	var pb paraBuild
	var field *fieldBuild
	cp := cpStart
	for cp < cpEnd {
		c, units, ok, next := r.pieces.charAt(r.word, cp)
		if !ok {
			cp = next
			continue
		}
		switch c {
		case '\r', chCellMark, chSectMark:
			out = r.closePara(&pb, cp, c == chCellMark, c == chSectMark, out)
		case chFieldBeg:
			if field != nil {
				field.depth++
			} else {
				field = &fieldBuild{depth: 1}
			}
		case chFieldSep:
			if field != nil && field.depth == 1 && !field.sep {
				field.sep = true
			}
		case chFieldEnd:
			if field != nil {
				if field.depth > 1 {
					field.depth--
				} else {
					r.finishField(&pb, field)
					field = nil
				}
			}
		case chPicture:
			r.drops.pictures++
		case chDrawn:
			r.drops.drawn++
		case chNoteRef:
			r.drops.notes++
		case chSoftHy:
			// 软连字符丢掉，与 docx 一族同口径（docx_inline.go 的 "softHyphen" 分支）：
			// U+00AD 在预览页里是一个看不见的字符，留着它只会让「复制出去的文字」多一根刺。
		case chNoBrkHy:
			r.pushChar(&pb, cp, '\u2011', field)
		case chLineBrk:
			r.pushChar(&pb, cp, '\n', field)
		case chTab:
			// 制表符必须留下：真机那份 2013 文件里 150 个 0x09 全是目录与前导对齐的制表位，
			// 当成「控制字符」丢掉会让目录变成一串挤在一起的文字。
			// docx 一族同口径（docx_inline.go 的 "tab" 分支给的是 "\t"）。
			r.pushChar(&pb, cp, '\t', field)
		default:
			if c < 0x20 {
				// 其余控制字符都是 Word 的内部占位（0x0E 图形锚点、0x16/0x17 EM 域界、0x05 批注引用…），
				// 在 Markdown 里没有对应形状。总数要报给用户，按码点的分布留给测试看：
				// 一份真机文件在这里抓到过 150 个占位符，只有分布能说明那 150 个到底是什么。
				r.drops.other++
				r.otherKinds[c]++
			} else {
				r.pushChar(&pb, cp, c, field)
			}
		}
		cp += units
	}
	if pb.text() != "" {
		out = append(out, pb.take(paraFacts{}))
	}
	return out
}

// closePara 落一个段落标记：查它的 PAPX，把段样式与直接格式算完再收尾。
func (r *reader) closePara(pb *paraBuild, cp uint32, cell, sect bool, out []Para) []Para {
	// 标记的 PAPX 覆盖的是**它结束的那一段**，所以拿标记自己的 FC 去查（lib.rs:363-365）。
	fcMark, _ := r.pieces.fcOfCp(cp)
	istd, papx := r.papxB.papx(r.word, fcMark)
	f := decodePara(papx)
	f.cellMark = cell
	f.sectionEnd = sect
	p := pb.take(f)
	// istd 认不出来（越界或无名）时 StyleName 留空：上层按普通段落处理，
	// 而不是猜一个样式名——猜错的判据比没有判据更难查。
	if st, ok := r.styles.at(istd); ok {
		p.StyleName = st.name
	}
	*pb = paraBuild{}
	return append(out, p)
}

// take 收走累积器产出一段，并把累积器清空（lib.rs:395 的 std::mem::take）。
func (pb *paraBuild) take(f paraFacts) Para {
	done := *pb
	*pb = paraBuild{}
	p := Para{
		InTable:    f.inTable,
		RowEnd:     f.ttp,
		CellMark:   f.cellMark,
		SectionEnd: f.sectionEnd,
		Depth:      f.depth,
		ListID:     f.listID,
		ListLevel:  f.listLevel,
		HasOutline: f.hasOutline,
		OutlineLvl: f.outlineLvl,
	}
	for _, m := range f.merges {
		p.Merges = append(p.Merges, Merge{First: m.first, Lim: m.lim})
	}
	for _, rb := range done.runs {
		p.Runs = append(p.Runs, Run{
			Text:        rb.b.String(),
			Bold:        rb.f.bold,
			Italic:      rb.f.italic,
			Underline:   rb.f.underline,
			Strike:      rb.f.strike,
			Superscript: rb.f.superscript,
			Font:        rb.f.font,
			Link:        rb.link,
		})
	}
	return p
}

// pushChar 一个可见字符：算出它自己的字符格式，再按在不在域里决定送去哪。
//
// 格式起点写死成零值而不是段样式：见 paraBuild 的注释——wordcraft 的 walker 到这里也是零值
// （样式在段落标记上才落到 props 上，那时这一段的字符早已推完），本仓 docx 一族同口径。
func (r *reader) pushChar(pb *paraBuild, cp uint32, c rune, field *fieldBuild) {
	fc, _ := r.pieces.fcOfCp(cp)
	var base charFlags
	f := charProps(r.chpxB.chpx(r.word, fc), r.fonts, base)
	r.pieces.applyPrm(&f, cp, r.fonts, base)
	if field != nil {
		if field.sep {
			field.result = append(field.result, fieldChar{c: c, f: f})
		} else {
			field.instr.WriteRune(c)
		}
		return
	}
	pb.push(c, f, "")
}

// finishField 域结束：HYPERLINK 把结果文字带上当链接；其余域只留结果文本（lib.rs:512-525）。
//
// 非链接域不产对象：目录、页码、交叉引用在 Word 里显示的就是**结果**，
// 把域代码写进 Markdown 只会多出一行没人看得懂的 \* MERGEFORMAT。
func (r *reader) finishField(pb *paraBuild, f *fieldBuild) {
	instr := strings.TrimSpace(f.instr.String())
	if target, ok := hyperlinkTarget(instr); ok {
		for _, x := range f.result {
			pb.push(x.c, x.f, target)
		}
		return
	}
	if len(f.result) > 0 {
		r.drops.fields++
	}
	for _, x := range f.result {
		pb.push(x.c, x.f, "")
	}
}

// hyperlinkTarget `HYPERLINK "url"` / `HYPERLINK url \l "bookmark"` → 链接目标
// （内部跳转折成 "#书签名"）；不是链接域时 ok=false（lib.rs:529-554）。
func hyperlinkTarget(instr string) (string, bool) {
	rest, ok := strings.CutPrefix(instr, "HYPERLINK")
	if !ok {
		if rest, ok = strings.CutPrefix(instr, "hyperlink"); !ok {
			return "", false
		}
	}
	tokens := strings.Fields(rest)
	if len(tokens) == 0 {
		return "", false
	}
	var quoted, local string
	for i := 0; i < len(tokens); i++ {
		switch tokens[i] {
		case `\l`:
			local = ""
			if i+1 < len(tokens) {
				local = strings.Trim(tokens[i+1], `"`)
				i++
			}
		case `\o`, `\m`, `\n`, `\t`:
			i++ // 这几个开关各带一个值，那个值不是地址
		default:
			if quoted == "" {
				quoted = strings.Trim(tokens[i], `"`)
			}
		}
	}
	if local != "" {
		return "#" + local, true
	}
	return quoted, true
}
