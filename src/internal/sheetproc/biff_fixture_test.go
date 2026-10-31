package sheetproc

// 合成 .xls 夹具：Excel 产出的文件不进仓库，夹具在代码里现造（与 docbin/fixture_test.go 同规矩）。
//
// 为什么必须有合成件：真机语料只能证明「写规矩的那部分我读对了」，
// 而拒绝路径（旧版 BOF、FILEPASS、没有 Workbook 流、isst 指到表外、被截断的 MULRK）
// 在真文件里一条都碰不到——那些字节只有现造才拿得出。
//
// 现造的字节不作数自证：每条夹具都会经 synth() 落进 MOWEN_BIFF_SYNTH 指的那个目录，
// 再由仓库外的 scratch/xlsoracle/oracle.py 读一遍、compare.py 逐格比对。
// 也就是「夹具的字节先让被移植的真实现（xlrd）认账，再拿它跟本层比」。

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf16"
)

// ---------------------------------------------------------------------------
// 最小 [MS-CFB] 容器（v3：512 字节扇区，无 ministream）
//
// 这一节是 internal/docproc/docbin/fixture_test.go:33-220 的同法移植件：
// 那边的 cfbFile 已被 docbin 的容器读侧跑过几百条夹具，形状可信；mscfb 只有读侧，
// 写侧只能自己按规范摊。

const (
	cfbSectorSize   = 512
	cfbDirEntrySize = 128
	cfbMiniCutoff   = 4096
	cfbEndOfChain   = uint32(0xFFFFFFFE)
	cfbFreeSector   = uint32(0xFFFFFFFF)
	cfbFatSector    = uint32(0xFFFFFFFD)
	cfbNoStream     = uint32(0xFFFFFFFF)
)

// cfbStream 容器根目录下的一条流。
type cfbStream struct {
	name string
	data []byte
}

// cfbFile 把若干条流摊成一间复合文件：头部 + 流正文扇区 + 目录扇区 + FAT 扇区。
//
// 每条流补齐到「至少 4096 且是扇区大小的整数倍」：短于 4096 的流按规范要住进 ministream，
// 那还得搭一张 miniFAT 加一串 64 字节小扇区。补齐不是偷懒——BIFF 的读者走到最后一条
// EOF 就停，尾部多出来的零永远走不到（这一点也由 oracle 那趟复核）。
func cfbFile(streams []cfbStream) []byte {
	bodies := make([][]byte, len(streams))
	sectorCounts := make([]int, len(streams))
	for i, s := range streams {
		n := len(s.data)
		if n < cfbMiniCutoff {
			n = cfbMiniCutoff
		}
		if n%cfbSectorSize != 0 {
			n += cfbSectorSize - n%cfbSectorSize
		}
		buf := make([]byte, n)
		copy(buf, s.data)
		bodies[i] = buf
		sectorCounts[i] = n / cfbSectorSize
	}

	dirCount := len(streams) + 1
	dirSectors := (dirCount + cfbSectorSize/cfbDirEntrySize - 1) / (cfbSectorSize / cfbDirEntrySize)

	firstOf := make([]uint32, len(streams))
	cursor := uint32(0)
	for i, sc := range sectorCounts {
		firstOf[i] = cursor
		cursor += uint32(sc)
	}
	firstDir := cursor
	cursor += uint32(dirSectors)
	fatSectors := 1
	for {
		need := (int(cursor) + fatSectors + cfbSectorSize/4 - 1) / (cfbSectorSize / 4)
		if need == fatSectors {
			break
		}
		fatSectors = need
	}
	firstFat := cursor
	totalSectors := int(firstFat) + fatSectors

	fat := make([]uint32, fatSectors*cfbSectorSize/4)
	for i := range fat {
		fat[i] = cfbFreeSector
	}
	chain := func(first uint32, count int) {
		for k := 0; k < count; k++ {
			if k == count-1 {
				fat[int(first)+k] = cfbEndOfChain
			} else {
				fat[int(first)+k] = uint32(int(first) + k + 1)
			}
		}
	}
	for i, sc := range sectorCounts {
		chain(firstOf[i], sc)
	}
	chain(firstDir, dirSectors)
	for k := 0; k < fatSectors; k++ {
		fat[int(firstFat)+k] = cfbFatSector
	}

	out := make([]byte, cfbSectorSize*(1+totalSectors))
	putSector := func(sn uint32, b []byte) {
		copy(out[cfbSectorSize*(1+int(sn)):], b)
	}
	for i, b := range bodies {
		putSector(firstOf[i], b)
	}
	for k := 0; k < fatSectors; k++ {
		putSector(uint32(int(firstFat)+k), u32sToBytes(fat[k*cfbSectorSize/4:(k+1)*cfbSectorSize/4]))
	}

	// 目录扇区先整片填 0xFF：未用的格子必须把三个兄弟指针写成 NOSTREAM，
	// 写成 0 会让读侧一路递归回 0 号格子（那边是根）。
	dirBuf := make([]byte, dirSectors*cfbSectorSize)
	for i := range dirBuf {
		dirBuf[i] = 0xFF
	}
	writeDir := func(slot int, e []byte) { copy(dirBuf[slot*cfbDirEntrySize:], e) }
	writeDir(0, cfbRootEntry(dirChild(dirCount)))
	for i, s := range streams {
		right := cfbNoStream
		if i+1 < len(streams) {
			right = uint32(i + 2)
		}
		// 流的长度声明：够 4096 的按真实字节数声明（扇区尾那截是留白，读侧只认这个数，真机 Excel 也是这样）；
		// 短于 4096 的按规范必须住进 ministream，那还得搭一张 miniFAT 加一串 64 字节小扇区，本夹具不搭那一套
		// （真机里的 Workbook 极少这么小），只能连留白一起声明。代价是这种流尾多出零字节，会被读成一串
		// op=0 的空记录再走到头——所以「记录被截断」那条判据得先把流铺过 4096 再断，见那个测试。
		size := uint64(len(bodies[i]))
		if len(s.data) >= cfbMiniCutoff {
			size = uint64(len(s.data))
		}
		writeDir(i+1, cfbStreamEntry(s.name, right, firstOf[i], size))
	}
	putSector(firstDir, dirBuf)

	writeCFBHeader(out, fatSectors, firstDir, firstFat)
	return out
}

