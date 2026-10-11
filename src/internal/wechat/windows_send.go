//go:build windows

package wechat

import (
	"encoding/binary"
	"fmt"
	"image"
	"strings"
	"time"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 发送链路：置前窗口 → 焦点落进输入框 → 剪贴板粘贴 → 校验落字 → Enter。
//
// 与 windows_companion.go（读取链路：截屏 + OCR）分开成两个文件，只因为两侧的失败模式
// 与真机调参节奏完全不同：读取偏「图能不能被认出来」，发送偏「键盘事件到底进了哪个窗口」。
//
// 这一整条链路的硬约束是**绝不盲发**：微信窗口没被确认置前就返回错误，而不是把 Ctrl+V/Enter
// 打进用户当时正在看的任意窗口（那既是「回复发不出去」，也是把客户回复粘进别人窗口的事故源）。

// winPoint 屏幕坐标点（POINT）；x/sys/windows 未导出该类型，本地声明。
type winPoint struct{ X, Y int32 }

// Send 把 text 发到微信当前激活的会话：置前窗口 → 焦点落进输入框 → 剪贴板粘贴 → 校验落字 → Enter。
//
// 为什么不是「SetForegroundWindow + Ctrl+V + Enter」三行就够（2026-09-30 真机返工的结论）：
//   - SetForegroundWindow 会被前台锁**静默拒绝**：服务进程既不是前台进程、也不持有最近一次输入事件，
//     系统只是闪一下任务栏图标。此时 Ctrl+V/Enter 会落进用户当时看着的任意窗口 ——
//     既是「回复发不出去」，也是把客户回复粘进别人窗口的事故源。所以这里必须**回读
//     GetForegroundWindow 校验**，失败走 AttachThreadInput 兜底，仍失败就报错返回、绝不盲发。
//   - 窗口置前 ≠ 输入框拿到键盘焦点（焦点可能还在左侧会话列表/搜索框）。补一次输入框内的点击，
//     把键盘焦点真正交到输入框，否则粘进去的是别处的输入框。
//   - 粘贴是**异步**的：Ctrl+V 之后立刻 Enter，长文本（整张乘法表）会赶在文本插入前就把回车送进去。
//     所以插入后留稳定期，并用「窗口像素变化」确认文本确实落进输入框；没落进就重来一次，
//     而不是把回车打出去（发空消息 / 只发前半句）。
//
// 返回 nil 只代表「键盘输入已注入到已确认置前的微信窗口」；是否真的送达由 verifySentInChat
// 另行核对并记日志（不据此改判成败：误报失败会让模型重发一遍，比漏报更糟）。
func (w *windowsCompanion) Send(peerID, text string) error {
	if !w.cfg.AutoSend {
		return fmt.Errorf("autoSend 已关闭，跳过发送（peer=%s）", peerID)
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return fmt.Errorf("回复正文为空，跳过发送（peer=%s）", peerID)
	}
	hwnd := w.findWeChatWindow()
	if hwnd == 0 {
		return fmt.Errorf("未找到微信主窗口，无法发送")
	}
	if w.cfg.DryRun {
		w.recordSent(peerID, text, true, "dryRun")
		w.logInfof("[send] dryRun 记账不发送 peer=%s 字数=%d", peerID, utf8.RuneCountInString(text))
		return nil
	}
	var lastErr error
	for attempt := 1; attempt <= sendAttempts; attempt++ {
		lastErr = w.sendOnce(hwnd, text)
		if lastErr == nil {
			w.recordSent(peerID, text, false, "ok")
			return nil
		}
		w.logWarnf("[send] 第 %d/%d 次发送未成功: %v", attempt, sendAttempts, lastErr)
		if attempt < sendAttempts {
			time.Sleep(sendRetryGap)
		}
	}
	return fmt.Errorf("发送失败（已重试 %d 次）: %w", sendAttempts, lastErr)
}

// recordSent 登记一条发送记录（供 History 上下文与 isOurOwnText 自我回读过滤用）。
func (w *windowsCompanion) recordSent(peerID, text string, dryRun bool, note string) {
	w.mu.Lock()
	w.sent = append(w.sent, SentRecord{PeerID: peerID, Text: text, TS: now().UnixMilli(), DryRun: dryRun})
	w.mu.Unlock()
	if note != "dryRun" {
		w.logInfof("[send] 已发送 peer=%s 字数=%d pending=%d", peerID, utf8.RuneCountInString(text), w.sentCount())
	}
}

func (w *windowsCompanion) sentCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.sent)
}

