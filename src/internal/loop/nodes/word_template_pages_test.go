package nodes

// 页面类型与页眉页脚进节点产出：这是「模板不只有样式表」那一半的用例。
//
// 夹具是两节式模板（封面单占一节、正文一节，两节共用一枚页眉），页眉的居中与下边线写在
// 名为 header 的段落样式上——中文模板几乎全是这个形状。三处断言各管一条承重口径：
//  1. 抬头只报「几类几块」，判据留给注入块（抬头是清单，不是论证）；
//  2. 注入块必须把判据、确定度、页面设置、页眉每段的属性都交出去（模型据此发 page 参数）；
//  3. 页眉页脚**写不出去**这件事必须由注入块自己点名，否则模型会声称已复刻。

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc"
)

// wtStylesWithHeader 在标准夹具的样式表后面追加两条页眉页脚样式。
//
// 为什么要追加而不是改写：前面那些用例钉的是「四条段/字符族 + 一条表样式」这个形状，
// 在这里改就会连带改动它们的条数与属性断言。追加只在带页眉页脚的那一份夹具里发生。
const wtStylesWithHeader = wtStylesXML +
	`<w:style w:type="paragraph" w:styleId="a3"><w:name w:val="header"/>` +
	`<w:pPr><w:jc w:val="center"/><w:pBdr><w:bottom w:val="single" w:sz="6"/></w:pBdr></w:pPr>` +
	`<w:rPr><w:sz w:val="18"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="a4"><w:name w:val="footer"/>` +
	`<w:pPr><w:jc w:val="right"/></w:pPr><w:rPr><w:sz w:val="18"/></w:rPr></w:style>`

// wtBodyTwoSections 封面（居中 26pt + 一个空段收节）＋ 正文三段的形状。
// 两节都引用同一枚页眉与同一枚页脚：中文模板几乎全是这个形状。
const wtBodyTwoSections = `<w:p><w:pPr><w:jc w:val="center"/></w:pPr>` +
	`<w:r><w:rPr><w:sz w:val="52"/></w:rPr><w:t>项目验收报告</w:t></w:r></w:p>` +
	`<w:p><w:pPr><w:jc w:val="center"/><w:sectPr>` +
	`<w:headerReference w:type="default" r:id="rIdH"/>` +
	`<w:footerReference w:type="default" r:id="rIdF"/>` +
	`<w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1440" w:bottom="1440" ` +
	`w:left="1800" w:right="1800" w:header="851" w:footer="992"/></w:sectPr></w:pPr></w:p>` +
	`<w:p><w:r><w:t>正文第一段。</w:t></w:r></w:p>` +
	`<w:p><w:r><w:t>正文第二段。</w:t></w:r></w:p>` +
	`<w:p><w:r><w:t>正文第三段。</w:t></w:r></w:p>` +
	`<w:sectPr><w:headerReference w:type="default" r:id="rIdH"/>` +
	`<w:footerReference w:type="default" r:id="rIdF"/>` +
	`<w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1440" w:bottom="1440" ` +
	`w:left="1800" w:right="1800" w:header="851" w:footer="992"/></w:sectPr>`

