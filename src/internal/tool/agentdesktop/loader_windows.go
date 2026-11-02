//go:build windows

// Package agentdesktop 通过 agent-desktop 的 C FFI 库（agent_desktop_ffi.dll）
// 让模型以「无障碍树 observe → act → verify」循环操作桌面应用（跨平台，本包当前仅 Windows 启用）。
//
// 加载策略：运行时 LoadLibraryW + GetProcAddress 解析符号，链接期不产生对 DLL 的硬依赖，
// 因此即使 .mowen/agent-desktop/ 下没有该 DLL，整个 server 仍能编译、启动，只是
// IsAvailable() 返回 false、工具执行时给出明确报错。这与「随包内嵌固定版本」的分发策略一致：
// 打包脚本把固定版本的 DLL 拷进同目录即可激活，缺失则安静降级。
//
// 所有 cad_* 的 C 实现见 ad_loader.c（本文件只保留 cgo 序言与 Go 侧封装）。
package agentdesktop

/*
#cgo windows CFLAGS: -I${SRCDIR}/c
#include "ad_loader.h"
*/
import "C"

import (
	"errors"
	"strings"
	"unsafe"
)

// ffiReady 报告 agent_desktop_ffi.dll 是否可用（已加载且 ABI 匹配）。
func ffiReady() bool {
	return C.cad_loaded() != 0
}

func ffiAdapterCreate(session string) (unsafe.Pointer, error) {
	var cs *C.char
	if session != "" {
		cs = C.CString(session)
		defer C.free(unsafe.Pointer(cs))
	}
	p := C.cad_adapter_create(cs)
	if p == nil {
		return nil, errors.New("创建 agent-desktop 适配器失败（DLL 加载或平台不支持）")
	}
	return unsafe.Pointer(p), nil
}

func ffiAdapterDestroy(p unsafe.Pointer) {
	C.cad_adapter_destroy((*C.struct_AdAdapter)(p))
}

func ffiVersion() (string, error) {
	var out *C.char
	if C.cad_version(&out) != 0 {
		return "", lastErr("ad_version")
	}
	defer C.cad_free_str(out)
	return C.GoString(out), nil
}

func ffiStatus(adapter unsafe.Pointer) (string, error) {
	var out *C.char
	if C.cad_status((*C.struct_AdAdapter)(adapter), &out) != 0 {
		return "", lastErr("ad_status")
	}
	defer C.cad_free_str(out)
	return C.GoString(out), nil
}

func ffiSnapshot(adapter unsafe.Pointer, app string, surface int32, maxDepth uint8, interactiveOnly, compact bool) (string, error) {
	var cApp *C.char
	if app != "" {
		cApp = C.CString(app)
		defer C.free(unsafe.Pointer(cApp))
	}
	var out *C.char
	rc := C.cad_snapshot((*C.struct_AdAdapter)(adapter), cApp, C.int32_t(surface), C.uint8_t(maxDepth), C.int(b2i(interactiveOnly)), C.int(b2i(compact)), &out)
	if rc != 0 {
		return "", lastErr("ad_snapshot")
	}
	defer C.cad_free_str(out)
	return C.GoString(out), nil
}

// ffiAct 触发一次 ref 动作。op 为动作名（click/type/...），其余参数按需使用。
func ffiAct(adapter unsafe.Pointer, refID, op, text string, modifiers []string, scrollDir int32, scrollAmount uint32, dragFromX, dragFromY, dragToX, dragToY float64, dragMs uint64, policy int32) (string, error) {
	refC := C.CString(refID)
	defer C.free(unsafe.Pointer(refC))

	var action C.struct_AdAction
	action.kind = C.int32_t(actionKind(op))

	op2 := strings.ToLower(op)
	isKey := op2 == "press" || op2 == "press_key" || op2 == "key_down" || op2 == "key_up"

	var textC *C.char
	if text != "" {
		textC = C.CString(text)
		defer C.free(unsafe.Pointer(textC))
		if isKey {
			action.key.key = textC
		} else {
			action.text = textC
		}
	}

	// modifiers：拼成 int32 数组（AD_MODIFIER_* 值）。
	if len(modifiers) > 0 {
		mods := make([]C.int32_t, len(modifiers))
		for i, m := range modifiers {
			mods[i] = C.int32_t(modifierVal(m))
		}
		action.key.modifiers = &mods[0]
		action.key.modifier_count = C.uint32_t(len(mods))
	}

	action.scroll.direction = C.int32_t(scrollDir)
	action.scroll.amount = C.uint32_t(scrollAmount)

	action.drag.from.x = C.double(dragFromX)
	action.drag.from.y = C.double(dragFromY)
	action.drag.to.x = C.double(dragToX)
	action.drag.to.y = C.double(dragToY)
	action.drag.duration_ms = C.uint64_t(dragMs)

	var out *C.char
	rc := C.cad_execute_by_ref((*C.struct_AdAdapter)(adapter), refC, &action, C.int32_t(policy), &out)
	if rc != 0 {
		return "", lastErr("ad_execute_by_ref")
	}
	defer C.cad_free_str(out)
	return C.GoString(out), nil
}

