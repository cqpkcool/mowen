//go:build cgo

// Package onnx 提供本地 ONNX Runtime 推理实现：PP-OCRv4（OCR）与 bge-small-zh（语义嵌入）。
//
// 本文件仅在具备 C 编译器（gcc）的环境编译（//go:build cgo）。它依赖
// github.com/yalue/onnxruntime_go（ONNX Runtime 的 Go/CGO 绑定，运行时通过
// SetSharedLibraryPath 手动加载 onnxruntime.dll，无需编译期链接）。
//
// 与 nuphus 的 src/desktop/paddle_ocr.rs 保持同一套预处理/推理/后处理管线，
// 是其在 Go 侧的忠实移植。模型三件套（det/rec ONNX + 字符字典）由 download.go 下载，
// 目录由 resolveModelsDir 解析（与 nuphus 同优先级）。
package onnx

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mowen/mowen-go/src/internal/engine"
	ort "github.com/yalue/onnxruntime_go"
)

// PP-OCRv4 的模型文件名与张量名常量见 consts.go（与 download.go 共享）。
// 注意：ONNX 的 输入/输出张量名（detOutName / recOutName）取决于你的导出，
// 需用 netron 或 onnx 核对后修改 consts.go 中的对应常量。

// PaddleOcrOnnx 是 engine.OcrEngine 的本地实现类（PP-OCRv4，ONNX Runtime 推理）。
type PaddleOcrOnnx struct {
	detSession *ort.DynamicAdvancedSession
	recSession *ort.DynamicAdvancedSession
	charDict   []string
	// recClassCount 是识别模型输出的类别数（含空格 + blank）；
	// charList 是与训练完全一致的解码字符表（首位空格、末位 blank），供 CTC 解码使用。
	recClassCount int
	charList      []string
	modelsDir     string
}

// NewPaddleOcrOnnx 构建本地 OCR 引擎：加载检测/识别模型与字符字典。
// 模型缺失时返回明确错误（含缺失路径）。
func NewPaddleOcrOnnx() (*PaddleOcrOnnx, error) {
	if err := setupOrt(); err != nil {
		return nil, err
	}
	dir, err := resolveModelsDir()
	if err != nil {
		return nil, err
	}
	if err := validateOcrModels(dir); err != nil {
		return nil, err
	}

	det, err := ort.NewDynamicAdvancedSession(filepath.Join(dir, detModelFile), []string{detInName}, []string{detOutName}, nil)
	if err != nil {
		return nil, fmt.Errorf("加载检测模型失败: %w", err)
	}
	rec, err := ort.NewDynamicAdvancedSession(filepath.Join(dir, recModelFile), []string{recInName}, []string{recOutName}, nil)
	if err != nil {
		return nil, fmt.Errorf("加载识别模型失败: %w", err)
	}
	dict, err := loadDict(filepath.Join(dir, dictFile))
	if err != nil {
		return nil, err
	}
	// 探测识别模型真实输出类别数，并据此构造与训练一致的解码字符表。
	// PP-OCRv4 rec 输出类别数 = len(dict)+2（首位空格 + 末位 blank）或 len(dict)+1。
	recClasses, err := recOutputClasses(filepath.Join(dir, recModelFile))
	if err != nil {
		return nil, fmt.Errorf("读取识别模型输出维度失败: %w", err)
	}
	charList := buildCharList(dict, recClasses)
	return &PaddleOcrOnnx{
		detSession:    det,
		recSession:    rec,
		charDict:      dict,
		recClassCount: recClasses,
		charList:      charList,
		modelsDir:     dir,
	}, nil
}

// Name 实现 engine.OcrEngine。
func (p *PaddleOcrOnnx) Name() string { return "paddle-ocr-onnx" }

// Available 实现 engine.OcrEngine：模型三件套齐备即可用。
func (p *PaddleOcrOnnx) Available() bool {
	dir, err := resolveModelsDir()
	if err != nil {
		return false
	}
	return validateOcrModels(dir) == nil
}

