//go:build !windows

// Package agentdesktop —— 非 Windows 平台的桩实现。
// agent-desktop 的 cgo FFI 仅在本项目 Windows 桌面包中启用（随包内嵌固定版本 DLL），
// 非 Windows 构建复用同一份工具代码但所有调用返回「仅 Windows 支持」，
// Register 也会因 IsAvailable()==false 而跳过注册，保持跨平台编译一致。
package agentdesktop

import (
	"errors"
	"unsafe"
)

const errOnlyWindows = "agent_desktop 仅支持 Windows 平台（需要 agent_desktop_ffi.dll）"

func ffiReady() bool { return false }

func ffiAdapterCreate(session string) (unsafe.Pointer, error) {
	return nil, errors.New(errOnlyWindows)
}

func ffiAdapterDestroy(p unsafe.Pointer) {}

func ffiVersion() (string, error) { return "", errors.New(errOnlyWindows) }

func ffiStatus(adapter unsafe.Pointer) (string, error) { return "", errors.New(errOnlyWindows) }

func ffiSnapshot(adapter unsafe.Pointer, app string, surface int32, maxDepth uint8, interactiveOnly, compact bool) (string, error) {
	return "", errors.New(errOnlyWindows)
}

func ffiAct(adapter unsafe.Pointer, refID, op, text string, modifiers []string, scrollDir int32, scrollAmount uint32, dragFromX, dragFromY, dragToX, dragToY float64, dragMs uint64, policy int32) (string, error) {
	return "", errors.New(errOnlyWindows)
}

func ffiClipboardGet(adapter unsafe.Pointer) (string, error) { return "", errors.New(errOnlyWindows) }

func ffiClipboardSet(adapter unsafe.Pointer, text string) error { return errors.New(errOnlyWindows) }

func ffiClipboardClear(adapter unsafe.Pointer) error { return errors.New(errOnlyWindows) }

func ffiListApps(adapter unsafe.Pointer) (string, error) { return "", errors.New(errOnlyWindows) }

func ffiLaunch(adapter unsafe.Pointer, id string, timeoutMs uint64) error { return errors.New(errOnlyWindows) }

func ffiCloseApp(adapter unsafe.Pointer, id string, force bool) error { return errors.New(errOnlyWindows) }

func ffiListDisplays(adapter unsafe.Pointer) (string, error) { return "", errors.New(errOnlyWindows) }

func ffiWait(adapter unsafe.Pointer, mode int32, element, window, text string, pauseMs uint64, timeoutMs uint64, appName string) (string, error) {
	return "", errors.New(errOnlyWindows)
}

func ffiScreenshot(adapter unsafe.Pointer, kind int32, screenIndex uint64, outPath string) (string, error) {
	return "", errors.New(errOnlyWindows)
}

func ffiListNotifications(adapter unsafe.Pointer, appFilter string, limit uint32) (string, error) {
	return "", errors.New(errOnlyWindows)
}

func ffiDismissNotification(adapter unsafe.Pointer, index uint32, appFilter, expApp, expTitle string) error {
	return errors.New(errOnlyWindows)
}

func ffiDismissAllNotifications(adapter unsafe.Pointer, appFilter string) (string, error) {
	return "", errors.New(errOnlyWindows)
}
