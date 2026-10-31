package impl

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/psdedit"
	"github.com/mowen/mowen-go/src/internal/psdedit/spi"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// psd_edit 一个工具覆盖两件事：新建一份分层 PSD，或在已有 PSD 上改图层后另存。
//
// 为什么不拆成两个工具：两件事共用同一套参数词汇（画布、图层、动作），
// 拆开会让模型在同一份文件上反复试哪个名字对。合成图那一栏也只在这一处需要交代。
//
// 降级一律记账：这一档的合成图算不全（见 psdedit/impl/composite.go 的 SKIP LIST），
// 所以 warnings 会逐条点名缺了什么，而不是笼统一句「部分功能不支持」。

type psdEditTool struct{ *services.BaseTool }

// NewPsdEditTool 编辑 PSD/PSB 图层。
func NewPsdEditTool() *psdEditTool {
	return &psdEditTool{BaseTool: services.NewBaseTool("psd_edit",
		"编辑 PSD/PSB 分层文档。mode=create 时用 source_images 里的图片新建一份分层 PSD：" +
			"canvas_width/canvas_height 定画布，layers 数组按从底到顶的顺序给每层（name 图层名、source_image 像素来源、x/y 位置、opacity 0-255、blend_mode 混合模式、visible 可见性、group 图层名相同的相邻层会归成一组）。" +
			"mode=edit 时对 input_path 施加 ops 后写到 output_path：" +
			"ops 支持 remove_layer（删层）、set_name（改名）、set_opacity（改不透明度）、set_visible（改显隐）、set_blend（改混合模式）、reorder（挪位置）、add_layer（插入图层）；" +
			"layer_index 用 psd_read 结果里的 index，不给就用 layer_name。" +
			"结果里的 warnings 逐条说明这次丢了什么或做了什么降级，务必读一遍再决定能不能直接用。",
		false, "ps",
		services.Schema(services.Obj(
			"mode", services.Str("create=新建一份 PSD；edit=改已有 PSD 后另存（默认 edit）"),
			"input_path", services.Str("mode=edit 时的源 PSD/PSB 路径"),
			"output_path", services.Str("输出路径，必须以 .psd 或 .psb 结尾"),
			"overwrite", services.Bool("输出已存在时是否覆盖（默认 false，避免吃掉源文件）"),
			"canvas_width", services.Num("mode=create 的画布宽"),
			"canvas_height", services.Num("mode=create 的画布高"),
			"dpi", services.Num("mode=create 的分辨率（可选）"),
			"bit_depth", services.Num("mode=create 的位深：8 或 16（默认 8；16 位会把图层信息放进 Lr16 全局块）"),
			"layers", services.Arr("mode=create 的图层数组，从底到顶", services.Obj(
				"name", services.Str("图层名"),
				"source_image", services.Str("这一层的像素来源（PNG 等扁平图）"),
				"x", services.Num("在画布上的横向位置，可为负"),
				"y", services.Num("在画布上的纵向位置，可为负"),
				"width", services.Num("层宽，不填＝用图片原始宽度"),
				"height", services.Num("层高，不填＝用图片原始高度"),
				"opacity", services.Num("不透明度 0-255（默认 255）"),
				"blend_mode", services.Str("混合模式名，如 normal/multiply/screen/overlay；默认 normal"),
				"visible", services.Bool("是否可见（默认可见）"),
				"clipped", services.Bool("是否剪贴到下层"),
				"mask_path", services.Str("用户遮罩来源（可选）"),
				"group", services.Str("图层组名：相邻且组名相同的若干层会归成一组（可选）"),
			)),
			"ops", services.Arr("mode=edit 的编辑动作，按顺序施加", services.Obj(
				"action", services.Str("remove_layer / set_name / set_opacity / set_visible / set_blend / reorder / add_layer"),
				"layer_index", services.Num("图层序号（psd_read 结果里的 index）"),
				"layer_name", services.Str("图层名（不给 layer_index 时用它指认）"),
				"name", services.Str("set_name 的新名字 / add_layer 的图层名"),
				"value", services.Num("set_opacity 的 0-255 / set_visible 的 0或1 / reorder 的目标序号"),
				"blend_mode", services.Str("set_blend 的混合模式名"),
				"source_image", services.Str("add_layer 的像素来源"),
				"x", services.Num("add_layer 的位置"),
				"y", services.Num("add_layer 的位置"),
			)),
			"rebuild_composite", services.Bool("mode=edit 时是否重算合成图（默认 false：沿用文件里的，并在文件里标记为过时，Photoshop 打开时自己重算）"),
		), "output_path"))}
}