// Recognize 实现 engine.OcrEngine：检测 → 逐框识别 → CTC 解码。
func (p *PaddleOcrOnnx) Recognize(img image.Image) ([]engine.TextBlock, error) {
	rgb := toRGBA(img)
	boxes, err := p.detect(rgb)
	if err != nil {
		return nil, err
	}
	if len(boxes) == 0 {
		return nil, nil
	}
	var out []engine.TextBlock
	for _, b := range boxes {
		crop := cropImage(rgb, b.x1, b.y1, b.x2, b.y2)
		text, conf, err := p.recognize(crop)
		if err != nil {
			return nil, err
		}
		if text == "" {
			continue
		}
		out = append(out, engine.TextBlock{
			Text:       text,
			X:          b.x1,
			Y:          b.y1,
			W:          b.x2 - b.x1,
			H:          b.y2 - b.y1,
			Confidence: conf,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Y != out[j].Y {
			return out[i].Y < out[j].Y
		}
		return out[i].X < out[j].X
	})
	return out, nil
}

// ───────────────────────── 检测 ─────────────────────────

func (p *PaddleOcrOnnx) detect(img *image.RGBA) ([]box, error) {
	data, _, scale, outW, outH := preprocessDet(img)
	inputT, err := ort.NewTensor[float32](ort.NewShape(1, 3, int64(outH), int64(outW)), data)
	if err != nil {
		return nil, fmt.Errorf("创建检测输入失败: %w", err)
	}
	outputT, err := ort.NewEmptyTensor[float32](ort.NewShape(1, 1, int64(outH), int64(outW)))
	if err != nil {
		return nil, fmt.Errorf("创建检测输出失败: %w", err)
	}
	if err := p.detSession.Run(
		[]ort.Value{inputT},
		[]ort.Value{outputT},
	); err != nil {
		return nil, fmt.Errorf("检测推理失败: %w", err)
	}
	raw := outputT.GetData()
	dims := outputT.GetShape()
	if len(dims) != 4 {
		return nil, fmt.Errorf("不支持的检测输出维度: %v", dims)
	}
	return postprocessDet(raw, dims, scale, outW, outH), nil
}

// preprocessDet 返回 NCHW f32 张量（已归一化）、维度、缩放比与 padding 后的尺寸。
func preprocessDet(img *image.RGBA) ([]float32, []int64, float32, int, int) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	maxSide := 960.0
	limit := maxSide
	if float64(max(w, h)) <= maxSide {
		limit = float64(max(w, h))
	}
	ratio := limit / float64(max(w, h))
	nw := int(math.Max(float64(w)*ratio, 32))
	nh := int(math.Max(float64(h)*ratio, 32))
	resized := resizeRGBA(img, nw, nh)

	padW := ((nw+31)/32)*32 - nw
	padH := ((nh+31)/32)*32 - nh
	outH := nh + padH
	outW := nw + padW

	mean := [3]float32{0.485, 0.456, 0.406}
	std := [3]float32{0.229, 0.224, 0.225}
	data := make([]float32, 1*3*outH*outW)
	for y := 0; y < nh; y++ {
		for x := 0; x < nw; x++ {
			c := resized.At(x, y).(color.RGBA)
			for ch := 0; ch < 3; ch++ {
				v := float32(c.R)
				if ch == 1 {
					v = float32(c.G)
				} else if ch == 2 {
					v = float32(c.B)
				}
				v = (v/255.0 - mean[ch]) / std[ch]
				data[ch*outH*outW+y*outW+x] = v
			}
		}
	}
	return data, []int64{1, 3, int64(outH), int64(outW)}, float32(ratio), outW, outH
}

// postprocessDet 从检测输出提取文本框。
// 支持两种导出格式：(N,6) 直接给 [cls,score,x1,y1,x2,y2]；或 (1,1,H,W) 概率图（阈值+连通域）。
func postprocessDet(data []float32, shape []int64, scale float32, outW, outH int) []box {
	ndim := len(shape)
	if ndim == 2 && shape[1] == 6 {
		n := int(shape[0])
		var boxes []box
		for i := 0; i < n; i++ {
			o := i * 6
			if data[o+1] < 0.5 {
				continue
			}
			x1, y1, x2, y2 := data[o+2], data[o+3], data[o+4], data[o+5]
			if x1 <= 1 && x2 <= 1 && y1 <= 1 && y2 <= 1 {
				x1, y1, x2, y2 = x1*float32(outW), y1*float32(outH), x2*float32(outW), y2*float32(outH)
			} else {
				x1, y1, x2, y2 = x1/scale, y1/scale, x2/scale, y2/scale
			}
			boxes = append(boxes, box{int(x1), int(y1), int(x2), int(y2)})
		}
		return boxes
	}
	if ndim == 4 && shape[1] == 1 {
		h := int(shape[2])
		w := int(shape[3])
		bitmap := make([]bool, h*w)
		for i := 0; i < h*w; i++ {
			if data[i] > 0.3 {
				bitmap[i] = true
			}
		}
		return boxesFromBitmap(bitmap, w, h, scale)
	}
	return nil
}

