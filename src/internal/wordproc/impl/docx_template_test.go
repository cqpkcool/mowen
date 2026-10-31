package impl

// 模板样式读侧的判据：一张中文模板的 styles.xml 要读成「原样发得回 word_typeset」的那一份。
//
// 夹具是照着真实模板的形状手搓的（id 是 a/1/3/a6 这种、名字才是给人看的那一行），三处刻意：
//   - 子样式排在父样式**之前**（Word 按 id 排序写，不保证拓扑序），验的是复刻顺序；
//   - 标题那条带 pBdr 与 tabs，验的是「搬不走的东西必须被点名」而不是静默消失；
//   - 一条 basedOn 指向表里根本没有的 id，验的是「当场清掉」而不是发回去被整条跳过。
//
// 下面钉的每一个数值都是从这条探针跑出来的产出抄的（不是我对 OOXML 的复述）：
// 半磅、twip、行距倍数这三处换算只要有一处我记错了，断言就会和实现一起错。

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// tplStyles 上面说的那张样式表。
const tplStyles = `<w:docDefaults><w:rPrDefault><w:rPr>` +
	`<w:rFonts w:ascii="Times New Roman" w:eastAsia="宋体" w:hAnsi="Times New Roman"/>` +
	`<w:sz w:val="21"/></w:rPr></w:rPrDefault>` +
	`<w:pPrDefault><w:pPr><w:spacing w:line="360" w:lineRule="auto" w:after="120"/></w:pPr></w:pPrDefault>` +
	`</w:docDefaults>` +
	`<w:style w:type="paragraph" w:styleId="3"><w:name w:val="heading 3"/>` +
	`<w:basedOn w:val="1"/><w:pPr><w:ind w:left="567"/></w:pPr>` +
	`<w:rPr><w:sz w:val="24"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="1"><w:name w:val="heading 1"/>` +
	`<w:basedOn w:val="a"/><w:next w:val="a"/>` +
	`<w:pPr><w:keepNext/><w:outlineLvl w:val="0"/><w:spacing w:before="240"/>` +
	`<w:pBdr><w:bottom w:val="single" w:sz="6"/></w:pBdr>` +
	`<w:tabs><w:tab w:val="left" w:pos="420"/></w:tabs></w:pPr>` +
	`<w:rPr><w:b/><w:sz w:val="32"/><w:rFonts w:eastAsia="黑体"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="a" w:default="1"><w:name w:val="Normal"/>` +
	`<w:pPr><w:spacing w:line="300" w:lineRule="auto"/></w:pPr></w:style>` +
	`<w:style w:type="character" w:styleId="a6"><w:name w:val="Hyperlink"/>` +
	`<w:rPr><w:color w:val="0563C1"/><w:u w:val="single"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="9"><w:basedOn w:val="zz"/></w:style>` +
	`<w:style w:type="table" w:styleId="a1"><w:name w:val="Table Grid"/></w:style>`

// tplBody 一段套了「heading 3」的正文，让夹具至少是一份能打开的真文档。
const tplBody = `<w:p><w:pPr><w:pStyle w:val="3"/></w:pPr><w:r><w:t>模板正文</w:t></w:r></w:p>` +
	`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/></w:sectPr>`

// tplRead 跑一遍读侧，把失败留在这一处。
func tplRead(t *testing.T, body, styles string) *spi.StyleTemplate {
	t.Helper()
	got, err := NewDocxEngine().ReadStyles(docxWith(t, body, styles))
	if err != nil {
		t.Fatalf("ReadStyles 报错：%v", err)
	}
	return got
}

// tplIDs 读回来的样式 id 序列。
func tplIDs(tpl *spi.StyleTemplate) []string {
	out := make([]string, 0, len(tpl.Styles))
	for _, st := range tpl.Styles {
		out = append(out, st.ID)
	}
	return out
}

// tplByID 按 id 取一条（拓扑会把顺序打乱，逐条断言不能按下标取）。
func tplByID(tpl *spi.StyleTemplate, id string) (spi.StyleDef, bool) {
	for _, st := range tpl.Styles {
		if st.ID == id {
			return st, true
		}
	}
	return spi.StyleDef{}, false
}

