// BIFF 记录的读法：一条流就是一串 (opcode, 长度, 正文)。
//
// 这一层只管切记录、管偏移、管 CONTINUE 的续接，不认识任何记录的含义。
package sheetproc

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
)

// BIFF8 记录号。逐个对照 xlrd/biffh.py:114-213 那份常量抄的——那份表是真实现用了几十年、
// 跑在无数真文件上的读侧，比我从规范里回忆的可靠（同一族里 SST 的 CONTINUE 规则就是它先踩明的）。
const (
	opBOF           = 0x0809 // 一段子流的开头：全局区或一张表
	opEOF           = 0x000A // 一段子流的结尾
	opBoundsheet    = 0x0085 // 一张表的名字、可见性与子流起点
	opCodepage      = 0x0042 // 8 位字符按哪张表还原
	opDateMode      = 0x0022 // 1900 / 1904 纪元
	opSST           = 0x00FC // 共享字符串表
	opExtSST        = 0x00FF // SST 的跳转索引，本层用不上（整张表一次物化）
	opContinue      = 0x003C // 上一条记录的续，字符串会带着新的位标志跨过去
	opFilepass      = 0x002F // 旧版加密（RC4 / CryptAPI），正文在密码后面
	opWriteAccess   = 0x005C // 最后写入者，只用于「这文件是谁存的」
	opDefColWidth   = 0x0055 // 缺省列宽，单位是字符
	opDefRowHeight  = 0x0225 // 缺省行高，单位是缇
	opStandardWidth = 0x0099 // 标准列宽（算 ch 的尺子要用它）

	opDimension   = 0x0200 // 用过的矩形范围
	opRow         = 0x0208 // 一行：行高、隐藏、行级样式
	opColInfo     = 0x007D // 一段列：列宽、隐藏、缺省样式
	opMergedCells = 0x00E5
	opWindow2     = 0x023E // 这张表的窗口选项：冻结与否、网格线、是否可见
	opPane        = 0x0041 // 冻结分界的两条位置

	opBlank    = 0x0201 // 没写字但穿了衣服的格
	opMulBlank = 0x00BE // 上面那条按列段压缩
	opNumber   = 0x0203 // 双精度
	opRK       = 0x027E // 四个字节塞下的数（见 decodeRK）
	opMulRK    = 0x00BD // 上面那条按列段压缩
	opLabelSST = 0x00FD // 文字：存的是 SST 下标
	opLabel    = 0x0204 // 文字：整条 inline（BIFF3 前常见）
	opBoolErr  = 0x0205 // 布尔或错误，一位分辨是哪种
	opFormula  = 0x0006 // 公式：带缓存结果，结果类型在缓存那 8 字节里
	opStringR  = 0x0207 // 紧跟 opFormula 的文字结果
	opArray    = 0x0221 // 数组公式的续（跳过，结果仍归上一条 FORMULA）
	opShrfmla  = 0x04BC // 共享公式的定义（跳过）
	opTableOp  = 0x0236 // 模拟运算表（跳过）

	opFont    = 0x0031 // 字体表
	opFill    = 0x00E2 // 填充表：BIFF8 里 XF 自带图案，这张表只服务于旧版
	opBorder  = 0x00E1 // 边框表：同上，线型由固定序号表给出
	opXF      = 0x00E0 // 格穿的件衣服（含格式号、字体号、图案与边框号）
	opStyle   = 0x0293 // 样式是内置还是自定义
	opFormat  = 0x041E // 自定义数字格式串
	opPalette = 0x0092 // 索引色 8..56 那张表
	opXfExt   = 0x0863 // XF 的四字节扩展（渐变、第二底色）：旧版 Excel 不写它，本层也不读
)

// bofTypeWorkbook 全局区的 BOF.dt；bofTypeWorksheet 一张表的。两张表其余的 dt 值
// （0x0020 chart、0x0040 macroword、0x0100 workspace）都不是「能画的一张工作表」。
const (
	bofTypeWorkbook  = 0x0005
	bofTypeWorksheet = 0x0010
)

// biffVersion8 全局区 BOF.vers 里 BIFF8 写的那两个字节。
//
// 值就是 0x0600，不是 0x0060：源: xlrd/book.py:1310 `if version2 == 0x0600: version = 80`，
// 本机实测真机文件（Excel 写的那份）流首条 BOF 的体是 `00 06 05 00`，按小端取前两字节正是 0x0600。
// 曾经照规范标题里的「0x06」把它写成 0x0060，症状是所有真机 .xls 一律被判成「版本读不了」。
const biffVersion8 = 0x0600

