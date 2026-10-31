package impl

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// ─────────────────────────────────────────────────────────── yolo_dataset

// yoloDatasetTool 把「图像 + 标注」整理成 Ultralytics 能直接吃的训练目录。
//
// 这个工具只做三件训练器不肯替你做、又不会报错的事：
//  1. 配对检查：图与 txt 必须同名同 stem，缺一半的样本**不进入数据集**（并逐条报出来）；
//  2. 类目检查：标注里出现类目表外的 class_id 会让训练在读标签时崩，而崩之前已经跑了半轮；
//  3. 划 train/val：按文件名哈希，加图不会让已划好的图换边（理由见 yoloSplitByHash）。
type yoloDatasetTool struct{ *services.BaseTool }

// NewYoloDatasetTool 数据集整理工具。
func NewYoloDatasetTool() *yoloDatasetTool {
	return &yoloDatasetTool{BaseTool: services.NewBaseTool("yolo_dataset",
		"把图片与 YOLO 标注（labels/<名>.txt）整理成训练数据集：核对配对与类目、按文件名哈希划 train/val、"+
			"复制到 <output_dir>/images/{train,val} 与 labels/{train,val}，并写出 data.yaml。"+
			"典型用法是接在 yolo_annotate 之后（它的 images/ 与 labels/ 就是本工具的输入）。"+
			"输出目录必须为空：混进上一次的数据集里会让训练悄悄吃掉旧样本。",
		false, YoloToolGroup,
		services.Schema(services.Obj(
			"images_dir", services.Str("图片目录（与 labels_dir 里的同名 txt 配对）"),
			"labels_dir", services.Str("标注目录（可选；缺省依次试 <images_dir>/../labels 与 <images_dir>/labels）"),
			"output_dir", services.Str("数据集输出目录（必须为空或不存在）"),
			"classes", services.Arr("类名数组（可选；缺省读 labels_dir/classes.txt，再缺省按标注里的最大 id 生成 class_<id>）", services.Str("类名")),
			"val_ratio", services.Float("验证集比例 0-1，默认 0.2"),
		), "images_dir", "output_dir"))}
}

