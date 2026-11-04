package handler

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/sheetproc"
	"github.com/xuri/excelize/v2"
)

// xlsx 单元格**样式**写侧接到 files/doc-format 之后这一族的判据。
//
// 与紧邻的改字那一族（doc_preview_patch_test.go）的分工是照那两通道的落盘方式分的：
// 改字是字节级 splice，所以它的判据打在「**其余字节**一字不动」上；
// 样式住在 xl/styles.xml 而那一格只记一个样式号，splice 无从下手，这一族只能整包重存，
// 于是判据换成「**其余样式**一处不动」+「撤得回」——重存掉的包里最容易被顺手抹掉的正是这两样。
//
// 与 sheetproc 包内那一族（styleedit_test.go）的分工：那一边验引擎本身（读—改—存的并档、
// 色号归一、哨兵错），这一边验**这条 HTTP 链**——记法能不能从请求体的 JSON 走到盘上的样式号、
// 每一枚字段「在场／缺席」在链上是否仍分得开、以及被拒时报的是 400 还是 500。
// 引擎绿而这条链红，症状是页面上按下去没反应。
//
// 夹具沿用本层规矩：xlsx 由 xlsxIn 现造（excelize 真写一份包），不手抄 SpreadsheetML。

// styleApplied 响应里 applied 的清单（元素是 `表名!坐标`）。
// 空的时候响应里是 null 而不是 []，与改字那一路同形，所以这里把 null 当空清单。
func styleApplied(t *testing.T, data jsonx.Object) []string {
	t.Helper()
	arr, ok := data["applied"].([]any)
	if !ok {
		if data["applied"] == nil {
			return nil
		}
		t.Fatalf("applied 不是数组：%#v", data["applied"])
	}
	out := make([]string, 0, len(arr))
	for _, v := range arr {
		out = append(out, toStringOf(v))
	}
	return out
}

// styleOfCell 读回那一格此刻在盘上的样式（判「真的改了盘」用这一把尺，而不是响应的 200）。
func styleOfCell(t *testing.T, path, sheet, ref string) *excelize.Style {
	t.Helper()
	f, err := excelize.OpenFile(path)
	if err != nil {
		t.Fatalf("复读失败：%v", err)
	}
	defer f.Close()
	id, err := f.GetCellStyle(sheet, ref)
	if err != nil {
		t.Fatalf("读不到 %s!%s 的样式号：%v", sheet, ref, err)
	}
	st, err := f.GetStyle(id)
	if err != nil {
		t.Fatalf("读不到样式号 %d：%v", id, err)
	}
	return st
}

// layoutCellCSS 从版式 HTML 里取那一格自己的 style 串（**渲染侧**的读数）。
//
// 为什么既读 excelize 的样式对象又读这一串：前者只证明字段进了 XML，后者才证明
// 「用户在预览里看得见这一改动」。两串判据少一条，就有一条真值链没人看着。
// 切法是从 data-ref 之后取到该枚开标签的 >，于是要到的正好是那格的 style，不会误吃表头。
func layoutCellCSS(t *testing.T, h *WorkerHandler, name, ref string) string {
	t.Helper()
	st, code, msg, data := docLayoutGET(t, h, "?path="+name)
	mustOK(t, st, code, msg, data)
	html := data.Str("html")
	i := strings.Index(html, `data-ref="`+ref+`"`)
	if i < 0 {
		t.Fatalf("版式 HTML 里找不到 %s 那一格：%s", ref, html)
	}
	rest := html[i:]
	end := strings.Index(rest, ">")
	if end < 0 {
		t.Fatalf("%s 那一格的开标签没有收尾：%s", ref, rest)
	}
	return rest[:end]
}

// mustAbsent CSS 串里不许出现的那条声明（出现＝把没点名的属性顺手写了，或把取消读成了没给）。
func mustAbsent(t *testing.T, css, needle string) {
	t.Helper()
	if strings.Contains(css, needle) {
		t.Errorf("那格里不该有 %s，实际这一格是：%s", needle, css)
	}
}

