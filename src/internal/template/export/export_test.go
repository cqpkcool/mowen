package export

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc"
	"github.com/mowen/mowen-go/src/internal/docproc/pptxgen"
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
	"github.com/mowen/mowen-go/src/internal/htmlprint"
	"github.com/mowen/mowen-go/src/internal/template/render"
)

// fixture 一份「模型会写出来的形状」：details 一枚是数组、一枚是文本。
//
// 夹具刻意不写成 Go 结构体字面量，而是走 render.ValidateDocData 现解——
// 这样两条出口的测试同时钉住了「扶正的结果真的会进导出件」（数字转文本、形状按通用尺收下），
// 否则测试只在验我自己抄的形状。
const fixture = `{"basic":{"name":"张三","title":"后端工程师","email":"zs@example.com","phone":"138-0000-0000","location":"上海"},
"experience":[{"company":"甲公司","position":"高级工程师","date":"2022/07 - 至今","details":["重构订单系统","推动容器化"]},
              {"company":"乙公司","position":"后端工程师","date":"2020/01 - 2022/06","details":"负责支付对账"}],
"projects":[{"name":"支付网关","role":"技术负责人","date":"2023","description":"低延迟清结算链路","link":"https://example.com"}],
"certificates":[{"name":"CET-6","date":2021}],
"customData":{"语言":[{"title":"英语","subtitle":"CET-6","description":"可作工作语言"}]},
"skillContent":"Go、Kubernetes","selfEvaluationContent":"八年后端经验","globalSettings":{"themeColor":"#2563eb"}}`

// exportTpl 一份「模板」，它引用栏目的先后就是要复现的那份阅读次序。
//
// 为什么测试里要自己写一份模板而不是读出厂那九套：栏目次序的唯一出处是**正在用的那一份模板**
// （(*render.DocSchema).OrderedRoots），夹具必须能把「次序」这件事钉死成可逐字比对的形状；
// 拿 classic.html 来钉就等于把测试挂在 someone 会改的那份版式上。
// 注意 globalSettings 故意**不在**这份模板里——它就是「数据里有、模板没引用」的那一栏，
// 由 DocMarkdown 补在末尾（静默丢内容是比次序更坏的故障）。
const exportTpl = `<h1>{{.Basic.Name}}</h1>` +
	`{{range .Experience}}<p>{{.Company}}</p>{{end}}` +
	`{{range .Projects}}{{.Name}}{{end}}` +
	`{{range .Certificates}}{{.Name}}{{end}}` +
	`{{.SkillContent}}{{.SelfEvaluationContent}}` +
	`{{range $title,$items := .CustomData}}{{range $items}}{{.Title}}{{end}}{{end}}`

// fixtureDoc 夹具那份数据在**通用尺**上扶正后的导出视图（字节 + 模板次序）。
func fixtureDoc(t *testing.T) DocData {
	t.Helper()
	rep := render.ValidateDocData([]byte(fixture))
	if !rep.OK() {
		t.Fatalf("夹具自己就过不了通用尺：\n%s", rep.FatalsText())
	}
	// 数字那一格（certificates[0].date 写成 2021 而不是 "2021"）必须有 note：
	// 没有这一条就说明扶正那一步没真走到，测试验的会是夹具本身而不是尺。
	if len(rep.Notes) == 0 {
		t.Fatal("夹具里那枚裸数字没有留下任何扶正记录（docNormalize 那一步没走到？）")
	}
	return DocData{JSON: rep.JSON, Keys: render.DocSchemaOf([]byte(exportTpl)).OrderedRoots()}
}

