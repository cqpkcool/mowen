package impl

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"

	"github.com/mowen/mowen-go/src/internal/engine"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// ─────────────────────────────────────────────────────────── yolo_detect

// yoloDetectTool 用一枚 YOLO 模型在一张图上做目标检测。
//
// 与 desktop_perceive 的图标检测是同一套推理，区别在输入与出口：那一条吃的是整屏截图、
// 只认单类 icon、结果并进感知回执；这一条吃的是任意图片、类名与阈值来自模型与参数，
// 结果是一份可直接消费的框清单（可选同时落一张画好框的预览图）。
type yoloDetectTool struct{ *services.BaseTool }

// NewYoloDetectTool 目标检测工具。
func NewYoloDetectTool() *yoloDetectTool {
	return &yoloDetectTool{BaseTool: services.NewBaseTool("yolo_detect",
		"用 YOLO 模型检测图片里的目标：返回每个目标的外接框（原图像素）、中心点、类名与分数；"+
			"可选 output_path 落一张画好框的预览图。不传 model_path 时用现役的图标检测模型（单类 icon）；"+
			"自定义 .onnx 的类名从模型元数据读。坐标单位是原图像素，可直接用于裁图或点击。",
		// 只读语义不成立：给了 output_path 就会写文件，而 tool 的 ReadOnly 是静态声明，
		// 不能按参数变。宁可让它在 ask/plan 模式下不可用，也不让一个「只读」工具偷偷写盘。
		false, YoloToolGroup,
		services.Schema(services.Obj(
			"image_path", services.Str("要检测的图片路径（png/jpg/bmp/webp/tif 等位图）"),
			"model_path", services.Str("自定义 YOLO .onnx 模型路径（可选；不传用现役图标检测模型）"),
			"conf_threshold", services.Float("置信度阈值 0-1，默认 0.25"),
			"nms_iou", services.Float("同类框的 NMS IoU 阈值 0-1，默认 0.45"),
			"output_path", services.Str("可选：把画好框的预览图写到这个路径（后缀决定格式）"),
		), "image_path"))}
}

func (t *yoloDetectTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	imgRaw := firstNonEmptyStr(args.Str("image_path"), args.Str("path"), args.Str("input_path"), args.Str("image"))
	if strings.TrimSpace(imgRaw) == "" {
		return "请提供 image_path（要检测的图片路径）", nil
	}
	inAbs, inRel, err := mediaResolveInput(ctx, imgRaw)
	if err != nil {
		return "", err
	}
	src, de := imageDecode(inAbs)
	if de != nil {
		return fmt.Sprintf("图片无法解码（%s）：%s", inRel, de), nil
	}
	modelPath, err := yoloResolveModel(ctx, args.Str("model_path"))
	if err != nil {
		return "", err
	}
	session, err := engine.NewDetectSession(modelPath)
	if err != nil {
		return "", err
	}
	defer session.Close()

	conf := yoloFloatArgs(args, "conf_threshold", engine.DefaultDetectConfThreshold)
	iou := yoloFloatArgs(args, "nms_iou", engine.DefaultDetectNmsIoUThreshold)
	dets, err := session.Detect(src.Image, conf, iou)
	if err != nil {
		return "", err
	}
	names := session.ClassNames()
	w, h := src.Image.Bounds().Dx(), src.Image.Bounds().Dy()

	boxes := make([]yoloBox, 0, len(dets))
	items := make([]map[string]any, 0, len(dets))
	for _, d := range dets {
		label := d.Label
		if label == "" {
			label = yoloClassNameOf(names, d.ClassID)
		}
		boxes = append(boxes, yoloBox{ClassID: d.ClassID, Label: label,
			X: d.X, Y: d.Y, W: d.W, H: d.H, Confidence: d.Confidence})
		items = append(items, map[string]any{
			"label":      label,
			"class_id":   d.ClassID,
			"confidence": roundF(d.Confidence, 4),
			"x":          d.X, "y": d.Y, "w": d.W, "h": d.H,
			"center_x": d.CenterX(), "center_y": d.CenterY(),
		})
	}

	out := map[string]any{
		"image":          inRel,
		"width":          w,
		"height":         h,
		"engine":         session.Name(),
		"model":          filepath.Base(modelPath),
		"class_names":    namesOrEmpty(names),
		"conf_threshold": conf,
		"nms_iou":        iou,
		"count":          len(items),
		"detections":     items,
		"warnings":       warningsField(src.Meta.Warnings),
	}
	if raw := strings.TrimSpace(args.Str("output_path")); raw != "" {
		outAbs, outRel, e := mediaResolveOutput(ctx, raw, imageOutExts)
		if e != nil {
			return "", e
		}
		if e := imageEncode(yoloDrawOverlay(src.Image, boxes, names), outAbs, 90); e != nil {
			return e.Error(), nil
		}
		out["output"] = outRel
	}
	return jsonResult(out), nil
}