// dirChild 根目录的第一条流的下标；一条流都没有时给 NOSTREAM。
func dirChild(dirCount int) uint32 {
	if dirCount <= 1 {
		return cfbNoStream
	}
	return 1
}

func u32sToBytes(a []uint32) []byte {
	b := make([]byte, len(a)*4)
	for i, v := range a {
		binary.LittleEndian.PutUint32(b[i*4:], v)
	}
	return b
}

// writeCFBHeader 填那 512 字节的文件头；字段偏移按 mscfb 的 makeHeader（它照抄规范）。
func writeCFBHeader(out []byte, fatSectors int, firstDir, firstFat uint32) {
	h := out[:cfbSectorSize]
	copy(h, []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1})
	binary.LittleEndian.PutUint16(h[24:], 0x003E)
	binary.LittleEndian.PutUint16(h[26:], 0x0003) // 主版本 3：扇区 512
	binary.LittleEndian.PutUint16(h[28:], 0xFFFE) // 小端
	binary.LittleEndian.PutUint16(h[30:], 0x0009) // 扇区大小 = 2^9
	binary.LittleEndian.PutUint16(h[32:], 0x0006) // 小扇区 = 2^6
	binary.LittleEndian.PutUint32(h[40:], 0)
	binary.LittleEndian.PutUint32(h[44:], uint32(fatSectors))
	binary.LittleEndian.PutUint32(h[48:], firstDir)
	binary.LittleEndian.PutUint32(h[56:], cfbMiniCutoff)
	binary.LittleEndian.PutUint32(h[60:], cfbEndOfChain) // 没有 miniFAT
	binary.LittleEndian.PutUint32(h[64:], 0)
	binary.LittleEndian.PutUint32(h[68:], cfbEndOfChain) // 没有 DIFAT 溢出扇区
	binary.LittleEndian.PutUint32(h[72:], 0)
	for i := 0; i < 109; i++ {
		v := cfbFreeSector
		if i < fatSectors {
			v = firstFat + uint32(i)
		}
		binary.LittleEndian.PutUint32(h[76+i*4:], v)
	}
}

