package sheetproc

// 数字格式那一层的判据（档 B）。
//
// 这一族的期望值有两处是**生成**来的，不是本人编的：
//   - 两张内置表由 scratch/xlsoracle/gen_numfmt_table.py 从裁判（本机 xlrd 2.0.1）现抄；
//   - 下面那条日期判决 golden 由 scratch/xlsoracle/numfmt_diff.py 把 128 枚格式码
//     （内置那 36 条 + 22 份真机语料里写过的每一条 + 一批专挑短路次序的形状）
//     逐条喂给 xlrd.formatting.is_date_format_string 抄回判决。
//
// 那同一只脚本还会把两张表逐号重比一遍（RESULT=OK 才算账面没落后）。
// 为什么非要现生成：自己按规范复述一条期望值，会和被移植的那份实现共享同一个错——
// 两边都错成同一个形状时判据全绿，而页面上那一格是坏的（本族的老规矩）。

import (
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

// dateCase 一条格式码与裁判对它的判决。
type dateCase struct {
	code string
	date bool
}

// biffDateGolden 裁判的判决原样抄回（128 行，其中判真 20 行）。
//
// 里面有几种形状是承重的，别当冗余删掉：
//   - ""（一条长度为 0 的 FORMAT 记录）：判假，而我们的 family 先问这条启发式、再问 isGeneralCode；
//   - "General" / "general" / "GENERAL" / "@"：靠 non_date_formats 那次整串短路回否；
//   - "0.00E+00" 与 "##0.0E+0"：裁判的短路，不是按字母数出来的；
//   - "\"h:mm\"" 与 "\"上午/下午 \"hh\"時\"mm\"分\"ss\"秒 \""：双引号里的文字先整段跳过，
//     前者一个字母都没数到、后者靠引号外的 hh/mm/ss 数真——同一个规则的两头。
//   - "\"↑\"0.0000" 那一族：引号里是箭头，跳过后只剩数字字母。
var biffDateGolden = []dateCase{
	{code: "", date: false},
	{code: "\"$\"#,##0.00_);(\"$\"#,##0.00)", date: false},
	{code: "\"$\"#,##0.00_);[Red](\"$\"#,##0.00)", date: false},
	{code: "\"$\"#,##0.00_);[Red]\\(\"$\"#,##0.00\\)", date: false},
	{code: "\"$\"#,##0.00_);\\(\"$\"#,##0.00\\)", date: false},
	{code: "\"$\"#,##0_);(\"$\"#,##0)", date: false},
	{code: "\"$\"#,##0_);[Red](\"$\"#,##0)", date: false},
	{code: "\"$\"#,##0_);[Red]\\(\"$\"#,##0\\)", date: false},
	{code: "\"$\"#,##0_);\\(\"$\"#,##0\\)", date: false},
	{code: "\"HK$\"#,##0.00_);[Red]\\(\"HK$\"#,##0.00\\)", date: false},
	{code: "\"HK$\"#,##0.00_);\\(\"HK$\"#,##0.00\\)", date: false},
	{code: "\"HK$\"#,##0_);[Red]\\(\"HK$\"#,##0\\)", date: false},
	{code: "\"HK$\"#,##0_);\\(\"HK$\"#,##0\\)", date: false},
	{code: "\"On\";\"On\";\"Off\"", date: false},
	{code: "\"True\";\"True\";\"False\"", date: false},
	{code: "\"Yes\";\"Yes\";\"No\"", date: false},
	{code: "\"h:mm\"", date: false},
	{code: "\"↑\"0.0000", date: false},
	{code: "\"↓\"0.0000", date: false},
	{code: "\"上午/下午 \"hh\"時\"mm\"分\"ss\"秒 \"", date: true},
	{code: "\"开\";\"开\";\"关\"", date: false},
	{code: "\"是\";\"是\";\"否\"", date: false},
	{code: "\"真\";\"真\";\"假\"", date: false},
	{code: "\"￥\"#,##0.00;\"￥\"\\-#,##0.00", date: false},
	{code: "\"￥\"#,##0.00;[Red]\"￥\"\\-#,##0.00", date: false},
	{code: "\"￥\"#,##0.00;[Red]\\-\"￥\"#,##0.00", date: false},
	{code: "\"￥\"#,##0.00;\\-\"￥\"#,##0.00", date: false},
	{code: "\"￥\"#,##0.00_);[Red]\\(\"￥\"#,##0.00\\)", date: false},
	{code: "\"￥\"#,##0.00_);\\(\"￥\"#,##0.00\\)", date: false},
	{code: "\"￥\"#,##0;\"￥\"\\-#,##0", date: false},
	{code: "\"￥\"#,##0;[Red]\"￥\"\\-#,##0", date: false},
	{code: "\"￥\"#,##0;[Red]\\-\"￥\"#,##0", date: false},
	{code: "\"￥\"#,##0;\\-\"￥\"#,##0", date: false},
	{code: "\"￥\"#,##0_);[Red]\\(\"￥\"#,##0\\)", date: false},
	{code: "\"￥\"#,##0_);\\(\"￥\"#,##0\\)", date: false},
	{code: "# ?/?", date: false},
	{code: "# ??/??", date: false},
	{code: "##0.0E+0", date: false},
	{code: "#,##0", date: false},
	{code: "#,##0.00", date: false},
	{code: "#,##0.00_);(#,##0.00)", date: false},
	{code: "#,##0.00_);[Red](#,##0.00)", date: false},
	{code: "#,##0_);(#,##0)", date: false},
	{code: "#,##0_);[Red](#,##0)", date: false},
	{code: "$#,##0.00_);($#,##0.00)", date: false},
	{code: "$#,##0.00_);[Red]($#,##0.00)", date: false},
	{code: "$#,##0_);($#,##0)", date: false},
	{code: "$#,##0_);[Red]($#,##0)", date: false},
	{code: "0", date: false},
	{code: "0\".0\"", date: false},
	{code: "0%", date: false},
	{code: "0.0", date: false},
	{code: "0.0#\" 万\"", date: false},
	{code: "0.00", date: false},
	{code: "0.00%", date: false},
	{code: "0.000", date: false},
	{code: "0.0000", date: false},
	{code: "0.00000", date: false},
	{code: "0.000000", date: false},
	{code: "0.0000_ ", date: false},
	{code: "0.0000_);[Red]\\(0.0000\\)", date: false},
	{code: "0.000_);[Red]\\(0.000\\)", date: false},
	{code: "0.00;-0.00", date: false},
	{code: "0.00E+00", date: false},
	{code: "0.00_ ", date: false},
	{code: "0.00_);[Red]\\(0.00\\)", date: false},
	{code: "0.0_);[Red]\\(0.0\\)", date: false},
	{code: "0_ ", date: false},
	{code: ";;", date: false},
	{code: "@", date: false},
	{code: "GENERAL", date: false},
	{code: "General", date: false},
	{code: "MM/DD/YYYY", date: true},
	{code: "YY/MM/DD", date: true},
	{code: "[$-404]yyyy/m/d", date: true},
	{code: "[$-F400]h:mm:ss\\ AM/PM", date: true},
	{code: "[$€-2]\\ #,##0.00_);[Red]\\([$€-2]\\ #,##0.00\\)", date: false},
	{code: "[Red]0.0", date: false},
	{code: "[h]:mm:ss", date: true},
	{code: "\\$#,##0.00_);[Red]\\(\\$#,##0.00\\)", date: false},
	{code: "\\$#,##0.00_);\\(\\$#,##0.00\\)", date: false},
	{code: "\\$#,##0_);[Red]\\(\\$#,##0\\)", date: false},
	{code: "\\$#,##0_);\\(\\$#,##0\\)", date: false},
	{code: "\\d", date: false},
	{code: "_ \"￥\"* #,##0.00_ ;_ \"￥\"* \\-#,##0.00_ ;_ \"￥\"* \"-\"??_ ;_ @_ ", date: false},
	{code: "_ \"￥\"* #,##0_ ;_ \"￥\"* \\-#,##0_ ;_ \"￥\"* \"-\"_ ;_ @_ ", date: false},
	{code: "_ * #,##0.0000_ ;_ * \\-#,##0.0000_ ;_ * \"-\"??_ ;_ @_ ", date: false},
	{code: "_ * #,##0.00_ ;_ * \\-#,##0.00_ ;_ * \"-\"??_ ;_ @_ ", date: false},
	{code: "_ * #,##0_ ;_ * \\-#,##0_ ;_ * \"-\"_ ;_ @_ ", date: false},
	{code: "_(\"$\"* #,##0.00_);_(\"$\"* (#,##0.00);_(\"$\"* \"-\"??_);_(@_)", date: false},
	{code: "_(\"$\"* #,##0.00_);_(\"$\"* \\(#,##0.00\\);_(\"$\"* \"-\"??_);_(@_)", date: false},
	{code: "_(\"$\"* #,##0_);_(\"$\"* (#,##0);_(\"$\"* \"-\"_);_(@_)", date: false},
	{code: "_(\"$\"* #,##0_);_(\"$\"* \\(#,##0\\);_(\"$\"* \"-\"_);_(@_)", date: false},
	{code: "_(\"HK$\"* #,##0.00_);_(\"HK$\"* \\(#,##0.00\\);_(\"HK$\"* \"-\"??_);_(@_)", date: false},
	{code: "_(\"HK$\"* #,##0_);_(\"HK$\"* \\(#,##0\\);_(\"HK$\"* \"-\"_);_(@_)", date: false},
	{code: "_(\"￥\"* #,##0.00_);_(\"￥\"* \\(#,##0.00\\);_(\"￥\"* \"-\"??_);_(@_)", date: false},
	{code: "_(\"￥\"* #,##0_);_(\"￥\"* \\(#,##0\\);_(\"￥\"* \"-\"_);_(@_)", date: false},
	{code: "_($* #,##0.00_);_($* (#,##0.00);_($* \"-\"??_);_(@_)", date: false},
	{code: "_($* #,##0_);_($* (#,##0);_($* \"-\"_);_(@_)", date: false},
	{code: "_(* #,##0.000_);_(* \\(#,##0.000\\);_(* \"-\"_);_(@_)", date: false},
	{code: "_(* #,##0.00_);_(* (#,##0.00);_(* \"-\"??_);_(@_)", date: false},
	{code: "_(* #,##0.00_);_(* \\(#,##0.00\\);_(* \"-\"??_);_(@_)", date: false},
	{code: "_(* #,##0.00_);_(* \\(#,##0.00\\);_(* \"-\"_);_(@_)", date: false},
	{code: "_(* #,##0.0_);_(* \\(#,##0.0\\);_(* \"-\"_);_(@_)", date: false},
	{code: "_(* #,##0_);_(* (#,##0);_(* \"-\"_);_(@_)", date: false},
	{code: "_(* #,##0_);_(* \\(#,##0\\);_(* \"-\"_);_(@_)", date: false},
	{code: "_-\"x\"_-", date: false},
	{code: "_-\"￥\"* #,##0.00_-;\\-\"￥\"* #,##0.00_-;_-\"￥\"* \"-\"??_-;_-@_-", date: false},
	{code: "_-\"￥\"* #,##0_-;\\-\"￥\"* #,##0_-;_-\"￥\"* \"-\"_-;_-@_-", date: false},
	{code: "_-* #,##0.00_-;\\-* #,##0.00_-;_-* \"-\"??_-;_-@_-", date: false},
	{code: "_-* #,##0_-;\\-* #,##0_-;_-* \"-\"_-;_-@_-", date: false},
	{code: "aaa\"hh\"\"mm\"\"ss\"", date: false},
	{code: "d-mmm", date: true},
	{code: "d-mmm-yy", date: true},
	{code: "d-mmm-yy;@", date: true},
	{code: "d??", date: false},
	{code: "general", date: false},
	{code: "h:mm", date: true},
	{code: "h:mm AM/PM", date: true},
	{code: "h:mm:ss", date: true},
	{code: "h:mm:ss AM/PM", date: true},
	{code: "m/d/yy", date: true},
	{code: "m/d/yy h:mm", date: true},
	{code: "mm:ss", date: true},
	{code: "mm:ss.0", date: true},
	{code: "mmm-yy", date: true},
	{code: "yyyy\"年\"m\"月\"d\"日\"", date: true},
	{code: "yyyy\\-mm\\-dd", date: true},
}

// TestIsDateFormatCodeGolden 那条启发式的移植件与裁判逐码同判。
func TestIsDateFormatCodeGolden(t *testing.T) {
	if len(biffDateGolden) < 100 {
		t.Fatalf("golden 只剩 %d 行：这条判据的内容跑掉了（重新生成：python scratch/xlsoracle/numfmt_diff.py）",
			len(biffDateGolden))
	}
	seenTrue := 0
	for _, c := range biffDateGolden {
		if got := isDateFormatCode(c.code); got != c.date {
			t.Errorf("格式码 %q 判成 %v，裁判判 %v", c.code, got, c.date)
		}
		if c.date {
			seenTrue++
		}
	}
	if seenTrue == 0 {
		t.Fatal("golden 里一条日期都没有：上面那条循环可以在「全都判假」的坏移植上一直绿")
	}
	if seenTrue != 20 {
		t.Errorf("golden 里判真的有 %d 枚，抄回来时是 20 枚：语料换过就得重新生成，别改这里的数", seenTrue)
	}
}

// TestBiffBuiltinTablesShape 两张内置表的形状（号不连续那两件事）。
//
// 值本身由那只脚本逐号与裁判对账，这里钉的是**读代码的人会碰到的那两种坏**：
// 把 36 枚当成 0..35 排满（于是 CJK 那一段被抹平）、把「有族无码」那一段当成漏抄而顺手补码。
func TestBiffBuiltinTablesShape(t *testing.T) {
	if len(biffBuiltinFormatCode) != 36 {
		t.Errorf("内置码表 %d 枚，期望 36（源: xlrd/formatting.py:364-402 那张 std_format_strings）",
			len(biffBuiltinFormatCode))
	}
	if len(biffBuiltinFormatKind) != 74 {
		t.Errorf("内置族表 %d 枚，期望 74（源: 同处 :404-425 那一段段区间）", len(biffBuiltinFormatKind))
	}
	// 27..36 是「有族无码」那一段（CJK：码随 locale 变，裁判自己也不填）。
	// 这一条钉住两件事：族表里确有这些号，而码表里确没有——补上码就等于替全机种编一条格式串。
	for key := 27; key <= 36; key++ {
		if _, ok := biffBuiltinFormatKind[key]; !ok {
			t.Errorf("内置族表少了 %d 号那一段（CJK 区间）", key)
		}
		if code, ok := biffBuiltinFormatCode[key]; ok {
			t.Errorf("%d 号本该有族无码，表里却写着 %q", key, code)
		}
	}
	// 缺号那一支也得是真的缺：区间外的 23 号两处都不该有。
	if _, ok := biffBuiltinFormatCode[23]; ok {
		t.Error("23 号不在裁判的区间表里却有码：那是本层替 Excel 编的一条码")
	}
}

// TestBiffBuiltinKindsAgreeWithGolden 两张内置表与那条日期判决 golden 必须互相咬得住。
//
// 为什么要在库里再量一遍：族表（biffBuiltinFormatKind）是 family() 真正读的那一份，
// 码表（biffBuiltinFormatCode）却只有仓库外那只脚本逐号对账——抄错一枚码（14 号写成 "0.00"）时
// go test 全绿、页面上那一格照旧按日期记账，账面里没有任何东西变红。
// 这一条把两份**同为生成物**的表连起来：日期那一族的码必须被同一条启发式判真，常规那一族判假，
// 且每一条码都在 golden 里有自己那一行（码表被改动过而 golden 没重生成，这里也会先红）。
func TestBiffBuiltinKindsAgreeWithGolden(t *testing.T) {
	verdict := make(map[string]bool, len(biffDateGolden))
	for _, c := range biffDateGolden {
		verdict[c.code] = c.date
	}
	for key, code := range biffBuiltinFormatCode {
		kind, ok := biffBuiltinFormatKind[key]
		if !ok {
			t.Errorf("%d 号在码表里有 %q，族表却没登记这个号：两张表出自同一次生成，不该一张有一张无", key, code)
			continue
		}
		want, seen := verdict[code]
		if !seen {
			t.Errorf("%d 号那条码 %q 不在 golden 里：码表与 golden 不是同一批生成物（重跑 numfmt_diff.py）", key, code)
			continue
		}
		switch kind {
		case biffFmtDate:
			if !want {
				t.Errorf("%d 号族表说是日期，码 %q 却被那条启发式判成非日期：两张表有一张抄错了", key, code)
			}
		case biffFmtGeneral:
			if want {
				t.Errorf("%d 号族表说是常规，码 %q 却被判成日期", key, code)
			}
		}
	}
}

// TestBiffFamilyGeneralAndTextCodes 「文件明写常规」与「文本 @ 那一族」两支点在哪。
//
// ① 文件为内置 14 号写了 "General"：那一条码说了算，判常规而不是日期。
//
//	这一支走的是 isGeneralCode 的大小写不敏感那一句（源: xlrd/formatting.py:441-447 收了三种写法，
//	后两枚是 OOo Calc 与 pyExcelerator 写出来的），只判 "general" 字面相等就会把它折成数式那一族。
//
// ② 内置 49 号（"@"）没被文件覆盖：它按内置表那一支归数式（裁判的 FTX 那一族，本层不另开第四族）。
//
//	少了这一支的症状是「文本格式的格」既不进账也不在出口被点名，页面上那格看着像普通数。
func TestBiffFamilyGeneralAndTextCodes(t *testing.T) {
	b, _ := dressBook(t, "numfmt-general-text", []fontSpec{{name: "宋体", heightTw: 200}},
		[]xfSpec{{}}, formatRec(14, "General"), formatRec(164, "general"), formatRec(165, "GENERAL"))
	if got := b.styles.family(14); got != biffFamilyGeneral {
		t.Errorf("文件写着 General 的 14 号判成 %d，期望常规（那是文件明说的「这格没有形状」）", got)
	}
	for key, want := range map[int]string{164: "general", 165: "GENERAL"} {
		if got := b.styles.family(key); got != biffFamilyGeneral {
			t.Errorf("%d 号（文件写着 %s）判成 %d，期望常规：大小写两种都得认", key, want, got)
		}
	}
	if got := b.styles.family(49); got != biffFamilyNumber {
		t.Errorf("内置 49 号（@）判成 %d，期望数式那一族（文本格式的格也得进那两句点名的账）", got)
	}
}

// numfmtXfs 四件衣服：常规、内置日期 14 号、内置百分号 10 号、自定义 164 号（一条 0.00%）。
// 号就是 XF 在表里的下标（源: 规范 2.1.753 XF），所以第 0 件必须是常规那件——Excel 的缺省衣服。
var numfmtXfs = []xfSpec{{}, {fmtKey: 14}, {fmtKey: 10}, {fmtKey: 164}}

// numfmtStream 那份「四格各穿一件衣服」的工作簿流：值全是同一个 1234.5，只有衣服不同。
//
// 抽成流而不是只留合成件，是因为同一份字节有两个读者：读层判据（synth 开回 biffBook）
// 与真接线的产品路径（落盘成 .xls 再走 Render）。两边共用一份夹具才不会「测的是一条路、跑的是另一条」。
func numfmtStream() []byte {
	global := cat(rec(opBOF, bofBody(bofTypeWorkbook)), codepageRec(1252),
		fontRec(fontSpec{name: "Arial", heightTw: 200}), formatRec(164, "0.00%"))
	for _, sp := range numfmtXfs {
		global = cat(global, xfRec(sp))
	}
	var records [][]byte
	for col, xf := range []int{0, 1, 2, 3} {
		records = append(records, rNumber(0, col, xf, 1234.5))
	}
	return bookStream(global, sheetSpec{name: "数字表", visible: true, body: sheetStream(records...)})
}

// numfmtBook 把那份夹具开成簿子，连同一把按它自己的衣服表配出来的折字器。
func numfmtBook(t *testing.T, name string) (*biffBook, *biffStyler) {
	t.Helper()
	b := synth(t, name, numfmtStream())
	return b, newBiffStyler(b.styles)
}

// TestBiffFamilyPrecedence 格式族判定的三支次序（文件里的 FORMAT > 内置表 > 两处都没有）。
func TestBiffFamilyPrecedence(t *testing.T) {
	b, d := numfmtBook(t, "numfmt-family")
	st := b.styles
	// ① 文件写过码：只看那串码。164 号那条是 0.00% → 数式而不是日期。
	if got := st.family(164); got != biffFamilyNumber {
		t.Errorf("164 号（文件写着 0.00%%）判成 %d，期望数式那一族", got)
	}
	// ② 没被文件覆盖的内置号：走内置表那一支，14 号是日期。
	if got := st.family(14); got != biffFamilyDate {
		t.Errorf("没被覆盖的 14 号判成 %d，期望日期那一族（内置表那一支）", got)
	}
	// ③ 两处都没有：按常规（裁判在 handle_xf 里把没码的号抹成 0，同一个形状）。
	if got := st.family(999); got != biffFamilyGeneral {
		t.Errorf("没写过码的 999 号判成 %d，期望常规", got)
	}
	// 衣服号越界：按常规，与 get 对越界号回缺省那件衣服同一个形状（不替文件编一个格式）。
	if got := d.familyOf(len(st.xfs)); got != biffFamilyGeneral {
		t.Errorf("越界衣服号判成 %d，期望常规", got)
	}
}

// TestBiffFamilyFormatRecordOverridesBuiltin 文件为内置号写了码时，那条码说了算。
//
// 这一条单独开一个测试是因为上面那支夹具里 14 号没被覆盖过：
// 「FORMAT 记录优先」是这一层最容易改错的一支（把它当兜底，页面上那一格就从日期变成数）。
func TestBiffFamilyFormatRecordOverridesBuiltin(t *testing.T) {
	global := cat(rec(opBOF, bofBody(bofTypeWorkbook)), codepageRec(1252),
		fontRec(fontSpec{name: "Arial", heightTw: 200}),
		formatRec(14, "0.00"), // 替内置日期那一枚写一条数的码
		xfRec(xfSpec{fmtKey: 14}))
	b := synth(t, "numfmt-override", bookStream(global,
		sheetSpec{name: "覆盖表", visible: true, body: sheetStream(rNumber(0, 0, 0, 1))}))
	if got := b.styles.family(14); got != biffFamilyNumber {
		t.Errorf("文件写着 0.00 的 14 号判成 %d，期望数式：文件里那一条才是这张表用的那一条", got)
	}
	if got := biffBuiltinFormatKind[14]; got != biffFmtDate {
		t.Errorf("内置表自己那一条被改动了：%d（要日期那一族）——覆盖只发生在这一本簿子上", got)
	}
}

// TestBiffNumberTextRoundTrip 折出来的那串字必须能原样读回那个双精度。
//
// 'f' 形 + 最短可还原位数：这一条是档 B 的立身之本——页面上的数与文件里的数是同一个数。
// 换成任何定长小数（比如一律两位）都会在 1/3 那一类值上写下文件里没有的精度。
func TestBiffNumberTextRoundTrip(t *testing.T) {
	for _, v := range []float64{0, 1, -3, 1234.5, 0.1, 12345678901234567, -0.0000001, 1e15} {
		got := numberText(v)
		back, err := strconv.ParseFloat(got, 64)
		if err != nil {
			t.Errorf("%v 折成 %q 读不回去：%v", v, got, err)
			continue
		}
		if back != v {
			t.Errorf("%v 折成 %q 读回来是 %v：页面上的数与文件里的不是同一个", v, got, back)
		}
		if strings.ContainsAny(got, "eE") {
			t.Errorf("%v 折成 %q：'f' 形不该出指数（那是宽度说了算的事，归浏览器）", v, got)
		}
	}
}

// TestBiffNumberTextNonFinite 非有限值落成 Excel 自己的那一枚 #NUM!，不是 Go 的 "+Inf"。
func TestBiffNumberTextNonFinite(t *testing.T) {
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if got := numberText(v); got != "#NUM!" {
			t.Errorf("%v 折成 %q，期望 #NUM!（畸形文件才会有的取值，页面上不许出现 Go 的字面）", v, got)
		}
	}
}

