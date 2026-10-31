package render

// docdata_test.go：通用闸门「按栏目/按路径问这份数据」那一手的判据。
//
// 这一组出口是 2026-10-25 泛化（批次 2）新长的：画布上那枚约束节点换用 ValidateDocData 之后，
// 「某一栏有没有内容」和「按路径取一段文本」两件事必须有一个与闸门同源的出处，
// 否则调用方就会自己按 map 的键 switch 一遍——那是第二把尺（动机见本文件顶部那段注释）。

import (
	"strings"
	"testing"
)

func docRep(data string) DocReport { return ValidateDocData([]byte(data)) }

// TestDocReportSectionEmpty 栏目「有没有内容」的口径：与 docHasContent 同源，
// 也就是与「模板渲出来是不是白纸」同一把尺——空串、空数组、空对象、null、整栏没写都算没有。
func TestDocReportSectionEmpty(t *testing.T) {
	rep := docRep(`{"title":"","list":[],"obj":{},"n":null,"absentSkip":0,"keep":"有值","deep":{"a":{"b":"字"}}}`)
	if !rep.OK() {
		t.Fatalf("夹具该过闸门：%s", rep.FatalsText())
	}
	// absentSkip 的值是 0：数字被扶成文本 "0"，非空串 ⇒ 有内容（这是扶正那一手的既定形状，不是漏判）。
	for _, empty := range []string{"title", "list", "obj", "n", "missing"} {
		if !rep.SectionEmpty(empty) {
			t.Errorf("%s 该算没内容", empty)
		}
	}
	for _, filled := range []string{"keep", "absentSkip", "deep"} {
		if rep.SectionEmpty(filled) {
			t.Errorf("%s 该算有内容", filled)
		}
	}
}

// TestDocReportFilledSections 有内容的栏目清单：字典序、只报顶层、缺的那几栏不在里面。
// 回执那一行「已收下的栏目」就是它，报歪了就等于账面在撒谎。
func TestDocReportFilledSections(t *testing.T) {
	rep := docRep(`{"zeta":"末","alpha":"首","mid":[],"none":{}}`)
	if got := strings.Join(rep.FilledSections(), ","); got != "alpha,zeta" {
		t.Errorf("FilledSections=%q，期望只留有内容的两栏且按字典序", got)
	}
	if rep.SectionEmpty("mid") != true || rep.SectionEmpty("none") != true {
		t.Error("空数组/空对象必须算空")
	}
	// 闸门没过时（没有 JSON）一律答「什么都没有」，不许 panic 也不许编一条结论。
	bad := docRep(`[]`)
	if bad.OK() || len(bad.FilledSections()) != 0 || !bad.SectionEmpty("anything") {
		t.Errorf("非对象数据的栏目出口该全部答空：%+v", bad)
	}
}

// TestDocReportStringAt 按点分路径取值：走歪（中间层是文本、叶子是数组、键缺失）一律答空串，
// 多层的对象链要真的走到底。
func TestDocReportStringAt(t *testing.T) {
	rep := docRep(`{"basic":{"name":"张三","tags":["a","b"]},"head":"一段文本","n":7}`)
	if got := rep.StringAt("basic.name"); got != "张三" {
		t.Errorf("StringAt=basic.name 取到 %q", got)
	}
	// 数字已被扶成文本：路径落在它上面取到的是那枚文本（docNormalize 的既定形状）。
	if got := rep.StringAt("n"); got != "7" {
		t.Errorf("数字位的 StringAt 取到 %q，期望 \"7\"", got)
	}
	for _, p := range []string{"basic.tags", "basic.tags[0]", "head.name", "nope.deep", "basic.name.first", ""} {
		if got := rep.StringAt(p); got != "" {
			t.Errorf("路径 %q 该取不到，实际 %q", p, got)
		}
	}
}

// TestDocReportUnfilledIsNoteOnlyAcrossRulers 两条出口是一套形状的两侧：
// DocSchema.Unfilled（模板侧）与 DocReport.SectionEmpty（数据侧）对「这一栏有没有」必须给同一条答复。
// 一处说有两处说没有，回执与提示词就会互相打脸。
func TestDocReportUnfilledIsNoteOnlyAcrossRulers(t *testing.T) {
	schema := walkTemplate(`<h1>{{.Title}}</h1><p>{{.Footer}}</p>{{range .Items}}{{.Name}}{{end}}`)
	rep := docRep(`{"title":"季度纪要","items":[{"name":"上线"}]}`)
	unfilled := schema.Unfilled(rep.JSON)
	if strings.Join(unfilled, ",") != "footer" {
		t.Fatalf("Unfilled=%v，期望 [footer]", unfilled)
	}
	for _, k := range unfilled {
		if !rep.SectionEmpty(k) {
			t.Errorf("Unfilled 报了 %q 而数据侧说它有内容（两把尺分家）", k)
		}
	}
	for _, k := range rep.FilledSections() {
		if rep.SectionEmpty(k) {
			t.Errorf("%q 同时出现在「有内容」与「空」两份清单里", k)
		}
	}
}