// wtWriteDocxHf 装配一份带页眉部件与关系表的 docx（正文与样式表现给）。
func wtWriteDocxHf(t *testing.T, dir, name, body, styles string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	order := []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml"}
	parts := map[string][]byte{
		"[Content_Types].xml": []byte(wtXMLHead +
			`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/word/document.xml" ContentType=` +
			`"application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>` +
			`<Override PartName="/word/styles.xml" ContentType=` +
			`"application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>` +
			`<Override PartName="/word/header1.xml" ContentType=` +
			`"application/vnd.openxmlformats-officedocument.wordprocessingml.header+xml"/>` +
			`<Override PartName="/word/footer1.xml" ContentType=` +
			`"application/vnd.openxmlformats-officedocument.wordprocessingml.footer+xml"/></Types>`),
		"_rels/.rels": []byte(wtXMLHead +
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" ` +
			`Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" ` +
			`Target="word/document.xml"/></Relationships>`),
		"word/document.xml": []byte(wtXMLHead + "<w:document " + wtNS + "><w:body>" + body +
			"</w:body></w:document>"),
		"word/styles.xml": []byte(wtXMLHead + "<w:styles " + wtNS + ">" + styles + "</w:styles>"),
		"word/_rels/document.xml.rels": []byte(wtXMLHead +
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rIdS" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" ` +
			`Target="styles.xml"/>` +
			`<Relationship Id="rIdH" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/header" ` +
			`Target="header1.xml"/>` +
			`<Relationship Id="rIdF" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/footer" ` +
			`Target="footer1.xml"/></Relationships>`),
		"word/header1.xml": []byte(wtXMLHead + "<w:hdr " + wtNS + ">" +
			`<w:p><w:pPr><w:pStyle w:val="a3"/></w:pPr>` +
			`<w:r><w:t>某某公司 · 内部资料</w:t></w:r></w:p>` + "</w:hdr>"),
		"word/footer1.xml": []byte(wtXMLHead + "<w:ftr " + wtNS + ">" +
			`<w:p><w:pPr><w:pStyle w:val="a4"/></w:pPr>` +
			`<w:r><w:fldChar w:fldCharType="begin"/></w:r>` +
			`<w:r><w:instrText xml:space="preserve"> PAGE </w:instrText></w:r>` +
			`<w:r><w:fldChar w:fldCharType="end"/></w:r>` +
			`<w:r><w:t>1</w:t></w:r></w:p>` + "</w:ftr>"),
	}
	order = append(order, "word/styles.xml", "word/_rels/document.xml.rels", "word/header1.xml", "word/footer1.xml")
	if err := ooxml.Build(path, order, parts); err != nil {
		t.Fatalf("装配模板夹具失败：%v", err)
	}
	return path
}

// wtHfCfg 用带页眉页脚的那份夹具读出快照，装成 workConfig。
func wtHfCfg(t *testing.T) string {
	t.Helper()
	return wtEmbeddedCfgOf(t, wtStylesWithHeader, "")
}

