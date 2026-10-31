package impl

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mowen/mowen-go/src/internal/engine"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

// YoloToolGroup 目标检测与训练这一族的独立分类名（前端按 group 折叠列族）。
//
// 与 WordToolGroup 同一种做法：组名是前后端之间唯一的那个字符串，改了这边就必须同批改
// 三张前端标签表（agentloop.js / app.js 各一张），否则面板会把裸键 yolo 当分类名印出来。
const YoloToolGroup = "yolo"

// yoloImageExts 训练数据集接受的图片后缀（Ultralytics 读取的常见位图格式）。
//
// 与 imageOutExts 刻意分开：那是「本机能写出来哪些格式」，这是「训练器能读进去哪些」，
// 两张表的判据不同。psd/tiff 这类即便解码得开，也未必是训练集该有的形状，
// 让它们混进 images/ 只会在训练启动那一刻才报错。
var yoloImageExts = []string{"jpg", "jpeg", "png", "bmp", "webp", "tif", "tiff"}

// yoloResolveModel 解析检测模型路径：空串取现役那枚（icon_detect.onnx），非空按沙箱解析。
//
// 现役那枚住在用户数据目录（沙箱之外），所以不能走 tc.Resolve；
// 而调用方给的路径是一部可编辑的文件，必须走沙箱——否则「传一个模型路径」就成了读任意文件的口子。
func yoloResolveModel(tc *services.ToolContext, raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return engine.DefaultDetectModelPath()
	}
	abs, _, err := mediaResolveInput(tc, raw)
	return abs, err
}

// yoloLabelLine 一条 YOLO 标注：class_id + 归一化 cx/cy/w/h，六位小数。
//
// 六位是 Ultralytics 写盘的口径（0.123457）；位数太少会让小目标的框整体漂移，
// 而宽高按像素取整后本来就只剩几个量化台阶，再少一位就量不出差别。
func yoloLabelLine(classID int, cx, cy, w, h float32) string {
	return fmt.Sprintf("%d %.6f %.6f %.6f %.6f", classID, cx, cy, w, h)
}

// yoloNormalizeBox 把原图像素框换算成归一化 cx/cy/w/h，并把越界部分夹回 [0,1]。
//
// 夹的理由：模型框在解码时已被夹进画面，但手工标注的框是用户/模型给的原始数字，
// 一个超出画面的框写进 txt 会让训练器在加载时把它当脏数据丢掉（那一张图整条标注消失），
// 且不会有任何提示。夹完宽高为 0 时返回 ok=false，由调用方报「这个框没有面积」。
func yoloNormalizeBox(x, y, w, h, iw, ih int) (cx, cy, nw, nh float32, ok bool) {
	if iw <= 0 || ih <= 0 || w <= 0 || h <= 0 {
		return 0, 0, 0, 0, false
	}
	x1 := clampIntF(float64(x), 0, float64(iw))
	y1 := clampIntF(float64(y), 0, float64(ih))
	x2 := clampIntF(float64(x+w), 0, float64(iw))
	y2 := clampIntF(float64(y+h), 0, float64(ih))
	if x2-x1 < 1 || y2-y1 < 1 {
		return 0, 0, 0, 0, false
	}
	cx = float32((x1 + x2) / 2 / float64(iw))
	cy = float32((y1 + y2) / 2 / float64(ih))
	nw = float32((x2 - x1) / float64(iw))
	nh = float32((y2 - y1) / float64(ih))
	return cx, cy, nw, nh, true
}

