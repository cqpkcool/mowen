// 数字格式这一层：一枚衣服号说的是「这一格该穿成什么形」，以及页面上画不画得出那个形。
//
// 为什么这一层必须单开一个文件：BIFF 的格子里存的是**值**（一枚双精度），而 Excel 给人看的是
// **那一串字**（1,234.50 / 12.3% / 2024-01-05）。把值折成那串字的规则住在格式码里，而格式码有两处出处：
// 文件自己写的 FORMAT 记录，与内置号那张表。两处都可能说这件事，所以次序必须钉死（见 family 那一条），
// 钉它的不是本层编的规则，是被移植的那份实现（xlrd）在同一处的行为。
//
// 本轮（档 B）的口径要说白，因为它决定页面上那句话怎么写：
//   - 折法只有一种，就是「常规」那一形：把那个双精度最短可还原地写成十进制（numberText）。
//     常规这一形与 .xlsx 那一路对齐的理由是实的——xlsx 在常规格子里存的就是写入器写下的那串十进制，
//     excelize 对常规格式原样回它，而 Excel 自己往 <v> 里写的也是最短可回原值那一串。
//   - 文件里明写着别的格式码（千分位、货币、百分号、小数位、科学计数、日期、文本）时，
//     本层**不折那一串字**，而是数出有多少格受影响，到渲染出口一句话点名（见 styleLedger 的
//     rawNumber / rawDate 两笔与 warnUnpaintable 那两句）。
//     为什么不是画成空白，也不是猜一个形状：空白等于说「文件里这格没数」，
//     猜出来的形状等于往页面上写文件里没有的声明——这两条都是本包开头明令反对的那件事，
//     而「原值 + 一句点名」把损失说清了，值本身还留在页面上可抄。
//
// 上面那一条口径在**带格式码的那几格上与 .xlsx 那一路是真的不一致**，这不是漏掉了，是量出来的：
// excelize 取数默认 RawCellValue=false，也就是它在取那一步就按格式码把字折好了
// （源: excelize v2.11.0 的 excelize.go:84 那句注释，以及 rows.go:164 把它置成 false 的那一行），
// 所以同一枚日期格（内置 14 号）.xlsx 画 "03-15-23"、.xls 画 45000 那枚序列号，
// 同一枚千分位格（内置 4 号）.xlsx 画 "1,234.50"、.xls 画 1234.5。
// 两本判据各钉一边、合起来就是这条分岔的账面：TestXlsxNeverCountsRawNumbers（那边两笔恒为 0，
// 且那两格折出的正是上面那两串字）与 TestRenderXlsWarnsRawFormats（这边两笔按格计、话术在出口说）。
// 哪天 .xls 这一路也补上真正的折字器（档 A），要动的就是这两本判据与 warnUnpaintable 那两句。
package sheetproc

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

// biffFmtKind 内置格式号属于哪一族。号序照被移植的那份实现的常量（源: xlrd/biffh.py:63
// 的 FUN, FDT, FNU, FGE, FTX = range(5)），本层一个不改：改了就得连那张区间表一起重数，
// 而那张表是逐号从裁判生成的（见下面两张表的出处）。
type biffFmtKind byte

const (
	biffFmtUnknown biffFmtKind = iota // FUN：没登记（区间表里的号都是登记过的）
	biffFmtDate                       // FDT：日期或时间
	biffFmtNumber                     // FNU：数（含货币、百分号、科学计数）
	biffFmtGeneral                    // FGE：常规
	biffFmtText                       // FTX：文本（@ 那一族）
)