// TestCellStyleRoundTrip 八枚旋钮一次点齐，真的落到盘上且渲染侧看得见。
//
// 判据双写（样式对象 + 渲染 CSS）是这一族的核心一格：这条端点唯一要保证的事是
// 「预览页那排钮按下去，文件与画面都变」。响应里 applied 非空只证明请求被接受，不证明盘变了。
func TestCellStyleRoundTrip(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := xlsxIn(t, work, "s1.xlsx", func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", "标题格"); err != nil {
			t.Fatal(err)
		}
	})
	body := `{"path":"s1.xlsx","cell":[{"anchor":"A1","style":{` +
		`"bold":true,"italic":true,"underline":"single","family":"宋体","size_pt":14,` +
		`"color":"0000FF","fill":"#FFFF00","h_align":"center","v_align":"top","wrap":true}}]}`
	data := patchPOST(t, h, body)
	if got := styleApplied(t, data); len(got) != 1 || got[0] != "Sheet1!A1" {
		t.Fatalf("applied 应为 [Sheet1!A1]（表名由引擎补上），实际 %#v", got)
	}
	for _, k := range []string{"path", "canUndo", "canRedo", "applied", "skipped", "warnings", "notes", "mtime"} {
		if !data.Has(k) {
			t.Errorf("响应信封缺键 %s（必须与改字那一路同形，前端那份回执只按键名渲染）：%#v", k, data)
		}
	}

	st := styleOfCell(t, path, "Sheet1", "A1")
	if st.Font == nil {
		t.Fatalf("样式里没有 Font：%+v", st)
	}
	if !st.Font.Bold || !st.Font.Italic {
		t.Errorf("粗体／斜体没落盘：%+v", st.Font)
	}
	if st.Font.Underline != "single" {
		t.Errorf("下划线没落盘，实为 %q", st.Font.Underline)
	}
	if st.Font.Family != "宋体" {
		t.Errorf("字体名没落盘，实为 %q", st.Font.Family)
	}
	if st.Font.Size != 14 {
		t.Errorf("字号没落盘，实为 %v", st.Font.Size)
	}
	if !strings.EqualFold(st.Font.Color, "0000ff") {
		t.Errorf("字色没落盘，实为 %q", st.Font.Color)
	}
	if st.Fill.Pattern != 1 || len(st.Fill.Color) != 1 || !strings.EqualFold(st.Fill.Color[0], "ffff00") {
		t.Errorf("底色没落盘：%+v", st.Fill)
	}
	if st.Alignment == nil || st.Alignment.Horizontal != "center" || st.Alignment.Vertical != "top" {
		t.Fatalf("对齐没落盘：%+v", st.Alignment)
	}
	if !st.Alignment.WrapText {
		t.Errorf("自动换行没落盘：%+v", st.Alignment)
	}

	css := layoutCellCSS(t, h, "s1.xlsx", "A1")
	for _, want := range []string{
		"font-weight:bold", "font-style:italic", "text-decoration:underline",
		"font-size:14pt", "color:#0000ff", "background:#ffff00",
		"text-align:center", "vertical-align:top", "white-space:pre-wrap",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("渲染那格缺 %s，实际：%s", want, css)
		}
	}
}

