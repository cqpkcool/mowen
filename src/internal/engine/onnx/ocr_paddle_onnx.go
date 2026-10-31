//go:build cgo

// Package onnx 提供本地 ONNX Runtime 推理实现：PP-OCRv4（OCR）与 bge-small-zh（语义嵌入）。
//
// 本文件仅在具备 C 编译器（gcc）的环境编译（//go:build cgo）。它依赖
// github.com/yalue/onnxruntime_go（ONNX Runtime 的 Go/CGO 绑定，运行时通过
// SetSharedLibraryPath 手动加载 onnxruntime.dll，无需编译期链接）。
//
// 与 nuphus 的 crates/desktop-api/src/vision/paddle_ocr.rs 保持同一套预处理/推理/后处理管线，
// 是其在 Go 侧的忠实移植。模型三件套（det/rec ONNX + 字符字典）本仓不下载、由人工放进
// 模型目录；目录由 resolveModelsDir 解析（与 nuphus 同优先级）。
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

// PP-OCRv4 的模型文件名与张量名常量见 consts.go（那是这两枚名字的唯一出处，
// 交付包围栏也从那里解析它们，所以换模型只改 consts.go）。
// 注意：ONNX 的 输入/输出张量名（detOutName / recOutName）取决于你的导出，
// 需用 netron 或 onnx 核对后修改 consts.go 中的对应常量。

// PaddleOcrOnnx 是 engine.OcrEngine 的本地实现类（PP-OCR 系，ONNX Runtime 推理）。
//
// 一本模型对应一个实例：所有「这一本与那一本不一样」的读数都在 bundle 里（文件名、
// 张量名、det 阈值与外扩、宽高上限），本文件的推理链对它们只读不猜。加一档就是
// paddle_bundle.go 多一行 + 工厂多一个 case，链子本身不动。
type PaddleOcrOnnx struct {
	detSession *ort.DynamicAdvancedSession
	recSession *ort.DynamicAdvancedSession
	charDict   []string
	// recClassCount 是识别模型输出的类别数（含空格 + blank）；
	// charList 是与训练完全一致的解码字符表（首位空格、末位 blank），供 CTC 解码使用。
	recClassCount int
	charList      []string
	modelsDir     string
	// bundle 这一本模型的差异点清单（见 paddle_bundle.go），构造期定死、之后只读。
	bundle paddleBundle
}

// NewPaddleOcrOnnx 构建出厂那一本（PP-OCRv4）的引擎：加载检测/识别模型与字符字典。
// 模型缺失时返回明确错误（含缺失路径）。
//
// 它是 local 档那条兜底链的第一位（见 engine.NewOcrEngine 与 register.go），
// 所以签名与名字（"paddle-ocr-onnx"）都是历史合同，别顺手改名——
// nuphus 那三条工具的 engine 字段读数与 vision_engine_test.go 的判据都认它。
func NewPaddleOcrOnnx() (*PaddleOcrOnnx, error) {
	return newPaddleOcrOnnx(paddleV4Bundle)
}

// newPaddleOcrOnnx 按给定的一本模型建两枚会话、读字典、探类别数。
//
// 失败一律返回原话（缺文件 / 建会话失败 / 读维度失败），调用方把它登记成档位的
// 「不可用原因」，最终由 misconfiguredOcr 回灌给模型与面板 —— 这条链上没有任何一处
// 允许把「这一本起不来」解释成「那就换一本」。
func newPaddleOcrOnnx(b paddleBundle) (*PaddleOcrOnnx, error) {
	if err := setupOrt(); err != nil {
		return nil, err
	}
	root, err := resolveModelsDir()
	if err != nil {
		return nil, err
	}
	dir := b.dir(root)
	if err := b.validate(dir); err != nil {
		return nil, err
	}

	det, err := ort.NewDynamicAdvancedSession(filepath.Join(dir, b.detFile), []string{detInName}, []string{b.detOut}, nil)
	if err != nil {
		return nil, fmt.Errorf("加载检测模型失败: %w", err)
	}
	rec, err := ort.NewDynamicAdvancedSession(filepath.Join(dir, b.recFile), []string{recInName}, []string{b.recOut}, nil)
	if err != nil {
		return nil, fmt.Errorf("加载识别模型失败: %w", err)
	}
	dict, err := loadDict(filepath.Join(dir, b.dictFile))
	if err != nil {
		return nil, err
	}
	// 探测识别模型真实输出类别数，并据此构造与训练一致的解码字符表。
	// PP-OCRv4 rec 输出类别数 = len(dict)+2（首位空格 + 末位 blank）或 len(dict)+1。
	recClasses, err := recOutputClasses(filepath.Join(dir, b.recFile))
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
		bundle:        b,
	}, nil
}

