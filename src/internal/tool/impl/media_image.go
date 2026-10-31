package impl

import (
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"

	"github.com/mowen/mowen-go/src/internal/imgproc"
	"github.com/mowen/mowen-go/src/internal/imgproc/spi"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
	"golang.org/x/image/draw"
)

// imageOutExts 工具层允许写出的后缀，出处是注册表的编码格 × 格式表的别名表。
//
// 不再手抄一份：webp 在本机只有解码器、psd/psb 按设计不回写，手抄的清单会把
// 「点了必失败」的选项放进参数校验里，而校验通过之后 imgproc 才报不支持——
// 两句错误隔着一次文件写入，用户看到的是转出一半的文件。
var imageOutExts = writableImageExts()

// writableListText 工具描述与拒绝文案里那句「能写成哪些后缀」，与校验用的是同一份清单。
//
// 描述里手抄一遍后缀清单是这个族反复出错的地方：清单换了、文案没换，
// 模型照着描述传 .webp，校验那头的报错又把它列成合法选项。
func writableListText() string {
	return strings.Join(imageOutExts, " / ")
}

func writableImageExts() []string {
	var out []string
	for _, f := range imgproc.SupportedFormats() {
		if _, err := imgproc.Default().Pick(spi.CapEncode, f); err != nil {
			continue
		}
		info, ok := spi.InfoOf(f)
		if !ok {
			continue
		}
		out = append(out, info.Exts...)
	}
	return out
}

// ─────────────────────────────────────────────────────────── 解码 / 编码 辅助

// imageDecode 解出位图：后缀优先、文件头兜底（兜底会留一条告警），像素与体积闸在分配之前。
//
// 返回整份 Bitmap 而不是 image.Image：Meta 里带着「这次实际用了哪条实现」与降级告警，
// 工具必须把它们回出去，否则图层没了、位深降了都是静默发生。
func imageDecode(abs string) (*spi.Bitmap, error) {
	return imgproc.DecodeFile(abs, spi.DecodeOptions{Limits: spi.DefaultLimits})
}

// imageEncode 位图 → 文件，目标格式按 dst 后缀定，旋钮只有一个出处。
func imageEncode(img image.Image, dst string, quality int) error {
	return imgproc.EncodeFile(&spi.Bitmap{Image: img}, dst, imageEncodeOptions(quality))
}

// imageEncodeOptions 工具层的出厂编码旋钮：PNG 走最压、JPEG 缺省 82（与换掉的那段 stdlib 写法同值）。
func imageEncodeOptions(quality int) spi.EncodeOptions {
	q := quality
	if q <= 0 || q > 100 {
		q = 82
	}
	return spi.EncodeOptions{JPEGQuality: q, PNGCompressionLevel: 9}
}

// warningsField 告警一律回成数组（空也是空数组），省得调用方在 null 与列表之间分两种写法。
func warningsField(ws []string) []string {
	if len(ws) == 0 {
		return []string{}
	}
	return ws
}

// joinWarns 把「后缀改写」这类工具层自己的告警与解码带回来的告警接成一条列表。
func joinWarns(head string, ws []string) []string {
	if head == "" {
		return ws
	}
	return append([]string{head}, ws...)
}

// batchOutExt 批量输出的后缀是按源文件名推的默认值，不是用户点名的格式。
//
// 源格式写不出来时（psd/psb 按设计不回写、webp 在本机没有编码器）退成该格式的首选可写后缀，
// 并留一条可见告警——单文件那条路径必须报错（用户点名了目标后缀），
// 批量这条只是在替用户猜一个文件名，猜不出可写的那档才该改，改了必须说。
func batchOutExt(srcExt string) (string, string) {
	f := spi.FormatOfExt(spi.Ext(srcExt))
	if f == "" {
		return srcExt, ""
	}
	if _, err := imgproc.Default().Pick(spi.CapEncode, f); err == nil {
		return srcExt, ""
	}
	if srcExt == "" {
		return srcExt, ""
	}
	return "png", fmt.Sprintf(".%s 没有可用的编码器（分层文档按设计不回写、webp 在本机只能解码），这张改写成 .png", srcExt)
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
		"压缩图片：可选最大宽/高（保纵横比缩放）+ 质量（JPEG 生效，1-100，默认 82；PNG 走最佳压缩）。输出格式由 output_path 后缀定（"+writableListText()+"）；输入可为 PSD/PSB（取文件里存好的合成图）。",
		false, "media_image",
		services.Schema(services.Obj(
			"input_path", services.Str("输入图片路径"),
			"output_path", services.Str("输出图片路径（"+writableListText()+"）"),
			"max_width", services.Num("最大宽度（可选，保纵横比）"),
			"max_height", services.Num("最大高度（可选，保纵横比）"),
			"quality", services.Num("JPEG 质量 1-100，默认 82"),
		), "input_path", "output_path"))}
}

