package impl

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"github.com/ledongthuc/pdf"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

// ─────────────────────────────────────────────────────────── pdf_merge

type pdfMergeTool struct{ *services.BaseTool }

// NewPdfMergeTool 合并多个 PDF 为单个文件。
func NewPdfMergeTool() *pdfMergeTool {
	return &pdfMergeTool{BaseTool: services.NewBaseTool("pdf_merge",
		"合并多个 PDF 文件为一个。输入 input_paths（PDF 路径数组），输出 output_path（.pdf）。"+
			"按数组顺序拼接页面，保留各页原有内容。",
		false, "media_doc",
		services.Schema(services.Obj(
			"input_paths", services.Arr("要合并的 PDF 路径数组，按期望顺序", services.Str("PDF 文件路径")),
			"output_path", services.Str("合并结果输出路径（.pdf）"),
		), "input_paths", "output_path"))}
}

func (t *pdfMergeTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inputs := mediaCollectPaths(args, "input_paths", "inputs", "paths", "files")
	if len(inputs) == 0 {
		return "请提供 input_paths（PDF 路径数组）", nil
	}
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("output_path"), []string{"pdf"})
	if err != nil {
		return err.Error(), nil
	}
	resolved := make([]string, 0, len(inputs))
	for _, p := range inputs {
		a, _, e := mediaResolveInput(ctx, p)
		if e != nil {
			return fmt.Sprintf("输入文件无法解析：%s —— %s", p, e), nil
		}
		resolved = append(resolved, a)
	}
	conf := model.NewDefaultConfiguration()
	out, e := os.Create(outAbs)
	if e != nil {
		return fmt.Sprintf("创建输出失败：%s", e), nil
	}
	defer out.Close()
	if e := api.Merge("", resolved, out, conf, false); e != nil {
		return fmt.Sprintf("合并 PDF 失败：%s", e), nil
	}
	return jsonResult(map[string]any{
		"output": outRel,
		"sources": len(resolved),
	}), nil
}

// ─────────────────────────────────────────────────────────── pdf_compress

type pdfCompressTool struct{ *services.BaseTool }

// NewPdfCompressTool 压缩（优化）PDF：清理未引用对象并重编码流。
func NewPdfCompressTool() *pdfCompressTool {
	return &pdfCompressTool{BaseTool: services.NewBaseTool("pdf_compress",
		"压缩 / 优化 PDF：清理未引用对象、重压缩流，减小体积。输入 input_path，输出 output_path（.pdf）。",
		false, "media_doc",
		services.Schema(services.Obj(
			"input_path", services.Str("待压缩 PDF 路径"),
			"output_path", services.Str("压缩结果输出路径（.pdf）"),
		), "input_path", "output_path"))}
}

func (t *pdfCompressTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, _, err := mediaResolveInput(ctx, args.Str("input_path"))
	if err != nil {
		return err.Error(), nil
	}
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("output_path"), []string{"pdf"})
	if err != nil {
		return err.Error(), nil
	}
	conf := model.NewDefaultConfiguration()
	inF, e := os.Open(inAbs)
	if e != nil {
		return fmt.Sprintf("打开输入失败：%s", e), nil
	}
	defer inF.Close()
	outF, e := os.Create(outAbs)
	if e != nil {
		return fmt.Sprintf("创建输出失败：%s", e), nil
	}
	defer outF.Close()
	if e := api.Optimize(inF, outF, conf); e != nil {
		return fmt.Sprintf("压缩 PDF 失败：%s", e), nil
	}
	sizeBefore, sizeAfter := fileSize(inAbs), fileSize(outAbs)
	return jsonResult(map[string]any{
		"output":      outRel,
		"size_before": sizeBefore,
		"size_after":  sizeAfter,
		"saved_bytes": sizeBefore - sizeAfter,
	}), nil
}

// ─────────────────────────────────────────────────────────── pdf_page_count

type pdfPageCountTool struct{ *services.BaseTool }

