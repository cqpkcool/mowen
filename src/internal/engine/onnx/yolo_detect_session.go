//go:build cgo

package onnx

import (
	"fmt"
	"image"
	"image/color"
	"os"
	"strings"
	"sync"

	"github.com/mowen/mowen-go/src/internal/engine"
	ort "github.com/yalue/onnxruntime_go"
)

// YoloDetectSession 是 engine.DetectSession 的本地实现：一枚 YOLO 模型 + 一次会话。
//
// 与 YoloOnnx（图标那一路）分开写而不是给它加个「多类」开关：
//   - 图标那一路的生命周期是**整个进程**（注册在 init 里、单例、懒建会话），
//     常用常驻是对的；通用检测的生命周期是**一次工具调用**（用户点一次检测／标注一批图），
//     一本 80MB 的权重没有任何理由留在内存里等下一次；
//   - 图标那一路的类名与阈值是常量（单类 icon、0.25/0.45），这一路的类名来自模型元数据、
//     阈值由调用方给，两条链的参数来源不同，合在一起以后两边都会往自己那格塞假设。
//
// 模型的三个自由度都在构造时从文件本身读，不写死：
//   - 类名：元数据 names（没有就退回空表，框上的名字由工具层落成 class_<id>）；
//   - 输入尺寸：输入张量的静态后两维，动态或读不到时退回元数据 imgsz，再退回 640；
//   - 张量名：GetInputOutputInfo 的第一个入/出（Ultralytics 导出恒为 images / output0，
//     但自定义导出可能改名，凭常量开会话会得到一句难懂的 ORT 报错）。
//
// 输出布局只认 (1, 通道, 候选) 这一种（Ultralytics detect 导出的默认形状）。
// 把候选数放在第 1 维的那种导出会在 Detect 里被一句明确的话拒掉：静默按它解码的结果
// 是「阈值把所有候选都筛掉了」——图上明明有目标，工具却报零个框，且不报任何错。
type YoloDetectSession struct {
	// modelPath 已确认存在的模型文件绝对/相对路径（构造时 stat 过）。
	modelPath string
	// inName/outName 会话接线用的张量名，来自模型文件而不是常量。
	inName, outName string
	// classNames 元数据里的类名，按 ClassID 排列；读不到时为 nil。
	classNames []string
	// inputW/inputH 输入张量的静态宽高（预处理把画面拉伸到这套尺寸）。
	inputW, inputH int

	// mu 既守会话的懒建立，也守 Run：同一会话不允许并发推理（ORT 会话本身可并发，
	// 但输出缓冲是每次 Run 现场分配的，加锁只是为了让 Close 不会在 Run 中途拆掉它）。
	mu         sync.Mutex
	session    *ort.DynamicAdvancedSession
	sessionErr error
	closed     bool
}

// 编译期确认它实现 engine.DetectSession（接口漂移时在编译期红，而不是在工具层空指针）。
var _ engine.DetectSession = (*YoloDetectSession)(nil)

// NewYoloDetectSession 按模型文件建一个检测会话的**外壳**：读元数据与张量形状，不加载权重。
//
// modelPath 为空时取现役那枚（icon_detect.onnx，见 iconModelPath 的注释）。
// 权重加载推迟到第一次 Detect（见 ensureSession）：这里已经要读一次文件头拿元数据，
// 但那是毫秒级的；把 80MB 权重读进来留给真正要推理的那一刻，
// 「模型路径写错」与「模型损坏」两类错误因此都能在工具动手之前报出来。
func NewYoloDetectSession(modelPath string) (*YoloDetectSession, error) {
	if strings.TrimSpace(modelPath) == "" {
		p := iconModelPath()
		if p == "" {
			return nil, fmt.Errorf("没有指定 YOLO 模型，也没有找到现役的 %s（可放进 .mowen\\models，或用户数据目录 %s）",
				iconModelFile, userDataModelsDir())
		}
		modelPath = p
	}
	modelPath = strings.TrimSpace(modelPath)
	if _, err := os.Stat(modelPath); err != nil {
		return nil, fmt.Errorf("YOLO 模型文件不可用: %s（%v）", modelPath, err)
	}
	if err := setupOrt(); err != nil {
		return nil, err
	}

	ins, outs, err := ort.GetInputOutputInfo(modelPath)
	if err != nil {
		return nil, fmt.Errorf("读 YOLO 模型的张量信息失败: %w", err)
	}
	if len(ins) != 1 || len(outs) != 1 {
		return nil, fmt.Errorf("YOLO 模型是 %d 入 %d 出，本检测器只按单入单出接线", len(ins), len(outs))
	}

	s := &YoloDetectSession{
		modelPath: modelPath,
		inName:    ins[0].Name,
		outName:   outs[0].Name,
		inputW:    engine.YoloInputSize,
		inputH:    engine.YoloInputSize,
	}
	s.readModelFacts(ins[0].Dimensions, outs[0].Dimensions)
	return s, nil
}

