package impl

// Word 版式三枚工具的判据。
//
// 夹具一律由 docproc 的写入侧产出（而不是手搓一份 zip），为的是把「同一套锚点」这条前提
// 真的走一遍：doc_write 建出来的段落序号，doc_read 数出来，word_edit 照同一个序号落盘。
// 三处只要有一处数法不同，症状就是改写打到隔壁段落——文件合法、不报错，用户只看见改错了。
//
// 每条拒绝路径都要求「文件字节一字不动」：这三枚都写盘，回执说未修改而盘上其实改了，
// 比报错难查得多。

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc"
	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

const wordFixtureMD = "# 标题\n\n正文一段\n\n正文二段\n"

// wordFixture 建一份 docx（工作区里叫 in.docx），回工作目录、上下文与正文 part 的当前字节。
func wordFixture(t *testing.T) (string, *services.ToolContext) {
	t.Helper()
	dir := t.TempDir()
	abs := filepath.Join(dir, "in.docx")
	if err := docproc.Default().Write(wordFixtureMD, abs, dpi.WriteOptions{}); err != nil {
		t.Fatalf("夹具文档建不出来：%v", err)
	}
	return dir, services.Of(dir)
}

// wordBodyXML 读回正文那个 part 的字节。判据对着落盘结果看，不看回执的自我声明。
func wordBodyXML(t *testing.T, dir string) string {
	t.Helper()
	return wordPartXML(t, dir, ooxml.PartDocument)
}

// wordPartXML 读回落盘后的某一个 part。
func wordPartXML(t *testing.T, dir, part string) string {
	t.Helper()
	a, err := ooxml.Open(filepath.Join(dir, "in.docx"))
	if err != nil {
		t.Fatalf("落盘后的包重不开：%v", err)
	}
	raw, ok := a.Data(part)
	if !ok {
		t.Fatalf("落盘后的包里没有 %s", part)
	}
	return string(raw)
}

// ─────────────────────────────────────────────────── word_edit

func TestWordEditAppliesAllThreeFamiliesInOnePass(t *testing.T) {
	dir, ctx := wordFixture(t)
	res := runTool(t, NewWordEditTool(), jsonx.NewObject().
		Put("path", "in.docx").
		Put("texts", jsonx.ObjArray([]jsonx.Object{
			jsonx.NewObject().Put("anchor", "p:1").Put("old_text", "正文一段").Put("new_text", "改过的一段"),
		})).
		Put("inserts", jsonx.ObjArray([]jsonx.Object{
			jsonx.NewObject().Put("anchor", "p:0").Put("before", true).Put("text", "插在最前"),
		})).
		Put("deletes", jsonx.ObjArray([]jsonx.Object{
			jsonx.NewObject().Put("anchor", "p:2").Put("old_text", "正文二段"),
		})), ctx)
	if n := len(asList(t, res["applied"])); n != 3 {
		t.Fatalf("三族各一条，落地应为 3，实得 %d（skipped=%v）", n, res["skipped"])
	}
	if res["file_untouched"] == true {
		t.Error("落地了 3 条却报「文件没动」")
	}
	// 读回来的段落序号由 doc_read 数：插入发生在 p:0 之前，原来第 1 段现在必须是第 2 段。
	md := readDocMarkdown(t, dir)
	for _, want := range []string{"插在最前", "改过的一段"} {
		if !strings.Contains(md, want) {
			t.Errorf("读回来没有 %q：%s", want, md)
		}
	}
	if strings.Contains(md, "正文二段") {
		t.Errorf("该删的段落还在：%s", md)
	}
	if i := strings.Index(md, "插在最前"); i >= 0 {
		if j := strings.Index(md, "标题"); j >= 0 && i > j {
			t.Errorf("before=true 却插到了标题之后：%s", md)
		}
	}
}

