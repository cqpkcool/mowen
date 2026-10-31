package docbin

import "fmt"

// pieceTable piece 表（[MS-DOC] Clx/Pcdt/PlcPcd）：每个字符位置在 WordDocument 流里的
// 真实字节偏移与它的编码方式。
//
// .doc 的正文不是连续存的：一次保存会把改动写进流的空闲处，piece 表记下
// 「第 a 到第 b 个字符在偏移 f、是 8 位还是 16 位」。所以「读出文本」这件事的全部
// 正确性都压在这张表上——判错压缩位，整篇会变成半个字符的乱码。
//
// 判据逐字抄自 wordcraft crates/docbin/src/piece.rs。
type pieceTable struct {
	cps        []uint32 // n+1 个字符位置起点
	pcds       []pcd
	prcGrpprls [][]byte // Clx 里 Prc 带的 grpprl，Prm1 按下标引它
}

// pcd 一个 piece：FcCompressed = 30 位偏移 + 压缩位（piece.rs:11-18）。
type pcd struct {
	fc         uint32
	compressed bool
	prm        uint16
}

// maxPieces 真实文件里的 piece 数远低于它；再多说明 PlcPcd 的长度是编的（piece.rs:9）。
const maxPieces = 1_000_000

// parsePieceTable 解析 table 流里 [fc, fc+lcb) 那段 Clx。
func parsePieceTable(table []byte, fc, lcb uint32) (*pieceTable, error) {
	if lcb == 0 {
		return nil, fmt.Errorf("piece 表（Clx）长度为 0，正文一个字符都定位不了")
	}
	if int64(fc)+int64(lcb) > int64(len(table)) {
		return nil, fmt.Errorf("piece 表（Clx）声明在 %d+%d，超出表流长度 %d", fc, lcb, len(table))
	}
	clx := table[int(fc) : int(fc)+int(lcb)]
	// Clx = 若干 Prc（clxt 0x01，供 Prm1 引用）后面接一枚 Pcdt（clxt 0x02，装着 piece 表）。
	var prc [][]byte
	var plc []byte
	i := 0
	for plc == nil {
		if i < 0 || i >= len(clx) {
			return nil, fmt.Errorf("Clx 在 Pcdt 之前就断了")
		}
		switch clx[i] {
		case 0x01:
			if i+3 > len(clx) {
				return nil, fmt.Errorf("Clx 里的一枚 Prc 长度被截断")
			}
			stop := i + 3 + int(u16le(clx, i+1))
			if g := get(clx, i+3, stop); g != nil && len(prc) < maxPieces {
				prc = append(prc, g)
			}
			i = stop
		case 0x02:
			if i+5 > len(clx) {
				return nil, fmt.Errorf("Clx 里的 Pcdt 长度被截断")
			}
			start := i + 5
			plc = get(clx, start, start+int(u32le(clx, i+1)))
			if plc == nil {
				return nil, fmt.Errorf("PlcPcd 声明在 Clx 的 %d 之后，超出了 Clx", start)
			}
		default:
			return nil, fmt.Errorf("Clx 里出现了意料之外的项 0x%02X", clx[i])
		}
	}
	// PlcPcd = aCp[n+1] 个 u32 紧跟 aPcd[n] 个 8 字节 Pcd，所以总长满足 (len-4) % 12 == 0。
	if len(plc) < 4 || (len(plc)-4)%12 != 0 {
		return nil, fmt.Errorf("PlcPcd 是 %d 字节，不是 piece 表的形状", len(plc))
	}
	n := (len(plc) - 4) / 12
	if n > maxPieces {
		return nil, fmt.Errorf("piece 表有 %d 项，超过 %d 的上界", n, maxPieces)
	}
	cps := make([]uint32, 0, n+1)
	for j := 0; j <= n; j++ {
		if get(plc, j*4, j*4+4) == nil {
			return nil, fmt.Errorf("piece 表的 aCp 被截断")
		}
		c := u32le(plc, j*4)
		// CP 强制不减：畸形文件里倒挂的 piece 会变成一枚空 piece，
		// 而不是让二分查找给出随机落点（piece.rs:88-90）。
		if len(cps) > 0 && c < cps[len(cps)-1] {
			c = cps[len(cps)-1]
		}
		cps = append(cps, c)
	}
	pcds := make([]pcd, 0, n)
	for j := 0; j < n; j++ {
		at := (n+1)*4 + j*8
		if get(plc, at, at+8) == nil {
			return nil, fmt.Errorf("piece 表的 aPcd 被截断")
		}
		fcRaw := u32le(plc, at+2)
		pcds = append(pcds, pcd{
			fc:         fcRaw & 0x3FFF_FFFF,
			compressed: fcRaw&0x4000_0000 != 0,
			prm:        u16le(plc, at+6),
		})
	}
	return &pieceTable{cps: cps, pcds: pcds, prcGrpprls: prc}, nil
}

