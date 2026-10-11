//go:build !windows

package config

// 非 Windows 平台没有「Windows 版本号」这一说：报空串，
// 由 ComposeDevEnvDesc 回落到 runtime.GOOS（linux/darwin）。
func osVersionInfo() string { return "" }
