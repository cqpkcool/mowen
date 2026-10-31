package docbin

import "fmt"

// fib FIB（File Information Block，[MS-DOC] §2.5）：WordDocument 流开头那份
// FibBase + FibRgW97 + FibRgLw97 + RgFcLcb。
//
// 读侧的每一个结构都靠 RgFcLcb 里的 (fc, lcb) 定位，所以这份头是整条链的入口闸：
// 判错一位，后面全是拿着越界偏移去取字节。下面每条判据都逐字抄自
// wordcraft crates/docbin/src/fib.rs，行号写在各自注释里。
type fib struct {
	encrypted   bool
	whichTblStm bool
	ccp         subDocs
	pairs       []uint32 // RgFcLcb 摊平成 fc₀, lcb₀, fc₁, lcb₁, …
}

// subDocs 各子文档的字符数（fib.rs:53-62）。主文档之后依次排着脚注、页眉页脚、
// 批注、尾注、文本框、页眉文本框——它们共用同一条 piece 表与同一套 FKP。
type subDocs struct {
	text, ftn, hdd, atn, edn, txbx, hdrTxbx uint32
}

// total 全部子文档字符数之和，带上界（fib.rs:66-80）。
//
// 上界拦的是「FIB 自称有几亿字符」这类畸形：真 Word 写的文档远在其下，
// 而放行它会照着那个数走一遍 CP 空间。
func (s subDocs) total() error {
	// 逐项升到 uint64 再相加：先按 uint32 加会在几项各接近 4e9 时回绕成一个过闸的小数。
	t := uint64(s.text) + uint64(s.ftn) + uint64(s.hdd) + uint64(s.atn) + uint64(s.edn) + uint64(s.txbx) + uint64(s.hdrTxbx)
	if t > maxCcpTotal {
		return fmt.Errorf("文档自称有 %d 个字符，超过 %d 的上界（FIB 已损坏）", t, maxCcpTotal)
	}
	return nil
}

const (
	wIdentWord97 = 0xA5EC // fib.rs:8
	wIdentWord6  = 0xA5DC // fib.rs:7 的 W_IDENT 注：Word 6/95 写的就是这个值
	offFlags     = 0x0A
	offCsw       = 0x20
	offCslw      = 0x3E
	offRglw      = 0x40
	offCbRgFcLcb = 0x98
	cswExpected  = 0x000E // fib.rs:16
	cslwExpected = 0x0016 // fib.rs:18
	maxCcpTotal  = 100_000_000
)

// cbRgFcLcbByNFib 每个已知 nFib 应有的 RgFcLcb 字节数（fib.rs:20 那张表照抄）。
//
// 只有**小于**该版本应写的量才判残：更大的 blob 来自更新的写入器，读到哪算哪，
// 照数拒掉会把一份本来完整的文档说成损坏。
var cbRgFcLcbByNFib = [][2]uint16{
	{0x00C1, 0x005D},
	{0x00D9, 0x006C},
	{0x0101, 0x0088},
	{0x010C, 0x00A4},
	{0x0112, 0x00B7},
}

// RgFcLcb 里各结构的下标（每格 8 字节：先 fc 后 lcb），取自 fib.rs:23-49。
// 这里只列本模块真会去读的几格；图片、形状、列表那些跟着后续批次一起补。
const (
	pairStshf       = 1  // 样式表 STSH
	pairPlcfBteChpx = 12 // 字符格式 bin 表
	pairPlcfBtePapx = 13 // 段落格式 bin 表
	pairSttbfFfn    = 15 // 字体表
	pairClx         = 33 // piece 表
)

// pair 取第 i 格的 (fc, lcb)；越界时 ok=false，由调用方决定缺省（本模块一律降级而不是报错：
// 少一个结构只是少一类信息，整份文档读不出来才是大事）。
func (f *fib) pair(i int) (fc, lcb uint32, ok bool) {
	if i < 0 || i*2+1 >= len(f.pairs) {
		return 0, 0, false
	}
	return f.pairs[i*2], f.pairs[i*2+1], true
}

