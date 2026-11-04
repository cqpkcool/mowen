// 衣服：BIFF8 的 FONT / FORMAT / PALETTE / XF 四张表 → 与 .xlsx 同一份 cellStyle。
//
// 为什么要有这一份而不是「.xls 先把字画出来、样式以后再说」：预览上「有格子没颜色、有粗体没加粗」
// 与「这张表本来就没排版」在用户眼里是同一件事，而两种文件的排版来源本来就不同——
// 一个是 cellXfs.xml 走 excelize 的 GetStyle，一个是这四条记录。把差别关在 styler 那两个方法里，
// 生成 CSS 的那一把尺子（html.go 的 cellHTML）仍然只有一条。
//
// 位段的落点与读法逐条对照 xlrd/formatting.py（本族承诺的第二个读者）。凡与 MS-XLS 的字段名
// 不一致处都点名了信哪一个、为什么：2026-10-26 用 32 份真机 .xls（375 枚 FONT 记录）量过色号与磅重的
// 槽位（取证脚本 scratch/xlsoracle/probe_font_layout.py）——偏移 4 那一槽同时出现 0x7FFF
// （自动颜色，212 次）与 8..63 那族调色板号（162 次），偏移 6 那一槽只出现 400/700 那族磅重
// （375 次全中）。即 xlrd 那条 <HHHHHBBB 的排法是真机写法，MS-XLS 那份字段名把它挪偏了一槽。
//
// 有四样读到但画不出来，都进页面上那句说明：斜线边框、点划族线型、非纯色图案填充、上标/下标。
// 另有一样既不读也不画（rotation 等），逐条理由写在 readXF 上面那一段。
package sheetproc

import (
	"fmt"
)

// biffStandardColour 调色板前 8 枚：这八种在各版 Excel 里都是同一组 RGB，PALETTE 记录也改不到
// （源: xlrd/formatting.py:109-111 —— initialise_colour_map 先把 b8 的前 8 枚按「invariant」登记，
// 之后才把那张 56 枚的默认表挂在 8 号往后的槽位上）。
var biffStandardColour = [8][3]byte{
	{0, 0, 0}, {255, 255, 255}, {255, 0, 0}, {0, 255, 0},
	{0, 0, 255}, {255, 255, 0}, {255, 0, 255}, {0, 255, 255},
}

// biffDefaultPalette8 BIFF8 那 56 枚默认色，落进调色板的 8..63 号（源: xlrd/formatting.py:54-66）。
//
// 这张表不是装饰：真机文件绝大多数不写 PALETTE 记录（只有用户改过「标准色」才写），
// 少了它就解不出任何一件带色的衣服——整页文字全黑、底色全无，而文件里明明写着色号。
// 逐枚抄自那份实现，行尾注释里那几枚号是它在调色板里的起点，改动时要能对上。
var biffDefaultPalette8 = [56][3]byte{
	{0, 0, 0}, {255, 255, 255}, {255, 0, 0}, {0, 255, 0}, // 8
	{0, 0, 255}, {255, 255, 0}, {255, 0, 255}, {0, 255, 255}, // 12
	{128, 0, 0}, {0, 128, 0}, {0, 0, 128}, {128, 128, 0}, // 16
	{128, 0, 128}, {0, 128, 128}, {192, 192, 192}, {128, 128, 128}, // 20
	{153, 153, 255}, {153, 51, 102}, {255, 255, 204}, {204, 255, 255}, // 24
	{102, 0, 102}, {255, 128, 128}, {0, 102, 204}, {204, 204, 255}, // 28
	{0, 0, 128}, {255, 0, 255}, {255, 255, 0}, {0, 255, 255}, // 32
	{128, 0, 128}, {128, 0, 0}, {0, 128, 128}, {0, 0, 255}, // 36
	{0, 204, 255}, {204, 255, 255}, {204, 255, 204}, {255, 255, 153}, // 40
	{153, 204, 255}, {255, 153, 204}, {204, 153, 255}, {255, 204, 153}, // 44
	{51, 102, 255}, {51, 204, 204}, {153, 204, 0}, {255, 204, 0}, // 48
	{255, 153, 0}, {255, 102, 0}, {102, 102, 153}, {150, 150, 150}, // 52
	{0, 51, 102}, {51, 153, 102}, {0, 51, 0}, {51, 51, 0}, // 56
	{153, 51, 0}, {153, 51, 102}, {51, 51, 153}, {51, 51, 51}, // 60
}