// ─────────────────────────────────────────────────────────── yolo_annotate

// yoloAnnotateTool 给一批图片生成 YOLO 训练标注（txt + 预览图）。
//
// 两条标注来源：模型自动检测，和调用方给的手工框（manual_boxes，绝对像素）。
// 一张图只要给了手工框就**整张**以手工框为准 —— 那是「标注」这个动作的含义：
// 人在模型的输出上改，改完的那份就是最终答案，而不是两份框叠在一起。
type yoloAnnotateTool struct{ *services.BaseTool }

// NewYoloAnnotateTool 自动/手工标注工具。
func NewYoloAnnotateTool() *yoloAnnotateTool {
	return &yoloAnnotateTool{BaseTool: services.NewBaseTool("yolo_annotate",
		"给图片打 YOLO 训练标注：对每张图跑模型检测（或用手工框覆盖），写出 labels/<名>.txt"+
			"（class_id 归一化 cx cy w h，每行一个目标，空文件表示无目标）、classes.txt 与画好框的预览图，"+
			"并可选把图片复制进 images/ 以便直接交给 yolo_dataset。手工框用原图像素坐标。",
		false, YoloToolGroup,
		services.Schema(services.Obj(
			"images", services.Arr("要标注的图片路径数组", services.Str("图片路径")),
			"images_dir", services.Str("也可给一个目录：标注目录下的全部位图（与 images 二选一）"),
			"output_dir", services.Str("标注输出目录（写 labels/、preview/、classes.txt，可选 images/）"),
			"model_path", services.Str("YOLO .onnx 模型路径（可选；不传用现役图标检测模型）"),
			"classes", services.Arr("类名数组（可选，索引即 class_id）：给了就以它为唯一类目表，"+
				"模型或手工框出现未登记的类名会直接报错", services.Str("类名")),
			"conf_threshold", services.Float("自动检测的置信度阈值，默认 0.25"),
			"nms_iou", services.Float("同类框的 NMS IoU 阈值，默认 0.45"),
			"copy_images", services.Bool("是否把源图复制进 <output_dir>/images（默认 true，便于直接组数据集）"),
			"manual_boxes", services.Arr("手工标注框（绝对像素）", services.Obj(
				"image", services.Str("对应哪张图（必须在 images/images_dir 的清单里）"),
				"label", services.Str("类名"),
				"class_id", services.Num("类目 id（可选；不传时按 label 查类目表）"),
				"x", services.Num("左上角 x"), "y", services.Num("左上角 y"),
				"w", services.Num("宽"), "h", services.Num("高"),
			)),
		), "output_dir"))}
}