func TestWordEditStaleOldTextLeavesFileUntouched(t *testing.T) {
	dir, ctx := wordFixture(t)
	before := wordBodyXML(t, dir)
	out, err := runToolText(t, NewWordEditTool(), jsonx.NewObject().
		Put("path", "in.docx").
		Put("texts", jsonx.ObjArray([]jsonx.Object{
			jsonx.NewObject().Put("anchor", "p:1").Put("old_text", "文档里其实没有这句话").Put("new_text", "x"),
		})), ctx)
	if err != nil {
		t.Fatalf("拒绝要写成一句人话而不是 error：%v", err)
	}
	if !strings.Contains(out, "未做任何修改") || !strings.Contains(out, "p:1") {
		t.Errorf("过期项要点名锚点并说清整次没落地：%s", out)
	}
	if got := wordBodyXML(t, dir); got != before {
		t.Error("报了过期却仍然改了文件——校验必须在落盘之前")
	}
}

// ─────────────────────────────────────────────────── word_format

func TestWordFormatWritesCharAndParaPatches(t *testing.T) {
	dir, ctx := wordFixture(t)
	res := runTool(t, NewWordFormatTool(), jsonx.NewObject().
		Put("path", "in.docx").
		Put("chars", jsonx.ObjArray([]jsonx.Object{
			jsonx.NewObject().Put("anchor", "p:0").Put("char",
				jsonx.NewObject().Put("size_pt", 16).Put("bold", true).Put("highlight", "yellow")),
		})).
		Put("paras", jsonx.ObjArray([]jsonx.Object{
			jsonx.NewObject().Put("anchor", "p:1").Put("through", "p:2").Put("para",
				jsonx.NewObject().Put("align", "center").Put("line_rule", "auto").Put("line_value", 1.5)),
		})), ctx)
	if n := len(asList(t, res["applied"])); n != 2 {
		t.Fatalf("字符与段落各一条，落地应为 2，实得 %d（skipped=%v）", n, res["skipped"])
	}
	body := wordBodyXML(t, dir)
	// 16pt 写出来是半磅 32；行距 auto 的 1.5 倍写出来是 360（每 1/240 磅一行）。
	for _, want := range []string{`w:sz w:val="32"`, `<w:b/>`, `w:val="yellow"`,
		`w:jc w:val="center"`, `w:line="360"`, `w:lineRule="auto"`} {
		if !strings.Contains(body, want) {
			t.Errorf("正文里没有 %s：%s", want, body)
		}
	}
	// 范围那两条段落都要吃到对齐：只改第一段的补丁被当成整条生效，是最难发现的错。
	if n := strings.Count(body, `w:jc w:val="center"`); n != 2 {
		t.Errorf("p:1…p:2 这个范围应有两段落对齐，实得 %d：%s", n, body)
	}
}

func TestWordFormatRejectsUnknownFieldWithoutTouchingFile(t *testing.T) {
	dir, ctx := wordFixture(t)
	before := wordBodyXML(t, dir)
	out, err := runToolText(t, NewWordFormatTool(), jsonx.NewObject().
		Put("path", "in.docx").
		Put("chars", jsonx.ObjArray([]jsonx.Object{
			jsonx.NewObject().Put("anchor", "p:0").Put("char", jsonx.NewObject().Put("font_size", 16)),
		})), ctx)
	if err != nil {
		t.Fatalf("字段名写错该当场拒（返回 text, nil），却给了 error：%v", err)
	}
	if !strings.Contains(out, "参数有误") || !strings.Contains(out, "font_size") {
		t.Errorf("要点名写错的那个键：%s", out)
	}
	// 可写清单必须跟着给：只说「没有这个字段」，下一趟还是同一个猜名，而每猜一次都要重开一份文档。
	if !strings.Contains(out, "size_pt") {
		t.Errorf("拒绝里要带上可写字段清单：%s", out)
	}
	if got := wordBodyXML(t, dir); got != before {
		t.Error("参数被拒却改了文件")
	}
}

func TestWordFormatEmptyPatchIsNotApplied(t *testing.T) {
	dir, ctx := wordFixture(t)
	before := wordBodyXML(t, dir)
	out, err := runToolText(t, NewWordFormatTool(), jsonx.NewObject().
		Put("path", "in.docx").
		Put("paras", jsonx.ObjArray([]jsonx.Object{
			jsonx.NewObject().Put("anchor", "p:0").Put("para", jsonx.NewObject()),
		})), ctx)
	if err != nil {
		t.Fatalf("空补丁要当场拒：%v", err)
	}
	if !strings.Contains(out, "没给任何字段") {
		t.Errorf("要说清这条不会落地：%s", out)
	}
	if got := wordBodyXML(t, dir); got != before {
		t.Error("空补丁照样写了盘——实现会把这条记成 applied，文件却一个字节没改")
	}
}

