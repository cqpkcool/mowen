package sheetproc

// 增减小数位这一族的判据。
//
// 三个问题各有一条贯穿的尺子：
//   ① **判决是不是裁判的**：格式码那道算法不许本仓自己复述一遍，所以基准文件
//     `testdata/decimals_golden.tsv` 是把 roe-desktop 的 adjust_decimals 与 step_decimals 那三条判决
//     **逐字节切出来编译成 Rust 程序跑出来的**（生成器 `scratch/nforacle/gen_oracle.py`）。
//     测试逐行比它，并且钉住覆盖面（内置表里每一枚码都必须在基准里出现过）——
//     基准被人手抄短、或加了内置号却没重生成，都在这里红，而不是静默少测。
//   ② **码串从哪来**：两种 Excel 文件的自定义码住在不同地方（.xlsx 在 Style.CustomNumFmt，
//     .xls 在 FORMAT 记录表），而内置那张表共用。numfmtCodeOf 只有一份，两个解衣人各传一次自己的那份，
//     所以 .xls 与 .xlsx 在同一枚格式上必然给出同一条码——两形各写一遍的那天，就是页面在同一枚格式上
//     给出两种小数位的那天。
//     文件的码**优先于**内置号（真机 Excel 会替内置 5 号写人民币、替 22 号写本地化串），这一条钉在第②组。
//   ③ **挂不挂在格子上**：渲染出口只挂「换得出一个样子」的那一两枚；同一条码（`0%` 减一位还是 `0%`）
//     与整条该拒的码（日期、多段、@ 文本）都不挂——挂上去就是一枚按下去什么都不改的钮。

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

// TestStepDecimalsMatchesOracle 逐行比对裁判跑出来的那份基准。
//
// 唯一一处刻意不同判在 (dir=-1, code="General") 那一行，测试里当场把裁判给的值取出来核对，
// 而不是放过：那一份的入参是 Option（文件有没有写过 num_format），而本仓的解法把「没写过」与
// 「写了 General」压成同一条串（numfmtCodeOf 的第③支），压成同一条就没有两种行为可言——
// 本仓选「不写」那一支，因为预览页的减一位在 General 格子上本就画不出差别。
func TestStepDecimalsMatchesOracle(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "decimals_golden.tsv"))
	if err != nil {
		t.Fatalf("读不到差分基准（生成：python scratch/nforacle/gen_oracle.py）：%v", err)
	}
	seen := map[string]bool{}
	rows, diverged := 0, 0
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) != 3 {
			t.Fatalf("基准行不是三列：%q", line)
		}
		dir, e := strconv.Atoi(parts[0])
		if e != nil {
			t.Fatalf("基准行的 dir 不是数：%q", parts[0])
		}
		code, verdict := parts[1], parts[2]
		// 裁判用 <none> 表示「文件没写过 num_format」，本仓那一种形状解出来就是 "General"。
		ourCode := code
		if code == "<none>" {
			ourCode = "General"
		}
		seen[ourCode] = true
		rows++

		got, ok := stepDecimals(ourCode, dir)
		if code == "General" && dir == -1 {
			// 那一条就是上面说的刻意不同判：裁判写 "0"，本仓不写。裁判的值一旦不再是 "0"，
			// 说明那份改了行为，这一处豁免就该跟着重谈——所以这里断它，而不是跳过这一行。
			if verdict != "0" {
				t.Errorf("裁判在 (General,-1) 上给的是 %q，本仓那处豁免的前提已经不成立，请重读 step_decimals", verdict)
			}
			if ok {
				t.Errorf("(General,-1) 本仓刻意不写，却给出了 %q", got)
			}
			diverged++
			continue
		}
		if verdict == "None" {
			if ok {
				t.Errorf("裁判拒了 (%d,%q)，本仓却给出 %q", dir, code, got)
			}
			continue
		}
		if !ok {
			t.Errorf("裁判给出 %q (%d,%q)，本仓却拒了", verdict, dir, code)
			continue
		}
		if got != verdict {
			t.Errorf("(%d,%q) 本仓 %q ≠ 裁判 %q", dir, code, got, verdict)
		}
	}
	if rows < 80 || diverged != 1 {
		t.Fatalf("基准的行数或豁免数不对：rows=%d（要 ≥80）diverged=%d（必须恰好 1）——基准被抄短或重生成时漏了用例", rows, diverged)
	}
	// 覆盖面：内置号表里每一枚码都必须在基准里被问过至少一次。少了这一条，
	// 往 biffBuiltinFormatCode 加一枚号而没重生成基准，全族照旧绿而那一枚从没被量过。
	for key, code := range biffBuiltinFormatCode {
		if !seen[code] {
			t.Errorf("内置号 %d 的码串 %q 在差分基准里一次都没出现，请重生成基准", key, code)
		}
	}
}