// NewPdfPageCountTool 获取 PDF 页数。
func NewPdfPageCountTool() *pdfPageCountTool {
	return &pdfPageCountTool{BaseTool: services.NewBaseTool("pdf_page_count",
		"获取 PDF 文件页数。输入 path（PDF 路径），返回 pages。",
		true, "media_doc",
		services.Schema(services.Obj(
			"path", services.Str("PDF 文件路径"),
		), "path"))}
}

func (t *pdfPageCountTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, inRel, err := mediaResolveInput(ctx, args.Str("path"))
	if err != nil {
		return err.Error(), nil
	}
	conf := model.NewDefaultConfiguration()
	inF, e := os.Open(inAbs)
	if e != nil {
		return fmt.Sprintf("打开输入失败：%s", e), nil
	}
	defer inF.Close()
	n, e := api.PageCount(inF, conf)
	if e != nil {
		return fmt.Sprintf("读取页数失败：%s", e), nil
	}
	return jsonResult(map[string]any{"path": inRel, "pages": n}), nil
}

// ─────────────────────────────────────────────────────────── pdf_extract_text

type pdfExtractTextTool struct{ *services.BaseTool }

// NewPdfExtractTextTool 提取 PDF 文本（逐页，1-based 页码分隔）。
//
// 兼容策略（应对"别人扔来的各种 PDF"）：
//  1. 优先抽取文本层（ledongthuc/pdf，纯 Go，零外部依赖）；
//  2. 逐页探测文本层质量：空 / 仅空白 → 无文本层；替换符与控制字符占比过高 → 疑似编码乱码；
//  3. 文本层缺失或乱码，且环境装了 OCR 后端（pdftoppm + tesseract）时，自动栅格化该页并 OCR 兜底；
//     后端缺失则给出 ocr_recommended=true 与原因，绝不静默吐乱码。
func NewPdfExtractTextTool() *pdfExtractTextTool {
	return &pdfExtractTextTool{BaseTool: services.NewBaseTool("pdf_extract_text",
		"提取 PDF 文本。输入 path，可选 max_pages（默认全本）、ocr（文本层缺失/乱码时是否启用 OCR 兜底，默认开启）、ocr_lang（OCR 语言，默认 chi_sim+eng）。"+
			"返回逐页文本、文本层探测结论（text_layer: full/partial/none）与 ocr_recommended；扫描件无文本层时自动 OCR（若环境支持）。",
		true, "media_doc",
		services.Schema(services.Obj(
			"path", services.Str("PDF 文件路径"),
			"max_pages", services.Num("最多提取页数，默认全部"),
			"ocr", services.Bool("文本层缺失/乱码时是否启用 OCR 兜底，默认开启"),
			"ocr_lang", services.Str("OCR 语言包，默认 chi_sim+eng（如仅英文可填 eng）"),
		), "path"))}
}

