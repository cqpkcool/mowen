// 绘图与选区的工具出口：把 imgproc 门面（Draw / BuildSelection）接成两条工具，
// 画布上的工具节点因此能按参数出图、出掩码——不需要任何交互式画布。
//
// 为什么是两条而不是一条：
//   - image_draw 要的是「画完的那张图」，选区只是它的一个约束条件；
//   - image_mask 要的是「那张灰度掩码本身」，它不进画布、直接落盘，
//     产物可以拿去当 psd_edit 的 mask_path、image_draw 的遮码，或者人工核对选区形状。
//
// 合成一条就要在回执里同时讨好两种用途，而这两条路的必填项正好相反
// （draw 没有选区照样画，mask 没有选区等于交一张全黑的图）。
//
// 货币只在这里换一次：颜色与 alpha 收 0..255，不透明度收 0..1，
// 换算住在 media_draw_spec.go 的 u8To1 那一处；门面里全是 0..1 的直通浮点。
package impl

import (
	"fmt"
	"sort"
	"strings"

	"github.com/mowen/mowen-go/src/internal/imgproc"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// 绘制这一族允许处理的画布上限（单边与总格数）。
//
// 它比解码那道闸（spi.DefaultLimits 的 6.4 亿格）小得多，因为浮点面的体积按 8 倍的 8 位图算：
// fx.Surface 每格 4 个 float32=16 字节，Draw 同时握着「画布 + 一条整幅临时层」两张，
// 再加颜料缓冲最坏一份。2500 万格的最坏驻留约 1.2GB，再大就是拿一个 JSON 数字去换一台机器的内存。
// 解压炸弹的同一思路（分配之前判）住在这里，而不是等 runtime 报 out of memory。
const (
	drawMaxSide  = 20000
	drawMaxPixel = 25_000_000
)

// checkDrawCanvas 画布尺寸的体积闸。回的是人话，模型改了参数就能过。
func checkDrawCanvas(w, h int) error {
	if w <= 0 || h <= 0 {
		return fmt.Errorf("画布尺寸 %dx%d 不合法（宽高都要大于 0）", w, h)
	}
	if w > drawMaxSide || h > drawMaxSide {
		return fmt.Errorf("画布单边 %dx%d 超出这一档的上限 %d（绘制按浮点位图算，单边最多 %d）", w, h, drawMaxSide, drawMaxSide)
	}
	if w*h > drawMaxPixel {
		return fmt.Errorf("画布 %dx%d 共 %d 格，超出这一档的上限 %d 格（先缩小尺寸，或分批画完再拼接）", w, h, w*h, drawMaxPixel)
	}
	return nil
}

// blendModeListText 混合模式清单，出处是 imgproc.BlendModeNames（fx.LayerModes 的唯一列表）。
// 描述与报错都从这一条取，不在两侧手抄。
func blendModeListText() string {
	return strings.Join(imgproc.BlendModeNames(), " / ")
}

// colorDesc 颜色字段的取值域文案，出现在每一处收颜色的地方（一份措辞，改一处就全改）。
const colorDesc = "颜色数组 [r,g,b] 或 [r,g,b,a]，每一项 0..255；缺 alpha 按不透明"

// ─────────────────────────────────────────────────────────── image_draw

type imageDrawTool struct{ *services.BaseTool }

// NewImageDrawTool 按参数程序化绘制一张位图。
func NewImageDrawTool() *imageDrawTool {
	return &imageDrawTool{BaseTool: services.NewBaseTool("image_draw",
		"程序化绘制：按参数在画布上画形状/渐变/描边/泛洪/叠图，产出一张扁平位图（"+writableListText()+"）。"+
			"两种起点：给 input_path 就在已有图上画（PSD/PSB 取文件里存好的合成图）；不给就按 canvas_width/canvas_height+background 新建一张。"+
			"selections 是一组选区（rect/ellipse/polygon/line_row/line_column/wand/color_range/color_range_samples/color_range_lab/hue_range/tone_range/invert，按顺序用 mode 合并），modify 对合并后的整块选区做扩展/收缩/边界；"+
			"ops 是绘制指令，按数组顺序落地、后画的压在前面的，kind 取 rect/rounded_rect/ellipse/polygon/star/line/bucket/image。"+
				"颜色一律 0..255 的数组，不透明度是 0..1 的小数。"+
				"实色可以直接平铺：形状给 op 级的 color、描边给 stroke 级的 color 就按实色取用；渐变要写进 fill 或 stroke.paint（那才有 kind 与 stops）。"+
			"颜色一律 0..255 的数组，不透明度是 0..1 的小数。选区只在进入时按那张图取样一次，之后画多少笔都不重选（与 Photoshop 同）；要按画完的结果再选就分两次调用。"+
			"回执的 applied/skipped 逐条点名哪笔没画、为什么，warnings 说明这次丢了什么或哪个旋钮没生效。"+
			"未移植的：笔刷压感、文字排版、羽化与平滑的高斯核、图案填充、pass-through 混合模式。",
		// 分组 ps 而不是 media_image：这一族按 PS 语义干活（选区→画→调色），前端与画布按分组列族，
		// 混在「图片」那一格里就等于把「通用图片工具」与「PS 设计工具」两种能力说成一种。
		false, "ps",
		services.Schema(services.Obj(
			"output_path", services.Str("输出图片路径（"+writableListText()+"）"),
			"input_path", services.Str("要往上画的已有图片（可选；PSD/PSB 取其合成图）。不给就是新建画布"),
			"canvas_width", services.Num("新建画布的宽（给了 input_path 时忽略，尺寸随那张图）"),
			"canvas_height", services.Num("新建画布的高"),
			"background", services.Arr("新建画布的底色，"+colorDesc+"。留空＝不透明白；要透明就显式写 [0,0,0,0]", services.Num("0..255")),
			"quality", services.Num("JPEG 质量 1-100，默认 82；PNG 走最佳压缩"),
			"selections", services.Arr("选区数组，按顺序合并；为空＝整幅可画", drawSelItemSchema()),
			"modify", services.Obj(
				"expand", services.Float("扩展选区的半径（文档像素，>=0）"),
				"contract", services.Float("收缩选区的半径（文档像素）"),
				"border", services.Float("只留边界环的宽度（文档像素）"),
				"feather", services.Float("羽化半径（未移植，给了非零值会落一条告警并跳过）"),
				"smooth", services.Float("平滑半径（未移植，同上）"),
			),
			"ops", services.Arr("绘制指令数组，按顺序落地", drawOpItemSchema()),
		), "output_path", "ops"))}
}

// drawPaintSchema 一份颜料的 schema（fill 与 stroke.paint 共用这一份描述）。
func drawPaintSchema() jsonx.Object {
	return services.Obj(
		"kind", services.Str("solid / none / linear / radial / angle / reflected / diamond；留空＝solid"),
		"color", services.Arr(colorDesc, services.Num("0..255")),
		"angle", services.Float("渐变轴角度（度，y 向下所以正值视觉顺时针）"),
		"scale", services.Float("渐变跨度倍率（>0；留空或 0 都按 1.0 办）"),
		"reverse", services.Bool("取样后把 t 取反（首尾调换）"),
		"dither", services.Bool("抖动打断 8 位带状分层"),
		"align", services.Bool("与图层对齐：真＝渐变帧用形状自己的包盒，假＝整幅画布（默认真）"),
		"offset", services.Obj(
			"x", services.Float("渐变中心的横向偏移，单位是帧宽的比例"),
			"y", services.Float("纵向偏移，单位是帧高的比例"),
		),
		"stops", services.Arr("渐变色的色标（渐变必填，至少 1 枚；乱序会按位置排好）", services.Obj(
			"at", services.Float("位置 0..1"),
			"color", services.Arr(colorDesc, services.Num("0..255")),
		)),
		"opacity_stops", services.Arr("不透明度标（可选；不给就用每枚色标自带的 alpha）", services.Obj(
			"at", services.Float("位置 0..1"),
			"opacity", services.Float("不透明度 0..1"),
		)),
		"midpoints", services.Arr("每段色标之间的中点（0..1，长度不必与 stops 相同，越界即 0.5）", services.Float("0..1")),
	)
}

// drawOpItemSchema 一条绘制指令的 schema。kind 决定其余字段里哪些被读，
// 读不到的会被回执点名（所以这里把每个字段的归属写在文案里）。
func drawOpItemSchema() jsonx.Object {
	return services.Obj(
		"kind", services.Str(drawKindsText()),
		"x", services.Float("左上角横坐标（文档像素，形状类）"),
		"y", services.Float("左上角纵坐标"),
		"width", services.Float("宽（形状类；可负，取绝对值）"),
		"height", services.Float("高（形状类）"),
		"radii", services.Arr("圆角半径（rounded_rect）：1..4 个数按 CSS 简写展开到四角 [左上,右上,右下,左下]", services.Float("文档像素，>=0")),
		"points", services.Arr("顶点表（polygon 用，3 个以上；每项 {x,y} 或 [x,y]）", services.Obj(
			"x", services.Float("横坐标"), "y", services.Float("纵坐标"))),
		"sides", services.Num("正多边形/星的边数（polygon 没给顶点表时与 x/y/width/height 一起用；star 必填）"),
		"star_ratio", services.Float("星的内接半径比（star 用，0..1；>=1 会退化成多边形）"),
		"x1", services.Float("线段起点横坐标（line）"),
		"y1", services.Float("线段起点纵坐标"),
		"x2", services.Float("线段终点横坐标"),
		"y2", services.Float("线段终点纵坐标"),
		"weight", services.Float("线段粗细（line 只读这个，stroke 整条忽略）"),
		"fill", drawPaintSchema(),
		"stroke", services.Obj(
			"paint", drawPaintSchema(),
			"color", services.Arr("扁平写法：只描实色时把颜色直接放在这里，与 paint 二选一（paint 在场时以它为准）。"+colorDesc, services.Num("0..255")),
			"width", services.Float("笔画宽度（文档像素，>0；留空＝1）"),
			"cap", services.Str("端头：butt / round / square"),
			"join", services.Str("转角：miter / round / bevel"),
			"align", services.Str("落位：center / inside / outside（这一栏与颜料里的 align 不是一回事：那一个是渐变帧，这一条是笔画压在轮廓的哪一侧）"),
			"miter_limit", services.Float("尖角接合上限（留空＝4.0，须 >=1）"),
			"dashes", services.Arr("虚线图案（on,off,on,off…，文档像素；空＝实线）", services.Float(">=0")),
			"dash_offset", services.Float("虚线相位起点"),
			"opacity", services.Float("整条笔画的不透明度 0..1（留空＝1；不许写 0，那会被当成没填）"),
		),
		"blend_mode", services.Str("混合模式名，留空＝normal。可用："+blendModeListText()),
		"opacity", services.Float("整条指令的不透明度 0..1（留空＝1；不许写 0）"),
		"seed", services.Obj(
			"x", services.Num("泛洪起点列（bucket，文档坐标）"),
			"y", services.Num("泛洪起点行"),
		),
		"tolerance", services.Float("泛洪容差（bucket，按 8 位格计价的 0..255 量级；0＝精确匹配）"),
		"contiguous", services.Bool("泛洪/魔棒是否只连相邻格（假＝全图同色都算）"),
		"anti_alias", services.Bool("抗锯齿（bucket/椭圆/套索/魔棒那几支读它）"),
		"color", services.Arr("泛洪的颜料（bucket 必填，只吃实色）；形状没给 fill 时它也当实色填充用，"+colorDesc, services.Num("0..255")),
		"lock_transparency", services.Bool("锁透明像素：bucket 不往 alpha=0 的格子上写（只有 bucket 读它）"),
		"source_image", services.Str("要叠进来的那张图（image 必填，工作目录内）"),
		"offset", services.Obj(
			"x", services.Num("叠图左上角的列（image，文档坐标，可为负）"),
			"y", services.Num("叠图左上角的行"),
		),
		"mask_path", services.Str("叠图的灰度遮码（image，可选）：这张掩码 PNG 的红通道当覆盖率乘进 alpha"),
	)
}

// drawSelItemSchema 一条选区的 schema，与 imgproc 的 SelSpec 一一对应。
func drawSelItemSchema() jsonx.Object {
	return services.Obj(
		"kind", services.Str("rect / ellipse / polygon / line_row / line_column / wand / color_range / color_range_samples / color_range_lab / hue_range / tone_range / invert"),
		"mode", services.Str("与已有选区的合并方式：replace / add / subtract / intersect，留空＝replace"),
		"x", services.Float("选框左上角横坐标（rect/ellipse）"),
		"y", services.Float("选框左上角纵坐标"),
		"width", services.Float("选框宽"),
		"height", services.Float("选框高"),
		"points", services.Arr("套索顶点（polygon，3 个以上；不足 3 点回空掩码，与源同）", services.Obj(
			"x", services.Float("横坐标"), "y", services.Float("纵坐标"))),
		"point", services.Obj(
			"x", services.Float("单列选框读这一栏（line_column）"),
			"y", services.Float("单行选框读这一栏（line_row）"),
		),
		"seed", services.Obj(
			"x", services.Num("魔棒种子列（wand，文档坐标）"),
			"y", services.Num("魔棒种子行"),
		),
		"tolerance", services.Float("魔棒容差（按 8 位格计价的 0..255 量级）"),
		"contiguous", services.Bool("魔棒是否只连相邻格"),
		"anti_alias", services.Bool("抗锯齿（椭圆/套索/魔棒读）"),
		"color", services.Arr("吸管单色（color_range），"+colorDesc, services.Num("0..255")),
		"fuzziness", services.Float("色彩范围模糊度（0..255 量级，越大选得越宽）"),
		"samples", services.Arr("多枚取样点（color_range_samples / color_range_lab 的局部化位置）", services.Obj(
			"color", services.Arr(colorDesc, services.Num("0..255")),
			"x", services.Num("取样点列坐标（不给就不参与局部化）"),
			"y", services.Num("取样点行坐标"),
		)),
		"localize_radius", services.Float("局部化半径（文档像素）：只在这一支给过位置时才生效"),
		"hue_center", services.Float("色相角（hue_range：0/60/120/180/240/300 对应红/黄/绿/青/蓝/品红）"),
		"tone_lo", services.Float("色调区间下界（tone_range，按 Rec.601 亮度 0..255）"),
		"tone_hi", services.Float("色调区间上界（0..255）"),
		"tone_falloff", services.Float("区间外的衰减宽度（0..255）"),
		"lab_lo", services.Arr("Lab 范围下界 [L,a,b]（color_range_lab；L 0..100，a/b 名义 −128..127）", services.Float("一个分量")),
		"lab_hi", services.Arr("Lab 范围上界 [L,a,b]", services.Float("一个分量")),
		"grid8", services.Bool("先把 Lab 折到 8 位格再比（局部化颜色范围那一档的默认）"),
	)
}

func (t *imageDrawTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("output_path"), imageOutExts)
	if err != nil {
		return "", err
	}
	req := imgproc.DrawRequest{}
	var warns []string
	var inRel string

	if raw := strings.TrimSpace(args.Str("input_path")); raw != "" {
		inAbs, rel, e := mediaResolveInput(ctx, raw)
		if e != nil {
			return "", e
		}
		inRel = rel
		bmp, de := imageDecode(inAbs)
		if de != nil {
			return de.Error(), nil
		}
		w, h := bmp.Image.Bounds().Dx(), bmp.Image.Bounds().Dy()
		if e := checkDrawCanvas(w, h); e != nil {
			return e.Error(), nil
		}
		req.Src = bmp.Image
		req.CanvasW, req.CanvasH = w, h
		warns = append(warns, bmp.Meta.Warnings...)
		// 位深这条降级必须说出来：fx 的数值底座是 8 位格，画完交回的就是 8 位。
		if bmp.Meta.BitDepth > 8 {
			warns = append(warns, fmt.Sprintf("输入是 %d 位/通道，画完统一降到 8 位（本族的量化唯一出处按 8 位格算）", bmp.Meta.BitDepth))
		}
	} else {
		req.CanvasW, req.CanvasH = args.Int("canvas_width"), args.Int("canvas_height")
		if req.CanvasW <= 0 || req.CanvasH <= 0 {
			return "新建画布要 canvas_width 与 canvas_height 都大于 0；要往已有图上画就给出 input_path", nil
		}
		if e := checkDrawCanvas(req.CanvasW, req.CanvasH); e != nil {
			return e.Error(), nil
		}
		bg, e := parseBackground(args)
		if e != nil {
			return e.Error(), nil
		}
		req.Background = bg
	}

	sels, selWarns, e := parseSelSpecs(args.Arr("selections"))
	if e != nil {
		return e.Error(), nil
	}
	warns = append(warns, selWarns...)
	mod, e := parseModify(args.Obj("modify"), &warns)
	if e != nil {
		return e.Error(), nil
	}
	req.Selections, req.Modify = sels, mod

	rawOps := args.Arr("ops")
	p := parseDrawOps(ctx, rawOps)
	warns = append(warns, p.warns...)
	if len(rawOps) == 0 {
		return "ops 不能为空：这一条工具就是「按参数画」，至少要给一条指令（kind 取 rect/rounded_rect/ellipse/polygon/star/line/bucket/image）", nil
	}
	if len(p.ops) == 0 {
		// 一条都没装配成功：这时连画布都不必生成，交一张空图回来比报错更坏——
		// 回执会同时说「成功」和「一笔没画」，模型分不清该改参数还是该收工。
		return "ops 里的每一条都没能解析成可执行的指令，这次一个像素都没落：\n" + drawSkipText(p.skipped), nil
	}
	req.Ops = p.ops

	bmp, rec, dwarns, e := imgproc.Draw(req)
	if e != nil {
		// 门面在这里回的都是「参数本身不对」：颜料、混合模式、坐标越界、渐变没色标。
		// 改参数就能过，所以带原文案回给模型，而不是吞成一句「绘制失败」。
		return e.Error(), nil
	}
	warns = append(warns, dwarns...)
	if e := imageEncode(bmp.Image, outAbs, args.Int("quality")); e != nil {
		return e.Error(), nil
	}

	out := map[string]any{
		"output":           outRel,
		"width":            rec.Width,
		"height":           rec.Height,
		// ops_total 按模型写的那份数组计，不是按装配合并功的那几条：
		// 「写了 9 条、画了 8 条、跳了 1 条」必须能从账面直接读出来。
		"ops_total":        len(rawOps),
		"ops_applied":      rec.Applied,
		"skipped":          drawSkipField(mergeDrawSkips(p.skipped, p.origins, rec.Skipped)),
		"selected_pixels":  rec.SelectedPixels,
		"selection_bounds": rec.Bounds,
		"size_after":       fileSize(outAbs),
		"warnings":         warningsField(warns),
	}
	if inRel != "" {
		out["input"] = inRel
	}
	return jsonResult(out), nil
}

