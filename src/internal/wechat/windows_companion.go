//go:build windows

package wechat

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/subproc"
)

// windowsCompanion 微信桌面机 companion：截屏(GDI) + WinRT OCR + UI 自动化发送。
//
// 读取口径（v1）：
//   - 截屏用 CreateDIBSection 直读像素（不经 GetDIBits，后者在本机有 ~20% 瞬时失败）；
//     内容取 PrintWindow(PW_RENDERFULLCONTENT)，失败退回 BitBlt。
//   - OCR 返回每行的归一化坐标；`markBubbleOwner` 按气泡底色（我方=绿底）标出每行归属，
//     `pickCustomerMessage` 只保留「对方气泡 + 非时间戳/系统提示」的最后一行作为客户最新消息，
//     避免会话列表/输入区/我方气泡混入（几何判据与理由见 windows_layout.go）。
//   - 新消息判定 = 该行文本相对上轮发生变化；未变化视为无新消息（防每轮误触发画布）。
//   - 未做「按会话锚定」：多客户共用 PeerID（wechat-customer），即只跟踪当前打开的会话。
//   - 发送用"置前窗口 + 剪贴板粘贴 + Enter"，输入焦点落在微信当前激活的输入框；若窗口未停在
//     目标会话，需自行切到对应会话（v1 未实现切会话，默认发往当前激活会话）。
//   - 这些部分无法在 CI 验证，仅在装有微信桌面端的 Windows 上实跑调参。
type windowsCompanion struct {
	cfg         Config
	log         *common.Log
	mu          sync.Mutex
	weChatClass string
	lastTS      int64
	lastContent string // 上次「时间标签+正文」去重键：未变化 = 无新消息（防每轮误触发）
	sent        []SentRecord
}

// NewWindowsCompanion 构造截屏+OCR+UI 自动化 companion。
func NewWindowsCompanion(cfg Config) *windowsCompanion {
	return &windowsCompanion{
		cfg:         cfg.withDefaults(),
		log:         common.LogOf("WeChatSend"),
		weChatClass: "WeChatMainWndForPC",
	}
}

// logInfof/logWarnf 空接收者兜底：单测里 struct 字面量构造（不经 NewWindowsCompanion）时 log 为 nil。
func (w *windowsCompanion) logInfof(format string, args ...any) {
	if w.log != nil {
		w.log.Infof(format, args...)
	}
}

func (w *windowsCompanion) logWarnf(format string, args ...any) {
	if w.log != nil {
		w.log.Warnf(format, args...)
	}
}

// weChatWindowClasses 已知微信主窗口类名候选集：
//   - WeChatMainWndForPC：微信 3.x（Win32 原生）
//   - Qt51514QWindowIcon：微信 4.x（Qt 界面，实测主窗口类名；窗口标题为「微信」）
//   - mmui::MainWindow：微信 4.0 部分版本（mmui 框架）
var weChatWindowClasses = map[string]bool{
	"WeChatMainWndForPC": true,
	"Qt51514QWindowIcon": true,
	"mmui::MainWindow":   true,
}

// Status 微信主窗口是否可见且可用作读屏目标。
//
// 为什么把「最小化」也算未就绪：微信 4.x（Qt）最小化时会把窗口挪到屏幕外并缩成 235x26
// （实测 rect=(-21333,-21333) 235x26），此时 IsWindowVisible 仍为真，但它既不是用户
// 正在看的会话、截图也只剩那 235x26 —— 继续按 3s 轮询只会白跑 OCR（还有把这块垃圾
// 图当成聊天区的风险）。所以显式报未就绪，让上层日志里能直接看到原因。
func (w *windowsCompanion) Status() (bool, string, error) {
	hwnd := w.findWeChatWindow()
	if hwnd == 0 {
		return false, "未找到微信主窗口（类名 " + w.weChatClass + "）", nil
	}
	if r, _, _ := windows.NewLazySystemDLL("user32.dll").NewProc("IsIconic").Call(uintptr(hwnd)); r != 0 {
		return false, "微信窗口已最小化（Qt 会把它挪到屏幕外）——请恢复微信窗口后自动回复才能工作", nil
	}
	// 会话断连（锁屏/远程桌面断开）时虚拟屏幕会塌到 640x480，此时读屏仍能出内容、
	// 但键盘鼠标注入全部失效 → 「调用了发送工具却什么都没发出去」。见 desktopSessionUsable 注释。
	if ok, why := desktopSessionUsable(); !ok {
		return false, why, nil
	}
	return true, "wechat window found", nil
}