// TestCellStyleEachBorderKeyHitsItsOwnSide 四条边那四枚键各只改自己那一条，且落的线型与引擎同一档。
//
// 这一条钉的是**配对**，不是线型表：围栏 ⑱ 比的是「15h 发的那份键名与 handler 那张表逐字对上」，
// 引擎那张表与 borderCSS 的错位由 sheetproc 的 TestEveryBorderStyleRendersItsRow 量——
// 两本都绿而这一条没有，症状是「页面上点『上框』、纸上画的是下边」：
// handler 把 border_top 并进 s.BorderBottom 时，键名清单一个字都没变，两条围栏都照旧绿。
// 每档线的序号现问 sheetproc.BorderStyleIDs（不在这里抄一遍数字：抄的那天量的是两处抄得一样）。
func TestCellStyleEachBorderKeyHitsItsOwnSide(t *testing.T) {
	cases := []struct {
		key  string
		side string
	}{
		{"border_top", "top"}, {"border_bottom", "bottom"},
		{"border_left", "left"}, {"border_right", "right"},
	}
	// 正对照（现问 handler，不抄清单）：那张表里每一枚 border_* 都得在这里有一条用例，
	// 少了就是「后端认得而这一条链上没人走过」——那正是这一窗里说不出口的那种暗参数。
	declared := map[string]bool{}
	for _, n := range CellStyleFieldNames() {
		if strings.HasPrefix(n, "border_") {
			declared[n] = false
		}
	}
	for _, c := range cases {
		if _, ok := declared[c.key]; !ok {
			t.Fatalf("用例里的 %s 不在 handler 那份 cellStyleFields 里——两张表分叉了", c.key)
		}
		declared[c.key] = true
	}
	for key, hit := range declared {
		if !hit {
			t.Errorf("handler 认得 %s 而这一条链上没有它的用例——新增一枚键要同时在这里落一条", key)
		}
	}
	ids := sheetproc.BorderStyleIDs()
	if len(ids) < 5 {
		t.Fatalf("正对照失败：sheetproc 报出 %d 档线型（十三档那张表读空了？）", len(ids))
	}
	for _, c := range cases {
		t.Run(c.key, func(t *testing.T) {
			h, work := newSnapTestHandler(t)
			path := xlsxIn(t, work, "b.xlsx", func(f *excelize.File) {
				if err := f.SetCellValue("Sheet1", "A1", 1); err != nil {
					t.Fatal(err)
				}
			})
			patchPOST(t, h, `{"path":"b.xlsx","cell":[{"anchor":"A1","style":{"`+c.key+`":"medium"}}]}`)
			st := styleOfCell(t, path, "Sheet1", "A1")
			if len(st.Border) != 1 {
				t.Fatalf("只点名 %s 却落下 %d 条边框记录：%+v", c.key, len(st.Border), st.Border)
			}
			got := st.Border[0]
			if got.Type != c.side {
				t.Errorf("%s 写到了 %s 边（配对错了：这一枚键改的是别人的那条边）", c.key, got.Type)
			}
			if got.Style != ids["medium"] {
				t.Errorf("%s 落的线型是 %d，引擎说 medium 是 %d", c.key, got.Style, ids["medium"])
			}
			if !strings.EqualFold(got.Color, "000000") {
				t.Errorf("%s 的笔色是 %q（这一路只给黑，页面那句说明也这么写）", c.key, got.Color)
			}
			css := layoutCellCSS(t, h, "b.xlsx", "A1")
			if !strings.Contains(css, "border-"+c.side+":") {
				t.Errorf("渲染那格没有 %s 边那一句：%s", c.side, css)
			}
			for _, other := range []string{"top", "bottom", "left", "right"} {
				if other != c.side {
					mustAbsent(t, css, "border-"+other+":")
				}
			}
		})
	}
}

// TestCellStyleKeepsEveryOtherBit 只点一枚斜体，不许把那格其余的衣服一起换掉。
//
// 这一条钉的是 cellStyleFrom 那一处「键在场才给指针」：把缺席读成零值的话，
// 症状是「加个斜体，边框、底色、数字格式全没了」——一次改动换掉一整件衣服，
// 而响应回 200、applied 里写着这一格，从回执上看不出任何异常。
func TestCellStyleKeepsEveryOtherBit(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := xlsxIn(t, work, "s2.xlsx", func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", 128); err != nil {
			t.Fatal(err)
		}
		id, err := f.NewStyle(&excelize.Style{
			Font: &excelize.Font{Bold: true, Color: "0000FF", Family: "Calibri", Size: 11},
			Fill: excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"FFFF00"}},
			Border: []excelize.Border{
				{Type: "left", Style: 1, Color: "808080"},
				{Type: "right", Style: 1, Color: "808080"},
				{Type: "top", Style: 1, Color: "808080"},
				{Type: "bottom", Style: 1, Color: "808080"},
			},
			Alignment: &excelize.Alignment{Horizontal: "right"},
			NumFmt:    3,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellStyle("Sheet1", "A1", "A1", id); err != nil {
			t.Fatal(err)
		}
	})
	before := styleOfCell(t, path, "Sheet1", "A1")
	if !before.Font.Bold || before.NumFmt != 3 || len(before.Border) != 4 {
		t.Fatalf("夹具没把那一格穿好（bold=%v numFmt=%v 边框数=%d），后面的判据就无从成立",
			before.Font.Bold, before.NumFmt, len(before.Border))
	}

	patchPOST(t, h, `{"path":"s2.xlsx","cell":[{"anchor":"A1","style":{"italic":true}}]}`)

	after := styleOfCell(t, path, "Sheet1", "A1")
	if !after.Font.Italic {
		t.Error("点名的那枚没生效：斜体没落盘")
	}
	if !after.Font.Bold {
		t.Error("没点名的粗体被抹掉了：读—改—存退化成了整套盖新样式")
	}
	if after.NumFmt != before.NumFmt {
		t.Errorf("没点名的数字格式被改了：%v → %v", before.NumFmt, after.NumFmt)
	}
	if len(after.Border) != 4 {
		t.Errorf("没点名的边框被抹掉了，剩 %d 条：%+v", len(after.Border), after.Border)
	}
	if !strings.EqualFold(after.Font.Color, "0000ff") {
		t.Errorf("没点名的字色被改了：%q", after.Font.Color)
	}
	if after.Fill.Pattern != 1 || len(after.Fill.Color) != 1 || !strings.EqualFold(after.Fill.Color[0], "ffff00") {
		t.Errorf("没点名的底色被改了：%+v", after.Fill)
	}
	if after.Alignment == nil || after.Alignment.Horizontal != "right" {
		t.Errorf("没点名的水平对齐被改了：%+v", after.Alignment)
	}
	// 渲染侧同判：底色还在、斜体已加上，用户才看得见「只多了个斜体」这件事。
	css := layoutCellCSS(t, h, "s2.xlsx", "A1")
	if !strings.Contains(css, "background:#ffff00") {
		t.Errorf("渲染那格丢了原有底色：%s", css)
	}
	if !strings.Contains(css, "font-style:italic") {
		t.Errorf("渲染那格没有新加的斜体：%s", css)
	}
}