// biffAutomaticColour 色号里那枚「自动」：它说的是「用缺省色」，不是一种颜色
// （源: xlrd/formatting.py:125-126 把 colour_map[0x7FFF] 设成 None，:611 palette_epilogue 对它直接 continue）。
// 所以这一号不画也不记账：页面上的缺省文字色正是它那句话的意思，而边框那一支另有缺省（见 bordersOf）。
const biffAutomaticColour = 0x7FFF

// biffAutoColour7 XF 那四枚**七位**色号字段（四边与图案前景/背景）里的「自动」
// （源: [MS-XLS] 2.1.380 iLineStyle 的配表 clrxL/clrxR/clrxT/clrB、2.1.746 clrxFillFg：0x7F＝automatic；
// xlrd 那边取位用的掩码也是 0x7F，见 formatting.py:768-771 与 :782-783，所以 0x7FFF 那一号在这些字段里根本读不出来）。
// 边框解到这一号就落黑（Excel 的「自动」就是系统文字色，而页面的缺省也是黑——那是一处都不用损失）；
// 底色解到这一号则什么都画不出：Excel 那时装的是主题色，本层不猜，交给 fillAccount 记成「该有色却读不到」。
const biffAutoColour7 = 0x7F

// biffFont 一枚 FONT 记录里画得着的那几件（源: xlrd/formatting.py:283-295 那条 <HHHHHBBB 与其后的位段）。
type biffFont struct {
	name      string
	heightTw  int    // 字高，单位缇（1/20 磅）
	flags     uint16 // 位 0 粗体、1 斜体、2 下划线、3 删除线；4 轮廓、5 阴影是给 Macintosh 的，不读
	colour    int    // 文字色号：0..63 走进调色板，0x7FFF＝自动
	weight    int    // 100..1000，400 正常 / 700 粗体；是 flags 那一位的冗余第二份说法，见 bold 那条
	escap     byte   // 0 无、1 上标、2 下标：td 的一条 style 里没有这一型，进账不画
	underline byte   // 0 无、1 单线、2 双线、0x21/0x22 会计线
	family    byte   // 字族分类（瑞士/现代/手写…）；页面上的字族名用的是 name，这一号不读
	charset   byte   // 字符集号；浏览器自己按字族选，不读
}

// bold/italic/strike 只认 flags 那一位，不看 weight：被移植的那份实现对外用的也是这一位
// （源: xlrd/formatting.py:286-290 同时留了 f.bold 与 f.weight，读侧一路用的是 f.bold）。
// 700 而位 0 没写的那件衣服在 Excel 里也不粗——weight 是给人看的第二份说法。
func (f *biffFont) bold() bool   { return f.flags&0x01 != 0 }
func (f *biffFont) italic() bool { return f.flags&0x02 != 0 }
func (f *biffFont) strike() bool { return f.flags&0x08 != 0 }

// underlined 两条都认：写了种类没写位的那件衣服在真机语料里出现过（22 份语料里 3 枚字体走的就是这一形），
// 只认一位的症状是整片下划线静默消失。两种文件里判的都是「有没有下划线」，
// 单线还是双线页面画不出差别（CSS 的 text-decoration 只有 underline 这一型）。
func (f *biffFont) underlined() bool { return f.flags&0x04 != 0 || f.underline != 0 }

// sizePt 磅：文件里那枚是缇，换算只在这一处发生（行高那条梯子同一个口径，见 biff_sheet.go 的 readRow）。
func (f *biffFont) sizePt() float64 { return float64(f.heightTw) / 20 }

