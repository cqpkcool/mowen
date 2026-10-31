//go:build windows

package tray

import (
	"errors"
	"fmt"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 自绘弹层的 Win32 一侧：一张置顶无边框的临时窗 + 一段自己的消息循环。
//
// 【这一份文件里只有三件事】造窗与收尾、把鼠标/键盘消息翻译成「第几行」或「收起了」
// （以及由此派生的那一格光标形状）、照着 popupLayout 画一遍。所有**决定**（开在光标哪儿、
// 哪一行能选、上下键怎么走、用什么颜色、多高多宽）都不在这里，而在没有构建约束的
// popup_layout.go / popup_style.go —— 那两份有行为用例，这一份只能靠静态围栏与真机。
// 分错层的代价本仓库量过两次（#47 的窗口形状、#97 的「两张脸」）。
//
// 【为什么值得手写这一截，而 2026-09-28 那次手写退场不算反例】退场的原因是「手写整只托盘」要
// 重踩每一条系统规矩（注册类、消息窗口、explorer 重启后重登记图标、DIB 造 HICON），而 systray
// 把这些都做对了。这里只画一张菜单：没有跨进程登记、没有图标、没有回调消息的去歧义 ——
// 范围小一个数量级，而且它换不掉：**HMENU 那张菜单在系统手里，能改的只有主题、字体与所有者绘制**，
// 而「与主页面一致」要的是那一整张深色卡片。#97 量的正是这件事，#99 是它的结论。
//
// 【已知的一处与页面的不同，明说而不是藏着】`.tool-menu-popup` 还有一条 `box-shadow`。
// GDI 的 WS_POPUP 窗没有那层阴影，要它得起一帧带 alpha 的分层窗（UpdateLayeredWindow 一路），
// 那是整族的第二套绘制路径。这一轮先不引：用户要修的是「白底 vs 深底」，不是投影。

// ───────────────────────── Win32 结构 ─────────────────────────

// 这几个结构体本包自己声明（x/sys/windows 里没有 MSG / PAINTSTRUCT / WNDCLASSEX）。
// 字段顺序与宽度照 SDK，不照「看起来像」：错位的表现不是编译错，而是画歪、或者把 wParam
// 读成 lParam 这种一路都「像是运气不好」的错。
//
// 两个 int32 而不是 uint32 / uintptr 的地方都是刻意的：坐标**带符号**（副屏在主屏左边时
// 负坐标是正常输入，本包 desktop/geometry_windows.go 的 point 那条同样理由）。
type (
	winPoint struct{ X, Y int32 }
	winRect  struct{ Left, Top, Right, Bottom int32 }
	winSize  struct{ Cx, Cy int32 }

	// winMsg 是 MSG。Time 那一格必须是 uint32（DWORD）而不是 uintptr：它在 lParam 之后，
	// 用 uintptr 会让 64 位上多占四个字节，于是 Pt 整体偏移 —— 而 Pt 我们真的读。
	winMsg struct {
		Hwnd    windows.Handle
		Message uint32
		WParam  uintptr
		LParam  uintptr
		Time    uint32
		Pt      winPoint
	}

	// winPaint 是 PAINTSTRUCT（BeginPaint 往里写，我们只出参用它，不读内容）。
	winPaint struct {
		DC                windows.Handle
		EraseBkgnd        uint32
		Rect              winRect
		RestoreBackground uint32
		Validate          uint32
	}

	wndClassEx struct {
		CbSize        uint32 // SDK 是 WORD cbSize + WORD style；合成一个 uint32 就是那 4 个字节
		Style         uint32 // 同上，低 16 位才是 style —— 上面那行注释别照抄，两个都是 WORD
		LpfnWndProc   uintptr
		CbClsExtra    int32
		CbWndExtra    int32
		HInstance     windows.Handle
		HIcon         windows.Handle
		HCursor       windows.Handle
		HbrBackground windows.Handle
		LpszMenuName  *uint16
		LpszClassName *uint16
		HIconSm       windows.Handle
	}

	monitorInfo struct {
		CbSize    uint32
		RcMonitor winRect
		RcWork    winRect
		DwFlags   uint32
	}
)

// ───────────────────────── 常量 ─────────────────────────

const popupWindowClass = "MowenTrayPopup"

const (
	wsPopup     = 0x80000000
	wsExTopmost = 0x00000008
	wsExTool    = 0x00000080 // 不进 Alt-Tab，也不在任务栏占一格

	// CS_HREDRAW|CS_VREDRAW：尺寸一变就整窗重画。我们全部内容都在 WM_PAINT 里，
	// 少这一对标志的话「菜单变宽之后右边那条是垃圾像素」—— 只有第一次变宽时才看得见。
	csVRedraw = 0x0001
	csHRedraw = 0x0002

	swpNoSize  = 0x0001 // 不用（留给读代码的人对照）：0x1
	swpShowWin = 0x0040 // 不用（同上）：0x40；popup_shape_windows_test 的 Win32 对照表按名钉住

	swShow = 5

	wmPaint       = 0x000F
	wmEraseBkgnd  = 0x0014
	wmSetCursor   = 0x0020
	wmMouseMove   = 0x0200
	wmLButtonUp   = 0x0202
	wmRButtonDown = 0x0204
	wmKeyDown     = 0x0100
	wmKillFocus   = 0x0008
	// wmApp 是这一族自己定义的第一条消息（WM_APP 起步的那一段区间归应用）。它只有一个用途：
	// 「菜单已经开着，用户又点了一次右键」那一句由 systray 的线程投进来（见 queuePopupMenu），
	// 落到弹层自己的循环里再收起。跨线程只能这么递 —— 直接改 popupState 的格子就是两条线程
	// 抢同一份状态，而 popupState 顶上那段说的正是「只有弹层这一条线程读写」。
	wmAppDismiss = 0x8000

	vkEscape = 0x1B
	vkReturn = 0x0D
	vkUp     = 0x26
	vkDown   = 0x28

	// htClient 是 WM_SETCURSOR 的 lParam 低 16 位里那个「命中测试代码」，我们只接管客户区。
	// 两枚 IDC_* 是**编号**而不是指针：LoadCursor(NULL, MAKEINTRESOURCE(n)) 那个惯用法，
	// 值与含义都由下面那张对照表作证（#100 那条：名字与值分家的表现是一张「看着没问题」的菜单，
	// 而这一族的现场更安静 —— 光标一直是箭头，谁都不会觉得那是个 bug）。
	htClient = 1
	idcArrow = 32512
	idcHand  = 32649

	// DT_LEFT 在 Winuser.h 里是**零值**，而 0x1 是 DT_CENTER。这一格真撞过：名字写着左、值写着中，
	// 画出来仍然是一张对齐整齐的菜单，只有跟页面并排看才发现每一行都往中间挤（页面 `.ctx-item`
	// 是 flex，文字从图标栏后面起）。所以名字与值的对应由
	// TestPopupWin32ConstantsMatchWinuser 逐枚对到文档，不再由注释作证。
	dtLeft        = 0x0000
	dtVCenter     = 0x0004
	dtSingleLine  = 0x0020
	dtEndEllipsis = 0x8000
	dtNoPrefix    = 0x0800

	transparent = 1
	nullPen     = 8
	nullBrush   = 2 // 不用（留给读代码的人对照）：Win32 NULL_BRUSH；同上被对照表按名钉住
	psSolid     = 0

	logPixelsX = 88 // GetDeviceCaps 那一枚「垂直/水平 DPI」的索引，水平 = 88

	monitorNearest = 2 // MonitorFromPoint：那块屏被拔掉时回「离那个点最近」的一块

	smXVirtualScreen = 76
	smYVirtualScreen = 77
	smCXVirtualScr   = 78
	smCYVirtualScr   = 79

	fwNormal           = 400
	defaultCharset     = 1
	outDefaultPrecis   = 0
	clipDefaultPrecis  = 0
	antialiasedQuality = 3 // 不用 CLEARTYPE(5)：深色底上子像素渲染带彩边，页面那侧是灰度抗锯齿
	ffDontCare         = 0 // DEFAULT_PITCH 与 FF_DONTCARE 都是零值：这一格我们什么都不选
)

// popupFontFace 是弹层用的那一枚字体。
//
// 【为什么只挑一枚，而页面写的是一串】`.ctx-item` 继承 body 的
// `font: 13px/1.6 -apple-system, "Segoe UI", "Microsoft YaHei", Roboto, sans-serif`，
// 而浏览器是**逐字**回退的（拉丁走 Segoe UI、汉字走 YaHei）。GDI 没有这件事：一个 HFONT 一枚脸。
// 选 Microsoft YaHei UI 是因为它同时装着拉丁与汉字字形，且它与 Segoe UI 是同一套度量取向
// （那枚 "UI" 变体专为界面而非正文）。
// 认不出这枚脸时 GDI 自己顶上一枚默认字体 —— 我们的宽度是**用同一枚 HFONT 量的**，
// 所以即便换了脸也不会裁字，只有观感差一点。
const popupFontFace = "Microsoft YaHei UI"

// ───────────────────────── 一次弹层的状态 ─────────────────────────

// popupState 是一次「从弹出到收起」的全部状态。
//
// 【为什么没有锁】这几格只有**一条线程**读写：造窗、跑循环、收消息、画，全都在弹层那一条
// LockOSThread 的线程上（Run 里那条读 t.popups 的协程），而 wndProc 是那条线程自己的
// 消息循环派发的。加一把锁守不住任何竞态，只会让人以为这里可能并发 —— 真要多线程 PostMessage
// 进来时，要改的是这一段说明和那条投递路径，不是随手补一把锁。
type popupState struct {
	hwnd      windows.Handle
	dpi       int
	layout    popupLayout
	font      uintptr
	brPanel   uintptr
	brHover   uintptr
	brStroke  uintptr
	penBorder uintptr

	hover  int
	done   bool
	chosen string
}

// activePopup 是 wndProc 找回这一次状态的那一格。
//
// 为什么敢用一个全局而不是 CreateWindowEx 的 lpParam + GWLP_USERDATA 那条正路：一个进程只有一个
// 托盘（单实例锁），一个托盘一次只弹一张菜单（弹层的消息循环是模态的，第二次右键排在那条队列里）。
// 正路要多两截 unsafe 算术，换来的只是「理论上支持两张菜单」，而那张我们从不画。
var activePopup *popupState

// popupHWND 是「此刻屏幕上有没有一张开着的菜单」那一份证据，也是它的句柄。
//
// 【为什么单独一格，而不是让 systray 那条线程去读 activePopup】activePopup 指向的那张结构体里
// 一半是 Go 堆上的普通字段，两条线程读写它就是数据竞争（本机的 -race 不可用，量不到，
// 见项目记忆「Go 侧测试与变异验证的坑」）。这一格走 atomic，另一条线程只拿一个数、
// 再通过 PostMessageW 把话递进弹层**自己**的循环 —— 消息队列本来就是跨线程的那条正路。
//
// 0 = 没有开着的菜单。清它必须在 DestroyWindow **之前**：反过来的那一段窗口里，
// 别的线程可能读到一枚已经销毁的句柄并往里投消息 —— PostMessage 对野句柄不报错也不解释，
// 它可能落进另一张窗（我们的 Wails 主窗），表现是「网页里莫名多了一次右键」。
var popupHWND atomic.Uint64

// openPopup 在露面之前登记句柄（systray 那条线程据此判断「有没有菜单正开着」）。
func openPopup(hwnd windows.Handle) { popupHWND.Store(uint64(hwnd)) }

// closePopup 收起时注销，且必须在 DestroyWindow 之前。
func closePopup() { popupHWND.Store(0) }

// popupWndProc 是这一族的窗口过程。签名必须正好是 NewCallback 要的四个 uintptr。
func popupWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	h := windows.Handle(hwnd)
	p := activePopup
	if p == nil || p.hwnd != h {
		return defWindowProc(h, uint32(msg), wParam, lParam)
	}
	switch uint32(msg) {
	case wmPaint:
		p.paint(h)
		return 0
	case wmEraseBkgnd:
		// 不擦：内容全在 WM_PAINT 里画。先擦一次就会闪一块系统底色（在我们没填满的那一圈角上）。
		return 1
	case wmSetCursor:
		// lParam 低 16 位是命中代码。客户区之外（这张窗没有标题与边框，正常不会走到）交回默认，
		// 免得我们把「不属于任何一行」的那一圈也统一成箭头之外的东西。
		if uint16(lParam) == htClient && p.setCursor() {
			return 1 // TRUE：光标已由我们定下，DefWindowProc 别再按类光标改回去
		}
		return defWindowProc(h, uint32(msg), wParam, lParam)
	case wmMouseMove:
		p.onMove()
		return 0
	case wmLButtonUp:
		p.onLeftUp()
		return 0
	case wmRButtonDown:
		// 与原生同一条：再点一次右键是收起，不是重弹。
		p.finish("")
		return 0
	case wmKeyDown:
		p.onKey(uint32(wParam))
		return 0
	case wmKillFocus:
		// 焦点没了（用户去点别家窗）。这一格同时是 SetCapture 失败那一条退路：那种机器上
		// 「点了别家就把菜单关掉」只有这一个证据。
		p.finish("")
		return 0
	case wmAppDismiss:
		// 「开着的时候又点了一次右键」，由 systray 那条线程投进来（queuePopupMenu）。
		// 原生在这一格的回答是**收起**，不是重弹一张，也不是「再点没反应」。
		p.finish("")
		return 0
	}
	return defWindowProc(h, uint32(msg), wParam, lParam)
}

