package impl

import (
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
	"golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	"golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

var (
	imageInExts  = []string{"png", "jpg", "jpeg", "gif", "bmp", "webp", "tiff"}
	imageOutExts = []string{"png", "jpg", "jpeg", "gif", "bmp", "tiff"} // webp 仅能解码，暂不支持编码
)

// ─────────────────────────────────────────────────────────── 解码 / 编码 辅助

func decodeImage(abs string) (image.Image, string, error) {
	f, e := os.Open(abs)
	if e != nil {
		return nil, "", fmt.Errorf("打开图片失败：%s", e)
	}
	defer f.Close()
	img, format, e := image.Decode(f)
	if e != nil {
		return nil, "", fmt.Errorf("解码图片失败（可能格式不支持）：%s", e)
	}
	return img, format, nil
}

func encodeImage(img image.Image, abs, ext string, quality int) error {
	f, e := os.Create(abs)
	if e != nil {
		return fmt.Errorf("创建输出失败：%s", e)
	}
	defer f.Close()
	switch ext {
	case "png":
		enc := png.Encoder{CompressionLevel: png.BestCompression}
		return enc.Encode(f, img)
	case "jpg", "jpeg":
		q := quality
		if q <= 0 || q > 100 {
			q = 82
		}
		return jpeg.Encode(f, img, &jpeg.Options{Quality: q})
	case "gif":
		return gif.Encode(f, img, nil)
	case "bmp":
		return bmp.Encode(f, img)
	case "tiff":
		return tiff.Encode(f, img, nil)
	default:
		return fmt.Errorf("输出格式 %q 暂不支持（可用 png/jpg/jpeg/gif/bmp/tiff）", ext)
	}
}

// containDimensions 保纵横比缩放（contain，不放大）：在 maxW×maxH 框内完整放下。
func containDimensions(w, h int, maxW, maxH int) (int, int) {
	tw, th := w, h
	if maxW > 0 {
		tw = maxW
	}
	if maxH > 0 {
		th = maxH
	}
	if w <= tw && h <= th {
		return w, h
	}
	scale := minFloat(float64(tw)/float64(w), float64(th)/float64(h))
	if scale > 1 {
		scale = 1
	}
	nw := int(clampF(float64(w)*scale, 1))
	nh := int(clampF(float64(h)*scale, 1))
	return nw, nh
}

func minFloat(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func clampF(v float64, lo float64) float64 {
	if v < lo {
		return lo
	}
	return v
}

// resizeRGBA 高质量缩放（Catmull-Rom）。
func resizeRGBA(src image.Image, w, h int) image.Image {
	if w <= 0 || h <= 0 {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Over, nil)
	return dst
}

func extOf(path string) string {
	return strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
}

// ─────────────────────────────────────────────────────────── image_compress

type imageCompressTool struct{ *services.BaseTool }

// NewImageCompressTool 压缩图片（可选缩放 + 质量）。
func NewImageCompressTool() *imageCompressTool {
	return &imageCompressTool{BaseTool: services.NewBaseTool("image_compress",
		"压缩图片：可选最大宽/高（保纵横比缩放）+ 质量（JPEG 生效，1-100，默认 82；PNG 走最佳压缩）。输出格式随扩展名推断。",
		false, "media_image",
		services.Schema(services.Obj(
			"input_path", services.Str("输入图片路径"),
			"output_path", services.Str("输出图片路径（png/jpg/jpeg/gif/bmp/tiff）"),
			"max_width", services.Num("最大宽度（可选，保纵横比）"),
			"max_height", services.Num("最大高度（可选，保纵横比）"),
			"quality", services.Num("JPEG 质量 1-100，默认 82"),
		), "input_path", "output_path"))}
}

func (t *imageCompressTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, _, err := mediaResolveInput(ctx, args.Str("input_path"))
	if err != nil {
		return err.Error(), nil
	}
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("output_path"), imageOutExts)
	if err != nil {
		return err.Error(), nil
	}
	img, _, e := decodeImage(inAbs)
	if e != nil {
		return e.Error(), nil
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	nw, nh := containDimensions(w, h, args.Int("max_width"), args.Int("max_height"))
	var out image.Image = img
	if nw != w || nh != h {
		out = resizeRGBA(img, nw, nh)
	}
	if e := encodeImage(out, outAbs, extOf(outAbs), args.Int("quality")); e != nil {
		return e.Error(), nil
	}
	sb, sa := fileSize(inAbs), fileSize(outAbs)
	return jsonResult(map[string]any{
		"output":      outRel,
		"width":       nw,
		"height":      nh,
		"size_before": sb,
		"size_after":  sa,
		"saved_bytes": sb - sa,
	}), nil
}

// ─────────────────────────────────────────────────────────── image_convert

type imageConvertTool struct{ *services.BaseTool }

// NewImageConvertTool 图片格式转换。
func NewImageConvertTool() *imageConvertTool {
	return &imageConvertTool{BaseTool: services.NewBaseTool("image_convert",
		"图片格式转换：输出格式由 output_path 扩展名决定（png/jpg/jpeg/gif/bmp/tiff）。JPEG 默认质量 90。",
		false, "media_image",
		services.Schema(services.Obj(
			"input_path", services.Str("输入图片路径"),
			"output_path", services.Str("输出图片路径（决定目标格式）"),
		), "input_path", "output_path"))}
}

func (t *imageConvertTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, _, err := mediaResolveInput(ctx, args.Str("input_path"))
	if err != nil {
		return err.Error(), nil
	}
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("output_path"), imageOutExts)
	if err != nil {
		return err.Error(), nil
	}
	img, format, e := decodeImage(inAbs)
	if e != nil {
		return e.Error(), nil
	}
	if e := encodeImage(img, outAbs, extOf(outAbs), 90); e != nil {
		return e.Error(), nil
	}
	return jsonResult(map[string]any{
		"output":     outRel,
		"width":      img.Bounds().Dx(),
		"height":     img.Bounds().Dy(),
		"src_format": format,
		"format":     extOf(outAbs),
		"size_after": fileSize(outAbs),
	}), nil
}

// ─────────────────────────────────────────────────────────── image_resize

type imageResizeTool struct{ *services.BaseTool }

// NewImageResizeTool 缩放图片到目标宽高（保纵横比，不放大）。
func NewImageResizeTool() *imageResizeTool {
	return &imageResizeTool{BaseTool: services.NewBaseTool("image_resize",
		"缩放图片：在目标 width×height 框内保纵横比缩放（不放大）。输出格式随扩展名推断。",
		false, "media_image",
		services.Schema(services.Obj(
			"input_path", services.Str("输入图片路径"),
			"output_path", services.Str("输出图片路径"),
			"width", services.Num("目标宽度"),
			"height", services.Num("目标高度"),
		), "input_path", "output_path", "width", "height"))}
}

func (t *imageResizeTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, _, err := mediaResolveInput(ctx, args.Str("input_path"))
	if err != nil {
		return err.Error(), nil
	}
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("output_path"), imageOutExts)
	if err != nil {
		return err.Error(), nil
	}
	tw, th := args.Int("width"), args.Int("height")
	if tw <= 0 || th <= 0 {
		return "目标宽高必须大于 0", nil
	}
	img, _, e := decodeImage(inAbs)
	if e != nil {
		return e.Error(), nil
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	nw, nh := containDimensions(w, h, tw, th)
	var out image.Image = img
	if nw != w || nh != h {
		out = resizeRGBA(img, nw, nh)
	}
	if e := encodeImage(out, outAbs, extOf(outAbs), 90); e != nil {
		return e.Error(), nil
	}
	return jsonResult(map[string]any{
		"output":       outRel,
		"source_width": w,
		"source_height": h,
		"width":        nw,
		"height":       nh,
		"size_after":   fileSize(outAbs),
	}), nil
}

// ─────────────────────────────────────────────────────────── image_info

type imageInfoTool struct{ *services.BaseTool }

// NewImageInfoTool 获取图片信息。
func NewImageInfoTool() *imageInfoTool {
	return &imageInfoTool{BaseTool: services.NewBaseTool("image_info",
		"获取图片信息：尺寸、格式、文件大小。输入 path。",
		true, "media_image",
		services.Schema(services.Obj(
			"path", services.Str("图片路径"),
		), "path"))}
}

func (t *imageInfoTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, inRel, err := mediaResolveInput(ctx, args.Str("path"))
	if err != nil {
		return err.Error(), nil
	}
	img, format, e := decodeImage(inAbs)
	if e != nil {
		return e.Error(), nil
	}
	return jsonResult(map[string]any{
		"path":        inRel,
		"width":       img.Bounds().Dx(),
		"height":      img.Bounds().Dy(),
		"format":      format,
		"size_bytes":  fileSize(inAbs),
	}), nil
}

// ─────────────────────────────────────────────────────────── image_stitch

type imageStitchTool struct{ *services.BaseTool }

// NewImageStitchTool 多图拼接为一张（横向/纵向）。
func NewImageStitchTool() *imageStitchTool {
	return &imageStitchTool{BaseTool: services.NewBaseTool("image_stitch",
		"拼接多张图片为一张：direction=horizontal（横向，统一高度）或 vertical（纵向，统一宽度）。输出格式随扩展名推断。",
		false, "media_image",
		services.Schema(services.Obj(
			"input_paths", services.Arr("要拼接的图片路径数组", services.Str("图片路径")),
			"output_path", services.Str("输出图片路径"),
			"direction", services.Str("拼接方向：horizontal / vertical，默认 horizontal"),
		), "input_paths", "output_path"))}
}

func (t *imageStitchTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inputs := mediaCollectPaths(args, "input_paths", "inputs", "images", "paths")
	if len(inputs) == 0 {
		return "请提供 input_paths（图片路径数组）", nil
	}
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("output_path"), imageOutExts)
	if err != nil {
		return err.Error(), nil
	}
	dir := strings.ToLower(strings.TrimSpace(args.Str("direction")))
	if dir == "" {
		dir = "horizontal"
	}
	if dir != "horizontal" && dir != "vertical" {
		return "拼接方向必须是 horizontal 或 vertical", nil
	}
	imgs := make([]image.Image, 0, len(inputs))
	for _, p := range inputs {
		a, _, e := mediaResolveInput(ctx, p)
		if e != nil {
			return fmt.Sprintf("图片无法解析：%s —— %s", p, e), nil
		}
		img, _, de := decodeImage(a)
		if de != nil {
			return fmt.Sprintf("解码失败（%s）：%s", p, de), nil
		}
		imgs = append(imgs, img)
	}
	var cw, ch int
	if dir == "horizontal" {
		unit := 0
		for _, im := range imgs {
			if im.Bounds().Dy() > unit {
				unit = im.Bounds().Dy()
			}
		}
		for _, im := range imgs {
			iw, ih := im.Bounds().Dx(), im.Bounds().Dy()
			nw, nh := iw, ih
			if ih != unit {
				nw, nh = resizeToHeight(iw, ih, unit)
			}
			cw += nw
			if nh > ch {
				ch = nh
			}
		}
	} else {
		unit := 0
		for _, im := range imgs {
			if im.Bounds().Dx() > unit {
				unit = im.Bounds().Dx()
			}
		}
		for _, im := range imgs {
			iw, ih := im.Bounds().Dx(), im.Bounds().Dy()
			nw, nh := iw, ih
			if iw != unit {
				nw, nh = resizeToWidth(iw, ih, unit)
			}
			ch += nh
			if nw > cw {
				cw = nw
			}
		}
	}
	if cw <= 0 || ch <= 0 {
		return "拼接画布尺寸无效", nil
	}
	canvas := image.NewRGBA(image.Rect(0, 0, cw, ch))
	draw.Draw(canvas, canvas.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	offset := 0
	for _, im := range imgs {
		var scaled image.Image = im
		if dir == "horizontal" {
			if im.Bounds().Dy() != ch {
				nw, nh := resizeToHeight(im.Bounds().Dx(), im.Bounds().Dy(), ch)
				scaled = resizeRGBA(im, nw, nh)
			}
		} else {
			if im.Bounds().Dx() != cw {
				nw, nh := resizeToWidth(im.Bounds().Dx(), im.Bounds().Dy(), cw)
				scaled = resizeRGBA(im, nw, nh)
			}
		}
		var pt image.Point
		if dir == "horizontal" {
			pt = image.Point{X: offset, Y: (ch - scaled.Bounds().Dy()) / 2}
			offset += scaled.Bounds().Dx()
		} else {
			pt = image.Point{X: (cw - scaled.Bounds().Dx()) / 2, Y: offset}
			offset += scaled.Bounds().Dy()
		}
		draw.Draw(canvas, canvas.Bounds(), scaled, scaled.Bounds().Min.Sub(pt), draw.Over)
	}
	if e := encodeImage(canvas, outAbs, extOf(outAbs), 90); e != nil {
		return e.Error(), nil
	}
	return jsonResult(map[string]any{
		"output":      outRel,
		"width":       cw,
		"height":      ch,
		"direction":   dir,
		"sources":     len(imgs),
		"size_after":  fileSize(outAbs),
	}), nil
}

func resizeToHeight(w, h, targetH int) (int, int) {
	if h <= 0 {
		return w, h
	}
	nw := int(clampF(float64(w)*float64(targetH)/float64(h), 1))
	return nw, targetH
}

func resizeToWidth(w, h, targetW int) (int, int) {
	if w <= 0 {
		return w, h
	}
	nh := int(clampF(float64(h)*float64(targetW)/float64(w), 1))
	return targetW, nh
}

// ─────────────────────────────────────────────────────────── image batch tools

type imageCompressBatchTool struct{ *services.BaseTool }

// NewImageCompressBatchTool 批量压缩图片到输出目录。
func NewImageCompressBatchTool() *imageCompressBatchTool {
	return &imageCompressBatchTool{BaseTool: services.NewBaseTool("image_compress_batch",
		"批量压缩图片：多张输入写入 output_dir，每张保存为 原名-out.原扩展名。可选 max_width/max_height/quality。",
		false, "media_image",
		services.Schema(services.Obj(
			"input_paths", services.Arr("要压缩的图片路径数组", services.Str("图片路径")),
			"output_dir", services.Str("输出目录"),
			"max_width", services.Num("最大宽度（可选）"),
			"max_height", services.Num("最大高度（可选）"),
			"quality", services.Num("JPEG 质量 1-100，默认 82"),
		), "input_paths", "output_dir"))}
}

func (t *imageCompressBatchTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inputs := mediaCollectPaths(args, "input_paths", "inputs", "images", "paths")
	if len(inputs) == 0 {
		return "请提供 input_paths（图片路径数组）", nil
	}
	outDir, outRel, err := mediaResolveOutput(ctx, args.Str("output_dir"), nil)
	if err != nil {
		return err.Error(), nil
	}
	if e := os.MkdirAll(outDir, 0o755); e != nil {
		return fmt.Sprintf("创建输出目录失败：%s", e), nil
	}
	results := []map[string]any{}
	totalSaved := int64(0)
	for _, p := range inputs {
		a, _, e := mediaResolveInput(ctx, p)
		if e != nil {
			results = append(results, map[string]any{"input": p, "error": e.Error()})
			continue
		}
		stem := strings.TrimSuffix(filepath.Base(a), filepath.Ext(a))
		ext := extOf(a)
		if ext == "" {
			ext = "png"
		}
		outPath := filepath.Join(outDir, fmt.Sprintf("%s-out.%s", stem, ext))
		img, _, de := decodeImage(a)
		if de != nil {
			results = append(results, map[string]any{"input": p, "error": de.Error()})
			continue
		}
		w, h := img.Bounds().Dx(), img.Bounds().Dy()
		nw, nh := containDimensions(w, h, args.Int("max_width"), args.Int("max_height"))
		var out image.Image = img
		if nw != w || nh != h {
			out = resizeRGBA(img, nw, nh)
		}
		if ee := encodeImage(out, outPath, ext, args.Int("quality")); ee != nil {
			results = append(results, map[string]any{"input": p, "error": ee.Error()})
			continue
		}
		sb, sa := fileSize(a), fileSize(outPath)
		totalSaved += sb - sa
		results = append(results, map[string]any{
			"input": p, "output": filepath.ToSlash(filepath.Join(outRel, fmt.Sprintf("%s-out.%s", stem, ext))),
			"saved_bytes": sb - sa, "size_after": sa,
		})
	}
	return jsonResult(map[string]any{"output_dir": outRel, "count": len(results), "total_saved_bytes": totalSaved, "results": results}), nil
}

type imageResizeBatchTool struct{ *services.BaseTool }

// NewImageResizeBatchTool 批量缩放图片。
func NewImageResizeBatchTool() *imageResizeBatchTool {
	return &imageResizeBatchTool{BaseTool: services.NewBaseTool("image_resize_batch",
		"批量缩放图片：多张输入写入 output_dir，每张保存为 原名-out.原扩展名。width/height 为目标框（保纵横比，不放大）。",
		false, "media_image",
		services.Schema(services.Obj(
			"input_paths", services.Arr("要缩放的图片路径数组", services.Str("图片路径")),
			"output_dir", services.Str("输出目录"),
			"width", services.Num("目标宽度"),
			"height", services.Num("目标高度"),
		), "input_paths", "output_dir", "width", "height"))}
}

func (t *imageResizeBatchTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inputs := mediaCollectPaths(args, "input_paths", "inputs", "images", "paths")
	if len(inputs) == 0 {
		return "请提供 input_paths（图片路径数组）", nil
	}
	outDir, outRel, err := mediaResolveOutput(ctx, args.Str("output_dir"), nil)
	if err != nil {
		return err.Error(), nil
	}
	tw, th := args.Int("width"), args.Int("height")
	if tw <= 0 || th <= 0 {
		return "目标宽高必须大于 0", nil
	}
	if e := os.MkdirAll(outDir, 0o755); e != nil {
		return fmt.Sprintf("创建输出目录失败：%s", e), nil
	}
	results := []map[string]any{}
	for _, p := range inputs {
		a, _, e := mediaResolveInput(ctx, p)
		if e != nil {
			results = append(results, map[string]any{"input": p, "error": e.Error()})
			continue
		}
		stem := strings.TrimSuffix(filepath.Base(a), filepath.Ext(a))
		ext := extOf(a)
		if ext == "" {
			ext = "png"
		}
		outPath := filepath.Join(outDir, fmt.Sprintf("%s-out.%s", stem, ext))
		img, _, de := decodeImage(a)
		if de != nil {
			results = append(results, map[string]any{"input": p, "error": de.Error()})
			continue
		}
		w, h := img.Bounds().Dx(), img.Bounds().Dy()
		nw, nh := containDimensions(w, h, tw, th)
		var out image.Image = img
		if nw != w || nh != h {
			out = resizeRGBA(img, nw, nh)
		}
		if ee := encodeImage(out, outPath, ext, 90); ee != nil {
			results = append(results, map[string]any{"input": p, "error": ee.Error()})
			continue
		}
		results = append(results, map[string]any{
			"input": p, "output": filepath.ToSlash(filepath.Join(outRel, fmt.Sprintf("%s-out.%s", stem, ext))),
			"width": nw, "height": nh, "size_after": fileSize(outPath),
		})
	}
	return jsonResult(map[string]any{"output_dir": outRel, "count": len(results), "results": results}), nil
}

type imageConvertBatchTool struct{ *services.BaseTool }

// NewImageConvertBatchTool 批量格式转换。
func NewImageConvertBatchTool() *imageConvertBatchTool {
	return &imageConvertBatchTool{BaseTool: services.NewBaseTool("image_convert_batch",
		"批量格式转换：多张输入写入 output_dir，统一转为 format（png/jpg/jpeg/gif/bmp/tiff）。",
		false, "media_image",
		services.Schema(services.Obj(
			"input_paths", services.Arr("要转换的图片路径数组", services.Str("图片路径")),
			"output_dir", services.Str("输出目录"),
			"format", services.Str("目标格式：png / jpg / jpeg / gif / bmp / tiff"),
		), "input_paths", "output_dir", "format"))}
}

func (t *imageConvertBatchTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inputs := mediaCollectPaths(args, "input_paths", "inputs", "images", "paths")
	if len(inputs) == 0 {
		return "请提供 input_paths（图片路径数组）", nil
	}
	outDir, outRel, err := mediaResolveOutput(ctx, args.Str("output_dir"), nil)
	if err != nil {
		return err.Error(), nil
	}
	fmt2 := strings.ToLower(strings.TrimSpace(args.Str("format")))
	if !containsStr(imageOutExts, fmt2) {
		return "目标格式必须是 png / jpg / jpeg / gif / bmp / tiff 之一", nil
	}
	outExt := fmt2
	if outExt == "jpeg" {
		outExt = "jpg"
	}
	if e := os.MkdirAll(outDir, 0o755); e != nil {
		return fmt.Sprintf("创建输出目录失败：%s", e), nil
	}
	results := []map[string]any{}
	for _, p := range inputs {
		a, _, e := mediaResolveInput(ctx, p)
		if e != nil {
			results = append(results, map[string]any{"input": p, "error": e.Error()})
			continue
		}
		stem := strings.TrimSuffix(filepath.Base(a), filepath.Ext(a))
		outPath := filepath.Join(outDir, fmt.Sprintf("%s.%s", stem, outExt))
		img, _, de := decodeImage(a)
		if de != nil {
			results = append(results, map[string]any{"input": p, "error": de.Error()})
			continue
		}
		q := 90
		if outExt == "jpg" {
			q = 90
		}
		if ee := encodeImage(img, outPath, outExt, q); ee != nil {
			results = append(results, map[string]any{"input": p, "error": ee.Error()})
			continue
		}
		results = append(results, map[string]any{
			"input": p, "output": filepath.ToSlash(filepath.Join(outRel, fmt.Sprintf("%s.%s", stem, outExt))),
			"width": img.Bounds().Dx(), "height": img.Bounds().Dy(), "size_after": fileSize(outPath),
		})
	}
	return jsonResult(map[string]any{"output_dir": outRel, "format": fmt2, "count": len(results), "results": results}), nil
}