func (t *psdEditTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(args.Str("mode")))
	if mode == "" {
		mode = "edit"
	}
	if mode != "create" && mode != "edit" {
		return fmt.Sprintf("mode 只能是 create 或 edit，收到的是 %q", mode), nil
	}

	// 输出路径：后缀先自己判一遍（写成一句人话），再过沙箱与父目录那道闸。
	// 沙箱类错误才往上抛 error——那是硬错，模型改了参数也没用。
	raw := strings.TrimSpace(args.Str("output_path"))
	if raw == "" {
		return "output_path 不能为空", nil
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(raw), "."))
	if ext != "psd" && ext != "psb" {
		return "output_path 必须以 .psd 或 .psb 结尾（这一档写的是分层 PSD，不是扁平图）", nil
	}
	outAbs, outRel, err := mediaResolveOutput(ctx, raw, []string{"psd", "psb"})
	if err != nil {
		return "", err
	}
	reg := psdedit.Default()
	if err := reg.Supported(outAbs); err != nil {
		return err.Error(), nil
	}

	if mode == "create" {
		return t.doCreate(reg, args, ctx, outAbs, outRel)
	}
	return t.doEdit(reg, args, ctx, outAbs, outRel)
}

func (t *psdEditTool) doCreate(reg *psdedit.Registry, args jsonx.Object, ctx *services.ToolContext, outAbs, outRel string) (string, error) {
	w := args.Int("canvas_width")
	h := args.Int("canvas_height")
	if w <= 0 || h <= 0 {
		return "新建 PSD 时 canvas_width 与 canvas_height 都必须大于 0（从 psd_read 结果里取画布尺寸）", nil
	}
	layers, e := parseLayerSpecs(args.Arr("layers"))
	if e != nil {
		return e.Error(), nil
	}
	if len(layers) == 0 {
		return "新建 PSD 至少要给一层：layers 数组不能为空，每层要有 source_image", nil
	}
	// 像素来源逐个过沙箱：图层名可以决定显示，但不许决定写到哪。
	for i := range layers {
		if layers[i].MaskPath != "" {
			abs, _, err := mediaResolveInput(ctx, layers[i].MaskPath)
			if err != nil {
				return "", err
			}
			layers[i].MaskPath = abs
		}
		abs, _, err := mediaResolveInput(ctx, layers[i].SourceImage)
		if err != nil {
			return "", err
		}
		layers[i].SourceImage = abs
	}
	depth := args.Int("bit_depth")
	if depth != 0 && depth != 8 && depth != 16 {
		return fmt.Sprintf("bit_depth 只能是 8 或 16，收到的是 %d", depth), nil
	}
	req := &spi.CreateRequest{
		Width: w, Height: h, Depth: depth,
		DPI:     float64(args.Int("dpi")),
		Layers:  layers,
	}
	data, rep, err := reg.Create(spi.FormatOfPath(outAbs), req)
	if err != nil {
		return err.Error(), nil
	}
	if err := os.MkdirAll(dirOf(outAbs), 0o755); err != nil {
		return fmt.Sprintf("创建输出目录失败：%s", err), nil
	}
	if err := writeOut(outAbs, data); err != nil {
		return fmt.Sprintf("写入失败：%s", err), nil
	}
	rep.Output = outRel
	rep.Size = int64(len(data))
	return jsonResult(map[string]any{
		"mode": "create", "output": outRel,
		"width": rep.Width, "height": rep.Height,
		"bit_depth": rep.Depth, "version": rep.Version,
		"layer_count": rep.LayerCount, "size_after": rep.Size,
		"applied": warningsField(rep.Applied), "warnings": warningsField(rep.Warnings),
	}), nil
}

func (t *psdEditTool) doEdit(reg *psdedit.Registry, args jsonx.Object, ctx *services.ToolContext, outAbs, outRel string) (string, error) {
	inAbs, inRel, err := mediaResolveInput(ctx, args.Str("input_path"))
	if err != nil {
		return "", err
	}
	ops := parseOps(args.Arr("ops"))
	if len(ops) == 0 {
		return "编辑 PSD 时 ops 不能为空：至少给一条动作（remove_layer / set_name / set_opacity / set_visible / set_blend / reorder / add_layer）", nil
	}
	// 像素来源（add_layer 用）逐个过沙箱。
	for i := range ops {
		if ops[i].Kind == spi.OpAddLayer && ops[i].Layer.SourceImage != "" {
			abs, _, err := mediaResolveInput(ctx, ops[i].Layer.SourceImage)
			if err != nil {
				return "", err
			}
			ops[i].Layer.SourceImage = abs
		}
	}
	rep, err := reg.Edit(spi.FormatOfPath(outAbs), inAbs, &spi.EditRequest{
		Ops:              ops,
		RebuildComposite: args.Int("rebuild_composite") != 0 || args.Bool("rebuild_composite"),
	}, outAbs, spi.SaveOptions{Overwrite: args.Bool("overwrite")})
	if err != nil {
		// 「一条都没落地」不是硬错，而且报告里那几条「哪条被拒、为什么」才是模型要的现场。
		// 所以这里照样回出结构化回执，让它能对着原因改参数重试。
		if errors.Is(err, spi.ErrNothingToApply) && rep != nil {
			return jsonResult(map[string]any{
				"mode": "edit", "input": inRel, "output": outRel,
				"width": rep.Width, "height": rep.Height,
				"bit_depth": rep.Depth, "version": rep.Version,
				"layer_count": rep.LayerCount,
				"applied": warningsField(rep.Applied),
				"skipped":  skipField(rep.Skipped),
				"warnings": warningsField(append(rep.Warnings,
					"没有一条动作落地，文件未改动。skipped 里逐条写了原因；常见的两种是图层序号不对（请先用 psd_read 核对，分组与界桩也各占一个序号）与不认识的动作名。")),
				"file_untouched": true,
			}), nil
		}
		return err.Error(), nil
	}
	return jsonResult(map[string]any{
		"mode": "edit", "input": inRel, "output": outRel,
		"width": rep.Width, "height": rep.Height,
		"bit_depth": rep.Depth, "version": rep.Version,
		"layer_count": rep.LayerCount, "size_after": rep.Size,
		"applied": warningsField(rep.Applied),
		"skipped": skipField(rep.Skipped),
		"warnings": warningsField(rep.Warnings),
	}), nil
}

