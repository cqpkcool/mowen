package handler

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc"
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
	"github.com/mowen/mowen-go/src/internal/wordproc"
	wspi "github.com/mowen/mowen-go/src/internal/wordproc/spi"
	"github.com/xuri/excelize/v2"
)

// 文档预览这一族的判据。
//
// 两条端点各自要钉的东西不一样：files/pdf 只该做「是 PDF 就原样吐字节」，
// files/doc 只该做「docproc 读得出的就递出 Markdown，读不出的明说不能」——
// 两边都不许再起外部程序（这条由 TestNoExternalConverterRemainsInSource 兜底）。
//
// 夹具一律由被链自己的写出侧现造（docx 走 docproc 的 Write，xlsx 走 excelize），
// 手抄一份 OOXML 只能测到我抄的那一小截。
//
// pptx 是唯一没有写出侧的那一条（docproc 的 Write 明写 UnsupportedCap：新建一份能开的演示文稿
// 要母版/版式/主题三件套底包，本机没有 PowerPoint 验收不了）。所以这一族在本层只钉路由与
// 错误映射（拿一份坏包，看它落进哪一条分支），几何与样式那一份判据住在 slideproc 自己的台账里。

// docxIn 用 docproc 的新建侧造一份真 docx（写出侧只支持 docx，这条链正好自证往返）。
func docxIn(t *testing.T, work, name, md string) string {
	t.Helper()
	path := filepath.Join(work, name)
	if err := docproc.Default().Write(md, path, dpi.WriteOptions{}); err != nil {
		t.Fatalf("造 docx 夹具失败：%v", err)
	}
	return path
}

// xlsxIn 用 excelize 现造一份真 xlsx（包结构由它按真实形状写出）。
func xlsxIn(t *testing.T, work, name string, build func(f *excelize.File)) string {
	t.Helper()
	f := excelize.NewFile()
	defer f.Close()
	build(f)
	path := filepath.Join(work, name)
	if err := f.SaveAs(path); err != nil {
		t.Fatalf("造 xlsx 夹具失败：%v", err)
	}
	return path
}

// docPdfRec 直接调用 filesPdf 并回传响应记录器（用于校验二进制 PDF 响应）。
func docPdfRec(t *testing.T, wh *WorkerHandler, query string) *httptest.ResponseRecorder {
	t.Helper()
	full := "/api/ai/workers/:id/files/pdf" + query
	r := httptest.NewRequest(http.MethodGet, full, nil)
	rec := httptest.NewRecorder()
	c := services.NewCtx(rec, r, "/api/ai/workers/:id/files/pdf", map[string]string{"id": "w1"})
	fh := NewFileHandler(wh)
	if err := fh.filesPdf(c); err != nil {
		t.Fatalf("filesPdf 不应返回 err：%v", err)
	}
	return rec
}

// TestFilesPdfPDFPassThrough 已是 PDF：原样流式返回，Content-Type 正确。
func TestFilesPdfPDFPassThrough(t *testing.T) {
	h, work := newSnapTestHandler(t)
	body := []byte("%PDF-1.4\n1 0 obj<<>>endobj\ntrailer<<>>\n%%EOF\n")
	src := filepath.Join(work, "plain.pdf")
	if err := os.WriteFile(src, body, 0o644); err != nil {
		t.Fatal(err)
	}
	rec := docPdfRec(t, h, "?path=plain.pdf")
	if rec.Code != 200 {
		t.Fatalf("应 200，实际 %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/pdf") {
		t.Fatalf("Content-Type 应为 application/pdf，实际 %q", ct)
	}
	if !bytes.Equal(rec.Body.Bytes(), body) {
		t.Fatalf("PDF 应原样透传")
	}
}

// TestFilesPdfRejectsOfficeDoc PDF 端点收到 Office 文档必须回 400，且话里指给出 Markdown 的那条路。
// 这条同时杀「把转换塞回 filesPdf」的改法：以前它在这儿起外部程序，现在它只认 PDF。
func TestFilesPdfRejectsOfficeDoc(t *testing.T) {
	h, work := newSnapTestHandler(t)
	docxIn(t, work, "a.docx", "# 标题\n\n一段话。\n")
	st, _, msg, _ := callGET(t, NewFileHandler(h).filesPdf, "?path=a.docx")
	if st != 400 {
		t.Fatalf("PDF 端点收到 docx 应 400，实际 %d %q", st, msg)
	}
	if !strings.Contains(msg, "files/doc") {
		t.Fatalf("拒绝语必须指出该走 files/doc，实际：%q", msg)
	}
}

// TestFilesPdfNotFound 不存在 / 越权路径必须 404。
func TestFilesPdfNotFound(t *testing.T) {
	h, _ := newSnapTestHandler(t)
	st, code, _, _ := callGET(t, NewFileHandler(h).filesPdf, "?path=ghost.pdf")
	if st != 404 {
		t.Fatalf("不存在文件应 404，实际 %d %q", st, code)
	}
}

// TestFilesDocReadsDocx docx → Markdown：成功、引擎记账、正文真的读到了内容。
func TestFilesDocReadsDocx(t *testing.T) {
	h, work := newSnapTestHandler(t)
	docxIn(t, work, "note.docx", "# 季度小结\n\n这是**加粗**的一段正文。\n")
	st, code, msg, data := callGET(t, NewFileHandler(h).filesDoc, "?path=note.docx")
	mustOK(t, st, code, msg, data)
	md, _ := data["markdown"].(string)
	if !strings.Contains(md, "季度小结") || !strings.Contains(md, "这是") {
		t.Fatalf("Markdown 没带出文档内容：%q", md)
	}
	if eng, _ := data["engine"].(string); eng != "native-docx" {
		t.Fatalf("engine 应为 native-docx（回退链必须记账），实际 %q", eng)
	}
	// 预览不许带锚点：<!--p:12--> 会被前端 md() 当 HTML 原样吐到用户眼前。
	if strings.Contains(md, "<!--p:") {
		t.Fatalf("预览里出现了段落锚点注释，说明读取开了 Anchors：%q", md)
	}
	if rel, _ := data["path"].(string); rel != "note.docx" {
		t.Fatalf("path 应为相对工作区路径，实际 %q", rel)
	}
}

// TestFilesDocReadsXlsxAndSurfacesWarnings xlsx 读成网格，且 warnings 必须原样递到前端。
//
// 夹具用「含公式的工作表」触发一条真 warning（与 impl 层同一条配方），而不是人造文案：
// 判据打在「字段真的从 DocMeta 接出来」上 —— 漏接就是空数组，直接红。
func TestFilesDocReadsXlsxAndSurfacesWarnings(t *testing.T) {
	h, work := newSnapTestHandler(t)
	xlsxIn(t, work, "grid.xlsx", func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", "销售额"); err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellValue("Sheet1", "B1", 128); err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellFormula("Sheet1", "B2", "SUM(B1:B1)"); err != nil {
			t.Fatal(err)
		}
	})
	st, code, msg, data := callGET(t, NewFileHandler(h).filesDoc, "?path=grid.xlsx")
	mustOK(t, st, code, msg, data)
	md, _ := data["markdown"].(string)
	if !strings.Contains(md, "销售额") || !strings.Contains(md, "128") {
		t.Fatalf("网格里没带出单元格内容：%q", md)
	}
	warns, ok := data["warnings"].([]any)
	if !ok || len(warns) == 0 {
		t.Fatalf("warnings 必须递出（doc_read 同一口径），实际 %#v", data["warnings"])
	}
	joined := ""
	for _, w := range warns {
		joined += toStringOf(w) + "\n"
	}
	if !strings.Contains(joined, "公式") {
		t.Fatalf("含公式那条 warning 没到前端：%q", joined)
	}
}