// biffXF 一件衣服的原始位段，BIFF8 那 20 字节（源: xlrd/formatting.py:722-784 那条 <HHHBBBBIiH
// 与其后两张 upkbits 清单）。这里存的是「文件里写了什么」而不是「页面怎么画」：
// 位段与 CSS 的两套命名混进一张结构，迟早会出现同一个号在两边解出不同的衣服。
type biffXF struct {
	font      int    // 字体表下标
	formatKey int    // 数字格式号：164 以上走 FORMAT 记录，以下是内置号
	align1    byte   // 位 0..2 水平、3 自动换行、4..6 垂直
	indent    int    // align2 的位 0..3
	brdbkg1   uint32 // 四边的线型号 + 左右两枚色号 + 斜线两位
	brdbkg2   uint32 // 上下两枚色号 + 斜线色号与线型 + 图案号
	brdbkg3   uint16 // 前景色号 + 背景色号
}

// 下面这一组取位方法是位段的唯一读法：调用方写 xf.leftStyle() 而不是 (brdbkg1>>0)&0xF，
// 掩码与位移集中一处，规范里一个字段名改了不会散落到七八个表达式里。
// 每一条后面的号是它在文件里的位段（源: xlrd/formatting.py:764-784）。
func (x *biffXF) halign() byte     { return x.align1 & 0x07 }        // pkd_align1 位 0..2
func (x *biffXF) wrapped() bool    { return x.align1&0x08 != 0 }     // 位 3
func (x *biffXF) valign() byte     { return (x.align1 >> 4) & 0x07 } // 位 4..6
func (x *biffXF) leftStyle() int   { return int(x.brdbkg1 & 0x0F) }  // 位 0..3
func (x *biffXF) rightStyle() int  { return int((x.brdbkg1 >> 4) & 0x0F) }
func (x *biffXF) topStyle() int    { return int((x.brdbkg1 >> 8) & 0x0F) }
func (x *biffXF) bottomStyle() int { return int((x.brdbkg1 >> 12) & 0x0F) }
func (x *biffXF) leftColour() int  { return int((x.brdbkg1 >> 16) & 0x7F) }

// rightColour 位 23..29，七位——与 leftColour 同宽。
// 这里刻意不照抄被移植的那一份：它的掩码 0x3F800000 只覆盖位 23..28，少收最高那一位
// （源: xlrd/formatting.py:769），于是色号 65（图案那族共用的「自动」）从右边界上会被读成 1。
// 规范把八个色号排成对称的四对（左与右同宽），照抄那一条就是把参考实现的笔误当账本。
// 真机语料 22 份里右色号全在 0..63，所以差分看不见这一条——它只能靠位宽推出来，也就必须写在这里。
func (x *biffXF) rightColour() int  { return int((x.brdbkg1 >> 23) & 0x7F) }
func (x *biffXF) diagDown() bool    { return x.brdbkg1&(1<<30) != 0 }
func (x *biffXF) diagUp() bool      { return x.brdbkg1&(1<<31) != 0 }
func (x *biffXF) topColour() int    { return int(x.brdbkg2 & 0x7F) }
func (x *biffXF) bottomColour() int { return int((x.brdbkg2 >> 7) & 0x7F) }
func (x *biffXF) pattern() int      { return int((x.brdbkg2 >> 26) & 0x3F) } // fill_pattern
func (x *biffXF) fgColour() int     { return int(x.brdbkg3 & 0x7F) }         // pattern_colour_index

