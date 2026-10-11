package impl

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// minimalPDF 现造一份带文本层的单页 PDF。
//
// 不拿仓库里的二进制样本是因为 xref 偏移必须逐字节算准：手抄一份样本时，
// 任何一次换行符转换（CRLF 就在本仓库常驻）都会让偏移全体错位，
// 于是测试红掉的真正原因是夹具坏了而不是被测逻辑变了。
func minimalPDF(t *testing.T, streams ...string) string {
	t.Helper()
	n := len(streams)
	// 对象编号只有一种摆法：1 目录、2 页表、3..2+N 是 N 枚页、3+N..2+2N 是 N 枚内容流、
	// 最后 3+2N 是字体。Contents 与 Kids 各自指错都会让读取器报「stream not present」，
	// 那份报错看着像被测逻辑坏了，其实是夹具画错了箭头，所以这里把号算清楚再写。
	pageBase := 3 + n // 内容流的起始号；页对象从 3 起
	var objs []string
	kids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		kids = append(kids, fmt.Sprintf("%d 0 R", 3+i))
	}
	objs = append(objs, "<< /Type /Catalog /Pages 2 0 R >>")
	objs = append(objs, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), n))
	for i := 0; i < n; i++ {
		contents := pageBase + i
		fontID := pageBase + n // = 3+2N
		objs = append(objs, fmt.Sprintf(
			"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents %d 0 R "+
				"/Resources << /Font << /F1 %d 0 R >> >> >>", contents, fontID))
	}
	for _, s := range streams {
		objs = append(objs, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(s), s))
	}
	objs = append(objs, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")

	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs)+1)
	for i, o := range objs {
		offsets[i+1] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n", len(objs)+1)
	b.WriteString("0000000000 65535 f \n")
	for i := 1; i <= len(objs); i++ {
		fmt.Fprintf(&b, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)

	path := filepath.Join(t.TempDir(), "probe.pdf")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func textStream(s string) string {
	return "BT /F1 12 Tf 72 720 Td (" + strings.ReplaceAll(s, ")", "\\)") + ") Tj ET"
}

func TestPDFReadPagesWithTextLayer(t *testing.T) {
	path := minimalPDF(t, textStream("First page words"), textStream("Second page words"))
	res, err := NewPDFEngine().Read(path, spi.ReadOptions{})
	if err != nil {
		t.Fatalf("读取失败：%v", err)
	}
	if res.Meta.Pages != 2 {
		t.Errorf("页数 %d，期望 2", res.Meta.Pages)
	}
	for _, want := range []string{"## 第 1 页", "## 第 2 页", "First page words", "Second page words"} {
		if !strings.Contains(res.Markdown, want) {
			t.Errorf("缺少 %q\n实际：\n%s", want, res.Markdown)
		}
	}
	for _, w := range res.Meta.Warnings {
		t.Errorf("有文本层却带出 warning：%s", w)
	}
	if res.Engine != "native-pdf" {
		t.Errorf("引擎名没记账：%q", res.Engine)
	}
}

// TestPDFScannedDocumentSaysSo 整份没有文本层时必须给出「疑似扫描件」这条结论。
// 返回空串会让模型以为文档本来就没内容，然后接着往下编——那是最坏的一种静默。
func TestPDFScannedDocumentSaysSo(t *testing.T) {
	path := minimalPDF(t, "")
	res, err := NewPDFEngine().Read(path, spi.ReadOptions{})
	if err != nil {
		t.Fatalf("空文本层不该报错：%v", err)
	}
	joined := strings.Join(res.Meta.Warnings, "|")
	if !strings.Contains(joined, "文本层") {
		t.Errorf("没给出文本层缺失的 warning：%+v", res.Meta.Warnings)
	}
	if strings.TrimSpace(res.Markdown) == "## 第 1 页" {
		t.Error("正文既没有内容也没有占位说明")
	}
}

// TestPDFRefusesWriteAndPatch 回写与定点改写要返回结构性哨兵错误，而不是试一把。
func TestPDFRefusesWriteAndPatch(t *testing.T) {
	path := minimalPDF(t, textStream("words"))
	e := NewPDFEngine()
	if err := e.Write("# x", filepath.Join(t.TempDir(), "o.pdf"), spi.WriteOptions{}); err == nil {
		t.Error("PDF 的 CapWrite 不该成功")
	} else if !strings.Contains(err.Error(), spi.ErrUnsupportedCap.Error()) {
		t.Errorf("CapWrite 该给 ErrUnsupportedCap，实际：%v", err)
	}
	if _, err := e.Patch(path, []spi.Edit{{Anchor: "p:0", NewText: "x"}}); err == nil {
		t.Error("PDF 的 CapPatch 不该成功")
	} else if !strings.Contains(err.Error(), spi.ErrUnsupportedCap.Error()) {
		t.Errorf("CapPatch 该给 ErrUnsupportedCap，实际：%v", err)
	}
	// Supports 也要说同一套话：注册表按它建表，两者不一致时矩阵会说「这格有人」而调用必失败
	if e.Supports(spi.CapRead, spi.ExtPdf) != true {
		t.Error("CapRead/.pdf 应当支持")
	}
	if e.Supports(spi.CapPatch, spi.ExtPdf) || e.Supports(spi.CapWrite, spi.ExtPdf) {
		t.Error("CapPatch/CapWrite 不该声明支持 .pdf")
	}
}

func TestPDFAnchorsAreMeaninglessButSaid(t *testing.T) {
	path := minimalPDF(t, textStream("words"))
	res, err := NewPDFEngine().Read(path, spi.ReadOptions{Anchors: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Markdown, "<!--") {
		t.Errorf("PDF 不该落锚点：\n%s", res.Markdown)
	}
	if len(res.Meta.Warnings) == 0 {
		t.Error("请求了没有的锚点却没说明")
	}
}

func TestPDFMaxBlocksTruncatesWithNotice(t *testing.T) {
	path := minimalPDF(t, textStream("一"), textStream("二"), textStream("三"))
	res, err := NewPDFEngine().Read(path, spi.ReadOptions{MaxBlocks: 2})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Markdown, "## 第 3 页") {
		t.Errorf("超出上限的页还是输出了：\n%s", res.Markdown)
	}
	joined := strings.Join(res.Meta.Warnings, "|")
	if !strings.Contains(joined, "max_blocks") {
		t.Errorf("截断没记账：%+v", res.Meta.Warnings)
	}
}
