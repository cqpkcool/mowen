package tplimport

// source.go：上传的「文档 → HTML」这一段（2026-10-23 用户裁定「可上传 pdf / docx / ppt，
// 按不同类型走不同方式，都是先转成 HTML，再由本包整理成 HTML 模板 + 配套数据 JSON」）。
//
// 为什么这一段要住在本包而不是散在 handler 里：
//  1. 它是**同一个按钮的同一趟活**：选一种文档 → 转成 HTML → Run 整理成模板 + 数据。
//     把「转」留在 handler、把「整理」留在这里，用户得到的回执就要由两处拼出来，
//     而两处对「这一趟到底干了什么」的说法一定会漂。
//  2. 转出来的 HTML 由 Run 的那三档判据接着走（成品文档 ⇒ convert 档），
//     所以这一段**不需要自己的判据**：它只回答「这些字节现在是 HTML 了」。
//
// 四条分类型的路，各走各的（改任一条前先读它头上那条理由）：
//  · .html/.htm —— 原样采用：它本来就是 HTML，转一道只是给用户平添一次「被改写」的风险。
//  · .docx      —— 本地排版引擎（wordproc）把**整篇**排成带内联样式的 HTML，一个模型请求都不发。
//                  2026-10-27 用户裁定退回这一条（此前那版是「只把首页到第一个章节结尾交给视觉
//                  模型还原」）：那样做会把一份文档切成**两套排版体系**——前半是视觉模型照页面图
//                  重写的 px 样式（还带着一页 1169px 的定高容器），后半是引擎直出的 pt 内联样式，
//                  而正文一个字节都不在前半那个容器里。用户在预览里看到的就是「封面那一页大片
//                  纯白 + 下面正文全宽铺开」。前后它不是一份文档的样子。
//  · .pptx      —— 本地排版引擎（slideproc）画成绝对定位的 HTML，同理不调模型。
//  · .pdf       —— **逐页转图 → 视觉模型还原成 HTML**（用户指定）：PDF 是排版结果而不是文档结构，
//                  文本层还常缺 ToUnicode（提出来是乱码），而页面图没有这两个前提——
//                  模型看的是画，字是画上的形状。
//  · .ppt（旧二进制）—— 明确拒：这一层没有读者，话术里指一条「另存为 .pptx」的路（见 KindOf）。

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/docproc"
	"github.com/mowen/mowen-go/src/internal/slideproc"
	"github.com/mowen/mowen-go/src/internal/wordproc"
	wspi "github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// Kind 一份上传文档的类型（决定它走哪条「转成 HTML」的路）。
type Kind string

const (
	// KindHTML 网页文档：原样采用。
	KindHTML Kind = "html"
	// KindDocx Word 文档：由 wordproc 排成 HTML。
	KindDocx Kind = "docx"
	// KindPptx 演示文稿：由 slideproc 画成 HTML。
	KindPptx Kind = "pptx"
	// KindPDF PDF：逐页转图 → 视觉模型还原成 HTML。
	KindPDF Kind = "pdf"
	// KindPPTLegacy 旧版 .ppt（二进制）：这一层没有读者。
	KindPPTLegacy Kind = "ppt"
	// KindUnknown 认不出来（含压根没有扩展名）。
	KindUnknown Kind = ""
)

// String 字面值（进回包与日志）。
func (k Kind) String() string { return string(k) }

// Label 这一类的人话名字（进报错与回执）。
func (k Kind) Label() string {
	switch k {
	case KindHTML:
		return "HTML 文档"
	case KindDocx:
		return "Word 文档(.docx)"
	case KindPptx:
		return "演示文稿(.pptx)"
	case KindPDF:
		return "PDF 文档"
	case KindPPTLegacy:
		return "旧版演示文稿(.ppt)"
	default:
		return "不认得的文档"
	}
}

// KindOf 按扩展名认类型；认不出回 KindUnknown。
//
// 大小写不敏感：Windows 上另存出来的经常是 .DOCX / .PDF，按字面比会把一份完全合规的文档拒掉，
// 而用户看不出他那份与示例的差别在哪。
func KindOf(name string) Kind {
	switch strings.ToLower(strings.TrimSpace(filepath.Ext(name))) {
	case ".html", ".htm":
		return KindHTML
	case ".docx":
		return KindDocx
	case ".pptx":
		return KindPptx
	case ".pdf":
		return KindPDF
	case ".ppt":
		return KindPPTLegacy
	}
	return KindUnknown
}