// sendOnce 一次完整的发送尝试。任一步不成立即返回错误，由调用方决定是否重试。
func (w *windowsCompanion) sendOnce(hwnd windows.HWND, text string) error {
	if err := w.activateWindow(hwnd); err != nil {
		return err
	}
	// 落字校验的基线：连拍两张闲置窗口。两者的差就是「无输入时的自噪声」（光标闪烁/动画），
	// 用自噪声 + 固定余量作阈值，比拍脑袋定一个像素数稳（短回复只改几十个采样点，
	// 而闪烁的光标本身就能改十几个，固定阈值要麽误判落字、要麽把短回复判成没落字）。
	noise, refImg := w.caretNoise(hwnd)
	if err := w.clickInputArea(hwnd); err != nil {
		return err
	}
	// 粘贴前的最后一道闸：焦点必须真的在微信窗口树里。
	// 少了这一步，一旦点击点算错（DPI 虚拟化、窗口挪位、Qt 层级变化），Ctrl+V 会直接
	// 粘进用户当时正在用的窗口 —— 那比「发不出去」严重得多。只有在**确认**焦点在别处时才拦。
	if ok, detail := w.focusIsInside(hwnd); !ok {
		return fmt.Errorf("点击输入框后键盘焦点不在微信内（%s）——已放弃本次发送，避免把回复粘进其他窗口", detail)
	} else {
		w.logInfof("[send] 焦点校验通过（%s）", detail)
	}
	if err := w.setClipboard(text); err != nil {
		return fmt.Errorf("写入剪贴板失败: %w", err)
	}
	time.Sleep(sendPasteDelay)
	w.tapKey(windows.VK_CONTROL, 'V') // Ctrl+V
	time.Sleep(sendSettleDelay)
	if refImg != nil {
		if after, err := w.captureHWND(hwnd); err == nil {
			changed := pixelsChanged(refImg, after)
			if changed <= noise+sendMinChangedPixels {
				return fmt.Errorf("粘贴未落进输入框（像素变化 %d ≤ 自噪声 %d+%d，焦点或剪贴板可能被占用）",
					changed, noise, sendMinChangedPixels)
			}
			w.logInfof("[send] 粘贴已落字（像素变化 %d > 阈值 %d）", changed, noise+sendMinChangedPixels)
		}
	}
	time.Sleep(sendEnterDelay)
	w.tapKey(0, windows.VK_RETURN) // Enter（无修饰键）
	time.Sleep(sendVerifyDelay)
	w.verifySentInChat(hwnd, text)
	return nil
}

// caretNoise 连拍两张图，返回（自噪声像素数, 第二张图）。第二张图作为「粘贴前基线」。
// 截图失败时返回 (0, nil)，调用方跳过落字校验（宁可不校验，也不误报失败）。
func (w *windowsCompanion) caretNoise(hwnd windows.HWND) (int, image.Image) {
	first, err := w.captureHWND(hwnd)
	if err != nil {
		return 0, nil
	}
	time.Sleep(sendNoiseGap)
	second, err := w.captureHWND(hwnd)
	if err != nil {
		return 0, nil
	}
	return pixelsChanged(first, second), second
}

// pixelsChanged 两张同尺寸截屏中明显不同的采样点数量（x/y 各隔 2 点采样，够快也够敏）。
func pixelsChanged(a, b image.Image) int {
	ab, bb := a.Bounds(), b.Bounds()
	if ab.Dx() != bb.Dx() || ab.Dy() != bb.Dy() {
		return 1 << 30 // 尺寸都变了：视为「变化极大」，不阻断发送
	}
	changed := 0
	for y := ab.Min.Y; y < ab.Max.Y; y += 2 {
		for x := ab.Min.X; x < ab.Max.X; x += 2 {
			r1, g1, b1, _ := a.At(x, y).RGBA()
			r2, g2, b2, _ := b.At(x, y).RGBA()
			// 各通道 8 位差 >8 才算不同：抗渲染抖动/亚像素抗锯齿噪声。
			if absDiff16(r1, r2) > 0x0808 || absDiff16(g1, g2) > 0x0808 || absDiff16(b1, b2) > 0x0808 {
				changed++
			}
		}
	}
	return changed
}