func (t *pdfExtractTextTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, inRel, err := mediaResolveInput(ctx, args.Str("path"))
	if err != nil {
		return err.Error(), nil
	}
	maxPages := args.Int("max_pages")
	ocrWanted := true
	if args.Has("ocr") {
		ocrWanted = args.Bool("ocr")
	}
	ocrLang := args.Str("ocr_lang")
	if ocrLang == "" {
		ocrLang = "chi_sim+eng"
	}

	f, r, e := pdf.Open(inAbs)
	if e != nil {
		return fmt.Sprintf("打开 PDF 失败：%s", e), nil
	}
	defer f.Close()

	total := r.NumPage()
	limit := total
	if maxPages > 0 && maxPages < total {
		limit = maxPages
	}

	// 惰性探测 OCR 后端：缺失不影响文本层提取，仅影响兜底能力（对齐 findFFmpeg 的"缺则提示"模式）。
	raster, ocrBin, ocrErr := findOcrBackend()
	ocrAvailable := ocrErr == nil

	var sb strings.Builder
	pagesMeta := make([]map[string]any, 0, limit)
	noneCount, suspectCount := 0, 0
	ocrApplied := false

	for i := 1; i <= limit; i++ {
		if ctx != nil && ctx.Cancelled() {
			break
		}
		pt, perr := r.Page(i).GetPlainText(nil)
		if perr != nil {
			pagesMeta = append(pagesMeta, map[string]any{
				"page": i, "has_text": false, "chars": 0, "suspect": false, "ocr": false, "error": perr.Error(),
			})
			noneCount++
			sb.WriteString(fmt.Sprintf("--- Page %d ---\n[提取失败: %s]\n", i, perr))
			continue
		}
		hasText, suspect := pdfPageTextQuality(pt)
		if !hasText {
			noneCount++
		}
		if suspect {
			suspectCount++
		}

		pageText := pt
		ocrUsed := false
		// 文本层缺失或疑似乱码，且用户允许 + 后端可用 → OCR 兜底
		if ocrWanted && ocrAvailable && (!hasText || suspect) {
			if ot, oerr := pdfOcrPage(raster, ocrBin, inAbs, i, ocrLang); oerr == nil && strings.TrimSpace(ot) != "" {
				pageText = ot
				ocrUsed = true
				ocrApplied = true
				hasText = true
				suspect = false
			}
		}

		pagesMeta = append(pagesMeta, map[string]any{
			"page":     i,
			"has_text": hasText,
			"chars":    len(strings.TrimSpace(pt)),
			"suspect":  suspect,
			"ocr":      ocrUsed,
		})
		sb.WriteString(fmt.Sprintf("--- Page %d ---\n%s\n", i, pageText))
	}

	textLayer := "full"
	switch {
	case limit > 0 && noneCount == limit:
		textLayer = "none"
	case noneCount > 0 || suspectCount > 0:
		textLayer = "partial"
	}
	ocrRecommended := textLayer != "full"

	note := ""
	switch textLayer {
	case "full":
		note = "已完整提取文本层"
	case "partial":
		note = "部分页面缺少文本层或疑似编码异常，已尽量提取"
	case "none":
		note = "PDF 无可用文本层（疑似扫描件 / 图片型），需 OCR 才能识别文字"
	}
	if ocrRecommended && !ocrAvailable {
		note += "（当前环境未配置 OCR 后端：需安装 poppler 的 pdftoppm 与 tesseract 并含 chi_sim 语言包，配置后本工具会自动兜底）"
	} else if ocrApplied {
		note += "（OCR 已对缺失 / 乱码页面自动兜底）"
	}

	return jsonResult(map[string]any{
		"path":             inRel,
		"pages":            total,
		"extracted_pages":  limit,
		"truncated":        maxPages > 0 && maxPages < total,
		"text_layer":       textLayer,
		"ocr_recommended":  ocrRecommended,
		"ocr_available":    ocrAvailable,
		"ocr_applied":      ocrApplied,
		"pages_meta":       pagesMeta,
		"note":             note,
		"text":             sb.String(),
	}), nil
}

// ─────────────────────────────────────────────────────────── 文本层探测 / OCR 兜底

// pdfPageTextQuality 评估一页抽取文本是否"可用"。
// hasText：是否包含非空文本层内容；suspect：是否疑似乱码（替换符 / 控制字符占比过高）。
func pdfPageTextQuality(s string) (hasText, suspect bool) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return false, false
	}
	var letters, bad, total int
	for _, r := range trimmed {
		total++
		switch {
		case r == '�': // U+FFFD 替换符，常见于编码失败
			bad++
		case r == '\n' || r == '\t' || r == '\r' || r == ' ' || r == '　':
			// 空白不计入
		case unicode.IsControl(r):
			bad++
		default:
			letters++
		}
	}
	if total == 0 {
		return false, false
	}
	hasText = letters > 0
	if total > 0 && float64(bad)/float64(total) > 0.05 {
		suspect = true
	}
	return
}

const ocrHint = "未找到 OCR 后端（需要 poppler 的 pdftoppm 负责栅格化、tesseract 负责识别，且 tesseract 需含 chi_sim 语言包）。" +
	"安装后本工具会对无文本层的 PDF 自动 OCR；当前环境缺失，故仅给出文本层探测结论。"