// maxPDFPages 一份 PDF 最多转前几页。
//
// 取 8 而不是「全转」：页面图是逐张进模型上下文的，一百页的路演稿转出来是几十 MB 的 base64，
// 既撑爆上下文，也不是这一格要的东西（这一格要的是简历/文档版式，前几页就够看出它的版式）；
// 截了必须在回执里点名，否则用户会以为自己那份只有这几页（见 ToHTMLResult.Pages）。
const maxPDFPages = 8

// ToHTMLRequest 一次「文档 → HTML」的入参。
type ToHTMLRequest struct {
	// Name 上传的文件名（已净化）。只用于判类型与进回执，不用于落盘。
	Name string
	// Raw 上传的字节。
	Raw []byte
	// Prompt 用户在面板上写的那句提示词，可空。
	Prompt string
	// Model 模型名（PDF 那一趟要用；其余几趟不用模型）。
	Model string
	// Temperature 采样温度，沿用该员工的模型配置。
	Temperature float64
	// MaxTokens 单次响应上限；<=0 表示不指定。
	MaxTokens int
	// SupportsImages 该模型是否吃视觉输入。PDF 那一趟**必须**走图，
	// 这一格为 false 时报死而不是静默改成「不带图发一次」——不带图发一次，
	// 模型只能凭文件名编一份 HTML，那是一条没有回执的编造。
	// Word 那一趟完全不用模型（2026-10-27 起），这一格对它不生效。
	SupportsImages bool
	// Sink 会话档案的出口，可空。这一趟上报两样：PDF 的页面图（喂给模型的那几张照片）
	// 与转出来的 HTML 底稿。见 sink.go 文件头与 ArtifactDraft/ArtifactPage。
	Sink SessionSink
}

// ToHTMLResult 一次「文档 → HTML」的产出。
type ToHTMLResult struct {
	// Kind 走的哪一条路。
	Kind Kind
	// HTML 转出来的 HTML 源码（交给 Run 接着整理）。
	HTML string
	// Route 这一步干了什么的人话（进回执，用户要看得见「我这份是被怎么处理的」）。
	Route string
	// Pages PDF 的实际总页数（非 PDF 为 0）。
	Pages int
	// PagesUsed PDF 实际转了几页（非 PDF 为 0）。
	PagesUsed int
}

// ToHTML 把一份上传的文档转成 HTML 源码。
//
// 终态只有两种：转成了一份非空 HTML，或出错（这一层一个字节都不写盘，与 Run 同一条口径）。
// 没有「退回原文」那一档：转不动就说转不动，把一份转不动的原文塞给 Run，
// 得到的会是「模型照着一堆乱码整理出来的模板」——那比一句报错糟得多。
//
// 这一枚只做「档案那一笔落在最后一处」这件事：四条路各自 return，底稿却在档案里只有一个名字
// （draft.html）。把上报写进四条路里就是四份迟早各漂各的落点，尤其 .html 那一条
// 直接 return 上传原文——它连一个转换步骤都没有，最容易忘了报。
func ToHTML(cli Chat, req ToHTMLRequest) (*ToHTMLResult, error) {
	res, err := convertToHTML(cli, req)
	if res != nil && strings.TrimSpace(res.HTML) != "" {
		reportArtifact(req.Sink, ArtifactDraft, "draft.html", []byte(res.HTML))
	}
	return res, err
}

// convertToHTML 按扩展名分派那四条路。判据与理由逐条写在它自己的 return 上面，口径见 ToHTML。
func convertToHTML(cli Chat, req ToHTMLRequest) (*ToHTMLResult, error) {
	if len(req.Raw) == 0 {
		return nil, errors.New("上传的文档是空的，没有可转换的内容")
	}
	k := KindOf(req.Name)
	switch k {
	case KindHTML:
		return &ToHTMLResult{Kind: k, HTML: string(req.Raw),
			Route: "上传的就是 HTML，原样作为整理输入"}, nil
	case KindDocx:
		// 整篇由本地排版引擎直出：body 与版式逐字来自文档里的真字节，不经过模型
		// （2026-10-27 退回；此前那版的做法与它被退掉的理由见本文件头 .docx 那一条）。
		html, err := wordprocToHTML(req.Raw)
		if err != nil {
			return nil, err
		}
		return &ToHTMLResult{Kind: k, HTML: html,
			Route: "这份 Word 整份由本地排版引擎排成 HTML，正文与版式逐字来自文档原文（不调模型）"}, nil
	case KindPptx:
		html, err := slideprocToHTML(req.Raw)
		if err != nil {
			return nil, err
		}
		return &ToHTMLResult{Kind: k, HTML: html,
			Route: "由本地排版引擎把这份演示文稿画成 HTML"}, nil
	case KindPDF:
		return pdfToHTML(cli, req)
	case KindPPTLegacy:
		return nil, errors.New("旧版 .ppt 是二进制格式，这一条路上没有读者（.pptx 才有）：" +
			"请用 PowerPoint 把它另存为 .pptx 再上传")
	}
	return nil, errors.New("认不出这份文档的类型（" + extOf(req.Name) +
		"）：这一格只收 HTML / PDF / Word(.docx) / 演示文稿(.pptx)")
}