// TestDocMarkdownFollowsTemplateOrder 栏目次序＝模板第一次引用它们的先后，表外那栏补在末尾；空值不写标题。
//
// 这一条把 2026-10-25 泛化的两条口径同时钉住：
//  1. 栏目名与次序不再写死（旧这一层固定输出「工作经历/项目经历/证书/…」，一份中文栏目名的模板一个字都不出）；
//  2. 数据里有、模板没引用的键**照样导出**，补在末尾而不是消失。
func TestDocMarkdownFollowsTemplateOrder(t *testing.T) {
	md := DocMarkdown(fixtureDoc(t), "张三 的文档")

	want := []string{"## basic", "## experience", "## projects", "## certificates",
		"## skillContent", "## selfEvaluationContent", "## customData", "## globalSettings"}
	prev := -1
	for _, h := range want {
		i := strings.Index(md, h+"\n")
		if i < 0 {
			t.Fatalf("缺栏目 %q：\n%s", h, md)
		}
		if i <= prev {
			t.Fatalf("栏目次序错（应当跟着模板引用的先后，表外的 globalSettings 落末尾），%q 排到了前一个之后：\n%s", h, md)
		}
		prev = i
	}
	if !strings.HasPrefix(md, "# 张三 的文档\n") {
		t.Fatalf("一级标题不是给定的那一份：\n%s", md)
	}
	// details 那两行必须各成一枚项目符号（数据里发的就是数组，通用尺不会把它折成一行）。
	for _, line := range []string{"- 重构订单系统", "- 推动容器化"} {
		if !strings.Contains(md, line) {
			t.Fatalf("数组要点没逐行摊开 %q：\n%s", line, md)
		}
	}
	// 扁平记录（basic 全是文本）收成一行读数，而不是六条带标签的要点。
	if strings.Contains(md, "- **name**：张三") {
		t.Fatalf("扁平的 basic 被逐字段打成了标签要点（该收成一行）：\n%s", md)
	}
	// 但那一行里**字段名必须在**：去掉名字之后「荣誉奖项：年度技术奖」就只剩「年度技术奖」，
	// 页面上看得见的标签在 Word 里静默没了——这一层最怕的就是这一类缺口。
	if !strings.Contains(md, "name：张三") {
		t.Fatalf("扁平记录那一行丢了字段名：\n%s", md)
	}
	for _, v := range []string{"张三", "后端工程师", "zs@example.com", "138-0000-0000", "上海"} {
		if !strings.Contains(md, v) {
			t.Fatalf("抬头一行少了 %q：\n%s", v, md)
		}
	}
	// 模板没引用、数据里却有的那一栏不能静默丢掉。
	if !strings.Contains(md, "#2563eb") {
		t.Fatalf("表外的 globalSettings 内容没进文档：\n%s", md)
	}
	// 数字被通用尺收成文本后仍是那一串（2021 不许变成 2021.000000）。
	if !strings.Contains(md, "CET-6") || strings.Contains(md, "2021.0") {
		t.Fatalf("数字扶正后的形状不对：\n%s", md)
	}
}

// TestDocMarkdownSkipsKeysWithoutData 次序表里有、数据里没有的那一栏不许留一枚空标题。
//
// 这一条是 OrderedRoots 的另一半：模板引用了 12 栏而这份数据只写了 3 栏，是最常见的真实形状
// （模型漏写栏目由约束节点提醒，不判死），文档里就必须只有那 3 栏，而不是一串空标题。
func TestDocMarkdownSkipsKeysWithoutData(t *testing.T) {
	rep := render.ValidateDocData([]byte(`{"title":"值班表","duty":"周六 2 人"}`))
	if !rep.OK() {
		t.Fatalf("夹具过不了尺：%s", rep.FatalsText())
	}
	md := DocMarkdown(DocData{JSON: rep.JSON,
		Keys: []string{"title", "contact", "duty", "notes"}}, "值班表")
	if strings.Contains(md, "## contact") || strings.Contains(md, "## notes") {
		t.Fatalf("数据里没有的栏目也写了标题：\n%s", md)
	}
	if !strings.Contains(md, "## title") || !strings.Contains(md, "## duty") {
		t.Fatalf("写了的栏目反而没了：\n%s", md)
	}
}

