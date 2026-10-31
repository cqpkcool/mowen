package docbin

// 合成 .doc 夹具：Word 产出的文件不进仓库，夹具在代码里现造。
//
// 这一族是 wordcraft crates/docbin/src/tests.rs 的移植件（那边第一行注释就是这么写的：
// "Files produced by Word are never committed; every fixture here is built in code"）。
// 结构字节一律照那边逐条抄：TEXT_FC/CLX_AT 两个落点、fc_of 的翻倍写法、STD 的位域、
// FKP 页的 crun 与半字节偏移，都在那边有同名函数。
//
// 与那边的唯一差别是容器：Rust 用 cfb crate 写复合文件，本仓的 mscfb 只有读侧，
// 所以 cfbFile 自己按 [MS-CFB] 摊一份最小容器。它的正确性不由我声明——
// 每条夹具都要过 docbin 自己的容器读侧，摊错了就整条红。

import (
	"encoding/binary"
	"unicode/utf16"
)

const (
	// fixtureTextFC 测试文字在 WordDocument 流里的起点（tests.rs:13）。
	// 必须落在 FIB 之后：那份最小 FIB 占 0x9A+0x5D*8+2 = 0x388 字节。
	fixtureTextFC = 0x600
	// fixtureClxAt piece 表（Clx）在表流里的起点（tests.rs:15）。
	fixtureClxAt = 0x40
)

// fixtureFcOf 字符位置 → FKP 查询用的 FC：未压缩 piece 一字两字节（tests.rs:354）。
func fixtureFcOf(cp uint32) uint32 { return fixtureTextFC + 2*cp }

// ---------------------------------------------------------------------------
// 最小 [MS-CFB] 容器（v3：512 字节扇区，无 ministream）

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
// 每条流补齐到「至少 4096 且是扇区大小的整数倍」：按规范，短于 4096 的流要存进
// ministream，那还得搭一张 miniFAT 加一串 64 字节小扇区。补齐不是偷懒——
// docbin 只按 FIB 给的 fc/lcb 取用，尾部多出来的零它永远走不到。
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

	// 目录项：0 号是 Root Entry，后面每一条流占一格，用「右兄弟」串成一条链。
	// 刻意不摆红黑树：读侧只认 left/child/right 三个指针，链一样能走全（mscfb traverse）。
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
	// FAT 既要盖住正文与目录扇区，也要把自己那几格算进长度。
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

	// 目录扇区：先填 0xFF（未用的格子必须把三个兄弟指针写成 NOSTREAM，
	// 写成 0 会让读侧一路递归回 0 号格子），再逐条覆盖成真的项。
	dirBuf := make([]byte, dirSectors*cfbSectorSize)
	for i := range dirBuf {
		dirBuf[i] = 0xFF
	}
	writeDir := func(slot int, e []byte) { copy(dirBuf[slot*cfbDirEntrySize:], e) }
	writeDir(0, cfbRootEntry(dirChild(dirCount)))
	for i, s := range streams {
		right := cfbNoStream
		if i+1 < len(streams) {
			right = uint32(i + 2) // 下一条流的下标（0 号是根）
		}
		writeDir(i+1, cfbStreamEntry(s.name, right, firstOf[i], uint64(len(bodies[i]))))
	}
	putSector(firstDir, dirBuf)

	writeHeader(out, fatSectors, firstDir, firstFat)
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

// writeHeader 填那 512 字节的文件头。字段偏移按 mscfb 的 makeHeader（它照抄规范）。
func writeHeader(out []byte, fatSectors int, firstDir, firstFat uint32) {
	h := out[:cfbSectorSize]
	copy(h, []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1})
	binary.LittleEndian.PutUint16(h[24:], 0x003E) // 次版本
	binary.LittleEndian.PutUint16(h[26:], 0x0003) // 主版本 3：扇区 512、流长只用低 4 字节
	binary.LittleEndian.PutUint16(h[28:], 0xFFFE) // 小端
	binary.LittleEndian.PutUint16(h[30:], 0x0009) // 扇区大小 = 2^9
	binary.LittleEndian.PutUint16(h[32:], 0x0006) // 小扇区 = 2^6 = 64
	binary.LittleEndian.PutUint32(h[40:], 0)      // v3 不写目录扇区数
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
	// 名称长度按字节计、含终止符；规范还要求它落在 [4,64]。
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
// FIB 与 piece 表（tests.rs:27-132）