// extOf 报错里那一句「扩展名是 X」：没有扩展名要单独说，否则报错里出现「扩展名 」这种空档。
func extOf(name string) string {
	if e := strings.TrimSpace(filepath.Ext(name)); e != "" {
		return e
	}
	return "没有扩展名"
}

// inlineImageRe 内联图片的 src（`data:image/...;base64,一串`）。
//
// 为什么要把它从排版引擎转出来的 HTML 里抹掉：一份 PPT 转出来的 HTML 常常是好几 MB 的 base64，
// 而这一步的产出要**整份进提示词**（tplimport.MaxHTMLBytes 只有 512KB）——不抹，用户拿到的是
// 一句「这份文档有 N KB，超过上限」，而他从没往文档里放过图片，那句报错他无从下手。
// 抹了也不损失什么：模型本来也复现不出那些像素，落成的模板要能离线渲染，
// 正如 PDF 那一趟的提示词里写的「页面上的图片一律不要」。
var inlineImageRe = regexp.MustCompile(`data:image/[A-Za-z0-9.+-]+;base64,[A-Za-z0-9+/=]+`)

// stripInlineImages 把内联图片换成一个空占位（保留 src 属性不被撑坏：不换会留下 src=""）。
// 返回 (处理后的 HTML, 抹掉了几处)，抹掉的处数进回执——用户得知道这份文档里的图被拿掉了。
func stripInlineImages(html string) (string, int) {
	n := len(inlineImageRe.FindAllString(html, -1))
	if n == 0 {
		return html, 0
	}
	return inlineImageRe.ReplaceAllString(html, "data:,"), n
}

// wordprocToHTML 一份 docx 的字节 → 带版式的 HTML。
func wordprocToHTML(raw []byte) (string, error) {
	var html string
	err := withTempFile(raw, ".docx", func(p string) error {
		r, err := wordproc.Default().RenderHTML(p, wspi.RenderOptions{})
		if err != nil {
			return fmt.Errorf("读取这份 Word 的版式失败：%w", err)
		}
		if r == nil || strings.TrimSpace(r.HTML) == "" {
			return errors.New("这份 Word 里没排出任何内容（可能是空的或只有图片）")
		}
		html = r.HTML
		return nil
	})
	if err != nil {
		return "", err
	}
	return ensureHTMLDoc(stripInlineImagesFor(html), "Word 文档"), nil
}

// slideprocToHTML 一份 pptx 的字节 → 带版式的 HTML。
func slideprocToHTML(raw []byte) (string, error) {
	var html string
	err := withTempFile(raw, ".pptx", func(p string) error {
		v, err := slideproc.Render(p, slideproc.Options{})
		if err != nil {
			return fmt.Errorf("读取这份演示文稿的版式失败：%w", err)
		}
		if v == nil || strings.TrimSpace(v.HTML) == "" {
			return errors.New("这份演示文稿里没画出任何内容（可能一页都没有）")
		}
		html = v.HTML
		return nil
	})
	if err != nil {
		return "", err
	}
	return ensureHTMLDoc(stripInlineImagesFor(html), "演示文稿"), nil
}

// stripInlineImagesFor 只抹图、不报数：这两条路的回执由调用方拼，抹掉几处只在
// 「抹掉了很多处」时才值得念（见 ToHTMLResult.Route），单独回一个数反而让两条路签名不一致。
func stripInlineImagesFor(html string) string {
	out, _ := stripInlineImages(html)
	return out
}