// cfbDirEntry 摊一枚 128 字节的目录项。
func cfbDirEntry(name string, objectType byte, left, right, child, start uint32, size uint64) []byte {
	e := make([]byte, cfbDirEntrySize)
	units := utf16.Encode([]rune(name + "\x00"))
	for i, u := range units {
		binary.LittleEndian.PutUint16(e[i*2:], u)
	}
	nlen := 2 * len(units)
	if nlen > 64 {
		nlen = 64
	}
	binary.LittleEndian.PutUint16(e[64:], uint16(nlen))
	e[66] = objectType
	e[67] = 0x01 // 颜色：黑
	binary.LittleEndian.PutUint32(e[68:], left)
	binary.LittleEndian.PutUint32(e[72:], right)
	binary.LittleEndian.PutUint32(e[76:], child)
	binary.LittleEndian.PutUint32(e[116:], start)
	binary.LittleEndian.PutUint64(e[120:], size)
	return e
}

func cfbRootEntry(child uint32) []byte {
	return cfbDirEntry("Root Entry", 0x05, cfbNoStream, cfbNoStream, child, cfbEndOfChain, 0)
}

func cfbStreamEntry(name string, right, start uint32, size uint64) []byte {
	return cfbDirEntry(name, 0x02, cfbNoStream, right, cfbNoStream, start, size)
}

// ---------------------------------------------------------------------------
// BIFF 记录的小件

// w16/w32/w64/ff 定长小端片段，拼记录体用。
func w16(v uint16) []byte {
	b := make([]byte, 2)
	binary.LittleEndian.PutUint16(b, v)
	return b
}

func w32(v uint32) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, v)
	return b
}

func w64(v uint64) []byte {
	b := make([]byte, 8)
	binary.LittleEndian.PutUint64(b, v)
	return b
}

// ff 一个 double 的 8 字节（BIFF 的数值全是 IEEE 小端）。
func ff(v float64) []byte { return w64(math.Float64bits(v)) }