// ───────────────────────── 对外那一句 ─────────────────────────

// errPopupNoCursor 与 errPopupNoWindow 是「这一次右键弹不出菜单」的两种原因。
//
// 为什么把原因分开放而不是并成一句「弹层起不来」：这一族报给用户的只有那一行字，而
// 「读不到鼠标在哪」与「窗口造不出来」的下一步完全不同 —— 前者几乎只在远程桌面的断开会话里出现，
// 后者是窗口类或 GDI 出了问题，要查的是启动那一段。
var (
	errPopupNoCursor = errors.New("读不到鼠标位置（GetCursorPos 失败）")
	errPopupNoWindow = errors.New("自绘弹层的窗口没造出来")
)

// showPopupMenu 在光标处弹出这张菜单，**阻塞**到用户做完一个决定。
//
// 回来的两个值：chosen 是那一行的 id（空串 = 用户没选：Esc / 点外面 / 失焦）；
// err 只在这一次什么都没弹出来时非空 —— 调用方必须把它报出去，理由写在 tray_fyne_windows.go
// 顶上那一句：「按下去什么都不发生」是这一族最贵的四个字。
//
// items 是 BuildMenu 的产物（九行恒定那条不变式由 BuildMenu 自己守住）。这里不重排、不增删，
// 只做「量字 → 布局 → 画 → 收决定」，所以菜单该有几行、哪一行灰着，仍然只有一处说得出。
func showPopupMenu(items []Item) (string, error) {
	if len(items) == 0 {
		return "", errors.New("菜单是空的（BuildMenu 给了零行）")
	}
	cur, ok := cursorPos()
	if !ok {
		return "", errPopupNoCursor
	}
	if err := registerPopupClass(); err != nil {
		return "", err
	}
	dpi := popupDPI()
	work := workAreaFor(cur)

	// 先量字再造窗：CreateWindowEx 要宽度，宽度要量出来的文字，而量字只要一个屏幕 DC。
	hdc := getDC(0)
	if hdc == 0 {
		return "", errors.New("拿不到屏幕 DC（GetDC 失败），没法量字")
	}
	font := createPopupFont(dpi)
	entries := measureEntries(hdc, font, items)
	releaseDC(0, hdc)
	if font == 0 {
		return "", fmt.Errorf("造不出弹层字体（CreateFont 失败），DPI=%d", dpi)
	}

	l := layoutPopup(popupMetricsCSS, entries, dpi, cur, work)
	hwnd, err := createPopupWindow()
	if err != nil {
		deleteObject(font)
		return "", err
	}

	p := &popupState{hwnd: hwnd, dpi: dpi, layout: l, font: font, hover: -1}
	p.newGDI()
	activePopup = p
	defer func() {
		closePopup() // 必须在 DestroyWindow 之前，理由写在 popupHWND 那一格上
		activePopup = nil
		procReleaseCapture.Call()
		procDestroyWindow.Call(uintptr(hwnd))
		p.freeGDI()
		deleteObject(font)
	}()

	openPopup(hwnd)
	showPopupWindow(hwnd, &l)
	// 菜单出现的那一瞬，光标正压在窗上却还一次都没动过 —— WM_SETCURSOR 要等鼠标移动才派发，
	// 不主动设一次，用户看到的是箭头，与他要的「手型」差一格。setCursor 按命中（点在不在菜单里）
	// 决定箭头或手型，复用它而不是另写一个 SetCursor 调用 —— 那一格被 TestPopupCursorCoversTheWholeMenu
	// 钉成「全文件只有一处」（见 popup_shape_windows_test.go），多一处就是两个答案、页面那条
	// cursor:pointer 对上了哪一处再也说不清。
	p.setCursor()
	p.track()
	return p.chosen, nil
}

