//go:build !windows

package uia

import (
	"fmt"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// errUIAOnly 非 Windows 平台 uia 族统一的错误（与 nuphus.errDesktopOnly 同形）。
//
// 这一族刻意保留全部工具注册：模型在跨平台会话里看到的清单一致，调用时如实报错；
// 砍掉注册会让「在 Windows 上能跑、在 CI 上『这工具不存在』」变成最难复现的偏差。
var errUIAOnly = fmt.Errorf("UIA 工具仅支持 Windows 平台（需要 UI Automation COM API）")

// 6 枚 handler 在非 Windows 平台一律短路；签名与 handlers_windows.go 一致。
// 用 _ 标记未用参数，避免 unused-parameter 类 lint 在这一族里反复出现。

func uiaDumpTree(_ jsonx.Object, _ *services.ToolContext) (string, error) {
	return "", errUIAOnly
}

func uiaFindElements(_ jsonx.Object, _ *services.ToolContext) (string, error) {
	return "", errUIAOnly
}

func uiaElementInfo(_ jsonx.Object, _ *services.ToolContext) (string, error) {
	return "", errUIAOnly
}

func uiaSetFocus(_ jsonx.Object, _ *services.ToolContext) (string, error) {
	return "", errUIAOnly
}

func uiaClickElement(_ jsonx.Object, _ *services.ToolContext) (string, error) {
	return "", errUIAOnly
}

func uiaWaitFor(_ jsonx.Object, _ *services.ToolContext) (string, error) {
	return "", errUIAOnly
}

// Shutdown 在非 Windows 平台是空操作（没有 COM apartment 可关）。
// 与 Windows 那侧同名同语义，让宿主收尾链一句 uia.Shutdown() 跨平台通吃。
func Shutdown() {}
