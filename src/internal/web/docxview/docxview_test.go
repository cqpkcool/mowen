package docxview

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 一份最小 OPC 包：只有 document.xml 与 sectPr，另外可加 styles.xml。
// 夹具自己现造而不拷真文件——读者只认 OOXML 的那几条流，拷一份别人机器上的产物
// 会把「它有没有主题/缩略图」一起钉进判据里。
func fixture(t *testing.T, document string, extra map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture.docx")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	put := func(name, body string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	put("[Content_Types].xml", `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`)
	put("_rels/.rels", `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`)
	put("word/document.xml", `<?xml version="1.0"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><w:body>`+document+`</w:body></w:document>`)
	for name, body := range extra {
		put(name, body)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadRendersParagraphsAndPage(t *testing.T) {
	doc := `<w:p><w:pPr><w:jc w:val="center"/><w:outlineLvl w:val="0"/></w:pPr>
      <w:r><w:rPr><w:b/><w:color w:val="FF0000"/></w:rPr><w:t>颖网科技WOS多媒体系统对接协议</w:t></w:r></w:p>
      <w:p><w:r><w:t>版本1.4</w:t></w:r></w:p>
      <w:sectPr><w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440"/></w:sectPr>`
	got, err := Read(fixture(t, doc, nil))
	if err != nil {
		t.Fatalf("读一份最小 docx 失败：%v", err)
	}
	for _, need := range []string{
		`<div class="dv-doc">`, `<h1 class="dv-p`, `颖网科技WOS多媒体系统对接协议`,
		`版本1.4`, `color:#FF0000`, `text-align:center`,
	} {
		if !strings.Contains(got.HTML, need) {
			t.Errorf("纸面 HTML 缺 %q：%s", need, got.HTML)
		}
	}
	if got.Page.W < 793 || got.Page.W > 795 || got.Page.H < 1122 || got.Page.H > 1124 {
		t.Errorf("A4 纸面尺寸算错了：%+v", got.Page)
	}
	if got.Page.MT != 96 || got.Page.ML != 96 {
		t.Errorf("1440 twips 的页边距应落 96px：%+v", got.Page)
	}
	if got.Words == 0 {
		t.Error("字数一个都没数出来")
	}
}

func TestReadEscapesDocumentText(t *testing.T) {
	doc := `<w:p><w:r><w:t>&lt;script&gt;alert(1)&lt;/script&gt;</w:t></w:r></w:p>`
	got, err := Read(fixture(t, doc, nil))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got.HTML, "<script>") {
		t.Error("文档正文没转义：纸面 HTML 里出现了一枚真 <script>")
	}
	if !strings.Contains(got.HTML, "&lt;script&gt;") {
		t.Errorf("转义后的正文不在纸面上：%s", got.HTML)
	}
}

func TestReadTableSpansAndEmptyCell(t *testing.T) {
	doc := `<w:tbl><w:tr>
      <w:tc><w:tcPr><w:gridSpan w:val="2"/></w:tcPr><w:p><w:r><w:t>甲</w:t></w:r></w:p></w:tc>
      <w:tc><w:p/></w:tc></w:tr></w:tbl>`
	got, err := Read(fixture(t, doc, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.HTML, `colspan="2"`) {
		t.Errorf("gridSpan 没画成 colspan：%s", got.HTML)
	}
	if !strings.Contains(got.HTML, "&nbsp;") {
		t.Errorf("空格没补占位：%s", got.HTML)
	}
}

func TestReadDocDefaultsFromStyles(t *testing.T) {
	styles := `<?xml version="1.0"?><w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
      <w:docDefaults><w:rPrDefault><w:rPr><w:rFonts w:ascii="Calibri" w:eastAsia="宋体"/><w:sz w:val="30"/></w:rPr></w:rPrDefault></w:docDefaults>
      </w:styles>`
	got, err := Read(fixture(t, `<w:p><w:r><w:t>甲</w:t></w:r></w:p>`, map[string]string{"word/styles.xml": styles}))
	if err != nil {
		t.Fatal(err)
	}
	if got.Size != 15 {
		t.Errorf("w:sz=30 半磅应读成 15pt，实际 %v", got.Size)
	}
	if !strings.Contains(got.Font, "宋体") {
		t.Errorf("默认中文字体没从 docDefaults 读出来：%q", got.Font)
	}
	if len(got.Warnings) != 0 {
		t.Errorf("styles.xml 在场却报了警告：%v", got.Warnings)
	}
}

func TestReadRejectsMissingDocumentPart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.docx")
	f, _ := os.Create(path)
	zw := zip.NewWriter(f)
	w, _ := zw.Create("hello.txt")
	_, _ = w.Write([]byte("hello"))
	_ = zw.Close()
	_ = f.Close()
	if _, err := Read(path); err == nil {
		t.Error("包里没有 word/document.xml 却读成功了")
	}
}