// biffBuiltinFormatCode 内置号 → US English 的那一条格式码（源: xlrd/formatting.py:364-402
// std_format_strings，逐号生成，生成器是 scratch/xlsoracle/gen_numfmt_table.py）。
// 36 枚，号不连续：Excel 自己就没把 0..163 排满，缺的那几段（23..26、36 以上那些区间外的号）
// 是留给 locale 与将来的，本层不替它编一条码。
//
// 为什么用裁判那份而不是 excelize 那份（它同样有一张内置表，numfmt.go:71 起）：
// 本族承诺的是「与 xlrd 喂同一把尺子」；两份的差别在大小写与 20/21 那两枚的 hh/h（xlrd 写 h:mm，
// excelize 写 hh:mm），差别只落在码串本身，而这一族本轮只拿码串判「是不是日期」——
// 判据用的是裁判，就必须拿裁判的码进来，否则差分要为这几枚开豁免。
var biffBuiltinFormatCode = map[int]string{
	0:  "General",
	1:  "0",
	2:  "0.00",
	3:  "#,##0",
	4:  "#,##0.00",
	5:  "$#,##0_);($#,##0)",
	6:  "$#,##0_);[Red]($#,##0)",
	7:  "$#,##0.00_);($#,##0.00)",
	8:  "$#,##0.00_);[Red]($#,##0.00)",
	9:  "0%",
	10: "0.00%",
	11: "0.00E+00",
	12: "# ?/?",
	13: "# ??/??",
	14: "m/d/yy",
	15: "d-mmm-yy",
	16: "d-mmm",
	17: "mmm-yy",
	18: "h:mm AM/PM",
	19: "h:mm:ss AM/PM",
	20: "h:mm",
	21: "h:mm:ss",
	22: "m/d/yy h:mm",
	37: "#,##0_);(#,##0)",
	38: "#,##0_);[Red](#,##0)",
	39: "#,##0.00_);(#,##0.00)",
	40: "#,##0.00_);[Red](#,##0.00)",
	41: "_(* #,##0_);_(* (#,##0);_(* \"-\"_);_(@_)",
	42: "_($* #,##0_);_($* (#,##0);_($* \"-\"_);_(@_)",
	43: "_(* #,##0.00_);_(* (#,##0.00);_(* \"-\"??_);_(@_)",
	44: "_($* #,##0.00_);_($* (#,##0.00);_($* \"-\"??_);_(@_)",
	45: "mm:ss",
	46: "[h]:mm:ss",
	47: "mm:ss.0",
	48: "##0.0E+0",
	49: "@",
}

// biffBuiltinFormatKind 内置号 → 那一族（源: xlrd/formatting.py:404-425 fmt_code_ranges
// 展开成的 std_format_code_types，同一趟生成）。
//
// 这张表比上面那张宽：CJK 与泰文那二十来枚内置号（27..36、50..58、67..70、71..81）
// **有族无码**——码随 locale 变，裁判自己也不填（同处 :692 那句注释）。
// 这正是判日期要用族而不是只解码串的理由：那种号在真机文件里就是日期，而码是空的。
var biffBuiltinFormatKind = map[int]biffFmtKind{
	0:  biffFmtGeneral, // General
	1:  biffFmtNumber,  // 0
	2:  biffFmtNumber,  // 0.00
	3:  biffFmtNumber,  // #,##0
	4:  biffFmtNumber,  // #,##0.00
	5:  biffFmtNumber,  // $#,##0_);($#,##0)
	6:  biffFmtNumber,  // $#,##0_);[Red]($#,##0)
	7:  biffFmtNumber,  // $#,##0.00_);($#,##0.00)
	8:  biffFmtNumber,  // $#,##0.00_);[Red]($#,##0.00)
	9:  biffFmtNumber,  // 0%
	10: biffFmtNumber,  // 0.00%
	11: biffFmtNumber,  // 0.00E+00
	12: biffFmtNumber,  // # ?/?
	13: biffFmtNumber,  // # ??/??
	14: biffFmtDate,    // m/d/yy
	15: biffFmtDate,    // d-mmm-yy
	16: biffFmtDate,    // d-mmm
	17: biffFmtDate,    // mmm-yy
	18: biffFmtDate,    // h:mm AM/PM
	19: biffFmtDate,    // h:mm:ss AM/PM
	20: biffFmtDate,    // h:mm
	21: biffFmtDate,    // h:mm:ss
	22: biffFmtDate,    // m/d/yy h:mm
	27: biffFmtDate,    //
	28: biffFmtDate,    //
	29: biffFmtDate,    //
	30: biffFmtDate,    //
	31: biffFmtDate,    //
	32: biffFmtDate,    //
	33: biffFmtDate,    //
	34: biffFmtDate,    //
	35: biffFmtDate,    //
	36: biffFmtDate,    //
	37: biffFmtNumber,  // #,##0_);(#,##0)
	38: biffFmtNumber,  // #,##0_);[Red](#,##0)
	39: biffFmtNumber,  // #,##0.00_);(#,##0.00)
	40: biffFmtNumber,  // #,##0.00_);[Red](#,##0.00)
	41: biffFmtNumber,  // _(* #,##0_);_(* (#,##0);_(* "-"_);_(@_)
	42: biffFmtNumber,  // _($* #,##0_);_($* (#,##0);_($* "-"_);_(@_)
	43: biffFmtNumber,  // _(* #,##0.00_);_(* (#,##0.00);_(* "-"??_);_(@_)
	44: biffFmtNumber,  // _($* #,##0.00_);_($* (#,##0.00);_($* "-"??_);_(@_)
	45: biffFmtDate,    // mm:ss
	46: biffFmtDate,    // [h]:mm:ss
	47: biffFmtDate,    // mm:ss.0
	48: biffFmtNumber,  // ##0.0E+0
	49: biffFmtText,    // @
	50: biffFmtDate,    //
	51: biffFmtDate,    //
	52: biffFmtDate,    //
	53: biffFmtDate,    //
	54: biffFmtDate,    //
	55: biffFmtDate,    //
	56: biffFmtDate,    //
	57: biffFmtDate,    //
	58: biffFmtDate,    //
	59: biffFmtNumber,  //
	60: biffFmtNumber,  //
	61: biffFmtNumber,  //
	62: biffFmtNumber,  //
	67: biffFmtNumber,  //
	68: biffFmtNumber,  //
	69: biffFmtNumber,  //
	70: biffFmtNumber,  //
	71: biffFmtDate,    //
	72: biffFmtDate,    //
	73: biffFmtDate,    //
	74: biffFmtDate,    //
	75: biffFmtDate,    //
	76: biffFmtDate,    //
	77: biffFmtDate,    //
	78: biffFmtDate,    //
	79: biffFmtDate,    //
	80: biffFmtDate,    //
	81: biffFmtDate,    //
}