// TestNumfmtCodeOfOrder 文件的码优先于内置号，两处都没有才是常规（口径②）。
//
// 次序错了的形状是「页面上把人民币那格按千分位减小数位」——真机替内置 5 号写的是 ¥ 那一串，
// 拿内置表的 "$#,##0.00" 去解就会改出一张文件里从没写过的美元格式。
func TestNumfmtCodeOfOrder(t *testing.T) {
	if got := numfmtCodeOf(5, "¥#,##0.00"); got != "¥#,##0.00" {
		t.Errorf("文件的码没压过内置号：%q", got)
	}
	if got := numfmtCodeOf(4, ""); got != "#,##0.00" {
		t.Errorf("内置 4 号应解出 #,##0.00，实为 %q", got)
	}
	if got := numfmtCodeOf(0, ""); got != "General" {
		t.Errorf("0 号是常规，实为 %q", got)
	}
	// 164 往上而文件没给码（越界/坏表）：按常规说，不替它编一条。
	if got := numfmtCodeOf(999, ""); got != "General" {
		t.Errorf("没登记的号应回常规，实为 %q", got)
	}
}

// TestBiffAndXlsxResolveSameCode 同一枚格式在两形里解出同一条码（口径②的共用那一份）。
//
// .xls 这一路用真夹具（FORMAT 记录 + 带 fmtKey 的 XF），因为 numfmtCodeOf 传进去的那一份
// 就是它自己的表——不走这一趟，把 biff_style.go 那一行改坏（少传码串、传错号）没人问。
func TestBiffAndXlsxResolveSameCode(t *testing.T) {
	_, d := dressBook(t, "numfmt-code", []fontSpec{{name: "宋体", heightTw: 200}},
		[]xfSpec{{fmtKey: 164}}, formatRec(164, "#,##0.00"))
	if got := d.get(0).numfmtCode; got != "#,##0.00" {
		t.Errorf(".xls 那一路解出 %q，期望文件的码", got)
	}
	_, d2 := dressBook(t, "numfmt-builtin", []fontSpec{{name: "宋体", heightTw: 200}}, []xfSpec{{fmtKey: 4}})
	if got := d2.get(0).numfmtCode; got != "#,##0.00" {
		t.Errorf(".xls 内置 4 号解出 %q，期望共用那张表给的那串", got)
	}
	if got := d2.get(0).numfmtIsNumeric; !got {
		t.Error("内置 4 号该算数的格式，读数说不是")
	}
}

// TestRenderCarriesDecimalSteppers 渲染出口只把两枚成品码挂在「看得出是个数」的格子上。
//
// 这里量的是页面上那两枚钮的全部真假来源：格子身上有这一串 attribute，那一枚钮才画得出、
// 按下去发的就是这一串。所以七枚格子各钉一件事——有加、有加也有减、两枚各一档、整条该拒的没有、
// 多段码没有、文字格没有、减出来一模一样的不挂、加到上界的那一枚不挂（A8 只剩减）。
func TestRenderCarriesDecimalSteppers(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", 1234) // 常规格的整数：加一位有码，减一位等于没改
		id4 := styleOf(t, f, &excelize.Style{NumFmt: 4})
		set(t, f, "Sheet1", "A2", 1234.5)
		dress(t, f, "Sheet1", "A2", "A2", id4) // #,##0.00：两枚都有
		id10 := styleOf(t, f, &excelize.Style{NumFmt: 10})
		set(t, f, "Sheet1", "A3", 0.25)
		dress(t, f, "Sheet1", "A3", "A3", id10) // 0.00%：百分号留在后缀
		id14 := styleOf(t, f, &excelize.Style{NumFmt: 14})
		set(t, f, "Sheet1", "A4", 45000)
		dress(t, f, "Sheet1", "A4", "A4", id14) // 日期：整条该拒
		id164 := styleOf(t, f, &excelize.Style{CustomNumFmt: strPtr("0.00;-0.00")})
		set(t, f, "Sheet1", "A5", -3)
		dress(t, f, "Sheet1", "A5", "A5", id164) // 多段码：整条该拒
		set(t, f, "Sheet1", "A6", "一串字")         // 文字格：没有
		set(t, f, "Sheet1", "A7", 0)
		id165 := styleOf(t, f, &excelize.Style{CustomNumFmt: strPtr("0%")})
		dress(t, f, "Sheet1", "A7", "A7", id165) // 0%：加一位有码，减一位还是 0%
		id166 := styleOf(t, f, &excelize.Style{CustomNumFmt: strPtr("0.0000000000")})
		set(t, f, "Sheet1", "A8", 1)
		dress(t, f, "Sheet1", "A8", "A8", id166) // 小数位已到上界：再加还是这一串 ⇒ 加那枚不挂，减那枚还在
	})
	h := render(t, path, Options{})

	type want struct {
		ref  string
		plus string
		mins string
	}
	for _, c := range []want{
		{"A1", "0.0", ""},
		{"A2", "#,##0.000", "#,##0.0"},
		{"A3", "0.000%", "0.0%"},
		{"A4", "", ""},
		{"A5", "", ""},
		{"A6", "", ""},
		{"A7", "0.0%", ""},
		{"A8", "", "0.000000000"},
	} {
		cell := tdAttr(t, h.HTML, c.ref)
		if c.plus == "" {
			if strings.Contains(cell, "data-nf-plus") {
				t.Errorf("%s 不该有增加小数位那枚：%s", c.ref, cell)
			}
		} else if !strings.Contains(cell, `data-nf-plus="`+c.plus+`"`) {
			t.Errorf("%s 缺 data-nf-plus=%q：%s", c.ref, c.plus, cell)
		}
		if c.mins == "" {
			if strings.Contains(cell, "data-nf-minus") {
				t.Errorf("%s 不该有减少小数位那枚：%s", c.ref, cell)
			}
		} else if !strings.Contains(cell, `data-nf-minus="`+c.mins+`"`) {
			t.Errorf("%s 缺 data-nf-minus=%q：%s", c.ref, c.mins, cell)
		}
	}
}