// ───────────────────────── 类注册与造窗 ─────────────────────────

// popupClassRegistered 存住 NewCallback 造的函数指针：它一旦被 GC，系统线程跳进去就是随机地址
// （本包 enumWindows 那一段讲的正是这一条，代价相同）。类是**进程级**登记一次的，
// 所以这一格也得活到进程结束。
var popupClassRegistered bool

// 两枚系统光标与上面那一格同寿命：LoadCursor 对 IDC_* 交回的是**系统共享**的光标句柄，
// 不许 DestroyCursor，所以也不进 popupState 的 freeGDI（那里删的是我们自己造的那些 GDI 对象）。
// 0 = 没取到（只有远程桌面断开会话那一类机器上才会），取不到时那一格交回默认，见 setCursor。
var (
	popupCursorArrow uintptr
	popupCursorHand  uintptr
)

// loadSystemCursor 取一枚系统自带光标。第二个参数是 MAKEINTRESOURCE(id)：那个数**就是**句柄值，
// 不指向任何内存 —— 传成指针反而会读成一枚野地址。
func loadSystemCursor(id int) uintptr {
	r, _, _ := procLoadCursor.Call(0, uintptr(id))
	return r
}

func registerPopupClass() error {
	if popupClassRegistered {
		return nil
	}
	name, err := syscall.UTF16PtrFromString(popupWindowClass)
	if err != nil {
		return err
	}
	popupCursorArrow = loadSystemCursor(idcArrow)
	popupCursorHand = loadSystemCursor(idcHand)
	wc := wndClassEx{
		Style:       csHRedraw | csVRedraw,
		LpfnWndProc: windows.NewCallback(popupWndProc),
		HInstance:   getModuleHandle(),
		// 类光标是**兜底**：WM_SETCURSOR 接管客户区之后它只管非客户区与「我们没接管到的那一格」。
		// 留 0 也让箭头照样出来（DefWindowProc 的默认），但那等于把「这张窗默认是什么光标」
		// 这件事交给运气，而手型那一枚是我们真的在管的。
		HCursor:       windows.Handle(popupCursorArrow),
		LpszClassName: name,
	}
	wc.CbSize = uint32(unsafe.Sizeof(wc))
	if r, _, e := procRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		return fmt.Errorf("登记弹层的窗口类失败：%w", e)
	}
	popupClassRegistered = true
	return nil
}