func TestWordFormatLineRuleWithoutValueIsSkipped(t *testing.T) {
	_, ctx := wordFixture(t)
	res := runTool(t, NewWordFormatTool(), jsonx.NewObject().
		Put("path", "in.docx").
		Put("paras", jsonx.ObjArray([]jsonx.Object{
			jsonx.NewObject().Put("anchor", "p:1").Put("para",
				jsonx.NewObject().Put("line_rule", "atLeast")),
		})), ctx)
	sk := asList(t, res["skipped"])
	if len(sk) != 1 {
		t.Fatalf("只有 lineRule 的那条必须跳过，实得 skipped=%v", sk)
	}
	one, ok := sk[0].(map[string]any)
	if !ok {
		t.Fatalf("skipped 项形状不对：%T", sk[0])
	}
	if why, _ := one["reason"].(string); !strings.Contains(why, "lineValue") {
		t.Errorf("跳过原因要点名缺的那一枚，实得 %q", why)
	}
	if res["file_untouched"] != true {
		t.Error("唯一一条被跳过，文件不该被重写")
	}
}

// ─────────────────────────────────────────────────── word_typeset

func TestWordTypesetWritesPageDefaultsAndStyle(t *testing.T) {
	dir, ctx := wordFixture(t)
	res := runTool(t, NewWordTypesetTool(), jsonx.NewObject().
		Put("path", "in.docx").
		Put("page", jsonx.NewObject().Put("margin_top_pt", 96).Put("column_count", 2)).
		Put("default_char", jsonx.NewObject().Put("size_pt", 14)).
		Put("styles", jsonx.ObjArray([]jsonx.Object{
			jsonx.NewObject().Put("id", "MyBody").Put("name", "我的正文").
				Put("para", jsonx.NewObject().Put("align", "both").Put("indent_first_chars", 2)).
				Put("char", jsonx.NewObject().Put("font", "Times New Roman")),
		})), ctx)
	if n := len(asList(t, res["applied"])); n < 3 {
		t.Fatalf("页面、默认值、样式三族都该落地，applied=%d（skipped=%v）", n, res["skipped"])
	}
	body := wordBodyXML(t, dir)
	if !strings.Contains(body, `w:top="1920"`) {
		t.Errorf("96pt 的上边距应写成 1920 twip：%s", body)
	}
	if !strings.Contains(body, `w:num="2"`) {
		t.Errorf("没写进分栏：%s", body)
	}
	styles := wordPartXML(t, dir, ooxml.PartStyles)
	// 28 半磅＝14pt；首行缩进 2 字写出来是 firstLineChars="200"（百分之一字）。
	for _, want := range []string{`w:styleId="MyBody"`, `w:sz w:val="28"`,
		`w:firstLineChars="200"`, `w:ascii="Times New Roman"`} {
		if !strings.Contains(styles, want) {
			t.Errorf("样式表里没有 %s：%s", want, styles)
		}
	}
	// 两端对齐在文件里必须是 both：写成 justify 的那份 Word 会整条当没写。
	if strings.Contains(styles, `w:jc w:val="justify"`) {
		t.Error("对齐写成了 justify")
	}
}

func TestWordTypesetNothingGivenIsRejected(t *testing.T) {
	dir, ctx := wordFixture(t)
	before := wordBodyXML(t, dir)
	out, err := runToolText(t, NewWordTypesetTool(), jsonx.NewObject().
		Put("path", "in.docx").
		Put("page", jsonx.NewObject()), ctx)
	if err != nil {
		t.Fatalf("三族全空要当场拒：%v", err)
	}
	if !strings.Contains(out, "至少要给") {
		t.Errorf("答复要说清缺哪一族：%s", out)
	}
	if got := wordBodyXML(t, dir); got != before {
		t.Error("一次空排版却重写了文件（Word 里看着完全正常，只能等用户发现版式不对）")
	}
}