// fibSpec 那份最小 FIB 的旋钮：nFib、标志位、四个子文档长度与 RgFcLcb 里要打的格子。
type fibSpec struct {
	nfib    uint16
	flags   uint16
	ccpText uint32
	ccpFtn  uint32
	ccpHdd  uint32
	ccpEdn  uint32
	// pairs 是 (RgFcLcb 下标, fc, lcb)。下标就是本包 fib.go 里那几枚 pair* 常量。
	pairs [][3]uint32
}

func defaultFibSpec() fibSpec {
	return fibSpec{nfib: 0x00C1, flags: 0x1000} // fWhichTblStm=0 → 用 0Table
}

// fibBytes FibBase + csw/rgw + cslw/rglw + 0x5D 对 fc/lcb + cswNew=0（tests.rs:46）。
func fibBytes(spec fibSpec) []byte {
	v := make([]byte, 0x9A+0x5D*8+2)
	put16 := func(at int, x uint16) { binary.LittleEndian.PutUint16(v[at:], x) }
	put32 := func(at int, x uint32) { binary.LittleEndian.PutUint32(v[at:], x) }
	put16(0x00, 0xA5EC)
	put16(0x02, spec.nfib)
	put16(0x0A, spec.flags)
	put16(0x0C, 0x00BF)
	put16(0x20, 0x000E) // csw
	put16(0x3E, 0x0016) // cslw
	put32(0x40, 0x1000) // cbMac
	put32(0x4C, spec.ccpText)
	put32(0x50, spec.ccpFtn)
	put32(0x54, spec.ccpHdd)
	put32(0x60, spec.ccpEdn)
	put16(0x98, 0x005D) // cbRgFcLcb
	for _, p := range spec.pairs {
		put32(0x9A+int(p[0])*8, p[1])
		put32(0x9A+int(p[0])*8+4, p[2])
	}
	return v
}

// fixturePiece 一枚 piece：文字按 UTF-16LE 或 Windows-1252 存（tests.rs:75）。
type fixturePiece struct {
	compressed bool
	text       string
}

// plcpcd PlcPcd = aCp[n+1] 紧跟 aPcd[n]，piece 从 firstFC 起连续摆放（tests.rs:82）。
//
// 压缩 piece 的 FcCompressed 把字节偏移**翻倍**再打 0x4000_0000 那一位——
// 这一位读侧要除回去，抄错就是整篇乱码，所以它在这里也必须照原样造出来。
func plcpcd(pieces []fixturePiece, firstFC uint32) []byte {
	var v []byte
	cp := uint32(0)
	v = append(v, u32Bytes(cp)...)
	counts := make([]uint32, len(pieces))
	for i, p := range pieces {
		counts[i] = uint32(len([]rune(p.text)))
		cp += counts[i]
		v = append(v, u32Bytes(cp)...)
	}
	var off uint32
	for i, p := range pieces {
		var length uint32
		if p.compressed {
			length = counts[i]
		} else {
			length = counts[i] * 2
		}
		fc := firstFC + off
		if p.compressed {
			fc = 2*fc | 0x4000_0000
		}
		v = append(v, 0, 0) // fNoParaLast 那一组标志位
		v = append(v, u32Bytes(fc)...)
		v = append(v, 0, 0) // Prm
		off += length
	}
	return v
}

func u32Bytes(x uint32) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, x)
	return b
}