func (t *yoloDatasetTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	if ctx == nil {
		return "", fmt.Errorf("缺少执行上下文（未绑定工作目录）")
	}
	imgDirAbs, imgDirRel, err := mediaResolveInput(ctx, args.Str("images_dir"))
	if err != nil {
		return "", err
	}
	labelDirAbs, err := yoloFindLabelsDir(ctx, args.Str("labels_dir"), imgDirAbs)
	if err != nil {
		return "", err
	}
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("output_dir"), nil)
	if err != nil {
		return "", err
	}
	if ents, e := os.ReadDir(outAbs); e == nil && len(ents) > 0 {
		return fmt.Sprintf("输出目录 %s 非空（已有 %d 项）：请换一个空目录，本工具不覆盖也不混入已有内容", outRel, len(ents)), nil
	}

	images, err := yoloListImages(imgDirAbs)
	if err != nil {
		return "", fmt.Errorf("读取图片目录失败: %w", err)
	}
	if len(images) == 0 {
		return fmt.Sprintf("目录 %s 下没有位图（支持 %s）", imgDirRel, strings.Join(yoloImageExts, " / ")), nil
	}

	var skips, warns []string
	pairs := make([]yoloPair, 0, len(images))
	maxID := -1
	for _, img := range images {
		stem := strings.TrimSuffix(filepath.Base(img), filepath.Ext(img))
		label := filepath.Join(labelDirAbs, stem+".txt")
		if _, e := os.Stat(label); e != nil {
			skips = append(skips, fmt.Sprintf("%s：缺同名标注 %s.txt", filepath.Base(img), stem))
			continue
		}
		n, top, e := yoloCountLabels(label)
		if e != nil {
			return "", fmt.Errorf("%s：%w", ctx.Rel(label), e)
		}
		if top > maxID {
			maxID = top
		}
		pairs = append(pairs, yoloPair{image: img, label: label, boxes: n})
	}
	if len(pairs) == 0 {
		return jsonResult(map[string]any{
			"output_dir": outRel,
			"count":      0,
			"skipped":    skips,
			"warnings":   []string{"没有任何一对图像与标注能配对，未生成数据集"},
		}), nil
	}

	classes := args.StrList("classes")
	if len(classes) == 0 {
		classes = yoloReadClassesFile(filepath.Join(labelDirAbs, "classes.txt"))
	}
	if len(classes) == 0 {
		for i := 0; i <= maxID; i++ {
			classes = append(classes, fmt.Sprintf("class_%d", i))
		}
		warns = append(warns, fmt.Sprintf("没有类目表（classes 参数与 %s 都没有）：按标注里的最大 id 生成 %d 个占位类名，"+
			"训练前请确认真实类名", ctx.Rel(filepath.Join(labelDirAbs, "classes.txt")), len(classes)))
	}
	if maxID >= len(classes) {
		return fmt.Sprintf("标注里出现 class_id=%d，但类目表只有 %d 项（%v）：这份数据集训练时读标签会崩，先对齐类目表",
			maxID, len(classes), classes), nil
	}

	stems := make([]string, len(pairs))
	for i, p := range pairs {
		stems[i] = strings.TrimSuffix(filepath.Base(p.image), filepath.Ext(p.image))
	}
	// stem 是哈希源：排序只影响复制顺序，划分结论由哈希决定（加图不改变已划好的图）。
	sort.Strings(stems)
	byStem := make(map[string]yoloPair, len(pairs))
	for _, p := range pairs {
		byStem[strings.TrimSuffix(filepath.Base(p.image), filepath.Ext(p.image))] = p
	}
	valRatio := float64(yoloFloatArgs(args, "val_ratio", 0.2))
	trainNames, valNames := yoloSplitByHash(stems, valRatio)
	if len(valNames) == 0 {
		warns = append(warns, "验证集为空（图像太少或 val_ratio=0）：训练能跑，但拿不到 mAP，建议至少给 5 张图并保留 0.2")
	}

	counts := map[string]int{}
	for _, split := range []struct {
		key   string
		names []string
	}{{"train", trainNames}, {"val", valNames}} {
		for _, n := range split.names {
			p := byStem[n]
			dstImg := filepath.Join(outAbs, "images", split.key, filepath.Base(p.image))
			dstLbl := filepath.Join(outAbs, "labels", split.key, filepath.Base(p.label))
			if e := yoloCopyFile(p.image, dstImg); e != nil {
				return "", fmt.Errorf("复制图片失败（%s）：%w", ctx.Rel(p.image), e)
			}
			if e := yoloCopyFile(p.label, dstLbl); e != nil {
				return "", fmt.Errorf("复制标注失败（%s）：%w", ctx.Rel(p.label), e)
			}
			counts[split.key]++
		}
	}

	dataYAML := filepath.Join(outAbs, "data.yaml")
	if e := yoloWriteDataYAML(dataYAML, outAbs, classes); e != nil {
		return "", fmt.Errorf("写 data.yaml 失败: %w", e)
	}
	return jsonResult(map[string]any{
		"output_dir": outRel,
		"data_yaml":  ctx.Rel(dataYAML),
		"classes":    namesOrEmpty(classes),
		"train":      counts["train"],
		"val":        counts["val"],
		"skipped":    skips,
		"warnings":   warningsField(warns),
	}), nil
}

// yoloPair 一对「图像 + 标注」。
type yoloPair struct {
	// image 图片绝对路径。
	image string
	// label 标注绝对路径。
	label string
	// boxes 该标注里的框数（空文件是合法的 0，表示负样本）。
	boxes int
}

