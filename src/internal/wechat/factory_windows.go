//go:build windows

package wechat

// newPlatformCompanion 在 Windows 平台返回截屏+OCR+UI 自动化的 companion。
func newPlatformCompanion(cfg Config) (Client, error) {
	return NewWindowsCompanion(cfg), nil
}
