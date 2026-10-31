// 全局区：一份 .xls 的名字、纪元、代码页、共享字符串表，以及每张表的子流起点。
//
// 记录号常量与 SST 的跨段读法都在这包的 biff_records.go / biff_text.go 里，这一份只管装配。
package sheetproc

import (
	"fmt"
	"math"
)

// biffSheetRef 一张工作表在全局区里的登记。
type biffSheetRef struct {
	name    string
	pos     int  // 它的 BOF 在 Workbook 流里的绝对偏移（BOUNDSHEET 给的量就是相对流首的）
	visible bool // BOUNDSHEET 的可见性字节等于 0 才算可见（1 隐藏、2 深度隐藏都画不进名单）
	kind    byte // 0 工作表 / 2 图表页 / 6 宏模块：只有 0 是一张画得出来的表
}

// biffBook 打开的一份 Excel 97-2003 工作簿（BIFF8）。
//
// 衣服（字体、格式串、XF、调色板）的**读法**住在 biff_style.go 那一侧，这里只把它们收进全局区、
// 连同流与共享串一起装配：一张表的格子先要能数出来，衣服才知道往哪几格穿。
type biffBook struct {
	stream   []byte
	codepage uint16 // CODEPAGE 记录里那个号；0＝没写那条记录。只进读数，不参与任何一格的还原
	date1904 bool
	sst      []string
	sheets   []biffSheetRef
	notes    []string // 「这一族按缺省处理了」那几件要说出口的事
	// dims 是全局区里那三条缺省尺寸。真机 Excel 把它们写在每张表的子流里（取证见 biffDims 那条），
	// 本层两处都读、表子里那条优先；这里这一份只在表子流没写时兜住。
	dims biffDims
	// styles 全局区那四张衣服表（FONT/FORMAT/XF/PALETTE）。openBiffBook 一开头就配好，读侧不必判空。
	styles *biffStyles
}

// openBiffBook 展开容器并读完全局区。
//
// 只认 BIFF8（Excel 97/2000/2003）。BIFF4/5 的字符串没有「压缩/未压缩」那一位，
// 读法要分叉成第二条，而那一支没有真文件在承诺里——照本族的规矩，宁可点名不收，
// 也不要拿 BIFF8 的读法去解旧版、吐出一堆错位文字。
func openBiffBook(data []byte) (*biffBook, error) {
	container, err := openContainer(data)
	if err != nil {
		return nil, err
	}
	b := &biffBook{stream: container.workbook, styles: newBiffStyles()}
	r := &biffReader{buf: b.stream}
	rec, err := r.next()
	if err != nil {
		return nil, fmt.Errorf("Workbook 流一条记录都没有：%v", err)
	}
	if rec.op != opBOF {
		return nil, fmt.Errorf("Workbook 流不是以 BOF 开头（读到 0x%04X）", rec.op)
	}
	if dt := le16(rec.body, 2); dt != bofTypeWorkbook {
		return nil, fmt.Errorf("这不是工作簿的全局区（BOF.dt=0x%04X，要 0x0005）", dt)
	}
	switch vers := le16(rec.body, 0); {
	case vers == biffVersion8: // BIFF8 = Excel 97/2000/2003
	case vers == 0x0500:
		return nil, fmt.Errorf("这份 .xls 是 Excel 5/95 或 Excel 97 之前的 7.0 写的（BOF.vers=0x%04X）：这一族只读 97-2003（BIFF8，vers=0x0600），请在 Excel 里另存一份", vers)
	case vers == 0x0400 || vers == 0x0300 || vers == 0x0200 || vers == 0x0007 || vers == 0x0000:
		return nil, fmt.Errorf("这份 .xls 是 Excel 4 或更早（BOF.vers=0x%04X）写的：那一族的记录布局与字符串读法都不同，这一族不收", vers)
	default:
		return nil, fmt.Errorf("BIFF 版本 0x%04X 读不了：这一族只认 BIFF8（BOF.vers=0x0600）", vers)
	}
	for {
		rec, err = r.next()
		if err != nil {
			if err == errBiffEOF {
				break // 没有 EOF 记录的全局区：能装配多少算多少，缺的部分由调用方的警告说清
			}
			return nil, err
		}
		switch rec.op {
		case opEOF:
			return b.finish()
		case opCodepage:
			b.codepage = le16(rec.body, 0)
		case opDateMode:
			b.date1904 = le16(rec.body, 0) != 0
		case opFilepass:
			return nil, fmt.Errorf("这份 .xls 带旧版加密（FILEPASS 记录）：这一族不解密码，请在 Excel 里另存一份不加密的")
		case opBoundsheet:
			ref, rerr := b.readBoundsheet(rec.body)
			if rerr != nil {
				return nil, rerr
			}
			b.sheets = append(b.sheets, ref)
		case opSST:
			if err := b.readSST(r, rec.body); err != nil {
				return nil, err
			}
		case opExtSST, opWriteAccess:
			// 跳转索引本层用不上（SST 整张表一次物化），WRITEACCESS 只回答「最后谁存的」。
		case opDefColWidth, opDefRowHeight, opStandardWidth:
			// 那三条缺省尺寸：规范把它们登记在全局区，而真机 Excel 写在每张表的子流里
			// （取证见 biffDims 那条注释）。两处都读、表子里那条优先，所以这里只收一份备用。
			// 不读的后果不是报错而是整张表悄悄换成猜出来的宽度：STANDARDWIDTH 只在全局区时，
			// 少了这一份就一路掉到梯子最底下那个 8 字符。
			b.dims.read(rec.op, rec.body)
		case opFont, opFormat, opXF, opPalette:
			// 那四张衣服表：号就是它们在表里的下标，解衣服在 biff_style.go 那一侧。
			// CONTINUE 在这儿一并交给读法：字体名与格式串都是长串，超过一条记录的容量时 Excel 就往后续。
			b.styles.read(rec.op, rec.body, r.continueBodies())
		case opStyle, opFill, opBorder, opXfExt:
			// 四条不收的，逐条理由写在 biff_style.go 的 read 上面那段：
			// 那两张表只服务于 BIFF4 以前，STYLE 说的是「哪几号是内置样式」而本层不与母样式合并，
			// XFEXT 装的是渐变与第二底色，被移植的那份实现整族不解析。
		}
	}
	return b.finish()
}