func createPopupWindow() (windows.Handle, error) {
	name, err := syscall.UTF16PtrFromString(popupWindowClass)
	if err != nil {
		return 0, err
	}
	// 位置与尺寸先给 0：真正的矩形在 showPopupWindow 里一次落地（那时才算得出宽度）。
	r, _, _ := procCreateWindowEx.Call(
		uintptr(wsExTopmost|wsExTool),
		uintptr(unsafe.Pointer(name)),
		0, uintptr(wsPopup),
		0, 0, 0, 0,
		0, 0, uintptr(getModuleHandle()), 0)
	if r == 0 {
		return 0, errPopupNoWindow
	}
	return windows.Handle(r), nil
}

// showPopupWindow 把窗口搬到算好的那块、按圆角裁一次，然后露面并抓住鼠标。
//
// 三处的顺序都不能换：
//   - 先定尺寸再 ShowWindow：反过来是「在默认位置闪一下再跳过去」，而这张菜单每秒可能被点好几次，
//     闪一下是用户看得见的那种粗糙；
//   - SetWindowRgn 在 ShowWindow 之前：之后裁就是一次可见的方角→圆角跳变；
//   - SetWindowRgn **成功之后不许再 DeleteObject**：文档写的是「成功则区域归窗口所有」，
//     自己再删是双重释放；只有失败那次归我们，那条路要删，否则每次右键漏一枚区域对象。
//
// 抢前台是**尽力而为**：抢不到时菜单照样在屏幕上、照样能用鼠标点（topmost + SetCapture），
// 少的只有键盘那一条，差别写在 onKey 上面。
func showPopupWindow(hwnd windows.Handle, l *popupLayout) {
	b := l.Bounds
	procSetWindowPos.Call(uintptr(hwnd), topmostHWND(),
		uintptr(b.Left), uintptr(b.Top), uintptr(b.width()), uintptr(b.height()), 0)

	// 一张方角菜单的裁剪区域就是矩形 —— 圆角那一族（CreateRoundRectRgn）随 radius 一起退场了，
	// 理由写在 popup_style.go 顶上那段「为什么圆角是删不是留着填 0」。
	rgnRaw, _, _ := procCreateRectRgn.Call(0, 0, uintptr(b.width()), uintptr(b.height()))
	if rgnRaw != 0 {
		if ret, _, _ := procSetWindowRgn.Call(uintptr(hwnd), rgnRaw, 1); ret == 0 {
			deleteObject(rgnRaw) // 失败：区域还归我们，不删就是每次右键漏一枚
		}
	}
	showWindow(hwnd, swShow)
	setForegroundWindow(hwnd)
	procSetCapture.Call(uintptr(hwnd))
}