func (t *imageCompressTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, _, err := mediaResolveInput(ctx, args.Str("input_path"))
	if err != nil {
		return "", err
	}
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("output_path"), imageOutExts)
	if err != nil {
		return "", err
	}
	src, e := imageDecode(inAbs)
	if e != nil {
		return e.Error(), nil
	}
	w, h := src.Image.Bounds().Dx(), src.Image.Bounds().Dy()
	nw, nh := containDimensions(w, h, args.Int("max_width"), args.Int("max_height"))
	out := src.Image
	if nw != w || nh != h {
		out = resizeRGBA(src.Image, nw, nh)
	}
	if e := imageEncode(out, outAbs, args.Int("quality")); e != nil {
		return e.Error(), nil
	}
	sb, sa := fileSize(inAbs), fileSize(outAbs)
	return jsonResult(map[string]any{
		"output":      outRel,
		"width":       nw,
		"height":      nh,
		"src_format":  string(src.Meta.Format),
		"size_before": sb,
		"size_after":  sa,
		"saved_bytes": sb - sa,
		"warnings":    warningsField(src.Meta.Warnings),
	}), nil
}

// ─────────────────────────────────────────────────────────── image_convert

type imageConvertTool struct{ *services.BaseTool }

// NewImageConvertTool 图片格式转换。
func NewImageConvertTool() *imageConvertTool {
	return &imageConvertTool{BaseTool: services.NewBaseTool("image_convert",
		"图片格式转换：输出格式由 output_path 后缀定（"+writableListText()+"），JPEG 默认质量 90。输入可为 PSD/PSB（取合成图）。结果里的 warnings 逐条说明这次丢了什么（降到 8 位、压掉 alpha、图层树没了）。",
		false, "media_image",
		services.Schema(services.Obj(
			"input_path", services.Str("输入图片路径"),
			"output_path", services.Str("输出图片路径（决定目标格式）"),
		), "input_path", "output_path"))}
}

func (t *imageConvertTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, _, err := mediaResolveInput(ctx, args.Str("input_path"))
	if err != nil {
		return "", err
	}
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("output_path"), imageOutExts)
	if err != nil {
		return "", err
	}
	// 转换整条链交给 imgproc：解码走源格式的回退链、编码走目标的，
	// 「这次会丢什么」（降位、压掉 alpha、图层树没了）在写文件之前就拼好，随结果回出去。
	conv, e := imgproc.ConvertFile(inAbs, outAbs,
		spi.DecodeOptions{Limits: spi.DefaultLimits}, imageEncodeOptions(90))
	if e != nil {
		return e.Error(), nil
	}
	return jsonResult(map[string]any{
		"output":     outRel,
		"width":      conv.Source.Width,
		"height":     conv.Source.Height,
		"src_format": string(conv.Source.Format),
		"format":     string(conv.Format),
		"engine":     conv.Source.Codec,
		"size_after": fileSize(outAbs),
		"warnings":   warningsField(conv.Warnings),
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
		return "", err
	}
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("output_path"), imageOutExts)
	if err != nil {
		return "", err
	}
	tw, th := args.Int("width"), args.Int("height")
	if tw <= 0 || th <= 0 {
		return "目标宽高必须大于 0", nil
	}
	src, e := imageDecode(inAbs)
	if e != nil {
		return e.Error(), nil
	}
	w, h := src.Image.Bounds().Dx(), src.Image.Bounds().Dy()
	nw, nh := containDimensions(w, h, tw, th)
	out := src.Image
	if nw != w || nh != h {
		out = resizeRGBA(src.Image, nw, nh)
	}
	if e := imageEncode(out, outAbs, 90); e != nil {
		return e.Error(), nil
	}
	return jsonResult(map[string]any{
		"output":        outRel,
		"source_width":  w,
		"source_height": h,
		"width":         nw,
		"height":        nh,
		"src_format":    string(src.Meta.Format),
		"size_after":    fileSize(outAbs),
		"warnings":      warningsField(src.Meta.Warnings),
	}), nil
}

