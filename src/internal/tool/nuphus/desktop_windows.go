//go:build windows

package nuphus

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"unicode/utf16"
	"unsafe"

	"github.com/kbinani/screenshot"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
	"golang.org/x/sys/windows"
)

// ───────────────────────── 窗口枚举辅助 ─────────────────────────

type windowInfo struct {
	HWND   int    `json:"hwnd"`
	Title  string `json:"title"`
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

func enumVisibleWindows() []windowInfo {
	var out []windowInfo
	enumWindows(func(hwnd windows.HWND) bool {
		if !isWindowVisible(hwnd) {
			return true
		}
		r, ok := getWindowRect(hwnd)
		if !ok {
			return true
		}
		out = append(out, windowInfo{
			HWND:   int(hwnd),
			Title:  getWindowText(hwnd),
			X:      int(r.Left),
			Y:      int(r.Top),
			Width:  int(r.Right - r.Left),
			Height: int(r.Bottom - r.Top),
		})
		return true
	})
	return out
}

// FindWindow 按 hwnd 或 title 定位一张可见窗口的句柄；返回 0 表示没找到。
//
// 契约：hwnd 非 0 直接透传（不查表）；否则走 enumWindows + getWindowText 取第一枚 title 子串
// 命中的可见窗口。子串匹配是区分大小写的 UTF-8 字节比较（中文不受影响；英文大小写不一致会漏，
// 这是既有口径，uia 族复用时在 schema 描述里如实告诉模型，别在这一层偷偷放宽）。
//
// 已知遗留：hwnd==0 且 title=="" 时，`bytes.Contains(x, []byte(""))` 恒真，会返回「第一枚可见窗口」
// 而不是 0（本仓 desktop_window_screenshot 那条路径上早就存在，本次不改——调用方要自己在门口拦
// 「两者皆空」，uia.resolveHwnd 就是这么处理的）。
//
// 导出这条而不是让别的包各自再开一份 EnumWindows：全仓此前已有四条平行的可见窗口枚举链
// （这里、tray、wechat、desktop/geometry），模型看到的「窗口清单」口径必须唯一。
// 源对照：本文件历史版本 line 56（原本叫 findWindow）。
func FindWindow(hwnd int, title string) windows.HWND {
	if hwnd != 0 {
		return windows.HWND(hwnd)
	}
	var found windows.HWND
	enumWindows(func(h windows.HWND) bool {
		if !isWindowVisible(h) {
			return true
		}
		t := getWindowText(h)
		if bytes.Contains([]byte(t), []byte(title)) {
			found = h
			return false // 停止枚举
		}
		return true
	})
	return found
}

// ───────────────────────── 输入辅助 ─────────────────────────

func setCursor(x, y int) {
	setCursorPos(x, y)
}

func sendMouseClick(button string) {
	var down, up uint32
	switch button {
	case "right":
		down, up = mouseEventFRightDown, mouseEventFRightUp
	case "middle":
		down, up = mouseEventFMiddleDown, mouseEventFMiddleUp
	default:
		down, up = mouseEventFLeftDown, mouseEventFLeftUp
	}
	mouseEvent(down, 0, 0, 0)
	mouseEvent(up, 0, 0, 0)
}

// sendUnicodeText 通过 SendInput 以 Unicode 方式输入文本（支持中文/任意 UTF-8）。
func sendUnicodeText(s string) {
	u16 := utf16.Encode([]rune(s))
	for _, r := range u16 {
		keyboardUnicode(uint16(r), false)
		keyboardUnicode(uint16(r), true)
	}
}

// ───────────────────────── 剪贴板辅助 ─────────────────────────

func clearClipboard() error {
	if !openClipboard() {
		return fmt.Errorf("无法打开剪贴板")
	}
	defer closeClipboard()
	if !emptyClipboard() {
		return fmt.Errorf("清空剪贴板失败")
	}
	return nil
}

func setClipboardText(s string) (int, error) {
	if !openClipboard() {
		return 0, fmt.Errorf("无法打开剪贴板")
	}
	defer closeClipboard()
	if !emptyClipboard() {
		return 0, fmt.Errorf("清空剪贴板失败")
	}
	u16 := utf16.Encode([]rune(s))
	buf := make([]uint16, len(u16)+1)
	copy(buf, u16)
	n := uintptr((len(buf)) * 2)
	h := globalAlloc(gmemMoveable, n)
	if h == 0 {
		return 0, fmt.Errorf("剪贴板内存分配失败")
	}
	p := globalLock(h)
	if p == nil {
		globalFree(h)
		return 0, fmt.Errorf("剪贴板内存锁定失败")
	}
	src := unsafe.Slice((*byte)(unsafe.Pointer(&buf[0])), n)
	dst := unsafe.Slice((*byte)(p), n)
	copy(dst, src)
	globalUnlock(h)
	if !setClipboardUnicode(h) {
		globalFree(h)
		return 0, fmt.Errorf("写入剪贴板失败")
	}
	return len(s), nil
}

// ───────────────────────── 截图辅助 ─────────────────────────

func captureToPNG(img image.Image) (string, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

func saveImage(img image.Image, path string) (int, error) {
	if filepath.Ext(path) == "" {
		path += ".png"
	}
	f, err := os.Create(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		return 0, err
	}
	fi, err := f.Stat()
	if err != nil {
		return 0, nil
	}
	return int(fi.Size()), nil
}

func captureRect(x, y, w, h int) (image.Image, error) {
	return screenshot.CaptureRect(image.Rect(x, y, x+w, y+h))
}

// ───────────────────────── 13 个 Windows 桌面工具实现 ─────────────────────────

func desktopScreenSize(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	n := screenshot.NumActiveDisplays()
	if n <= 0 {
		return "", fmt.Errorf("未检测到显示器")
	}
	img, err := screenshot.CaptureDisplay(0)
	if err != nil {
		return "", err
	}
	b := img.Bounds()
	out := jsonx.NewObject().Put("width", b.Dx()).Put("height", b.Dy())
	return out.JSON(), nil
}

func desktopScreenshot(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	var img image.Image
	var err error
	if r := args.Obj("region"); r != nil && (r.Has("width") || r.Has("height")) {
		x := r.IntOr("x", 0)
		y := r.IntOr("y", 0)
		w := r.IntOr("width", 0)
		h := r.IntOr("height", 0)
		img, err = captureRect(x, y, w, h)
	} else {
		img, err = screenshot.CaptureDisplay(0)
	}
	if err != nil {
		return "", err
	}
	if raw := args.Str("path"); raw != "" {
		// 容错：file:///x、相对路径解析到工作目录（见 ctx.ResolveForWrite）
		p, e := ctx.ResolveForWrite(raw)
		if e != nil {
			return "", e
		}
		n, e := saveImage(img, p)
		if e != nil {
			return "", e
		}
		b := img.Bounds()
		return jsonx.NewObject().Put("path", p).Put("format", "png").Put("size", n).
			Put("width", b.Dx()).Put("height", b.Dy()).JSON(), nil
	}
	b64, e := captureToPNG(img)
	if e != nil {
		return "", e
	}
	b := img.Bounds()
	return jsonx.NewObject().Put("format", "png").Put("data", b64).
		Put("width", b.Dx()).Put("height", b.Dy()).JSON(), nil
}

func desktopWindowsList(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	wins := enumVisibleWindows()
	arr := jsonx.NewArray()
	for _, w := range wins {
		arr.Add(jsonx.NewObject().
			Put("hwnd", w.HWND).Put("title", w.Title).
			Put("x", w.X).Put("y", w.Y).Put("width", w.Width).Put("height", w.Height))
	}
	return jsonx.NewObject().Put("windows", arr).JSON(), nil
}

func desktopWindowActivate(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	hwnd := windows.HWND(args.Int("hwnd"))
	if hwnd == 0 {
		return "", fmt.Errorf("hwnd 必填")
	}
	if !isWindow(hwnd) {
		return "", fmt.Errorf("窗口不存在: %d", int(hwnd))
	}
	showWindow(hwnd, swRestore)
	setForegroundWindow(hwnd)
	return jsonx.NewObject().Put("hwnd", int(hwnd)).Put("activated", true).JSON(), nil
}

func desktopWindowScreenshot(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	hwnd := FindWindow(args.Int("hwnd"), args.Str("title"))
	if hwnd == 0 {
		return "", fmt.Errorf("未找到窗口（需提供 title 或 hwnd）")
	}
	r, ok := getWindowRect(hwnd)
	if !ok {
		return "", fmt.Errorf("获取窗口矩形失败")
	}
	img, err := captureRect(int(r.Left), int(r.Top), int(r.Right-r.Left), int(r.Bottom-r.Top))
	if err != nil {
		return "", err
	}
	if raw := args.Str("path"); raw != "" {
		// 容错：file:///x、相对路径解析到工作目录（见 ctx.ResolveForWrite）
		p, e := ctx.ResolveForWrite(raw)
		if e != nil {
			return "", e
		}
		n, e := saveImage(img, p)
		if e != nil {
			return "", e
		}
		return jsonx.NewObject().Put("path", p).Put("format", "png").Put("size", n).JSON(), nil
	}
	b64, e := captureToPNG(img)
	if e != nil {
		return "", e
	}
	return jsonx.NewObject().Put("format", "png").Put("data", b64).JSON(), nil
}

func desktopWindowMove(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	hwnd := windows.HWND(args.Int("hwnd"))
	if hwnd == 0 {
		return "", fmt.Errorf("hwnd 必填")
	}
	x, y := int32(args.Int("x")), int32(args.Int("y"))
	if !setWindowPos(hwnd, 0, x, y, 0, 0, swpNoZOrder|swpNoSize|swpShowWindow) {
		return "", fmt.Errorf("移动窗口失败")
	}
	return jsonx.NewObject().Put("hwnd", int(hwnd)).Put("x", int(x)).Put("y", int(y)).Put("moved", true).JSON(), nil
}

func desktopWindowResize(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	hwnd := windows.HWND(args.Int("hwnd"))
	if hwnd == 0 {
		return "", fmt.Errorf("hwnd 必填")
	}
	w, h := int32(args.Int("width")), int32(args.Int("height"))
	if !setWindowPos(hwnd, 0, 0, 0, w, h, swpNoZOrder|swpNoSize|swpShowWindow) {
		return "", fmt.Errorf("缩放窗口失败")
	}
	return jsonx.NewObject().Put("hwnd", int(hwnd)).Put("width", int(w)).Put("height", int(h)).Put("resized", true).JSON(), nil
}

func desktopWindowInfo(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	hwnd := windows.HWND(args.Int("hwnd"))
	if hwnd == 0 {
		return "", fmt.Errorf("hwnd 必填")
	}
	r, _ := getWindowRect(hwnd)
	c, _ := getClientRect(hwnd)
	pid := getWindowThreadProcessId(hwnd)
	out := jsonx.NewObject().
		Put("hwnd", int(hwnd)).
		Put("title", getWindowText(hwnd)).
		Put("visible", isWindowVisible(hwnd)).
		Put("class_name", getClassName(hwnd)).
		Put("process_id", int(pid))
	winfo := jsonx.NewObject().
		Put("x", int(r.Left)).Put("y", int(r.Top)).
		Put("width", int(r.Right-r.Left)).Put("height", int(r.Bottom-r.Top))
	out.Put("window", winfo)
	cin := jsonx.NewObject().
		Put("x", int(c.Left)).Put("y", int(c.Top)).
		Put("width", int(c.Right-c.Left)).Put("height", int(c.Bottom-c.Top))
	out.Put("client", cin)
	return out.JSON(), nil
}

func desktopMouse(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	action := args.Str("action")
	if action == "" {
		return "", fmt.Errorf("action 必填")
	}
	switch action {
	case "position":
		x, y := getCursorPos()
		return jsonx.NewObject().Put("x", x).Put("y", y).JSON(), nil
	case "move", "hover":
		setCursor(args.Int("x"), args.Int("y"))
		return jsonx.NewObject().Put("x", args.Int("x")).Put("y", args.Int("y")).Put("moved", true).JSON(), nil
	case "click", "double_click":
		setCursor(args.Int("x"), args.Int("y"))
		button := args.StrOr("button", "left")
		sendMouseClick(button)
		if action == "double_click" {
			sendMouseClick(button)
		}
		return jsonx.NewObject().Put("action", action).Put("button", button).Put("done", true).JSON(), nil
	case "scroll":
		setCursor(args.Int("x"), args.Int("y"))
		direction := args.StrOr("direction", "down")
		amount := args.IntOr("amount", 3) * 120
		delta := amount
		if direction == "down" {
			delta = -amount
		}
		mouseEvent(mouseEventFWheel, 0, 0, int32(delta))
		return jsonx.NewObject().Put("action", "scroll").Put("direction", direction).Put("amount", args.IntOr("amount", 3)).Put("done", true).JSON(), nil
	default:
		return "", fmt.Errorf("未知 action: %s", action)
	}
}

func desktopMouseDrag(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	sx, sy := args.Int("start_x"), args.Int("start_y")
	ex, ey := args.Int("end_x"), args.Int("end_y")
	setCursor(sx, sy)
	mouseEvent(mouseEventFLeftDown, 0, 0, 0)
	setCursor(ex, ey)
	mouseEvent(mouseEventFLeftUp, 0, 0, 0)
	return jsonx.NewObject().Put("start", jsonx.NewObject().Put("x", sx).Put("y", sy)).
		Put("end", jsonx.NewObject().Put("x", ex).Put("y", ey)).Put("done", true).JSON(), nil
}

func desktopInput(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	mode := args.Str("mode")
	if mode == "" {
		return "", fmt.Errorf("mode 必填")
	}
	hwnd := windows.HWND(args.Int("hwnd"))
	if hwnd == 0 {
		return "", fmt.Errorf("hwnd 必填")
	}
	showWindow(hwnd, swRestore)
	setForegroundWindow(hwnd)
	if mode == "hotkey" {
		for _, k := range args.StrList("keys") {
			sendKeyCombo(k)
		}
		return jsonx.NewObject().Put("mode", "hotkey").Put("done", true).JSON(), nil
	}
	text := args.Str("text")
	if text == "" {
		return "", fmt.Errorf("mode=type 时 text 必填")
	}
	if len([]rune(text)) > 500 {
		if _, err := setClipboardText(text); err != nil {
			return "", err
		}
		sendKeyCombo("ctrl+v")
	} else {
		sendUnicodeText(text)
	}
	if send := args.StrOr("send", "enter"); send != "none" {
		sendKeyCombo(send)
	}
	return jsonx.NewObject().Put("mode", "type").Put("text", text).Put("send", args.StrOr("send", "enter")).Put("done", true).JSON(), nil
}

// sendKeyCombo 发送一个组合键串，如 "ctrl+s" / "enter" / "ctrl+enter"。
func sendKeyCombo(combo string) {
	names := map[string]uint16{
		"ctrl": vkControl, "control": vkControl, "alt": vkMenu,
		"shift": vkShift, "enter": vkReturn, "return": vkReturn,
		"tab": vkTab, "escape": vkEscape, "esc": vkEscape,
		"backspace": vkBack, "delete": vkDelete,
		"up": vkUp, "down": vkDown, "left": vkLeft, "right": vkRight,
		"space": vkSpace, "home": vkHome, "end": vkEnd,
		"a": vkA, "c": vkC, "v": vkV, "x": vkX, "z": vkZ, "s": vkS,
	}
	var mods, mains []string
	for _, p := range splitKeyCombo(combo) {
		if _, ok := map[string]bool{"ctrl": true, "control": true, "alt": true, "shift": true}[p]; ok {
			mods = append(mods, p)
		} else {
			mains = append(mains, p)
		}
	}
	for _, m := range mods {
		keyboardVk(names[m], false)
	}
	for _, m := range mains {
		if vk, ok := names[m]; ok {
			keyboardVk(vk, false)
			keyboardVk(vk, true)
		}
	}
	for i := len(mods) - 1; i >= 0; i-- {
		keyboardVk(names[mods[i]], true)
	}
}

func splitKeyCombo(s string) []string {
	var out []string
	cur := ""
	for _, r := range s {
		if r == '+' {
			if cur != "" {
				out = append(out, cur)
				cur = ""
			}
			continue
		}
		cur += string(r)
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

func desktopClipboardClean(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	if err := clearClipboard(); err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("cleared", true).JSON(), nil
}

func desktopClipboardWrite(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	text := args.Str("text")
	if text == "" {
		return "", fmt.Errorf("text 必填")
	}
	n, err := setClipboardText(text)
	if err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("written_chars", n).JSON(), nil
}
