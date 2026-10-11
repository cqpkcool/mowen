package wechat

import "runtime"

// NewClient 按配置构造 companion。
//
//   - mode=mock：返回 mock 实现（测试 / 非 Windows 默认）。
//   - mode=windows 且运行在 Windows：返回截屏+OCR+UI 自动化实现。
//   - mode=windows 但非 Windows 平台：返回错误（该实现只能在微信桌面机跑）。
//   - mode 为空：能跑 windows 实现就用，否则回落 mock。
func NewClient(cfg Config) (Client, error) {
	cfg = cfg.withDefaults()
	switch cfg.Mode {
	case "mock":
		return NewMockClient(cfg), nil
	case "windows":
		return newPlatformCompanion(cfg)
	default:
		if runtime.GOOS == "windows" {
			return newPlatformCompanion(cfg)
		}
		return NewMockClient(cfg), nil
	}
}

// newPlatformCompanion 平台相关的 companion 构造由 build tag 隔离的实现提供：
//   - factory_windows.go（windows 平台）返回 windowsCompanion；
//   - factory_other.go（非 windows）返回错误。
// 每个平台编译时恰好有一个实现被纳入，故 NewClient 总能链接到它。
