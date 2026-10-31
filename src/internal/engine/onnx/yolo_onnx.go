//go:build cgo

package onnx

import (
	"fmt"
	"image"
	"os"
	"sync"

	"github.com/mowen/mowen-go/src/internal/engine"
	ort "github.com/yalue/onnxruntime_go"
)

// YoloOnnx 是 engine.IconDetector 的本地实现类（UI 图标检测，ONNX Runtime 推理）。
//
// 管线与 nuphus-mcp 的 crates/desktop-api/src/vision/yolo.rs 同一套：整幅画面直接拉伸到
// 640x640（不做等比 + 补边）→ 归一到 [0,1] 的 NCHW → 一次前向 → 通道主序解码 + 非极大值抑制。
// 后两段（engine.DecodeYoloOutput / engine.NMSBoxes）住在**不带 cgo 的核心层**，
// 所以那两段的算术在无 C 编译器的构建里也照样被验证 —— 理由写在那个文件的文件头。
type YoloOnnx struct {
	modelPath string

	// 会话是**首次 Detect 时才建**的，不在 init 里：这一步要 commit 一枚 12MB 的模型，
	// 而图标那一路是可选增强。放在 init 里等于让每一个用到本地引擎的进程（包括从不截图的
	// 那些）都付一次加载，且模型一旦损坏就会连带把 OCR/嵌入的注册一起拖掉。
	mu         sync.Mutex
	session    *ort.DynamicAdvancedSession
	sessionErr error
}

// NewYoloOnnx 构建图标检测器：只解析模型路径并确认文件在，不加载会话（见上面的字段注释）。
// 模型缺失时返回明确错误（含缺失路径），工厂据此降级到桩。
//
// 路径走 iconModelPath（按文件逐档找），不走 resolveModelsDir 的「第一个存在的目录」——
// 理由写在那条 helper 的注释上：这台机器上模型住在用户数据目录，而 .mowen/models 更靠前。
func NewYoloOnnx() (*YoloOnnx, error) {
	p := iconModelPath()
	if p == "" {
		return nil, fmt.Errorf("图标检测模型缺失：没有找到 %s（可放进 .mowen\\models，或用户数据目录 %s）",
			iconModelFile, userDataModelsDir())
	}
	return &YoloOnnx{modelPath: p}, nil
}

// Name 实现 engine.IconDetector。
func (y *YoloOnnx) Name() string { return "yolo-icon-onnx" }

// Available 实现 engine.IconDetector：判据是那枚文件在不在，不试图加载会话。
//
// 与 findOrtDllUpward 同一条口径（判文件不判目录）：把「模型损坏」也算成不可用会掩盖真错误，
// 而 Detect 里那条错误本来就该报出去。
func (y *YoloOnnx) Available() bool {
	_, err := os.Stat(y.modelPath)
	return err == nil
}

// ensureSession 建会话（只做一次，失败也记住：每次调用都重试会让一份坏模型反复撞 ORT）。
func (y *YoloOnnx) ensureSession() error {
	y.mu.Lock()
	defer y.mu.Unlock()
	if y.session != nil {
		return nil
	}
	if y.sessionErr != nil {
		return y.sessionErr
	}
	if err := setupOrt(); err != nil {
		y.sessionErr = err
		return err
	}
	// 张量名与形状来自本机那枚模型实测（见 consts.go 那段注释 + yolo_model_fence_test.go）。
	s, err := ort.NewDynamicAdvancedSession(y.modelPath, []string{yoloInName}, []string{yoloOutName}, nil)
	if err != nil {
		y.sessionErr = fmt.Errorf("加载图标检测模型失败: %w", err)
		return y.sessionErr
	}
	y.session = s
	return nil
}

// Detect 实现 engine.IconDetector：预处理 → 一次前向 → 解码 → 非极大值抑制。
func (y *YoloOnnx) Detect(img image.Image) ([]engine.IconBox, error) {
	rgb := toRGBA(img)
	w, h := rgb.Bounds().Dx(), rgb.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("画面尺寸异常: %dx%d", w, h)
	}
	if err := y.ensureSession(); err != nil {
		return nil, err
	}
	data := preprocessYolo(rgb)
	inputT, err := ort.NewTensor[float32](ort.NewShape(1, 3, engine.YoloInputSize, engine.YoloInputSize), data)
	if err != nil {
		return nil, fmt.Errorf("创建图标检测输入失败: %w", err)
	}
	defer inputT.Destroy()

	y.mu.Lock()
	defer y.mu.Unlock()
	// 输出不预分配：候选数（本机那枚是 8400）与通道数（单类导出是 5）都由模型自己报，
	// 换一枚导出就把这两个数改了，预分配会撞形状不匹配那条 ORT 报错。
	outputs := []ort.Value{nil}
	if err := y.session.Run([]ort.Value{inputT}, outputs); err != nil {
		return nil, fmt.Errorf("图标检测推理失败: %w", err)
	}
	out, ok := outputs[0].(*ort.Tensor[float32])
	if !ok {
		return nil, fmt.Errorf("图标检测输出张量类型异常: %T", outputs[0])
	}
	defer out.Destroy()

	dims := out.GetShape()
	if len(dims) != 3 {
		return nil, fmt.Errorf("不支持的图标检测输出维度: %v", dims)
	}
	cands := engine.DecodeYoloOutput(out.GetData(), int(dims[1]), int(dims[2]), w, h)
	return engine.NMSBoxes(cands, engine.YoloNmsIoUThreshold), nil
}

// preprocessYolo 把画面铺成 (1,3,640,640) 的 NCHW f32，取值 [0,1]。
//
// 两个形状上的自由度要说明白：
//   - 拉伸是**各轴独立**的（不做等比 + 补边），与参照实现一致；解码那一路因此也逐轴缩放，
//     两边必须成对改，只改一边会让所有框按短边方向整体偏位。
//   - 缩放用的是最近邻（与本包 OCR 那一路同一个 helper）。参照实现用 Lanczos3：
//     差别只在细线条图标的置信度略低，不改坐标货币；换成插值滤波要引第三方依赖，
//     而这一路的阈值本来就留了余量。
func preprocessYolo(rgb *image.RGBA) []float32 {
	return preprocessYoloSized(rgb, engine.YoloInputSize, engine.YoloInputSize)
}