func TestWordTypesetStyleWithoutIDIsRejected(t *testing.T) {
	_, ctx := wordFixture(t)
	out, err := runToolText(t, NewWordTypesetTool(), jsonx.NewObject().
		Put("path", "in.docx").
		Put("styles", jsonx.ObjArray([]jsonx.Object{
			jsonx.NewObject().Put("name", "没有 id 的样式").
				Put("para", jsonx.NewObject().Put("align", "center")),
		})), ctx)
	if err != nil {
		t.Fatalf("缺 id 的样式要当场拒：%v", err)
	}
	if !strings.Contains(out, "必须显式给 id") {
		t.Errorf("答复要说明为什么不能「作用于所有段落」：%s", out)
	}
}

// ─────────────────────────────────────────────────── 参数表与解析同源

// TestWordParamTableMatchesPatcher 表里每一枚字段都必须真的「既能被说明、也能被读进来」。
//
// 两张脸分叉的两种形态各有一格：
// ① 键名重复——参数表少一格，而解析器只认第一条，第二条的说法成了空头承诺；
// ② set 那一步写丢（抄下一行时改了 key 忘了改赋值）——参数页上看得见这枚字段，
//    读进来却一个字段都没动，实现照样把这条记成 applied，文件没变而回执是成功。
func TestWordParamTableMatchesPatcher(t *testing.T) {
	wordProbeFields(t, "char", wordCharFields)
	wordProbeFields(t, "para", wordParaFields)
	wordProbeFields(t, "page", wordPageFields)
}

func wordProbeFields[T any](t *testing.T, who string, fs []wordField[T]) {
	t.Helper()
	props := wordProps(fs)
	if len(props.Keys()) != len(fs) {
		t.Fatalf("%s：参数表 %d 格而表长 %d——有重名键，后写的那格静默覆盖了前一格",
			who, len(props.Keys()), len(fs))
	}
	for _, f := range fs {
		p, why := wordPatch(jsonx.NewObject().Put(f.key, "x"), fs, f.key, true)
		if why != "" {
			t.Errorf("%s：%q 在参数表里，解析器却当成不认识的键：%s", who, f.key, why)
			continue
		}
		if wordNonNilFields(p) == 0 {
			t.Errorf("%s：%q 读进来没落到任何字段上（set 那一步写丢了）", who, f.key)
		}
	}
}

// wordNonNilFields 数补丁里被填了几枚字段——nil 指针就是「没意见」。
func wordNonNilFields(p any) int {
	v := reflect.ValueOf(p).Elem()
	n := 0
	for i := 0; i < v.NumField(); i++ {
		if f := v.Field(i); f.Kind() == reflect.Ptr && !f.IsNil() {
			n++
		}
	}
	return n
}

// readDocMarkdown 走 doc_read 那条链把文档读回来，段落序号由读取侧自己数。
func readDocMarkdown(t *testing.T, dir string) string {
	t.Helper()
	res, err := docproc.Default().Read(filepath.Join(dir, "in.docx"),
		dpi.ReadOptions{Anchors: true})
	if err != nil {
		t.Fatalf("读不回夹具文档：%v", err)
	}
	return res.Markdown
}

// ─────────────────────────────────────────────────── word_apply_template