func cat(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// rec 一条 BIFF 记录：号(2) + 体长(2) + 体。
func rec(op uint16, body []byte) []byte {
	return cat(w16(op), w16(uint16(len(body))), body)
}

// recs 若干条记录顺次接起来。
func recs(rs ...[]byte) []byte { return cat(rs...) }

// ---------------------------------------------------------------------------
// XLUnicodeString 的四种写法

// xusHigh 两字节字符那一支（grbit=0x01）。
//
// cch 写的是码元数而不是 rune 数：一个 emoji 在文件里就是两枚代理，占 cch 的 2（读侧按 cch 走，
// 数错的症状是把配对的代理当成两个字符）。
func xusHigh(s string) []byte {
	units := utf16.Encode([]rune(s))
	body := make([]byte, 3+2*len(units))
	binary.LittleEndian.PutUint16(body, uint16(len(units)))
	body[2] = 0x01
	for i, u := range units {
		binary.LittleEndian.PutUint16(body[3+2*i:], u)
	}
	return body
}

// xusComp 压缩那一支（grbit=0x00）：调用方自己给字节，所以高位那截（0x80-0x9F 在 cp1252 上
// 是有字形的那些枚）能按测试的意思落进去。
func xusComp(raw []byte) []byte {
	body := make([]byte, 3+len(raw))
	binary.LittleEndian.PutUint16(body, uint16(len(raw)))
	body[2] = 0x00
	copy(body[3:], raw)
	return body
}

// xusRT 带富文本跑的串：头部是 cch(2)+标志(1)+cRun(2)，跑的数据排在字符**之后**，每枚 4 字节。
// 数据填零也要占位——判的是「尾巴跳得干净」，跳错的症状是从下一条串中间开始读。
func xusRT(s string, runs int) []byte {
	head := make([]byte, 5)
	binary.LittleEndian.PutUint16(head, uint16(runeLen(s)))
	head[2] = 0x09 // 两字节字符 + 富文本
	binary.LittleEndian.PutUint16(head[3:], uint16(runs))
	return cat(head, xusHigh(s)[3:], make([]byte, 4*runs))
}

// xusPho 带注音的串：sz(4) 排在标志之后，注音数据排在字符之后（与 xusRT 同一个坑的另一半）。
func xusPho(s string, phoBytes int) []byte {
	head := make([]byte, 3+4)
	binary.LittleEndian.PutUint16(head, uint16(runeLen(s)))
	head[2] = 0x05
	binary.LittleEndian.PutUint32(head[3:], uint32(phoBytes))
	return cat(head, xusHigh(s)[3:], make([]byte, phoBytes))
}

// runeLen 一串文字的码元数（只用于夹具自己算 cch，夹具里没有需要代理对的文字）。
func runeLen(s string) int { return len(utf16.Encode([]rune(s))) }

// shortName BOUNDSHEET/WRITEACCESS 那类短串：长度一字节。
func shortName(s string) []byte {
	units := utf16.Encode([]rune(s))
	body := make([]byte, 2+2*len(units))
	body[0] = byte(len(units))
	body[1] = 0x01
	for i, u := range units {
		binary.LittleEndian.PutUint16(body[2+2*i:], u)
	}
	return body
}

// ---------------------------------------------------------------------------
// 装配一份工作簿

// sheetSpec 一张表的登记项与它的整条子流。
type sheetSpec struct {
	name    string
	visible bool
	kind    byte // 0 工作表 / 2 图表页 / 6 宏表
	body    []byte
}

// bookStream 装配 Workbook 流：全局记录 → 每张表一条 BOUNDSHEET（偏移现算）→ 全局 EOF → 各表子流。
//
// 偏移必须现算而不能写死：BOUNDSHEET 给的是「相对流首」的字节数，夹具多一条记录它就全错位，
// 症状是每张表都读到隔壁表的开头。一条 BOUNDSHEET 自己的长度与它写的偏移值无关，所以一遍就能定下来。
func bookStream(global []byte, sheets ...sheetSpec) []byte {
	boundsLen := 0
	for _, sh := range sheets {
		boundsLen += 4 + 6 + len(shortName(sh.name)) // 记录头 + 偏移(4)+可见性(1)+种类(1) + 名字
	}
	// 子流区的第一字节：全局记录 + 全部 BOUNDSHEET + 全局 EOF 的头。
	at := len(global) + boundsLen + 4
	out := append([]byte{}, global...)
	for _, sh := range sheets {
		var vis byte
		if !sh.visible {
			vis = 1
		}
		body := cat(w32(uint32(at)), []byte{vis, sh.kind}, shortName(sh.name))
		out = append(out, rec(opBoundsheet, body)...)
		at += len(sh.body)
	}
	out = append(out, rec(opEOF, nil)...)
	for _, sh := range sheets {
		out = append(out, sh.body...)
	}
	return out
}

// sheetStream 一张表的子流：BOF(dt=0x0010) + 记录们 + EOF。
func sheetStream(records ...[]byte) []byte {
	return cat(rec(opBOF, bofBody(bofTypeWorksheet)), recs(records...), rec(opEOF, nil))
}

// bofBody 一条 BOF 的体：vers(2) + dt(2) + rupBuild(2) + rupYear(2)，之后是 BIFF8 那 16 字节扩展。
func bofBody(dt uint16) []byte {
	return cat(w16(biffVersion8), w16(dt), w16(1956), w16(1997), make([]byte, 12))
}

// codepageRec 全局区那条 CODEPAGE；读侧的 8 位还原器就取自它。
func codepageRec(cp uint16) []byte { return rec(opCodepage, w16(cp)) }

// fontSpec 一枚 FONT 里本族会读的那几件。字段名跟着 [MS-XLS] 走，取值域也在那一份里：
// colour 0..63 走进调色板、0x7FFF＝自动；weight 100..1000；escap 0 无 / 1 上标 / 2 下标；
// ulType 0 无 / 1 单线 / 2 双线 / 0x21..0x22 会计线。零值＝「10 磅、普通、自动色、无名字」。
type fontSpec struct {
	name         string
	heightTw     int // 缇：1 磅＝20 缇
	bold, italic bool
	underline    bool // flags 的位 2；与 ulType 那枚是同一件事的两种说法，见 biffFont.underlined
	strike       bool
	colour       int
	weight       int
	escap        byte
	ulType       byte
	family       byte // 字族分类：本族不读，只把号写进文件让字节像真机
	charset      byte // 字符集号：同上
}

// fontRec 一枚 FONT：定长那 14 字节 + 短串名字（源: xlrd/formatting.py:284 那条 <HHHHHBBB，
// 名字从第 14 字节起，所以第 13 字节是规范里那枚留空）。
// 位段的拼法与读侧的拆法各自照规范写一遍，两边对上才算数（读侧见 biff_style.go 的 readFont）。
func fontRec(sp fontSpec) []byte {
	var flags uint16
	if sp.bold {
		flags |= 0x01
	}
	if sp.italic {
		flags |= 0x02
	}
	if sp.underline {
		flags |= 0x04
	}
	if sp.strike {
		flags |= 0x08
	}
	head := cat(w16(uint16(sp.heightTw)), w16(flags), w16(uint16(sp.colour)), w16(uint16(sp.weight)),
		[]byte{sp.escap, 0, sp.ulType, sp.family, sp.charset, 0}) // 8 起：上下标 + 留空 + 下划线种类 + 字族 + 字符集 + 留空
	return rec(opFont, cat(head, shortName(sp.name)))
}

// xfSpec 一件 XF 的各位段（零值＝BIFF8 那 20 字节全零：不是样式、不改任何外观，
// 与 Excel 自己的 0 号缺省件同形）。四边线型号 0..13，四枚边框色与两枚底色色号都是**七位**字段，
// 所以那里的「自动」是 0x7F 而不是字体那一枚 0x7FFF（源: [MS-XLS] 2.1.380 与 2.1.746）。
type xfSpec struct {
	font, fmtKey int
	halign       int
	vertical     int
	wrap         bool
	indent       int
	parent       int // parent_style_index（位 4..15）：本层不与母样式合并，见 mergeWithParent
	isStyle      bool
	left, right  int
	top, bottom  int
	leftCol      int
	rightCol     int
	topCol       int
	bottomCol    int
	diagDown     bool
	diagUp       bool
	pattern      int // 六位图案号：0 不填 / 1 实心 / 2..16 斜纹那一族 / 17..18 gray
	fgCol        int
	bgCol        int // background_colour_index：两种格式都不读它，判据要能写出来才证得了「没读」
}

// xfBody 那 20 字节的体（不加记录头）：判「记录被截断」那一族要拿着它切短，
// 见 biff_style_test.go 的 TestBiffShortStyleRecordHoldsItsPlace。
func xfBody(sp xfSpec) []byte {
	var typePar uint16
	if sp.isStyle {
		typePar |= 0x0004
	}
	typePar |= uint16(sp.parent&0xFFF) << 4
	align1 := byte(sp.halign & 0x07)
	if sp.wrap {
		align1 |= 0x08
	}
	align1 |= byte(sp.vertical&0x07) << 4
	var brdbkg1 uint32
	brdbkg1 = uint32(sp.left&0xF) | uint32(sp.right&0xF)<<4 | uint32(sp.top&0xF)<<8 | uint32(sp.bottom&0xF)<<12
	brdbkg1 |= uint32(sp.leftCol&0x7F)<<16 | uint32(sp.rightCol&0x7F)<<23
	if sp.diagDown {
		brdbkg1 |= 1 << 30
	}
	if sp.diagUp {
		brdbkg1 |= 1 << 31
	}
	brdbkg2 := uint32(sp.topCol&0x7F) | uint32(sp.bottomCol&0x7F)<<7 | uint32(sp.pattern&0x3F)<<26
	brdbkg3 := uint16(sp.fgCol&0x7F) | uint16(sp.bgCol&0x7F)<<7
	return cat(w16(uint16(sp.font)), w16(uint16(sp.fmtKey)), w16(typePar),
		[]byte{align1, 0, byte(sp.indent & 0x0F), 0}, w32(brdbkg1), w32(brdbkg2), w16(brdbkg3))
}

// xfRec 一件格衣服包成一条记录：BIFF8 的体是 20 字节（源: xlrd/formatting.py:722 那条 <HHHBBBBIiH）。
// 那三个字节的对齐包（align1 在 6、rotation 在 7、align2 在 8）与两张 brdbkg 的位落点，
// 逐条对照上面读侧那组取位方法；rotation 本层不读，所以这一族永远写零。
func xfRec(sp xfSpec) []byte { return rec(opXF, xfBody(sp)) }

// formatRec 一条 FORMAT：号(2) + 格式串。ASCII 那一支真机写的是压缩字节（见 xusComp 的注释）。
func formatRec(key int, code string) []byte {
	return rec(opFormat, cat(w16(uint16(key)), xusComp([]byte(code))))
}

// paletteRec 一条 PALETTE：条数(2) + 每条 4 字节（流里的排法就是 R,G,B,0，红在小端一头）。
// 第 i 条覆盖调色板的 8+i 号；前八枚是那族不变的，文件里也不动它们。
func paletteRec(cols ...[3]byte) []byte {
	body := w16(uint16(len(cols)))
	for _, c := range cols {
		body = cat(body, []byte{c[0], c[1], c[2], 0})
	}
	return rec(opPalette, body)
}

// styleRecords 夹具共用的衣服区：一枚字体 + 16 件 General 衣服（0..15，Excel 自己的内置件数）。
//
// 为什么每条夹具都得带它：真机文件一定写 XF 表，而 xlrd 拿格子里那个衣服号回查这张表
// （xlrd/sheet.py:717 put_cell_unragged 的 _xf_index_to_xl_type_map[xf_index]）。表不在，
// 「穿 4 号衣服的那格」在第二个读者眼里就是一条 KeyError，整份夹具于是失去可比性——
// 值层那些判据不解衣服，但夹具的字节必须先是别的读者也认得的一份 .xls。
// 要判衣服本身时不走这一份：那条夹具自己排 FONT/XF 记录，见 biff_style_test.go 的 dressBook。
func styleRecords() []byte {
	out := fontRec(fontSpec{name: "Arial", heightTw: 200, weight: 400})
	for range 16 {
		out = cat(out, xfRec(xfSpec{}))
	}
	return out
}

// sstRec 一条 SST（外加它需要的 CONTINUE）：items 是已编码好的各串。
func sstRec(items [][]byte) []byte {
	body := cat(w32(uint32(len(items))), w32(uint32(len(items))), cat(items...))
	return rec(opSST, body)
}

// sstRecSplit 把 SST 从 off 处切成一条 SST + 一条 CONTINUE，续段以 contFlag 开头。
//
// off 由调用方按串的字节的字节布局自己算（头 8 字节 + cch(2) + 标志(1) + 2×已写字母数），
// 切在字符中间正是 Excel 的写法：跨过去之后新段第一位重新说一遍压缩与否。
func sstRecSplit(items [][]byte, off int, contFlag byte) []byte {
	body := cat(w32(uint32(len(items))), w32(uint32(len(items))), cat(items...))
	first, rest := body[:off], body[off:]
	return cat(rec(opSST, first), rec(opContinue, cat([]byte{contFlag}, rest)))
}

// ---------------------------------------------------------------------------
// 单条记录的小件（形状与 biff_sheet.go 的读法逐字段对照）

// rNumber NUMBER：双精度原值。
func rNumber(row, col, xf int, v float64) []byte {
	return rec(opNumber, cat(w16(uint16(row)), w16(uint16(col)), w16(uint16(xf)), ff(v)))
}

// rRK RK：四字节塞下的那个数（flags 在最低位，见 decodeRK）。
func rRK(row, col, xf int, dw uint32) []byte {
	return rec(opRK, cat(w16(uint16(row)), w16(uint16(col)), w16(uint16(xf)), w32(dw)))
}

// rkItem MULRK 的一项：衣服号 + RK 的原始双字。
type rkItem struct {
	xf int
	dw uint32
}

// rMulRK 一段连续列上的 RK：末列写在最后两字节，所以每项六字节（衣服 2 + RK 4）。
func rMulRK(row, firstCol int, items []rkItem, lastCol int) []byte {
	body := cat(w16(uint16(row)), w16(uint16(firstCol)))
	for _, it := range items {
		body = cat(body, w16(uint16(it.xf)), w32(it.dw))
	}
	return rec(opMulRK, cat(body, w16(uint16(lastCol))))
}

// rkFloat 小数形态的 RK 双字：double 的高 32 位，再去掉那两位标志位（末两位归零＝纯小数、不除百）。
//
// 写入器只能这么省：四个字节塞不下整个 double，末两位天生是 fxI/fx100（源: decodeRK 的 dw&0xFFFFFFFC<<32）。
// 不 mask 的症状是 0.1234 的高 32 位末两位本来就是 10，于是它被当成整数形态读出一个完全不同的数。
func rkFloat(v float64) uint32 { return uint32(math.Float64bits(v)>>32) & ^uint32(3) }

// rLabelSST 引用共享串的那格。
func rLabelSST(row, col, xf, isst int) []byte {
	return rec(opLabelSST, cat(w16(uint16(row)), w16(uint16(col)), w16(uint16(xf)), w32(uint32(isst))))
}

// rLabel 整条 inline 文字的格。
func rLabel(row, col, xf int, str []byte) []byte {
	return rec(opLabel, cat(w16(uint16(row)), w16(uint16(col)), w16(uint16(xf)), str))
}

// rBlank 穿了衣服没写字的格。
func rBlank(row, col, xf int) []byte {
	return rec(opBlank, cat(w16(uint16(row)), w16(uint16(col)), w16(uint16(xf))))
}

// rMulBlank 一段连续列上的空格：每项只有一个衣服号，末列在最后。
func rMulBlank(row, firstCol int, xfs []uint16, lastCol int) []byte {
	body := cat(w16(uint16(row)), w16(uint16(firstCol)))
	for _, xf := range xfs {
		body = cat(body, w16(xf))
	}
	return rec(opMulBlank, cat(body, w16(uint16(lastCol))))
}

// rBoolErr 布尔（fErr=0）或错误（fErr=1）那一格。
func rBoolErr(row, col, xf int, val byte, isErr bool) []byte {
	var f byte
	if isErr {
		f = 1
	}
	return rec(opBoolErr, cat(w16(uint16(row)), w16(uint16(col)), w16(uint16(xf)), []byte{val, f}))
}

// rFormula 公式格：只给缓存结果，表达式那 6 字节填零（本族绝不算公式）。
func rFormula(row, col, xf int, cached []byte) []byte {
	return rec(opFormula, cat(w16(uint16(row)), w16(uint16(col)), w16(uint16(xf)), cached,
		make([]byte, 6), w16(0xffff)))
}

// rString 紧跟在公式之后的那条文字结果：体首就是串（cch+标志+字符），没有行、列、衣服那六个字节。
//
// 真机 Excel 写出来的是 `04 00 00 61 62 63 64`＝「4 个压缩字符 abcd」（取证:
// scratch/xlsoracle/probe_string_excel.py）；拿 FORMULA 那种带前缀的形状造这条，症状是本层
// 照着前缀跳 6 字节、把 cch 读成 0，页面上那格成了空文字。
func rString(str []byte) []byte { return rec(opStringR, str) }

// rRow 一行：行高（缇）与那两位标志。
//
// 位段落点照 biff_sheet.go 的 readRow：hgt 在 6（位 15＝fGhost），整包在 12
// （位 5 隐藏、位 7＝has_default_xf_index，衣服号在 16..27 位）。
func rRow(row, heightTwips int, ghost, hidden, xfSet bool, xf int) []byte {
	var bits1 uint16 = uint16(heightTwips)
	if ghost {
		bits1 |= 0x8000
	}
	var bits2 uint32
	if hidden {
		bits2 |= 0x20
	}
	if xfSet {
		bits2 |= 0x80
		bits2 |= uint32(xf&0xFFF) << 16
	}
	return rec(opRow, cat(w16(uint16(row)), w16(0), w16(0), w16(bits1), w32(0), w32(bits2)))
}

// rRowShort 一条被截短的 ROW：体不足 16 字节，判「整条按没写过处理」而不是读半截。
func rRowShort(row int) []byte {
	return rec(opRow, cat(w16(uint16(row)), make([]byte, 12)))
}

// rColInfo 一段列的宽度/衣服/标志。
func rColInfo(firstCol, lastCol, width256, xf int, flags uint16) []byte {
	return rec(opColInfo, cat(w16(uint16(firstCol)), w16(uint16(lastCol)), w16(uint16(width256)),
		w16(uint16(xf)), w16(flags), make([]byte, 4)))
}

// rMerges 若干条合并矩形：每条给的就是文件里那四个数 rw1、rw2、col1、col2（0-based **闭**区间）。
// 真机 Excel 把 B4:C6 合并后写出的体是 `03 00 05 00 01 00 02 00`（取证: scratch/xlsoracle/probe_merges_excel.py）。
func rMerges(rects [][4]int) []byte {
	body := w16(uint16(len(rects)))
	for _, r := range rects {
		body = cat(body, w16(uint16(r[0])), w16(uint16(r[1])), w16(uint16(r[2])), w16(uint16(r[3])))
	}
	return rec(opMergedCells, body)
}

// rWindow2 这张表的窗口选项：位 1 网格线、位 3 冻结窗格。
func rWindow2(opts uint16) []byte {
	return rec(opWindow2, cat(w16(opts), []byte{0, 0, 0x80, 0}, w16(64), w16(24), w16(1), w16(0)))
}

// rPane 分栏位置：XM/YM 是冻结的列/行档数，row/col 是右下那格左上角。
func rPane(xm, ym, row, col int) []byte {
	return rec(opPane, cat(w16(uint16(xm)), w16(uint16(ym)), w16(uint16(row)), w16(uint16(col)), []byte{1, 1}))
}

// rDimension 那条「用过的矩形」（1-based 上下界）。
func rDimension(r1, r2, c1, c2 int) []byte {
	return rec(opDimension, cat(w32(uint32(r1)), w32(uint32(r2)), w16(uint16(c1)), w16(uint16(c2)), w32(0)))
}

// rDefColWidth 缺省列宽，单位是**字符**（与 STANDARDWIDTH 那个 256 分之一不同，见 biffDims）。
func rDefColWidth(chars int) []byte { return rec(opDefColWidth, w16(uint16(chars))) }

// rStandardWidth 标准列宽，单位是 256 分之一字符。
func rStandardWidth(width256 int) []byte { return rec(opStandardWidth, w16(uint16(width256))) }

// rDefRowHeight 缺省行高：grbit(2) + 缇(2)。这条按 MS-XLS 那一份写满四字节，
// 只有两字节的那一形由 rDefRowHeightShort 造（读侧两条都认，见 biffDims.read）。
func rDefRowHeight(twips int) []byte { return rec(opDefRowHeight, cat(w16(0), w16(uint16(twips)))) }

// rDefRowHeightShort 只有缇值那两字节的 DEFAULTROWHEIGHT（被移植的那份实现也认这一形）。
func rDefRowHeightShort(twips int) []byte { return rec(opDefRowHeight, w16(uint16(twips))) }

// ---------------------------------------------------------------------------
// 出口：合成件既进判据，也落盘给仓库外的 xlrd 复核

// synth 把一份 Workbook 流装进复合文件、按名字落进 MOWEN_BIFF_SYNTH 指的目录，然后开回来。
//
// 开不回来就直接 Fatal：夹具的意义在于「同一段字节，本层与 xlrd 各读一遍」，
// 本层连开都开不了的字节，不值得拿去问第二个读者。
func synth(t *testing.T, name string, workbook []byte) *biffBook {
	t.Helper()
	file := cfbFile([]cfbStream{{name: "Workbook", data: workbook}})
	dumpSynth(t, name, file)
	b, err := openBiffBook(file)
	if err != nil {
		t.Fatalf("%s：合成的工作簿开不开（%v）", name, err)
	}
	return b
}

// synthErr 造一份「预期被拒」的工作簿：只落盘，然后返回拒绝语。
func synthErr(t *testing.T, name string, workbook []byte) error {
	t.Helper()
	file := cfbFile([]cfbStream{{name: "Workbook", data: workbook}})
	dumpSynth(t, name, file)
	_, err := openBiffBook(file)
	if err == nil {
		t.Fatalf("%s：本该被拒的工作簿竟然开开了", name)
	}
	return err
}

// dumpSynth 落盘给仓库外的 oracle 走一趟（MOWEN_BIFF_SYNTH 未设就什么都不做）。
func dumpSynth(t *testing.T, name string, file []byte) {
	t.Helper()
	dir := os.Getenv("MOWEN_BIFF_SYNTH")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".xls"), file, 0o644); err != nil {
		t.Fatal(err)
	}
}

// oneSheet 取第一张表的读数；越界直接 Fatal，免得判据里到处是 map 的零值。
func oneSheet(t *testing.T, b *biffBook) *biffSheet {
	t.Helper()
	refs := b.worksheets()
	if len(refs) == 0 {
		t.Fatal("这份工作簿里一张工作表都没有")
	}
	sh, err := b.readSheet(refs[0])
	if err != nil {
		t.Fatalf("读第一张表：%v", err)
	}
	return sh
}

// cellAt 点一格的读数；没有记录时给出零值 kind（cellBlank 之外的零值不存在，见 biffCellKind）。
func cellAt(sh *biffSheet, row, col int) biffCell {
	return sh.cells[biffPos{row: row, col: col}]
}
