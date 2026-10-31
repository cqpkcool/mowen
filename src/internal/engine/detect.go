package engine

import (
	"fmt"
	"image"
	"math"
	"regexp"
	"sort"
	"strconv"
)

// 这一族是「通用目标检测」的后半段：把 YOLO 导出的那张张量翻成方框，再做按类的非极大值抑制。
//
// 与 yolo.go（图标那一路）同层且同理由：这半段只吃 []float32 和几个形状数字，不碰 ORT、
// 不碰 dll、不碰模型文件，所以每一条判据都能在 CGO_ENABLED=0 的构建里跑。推理那半段
// （onnx/yolo_detect_session.go）换一台机器可能整个不可用；几何若跟着它住进 cgo 文件，
// 「框偏了几个像素」这种失效就再也没有构建能验证。
//
// 与图标那一路分开而不是复用的理由有三条：
//  1. 图标那一路写死单类（第 5 通道就是置信度），通用导出的第 5 通道起是逐类概率，
//     通道含义不同，硬塞进同一个解码器必然有一边读错；
//  2. 图标那一路的阈值是常量（YoloConfThreshold），通用检测要按调用传；
//  3. 图标那一路的 NMS 不分类（只有一类），通用检测必须按类抑制——否则相邻的两只狗
//     会被当成同一个目标，最后只剩一只。

// 通用检测的出厂旋钮。取图标那一路的同名值，而不是另抄一对数字：
// 两路对「多低算假框」「多重算同一个」的默认口径必须一致，否则同一张截图走
// desktop_perceive 与 yolo_detect 会给出两套框，而使用者没有任何线索解释差异。
const (
	// DefaultDetectConfThreshold 报不报这个框的默认线（0.25）。
	DefaultDetectConfThreshold = YoloConfThreshold
	// DefaultDetectNmsIoUThreshold 两个同类框算不算同一个的默认线（0.45）。
	DefaultDetectNmsIoUThreshold = YoloNmsIoUThreshold
)

// Detection 一枚检测框。坐标单位是**输入图像像素**（与 IconBox / TextBlock 同一坐标系）。
//
// Label 不是解码器给的：解码器只认 ClassID，类名来自模型元数据（names）或调用方给的清单；
// 找不到名字时由上层落成 class_<id>，绝不在这里编一个看起来像语义的名字。
type Detection struct {
	// ClassID 类别下标，与训练时 names 里的键一致。
	ClassID int
	// Label 类别名（可能为空，空时由调用方补齐）。
	Label string
	// X/Y/W/H 外接框左上角与宽高，已换算回原图像素并夹在画面内。
	X, Y, W, H int
	// Confidence 该类的最终分数（有 objectness 的导出是 obj×cls）。
	Confidence float32
}

// CenterX 给出可直接点击的中心横坐标（宽整除取中，与 IconBox 同一算法）。
func (d Detection) CenterX() int { return d.X + d.W/2 }

// CenterY 给出可直接点击的中心纵坐标（高整除取中，与 IconBox 同一算法）。
func (d Detection) CenterY() int { return d.Y + d.H/2 }

// DetectSession 是「一枚 YOLO 模型 + 一次会话」的抽象，供工具层在不 import onnx 的前提下使用。
//
// Close 必须由调用方在本次工具调用结束时调用：一本 80MB 的权重常驻整进程没有任何收益，
// 而 yolo_detect / yolo_annotate 的生命周期正好是「一次调用」，用完即收。
type DetectSession interface {
	// Name 引擎标识，随工具输出给模型看（与 OcrEngine.Name 同一口径）。
	Name() string
	// ClassNames 模型导出元数据里的类名（按 ClassID 排列）；读不到时返回 nil。
	ClassNames() []string
	// InputSize 模型输入张量的静态宽高（像素质感，不是原图尺寸）。
	InputSize() (width, height int)
	// Detect 跑一次推理并返回按类抑制后的方框，坐标已换算回原图像素。
	Detect(img image.Image, confThreshold, nmsIoU float32) ([]Detection, error)
	// Close 释放会话；重复调用必须安全。
	Close() error
}