// putU16 就地改一个 u16：夹具要造「magic 对但形状不对」那类文件时只能逐格打洞。
func putU16(b []byte, at int, x uint16) { binary.LittleEndian.PutUint16(b[at:], x) }

func u16Bytes(x uint16) []byte {
	b := make([]byte, 2)
	binary.LittleEndian.PutUint16(b, x)
	return b
}

// pieceBytes piece 自己的字节：压缩一件一字节，未压缩一件两字节（tests.rs:105）。
func pieceBytes(p fixturePiece) []byte {
	runes := []rune(p.text)
	if p.compressed {
		out := make([]byte, 0, len(runes))
		for _, r := range runes {
			out = append(out, byte(r))
		}
		return out
	}
	var out []byte
	for _, u := range utf16.Encode(runes) {
		out = append(out, u16Bytes(u)...)
	}
	return out
}

// textDoc 只有正文、没有格式页的一份 .doc：main 是主文档，extra 是紧跟其后的子文档（tests.rs:116）。
func textDoc(main, extra []fixturePiece, ccpHdd uint32) []byte {
	all := append(append([]fixturePiece{}, main...), extra...)
	var ccpText uint32
	for _, p := range main {
		ccpText += uint32(len([]rune(p.text)))
	}
	word := make([]byte, fixtureTextFC)
	for _, p := range all {
		word = append(word, pieceBytes(p)...)
	}
	plc := plcpcd(all, fixtureTextFC)
	clx := append([]byte{0x02}, u32Bytes(uint32(len(plc)))...)
	clx = append(clx, plc...)
	table := make([]byte, fixtureClxAt)
	table = append(table, clx...)

	spec := defaultFibSpec()
	spec.ccpText = ccpText
	spec.ccpHdd = ccpHdd
	spec.pairs = [][3]uint32{{33, fixtureClxAt, uint32(len(clx))}}
	copy(word, fibBytes(spec))
	return cfbFile([]cfbStream{{"WordDocument", word}, {"0Table", table}})
}

// ---------------------------------------------------------------------------
// 样式表、字体表与两张 FKP（tests.rs:358-510）

// fixtureStyle 一条 STD：stk/父下标/名字 + 段与字符的 grpprl。
type fixtureStyle struct {
	stk  byte
	base uint16
	name string
	papx []byte
	chpx []byte
	// next 段落「下一段用什么样式」，夹具里只用来验证读侧不会把它当父亲（0x0FFF = 没有）。
	next uint16
}

// grpprl 若干条 (opcode, 操作数) 拼成一条 grpprl（tests.rs:359）。
//
// 操作数长度由 opcode 决定，这里一律按本包 sprm.go 的表给：给短了整条 grpprl 会往后错位，
// 而那正是夹具要防的那类错——它把「一条 sprm 长度抄错」变成可见的格式漂移。
func grpprl(prls ...[2]any) []byte {
	var v []byte
	for _, p := range prls {
		v = append(v, u16Bytes(p[0].(uint16))...)
		v = append(v, p[1].([]byte)...)
	}
	return v
}

// stdBytesNext 一条 Word 97 形状的 STD（cbSTDBaseInFile = 10）（tests.rs:375）。
func stdBytesNext(stk byte, istdBase, istdNext uint16, name string, papx, chpx []byte) []byte {
	cupx := uint16(1)
	if stk == 1 {
		cupx = 2
	}
	base := make([]byte, 10)
	base[0] = 0xFF // sti = 0xFFF（用户自定义样式）
	base[1] = 0x0F
	w1 := uint16(stk) | istdBase<<4
	w2 := cupx | istdNext<<4
	copy(base[2:], u16Bytes(w1))
	copy(base[4:], u16Bytes(w2))

	v := base
	units := utf16.Encode([]rune(name))
	v = append(v, u16Bytes(uint16(len(units)))...)
	for _, u := range units {
		v = append(v, u16Bytes(u)...)
	}
	v = append(v, 0, 0) // 名字那串的终止符
	if stk == 1 {
		papxUpx := append([]byte{0, 0}, papx...) // LPUpxPapx：istd u16 + grpprl
		v = append(v, u16Bytes(uint16(len(papxUpx)))...)
		v = append(v, papxUpx...)
		if len(papxUpx)%2 == 1 {
			v = append(v, 0)
		}
	}
	v = append(v, u16Bytes(uint16(len(chpx)))...)
	v = append(v, chpx...)
	if len(chpx)%2 == 1 {
		v = append(v, 0)
	}
	out := append(u16Bytes(uint16(len(v))), v...)
	// bchUpe（StdfBase 偏移 6）在这份夹具里恒等于 cbStd：那边怎么写，这里就怎么填。
	out[8] = byte(len(v))
	out[9] = byte(len(v) >> 8)
	return out
}