// findOcrBackend 探测 OCR 后端（pdftoppm + tesseract），缺失时不报错，仅返回提示（对齐 findFFmpeg 模式）。
func findOcrBackend() (raster, ocr string, err error) {
	raster, _ = exec.LookPath("pdftoppm")
	ocr, _ = exec.LookPath("tesseract")
	if raster == "" || ocr == "" {
		return raster, ocr, fmt.Errorf("%s（pdftoppm=%q tesseract=%q）", ocrHint, raster, ocr)
	}
	return raster, ocr, nil
}

// pdfOcrPage 将 PDF 第 page 页栅格化后用 tesseract 识别，返回识别文本。
// 指定语言失败时回退到 tesseract 默认语言（eng），仍失败则返回错误交由上层决定是否兜底。
func pdfOcrPage(raster, ocr, inPDF string, page int, lang string) (string, error) {
	dir, err := os.MkdirTemp("", "pdfocr")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	prefix := filepath.Join(dir, "page")
	// pdftoppm：用 -f/-l 指定单页范围，-r 分辨率，-png 输出到 prefix
	if _, _, e := runCmd(raster, "-f", strconv.Itoa(page), "-l", strconv.Itoa(page), "-r", "300", "-png", inPDF, prefix); e != nil {
		return "", fmt.Errorf("栅格化第 %d 页失败: %s", page, e)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "*.png"))
	if len(matches) == 0 {
		return "", fmt.Errorf("栅格化第 %d 页未产生图片", page)
	}
	pngPath := matches[0]
	outPrefix := filepath.Join(dir, "ocr")
	args := []string{pngPath, outPrefix}
	if lang != "" {
		args = append(args, "-l", lang)
	}
	if _, _, e := runCmd(ocr, args...); e != nil {
		if lang != "" {
			// 回退默认语言
			if _, _, e2 := runCmd(ocr, pngPath, outPrefix); e2 != nil {
				return "", fmt.Errorf("tesseract 识别第 %d 页失败: %s", page, e2)
			}
		} else {
			return "", fmt.Errorf("tesseract 识别第 %d 页失败: %s", page, e)
		}
	}
	b, re := os.ReadFile(outPrefix + ".txt")
	if re != nil {
		return "", re
	}
	return string(b), nil
}

// ─────────────────────────────────────────────────────────── pdf_images_to_pdf

type pdfImagesToPdfTool struct{ *services.BaseTool }

// NewPdfImagesToPdfTool 多张图片各占一页合成 PDF。
func NewPdfImagesToPdfTool() *pdfImagesToPdfTool {
	return &pdfImagesToPdfTool{BaseTool: services.NewBaseTool("pdf_images_to_pdf",
		"把多张图片（png/jpg/bmp/gif/webp/tiff）各作为一页合成为一个 PDF。"+
			"输入 input_paths（图片路径数组），输出 output_path（.pdf）。",
		false, "media_doc",
		services.Schema(services.Obj(
			"input_paths", services.Arr("要合成的图片路径数组", services.Str("图片路径")),
			"output_path", services.Str("输出 PDF 路径（.pdf）"),
		), "input_paths", "output_path"))}
}

