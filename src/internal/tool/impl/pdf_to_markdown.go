package impl

// pdf_to_markdown：把 PDF 文件通过大模型转成结构化 Markdown。
//
// 背景：对话附件上传的 PDF 现已在上传时由 docproc 提取正文并随附件内联进提示词
// （与 omlx「附加文档」一致），模型直接读到内容，不再需要为附件 PDF 调本工具。
// 本工具保留，用于读取**工作区路径**下的 PDF，或在需要再次按需取正文时按 attachment_id 重读。
//
// 不论哪种入口，都按 5 页一段交给大模型整理结构、再按页序合并为整份 Markdown。
// 分段 / 合并 / 退路逻辑见 pdfLLMPagesPerCall / pdfToMarkdownViaLLM。

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ledongthuc/pdf"
	clientimpl "github.com/mowen/mowen-go/src/internal/client/impl"
	"github.com/mowen/mowen-go/src/internal/client/model"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// pdfLLMPagesPerCall 每次送给大模型转写的页数。
const pdfLLMPagesPerCall = 5

// pdfMDChat PDF→Markdown 用到的最小模型口（spi.ModelClient 天然满足；测试桩只需实现这一个方法）。
type pdfMDChat interface {
	Chat(req *model.ChatRequest) (*model.ChatResponse, error)
}

// pdfMDSystemPrompt 转写提示词：只整理结构，不许改写内容——这是附件正文，
// 模型每添一句原文没有的话，后面就会把那句当成用户文档里的事实。
const pdfMDSystemPrompt = "你是 PDF→Markdown 转写器。用户给你一份 PDF 若干页逐页提取的纯文本，" +
	"请把它整理成结构清晰的 Markdown：恢复标题层级、列表和表格（表格用 Markdown 表格），保持段落与页序；" +
	"页眉、页脚、页码和重复水印可以丢弃。" +
	"除此之外不改写、不翻译、不总结、不补充原文没有的内容；无法识别的字符原样保留。" +
	"只输出 Markdown 正文，不要任何解释，不要代码围栏。"

// pdfMDClientResolver 解析转写客户端；测试可临时替换成桩。
var pdfMDClientResolver = func(cfgs daosvc.IModelConfigDao) pdfMDChat {
	return pdfMDLLMClient(cfgs)
}

// pdfToMarkdownTool 把上传的 PDF 附件转成结构化 Markdown（function calling）。
type pdfToMarkdownTool struct {
	*services.BaseTool
	modelConfigs daosvc.IModelConfigDao
}

// NewPdfToMarkdownTool 构造。modelConfigs 用于解析全局默认模型（PDF→Markdown 用的模型从它来）。
func NewPdfToMarkdownTool(modelConfigs daosvc.IModelConfigDao) *pdfToMarkdownTool {
	return &pdfToMarkdownTool{
		BaseTool: services.NewBaseTool("pdf_to_markdown",
			"将 PDF 文件转换为结构化 Markdown。两种用法：① 传 attachment_id 重新读取已上传的 PDF"+
				"（形如 up_xxx.pdf）；② 传 path 读取工作区里的 PDF 文件。"+
				"注意：通过对话附件上传的 PDF 在提交时已自动提取正文并注入对话，无需再调本工具；"+
				"本工具适用于工作区内的 PDF 或需要再次按需取正文的场景。"+
				"服务端按每 5 页一段交给大模型整理结构（恢复标题/列表/表格），再按页序合并为整份 Markdown 返回。",
			true, "media_doc",
			services.Schema(services.Obj(
				"attachment_id", services.Str("已上传 PDF 的附件 id（形如 up_xxx.pdf）；与 path 二选一。"),
				"path", services.Str("工作区里的 PDF 文件路径（与 attachment_id 二选一）。"),
			), "attachment_id")),
		modelConfigs: modelConfigs,
	}
}

// Execute 执行：解出 PDF 路径 → 取逐页文本层 → 交给大模型按 5 页一段转写 → 合并返回。
func (t *pdfToMarkdownTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	id := args.Str("attachment_id")
	var abs string
	var err error
	if id != "" {
		abs, err = ctx.ResolveUpload(id)
	} else if p := args.Str("path"); p != "" {
		// 兼容工作区内的 PDF 文件（与 pdf_page_count 等工具同口径）。
		abs, err = ctx.Resolve(p)
	} else {
		return "请提供 attachment_id（上传 PDF 后得到的附件 id，形如 up_xxx.pdf）", nil
	}
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(filepath.Ext(abs), ".pdf") {
		return fmt.Sprintf("pdf_to_markdown 只支持 PDF 文件，收到的是 %s", filepath.Ext(abs)), nil
	}
	client := pdfMDClientResolver(t.modelConfigs)
	if client == nil {
		return "PDF→Markdown 模型未配置或未启用（请在模型设置中配置默认模型，或设置环境变量 MOWEN_PDF_MD_LLM=1 启用）", nil
	}
	pages, err := pdfPageTexts(abs)
	if err != nil {
		return "", fmt.Errorf("读取 PDF 文本层失败：%w", err)
	}
	hasText := false
	for _, p := range pages {
		if p != "" {
			hasText = true
			break
		}
	}
	if !hasText {
		return "这份 PDF 没有可提取的文本层（可能是扫描件），无法转写为 Markdown，建议先做 OCR 再上传。", nil
	}
	md, err := pdfToMarkdownViaLLM(client, pages, pdfLLMPagesPerCall)
	if err != nil {
		return "", fmt.Errorf("PDF 转 Markdown 失败：%w", err)
	}
	return md, nil
}