// readXF 把一条 XF 落进表里。故意不读的字段逐条给理由（不是漏读）：
// rotation（文字斜排）、shrink_to_fit、text_direction、cell_locked/formula_hidden、
// is_style 与 parent_style_index、那六枚「本字段是否覆盖母样式」的 *_flag。
// 前四件在 CSS 的 td 里没有对应写法（斜排要另起一层 <span> 加 transform）；
// 后两件属于「样式合并」那一族，被移植的那份实现只打警告、从不合并字段
// （源: xlrd/formatting.py:1067-1087 xf_epilogue），本层与之同一条尺子，理由写在 mergeWithParent 那一条。
func (s *biffStyles) readXF(body []byte) {
	// 短于 20 字节也照样入表：号必须与格子里那个衣服号对齐。跳过的话整张表往左挪一格，
	// 症状是每一格都穿上隔壁那件衣服——比这一件少穿几样严重得多。
	if len(body) < 20 {
		s.shortXF++
	}
	s.xfs = append(s.xfs, biffXF{
		font:      int(le16(body, 0)),
		formatKey: int(le16(body, 2)),
		align1:    bodyByte(body, 6),
		indent:    int(bodyByte(body, 8) & 0x0F),
		brdbkg1:   le32(body, 10),
		brdbkg2:   le32(body, 14),
		brdbkg3:   le16(body, 18),
	})
}

// mergeWithParent 记下这一族的裁定（不与母样式合并），让它在代码里可见而不是只活在注释和提交消息里：
//
// BIFF8 格子里那个号指向「单元格 XF」，它带一个 parent_style_index 指着样式 XF，
// Excel 画的时候把两者合起来看（增量覆盖）。本层与 .xls 的第二个读者都只读单元格 XF 自己那 20 字节
// （源: xlrd/formatting.py:1067-1087 只对「母号越界／母件不是样式」打警告，从不合并字段）。
// 后果要说清：若某个写入器只写增量（真机 Excel 不这么写——它改一次格式就把整件衣服重写一遍），
// 那一格会少穿母样式那几件。本族承诺的是「与 xlrd 喂同一把尺子」，所以少穿也不自己补。
const mergeWithParent = false

// biffStyles 一份 .xls 的全局衣服区：四张表加那张调色板。
//
// 表的下标就是文件里的号，所以每张表都按记录出现次序追加、绝不跳过任何一条
// （FONT 那一族多一个例外：4 号那枚是 Excel 从不写的洞，见 readFont）。
type biffStyles struct {
	fonts   []biffFont
	xfs     []biffXF
	formats map[int]string // FORMAT 记录里的数字格式码，按号存（内置号的码不在这里，那是数字格式那一族的活）
	palette map[int]string // 色号 → 6 位 hex；不在表里的号解不出色值（见 colourAt）
	notes   []string       // 「读到了但按没写处理」那几句，由渲染层并进警告
	shortXF int            // 不足 20 字节的 XF 条数：整区读完才报得出总数（见 finish）
}

// newBiffStyles 空表加那张调色板：先铺 0..7 那八枚不变的与 56 枚默认的，
// PALETTE 记录来了再往 8 号往后覆盖（次序与源: xlrd/formatting.py:105-118 一致）。
func newBiffStyles() *biffStyles {
	s := &biffStyles{formats: map[int]string{}, palette: map[int]string{}}
	for i, c := range biffStandardColour {
		s.palette[i] = rgbHex(c)
	}
	for i, c := range biffDefaultPalette8 {
		s.palette[8+i] = rgbHex(c)
	}
	return s
}

// finish 全局衣服区读完后的收口：那条「XF 记录不足 20 字节」要说的是总条数，只能在此刻说。
func (s *biffStyles) finish() {
	if s.shortXF > 0 {
		s.notes = append(s.notes, fmt.Sprintf(
			"%d 件衣服（XF 记录）不足 20 字节，缺的那几位按文件里没写处理", s.shortXF))
	}
}

// rgbHex 三字节 → 6 位小写 hex（不含 #），与 cellStyle 里那两个色值字段同一个形状。
// 收成一个函数是因为它同时服务于「默认表」与「PALETTE 覆盖」两处：两处各数一遍迟早写出不同的零填充。
func rgbHex(c [3]byte) string { return fmt.Sprintf("%02x%02x%02x", c[0], c[1], c[2]) }

// bodyByte 越界回零，与 le16/le32 同一个口径：调用方已经在每条记录开头核过长度，
// 这里是给「核过之后再切一刀」用的兜底，畸形时宁可读出零，让上面那条按条数说话。
func bodyByte(b []byte, at int) byte {
	if at < 0 || at >= len(b) {
		return 0
	}
	return b[at]
}