// toStringOf 把 JSON 反序列化出来的数组元素转成字符串（warnings 是 []string，过一遍 JSON 变 []any）。
func toStringOf(v any) string {
	s, _ := v.(string)
	return s
}

// TestFilesDocRejectsLegacyFormats 纯 Go 读不了的格式必须 400 明说，而不是 500 或空内容。
//
// 这是「砍掉 LibreOffice」那条裁定的落地：OpenDocument 与 .rtf 从此没有读者，
// 用户看到的是一句人话，不是一个转不出来再等九十年的黑盒。
// .doc 不在这份清单里：它有读者了（docproc/docbin），所以它过的是下面那条闸。
func TestFilesDocRejectsLegacyFormats(t *testing.T) {
	h, work := newSnapTestHandler(t)
	for _, name := range []string{"old.ppt", "old.xls", "text.rtf", "doc.odt", "sheet.ods", "deck.odp"} {
		src := filepath.Join(work, name)
		if err := os.WriteFile(src, []byte("不是真文档，只验扩展名那道闸"), 0o644); err != nil {
			t.Fatal(err)
		}
		st, code, msg, _ := callGET(t, NewFileHandler(h).filesDoc, "?path="+name)
		if st != 400 {
			t.Errorf("%s：不支持的格式应 400，实际 %d %q", name, st, code)
			continue
		}
		if !strings.Contains(msg, "不支持") {
			t.Errorf("%s：拒绝语要含「不支持」，实际 %q", name, msg)
		}
	}
}