// pdfMDLLMClient 从全局默认模型配置解析出转写客户端；任何一环不可用都回 nil。
//
// MOWEN_PDF_MD_LLM=0 显式关掉这条路：全新数据根会把全局默认种子成一台内网模型，
// 验收 / 测试环境不该去敲那台机器；工具随之回「模型未启用」的友好提示。
func pdfMDLLMClient(cfgs daosvc.IModelConfigDao) pdfMDChat {
	if os.Getenv("MOWEN_PDF_MD_LLM") == "0" {
		return nil
	}
	if cfgs == nil {
		return nil
	}
	row, err := cfgs.GetGlobalDefault()
	if err != nil || row == nil {
		return nil
	}
	mc := row.ToModelConfig()
	if !mc.Usable() {
		return nil
	}
	cl, err := clientimpl.Create(mc)
	if err != nil {
		return nil
	}
	return cl
}

// pdfPageTexts 逐页提取 PDF 文本层，返回长度=页数的切片；提取失败或没有文本层的页是空串。
func pdfPageTexts(abs string) ([]string, error) {
	f, r, err := pdf.Open(abs)
	if err != nil {
		return nil, fmt.Errorf("打开 PDF 失败：%w", err)
	}
	defer f.Close()
	total := r.NumPage()
	pages := make([]string, total)
	for i := 1; i <= total; i++ {
		text, perr := r.Page(i).GetPlainText(nil)
		if perr != nil {
			continue
		}
		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			continue
		}
		pages[i-1] = pdfNormalizePageText(trimmed)
	}
	return pages, nil
}

// pdfNormalizePageText 按词收拢文本层的连续空白（文本层里字距是坐标不是字符，
// 不收会得到「提 取 文 本」这种输出，喂给模型既费 token 又碍转写）。
func pdfNormalizePageText(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.Join(strings.Fields(l), " ")
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n")
}

// pdfToMarkdownViaLLM 把逐页文本按 pagesPerCall 页一段交给大模型转写，按页序合并成整份 Markdown。
// 任何一段失败即整体失败（回错）：半份 Markdown 比没有正文更危险——缺的后半段会被当成不存在。
func pdfToMarkdownViaLLM(client pdfMDChat, pages []string, pagesPerCall int) (string, error) {
	if client == nil {
		return "", fmt.Errorf("模型客户端不可用")
	}
	if pagesPerCall <= 0 {
		pagesPerCall = pdfLLMPagesPerCall
	}
	var out []string
	for start := 0; start < len(pages); start += pagesPerCall {
		end := start + pagesPerCall
		if end > len(pages) {
			end = len(pages)
		}
		md, err := pdfChunkViaLLM(client, pages[start:end], start+1)
		if err != nil {
			return "", fmt.Errorf("第 %d–%d 页转写失败：%w", start+1, end, err)
		}
		out = append(out, strings.TrimSpace(md))
	}
	return strings.Join(out, "\n\n"), nil
}

// pdfChunkViaLLM 转写一段（≤pagesPerCall 页）。页与页之间用【第 N 页】标界，
// 模型才知道哪里断页、扫描页该留什么标记。
func pdfChunkViaLLM(client pdfMDChat, chunk []string, firstPage int) (string, error) {
	var b strings.Builder
	b.WriteString("以下是一份 PDF 的第 " + strconv.Itoa(firstPage) + "–" + strconv.Itoa(firstPage+len(chunk)-1) +
		" 页逐页提取的文本，请转成 Markdown。\n")
	for i, p := range chunk {
		n := firstPage + i
		b.WriteString("\n【第 " + strconv.Itoa(n) + " 页】\n")
		if strings.TrimSpace(p) == "" {
			b.WriteString("（此页没有文本层，可能是扫描件或图片页：输出时原样保留一行「[第 " +
				strconv.Itoa(n) + " 页没有文本层]」）\n")
			continue
		}
		b.WriteString(p + "\n")
	}
	resp, err := client.Chat(&model.ChatRequest{
		Messages: []model.ChatMessage{
			model.SystemMessage(pdfMDSystemPrompt),
			model.UserMessage(b.String()),
		},
	})
	if err != nil {
		return "", err
	}
	md := strings.TrimSpace(resp.Content)
	if md == "" {
		return "", fmt.Errorf("模型返回空内容")
	}
	return md, nil
}