// ReadNew 截屏 → 裁到聊天区 → 预处理 → OCR → 取最新客户消息（仅对方气泡）。
//
// 预处理只用一条通道：双线性放大 3 倍 + **自适应**二值化。真机实测（同一张聊天区裁剪图，
// 2026-09-30，微信 4.x 614x452）：
//
//	处理方式            → WinRT OCR 结果
//	原图                → 0 行
//	双线性3x（不二值）    → 0 行
//	双线性3x + 硬二值@160 → 只有上面两条「你好」；最底下那条（最新消息）被整条漏掉，且时间戳消失
//	双线性3x + 自适应w31c10 → 「你好」×3 + 「16：13」全部命中，坐标正确
//
// 即硬阈值会把「比背景稍深一点点」的浅灰文字（浅灰时间戳、以及贴着输入框的末条气泡）
// 一起判成背景。自适应按局部背景浮动出阈值，正文与时间戳在同一次 OCR 里就都拿到了，
// 因此不再需要第二条通道（每次 OCR ≈1.3s，单通道也把轮询耗时砍半）。
func (w *windowsCompanion) ReadNew(sinceTS int64) ([]Message, error) {
	hwnd := w.findWeChatWindow()
	if hwnd == 0 {
		return nil, fmt.Errorf("未找到微信主窗口")
	}
	chat, err := w.captureChatArea(hwnd)
	if err != nil {
		return nil, fmt.Errorf("截屏失败: %w", err)
	}
	lines, err := w.ocrLines(adaptiveBinarizeGray(asRGBA(chat), ocrUpscale, ocrAdaptiveWindow, ocrAdaptiveC))
	if err != nil {
		return nil, fmt.Errorf("OCR 失败: %w", err)
	}
	// 先用彩色裁剪图（不是二值化图）标出每行属于谁的泡泡：我方绿底气泡必须排除，
	// 否则我方长回复会被当成客户新消息，模型就会去回复自己上一条回复里的文字碎片。
	markBubbleOwner(lines, chat)
	text, top := pickCustomerMessage(lines)
	if text == "" {
		return nil, nil
	}
	if w.isOurOwnText(text) {
		return nil, nil // 我方已发出的回复（OCR 回读）不算客户新消息
	}
	// 去重键 = 就近时间标签 + 正文。时间标签（如「16:13」）必不可少：微信号召式问候常重复，
	// 实测客户连发两条「你好」，纯按正文去重会吞掉第二条（第一条 15:56、第二条 16:13 是两条独立消息）。
	// 取不到标签时退化为按正文去重——同一内容在窗口未变化时不会重复触发
	// （否则 ts 每轮都是 now、ID 恒新，adapter 会被每轮轮询误触发一次画布运行）。
	key := timeLabelAbove(lines, top) + "\x00" + text
	w.mu.Lock()
	if key == w.lastContent {
		w.mu.Unlock()
		return nil, nil
	}
	w.lastContent = key
	w.mu.Unlock()
	ts := now().UnixMilli()
	w.mu.Lock()
	if ts <= w.lastTS {
		ts = w.lastTS + 1
	}
	w.lastTS = ts
	w.mu.Unlock()
	if ts <= sinceTS {
		return nil, nil
	}
	msg := Message{
		ID:       fmt.Sprintf("wx-%d-%s", ts, shortHash(key)),
		PeerID:   "wechat-customer", // v1 未做会话锚定，多客户共用
		PeerName: "微信客户",
		Content:  text,
		TS:       ts,
		IsGroup:  false,
	}
	return []Message{msg}, nil
}

// History 返回本 companion 已发送过的记录（mock 同口径）。
func (w *windowsCompanion) History(peerID string, n int) ([]Message, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]Message, 0)
	for _, s := range w.sent {
		if s.PeerID == peerID {
			out = append(out, Message{ID: "sent-" + s.PeerID, PeerID: s.PeerID, Content: s.Text, TS: s.TS})
		}
	}
	if n > 0 && len(out) > n {
		out = out[len(out)-n:]
	}
	return out, nil
}

// ───────────────────────────── Win32 实现细节 ─────────────────────────────

func (w *windowsCompanion) findWeChatWindow() windows.HWND {
	user32 := windows.NewLazySystemDLL("user32.dll")
	getName := user32.NewProc("GetClassNameW")
	getTitle := user32.NewProc("GetWindowTextW")
	isVisible := user32.NewProc("IsWindowVisible")
	getRect := user32.NewProc("GetWindowRect")
	enum := user32.NewProc("EnumWindows")

	// 收集**全部**候选再挑，而不是碰到第一个就返回：微信 4.x 会另外挂着同类的离屏辅助窗口
	// （实测最小化态 rect=(-21333,-21333) 235x26，类名同为 Qt51514QWindowIcon），
	// 「先到先得」会把这类窗口当成主窗口 —— 对它截图只能拿到 235x26，置前/输入框坐标也全是垃圾。
	// 所以按「像不像主窗口」打分：尺寸达标的优先，同档比面积。
	//
	// 两轮匹配：先按已知类名候选集（精确），都未命中再按窗口标题兜底（新版微信标题恒为「微信」），
	// 兼容未来 Qt 类名后缀变化（Qt51514QWindowIcon 的数字随 Qt 版本变）。
	var byClass, byTitle windows.HWND
	classArea, titleArea := -1, -1
	cb := func(hwnd windows.HWND, lparam uintptr) uintptr {
		if r, _, _ := isVisible.Call(uintptr(hwnd)); r == 0 {
			return 1
		}
		var buf [256]uint16
		getName.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		cls := windows.UTF16ToString(buf[:])
		var rect windows.Rect
		getRect.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&rect)))
		area := windowArea(rect)
		if weChatWindowClasses[cls] {
			if betterWeChatWindow(area, classArea) {
				byClass, classArea = hwnd, area
			}
			return 1
		}
		if cls != "" {
			var tb [256]uint16
			getTitle.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&tb[0])), uintptr(len(tb)))
			if windows.UTF16ToString(tb[:]) == "微信" && betterWeChatWindow(area, titleArea) {
				byTitle, titleArea = hwnd, area
			}
		}
		return 1
	}
	enum.Call(windows.NewCallback(cb), 0)
	if byClass != 0 {
		return byClass
	}
	return byTitle
}

