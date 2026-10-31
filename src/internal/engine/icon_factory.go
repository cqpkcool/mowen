package engine

// NewIconDetector 是图标通道的「工厂方法」：按优先级返回当前最佳可用实现。
//
// 选型顺序：
//  1. 注册表中的本地图标检测器（cgo 构建且模型就绪，由 onnx 子包 init 注册）。
//  2. 桩（Available 为 false，返回空结果，保证调用方不拿到 nil）。
//
// 与 NewOcrEngine 的差别只有一处，且是刻意的：**没有 BYOK 兜底那一步**。
// 远程视觉模型给不出可信的方框坐标（它报的是自己那套尺寸口径，与这张图的像素没有对应关系），
// 把它的输出当图标位置会让点击偏到别的控件上；OCR 敢兜底是因为那一路的货币是文字，
// 模型与本地引擎给的是同一种东西。
func NewIconDetector() IconDetector {
	for _, d := range registeredIconDetectors() {
		if d.Available() {
			return d
		}
	}
	return StubIconDetector{}
}