// errBiffEOF 流走到头。单列一个值出来是因为「读到 EOF」在记录层是正常的收尾，
// 而「记录被截断」是畸形——两者都由 next 返回，混成一个 error 就分不出该收尾还是该报警。
var errBiffEOF = errors.New("biff: 流读完了")

// biffReader 一条流上的读位置。BOUNDSHEET 给的偏移就落到这里（seek），
// 一张表的子流读到底之后要回到全局区继续走，所以位置是状态而不是参数。
type biffReader struct {
	buf []byte
	pos int
}

// biffRecord 一条记录：号 + 正文（正文是 buf 上的切片，不复制）。
type biffRecord struct {
	op   uint16
	body []byte
}

// seek 跳到绝对偏移。越界不报错，让下一次 next 自然走到 EOF——
// 畸形偏移的症状是那张表画空，而不是整份文件打不开。
func (r *biffReader) seek(at int) {
	if at < 0 {
		at = 0
	}
	r.pos = at
}

// next 读下一条记录。返回的 error 要么是 errBiffEOF（正常收尾），要么是畸形。
//
// 长度检查两条都要：正文声明的长度超出流尾＝截断；单条超过 8224＝不是 BIFF8
// （那是规范给的最大记录体，超过它只能是被改坏的字节）。
func (r *biffReader) next() (biffRecord, error) {
	if r.pos+4 > len(r.buf) {
		if r.pos == len(r.buf) {
			return biffRecord{}, errBiffEOF
		}
		return biffRecord{}, fmt.Errorf("记录头只剩 %d 字节可用（在偏移 %d 处）", len(r.buf)-r.pos, r.pos)
	}
	op := binary.LittleEndian.Uint16(r.buf[r.pos:])
	n := int(binary.LittleEndian.Uint16(r.buf[r.pos+2:]))
	if n > maxBiffBody {
		return biffRecord{}, fmt.Errorf("记录 0x%04X 声明 %d 字节，超过单条上界 %d（在偏移 %d 处）", op, n, maxBiffBody, r.pos)
	}
	end := r.pos + 4 + n
	if end > len(r.buf) {
		return biffRecord{}, fmt.Errorf("记录 0x%04X 要 %d 字节，流里只剩 %d（在偏移 %d 处）", op, n, len(r.buf)-r.pos-4, r.pos)
	}
	rec := biffRecord{op: op, body: r.buf[r.pos+4 : end]}
	r.pos = end
	return rec, nil
}

// maxBiffBody BIFF8 单条记录体的上界（8224 = 8228 - 4，规范里那条写的是含头的 8228）。
const maxBiffBody = 8224

// nextExpect 读下一条并核对记录号；对不上就把位置退回去，让调用方自己决定怎么处置。
func (r *biffReader) nextExpect(op uint16) (biffRecord, error) {
	at := r.pos
	rec, err := r.next()
	if err != nil {
		return rec, err
	}
	if rec.op != op {
		r.seek(at)
		return biffRecord{}, fmt.Errorf("想要记录 0x%04X，读到的是 0x%04X", op, rec.op)
	}
	return rec, nil
}

// continueBodies 把紧跟在某条记录后面的所有 CONTINUE 的正文收成一串。
//
// SST 与长字符串都靠它：一条记录装不下，Excel 就顺着流往下写 CONTINUE。
// 读位置停在最后一条 CONTINUE 之后，调用方不必再自己跳过它们。
func (r *biffReader) continueBodies() [][]byte {
	var out [][]byte
	for {
		at := r.pos
		rec, err := r.next()
		if err != nil || rec.op != opContinue {
			r.seek(at)
			return out
		}
		out = append(out, rec.body)
	}
}

// le16/le32/le64 定点取数：越界一律回 0 而不是 panic。
//
// 调用方已经在每条记录开头核过长度，这三个是给「核过之后再切一刀」用的兜底，
// 真出现越界时宁可读出零，让上层那条「形状不对」的判据说话。
func le16(b []byte, at int) uint16 {
	if at < 0 || at+2 > len(b) {
		return 0
	}
	return binary.LittleEndian.Uint16(b[at:])
}

func le32(b []byte, at int) uint32 {
	if at < 0 || at+4 > len(b) {
		return 0
	}
	return binary.LittleEndian.Uint32(b[at:])
}

func le64(b []byte, at int) uint64 {
	if at < 0 || at+8 > len(b) {
		return 0
	}
	return binary.LittleEndian.Uint64(b[at:])
}

// f8 把 8 字节读成 IEEE double（BIFF 全是小端）。
func f8(b []byte, at int) float64 {
	return math.Float64frombits(le64(b, at))
}
