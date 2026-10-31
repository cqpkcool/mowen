package docbin

import (
	"fmt"
	"unicode/utf16"
)

// rawStyle 样式表里的一条 STD 记录（[MS-DOC] §2.9.271）。
//
// 三条旁证里最要紧的就是这份：段落标记上的 PAPX 只给一个 istd 数字，
// 「这一段是标题几」必须由样式链回答。判据逐字抄自
// wordcraft crates/docbin/src/stsh.rs。
type rawStyle struct {
	stk uint8 // 1 段落、2 字符、3 表格、4 编号
	// istdBase 父样式在数组里的下标，0x0FFF 表示没有父亲。
	// 刻意**不带** impl.styleInfo 那份 basedOn：.doc 的父链在这里还是下标，
	// 折成名字要到 StyleEntry 那一步，两处各存一份会分叉。
	istdBase uint16
	name     string
	papx     []byte // 段落格式 UPX（GrpPrlAndIstd 去掉头两字节）
	// chpx（字符格式 UPX）刻意不存：这一族在本模块里没有读者——run 的格式起点是
	// 「无样式」，与 wordcraft 的 walker 和 docx 一族同口径（见 props.go 的 buildSheet）。
	// 解析时那一项照样被跳过，因为跳过它靠的是 grLPUpxSw 里的长度，不是内容。
}

// maxStyles 接受的样式条数上界：规范上限是 0x0FFE，这里收得更紧（stsh.rs:7）。
const maxStyles = 4096

// parseStsh 解析表流里的样式表。
func parseStsh(table []byte, fc, lcb uint32) ([]rawStyle, error) {
	if int64(fc)+int64(lcb) > int64(len(table)) {
		return nil, fmt.Errorf("样式表声明在 %d+%d，超出表流长度 %d", fc, lcb, len(table))
	}
	stsh := table[int(fc) : int(fc)+int(lcb)]
	if len(stsh) < 4 {
		return nil, nil
	}
	// LPStshi：cbStshi u16 + Stshi。要的只有样式条数与每条 STD 的固定头长度。
	cbStshi := int(u16le(stsh, 0))
	stshi := get(stsh, 2, 2+cbStshi)
	if len(stshi) < 4 {
		return nil, nil
	}
	cstd := min(int(u16le(stshi, 0)), maxStyles)
	// cbSTDBaseInFile：10（Word 97）或 18（带 StdfPost2000）。别的值当 10 用——
	// 判成损坏会让一份只是头写法古怪的文档整个打不开（stsh.rs:40-41）。
	cbBase := 10
	if u16le(stshi, 2) == 0x12 {
		cbBase = 18
	}
	rest := get(stsh, 2+cbStshi, len(stsh))
	var out []rawStyle
	for len(out) < cstd {
		if len(rest) < 2 {
			break
		}
		cbStd := int(u16le(rest, 0))
		end := min(len(rest), 2+cbStd)
		std := rest[:end]
		rest = rest[end:]
		if cbStd == 0 {
			// 空样式也要占一格：跳过它会让其后所有 istd 全体前移一位，
			// 于是每段都读到别的样式的格式。
			out = append(out, rawStyle{})
			continue
		}
		limit := max(cbStd-2, 0)
		stdf := get(std, 2, 2+min(limit, cbBase))
		if stdf == nil {
			out = append(out, rawStyle{})
			continue
		}
		stk := max(stdf[2]&0x0F, 1)
		// StdfBase 的两个带位域的 u16：w1 = sti 的高位余下 stk(4)|istdBase(12)，
		// w2 = cupx(4)|istdNext(12)。缺字时的缺省值也照抄（stsh.rs:64-67）：
		// w1 缺省 0xFFF1 → istdBase = 0x0FFF（没有父亲），w2 缺省 0 → 没有 UPX。
		w1 := uint16(0xFFF1)
		if get(stdf, 2, 4) != nil {
			w1 = u16le(stdf, 2)
		}
		istdBase := w1 >> 4
		w2 := uint16(0)
		if get(stdf, 4, 6) != nil {
			w2 = u16le(stdf, 4)
		}
		cupx := int(w2 & 0x0F)

		at := 2 + cbBase
		var name string
		if cch := get(std, at, at+2); cch != nil {
			// xstzName：cch u16 + UTF-16LE + 终结符。cch 夹到 256（stsh.rs:72）。
			n := min(int(u16le(std, at)), 256)
			if units := get(std, at+2, at+2+n*2); units != nil {
				name = utf16String(units)
			}
			at += 2 + n*2 + 2
		}
		// grLPUpxSw：cupx 项，每项 cbUpx u16 + 数据，并**补到偶数字节**（cbUpx 不含补的那字节）。
		var upxs [][]byte
		for range min(cupx, 3) {
			cb := get(std, at, at+2)
			if cb == nil {
				break
			}
			n := int(u16le(std, at))
			upxs = append(upxs, get(std, at+2, at+2+n))
			at += 2 + n + (n & 1)
		}
		var papx []byte
		if stk == 1 && len(upxs) > 0 {
			papx = trimFirst(upxs[0]) // UpxPapx = istd u16 + grpprl
		}
		// 字符样式（stk 2）的 UPX0 是字符 grpprl，本模块不取，理由见 rawStyle 的注释。
		out = append(out, rawStyle{stk: stk, istdBase: istdBase, name: name, papx: papx})
	}
	return out, nil
}

