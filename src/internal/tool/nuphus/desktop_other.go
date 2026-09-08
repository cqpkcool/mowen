//go:build !windows

package nuphus

import (
	"fmt"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// 非 Windows 平台不提供 Win32 桌面控制能力，以下为统一的降级实现（保持工具注册与
// schema 不变，调用时明确报错），避免包在 CI/Linux/macOS 上无法编译。

var errDesktopOnly = fmt.Errorf("桌面工具仅支持 Windows 平台（需要 Win32 API）")

func desktopScreenSize(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	return "", errDesktopOnly
}
func desktopScreenshot(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	return "", errDesktopOnly
}
func desktopWindowsList(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	return "", errDesktopOnly
}
func desktopWindowActivate(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	return "", errDesktopOnly
}
func desktopWindowScreenshot(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	return "", errDesktopOnly
}
func desktopWindowMove(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	return "", errDesktopOnly
}
func desktopWindowResize(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	return "", errDesktopOnly
}
func desktopWindowInfo(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	return "", errDesktopOnly
}
func desktopMouse(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	return "", errDesktopOnly
}
func desktopMouseDrag(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	return "", errDesktopOnly
}
func desktopInput(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	return "", errDesktopOnly
}
func desktopClipboardClean(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	return "", errDesktopOnly
}
func desktopClipboardWrite(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	return "", errDesktopOnly
}