// TestCellStyleCancelIsExplicit 显式写 bold:false／fill:"" 是真的取消，不是「没给字段」。
//
// 与上一条是一对：判据必须打在「键在不在」上。取值的缺省会同时把两处语义弄反——
// 症状是点「取消加粗」没反应，而漏写 fill 反倒把底色擦了。
// 没点名的字色必须留着：取消一件事不该顺手擦掉旁边那件。
func TestCellStyleCancelIsExplicit(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := xlsxIn(t, work, "s3.xlsx", func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", "取消测试"); err != nil {
			t.Fatal(err)
		}
	})
	patchPOST(t, h, `{"path":"s3.xlsx","cell":[{"anchor":"A1","style":{"bold":true,"fill":"FFFF00","color":"0000FF"}}]}`)
	if st := styleOfCell(t, path, "Sheet1", "A1"); !st.Font.Bold || st.Fill.Pattern != 1 {
		t.Fatalf("夹具这一步没落盘，取消的判据就无从成立：%+v", st)
	}

	patchPOST(t, h, `{"path":"s3.xlsx","cell":[{"anchor":"A1","style":{"bold":false,"fill":""}}]}`)
	after := styleOfCell(t, path, "Sheet1", "A1")
	if after.Font.Bold {
		t.Error("bold:false 应取消加粗，盘上仍是粗体")
	}
	if after.Fill.Pattern == 1 {
		t.Errorf("fill 空串应清除底色，盘上仍是：%+v", after.Fill)
	}
	if !strings.EqualFold(after.Font.Color, "0000ff") {
		t.Errorf("没点名的字色被擦了（取消一件不该换掉另一件）：%q", after.Font.Color)
	}
	css := layoutCellCSS(t, h, "s3.xlsx", "A1")
	mustAbsent(t, css, "font-weight:bold")
	mustAbsent(t, css, "background:#ffff00")
}

// TestCellStyleUndoRestoresBytes 样式那一步整体撤得回（快照是整个文件的字节）。
//
// 这一族落盘的是**重存过的整包**，不是 splice，所以「撤销」不可能靠反向改动拼出来——
// 只能靠改前那一份字节。判据打在字节逐字相同上：这一条只在字节层成立。
func TestCellStyleUndoRestoresBytes(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := xlsxIn(t, work, "s4.xlsx", func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", "改前"); err != nil {
			t.Fatal(err)
		}
	})
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	patchPOST(t, h, `{"path":"s4.xlsx","cell":[{"anchor":"A1","style":{"bold":true}}]}`)
	changed, _ := os.ReadFile(path)
	if bytes.Equal(before, changed) {
		t.Fatal("夹具这一步没落盘，撤销的判据就无从成立")
	}
	data := patchPOST(t, h, `{"path":"s4.xlsx","undo":true}`)
	if u, _ := data["undone"].(bool); !u {
		t.Fatalf("应回 undone=true，实际 %#v", data)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("撤销后字节应逐字回到改前")
	}
	if st := styleOfCell(t, path, "Sheet1", "A1"); st.Font != nil && st.Font.Bold {
		t.Error("撤回了字节却仍是粗体，说明快照与写侧对不上")
	}
}