func absDiff16(a, b uint32) uint32 {
	if a > b {
		return a - b
	}
	return b - a
}

// verifySentInChat 终验：重新截聊天区 OCR，看刚发出去的文本是否真的出现在气泡里。
// 只记日志（INFO 命中 / WARN 未命中）：这条结论不参与成败判定，见 Send 的注释。
func (w *windowsCompanion) verifySentInChat(hwnd windows.HWND, text string) {
	chat, err := w.captureChatArea(hwnd)
	if err != nil {
		w.logWarnf("[send] 终验跳过：截屏失败 %v", err)
		return
	}
	lines, err := w.ocrLines(adaptiveBinarizeGray(asRGBA(chat), ocrUpscale, ocrAdaptiveWindow, ocrAdaptiveC))
	if err != nil {
		w.logWarnf("[send] 终验跳过：OCR 失败 %v", err)
		return
	}
	var sb strings.Builder
	for _, l := range lines {
		sb.WriteString(l.Text)
	}
	if ocrContainsText(sb.String(), text) {
		w.logInfof("[send] 终验通过：聊天区已出现本条回复（OCR 行数=%d）", len(lines))
		return
	}
	w.logWarnf("[send] 终验未命中：聊天区 OCR 里没找到刚发出的文本（行数=%d）——可能没发出去，或 OCR 未认出该气泡", len(lines))
}

// ocrContainsText 判断聊天区 OCR 全文里是否含 sent 的「可识别主体」。
// 两边都去掉全部空白后比对：气泡换行/OCR 空格插入都会打断原串，
// 因此用「前 6 字 + 后 6 字任一命中」这种粗判（终验只记日志，粗判足够，不怕误报）。
func ocrContainsText(ocrAll, sent string) bool {
	got := stripAllSpace(ocrAll)
	want := stripAllSpace(sent)
	if len([]rune(got)) == 0 || len([]rune(want)) == 0 {
		return false
	}
	head := firstRunes(want, 6)
	tail := lastRunes(want, 6)
	if head != "" && strings.Contains(got, head) {
		return true
	}
	return tail != "" && strings.Contains(got, tail)
}

func firstRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func lastRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}

// guiThreadInfo GUITHREADINFO（GetGUIThreadInfo 用）；x/sys/windows 未导出，本地声明。
// 64 位布局：cbSize(4) + flags(4) + 6×HWND(8) + RECT(16) = 72 字节。
type guiThreadInfo struct {
	cbSize        uint32
	flags         uint32
	hwndActive    windows.HWND
	hwndFocus     windows.HWND
	hwndCapture   windows.HWND
	hwndMenuOwner windows.HWND
	hwndMoveSize  windows.HWND
	hwndCaret     windows.HWND
	rcCaret       windows.Rect
}

