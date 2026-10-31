// BIFF 的字符串：一条 XLUnicodeString 可以横跨好几段记录，而且跨过去那一刻压缩与否会变。
//
// 这一层把「段」的形态收在一个游标里，读出来的是能直接落的 Go 字符串。
package sheetproc

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf16"
)

// biffSegments 一串字节段（一条记录 + 它后面所有 CONTINUE 的正文），带读位置。
//
// 段与段之间没有「补齐」这一说：上一条串在段尾正好走完，下一条的头一个字节就落在新段的
// 第 0 字节；上一条还没走完，新段的第 0 字节是**重写的位标志**（决定余下字符是一个字节还是两个）。
// 这两件事只差一个下标，却是 .xls 预览里最难缠的一处——抄错的症状是整片字符串错位成乱码。
type biffSegments struct {
	list [][]byte
	i    int
	pos  int
}

// newSegments 把「一条记录的正文 + 它后面所有 CONTINUE 的正文」收成一个游标。
func newSegments(first []byte, conts [][]byte) *biffSegments {
	list := make([][]byte, 0, len(conts)+1)
	list = append(list, first)
	list = append(list, conts...)
	return &biffSegments{list: list}
}

// cur 当前段的正文。
func (s *biffSegments) cur() []byte { return s.list[s.i] }

// remaining 当前段还剩几字节。
func (s *biffSegments) remaining() int { return len(s.list[s.i]) - s.pos }

// cross 走到下一段。返回 false＝没有更多段了。
//
// resetToZero 这一参数不存在是有原因的：跨段之后 pos 一律从 0 起，调用方自己决定要不要
// 再吃掉那一字节的位标志（只有「字符还没读完」那一种需要）。
func (s *biffSegments) cross() bool {
	if s.i+1 >= len(s.list) {
		return false
	}
	s.i++
	s.pos = 0
	return true
}

// errStringRunsOut 段用完了而字符串还没读满：这是畸形，不是「文件到此为止」。
var errStringRunsOut = errors.New("字符串在 CONTINUE 用尽之前没读完")

// errHeaderSplit 字符串的头（字符数 + 位标志，可能还有富文本/注音的长度）被记录边界切开了。
//
// Excel 自己从不这么写（它把整条记录填到字符边界上），所以撞上这一支只有两种来源：
// 被改坏的字节，或某个不守规矩的写入器。宁可点名，不要错位读下去——
// 错位读出来的是一份「看着像数据」的乱码，而那比一条错误难查得多。
var errHeaderSplit = errors.New("字符串头被记录边界切开")

// strFlags BIFF 位标志里这一族用得到的三位。
const (
	flagHighByte = 0x01 // 字符按两字节 UTF-16LE 存；0＝按一字节（缺省代码页）
	flagPhonetic = 0x04 // 后面跟着注音数据，长度是那 4 个字节给的
	flagRichText = 0x08 // 后面跟着 cRun 枚富文本跑（每枚 4 字节）
)

