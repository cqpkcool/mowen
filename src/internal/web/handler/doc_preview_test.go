package handler

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/web/services"
)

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

// TestFilesPdfRejectsUnsupportedFormat 非可转格式（.bin）必须报错且带业务码。
func TestFilesPdfRejectsUnsupportedFormat(t *testing.T) {
	h, work := newSnapTestHandler(t)
	src := filepath.Join(work, "a.bin")
	if err := os.WriteFile(src, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, code, _, _ := callGET(t, NewFileHandler(h).filesPdf, "?path=a.bin")
	if st != 400 {
		t.Fatalf("不支持格式应 400，实际 %d %q", st, code)
	}
	if code == "" {
		t.Fatalf("不支持格式应带业务码")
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

// TestFilesPdfConvertsWithLibreOffice 真转换：rtf → pdf，产物以 %PDF 开头。
func TestFilesPdfConvertsWithLibreOffice(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if detectLibreOffice() == "" {
		t.Skip("本机未装 LibreOffice，跳过转换断言（缺依赖报错路径见 TestFilesPdfLOMissing）")
	}
	src := filepath.Join(work, "hello.rtf")
	rtf := []byte(`{\rtf1\ansi\ansicpg936 {\b Hello} World from mowen}`)
	if err := os.WriteFile(src, rtf, 0o644); err != nil {
		t.Fatal(err)
	}
	rec := docPdfRec(t, h, "?path=hello.rtf")
	if rec.Code != 200 {
		t.Fatalf("转换应 200，实际 %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/pdf") {
		t.Fatalf("Content-Type 应为 application/pdf，实际 %q", ct)
	}
	b := rec.Body.Bytes()
	if !bytes.HasPrefix(b, []byte("%PDF")) {
		head := b
		if len(head) > 24 {
			head = head[:24]
		}
		t.Fatalf("转换产物应以 %%PDF 开头，实际 %q", string(head))
	}
}

// TestFilesPdfLOMissing 缺 LibreOffice 时必须返回明确错误码 LO_MISSING。
func TestFilesPdfLOMissing(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if detectLibreOffice() != "" {
		t.Skip("本机已装 LibreOffice，跳过缺依赖断言")
	}
	src := filepath.Join(work, "hello.rtf")
	rtf := []byte(`{\rtf1\ansi\ansicpg936 {\b Hello} World}`)
	if err := os.WriteFile(src, rtf, 0o644); err != nil {
		t.Fatal(err)
	}
	st, code, _, _ := callGET(t, NewFileHandler(h).filesPdf, "?path=hello.rtf")
	if code != "LO_MISSING" {
		t.Fatalf("缺 LibreOffice 应返回 LO_MISSING，实际 %d %q", st, code)
	}
}