// buildTemplateDocx 手工装配一份「空壳命名样式 + 段落直接格式」的模板，专门钉
// 「模板观感写在直接格式上、命名样式是空壳」这一类：heading 1 的壳里只有 Courier New 12pt，
// 真实观感（黑体 16pt）写在段落直接格式上。
func buildTemplateDocx(t *testing.T, path string) {
	t.Helper()
	const wNS = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"` +
		` xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`
	const xmlHead = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`
	styles := `<w:docDefaults><w:rPrDefault><w:rPr><w:rFonts w:eastAsia="宋体"/></w:rPr></w:rPrDefault></w:docDefaults>` +
		`<w:style w:type="paragraph" w:default="1" w:styleId="a"><w:name w:val="Normal"/><w:pPr><w:jc w:val="both"/></w:pPr><w:rPr><w:sz w:val="21"/></w:rPr></w:style>` +
		`<w:style w:type="paragraph" w:styleId="1"><w:name w:val="heading 1"/><w:basedOn w:val="a"/><w:next w:val="a"/><w:rPr><w:rFonts w:ascii="Courier New" w:hAnsi="Courier New"/><w:sz w:val="24"/></w:rPr></w:style>`
	body := `<w:p><w:pPr><w:pStyle w:val="a"/></w:pPr><w:r><w:rPr><w:rFonts w:eastAsia="宋体"/><w:sz w:val="18"/></w:rPr><w:t>正文一</w:t></w:r></w:p>` +
		`<w:p><w:pPr><w:pStyle w:val="a"/><w:ind w:firstLineChars="200"/><w:spacing w:line="360" w:lineRule="auto"/></w:pPr><w:r><w:rPr><w:rFonts w:eastAsia="宋体"/><w:sz w:val="18"/></w:rPr><w:t>正文二</w:t></w:r></w:p>` +
		`<w:p><w:pPr><w:pStyle w:val="a"/><w:ind w:firstLineChars="200"/><w:spacing w:line="360" w:lineRule="auto"/></w:pPr><w:r><w:rPr><w:rFonts w:eastAsia="宋体"/><w:sz w:val="18"/></w:rPr><w:t>正文三</w:t></w:r></w:p>` +
		`<w:p><w:pPr><w:pStyle w:val="1"/></w:pPr><w:r><w:rPr><w:rFonts w:eastAsia="黑体"/><w:sz w:val="32"/></w:rPr><w:t>标题一</w:t></w:r></w:p>` +
		`<w:p><w:pPr><w:pStyle w:val="1"/></w:pPr><w:r><w:rPr><w:rFonts w:eastAsia="黑体"/><w:sz w:val="32"/></w:rPr><w:t>标题二</w:t></w:r></w:p>` +
		`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/></w:sectPr>`
	parts := map[string][]byte{
		"[Content_Types].xml": []byte(xmlHead +
			`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>` +
			`<Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/></Types>`),
		"_rels/.rels": []byte(xmlHead +
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`),
		"word/document.xml": []byte(xmlHead + "<w:document " + wNS + "><w:body>" + body + "</w:body></w:document>"),
		"word/styles.xml":   []byte(xmlHead + "<w:styles " + wNS + ">" + styles + "</w:styles>"),
	}
	order := []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml", "word/styles.xml"}
	if err := ooxml.Build(path, order, parts); err != nil {
		t.Fatalf("模板装配失败：%v", err)
	}
}

// TestWordApplyTemplateReplicatesDirectFormat 把模板的真实观感（宋体 / 首行缩进 2 字符 / 黑体 16pt）
// 套到一份由 Markdown 生成的、样式为空的目标文档上；套用前目标 Normal 一个都没有这些属性。
func TestWordApplyTemplateReplicatesDirectFormat(t *testing.T) {
	dir, ctx := wordFixture(t) // in.docx 是目标（markdown 生成，样式为空）
	tmpl := filepath.Join(dir, "tmpl.docx")
	buildTemplateDocx(t, tmpl)

	res := runTool(t, NewWordApplyTemplateTool(), jsonx.NewObject().
		Put("template", "tmpl.docx").
		Put("target", "in.docx"), ctx)
	if n := len(asList(t, res["applied"])); n == 0 {
		t.Fatalf("套用模板至少该落地一条样式；skipped=%v", res["skipped"])
	}
	styles := wordPartXML(t, dir, ooxml.PartStyles)
	if !strings.Contains(styles, "宋体") {
		t.Errorf("套用后目标没有长出宋体：%s", styles)
	}
	if !strings.Contains(styles, `firstLineChars="200"`) {
		t.Errorf("套用后目标没有首行缩进 2 字符：%s", styles)
	}
	if !strings.Contains(styles, `黑体`) {
		t.Errorf("套用后目标 heading 1 没有长出黑体：%s", styles)
	}
}

// TestWordApplyTemplateMissingTargetIsRejected 目标文件不存在时当场拒、不动盘。
func TestWordApplyTemplateMissingTargetIsRejected(t *testing.T) {
	dir, ctx := wordFixture(t)
	tmpl := filepath.Join(dir, "tmpl.docx")
	buildTemplateDocx(t, tmpl)
	out, err := runToolText(t, NewWordApplyTemplateTool(), jsonx.NewObject().
		Put("template", "tmpl.docx").
		Put("target", "no_such.docx"), ctx)
	if err != nil {
		t.Fatalf("缺目标要当场拒：%v", err)
	}
	if !strings.Contains(out, "失败") {
		t.Errorf("答复要说明失败原因：%s", out)
	}
}