// windowArea 窗口矩形面积（负尺寸按 0 计，Qt 最小化态的矩形可能是负的）。
func windowArea(r windows.Rect) int {
	w, h := int(r.Right-r.Left), int(r.Bottom-r.Top)
	if w < 0 {
		w = 0
	}
	if h < 0 {
		h = 0
	}
	return w * h
}

// betterWeChatWindow 窗口打分：尺寸达标的「像主窗口」压过一切不达标的，同档比面积。
// 只需两级 —— 目的是把离屏辅助窗口（几百像素）压到真实主窗口之下，不需要更细的排序。
func betterWeChatWindow(area, cur int) bool {
	rank := func(a int) int {
		if a >= sendMinWindowWidth*sendMinWindowHeight {
			return 1
		}
		return 0
	}
	if rank(area) != rank(cur) {
		return rank(area) > rank(cur)
	}
	return area > cur
}

// dpiScaleOf 取窗口所在显示器的缩放系数（物理像素 / 逻辑像素）。
//
// 本进程是 DPI 不感知进程（GetProcessDpiAwareness=0），Windows 会对它做 DPI 虚拟化：
// GetWindowRect 返回**逻辑**坐标，而 PrintWindow/GDI 位图按**物理**像素渲染。
// 所以建位图时必须乘上这个系数，否则只能装下窗口左上角（详见 captureOnce 里的实测）。
//
// 取值优先级：GetDpiForWindow（窗口所在显示器，Win10 1607+）→ GetDpiForSystem（系统主显示器）
// → 兜底 1.0。返回值钳在 [1.0, 4.0]：小于 1 的缩放没有意义，大于 4 基本是异常值，
// 让位图尺寸爆掉不如退回不缩放。
func dpiScaleOf(hwnd windows.HWND, user32 *windows.LazyDLL) float64 {
	if hwnd != 0 {
		if dpi, _, _ := user32.NewProc("GetDpiForWindow").Call(uintptr(hwnd)); dpi >= 96 {
			return clampDpiScale(float64(dpi) / 96.0)
		}
	}
	if dpi, _, _ := user32.NewProc("GetDpiForSystem").Call(); dpi >= 96 {
		return clampDpiScale(float64(dpi) / 96.0)
	}
	return 1.0
}

func clampDpiScale(v float64) float64 {
	if v < 1.0 {
		return 1.0
	}
	if v > 4.0 {
		return 4.0
	}
	return v
}

// captureHWND 把指定窗口截屏为 image.Image（纯 GDI，无 CGO）。
// 内部 captureOnce 已足够稳（DIB 段直读像素，实测 100% 成功），仍保留少量重试兜底
// 极端瞬时态（窗口正被拖动/最小化恢复）。
func (w *windowsCompanion) captureHWND(hwnd windows.HWND) (image.Image, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		img, err := w.captureOnce(hwnd)
		if err == nil {
			return img, nil
		}
		lastErr = err
		time.Sleep(150 * time.Millisecond)
	}
	return nil, fmt.Errorf("连续 3 次截屏失败: %w", lastErr)
}