// clampIntF 把 v 收进 [lo, hi]。
func clampIntF(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// yoloClasses 标注用的类目表：id → 名字，名字 → id。
//
// 两个方向都要：模型给的是 id（解码结果），手工框给的是名字，两边写进同一个 txt 必须落在同一套 id 上。
type yoloClasses struct {
	names []string
	index map[string]int
}

// newYoloClasses 用一份既有类名表建类目表（模型元数据 / classes.txt 读出来的那一份）。
func newYoloClasses(names []string) *yoloClasses {
	c := &yoloClasses{index: map[string]int{}}
	for _, n := range names {
		c.add(n)
	}
	return c
}

// add 追加一个类名并返回它的 id；同名（大小写敏感）沿用已有 id。
func (c *yoloClasses) add(name string) int {
	if id, ok := c.index[name]; ok {
		return id
	}
	id := len(c.names)
	c.names = append(c.names, name)
	c.index[name] = id
	return id
}

// idOf 查名字对应的 id；未登记时 ok=false（调用方决定是报错还是补登记）。
func (c *yoloClasses) idOf(name string) (int, bool) {
	id, ok := c.index[name]
	return id, ok
}

// nameOf 查 id 对应的名字；越界返回空串（不编名字）。
func (c *yoloClasses) nameOf(id int) string {
	if id < 0 || id >= len(c.names) {
		return ""
	}
	return c.names[id]
}

// yoloWriteClasses 写出 classes.txt（一行一个类名，行号即 id）。
//
// 用 WriteFile 而不是让调用方拼：换行必须是 \n（训练器按行切，Windows 的 \r\n 会在类名尾部
// 留一个不可见回车，类名从此对不上）。文件末尾保留一个换行，cat 与编辑器都不会多一行空行。
func yoloWriteClasses(path string, names []string) error {
	var b strings.Builder
	for _, n := range names {
		b.WriteString(n)
		b.WriteByte('\n')
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

// yoloImageFile 判断一个文件名是否属于训练集可接受的位图。
func yoloImageFile(name string) bool {
	return containsStr(yoloImageExts, strings.ToLower(strings.TrimPrefix(filepath.Ext(name), ".")))
}

// yoloListImages 列出目录下的位图（按文件名排序，保证同一份数据集每轮顺序一致）。
//
// 不递归：数据集的目录结构是调用方摆的，递归会让「labels 目录误传成 images」变成
// 一个安静的空结果之外的另一种安静（读到子目录里的图但配不上标注）。
func yoloListImages(dir string) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		if e.IsDir() || !yoloImageFile(e.Name()) {
			continue
		}
		out = append(out, filepath.Join(dir, e.Name()))
	}
	sort.Strings(out)
	return out, nil
}

// yoloBox 一条待写盘的标注（像素框 + 类目）。
type yoloBox struct {
	// ClassID 类目 id（已按类目表解析）。
	ClassID int
	// ClassIDSet 调用方是否显式给了 class_id（手工框专用：区分「给了 0」与「没给」）。
	ClassIDSet bool
	// Label 类名（写结果与预览用；空时按类目表补）。
	Label string
	// X/Y/W/H 原图像素坐标。
	X, Y, W, H int
	// Confidence 自动检测的分数；手工框为 0（不冒充「模型这么信」）。
	Confidence float32
}

// yoloBoxColors 预览图的框线配色，按 ClassID 轮转。
//
// 固定调色板而不是随机色：同一张图重复标注两次要能逐像素对上（e2e 与人工比对都靠这个），
// 随机色会让「代码没变但图像变了」变成噪声。
var yoloBoxColors = []color.RGBA{
	{R: 230, G: 25, B: 75, A: 255},
	{R: 60, G: 180, B: 75, A: 255},
	{R: 0, G: 130, B: 200, A: 255},
	{R: 245, G: 130, B: 48, A: 255},
	{R: 145, G: 30, B: 150, A: 255},
	{R: 70, G: 240, B: 240, A: 255},
	{R: 240, G: 50, B: 230, A: 255},
	{R: 210, G: 245, B: 60, A: 255},
	{R: 0, G: 128, B: 128, A: 255},
	{R: 170, G: 110, B: 40, A: 255},
}

// yoloBoxColor 按类目取框线颜色。
func yoloBoxColor(classID int) color.RGBA {
	if classID < 0 {
		classID = 0
	}
	return yoloBoxColors[classID%len(yoloBoxColors)]
}

// yoloDrawOverlay 把框画到图片副本上，返回预览图。
//
// 为什么预览是标注的一部分：txt 里只有一串小数，用户没有任何办法一眼看出「框对没对上」；
// 而标注错了在训练里不会报错，只会让模型学会错的框。预览图是这个工具唯一能被肉眼验的出口。
//
// 文字用 basicfont（点阵 ASCII）：中文类名会显示成方块 —— 类名本身在返回的 JSON 里，
// 预览只负责「框在哪」。为了一行字引一套中文点阵字体不值当。
func yoloDrawOverlay(src image.Image, boxes []yoloBox, names []string) *image.RGBA {
	b := src.Bounds()
	rgba := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(rgba, rgba.Bounds(), src, b.Min, draw.Src)
	for _, box := range boxes {
		c := yoloBoxColor(box.ClassID)
		rect := image.Rect(box.X, box.Y, box.X+box.W, box.Y+box.H).Intersect(rgba.Bounds())
		if rect.Empty() {
			continue
		}
		yoloStrokeRect(rgba, rect, c, 2)
		label := box.Label
		if label == "" {
			label = names[0]
			if box.ClassID >= 0 && box.ClassID < len(names) {
				label = names[box.ClassID]
			}
		}
		if box.Confidence > 0 {
			label = fmt.Sprintf("%s %.2f", label, box.Confidence)
		}
		yoloDrawTag(rgba, rect.Min.X, rect.Min.Y, label, c)
	}
	return rgba
}

// yoloStrokeRect 在 r 的边框上画 thickness 像素宽的方框（内描边，不越出 r）。
func yoloStrokeRect(dst *image.RGBA, r image.Rectangle, c color.RGBA, thickness int) {
	for t := 0; t < thickness; t++ {
		x0, y0, x1, y1 := r.Min.X+t, r.Min.Y+t, r.Max.X-1-t, r.Max.Y-1-t
		if x0 > x1 || y0 > y1 {
			return
		}
		for x := x0; x <= x1; x++ {
			dst.SetRGBA(x, y0, c)
			dst.SetRGBA(x, y1, c)
		}
		for y := y0; y <= y1; y++ {
			dst.SetRGBA(x0, y, c)
			dst.SetRGBA(x1, y, c)
		}
	}
}

// yoloDrawTag 在框的左上角画一条标签底色条与文字；顶部放不下时改画在框内。
func yoloDrawTag(dst *image.RGBA, x, y int, text string, c color.RGBA) {
	if text == "" {
		return
	}
	const padX, lineH = 2, 14
	w := font.MeasureString(basicfont.Face7x13, text).Ceil() + padX*2
	h := lineH
	top := y - h
	if top < 0 {
		top = y
	}
	r := image.Rect(x, top, x+w, top+h).Intersect(dst.Bounds())
	if r.Empty() {
		return
	}
	draw.Draw(dst, r, image.NewUniform(c), image.Point{}, draw.Src)
	d := font.Drawer{
		Dst:  dst,
		Src:  image.NewUniform(color.White),
		Face: basicfont.Face7x13,
		Dot:  fixed.P(r.Min.X+padX, r.Min.Y+11),
	}
	d.DrawString(text)
}

// yoloFnv1a 32 位 FNV-1a：把文件名映射成一个稳定整数（train/val 划分的哈希源）。
func yoloFnv1a(s string) uint32 {
	const (
		offset = 2166136261
		prime  = 16777619
	)
	h := uint32(offset)
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= prime
	}
	return h
}