// DetectDecodeSpec 解码一次检测输出需要的全部形状与阈值。
//
// 把九个数字收进一个结构体而不是排成一串参数：这九个数里任意两个换了位置都能编译通过，
// 而「宽高互换」在方阵输入下逐位相同（本机那枚 icon_detect 正是 640×640），
// 一串裸参数会把这种错藏到换模型的那一天。命名让调用点自己也读得出每个数的身份。
type DetectDecodeSpec struct {
	// Channels 输出通道数，合法值只有 4+类数（无 objectness）或 5+类数（第 5 通道是 objectness）。
	Channels int
	// Count 候选框数（YOLO11 在 640 档通常是 8400）。
	Count int
	// ClassCount 类数；0 表示「元数据没给」，此时按 Channels-4 反推（即假定无 objectness）。
	ClassCount int
	// InputW/InputH 模型输入张量的宽高（预处理把画面拉伸到这个尺寸）。
	InputW, InputH int
	// FrameW/FrameH 原图宽高（解码要把框还原回这套坐标）。
	FrameW, FrameH int
	// ConfThreshold 报不报这个框的线；<=0 时用 DefaultDetectConfThreshold。
	ConfThreshold float32
}

// DecodeDetections 把一次 (1, channels, count) 的**通道主序**输出翻成多类方框。
//
// 通道主序：第 i 个候选的第 c 通道是 data[c*count+i]（与 DecodeYoloOutput 同一种读法，
// 理由写在那条函数上）。各行依次是 cx / cy / w / h，之后两种布局：
//   - 无 objectness（4+类数，Ultralytics v8/v11 detect 导出）：第 4 起是逐类概率，取最大者；
//   - 有 objectness（5+类数，YOLOv5 一族）：第 4 是 obj，第 5 起是逐类概率，分数 = obj×cls。
//
// 分数低于阈值的候选整条丢掉；坐标按**逐轴**缩放（x 用 frameW/inputW、y 用 frameH/inputH），
// 因为预处理是把画面直接拉伸到输入尺寸（不做等比 + 补边），反变换必须成对。
func DecodeDetections(data []float32, spec DetectDecodeSpec) ([]Detection, error) {
	if spec.Count <= 0 || spec.FrameW <= 0 || spec.FrameH <= 0 {
		return nil, fmt.Errorf("检测输出形状不合法：候选数 %d、画面 %dx%d", spec.Count, spec.FrameW, spec.FrameH)
	}
	if spec.InputW <= 0 || spec.InputH <= 0 {
		spec.InputW, spec.InputH = YoloInputSize, YoloInputSize
	}
	conf := spec.ConfThreshold
	if conf <= 0 {
		conf = DefaultDetectConfThreshold
	}

	// 布局判定：类数已知时两种通道数各有唯一解释；类数未知时按无 objectness 反推。
	classCount, hasObjectness := spec.ClassCount, false
	switch {
	case classCount > 0 && spec.Channels == classCount+5:
		hasObjectness = true
	case classCount > 0 && spec.Channels == classCount+4:
		hasObjectness = false
	case classCount > 0:
		return nil, fmt.Errorf("输出通道 %d 与类数 %d 不匹配（应为 %d 或 %d）：模型元数据与张量形状有一边不对",
			spec.Channels, classCount, classCount+4, classCount+5)
	case spec.Channels > 4:
		classCount = spec.Channels - 4
	default:
		return nil, fmt.Errorf("输出通道 %d 不足以容纳 cx/cy/w/h + 至少一类", spec.Channels)
	}
	if len(data) < spec.Channels*spec.Count {
		return nil, fmt.Errorf("检测输出只有 %d 个浮点，按 %d 通道 × %d 候选至少要 %d",
			len(data), spec.Channels, spec.Count, spec.Channels*spec.Count)
	}

	scaleX := float32(spec.FrameW) / float32(spec.InputW)
	scaleY := float32(spec.FrameH) / float32(spec.InputH)
	classBase := 4
	if hasObjectness {
		classBase = 5
	}

	out := make([]Detection, 0, 16)
	for i := 0; i < spec.Count; i++ {
		best := argmaxChannel(data, classBase*spec.Count+i, spec.Count, classCount)
		score := data[(classBase+best)*spec.Count+i]
		if hasObjectness {
			score *= data[4*spec.Count+i]
		}
		if score < conf || score <= 0 {
			continue
		}
		cx := data[i] * scaleX
		cy := data[spec.Count+i] * scaleY
		w := data[2*spec.Count+i] * scaleX
		h := data[3*spec.Count+i] * scaleY
		if w <= 0 || h <= 0 {
			continue
		}

		x := int(math.Max(0, float64(cx-w/2)))
		y := int(math.Max(0, float64(cy-h/2)))
		// 宽高各自夹到「不超出画面」与「至少 1 像素」：负坐标已由 max(0,…) 收掉，
		// 而 0 宽的框会让 IoU 的并集变成 0，按类抑制时那一步除法会给出 0/0。
		rw := int(math.Max(1, math.Min(float64(w), float64(spec.FrameW-x))))
		rh := int(math.Max(1, math.Min(float64(h), float64(spec.FrameH-y))))
		out = append(out, Detection{
			ClassID:    best,
			X:          x,
			Y:          y,
			W:          rw,
			H:          rh,
			Confidence: score,
		})
	}
	return out, nil
}