// TestReadStylesOrder 复刻顺序：被继承的必须在前，表样式不参与，条数由夹具自己报。
//
// 夹具里的文件顺序是 3、1、a、a6、9、a1（子样式写在父样式之前），读回来必须是
// a、a6、9、1、3——a1 不在里面。顺序错了不是「难看」：写侧按请求顺序累加 planned，
// 「3 基于 1」排在 1 之前时那一条会被整条跳过，而跳过只出现在回执里。
func TestReadStylesOrder(t *testing.T) {
	tpl := tplRead(t, tplBody, tplStyles)
	want := []string{"a", "a6", "9", "1", "3"}
	got := tplIDs(tpl)
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("复刻顺序应为 %v（父在前、表样式不参与），实得 %v", want, got)
	}
	if len(tpl.Styles) != len(want) {
		t.Fatalf("搬回来的样式条数应为 %d，实得 %d", len(want), len(tpl.Styles))
	}
	// 表样式必须被点名而不是静默少一条：不然「模板有 Table Grid」这件事就凭空消失了。
	if !strings.Contains(strings.Join(tpl.Warnings, "；"), "Table Grid（table）") {
		t.Fatalf("表样式没被点名，Warnings=%q", tpl.Warnings)
	}
}

// TestReadStylesSparsePatch 交的是稀疏补丁：模板没写的属性一律不出现，写了的按实测值对上。
//
// 每个数值都是这一层从夹具里读出来的（sz 存半磅、spacing 存 twip、行距倍数是 line/240），
// 换算错一处就发回一份「看着像但字号翻倍」的文件，所以逐枚点名而不是只比 JSON 全长。
func TestReadStylesSparsePatch(t *testing.T) {
	tpl := tplRead(t, tplBody, tplStyles)
	h1, ok := tplByID(tpl, "1")
	if !ok {
		t.Fatalf("没读到 heading 1：%v", tplIDs(tpl))
	}
	if h1.Name != "heading 1" || h1.BasedOn != "a" || h1.Next != "a" || !h1.IsPara {
		t.Fatalf("heading 1 的引用与族不对：%+v", h1)
	}
	if h1.Para.SpaceBeforePt == nil || *h1.Para.SpaceBeforePt != 12 {
		t.Fatalf("段前距应为 12 磅（w:before=240 twip），实得 %+v", h1.Para.SpaceBeforePt)
	}
	if h1.Para.OutlineLevel == nil || *h1.Para.OutlineLevel != 0 {
		t.Fatalf("大纲级别应为 0（0 是合法取值，不能当空丢掉），实得 %+v", h1.Para.OutlineLevel)
	}
	if h1.Para.KeepNext == nil || !*h1.Para.KeepNext {
		t.Fatalf("keepNext 应为 true，实得 %+v", h1.Para.KeepNext)
	}
	if h1.Char.SizePt == nil || *h1.Char.SizePt != 16 {
		t.Fatalf("标题字号应为 16 磅（w:sz=32 半磅），实得 %+v", h1.Char.SizePt)
	}
	if h1.Char.FontEastAsia == nil || *h1.Char.FontEastAsia != "黑体" {
		t.Fatalf("中文字体应为 黑体，实得 %+v", h1.Char.FontEastAsia)
	}
	// 折叠过的读数会把 a 那一条的行距并进来；这里必须是「样式自己写的那一份」。
	if h1.Para.Line != nil {
		t.Fatalf("heading 1 自己没写行距，读数不该带 Line（那是折叠后的形状）：%+v", h1.Para.Line)
	}
	h3, ok := tplByID(tpl, "3")
	if !ok || h3.Para.IndentLeftPt == nil || *h3.Para.IndentLeftPt != 28.35 {
		t.Fatalf("heading 3 的左缩进应为 28.35 磅（w:left=567 twip），实得 %+v", h3.Para)
	}
	link, ok := tplByID(tpl, "a6")
	if !ok || link.IsPara {
		t.Fatalf("Hyperlink 必须是字符族：%+v", link)
	}
	// 「模板没写」绝不能被发成「明写关掉」：整条样式里没出现的键就是不出现。
	if js := tpl.StylesJSON(); strings.Contains(js, `"bold": false`) ||
		strings.Contains(js, "null") {
		t.Fatalf("JSON 里出现了 null 或明写关掉的 false，稀疏形状被折成稠密了：\n%s", js)
	}
}