// ─────────────────────────────────────────────────────────── image_info

type imageInfoTool struct{ *services.BaseTool }

// NewImageInfoTool 获取图片信息。
func NewImageInfoTool() *imageInfoTool {
	return &imageInfoTool{BaseTool: services.NewBaseTool("image_info",
		"读取图片的结构信息，一个像素都不解：尺寸、格式、每通道位深、有无透明通道、DPI、ICC/XMP 字节数、图层数、文件大小与降级告警。逐层清单请走 psd_read。",
		true, "media_image",
		services.Schema(services.Obj(
			"path", services.Str("图片路径"),
		), "path"))}
}

func (t *imageInfoTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, inRel, err := mediaResolveInput(ctx, args.Str("path"))
	if err != nil {
		return "", err
	}
	m, e := imgproc.InspectFile(inAbs)
	if e != nil {
		return e.Error(), nil
	}
	return jsonResult(map[string]any{
		"path":        inRel,
		"width":       m.Width,
		"height":      m.Height,
		"format":      string(m.Format),
		"codec":       m.Codec,
		"bit_depth":   m.BitDepth,
		"has_alpha":   m.HasAlpha,
		"dpi":         m.DPI,
		"icc_bytes":   len(m.ICC),
		"xmp_bytes":   len(m.XMP),
		"layer_count": m.LayerCount,
		"size_bytes":  fileSize(inAbs),
		"warnings":    warningsField(m.Warnings),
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
		return "", err
	}
	dir := strings.ToLower(strings.TrimSpace(args.Str("direction")))
	if dir == "" {
		dir = "horizontal"
	}
	if dir != "horizontal" && dir != "vertical" {
		return "拼接方向必须是 horizontal 或 vertical", nil
	}
	imgs := make([]image.Image, 0, len(inputs))
	var warns []string
	for _, p := range inputs {
		a, _, e := mediaResolveInput(ctx, p)
		if e != nil {
			return fmt.Sprintf("图片无法解析：%s —— %s", p, e), nil
		}
		src, de := imageDecode(a)
		if de != nil {
			return fmt.Sprintf("解码失败（%s）：%s", p, de), nil
		}
		for _, w := range src.Meta.Warnings {
			warns = append(warns, fmt.Sprintf("%s：%s", filepath.Base(a), w))
		}
		imgs = append(imgs, src.Image)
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
		return "", fmt.Errorf("拼接画布尺寸无效")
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
	if e := imageEncode(canvas, outAbs, 90); e != nil {
		return e.Error(), nil
	}
	return jsonResult(map[string]any{
		"output":     outRel,
		"width":      cw,
		"height":     ch,
		"direction":  dir,
		"sources":    len(imgs),
		"size_after": fileSize(outAbs),
		"warnings":   warningsField(warns),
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
		"批量压缩图片：多张输入写入 output_dir，每张保存为 原名-out.原扩展名（源格式写不出来时改写成 .png，并在该张的 warnings 里说明）。可选 max_width/max_height/quality。",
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
		return "", err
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
		ext, extWarn := batchOutExt(extOf(a))
		if ext == "" {
			ext = "png"
		}
		outPath := filepath.Join(outDir, fmt.Sprintf("%s-out.%s", stem, ext))
		src, de := imageDecode(a)
		if de != nil {
			results = append(results, map[string]any{"input": p, "error": de.Error()})
			continue
		}
		w, h := src.Image.Bounds().Dx(), src.Image.Bounds().Dy()
		nw, nh := containDimensions(w, h, args.Int("max_width"), args.Int("max_height"))
		out := src.Image
		if nw != w || nh != h {
			out = resizeRGBA(src.Image, nw, nh)
		}
		if ee := imageEncode(out, outPath, args.Int("quality")); ee != nil {
			results = append(results, map[string]any{"input": p, "error": ee.Error()})
			continue
		}
		sb, sa := fileSize(a), fileSize(outPath)
		totalSaved += sb - sa
		results = append(results, map[string]any{
			"input": p, "output": filepath.ToSlash(filepath.Join(outRel, fmt.Sprintf("%s-out.%s", stem, ext))),
			"saved_bytes": sb - sa, "size_after": sa,
			"warnings": warningsField(joinWarns(extWarn, src.Meta.Warnings)),
		})
	}
	return jsonResult(map[string]any{"output_dir": outRel, "count": len(results), "total_saved_bytes": totalSaved, "results": results}), nil
}

type imageResizeBatchTool struct{ *services.BaseTool }

// NewImageResizeBatchTool 批量缩放图片。
func NewImageResizeBatchTool() *imageResizeBatchTool {
	return &imageResizeBatchTool{BaseTool: services.NewBaseTool("image_resize_batch",
		"批量缩放图片：多张输入写入 output_dir，每张保存为 原名-out.原扩展名（源格式写不出来时改写成 .png，并在该张的 warnings 里说明）。width/height 为目标框（保纵横比，不放大）。",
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
		return "", err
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
		ext, extWarn := batchOutExt(extOf(a))
		if ext == "" {
			ext = "png"
		}
		outPath := filepath.Join(outDir, fmt.Sprintf("%s-out.%s", stem, ext))
		src, de := imageDecode(a)
		if de != nil {
			results = append(results, map[string]any{"input": p, "error": de.Error()})
			continue
		}
		w, h := src.Image.Bounds().Dx(), src.Image.Bounds().Dy()
		nw, nh := containDimensions(w, h, tw, th)
		out := src.Image
		if nw != w || nh != h {
			out = resizeRGBA(src.Image, nw, nh)
		}
		if ee := imageEncode(out, outPath, 90); ee != nil {
			results = append(results, map[string]any{"input": p, "error": ee.Error()})
			continue
		}
		results = append(results, map[string]any{
			"input": p, "output": filepath.ToSlash(filepath.Join(outRel, fmt.Sprintf("%s-out.%s", stem, ext))),
			"width": nw, "height": nh, "size_after": fileSize(outPath),
			"warnings": warningsField(joinWarns(extWarn, src.Meta.Warnings)),
		})
	}
	return jsonResult(map[string]any{"output_dir": outRel, "count": len(results), "results": results}), nil
}

type imageConvertBatchTool struct{ *services.BaseTool }

// NewImageConvertBatchTool 批量格式转换。
func NewImageConvertBatchTool() *imageConvertBatchTool {
	return &imageConvertBatchTool{BaseTool: services.NewBaseTool("image_convert_batch",
		"批量格式转换：多张输入写入 output_dir，统一转为 format（"+writableListText()+"）。每张结果里的 warnings 说明这次丢了什么。",
		false, "media_image",
		services.Schema(services.Obj(
			"input_paths", services.Arr("要转换的图片路径数组", services.Str("图片路径")),
			"output_dir", services.Str("输出目录"),
			"format", services.Str("目标格式："+writableListText()),
		), "input_paths", "output_dir", "format"))}
}

func (t *imageConvertBatchTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inputs := mediaCollectPaths(args, "input_paths", "inputs", "images", "paths")
	if len(inputs) == 0 {
		return "请提供 input_paths（图片路径数组）", nil
	}
	outDir, outRel, err := mediaResolveOutput(ctx, args.Str("output_dir"), nil)
	if err != nil {
		return "", err
	}
	fmt2 := strings.ToLower(strings.TrimSpace(args.Str("format")))
	if !containsStr(imageOutExts, fmt2) {
		return fmt.Sprintf("目标格式必须是 %s 之一", strings.Join(imageOutExts, " / ")), nil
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
		conv, de := imgproc.ConvertFile(a, outPath,
			spi.DecodeOptions{Limits: spi.DefaultLimits}, imageEncodeOptions(90))
		if de != nil {
			results = append(results, map[string]any{"input": p, "error": de.Error()})
			continue
		}
		results = append(results, map[string]any{
			"input": p, "output": filepath.ToSlash(filepath.Join(outRel, fmt.Sprintf("%s.%s", stem, outExt))),
			"width": conv.Source.Width, "height": conv.Source.Height,
			"src_format": string(conv.Source.Format), "size_after": fileSize(outPath),
			"warnings": warningsField(conv.Warnings),
		})
	}
	return jsonResult(map[string]any{"output_dir": outRel, "format": fmt2, "count": len(results), "results": results}), nil
}
