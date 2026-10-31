//go:build cgo

package onnx

import "github.com/mowen/mowen-go/src/internal/engine"

// init 在 cgo 构建下把本地推理引擎注册到 engine 的工厂注册表。
// 注册时不强制模型就绪：Available() 会在工厂选型时被调用，缺失时工厂自动降级
// 到 BYOK 兜底（OCR）或桩（嵌入）。因此即使模型未下载，程序也能正常启动。
//
// 图标检测那一路与另外两家不一样：构造函数只解析模型路径、不加载会话
// （理由写在 yolo_onnx.go 的字段注释上），所以它在这里只可能因为「文件不在」而不注册，
// 一份损坏的 icon_detect.onnx 会活到第一次 Detect 才报 —— 而不是在启动时连带把
// OCR/嵌入的注册一起拖掉。
func init() {
	if ocr, err := NewPaddleOcrOnnx(); err == nil {
		engine.RegisterOcr(ocr)
	}
	// PP-OCRv6 走「按档位点名」那条链，不进上面那条兜底注册表：
	// 混进去的结果是 local 档可能挑中 v6（或 vice versa），而两档的阈值与外扩系数不同，
	// 检出的框会跟着「谁先注册」漂——面板上写着的档位与实际跑的那本就此脱钩。
	// 这里只登记构造函数不真建会话，理由见 engine.ocrTierEntry（一本模型的权重是几十兆）。
	engine.RegisterOcrTier(engine.OcrTierV6, func() (engine.OcrEngine, error) {
		return newPaddleOcrOnnx(paddleV6Bundle)
	})
	if emb, err := NewOnnxBertEmbedder(); err == nil {
		engine.RegisterEmbedding(emb)
	}
	if icon, err := NewYoloOnnx(); err == nil {
		engine.RegisterIconDetector(icon)
	}
	// 通用检测（yolo_detect / yolo_annotate 那两枚工具）走构造函数注册而不是实例注册：
	// 模型路径由调用方给，集合是开放的；缺省那枚仍是 icon_detect.onnx。
	// 这里不 stat 模型，构造会话时才判 —— 缺模型不影响进程启动，工具调用会如实报错。
	registerDetect()
}