// topmostHWND 是 Win32 的 HWND_TOPMOST（-1，作为句柄值）。
func topmostHWND() uintptr { return ^uintptr(0) }

// ───────────────────────── 读数：DPI / 工作区 / 光标 ─────────────────────────

// popupDPI 交回**本进程实际生效**的每英寸像素数（96 = 100%）。
//
// 【为什么用 GetDeviceCaps 而不是 GetDpiForWindow/GetDpiForSystem】后两条是 Win10 1607 起的，
// 而本进程有没有 DPI 感知取决于**谁链进来了**：带桌面壳的构建里 wails 的 init 调过一次
// SetProcessDPIAware（模块 pkg/application/init_windows.go，读过源码），于是这里读到 144 这类真值，
// 弹层按它放大、文字锐利；不带壳的托盘构建没人调过，进程是 DPI-无感知的，这里读到 96 ——
// 而那种情况下系统本来就把我们的窗口按 150% 位图放大，菜单的**几何**仍然对（只是文字发虚）。
// 一句话：这一个读数自动跟着进程的姿态走，不骗布局。
//
// 不去够那条「无论如何都把进程声明成 Per-Monitor V2」的路：那是把整个进程（包括那张 Wails 窗
// 和它里面的 WebView2 内容）的缩放姿态换掉，不是这一轮该动的东西。
func popupDPI() int {
	hdc := getDC(0)
	if hdc == 0 {
		return 96
	}
	defer releaseDC(0, hdc)
	r, _, _ := procGetDeviceCaps.Call(uintptr(hdc), logPixelsX)
	if int32(r) <= 0 {
		return 96
	}
	return int(int32(r))
}

// workAreaFor 交出光标所在那块屏的**可用**矩形（不含任务栏）。
//
// 读不到时的退路是整块虚拟屏，而不是「不夹」也不是「失败就不弹」：那条退路最多让菜单压住任务栏
// 一格，而「右键没有菜单」是这一族最贵的那四个字。
func workAreaFor(p popupPoint) popupRect {
	pt := winPoint{X: int32(p.X), Y: int32(p.Y)}
	// MonitorFromPoint 吃**按值传的 POINT**：amd64/arm64 上 uintptr 正好装下那两个 int32。
	// 本包的交叉编译矩阵里没有 windows/386（那条早就在 sqlite 那一格上退场了），
	// 所以这里不必为 4 字节的 uintptr 再绕一次 —— 但要留着这句话，改矩阵的人需要知道。
	mon, _, _ := procMonitorFromPoint.Call(uintptr(unsafe.Pointer(&pt)), monitorNearest)
	if mon != 0 {
		mi := monitorInfo{}
		// cbSize 必须在调用之前设成结构体自身的字节数，否则一律回 FALSE **且不报错** ——
		// 与 desktop/geometry_windows.go 里 windowPlacement 那条是同一个坑、同一种表现。
		mi.CbSize = uint32(unsafe.Sizeof(mi))
		if r, _, _ := procGetMonitorInfo.Call(mon, uintptr(unsafe.Pointer(&mi))); r != 0 {
			return popupRect{
				Left: int(mi.RcWork.Left), Top: int(mi.RcWork.Top),
				Right: int(mi.RcWork.Right), Bottom: int(mi.RcWork.Bottom),
			}
		}
	}
	return popupRect{
		Left:   sysMetric(smXVirtualScreen),
		Top:    sysMetric(smYVirtualScreen),
		Right:  sysMetric(smXVirtualScreen) + sysMetric(smCXVirtualScr),
		Bottom: sysMetric(smYVirtualScreen) + sysMetric(smCYVirtualScr),
	}
}

func sysMetric(idx int) int {
	r, _, _ := procGetSystemMetrics.Call(uintptr(idx))
	return int(int32(r))
}

func cursorPos() (popupPoint, bool) {
	var pt winPoint
	if r, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); r == 0 {
		return popupPoint{}, false
	}
	return popupPoint{X: int(pt.X), Y: int(pt.Y)}, true
}

func getDC(h uintptr) uintptr {
	r, _, _ := procGetDC.Call(uintptr(h))
	return r
}

func releaseDC(h, hdc uintptr) { procReleaseDC.Call(h, hdc) }

func getModuleHandle() windows.Handle {
	r, _, _ := procGetModuleHandle.Call(0)
	return windows.Handle(r)
}

// ───────────────────────── 字体与量字 ─────────────────────────

