package engine

import (
	"fmt"
	"sync"
)

// 本文件实现「工厂类」的注册表：cgo 构建下的 onnx 子包在 init() 时把本地推理
// 引擎注册进来；工厂按优先级从注册表挑选可用实现。非 cgo 构建时注册表为空，
// 工厂自动降级到 BYOK 兜底或桩。

// ocrRegistry 由 onnx 子包（//go:build cgo）填充的本地 OCR 引擎列表。
var ocrRegistry []OcrEngine

// embedRegistry 由 onnx 子包（//go:build cgo）填充的本地嵌入引擎列表。
var embedRegistry []EmbeddingEngine

// iconRegistry 由 onnx 子包（//go:build cgo）填充的本地图标检测器列表。
var iconRegistry []IconDetector

// detectFactory 由 onnx 子包（//go:build cgo）登记的「按模型文件建检测会话」构造函数。
//
// 为什么是函数而不是实例：通用检测要按调用方给的模型路径建会话，模型集合是开放的
// （现役 icon_detect.onnx 只是缺省那枚），不可能在 init 里把所有实例都造出来。
// 非 cgo 构建里它是 nil —— 工具层据此如实报「这个构建不含本地 YOLO 推理」，
// 而不是把「没做成」伪装成「图上没有目标」。
var detectFactory func(modelPath string) (DetectSession, error)

// detectDefaultModel 由 onnx 子包登记的现役检测模型路径（图标那枚 icon_detect.onnx）。
//
// 单独一个函数而不是复用 resolveModelsDir：那一条按目录给优先级，而本机模型可能住在
// 用户数据目录（详见 onnx 包 iconModelPath 的注释），「第一个存在的目录」会长期给空。
var detectDefaultModel func() (string, error)

// ocrTierEntry 一档「点名本地模型」的登记结果。
//
// 为什么存构造函数而不是存实例：建一本 ONNX 会话就是把几十兆权重读进内存（PP-OCRv6 small
// 一对 30.5 MB），而这一档九成时候没人选。今天 local 档在 init 里就构造，是因为工厂必须
// 在启动时知道「本地到底有没有得跑」；点名档没有这个需求，第一次真被选中时才建，
// 建完连同失败原因一起缓存住（OCR 是每条工具调用都要走选型入口的，重复建会话就是每调用
// 一次加载一次模型）。失败也要缓存：那句「缺哪几个文件」是用户唯一的线索，不能第二次就没了。
type ocrTierEntry struct {
	// build 构造这一档的引擎；nil 表示登记时就已确定起不来（reason 里写着原话）。
	build func() (OcrEngine, error)
	// done 保证 build 只跑一次（含失败那次）。
	done sync.Once
	// engine 构造成功时非 nil。
	engine OcrEngine
	// why 构造失败时的原话（缺文件、会话建不起来、非 cgo 构建）。
	why string
}

// ocrTierRegistry 按档位字面量登记的本地 OCR 引擎（PP-OCRv6 这一族）。
//
// 为什么不与上面那条 ocrRegistry 共用：ocrRegistry 服务的是 local 档——「按注册顺序挑一个
// 可用的，全不可用就降级」。新档要的语义正好相反：点名哪本就跑哪本，跑不了就报错。
// 混进同一条链的结果是「面板上选 PP-OCRv6，干活的还是 v4」，而这是看不见也报不出的。
var ocrTierRegistry = map[string]*ocrTierEntry{}

// RegisterOcr 供 cgo 构建的本地 OCR 引擎在 init 时调用，注册自身。
func RegisterOcr(e OcrEngine) {
	ocrRegistry = append(ocrRegistry, e)
}

// RegisterOcrTier 供本地引擎在 init 时按档位登记一个构造函数（见 ocrTierEntry 为什么要懒）。
//
// 同一档重复登记按后写生效：init 只跑一次，这条只是为了让测试里的替换登记不改变语义。
func RegisterOcrTier(tier string, build func() (OcrEngine, error)) {
	ocrTierRegistry[tier] = &ocrTierEntry{build: build}
}

// ocrTier 返回某一档的登记结果。第三个返回值 false = 这一档压根没登记过
// （非 cgo 构建、或该引擎还没接进注册表）；engine 为 nil 时 why 是失败原话。
func ocrTier(tier string) (OcrEngine, string, bool) {
	en, ok := ocrTierRegistry[tier]
	if !ok {
		return nil, "", false
	}
	if en.build != nil {
		en.done.Do(func() {
			e, err := en.build()
			if err != nil {
				en.why = err.Error()
				return
			}
			en.engine = e
		})
	}
	return en.engine, en.why, true
}

// RegisterEmbedding 供 cgo 构建的本地嵌入引擎在 init 时调用，注册自身。
func RegisterEmbedding(e EmbeddingEngine) {
	embedRegistry = append(embedRegistry, e)
}

// RegisterIconDetector 供 cgo 构建的本地图标检测器在 init 时调用，注册自身。
func RegisterIconDetector(d IconDetector) {
	iconRegistry = append(iconRegistry, d)
}

// registeredOcr 返回已注册的本地 OCR 引擎（按注册顺序）。
func registeredOcr() []OcrEngine { return ocrRegistry }

// registeredEmbedding 返回已注册的本地嵌入引擎（按注册顺序）。
func registeredEmbedding() []EmbeddingEngine { return embedRegistry }

// registeredIconDetectors 返回已注册的本地图标检测器（按注册顺序）。
func registeredIconDetectors() []IconDetector { return iconRegistry }

// RegisterDetectFactory 供 cgo 构建的 onnx 子包在 init 时登记「按模型文件建检测会话」。
func RegisterDetectFactory(f func(modelPath string) (DetectSession, error)) { detectFactory = f }

// RegisterDetectDefaultModel 供 cgo 构建的 onnx 子包在 init 时登记现役检测模型路径。
func RegisterDetectDefaultModel(f func() (string, error)) { detectDefaultModel = f }

// NewDetectSession 按模型文件构造一次检测会话；调用方负责 Close。
//
// 非 cgo 构建（或 onnx 包根本没被链进来）时返回明确错误：这一路没有纯 Go 兜底，
// 也没有远程兜底（远程视觉模型给的坐标与本地像素没有对应关系，见 NewIconDetector 的注释）。
func NewDetectSession(modelPath string) (DetectSession, error) {
	if detectFactory == nil {
		return nil, fmt.Errorf("当前构建不含本地 YOLO 推理（需要 cgo 构建与 onnxruntime），yolo 检测不可用")
	}
	return detectFactory(modelPath)
}

// DefaultDetectModelPath 给出缺省的检测模型路径；没有登记或模型缺失时返回错误原话。
func DefaultDetectModelPath() (string, error) {
	if detectDefaultModel == nil {
		return "", fmt.Errorf("当前构建不含本地 YOLO 推理（需要 cgo 构建与 onnxruntime），yolo 检测不可用")
	}
	return detectDefaultModel()
}
