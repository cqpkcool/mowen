package impl

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mowen/mowen-go/src/internal/htmlprint"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// htmlToPdfTool 把一份 HTML 无头打印成 PDF（带可选文本层）。
//
// 打印那一手（起无头浏览器实例、导航、Page.printToPDF）已沉到 src/internal/htmlprint：
// 画布上的「文档转换」节点不调 LLM，却要交同一份 PDF，两处各写一遍打印参数迟早分叉。
// 这一层只剩工具该管的事：沙箱内的输入/输出解析、扩展名闸、回执形状。
//
// 用哪一枚浏览器由 htmlprint 那三档定（随包捆绑的那枚优先，本机浏览器只是应急回退），
// 实际用的那一枚连同版本一起进回执的 engine 字段。
//
// 简历画布里它是 resume.html → resume.pdf 的唯一出口。
type htmlToPdfTool struct{ *services.BaseTool }

// NewHtmlToPdfTool HTML → PDF（无头浏览器打印，带文本层）。
func NewHtmlToPdfTool() *htmlToPdfTool {
	return &htmlToPdfTool{BaseTool: services.NewBaseTool("html_to_pdf",
		"把一份 HTML 文件无头打印成 PDF（带可选文本层，可被搜索/复制）：拉起一个独立的无头浏览器实例"+
			"（优先用随程序分发的那枚，没有才回退本机 Chrome/Chromium，不使用 Edge），"+
			"导航到该 HTML、等页面渲染完成后调用 Page.printToPDF，把得到的 PDF 字节写进输出路径。"+
			"HTML 必须是**单文件、样式内联**（简历画布里写简历 HTML 的那条规矩：不许引外部 CDN / 外链字体 / 外链图片，"+
			"否则这份 PDF 在没网的机器上就是白页，而模型自己看不出来）。"+
			"输入与输出都在工作目录沙箱内：path 是输入 HTML，out 是输出 PDF（省略时与输入同名、扩展名换成 .pdf）。"+
			"paper 可选 a4（默认）或 letter，写了别的一律报死而不是悄悄按 a4 打；background 默认 true（连同 CSS 背景色一起打印）。"+
			"这一枚工具是简历画布把 resume.html 落成 resume.pdf 的唯一出口。",
		false, "doc_proc",
		services.Schema(services.Obj(
			"path", services.Str("输入 HTML 文件路径（.html/.htm）"),
			"out", services.Str("输出 PDF 路径（省略时与输入同名、扩展名换成 .pdf）"),
			"paper", services.Str("纸张尺寸：a4（默认）或 letter"),
			"background", services.Bool("是否打印 CSS 背景色与背景图，默认 true"),
		), "path"))}
}

func (t *htmlToPdfTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, inRel, err := mediaResolveInput(ctx, args.Str("path"))
	if err != nil {
		return fmt.Sprintf("生成失败：%s", err), nil
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(inAbs), "."))
	if ext != "html" && ext != "htm" {
		return "生成失败：html_to_pdf 的输入必须是 .html 或 .htm 文件", nil
	}
	outRaw := strings.TrimSpace(args.Str("out"))
	if outRaw == "" {
		outRaw = strings.TrimSuffix(inAbs, filepath.Ext(inAbs)) + ".pdf"
	}
	outAbs, outRel, err := mediaResolveOutput(ctx, outRaw, []string{"pdf"})
	if err != nil {
		return fmt.Sprintf("生成失败：%s", err), nil
	}

	paper := strings.ToLower(strings.TrimSpace(args.Str("paper")))
	if paper == "" {
		paper = htmlprint.DefaultPaper
	}
	pdf, engine, err := htmlprint.Print(inAbs, htmlprint.Options{Paper: paper, Background: args.BoolOr("background", true)})
	if err != nil {
		return fmt.Sprintf("生成失败：%s", err), nil
	}
	if err := os.WriteFile(outAbs, pdf, 0644); err != nil {
		return fmt.Sprintf("生成失败：写入 %s 失败：%s", outRel, err), nil
	}
	return jsonResult(map[string]any{
		"path":    outRel,
		"format":  "pdf",
		"written": true,
		"bytes":   len(pdf),
		"source":  inRel,
		"paper":   paper,
		// engine 是实际跑起来的那枚浏览器（bundled/<版本> 或 system/<版本>）。
		// 模型侧也要能看见它：同一份 HTML 由两枚不同代次的浏览器打印会得到不同分页，
		// 而回执上没这一行的话，「PDF 又走形了」这条线索只能靠猜。
		"engine": engine.Mark(),
	}), nil
}