// TestCellStyleTwoSheetsAnchors 带表名的锚点改那一张，不带表名的落在第一张。
//
// 一张簿里两张表共用 A1 这个坐标，所以缺省落点必须有唯一答案：引擎与本层都取「第一张」，
// 前端递的锚点则总是现读自那格自己的 data-ref 与当前表名。这条把两形同时走一遍，
// 于是「缺省落到了活动表」这种看着更合理的改动会在这一格红。
func TestCellStyleTwoSheetsAnchors(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := xlsxIn(t, work, "s5.xlsx", func(f *excelize.File) {
		if _, err := f.NewSheet("第二张"); err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellValue("Sheet1", "A1", "第一张"); err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellValue("第二张", "B2", "第二张那格"); err != nil {
			t.Fatal(err)
		}
	})
	data := patchPOST(t, h, `{"path":"s5.xlsx","cell":[`+
		`{"anchor":"A1","style":{"size_pt":20}},`+
		`{"anchor":"第二张!B2","style":{"bold":true}}]}`)
	got := strings.Join(styleApplied(t, data), ",")
	if !strings.Contains(got, "Sheet1!A1") || !strings.Contains(got, "第二张!B2") {
		t.Fatalf("applied 应两格都点到并补上表名，实际 %q", got)
	}
	if st := styleOfCell(t, path, "第二张", "B2"); st.Font == nil || !st.Font.Bold {
		t.Error("带表名的那格没改到")
	}
	if st := styleOfCell(t, path, "第二张", "A1"); st.Font != nil && st.Font.Bold {
		t.Error("缺省落点跑到了第二张：没带表名就该落在第一张")
	}
	if st := styleOfCell(t, path, "Sheet1", "A1"); st.Font == nil || st.Font.Size != 20 {
		t.Errorf("不带表名那格应落在第一张的 A1，字号实为 %+v", st.Font)
	}
}

// TestCellStyleRejections 样式那一路的坏记法一律当场 400，且原件逐字节不动。
//
// 每一格都问两件事：报错有没有点名（用户要知道是哪一枚写坏了），
// 以及有没有碰盘（「200 而文件没变」与「改坏一半」都算这条链失败）。
// 最后一格是「cell 给了空数组」：那还没有离开格式闸，报的应是 wordproc 原本那句，
// 不能被这条新通道抢白——旧那族测试钉着那句话。
func TestCellStyleRejections(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := xlsxIn(t, work, "s6.xlsx", func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", "在的"); err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellValue("Sheet1", "B2", "也在的"); err != nil {
			t.Fatal(err)
		}
	})
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ name, body, want string }{
		{"缺锚点", `{"path":"s6.xlsx","cell":[{"style":{"bold":true}}]}`, "没有 anchor"},
		{"style 空对象", `{"path":"s6.xlsx","cell":[{"anchor":"A1","style":{}}]}`, "一个字段都没给"},
		{"字段名写错", `{"path":"s6.xlsx","cell":[{"anchor":"A1","style":{"blod":true}}]}`, "一个字段都没给"},
		{"锚点不成形", `{"path":"s6.xlsx","cell":[{"anchor":"甲乙","style":{"bold":true}}]}`, "不是单元格坐标"},
		{"表名不存在", `{"path":"s6.xlsx","cell":[{"anchor":"没有这张!A1","style":{"bold":true}}]}`, "没有名为"},
		{"色号不成形", `{"path":"s6.xlsx","cell":[{"anchor":"A1","style":{"fill":"red"}}]}`, "#RRGGBB"},
		{"对齐取值不在册", `{"path":"s6.xlsx","cell":[{"anchor":"A1","style":{"h_align":"middle"}}]}`, "水平对齐只认"},
		{"一批里夹一条坏的", `{"path":"s6.xlsx","cell":[{"anchor":"A1","style":{"bold":true}},{"anchor":"坏锚","style":{"bold":true}}]}`, "不是单元格坐标"},
		{"cell 空数组", `{"path":"s6.xlsx","cell":[]}`, "没有实现"},
	}
	for _, tc := range cases {
		st, _, msg, _ := docFormatPOST(t, h, tc.body)
		if st != 400 {
			t.Errorf("%s：应 400（用户侧的记法错，不是内部错误），实际 %d %q", tc.name, st, msg)
			continue
		}
		if !strings.Contains(msg, tc.want) {
			t.Errorf("%s：拒绝语应含 %q，实际 %q", tc.name, tc.want, msg)
		}
		after, _ := os.ReadFile(path)
		if !bytes.Equal(before, after) {
			t.Errorf("%s：被拒之后文件仍被写过", tc.name)
		}
	}
}