// TestReadStylesDropped 搬不走的三处逐条点名：段落边框、样式自带的制表位、悬空的 basedOn。
//
// 这一格是整层最容易被写成一堆静默的地方：ParaPatch 里那四条 Border 字段是只读的
// （写侧没有旋钮），tabs 压根不在补丁形状里，而悬空 basedOn 发回去会让整条样式被跳过。
// 三种「没搬走」都必须在这一份产出里看得见，条数与名字一起报。
func TestReadStylesDropped(t *testing.T) {
	tpl := tplRead(t, tplBody, tplStyles)
	want := []string{
		"heading 1：段落边框 1 条（这一层的写侧没有对应旋钮）",
		"heading 1：制表位 1 枚（样式自带的制表位不在补丁形状里，搬不过去）",
		"样式 9（该文档没写 w:name）：basedOn 指向的 zz 不在这张样式表里（按 Word 的读法当作没有继承，已清掉）",
	}
	if strings.Join(tpl.Dropped, "\n") != strings.Join(want, "\n") {
		t.Fatalf("点名清单不符实测：\n实得 %q\n应为 %q", tpl.Dropped, want)
	}
	// 悬空那条是「清掉」而不是「带着发」：带着发就会被写侧整条跳过。
	if st, ok := tplByID(tpl, "9"); !ok || st.BasedOn != "" {
		t.Fatalf("样式 9 的悬空 basedOn 没清掉：%+v", st)
	}
}

// TestReadStylesJSONKeys 递给模型的 JSON 用的必须是工具认得的键名（值从探针产出抄）。
func TestReadStylesJSONKeys(t *testing.T) {
	tpl := tplRead(t, tplBody, tplStyles)
	js := tpl.StylesJSON()
	for _, needle := range []string{
		`"id": "1"`, `"name": "heading 1"`, `"based_on": "a"`, `"next": "a"`,
		`"type": "character"`, `"font_east_asia": "黑体"`, `"size_pt": 16`,
		`"outline_level": 0`, `"keep_next": true`, `"indent_left_pt": 28.35`,
		`"color": "0563C1"`, `"underline": "single"`,
	} {
		if !strings.Contains(js, needle) {
			t.Fatalf("样式表 JSON 里缺 %q：\n%s", needle, js)
		}
	}
	// style_id 不属于样式定义：它出现在这里就等于「样式套样式」，写侧会照着发出去。
	if strings.Contains(js, `"style_id"`) {
		t.Fatalf("样式定义里出现了 style_id：\n%s", js)
	}
	def := tpl.DefaultsJSON()
	for _, needle := range []string{
		`"default_char"`, `"font": "Times New Roman"`, `"font_east_asia": "宋体"`,
		`"size_pt": 10.5`, `"default_para"`, `"line_rule": "auto"`,
		`"line_value": 1.5`, `"space_after_pt": 6`,
	} {
		if !strings.Contains(def, needle) {
			t.Fatalf("文档默认值 JSON 里缺 %q：\n%s", needle, def)
		}
	}
}

// TestReadStylesNoStylesPart 没有 styles.xml 是一张空表加一句说明，不是报错。
//
// 那种文档在 Word 里照样打得开；报死会让用户以为文件坏了，而真实结论是「这份模板没有样式可抄」。
func TestReadStylesNoStylesPart(t *testing.T) {
	tpl := tplRead(t, tplBody, "")
	if len(tpl.Styles) != 0 {
		t.Fatalf("没有样式表就不该有样式：%v", tplIDs(tpl))
	}
	if !strings.Contains(strings.Join(tpl.Warnings, "；"), "没有") {
		t.Fatalf("空表必须说明为什么空，Warnings=%q", tpl.Warnings)
	}
	if js := tpl.StylesJSON(); js != "[]" {
		t.Fatalf("空表的 JSON 应是空数组，实得 %s", js)
	}
}