// read 一条衣服区的记录落进表里；不是这四条就什么都不做。
//
// 为什么不读 FILL(0x00E2) 与 BORDER(0x00E1) 那两张表：BIFF8 的 XF 自带图案号与线型号，
// 那两张表只服务于 BIFF4 以前（源: xlrd/formatting.py:786 以后那些 bv<50／bv<80 的分支才走表号），
// 本族只收 BIFF8。STYLE(0x0293) 报的是「哪几号是内置样式」，本层不与母样式合并（见 mergeWithParent），
// 用不上。XFEXT(0x0863) 是渐变与第二底色那套扩展，被移植的那份实现整族不解析
// （它 formatting.py 里没有一处读 0x0863 的体），所以也不读——读一半再解错，症状是底色凭空换个颜色。
func (s *biffStyles) read(op uint16, body []byte, conts [][]byte) {
	switch op {
	case opFont:
		s.readFont(body, conts)
	case opFormat:
		s.readFormat(body, conts)
	case opXF:
		s.readXF(body)
	case opPalette:
		s.readPalette(body)
	}
}

// readFont 一枚字体。名字从第 14 字节起，是「短串」那一形（长度一字节）。
//
// 4 号那枚是洞：Excel 从不写第 5 条 FONT 记录，而字体号照旧把 4 算进去
// （源: xlrd/formatting.py:271-277 —— 列表长度数到 4 时先插一枚 Dummy Font 再继续往下数）。
// 不补这一枚，4 号以后每一件衣服都会穿错字体：XF 里的 font_index 是按「有洞」那张表数的。
//
// 这一枚没有字节，所以字段全是「文件里没写」那一个值；只有 weight 例外，取 400：
// 被移植的那份给它的类缺省也是 400（源: xlrd/formatting.py:249 —— Font.weight），
// 而 malformed 的文件确实会指着 4 号要一件衣服（真机语料 22 份里 11 份的表上有这一枚）。
// 对齐这一个数不改任何外观——加粗只认 flags 那一位（下面 bold 那条已写明）——
// 它换来的是差分不必为这一枚开一条豁免：其余每一件字体的每一个字段都照旧逐号比。
func (s *biffStyles) readFont(body []byte, conts [][]byte) {
	if len(s.fonts) == 4 {
		s.fonts = append(s.fonts, biffFont{name: "Dummy Font", weight: 400})
	}
	f := biffFont{
		heightTw:  int(le16(body, 0)),
		flags:     le16(body, 2),
		colour:    int(le16(body, 4)),
		weight:    int(le16(body, 6)),
		escap:     bodyByte(body, 8),
		underline: bodyByte(body, 10),
		family:    bodyByte(body, 11),
		charset:   bodyByte(body, 12),
	}
	// 名字读不出来时留空而不是报错：那一格退回网格里缺省字族，比整份文件开不开轻得多。
	if len(body) > 14 {
		segs := newSegments(body[14:], conts)
		if name, err := segs.readXLUnicodeString(1); err == nil {
			f.name = name
		}
	}
	s.fonts = append(s.fonts, f)
}

// readFormat 一条自定义数字格式：号(2) + 串（cch 两字节那一形）（源: xlrd/formatting.py:525-556）。
//
// 同一号写两遍时后写的算：真机文件里 4..25 那几枚内置号偶尔也带 FORMAT 记录
// （Excel 97 会把本地化后的格式串写进去，源: 同处那句关于 built-in keys 的注释与 :560-566 那段对照），
// 号相同内容不同时，文件里最后那一条才是这张表用的那一条。
func (s *biffStyles) readFormat(body []byte, conts [][]byte) {
	if len(body) < 2 {
		return
	}
	key := int(le16(body, 0))
	segs := newSegments(body[2:], conts)
	str, err := segs.readXLUnicodeString(2)
	if err != nil && str == "" {
		return // 一个字符都没读出来：这一条按没写处理，不替文件编一串格式码
	}
	s.formats[key] = str
}