// readModelFacts 从张量形状与导出元数据补出类名与输入尺寸（任一项读不到就退回缺省）。
//
// 不返回错误：这三项都有缺省值，而「元数据缺失」不等于「模型不可用」——
// 手工导出的模型常常没有 ultralytics 的 names，那种模型照样能跑，只是框上没名字。
// 真的不可用（形状不是 NCHW、输出不是三维）会在 Detect 那一步按实际张量再判一次。
func (y *YoloDetectSession) readModelFacts(inDims, outDims ort.Shape) {
	if len(inDims) == 4 {
		// NCHW：后两维是高、宽；动态维（<=0）留给元数据 imgsz 兜底。
		if inDims[2] > 0 {
			y.inputH = int(inDims[2])
		}
		if inDims[3] > 0 {
			y.inputW = int(inDims[3])
		}
	}

	meta, err := readModelMetadata(y.modelPath)
	if err != nil {
		return
	}
	if names := engine.ParseYoloClassNames(meta["names"]); len(names) > 0 {
		y.classNames = names
	}
	if y.inputW == engine.YoloInputSize && y.inputH == engine.YoloInputSize {
		// 只在张量没给出静态尺寸时才看 imgsz：张量是图里的事实，imgsz 只是导出时想要的数。
		if w, h, ok := engine.ParseYoloExportSize(meta["imgsz"]); ok {
			y.inputW, y.inputH = w, h
		}
	}
	if outDims != nil {
		// 类数与输出通道互锁只在「两边都读到了」时才成立；不成立时把话说在构造期，
		// 而不是留到每次检测都拿到一列空框。注意有 objectness 的导出通道是 5+类数。
		if n := len(y.classNames); n > 0 && len(outDims) == 3 {
			ch := int(outDims[1])
			if ch != n+4 && ch != n+5 {
				y.classNames = nil
			}
		}
	}
}

// readModelMetadata 读出模型的自定义元数据（ultralytics 导出写入的 python 字面量串）。
//
// 读失败按「没有元数据」处理：调用方只用它补类名与尺寸这两个可缺省的字段。
func readModelMetadata(path string) (map[string]string, error) {
	m, err := ort.GetModelMetadata(path)
	if err != nil {
		return nil, err
	}
	defer m.Destroy()
	keys, err := m.GetCustomMetadataMapKeys()
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		v, ok, err := m.LookupCustomMetadataMap(k)
		if err != nil || !ok {
			continue
		}
		out[k] = v
	}
	return out, nil
}

// Name 实现 engine.DetectSession。
func (y *YoloDetectSession) Name() string { return "yolo-detect-onnx" }

// ClassNames 实现 engine.DetectSession：返回副本，调用方改它不影响会话。
func (y *YoloDetectSession) ClassNames() []string {
	if len(y.classNames) == 0 {
		return nil
	}
	return append([]string(nil), y.classNames...)
}

// InputSize 实现 engine.DetectSession。
func (y *YoloDetectSession) InputSize() (width, height int) { return y.inputW, y.inputH }

// ensureSession 建会话（只做一次；失败也记住，理由同 YoloOnnx 那边：坏模型别反复撞 ORT）。
func (y *YoloDetectSession) ensureSession() error {
	y.mu.Lock()
	defer y.mu.Unlock()
	return y.ensureSessionLocked()
}

// ensureSessionLocked 是持锁版本；Detect 先拿锁再调它，避免建会话与推理各抢一次锁。
func (y *YoloDetectSession) ensureSessionLocked() error {
	if y.closed {
		return fmt.Errorf("检测会话已关闭")
	}
	if y.session != nil {
		return nil
	}
	if y.sessionErr != nil {
		return y.sessionErr
	}
	s, err := ort.NewDynamicAdvancedSession(y.modelPath, []string{y.inName}, []string{y.outName}, nil)
	if err != nil {
		y.sessionErr = fmt.Errorf("加载 YOLO 模型失败: %w", err)
		return y.sessionErr
	}
	y.session = s
	return nil
}