// trimFirst 丢掉 UpxPapx 开头那两字节 istd（它是「下一段样式」，这一段用不上）。
func trimFirst(u []byte) []byte {
	if u == nil {
		return nil
	}
	return get(u, 2, len(u))
}

// utf16String 按 UTF-16LE 解码；落单的代理码元替换成 U+FFFD（与 Rust 的 from_utf16_lossy 同口径）。
func utf16String(b []byte) string {
	units := make([]uint16, 0, len(b)/2)
	for i := 0; i+2 <= len(b); i += 2 {
		units = append(units, u16le(b, i))
	}
	return string(utf16.Decode(units))
}

// ffnHeader FFN 记录里字体名之前的字节数：ffid(1) wWeight(2) chs(1) ixchSzAlt(1) panose(10) fs(24)
// = 39（[MS-DOC] §2.9.82，stsh.rs:159）。
const ffnHeader = 39

// parseFonts 字体表 SttbfFfn → 下标对应的字体名（[MS-DOC] §2.9.286，stsh.rs:114-156）。
//
// 每个条目前面那个长度（cchData）**单独**决定下一条从哪开始：FFN 以主名结尾，后面还可能
// 挂一枚备选名（xszAlt），扫主名终结符会落在备选名里面——照长度跳才不错位。
func parseFonts(table []byte, fc, lcb uint32) []string {
	end := int64(fc) + int64(lcb)
	if end > int64(len(table)) || fc > uint32(len(table)) {
		return nil
	}
	sttb := table[int(fc):int(end)]
	if len(sttb) < 2 {
		return nil
	}
	first := u16le(sttb, 0)
	var cdata, cbExtra int
	var at int
	extended := first == 0xFFFF
	if extended {
		cdata, cbExtra, at = int(u16le(sttb, 2)), int(u16le(sttb, 4)), 6
	} else {
		cdata, cbExtra, at = int(first), int(u16le(sttb, 2)), 4
	}
	var out []string
	for range min(cdata, 1024) {
		var cb, lenBytes int
		if extended {
			if at+2 > len(sttb) {
				break
			}
			cb, lenBytes = int(u16le(sttb, at))*2, 2
		} else {
			if at >= len(sttb) {
				break
			}
			cb, lenBytes = int(sttb[at]), 1
		}
		start, stop := at+lenBytes, at+lenBytes+cb
		// 被表尾截断的条目仍交出它装得下的那部分（stsh.rs:151-152）。
		rec := get(sttb, start, min(stop, len(sttb)))
		out = append(out, fontName(rec))
		at = stop + cbExtra
	}
	return out
}

// fontName 一条 FFN 的字体名。
func fontName(ffn []byte) string {
	if len(ffn) == 0 {
		return ""
	}
	tail := ffn[min(ffnHeader, len(ffn)):]
	units := make([]uint16, 0, 64)
	for i := 0; i+2 <= len(tail) && len(units) < 64; i += 2 {
		u := u16le(tail, i)
		if u == 0 {
			break
		}
		units = append(units, u)
	}
	s := string(utf16.Decode(units))
	graphic := false
	for _, r := range s {
		if r > 0x7F || (r >= '!' && r <= '~') || r == ' ' {
			graphic = true
			break
		}
	}
	if s == "" || graphic {
		return s
	}
	// 8 位名（更老的写入器）经 UTF-16 解出来是垃圾：整串既没有非 ASCII 字符也没有可打印的
	// ASCII 时，按 Windows-1252 重读一遍（stsh.rs:129-134）。
	var b []rune
	for i := 0; i < len(tail) && tail[i] != 0 && i < 64; i++ {
		b = append(b, cp1252(tail[i]))
	}
	return string(b)
}