// TestFilesDocUnreadableSaysWhy .doc 有读者，于是一份**假冒 .doc**（扩展名对、内容不是复合文件）
// 走的是「读不动」那一路，与假冒的 .docx 完全同形：解析失败的文案必须原样递出来。
//
// 为什么值得单钉一条：这一族以前根本没有读者，任何 .doc 都停在扩展名闸上回「不支持」。
// 现在硬回「不支持」是**假话**（同一份文件在 doc_read 里读得动），而把原因吞掉、
// 只回一句内部错误，用户就分不清「文件坏了」与「我们不支持」。
func TestFilesDocUnreadableSaysWhy(t *testing.T) {
	h, work := newSnapTestHandler(t)
	src := filepath.Join(work, "fake.doc")
	if err := os.WriteFile(src, []byte("这不是 OLE2 复合文件，只是一段顶着 .doc 的文字"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, _, msg, _ := callGET(t, NewFileHandler(h).filesDoc, "?path=fake.doc")
	if st == 400 && strings.Contains(msg, "不支持") {
		t.Fatalf(".doc 已有读者，不该回「不支持」：%d %q", st, msg)
	}
	if !strings.Contains(msg, "复合文件") {
		t.Errorf("拒绝语要说清读不出来的原因（哪一步读不下去），实际 %q", msg)
	}
}

// TestFilesDocNotFound 不存在的文件 404（与 filesPdf 同一套存在性判据）。
func TestFilesDocNotFound(t *testing.T) {
	h, _ := newSnapTestHandler(t)
	st, code, _, _ := callGET(t, NewFileHandler(h).filesDoc, "?path=ghost.docx")
	if st != 404 {
		t.Fatalf("不存在文件应 404，实际 %d %q", st, code)
	}
}

// TestFilesDocOversizedRejected 超体积闸必须 400 并说明上限：解析整包比读文本更吃内存。
func TestFilesDocOversizedRejected(t *testing.T) {
	h, work := newSnapTestHandler(t)
	src := filepath.Join(work, "huge.docx")
	f, err := os.Create(src)
	if err != nil {
		t.Fatal(err)
	}
	if _, e := f.Write(bytes.Repeat([]byte("a"), maxFileReadBytes+1)); e != nil {
		t.Fatal(e)
	}
	_ = f.Close()
	st, _, msg, _ := callGET(t, NewFileHandler(h).filesDoc, "?path=huge.docx")
	if st != 400 {
		t.Fatalf("超限文档应 400，实际 %d %q", st, msg)
	}
	if !strings.Contains(msg, "文档过大") {
		t.Fatalf("超限应说「文档过大」，实际 %q", msg)
	}
}

// TestFilesDocDirectoryRejected 路径指到目录上必须 404，不能把目录当文件去解析。
func TestFilesDocDirectoryRejected(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if err := os.MkdirAll(filepath.Join(work, "adocx.docx"), 0o755); err != nil {
		t.Fatal(err)
	}
	st, code, _, _ := callGET(t, NewFileHandler(h).filesDoc, "?path=adocx.docx")
	if st != 404 {
		t.Fatalf("目录应 404，实际 %d %q", st, code)
	}
}

// ───────────────────────── files/doc-layout：版式 HTML ─────────────────────────
//
// 这一族钉的是「word_format / word_typeset 改完的东西，预览页真的能看见」——
// 那条裁定（属性级：写进 OOXML，Word 里真的变）到此才有可核对的出口：
// 只测 OOXML 字节的话，属性写对了但预览没画出来，用户照样看不见任何变化。

// wpStr/wpFlt 指针字段的小夹具：nil 与「设为 0」在这族里是两个形状，所以构造侧也只能给指针。
func wpStr(s string) *string   { return &s }
func wpFlt(v float64) *float64 { return &v }

// TestFilesDocLayoutShowsFormatToolChange 用 wordproc 的 Format 真的改一处格式，再从端点里把它读回来。
// 这条同时兜住两个断口：端点没接上版式渲染（回空 html），以及渲染画的是另一份读数（字号没落地）。
func TestFilesDocLayoutShowsFormatToolChange(t *testing.T) {
	h, work := newSnapTestHandler(t)
	name := "layout.docx"
	docxIn(t, work, name, "# 标题\n\n正文要改这一段的字号与对齐。\n")
	rep, err := wordproc.Default().Format(filepath.Join(work, name), &wspi.FormatRequest{
		Paras: []wspi.ParaEdit{{Anchor: "p:1", Patch: wspi.ParaPatch{Align: wpStr("center")}}},
		Chars: []wspi.CharEdit{{Anchor: "p:1", Patch: wspi.CharPatch{SizePt: wpFlt(16)}}},
	})
	if err != nil {
		t.Fatalf("wordproc Format 失败：%v", err)
	}
	// 改动本身要先落地：锚点写错时 Format 是「记一条 skipped、文件不动」，
	// 只往下端点就会变成「预览里没找到字号」——那条红查的是错的东西。
	if len(rep.Applied) != 2 || len(rep.Skipped) != 0 {
		t.Fatalf("夹具的两次改动必须都落地，实际 applied=%d skipped=%d：%+v",
			len(rep.Applied), len(rep.Skipped), rep.Skipped)
	}
	st, code, msg, data := callGET(t, NewFileHandler(h).filesDocLayout, "?path="+name)
	mustOK(t, st, code, msg, data)
	html, _ := data["html"].(string)
	for _, needle := range []string{"font-size:16pt", "text-align:center", "正文要改这一段的字号与对齐"} {
		if !strings.Contains(html, needle) {
			t.Errorf("版式 HTML 里没有 %s：改过的属性必须画出来，否则预览页看不见工具的效果\n%s", needle, html)
		}
	}
}

// TestFilesDocLayoutCarriesPageGeometry 页面尺寸与页边距必须是读数原样落地的磅值，
// 而不是浏览器给 <div> 的默认形状——这条量的是「版式」那格相对 Markdown 多出来的信息。
func TestFilesDocLayoutCarriesPageGeometry(t *testing.T) {
	h, work := newSnapTestHandler(t)
	docxIn(t, work, "geo.docx", "# 标题\n\n一段。\n")
	st, code, msg, data := callGET(t, NewFileHandler(h).filesDocLayout, "?path=geo.docx")
	mustOK(t, st, code, msg, data)
	html, _ := data["html"].(string)
	for _, needle := range []string{`<section class="wp-sec"`, "width:595.3pt", "padding-top:72pt"} {
		if !strings.Contains(html, needle) {
			t.Errorf("版式 HTML 里没有 %s：页面几何没从读数落地\n%s", needle, html)
		}
	}
	if n, _ := data["sections"].(float64); n != 1 {
		t.Fatalf("sections 应为 1，实际 %#v", data["sections"])
	}
}

// TestFilesDocLayoutCarriesParaStyleList 「段落样式」那一枚下拉的两个前提得在端点上成立：
// 清单里有**名字**（中文模板的 id 是 a3/1 这种代号，只有代号的下拉用户读不懂），
// 且纸面上每段现在套着的那条样式都在清单里（不在就回显不了当前值，看着像「这段没样式」）。
//
// 悬空引用（段落指了样式表里没有的那条）不在这一条的账里：那由读数的警告点名，
// 而这份夹具是自家写出侧产的，不产悬空。
func TestFilesDocLayoutCarriesParaStyleList(t *testing.T) {
	h, work := newSnapTestHandler(t)
	docxIn(t, work, "styles.docx", "# 标题\n\n一段。\n")
	st, code, msg, data := callGET(t, NewFileHandler(h).filesDocLayout, "?path=styles.docx")
	mustOK(t, st, code, msg, data)
	list, ok := data["paraStyles"].([]any)
	if !ok || len(list) == 0 {
		t.Fatalf("paraStyles 必须是一串非空对象，实得 %#v", data["paraStyles"])
	}
	named := 0
	distinct := 0
	ids := map[string]bool{}
	for _, e := range list {
		o, ok := e.(map[string]any)
		if !ok {
			t.Fatalf("清单项应该是对象，实得 %#v", e)
		}
		id, _ := o["id"].(string)
		if id == "" {
			t.Fatalf("清单项缺 id：%#v", o)
		}
		if _, has := o["name"]; !has {
			t.Fatalf("清单项 %s 没有 name 这个键：%#v", id, o)
		}
		if _, has := o["default"]; !has {
			t.Fatalf("清单项 %s 没有 default 这个键：%#v", id, o)
		}
		if n, _ := o["name"].(string); n != "" {
			named++
			// 「有名字」证不了名字来自 w:name：把 id 当名字发照样每非空。
			// 只有 name 与 id **不同**那一条才是「读到了 w:name」的证据——夹具里
			// SourceCode 那条写的就是 <w:name w:val="Source Code"/>。
			if n != id {
				distinct++
			}
		}
		ids[id] = true
	}
	if named == 0 {
		t.Error("清单里一条名字都没有：w:name 没跟着递出来，下拉只会显示 a3/1 这种代号")
	}
	if distinct == 0 {
		t.Error("清单里没有一条 name 与 id 不同：那一列发的是 id 本身，中文模板的下拉读出的是代号")
	}
	html, _ := data["html"].(string)
	for _, m := range regexp.MustCompile(`data-style="([^"]+)"`).FindAllStringSubmatch(html, -1) {
		if !ids[m[1]] {
			t.Errorf("纸面上有段落套着样式 %s，而清单里没有它：那一枚下拉回显不了当前值", m[1])
		}
	}
}

// TestFilesDocLayoutDrawsTableAndLink 表格与超链接要在版式那格真的画出来，不是摊成段落。
//
// 夹具仍然只走 docproc 的写出侧：那里就写着 <w:tbl>/<w:tblGrid>/<w:tblHeader> 与
// TargetMode="External" 的 hyperlink 关系，手抄一份 OOXML 只能测到我抄的那一小截。
//
// 图片不在这一族：docx 的写出侧根本不落媒体 part（docx_write.go 的 textRunStyled 明确
// 只写「[图片：xxx]」占位文本），端点这层拿不到真字节。那条链由
// internal/wordproc/impl/docx_objects_test.go 用同一份包结构（含真 PNG part）从读侧自证。
//
// 这张表现在**带线**：doc_write 在每张表上写六条 w:tblBorders（缺陷 A 的修法），于是预览里
// 必须画出从文件读来的实线。预览自身那条虚线框只在「一条线都没读到」时才出现，
// 那一条由 internal/wordproc/impl 的 TestMeasureTableWithoutBordersGetsHairline 自证，不在这一格。
func TestFilesDocLayoutDrawsTableAndLink(t *testing.T) {
	h, work := newSnapTestHandler(t)
	docxIn(t, work, "tbl.docx", "# 标题\n\n"+
		"| 名称 | 数量 |\n| --- | --- |\n| 苹果 | 3 |\n\n"+
		"参考 [官方文档](https://example.com/docs)。\n")
	st, code, msg, data := callGET(t, NewFileHandler(h).filesDocLayout, "?path=tbl.docx")
	mustOK(t, st, code, msg, data)
	html, _ := data["html"].(string)
	for _, needle := range []string{
		`<table class="wp-tbl"`,
		`<colgroup>`,
		`<tr data-header="1">`,
		"border-top:1px solid",
		"苹果",
		`<a href="https://example.com/docs" target="_blank" rel="noopener noreferrer">`,
	} {
		if !strings.Contains(html, needle) {
			t.Errorf("版式 HTML 里没有 %s：表格与链接必须画成结构与可点锚，不能退回摊开的段落\n%s", needle, html)
		}
	}
	// 格子数按 2 行 × 2 列点死：摊开成段落是 0，重复画一张是 8。
	// 颜色不写进 needle——那枚色值住在 wordproc/impl 里，抄到这里就等于第二份出处。
	// 反面对照：虚线框一出现就说明读侧没看见文件里的线、预览自己补了假线——那正是缺陷 A 的形状。
	if strings.Contains(html, "1px dashed ") {
		t.Errorf("版式 HTML 里是预览自补的虚线框，不是文件里的真线：Word 与预览又各执一词\n%s", html)
	}
	if n := strings.Count(html, "<td"); n != 4 {
		t.Fatalf("<td> 应为 4 枚（2×2 网格），实际 %d\n%s", n, html)
	}
	// 链接的 href 只能来自关系表；正文里那条 Markdown 源串不该漏进版式。
	if strings.Contains(html, "](") {
		t.Fatalf("版式 HTML 里还剩 Markdown 链接源串：%s", html)
	}
}

// TestFilesDocLayoutSurfacesTruncation 段落上限那条警告必须原样到前端。
// 夹具现造 801 段，逼出实现里那句「从锚点 X 起未画进本版式」；漏接 warnings 就是空数组，直接红。
func TestFilesDocLayoutSurfacesTruncation(t *testing.T) {
	h, work := newSnapTestHandler(t)
	var b strings.Builder
	b.WriteString("# 标题\n\n")
	for i := 1; i <= 801; i++ {
		b.WriteString("第" + strconv.Itoa(i) + "段正文。\n\n")
	}
	docxIn(t, work, "long.docx", b.String())
	st, code, msg, data := callGET(t, NewFileHandler(h).filesDocLayout, "?path=long.docx")
	mustOK(t, st, code, msg, data)
	warns, ok := data["warnings"].([]any)
	if !ok || len(warns) == 0 {
		t.Fatalf("超限必须递出 warnings，实际 %#v", data["warnings"])
	}
	joined := ""
	for _, w := range warns {
		joined += toStringOf(w) + "\n"
	}
	if !strings.Contains(joined, "未画进本版式") {
		t.Fatalf("截断那条警告没到前端：%q", joined)
	}
	if blocks, _ := data["blocks"].(float64); blocks > float64(wspi.DefaultRenderMax) {
		t.Fatalf("blocks=%v 超过上限 %d：这道体积闸没生效", blocks, wspi.DefaultRenderMax)
	}
}

// TestFilesDocLayoutRejectsFormatWithNoReader .doc / .xls / .ppt 在这一格没有读者：
// 拒绝语必须把每一位读者**实际吃的扩展名**都列出来（用户要的是「换成哪一种能看」），
// 并且不许再写「只支持 docx」。Excel 那一族要五形一次报全：只报 .xlsx 时，手里那份 .xlsm
// 会照着文案再另存一遍，而它本来点开就能看。
//
// 这条拦的是路由表失灵那一族：某一条 owns 摘掉之后，那个扩展名会走到这里被当成没人管，
// 症状是「后端有读者能画、前端那一格却永远开不出来」——而它回的是 400，看着像正常拒绝。
func TestFilesDocLayoutRejectsFormatWithNoReader(t *testing.T) {
	h, work := newSnapTestHandler(t)
	for _, name := range []string{"old.doc", "old.xls", "old.ppt", "page.pdf", "readme.txt"} {
		src := filepath.Join(work, name)
		if err := os.WriteFile(src, []byte("不是真文档，只验路由表那三条例外的例外"), 0o644); err != nil {
			t.Fatal(err)
		}
		st, _, msg, _ := callGET(t, NewFileHandler(h).filesDocLayout, "?path="+name)
		if st != 400 {
			t.Errorf("%s：没有读者的扩展名应 400，实际 %d %q", name, st, msg)
			continue
		}
		for _, want := range []string{".docx", ".xlsx", ".xlsm", ".xlt", ".xltm", ".xlam", ".pptx"} {
			if !strings.Contains(msg, want) {
				t.Errorf("%s：拒绝语必须列出每一位读者实际吃的扩展名（缺 %s），实际 %q", name, want, msg)
			}
		}
		if !strings.Contains(msg, name[strings.LastIndex(name, "."):]) {
			t.Errorf("%s：拒绝语要点名被拒的那个扩展名，实际 %q", name, msg)
		}
	}
	// 正对照：有读者的扩展名都不能落进这句拒绝里。
	// 没有这一条，路由表整体失灵（三条 owns 全假）时上面那一圈照样全绿。
	docxIn(t, work, "ok.docx", "# 标题\n\n正文。\n")
	xlsxIn(t, work, "ok.xlsx", func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", "值"); err != nil {
			t.Fatal(err)
		}
	})
	// 另外四形用的是同一份字节：它们是同一套 OOXML 包，只差 [Content_Types] 的声明，
	// 而读侧不看那枚声明。拿 .xlsx 的字节换个名，量的正是「路由与读者有没有按扩展名分叉」。
	xb, rerr := os.ReadFile(filepath.Join(work, "ok.xlsx"))
	if rerr != nil {
		t.Fatal(rerr)
	}
	for _, name := range []string{"ok.xlsm", "ok.xlt", "ok.xltm", "ok.xlam"} {
		if werr := os.WriteFile(filepath.Join(work, name), xb, 0o644); werr != nil {
			t.Fatal(werr)
		}
	}
	for _, name := range []string{"ok.docx", "ok.xlsx", "ok.xlsm", "ok.xlt", "ok.xltm", "ok.xlam"} {
		st, _, msg, data := callGET(t, NewFileHandler(h).filesDocLayout, "?path="+name)
		if st != 200 {
			t.Errorf("%s：这一条该有读者，实际 %d %q", name, st, msg)
			continue
		}
		if strings.HasPrefix(name, "ok.doc") {
			continue // docx 那一族的 kind 由 wordproc 报，不是这一格的判据
		}
		// Excel 五形的 kind 必须都是 xlsx：前端按 kind 选渲染器，而五形共用 xlsx 那一行
		// （08e 的 LAYOUT_EXT_KIND）。发一枚新 kind 出去，症状是前端那句
		// 「kind 认不出来」的兜底真的被触发，而不是它想防的那种漂移。
		if k := toStringOf(data["kind"]); k != "xlsx" {
			t.Errorf("%s：kind=%q，五形必须都报 xlsx（前端那张渲染器表的键就是它）", name, k)
		}
		// 纸上还得真有那格「值」：只比 kind 与状态码的话，「路由通了但画出一张空表」这一族
		// 是绿的——而那恰好是换错读者时页面上唯一的症状。
		if hb := toStringOf(data["html"]); !strings.Contains(hb, "值") {
			t.Errorf("%s：版式响应里没画上那格「值」（开出来了却是一张空表，html 长 %d 字节）", name, len(hb))
		}
	}
}