// wtCfgFromDocx 把一份现成的 .docx 读成快照并装成 workConfig（与上传路由同一条链）。
func wtCfgFromDocx(t *testing.T, path string) string {
	t.Helper()
	tpl, err := wordproc.Default().ReadStyles(path)
	if err != nil {
		t.Fatalf("读快照夹具失败：%v", err)
	}
	snap, err := json.Marshal(tpl)
	if err != nil {
		t.Fatalf("快照序列化失败：%v", err)
	}
	out, err := json.Marshal(map[string]any{"templateStyles": string(snap)})
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// TestWordTemplatePagesInOutput 抬头报类与块，注入块交判据与页面设置。
func TestWordTemplatePagesInOutput(t *testing.T) {
	// 这一份夹具带页眉，所以走的是带部件的装配函数，而不是 wtEmbeddedCfg 那枚两段版的。
	path := wtWriteDocxHf(t, t.TempDir(), "两节模板.docx", wtBodyTwoSections, wtStylesWithHeader)
	cfg := wtCfgFromDocx(t, path)

	ctx := wtCtx(cfg)
	out, finish := wtExec(t, ctx)
	if finish != "passed" {
		t.Fatalf("finish=%s（%s）", finish, ctx.NodeRun.ErrorMsg)
	}
	tr := wtTrace(t, ctx)
	if tr.Int("pages") != 2 || tr.Int("pageKinds") != 2 {
		t.Fatalf("pages=%d pageKinds=%d，封面与正文各一块、共两类", tr.Int("pages"), tr.Int("pageKinds"))
	}
	if tr.Int("hfStyles") != 2 {
		t.Fatalf("hfStyles=%d，两个节各引用一枚页眉与一枚页脚，且都共用，应记 2 条", tr.Int("hfStyles"))
	}
	for _, needle := range []string{
		"页面：2 类、2 块（封面×1 · 正文×1）",
		"页眉页脚：2 枚（页眉（默认，2 节共用）、页脚（默认，2 节共用，含页码））",
	} {
		wtNeedle(t, "节点输出抬头", out, needle)
	}
	// 抬头是清单：判据与页面设置那些论证只进注入块。
	for _, dead := range []string{"判据：", "页边距", "距上边界"} {
		wtAbsent(t, "节点输出抬头", out, dead)
	}

	inj := wtInject(t, ctx)
	for _, needle := range []string{
		"【Word 页面结构】",
		"封面（推测，第 0 节，第 0–1 段，共 2 段）",
		"判据：",
		"有文字的 1 段里有 1 段居中（过半）",
		"正文（确定，第 1 节，第 2–4 段，共 3 段）",
		"纸张 21cm×29.7cm 竖排",
		"页边距 上2.5cm／下2.5cm／左3.2cm／右3.2cm",
		"页眉距边界 1.5cm、页脚距边界 1.7cm",
		"【Word 页眉页脚】",
		"页眉（默认，第 0、1 节，距上边界 1.5cm，部件 word/header1.xml）",
		"「某某公司 · 内部资料」，样式 a3，对齐 center",
		"下边线 single 0.75pt",
		"页脚（默认，第 0、1 节，距下边界 1.7cm，部件 word/footer1.xml）",
		"含页码域",
	} {
		wtNeedle(t, "注入块", inj, needle)
	}
	// 写不出去这件事必须由注入块自己说，否则模型会声称已复刻页眉页脚。
	wtNeedle(t, "注入块", inj, "页眉页脚的**内容**")
	wtNeedle(t, "注入块", inj, "别声称已复刻")
	wtNeedle(t, "注入块", inj, "page 的 header_pt / footer_pt / title_page / page_num_start / page_num_fmt")
	// 页眉这一段没有页码域：那一条只该出现在页脚上，这里是防「域判定串段」。
	if strings.Contains(inj, "「某某公司 · 内部资料」样式 a3，对齐 center，中文 宋体，字号 9pt，下边线 single 0.75pt，含页码域") {
		t.Fatalf("页眉里没有页码域，不该被报成含页码：%s", inj)
	}
}

// wtOldSnapshotCfg 一份「旧客户端上传、不含 Pages/HfStyles 两格」的快照：
// 序列化走的是无 json 标签的结构体，键是大写的 PAGES/HFSTYLES，剥掉它们再包回去，
// 模拟一次老版本上传——用来钉「这一格没读」与「这份模板没有页面」是两件事。
func wtOldSnapshotCfg(t *testing.T) string {
	t.Helper()
	fresh := wtEmbeddedCfg(t, "")
	var obj map[string]any
	if err := json.Unmarshal([]byte(fresh), &obj); err != nil {
		t.Fatalf("解析主链快照失败：%v", err)
	}
	inner, ok := obj["templateStyles"].(string)
	if !ok {
		t.Fatalf("主链快照缺 templateStyles：%s", fresh)
	}
	var snap map[string]any
	if err := json.Unmarshal([]byte(inner), &snap); err != nil {
		t.Fatalf("解析内嵌快照失败：%v", err)
	}
	for _, k := range []string{"Pages", "PAGES", "HfStyles", "HFSTYLES"} {
		delete(snap, k)
	}
	inner2, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	obj["templateStyles"] = string(inner2)
	out, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// TestWordTemplatePagesOldSnapshotSilent 旧快照（没有 Pages/HfStyles 两格）不出页面行——
// 「这一格没读」与「这份模板没有页面」是两件事，凭空刷一行「0 类」会让读者以为模板坏了。
func TestWordTemplatePagesOldSnapshotSilent(t *testing.T) {
	cfg := wtOldSnapshotCfg(t)
	ctx := wtCtx(cfg)
	out, finish := wtExec(t, ctx)
	if finish != "passed" {
		t.Fatalf("finish=%s（%s）", finish, ctx.NodeRun.ErrorMsg)
	}
	if strings.Contains(out, "页面：") || strings.Contains(out, "页眉页脚：") {
		t.Fatalf("这一份快照没有页面族，抬头不该出现这两行：%s", out)
	}
	if strings.Contains(wtInject(t, ctx), "【Word 页面结构】") {
		t.Fatalf("没有页面族时注入块不该出现页面结构一节")
	}
}