// TestDocReportTopLevelKeyCharset 顶层键名的取值域（2026-10-25 批次 4 第 1 刀：泛化要按文档自己的
// 章节起栏目名，一份中文接口文档抽出来的就是「床带数据推入」这种键）。
//
// 收不收某一枚不是照着正则推的，是拿 Go 的词法器**量**出来的：中文、中英混排、数字不在首位、下划线
// 打头都解析得过也渲得出来；而「带点」与「带空格」这两枚最阴——它们**不会报错**：`{{.床带.推入}}`
// 被读成两层嵌套、`{{.x }}` 把空格当成动作里的空白，于是键照旧落盘、页面永远渲成 <no value>。
// 所以这一族必须在收下它的那一刻判死，而不是信词法器。
func TestDocReportTopLevelKeyCharset(t *testing.T) {
	for _, k := range []string{"床带数据", "接口Name", "床带2", "_meta", "title", "占比"} {
		rep := docRep(`{"` + k + `":"值"}`)
		if !rep.OK() {
			t.Errorf("键 %q 被拒：%s", k, rep.FatalsText())
			continue
		}
		out, err := RenderBytes([]byte("{{."+k+"}}"), "t", rep.JSON)
		if err != nil {
			t.Errorf("键 %q 模板引用不过：%v", k, err)
			continue
		}
		if !strings.Contains(string(out), "值") {
			t.Errorf("键 %q 收下了却渲不出内容（引用与键分家）：%s", k, out)
		}
	}
	// 拒的那一族：逐枚点名，且报错里要带着「该写成什么样」——模型照提示改完必须真能过（见下面那一枚用例）。
	for _, bad := range []string{"3床", "床带.推入", "床带 推入", "床带-推入", "床带（推入）", "Title", ""} {
		rep := docRep(`{"` + bad + `":"值"}`)
		if rep.OK() {
			t.Errorf("键 %q 该被拒却放行了", bad)
			continue
		}
		if !strings.Contains(rep.FatalsText(), "顶层键名") {
			t.Errorf("键 %q 的报错没点名顶层键名：%s", bad, rep.FatalsText())
		}
	}
}

// TestDocReportKeyHintIsAlwaysUsable 「按提示改完还是不合格」= 模型在回炉里绕不出来。
// 所以每一条不合规键名给出的示例，必须自己先过那条判据。
func TestDocReportKeyHintIsAlwaysUsable(t *testing.T) {
	for _, bad := range []string{"3床", "床带.推入", "床带 推入", "床带-推入", "（）", "Title", "2", "a.b.c"} {
		h := docKeyHint(bad)
		if !docKeyOK(h) {
			t.Errorf("键 %q 给出的示例 %q 自己就不合规", bad, h)
		}
	}
	// 大写开头那一条要折成小写而不是把首字母丢掉：`Title` → `title`，不是 `itle`。
	if got := docKeyHint("Title"); got != "title" {
		t.Errorf("docKeyHint(Title)=%q，期望 title", got)
	}
}

// TestDocTemplateRefCharsetMatchesKeyCharset 模板**引用**那一侧认得的字符集，必须与数据键那一侧同宽。
//
// 为什么单独钉这一条：尺子（docKeyOK）放开中文顶层键之后，还剩两只手在用正则认引用——
// 分档那一只（HasTemplateRefs）与补空对象那一只（DocRoots）。任一只少认中文，后果都不是报错而是走错路：
//   - 分档少认 ⇒ 一份纯中文栏目的模板被判成「成品文档」送去整理，整理侧仍然认不出引用；
//   - DocRoots 少认 ⇒ 渲染时不给那一栏补空对象，数据缺栏时整份模板执行到那里就中断（后面全没了）。
func TestDocTemplateRefCharsetMatchesKeyCharset(t *testing.T) {
	const cn = `<h1>{{.文档标题}}</h1><ul>{{range .床带数据推入}}<li>{{.接口地址}}</li>{{end}}</ul>`
	if !HasTemplateRefs(cn) {
		t.Error("中文栏目名的模板没被认成模板（分档会把它送去整理）")
	}
	// 中文根与那枚循环体里的中文子字段都在；循环体的字段按 DocRoots 的口径也算根（见它的注释）。
	if got := strings.Join(DocRoots(cn), ","); got != "床带数据推入,接口地址,文档标题" {
		t.Errorf("DocRoots=%q，期望三枚中文根全认出来", got)
	}
	// 数据里没写那一栏时也要渲得出来：DocRoots 认不出中文根，这里就不是空白而是执行中断。
	out, err := RenderBytes([]byte(cn), "cn", []byte(`{"文档标题":"开放接口"}`))
	if err != nil {
		t.Fatalf("中文根缺栏时渲染失败：%v", err)
	}
	if !strings.Contains(string(out), "开放接口") || strings.Contains(string(out), "nil pointer") {
		t.Errorf("中文根缺栏时页面不对：%s", out)
	}
	// ASCII 那两族照旧（大写开头的 Go 字段名是模板侧合法写法，与数据侧那条禁令无关）。
	if got := DocRoots(`<h1>{{.Basic.Name}}{{.Title}}</h1>`); strings.Join(got, ",") != "Basic,Title" {
		t.Errorf("ASCII 根的识别被改坏了：%v", got)
	}
	if HasTemplateRefs(`<h1>王五</h1>`) {
		t.Error("成品文档被认成模板")
	}
	// 仍然拒的那一枚：带点的引用**不会报错**，词法器把它读成两层嵌套——根只剩最外面那一名，
	// 里面那一截成了子字段。这正是数据侧必须把「带点的键名」判死的原因（键落盘了却永远引用不到）。
	if got := strings.Join(DocRoots(`<p>{{.床带.推入}}</p>`), ","); got != "床带" {
		t.Errorf("带点引用的根=%q，期望 床带（读成两层嵌套，不是带点的键名）", got)
	}
}