// TestSlideMarkdownSliceCount 幻灯片张数＝片头 + 非空栏目数，逐枚点名标题。
//
// 这条等式是画布验收节点核对交付件的依据（doc_read 复述出的 Slides 必须对得上），
// 所以既数总数也逐枚比标题：只数总数会被「多一张少一张但张数凑对」放过。
// 标题那一枚枚就是数据自己的顶层栏目名（旧这一层在这里写死「工作经历/项目经历」，泛化后一个字都不认）。
func TestSlideMarkdownSliceCount(t *testing.T) {
	md := SlideMarkdown(fixtureDoc(t), "张三 的文档")
	slides := pptxgen.ParseMarkdown(md)
	want := []string{"张三 的文档", "basic", "experience", "projects", "certificates",
		"skillContent", "selfEvaluationContent", "customData", "globalSettings"}
	if len(slides) != len(want) {
		t.Fatalf("张数 = %d，想要 %d\n%s", len(slides), len(want), md)
	}
	for i, title := range want {
		if slides[i].Title != title {
			t.Fatalf("第 %d 张标题 = %q，想要 %q（片头吃 title，其后每枚栏目一张、标题就是那一栏的键名）",
				i, slides[i].Title, title)
		}
	}
	// 工作经历那张：两家公司各成一枚片内小标题，且都还在同一张里（`---` 才切片）。
	exp := slides[2]
	var heads []string
	for _, b := range exp.Blocks {
		if b.Kind == pptxgen.KindHeading {
			heads = append(heads, b.Text)
		}
	}
	if len(heads) != 2 || !strings.Contains(heads[0], "甲公司") || !strings.Contains(heads[1], "乙公司") {
		t.Fatalf("工作经历的片内小标题 = %v，想要两家公司各一枚", heads)
	}
}

// TestSlideMarkdownWithoutTitleHasNoCoverSlide 没给标题时不许凭空造一张片头。
//
// 这是 title 回落链（显式 > 文件名主干 > 「文档」）之外的一条形状：两条 Markdown 都由调用方给标题，
// 这一层自己**不猜**哪一栏是姓名，所以传空串时必须只有栏目那几张。
func TestSlideMarkdownWithoutTitleHasNoCoverSlide(t *testing.T) {
	md := SlideMarkdown(fixtureDoc(t), "")
	if strings.Contains(md, "张三 的文档") {
		t.Fatalf("没给标题却造出了片头：\n%s", md)
	}
	// 没有片头 ⇒ 张数就是非空栏目数（夹具那 8 栏都有内容）。
	if n := len(pptxgen.ParseMarkdown(md)); n != 8 {
		t.Fatalf("张数 = %d，想要 8（片头那一张没了，其余一栏一张）：\n%s", n, md)
	}
	for _, k := range []string{"basic", "experience", "customData"} {
		if !strings.Contains(md, "# "+k+"\n") {
			t.Fatalf("少了 %s 那一张：\n%s", k, md)
		}
	}
}

// TestDocDataHasContent 空数据必须被认出来：title 恒非空，拿「Markdown 是不是空串」当判据会放过它。
func TestDocDataHasContent(t *testing.T) {
	for name, d := range map[string]DocData{
		"整份为空":    {JSON: []byte(`{}`)},
		"全是空串":    {JSON: []byte(`{"title":"  ","rows":[]}`)},
		"条目都是空对象": {JSON: []byte(`{"rows":[{},{}]}`)},
		"字节是空的":   {JSON: nil},
		"解不出对象":   {JSON: []byte(`[1,2]`)},
	} {
		if d.HasContent() {
			t.Errorf("%s：这份数据一个非空值都没有，HasContent 却说有", name)
		}
	}
	// 正向对照：数组里那一条真写了东西才算有内容（与 render 的 docHasContent 同源，
	// 「数组有长度」不算——空条目渲出来仍是空白栏）。
	for name, d := range map[string]DocData{
		"一条真值": {JSON: []byte(`{"rows":[{"a":"甲"}]}`)},
		"一段文本": {JSON: []byte(`{"title":"值班表"}`)},
	} {
		if !d.HasContent() {
			t.Errorf("%s：这份有内容，HasContent 却说没有", name)
		}
	}
	got := Convert(Request{Data: DocData{JSON: []byte(`{}`)}, OutDir: t.TempDir(), Base: "r",
		Formats: []string{"docx", "pptx"}})
	for _, r := range got {
		if r.OK() || !strings.Contains(r.Err, "一项内容都没写") {
			t.Fatalf("空数据必须当场出声而不是产出一份只有标题的文件：%+v", r)
		}
	}
}

