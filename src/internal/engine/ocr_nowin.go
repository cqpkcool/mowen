//go:build !windows

package engine

// newWindowsOcr 在非 Windows 平台上不存在可用的系统 OCR，返回「如实报错」的占位引擎。
//
// 这一档在别的平台上永远构造不出来，但档位本身要能被选中并被解释——
// 报错引擎让「为什么没反应」出现在工具输出里，而不是让选型逻辑多一条谁也看不见的分支。
func newWindowsOcr() OcrEngine {
	return misconfiguredOcr{reason: "系统自带 OCR 只在 Windows 上可用，当前平台没有这个引擎"}
}