// TestCellStyleEightHexColorLandsAsGiven 页面上那支取色器递来的 8 位 ARGB 归一成 6 位后收下。
//
// 这一格单独成测（不混进上面那张拒绝表）：它会**写盘**，而同表其它格子都拿一份
// 「改前的字节」比对手，一条成功的改动会把后面每一条的判据弄红。
// 它要钉的是这条链上最阴的一种失败：包侧对 8 位色号不报错，而是静默落成 000000——
// 于是用户点了黄底，Excel 里那格变黑，而响应回 200。读侧的 normHex 与之同判法。
func TestCellStyleEightHexColorLandsAsGiven(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := xlsxIn(t, work, "s8.xlsx", func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", "色号"); err != nil {
			t.Fatal(err)
		}
	})
	patchPOST(t, h, `{"path":"s8.xlsx","cell":[{"anchor":"A1","style":{"fill":"#FFFFFF00","color":"#FF0000FF"}}]}`)
	st := styleOfCell(t, path, "Sheet1", "A1")
	if st.Fill.Pattern != 1 || len(st.Fill.Color) != 1 || !strings.EqualFold(st.Fill.Color[0], "ffff00") {
		t.Errorf("8 位底色应归一成 ffff00（落成 000000 就是点了黄底变黑），实际 %+v", st.Fill)
	}
	if !strings.EqualFold(st.Font.Color, "0000ff") {
		t.Errorf("8 位字色应归一成 0000ff，实际 %q", st.Font.Color)
	}
	css := layoutCellCSS(t, h, "s8.xlsx", "A1")
	if !strings.Contains(css, "background:#ffff00") {
		t.Errorf("渲染那格没有黄底：%s", css)
	}
	mustAbsent(t, css, "background:#000000")
}

// TestCellStyleRejectsLegacyXls 旧版 .xls 在样式闸上被拒，且点名是「没有写回那一族的机器」。
//
// .xls 在这一层有读者（BIFF8 那一路版式能画），就是没有写侧：
// 报「格式不支持」是假话（它支持读），报内部错也是假话（引擎根本没跑）。
// 这里用一份非真簿的 .xls 就够——这一把闸只看扩展名，不碰内容。
func TestCellStyleRejectsLegacyXls(t *testing.T) {
	h, work := newSnapTestHandler(t)
	src := filepath.Join(work, "old.xls")
	if err := os.WriteFile(src, []byte("只验样式那把闸认不认扩展名"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(src)
	st, _, msg, _ := docFormatPOST(t, h, `{"path":"old.xls","cell":[{"anchor":"A1","style":{"bold":true}}]}`)
	if st != 400 {
		t.Fatalf(".xls 递样式应 400，实际 %d %q", st, msg)
	}
	if !strings.Contains(msg, ".xls") || !strings.Contains(msg, "BIFF8") {
		t.Errorf("拒绝语要点名 .xls 与 BIFF8 记录（用户要知道是这一族没有写侧），实际 %q", msg)
	}
	after, _ := os.ReadFile(src)
	if !bytes.Equal(before, after) {
		t.Error("被拒之后文件仍被写过")
	}
}

// TestCellStyleRejectsPptxAndDocx 另外两形不吃 cell：pptx 落进样式闸，docx 落进那条专门的分支。
//
// 两句拒绝语必须不同原因：pptx 是「样式写侧只认 Excel 那一族」，
// docx 是「cell 那一路只有 Excel 吃，字符格式走 chars」。混成一句的话，
// 在 docx 上误发 cell 的人会被指向一条根本不存在于 docx 的通道。
func TestCellStyleRejectsPptxAndDocx(t *testing.T) {
	h, work := newSnapTestHandler(t)
	pptxIn(t, work, "deck.pptx")
	docxIn(t, work, "f.cell.docx", "一段正文。\n")

	st, _, msg, _ := docFormatPOST(t, h, `{"path":"deck.pptx","cell":[{"anchor":"A1","style":{"bold":true}}]}`)
	if st != 400 {
		t.Fatalf("pptx 递 cell 应 400，实际 %d %q", st, msg)
	}
	if !strings.Contains(msg, "OOXML") {
		t.Errorf("pptx 那一句应说明样式写侧只认 Excel 的 OOXML 那一族，实际 %q", msg)
	}

	st, _, msg, _ = docFormatPOST(t, h, `{"path":"f.cell.docx","cell":[{"anchor":"A1","style":{"bold":true}}]}`)
	if st != 400 {
		t.Fatalf("docx 递 cell 应 400，实际 %d %q", st, msg)
	}
	if !strings.Contains(msg, "cell") || !strings.Contains(msg, "chars") {
		t.Errorf("docx 那一句应点名 cell 并指回 chars，实际 %q", msg)
	}
}

// TestCellStyleNotBatchedWithPatch 改字与改样式不许同批发。
//
// 两条通道的落盘方式不同（splice 只换那一枚 <c>，样式那条整包重存），同批给排不出先后，
// 而失败时哪一半已经动了没人说得清。分成两次请求，每步各有一条快照可撤。
func TestCellStyleNotBatchedWithPatch(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := xlsxIn(t, work, "s7.xlsx", func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", "同批"); err != nil {
			t.Fatal(err)
		}
	})
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	st, _, msg, _ := docFormatPOST(t, h, `{"path":"s7.xlsx",`+
		`"patch":[{"anchor":"A1","new_text":"改了字"}],`+
		`"cell":[{"anchor":"A1","style":{"bold":true}}]}`)
	if st != 400 {
		t.Fatalf("同批给应 400，实际 %d %q", st, msg)
	}
	if !strings.Contains(msg, "不要同批发") {
		t.Errorf("拒绝语要说清是两族不能同批，实际 %q", msg)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Error("被拒的这一次不许碰盘：半批落地会让人以为整批都改完了")
	}
}

