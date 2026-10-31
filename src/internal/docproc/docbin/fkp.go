package docbin

import "fmt"

// bins 一张 bin 表（PlcBteChpx / PlcBtePapx）：FC 断点数组 + 每个区间落在哪一页。
//
// .doc 的格式不是挂在文字上的，而是「这段 FC 用这页 512 字节的 FKP 查」。
// 表流里存的是页号，页本身在 WordDocument 流里（page = pn*512），
// 所以每一次「这个字符是粗体吗」都是两跳：表流找页号，正文流读页内容。
//
// 判据逐字抄自 wordcraft crates/docbin/src/fkp.rs。
type bins struct {
	fcs []uint32
	pns []uint32 // 页号，乘 512 才是 WordDocument 流里的字节偏移
}

// maxBins 一张 bin 表接受的条目数上界（fkp.rs:8）。
const maxBins = 100_000

// fkpPageSize 一页 FKP 的字节数（fkp.rs:48-49 的 pn*512 与 at+512）。
const fkpPageSize = 512

// parseBins 解析表流里 [fc, fc+lcb) 那段 PlcBte*。
//
// 形状不对（长度不够或不是 aFc[n+1]+aPn[n] 的 4/8 结构）时返回**空表**而不是错误：
// bin 表缺失只是「没有直接格式」，段落文字照旧读得出来，
// 为它报错会让一份只是丢了格式的文件整个打不开。越界偏移则必须报错——那是文件损坏。
func parseBins(table []byte, fc, lcb uint32) (*bins, error) {
	if lcb < 4 || (lcb-4)%8 != 0 {
		return &bins{}, nil
	}
	if int64(fc)+int64(lcb) > int64(len(table)) {
		return nil, fmt.Errorf("bin 表声明在 %d+%d，超出表流长度 %d", fc, lcb, len(table))
	}
	n := int((lcb - 4) / 8)
	if n > maxBins {
		return nil, fmt.Errorf("bin 表有 %d 项，超过 %d 的上界", n, maxBins)
	}
	plc := table[int(fc) : int(fc)+int(lcb)]
	fcs := make([]uint32, 0, n+1)
	for i := 0; i <= n; i++ {
		if get(plc, i*4, i*4+4) == nil {
			return nil, fmt.Errorf("bin 表的 aFc 被截断")
		}
		fcs = append(fcs, u32le(plc, i*4))
	}
	pns := make([]uint32, 0, n)
	for i := 0; i < n; i++ {
		if get(plc, (n+1+i)*4, (n+1+i)*4+4) == nil {
			return nil, fmt.Errorf("bin 表的 aPn 被截断")
		}
		// PnBte* 把页号放在低位，高位必须忽略（fkp.rs:39 的 & 0x003F_FFFF）。
		pns = append(pns, u32le(plc, (n+1+i)*4)&0x003F_FFFF)
	}
	return &bins{fcs: fcs, pns: pns}, nil
}

// pageAt 含 fc 的那一页，直接是 WordDocument 流的切片（不拷贝：读侧只看不存）。
func (b *bins) pageAt(word []byte, fc uint32) []byte {
	i := upperBound32(b.fcs, fc) - 1
	if i < 0 || i >= len(b.pns) {
		return nil
	}
	at := int64(b.pns[i]) * fkpPageSize
	return get(word, int(at), int(at)+fkpPageSize)
}

// chpx 覆盖 fc 的那段字符格式 grpprl（[MS-DOC] ChpxFkp：rgfc u32 数组、rgb 半字节偏移数组、
// 最后一字节是 crun）。
func (b *bins) chpx(word []byte, fc uint32) []byte {
	page := b.pageAt(word, fc)
	if page == nil {
		return nil
	}
	// crun 夹到 0x65：再多就顶穿 512 字节的页（fkp.rs:57）。
	crun := int(min(page[fkpPageSize-1], byte(0x65)))
	rgfc := func(i int) (uint32, bool) {
		if get(page, i*4, i*4+4) == nil {
			return 0, false
		}
		return u32le(page, i*4), true
	}
	rgbAt := (crun + 1) * 4
	j := -1
	for k := crun - 1; k >= 0; k-- {
		if f, ok := rgfc(k); ok && f <= fc {
			j = k
			break
		}
	}
	if j < 0 {
		return nil
	}
	off := get(page, rgbAt+j, rgbAt+j+1)
	if off == nil || off[0] == 0 {
		return nil
	}
	at := int(off[0]) * 2 // rgb 里存的是「半个字节」为单位的偏移
	cb := get(page, at, at+1)
	if cb == nil {
		return nil
	}
	return get(page, at+1, at+1+int(cb[0]))
}

// papx 段落标记的 (istd, grpprl)（[MS-DOC] PapxFkp：BX 项是 1 字节偏移 + 12 字节 PHE）。
//
// 查询要用**标记之后那个字符**的 FC：PAPX 的覆盖范围是它结束的那一段（fkp.rs:73-76）。
func (b *bins) papx(word []byte, fc uint32) (uint16, []byte) {
	page := b.pageAt(word, fc)
	if page == nil {
		return 0, nil
	}
	// BX 每项 13 字节，crun 夹到 rgfc 之后还剩得下它的量（fkp.rs:81-82）。
	raw := int(page[fkpPageSize-1])
	room := fkpPageSize - 1 - (raw+1)*4
	if room < 0 {
		room = 0
	}
	crun := min(raw, room/13)
	rgfc := func(i int) (uint32, bool) {
		if get(page, i*4, i*4+4) == nil {
			return 0, false
		}
		return u32le(page, i*4), true
	}
	rgbxAt := (crun + 1) * 4
	j := -1
	for k := crun - 1; k >= 0; k-- {
		if f, ok := rgfc(k); ok && f <= fc {
			j = k
			break
		}
	}
	if j < 0 {
		return 0, nil
	}
	off := get(page, rgbxAt+j*13, rgbxAt+j*13+1)
	if off == nil || off[0] == 0 {
		return 0, nil
	}
	at := int(off[0]) * 2
	cb := get(page, at, at+1)
	if cb == nil {
		return 0, nil
	}
	// PapxInFkp 的尺寸有个坑：cb 非零时 GrpPrlAndIstd 占 2*cb-1 字节；
	// cb 为零时再看后面那一字节 cb'，占 2*cb' 字节（fkp.rs:94-101）。
	// 只按 cb 算的话，所有长过 255 字节的 PAPX 都会少读一字节，末尾那条 sprm 恰好被切碎。
	var dataAt, dataLen int
	if cb[0] != 0 {
		dataAt, dataLen = at+1, 2*int(cb[0])-1
	} else {
		cb2 := get(page, at+1, at+2)
		if cb2 == nil {
			return 0, nil
		}
		dataAt, dataLen = at+2, 2*int(cb2[0])
	}
	if dataLen < 2 {
		return 0, nil
	}
	istd := u16le(page, dataAt)
	return istd, get(page, dataAt+2, dataAt+dataLen)
}
