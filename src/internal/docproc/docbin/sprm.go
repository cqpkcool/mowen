package docbin

// Prl 一条 sprm：2 字节 opcode + 长度由 opcode 的 spra 字段决定的操作数（[MS-DOC] §2.6）。
//
// 这一层看着薄，其实是整份格式的承重墙：操作数长度算错一条，同一条 grpprl 里
// 后面的每一条都会从错的字节上开始读——表现为「文档里凭空多了些加粗」，
// 而错的那条往往根本没人认识（因为它的 opcode 是拼出来的）。
// 长度表逐字抄自 wordcraft crates/docbin/src/sprm.rs:36-56。
type prl struct {
	op      uint16
	operand []byte
}

// sgc 这条 sprm 改的是哪类属性：1 段落、2 字符、3 图片、4 节、5 表格（sprm.rs:21-23）。
func (p prl) sgc() uint8 { return uint8((p.op >> 10) & 7) }

// 两处例外的 opcode：长度不写在 spra 里。
const (
	opPChgTabs     = 0xC615 // sprmPChgTabs：制表位增删
	opPChgTabsPapx = 0xC60D // sprmPChgTabsPapx：同上，段落/样式那份
	opTDefTable    = 0xD608 // sprmTDefTable：表格网格与边框
)

// iterSprm 走一条 grpprl，返回它能完整解析出来的前缀。
//
// 尾巴解析不动时**丢掉**而不是报错（sprm.rs:27「Malformed tails are dropped」）：
// grpprl 的剩余字节大概率是被上游截断的，而已经解析出来的那几条格式是真的，
// 拿它们渲染比整段格式作废更接近用户在 Word 里看到的样子。
func iterSprm(grpprl []byte) []prl {
	var out []prl
	rest := grpprl
	for len(rest) >= 2 {
		op := u16le(rest, 0)
		after := rest[2:]
		n, ok := operandLen(op, after)
		if !ok || n > len(after) {
			break
		}
		out = append(out, prl{op: op, operand: after[:n]})
		rest = after[n:]
	}
	return out
}

// operandLen 按 spra（op 的最高 3 位）定操作数字节数。
func operandLen(op uint16, after []byte) (int, bool) {
	switch op {
	case opPChgTabs, opPChgTabsPapx:
		// 这两个的 cb 就写在操作数第一字节里；255 表示「按两头的条数自己算」：
		// cb, cTabs删除, 每条 4 字节, cTabs新增, 每条 3 字节（sprm.rs:39-45）。
		if len(after) == 0 {
			return 0, false
		}
		if after[0] != 0xFF {
			return 1 + int(after[0]), true
		}
		if len(after) < 2 {
			return 0, false
		}
		del := int(after[1])
		if len(after) <= 2+4*del {
			return 0, false
		}
		add := int(after[2+4*del])
		return 1 + 1 + 4*del + 1 + 3*add, true
	case opTDefTable:
		// TDefTableOperand.cb 数的是 cb 之后的字节再自增 1，所以操作数比 cb 长一字节（sprm.rs:49）。
		if len(after) < 2 {
			return 0, false
		}
		return 1 + int(u16le(after, 0)), true
	}
	switch op >> 13 {
	case 0, 1:
		return 1, true
	case 2, 4, 5:
		return 2, true
	case 3:
		return 4, true
	case 7:
		return 3, true
	case 6:
		if len(after) == 0 {
			return 0, false
		}
		return 1 + int(after[0]), true
	}
	return 0, false
}

// toggleKind 开关型操作数的四种取值：0 关、1 开、0x80 保持不变、0x81 取反（sprm.rs:64-78）。
type toggleKind uint8

const (
	toggleOff toggleKind = iota
	toggleOn
	toggleKeep
	toggleInvert
)

func toggleOf(p prl) toggleKind {
	v := byte(0)
	if len(p.operand) > 0 {
		v = p.operand[0]
	}
	switch v {
	case 0x81:
		return toggleInvert
	case 0x80:
		return toggleKeep
	case 0x00:
		return toggleOff
	}
	return toggleOn
}

// fromPrm0 piece 的 Prm0 里那 7 位 isprm 对应的 opcode（[MS-DOC] §2.9.215 表，sprm.rs:81-104 照抄）。
//
// 认不出来的 isprm 一律给 false：piece 级格式是可选的，猜一条反而会把没设的格式设上。
func fromPrm0(isprm uint8) (uint16, bool) {
	switch isprm {
	case 0x05:
		return 0x2461, true // sprmPJc
	case 0x07:
		return 0x2405, true // sprmPFKeep
	case 0x08:
		return 0x2406, true // sprmPFKeepFollow
	case 0x09:
		return 0x2407, true // sprmPFPageBreakBefore
	case 0x33:
		return 0x2435, true // sprmPWidowControl
	case 0x78:
		return 0x2640, true // sprmPOutLvl
	case 0x4D:
		return 0x2A0C, true // sprmCHighlight
	case 0x55:
		return 0x0835, true // sprmCFBold
	case 0x56:
		return 0x0836, true // sprmCFItalic
	case 0x57:
		return 0x0837, true // sprmCFStrike
	case 0x58:
		return 0x0838, true // sprmCFOutline
	case 0x59:
		return 0x0839, true // sprmCFShadow
	case 0x5A:
		return 0x083A, true // sprmCFSmallCaps
	case 0x5B:
		return 0x083B, true // sprmCFCaps
	case 0x5C:
		return 0x083C, true // sprmCFVanish
	case 0x5E:
		return 0x2A3E, true // sprmCKul
	case 0x62:
		return 0x2A42, true // sprmCIco
	case 0x74:
		return 0x0854, true // sprmCFImprint
	case 0x75:
		return 0x0855, true // sprmCFSpec
	}
	return 0, false
}

// 本模块认得的 opcode。名字沿用 [MS-DOC] 的 sprm 名，取值抄自
// wordcraft crates/docbin/src/fmt.rs:10-41 与 table.rs:20-24、lib.rs:47-50。
const (
	opCBold    = 0x0835 // sprmCFBold
	opCItalic  = 0x0836 // sprmCFItalic
	opCStrike  = 0x0837 // sprmCFStrike
	opCKul     = 0x2A3E // sprmCKul：下划线画法，0 表示没有
	opCHpsPos  = 0x4845 // sprmCFPos：上下标（以半点计）
	opCFtc0    = 0x4A4F // sprmCRgFtc0：字体表下标
	opCIstd    = 0x4A30 // sprmCISTD：字符样式（见 applyChar 里为何不处理）
	opPInTable = 0x2416 // sprmPInTable
	opPTtp     = 0x2417 // sprmPTtp：段落标记就是行末标记
	opPItap    = 0x6649 // sprmPItap：表格深度
	opPIlvl    = 0x260A // sprmPIlvl：列表层级
	opPIlfo    = 0x460B // sprmPIlfo：列表编号
	opPOutlvl  = 0x2640 // sprmPOutLvl：大纲级别
	opTMerge   = 0x5624 // sprmTMerge：横向合并的格号区间
)
