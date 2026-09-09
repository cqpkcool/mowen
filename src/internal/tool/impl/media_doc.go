package impl

import (
	"archive/zip"
	"encoding/xml"
	"fmt"
	"io"
	"strings"

	"github.com/ledongthuc/pdf"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// ─────────────────────────────────────────────────────────── doc_extract_text

type docExtractTextTool struct{ *services.BaseTool }

// NewDocExtractTextTool 文档转文本（docx/pptx/xlsx 用标准库 OOXML 解析，pdf 用纯 Go 提取）。
func NewDocExtractTextTool() *docExtractTextTool {
	return &docExtractTextTool{BaseTool: services.NewBaseTool("doc_extract_text",
		"提取文档纯文本：支持 docx / pptx / xlsx（Open XML，标准库解析）与 pdf（纯 Go 文本层提取；扫描件可能为空）。"+
			"输入 path，返回提取文本。旧版二进制格式（.doc/.ppt/.xls）不支持。",
		true, "media_doc",
		services.Schema(services.Obj(
			"path", services.Str("文档路径（docx/pptx/xlsx/pdf）"),
			"max_chars", services.Num("最多返回字符数，默认全本（超长截断）"),
		), "path"))}
}

func (t *docExtractTextTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, inRel, err := mediaResolveInput(ctx, args.Str("path"))
	if err != nil {
		return err.Error(), nil
	}
	ext := extOf(inAbs)
	var text string
	switch ext {
	case "pdf":
		text, err = extractPDFText(inAbs)
		if err != nil {
			return fmt.Sprintf("提取 PDF 文本失败：%s", err), nil
		}
	case "docx", "pptx", "xlsx":
		text, err = extractOOXMLText(inAbs)
		if err != nil {
			return fmt.Sprintf("提取文档文本失败：%s", err), nil
		}
	default:
		return fmt.Sprintf("不支持的文档格式：.%s（支持 docx / pptx / xlsx / pdf）", ext), nil
	}
	maxChars := args.Int("max_chars")
	truncated := false
	if maxChars > 0 && len([]rune(text)) > maxChars {
		runes := []rune(text)
		text = string(runes[:maxChars])
		truncated = true
	}
	return jsonResult(map[string]any{
		"path":      inRel,
		"format":    ext,
		"chars":     len([]rune(text)),
		"truncated": truncated,
		"text":      text,
	}), nil
}

// extractPDFText 用 ledongthuc/pdf 逐页提取文本层。
func extractPDFText(abs string) (string, error) {
	f, r, e := pdf.Open(abs)
	if e != nil {
		return "", e
	}
	defer f.Close()
	total := r.NumPage()
	var sb strings.Builder
	for i := 1; i <= total; i++ {
		pt, perr := r.Page(i).GetPlainText(nil)
		if perr != nil {
			sb.WriteString(fmt.Sprintf("--- Page %d ---\n[提取失败: %s]\n", i, perr))
			continue
		}
		sb.WriteString(fmt.Sprintf("--- Page %d ---\n%s\n", i, pt))
	}
	return sb.String(), nil
}

// extractOOXMLText 用标准库解析 Open XML（docx/pptx/xlsx）文本，零外部依赖。
//
// 策略：遍历 zip 内相关 part，用 xml.Decoder 流式读取所有文本 run（<w:t>/<a:t>/<t>），
// 并在段落（w:p / a:p）与表格行（row）边界补换行，尽量保留可读性。
func extractOOXMLText(abs string) (string, error) {
	zr, e := zip.OpenReader(abs)
	if e != nil {
		return "", fmt.Errorf("打开文档失败（可能不是有效的 Open XML 压缩包）：%s", e)
	}
	defer zr.Close()
	var sb strings.Builder
	for _, f := range zr.File {
		if !ooxmlWantedPart(f.Name) {
			continue
		}
		rc, oe := f.Open()
		if oe != nil {
			continue
		}
		extractPartText(rc, &sb)
		rc.Close()
	}
	return sb.String(), nil
}

func ooxmlWantedPart(name string) bool {
	switch {
	case name == "word/document.xml":
		return true
	case strings.Contains(name, "word/header") || strings.Contains(name, "word/footer"):
		return true
	case strings.HasPrefix(name, "ppt/slides/slide"):
		return true
	case strings.HasPrefix(name, "ppt/notesSlides/"):
		return true
	case name == "xl/sharedStrings.xml":
		return true
	case strings.HasPrefix(name, "xl/worksheets/sheet"):
		return true
	}
	return false
}

func extractPartText(rc io.Reader, sb *strings.Builder) {
	dec := xml.NewDecoder(rc)
	for {
		tok, e := dec.Token()
		if e == io.EOF {
			return
		}
		if e != nil {
			return
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				// 紧邻的文本 CharData 即 run 内容
				nt, ne := dec.Token()
				if ne == nil {
					if cd, ok := nt.(xml.CharData); ok {
						sb.Write(cd)
						sb.WriteString(" ")
					}
				}
			case "p", "row":
				sb.WriteString("\n")
			}
		}
	}
}