// focusIsInside 键盘焦点是否落在微信这棵窗口树里；返回 (是否放行, 说明)。
//
// 判据用 GetGUIThreadInfo(0)（0＝前台线程）拿 hwndFocus，退化时取 hwndActive，
// 再比对 GetAncestor(GA_ROOT) / IsChild。
//
// 取不到焦点窗口时**放行**（返回 true）——Qt 并非总是设置焦点 hwnd，若把「未知」也判失败，
// 这条闸会让整条自动回复永久失效。宁可偶尔漏判，由后面的「粘贴是否落字」像素校验兜底。
func (w *windowsCompanion) focusIsInside(hwnd windows.HWND) (bool, string) {
	user32 := windows.NewLazySystemDLL("user32.dll")
	var gui guiThreadInfo
	gui.cbSize = uint32(unsafe.Sizeof(gui))
	if r, _, _ := user32.NewProc("GetGUIThreadInfo").Call(0, uintptr(unsafe.Pointer(&gui))); r == 0 {
		return true, "GetGUIThreadInfo 失败，跳过焦点校验"
	}
	f := gui.hwndFocus
	if f == 0 {
		f = gui.hwndActive
	}
	if f == 0 {
		return true, "焦点窗口未知（Qt 未设置），跳过焦点校验"
	}
	if f == hwnd {
		return true, fmt.Sprintf("焦点 0x%x 即微信主窗口", uintptr(f))
	}
	root, _, _ := user32.NewProc("GetAncestor").Call(uintptr(f), gaRoot)
	isChild, _, _ := user32.NewProc("IsChild").Call(uintptr(hwnd), uintptr(f))
	if windows.HWND(root) == hwnd || isChild != 0 {
		return true, fmt.Sprintf("焦点 0x%x 在微信窗口树内", uintptr(f))
	}
	var cls [128]uint16
	n, _, _ := user32.NewProc("GetClassNameW").Call(uintptr(f), uintptr(unsafe.Pointer(&cls[0])), 128)
	return false, fmt.Sprintf("焦点 0x%x class=%q 不在微信窗口树内（主窗口 0x%x）",
		uintptr(f), windows.UTF16ToString(cls[:n]), uintptr(hwnd))
}

// desktopSessionUsable 桌面会话是否可交互（键盘鼠标注入能落到窗口上）。
//
// 为什么必须判：会话被锁屏、远程桌面断开、或进程跑在没有显示器的会话里时，Windows 会把
// 虚拟屏幕降到 640x480（本机实测从 1707x1067 掉到 640x480）。此时**截屏仍然正常**
// （PrintWindow 绕过了桌面合成，实测照样能 OCR 出真实聊天内容），于是读屏链路看起来
// 一切正常、模型照常调用 wechat_send_message，但 SetForegroundWindow / mouse_event /
// keybd_event 全都落不到任何窗口上 —— 症状就是「工具调用成功、消息却没发出去」。
// 这类静默失败最难排查，所以在 Status 里就拦下来并把原因讲清楚。
func desktopSessionUsable() (bool, string) {
	user32 := windows.NewLazySystemDLL("user32.dll")
	cx, _, _ := user32.NewProc("GetSystemMetrics").Call(smCXScreen)
	cy, _, _ := user32.NewProc("GetSystemMetrics").Call(smCYScreen)
	return screenUsable(int(cx), int(cy))
}

// screenUsable 纯函数判据，单独拆出来是为了能写单测（真机屏幕尺寸没法在测试里摆布）。
func screenUsable(cx, cy int) (bool, string) {
	if cx < minUsableScreenWidth || cy < minUsableScreenHeight {
		return false, fmt.Sprintf("桌面会话不可交互（虚拟屏幕 %dx%d，正常应 ≥%dx%d）："+
			"可能已锁屏、远程桌面已断开，或进程跑在没有显示器的会话里；此时键盘鼠标注入不会落到任何窗口",
			cx, cy, minUsableScreenWidth, minUsableScreenHeight)
	}
	return true, ""
}