// TestConvertIsolatesFailures 勾三种、没给 HTML：pdf 单独失败并点名 HTML，docx 与 pptx 照常出件。
//
// 这条就是「逐格式独立成单」的判据所在：整批失败会让人以为转换节点坏了，
// 而真实原因只是上游渲染节点没出文件。
func TestConvertIsolatesFailures(t *testing.T) {
	dir := t.TempDir()
	res := Convert(Request{
		Data: fixtureDoc(t), OutDir: dir, Base: "resume",
		Formats: []string{"pdf", "docx", "pptx"},
	})
	if len(res) != 3 {
		t.Fatalf("回执数 = %d，想要 3：%+v", len(res), res)
	}
	byFormat := map[Format]Result{}
	for _, r := range res {
		byFormat[r.Format] = r
	}
	if pdf := byFormat[FormatPdf]; pdf.OK() || !strings.Contains(pdf.Err, "HTML") {
		t.Fatalf("缺 HTML 时 pdf 回执要点名 HTML：%+v", pdf)
	}
	for _, f := range []Format{FormatDocx, FormatPptx} {
		r := byFormat[f]
		if !r.OK() || r.Bytes <= 0 || r.Engine == "" {
			t.Fatalf("%s 该成功却失败了：%+v", f, r)
		}
		if filepath.Base(r.Path) != "resume."+string(f) {
			t.Fatalf("%s 的输出名 = %s，想要 resume.%s", f, r.Path, f)
		}
	}
	// 两份交付件都必须能被 docproc 读回来：写出去读不回来＝损坏文件，而画布验收正是靠读回来核对。
	// 关键片段挑「数据里的内容」而不是「栏目名」：栏目名现在是数据自己的键（experience 那一类），
	// 版式怎么排它由上面那两条 Markdown 用例管，这一条只管内容真的落进了文件。
	readBack(t, byFormat[FormatDocx].Path, []string{"张三", "experience", "重构订单系统", "支付网关"})
	readBack(t, byFormat[FormatPptx].Path, []string{"张三", "甲公司", "Go、Kubernetes"})
	if byFormat[FormatPptx].Path != "" {
		if fi, err := os.Stat(byFormat[FormatPptx].Path); err != nil || fi.Size() != int64(byFormat[FormatPptx].Bytes) {
			t.Fatalf("回执字节数与盘上不一致：%+v / %v", byFormat[FormatPptx], err)
		}
	}
}

// TestConvertAcceptsDotAndCaseInFormatNames ".DOCX" 与 "pptx" 都该认（勾选来自面板，形状不由我们定）。
func TestConvertAcceptsDotAndCaseInFormatNames(t *testing.T) {
	dir := t.TempDir()
	res := Convert(Request{Data: fixtureDoc(t), OutDir: dir, Base: "r", Formats: []string{".DOCX", "Pptx", "pptx"}})
	if len(res) != 2 {
		t.Fatalf("重复勾选要去重，回执数 = %d：%+v", len(res), res)
	}
	for _, r := range res {
		if !r.OK() {
			t.Fatalf("%s 失败：%s", r.Format, r.Err)
		}
	}
}

// TestConvertRejectsUnknownFormat 勾了不支持的格式：原样还一条点名可选值的失败回执，不静默少一条。
func TestConvertRejectsUnknownFormat(t *testing.T) {
	dir := t.TempDir()
	res := Convert(Request{Data: fixtureDoc(t), OutDir: dir, Base: "r", Formats: []string{"docx", "xls"}})
	var bad *Result
	for i := range res {
		if res[i].Format == Format("xls") {
			bad = &res[i]
		}
	}
	if bad == nil || !strings.Contains(bad.Err, "xls") || !strings.Contains(bad.Err, "pdf") {
		t.Fatalf("xls 的回执要点名它并给出可选值：%+v", res)
	}
	if !res[0].OK() {
		t.Fatalf("同批的 docx 不该被连坐：%+v", res[0])
	}
}

// TestConvertAllFormatsRejected 一个合法的都没勾上时仍要还一条失败回执，而不是空数组。
func TestConvertAllFormatsRejected(t *testing.T) {
	res := Convert(Request{Data: fixtureDoc(t), OutDir: t.TempDir(), Base: "r", Formats: []string{"exe"}})
	if len(res) != 1 || res[0].OK() {
		t.Fatalf("全非法勾选应当还一条失败回执：%+v", res)
	}
}

