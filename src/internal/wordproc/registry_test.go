package wordproc

// 装配与分派的判据。
//
// 这一本不验版式（那在 impl 里），只验「接线接上了没有」：
// 注册表挂错一格、能力清单抄漏一档，症状都是工具层拿到一句「不支持的文档格式」，
// 而那句话读起来像用户传错了文件。

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// minimalDocx 一份只有正文的 docx，够让分派跑到实现那一层。
func minimalDocx(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "in.docx")
	body := `<w:p><w:r><w:t>一句话</w:t></w:r></w:p>` +
		`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/>` +
		`<w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440" w:header="720" w:footer="720" w:gutter="0"/></w:sectPr>`
	order := []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml"}
	parts := map[string][]byte{
		"[Content_Types].xml": []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
			`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/word/document.xml" ContentType=` +
			`"application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`),
		"_rels/.rels": []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" ` +
			`Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" ` +
			`Target="word/document.xml"/></Relationships>`),
		"word/document.xml": []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
			`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
			`<w:body>` + body + `</w:body></w:document>`),
	}
	if err := ooxml.Build(path, order, parts); err != nil {
		t.Fatalf("装配夹具失败：%v", err)
	}
	return path
}

// TestDefaultDispatchesAllSixCaps 五档操作都必须能从进程级注册表走到实现。
//
// 少挂一档的症状是一次运行期「不支持」，而编译期一切正常——只有全档各点一次才抓得住。
func TestDefaultDispatchesAllSixCaps(t *testing.T) {
	r := Default()
	if r != Default() {
		t.Fatal("Default() 不该每次都新装配")
	}
	path := minimalDocx(t)
	if err := r.Supported(path); err != nil {
		t.Fatalf("一份 .docx 应该归本模块管：%v", err)
	}
	// ① 读数
	lay, err := r.Measure(path)
	if err != nil {
		t.Fatalf("Measure 分派失败：%v", err)
	}
	if lay.Engine == "" || lay.Format != "docx" {
		t.Errorf("读数没记账是哪个实现做的：%+v", lay)
	}
	// ② 版式 HTML
	rendered, err := r.RenderHTML(path, spi.RenderOptions{})
	if err != nil {
		t.Fatalf("RenderHTML 分派失败：%v", err)
	}
	if !strings.Contains(rendered.HTML, `<section class="wp-sec"`) {
		t.Errorf("HTML 里没有页面元素：%s", rendered.HTML)
	}
	// ③ 排版
	if _, err = r.Type(path, &spi.TypesetRequest{
		Section: -1, Page: &spi.PagePatch{MarginTopPt: ptrF(50)}}); err != nil {
		t.Fatalf("Type 分派失败：%v", err)
	}
	// ④ 格式
	if _, err = r.Format(path, &spi.FormatRequest{
		Paras: []spi.ParaEdit{{Anchor: "p:0", Patch: spi.ParaPatch{Align: ptrS("center")}}}}); err != nil {
		t.Fatalf("Format 分派失败：%v", err)
	}
	// ⑤ 编辑
	rep, err := r.Edit(path, &spi.EditRequest{
		Texts: []spi.TextEdit{{Anchor: "p:0", OldText: "一句话", NewText: "换过的话"}}})
	if err != nil {
		t.Fatalf("Edit 分派失败：%v", err)
	}
	if len(rep.Applied) != 1 {
		t.Errorf("编辑没落地：%+v", rep)
	}
	// 落盘的字节必须真的变了：分派成功而文件没变，等于工具层报成功、用户看不见。
	if !strings.Contains(partXML(t, path), "换过的话") {
		t.Error("文件里没有替换后的文字")
	}
	// ⑦ 模板样式：这一档不在 spi.Engine 聚合接口里，注册表靠类型断言挑实现。
	// 漂移出来的症状是节点拿到一句「没有一档实现能读」，而工具层会把它读成用户传错了文件。
	if _, err = r.ReadStyles(path); err != nil {
		t.Fatalf("ReadStyles 分派失败：%v", err)
	}
}

// TestDefaultRejectsOtherExts 非 docx 一律回 ErrUnsupportedExt，而且是 errors.Is 可判的那条。
//
// 工具层靠这条分流话术：.doc 的解法是「先另存为 .docx」，
// 而「实现不可用」的解法是补实现——混成一句就只能让用户两头猜。
func TestDefaultRejectsOtherExts(t *testing.T) {
	r := Default()
	for _, p := range []string{`C:\x\y.doc`, `C:\x\y.pdf`, `C:\x\y.txt`, `y`} {
		if err := r.Supported(p); !errors.Is(err, dpi.ErrUnsupportedExt) {
			t.Errorf("%s 应该回 ErrUnsupportedExt，实得 %v", p, err)
		}
		if _, err := r.Measure(p); !errors.Is(err, dpi.ErrUnsupportedExt) {
			t.Errorf("%s 的读数应该短路在格式上，实得 %v", p, err)
		}
		if _, err := r.ReadStyles(p); !errors.Is(err, dpi.ErrUnsupportedExt) {
			t.Errorf("%s 的模板样式读侧应该短路在格式上，实得 %v", p, err)
		}
	}
}

// TestRegisterIsIdempotent 装配图被跑两遍不能让回退链变长。
func TestRegisterIsIdempotent(t *testing.T) {
	r := NewRegistry()
	r.Register(Engines()[0])
	r.Register(Engines()[0])
	got, err := r.Pick(dpi.ExtDocx)
	if err != nil {
		t.Fatalf("Pick 失败：%v", err)
	}
	if len(got) != 1 {
		t.Errorf("同名实现挂了两遍：%d 条", len(got))
	}
	if NewRegistry().Supported(`C:\a\b.docx`) == nil {
		t.Error("空注册表不该说 .docx 可用")
	}
}

// partXML 读出正文 part 的字节，判据直接对着落盘结果看。
func partXML(t *testing.T, path string) string {
	t.Helper()
	a, err := ooxml.Open(path)
	if err != nil {
		t.Fatalf("落盘后的包重不开：%v", err)
	}
	raw, ok := a.Data(ooxml.PartDocument)
	if !ok {
		t.Fatal("落盘后的包里没有正文")
	}
	return string(raw)
}

func ptrF(v float64) *float64 { return &v }
func ptrS(v string) *string   { return &v }