// yoloFindLabelsDir 定位标注目录：显式给的优先，否则依次试兄弟 labels/ 与自身 labels/。
//
// 两个缺省候选都对得上真实布局：yolo_annotate 写出的是 <out>/images + <out>/labels（同一父目录），
// 而手工整理的数据集常见 <dir>/images 与 <dir>/labels 并列。两处都没有时必须报错——
// 「没有标注」与「标注在别处」在训练上完全是两回事。
func yoloFindLabelsDir(ctx *services.ToolContext, raw, imgDirAbs string) (string, error) {
	if strings.TrimSpace(raw) != "" {
		abs, _, err := mediaResolveInput(ctx, raw)
		return abs, err
	}
	parent := filepath.Dir(imgDirAbs)
	for _, cand := range []string{
		filepath.Join(parent, "labels"),
		filepath.Join(imgDirAbs, "labels"),
	} {
		if info, err := os.Stat(cand); err == nil && info.IsDir() {
			return cand, nil
		}
	}
	return "", fmt.Errorf("没找到标注目录：请显式给 labels_dir（试过 %s 与 %s）",
		filepath.Join(parent, "labels"), filepath.Join(imgDirAbs, "labels"))
}

// yoloCountLabels 读一遍标注文件：返回框数与该文件里最大的 class_id（无行时 -1）。
//
// 逐行的形状在这里就校验（5 个字段、id 非负整数、归一化数值在 [0,1]），
// 因为训练器读到脏行只会丢一行或整张图，日志里一句提示都没有。
func yoloCountLabels(path string) (boxes int, maxID int, err error) {
	raw, e := os.ReadFile(path)
	if e != nil {
		return 0, -1, e
	}
	maxID = -1
	for i, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 5 {
			return 0, -1, fmt.Errorf("第 %d 行有 %d 个字段（应为 class_id cx cy w h 五个）", i+1, len(fields))
		}
		id, e := strconv.Atoi(fields[0])
		if e != nil || id < 0 {
			return 0, -1, fmt.Errorf("第 %d 行的 class_id %q 不是非负整数", i+1, fields[0])
		}
		for _, f := range fields[1:] {
			v, e := strconv.ParseFloat(f, 64)
			if e != nil || v < -0.000001 || v > 1.000001 {
				return 0, -1, fmt.Errorf("第 %d 行的 %q 不是 [0,1] 的归一化数值（原图像素坐标要除以宽高）", i+1, f)
			}
		}
		if id > maxID {
			maxID = id
		}
		boxes++
	}
	return boxes, maxID, nil
}

// yoloReadClassesFile 读 classes.txt（一行一个类名）；文件不在或为空时返回 nil。
func yoloReadClassesFile(path string) []string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		out = append(out, line)
	}
	return out
}

// yoloWriteDataYAML 写 Ultralytics 的 data.yaml。
//
// 三个字段都不能省：path 是数据集根（绝对路径，训练器按它解析 train/val），
// train/val 是相对 path 的图片目录，names 是 id → 类名。
// 类名一律用单引号包住并转义内部单引号：中文、冒号、井号在 YAML 里各有含义，
// 不引的类名会让 yaml.safe_load 解析出与预期不同的类型（甚至整份失败）。
func yoloWriteDataYAML(path, root string, classes []string) error {
	var b strings.Builder
	b.WriteString("# 由 yolo_dataset 生成：images/{train,val} 与 labels/{train,val} 必须保持同名配对\n")
	b.WriteString("path: " + yoloYAMLQuote(filepath.ToSlash(root)) + "\n")
	b.WriteString("train: images/train\n")
	b.WriteString("val: images/val\n")
	b.WriteString("names:\n")
	for i, n := range classes {
		b.WriteString(fmt.Sprintf("  %d: %s\n", i, yoloYAMLQuote(n)))
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

// yoloYAMLQuote 把一段文本写成 YAML 单引号标量（内部 ' 转义成 ”）。
func yoloYAMLQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}