// stshBytes 一份样式表：LPStshi(cStd, cbSTDBaseInFile) + 逐条 STD（tests.rs:421）。
func stshBytes(styles []([]byte)) []byte {
	stshi := append(u16Bytes(uint16(len(styles))), u16Bytes(10)...)
	v := u16Bytes(uint16(len(stshi)))
	v = append(v, stshi...)
	for _, s := range styles {
		v = append(v, s...)
	}
	return v
}

// ffnBytes 一份非扩展 SttbfFfn：39 字节头 + NUL 结尾的 UTF-16 字体名（tests.rs:440）。
func ffnBytes(names []string) []byte {
	v := append(u16Bytes(uint16(len(names))), u16Bytes(0)...) // cbExtra = 0
	for _, name := range names {
		ffn := make([]byte, 39)
		var units []byte
		for _, u := range utf16.Encode([]rune(name + "\x00")) {
			units = append(units, u16Bytes(u)...)
		}
		ffn = append(ffn, units...)
		v = append(v, byte(len(ffn))) // cchData：这一枚 FFN 的字节数
		v = append(v, ffn...)
	}
	return v
}

// chpxFkp 一页 ChpxFkp：rgfc 是各段起点（FC），末位是正文结束；rgb 给半字节偏移（tests.rs:461）。
func chpxFkp(runs [][2]any, endCP uint32) []byte {
	page := make([]byte, 512)
	n := len(runs)
	for i, r := range runs {
		copy(page[i*4:], u32Bytes(fixtureFcOf(r[0].(uint32))))
	}
	copy(page[n*4:], u32Bytes(fixtureFcOf(endCP)))
	rgbAt := (n + 1) * 4
	dataAt := rgbAt + n + 1
	for i, r := range runs {
		grp, _ := r[1].([]byte)
		if len(grp) == 0 {
			page[rgbAt+i] = 0 // 偏移 0 = 这段没有直接格式
			continue
		}
		dataAt += dataAt & 1 // 落在偶数字节上，偏移才能按半字节表示
		page[rgbAt+i] = byte(dataAt / 2)
		page[dataAt] = byte(len(grp))
		copy(page[dataAt+1:], grp)
		dataAt += 1 + len(grp)
	}
	page[511] = byte(n) // crun
	return page
}

// papxFkp 一页 PapxFkp：rgfc 用**段落标记之后那个字符**的 FC（tests.rs:489）。
func papxFkp(entries [][3]any) []byte {
	page := make([]byte, 512)
	n := len(entries)
	for i, e := range entries {
		copy(page[i*4:], u32Bytes(fixtureFcOf(e[0].(uint32))))
	}
	copy(page[n*4:], u32Bytes(fixtureFcOf(0x3FF0_0000))) // 远端：这一页覆盖到正文尽头
	rgbxAt := (n + 1) * 4
	dataAt := rgbxAt + n*13
	for i, e := range entries {
		dataAt += dataAt & 1
		page[rgbxAt+i*13] = byte(dataAt / 2)
		b, _ := e[2].([]byte) // 允许「这一段没有直接格式」
		grp := append(u16Bytes(e[1].(uint16)), b...)
		cb := uint8((len(grp) + 2) / 2) // 以「字」计，向上取整
		page[dataAt] = cb
		copy(page[dataAt+1:], grp)
		dataAt += 1 + len(grp) + ((1 + len(grp)) & 1)
	}
	page[511] = byte(n)
	return page
}

