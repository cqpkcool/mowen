//go:build !windows

package wechat

import "fmt"

// errNotWindows 非 Windows 平台构造 windows companion 时的错误。
var errNotWindows = fmt.Errorf("wechat windows companion 仅支持 Windows 平台")

// newPlatformCompanion 在非 Windows 平台返回错误（windows 实现无法在此编译/运行）。
func newPlatformCompanion(cfg Config) (Client, error) {
	return nil, errNotWindows
}