// TestLayoutKindRoutesByExtension 版式那格的三个读者各自接住自己那几枚扩展名，其余一律不接。
//
// 为什么钉这张表：路由是 handler 这一层唯一的职责，画得好不好归各包自己的判据。
// 表上少一条的代价不是报错，而是那一格开不出来还回一句看着正常的 400。
func TestLayoutKindRoutesByExtension(t *testing.T) {
	cases := []struct {
		name string
		want string
	}{
		{"a.docx", "docx"},
		{"A.DOCX", "docx"}, // 大小写：扩展名一律折叠后再比，不然资源管理器里的 .DOCX 开不出
		{"a.xlsx", "xlsx"}, {"A.XLSX", "xlsx"},
		// 新版 Excel 的另外四形：同一套包，必须落到 xlsx 那一位读者身上。
		// 这四条钉的是 handler 这一格，不是 sheetproc 自己的清单——两处分叉的形状是
		// 「包说自己认得，路由却不给它派活」，症状是点开一句 400。
		{"a.xlsm", "xlsx"}, {"A.XLSM", "xlsx"},
		{"a.xlt", "xlsx"}, {"a.xltm", "xlsx"}, {"a.xlam", "xlsx"},
		{"a.pptx", "pptx"}, {"A.PPTX", "pptx"},
		{"a.doc", ""}, {"a.xls", ""}, {"a.ppt", ""}, {"a.odt", ""},
		{"a.pdf", ""}, {"a.txt", ""}, {"noext", ""}, {"", ""},
	}
	for _, c := range cases {
		if got := layoutKind(filepath.Join("workspace", c.name)); got != c.want {
			t.Errorf("layoutKind(%q)=%q，期望 %q", c.name, got, c.want)
		}
	}
	// 正对照：表上就是三条，一条不多一条不少。少了这一句，上面那一圈可能只是因为
	// 表被清空而全绿（空表上每个 want 都恰好像「不该有读者」）。
	if len(layoutReaders) != 3 {
		t.Fatalf("路由表有 %d 条，期望 3 条：%v", len(layoutReaders), layoutReaders)
	}
	seen := map[string]bool{}
	for _, r := range layoutReaders {
		if r.owns == nil {
			t.Fatalf("路由表条目 %s 没有 owns", r.kind)
		}
		seen[r.kind] = true
	}
	for _, k := range []string{"docx", "xlsx", "pptx"} {
		if !seen[k] {
			t.Errorf("路由表缺 %s 那一条", k)
		}
	}
}

