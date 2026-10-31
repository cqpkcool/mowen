package impl

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/pptxgen"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// pptWriteTool 由 Markdown 新建一份 PowerPoint（.pptx）。
//
// 这一枚工具只负责「Markdown → 幻灯片结构」这一半；OOXML 那半住在
// src/internal/docproc/pptxgen（母版/版式/主题底包与关系链）。为什么分两层：
// 画布上的「文档转换」节点不调 LLM、也不吃 Markdown，它从简历数据直接搭幻灯片，
// 但两份产物必须是同一种文件——把拼 OOXML 的那半沉到共享层，
// 才不会一处改了中文字族、另一处中文掉回默认字形。
//
// Markdown 约定（与简历画布的渲染环对齐，模型照这份写）：
//   - 幻灯片按 `---` 横切分；整篇都没有 `---` 时，改用 `#` 一级标题切分（每个一级标题起一张新片）；
//   - 一张片里的第一个一级标题（或第一个非空行）是片头标题；
//   - `##`/`###` 是片内小节标题（加粗、字号略小）；
//   - `-`/`*`/`•` 开头是项目符号；`1.`/`2)` 这类有序项也按项目符号渲染；
//   - 其余普通段落按正文渲染。
//
// 这一版只落文字版式（标题 + 小节 + 项目符号 + 正文），不嵌图、不渲染表格——
// 简历 PPT 以文字结构为主，图与表留给后续；写了也不报错，只是那部分内容不出现。
type pptWriteTool struct{ *services.BaseTool }

// NewPptWriteTool Markdown → 新建 .pptx。
func NewPptWriteTool() *pptWriteTool {
	return &pptWriteTool{BaseTool: services.NewBaseTool("ppt_write",
		"由 Markdown 新建一份 PowerPoint 演示文稿（.pptx）：标题层级、小节、项目符号与正文都会转成对应版式，"+
			"中文按中文字体族渲染（不会掉到默认字形）。"+
			"幻灯片用 `---` 横切分；整篇都没有 `---` 时，改用 `#` 一级标题切分（每个一级标题起一张新片）；"+
			"一张片里的第一个一级标题（或第一个非空行）是片头标题，`##`/`###` 是片内小节、`-`/`*` 开头是项目符号、其余是正文。"+
			"这一版只落文字版式（标题/小节/项目符号/正文），不嵌图、不渲染表格。"+
			"要改已有 pptx 请用 doc_patch；本工具只负责从零新建。",
		false, "doc_proc",
		services.Schema(services.Obj(
			"path", services.Str("新演示文稿路径，扩展名必须是 pptx"),
			"markdown", services.Str("演示文稿内容（Markdown）；用 `---` 或在 `#` 处切分幻灯片"),
			"title", services.Str("演示文稿标题（写进文档属性，可省略）"),
		), "path", "markdown"))}
}

func (t *pptWriteTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("path"), []string{"pptx"})
	if err != nil {
		return fmt.Sprintf("生成失败：%s", err), nil
	}
	md := args.Str("markdown")
	if strings.TrimSpace(md) == "" {
		return "生成失败：markdown 参数不能为空", nil
	}
	slides := pptxgen.ParseMarkdown(md)
	if len(slides) == 0 {
		return "生成失败：没有解析出任何幻灯片（至少写一张，用 `---` 或 `#` 切分）", nil
	}
	// 主题传零值：这枚工具手上只有 Markdown，没有任何模板 CSS 可读，
	// 而 pptxgen 每一格都按「零值＝不改」判——出厂那套字族与配色必须原样留着。
	if err := pptxgen.Build(outAbs, slides, args.Str("title"), pptxgen.Theme{}); err != nil {
		return fmt.Sprintf("生成失败：%s", err), nil
	}
	return jsonResult(map[string]any{
		"path":        outRel,
		"format":      "pptx",
		"written":     true,
		"slide_count": len(slides),
	}), nil
}

// ─────────────────────────────────────────────────────────── Markdown → 结构
//
// 切分规则住在 docproc/pptxgen（ParseMarkdown），这里只做调用：画布上的「文档转换」节点
// 走的是同一个函数，两条出口的幻灯片张数必须一致。
