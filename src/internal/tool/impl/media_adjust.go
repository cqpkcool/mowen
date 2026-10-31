// 调色的工具出口：把 imgproc 的调色门面接成一条画布节点能使的工具。
//
// 为什么单独一条而不是塞进 image_draw：draw 的产物是「画了什么」，调色读的是「这张图本来长什么样」，
// 两者的必填项正好相反（draw 可以不给 input_path 新建画布，调色没有一张图就无事可做）。
// 合成一条就要在回执里同时讨好两种用途，还要为「只画不调」「只调不画」各写一套校验。
//
// 三条口径：
//   - 货币只在这里换一次：0..255 的色阶/曲线/阈值、±100 的百分数、±180 的色相，
//     换算住在 media_adjust_spec.go，门面里全是归一化值；
//   - 出厂值由 imgproc 的那三个 Default 给（色阶、六族色相范围、黑白权重），工具层不写死数字——
//     这三处的零值都不是出厂值，填错不会报错，只会把整张图刷黑或把六族全动；
//   - 选区是可选的约束：给了就是「一张带遮罩的调整图层」，掩码按进入时的那张图取样一次。
package impl

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/imgproc"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// ─────────────────────────────────────────────────────────── image_adjust

type imageAdjustTool struct{ *services.BaseTool }

// NewImageAdjustTool 按 Photoshop 的调色一族给一张图调色。
func NewImageAdjustTool() *imageAdjustTool {
	return &imageAdjustTool{BaseTool: services.NewBaseTool("image_adjust",
		"调色：对 input_path 按顺序跑一串 Photoshop 调色，产出一张扁平位图（"+writableListText()+"）。"+
			"ops[].kind 取 "+adjustKindListText()+"，按数组顺序落地（后一条在前一条的结果上继续改）；"+
			"刻度：色阶/曲线/阈值收 0..255，亮度对比度（现代 −150..150 与 −50..100）、饱和度、色彩平衡、黑白权重收百分数 ±100，色相收角度 ±180，曝光收档（EV），gamma 就是面板上那格数。"+
			"每条只读自己那一种 kind 的键，给了却没被读到的旋钮会在 warnings 里逐条点名——不静默收下。"+
			"bits 选的是调色期间量化落在哪一档（8/16/32，默认 8；16 位是 32768 档），产物恒是 8 位。"+
			"selections/modify 可给：给了就是「一张带遮罩的调整图层」，只在覆盖率大于 0 的地方改，掩码按进入时的那张图取样一次，之后调多少条都不重选（与 image_draw 同）；不给就是整幅改。"+
			"alpha 全程不动（透明像点连公式都不进，与源同）。"+
			"回执的 ops_applied/selected_pixels/selection_bounds 说明到底调了几条、影响了多少格。"+
			"未移植的：CMYK 与 Lab 色调空间、照片滤镜、通道混合器、可选颜色、三维 LUT 查色、轮廓曲线。",
		false, "ps",
		services.Schema(services.Obj(
			"input_path", services.Str("要调色的那张图（工作目录内，必填；PSD/PSB 取文件里存好的合成图）"),
			"output_path", services.Str("输出图片路径（"+writableListText()+"）"),
			"quality", services.Num("JPEG 质量 1-100，默认 82；PNG 走最佳压缩"),
			"bits", services.Num("调色量化落档的位深 8/16/32，默认 8；给了别的值会落一条告警并按 8 办。产物恒是 8 位"),
			"grayscale", services.Bool("按灰度文档走色调曲线（点增益 1.732）。留空由程序按解码出来的类型判：灰度 PNG 判得出，灰度 JPEG 判不出（回执的 gray 说生效的是哪条）"),
			"selections", services.Arr("选区数组，按顺序合并；为空＝整幅都调", drawSelItemSchema()),
			"modify", services.Obj(
				"expand", services.Float("扩展选区的半径（文档像素，>=0）"),
				"contract", services.Float("收缩选区的半径（文档像素）"),
				"border", services.Float("只留边界环的宽度（文档像素）"),
				"feather", services.Float("羽化半径（未移植，给了非零值会落一条告警并跳过）"),
				"smooth", services.Float("平滑半径（未移植，同上）"),
			),
			"ops", services.Arr("调色指令数组，按顺序落地", adjustOpItemSchema()),
		), "input_path", "output_path", "ops"))}
}