// captureOnce 单次截屏。关键设计：位图用 CreateDIBSection 建（32bpp 自上而下），
// 像素内存由 API 直接返回指针，**全程不经 GetDIBits**——实测 GetDIBits 在本机有约
// 20% 概率瞬时失败，且失败成簇（一个失败窗口内连续多次重试均失败），是此前
// 「连续 3 次截屏失败」的根因。
// 内容来源优先 PrintWindow（可截被遮挡/后台窗口，Qt 窗口需 PW_RENDERFULLCONTENT），
// 失败再退回 BitBlt（要求窗口可见，实测 5/5 成功）。
func (w *windowsCompanion) captureOnce(hwnd windows.HWND) (image.Image, error) {
	user32 := windows.NewLazySystemDLL("user32.dll")
	gdi32 := windows.NewLazySystemDLL("gdi32.dll")

	var rect windows.Rect
	// 注意：LazyProc.Call 的 err 恒非 nil（包装 GetLastError），成功时也是
	// "The operation completed successfully"——必须检查返回值 r1，不能检查 err。
	rRect, _, _ := user32.NewProc("GetWindowRect").Call(uintptr(hwnd), uintptr(unsafe.Pointer(&rect)))
	if rRect == 0 {
		return nil, fmt.Errorf("GetWindowRect 失败")
	}
	// 位图必须按**物理**像素建（= 逻辑尺寸 × DPI 缩放），否则右下角一截渲染不进去。
	//
	// 2026-09-30 真机实测（本机 150% 缩放，进程 DPI 不感知 GetProcessDpiAwareness=0）：
	// GetWindowRect 给的是虚拟化（逻辑）坐标 663x603，而 PrintWindow 按物理像素渲染 994x904。
	// 按逻辑尺寸建位图 → 只装下窗口左上角 2/3：绿色（我方）气泡右侧被截断，底部输入框整块看不到；
	// 聊天区裁剪比例随之全部错位，实测同一窗口：逻辑尺寸截图 OCR 出的是**左侧会话列表**
	// （选中「06／16」这种日期当客户消息），×1.5 DPI 截图则正确读出「你好，在吗？」×2、
	// 我方气泡与最新客户消息「输出9x9法表」。这一步是读屏与坐标点击共同的地基。
	scale := dpiScaleOf(hwnd, user32)
	width := int(float64(rect.Right-rect.Left) * scale)
	height := int(float64(rect.Bottom-rect.Top) * scale)
	if width <= 0 || height <= 0 {
		return nil, fmt.Errorf("窗口尺寸异常 %dx%d", width, height)
	}

	// GetDC/ReleaseDC 在 user32.dll（不在 gdi32.dll）。
	screenDC, _, _ := user32.NewProc("GetDC").Call(0)
	if screenDC == 0 {
		return nil, fmt.Errorf("GetDC 失败")
	}
	defer user32.NewProc("ReleaseDC").Call(0, screenDC)
	memDC, _, _ := gdi32.NewProc("CreateCompatibleDC").Call(screenDC)
	if memDC == 0 {
		return nil, fmt.Errorf("CreateCompatibleDC 失败")
	}
	defer gdi32.NewProc("DeleteDC").Call(memDC)

	// BITMAPINFO(HEADER 40 + 3×RGBQUAD 12) 手动填充：32bpp、负高度=自上而下。
	bmi := make([]byte, 52)
	binary.LittleEndian.PutUint32(bmi[0:], 40)                     // biSize
	binary.LittleEndian.PutUint32(bmi[4:], uint32(width))          // biWidth
	binary.LittleEndian.PutUint32(bmi[8:], uint32(int32(-height))) // biHeight 负数=自上而下
	binary.LittleEndian.PutUint16(bmi[12:], 1)                     // biPlanes
	binary.LittleEndian.PutUint16(bmi[14:], 32)                    // biBitCount
	// biCompression = BI_RGB(0) 已是零值。

	var bits unsafe.Pointer
	hbmp, _, _ := gdi32.NewProc("CreateDIBSection").Call(screenDC,
		uintptr(unsafe.Pointer(&bmi[0])), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if hbmp == 0 || bits == nil {
		return nil, fmt.Errorf("CreateDIBSection 失败")
	}
	defer gdi32.NewProc("DeleteObject").Call(hbmp)

	oldBmp, _, _ := gdi32.NewProc("SelectObject").Call(memDC, hbmp)
	// PrintWindow 在 user32.dll。先用 PW_RENDERFULLCONTENT(2)——Qt/硬件加速窗口（微信 4.x）
	// flag 0 常截到空白；失败再退回 flag 0（Win7 老微信 3.x）。
	r, _, _ := user32.NewProc("PrintWindow").Call(uintptr(hwnd), memDC, 2)
	if r == 0 {
		r, _, _ = user32.NewProc("PrintWindow").Call(uintptr(hwnd), memDC, 0)
	}
	if r == 0 {
		// 退回 BitBlt（GetWindowDC 拿窗口 DC；SRCCOPY=0x00CC0020）。要求窗口可见。
		wdc, _, _ := user32.NewProc("GetWindowDC").Call(uintptr(hwnd))
		if wdc == 0 {
			gdi32.NewProc("SelectObject").Call(memDC, oldBmp)
			return nil, fmt.Errorf("PrintWindow 与 GetWindowDC 均失败")
		}
		rb, _, _ := gdi32.NewProc("BitBlt").Call(memDC, 0, 0, uintptr(width), uintptr(height), wdc, 0, 0, 0x00CC0020)
		user32.NewProc("ReleaseDC").Call(uintptr(hwnd), wdc)
		if rb == 0 {
			gdi32.NewProc("SelectObject").Call(memDC, oldBmp)
			return nil, fmt.Errorf("PrintWindow 与 BitBlt 均失败")
		}
	}
	gdi32.NewProc("SelectObject").Call(memDC, oldBmp)

	return dibBitsToRGBA(bits, width, height)
}

// dibBitsToRGBA 把 DIB 段像素内存（BGRA、自上而下）转成 RGBA 图像；不透明位一律置 255
// （PrintWindow/BitBlt 一般不写 alpha，置 0 会让解码方当作全透明）。
// 调试开关：设 MOWEN_WECHAT_SHOT_DIR 时把截屏 PNG 落盘，便于排查空白/错位。
func dibBitsToRGBA(bits unsafe.Pointer, width, height int) (image.Image, error) {
	if bits == nil || width <= 0 || height <= 0 {
		return nil, fmt.Errorf("像素内存无效")
	}
	src := unsafe.Slice((*byte)(bits), width*height*4)
	rgba := image.NewRGBA(image.Rect(0, 0, width, height))
	for i := 0; i < len(src); i += 4 {
		rgba.Pix[i] = src[i+2]   // R
		rgba.Pix[i+1] = src[i+1] // G
		rgba.Pix[i+2] = src[i]   // B
		rgba.Pix[i+3] = 0xff     // A（DIB 段不写 alpha）
	}
	if dir := os.Getenv("MOWEN_WECHAT_SHOT_DIR"); dir != "" {
		if pf, err := os.Create(filepath.Join(dir, "last-shot-full.png")); err == nil {
			_ = png.Encode(pf, rgba)
			pf.Close()
		}
	}
	return rgba, nil
}

// dibToRGBA 旧的「位图 → GetDIBits → RGBA」路径。生产截屏已改用 CreateDIBSection 直读，
// 此函数仅为真机诊断测试（windows_capture_manual_test.go）保留做方案对照，勿在生产路径调用。
func dibToRGBA(hdc uintptr, hbmp uintptr, width, height int) (image.Image, error) {
	gdi32 := windows.NewLazySystemDLL("gdi32.dll")

	// BITMAPINFOHEADER(40) + 1 个 RGBQUAD(4)，手动填充，避免依赖具体结构体类型。
	bmi := make([]byte, 44)
	binary.LittleEndian.PutUint32(bmi[0:], 40)                     // biSize
	binary.LittleEndian.PutUint32(bmi[4:], uint32(width))          // biWidth
	binary.LittleEndian.PutUint32(bmi[8:], uint32(int32(-height))) // biHeight 负数=自上而下
	binary.LittleEndian.PutUint16(bmi[12:], 1)                     // biPlanes
	binary.LittleEndian.PutUint16(bmi[14:], 32)                    // biBitCount

	bits := make([]byte, width*height*4)
	rBits, _, _ := gdi32.NewProc("GetDIBits").Call(hdc, hbmp, 0, uintptr(height),
		uintptr(unsafe.Pointer(&bits[0])), uintptr(unsafe.Pointer(&bmi[0])), 0)
	if rBits == 0 {
		return nil, fmt.Errorf("GetDIBits 失败")
	}

	rgba := image.NewRGBA(image.Rect(0, 0, width, height))
	// GDI 32bpp 为 BGRA，逐像素转 RGBA。
	for i := 0; i < len(bits); i += 4 {
		b, g, r, a := bits[i], bits[i+1], bits[i+2], bits[i+3]
		rgba.Pix[i] = r
		rgba.Pix[i+1] = g
		rgba.Pix[i+2] = b
		rgba.Pix[i+3] = a
	}
	if dir := os.Getenv("MOWEN_WECHAT_SHOT_DIR"); dir != "" {
		if pf, err := os.Create(filepath.Join(dir, "last-shot.png")); err == nil {
			_ = png.Encode(pf, rgba)
			pf.Close()
		}
	}
	return rgba, nil
}

// captureChatArea 截屏后裁到聊天区：左侧会话列表/图标栏、顶部标题栏、底部输入框全部去掉。
// 返回的图以 (0,0) 为原点，故 OCR 行坐标即「相对聊天区」的归一化值。
//
// 具体裁剪边界由 cropChatArea 决定（优先按图像里的分隔缝检测，退回比例常量），
// 为什么不能只用固定比例见 windows_layout.go 顶部说明。
func (w *windowsCompanion) captureChatArea(hwnd windows.HWND) (image.Image, error) {
	full, err := w.captureHWND(hwnd)
	if err != nil {
		return nil, err
	}
	chat := cropChatArea(full)
	if chat.Bounds().Empty() {
		return nil, fmt.Errorf("聊天区裁剪范围非法 (图 %v)", full.Bounds())
	}
	return chat, nil
}

// cropImage 裁剪并重设原点为 (0,0)，避免 SubImage 的偏移原点上手算坐标。
func cropImage(src image.Image, r image.Rectangle) *image.RGBA {
	r = r.Intersect(src.Bounds())
	if r.Empty() {
		return image.NewRGBA(image.Rect(0, 0, 0, 0))
	}
	dst := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(dst, dst.Bounds(), src, r.Min, draw.Src)
	return dst
}

// ocrLine 一行 OCR 结果 + 归一化位置（相对传入图像，0..1）。
// 位置用于「只取聊天区、只取对方气泡」的过滤——整窗文本混入会话列表/输入区，
// 曾导致尾部行选到侧栏「折叠置顶聊天」，模型收到整段乱码后拒答。
type ocrLine struct {
	Text                     string
	Left, Top, Right, Bottom float64
	// Ours 该行是否压在我方（绿底）气泡上，由 markBubbleOwner 按气泡底色填。
	// 不能靠「左边界靠左还是靠右」判：我方长回复换行后气泡几乎占满聊天区宽度，
	// 文本行左边界实测 0.16~0.19，与对方气泡相同（详见 windows_layout.go）。
	Ours bool
}

// 聊天区裁剪**兜底**比例（相对窗口宽高）。微信 4.x 布局：左窄图标栏 + 会话列表 + 聊天区，
// 实测（984x1014 窗口）：会话列表右边界 x≈0.374、标题栏下沿 y≈0.119、输入框上沿 y≈0.741。
//
// 上下边界正常情况下由 cropChatArea 的分隔缝检测给出（见 windows_layout.go），
// 这三个常量只在检测失败时兜底：标题栏/输入框/会话列表都是**固定像素**尺寸，占窗口的
// 比例随窗口大小漂移，所以固定比例只能当保底，不能当主判据。
//
// 为什么先裁再 OCR（而不是整窗 OCR 后按坐标过滤）：WinRT OCR 的区域检测在整窗大图上
// 会整块漏掉聊天气泡区（实测同一张图整窗只认出侧栏/标题 8 行、聊天区 0 行），
// 裁到聊天区后识别正常。
const (
	chatAreaLeftRatio   = 0.40 // 聊天区左边界：其左为会话列表/图标栏
	chatAreaTopRatio    = 0.15 // 其上为联系人标题栏（兜底值，检测失败时才用）
	chatAreaBottomRatio = 0.88 // 其下为输入框/工具栏（兜底值，检测失败时才用）
	// 对方（左侧）气泡判定兜底：文本行左边界落在裁剪图左侧 45% 内即为对方消息。
	// 只能兜住「短消息右对齐」这一类；我方长回复换行后左边界同样靠左，必须靠 Ours 判。
	incomingLeftRatio = 0.45
)

// ocrLines 截屏 OCR，返回带归一化位置的行。
func (w *windowsCompanion) ocrLines(img image.Image) ([]ocrLine, error) {
	raw, err := w.ocrRaw(img)
	if err != nil {
		return nil, err
	}
	return parseOCRLines(raw), nil
}

// parseOCRLines 解析「x\ty\tw\th\tW\tH\ttext」格式的 OCR 行输出。
func parseOCRLines(raw string) []ocrLine {
	out := make([]ocrLine, 0)
	for _, ln := range strings.Split(raw, "\n") {
		ln = strings.TrimRight(ln, "\r")
		if strings.TrimSpace(ln) == "" {
			continue
		}
		parts := strings.SplitN(ln, "\t", 7)
		if len(parts) < 7 {
			continue
		}
		x, err1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		y, err2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
		w, err3 := strconv.ParseFloat(strings.TrimSpace(parts[2]), 64)
		h, err4 := strconv.ParseFloat(strings.TrimSpace(parts[3]), 64)
		imgW, err5 := strconv.ParseFloat(strings.TrimSpace(parts[4]), 64)
		imgH, err6 := strconv.ParseFloat(strings.TrimSpace(parts[5]), 64)
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil || err5 != nil || err6 != nil || imgW <= 0 || imgH <= 0 {
			continue
		}
		text := normalizeOCRText(parts[6])
		if text == "" {
			continue
		}
		out = append(out, ocrLine{
			Text:   text,
			Left:   x / imgW,
			Top:    y / imgH,
			Right:  (x + w) / imgW,
			Bottom: (y + h) / imgH,
		})
	}
	return out
}

// pickCustomerMessage 从「聊天区裁剪图」的 OCR 行中挑出客户最新消息。
// 判据：① 不在我方气泡里（Ours 由 markBubbleOwner 按气泡底色标定，主判据）；
//
//	② 左边界不落在右侧（我方右对齐的短消息；长回复的左边界与对方一样靠左，靠 ① 兜住）；
//	③ 排除时间戳/系统提示。
//
// 返回该行文本与其归一化顶边 top——top 交给 timeLabelAbove 去「上方就近找时间标签」，
// 因为微信号召式问候常重复（实测客户连发两条「你好」），纯按内容去重会吞掉第二条。
// 找不到内容时返回空串、top=-1。
func pickCustomerMessage(lines []ocrLine) (text string, top float64) {
	var chosen *ocrLine
	for i := range lines {
		l := lines[i]
		if l.Ours {
			continue // 压在绿底气泡上＝我方已发出的消息
		}
		if l.Left >= incomingLeftRatio {
			continue // 右对齐＝我方已发出的消息，不作为客户新消息
		}
		if isNoiseLine(l.Text) {
			continue
		}
		chosen = &lines[i]
	}
	if chosen == nil {
		return "", -1
	}
	return strings.TrimSpace(chosen.Text), chosen.Top
}

// timeLabelAbove 在消息行上方就近取纯时间标签（如「16:13」）。
// 必要性：正文与时间标签走两条 OCR 通道（正文硬二值化、时间戳对比度拉伸），
// 坐标体系一致（都是裁剪图归一化坐标），所以可以直接按 top 排序取最近的一条。
// 取不到返回空串（调用方退化为按正文去重）。
func timeLabelAbove(lines []ocrLine, top float64) string {
	if top < 0 {
		return ""
	}
	best := -1.0
	label := ""
	for _, l := range lines {
		if l.Top >= top {
			continue
		}
		s := strings.TrimSpace(l.Text)
		if !okTimeOnly.MatchString(timePrefixRe.ReplaceAllString(s, "")) {
			continue
		}
		if l.Top > best {
			best = l.Top
			label = s
		}
	}
	return label
}

// isOurOwnText 判断 OCR 出来的文本是否就是我们自己刚发出去的内容。
// 必要性：长句我方消息右对齐后左边界也会落到左侧区域，仅靠对齐判据会把它当客户新消息，
// 形成「回复自己的回复」的死循环。这里拿已发送记录做归一化包含比对兜底。
func (w *windowsCompanion) isOurOwnText(text string) bool {
	norm := stripAllSpace(text)
	if len([]rune(norm)) < 4 {
		// 过短不判：短消息本来就靠「右对齐」排除，这里只兜「长句我方消息左边界也靠左」的情形，
		// 阈值太低会把客户自己发的「你好」这类短句误判成我方已发送内容。
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, s := range w.sent {
		sent := stripAllSpace(s.Text)
		if sent == "" {
			continue
		}
		if strings.Contains(sent, norm) || strings.Contains(norm, sent) {
			return true
		}
	}
	return false
}

// stripAllSpace 去掉全部空白（OCR 会在字间插空格，比对前统一口径）。
func stripAllSpace(s string) string {
	var b strings.Builder
	for _, r := range s {
		if !isSpaceRune(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// isNoiseLine 过滤时间戳/日期/系统提示等非消息行（传入前已经 normalizeOCRText）。
func isNoiseLine(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return true
	}
	// 去掉「上午/下午/昨天/前天/星期X」等前缀后再判纯时间戳
	s2 := timePrefixRe.ReplaceAllString(s, "")
	if okTimeOnly.MatchString(s2) {
		return true
	}
	// 纯日期：2025/09/30、06/20、2025-09-30
	if okDateOnly.MatchString(s) || okDateOnly.MatchString(s2) {
		return true
	}
	// 系统提示
	for _, kw := range []string{"已退出该群聊", "撤回了一条消息", "以下为新消息", "查看更多消息", "折叠置顶聊天"} {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}

var (
	okTimeOnly = regexp.MustCompile(`^\d{1,2}[:：]\d{2}([:：]\d{2})?$`)
	// 支持 MM/DD（微信会话列表显示「06/20」）与 YYYY/MM/DD、YYYY-MM-DD
	okDateOnly   = regexp.MustCompile(`^\d{1,4}[-/]\d{1,2}([-/]\d{1,4})?$`)
	timePrefixRe = regexp.MustCompile(`^(上午|下午|凌晨|中午|晚上|早上|昨天|前天|星期[一二三四五六日天]|周[一二三四五六日天])`)
)

// isASCIILetter 判断是否 ASCII 字母（OCR 空格归一化用）。
func isASCIILetter(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

func isSpaceRune(r rune) bool {
	return r == ' ' || r == '\t' || r == '\u00a0' || r == '\u3000'
}

// normalizeOCRText 归一化 OCR 文本：WinRT OCR 会在汉字/数字之间插入空格
// （实测「你好」→「你 好」、「15:28」→「1 5 ： 28」）。删除「任一侧为 CJK/数字混排」
// 的单空格，否则消息正文带杂空格、时间戳也判不出来。
func normalizeOCRText(s string) string {
	rs := []rune(strings.TrimSpace(s))
	var b strings.Builder
	var prev rune
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		if isSpaceRune(r) {
			j := i + 1
			for j < len(rs) && isSpaceRune(rs[j]) {
				j++
			}
			if j >= len(rs) {
				break // 丢弃尾部空白
			}
			// 仅当两侧都是拉丁字母时才保留空格（英文单词）；其余情况（数字被拆成「1 5」、
			// 汉字/全角标点相邻）一律丢弃，得到「15：28」这类可判定的文本。
			if isASCIILetter(prev) && isASCIILetter(rs[j]) {
				b.WriteRune(' ')
				prev = ' '
			}
			i = j - 1
			continue
		}
		b.WriteRune(r)
		prev = r
	}
	return b.String()
}

// ocrRaw 调用系统自带 powershell.exe 跑 WinRT Windows.Media.Ocr，输出「x TAB y TAB w TAB h TAB W TAB H TAB text」。
// 脚本必须纯 ASCII（Windows PowerShell 5.1 把无 BOM 的 .ps1 按 ANSI 解析，任何
// 中文字符都会引发 ParserError），并在脚本内把 OutputEncoding 强制为 UTF8，
// 否则识别出的中文经控制台代码页转出会乱码。
func (w *windowsCompanion) ocrRaw(img image.Image) (string, error) {
	tmp, err := os.MkdirTemp("", "wechat-ocr")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	pngPath := filepath.Join(tmp, "shot.png")
	f, err := os.Create(pngPath)
	if err != nil {
		return "", err
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		return "", fmt.Errorf("save screenshot: %w", err)
	}
	f.Close()
	// 调试开关：把「实际喂给 OCR 的图」落盘（= 聊天区裁剪图），便于核对裁剪范围。
	if dir := os.Getenv("MOWEN_WECHAT_SHOT_DIR"); dir != "" {
		if pf, err := os.Create(filepath.Join(dir, "last-shot.png")); err == nil {
			_ = png.Encode(pf, img)
			pf.Close()
		}
	}

	psPath := filepath.Join(tmp, "ocr.ps1")
	// PowerShell 5.1 + WinRT OCR 的完整桥接（脚本必须纯 ASCII）：
	//   1) WinRT 类型需以「类型名,Windows.Foundation,ContentType=WindowsRuntime」显式加载；
	//   2) Recognize 需要 Windows.Graphics.Imaging.SoftwareBitmap（WPF BitmapImage 不适用）。
	//      注意：GetFileFromPathAsync 在部分环境下静默返回 null（实测），故用
	//      AsRandomAccessStream 把 .NET 文件流直接转成 WinRT 流再 BitmapDecoder 打开。
	//   3) IAsyncOperation 需经 System.Runtime.WindowsRuntime 的 AsTask 桥接为可等待 Task。
	//   4) 逐行输出「词框并集坐标 + 文本」，供 Go 侧按聊天区裁剪（整窗 Text 无法定位）。
	script := `[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
$null = [Windows.Media.Ocr.OcrEngine,Windows.Foundation,ContentType=WindowsRuntime]
$null = [Windows.Graphics.Imaging.BitmapDecoder,Windows.Foundation,ContentType=WindowsRuntime]
$null = [Windows.Graphics.Imaging.SoftwareBitmap,Windows.Foundation,ContentType=WindowsRuntime]
Add-Type -AssemblyName System.Runtime.WindowsRuntime
$asTaskGeneric = ([System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object { $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and $_.GetParameters()[0].ParameterType.Name -eq ('IAsyncOperation' + [char]96 + '1') })[0]
function Await($WinRtTask, $ResultType) {
  $asTask = $asTaskGeneric.MakeGenericMethod($ResultType)
  $netTask = $asTask.Invoke($null, @($WinRtTask))
  $netTask.Wait(-1) | Out-Null
  $netTask.Result
}
$fs = [System.IO.File]::OpenRead($args[0])
$stream = [System.IO.WindowsRuntimeStreamExtensions]::AsRandomAccessStream($fs)
$decoder = Await ([Windows.Graphics.Imaging.BitmapDecoder]::CreateAsync($stream)) ([Windows.Graphics.Imaging.BitmapDecoder])
$softwareBitmap = Await ($decoder.GetSoftwareBitmapAsync()) ([Windows.Graphics.Imaging.SoftwareBitmap])
$engine = [Windows.Media.Ocr.OcrEngine]::TryCreateFromUserProfileLanguages()
if ($null -eq $engine) { Write-Output "__OCR_ENGINE_UNAVAILABLE__"; exit 1 }
$result = Await ($engine.RecognizeAsync($softwareBitmap)) ([Windows.Media.Ocr.OcrResult])
$W = [double]$softwareBitmap.PixelWidth
$H = [double]$softwareBitmap.PixelHeight
foreach ($line in $result.Lines) {
  $x1 = 1e18; $y1 = 1e18; $x2 = -1e18; $y2 = -1e18
  foreach ($wd in $line.Words) {
    $r = $wd.BoundingRect
    if ($r.X -lt $x1) { $x1 = $r.X }
    if ($r.Y -lt $y1) { $y1 = $r.Y }
    if (($r.X + $r.Width) -gt $x2) { $x2 = $r.X + $r.Width }
    if (($r.Y + $r.Height) -gt $y2) { $y2 = $r.Y + $r.Height }
  }
  Write-Output ($x1.ToString('F2') + [char]9 + $y1.ToString('F2') + [char]9 + ($x2 - $x1).ToString('F2') + [char]9 + ($y2 - $y1).ToString('F2') + [char]9 + $W.ToString('F2') + [char]9 + $H.ToString('F2') + [char]9 + $line.Text)
}
`
	if err := os.WriteFile(psPath, []byte(script), 0o644); err != nil {
		return "", err
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", psPath, pngPath)
	subproc.NoConsole(cmd)
	var out, serr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &serr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("powershell OCR: %w (%s)", err, serr.String())
	}
	if strings.Contains(out.String(), "__OCR_ENGINE_UNAVAILABLE__") {
		return "", fmt.Errorf("OCR 引擎不可用（需在系统设置中安装中文语言包/光学识别）")
	}
	return out.String(), nil
}

// ───────────────────────────── 辅助 ─────────────────────────────

func shortHash(s string) string {
	h := uint32(2166136261)
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return fmt.Sprintf("%08x", h)
}
