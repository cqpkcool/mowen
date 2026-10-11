package impl

import (
	"fmt"
	"strings"

	"github.com/ledongthuc/pdf"
	"github.com/mowen/mowen-go/src/internal/docproc"
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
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
		return "", err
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
		// 交给 docproc，一份出处。这里原本自带一套「把包里所有 <t> 拼起来」的粗提取，
		// 它连 xlsx 的单元格都不按坐标还原（只把共享字符串表整张抄一遍），
		// 于是同一份表格在 doc_read 与这里读出来是两个答案。
		res, e := docproc.Default().Read(inAbs, dpi.ReadOptions{})
		if e != nil {
			return fmt.Sprintf("提取文档文本失败：%s", docFriendly(e)), nil
		}
		text = res.Markdown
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

// extractOOXMLText 已删除：OOXML 的提取只有 docproc 一处实现。
//
// 留两份的话，「docx 里有什么」在 doc_read 与 doc_extract_text 两侧就会分叉——
// 而分叉的表现形式是模型看到两个答案，不是编译错误。