// mergeDrawSkips 两份「没落地」合成一份按原数组序号排好的账面：
// 解析层逐条跳过的（Index 本来就是原数组序号）+ 门面画到一半放弃的
// （Index 是 req.Ops 里的位置，被跳过的指令不占位，所以先按 origins 换算回原数组）。
func mergeDrawSkips(parsed []imgproc.SkippedDraw, origins []int, fromDraw []imgproc.SkippedDraw) []imgproc.SkippedDraw {
	out := make([]imgproc.SkippedDraw, 0, len(parsed)+len(fromDraw))
	out = append(out, parsed...)
	for _, s := range fromDraw {
		if s.Index >= 1 && s.Index <= len(origins) {
			s.Index = origins[s.Index-1]
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out
}

// drawSkipText 逐条跳过的纯文本形态，只在「一条都没装配成功」时用（那时没有 JSON 账面可回）。
func drawSkipText(items []imgproc.SkippedDraw) string {
	out := make([]string, 0, len(items))
	for _, s := range items {
		out = append(out, fmt.Sprintf("第 %d 条（%s）：%s", s.Index, s.Kind, s.Reason))
	}
	return strings.Join(out, "\n")
}

// drawSkipField 没落地的指令逐条成账：序号、kind、门面给的原因。
// 只回「画了 3 笔」而实际 2 笔是最贵的错——模型会照着假数继续往下走。
func drawSkipField(items []imgproc.SkippedDraw) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, s := range items {
		out = append(out, map[string]any{"index": s.Index, "kind": s.Kind, "reason": s.Reason})
	}
	return out
}

// ─────────────────────────────────────────────────────────── image_mask

type imageMaskTool struct{ *services.BaseTool }

// NewImageMaskTool 把选区导出成灰度掩码。
func NewImageMaskTool() *imageMaskTool {
	return &imageMaskTool{BaseTool: services.NewBaseTool("image_mask",
		"选区→灰度掩码：对 input_path 按 selections 算覆盖率（0..1），写成一张整幅尺寸的灰度图（"+writableListText()+"，建议 .png：JPEG 会把软边压出块噪）。"+
			"这张产物是通用的：给 image_draw 的 ops[].mask_path 当叠图遮码（红通道当覆盖率）、给 psd_edit 的 layers[].mask_path 当图层遮罩、或者自己核对选区形状。"+
			"一条选区都没给＝全黑那张（这是「没有选区」，与 image_draw 里「没选区＝整幅可画」正好相反）；"+
			"选区被减空、种子在画布外都回全黑加一条告警，不报错。"+
			"回执的 selected_pixels（覆盖率>0 的格数）与 coverage_sum（等效选中像素数，半格计半）用来判断到底选到了什么。"+
			"取样的那几支（wand/color_range 族）读的是这张图本身的像点。",
		false, "ps",
		services.Schema(services.Obj(
			"input_path", services.Str("取样基准的那张图（必填；PSD/PSB 取其合成图）"),
			"output_path", services.Str("掩码输出路径（"+writableListText()+"）"),
			"selections", services.Arr("选区数组，按顺序合并", drawSelItemSchema()),
			"modify", services.Obj(
				"expand", services.Float("扩展半径（文档像素，>=0）"),
				"contract", services.Float("收缩半径（文档像素）"),
				"border", services.Float("边界环宽度（文档像素）"),
				"feather", services.Float("羽化半径（未移植，给了非零值会落一条告警并跳过）"),
				"smooth", services.Float("平滑半径（未移植，同上）"),
			),
			"quality", services.Num("JPEG 质量 1-100，默认 82；只对 .jpg 生效"),
		), "input_path", "output_path"))}
}

func (t *imageMaskTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, inRel, err := mediaResolveInput(ctx, args.Str("input_path"))
	if err != nil {
		return "", err
	}
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("output_path"), imageOutExts)
	if err != nil {
		return "", err
	}
	bmp, de := imageDecode(inAbs)
	if de != nil {
		return de.Error(), nil
	}
	w, h := bmp.Image.Bounds().Dx(), bmp.Image.Bounds().Dy()
	// 掩码这一条同样要过体积闸：Pixels 把整张图升成浮点，一张 6 亿格的图就是几十 GB。
	if e := checkDrawCanvas(w, h); e != nil {
		return e.Error(), nil
	}
	var warns []string
	warns = append(warns, bmp.Meta.Warnings...)
	if extOf(outAbs) == "jpg" || extOf(outAbs) == "jpeg" {
		warns = append(warns, "灰度掩码写成 JPEG 会在软边（抗锯齿的半透明边缘）上压出块噪，建议改成 .png")
	}

	sels, selWarns, e := parseSelSpecs(args.Arr("selections"))
	if e != nil {
		return e.Error(), nil
	}
	warns = append(warns, selWarns...)
	mod, e := parseModify(args.Obj("modify"), &warns)
	if e != nil {
		return e.Error(), nil
	}

	// 掩码的口径与绘制那条共用同一支 BuildSelection：像点出自 imgproc.Pixels（v/255 的唯一出处），
	// 覆盖率出自 fx，量化出自 fx.Surface.ToNRGBA。这里不重算任何一个数。
	sel, st, bwarns, e := imgproc.BuildSelection(imgproc.Pixels(bmp.Image), w, h, sels, mod)
	if e != nil {
		return e.Error(), nil
	}
	warns = append(warns, bwarns...)
	mask := imgproc.MaskBitmap(sel.Cov, w, h)
	if e := imageEncode(mask.Image, outAbs, args.Int("quality")); e != nil {
		return e.Error(), nil
	}
	return jsonResult(map[string]any{
		"input":           inRel,
		"output":          outRel,
		"width":           w,
		"height":          h,
		"empty":           st.Empty,
		"selected_pixels": st.SelectedPixels,
		"coverage_sum":    st.CoverageSum,
		"bounds":          st.Bounds,
		"full_pixels":     st.FullPixels,
		"size_after":      fileSize(outAbs),
		"warnings":        warningsField(warns),
	}), nil
}