// boxesFromBitmap 从二值位图做连通域得到文本框（简化版）。
func boxesFromBitmap(bitmap []bool, w, h int, scale float32) []box {
	visited := make([]bool, len(bitmap))
	var boxes []box
	step := 4
	for y := 0; y < h; y += step {
		for x := 0; x < w; x += step {
			idx := y*w + x
			if !bitmap[idx] || visited[idx] {
				continue
			}
			minX, maxX, minY, maxY := x, x, y, y
			stack := []int{idx}
			visited[idx] = true
			area := 0
			for len(stack) > 0 {
				cur := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				cx, cy := cur%w, cur/w
				area++
				if cx < minX {
					minX = cx
				}
				if cx > maxX {
					maxX = cx
				}
				if cy < minY {
					minY = cy
				}
				if cy > maxY {
					maxY = cy
				}
				for _, d := range []int{-1, 1, -w, w} {
					ni := cur + d
					if ni < 0 || ni >= len(bitmap) {
						continue
					}
					if d == -1 && cx == 0 || d == 1 && cx == w-1 {
						continue
					}
					if bitmap[ni] && !visited[ni] {
						visited[ni] = true
						stack = append(stack, ni)
					}
				}
			}
			if area >= 100 {
				boxes = append(boxes, box{
					int(float32(minX) / scale), int(float32(minY) / scale),
					int(float32(maxX) / scale), int(float32(maxY) / scale),
				})
			}
		}
	}
	return boxes
}

// ───────────────────────── 识别 ─────────────────────────

func (p *PaddleOcrOnnx) recognize(img *image.RGBA) (string, float32, error) {
	data, outW, outH := preprocessRec(img)
	inputT, err := ort.NewTensor[float32](ort.NewShape(1, 3, int64(outH), int64(outW)), data)
	if err != nil {
		return "", 0, fmt.Errorf("创建识别输入失败: %w", err)
	}
	defer inputT.Destroy()

	// 识别模型输出序列长度是动态的（取决于输入宽度，PP-OCRv4 rec 对固定 320 宽输入
	// 输出 40 长度，但窄文本经右侧补零仍按 320 宽喂入，故一律动态）。因此不预分配输出，
	// 而是传 nil 让 onnxruntime 按本次前向的真实形状自动分配，避免形状不匹配报错。
	outputs := []ort.Value{nil}
	if err := p.recSession.Run([]ort.Value{inputT}, outputs); err != nil {
		return "", 0, fmt.Errorf("识别推理失败: %w", err)
	}
	out := outputs[0].(*ort.Tensor[float32])
	defer out.Destroy()
	raw := out.GetData()
	dims := out.GetShape()
	if len(dims) != 3 {
		return "", 0, fmt.Errorf("不支持的识别输出维度: %v", dims)
	}
	// 用模型实际输出维度解码（seqLen/nClass 以模型为准）。
	// 识别输出为 softmax（概率，0~1），取各时间步最大类概率的均值作为置信度。
	seqLen, nClassOut := int(dims[1]), int(dims[2])
	text, conf := p.ctcDecode(raw, seqLen, nClassOut, p.charList)
	return text, conf, nil
}

// preprocessRec 返回 NCHW f32 张量（高 48、宽 320，右侧补 0）。
func preprocessRec(img *image.RGBA) ([]float32, int, int) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	targetH, targetW := 48, 320
	ratio := float64(targetH) / float64(h)
	nw := int(float64(w) * ratio)
	if nw > targetW {
		nw = targetW
	}
	resized := resizeRGBA(img, nw, targetH)
	mean := [3]float32{0.5, 0.5, 0.5}
	std := [3]float32{0.5, 0.5, 0.5}
	data := make([]float32, 1*3*targetH*targetW)
	for y := 0; y < targetH; y++ {
		for x := 0; x < nw; x++ {
			c := resized.At(x, y).(color.RGBA)
			for ch := 0; ch < 3; ch++ {
				v := float32(c.R)
				if ch == 1 {
					v = float32(c.G)
				} else if ch == 2 {
					v = float32(c.B)
				}
				v = (v/255.0 - mean[ch]) / std[ch]
				data[ch*targetH*targetW+y*targetW+x] = v
			}
		}
	}
	return data, targetW, targetH
}