func ffiClipboardGet(adapter unsafe.Pointer) (string, error) {
	var out *C.char
	if C.cad_get_clipboard((*C.struct_AdAdapter)(adapter), &out) != 0 {
		return "", lastErr("ad_get_clipboard")
	}
	defer C.cad_free_str(out)
	return C.GoString(out), nil
}

func ffiClipboardSet(adapter unsafe.Pointer, text string) error {
	t := C.CString(text)
	defer C.free(unsafe.Pointer(t))
	if C.cad_set_clipboard((*C.struct_AdAdapter)(adapter), t) != 0 {
		return lastErr("ad_set_clipboard")
	}
	return nil
}

func ffiClipboardClear(adapter unsafe.Pointer) error {
	if C.cad_clear_clipboard((*C.struct_AdAdapter)(adapter)) != 0 {
		return lastErr("ad_clear_clipboard")
	}
	return nil
}

func ffiListApps(adapter unsafe.Pointer) (string, error) {
	out := C.cad_list_apps_json((*C.struct_AdAdapter)(adapter))
	if out == nil {
		return "", errors.New("列出应用失败（DLL 未加载或不支持）")
	}
	defer C.cad_free_cstr(out)
	return C.GoString(out), nil
}

func ffiLaunch(adapter unsafe.Pointer, id string, timeoutMs uint64) error {
	idC := C.CString(id)
	defer C.free(unsafe.Pointer(idC))
	var win C.struct_AdExactWindowInfo
	C.memset(unsafe.Pointer(&win), 0, C.size_t(unsafe.Sizeof(win)))
	if C.cad_launch_app_exact((*C.struct_AdAdapter)(adapter), idC, C.uint64_t(timeoutMs), &win) != 0 {
		return lastErr("ad_launch_app_exact")
	}
	return nil
}

func ffiCloseApp(adapter unsafe.Pointer, id string, force bool) error {
	idC := C.CString(id)
	defer C.free(unsafe.Pointer(idC))
	if C.cad_close_app((*C.struct_AdAdapter)(adapter), idC, C.int(b2i(force))) != 0 {
		return lastErr("ad_close_app")
	}
	return nil
}

func ffiListDisplays(adapter unsafe.Pointer) (string, error) {
	out := C.cad_list_displays_json((*C.struct_AdAdapter)(adapter))
	if out == nil {
		return "", errors.New("列出显示器失败")
	}
	defer C.cad_free_cstr(out)
	return C.GoString(out), nil
}

func ffiWait(adapter unsafe.Pointer, mode int32, element, window, text string, pauseMs uint64, timeoutMs uint64, appName string) (string, error) {
	var args C.struct_AdWaitArgs
	C.memset(unsafe.Pointer(&args), 0, C.size_t(unsafe.Sizeof(args)))
	args.scope.timeout_ms = C.uint64_t(timeoutMs)
	if appName != "" {
		appC := C.CString(appName)
		defer C.free(unsafe.Pointer(appC))
		args.scope.app = appC
	}
	if mode == 1 { // element
		if element != "" {
			e := C.CString(element)
			defer C.free(unsafe.Pointer(e))
			args.mode.element = e
		}
	} else if mode == 2 { // window (title appearance)
		if window != "" {
			w := C.CString(window)
			defer C.free(unsafe.Pointer(w))
			args.mode.window = w
		}
	} else if mode == 3 { // text
		if text != "" {
			t := C.CString(text)
			defer C.free(unsafe.Pointer(t))
			args.mode.text = t
		}
	}
	if pauseMs > 0 {
		args.mode.pause.value = C.uint64_t(pauseMs)
		args.mode.pause.present = true
	}
	var out *C.char
	if C.cad_wait((*C.struct_AdAdapter)(adapter), &args, &out) != 0 {
		return "", lastErr("ad_wait")
	}
	defer C.cad_free_str(out)
	return C.GoString(out), nil
}

