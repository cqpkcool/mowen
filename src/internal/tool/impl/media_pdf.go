package impl

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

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
// 注：纯 Go 实现（ledongthuc/pdf）覆盖常见文本层；扫描件（无文本层）无法提取，
// 不提供 OCR 兜底（Go 侧无轻量 OCR 依赖）。
func NewPdfExtractTextTool() *pdfExtractTextTool {
	return &pdfExtractTextTool{BaseTool: services.NewBaseTool("pdf_extract_text",
		"提取 PDF 文本内容。输入 path，可选 max_pages（默认全本）。返回逐页文本；扫描件（无文本层）可能为空。",
		true, "media_doc",
		services.Schema(services.Obj(
			"path", services.Str("PDF 文件路径"),
			"max_pages", services.Num("最多提取页数，默认全部"),
		), "path"))}
}

func (t *pdfExtractTextTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, inRel, err := mediaResolveInput(ctx, args.Str("path"))
	if err != nil {
		return err.Error(), nil
	}
	maxPages := args.Int("max_pages")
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
	var sb strings.Builder
	for i := 1; i <= limit; i++ {
		if ctx != nil && ctx.Cancelled() {
			break
		}
		pt, perr := r.Page(i).GetPlainText(nil)
		if perr != nil {
			sb.WriteString(fmt.Sprintf("--- Page %d ---\n[提取失败: %s]\n", i, perr))
			continue
		}
		sb.WriteString(fmt.Sprintf("--- Page %d ---\n%s\n", i, pt))
	}
	return jsonResult(map[string]any{
		"path":            inRel,
		"pages":           total,
		"extracted_pages": limit,
		"truncated":       maxPages > 0 && maxPages < total,
		"text":            sb.String(),
	}), nil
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