// TestBiffBoolText 布尔格那两枚字是全大写，与 .xlsx 那一路同一个形状。
func TestBiffBoolText(t *testing.T) {
	if boolText(true) != "TRUE" || boolText(false) != "FALSE" {
		t.Errorf("布尔写成 %s / %s：Excel 显示的是这两个全大写", boolText(true), boolText(false))
	}
}

// TestBiffRawNumberLedgerCountedByCell 两笔账按**格**记，且页面上留的是那个数本身。
//
// 四格同一个 1234.5，只有衣服不同：0 号常规不算损失，14 号日期与 10 号/164 号数式各记一笔。
// 记成一件衣服一笔的症状是「1000 格穿同一件衣服」在页面上说成一处损失。
func TestBiffRawNumberLedgerCountedByCell(t *testing.T) {
	b, d := numfmtBook(t, "numfmt-ledger")
	ms, err := b.biffModels(d, DefaultMaxRows, DefaultMaxCols)
	if err != nil {
		t.Fatal(err)
	}
	m := ms[0].m
	if len(m.rows) != 1 || len(m.rows[0].cells) != len(numfmtXfs) {
		t.Fatalf("夹具只有 %d 行、第一行 %d 格，期望 1 行 %d 格：上面的计数没有意义",
			len(m.rows), len(m.rows[0].cells), len(numfmtXfs))
	}
	for col := range m.rows[0].cells {
		if got := m.rows[0].cells[col].text; got != "1234.5" {
			t.Errorf("第 %d 列折成 %q，期望那一串十进制原样（档 B 不猜形状）", col+1, got)
		}
	}
	if d.rawNumber != 2 {
		t.Errorf("数式那一族记了 %d 笔，期望 2 笔（内置 10 号 + 自定义 164 号）", d.rawNumber)
	}
	if d.rawDate != 1 {
		t.Errorf("日期那一族记了 %d 笔，期望 1 笔（内置 14 号）", d.rawDate)
	}
	// 常规那一格既不进数式也不进日期：两笔账加起来必须正好是「带格式的那三格」。
	if d.rawNumber+d.rawDate != 3 {
		t.Errorf("两笔账共 %d，期望 3（四格里只有一格是常规）", d.rawNumber+d.rawDate)
	}
}