// TestLayoutKindDocxEntryFollowsRegistry docx 那一条判据来自 wordproc 的注册表，不是本地清单：
// 注册表此刻接哪个扩展名，这一格就接哪个。.doc 在这儿必须与注册表同拒——
// 它在 docproc 那边能读正文，在本格没有版式读者，两边各抄一份清单迟早分叉。
func TestLayoutKindDocxEntryFollowsRegistry(t *testing.T) {
	for _, name := range []string{"a.docx", "a.doc", "a.rtf", "a.xlsx"} {
		p := filepath.Join("workspace", name)
		regOk := wordproc.Default().Supported(p) == nil
		if got := layoutKind(p) == "docx"; got != regOk {
			t.Errorf("%s：路由说 %v 而 wordproc 注册表说 %v（这一条必须同源）", name, got, regOk)
		}
	}
}

// TestFilesDocLayoutDrawsGridForXlsx xlsx 走 sheetproc：kind、网格 HTML 与每张表的概况都要出去，
// 且不带 docx 那一族的字段（paraStyles / canUndo / canRedo 是改版式那一路的，网格这一格没有写侧）。
func TestFilesDocLayoutDrawsGridForXlsx(t *testing.T) {
	h, work := newSnapTestHandler(t)
	xlsxIn(t, work, "grid.xlsx", func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", "甲"); err != nil {
			t.Fatal(err)
		}
		if _, err := f.NewSheet("第二张"); err != nil {
			t.Fatal(err)
		}
	})
	st, code, msg, data := callGET(t, NewFileHandler(h).filesDocLayout, "?path=grid.xlsx")
	mustOK(t, st, code, msg, data)
	if got := toStringOf(data["kind"]); got != "xlsx" {
		t.Fatalf("kind=%q，期望 xlsx（前端按它选渲染器）", got)
	}
	html, _ := data["html"].(string)
	if !strings.Contains(html, "<table") || !strings.Contains(html, "甲") {
		t.Fatalf("xlsx 的版式 HTML 里没有网格或没有那个值：\n%s", html)
	}
	rows, ok := data["sheets"].([]any)
	if !ok || len(rows) != 2 {
		t.Fatalf("sheets 应为两张表的清单，实际 %#v", data["sheets"])
	}
	first, ok := rows[0].(map[string]any)
	if !ok {
		t.Fatalf("sheets 的元素不是对象：%#v", rows[0])
	}
	if got := toStringOf(first["name"]); got != "Sheet1" {
		t.Errorf("第一张表名=%q，期望 Sheet1", got)
	}
	if n, _ := first["rows"].(float64); n < 1 {
		t.Errorf("rows=%v，画出来的行数至少要有 1（A1 写了值）", first["rows"])
	}
	// 每条字段都在，缺一个前端就少一句能说的话（truncRow 决定「自第 N 行起没画」那句画不画得出）。
	for _, k := range []string{"name", "rows", "cols", "hidden", "frozen", "frozenAnchor", "truncated", "truncRow", "truncCol"} {
		if _, has := first[k]; !has {
			t.Errorf("sheets 的元素缺字段 %s：%v", k, first)
		}
	}
	for _, gone := range []string{"paraStyles", "blocks", "sections"} {
		if _, has := data[gone]; has {
			t.Errorf("xlsx 的响应里出现了 docx 那一族的字段 %s：前端会照着它挂 Word 那排工具栏", gone)
		}
	}
	// 写侧那三枚读数**三条分支都要有**（2026-11-02 起）：快照是整个文件的字节，
	// xlsx 改一格同样撤得回来；少这一句的症状是「改完了，而撤销钮灰着，退路其实就在盘上」。
	for _, k := range []string{"canUndo", "canRedo", "canPatch"} {
		if _, has := data[k].(bool); !has {
			t.Errorf("xlsx 的信封缺写侧读数 %s（或它不是布尔）：%#v", k, data[k])
		}
	}
	if data["canPatch"] != true {
		t.Errorf("canPatch=%#v，期望 true：OOXML 的 .xlsx 在 docproc 的 CapPatch 那格里有引擎，"+
			"前端按这一枚决定公式栏能不能打字", data["canPatch"])
	}
	if _, has := data["cells"]; !has {
		t.Error("响应里没有 cells（画了多少格的读数）")
	}
}

