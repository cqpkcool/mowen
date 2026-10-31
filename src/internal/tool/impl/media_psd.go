package impl

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/mowen/mowen-go/src/internal/imgproc"
	"github.com/mowen/mowen-go/src/internal/imgproc/spi"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// PSD/PSB 的两条专用出口：一条看结构（一个像素都不解），一条逐层导出像素。
//
// 为什么不并进 image_info：分层文档的图层树是「一份文档 → 一串带角色的层」，
// 而 image_info 走的是 Inspect——那条链按设计不解像素，位深与透明只能按最坏情况报。
// 把两者混在一格里，读扁平图的用户会拿到一堆永远为空的图层字段，
// 读 PSD 的用户则拿不到他真正想要的东西。

// psdKindText 图层角色的可读名：界桩那一档必须点名，否则用户会以为文件里多了一层空图层。
func psdKindText(k spi.LayerKind) string {
	switch k {
	case spi.LayerOpenFolder:
		return "group(open)"
	case spi.LayerClosedFolder:
		return "group(closed)"
	case spi.LayerBoundingDivider:
		return "divider"
	default:
		return "layer"
	}
}

func layerEntry(l spi.Layer) map[string]any {
	return map[string]any{
		"index":      l.Index,
		"name":       l.Name,
		"kind":       psdKindText(l.Kind),
		"visible":    l.Visible,
		"clipped":    l.Clipped,
		"has_mask":   l.HasMask,
		"opacity":    int(l.Opacity),
		"blend_mode": l.BlendMode,
		"x":          l.Bounds.Min.X,
		"y":          l.Bounds.Min.Y,
		"width":      l.Bounds.Dx(),
		"height":     l.Bounds.Dy(),
		"channels":   l.Channels,
	}
}

// ─────────────────────────────────────────────────────────── psd_read

type psdReadTool struct{ *services.BaseTool }

// NewPsdReadTool 读分层文档的结构。
func NewPsdReadTool() *psdReadTool {
	return &psdReadTool{BaseTool: services.NewBaseTool("psd_read",
		"读取 PSD/PSB 分层文档的结构：文档尺寸、位深、有无透明通道、DPI、图层数与逐层清单（名称、角色 图层/分组/界桩、可见性、不透明度、混合模式、剪贴、遮罩、边界框、通道）。一个像素都不解，所以位深与透明按文档头报、不扫描像素。逐层像素请走 psd_layer_export。",
		true, "ps",
		services.Schema(services.Obj(
			"path", services.Str("PSD/PSB 路径"),
		), "path"))}
}

func (t *psdReadTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, inRel, err := mediaResolveInput(ctx, args.Str("path"))
	if err != nil {
		return "", err
	}
	// SkipMerge：这格的承诺是「看结构不动像素」，解一遍合成图会让几百兆的 PSD 白等一次全量解码。
	doc, e := imgproc.ReadPSD(inAbs, spi.DecodeOptions{Limits: spi.DefaultLimits, SkipMerge: true})
	if e != nil {
		return e.Error(), nil
	}
	layers := make([]map[string]any, 0, len(doc.Layers))
	for _, l := range doc.Layers {
		layers = append(layers, layerEntry(l))
	}
	return jsonResult(map[string]any{
		"path":        inRel,
		"format":      string(doc.Meta.Format),
		"codec":       doc.Meta.Codec,
		"width":       doc.Meta.Width,
		"height":      doc.Meta.Height,
		"bit_depth":   doc.Meta.BitDepth,
		"has_alpha":   doc.Meta.HasAlpha,
		"dpi":         doc.Meta.DPI,
		"layer_count": len(layers),
		"icc_bytes":   len(doc.Meta.ICC),
		"xmp_bytes":   len(doc.Meta.XMP),
		"has_merged":  doc.Merged != nil,
		"layers":      layers,
		"warnings":    warningsField(doc.Meta.Warnings),
	}), nil
}

// ─────────────────────────────────────────────────────────── psd_layer_export

type psdLayerExportTool struct{ *services.BaseTool }

// layerNameUnsafe 图层名直接来自文件，里面什么都有：路径分隔符、Windows 保留字符、控制符。
var layerNameUnsafe = regexp.MustCompile(`[^0-9A-Za-z._\-\p{Han}\p{L} ]+`)

// layerFileStem 把图层名变成安全文件名片段：它是「图层名不许决定写到哪」这条的唯一出处。
//
// 分隔符（两种平台都算）与控制字符一律换掉、首尾的点剥掉、长度封顶 48 字符。
// 于是 `../../evil` 与 `..` 这种名字只能落成一个留在输出目录里的文件，
// 而几百字的日文长名不会把整条路径撑过 Windows 的长度上限。
// 这里收口之后就不必再在写文件前问一次「是否在目录内」——那道闸在这份输入上是恒真的。
func layerFileStem(name string) string {
	s := layerNameUnsafe.ReplaceAllString(name, "_")
	s = strings.Join(strings.Fields(s), "_")
	s = strings.Trim(s, "._ ")
	if s == "" {
		return "layer"
	}
	if len(s) > 48 {
		// 按字符切而不是按字节：图层名几乎必然是中文，字节切会把最后一个字切成半个 rune，
		// 非法 UTF-8 落到 Windows 文件名上就是「写出一个乱码文件」。
		r := []rune(s)
		return string(r[:48])
	}
	return s
}