// biffNumberFamily 一格的数字格式落到页面上的哪一族后果。三族就够：
// 常规（画的就是那个数本身，不算损失）、数式（那一串形状画不出来）、日期时间（连数都不该是这个数）。
type biffNumberFamily byte

const (
	biffFamilyGeneral biffNumberFamily = iota // 常规
	biffFamilyNumber                          // 千分位 / 货币 / 百分号 / 小数位 / 科学计数 / 文本 @
	biffFamilyDate                            // 日期或时间：页面上是序列号
)

// family 把一条格式号解成上面三族之一。次序逐条对着被移植的那份实现（源:
// xlrd/formatting.py:525-571 handle_format 与 :688-697 fill_in_standard_formats）：
//
//	① 文件为这个号写过 FORMAT 记录 → 只看那串码，走 isDateFormatCode 那条启发式。
//	   内置号也可以被覆盖：真机 Excel 会替它写本地化后的码（22 份语料里 5 号是人民币、56 号是时分秒），
//	   文件里那一条才是这张表用的那一条——裁判在 format_map 上也是同一件事：
//	   handle_format 直接占号，fill_in_standard_formats 只填没被占的那些。
//	② 没写过而内置表登记了这个号 → 用内置表那一族（那一段段区间是规范与 OOXML 那份表给的）。
//	③ 两处都没有（164 往上却没 FORMAT 记录，或区间表没登记这个内置号）→ 按常规。
//	   这不是本层让一步：裁判在 handle_xf 里就是拿 format_map 命中与否决定要不要把
//	   xf.format_key 清成 0（源: formatting.py:1009-1014），一个没码的自定义号在它那里就是 General。
func (s *biffStyles) family(formatKey int) biffNumberFamily {
	if code, ok := s.formats[formatKey]; ok {
		if isDateFormatCode(code) {
			return biffFamilyDate
		}
		if isGeneralCode(code) {
			return biffFamilyGeneral
		}
		return biffFamilyNumber
	}
	switch biffBuiltinFormatKind[formatKey] {
	case biffFmtDate:
		return biffFamilyDate
	case biffFmtGeneral:
		return biffFamilyGeneral
	case biffFmtNumber, biffFmtText:
		return biffFamilyNumber
	}
	// 号既没有 FORMAT 记录也不在内置区间表里（含 ③ 与 FUN 那一支）：按裁判的清零行为走常规。
	return biffFamilyGeneral
}