// upperBound32 第一个大于 v 的下标（等价于 wordcraft 里的 partition_point(|c| c <= v)）。
func upperBound32(a []uint32, v uint32) int {
	lo, hi := 0, len(a)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if a[mid] <= v {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo
}

// pieceOf cp 落在哪个 piece 上。
func (pt *pieceTable) pieceOf(cp uint32) (pcd, int, bool) {
	i := upperBound32(pt.cps, cp) - 1
	if i < 0 || i >= len(pt.pcds) {
		return pcd{}, 0, false
	}
	return pt.pcds[i], i, true
}

// cpEnd 最后一枚 piece 之后的 CP：那里往后根本不存在文字（piece.rs:141）。
// 遍历上界拿它夹一道，畸形 FIB 自称的几亿字符就不会真的走几亿步。
func (pt *pieceTable) cpEnd() uint32 {
	if len(pt.cps) == 0 {
		return 0
	}
	return pt.cps[len(pt.cps)-1]
}

// fcOfCp 把 CP 折成 FKP bin 表用的 FC（WordDocument 流里的真实字节偏移）。
//
// 压缩 piece 存的是**翻倍**的偏移（FcCompressed 的把戏），所以在这里除回去；
// 非压缩 piece 的 fc 本来就是字节偏移，且每个字符占两字节。
func (pt *pieceTable) fcOfCp(cp uint32) (uint32, bool) {
	p, i, ok := pt.pieceOf(cp)
	if !ok {
		return 0, false
	}
	step := uint64(cp-pt.cps[i]) * 2
	v := uint64(p.fc) + step
	if v > 0xFFFF_FFFF {
		return 0, false
	}
	if p.compressed {
		return uint32(v / 2), true
	}
	return uint32(v), true
}

// charAt 取 cp 上那个字符，返回它占几个 CP（代理对占 2）。
// ok=false 时 next 是**该跳去的位置**（一定大于 cp，越过后一为 MaxUint32）：
// piece 之间的空洞与超流的尾部都按整枚 piece 一次跳掉，而不是一个 CP 一步地磨
// （piece.rs:151 那段设计说明）。
func (pt *pieceTable) charAt(word []byte, cp uint32) (r rune, units uint32, ok bool, next uint32) {
	i := upperBound32(pt.cps, cp)
	next = 0xFFFF_FFFF
	if i < len(pt.cps) && pt.cps[i] > cp {
		next = pt.cps[i]
	}
	if i == 0 {
		return 0, 0, false, next
	}
	if i-1 >= len(pt.pcds) {
		return 0, 0, false, 0xFFFF_FFFF
	}
	p, cp0 := pt.pcds[i-1], pt.cps[i-1]
	if cp < cp0 {
		return 0, 0, false, next
	}
	off := int64(cp - cp0)
	if p.compressed {
		// 8 位 Windows-1252，一字一节，存在 fc/2。
		at := int64(p.fc/2) + off
		if at < 0 || at >= int64(len(word)) {
			return 0, 0, false, next
		}
		return cp1252(word[at]), 1, true, next
	}
	// UTF-16LE，一个码元一字符，存在 fc。
	at := int64(p.fc) + off*2
	if at < 0 || at+2 > int64(len(word)) {
		return 0, 0, false, next
	}
	u := uint32(u16le(word, int(at)))
	if u >= 0xD800 && u < 0xDC00 && uint64(cp)+1 < uint64(next) && at+4 <= int64(len(word)) {
		lo := uint32(u16le(word, int(at)+2))
		if lo >= 0xDC00 && lo < 0xE000 {
			return rune(0x10000 + ((u-0xD800)<<10 | (lo - 0xDC00))), 2, true, next
		}
	}
	if u >= 0xD800 && u <= 0xDFFF {
		// 落单的代理码元不是字符。Rust 那边 char::from_u32 给 None → U+FFFD，这里同口径。
		return 0xFFFD, 1, true, next
	}
	return rune(u), 1, true, next
}

// piecePrm 这枚 piece 自带的格式（wordcraft piece.rs:107-118）。
//
// Prm 的最低位（fComplex）区分两种形状：Prm0 是「7 位 isprm + 1 字节操作数」的短 sprm，
// Prm1 是 Clx 里 Prc 的下标。两者都要参与格式计算，否则 piece 级设的加粗会整片消失。
func (pt *pieceTable) piecePrm(cp uint32) (prmSprm uint8, prmVal uint8, prmGrpprl []byte, has bool) {
	p, _, ok := pt.pieceOf(cp)
	if !ok || p.prm == 0 {
		return 0, 0, nil, false
	}
	if p.prm&1 == 0 {
		isprm := uint8((p.prm >> 1) & 0x7F)
		if isprm == 0 {
			return 0, 0, nil, false
		}
		return isprm, uint8(p.prm >> 8), nil, true
	}
	idx := int(p.prm >> 1)
	if idx < len(pt.prcGrpprls) {
		return 0, 0, pt.prcGrpprls[idx], true
	}
	return 0, 0, nil, false
}

// cp1252Table 0x80..0x9F 的码位，逐字抄自 wordcraft crates/doc/src/encoding.rs:6-9。
//
// 注意 0x81/0x8D/0x8F/0x90/0x9D 映射到**自身**而不是 U+FFFD：Windows-1252 在这五个位置
// 没定义字符，Word 也不转换它们。把它们当成非法字节替换掉，会让老文件里那几个位置变问号。
var cp1252Table = [32]rune{
	0x20AC, 0x0081, 0x201A, 0x0192, 0x201E, 0x2026, 0x2020, 0x2021,
	0x02C6, 0x2030, 0x0160, 0x2039, 0x0152, 0x008D, 0x017D, 0x008F,
	0x0090, 0x2018, 0x2019, 0x201C, 0x201D, 0x2022, 0x2013, 0x2014,
	0x02DC, 0x2122, 0x0161, 0x203A, 0x0153, 0x009D, 0x017E, 0x0178,
}

// cp1252 一个 8 位字节对应的字符（encoding.rs:12-18）。
func cp1252(b byte) rune {
	if b >= 0x80 && b < 0xA0 {
		return cp1252Table[b-0x80]
	}
	return rune(b)
}