// parseLayerSpecs 把模型给的图层数组落成规格。
func parseLayerSpecs(items []any) ([]spi.LayerSpec, error) {
	out := make([]spi.LayerSpec, 0, len(items))
	for i, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("第 %d 层不是一个对象", i)
		}
		src := strings.TrimSpace(str(m["source_image"]))
		if src == "" {
			return nil, fmt.Errorf("第 %d 层没有给 source_image（每层都要有像素来源）", i)
		}
		spec := spi.LayerSpec{
			Name:         str(m["name"]),
			SourceImage:  src,
			X:            num(m["x"]),
			Y:            num(m["y"]),
			Width:        num(m["width"]),
			Height:       num(m["height"]),
			Opacity:      uint8(clamp255(num(m["opacity"]))),
			BlendMode:    str(m["blend_mode"]),
			MaskPath:     str(m["mask_path"]),
			Group:        str(m["group"]),
			Visible:      true,
		}
		if v, present := m["visible"]; present {
			spec.Visible = truthy(v)
		}
		spec.Clipped = truthy(m["clipped"])
		if spec.Name == "" {
			spec.Name = fmt.Sprintf("图层 %d", i+1)
		}
		out = append(out, spec)
	}
	return out, nil
}

// parseOps 把模型给的动作数组落成 spi.Op。
func parseOps(items []any) []spi.Op {
	out := make([]spi.Op, 0, len(items))
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		action := strings.ToLower(strings.TrimSpace(str(m["action"])))
		op := spi.Op{
			Name:     str(m["layer_name"]),
			Text:     str(m["name"]),
			HasIndex: hasKey(m, "layer_index"),
		}
		if op.HasIndex {
			op.Index = num(m["layer_index"])
		}
		if v := str(m["blend_mode"]); v != "" {
			op.Text = v
		}
		switch action {
		case "remove_layer":
			op.Kind = spi.OpRemoveLayer
		case "set_name":
			op.Kind = spi.OpSetName
		case "set_opacity":
			op.Kind = spi.OpSetOpacity
			op.Value = clamp255(num(m["value"]))
		case "set_visible":
			op.Kind = spi.OpSetVisible
			if truthy(m["value"]) {
				op.Value = 1
			}
		case "set_blend":
			op.Kind = spi.OpSetBlend
		case "reorder":
			op.Kind = spi.OpReorder
			op.Value = num(m["value"])
		case "add_layer":
			op.Kind = spi.OpAddLayer
			op.Layer = spi.LayerSpec{
				Name:        str(m["name"]),
				SourceImage: str(m["source_image"]),
				X:           num(m["x"]),
				Y:           num(m["y"]),
				Opacity:     255,
				Visible:     true,
			}
			if op.Layer.Name == "" {
				op.Layer.Name = "新图层"
			}
			// 给了 layer_index 就是插到它前面；不给就追加到顶。
			if !op.HasIndex {
				op.HasIndex = false
			}
		default:
			continue
		}
		out = append(out, op)
	}
	return out
}

func skipField(items []spi.SkippedOp) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, s := range items {
		e := map[string]any{"action": string(s.Op.Kind), "reason": s.Reason}
		if s.Op.Name != "" {
			e["layer_name"] = s.Op.Name
		}
		if s.Op.HasIndex {
			e["layer_index"] = s.Op.Index
		}
		out = append(out, e)
	}
	return out
}

func str(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

func num(v any) int {
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	case int64:
		return int(t)
	case json.Number:
		n, err := t.Int64()
		if err != nil {
			return 0
		}
		return int(n)
	}
	return 0
}

func truthy(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case float64:
		return t != 0
	case string:
		return t == "true" || t == "1" || t == "yes"
	}
	return false
}

func hasKey(m map[string]any, k string) bool {
	_, ok := m[k]
	return ok
}

func clamp255(v int) int {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

func dirOf(p string) string {
	if i := strings.LastIndexAny(p, "/\\"); i > 0 {
		return p[:i]
	}
	return "."
}

func writeOut(p string, data []byte) error { return os.WriteFile(p, data, 0o644) }