// createPopupFont 造出这一轮用的那一枚字体。
//
// 高度取 **-scalePx(fontPx)**（负数）：正数问的是「整行含内部 leading 多高」，负数问的才是
// 「字号多大」，而 CSS 的 font-size 说的就是后者。取错方向的后果不是崩，是整张菜单的行距
// 与页面**看起来**不一样 —— 又回到「两张脸」。
func createPopupFont(dpi int) uintptr {
	px := scalePx(popupMetricsCSS.fontPx, dpi)
	face, err := syscall.UTF16PtrFromString(popupFontFace)
	if err != nil {
		return 0
	}
	r, _, _ := procCreateFont.Call(
		uintptr(int32(-px)), 0, 0, 0, fwNormal, 0, 0, 0,
		defaultCharset, outDefaultPrecis, clipDefaultPrecis,
		antialiasedQuality, ffDontCare, uintptr(unsafe.Pointer(face)))
	return r
}

// measureEntries 把每一行的文字量成物理像素宽，交给 layoutPopup。
//
// 分隔线那一行不量（TextW 留 0）：它没有文字，参与宽度的话菜单右边会多一条空白。
// 这条规矩在纯判据侧也有一格钉着（TestSeparatorTextWidthDoesNotWidenTheMenu），这里是它的
// **执行侧** —— 两处都得对：量字这一侧漏了不会让那一格红，判据那一侧改了也拦不住这里。
func measureEntries(hdc, font uintptr, items []Item) []popupEntry {
	out := make([]popupEntry, 0, len(items))
	for _, it := range items {
		e := popupEntry{Item: it}
		if !it.Separator && font != 0 {
			e.TextW = textWidth(hdc, font, it.Label)
		}
		out = append(out, e)
	}
	return out
}

func textWidth(hdc, font uintptr, s string) int {
	buf, err := syscall.UTF16FromString(s)
	if err != nil || len(buf) <= 1 {
		return 0
	}
	old := selectObject(hdc, font)
	var sz winSize
	// 长度传 len(buf)-1：UTF16FromString 尾巴那个 0 不属于文字，算进去就多量出一个字的空白。
	procGetTextExtentPoint.Call(uintptr(hdc), uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)-1), uintptr(unsafe.Pointer(&sz)))
	selectObject(hdc, old)
	return int(int32(sz.Cx))
}

// ───────────────────────── 画 ─────────────────────────

// newGDI 一次造好这一轮反复要用的那几枚对象。
//
// 【为什么不在每次 WM_PAINT 里现造现删】一次鼠标移动就是一次重画，一秒几十次。
// 每次画都造删四枚 GDI 对象的话，漏删哪一格谁也不会发现，而发现时是「桌面画不出东西了」
// 这种整台机器级别的故障 —— 用户此刻正在看的那张菜单只是最后一个症状。
func (p *popupState) newGDI() {
	p.brPanel = createSolidBrush(popupPanel)
	p.brHover = createSolidBrush(popupHover)
	p.brStroke = createSolidBrush(popupStrokeColor)
	p.penBorder = createPen(p.dpi, 1, popupBorder)
}

func (p *popupState) freeGDI() {
	for _, o := range []uintptr{p.brPanel, p.brHover, p.brStroke, p.penBorder} {
		deleteObject(o)
	}
}

func createSolidBrush(c rgb) uintptr {
	r, _, _ := procCreateSolidBrush.Call(uintptr(c.gdi()))
	return r
}

// createPen 造一枚宽度为 cssWidth 的实线笔，现在只剩外面那一圈描边用它。
// 宽度在这里就换算成**物理像素**：CSS 那 1px 在 150% 上是 2px，不换算的话高 DPI 机器上
// 那圈边会比页面里的细一档 —— 单位口径与 popup_style.go 同一条（CSS 数只活在那一份里）。
func createPen(dpi, cssWidth int, c rgb) uintptr {
	w := scalePx(cssWidth, dpi)
	if w < 1 {
		w = 1
	}
	r, _, _ := procCreatePen.Call(uintptr(psSolid), uintptr(w), uintptr(c.gdi()))
	return r
}

// fillRect 用当前笔刷填满 [left..right-1] × [top..bot-1]，坐标口径与 layout 一致（右下都不含）。
// 调用方必须先挂 NULL_PEN，否则那一圈由笔描出来。
//
// 【那两个 +1 是本族实测出来的，不是凑数】GDI 的 Rectangle 挂 NULL_PEN 时**不画最后一列与
// 最后一行**：离屏画布 GetPixel（2026-10-12，本包的 popup_pixels_windows_test.go）量到
// Rectangle(5,32,145,60) 只落到 x=143、y=58 —— 悬停条比它那一行矮一像素、右沿短两像素；
// 而一条 1 高的分隔线矩形是**一个像素都不着墨**，表现是托盘菜单里分组之间那道线整条不见了。
// 挂着真笔（底框那一条）时那一圈本来就要由笔描，所以那里直接用 procRectangle 而不是这里。
func fillRect(hdc, left, top, right, bot uintptr) {
	procRectangle.Call(hdc, left, top, right+1, bot+1)
}

func (p *popupState) paint(hwnd windows.Handle) {
	var ps winPaint
	hdc, _, _ := procBeginPaint.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	p.draw(hdc)
	procEndPaint.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&ps)))
}

