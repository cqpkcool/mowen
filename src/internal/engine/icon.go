package engine

import "image"

// IconDetector 是「这一块是个可以点的图标，但没有文字」这条通道的接口。
//
// 它补的是 OCR 那条通道结构上看不见的东西：PP-OCRv4 与 BYOK 视觉都只认「写着什么」，
// 所以对自绘图标（汉堡菜单、放大镜、状态灯、单选框方块）一个都不返回 —— 那些位置
// 在 perceive 的输出里根本不存在，模型只能靠猜坐标去点。
//
// 与 OcrEngine 分开的理由是**降级形状不同**：OCR 缺席有 BYOK 视觉兜底（同一种货币：文字），
// 图标检测没有任何纯 Go 兜底（没有第二个东西能凭截图给出方框）。所以工厂在无 cgo
// 或模型缺席时给的是桩（Available 为 false、Detect 返回空），调用方必须把「这一路没数据」
// 如实报出去，而不是把它当成「屏幕上没有图标」。
type IconDetector interface {
	// Name 是引擎标识，随工具输出给模型看（与 OcrEngine.Name 同一口径）。
	Name() string
	// Available 表示这一路当前能不能真干活（模型文件在、运行时就绪）。
	Available() bool
	// Detect 返回画面里的图标方框，坐标是**图像像素**（与 TextBlock 同一坐标系）。
	// 两个坐标系必须同源，否则合并层算 IoU 时会拿到两套货币（那正是本仓 DPI 那条硬事实的形状）。
	Detect(img image.Image) ([]IconBox, error)
}

// IconBox 是一枚图标的外接框。没有文本字段是设计如此：这一路的全部价值就在于
// 给出「文字通道看不见的东西」的位置，一旦它能给出文字，就该由 OCR 来说。
type IconBox struct {
	Label      string
	X, Y, W, H int
	Confidence float32
}

// CenterX/CenterY 给出可直接点击的中心点（与 LocateResult 同一算法：宽高整除取中）。
func (b IconBox) CenterX() int { return b.X + b.W/2 }
func (b IconBox) CenterY() int { return b.Y + b.H/2 }
