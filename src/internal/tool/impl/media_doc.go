package impl

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc"
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// ─────────────────────────────────────────────────────────── doc_extract_text

// docTextExts doc_extract_text 在交给 docproc 之前认下的那几形：入口闸与拒绝话术共用这一份。
//
// 这里原本在 switch 的 case 行和那句人话里各抄了一遍清单，两处会分叉，而分叉的症状是模型拿到
// 一句与真实能力不符的「不支持的文档格式」。Excel 那一族（xlsx/xlsm/xlt/xltm/xlam）必须整条在这儿，
// 判据见 media_doc_test.go。
var docTextExts = []string{"docx", "pptx", "xlsx", "xlsm", "xlt", "xltm", "xlam", "doc"}

type docExtractTextTool struct{ *services.BaseTool }

// NewDocExtractTextTool 文档转文本（docx/pptx/xlsx 用标准库 OOXML 解析，.doc 走二进制读侧）。
func NewDocExtractTextTool() *docExtractTextTool {
	return &docExtractTextTool{BaseTool: services.NewBaseTool("doc_extract_text",
		"提取文档纯文本：支持 docx / pptx / xlsx 及 xlsm / xlt / xltm / xlam（Open XML，标准库解析）"+
			"与旧版 Word 二进制 .doc（只读正文，页眉页脚与图不在其内）。"+
			"输入 path，返回提取文本。.ppt/.xls/pdf 不支持（PDF 请用 pdf_to_markdown 工具转写）。",
		true, "media_doc",
		services.Schema(services.Obj(
			"path", services.Str("文档路径（docx/pptx/xlsx 与 xlsm/xlt/xltm/xlam/doc；PDF 不支持，请用 pdf_to_markdown 工具）"),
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
	if !containsStr(docTextExts, ext) {
		return fmt.Sprintf("不支持的文档格式：.%s（支持 %s）", ext, strings.Join(docTextExts, " / ")), nil
	}
	// 交给 docproc，一份出处。这里原本自带一套「把包里所有 <t> 拼起来」的粗提取，
	// 它连 xlsx 的单元格都不按坐标还原（只把共享字符串表整张抄一遍），
	// 于是同一份表格在 doc_read 与这里读出来是两个答案。
	res, e := docproc.Default().Read(inAbs, dpi.ReadOptions{})
	if e != nil {
		return fmt.Sprintf("提取文档文本失败：%s", docFriendly(e)), nil
	}
	text = res.Markdown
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

// extractOOXMLText 已删除：OOXML 的提取只有 docproc 一处实现。
//
// 留两份的话，「docx 里有什么」在 doc_read 与 doc_extract_text 两侧就会分叉——
// 而分叉的表现形式是模型看到两个答案，不是编译错误。