// readPalette 覆盖调色板：条数(2) + 每条 4 字节（源: xlrd/formatting.py:577-608）。
//
// 那 4 字节是一个 0xbbggrr 形状的整数——流里的字节序就是 R,G,B,0，红在小端一头
// （源: 同处 :601 那句注释与 :604-606 那三行 red = c & 0xff）。这里直接按下标取三字节，
// 不再「先拼 int 再拆」：那一趟会把符号位搅进来，而规范说的本来就是三个字节的排法。
// 号从 8 往后排：前 8 枚是那族不变的，文件里也不覆盖它们。
func (s *biffStyles) readPalette(body []byte) {
	if len(body) < 2 {
		return
	}
	n := int(le16(body, 0))
	for i := 0; i < n; i++ {
		at := 2 + 4*i
		if at+3 > len(body) {
			return // 尾部截断：前面已经覆盖的那些照旧生效
		}
		s.palette[8+i] = rgbHex([3]byte{body[at], body[at+1], body[at+2]})
	}
}

// colourAt 色号 → hex。第二个返回值 false＝这个号在这份文件里解不出色值
// （64/65 那两枚系统色、0x51 那枚提示文字色、以及越界的号）。
// 「自动」那枚 0x7FFF 不走这一条：它说的就是用缺省色，调用方在更外面先判掉。
func (s *biffStyles) colourAt(idx int) (string, bool) {
	c, ok := s.palette[idx]
	return c, ok
}

// biffStyler .xls 那一侧的 styler：一张表的「ref → 衣服号」索引 + 全局四张表 + 一本共用的账。
//
// 账本与 styleDecoder 用的是同一个 styleLedger 结构（也同样是内嵌），所以「画不出来」那几句警告
// 在两种文件里是同一句话（出口见 sheetproc.go 的 warnUnpaintable）。
type biffStyler struct {
	styleLedger
	st      *biffStyles
	byID    map[int]*cellStyle
	xfByRef map[string]int // 这一张表里每格的衣服号；换表时整份换掉
	// famByID 衣服号 → 数字格式那一族（见 biff_numfmt.go 的 familyOf）。
	// 这一份不随 useSheet 换掉：格式码与那一族都住在全局区（FORMAT 记录与 XF 表），与是哪张表无关。
	famByID map[int]biffNumberFamily
}

// newBiffStyler 配好一个空的 .xls 解衣器。
func newBiffStyler(st *biffStyles) *biffStyler {
	return &biffStyler{st: st, byID: map[int]*cellStyle{}, xfByRef: map[string]int{}, famByID: map[int]biffNumberFamily{}}
}

// ledger 这一族的账本。
func (d *biffStyler) ledger() *styleLedger { return &d.styleLedger }

// useSheet 把一张表的衣服号索引换进来。
//
// 整份换而不是往里加：号是按格问的（spillsRight 问的是行尾以外那一格），
// 两张表同名的一格（都有 B7）若留着旧的那份，页面就会拿隔壁表的底色来挡这一表的溢出。
func (d *biffStyler) useSheet(sh *biffSheet) {
	d.xfByRef = make(map[string]int, len(sh.cells))
	for p, c := range sh.cells {
		if ref := biffCellName(p.col, p.row); ref != "" {
			d.xfByRef[ref] = c.xf
		}
	}
}

// xfAt 名为 ref 的那一格穿几号。问不到回 0 号：与 .xlsx 那一侧 xfOf 取不到当 0 是同一个形状
// （0 号正是 Excel 自己的缺省衣服）。
func (d *biffStyler) xfAt(ref string) int {
	if id, ok := d.xfByRef[ref]; ok {
		return id
	}
	return 0
}