func (t *pdfImagesToPdfTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inputs := mediaCollectPaths(args, "input_paths", "inputs", "images", "paths")
	if len(inputs) == 0 {
		return "请提供 input_paths（图片路径数组）", nil
	}
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("output_path"), []string{"pdf"})
	if err != nil {
		return err.Error(), nil
	}
	files := make([]*os.File, 0, len(inputs))
	imgs := make([]io.Reader, 0, len(inputs))
	defer func() {
		for _, f := range files {
			f.Close()
		}
	}()
	for _, p := range inputs {
		a, _, e := mediaResolveInput(ctx, p)
		if e != nil {
			return fmt.Sprintf("图片无法解析：%s —— %s", p, e), nil
		}
		f, e := os.Open(a)
		if e != nil {
			return fmt.Sprintf("打开图片失败：%s", e), nil
		}
		files = append(files, f)
		imgs = append(imgs, f)
	}
	imp := pdfcpu.DefaultImportConfig()
	conf := model.NewDefaultConfiguration()
	outF, e := os.Create(outAbs)
	if e != nil {
		return fmt.Sprintf("创建输出失败：%s", e), nil
	}
	defer outF.Close()
	if e := api.ImportImages(nil, outF, imgs, imp, conf); e != nil {
		return fmt.Sprintf("图片转 PDF 失败：%s", e), nil
	}
	return jsonResult(map[string]any{
		"output":  outRel,
		"sources": len(imgs),
	}), nil
}

// ─────────────────────────────────────────────────────────── pdf_extract_pages

type pdfExtractPagesTool struct{ *services.BaseTool }

// NewPdfExtractPagesTool 抽取指定页到新 PDF。
func NewPdfExtractPagesTool() *pdfExtractPagesTool {
	return &pdfExtractPagesTool{BaseTool: services.NewBaseTool("pdf_extract_pages",
		"从 PDF 抽取指定页（1-based 页码数组）合成新 PDF。输入 input_path、pages（页码数组），输出 output_path（.pdf）。",
		false, "media_doc",
		services.Schema(services.Obj(
			"input_path", services.Str("源 PDF 路径"),
			"pages", services.Arr("要抽取的页码数组（1-based），如 [1,3,5]", services.Num("页码")),
			"output_path", services.Str("输出 PDF 路径（.pdf）"),
		), "input_path", "pages", "output_path"))}
}

func (t *pdfExtractPagesTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, _, err := mediaResolveInput(ctx, args.Str("input_path"))
	if err != nil {
		return err.Error(), nil
	}
	pages := mediaIntArray(args, "pages")
	if len(pages) == 0 {
		return "请至少指定一页（pages，如 [1,3,5]）", nil
	}
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("output_path"), []string{"pdf"})
	if err != nil {
		return err.Error(), nil
	}
	conf := model.NewDefaultConfiguration()
	inF, e := os.Open(inAbs)
	if e != nil {
		return fmt.Sprintf("打开输入失败：%s", e), nil
	}
	defer inF.Close()
	total, e := api.PageCount(inF, conf)
	if e != nil {
		return fmt.Sprintf("读取页数失败：%s", e), nil
	}
	// inF 已被 PageCount 消费，需重新打开供 ExtractPages
	inF.Close()
	inF, e = os.Open(inAbs)
	if e != nil {
		return fmt.Sprintf("重新打开输入失败：%s", e), nil
	}
	defer inF.Close()

	selected := make([]string, 0, len(pages))
	for _, p := range pages {
		if p < 1 || p > total {
			return fmt.Sprintf("页码 %d 超出范围（1-%d）", p, total), nil
		}
		selected = append(selected, strconv.Itoa(p))
	}

	tmp, e := os.MkdirTemp("", "pdfxp")
	if e != nil {
		return fmt.Sprintf("创建临时目录失败：%s", e), nil
	}
	defer os.RemoveAll(tmp)
	pageFiles := make([]string, 0, len(selected))
	digest := func(r io.Reader, idx int) error {
		p := filepath.Join(tmp, fmt.Sprintf("p_%d.pdf", idx))
		pf, ce := os.Create(p)
		if ce != nil {
			return ce
		}
		if _, ce = io.Copy(pf, r); ce != nil {
			pf.Close()
			return ce
		}
		if ce = pf.Close(); ce != nil {
			return ce
		}
		pageFiles = append(pageFiles, p)
		return nil
	}
	if e := api.ExtractPages(inF, selected, digest, conf); e != nil {
		return fmt.Sprintf("抽取页面失败：%s", e), nil
	}
	outF, e := os.Create(outAbs)
	if e != nil {
		return fmt.Sprintf("创建输出失败：%s", e), nil
	}
	defer outF.Close()
	if e := api.Merge("", pageFiles, outF, conf, false); e != nil {
		return fmt.Sprintf("合并抽取页失败：%s", e), nil
	}
	return jsonResult(map[string]any{
		"output":   outRel,
		"pages":    len(selected),
		"requested": len(pages),
	}), nil
}