// Name 实现 engine.OcrEngine：报的是**这一本**模型的名字，不是实现类的名字。
// 结果里的 engine 字段是「这台机器实际跑了哪一本」唯一的可见证据，两档必须不同名。
func (p *PaddleOcrOnnx) Name() string { return p.bundle.engineName }

// Available 实现 engine.OcrEngine：这一本的三件套齐备即可用。
func (p *PaddleOcrOnnx) Available() bool {
	root, err := resolveModelsDir()
	if err != nil {
		return false
	}
	return p.bundle.validate(p.bundle.dir(root)) == nil
}

// Recognize 实现 engine.OcrEngine：检测 → 逐框识别 → CTC 解码。
func (p *PaddleOcrOnnx) Recognize(img image.Image) ([]engine.TextBlock, error) {
	rgb := toRGBA(img)
	boxes, err := p.detect(rgb, p.bundle.detMaxSide)
	if err != nil {
		return nil, err
	}
	if len(boxes) == 0 {
		return nil, nil
	}
	var out []engine.TextBlock
	for _, b := range boxes {
		crop := cropImage(rgb, b.x1, b.y1, b.x2, b.y2)
		text, conf, err := p.recognize(crop, p.bundle.recMaxW)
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

func (p *PaddleOcrOnnx) detect(img *image.RGBA, maxSide int) ([]box, error) {
	data, _, scale, outW, outH := preprocessDet(img, maxSide)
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
	return postprocessDet(raw, dims, scale, outW, outH, p.bundle.detThresh, p.bundle.detUnclip), nil
}

// preprocessDet 返回 NCHW f32 张量（已归一化）、维度、缩放比与 padding 后的尺寸。
// maxSide 是最长边上限：它决定「多小的字还检得出来」，所以由调用方给（Recognize 传 detMaxSide），
// 判据才能在同一个进程里拿两档值对量同一张图的检出行数。
func preprocessDet(img *image.RGBA, maxSide int) ([]float32, []int64, float32, int, int) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	limit := float64(maxSide)
	if float64(max(w, h)) <= limit {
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
//
// thresh 与 unclip 由调用方从 bundle 里给：这两枚是模型侧的读数（v4 本机量出 0.3/2.0，
// v6 的 inference.yml 写 0.2/1.4），写死在其中一档都会让另一档静默改变检出的框。
func postprocessDet(data []float32, shape []int64, scale float32, outW, outH int, thresh float32, unclip float64) []box {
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
			if data[i] > thresh {
				bitmap[i] = true
			}
		}
		return expandDetBoxes(boxesFromBitmap(bitmap, w, h, scale), unclip)
	}
	return nil
}

// expandDetBoxes 按 DB 后处理的 unclip 那一步把每枚框向外铺开 dist。
//
// 为什么必须有：概率图上是**字形核心**亮着（笔画那几行），字的上伸部/下伸部与行间留白在图上就是背景。
// 本包过去的做法是「连通域轴对齐外接框」直接交给识别，等于把一行 24px 的字裁成 12px 薄片，
// 再被 preprocessRec 等比拉伸到 recImgH —— 拉伸后笔画粗、字距畸变，识别吐出的是「居斤T台」这种
// 一本正经的胡说（实测置信度还有 0.92，所以整条链一个错都不报）。
// 本机 1920 宽夹具实测：检出来的框高 6~12px，而真值字形盒高 16~31px。
//
// dist 用 PaddleOCR 的同一个式子：面积 × ratio / 周长。长行（w>>h）时它趋近 ratio*h/2，
// 也就是「框高放大到 1+ratio 倍」，行越长不会无限胖；短方块（比如一枚图标旁的单个字）则近似各边
// 等量外扩，这正是希望的行为。
func expandDetBoxes(boxes []box, ratio float64) []box {
	out := make([]box, 0, len(boxes))
	for _, b := range boxes {
		d := int(math.Round(dbUnclipDistance(b, ratio)))
		out = append(out, box{b.x1 - d, b.y1 - d, b.x2 + d, b.y2 + d})
	}
	return out
}

// dbUnclipDistance 返回一枚框的外扩像素数（面积 × ratio / 周长），退化框（宽或高为 0）给 0。
func dbUnclipDistance(b box, ratio float64) float64 {
	w, h := float64(b.x2-b.x1), float64(b.y2-b.y1)
	peri := 2 * (w + h)
	if peri <= 0 {
		return 0
	}
	return w * h * ratio / peri
}

// detUnclipRatio 是 unclip 外扩系数，与 PaddleOCR 的 det_db_unclip_ratio 同一个量纲。
// 2.0 是在真夹具上量的：核心高 6~12px 的四行外扩后为 18~34px，对应真值 16~31px；
// 判据是「按外扩框裁出来的端到端字准」，改小它会直接掉（见 ocr_pipeline_ab_test.go 那条 e2e）。
// 现在它是 paddleV4Bundle 那一行的取值（v6 用它自己 yml 里的 1.4，见 paddle_bundle.go）。
const detUnclipRatio = 2.0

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

func (p *PaddleOcrOnnx) recognize(img *image.RGBA, maxW int) (string, float32, error) {
	data, outW, outH := preprocessRec(img, maxW)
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

// preprocessRec 返回 NCHW f32 张量（高 recImgH、宽不超过 maxW，右侧补 0）。
//
// maxW 是唯一的宽度闸：裁图按高等比放大到 recImgH 后，宽超过它就**整体横向压扁**到 maxW
// （模型输入那两维是动态的 [-1,3,-1,-1]，所以这是本包自己挑的上限，不是模型的约束）。
// 桌面 UI 一行中英混排的长宽比实测到 21，压在 320 上就是 3 倍横向形变。
func preprocessRec(img *image.RGBA, maxW int) ([]float32, int, int) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	targetH, targetW := recImgH, maxW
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
//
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
//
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

// loadDict 按行读字符字典，并**丢掉末尾的空行**。
//
// 为什么这条是承重墙而不是卫生：识别模型的类别数是固定的（本机实测 6625），
// buildCharList 拿 len(dict) 与它做差来决定空格落在哪一格。同一本字典在两台机器上可以
// 只差一个结尾换行（本机仓库根那份 6623 行、用户数据目录那份带尾换行 = 6624 项），
// 于是差出来的那一格会把「末位空格」挤成空串 —— 症状是英文单词全黏在一起，且不报任何错。
// 本机那两份实测：仓库根 6623 行且无内部空行、用户数据目录同一本多一个结尾换行（6624 项）。
// 因此只收敛**尾部**空行，内部一行都不动（动了就是改字符表下标，比尾换行严重得多）。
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
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	if len(out) < 100 {
		// 文案里不写「预期 ~6623」：那是 v4 那本字典的枚数，v6 那本是 18708。
		// 一本被截断的字典照样会走到这一句，把另一本的数量写在报错上只会把人往错的方向引。
		return nil, fmt.Errorf("字典内容异常: 只解出 %d 个字符（PP-OCR 系的字典以千计，这个数说明文件被截断或编码不对）", len(out))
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