// ctcDecode 对识别输出做贪心 CTC 解码。
//
// 解码字符表 charList 与训练完全一致（RapidOCR/PP-OCRv4 约定）：
//   - blank（空白）位于 index 0（get_ignored_tokens 返回 [0]），推理时跳过；
//   - 若模型类别数 = len(dict)+2，则末位 index 为空格（use_space_char 插入），
//     index 1..len(dict) 为 dict 字符（bestIdx=1 → dict[0]）。
// 因此 bestIdx 直接索引 charList 即可得到对应字符：0→跳过，末位→空格。
func (p *PaddleOcrOnnx) ctcDecode(logits []float32, seqLen, nClass int, charList []string) (string, float32) {
	blank := 0
	// 空格位于末位（仅当类别数 = len(dict)+2 时 charList 末位为 " "）。
	space := nClass - 1
	isSpace := space < len(charList) && charList[space] == " "
	var sb strings.Builder
	prev := -1
	lastSpace := false
	var confSum float32
	confN := 0
	for t := 0; t < seqLen; t++ {
		offset := t * nClass
		best, bestIdx := float32(math.Inf(-1)), 0
		for c := 0; c < nClass; c++ {
			if logits[offset+c] > best {
				best, bestIdx = logits[offset+c], c
			}
		}
		confSum += best
		confN++
		if bestIdx == blank { // blank：跳过并断开重复折叠
			prev = -1
			lastSpace = false
			continue
		}
		if bestIdx == prev { // 折叠 CTC 重复标签
			continue
		}
		if isSpace && bestIdx == space {
			if sb.Len() > 0 && !lastSpace {
				sb.WriteString(" ")
				lastSpace = true
			}
			prev = bestIdx
			continue
		}
		if bestIdx >= 0 && bestIdx < len(charList) {
			ch := charList[bestIdx]
			if ch != "" {
				sb.WriteString(ch)
				lastSpace = false
			}
		}
		prev = bestIdx
	}
	var meanConf float32 = 1
	if confN > 0 {
		meanConf = confSum / float32(confN)
	}
	return sb.String(), meanConf
}

// recOutputClasses 返回识别模型输出的类别数（输出张量最后一维）。
func recOutputClasses(modelPath string) (int, error) {
	_, outs, err := ort.GetInputOutputInfo(modelPath)
	if err != nil {
		return 0, err
	}
	if len(outs) == 0 {
		return 0, fmt.Errorf("识别模型无输出张量")
	}
	d := outs[0].Dimensions
	if len(d) != 3 {
		return 0, fmt.Errorf("识别模型输出维度异常: %v", d)
	}
	return int(d[2]), nil
}

// buildCharList 按 RapidOCR/PP-OCRv4 实际导出约定构造解码字符表
// （与 RapidOCR rec/utils.py 的 CTCLabelDecode 一致）：
//   - 类别数 = len(dict)+2：index 0 为 blank（被 get_ignored_tokens 忽略），
//     index 1..len(dict) 为字典字符，末位 index = len(dict)+1 为空格；
//   - 类别数 = len(dict)+1：index 0 为 blank，其后为字典字符，无独立空格；
//   - 其它：尽量对齐，index 0 留空作为 blank。
// 这样 bestIdx 直接索引 charList 即可得到训练时对应的字符：
// 0→blank(跳过)，1..len(dict)→dict，末位→空格（可选）。
func buildCharList(dict []string, classCount int) []string {
	cl := make([]string, classCount)
	switch classCount {
	case len(dict) + 2:
		// cl[0] 留空作为 blank
		copy(cl[1:], dict)
		cl[classCount-1] = " " // 末位为空格
	case len(dict) + 1:
		// cl[0] 留空作为 blank
		copy(cl[1:], dict)
	default:
		// 兜底：尽量对齐，index 0 留空作为 blank
		copy(cl[1:], dict)
	}
	return cl
}

// ───────────────────────── 工具 ─────────────────────────

func loadDict(path string) ([]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取字典失败: %w", err)
	}
	lines := strings.Split(string(raw), "\n")
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		out = append(out, strings.TrimRight(l, "\r"))
	}
	if len(out) < 100 {
		return nil, fmt.Errorf("字典内容异常: 仅 %d 个字符 (预期 ~6623)", len(out))
	}
	return out, nil
}

// box 是检测出的文本框。
type box struct{ x1, y1, x2, y2 int }

func toRGBA(img image.Image) *image.RGBA {
	if r, ok := img.(*image.RGBA); ok {
		return r
	}
	b := img.Bounds()
	r := image.NewRGBA(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r.Set(x, y, img.At(x, y))
		}
	}
	return r
}

func cropImage(img *image.RGBA, x1, y1, x2, y2 int) *image.RGBA {
	b := img.Bounds()
	x1, y1 = clamp(x1, b.Min.X, b.Max.X), clamp(y1, b.Min.Y, b.Max.Y)
	x2, y2 = clamp(x2, b.Min.X, b.Max.X), clamp(y2, b.Min.Y, b.Max.Y)
	crop := image.NewRGBA(image.Rect(0, 0, x2-x1, y2-y1))
	for y := y1; y < y2; y++ {
		for x := x1; x < x2; x++ {
			crop.Set(x-x1, y-y1, img.At(x, y))
		}
	}
	return crop
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// resizeRGBA 近邻缩放（避免引入额外依赖；生产可换双线性插值）。
func resizeRGBA(img *image.RGBA, nw, nh int) *image.RGBA {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	out := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		sy := y * h / nh
		for x := 0; x < nw; x++ {
			sx := x * w / nw
			out.Set(x, y, img.At(b.Min.X+sx, b.Min.Y+sy))
		}
	}
	return out
}