func (t *yoloAnnotateTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	if ctx == nil {
		return "", fmt.Errorf("缺少执行上下文（未绑定工作目录）")
	}
	inputs := mediaCollectPaths(args, "images", "image_paths", "inputs", "paths")
	if len(inputs) == 0 {
		dirRaw := strings.TrimSpace(args.Str("images_dir"))
		if dirRaw == "" {
			return "请提供 images（图片路径数组）或 images_dir（图片目录）", nil
		}
		dirAbs, _, err := mediaResolveInput(ctx, dirRaw)
		if err != nil {
			return "", err
		}
		files, err := yoloListImages(dirAbs)
		if err != nil {
			return "", fmt.Errorf("读取图片目录失败: %w", err)
		}
		if len(files) == 0 {
			return fmt.Sprintf("目录 %s 下没有可标注的位图（支持 %s）", dirRaw, strings.Join(yoloImageExts, " / ")), nil
		}
		inputs = make([]string, len(files))
		for i, f := range files {
			inputs[i] = ctx.Rel(f)
		}
	}
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("output_dir"), nil)
	if err != nil {
		return "", err
	}
	labelsAbs := filepath.Join(outAbs, "labels")
	previewAbs := filepath.Join(outAbs, "preview")
	imagesOutAbs := filepath.Join(outAbs, "images")
	for _, d := range []string{labelsAbs, previewAbs} {
		if e := os.MkdirAll(d, 0o755); e != nil {
			return fmt.Sprintf("创建输出目录失败（%s）：%s", ctx.Rel(d), e), nil
		}
	}
	copyImages := args.BoolOr("copy_images", true)
	if copyImages {
		if e := os.MkdirAll(imagesOutAbs, 0o755); e != nil {
			return fmt.Sprintf("创建输出目录失败（%s）：%s", ctx.Rel(imagesOutAbs), e), nil
		}
	}

	// 先把每张图解析成绝对路径，后面的手工框以「同一份绝对路径」为准比对。
	absOf := make([]string, len(inputs))
	relOf := make([]string, len(inputs))
	for i, p := range inputs {
		a, r, e := mediaResolveInput(ctx, p)
		if e != nil {
			return "", fmt.Errorf("第 %d 张图片无法解析（%s）：%w", i+1, p, e)
		}
		absOf[i], relOf[i] = a, r
	}
	manual, err := parseManualBoxes(args, ctx, absOf)
	if err != nil {
		return "", err
	}

	classesArg := args.StrList("classes")
	classesFixed := len(classesArg) > 0
	book := newYoloClasses(classesArg)

	needModel := false
	for _, a := range absOf {
		if _, ok := manual[a]; !ok {
			needModel = true
			break
		}
	}
	var session engine.DetectSession
	if needModel {
		modelPath, e := yoloResolveModel(ctx, args.Str("model_path"))
		if e != nil {
			return "", e
		}
		session, e = engine.NewDetectSession(modelPath)
		if e != nil {
			return "", e
		}
		defer session.Close()
		if !classesFixed {
			book = newYoloClasses(session.ClassNames())
		}
	}
	conf := yoloFloatArgs(args, "conf_threshold", engine.DefaultDetectConfThreshold)
	iou := yoloFloatArgs(args, "nms_iou", engine.DefaultDetectNmsIoUThreshold)
	if err := resolveManualBoxes(manual, absOf, book, classesFixed); err != nil {
		return "", err
	}
	var warns []string
	if !classesFixed && !needModel {
		warns = append(warns, "没有给 classes、也没有跑模型：类目表按手工框出现的先后生成，补框时请显式传 classes 固定 id")
	}

	results := make([]map[string]any, 0, len(inputs))
	for i, abs := range absOf {
		src, de := imageDecode(abs)
		if de != nil {
			return "", fmt.Errorf("第 %d 张图片无法解码（%s）：%w", i+1, relOf[i], de)
		}
		w, h := src.Image.Bounds().Dx(), src.Image.Bounds().Dy()
		boxes, isManual, e := annotateBoxesFor(abs, src.Image, manual, book, classesFixed, session, conf, iou)
		if e != nil {
			return "", fmt.Errorf("%s：%w", relOf[i], e)
		}
		stem := strings.TrimSuffix(filepath.Base(abs), filepath.Ext(abs))
		labelAbs := filepath.Join(labelsAbs, stem+".txt")
		if e := writeYoloLabels(labelAbs, boxes, w, h); e != nil {
			return "", fmt.Errorf("%s 写标注失败: %w", relOf[i], e)
		}
		previewAbs := filepath.Join(previewAbs, stem+".jpg")
		if e := imageEncode(yoloDrawOverlay(src.Image, boxes, book.names), previewAbs, 85); e != nil {
			return e.Error(), nil
		}
		item := map[string]any{
			"image":   relOf[i],
			"labels":  ctx.Rel(labelAbs),
			"preview": ctx.Rel(previewAbs),
			"boxes":   len(boxes),
			"manual":  isManual,
		}
		if copyImages {
			dst := filepath.Join(imagesOutAbs, filepath.Base(abs))
			if e := yoloCopyFile(abs, dst); e != nil {
				return "", fmt.Errorf("%s 复制进数据集失败: %w", relOf[i], e)
			}
			item["copied_to"] = ctx.Rel(dst)
		}
		results = append(results, item)
	}

	if e := yoloWriteClasses(filepath.Join(outAbs, "classes.txt"), book.names); e != nil {
		return "", fmt.Errorf("写 classes.txt 失败: %w", e)
	}
	return jsonResult(map[string]any{
		"output_dir":  outRel,
		"labels_dir":  ctx.Rel(labelsAbs),
		"preview_dir": ctx.Rel(previewAbs),
		"images_dir":  imagesDirField(copyImages, ctx, imagesOutAbs),
		"classes":     namesOrEmpty(book.names),
		"count":       len(results),
		"results":     results,
		"warnings":    warningsField(warns),
	}), nil
}