// ─────────────────────────────────────────────────────────── pdf_rotate

type pdfRotateTool struct{ *services.BaseTool }

// NewPdfRotateTool 旋转 PDF 页面（90/180/270 度，顺时针）。
func NewPdfRotateTool() *pdfRotateTool {
	return &pdfRotateTool{BaseTool: services.NewBaseTool("pdf_rotate",
		"旋转 PDF 页面（顺时针 90/180/270 度）。输入 input_path、degrees，可选 pages（默认全部页）。输出 output_path（.pdf）。",
		false, "media_doc",
		services.Schema(services.Obj(
			"input_path", services.Str("源 PDF 路径"),
			"degrees", services.Num("旋转角度：90 / 180 / 270"),
			"pages", services.Arr("要旋转的页码数组（1-based），缺省全部页", services.Num("页码")),
			"output_path", services.Str("输出 PDF 路径（.pdf）"),
		), "input_path", "degrees", "output_path"))}
}

func (t *pdfRotateTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, _, err := mediaResolveInput(ctx, args.Str("input_path"))
	if err != nil {
		return err.Error(), nil
	}
	degrees := args.Int("degrees")
	if degrees != 90 && degrees != 180 && degrees != 270 {
		return "旋转角度仅支持 90 / 180 / 270", nil
	}
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("output_path"), []string{"pdf"})
	if err != nil {
		return err.Error(), nil
	}
	conf := model.NewDefaultConfiguration()
	inF, e := os.Open(inAbs)
	if e != nil {
		return fmt.Sprintf("打开输入失败：%s", e), nil
	}
	defer inF.Close()
	total, e := api.PageCount(inF, conf)
	if e != nil {
		return fmt.Sprintf("读取页数失败：%s", e), nil
	}
	inF.Close()
	inF, e = os.Open(inAbs)
	if e != nil {
		return fmt.Sprintf("重新打开输入失败：%s", e), nil
	}
	defer inF.Close()

	pages := mediaIntArray(args, "pages")
	selected := make([]string, 0, len(pages))
	if len(pages) == 0 {
		selected = append(selected, fmt.Sprintf("1-%d", total))
	} else {
		for _, p := range pages {
			if p < 1 || p > total {
				return fmt.Sprintf("页码 %d 超出范围（1-%d）", p, total), nil
			}
			selected = append(selected, strconv.Itoa(p))
		}
	}
	outF, e := os.Create(outAbs)
	if e != nil {
		return fmt.Sprintf("创建输出失败：%s", e), nil
	}
	defer outF.Close()
	if e := api.Rotate(inF, outF, degrees, selected, conf); e != nil {
		return fmt.Sprintf("旋转 PDF 失败：%s", e), nil
	}
	return jsonResult(map[string]any{
		"output":        outRel,
		"degrees":       degrees,
		"total_pages":   total,
		"rotated_pages": len(selected),
	}), nil
}

// mediaIntArray 从参数里容错解析整数数组（数组或逗号分隔字符串）。
func mediaIntArray(args jsonx.Object, key string) []int {
	out := []int{}
	if arr := args.Arr(key); len(arr) > 0 {
		for _, v := range arr {
			s := strings.TrimSpace(jsonx.ToString(v))
			if s == "" {
				continue
			}
			if n, e := strconv.Atoi(s); e == nil {
				out = append(out, n)
			}
		}
		return out
	}
	s := strings.TrimSpace(args.Str(key))
	if s == "" {
		return out
	}
	for _, part := range strings.Split(s, ",") {
		if n, e := strconv.Atoi(strings.TrimSpace(part)); e == nil {
			out = append(out, n)
		}
	}
	return out
}
