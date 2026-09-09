package engine

import "image"

// StubOcr 永远可用的空实现：本地引擎与 BYOK 兜底都不可用时的最终降级，
// 保证调用方永远拿得到一个非 nil 的 OcrEngine。
type StubOcr struct{}

// Name 实现 OcrEngine。
func (StubOcr) Name() string { return "stub" }

// Available 实现 OcrEngine：桩永远可用，但返回空结果。
func (StubOcr) Available() bool { return true }

// Recognize 实现 OcrEngine：返回空切片。
func (StubOcr) Recognize(_ image.Image) ([]TextBlock, error) { return nil, nil }