// generalCodeSet 「常规」那几条形写法。裁判把大小写两种都收进 non_date_formats
// （源: xlrd/formatting.py:441-447 —— 'General' / 'GENERAL' / 'general'，后两枚是 OOo Calc 与
// pyExcelerator 那两个写入器写出来的），所以这里判的是大小写不敏感而不是字面相等。
// 空串也算常规：② 那一支里内置号 0 的码是 "General"，而 ③ 那一支走到这里时码是空的——
// 两处的意思都是「文件没为这一格说任何一种形状」。
func isGeneralCode(code string) bool {
	c := strings.TrimSpace(code)
	return c == "" || strings.EqualFold(c, "general")
}

// biffDateChars 日期与时间的那几个字母（源: xlrd/formatting.py:429 date_chars = 'ymdhs'，
// 大小写两枚都算，权重 5 见同处 :431-433 那个字典）。m 既是月也是分，裁判也不分——
// 这一条是启发式本身的一部分，不是本层偷懒。
const biffDateChars = "ymdhsYMDHS"

// biffNumChars 数的那几个字母（源: xlrd/formatting.py:438-442 num_char_dict：0 # ? 各 5）。
const biffNumChars = "0#?"

// biffSkipChars 进了「压缩后的串」但不参与计数的字符（源: xlrd/formatting.py:435-436
// skip_char_dict = '$-+/(): '）。少收一枚的症状是 "$#,##0" 这类码里那个 '$' 被留着，
// 计数虽然仍只认 0/#/? 不改变结论，但压缩后的串与裁判不同形，非日期那张对照表就再也比不动了。
const biffSkipChars = "$-+/(): "

// biffNeverDate 压缩后整串等于这几枚之一时一律不算日期（源: xlrd/formatting.py:443-449
// non_date_formats，六枚一枚不落照抄）。其中 'General' 的三种大小写与 '@' 是承重的：
// 少了它们，"@…" 那一族要在第二步里靠「一个字母都没数到」侥幸回否，而整串相等这条短路才是裁判的判据。
// 那两枚科学计数（'0.00E+00'、'##0.0E+0'）按字母表本来也数不出日期字母，照抄不是为了结论，
// 是为了这一支的短路次序与裁判逐字相同——差分比的是「同一条码同一个答案」，
// 任何一处自创的捷径都要在账上开一条豁免，而豁免开多了那条差分就不再承重。
var biffNeverDate = map[string]bool{
	"0.00E+00": true,
	"##0.0E+0": true,
	"General":  true,
	"GENERAL":  true,
	"general":  true,
	"@":        true,
}

// biffBrackets 方括号那一族整段摘掉（源: xlrd/formatting.py:457 fmt_bracketed_sub，
// 正则是 r'\[[^]]*\]'）。'[Red]' 是颜色、'[h]' 是「小时不封顶」，两者都不该数成日期字母。
var biffBrackets = regexp.MustCompile(`\[[^\]]*\]`)