// adjustOpItemSchema 一条调色指令的 schema：kind 决定其余字段里哪些被读，
// 读不到的会被回执点名（所以每个字段的归属都写在文案里）。
func adjustOpItemSchema() jsonx.Object {
	return services.Obj(
		"kind", services.Str("invert / threshold / posterize / brightness_contrast / levels / curves / hue_saturation / vibrance / color_balance / black_white / exposure / gradient_map"),
		"level", services.Num("阈值分界（threshold 必填，0..255）：按 Rec.601 亮度比这一刀"),
		"levels_count", services.Num("色调分离的档数（posterize 必填，2..255）：每通道折成这么多档"),
		"brightness", services.Float("亮度（brightness_contrast；现代 −150..150，legacy 为真时 −255..255）"),
		"contrast", services.Float("对比度（现代 −50..100，legacy 为真时 −100..99）"),
		"legacy", services.Bool("旧版亮度/对比度：绕 128 的那条直线，不是现代那两条曲线"),
		"master_levels", adjustLevelsSchema(),
		"channel_levels", services.Arr("R、G、B 三条色阶记录（各一个对象，先各自过完再过 master_levels；少给的那条按出厂值）", adjustLevelsSchema()),
		"master_curve", services.Arr("主记录曲线的锚点（curves；每项 {input,output} 或 [in,out]，两轴都 0..255；不足两点＝恒等）", services.Obj(
			"input", services.Float("输入亮度 0..255"),
			"output", services.Float("输出亮度 0..255"),
		)),
		"channel_curves", services.Arr("R、G、B 三条通道曲线（各一枚锚点数组，最多三条）", services.Arr("锚点", services.Obj(
			"input", services.Float("输入 0..255"),
			"output", services.Float("输出 0..255"),
		))),
		"pencil", services.Bool("铅笔绘制的曲线：按折线而不是样条求值"),
		"hue_saturation", services.Obj(
			"hue", services.Float("主色相偏移（度，−180..180）"),
			"saturation", services.Float("主饱和度（百分数 −100..100）"),
			"lightness", services.Float("主亮度（百分数）：在色相与饱和度旋转之前施加（与源同序）"),
			"colorize", services.Bool("着色：色相与饱和度变成「设定」而不是「偏移」，这一支连六族范围都不读"),
			"ranges", services.Arr("六族颜色的编辑量，顺序红/黄/绿/青/蓝/品红（最多 6 条；没给的族按出厂范围与零编辑）", services.Obj(
				"hue", services.Float("这一族的色相偏移（度）"),
				"saturation", services.Float("这一族的饱和度（百分数）"),
				"lightness", services.Float("这一族的亮度（百分数）：推向这一族自己的极值，不是推向白或黑"),
				"bounds", services.Arr("四枚范围滑块的角度（淡入开始/全开开始/全开结束/淡出结束，可以跨过 0/360）；留空＝出厂的 60i±15/±45", services.Float("一个角度")),
			)),
		),
		"vibrance", services.Float("自然饱和度（vibrance 必填项之一，百分数 −100..100）：只提饱和度低的那部分，肤色被压住"),
		"saturation", services.Float("自然饱和度面板里的第二枚滑块「饱和度」（百分数），在 vibrance 之后施加"),
		"balance_tones", services.Obj(
			"shadows", services.Arr("阴影组三枚 [青−红, 品−绿, 黄−蓝]，各 −100..100", services.Float("百分数")),
			"midtones", services.Arr("中间调组三枚", services.Float("百分数")),
			"highlights", services.Arr("高光组三枚", services.Float("百分数")),
		),
		"preserve_luminosity", services.Bool("色彩平衡的「保持亮度」，默认真"),
		"bw_weights", services.Arr("黑白的六枚权重（红/黄/绿/青/蓝/品红，各 −100..100；留空＝出厂 40/60/40/60/20/80）", services.Float("百分数")),
		"bw_tint", services.Arr("黑白的色调色 [r,g,b]（0..255）：按 Color 混合模式上到灰底；留空＝纯灰", services.Num("0..255")),
		"exposure", services.Float("曝光补偿，单位是档 EV（exposure 用；乘法是 2^它，在线性光里做）"),
		"offset", services.Float("曝光的偏移，线性光上的加法（约 −0.5..0.5）"),
		"gamma", services.Float("曝光的伽马（>0，默认 1.0；下限由 fx 再夹 0.01）"),
		"gradient_stops", services.Arr("渐变映射的色标（gradient_map 必填，至少 1 枚；乱序会按位置排好）", services.Obj(
			"at", services.Float("位置 0..1（按 Rec.601 亮度查）"),
			"color", services.Arr("这一档的颜色 [r,g,b]，"+colorDesc, services.Num("0..255")),
		)),
		"reverse", services.Bool("反转映射：用 1−亮度去查渐变"),
		"dither", services.Bool("抖动：加 4×4 Bayer 有序噪声打断 8 位带状分层"),
	)
}