// draw 照着 layout 画一遍。
//
// 【坐标系只有一种】窗口自己从 (0,0) 起，行矩形在 layout.Rows[i].Top 里本来就是相对顶边的，
// 所以这里一次都不出现 Bounds.Top —— 混进绝对坐标的表现是「菜单整体往上跑出屏幕」，
// 而它只在从下沿往上弹的那一格才看得见。
func (p *popupState) draw(hdc uintptr) {
	l := p.layout
	w := l.Bounds.width()
	left := uintptr(l.itemLeft())
	right := uintptr(l.itemRight())

	oldBrush := selectObject(hdc, p.brPanel)
	oldPen := selectObject(hdc, p.penBorder)
	// 底：一块方角矩形，填充 = --popup-panel，描边 = --popup-border。
	// 外沿的**裁剪**归 SetWindowRgn（那之外系统根本不画），这里的 Rectangle 管的是颜色。
	// 这一格**不走 fillRect**：挂的是真笔，右、下那两条沿由笔描出来（实测四角回到的都是
	// --popup-border）。改成 +1 就把那两条沿推到客户端外面一像素、被窗口区域裁掉，
	// 表现是右边和下边没有描边。
	procRectangle.Call(hdc, 0, 0, uintptr(w), uintptr(l.Bounds.height()))

	procSetBkMode.Call(hdc, uintptr(transparent))
	oldFont := selectObject(hdc, p.font)

	for i, row := range l.Rows {
		top := row.Top
		bot := row.Top + row.Height
		if row.Item.Separator {
			// 分隔线走**填充**而不是一条线笔：高度天然是 1 物理像素，且不需要为它单独换算一枚笔宽。
			// 横跨整块内容（left..right，不再各让出一个 itemPadH）：2026-10-12 换形时照的
			// 是微信托盘那张 —— 它的线是从左沿拉到右沿的。
			oldSepBrush := selectObject(hdc, p.brStroke)
			oldSepPen := selectObject(hdc, getStock(nullPen))
			mid := top + row.Height/2
			fillRect(hdc, left, uintptr(mid), right, uintptr(mid+1))
			selectObject(hdc, oldSepPen)
			selectObject(hdc, oldSepBrush)
			continue
		}
		hovered := i == p.hover && row.Selectable
		if hovered {
			oldHB := selectObject(hdc, p.brHover)
			oldHP := selectObject(hdc, getStock(nullPen))
			// 与分隔线同一条路：整行的**填充**。走 procRectangle 会少掉最后一列与最后一行，
			// 于是高亮条比它那一行矮一像素 —— 而这条差在 96dpi 下是「底下露出一道深色细缝」。
			fillRect(hdc, left, uintptr(top), right, uintptr(bot))
			selectObject(hdc, oldHP)
			selectObject(hdc, oldHB)
		}
		p.drawText(hdc, row, top, bot, hovered)
	}

	selectObject(hdc, oldFont)
	selectObject(hdc, oldPen)
	selectObject(hdc, oldBrush)
}

// drawCheck 已经整删（2026-10-12）：那张菜单换成微信托盘的形状之后，文字前不再留任何一栏，
// 而「开机自启」的态本来就写在标签里（「（已开启）」/「（未开启）」，见 autostartItem，
// 每种现值各有说法那条判据仍然逐条钉着它）。Item.Checked 留着：它是菜单模型的一部分
// （与 Win32 的 MF_CHECKED 对应，也是 PlanMenu 增量改行的比较项之一），只是不再单独画。

func (p *popupState) drawText(hdc uintptr, row popupRow, top, bot int, hovered bool) {
	if row.Item.Label == "" {
		return
	}
	buf, err := syscall.UTF16FromString(row.Item.Label)
	if err != nil {
		return
	}
	l := p.layout
	rc := winRect{Left: int32(l.TextX), Top: int32(top), Right: int32(l.itemRight()), Bottom: int32(bot)}
	color := popupText
	switch {
	case !row.Selectable:
		color = popupTextDim // 灰掉的那一行用 --text-dim：页面里没有第二种灰法，这里也不许发明
	case hovered:
		color = popupTextStrong
	}
	procSetTextColor.Call(hdc, uintptr(color.gdi()))
	// DT_NOPREFIX：地址那一行里有 `\\` 之类的串，默认那一条会把 `&` 认成助记符、把 `&&` 吃掉半个。
	procDrawText.Call(hdc, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)-1),
		uintptr(unsafe.Pointer(&rc)), uintptr(dtLeft|dtVCenter|dtSingleLine|dtNoPrefix|dtEndEllipsis))
}

// ───────────────────────── 消息循环与命中 ─────────────────────────