func ffiScreenshot(adapter unsafe.Pointer, kind int32, screenIndex uint64, outPath string) (string, error) {
	op := C.CString(outPath)
	defer C.free(unsafe.Pointer(op))
	err := C.cad_screenshot_to_file((*C.struct_AdAdapter)(adapter), C.int32_t(kind), C.uint64_t(screenIndex), op)
	if err != nil {
		defer C.cad_free_cstr(err)
		return "", errors.New("截图失败: " + C.GoString(err))
	}
	return "{\"ok\":true,\"path\":\"" + outPath + "\"}", nil
}

func ffiListNotifications(adapter unsafe.Pointer, appFilter string, limit uint32) (string, error) {
	var af *C.char
	if appFilter != "" {
		af = C.CString(appFilter)
		defer C.free(unsafe.Pointer(af))
	}
	out := C.cad_list_notifications_json((*C.struct_AdAdapter)(adapter), af, C.uint32_t(limit))
	if out == nil {
		return "", errors.New("列出通知失败")
	}
	defer C.cad_free_cstr(out)
	return C.GoString(out), nil
}

func ffiDismissNotification(adapter unsafe.Pointer, index uint32, appFilter, expApp, expTitle string) error {
	var af, ea, et *C.char
	if appFilter != "" {
		af = C.CString(appFilter)
		defer C.free(unsafe.Pointer(af))
	}
	if expApp != "" {
		ea = C.CString(expApp)
		defer C.free(unsafe.Pointer(ea))
	}
	if expTitle != "" {
		et = C.CString(expTitle)
		defer C.free(unsafe.Pointer(et))
	}
	if C.cad_dismiss_notification == nil {
		return errors.New("ad_dismiss_notification 不可用")
	}
	if C.cad_dismiss_notification((*C.struct_AdAdapter)(adapter), C.uint32_t(index), af, ea, et) != 0 {
		return lastErr("ad_dismiss_notification")
	}
	return nil
}

func ffiDismissAllNotifications(adapter unsafe.Pointer, appFilter string) (string, error) {
	var af *C.char
	if appFilter != "" {
		af = C.CString(appFilter)
		defer C.free(unsafe.Pointer(af))
	}
	out := C.cad_dismiss_all_json((*C.struct_AdAdapter)(adapter), af)
	if out == nil {
		return "", errors.New("批量清除通知失败")
	}
	defer C.cad_free_cstr(out)
	return C.GoString(out), nil
}

func lastErr(what string) error {
	err := C.cad_last_error()
	if err == nil {
		return errors.New(what + " 失败（无错误详情）")
	}
	defer C.cad_free_cstr(err)
	return errors.New(what + " 失败: " + C.GoString(err))
}

// b2i 把 Go bool 转成 C int（FFI 里以 int 暴露的 bool 形参使用）。
func b2i(b bool) C.int {
	if b {
		return 1
	}
	return 0
}

// actionKind 把动作名映射为 AD_ACTION_KIND_* 判别值。
func actionKind(op string) int32 {
	switch strings.ToLower(op) {
	case "click":
		return 0
	case "double_click", "double-click":
		return 1
	case "right_click", "right-click":
		return 2
	case "triple_click", "triple-click":
		return 3
	case "set_value", "set-value":
		return 4
	case "set_focus", "set-focus":
		return 5
	case "expand":
		return 6
	case "collapse":
		return 7
	case "select":
		return 8
	case "toggle":
		return 9
	case "check":
		return 10
	case "uncheck":
		return 11
	case "scroll":
		return 12
	case "scroll_to", "scroll-to":
		return 13
	case "press", "press_key", "press-key":
		return 14
	case "key_down", "key-down":
		return 15
	case "key_up", "key-up":
		return 16
	case "type", "type_text", "type-text":
		return 17
	case "clear":
		return 18
	case "hover":
		return 19
	case "drag":
		return 20
	default:
		return -1
	}
}

// modifierVal 把修饰键名映射为 AD_MODIFIER_* 判别值（0=Meta,1=Ctrl,2=Alt,3=Shift）。
func modifierVal(m string) int32 {
	switch strings.ToLower(m) {
	case "meta", "cmd", "super", "win":
		return 0
	case "ctrl", "control":
		return 1
	case "alt", "option":
		return 2
	case "shift":
		return 3
	default:
		return 0
	}
}
