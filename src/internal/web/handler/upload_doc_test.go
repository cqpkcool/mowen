package handler

// upload_doc.go 的判据：上传时把「字节不是正文」的文档取成 Markdown。
//
// 夹具现造而不是放一份二进制样本：PDF 的 xref 偏移必须逐字节算准，
// 而 CRLF 转换在 Windows 检出里是常态，抄来的样本会整体错位——
// 那时红掉的真正原因是夹具坏了，不是被测逻辑变了。

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc"
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// writeMinimalPDF 造一份 n 页、每页一段文本流的 PDF，返回路径。
// streams 的长度即页数；给空串就是一页没有文本层的「扫描件」。
func writeMinimalPDF(t *testing.T, name string, streams ...string) string {
	t.Helper()
	n := len(streams)
	pageBase := 3 + n // 内容流起始号；页对象从 3 起
	var objs []string
	kids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		kids = append(kids, fmt.Sprintf("%d 0 R", 3+i))
	}
	objs = append(objs, "<< /Type /Catalog /Pages 2 0 R >>")
	objs = append(objs, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), n))
	for i := 0; i < n; i++ {
		objs = append(objs, fmt.Sprintf(
			"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents %d 0 R "+
				"/Resources << /Font << /F1 %d 0 R >> >> >>", pageBase+i, pageBase+n))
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

	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func pdfTextStream(s string) string {
	return "BT /F1 12 Tf 72 720 Td (" + strings.ReplaceAll(s, ")", "\\)") + ") Tj ET"
}

// TestReadDocAttachmentPDFWithTextLayer 用户实测的那一档：有文本层的 PDF 必须交出正文。
func TestReadDocAttachmentPDFWithTextLayer(t *testing.T) {
	p := writeMinimalPDF(t, "cv.pdf", pdfTextStream("Song Hana resume"), pdfTextStream("Frontend engineer"))
	got, err := readDocAttachment(p, 0)
	if err != nil {
		t.Fatalf("读取失败：%v", err)
	}
	for _, want := range []string{"## 第 1 页", "## 第 2 页", "Song Hana resume", "Frontend engineer"} {
		if !strings.Contains(got, want) {
			t.Fatalf("正文缺 %q：\n%s", want, got)
		}
	}
}

// TestReadDocAttachmentScannedPDFSaysOCR 没有文本层时，正文里必须留下结论。
// 回空正文（或只回页标题）会让模型以为「这份文档本来就没字」，然后接着往下编。
func TestReadDocAttachmentScannedPDFSaysOCR(t *testing.T) {
	p := writeMinimalPDF(t, "scan.pdf", "")
	got, err := readDocAttachment(p, 0)
	if err != nil {
		t.Fatalf("没有文本层不该报错（那不是解析失败）：%v", err)
	}
	for _, want := range []string{"没有文本层", "解析提示", "OCR"} {
		if !strings.Contains(got, want) {
			t.Fatalf("扫描件正文缺 %q：\n%s", want, got)
		}
	}
}

// TestReadDocAttachmentCorruptPDFReturnsError 有读者但读不动＝必须回错。
// 回空正文的后果是模型把「打不开」读成「里面没内容」，而用户看到的是它开始编。
func TestReadDocAttachmentCorruptPDFReturnsError(t *testing.T) {
	p := filepath.Join(t.TempDir(), "broken.pdf")
	if err := os.WriteFile(p, []byte("definitely not a pdf"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := readDocAttachment(p, 0); err == nil {
		t.Fatalf("坏 PDF 必须回错，实际回了正文：%q", got)
	}
}

// TestReadDocAttachmentNoReaderIsNotAnError 「没有读者」与「读失败」是两件事：
// 旧版 .ppt 不是错，只是没人会读——它仍要按普通文件附件上传成功。
func TestReadDocAttachmentNoReaderIsNotAnError(t *testing.T) {
	p := filepath.Join(t.TempDir(), "legacy.ppt")
	if err := os.WriteFile(p, []byte("whatever"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := readDocAttachment(p, 0)
	if err != nil {
		t.Fatalf("没有读者的格式不该当成解析失败：%v", err)
	}
	if got != "" {
		t.Fatalf("没有读者却回了正文：%q", got)
	}
}

// TestReadDocAttachmentDocx 走写侧造一份 docx 再读回来，证明这条链对 Office 同样通
// （PDF 不是特例，它只是用户手上正好是 PDF）。
func TestReadDocAttachmentDocx(t *testing.T) {
	p := filepath.Join(t.TempDir(), "resume.docx")
	if err := docproc.Default().Write("# 姓名\n\n宋哈娜\n\n## 岗位\n\n高级前端工程师\n", p, dpi.WriteOptions{Title: "简历"}); err != nil {
		t.Fatalf("造 docx 夹具失败：%v", err)
	}
	got, err := readDocAttachment(p, 0)
	if err != nil {
		t.Fatalf("读取失败：%v", err)
	}
	for _, want := range []string{"宋哈娜", "高级前端工程师"} {
		if !strings.Contains(got, want) {
			t.Fatalf("正文缺 %q：\n%s", want, got)
		}
	}
}

// TestReadDocAttachmentClipKeepsWithinCap 截断上限要算上提示语本身。
// 超了的话下游 attachTextCap 会再截一刀，正好把「已截断」这句话切在中间。
func TestReadDocAttachmentClipKeepsWithinCap(t *testing.T) {
	p := writeMinimalPDF(t, "long.pdf", pdfTextStream(strings.Repeat("A", 900)))
	got, err := readDocAttachment(p, 300)
	if err != nil {
		t.Fatalf("读取失败：%v", err)
	}
	if n := len([]rune(got)); n > 300 {
		t.Fatalf("截断后 %d 字符，超过上限 300（提示语占的位置没算进去）", n)
	}
	if !strings.Contains(got, "已截断") {
		t.Fatalf("截断了却没说明：\n%s", got)
	}
}

// ───────────────────────────────────────────────────── 提交侧正文补齐
//
// 这一组钉的是 2026-10-23 那个真实故障：整库 134 条消息里唯一带附件的那行，
// attachments_json 只有 116 字节——id 空、size 0、没有 content。
// 模型手上只剩一行文件名，于是如实回「本轮消息未带可读正文」，而文件就在盘上。

// TestHydrateAttachmentContentFillsMissingBody 缺正文的 PDF 附件必须就地补上。
func TestHydrateAttachmentContentFillsMissingBody(t *testing.T) {
	// 夹具那份 PDF 装的是 Helvetica，编不出中文——正文标记只能用 ASCII。
	src := writeMinimalPDF(t, "up_abc.pdf", pdfTextStream("Song Hana resume"))
	dir := filepath.Dir(src)
	item := jsonx.NewObject()
	item.Put("url", "/uploads/up_abc.pdf")
	item.Put("name", "简历预览.pdf")
	item.Put("kind", "file")

	hydrateAttachmentContent(item, dir, 0)

	if !strings.Contains(item.Str("content"), "Song Hana resume") {
		t.Fatalf("没补上正文（content=%q）", item.Str("content"))
	}
}

// TestHydrateAttachmentContentKeepsExistingBody 已有正文的一律不重读、不覆盖。
func TestHydrateAttachmentContentKeepsExistingBody(t *testing.T) {
	src := writeMinimalPDF(t, "up_abc.pdf", pdfTextStream("宋哈娜"))
	item := jsonx.NewObject()
	item.Put("url", "/uploads/up_abc.pdf")
	item.Put("content", "上传时就取好的那份")

	hydrateAttachmentContent(item, filepath.Dir(src), 0)

	if got := item.Str("content"); got != "上传时就取好的那份" {
		t.Fatalf("已有正文被覆盖了：%q", got)
	}
}

// TestHydrateAttachmentContentSkipsWhenNotADoc 图片、非文档扩展名、目录穿越、文件不在盘上——
// 这四档都只按普通文件放过：那句「有这么一份文件」比一句编出来的正文诚实。
func TestHydrateAttachmentContentSkipsWhenNotADoc(t *testing.T) {
	src := writeMinimalPDF(t, "up_abc.pdf", pdfTextStream("宋哈娜"))
	dir := filepath.Dir(src)
	cases := []struct {
		why  string
		item jsonx.Object
	}{
		{"图片走视觉通道，不在这里补", objWith("kind", "image", "url", "/uploads/up_abc.pdf")},
		{"非文档扩展名", objWith("kind", "file", "url", "/uploads/up_abc.png")},
		{"目录穿越", objWith("kind", "file", "url", "/uploads/../../secret.pdf")},
		{"不在 uploads 下的路径", objWith("kind", "file", "url", "/files/up_abc.pdf")},
		{"文件不在盘上", objWith("kind", "file", "url", "/uploads/up_missing.pdf")},
	}
	for _, c := range cases {
		hydrateAttachmentContent(c.item, dir, 0)
		if got := c.item.Str("content"); got != "" {
			t.Errorf("%s：不该补正文，实际补了 %q", c.why, got)
		}
	}
}

// TestUploadsNameOf 这一格会被拼进磁盘路径，而它来自请求体——放过一个 ../ 就是任意文件读取。
func TestUploadsNameOf(t *testing.T) {
	if got := uploadsNameOf("/uploads/up_abc.pdf"); got != "up_abc.pdf" {
		t.Errorf("正常路径取不出文件名：%q", got)
	}
	for _, bad := range []string{"", "/uploads/", "/uploads/a/b.pdf", "/uploads/..%2f.pdf",
		"/uploads/../x.pdf", "/uploads/up.pdf?x=1", "/elsewhere/up.pdf", "/uploads\\x.pdf"} {
		if got := uploadsNameOf(bad); got != "" && !strings.ContainsAny(got, `/\:.`) {
			t.Errorf("%q 不该被认成上传名，实际 %q", bad, got)
		}
	}
	if got := uploadsNameOf("/uploads/up.pdf?x=1"); got != "up.pdf" {
		t.Errorf("带查询串的该剥掉查询部分：%q", got)
	}
}

func objWith(kv ...string) jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.Put(kv[i], kv[i+1])
	}
	return o
}
