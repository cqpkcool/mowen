//go:build windows

package config

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// osVersionInfo 报人读的 Windows 版本号。
//
// 为什么走 RtlGetVersion 而不是 syscall.GetVersion：后者在新版 Windows 上被兼容层
// 钉死在 6.2，报出来的是假版本号；RtlGetVersion 是微软指定的真版本入口，
// 且 x/sys 的这一份是纯 syscall，不碰 cgo —— 交叉编译的不变量原样保住。
func osVersionInfo() string {
	v := windows.RtlGetVersion()
	if v == nil {
		return ""
	}
	return fmt.Sprintf("Windows %d.%d.%d", v.MajorVersion, v.MinorVersion, v.BuildNumber)
}