// Detect 实现 engine.DetectSession：拉伸 → 一次前向 → 按类解码 → 按类抑制。
//
// 预处理与图标那一路同一套（整幅拉伸、不做等比补边），所以坐标还原是逐轴的；
// 两处必须成对改，只改一边时所有框会沿某一轴整体偏位。
func (y *YoloDetectSession) Detect(img image.Image, confThreshold, nmsIoU float32) ([]engine.Detection, error) {
	if img == nil {
		return nil, fmt.Errorf("图像为空")
	}
	rgb := toRGBA(img)
	fw, fh := rgb.Bounds().Dx(), rgb.Bounds().Dy()
	if fw <= 0 || fh <= 0 {
		return nil, fmt.Errorf("画面尺寸异常: %dx%d", fw, fh)
	}
	if y.inputW <= 0 || y.inputH <= 0 {
		return nil, fmt.Errorf("模型输入尺寸异常: %dx%d", y.inputW, y.inputH)
	}

	data := preprocessYoloSized(rgb, y.inputW, y.inputH)
	inputT, err := ort.NewTensor[float32](ort.NewShape(1, 3, int64(y.inputH), int64(y.inputW)), data)
	if err != nil {
		return nil, fmt.Errorf("创建检测输入张量失败: %w", err)
	}
	defer inputT.Destroy()

	y.mu.Lock()
	defer y.mu.Unlock()
	if err := y.ensureSessionLocked(); err != nil {
		return nil, err
	}
	outputs := []ort.Value{nil}
	if err := y.session.Run([]ort.Value{inputT}, outputs); err != nil {
		return nil, fmt.Errorf("YOLO 检测推理失败: %w", err)
	}
	out, ok := outputs[0].(*ort.Tensor[float32])
	if !ok {
		return nil, fmt.Errorf("YOLO 检测输出张量类型异常: %T", outputs[0])
	}
	defer out.Destroy()

	dims := out.GetShape()
	if len(dims) != 3 {
		return nil, fmt.Errorf("不支持的检测输出维度 %v（期望 (1, 通道, 候选)）", dims)
	}
	channels, count := int(dims[1]), int(dims[2])
	if channels >= count {
		// 典型症状：(1, 8400, 84)。按通道主序读它会算出一个巨大的类数，
		// 全体候选都落到阈值以下 —— 结果是「图上没有目标」，一句错都不报。
		return nil, fmt.Errorf("检测输出形状 %v 像是把候选数放在第 1 维；本检器只接 (1, 通道, 候选)，"+
			"请用 Ultralytics 默认方式重新导出", dims)
	}
	boxes, err := engine.DecodeDetections(out.GetData(), engine.DetectDecodeSpec{
		Channels:      channels,
		Count:         count,
		ClassCount:    len(y.classNames),
		InputW:        y.inputW,
		InputH:        y.inputH,
		FrameW:        fw,
		FrameH:        fh,
		ConfThreshold: confThreshold,
	})
	if err != nil {
		return nil, err
	}
	for i := range boxes {
		if boxes[i].ClassID >= 0 && boxes[i].ClassID < len(y.classNames) {
			boxes[i].Label = y.classNames[boxes[i].ClassID]
		}
	}
	if nmsIoU <= 0 {
		nmsIoU = engine.DefaultDetectNmsIoUThreshold
	}
	return engine.NMSDetections(boxes, nmsIoU), nil
}

// Close 实现 engine.DetectSession：拆会话；重复调用安全（工具层是 defer Close）。
func (y *YoloDetectSession) Close() error {
	y.mu.Lock()
	defer y.mu.Unlock()
	if y.closed {
		return nil
	}
	y.closed = true
	if y.session == nil {
		return nil
	}
	s := y.session
	y.session = nil
	return s.Destroy()
}

// registerDetect 在 cgo 构建下把通用检测接进 engine 的工厂注册表（由 register.go 的 init 调）。
//
// 与图标那一路的区别：不注册实例、只注册构造函数。模型集合是开放的（调用方可以传自定义
// 模型），而实例注册表只装得下「已在 init 里造好的那几枚」。
func registerDetect() {
	engine.RegisterDetectFactory(func(modelPath string) (engine.DetectSession, error) {
		return NewYoloDetectSession(modelPath)
	})
	engine.RegisterDetectDefaultModel(func() (string, error) {
		p := iconModelPath()
		if p == "" {
			return "", fmt.Errorf("没有找到现役的 %s（可放进 .mowen\\models，或用户数据目录 %s）",
				iconModelFile, userDataModelsDir())
		}
		return p, nil
	})
}

// preprocessYoloSized 把画面铺成 (1,3,h,w) 的 NCHW f32，取值 [0,1]。
//
// 与 preprocessYolo 的关系：那条是这一条在 640×640 上的薄皮（图标那一路的尺寸是常量，
// 通用检测的尺寸来自模型张量）。缩放仍是最近邻，理由见 preprocessYolo 的注释。
func preprocessYoloSized(rgb *image.RGBA, w, h int) []float32 {
	resized := resizeRGBA(rgb, w, h)
	data := make([]float32, 3*w*h)
	plane := w * h
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := resized.At(x, y).(color.RGBA)
			data[y*w+x] = float32(c.R) / 255.0
			data[plane+y*w+x] = float32(c.G) / 255.0
			data[2*plane+y*w+x] = float32(c.B) / 255.0
		}
	}
	return data
}