// withTempFile 把内存里那份字节按给定扩展名落成一份临时文件，交 fn 用完即删。
//
// 扩展名必须照真格式给：两个排版引擎都是**按扩展名**选实现的（wordproc.Pick / slideproc.Owns），
// 写成 .tmp 它们会回「这一条路上没有实现」，而那句报错看着像模块坏了。
func withTempFile(raw []byte, ext string, fn func(path string) error) error {
	dir, err := common.MkdirTemp("mowen-tplsrc-")
	if err != nil {
		return fmt.Errorf("建临时目录失败：%w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	p := filepath.Join(dir, "src"+ext)
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		return fmt.Errorf("落临时文件失败：%w", err)
	}
	return fn(p)
}

// pdfToHTML PDF：逐页转图 → 视觉模型还原成 HTML。
func pdfToHTML(cli Chat, req ToHTMLRequest) (*ToHTMLResult, error) {
	if cli == nil {
		return nil, errors.New("没有可用的模型客户端，无法把 PDF 还原成 HTML")
	}
	if !req.SupportsImages {
		return nil, errors.New("当前这个模型配置没有开视觉输入（imageUrlEnabled），" +
			"而 PDF 这一趟必须把页面图交给模型看：请在模型设置里启用，或改上传 Word / HTML")
	}
	imgs, err := docproc.PageImages(req.Raw, docproc.PageImageOptions{MaxPages: maxPDFPages})
	if err != nil {
		return nil, fmt.Errorf("把这份 PDF 逐页转成图片失败：%w", err)
	}
	if len(imgs.Pages) == 0 {
		return nil, errors.New("这份 PDF 一页图都没转出来（文件可能已损坏）")
	}
	// 页面图逐张进档案：它是这一趟**唯一**的输入，出了「模型把第二页抄到第一页」这类争议，
	// 只有把这些图重新看一遍才能判。刻意不落原始 PDF——档案记的是「模型看见了什么」。
	for i, b := range imgs.Pages {
		reportArtifact(req.Sink, ArtifactPage, fmt.Sprintf("pages/page-%d.png", i+1), b)
	}
	html, err := htmlFromPageImages(cli, imgs.Pages, imgs.Total, req)
	if err != nil {
		return nil, err
	}
	route := fmt.Sprintf("把这份 PDF 的 %d 页逐页转成图片后交给视觉模型还原成 HTML", imgs.Total)
	if imgs.Total > len(imgs.Pages) {
		route = fmt.Sprintf("这份 PDF 共 %d 页，只把前 %d 页转成图片交给视觉模型还原成 HTML",
			imgs.Total, len(imgs.Pages))
	}
	return &ToHTMLResult{Kind: KindPDF, HTML: html, Route: route,
		Pages: imgs.Total, PagesUsed: len(imgs.Pages)}, nil
}

// pdfSystemPrompt PDF 页面图 → HTML 的系统提示词。
//
// 三条硬要求各挡一种静默失败：
//
//	· 「照图上抄，不许改写/补充」——模型添一句图上没有的话，下一步整理模板时那句话就变成了
//	  这份文档里的事实（与 pdf_to_markdown 那条同一条纪律）；
//	· 「不要图片、不要外链」——这是要落成简历模板的，模板必须能离线渲染、能打印成 PDF；
//	· 「只输出一份完整 HTML」——交片段或交一段说明，下一步 Run 拿到的是没有 body 的东西，
//	  而它只会报「文档是空的」，用户看不出根因在这一趟。
const pdfSystemPrompt = "你是 PDF → HTML 的还原工程师。用户给你一份 PDF 若干页的**页面图**（按页序），" +
	"你要输出一份能在浏览器里原样呈现这些页面的 HTML。\n" +
	"要求：\n" +
	"- 版式、层级、字号、配色照图上看到的来；文字照图上抄，不翻译、不改写、不总结、" +
	"不补充图上没有的内容；看不清的地方留空，不要猜。\n" +
	"- 多页按顺序排成一竖列，每张页面用一个 <section> 分开。\n" +
	"- 样式全部写进 <head> 里的一个 <style> 块：不引外链 CSS、不引 JS、不引外部字体；" +
	"页面上的图片一律不要（用色块或留白代替它占的位置）——这份 HTML 要能离线渲染、能直接打印成 PDF。\n" +
	"- 表格用真正的 <table><thead><tbody><tr><th><td> 标记（表头行用 <th>），不要改成 div 网格；\n" +
	"- 标题用 <h1>~<h6> 表示层级（对应原文档的 1/2/3 级），并为每个标题元素加 `data-outline=\"N\"`" +
	"（N 从 0 起，0＝最高级）和一个唯一 `id` 属性，便于目录导航；\n" +
	"- 只输出一份**完整**的 HTML（<!doctype html> 到 </html>），不要任何解释，不要用 ``` 围栏。"

// htmlFromPageImages 把若干页图交给视觉模型，换回一份 HTML。
func htmlFromPageImages(cli Chat, pages [][]byte, total int, req ToHTMLRequest) (string, error) {
	images := make([]clientmodel.ImageRef, 0, len(pages))
	for i, b := range pages {
		images = append(images, clientmodel.ImageRef{
			Name:    fmt.Sprintf("第%d页.png", i+1),
			MIME:    "image/png",
			DataURL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(b),
		})
	}
	messages := []clientmodel.ChatMessage{
		clientmodel.SystemMessage(pdfSystemPrompt),
		{Role: clientmodel.RoleUser, Content: pdfUserPrompt(req.Name, len(pages), total, req.Prompt),
			Images: images},
	}
	cr, err := buildmessage.Default().BuildRequest(messages, buildmessage.Request{
		Model: buildmessage.ModelSpec{
			Model:           req.Model,
			Temperature:     req.Temperature,
			MaxTokens:       req.MaxTokens,
			SupportsImages:  true,
			ImageURLEnabled: true,
		},
	})
	if err != nil {
		return "", fmt.Errorf("构造 PDF 还原请求失败：%w", err)
	}
	resp, err := cli.Chat(cr)
	if err != nil {
		return "", fmt.Errorf("调用模型把 PDF 还原成 HTML 失败：%w", err)
	}
	// 这一轮的 token 读数只有这里能拿到。它不产工具调用，所以记的是正文那一段
	// （reportAssistant 在 Name 为空时取 Content）。
	reportAssistant(req.Sink, PhaseConvert, resp, 0)
	html := stripHTMLFence(resp.Content)
	if strings.TrimSpace(html) == "" {
		if resp != nil && resp.Truncated() {
			return "", errors.New("模型这一次的回复被 max_tokens 截断了，没有交出 HTML")
		}
		return "", errors.New("模型没有交出 HTML（回的是一段话）")
	}
	if !strings.Contains(html, "<") {
		return "", errors.New("模型交回来的东西里一处 HTML 标签都没有")
	}
	return html, nil
}

// pdfUserPrompt PDF 那一趟的用户消息：这份是什么、给了几页、用户那句要求。
func pdfUserPrompt(name string, used, total int, hint string) string {
	var sb strings.Builder
	sb.WriteString("这份文档叫「" + name + "」，共 " + strconv.Itoa(total) + " 页，下面是按页序给出的页面图")
	if total > used {
		sb.WriteString("（只给了前 " + strconv.Itoa(used) + " 页，剩下的不必虚构）")
	}
	sb.WriteString("。\n\n## 用户的要求\n")
	if s := strings.TrimSpace(hint); s == "" {
		sb.WriteString("（没写，按图上看到的原样还原）\n")
	} else {
		sb.WriteString(s + "\n")
	}
	sb.WriteString("\n请把这些页面还原成一份完整的 HTML 文档（不是片段）。")
	return sb.String()
}

// stripHTMLFence 去掉模型爱加的 ```html / ``` 围栏。
//
// 只认「以围栏开头」这一种：正文里出现 ``` 是别的意思（代码块），按「第一次出现的位置」切
// 会把一份带代码示例的简历拦腰截断——宁可留着围栏让 Run 那侧的判据去点名，也不要误切。
func stripHTMLFence(s string) string {
	t := strings.TrimSpace(s)
	if !strings.HasPrefix(t, "```") {
		return t
	}
	nl := strings.IndexByte(t, '\n')
	if nl < 0 {
		return ""
	}
	body := t[nl+1:]
	if i := strings.LastIndex(body, "```"); i >= 0 {
		body = body[:i]
	}
	return strings.TrimSpace(body)
}

// ensureHTMLDoc 排版引擎给的是一段片段（<div class="wp-doc">…），补成一份完整文档。
//
// 为什么要补：下一步 Run 要的是「一份 HTML 文档」，而它的提示词与判据都按整份文档写
// （<head> 里一个 <style>、@page A4）。递一段片段过去，模型拿到的是没有上下文的一截，
// 出来的模板会有两套互相打架的样式。已经是整份的（含 <html）就原样过，不重复套一层。
func ensureHTMLDoc(body, title string) string {
	if strings.Contains(strings.ToLower(body), "<html") {
		return body
	}
	return "<!DOCTYPE html>\n<html>\n<head>\n<meta charset=\"utf-8\">\n<title>" +
		htmlEscapeText(title) + "</title>\n</head>\n<body>\n" + body + "\n</body>\n</html>"
}

// htmlEscapeText 只转义那三个会破坏标签结构的字符（进 <title> 的那几个字）。
func htmlEscapeText(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return s
}