// finish 全局区读完之后的收口：一张表都没有就是这份文件不是一份工作簿。
//
// CODEPAGE 记录在这里不留说明：BIFF8 的 8 位段与它无关（理由写在 runeOfEachByte 那条实测里），
// 有没有那条记录、写的是几号，都不改变任何一格的读法。
// 衣服区在这里收口是因为它那两句说明要的是总条数（见 biffStyles.finish），
// 也在这里并进 notes：衣服表读不全不是打不开这份文件，而是整页少排版——要说出口但不能拦住画图。
func (b *biffBook) finish() (*biffBook, error) {
	if len(b.sheets) == 0 {
		return nil, fmt.Errorf("这份工作簿里没有工作表")
	}
	b.styles.finish()
	b.notes = append(b.notes, b.styles.notes...)
	return b, nil
}

// readBoundsheet 一张表的登记：偏移、可见性、种类、名字。
//
// 字节序照 xlrd/book.py:1122 那段：int32 偏移、可见性 1 字节、种类 1 字节，名字是短串
// （长度一字节，源: 同处 unpack_unicode(lenlen=1)）。名字读不出来就报错而不是补一个
// 「Sheet3」：页面上的表名是用户认表的依据，编一个比少一张表更坏。
func (b *biffBook) readBoundsheet(body []byte) (biffSheetRef, error) {
	if len(body) < 7 {
		return biffSheetRef{}, fmt.Errorf("BOUNDSHEET 记录只有 %d 字节，放不下偏移与可见性", len(body))
	}
	ref := biffSheetRef{
		pos:     int(le32(body, 0)),
		visible: body[4] == 0,
		kind:    body[5],
	}
	segs := newSegments(body[6:], nil)
	name, err := segs.readXLUnicodeString(1)
	if err != nil {
		return ref, fmt.Errorf("工作表名读不出来：%v", err)
	}
	ref.name = name
	return ref, nil
}

// readSST 共享字符串表：一条 SST 后面跟着的都是 CONTINUE。
func (b *biffBook) readSST(r *biffReader, body []byte) error {
	strs, err := sstStrings(body, r.continueBodies())
	if err != nil {
		return fmt.Errorf("共享字符串表读不下去：%v", err)
	}
	b.sst = strs
	return nil
}

// worksheets 全局区登记里「是一张画得出来的工作表」的那几项。
//
// BOUNDSHEET 的种类字节还会登图表页（2）与宏表（6）：它们没有格子网可画，
// 子流里的 BOF.dt 也不是 0x0010。留在名单里只会让每张表多一次「读一半发现不是表」的失败，
// 所以在这里一次性筛掉，并把筛掉的数目记成说明——页面上要能说出「这份工作簿里有 1 张图表页没画」。
func (b *biffBook) worksheets() []biffSheetRef {
	out := make([]biffSheetRef, 0, len(b.sheets))
	skipped := 0
	for _, ref := range b.sheets {
		if ref.kind != 0 {
			skipped++
			continue
		}
		out = append(out, ref)
	}
	if skipped > 0 {
		b.notes = append(b.notes, fmt.Sprintf("%d 张登记在簿的不是工作表（图表页或宏表），预览里不画它们", skipped))
	}
	return out
}

// stringAt 取共享字符串。下标越界回一句空而不是报错：格子指到表外是畸形文件，
// 而畸形的那一格不该让整张表画空——它由 sheetModel 那一侧的计数变成页面上的一句话。
func (b *biffBook) stringAt(isst int) (string, bool) {
	if isst < 0 || isst >= len(b.sst) {
		return "", false
	}
	return b.sst[isst], true
}

// decodeRK 四字节里塞下的那个数（源: xlrd/sheet.py:2219 unpack_RK）。
//
// 位 1＝里面是个带符号 30 位整数（右移 2 位取回），位 0＝再除以一百。
// 整数那一支走算术右移，负数才不会被当成大正数——这一条错的症状是「-3 变成 1073741821」。
func decodeRK(body []byte) float64 {
	dw := le32(body, 0)
	flags := byte(dw & 0xFF)
	var v float64
	if flags&0x02 != 0 {
		v = float64(int32(dw) >> 2)
	} else {
		v = math.Float64frombits(uint64(dw&0xFFFFFFFC) << 32)
	}
	if flags&0x01 != 0 {
		v /= 100
	}
	return v
}

// biffErrorText 错误格的码 → 页面上那串「#DIV/0!」（源: xlrd/biffh.py:92 error_text_from_code）。
//
// 码表就这七个，认不出的码原样报出数字：编一个像模像样的错误文字，
// 比让用户看见「不知道是什么的错误」更难查。
func biffErrorText(code byte) string {
	switch code {
	case 0x00:
		return "#NULL!"
	case 0x07:
		return "#DIV/0!"
	case 0x0F:
		return "#VALUE!"
	case 0x17:
		return "#REF!"
	case 0x1D:
		return "#NAME?"
	case 0x24:
		return "#NUM!"
	case 0x2A:
		return "#N/A"
	}
	return fmt.Sprintf("#ERR(0x%02X)", code)
}