// isDateFormatCode 「这一串格式码说的是日期或时间吗」——被移植的那份实现那条启发式的移植件
// （源: xlrd/formatting.py:462-523 is_date_format_string）。两步：
//
//	第一步压缩：双引号里的是文字，整段跳过；反斜杠/下划线/星号各自「吃掉后面那一枚」；
//	上面那张跳过表里的字符不进串。然后摘掉所有方括号段，整串命中 non_date_formats 直接回否。
//	第二步计数：剩下的串里数日期字母与数字字母各几枚——只有日期字母算是日期，
//	只有数字字母算不算是，两样都有时按枚数比大小（裁判同一处最后那行 return date_count > num_count）。
//
// 分号（多段格式的分界）在计数那一趟里既不加日期也不加数字，只把 got_sep 置真，
// 而 got_sep 只影响裁判那两条 verbosity 日志（本层不打日志，所以这里不收这个量）。
func isDateFormatCode(code string) bool {
	state := 0
	var sb strings.Builder
	for _, r := range code {
		switch state {
		case 0:
			switch {
			case r == '"':
				state = 1 // 进双引号：里面全是文字
			case r == '\\' || r == '_' || r == '*':
				state = 2 // 这三枚各自吃掉后面那一枚
			case strings.ContainsRune(biffSkipChars, r):
				// 跳过：不进压缩后的串
			default:
				sb.WriteRune(r)
			}
		case 1:
			if r == '"' {
				state = 0
			}
		case 2:
			state = 0
		}
	}
	s := biffBrackets.ReplaceAllString(sb.String(), "")
	if biffNeverDate[s] {
		return false
	}
	dateCount, numCount := 0, 0
	for _, r := range s {
		switch {
		case strings.ContainsRune(biffDateChars, r):
			dateCount += 5
		case strings.ContainsRune(biffNumChars, r):
			numCount += 5
		}
	}
	if dateCount > 0 && numCount == 0 {
		return true
	}
	if numCount > 0 && dateCount == 0 {
		return false
	}
	return dateCount > numCount
}

// numberText 把一格里那枚双精度折成页面上的那一串字（档 B 只有这一种折法，理由在本文件顶部）。
//
// 取 strconv 的 'f' 形而不用 'g'：'f' 永远不出指数，而 'g' 会在 1e15 那一带换成 1.2346e+15 这种写法。
// Excel 的「常规」在列宽不够时才改口成科学计数，那是浏览器那一侧按宽度定的事，
// 本层把定长的数交给页面，宽度归 CSS（见 html.go 里那条 table-layout:fixed）。
//
// NaN 与 ±Inf 是畸形文件才会有的取值（BIFF 自己把错误存成 cellError，不存 NaN）：
// 那三种一律落成 Excel 溢出时写的那一枚 #NUM!，而不是 Go 自己的 "+Inf"——
// 页面上出现后者，用户会以为是这一层算坏了。
func numberText(v float64) string {
	if isNaNOrInf(v) {
		return "#NUM!"
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// boolText 布尔格在页面上的那两枚字。Excel 自己显示 TRUE / FALSE（全大写），
// 而 .xlsx 那一侧走的是 excelize 的取数，回的同一大写形状——这里不另发明一套 Yes/No。
func boolText(b bool) string {
	if b {
		return "TRUE"
	}
	return "FALSE"
}

// 下面四枚方法是 .xls 那一侧 styler 的数字格式支：账记在共用的 styleLedger 上，
// 出口那两句话在 sheetproc.go 的 warnUnpaintable（两种文件同一句，理由见那一条）。

// familyOf 第 id 件衣服的数字格式那一族。号越界按常规：与 get 对越界号回缺省那件衣服同一个形状。
//
// 缓存按衣服号而不按格：一张表上千格往往只穿三五件衣服，逐格调那条启发式要把同一条码扫几千遍。
// 也不必随 useSheet 换掉——格式码与那一族都是全局区的事实，与哪张表无关。
func (d *biffStyler) familyOf(xfID int) biffNumberFamily {
	if f, ok := d.famByID[xfID]; ok {
		return f
	}
	f := biffFamilyGeneral
	if xfID >= 0 && xfID < len(d.st.xfs) {
		f = d.st.family(d.st.xfs[xfID].formatKey)
	}
	d.famByID[xfID] = f
	return f
}

// numberText 折那一串字，并把「这一格的格式画不出那个形」记进共用的账。
//
// 账按**格**记而不是按衣服记：页面上要说的是「这份工作簿里有多少格是那样」，
// 而一件衣服可能被一千格穿着。计数只发生一次（在把值落进格子的这一处），
// 之后画 HTML 那一趟不再问格式族——两处各记一遍的症状是一格被算成两处损失。
func (d *biffStyler) numberText(xfID int, v float64) string {
	switch d.familyOf(xfID) {
	case biffFamilyDate:
		d.rawDate++
	case biffFamilyNumber:
		d.rawNumber++
	}
	return numberText(v)
}

// isNaNOrInf 收成一处，是为了让 numberText 那一支读起来只有一件事：这枚值不是数。
func isNaNOrInf(v float64) bool { return math.IsNaN(v) || math.IsInf(v, 0) }