// TestFilesDocLayoutDeckBranchIsSlideproc .pptx 递给 slideproc 那一条分支：
// 打不开时的拒绝语必须出自那一条分支（「幻灯片」），不能是 docx 那句，也不能是「没有读者」那句。
//
// 为什么拿一份坏包来测这一格：本文件的夹具规则是「由被链自己的写出侧现造」，
// 而 pptx 没有写出侧（docproc 的 Write 明写 UnsupportedCap）。手抄一份 PresentationML
// 只能测到手抄的那一小截，还会与读侧共享同一个误读——所以这里只钉路由与错误映射，
// 几何与样式那一份判据在 slideproc 自己的台账里（它那边有完整的包夹具）。
func TestFilesDocLayoutDeckBranchIsSlideproc(t *testing.T) {
	h, work := newSnapTestHandler(t)
	src := filepath.Join(work, "broken.pptx")
	if err := os.WriteFile(src, []byte("这不是一个 zip 包"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, _, msg, _ := callGET(t, NewFileHandler(h).filesDocLayout, "?path=broken.pptx")
	if st != 400 {
		t.Fatalf("坏包应 400（用户能修的事实，不是 500），实际 %d %q", st, msg)
	}
	if !strings.Contains(msg, "幻灯片") {
		t.Errorf("拒绝语没出自 pptx 那一条分支：%q", msg)
	}
	if strings.Contains(msg, "没有版式读数") {
		t.Errorf("pptx 被当成没有读者的扩展名拒了（路由表掉了一条）：%q", msg)
	}
	// 正对照：同一份坏字节改成 .docx 名字，必须走另一条分支、报另一句话。
	// 没有这一条，「三条分支共用一句拒绝语」那种写坏在这里看不出来。
	docSrc := filepath.Join(work, "broken.docx")
	if err := os.WriteFile(docSrc, []byte("这不是一个 zip 包"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, docMsg, _ := callGET(t, NewFileHandler(h).filesDocLayout, "?path=broken.docx"); strings.Contains(docMsg, "幻灯片") {
		t.Errorf("docx 那条分支报了幻灯片那句话：%q", docMsg)
	}
}

// TestFilesDocLayoutKindOnDocx docx 那一条也带 kind：前端按 kind 选渲染器，
// 三条分支的信封必须同形（kind / path / html / warnings 四键齐全）。
func TestFilesDocLayoutKindOnDocx(t *testing.T) {
	h, work := newSnapTestHandler(t)
	docxIn(t, work, "note.docx", "# 标题\n\n正文一段。\n")
	st, code, msg, data := callGET(t, NewFileHandler(h).filesDocLayout, "?path=note.docx")
	mustOK(t, st, code, msg, data)
	if got := toStringOf(data["kind"]); got != "docx" {
		t.Errorf("kind=%q，期望 docx", got)
	}
	for _, k := range []string{"path", "html", "warnings"} {
		if _, has := data[k]; !has {
			t.Errorf("共用信封缺字段 %s", k)
		}
	}
}

// TestFilesDocLayoutNotFoundAndOversized 与 files/doc 同一套存在性与体积闸：
// 两条端点各自的判据一旦分叉，症状是「同一个文件，文字能开、版式报 500」。
func TestFilesDocLayoutNotFoundAndOversized(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if st, _, msg, _ := callGET(t, NewFileHandler(h).filesDocLayout, "?path=ghost.docx"); st != 404 {
		t.Fatalf("不存在应 404，实际 %d %q", st, msg)
	}
	src := filepath.Join(work, "big.docx")
	f, err := os.Create(src)
	if err != nil {
		t.Fatal(err)
	}
	if _, e := f.Write(bytes.Repeat([]byte("a"), maxFileReadBytes+1)); e != nil {
		t.Fatal(e)
	}
	_ = f.Close()
	st, _, msg, _ := callGET(t, NewFileHandler(h).filesDocLayout, "?path=big.docx")
	if st != 400 {
		t.Fatalf("超限应 400，实际 %d %q", st, msg)
	}
	if !strings.Contains(msg, "版式") {
		t.Fatalf("超限拒绝语要指明是版式预览，实际 %q", msg)
	}
}

// loNeedle 外部转换器的全部称呼形状：程序名、转换工具、以及本仓曾经用过的环境变量旋钮。
var loNeedle = regexp.MustCompile(`(?i)soffice|libreoffice|unoconv|UNO_BRIDGE|MOWEN_LIBREOFFICE_BIN`)

// TestNoExternalConverterRemainsInSource 预览这一族不得再依赖任何外部程序。
//
// 为什么值得钉一条文本围栏：LibreOffice 那族退场后，「补个兜底把 .doc 也转出来」看起来
// 只是加十几行，实际把整台服务端的外部程序前置条件（路径探测、画像锁、超时、pdfcache）
// 全请回来，而这些在开发机上永远复现不了 —— 只能靠扫源码拦住。
//
// 形状与 noconsole 那本围栏一致：只扫产品码（_test.go 除外——本文件自己就写着那些词），
// 且扫不到东西时必须响（下限闸），否则正则漂了就恒绿。
func TestNoExternalConverterRemainsInSource(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", "..")) // src/
	if err != nil {
		t.Fatalf("算不出源码根：%v", err)
	}
	if fi, e := os.Stat(root); e != nil || !fi.IsDir() {
		t.Fatalf("源码根 %s 不在（扫不到文件时围栏必须响）：%v", root, e)
	}
	var hits []string
	scanned := 0
	err = filepath.Walk(root, func(path string, fi os.FileInfo, e error) error {
		if e != nil {
			return e
		}
		if fi.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		scanned++
		b, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		if loNeedle.MatchString(string(b)) {
			rel, _ := filepath.Rel(root, path)
			for _, ln := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
				if loNeedle.MatchString(ln) {
					hits = append(hits, rel+": "+strings.TrimSpace(ln))
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("扫描失败：%v", err)
	}
	if scanned < 300 {
		t.Fatalf("正对照失败：只扫到 %d 个 .go 文件，目录结构或 walk 变了，这一格量不到东西", scanned)
	}
	// 正则自己的阳性对照：样本必须命中，否则上面的「零命中」可能只是正则漂了。
	if !loNeedle.MatchString(`exec.Command(lo, "--headless", "--convert-to", "pdf") // /usr/bin/soffice`) {
		t.Fatalf("阳性对照失败：loNeedle 匹配不到必然含关键词的样本，这条围栏已经在空转")
	}
	if len(hits) > 0 {
		t.Errorf("预览这一族不许再引外部转换器，但源码里还有 %d 处：%s", len(hits), strings.Join(hits, " | "))
	}
	// 预览端点自己不许起子进程：换任何别的转换器程序也一样拦。
	self, rerr := os.ReadFile(filepath.Join(root, "internal", "web", "handler", "doc_preview.go"))
	if rerr != nil {
		t.Fatalf("读不到 doc_preview.go：%v", rerr)
	}
	for _, ban := range []string{"exec.Command", "os/exec", "pdfcache"} {
		if strings.Contains(string(self), ban) {
			t.Errorf("doc_preview.go 里还有 %s —— 预览链必须是纯进程内调用", ban)
		}
	}
}

// ─────────────────────────────── files/doc-format（版式预览的编辑落盘） ───────────────────────────────
//
// 这条端点把「预览页点一下按钮」接到与 word_format / word_typeset 同一份能力上。
// 判据分三块：真的改了盘（往返），记法错/字段空要当场拒而不是静默成功，
// 以及 .doc 这类无版式的格式要在扩展名闸上就被挡下。

// docFormatPOST 直调 filesDocFormat。
func docFormatPOST(t *testing.T, wh *WorkerHandler, body string) (int, string, string, jsonx.Object) {
	t.Helper()
	return callPOST(t, NewFileHandler(wh).filesDocFormat, body)
}

// TestFilesDocFormatBoldRoundTrip 一次字符格式改动真的落到盘上：读回来的读数里那一段变粗了。
//
// 判据打在「用读数侧再读一遍」上，而不是「响应里 applied 非空」：
// 后者只证明请求被接受了，前者证明文件真的变了——这正是这条端点唯一要保证的事。
func TestFilesDocFormatBoldRoundTrip(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := docxIn(t, work, "fmt.docx", "# 标题\n\n一段正文。\n")
	st, code, msg, data := docFormatPOST(t, h, `{"path":"fmt.docx","chars":[{"anchor":"p:1","char":{"bold":true,"size_pt":14}}]}`)
	mustOK(t, st, code, msg, data)
	if applied, _ := data["applied"].([]any); len(applied) == 0 {
		t.Fatalf("应记下至少一条 applied，实际：%#v", data)
	}
	lay, err := wordproc.Default().Measure(path)
	if err != nil {
		t.Fatalf("复读失败：%v", err)
	}
	found := false
	for _, p := range lay.Paras {
		if p.Anchor == "p:1" {
			for _, r := range p.Runs {
				if r.Bold && r.SizePt == 14 {
					found = true
				}
			}
		}
	}
	if !found {
		t.Fatalf("p:1 应已加粗且 14pt，读数里没看到：%+v", lay.Paras)
	}
}

// TestFilesDocFormatRejectsBadField 字段名写错必须当场 400，而不是「响应看着像成功、文件没变」。
func TestFilesDocFormatRejectsBadField(t *testing.T) {
	h, work := newSnapTestHandler(t)
	docxIn(t, work, "bad.docx", "一段话。\n")
	st, _, msg, _ := docFormatPOST(t, h, `{"path":"bad.docx","chars":[{"anchor":"p:0","char":{"blod":true}}]}`)
	if st != 400 {
		t.Fatalf("写错的字段名应 400，实际 %d %q", st, msg)
	}
	if !strings.Contains(msg, "blod") && !strings.Contains(msg, "bold") {
		t.Fatalf("拒绝语应点名那个写错的字段，实际：%q", msg)
	}
}

// TestFilesDocFormatRejectsEmptyRequest 一个字段都没给必须 400：不能产出一份「时间戳变了、内容没变」的文件。
func TestFilesDocFormatRejectsEmptyRequest(t *testing.T) {
	h, work := newSnapTestHandler(t)
	docxIn(t, work, "empty.docx", "一段话。\n")
	st, _, msg, _ := docFormatPOST(t, h, `{"path":"empty.docx"}`)
	if st != 400 {
		t.Fatalf("空请求应 400，实际 %d %q", st, msg)
	}
}

// TestFilesDocFormatDocRejected .doc 没有可寻址的版式，编辑端点必须在扩展名闸上回 400。
// 这条同时杀「顺手让 .doc 也走 format」的改法：它没有 pPr/sectPr，落了盘就是一份 Word 打不开的文件。
func TestFilesDocFormatDocRejected(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if err := os.WriteFile(filepath.Join(work, "old.doc"), []byte("不是复合文件"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, _, msg, _ := docFormatPOST(t, h, `{"path":"old.doc","chars":[{"anchor":"p:0","char":{"bold":true}}]}`)
	if st != 400 {
		t.Fatalf(".doc 编辑应 400，实际 %d %q", st, msg)
	}
}

// TestFilesDocFormatTypesetPage 页面设置那一路（word_typeset）：改页边距，读数侧能原样读回来。
func TestFilesDocFormatTypesetPage(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := docxIn(t, work, "page.docx", "正文一段。\n")
	st, code, msg, data := docFormatPOST(t, h, `{"path":"page.docx","page":{"margin_left_pt":99}}`)
	mustOK(t, st, code, msg, data)
	lay, err := wordproc.Default().Measure(path)
	if err != nil {
		t.Fatalf("复读失败：%v", err)
	}
	if len(lay.Sections) == 0 || lay.Sections[0].Page.MarginLeftPt != 99 {
		t.Fatalf("左边距应为 99pt，实际 %+v", lay.Sections)
	}
}

// TestFilesDocFormatUndo 撤销：改一步 → 撤一步 → 文件回到改之前。
//
// 判据打在「读数回到原值」上，而不是「响应说 undone」：后者只证明请求被接受，
// 前者证明盘上的字节真回去了——这正是撤销唯一要保证的事。
func TestFilesDocFormatUndo(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := docxIn(t, work, "undo.docx", "一段正文。\n")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	st, code, msg, data := docFormatPOST(t, h, `{"path":"undo.docx","chars":[{"anchor":"p:0","char":{"bold":true,"size_pt":20}}]}`)
	mustOK(t, st, code, msg, data)
	if cu, _ := data["canUndo"].(bool); !cu {
		t.Fatalf("改完应回 canUndo=true（快照已留）")
	}
	changed, _ := os.ReadFile(path)
	if bytes.Equal(before, changed) {
		t.Fatalf("改动没落盘：字节与改前一样")
	}
	st, code, msg, data = docFormatPOST(t, h, `{"path":"undo.docx","undo":true}`)
	mustOK(t, st, code, msg, data)
	if u, _ := data["undone"].(bool); !u {
		t.Fatalf("应回 undone=true")
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatalf("撤销后字节应逐字回到改前")
	}
	// 撤销只留一步：再撤一次必须回 400，而不是重复放同一份快照。
	st, _, _, _ = docFormatPOST(t, h, `{"path":"undo.docx","undo":true}`)
	if st != 400 {
		t.Fatalf("第二次撤销应 400（只留一步），实际 %d", st)
	}
}

// TestFilesDocFormatRedo 重做：改一步 → 撤 → 重做 → 盘上字节回到「改完那一版」。
//
// 判据同样打在字节上：redo 这一处唯一能写错的地方是「当前字节存进了哪条快照」，
// 写反时的症状是「重做之后文件又变回改前」——按钮亮着、看着像成功了。
func TestFilesDocFormatRedo(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := docxIn(t, work, "redo.docx", "一段正文。\n")
	before, _ := os.ReadFile(path)
	_, code, msg, data := docFormatPOST(t, h, `{"path":"redo.docx","chars":[{"anchor":"p:0","char":{"italic":true}}]}`)
	mustOK(t, 200, code, msg, data)
	edited, _ := os.ReadFile(path)

	_, code, msg, data = docFormatPOST(t, h, `{"path":"redo.docx","undo":true}`)
	mustOK(t, 200, code, msg, data)
	if cr, _ := data["canRedo"].(bool); !cr {
		t.Fatalf("撤销之后应回 canRedo=true（对面那条快照已留），实际 %#v", data)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Fatalf("撤销后字节应回到改前")
	}

	_, code, msg, data = docFormatPOST(t, h, `{"path":"redo.docx","redo":true}`)
	mustOK(t, 200, code, msg, data)
	if r, _ := data["redone"].(bool); !r {
		t.Fatalf("应回 redone=true，实际 %#v", data)
	}
	if cu, _ := data["canUndo"].(bool); !cu {
		t.Fatalf("重做之后应回 canUndo=true（又能撤了），实际 %#v", data)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(edited, after) {
		t.Fatalf("重做后字节应逐字回到「改完那一版」")
	}
	// 重做只有一步：再重做一次必须 400。
	st, _, _, _ := docFormatPOST(t, h, `{"path":"redo.docx","redo":true}`)
	if st != 400 {
		t.Fatalf("第二次重做应 400（只留一步），实际 %d", st)
	}
}

// TestFilesDocFormatRedoClearedByNewEdit 撤销之后又改了一笔，那条「重做」就作废。
//
// 不作废的话，重做会把用户带到一个**从未存在过**的版本上（撤销前那一版，
// 而它已经被新改动覆盖掉了）——文件不会坏，但内容对不上任何一次真实操作。
func TestFilesDocFormatRedoClearedByNewEdit(t *testing.T) {
	h, work := newSnapTestHandler(t)
	docxIn(t, work, "clr.docx", "一段正文。\n")
	_, code, msg, data := docFormatPOST(t, h, `{"path":"clr.docx","chars":[{"anchor":"p:0","char":{"bold":true}}]}`)
	mustOK(t, 200, code, msg, data)
	_, code, msg, data = docFormatPOST(t, h, `{"path":"clr.docx","undo":true}`)
	mustOK(t, 200, code, msg, data)
	// 撤销之后又改一笔（改字号），重做那一步就没了。
	_, code, msg, data = docFormatPOST(t, h, `{"path":"clr.docx","chars":[{"anchor":"p:0","char":{"size_pt":18}}]}`)
	mustOK(t, 200, code, msg, data)
	if cr, _ := data["canRedo"].(bool); cr {
		t.Fatalf("新改动之后 canRedo 必须是 false（旧的重做快照已作废），实际 %#v", data)
	}
	st, _, _, _ := docFormatPOST(t, h, `{"path":"clr.docx","redo":true}`)
	if st != 400 {
		t.Fatalf("重做快照已作废，应 400，实际 %d", st)
	}
}

// xlsxMergeRefs 重开一份真 xlsx，把它的合并区读成大写区域串（A1:B2 那族形状）。
// 判据打在「盘上真的多了一条 <mergeCell>」而不是「响应里 applied 非空」：
// 后者只证明请求被接受了，前者证明文件真的变了——这正是这条端点唯一要保证的事。
func xlsxMergeRefs(t *testing.T, path string) []string {
	t.Helper()
	f, err := excelize.OpenFile(path)
	if err != nil {
		t.Fatalf("重开 xlsx 失败：%v", err)
	}
	defer f.Close()
	regions, err := f.GetMergeCells("Sheet1", true)
	if err != nil || len(regions) == 0 {
		return nil
	}
	out := make([]string, 0, len(regions))
	for _, rg := range regions {
		out = append(out, strings.ToUpper(rg.GetStartAxis()+":"+rg.GetEndAxis()))
	}
	return out
}

// TestFilesDocFormatMergeRoundTrip 一次合并改动真的落到盘上：重开文件能读到那条合并区。
//
// 夹具只填左上角 A1：区内除左上角外必须为空，否则会撞上引擎那条「合并会把内容真的丢掉」的拒法。
// 把「文件真的变了」钉在 GetMergeCells 上，而不是钉在 applied 非空——后者只证明请求被接受。
func TestFilesDocFormatMergeRoundTrip(t *testing.T) {
	h, work := newSnapTestHandler(t)
	xlsxIn(t, work, "merge.xlsx", func(f *excelize.File) {
		_ = f.SetCellValue("Sheet1", "A1", "标题")
	})
	st, code, msg, data := docFormatPOST(t, h, `{"path":"merge.xlsx","merge":[{"anchor":"A1:B2"}]}`)
	mustOK(t, st, code, msg, data)
	if applied, _ := data["applied"].([]any); len(applied) == 0 {
		t.Fatalf("应记下至少一条 applied，实际：%#v", data)
	}
	refs := xlsxMergeRefs(t, filepath.Join(work, "merge.xlsx"))
	if len(refs) != 1 || refs[0] != "A1:B2" {
		t.Fatalf("盘上应合并出 A1:B2，实际：%#v", refs)
	}
}

// TestFilesDocFormatMergeUnmergeRoundTrip 合并之后再拆合，盘上的合并区消失。
func TestFilesDocFormatMergeUnmergeRoundTrip(t *testing.T) {
	h, work := newSnapTestHandler(t)
	xlsxIn(t, work, "unmerge.xlsx", func(f *excelize.File) {
		_ = f.SetCellValue("Sheet1", "A1", "标题")
	})
	_, code, msg, data := docFormatPOST(t, h, `{"path":"unmerge.xlsx","merge":[{"anchor":"A1:B2"}]}`)
	mustOK(t, 200, code, msg, data)
	st, code2, msg2, _ := docFormatPOST(t, h, `{"path":"unmerge.xlsx","merge":[{"anchor":"A1:B2","unmerge":true}]}`)
	mustOK(t, st, code2, msg2, data)
	if refs := xlsxMergeRefs(t, filepath.Join(work, "unmerge.xlsx")); len(refs) != 0 {
		t.Fatalf("拆合之后盘上不应再有合并区，实际：%#v", refs)
	}
}

// TestFilesDocFormatMergeRefusesFilledCovered 区里除左上角外有内容必须当场 400，而不是「响应看着像成功、文件没变」。
func TestFilesDocFormatMergeRefusesFilledCovered(t *testing.T) {
	h, work := newSnapTestHandler(t)
	xlsxIn(t, work, "filled.xlsx", func(f *excelize.File) {
		_ = f.SetCellValue("Sheet1", "A1", "左")
		_ = f.SetCellValue("Sheet1", "B1", "右") // 非左上角有内容
	})
	st, _, msg, _ := docFormatPOST(t, h, `{"path":"filled.xlsx","merge":[{"anchor":"A1:B2"}]}`)
	if st != 400 {
		t.Fatalf("区里有内容应 400，实际 %d %q", st, msg)
	}
	if !strings.Contains(msg, "B1") {
		t.Fatalf("拒绝语应点名那个有内容的格子，实际：%q", msg)
	}
	if refs := xlsxMergeRefs(t, filepath.Join(work, "filled.xlsx")); len(refs) != 0 {
		t.Fatalf("被拒之后盘上不应出现合并区，实际：%#v", refs)
	}
}

// TestFilesDocFormatMergeRejectsDoc docx 没有合并单元格这一格结构，编辑端点在格式闸上回 400。
func TestFilesDocFormatMergeRejectsDoc(t *testing.T) {
	h, work := newSnapTestHandler(t)
	docxIn(t, work, "no.docx", "一段话。\n")
	st, _, msg, _ := docFormatPOST(t, h, `{"path":"no.docx","merge":[{"anchor":"A1:B2"}]}`)
	if st != 400 {
		t.Fatalf("docx 走 merge 应 400，实际 %d %q", st, msg)
	}
	if !strings.Contains(msg, "merge") {
		t.Fatalf("拒绝语应点名 merge 这一路，实际：%q", msg)
	}
}