// annotateBoxesFor 给一张图得出最终标注框：有手工框就用手工框，否则跑模型。
func annotateBoxesFor(abs string, img image.Image, manual map[string][]yoloBox,
	book *yoloClasses, classesFixed bool, session engine.DetectSession, conf, iou float32) ([]yoloBox, bool, error) {
	if boxes, ok := manual[abs]; ok {
		return boxes, true, nil
	}
	dets, err := session.Detect(img, conf, iou)
	if err != nil {
		return nil, false, err
	}
	out := make([]yoloBox, 0, len(dets))
	for _, d := range dets {
		label := d.Label
		if label == "" {
			label = yoloClassNameOf(session.ClassNames(), d.ClassID)
		}
		id, known := book.idOf(label)
		if !known {
			if classesFixed {
				return nil, false, fmt.Errorf("模型检出的类名 %q 不在 classes 里：请对齐类目表，或去掉 classes 让模型自己作准", label)
			}
			id = book.add(label)
		}
		out = append(out, yoloBox{ClassID: id, Label: label,
			X: d.X, Y: d.Y, W: d.W, H: d.H, Confidence: d.Confidence})
	}
	return out, false, nil
}

// writeYoloLabels 把一张图的标注写成 txt：每行一条，空清单写成空文件（训练器把它当负样本）。
func writeYoloLabels(path string, boxes []yoloBox, w, h int) error {
	var b strings.Builder
	for _, box := range boxes {
		cx, cy, nw, nh, ok := yoloNormalizeBox(box.X, box.Y, box.W, box.H, w, h)
		if !ok {
			return fmt.Errorf("框 %d 在 %dx%d 的画面上没有面积（x=%d y=%d w=%d h=%d）",
				box.ClassID, w, h, box.X, box.Y, box.W, box.H)
		}
		b.WriteString(yoloLabelLine(box.ClassID, cx, cy, nw, nh))
		b.WriteByte('\n')
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

// parseManualBoxes 把手工框参数解成「图片绝对路径 → 框列表」，并核对图片确实在待标注清单里。
//
// 核对这条是必需的：一张打错名字的手工框如果被安静忽略，用户看到的是「模型标注结果」，
// 而他以为自己刚交的标注已经生效。
func parseManualBoxes(args jsonx.Object, ctx *services.ToolContext, images []string) (map[string][]yoloBox, error) {
	arr := args.Arr("manual_boxes")
	out := map[string][]yoloBox{}
	if arr == nil {
		return out, nil
	}
	known := map[string]bool{}
	for _, a := range images {
		known[a] = true
	}
	for i, o := range arr.Objects() {
		if o == nil {
			continue
		}
		raw := firstNonEmptyStr(o.Str("image"), o.Str("image_path"), o.Str("path"))
		if strings.TrimSpace(raw) == "" {
			return nil, fmt.Errorf("manual_boxes 第 %d 条没有 image", i+1)
		}
		abs, _, e := mediaResolveInput(ctx, raw)
		if e != nil {
			return nil, fmt.Errorf("manual_boxes 第 %d 条的图片无法解析（%s）：%w", i+1, raw, e)
		}
		if !known[abs] {
			return nil, fmt.Errorf("manual_boxes 第 %d 条指向 %s，但它不在本次待标注的图片里", i+1, raw)
		}
		x, y := o.Int("x"), o.Int("y")
		w, h := o.Int("w"), o.Int("h")
		if w <= 0 || h <= 0 {
			return nil, fmt.Errorf("manual_boxes 第 %d 条的宽高必须大于 0（w=%d h=%d）", i+1, w, h)
		}
		label := strings.TrimSpace(o.Str("label"))
		box := yoloBox{X: x, Y: y, W: w, H: h, Label: label}
		if o.Has("class_id") {
			box.ClassID = o.Int("class_id")
			box.ClassIDSet = true
		}
		out[abs] = append(out[abs], box)
	}
	return out, nil
}

// resolveManualBoxes 在类目表建好后把手工框锚到具体 id。
//
// 手工框的两种写法（label / class_id）在这里统一：class_id 必须能在类目表里查到名字
// （否则写出的 txt 里会有一个谁都解释不了的类号）；只给 label 时按表查，
// 表里没有就补登记 —— 除非调用方给了 classes（那是「以我给的类目表为准」的意思，补登记就是越权）。
func resolveManualBoxes(manual map[string][]yoloBox, order []string, book *yoloClasses, fixed bool) error {
	for _, abs := range order {
		boxes := manual[abs]
		for i := range boxes {
			b := &boxes[i]
			if b.ClassIDSet {
				name := book.nameOf(b.ClassID)
				if name == "" {
					return fmt.Errorf("手工框 class_id=%d 没有对应类名：请同时给 label，或用 classes 先定义类目表", b.ClassID)
				}
				if b.Label != "" && b.Label != name {
					return fmt.Errorf("手工框 class_id=%d 对应 %q，但 label 写的是 %q", b.ClassID, name, b.Label)
				}
				b.Label = name
				continue
			}
			if b.Label == "" {
				return fmt.Errorf("手工框既没有 label 也没有 class_id")
			}
			id, ok := book.idOf(b.Label)
			if !ok {
				if fixed {
					return fmt.Errorf("手工框的类名 %q 不在 classes 里", b.Label)
				}
				id = book.add(b.Label)
			}
			b.ClassID = id
		}
	}
	return nil
}

// imagesDirField 结果里的 images_dir：没复制就是空（不谎报一个不存在的目录）。
func imagesDirField(copied bool, ctx *services.ToolContext, dir string) string {
	if !copied {
		return ""
	}
	return ctx.Rel(dir)
}

// firstNonEmptyStr 取第一个非空串（模型给路径时的键名容忍）。
func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// namesOrEmpty 类名数组一律回成数组（空也是空数组），省得调用方在 null 与列表之间分两种写法。
func namesOrEmpty(names []string) []string {
	if len(names) == 0 {
		return []string{}
	}
	return names
}

// yoloClassNameOf 按 id 取类名；模型没给类名时落成 class_<id>，不编一个像语义的名字。
func yoloClassNameOf(names []string, id int) string {
	if id >= 0 && id < len(names) {
		return names[id]
	}
	return fmt.Sprintf("class_%d", id)
}

// roundF 把 float32 收到 n 位小数（JSON 回执里不出现 0.25000000001 这种噪声）。
func roundF(v float32, n int) float64 {
	scale := 1.0
	for i := 0; i < n; i++ {
		scale *= 10
	}
	f := float64(v) * scale
	if f >= 0 {
		f += 0.5
	} else {
		f -= 0.5
	}
	return float64(int64(f)) / scale
}