// readXLUnicodeString 读一条 XLUnicodeString。
//
// lenLen 取 1 还是 2：BOUNDSHEET 的名字、WRITEACCESS 那类「短串」用 1，
// 格子里的文字与 SST 用 2（源: xlrd/biffh.py:241 unpack_unicode 的 lenlen 参数）。
// 读位置停在字符之后的下一个字段上，富文本跑与注音按长度跳过——预览要的是那串字，
// 不是哪一段穿哪枚字体（那件衣服在 XF 那一侧另有出处）。
func (s *biffSegments) readXLUnicodeString(lenLen int) (string, error) {
	if err := s.alignHeader(lenLen + 1); err != nil {
		return "", err
	}
	nchars := int(le16(s.cur(), s.pos))
	if lenLen == 1 {
		nchars = int(s.cur()[s.pos])
	}
	s.pos += lenLen
	if s.pos >= len(s.cur()) {
		// 零长串可以不跟位标志（源: xlrd/biffh.py:245「Ambiguous whether 0-length string…」）。
		if nchars == 0 {
			return "", nil
		}
		return "", errHeaderSplit
	}
	options := s.cur()[s.pos]
	s.pos++
	// 头部先记下两笔长度，数据却排在字符**之后**：富文本跑与注音都在正串字符之后按这个长度继续排。
	// 顺序是「先读 cRun(2) 再读 sz(4)，先跳 4×cRun 再跳 sz」（源: xlrd/biffh.py:274-279 与 316-333，
	// 本机真机文件的 SST 头 `cch=2, grbit=0x05, sz=16` 后面紧跟着的正是那两个汉字的 4 个字节）。
	// 把这两段当成排在字符之前读，症状不是报错而是整片错位：每个格子都会显示成隔壁那串的尾巴。
	var rtRuns, phoSize int
	if options&flagRichText != 0 {
		if s.remaining() < 2 {
			return "", errHeaderSplit
		}
		rtRuns = int(le16(s.cur(), s.pos))
		s.pos += 2
	}
	if options&flagPhonetic != 0 {
		if s.remaining() < 4 {
			return "", errHeaderSplit
		}
		phoSize = int(le32(s.cur(), s.pos))
		s.pos += 4
	}
	high := options&flagHighByte != 0
	var b strings.Builder
	// pending：上一段末尾那枚没配上低位代理的高位代理，留给这一段配成第二个字符。
	// 一个 emoji 在 cch 里算「两个字符」，因此它正好可以跨记录——不收这一枚的话，
	// 页面上会出现 U+FFFD，而用户会以为是数据坏了。
	var pending uint16
	for got := 0; got < nchars; {
		need := nchars - got
		if high {
			avail := minInt(s.remaining()/2, need)
			if avail == 0 {
				if !s.enterContinuation(&high) {
					return "", errStringRunsOut
				}
				continue
			}
			units := make([]uint16, 0, avail)
			cur := s.cur()
			for k := 0; k < avail; k++ {
				units = append(units, le16(cur, s.pos+2*k))
			}
			s.pos += 2 * avail
			got += avail
			// carry：这一批最后一个字位是高位代理。字符还没读完时它不许交给 utf16.Decode——
			// 交出去当场就变成一枚 U+FFFD（页面上多出一个乱码，而 emoji 本身照旧在），
			// 要留着和下一段的第一枚配成同一个字符。
			carry := trailingSurrogate(units)
			take := units
			if carry != 0 && got < nchars {
				take = units[:len(units)-1]
			}
			b.WriteString(string(decodeUnits(pending, take)))
			pending = carry
			if got == nchars {
				break
			}
			if !s.enterContinuation(&high) {
				return "", errStringRunsOut
			}
			continue
		}
		// 压缩那一支：一字节一字符，字节值就是码位（见 runeOfEachByte），跨过去之后按新段的位标志决定余下是不是两字节。
		avail := minInt(s.remaining(), need)
		if avail == 0 {
			if !s.enterContinuation(&high) {
				return "", errStringRunsOut
			}
			continue
		}
		raw := s.cur()[s.pos : s.pos+avail]
		s.pos += avail
		got += avail
		b.WriteString(string(runeOfEachByte(raw)))
		if got == nchars {
			break
		}
		if !s.enterContinuation(&high) {
			return "", errStringRunsOut
		}
	}
	// 字符读完，尾巴上那两段不用的数据仍要跳过：它们在段里排在串后，不跳就把下一串的头当成了数据。
	// 跳不完（段用尽）时这一趟整体作废：位置已经不可信，硬着头皮往下读只会得到一片错位文字。
	if err := s.skipBytes(rtRuns*4 + phoSize); err != nil {
		return "", err
	}
	return b.String(), nil
}

// enterContinuation 跨进下一段并按规范重读那一位标志（high 就地改写）。
//
// 返回 false＝段用尽。这一步必须在「字符还没读完」的每一处发生，包括恰好读满后又跨过的那一种：
// 读满即停，不再碰新段，正对齐 xlrd/book.py:1459 那支 pos>=datalen 的收法。
func (s *biffSegments) enterContinuation(high *bool) bool {
	if !s.cross() {
		return false
	}
	cur := s.cur()
	if len(cur) == 0 {
		return true
	}
	*high = cur[0]&flagHighByte != 0
	s.pos = 1
	return true
}

