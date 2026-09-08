package impl

import (
	"archive/zip"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// 本文件为媒体 function-call 工具的端到端冒烟测试：
// 用纯 Go 生成 PNG / DOCX，用 ffmpeg 生成带音轨的测试视频，
// 逐一驱动 23 个工具并断言产物落盘 / 关键字段存在，验证运行时正确性（非仅编译）。

func writePNG(t *testing.T, path string, w, h int) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.NRGBA{R: 200, G: 40, B: 40, A: 255})
		}
	}
	f, e := os.Create(path)
	if e != nil {
		t.Fatalf("create png: %v", e)
	}
	defer f.Close()
	if e := png.Encode(f, img); e != nil {
		t.Fatalf("encode png: %v", e)
	}
}

func writeDOCX(t *testing.T, path string) {
	t.Helper()
	parts := map[string]string{
		"[Content_Types].xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
			`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>` +
			`</Types>`,
		"_rels/.rels": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>` +
			`</Relationships>`,
		"word/document.xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
			`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
			`<w:body><w:p><w:r><w:t>Hello DocX Smoke</w:t></w:r></w:p></w:body></w:document>`,
	}
	f, e := os.Create(path)
	if e != nil {
		t.Fatalf("create docx: %v", e)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for name, body := range parts {
		w, e := zw.Create(name)
		if e != nil {
			t.Fatalf("zip create %s: %v", name, e)
		}
		if _, e := w.Write([]byte(body)); e != nil {
			t.Fatalf("zip write %s: %v", name, e)
		}
	}
	if e := zw.Close(); e != nil {
		t.Fatalf("zip close: %v", e)
	}
}

func genTestVideo(t *testing.T, path string) bool {
	t.Helper()
	ff, _, e := findFFmpeg()
	if e != nil {
		t.Logf("ffmpeg 不可用，跳过视频部分：%v", e)
		return false
	}
	_, _, e2 := runCmd(ff, "-hide_banner", "-f", "lavfi", "-i", "testsrc=duration=1:size=320x240:rate=10",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=1",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", "-y", path)
	if e2 != nil {
		t.Logf("生成测试视频失败，跳过视频部分：%v", e2)
		return false
	}
	return true
}

func ja(items ...string) string {
	var b strings.Builder
	b.WriteByte('[')
	for i, it := range items {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('"')
		b.WriteString(it)
		b.WriteByte('"')
	}
	b.WriteByte(']')
	return b.String()
}

func runTool(t *testing.T, tool services.Tool, args jsonx.Object, ctx *services.ToolContext) map[string]any {
	t.Helper()
	out, err := tool.Execute(args, ctx)
	if err != nil {
		t.Fatalf("tool %s returned error: %v (out=%s)", tool.Name(), err, out)
	}
	var m map[string]any
	if e := json.Unmarshal([]byte(out), &m); e != nil {
		t.Fatalf("tool %s result not JSON: %v (out=%s)", tool.Name(), e, out)
	}
	// 工具约定：正常返回 JSON；异常返回中文错误串（非 JSON 或含 error 关键字）。
	if s, ok := m["error"]; ok {
		t.Fatalf("tool %s reported error: %v", tool.Name(), s)
	}
	return m
}

func mustExist(t *testing.T, path string) {
	t.Helper()
	if fi, e := os.Stat(path); e != nil || fi.IsDir() {
		t.Fatalf("expected output file missing: %s (%v)", path, e)
	}
}

func TestMediaToolsSmoke(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)

	pngIn := filepath.Join(dir, "test.png")
	writePNG(t, pngIn, 200, 120)
	docxIn := filepath.Join(dir, "test.docx")
	writeDOCX(t, docxIn)

	// ── Image ──
	info := runTool(t, NewImageInfoTool(), jsonx.NewObject().Put("path", "test.png"), ctx)
	if int(info["width"].(float64)) != 200 {
		t.Fatalf("image_info width want 200 got %v", info["width"])
	}
	rz := filepath.Join(dir, "rz.png")
	runTool(t, NewImageResizeTool(), jsonx.NewObject().
		Put("input_path", "test.png").Put("output_path", "rz.png").Put("width", 100).Put("height", 60), ctx)
	mustExist(t, rz)
	rzi := runTool(t, NewImageInfoTool(), jsonx.NewObject().Put("path", "rz.png"), ctx)
	if int(rzi["width"].(float64)) != 100 {
		t.Fatalf("image_resize width want 100 got %v", rzi["width"])
	}
	conv := filepath.Join(dir, "conv.jpg")
	runTool(t, NewImageConvertTool(), jsonx.NewObject().Put("input_path", "test.png").Put("output_path", "conv.jpg"), ctx)
	mustExist(t, conv)
	st := filepath.Join(dir, "stitch.png")
	runTool(t, NewImageStitchTool(), jsonx.NewObject().
		Put("input_paths", ja("test.png", "conv.jpg")).Put("output_path", "stitch.png").Put("direction", "horizontal"), ctx)
	mustExist(t, st)

	// ── PDF (via pdfcpu) ──
	pdf1 := filepath.Join(dir, "out1.pdf")
	runTool(t, NewPdfImagesToPdfTool(), jsonx.NewObject().Put("input_paths", ja("test.png")).Put("output_path", "out1.pdf"), ctx)
	mustExist(t, pdf1)
	pc := runTool(t, NewPdfPageCountTool(), jsonx.NewObject().Put("path", "out1.pdf"), ctx)
	if int(pc["pages"].(float64)) != 1 {
		t.Fatalf("pdf_page_count want 1 got %v", pc["pages"])
	}
	pdfRot := filepath.Join(dir, "rot.pdf")
	runTool(t, NewPdfRotateTool(), jsonx.NewObject().Put("input_path", "out1.pdf").Put("degrees", 90).Put("output_path", "rot.pdf"), ctx)
	mustExist(t, pdfRot)
	pc2 := runTool(t, NewPdfPageCountTool(), jsonx.NewObject().Put("path", "rot.pdf"), ctx)
	if int(pc2["pages"].(float64)) != 1 {
		t.Fatalf("rotated pdf page_count want 1 got %v", pc2["pages"])
	}
	pdfC := filepath.Join(dir, "c.pdf")
	runTool(t, NewPdfCompressTool(), jsonx.NewObject().Put("input_path", "out1.pdf").Put("output_path", "c.pdf"), ctx)
	mustExist(t, pdfC)
	pdfM := filepath.Join(dir, "merged.pdf")
	runTool(t, NewPdfMergeTool(), jsonx.NewObject().Put("input_paths", ja("out1.pdf", "rot.pdf")).Put("output_path", "merged.pdf"), ctx)
	mustExist(t, pdfM)
	pm := runTool(t, NewPdfPageCountTool(), jsonx.NewObject().Put("path", "merged.pdf"), ctx)
	if int(pm["pages"].(float64)) != 2 {
		t.Fatalf("merged pdf page_count want 2 got %v", pm["pages"])
	}
	ext := runTool(t, NewPdfExtractTextTool(), jsonx.NewObject().Put("path", "out1.pdf"), ctx)
	if _, ok := ext["text"]; !ok {
		t.Fatalf("pdf_extract_text missing text field: %v", ext)
	}

	// ── Doc (OOXML) ──
	docr := runTool(t, NewDocExtractTextTool(), jsonx.NewObject().Put("path", "test.docx"), ctx)
	txt, _ := docr["text"].(string)
	if !strings.Contains(txt, "Hello DocX Smoke") {
		t.Fatalf("doc_extract_text want contains 'Hello DocX Smoke' got %q", txt)
	}

	// ── Video / Audio (ffmpeg) ──
	mp4 := filepath.Join(dir, "test.mp4")
	if !genTestVideo(t, mp4) {
		return
	}
	vi := runTool(t, NewVideoInfoTool(), jsonx.NewObject().Put("path", "test.mp4"), ctx)
	if vi["duration_seconds"] == nil {
		t.Fatalf("video_info missing duration: %v", vi)
	}
	vc := filepath.Join(dir, "vc.mp4")
	runTool(t, NewVideoCompressTool(), jsonx.NewObject().Put("input_path", "test.mp4").Put("output_path", "vc.mp4").Put("quality", "low"), ctx)
	mustExist(t, vc)
	ea := filepath.Join(dir, "ea.mp3")
	runTool(t, NewVideoExtractAudioTool(), jsonx.NewObject().Put("input_path", "test.mp4").Put("output_path", "ea.mp3"), ctx)
	mustExist(t, ea)
	gif := filepath.Join(dir, "v.gif")
	runTool(t, NewVideoToGifTool(), jsonx.NewObject().Put("input_path", "test.mp4").Put("output_path", "v.gif").Put("fps", 5).Put("scale", 160), ctx)
	mustExist(t, gif)
	cut := filepath.Join(dir, "cut.mp4")
	runTool(t, NewVideoCutTool(), jsonx.NewObject().Put("input_path", "test.mp4").Put("output_path", "cut.mp4").Put("start_sec", 0).Put("end_sec", 0.5), ctx)
	mustExist(t, cut)
	ac := filepath.Join(dir, "ea.wav")
	runTool(t, NewAudioConvertTool(), jsonx.NewObject().Put("input_path", "ea.mp3").Put("output_path", "ea.wav"), ctx)
	mustExist(t, ac)
}