// get 解第 id 件衣服。号越界回缺省那件而不报错：非法号在 Excel 里也当缺省处理，
// 而预览的职责是把这张表画完（与 styleDecoder.get 同一条口径）。
func (d *biffStyler) get(id int) *cellStyle {
	if s, ok := d.byID[id]; ok {
		return s
	}
	s := &cellStyle{}
	if id >= len(d.st.xfs) {
		d.byID[id] = s
		return s
	}
	xf := &d.st.xfs[id]
	d.fontOf(xf, s)
	s.fill = d.fillOf(xf)
	s.halign = biffHAlign(xf.halign())
	s.valign = biffVAlign(xf.valign())
	s.wrap, s.indent = xf.wrapped(), xf.indent
	s.numfmtCode = numfmtCodeOf(xf.formatKey, d.st.formats[xf.formatKey])
	s.numfmtIsNumeric = numfmtNumeric(xf.formatKey, d.st.formats[xf.formatKey])
	d.bordersOf(xf, s)
	d.byID[id] = s
	return s
}

// fontOf 这件衣服穿的字体：字族名、字号、四种装饰与文字色。
//
// 号越界时整支都不写（这一格沿用语网的缺省字族与字号），与「文件里没说」同一个形状：
// 编一个猜出来的字号，用户会当成文件里真有这么个数。
func (d *biffStyler) fontOf(xf *biffXF, s *cellStyle) {
	if xf.font >= len(d.st.fonts) {
		return
	}
	f := &d.st.fonts[xf.font]
	s.family, s.sizePt = f.name, f.sizePt()
	s.bold, s.italic, s.strike = f.bold(), f.italic(), f.strike()
	s.underline = f.underlined()
	if f.escap == 1 || f.escap == 2 {
		d.superscript++ // 上标/下标：td 的一条 style 里没有这一型，点名而不画
	}
	if f.colour == biffAutomaticColour {
		return // 「自动」＝用缺省色：不是损失，也不是一个颜色
	}
	col, ok := d.st.colourAt(f.colour)
	if !ok {
		d.unresolvedColor++
		return
	}
	s.color = col
}

// fillOf 底色：XF 自带的图案号 + 前景色号（源: xlrd/formatting.py:780-784 那两位段）。
//
// 只取前景那一枚，与 .xlsx 那一侧 fillOf 取 fl.Color[0] 是同一件衣服：两种格式在这里都只给出
// 「一个颜色」，图案的第二色（background_colour_index）两边都不读，于是「斜纹刷成一色」的
// 症状在两种文件里也一致。这笔账走共用的 fillAccount（见 styles.go 那一条），所以
// 「图案号 0＝不填」「16 枚以内才叫有底色却读不到色」这些判定两边逐字相同。
//
// 色号解不出时这里**不记** unresolvedColor：那一处损失由 fillAccount 记成「该有色却读不到」，
// 与 .xlsx 那一侧逐字同一句（它 fillOf 走的也是 normHex 而不问色号能不能解）。
// 边框那一支相反：那里照旧记，因为 .xlsx 的 colorOf 在同样情形下也记（styles.go:246），两边仍是一句话。
func (d *biffStyler) fillOf(xf *biffXF) string {
	pattern := xf.pattern()
	if pattern == 0 {
		return "" // 文件里明写着「不填」
	}
	col := ""
	if fg := xf.fgColour(); fg != biffAutoColour7 {
		col, _ = d.st.colourAt(fg) // 解不出就是解不出：空串交给下面那条账，不在这里重复记一笔
	}
	d.fillAccount(pattern, col)
	return col
}