// btePage 一张 bin 表里的一项：整段 FC 区间 → 哪一页。
func btePage(pageAt int) []byte {
	v := append([]byte{0, 0, 0, 0}, u32Bytes(fixtureFcOf(0x3FF0_0000))...)
	return append(v, u32Bytes(uint32(pageAt/512))...)
}

// richSpec 一份带样式表、字体表与两张格式页的夹具。
type richSpec struct {
	text        string
	styles      []fixtureStyle
	fonts       []string
	chpxRuns    [][2]any // (起始 CP, grpprl)
	papxEntries [][3]any // (段落标记 CP, istd, grpprl)
	prm         uint16
	prcs        [][]byte
}

// richDoc 按 Word 摆流的样子拼一份 .doc（tests.rs:539 的 rich_doc）。
//
// WordDocument：FIB | 文字 | 补齐到 512 | ChpxFkp 页 | PapxFkp 页。
// 表流：Clx | 两张 bin 表 | STSH | 字体表。
func richDoc(spec richSpec) []byte {
	runes := []rune(spec.text)
	ccp := uint32(len(runes))
	pieces := []fixturePiece{{text: spec.text}}
	plc := plcpcd(pieces, fixtureTextFC)
	// 只有一枚 piece：它的 Prm 就是最后那两字节（tests.rs:544）。
	if spec.prm != 0 {
		copy(plc[len(plc)-2:], u16Bytes(spec.prm))
	}
	var clx []byte
	for _, g := range spec.prcs {
		clx = append(clx, 0x01)
		clx = append(clx, u16Bytes(uint16(len(g)))...)
		clx = append(clx, g...)
	}
	clx = append(clx, 0x02)
	clx = append(clx, u32Bytes(uint32(len(plc)))...)
	clx = append(clx, plc...)

	chpxPageAt := (fixtureTextFC + int(ccp)*2 + 511) / 512 * 512
	papxPageAt := chpxPageAt + 512
	word := make([]byte, fixtureTextFC)
	word = append(word, pieceBytes(pieces[0])...)
	word = append(word, make([]byte, chpxPageAt-len(word))...)
	word = append(word, chpxFkp(spec.chpxRuns, ccp)...)
	word = append(word, papxFkp(spec.papxEntries)...)

	var raw []([]byte)
	for _, s := range spec.styles {
		next := uint16(0x0FFF)
		if s.next != 0 {
			next = s.next
		}
		raw = append(raw, stdBytesNext(s.stk, s.base, next, s.name, s.papx, s.chpx))
	}
	stsh := stshBytes(raw)
	ffn := ffnBytes(spec.fonts)

	clxAt := fixtureClxAt
	table := make([]byte, clxAt)
	table = append(table, clx...)
	chpxBinsAt := len(table)
	table = append(table, btePage(chpxPageAt)...)
	papxBinsAt := len(table)
	table = append(table, btePage(papxPageAt)...)
	stshAt := len(table)
	table = append(table, stsh...)
	ffnAt := len(table)
	table = append(table, ffn...)

	fib := defaultFibSpec()
	fib.ccpText = ccp
	fib.pairs = [][3]uint32{
		{33, uint32(clxAt), uint32(len(clx))},
		{1, uint32(stshAt), uint32(len(stsh))},
		{15, uint32(ffnAt), uint32(len(ffn))},
		{12, uint32(chpxBinsAt), 12},
		{13, uint32(papxBinsAt), 12},
	}
	copy(word, fibBytes(fib))
	return cfbFile([]cfbStream{{"WordDocument", word}, {"0Table", table}})
}