// activateWindow 恢复（最小化时）并**真正**把微信窗口置前；返回错误时调用方必须放弃本次发送。
//
// 为什么必须回读校验：SetForegroundWindow 受「前台锁」限制——只有前台进程、或持有最近一次
// 输入事件的进程、或被前台进程显式放行的进程才能调用成功，其余调用只是闪一下任务栏图标而**静默失败**。
// 服务进程通常一条都不满足，所以失败是常态而不是异常。盲发的后果不是「发不出去」这么轻：
// 随后的 Ctrl+V/Enter 会落进用户当时正在看的任意窗口（把客户回复粘进别人的编辑器/终端）。
//
// 兜底用 AttachThreadInput 把自己挂到当前前台线程的输入队列上，再置前、再脱钩（前台锁的标准绕法）。
func (w *windowsCompanion) activateWindow(hwnd windows.HWND) error {
	user32 := windows.NewLazySystemDLL("user32.dll")
	kernel32 := windows.NewLazySystemDLL("kernel32.dll")

	if r, _, _ := user32.NewProc("IsIconic").Call(uintptr(hwnd)); r != 0 {
		user32.NewProc("ShowWindow").Call(uintptr(hwnd), swRestore)
		time.Sleep(sendActivateDelay)
	}
	user32.NewProc("SetForegroundWindow").Call(uintptr(hwnd))
	if !w.foregroundIs(hwnd) {
		setFg := user32.NewProc("SetForegroundWindow")
		getFg := user32.NewProc("GetForegroundWindow")
		attach := user32.NewProc("AttachThreadInput")
		fg, _, _ := getFg.Call()
		fgTid, _, _ := user32.NewProc("GetWindowThreadProcessId").Call(fg, 0)
		myTid, _, _ := kernel32.NewProc("GetCurrentThreadId").Call()
		if fg != 0 && fgTid != 0 && fgTid != myTid {
			attach.Call(fgTid, myTid, 1)
			setFg.Call(uintptr(hwnd))
			attach.Call(fgTid, myTid, 0)
		}
	}
	if !w.foregroundIs(hwnd) {
		return fmt.Errorf("无法把微信窗口置前（前台锁拒绝了 SetForegroundWindow；" +
			"已放弃本次发送，避免把回复粘进其他窗口）")
	}
	return nil
}

// foregroundIs 当前前台窗口是否就是该微信窗口（含 Qt 多层的根窗口比较）。
func (w *windowsCompanion) foregroundIs(hwnd windows.HWND) bool {
	user32 := windows.NewLazySystemDLL("user32.dll")
	fg, _, _ := user32.NewProc("GetForegroundWindow").Call()
	if fg == 0 {
		return false
	}
	if windows.HWND(fg) == hwnd {
		return true
	}
	root, _, _ := user32.NewProc("GetAncestor").Call(fg, gaRoot)
	return windows.HWND(root) == hwnd
}

// clickInputArea 在输入框内点一下，把键盘焦点从「会话列表/搜索框」之类的位置真正交到输入框。
//
// 置前 ≠ 输入框有焦点：用户上一次点的可能是左侧会话列表，此时键盘输入落到列表而不是输入框。
// 单点点击没有破坏性（落在气泡上只是空点一下），所以这里不做成败判定，由「粘贴是否落字」兜底。
func (w *windowsCompanion) clickInputArea(hwnd windows.HWND) error {
	user32 := windows.NewLazySystemDLL("user32.dll")
	getRect := user32.NewProc("GetWindowRect")

	// 窗口矩形要真的像主窗口才敢点：微信 4.x（Qt）最小化时会把窗口挪到屏幕外并缩成
	// 235x26（实测 rect=(-21333,-21333) 235x26，且 IsWindowVisible 仍为真、IsIconic 为真）。
	// 此时的 rect 完全不能用来定位输入框——照着它算出来的点会落到屏幕外的垃圾坐标上。
	// ShowWindow(SW_RESTORE) 之后矩形要过一小会儿才更新，所以这里轮询等它变得可用。
	var rect windows.Rect
	ok := false
	for attempt := 0; attempt < 12; attempt++ {
		if r, _, _ := getRect.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&rect))); r == 0 {
			return fmt.Errorf("GetWindowRect 失败，无法定位输入框")
		}
		if rect.Right-rect.Left >= sendMinWindowWidth && rect.Bottom-rect.Top >= sendMinWindowHeight {
			ok = true
			break
		}
		time.Sleep(sendRectWait)
	}
	if !ok {
		return fmt.Errorf("微信窗口尺寸异常（%d x %d，正常应 ≥%d x %d；窗口最小化时 Qt 会把它挪到屏幕外），"+
			"放弃发送以免把键盘输入打到别处", rect.Right-rect.Left, rect.Bottom-rect.Top,
			sendMinWindowWidth, sendMinWindowHeight)
	}
	width := float64(rect.Right - rect.Left)
	height := float64(rect.Bottom - rect.Top)
	x := int(float64(rect.Left) + width*sendInputXRatio)
	y := int(float64(rect.Top) + height*sendInputYRatio)
	w.logInfof("[send] 点击输入框 (%d,%d) 窗口=%v", x, y, rect)

	// 记下并还原用户原本的光标位置：自动化不该把用户的鼠标搬走。
	var prev winPoint
	user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&prev)))
	user32.NewProc("SetCursorPos").Call(uintptr(x), uintptr(y))
	time.Sleep(sendClickGap)
	user32.NewProc("mouse_event").Call(mouseEventLeftDown, 0, 0, 0, 0)
	time.Sleep(sendClickGap)
	user32.NewProc("mouse_event").Call(mouseEventLeftUp, 0, 0, 0, 0)
	time.Sleep(sendClickGap)
	user32.NewProc("SetCursorPos").Call(uintptr(prev.X), uintptr(prev.Y))
	return nil
}