// adjustLevelsSchema 一条色阶记录：五个数都按 Photoshop 的 0..255 收（gamma 除外，它就是面板上那格）。
func adjustLevelsSchema() jsonx.Object {
	return services.Obj(
		"in_black", services.Float("输入黑场 0..255：低于它夹成 0"),
		"in_white", services.Float("输入白场 0..255：高于它夹成 1"),
		"gamma", services.Float("中间调伽马 0.01..10（>1 提亮暗部，带 Photoshop 那个软下趾）"),
		"out_black", services.Float("输出黑场 0..255"),
		"out_white", services.Float("输出白场 0..255"),
	)
}

func (t *imageAdjustTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("output_path"), imageOutExts)
	if err != nil {
		return "", err
	}
	raw := args.Str("input_path")
	if strings.TrimSpace(raw) == "" {
		return "image_adjust 要有 input_path：调色不新建画布（凭参数出图用 image_draw）", nil
	}
	inAbs, inRel, e := mediaResolveInput(ctx, raw)
	if e != nil {
		return "", e
	}
	bmp, de := imageDecode(inAbs)
	if de != nil {
		return de.Error(), nil
	}
	w, h := bmp.Image.Bounds().Dx(), bmp.Image.Bounds().Dy()
	if e := checkDrawCanvas(w, h); e != nil {
		return e.Error(), nil
	}
	warns := append([]string{}, bmp.Meta.Warnings...)
	// 位深这条降级必须说出来：fx 的数值底座最终交回的是 8 位，与 bits 选哪一档无关。
	if bmp.Meta.BitDepth > 8 {
		warns = append(warns, fmt.Sprintf("输入是 %d 位/通道，画完统一降到 8 位（bits 只决定调色期间量化落在哪一档，不改变产物位深）", bmp.Meta.BitDepth))
	}

	ops, opWarns, e := parseAdjustOps(args.Arr("ops"))
	if e != nil {
		return e.Error(), nil
	}
	warns = append(warns, opWarns...)
	if len(ops) == 0 {
		return "ops 不能为空：这一条工具就是「按参数调色」，至少要给一条（kind 取 " + adjustKindListText() + "）", nil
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

	req := imgproc.AdjustRequest{Src: bmp.Image, Ops: ops, Selections: sels, Modify: mod, Bits: parseAdjustBits(args)}
	if args.Has("grayscale") {
		g := args.Bool("grayscale")
		req.Gray = &g
	}
	out, rec, adjWarns, e := imgproc.Adjust(req)
	if e != nil {
		// 门面在这里回的都是「参数本身不对」：认不出的 kind、渐变映射没色标、选区取样的位置越界。
		// 改参数就能过，所以带原文案回给模型，而不是吞成一句「调色失败」。
		return e.Error(), nil
	}
	warns = append(warns, adjWarns...)
	if e := imageEncode(out.Image, outAbs, args.Int("quality")); e != nil {
		return e.Error(), nil
	}

	res := map[string]any{
		"output": outRel,
		"input":  inRel,
		"width":  rec.Width,
		"height": rec.Height,
		// 只有 applied 一个数：调色不存在「参数对但没画上」那条分支（种类认不出就整次报错），
		// 再配一个 ops_total 就是一个永远与它相等的字段。
		"ops_applied":      rec.Applied,
		"bits":             rec.Bits,
		"gray":             rec.Gray,
		"selected_pixels":  rec.SelectedPixels,
		"selection_bounds": rec.Bounds,
		"size_after":       fileSize(outAbs),
		"warnings":         warningsField(warns),
	}
	return jsonResult(res), nil
}