// argmaxChannel 在第 i 个候选的连续 classCount 个通道里找最大者。
//
// 通道主序的步长是 count：第 c 通道的第 i 个数在 base+c*count。同分取下标小的，
// 保证同一份输出两次解码给出同一个 ClassID（模型按 id 回指）。
func argmaxChannel(data []float32, base, stride, n int) int {
	best, bestV := 0, data[base]
	for c := 1; c < n; c++ {
		if v := data[base+c*stride]; v > bestV {
			best, bestV = c, v
		}
	}
	return best
}

// NMSDetections 做**按类**的非极大值抑制：只在同一 ClassID 内部互相压制。
//
// 三条与 NMSBoxes 同口径的形状（排序读者、稳定排序、严格大于），另加一条按类：
// 两只并排的狗各留一个框，而同一只狗的两套框只留最强的那个。把所有类混在一起压制
// 会让种类不同的相邻目标互相吃掉——检测结果里看不见任何报错，只是少了一只。
func NMSDetections(boxes []Detection, iouThreshold float32) []Detection {
	if len(boxes) == 0 {
		return nil
	}
	idx := make([]int, len(boxes))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool {
		return boxes[idx[a]].Confidence > boxes[idx[b]].Confidence
	})

	keep := make([]bool, len(boxes))
	for i := range keep {
		keep[i] = true
	}
	for p := 0; p < len(idx); p++ {
		a := idx[p]
		if !keep[a] {
			continue
		}
		for _, b := range idx[p+1:] {
			if !keep[b] || boxes[b].ClassID != boxes[a].ClassID {
				continue
			}
			if rectIoU(detectionRect(boxes[a]), detectionRect(boxes[b])) > iouThreshold {
				keep[b] = false
			}
		}
	}
	out := make([]Detection, 0, len(boxes))
	for _, i := range idx {
		if keep[i] {
			out = append(out, boxes[i])
		}
	}
	return out
}

// detectionRect 把 Detection 摊成 merge.go 那套内部矩形，复用同一份 IoU 与负宽高收口。
func detectionRect(d Detection) rect {
	return rect{x: d.X, y: d.Y, w: clampWH(d.W), h: clampWH(d.H)}
}

// yoloClassNameRe 从 names 元数据里抠出被单引号包住的类名。
//
// Ultralytics 写入的形如 "{0: 'icon'}" 或 "{0: 'cat', 1: 'dog'}"：键是裸整数、
// 值是类名，所以「引号对数 = 类数」在这里成立。放在核心层（不带 cgo）是为了让
// 元数据解析本身也有构建能验证——它决定框上写哪个名字，写错了不报任何错。
var yoloClassNameRe = regexp.MustCompile(`'([^']*)'`)

// ParseYoloClassNames 解出导出元数据 names 里的类名，顺序即 ClassID。
func ParseYoloClassNames(meta string) []string {
	var out []string
	for _, m := range yoloClassNameRe.FindAllStringSubmatch(meta, -1) {
		out = append(out, m[1])
	}
	return out
}

// yoloIntRe 从 imgsz 元数据里抠整数（"640"、"[640, 640]"、"[480, 640]"）。
var yoloIntRe = regexp.MustCompile(`-?\d+`)

// ParseYoloExportSize 解导出元数据里的 imgsz，返回**宽、高**。
//
// 注意 Ultralytics 的 imgsz 按 [高, 宽] 写（与张量 NCHW 的后两维同序），
// 这里换成 (宽, 高) 返回纯粹是为了与 image.Bounds().Dx()/Dy() 同一口径；
// 非方阵模型上这两个数互换不会有任何编译错误，只会在换模型那天让所有框整体偏位。
// 单值（"640"）表示方阵；动态维（<=0）与解析不出时 ok=false，由调用方退回张量形状或 640。
func ParseYoloExportSize(meta string) (width, height int, ok bool) {
	nums := yoloIntRe.FindAllString(meta, -1)
	switch len(nums) {
	case 0:
		return 0, 0, false
	case 1:
		n, err := strconv.Atoi(nums[0])
		if err != nil || n <= 0 {
			return 0, 0, false
		}
		return n, n, true
	}
	h, err1 := strconv.Atoi(nums[0])
	w, err2 := strconv.Atoi(nums[1])
	if err1 != nil || err2 != nil || w <= 0 || h <= 0 {
		return 0, 0, false
	}
	return w, h, true
}