// bordersOf 四条边加斜线。线型号 0..13 直接落进 borderCSS 那张表：
// BIFF8 那四位线型号与 OOXML 的线型名是同一条次序（none, thin, medium, dashed, dotted, thick,
// double, hair, mediumDashed, dashDot, mediumDashDot, dashDotDot, mediumDashDotDot, slantDashDot，
// 源: [MS-XLS] 2.1.380 iLineStyle 与 excelize styles.go:1060 那串 styleBorders），
// 所以两边下标就是同一个号，不需要第三张对照表。
// 这条对应由 biff_style_test.go 里「1 号解出 1px solid、2 号解出 2px solid」那条钉住；
// 越界的号按没写处理，与 .xlsx 那一侧 b.Style >= len(borderCSS) 那一支同一个形状。
func (d *biffStyler) bordersOf(xf *biffXF, s *cellStyle) {
	if xf.diagUp() || xf.diagDown() {
		d.diagonal++ // 对角线：CSS 的四边里没有这一型，点名而不画
	}
	for i, side := range [4]struct{ style, colour int }{
		{xf.leftStyle(), xf.leftColour()},
		{xf.rightStyle(), xf.rightColour()},
		{xf.topStyle(), xf.topColour()},
		{xf.bottomStyle(), xf.bottomColour()},
	} {
		if side.style <= 0 || side.style >= len(borderCSS) {
			continue // 0＝这一边没线；越界＝号不认识，不猜一种线型
		}
		cell := borderCSS[side.style]
		if cell.width == "" {
			continue
		}
		if cell.dashDot {
			d.dashDot++
		}
		col := ""
		if side.colour != biffAutoColour7 {
			if c, ok := d.st.colourAt(side.colour); ok {
				col = c
			} else {
				d.unresolvedColor++
			}
		}
		if col == "" {
			col = "000000" // Excel 的边框没写颜色时是黑，这一条是线型自带的缺省
		}
		s.border[i] = cell.width + " " + cell.style + " #" + col
	}
}

// BIFF8 水平对齐号（源: [MS-XLS] 2.1.379 hor_align；xlrd 那边把这整包原样存成 XFAlignment.hor_align）。
// 0 是 General：页面那一侧按数据类型自己判左右，见 alignsRightGeneral。
// 6「跨列居中」与 7「两端对齐」在 CSS 的 td 里没有对应型，各取词表里最接近的一个词并在注释里点名：
// 6 落 center（只能在一格之内居中），7 落 distributed——那正是 .xlsx 那一侧 a.Horizontal 给出的同一个词
// （源: styles.go:145 原样收下 excelize 的串），页面那一侧再把 distributed 画成 justify（见 html.go 的 text-align 那一段）。
const (
	biffHGeneral  = 0 // 真机上占绝大多数：273,000 格普通数据里 269,247 枚是这一号（取证 probe_align.py）
	biffHLeft     = 1
	biffHCenter   = 2
	biffHRight    = 3
	biffHFill     = 4 // 「重复填充」：把这一格的内容横向刷满右侧空格，CSS 没有这一型
	biffHCenterAc = 6
	biffHDistrib  = 7
)

// biffHAlign 号 → cellStyle.halign 那七个字之一。认不出的号回 general：
// 那正是「文件里没说」的那一号，也是最不会替文件编一个对齐的一型。
func biffHAlign(v byte) string {
	switch v {
	case biffHLeft:
		return "left"
	case biffHCenter, biffHCenterAc:
		return "center"
	case biffHRight:
		return "right"
	case biffHFill:
		return "fill"
	case biffHDistrib:
		return "distributed"
	}
	return "general"
}

// BIFF8 垂直对齐号（源: [MS-XLS] 2.1.493 vert_align；3 那一枚在 BIFF8 里的名字是 JUSTIFY_LOW）。
const (
	biffVTop         = 0 // 真机上极少：32 份语料 273,000 格里只有 9 枚（取证 probe_align.py）
	biffVCenter      = 1
	biffVBottom      = 2 // 普通格子的这一号：Excel 把「没说」写成 2 而不是 0，所以它不是缺省值而是一种声明
	biffVJustify     = 3
	biffVDistributed = 4
)

// biffVAlign 号 → cellStyle.valign。与水平那一族同一处置：3「两端对齐（自下）」与 4「分散对齐」在 CSS 里
// 没有对应型，都收进 .xlsx 那一侧也会给出的 "justify"，页面再把它画成 middle（见 html.go 里 valign 那一段）。
// 认不出的号（5..7）回空串＝「文件里没说」，对应的声明就不写出去。
func biffVAlign(v byte) string {
	switch v {
	case biffVTop:
		return "top"
	case biffVCenter:
		return "center"
	case biffVBottom:
		return "bottom"
	case biffVJustify, biffVDistributed:
		return "justify"
	}
	return ""
}