// track 是这一段自己的模态消息循环：菜单开着的时候，这一条线程只服务这一件事。
//
// 出口只有两个：WM_QUIT（finish 调 PostQuitMessage 送进来的）与 GetMessage 自身出错。
// 出错那一格**当收起处理**而不是重进循环：GetMessage 的 -1 通常是这张窗在中间被销毁了，
// 继续转就是一条不吃 CPU 也不放手的死循环，而它的表现是「托盘再也点不动」。
func (p *popupState) track() {
	var m winMsg
	for {
		r, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int16(r) < 0 || r == 0 {
			return
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func (p *popupState) onMove() {
	cur, ok := cursorPos()
	if !ok {
		return
	}
	p.setHover(p.layout.hoverRow(cur))
}

// setCursor 把「光标形状」这一格接回「点在不在菜单里」：菜单里一律手型，外面箭头。
//
// 用户裁定（2026-10-08）：整张菜单都是手型 —— 灰行、分隔线与留白也一样。与高亮/点选用的
// hoverRow 是两份决定：hoverRow 答「该点亮/执行哪一行」（灰行与分隔线给 -1），这里只答
// 「指针是不是压在菜单上」（hitRow 的 inside）。分开的代价如实写在这里：压在灰行上是手型、
// 点下去菜单保持打开（见 onLeftUp），与「手型 = 能点」的第一印象差一格；以前手型只跟可点行
// （hoverRow >= 0），那是 #101 的形状，用户这次把它改成了整层。
//
// 为什么在这里再量一次位置，而不是直接读 p.hover：WM_SETCURSOR 排在 WM_MOUSEMOVE **之前**，
// 拿 p.hover 会让光标慢一行 —— 最露骨的现场是「指针已经移出菜单、手型还挂在最后一行上」。
func (p *popupState) setCursor() bool {
	want := popupCursorArrow
	if cur, ok := cursorPos(); ok && popupCursorHand != 0 {
		if _, inside := p.layout.hitRow(cur); inside {
			want = popupCursorHand
		}
	}
	if want == 0 {
		return false
	}
	procSetCursor.Call(want)
	return true
}

// setHover 只在真的换了行时才重画：每次鼠标移动都 InvalidateRect 的话，
// 菜单会在鼠标划过时以刷新率闪一整轮（而 WM_PAINT 那一趟是整窗重画）。
func (p *popupState) setHover(idx int) {
	if p.hover == idx {
		return
	}
	p.hover = idx
	// 第三个参数 FALSE = 不先擦背景，与 WM_ERASEBKGND 那一格同一条规矩。
	procInvalidateRect.Call(uintptr(p.hwnd), 0, 0)
}

func (p *popupState) onLeftUp() {
	cur, ok := cursorPos()
	if !ok {
		p.finish("")
		return
	}
	// 「点中了哪一行」与高亮读同一份决定（hoverRow）；光标形状是另一份决定 —— 整张菜单里
	// 一律手型（用户裁定 2026-10-08），手型只问「点在不在菜单里」，不问那一行能不能点。
	if idx := p.layout.hoverRow(cur); idx >= 0 {
		p.finish(p.layout.Rows[idx].Item.ID)
		return
	}
	if _, inside := p.layout.hitRow(cur); !inside {
		// 在菜单外抬起 = 收起。这一格**依赖 SetCapture**：没拿到捕获时消息压根不来，
		// 那条退路是 wmKillFocus（写在它上面）。
		p.finish("")
		return
	}
	// 压在分隔线或灰行上：保持打开，什么都不做。随手关掉会让用户以为是自己点歪了，
	// 而这一族最贵的四个字是「按了没反应」—— 至少这里他知道菜单还在。
}

// onKey 是上下键、回车与 Esc。
//
// 【一条要说明的可用性差别】键盘消息要这张窗真的拿到焦点才进得来。我们 ShowWindow 之后调过
// 一次 SetForegroundWindow，托盘那种「从别家应用里点一下」的上下文里通常能成（systray 自己弹
// 原生菜单前调的就是同一条，见它的 showMenu），但**那不是保证** —— 前台锁按进程最近输入判。
// 抢不到时的表现只是「键盘没反应」，鼠标那一条路（移动、点选、点外面收起）完全不依赖焦点，
// 因为它靠 SetCapture。这一格在真机上量过之前记 [未验]。
func (p *popupState) onKey(vk uint32) {
	switch vk {
	case vkDown, vkUp:
		delta := 1
		if vk == vkUp {
			delta = -1
		}
		p.setHover(p.layout.moveSelection(p.hover, delta))
	case vkReturn:
		if p.hover >= 0 && p.hover < len(p.layout.Rows) && p.layout.Rows[p.hover].Selectable {
			p.finish(p.layout.Rows[p.hover].Item.ID)
		}
	case vkEscape:
		p.finish("")
	}
}

// finish 结束这一次弹层：记下决定，再给自己这条线程投一枚 WM_QUIT 让 track 回来。
//
// 幂等那一格不是装饰：wmKillFocus 与鼠标抬起可以在同一轮里前后脚到（点别家窗的那一刻我们先
// 收到 LBUTTONUP，再失去焦点）。没那道闸，第二次 finish 会把第一次的 chosen 抹成空 ——
// 表现是「我明明点中了退出，菜单没了，服务还在跑」。
func (p *popupState) finish(chosen string) {
	if p.done {
		return
	}
	p.done = true
	p.chosen = chosen
	procPostQuitMessage.Call(0)
}

// ───────────────────────── 薄封装 ─────────────────────────

func defWindowProc(h windows.Handle, msg uint32, wParam, lParam uintptr) uintptr {
	r, _, _ := procDefWindowProc.Call(uintptr(h), uintptr(msg), wParam, lParam)
	return r
}

func selectObject(hdc, obj uintptr) uintptr {
	r, _, _ := procSelectObject.Call(hdc, obj)
	return r
}

// deleteObject 对 0 句柄直接跳过：CreateSolidBrush 失败回 NULL，把 NULL 交给
// DeleteObject 只是让 GDI 记一次「无效句柄」，不值得为它在每条收尾路径上分支。
func deleteObject(obj uintptr) {
	if obj == 0 {
		return
	}
	procDeleteObject.Call(obj)
}

func getStock(idx int) uintptr {
	r, _, _ := procGetStockObject.Call(uintptr(idx))
	return r
}