// TestLayoutCarriesCanStyle 版式读数里那枚「样式写侧可用态」按格式给真值。
//
// 这一枚是页面上「开始」那一排钮的显隐依据，所以它必须由后端现问引擎，不能是前端抄的扩展名清单：
// 抄的那份会落后于引擎，症状是 .xls 上长着一排按下去必然失败的钮，或 .xlsm 上什么都没有。
// 两把闸各问各自的引擎（sheetproc 管 Excel、slideproc 管 .pptx），任一通过即 true——
// pptx 那一族自接上段落样式写侧起就该是 true，页面据此长钮。
// 四枚可用态一起点名：少一枚就是页面上一条永远灰着的钮，或者一个永远点不开的开关。
func TestLayoutCarriesCanStyle(t *testing.T) {
	h, work := newSnapTestHandler(t)
	xlsxIn(t, work, "flag.xlsx", func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", "值"); err != nil {
			t.Fatal(err)
		}
	})
	pptxIn(t, work, "flag.pptx")
	docxIn(t, work, "flag.docx", "一段正文。\n")

	st, code, msg, data := docLayoutGET(t, h, "?path=flag.xlsx")
	mustOK(t, st, code, msg, data)
	for _, k := range []string{"canUndo", "canRedo", "canPatch", "canStyle"} {
		if !data.Has(k) {
			t.Errorf("版式读数缺可用态 %s（页面按它决定那一排钮长不长）：%#v", k, data)
		}
	}
	if v, _ := data["canStyle"].(bool); !v {
		t.Error("xlsx 的样式写侧此刻是通的，canStyle 应为 true")
	}
	if v, _ := data["canPatch"].(bool); !v {
		t.Error("xlsx 的改字此刻也是通的，canPatch 应为 true（两枚各问各的引擎，别互相顶）")
	}

	st, code, msg, data = docLayoutGET(t, h, "?path=flag.pptx")
	mustOK(t, st, code, msg, data)
	if v, _ := data["canStyle"].(bool); !v {
		t.Errorf("pptx 的段落样式写侧此刻是通的（deck 那一路），canStyle 应为 true：%#v", data)
	}

	st, code, msg, data = docLayoutGET(t, h, "?path=flag.docx")
	mustOK(t, st, code, msg, data)
	if v, _ := data["canStyle"].(bool); v {
		t.Errorf("docx 没有 cell／deck 那两族（它的格式走 chars／paras），canStyle 不该为 true：%#v", data)
	}
}