// yoloSplitByHash 按文件名哈希把图片划成 train / val 两组，返回 (train, val)。
//
// 为什么不用「洗牌后切前 N%」：那样每加一张图，整个划分就重新洗一遍，
// 同一张图这轮在 train、下一轮在 val —— 训练集与验证集之间会互相泄题（指标虚高），
// 而这件事在任何日志里都看不出来。哈希按名字给结论，加图不影响已划好的图。
//
// 边界两条：valRatio<=0 全给 train；哈希永远不给 val 时至少给一张 val，
// 反过来 train 为空时把 val 里第一张挪回来 —— 训练器拿到空的 train 会直接报错退出。
func yoloSplitByHash(names []string, valRatio float64) (train, val []string) {
	if valRatio < 0 {
		valRatio = 0
	}
	if valRatio > 1 {
		valRatio = 1
	}
	cut := uint32(valRatio * 1000)
	for _, n := range names {
		if cut > 0 && yoloFnv1a(n)%1000 < cut {
			val = append(val, n)
		} else {
			train = append(train, n)
		}
	}
	if len(val) == 0 && len(train) > 1 && cut > 0 {
		val = append(val, train[len(train)-1])
		train = train[:len(train)-1]
	}
	if len(train) == 0 && len(val) > 1 {
		train = append(train, val[0])
		val = val[1:]
	}
	return train, val
}

// yoloCopyFile 复制文件（图片进数据集要复制，不能移动：源目录可能还要用）。
func yoloCopyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o644)
}

// yoloFloatArgs 读一个浮点参数，缺省时用 def。
func yoloFloatArgs(args jsonx.Object, key string, def float32) float32 {
	if !args.Has(key) {
		return def
	}
	return float32(args.Float(key))
}