// tapKey 按一次键（mod 非 0 时先按下修饰键）。vk 为 0 表示只按 vk2。
func (w *windowsCompanion) tapKey(mod, vk byte) {
	keybd := windows.NewLazySystemDLL("user32.dll").NewProc("keybd_event")
	down := func(v byte) {
		keybd.Call(uintptr(v), 0, 0, 0)
		time.Sleep(sendKeyGap)
	}
	up := func(v byte) {
		keybd.Call(uintptr(v), 0, keyEventFKeyUp, 0)
		time.Sleep(sendKeyGap)
	}
	if mod != 0 {
		down(mod)
	}
	down(vk)
	up(vk)
	if mod != 0 {
		up(mod)
	}
}

// setClipboard 把文本写入系统剪贴板（UTF-16）。
// golang.org/x/sys/windows 不包 clipboard 函数，这里用 LazyProc 直接调 user32/kernel32。
//
// CloseClipboard 必须走 defer：剪贴板是**全局单例**，一次未关闭的 OpenClipboard 会让本进程
// 之后所有 OpenClipboard 都失败（错误分支原先直接 return，就把整条发送链路永久锁死了）。
func (w *windowsCompanion) setClipboard(text string) error {
	user32 := windows.NewLazySystemDLL("user32.dll")
	kernel32 := windows.NewLazySystemDLL("kernel32.dll")

	openClip := user32.NewProc("OpenClipboard")
	closeClip := user32.NewProc("CloseClipboard")
	emptyClip := user32.NewProc("EmptyClipboard")
	setData := user32.NewProc("SetClipboardData")
	globalAlloc := kernel32.NewProc("GlobalAlloc")
	globalLock := kernel32.NewProc("GlobalLock")
	globalUnlock := kernel32.NewProc("GlobalUnlock")
	globalFree := kernel32.NewProc("GlobalFree")

	// OpenClipboard 可能被别的进程（输入法、剪贴板历史工具）短暂占用，重试几次再放弃。
	var opened uintptr
	for attempt := 0; attempt < 3; attempt++ {
		if r, _, _ := openClip.Call(0); r != 0 {
			opened = r
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
	if opened == 0 {
		return fmt.Errorf("OpenClipboard 失败（剪贴板被其他进程占用）")
	}
	defer closeClip.Call()

	// GMEM_MOVEABLE = 0x0002
	h, _, allocErr := globalAlloc.Call(0x0002, uintptr(len(text)*2+2))
	if h == 0 {
		return fmt.Errorf("GlobalAlloc 失败: %v", allocErr)
	}
	defer func() {
		// 仅当未成功写入剪贴板时才需回收句柄（成功写入后句柄归系统所有）。
		if h != 0 {
			globalFree.Call(h)
		}
	}()

	data, err := windows.UTF16FromString(text)
	if err != nil {
		return err
	}
	buf := make([]byte, len(data)*2)
	for i, v := range data {
		binary.LittleEndian.PutUint16(buf[i*2:], v)
	}

	p, _, lockErr := globalLock.Call(h)
	if p == 0 {
		return fmt.Errorf("GlobalLock 失败: %v", lockErr)
	}
	// 注意：go vet 会在此处报 "possible misuse of unsafe.Pointer"（误报）。
	// p 是 GlobalLock 返回的合法内存句柄指针，仅在本函数内即时使用，不会被 GC 移动，
	// 属于 Windows 互操作的惯用写法。go build 通过，仅 vet 警告。
	copy((*[1 << 28]byte)(unsafe.Pointer(p))[:len(buf):len(buf)], buf)
	globalUnlock.Call(h)

	emptyClip.Call()
	r, _, setErr := setData.Call(cfUnicodeText, h)
	if r == 0 {
		return fmt.Errorf("SetClipboardData 失败: %v", setErr)
	}
	h = 0 // 句柄已移交剪贴板，defer 不再回收。
	return nil
}

// 发送链路的时间与几何参数。
//
// 几何（sendInputXRatio/YRatio）：微信 4.x 聊天区在右侧 60%，输入框在聊天区下方。
// 真机实测窗口约 1023x620 时，输入框文字区约在 y∈[0.82,0.94]H、底部图标工具栏在 0.94H 以下。
// 取 0.86H 是**刻意偏上**：万一落到最后一条气泡上只是空点一下（无副作用），
// 而落到工具栏上可能打开表情面板把随后的粘贴吃掉。日志会打印实际点击点，便于按机器微调。
//
// 时间（各 *Delay）：粘贴是异步的，键盘事件返回 ≠ 文本已插入；长文本（整张乘法表）
// 需要明显更长的稳定期，否则回车会赶在文本落进输入框之前发出去。
const (
	sendInputXRatio = 0.60
	sendInputYRatio = 0.86

	// sendAttempts 一次 Send 内的最大尝试次数（含首次）。
	sendAttempts = 2

	sendActivateDelay    = 120 * time.Millisecond // ShowWindow(SW_RESTORE) 后等窗口真正展开
	sendClickGap         = 40 * time.Millisecond  // 点击三段（移入/按下/抬起）之间的间隔
	sendPasteDelay       = 150 * time.Millisecond // 剪贴板写入到 Ctrl+V 之间
	sendSettleDelay      = 320 * time.Millisecond // Ctrl+V 到「校验是否落字」之间
	sendEnterDelay       = 130 * time.Millisecond // 校验通过到 Enter 之间
	sendVerifyDelay      = 600 * time.Millisecond // Enter 到终验截屏之间
	sendRetryGap         = 400 * time.Millisecond // 两次尝试之间
	sendNoiseGap         = 300 * time.Millisecond // 自噪声连拍的间隔（要跨过一次光标闪烁相位）
	sendKeyGap           = 22 * time.Millisecond  // 一次按键的按下/抬起间隔
	sendRectWait         = 60 * time.Millisecond  // 等窗口矩形从「最小化态」恢复成可用尺寸
	sendMinChangedPixels = 40                     // 判「粘贴落字」的固定余量，叠加在自噪声之上

	// sendMinWindowWidth/Height 判定「矩形真的像主窗口」的最小尺寸。
	// 最小化的微信 4.x 实测是 235x26（挪到屏幕外），主窗口在 96 DPI 下约 1023x620。
	sendMinWindowWidth  = 400
	sendMinWindowHeight = 300

	// smCXScreen/smCYScreen SM_CXSCREEN / SM_CYSCREEN：DPI 不感知进程拿到的是逻辑尺寸，
	// 用它判断「桌面会话是否还在」足够（断连时会塌到 640x480 这种默认值）。
	smCXScreen = 0
	smCYScreen = 1
	// minUsableScreenWidth/Height 虚拟屏幕低于此值就认为会话不可交互。
	// 现实里没有比 800x600 更小的可用桌面，640x480 是「会话断连/无显示器」的固定特征。
	minUsableScreenWidth  = 800
	minUsableScreenHeight = 600

	swRestore          = 9      // SW_RESTORE
	gaRoot             = 2      // GA_ROOT
	mouseEventLeftDown = 0x0002 // MOUSEEVENTF_LEFTDOWN
	mouseEventLeftUp   = 0x0004 // MOUSEEVENTF_LEFTUP
	cfUnicodeText      = 13     // CF_UNICODETEXT
	keyEventFKeyUp     = 0x0002 // KEYEVENTF_KEYUP
)