// TestReadStylesBasedOnCycle 互相 basedOn 的两条样式：Word 读得开（链走满 32 层就断），
// 这里排不出顺序，只能按文件先后交出去并点名——静默少一条才是错。
func TestReadStylesBasedOnCycle(t *testing.T) {
	cyclic := `<w:style w:type="paragraph" w:styleId="x"><w:name w:val="甲"/><w:basedOn w:val="y"/></w:style>` +
		`<w:style w:type="paragraph" w:styleId="y"><w:name w:val="乙"/><w:basedOn w:val="x"/></w:style>`
	tpl := tplRead(t, tplBody, cyclic)
	if strings.Join(tplIDs(tpl), " ") != "x y" {
		t.Fatalf("成环时按文件顺序交，实得 %v", tplIDs(tpl))
	}
	var named bool
	for _, d := range tpl.Dropped {
		if strings.Contains(d, "成了环") {
			named = true
		}
	}
	if !named {
		t.Fatalf("成环没被点名，Dropped=%q", tpl.Dropped)
	}
}

// TestReadStylesRoundTrip 读出来的那一张表必须**发得回去**，且发回去再读还是那些值。
//
// 这一条是整层的交付判据：复刻顺序、悬空引用清理这两件事如果错了，症状都是
// 「工具回执里有几条 skipped」而不是报错，所以这里要求 skipped 为零，并逐条回读。
// 只比 JSON 全长比不出「写侧认不认这套记法」。
func TestReadStylesRoundTrip(t *testing.T) {
	tpl := tplRead(t, tplBody, tplStyles)
	// 目标文件：一份只有一条 Normal 的新文档（模拟 doc_write 刚交出来的那一份）。
	target := docxWith(t, tplBody,
		`<w:style w:type="paragraph" w:styleId="Normal" w:default="1"><w:name w:val="Normal"/></w:style>`)
	rep, err := NewDocxEngine().Type(target, &spi.TypesetRequest{Section: -1, Styles: tpl.Styles})
	if err != nil {
		t.Fatalf("把模板样式发回写侧报错：%v", err)
	}
	if len(rep.Skipped) != 0 {
		t.Fatalf("%d 条样式被写侧跳过（复刻顺序或引用清理没做到）：%+v", len(rep.Skipped), rep.Skipped)
	}
	if len(rep.Applied) != len(tpl.Styles) {
		t.Fatalf("应落地 %d 条样式，实际 %d：%+v", len(tpl.Styles), len(rep.Applied), rep.Applied)
	}
	got, err := NewDocxEngine().ReadStyles(target)
	if err != nil {
		t.Fatalf("回读失败：%v", err)
	}
	for _, want := range []struct {
		id       string
		name     string
		basedOn  string
		next     string
		isPara   bool
		sizePt   float64
		eastAsia string
	}{
		{"a", "Normal", "", "", true, 0, ""},
		{"a6", "Hyperlink", "", "", false, 0, ""},
		{"1", "heading 1", "a", "a", true, 16, "黑体"},
		{"3", "heading 3", "1", "", true, 12, ""},
	} {
		st, ok := tplByID(got, want.id)
		if !ok {
			t.Fatalf("交付文件里没读到样式 %s（%s）：%v", want.id, want.name, tplIDs(got))
		}
		if st.Name != want.name || st.BasedOn != want.basedOn || st.Next != want.next || st.IsPara != want.isPara {
			t.Errorf("样式 %s 的引用/族回读不上：%+v（应为 name=%q basedOn=%q next=%q isPara=%v）",
				want.id, st, want.name, want.basedOn, want.next, want.isPara)
		}
		if want.sizePt > 0 && (st.Char.SizePt == nil || *st.Char.SizePt != want.sizePt) {
			t.Errorf("样式 %s 的字号回读应为 %v，实得 %+v", want.id, want.sizePt, st.Char.SizePt)
		}
		if want.eastAsia != "" && (st.Char.FontEastAsia == nil || *st.Char.FontEastAsia != want.eastAsia) {
			t.Errorf("样式 %s 的中文字体回读应为 %q，实得 %+v", want.id, want.eastAsia, st.Char.FontEastAsia)
		}
	}
}