// parseFib 解析 WordDocument 流开头那份 FIB。
func parseFib(word []byte) (*fib, error) {
	// 长度闸门：FibRgLw97 至少要有前面 88 字节才谈得上读子文档计数（fib.rs:113）。
	if len(word) < offRglw+88 {
		return nil, fmt.Errorf("这不是 Word 97-2003 文档：WordDocument 流只有 %d 字节", len(word))
	}
	ident := u16le(word, 0)
	if ident == wIdentWord6 {
		return nil, fmt.Errorf("这是 Word 6.0/95 格式的 .doc，本模块只读 Word 97-2003")
	}
	if ident != wIdentWord97 {
		return nil, fmt.Errorf("这不是 Word 97-2003 文档：magic 0x%04X，应为 0x%04X", ident, wIdentWord97)
	}
	if csw := u16le(word, offCsw); csw != cswExpected {
		return nil, fmt.Errorf("FIB 的 csw 是 0x%04X，应为 0x%04X（不是 Word 97 形状）", csw, cswExpected)
	}
	if cslw := u16le(word, offCslw); cslw != cslwExpected {
		return nil, fmt.Errorf("FIB 的 cslw 是 0x%04X，应为 0x%04X（不是 Word 97 形状）", cslw, cslwExpected)
	}
	flags := u16le(word, offFlags)
	nfib := u16le(word, 2)
	// rglw 的下标按 FibRgLw97：0=cbMac、3=ccpText、4=ccpFtn、5=ccpHdd、7=ccpAtn、
	// 8=ccpEdn、9=ccpTxbx、10=ccpHdrTxbx。
	lw := func(i int) uint32 { return u32le(word, offRglw+i*4) }
	// ccp 各项在规范里是带符号的，负数属于坏文件：按 0 夹住而不是拿它去当长度用。
	ccp := func(i int) uint32 {
		v := int32(lw(i))
		if v < 0 {
			return 0
		}
		return uint32(v)
	}
	sub := subDocs{text: ccp(3), ftn: ccp(4), hdd: ccp(5), atn: ccp(7), edn: ccp(8), txbx: ccp(9), hdrTxbx: ccp(10)}
	if err := sub.total(); err != nil {
		return nil, err
	}

	cbRgFcLcb := int(u16le(word, offCbRgFcLcb))
	if cbRgFcLcb == 0 {
		return nil, fmt.Errorf("FIB 的 RgFcLcb 是空的，没有它任何结构都定位不到")
	}
	for _, e := range cbRgFcLcbByNFib {
		if e[0] == nfib && cbRgFcLcb < int(e[1]) {
			return nil, fmt.Errorf("FIB 的 cbRgFcLcb 是 0x%04X，nFib 0x%04X 至少该写 0x%04X", cbRgFcLcb, nfib, e[1])
		}
	}
	blobOff := offCbRgFcLcb + 2
	blobLen := cbRgFcLcb * 8
	if len(word) < blobOff+blobLen {
		return nil, fmt.Errorf("FIB 的 RgFcLcb 被截断（声明 %d 项，流里只剩 %d 字节）", cbRgFcLcb, len(word)-blobOff)
	}
	pairs := make([]uint32, cbRgFcLcb*2)
	for i := range pairs {
		pairs[i] = u32le(word, blobOff+i*4)
	}
	return &fib{
		encrypted:   flags&0x0100 != 0,
		whichTblStm: flags&0x0200 != 0,
		ccp:         sub,
		pairs:       pairs,
	}, nil
}

// others 主文档**之外**的子文档字符数之和，用来把「有多少字没并入」说出来。
// total() 已经过过上界，这里的加法因此不会溢出。
func (s subDocs) others() uint32 {
	return s.ftn + s.hdd + s.atn + s.edn + s.txbx + s.hdrTxbx
}

// u16le/u32le 越界时给 0 而不是 panic。
// 调用方都有前置的长度闸门，这里兜住的是闸门之外的一次读偏——崩溃的解析器
// 会让「打开一份畸形 .doc」变成拖垮进程的事。
func u16le(b []byte, at int) uint16 {
	if at < 0 || at+2 > len(b) {
		return 0
	}
	return uint16(b[at]) | uint16(b[at+1])<<8
}

func u32le(b []byte, at int) uint32 {
	if at < 0 || at+4 > len(b) {
		return 0
	}
	return uint32(b[at]) | uint32(b[at+1])<<8 | uint32(b[at+2])<<16 | uint32(b[at+3])<<24
}

// get 带界的切片取法：越界给 nil 而不是 panic。
func get(b []byte, from, to int) []byte {
	if from < 0 || to < from || to > len(b) {
		return nil
	}
	return b[from:to]
}