// TestXlsxNeverCountsRawNumbers .xlsx 那一路两笔恒为 0——它们说的是有损失的那一路。
//
// 这一条同时把两边**不一致**的那件事量出来：同一枚日期格在 .xlsx 里画的是折出来的日期串，
// 在 .xls 里画的是序列号。差别是真的存在的，所以账本必须只在一边动；
// 哪天 .xlsx 那一路也改走这里折字，这一条会先红，那正是该重看那两句警告的时候。
func TestXlsxNeverCountsRawNumbers(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", 45000.0) // 一个日期序列号
		dress(t, f, "Sheet1", "A1", "A1", styleOf(t, f, &excelize.Style{NumFmt: 14}))
		set(t, f, "Sheet1", "A2", 1234.5)
		dress(t, f, "Sheet1", "A2", "A2", styleOf(t, f, &excelize.Style{NumFmt: 4}))
	})
	got := render(t, path, Options{})
	// 判据：响应里的这两句不许出现（它们只在 .xls 那一路才会被记出来）。
	for _, s := range got.Warnings {
		if strings.Contains(s, "序列号") || strings.Contains(s, "那个数本身") {
			t.Errorf(".xlsx 的警告里出现了只有 .xls 那一路才该说的一句：%q", s)
		}
	}
	// 正面读数：两格画的都是 excelize 按格式码折出来的那串字，不是文件里那两个数。
	// 这两个数是量出来的（本机 excelize v2.11.0 的取数路径，RawCellValue 缺省为 false）：
	// 内置 14 号折成 03-15-23，内置 4 号（#,##0.00）把 1234.5 折成千分位两位小数。
	// 对照的另一本判据是 render_xls_test.go 的 TestRenderXlsWarnsRawFormats：
	// 同一个 1234.5 穿同一族衣服，在 .xls 那一路画的是 "1234.5"——两本合起来才是那条分岔的账面。
	cells := tdCells(got.HTML)
	if cells["A1"] != "03-15-23" {
		t.Errorf(".xlsx 的日期格画成 %q，期望 03-15-23（那一路由 excelize 折出日期串；变了就是取数那步换了形状）", cells["A1"])
	}
	if cells["A2"] != "1,234.50" {
		t.Errorf(".xlsx 的千分位格画成 %q，期望 1,234.50（.xls 那一路同一枚数画的是 1234.5，两边本就不一致）", cells["A2"])
	}
}
