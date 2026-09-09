package impl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// TestPdfPageTextQuality 验证"文本层探测"对各类输入的判定：
// 空串 → 无文本层；真实中文/英文 → 有文本、非乱码；U+FFFD 占比高 → 疑似乱码。
func TestPdfPageTextQuality(t *testing.T) {
	cases := []struct {
		name      string
		in        string
		wantText  bool
		wantSus   bool
	}{
		{"空", "", false, false},
		{"纯空白", "   \n\t  ", false, false},
		{"真实中文", "第一章 概述\n本文介绍反射图系统的设计。", true, false},
		{"真实英文", "Hello world. This is a PDF.", true, false},
		{"乱码替换符", "��� ���� ���", false, true},
		{"乱码混合", "第一章 概�� 介绍� 反射", true, true},
	}
	for _, c := range cases {
		has, sus := pdfPageTextQuality(c.in)
		if has != c.wantText || sus != c.wantSus {
			t.Errorf("%s: got (hasText=%v suspect=%v) want (hasText=%v suspect=%v)",
				c.name, has, sus, c.wantText, c.wantSus)
		}
	}
}

// TestPdfExtractTextScanPDF 验证对"图片型 / 无文本层 PDF"的兼容性：
// 用 pdf_images_to_pdf 造一个仅含图片的 PDF，提取时应归类为非文本层并建议 OCR，而非静默吐乱码。
func TestPdfExtractTextScanPDF(t *testing.T) {
	dir := t.TempDir()
	ctx := services.Of(dir)

	pngIn := filepath.Join(dir, "scan.png")
	writePNG(t, pngIn, 200, 120)
	runTool(t, NewPdfImagesToPdfTool(), jsonx.NewObject().
		Put("input_paths", ja("scan.png")).Put("output_path", "scan.pdf"), ctx)

	ext := runTool(t, NewPdfExtractTextTool(), jsonx.NewObject().Put("path", "scan.pdf"), ctx)

	layer, _ := ext["text_layer"].(string)
	if layer != "none" && layer != "partial" {
		t.Fatalf("scan PDF text_layer want none/partial got %q (note=%v)", layer, ext["note"])
	}
	if rec, _ := ext["ocr_recommended"].(bool); !rec {
		t.Fatalf("scan PDF ocr_recommended want true got false (note=%v)", ext["note"])
	}
	// 必须明确告知用户这是图片型 PDF，而不是假装提取成功
	note, _ := ext["note"].(string)
	if !strings.Contains(note, "扫描件") && !strings.Contains(note, "OCR") {
		t.Fatalf("scan PDF note 未提示图片型/OCR：%q", note)
	}
}

// TestPdfExtractTextRealPDF 用仓库内既有中文文本层 PDF 验证 happy path（文件缺失则跳过）。
func TestPdfExtractTextRealPDF(t *testing.T) {
	pdfPath, err := findInputPDF()
	if err != nil {
		t.Skipf("测试 PDF 不存在，跳过：%v", err)
	}
	ctx := services.Of(filepath.Dir(pdfPath))
	ext := runTool(t, NewPdfExtractTextTool(), jsonx.NewObject().Put("path", "input.pdf"), ctx)

	layer, _ := ext["text_layer"].(string)
	if layer != "full" && layer != "partial" {
		t.Fatalf("真实中文 PDF text_layer want full/partial got %q", layer)
	}
	txt, _ := ext["text"].(string)
	if !strings.Contains(txt, "一") && !strings.Contains(txt, "章") && !strings.Contains(txt, "PDF") {
		t.Fatalf("真实中文 PDF 未抽到可辨识文本：%q", txt[:min(200, len(txt))])
	}
}

// findInputPDF 从当前工作目录向上查找 "workspace/test_dir/input.pdf"（既有中文文本层测试 PDF）。
func findInputPDF() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for i := 0; i < 8; i++ {
		cand := filepath.Join(wd, "workspace", "test_dir", "input.pdf")
		if _, e := os.Stat(cand); e == nil {
			return cand, nil
		}
		parent := filepath.Dir(wd)
		if parent == wd {
			break
		}
		wd = parent
	}
	return "", os.ErrNotExist
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