// NewPsdLayerExportTool 逐层导出像素。
func NewPsdLayerExportTool() *psdLayerExportTool {
	return &psdLayerExportTool{BaseTool: services.NewBaseTool("psd_layer_export",
		"逐层导出 PSD/PSB 的图层像素：每张输出「图层序号-图层名.后缀」的扁平图（图层落在文档尺寸里，层外透明）。layer_indexes 取自 psd_read 结果里的 index，不填则导出全部图层（含隐藏的，分组本身没有像素会自动跳过）。warnings 里说明被跳过的层。",
		false, "ps",
		services.Schema(services.Obj(
			"input_path", services.Str("PSD/PSB 路径"),
			"output_dir", services.Str("输出目录"),
			"layer_indexes", services.Arr("要导出的图层序号（psd_read 结果里的 index），不填＝全部", services.Num("图层序号")),
			"format", services.Str("输出后缀（"+writableListText()+"），默认 png"),
		), "input_path", "output_dir"))}
}

func (t *psdLayerExportTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, _, err := mediaResolveInput(ctx, args.Str("input_path"))
	if err != nil {
		return "", err
	}
	outDir, outRel, err := mediaResolveOutput(ctx, args.Str("output_dir"), nil)
	if err != nil {
		return "", err
	}
	formatArg := strings.ToLower(strings.TrimSpace(args.Str("format")))
	if formatArg == "" {
		formatArg = "png"
	}
	if !containsStr(imageOutExts, formatArg) {
		return fmt.Sprintf("输出后缀必须是 %s 之一", writableListText()), nil
	}

	doc, e := imgproc.ReadPSD(inAbs, spi.DecodeOptions{Limits: spi.DefaultLimits, SkipMerge: true})
	if e != nil {
		return e.Error(), nil
	}
	want, e := wantedLayers(args, len(doc.Layers))
	if e != nil {
		return e.Error(), nil
	}
	if e := os.MkdirAll(outDir, 0o755); e != nil {
		return fmt.Sprintf("创建输出目录失败：%s", e), nil
	}

	results := []map[string]any{}
	var warns []string
	for _, idx := range want {
		layer := doc.Layers[idx]
		// 分组与界桩在 PSD 里没有自己的像素（Photoshop 亦然），这不算失败，但要出声：
		// 静默少导一层，用户会以为这个分组是空的。
		if layer.Kind != spi.LayerPlain {
			warns = append(warns, fmt.Sprintf("第 %d 层「%s」是 %s，没有自己的像素，已跳过", idx, layer.Name, psdKindText(layer.Kind)))
			results = append(results, map[string]any{"index": idx, "name": layer.Name, "skipped": psdKindText(layer.Kind)})
			continue
		}
		img, e := doc.LayerImage(idx)
		if e != nil {
			results = append(results, map[string]any{"index": idx, "name": layer.Name, "error": e.Error()})
			continue
		}
		// 序号在前：同名图层（Photoshop 允许）否则会互相覆盖，而覆盖是静默的。
		fname := fmt.Sprintf("%03d-%s.%s", idx, layerFileStem(layer.Name), formatArg)
		outPath := filepath.Join(outDir, fname)
		if e := imgproc.EncodeFile(img, outPath, imageEncodeOptions(90)); e != nil {
			results = append(results, map[string]any{"index": idx, "name": layer.Name, "error": e.Error()})
			continue
		}
		results = append(results, map[string]any{
			"index": idx, "name": layer.Name,
			"output": filepath.ToSlash(filepath.Join(outRel, fname)),
			"width":  img.Meta.Width, "height": img.Meta.Height,
			"size_after": fileSize(outPath),
			"warnings":   warningsField(img.Meta.Warnings),
		})
	}
	return jsonResult(map[string]any{
		"output_dir":  outRel,
		"doc_width":   doc.Meta.Width,
		"doc_height":  doc.Meta.Height,
		"layer_count": len(doc.Layers),
		"format":      formatArg,
		"count":       len(results),
		"results":     results,
		"warnings":    warningsField(warns),
	}), nil
}

// wantedLayers 把 layer_indexes 落成存在的层序号；不填＝全部。
//
// 越界序号直接报错而不是跳过：模型数图层时常差一，静默跳过会让它以为导出成功了。
func wantedLayers(args jsonx.Object, n int) ([]int, error) {
	arr := args.Arr("layer_indexes")
	if len(arr) == 0 {
		out := make([]int, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, i)
		}
		return out, nil
	}
	seen := map[int]bool{}
	out := make([]int, 0, len(arr))
	for _, item := range arr {
		idx := jsonx.ToInt(item)
		if idx < 0 || idx >= n {
			return nil, fmt.Errorf("图层序号 %d 不在 0..%d 之间（这份文档有 %d 层）", idx, n-1, n)
		}
		if seen[idx] {
			continue
		}
		seen[idx] = true
		out = append(out, idx)
	}
	return out, nil
}