// TestConvertRequiresAbsoluteOutDir 相对目录一律判死：落哪儿由调用方定，这一层不猜工作目录。
func TestConvertRequiresAbsoluteOutDir(t *testing.T) {
	res := Convert(Request{Data: fixtureDoc(t), OutDir: "out", Base: "r", Formats: []string{"docx", "pptx"}})
	if len(res) != 2 {
		t.Fatalf("回执数 = %d：%+v", len(res), res)
	}
	for _, r := range res {
		if r.OK() || !strings.Contains(r.Err, "绝对路径") {
			t.Fatalf("相对目录该点名「绝对路径」：%+v", r)
		}
	}
}

// TestFormatsIsTheOnlyDomain 三种格式与中文名同序同数，取值域只有这三枚。
func TestFormatsIsTheOnlyDomain(t *testing.T) {
	fs, ns := Formats(), FormatNames()
	if len(fs) != 3 || len(ns) != 3 {
		t.Fatalf("格式与名称表长度 = %d/%d，想要 3/3", len(fs), len(ns))
	}
	if fs[0] != "pdf" || fs[1] != "docx" || fs[2] != "pptx" {
		t.Fatalf("产出次序变了一定要复核节点配置与面板：%v", fs)
	}
	for _, bad := range []string{"", "PDF", "doc", "xlsx", ".pdf"} {
		if IsFormat(bad) {
			t.Fatalf("IsFormat 收了 %q（取值域是小写、不含点的三枚）", bad)
		}
	}
}

// TestPdfEngineReceiptIsTheRealOne pdf 那条回执写的是**实际跑起来的那枚浏览器**，不是常量。
//
// 这一条是 P1 那批的落点：交付包里的 chrome-headless-shell 与本机 Chrome 打出来的两份 PDF
// 代次可能不同，账面长成一个名字就查不出来。回执形状 `档位/版本`，档位必须与 htmlprint
// 那三档次序算出的同一个答案——所以判据直接问它，不在测试里另列一份次序。
// 本机一枚浏览器都没有时跳过：那一态由 htmlprint 那本用例量（候选清单是三档判据的事，不在这层）。
func TestPdfEngineReceiptIsTheRealOne(t *testing.T) {
	browser, src := htmlprint.ResolvePrintBrowser()
	if browser == "" {
		t.Skip("本机没有可用浏览器（三档全空），跳过真打印——那一态的判据在 htmlprint 那本用例里")
	}

	res := Convert(Request{
		Data: fixtureDoc(t), HTMLPath: writePage(t, pageCSS), OutDir: t.TempDir(), Base: "resume",
		Formats: []string{string(FormatPdf)},
	})
	if len(res) != 1 {
		t.Fatalf("回执数 = %d，想要 1：%+v", len(res), res)
	}
	r := res[0]
	if !r.OK() {
		t.Fatalf("本机有 %s(%s) 却打印失败：%s", filepath.Base(browser), src, r.Err)
	}
	parts := strings.SplitN(r.Engine, "/", 2)
	if len(parts) != 2 || parts[1] == "" {
		t.Fatalf("engine 字段=%q，想要 `档位/版本` 两段（版本读不到时应写 unknown 而不是空）", r.Engine)
	}
	if want := string(src) + "/"; !strings.HasPrefix(r.Engine, want) {
		t.Fatalf("回执档位=%q，与三档次序算出的 %s 不符（哪一档由 htmlprint 定，这里不另列一份）", r.Engine, src)
	}
	// 旧形状的回溯闸：那一枚常量现在必须整仓消失，否则这条测试测的还是「常数没被改」。
	if r.Engine == "headless-chrome" {
		t.Fatal("pdf 的回退成了常量，捆绑件与本机浏览器又在账面上长成一个名字")
	}
}

// readBack 把交付件交给 docproc 读回来核对关键字段。
func readBack(t *testing.T, path string, wants []string) {
	t.Helper()
	res, err := docproc.Default().Read(path, dpi.ReadOptions{})
	if err != nil {
		t.Fatalf("读回 %s 失败（生成的文件损坏？）：%v", filepath.Base(path), err)
	}
	for _, w := range wants {
		if !strings.Contains(res.Markdown, w) {
			t.Fatalf("%s 读回来的正文缺 %q：\n%s", filepath.Base(path), w, res.Markdown)
		}
	}
}
