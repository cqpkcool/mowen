package engine

import "image"

// StubIconDetector 图标通道的最终降级：保证调用方永远拿得到一个非 nil 的 IconDetector。
//
// 与 StubOcr / StubEmbedder 唯一的差别是 Available 返回 false，而这一格恰恰要如实报给模型：
// 图标这一路没有兜底实现，桩给出的「零个方框」是**这一路没数据**，不是**屏幕上没有图标**。
// 把两者混成一个读数，模型就会在纯 Go 那份二进制里得出「这个窗口上没有按钮」的结论。
// Detect 仍返回空而不报错：这一路缺席是构建形状（无 cgo，或包里没有图标模型），
// 不是这一次调用的失败 —— 让它报错会把「截一张图」变成一次故障。
type StubIconDetector struct{}

// Name 实现 IconDetector。
func (StubIconDetector) Name() string { return "stub" }

// Available 实现 IconDetector：桩不干活（口径见文件头）。
func (StubIconDetector) Available() bool { return false }

// Detect 实现 IconDetector：返回空切片。
func (StubIconDetector) Detect(_ image.Image) ([]IconBox, error) { return nil, nil }