// tdAttrVal 从那一段开标签里取一枚属性的值；读不到就回空串（调用方把空串当「这一枚没挂」）。
func tdAttrVal(attrs, name string) string {
	m := regexp.MustCompile(regexp.QuoteMeta(name) + `="([^"]*)"`).FindStringSubmatch(attrs)
	if m == nil {
		return ""
	}
	return m[1]
}

// tdText 取那一格的显示文本。tdAttr 只给开标签，而这一格要问的是「按下去之后纸面上那一串变了没有」。
func tdText(t *testing.T, html, ref string) string {
	t.Helper()
	m := regexp.MustCompile(`data-ref="` + regexp.QuoteMeta(ref) + `"[^>]*>([^<]*)</td>`).FindStringSubmatch(html)
	if m == nil {
		t.Fatalf("产物里没有 %s 这一格的文本", ref)
	}
	return m[1]
}

// TestDecimalStepperClosesTheLoop 发射的那一串必须吃得进同一条写通道：
// 从 <td> 上读 data-nf-plus → 原样当 num_fmt 写回 → 重渲染，纸面多一位而数值仍是同一个数，
// 并且这一格这才挂出 data-nf-minus（减位是照新落盘的那一串现算的，不是刚才那一串的残留）。
//
// 为什么单列这一格：前面几条各自钉住一侧——发射钉「挂的是裁判算得出的那一串」，
// 写侧的 TestNumFmtWriteAndClear 钉「发一条码进得来」。中间那根线（**挂上去的那一枚装饰其实进不来这条通道**，
// 或者进来了而渲染照旧）两边都查不到，而页面上按下去什么也不变正是这一族最禁的那种钮。
// e2e 的 X3~X5 在真浏览器里跑同一条闭环，但那一本慢且要靠真 HTTP；坏法在这一格就能现形。
func TestDecimalStepperClosesTheLoop(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", 1234)
	})
	before := render(t, path, Options{})
	cell := tdAttr(t, before.HTML, "A1")
	plus := tdAttrVal(cell, "data-nf-plus")
	if plus == "" {
		t.Fatalf("常规整数格没挂出加位那枚：%s", cell)
	}
	if tdAttrVal(cell, "data-nf-minus") != "" {
		t.Fatalf("常规整数格不该挂减位那枚（减一位等于没改）：%s", cell)
	}
	oldText := tdText(t, before.HTML, "A1")

	code := plus
	rep, err := ApplyCellStyles(path, []CellStyleEdit{{Anchor: "A1", Style: CellStyle{NumFmt: &code}}})
	if err != nil {
		t.Fatalf("把发射的那一串 %q 当 num_fmt 写回去失败：%v——挂上去的那一枚其实是装饰，"+
			"页面上按下去必然没反应", plus, err)
	}
	if len(rep.Applied) == 0 {
		t.Errorf("写回那一句回「一格都没改」：%+v——发射的码与这条通道认的码不是同一套币种", rep)
	}
	for _, w := range rep.Warnings {
		t.Errorf("写发射的那一串时带了警告：%v（页面上那句说明没提它，按下去就是一条看不见的副作用）", w)
	}

	after := render(t, path, Options{})
	newText := tdText(t, after.HTML, "A1")
	if newText == oldText {
		t.Errorf("写完那串 %q 之后纸面那格仍是 %s：那一位小数画不出来，钮按下去就是空转", plus, newText)
	}
	if !strings.Contains(newText, ".") {
		t.Errorf("加了一位小数而纸面上没有小数点：%q（发射的码 %q）", newText, plus)
	}
	if v, e := strconv.ParseFloat(newText, 64); e != nil || v != 1234 {
		t.Errorf("那一位小数把值改了：%q → %v（%v），格式那一族只该换形状", newText, v, e)
	}
	if tdAttrVal(tdAttr(t, after.HTML, "A1"), "data-nf-minus") == "" {
		t.Errorf("加位之后那一格仍没挂出减位那枚：两枚钮的读数不跟着文件走，页面就停在刚才那一串上")
	}
}