// alignHeader 字符串头只能整段读：要么在当前段读完，要么当前段正好走完、从新段第 0 字节起。
func (s *biffSegments) alignHeader(needBytes int) error {
	for s.remaining() < needBytes {
		if s.remaining() != 0 {
			return errHeaderSplit // 剩 1 字节却还要 2 字节：头被切开了
		}
		if !s.cross() {
			return errStringRunsOut
		}
	}
	return nil
}

// skipBytes 往后跳 n 字节，跨段就跨段（跳的是不用的富文本与注音数据）。
func (s *biffSegments) skipBytes(n int) error {
	for n > 0 {
		take := minInt(s.remaining(), n)
		if take == 0 {
			if !s.cross() {
				return errStringRunsOut
			}
			continue
		}
		s.pos += take
		n -= take
	}
	return nil
}

// decodeUnits 把一串 UTF-16LE 码元解成 rune，pending 是上一段留下的高位代理。
func decodeUnits(pending uint16, units []uint16) []rune {
	all := units
	if pending != 0 {
		all = append([]uint16{pending}, units...)
	}
	return utf16.Decode(all)
}

// trailingSurrogate 末尾那枚还没配上低位代理的高位代理（没有就回 0）。
func trailingSurrogate(units []uint16) uint16 {
	if len(units) == 0 {
		return 0
	}
	last := units[len(units)-1]
	if last >= 0xD800 && last <= 0xDBFF {
		return last
	}
	return 0
}

// sstStrings 解开共享字符串表：一条 SST + 紧跟其后的所有 CONTINUE。
//
// 头 8 字节是 cstTot 与 cstUnique。取 cstUnique 作条数而不是 cstTot：前者是去重后的实际条数，
// 格子里的 isst 指的就是它（源: xlrd/book.py:1170 与 unpack_SST_table 的 nstrings 参数）。
func sstStrings(body []byte, conts [][]byte) ([]string, error) {
	if len(body) < 8 {
		return nil, fmt.Errorf("SST 记录只有 %d 字节，连两条计数都放不下", len(body))
	}
	total := int(le32(body, 4))
	if total <= 0 {
		return nil, nil
	}
	// 上界：每条串最少 3 字节（cch+标志）加 1 字节字符，段里放不下那么多条就是被改坏的计数。
	if avail := segmentBytes(body, conts); total > avail/3 {
		return nil, fmt.Errorf("SST 声明 %d 条串，而这一段只有 %d 字节可用", total, avail)
	}
	segs := newSegments(body, conts)
	segs.pos = 8 // 两条计数之后才是第一条串
	out := make([]string, 0, total)
	for n := 0; n < total; n++ {
		str, err := segs.readXLUnicodeString(2)
		if err != nil {
			return out, err
		}
		out = append(out, str)
	}
	return out, nil
}

// runeOfEachByte 压缩段的还原：一字节一个字符，字节值直接当码位（0x93＝U+0093，不是“ 引号）。
//
// 这一条是实测钉的，不是照表推的：真 Excel 亲手写的 .xls 里，U+201C 一律走两字节那一支，
// 压缩字节 0x93 只能来自 U+0093；把那份文件 CODEPAGE 记录就地改成 1252 或 936，Excel 读回来仍是
// U+0093（探针 scratch/xlsoracle/probe_codepage_excel.py 与 probe_highbyte_excel.py）。
// 被移植的那份实现走的是同一条路：xlrd/biffh.py:296 压缩段一律 latin_1，并当场写明
// 「本地码页是 cp1252 时看起来对，别的码页就露馅」。
// 所以按 CODEPAGE 查表还原＝替文件编出一个 Excel 上不存在的字符。
func runeOfEachByte(raw []byte) []rune {
	runes := make([]rune, 0, len(raw))
	for _, b := range raw {
		runes = append(runes, rune(b))
	}
	return runes
}

// segmentBytes 一串段的字节总数（给「声明的长度装不装得下」这类判断用）。
func segmentBytes(first []byte, rest [][]byte) int {
	n := len(first)
	for _, b := range rest {
		n += len(b)
	}
	return n
}
