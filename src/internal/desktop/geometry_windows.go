//go:build windows && desktop

package desktop

// 这一半是真的动那张窗：读那块虚拟屏幕、把窗口搬到记住的位置、然后把之后的每一次移动
// 抄回盘上。判据（哪些形状能用、回不回得来、该不该搬）全在 geometry.go 那一份纯函数里，
// 本文件只做翻译 —— 翻译错了会表现为「窗口跑到屏幕外」，而那只有真窗口才量得出来，
// 所以它不进任何一份纯函数用例，由 scratch 那侧的实机复验钉着。

import (
	"context"
	"os"
	"syscall"
	"time"
	"unsafe"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/mowen/mowen-go/src/internal/common"
)

// geometryStopWait 是「等那条抄录协程收摊」的上限。窗口收掉之后没有任何东西值得让退出序列
// 再等下去，所以这里是等一会儿而不是等到底 —— 协程此刻可能正卡在一次读窗或一次写盘上，
// 上限保证坏掉的那一次最多拖住退出序列半秒，而不是把停机变成挂死。
const geometryStopWait = 500 * time.Millisecond

// 系统度量里那块虚拟屏幕的四个索引（user32 GetSystemMetrics）。索引写死数字：x/sys 那份
// 常量表里没有这一族（GetSystemMetrics 本身都没导出），而这四个值在 Windows 上二十年没变过。
const (
	smXVirtual  = 76
	smYVirtual  = 77
	smCXVirtual = 78
	smCYVirtual = 79
)

// SetWindowPos 的两个位：不动 z 序、不抢前台。恢复位置那一步只该把窗放回原处，
// 不该在这一刻把用户正在用的另一个程序压下去。
const (
	swpNoZOrder   = 0x0004
	swpNoActivate = 0x0010
)

// wailsWindowClass 是 Wails 给那张主窗注册的类名。按类名找而不是按标题找：标题是用户改得了
// 的产品名，而这一族要的从来是「本进程那一张」。
const wailsWindowClass = "wailsWindow"

var (
	user32                       = syscall.NewLazyDLL("user32.dll")
	gdi32                        = syscall.NewLazyDLL("gdi32.dll")
	procGetSystemMetrics         = user32.NewProc("GetSystemMetrics")
	procFindWindowExW            = user32.NewProc("FindWindowExW")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	procGetWindowPlacement       = user32.NewProc("GetWindowPlacement")
	procSetWindowPlacement       = user32.NewProc("SetWindowPlacement")
	procSetWindowPos             = user32.NewProc("SetWindowPos")
	procGetDesktopWindow         = user32.NewProc("GetDesktopWindow")
	procMonitorFromWindow        = user32.NewProc("MonitorFromWindow")
	procMonitorFromPoint         = user32.NewProc("MonitorFromPoint")
	procGetMonitorInfoW          = user32.NewProc("GetMonitorInfoW")
	procGetDC                    = user32.NewProc("GetDC")
	procReleaseDC                = user32.NewProc("ReleaseDC")
	procGetDeviceCaps            = gdi32.NewProc("GetDeviceCaps")
)

// logPixelsX 是 GetDeviceCaps 那个「水平方向每英寸像素数」的索引。
const logPixelsX = 88

// 这一族自己动的那几条 user32 调用（找窗、问那张窗「放下时」的矩形、搬窗、问工作区：按桌面
// 窗口问主屏那一条、
// 按一个点问就近那块屏那一条）全都是 NT 时代
// 就在的函数，没有「老系统上这条 API 还没有」那一档风险 —— 那是 GetDpiForSystem（Win10 1607
// 起）才有的问题。DPI 自 2026-10-23 起要问了（见 systemDPI），走的仍是 NT 时代那一条
// GetDC+GetDeviceCaps，不是 GetDpiForSystem；「不再问 DPI」那一句指的是**抄形状**那一条
// （见 currentGeometry：读回来就是物理像素，不需要换算），不是整族。

// selfWindow 找本进程那张主窗的句柄，找不到回 0（这一刻还没有窗，或者窗已经销毁）。
//
// 为什么要自己找：形状那两头不再走 Wails（见 currentGeometry），于是就缺一个句柄可指，而
// v2.16 既不导出 HWND、也不给「窗口还活着」的探针。类名 + 本进程 pid 两条一起认，唯一性够：
// 一个数据根只有一个进程（单实例锁），一个进程只画一张主窗。
//
// 每次现问、不缓存：句柄在窗销毁之后就是野值，而缓存要么加锁要么漏一条竞态；复问的代价是
// 两条 API，每秒最多五次。
func selfWindow() uintptr {
	cls := syscall.StringToUTF16Ptr(wailsWindowClass)
	me := os.Getpid()
	var after uintptr
	for {
		r, _, _ := procFindWindowExW.Call(0, after, uintptr(unsafe.Pointer(cls)), 0)
		hwnd := uintptr(r)
		if hwnd == 0 {
			return 0
		}
		var pid uint32
		procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if int(pid) == me {
			return hwnd
		}
		after = hwnd
	}
}

// winRect 是 Win32 的 RECT（四个 int32：左、上、右、下）。
type winRect struct {
	Left, Top, Right, Bottom int32
}

// windowPlacement 是 Win32 的 WINDOWPLACEMENT。length 必须在调用之前设成结构体自身的字节数，
// 否则 GetWindowPlacement 一律回 FALSE **且不报错** —— 与下面 monitorInfo.cbSize 同一个坑、
// 同一种表现：不是红，是读数永远「拿不到」，于是这一族整条失忆。
type windowPlacement struct {
	length, flags, showCmd uint32
	ptMin, ptMax           point
	rcNormal               winRect
}

// normalRect 读那张窗**放下时（还原之后）该在的**矩形：屏幕绝对坐标、物理像素。
//
// 为什么不是 GetWindowRect（这一族原来用的那一条）：那一条答的是「此刻屏幕上占着哪一块」，
// 而最大化时那块就是整份工作区 —— 实测 2582x1562@-11,-11，同一次会话里用户真正放下的是
// 1200x840@180,135（scratch/t81/drive81.py）。把前者当普通尺寸抄回盘上，等于把用户放下的
// 位置抹掉：他点还原、下次开机，窗口回到默认居中位。rcNormalPosition 装的正是系统自己替我们
// 存的那一份还原矩形，最大化/最小化都不动它，于是「读形状」与「落地形状」两头只需一种读数。
//
// 读不到（句柄已失效）回 false，让采样那一步把这一刻当「没有可信形状」。
func normalRect(hwnd uintptr) (x, y, w, h int, ok bool) {
	var wp windowPlacement
	wp.length = uint32(unsafe.Sizeof(wp))
	rc, _, _ := procGetWindowPlacement.Call(hwnd, uintptr(unsafe.Pointer(&wp)))
	if rc == 0 {
		return 0, 0, 0, 0, false
	}
	r := wp.rcNormal
	return int(r.Left), int(r.Top), int(r.Right - r.Left), int(r.Bottom - r.Top), true
}

// setNormalRect 只换那张窗的还原矩形，**不动它此刻的状态**。
//
// showCmd 必须原样带回去而不是硬写成「普通」：那一位是「现在是最小化/最大化/普通」，写死了
// 会让一张正在最大化的窗在这一次调用之后缩回普通状态 —— 用户要的是「窗还挂在最大化上，
// 但它还原之后该落的地方变了」。
//
// 先问后写：只改 rcNormal，其余四位（flags/两个 pt）保持系统此刻的值。
func setNormalRect(hwnd uintptr, x, y, w, h int) bool {
	var wp windowPlacement
	wp.length = uint32(unsafe.Sizeof(wp))
	if rc, _, _ := procGetWindowPlacement.Call(hwnd, uintptr(unsafe.Pointer(&wp))); rc == 0 {
		return false
	}
	wp.rcNormal = winRect{Left: int32(x), Top: int32(y), Right: int32(x + w), Bottom: int32(y + h)}
	r, _, _ := procSetWindowPlacement.Call(hwnd, uintptr(unsafe.Pointer(&wp)))
	return r != 0
}

// setWindowRect 一次调用放下整个矩形。
//
// 一次调用是重点：分成「先尺寸后位置」两次的话，中间那一帧窗口是「旧位置 + 新尺寸」，
// 而它可能正好落在屏幕外 —— 用户看见的是窗口自己跳了一下。也正因为一次到位，Wails 那两句
// 各自的怪脾气（SetSize 会先读当前位置、SetPosition 把入参加在本显示器工作区左上角之上）
// 都不再是我们的问题。负坐标直接传：Win32 那三个入参是 32 位有符号，截低 32 位即可，
// 而副屏在主屏左边时负坐标是常态。
func setWindowRect(hwnd uintptr, x, y, w, h int) bool {
	r, _, _ := procSetWindowPos.Call(hwnd, 0,
		uintptr(x), uintptr(y), uintptr(w), uintptr(h),
		uintptr(swpNoZOrder|swpNoActivate))
	return r != 0
}

// systemMetrics 读一条系统度量。返回值是 int（失败为 -1、没屏幕时为 0），
// 而 syscall 交回来的是 uintptr ⇒ 必须按 32 位有符号绕一圈，否则 -1 会变成 4294967295，
// 于是「读不到」在判据那里长得像一块宽到离谱的屏幕，恢复位置那道闸门就此常开。
func systemMetrics(index uintptr) int {
	r, _, _ := procGetSystemMetrics.Call(index)
	return int(int32(uint32(r)))
}

// virtualScreen 读所有显示器拼出来的那个外接矩形（物理像素、绝对坐标，与 normalRect 量的
// 是同一套货币 —— 判据、盘上那份 JSON、这两条读数四处同一个单位，谁也不需要换算）。
//
// 拿不到（驱动还没起来、远程会话里那条 API 回 0）时回一份零值：判据据此把「恢复位置」整条
// 放弃，窗口留在 Wails 自己的居中位。猜的方向只有保守那边可接受 —— 搬错了地方用户今天
// 就找不到窗口，而不搬只是今天回到默认位。
func virtualScreen() VirtualScreen {
	return VirtualScreen{
		X: systemMetrics(smXVirtual),
		Y: systemMetrics(smYVirtual),
		W: systemMetrics(smCXVirtual),
		H: systemMetrics(smCYVirtual),
	}
}

// monitorDefaultToPrimary 是 MonitorFromWindow 的那一条查找标志：桌面窗口句柄永远在
// 主显示器上，所以这一格回的就是主显示器（拿不到屏幕信息时也回一个"最近"的，不会回 0）。
const monitorDefaultToPrimary = 1

// monitorInfo 是 Win32 的 MONITORINFO。cbSize 必须在调用之前设成结构体自身的字节数，
// 否则 GetMonitorInfoW 一律回 FALSE —— 那一位是这一族唯一的版本协商，设错了不会报错，
// 只会让读数一直"拿不到"，于是开窗前的那一夹静默退化成不夹。
type monitorInfo struct {
	cbSize    uint32
	rcMonitor winRect
	rcWork    winRect
	flags     uint32
}

// monitorDefaultToNearest 是 MonitorFromPoint 的那一条查找标志：那份形状原来所在的那块屏
// 被拔掉时，回的是「离那个点最近」的一块 —— 正是换显示器之后该把窗夹回去的那一份。
const monitorDefaultToNearest = 2

// point 是 Win32 的 POINT（两个 32 位有符号）。MonitorFromPoint 只吃这一个入参，
// 而它是**绝对坐标**：副屏在主屏左边时负坐标是正常输入，所以这里必须是带符号的那一种。
type point struct{ X, Y int32 }

// workAreaOfMonitor 是唯一一处做 MONITORINFO 那一步的地方：cbSize 必须在调用之前设成结构体
// 自身的字节数，否则 GetMonitorInfoW 一律回 FALSE **且不报错** —— 设错了的表现不是红，是读数
// 永远「拿不到」，于是所有夹取静默退化成不夹。两处调用（按桌面窗口问主屏、按一个点问就近那块屏）
// 共用这一份，就是为了让那个坑只存在一次。
func workAreaOfMonitor(hmon uintptr) VirtualScreen {
	if hmon == 0 {
		return VirtualScreen{}
	}
	mi := monitorInfo{cbSize: uint32(unsafe.Sizeof(monitorInfo{}))}
	r, _, _ := procGetMonitorInfoW.Call(hmon, uintptr(unsafe.Pointer(&mi)))
	if r == 0 {
		return VirtualScreen{}
	}
	return VirtualScreen{
		X: int(mi.rcWork.Left),
		Y: int(mi.rcWork.Top),
		W: int(mi.rcWork.Right - mi.rcWork.Left),
		H: int(mi.rcWork.Bottom - mi.rcWork.Top),
	}
}

// systemDPI 交回**本进程实际生效**的每英寸像素数（96 = 100%），读不到回 96。
//
// 为什么开窗之前要问这一次：初始尺寸那一夹的两端是两套货币 —— Spec 的宽高是逻辑像素，
// 工作区读数是物理像素（见 fitToWorkArea 那段），把它们对齐的系数只能问操作系统。而且必须
// **在开窗之前**问：那一刻还没有句柄，Wails 之后用的那条 GetDpiForWindow 够不着。
//
// 为什么用 GetDC(NULL)+GetDeviceCaps(LOGPIXELSX) 而不是 GetDpiForSystem：与 internal/tray
// 那一份 popupDPI 同一个理由（那一条读过源码也量过），一是 NT 时代就在、不需要 Win10 1607 的
// 可用性判据；二是它自动跟着进程的 DPI 姿态走。带壳构建里 wails 的 init 调过 SetProcessDPIAware，
// 于是这里读到 144 这类真值，而 Wails 在 SetSize 里从窗口句柄问到的也是同一个数 —— 两半同值这一条
// 是这次换算成立的前提，本机实测过（scratch/areaprobe/probe.exe，aware 姿态下
// GetDeviceCaps(LOGPIXELSX)=144 且 GetDpiForWindow(桌面)=144；无感知姿态下前一条回 96，
// 那一刻两套货币本来就重合，不换算就是正确行为）。
//
// 退到 96 的方向 = 「不做换算」，也就是 2026-10-23 之前那个上限。宁留旧行为，也不要因为一次
// 失败的探测把窗缩成看不见的尺寸 —— 与本族其它读数同一个方向。
func systemDPI() int {
	hdc, _, _ := procGetDC.Call(0)
	if hdc == 0 {
		return 96
	}
	defer procReleaseDC.Call(0, hdc)
	r, _, _ := procGetDeviceCaps.Call(hdc, logPixelsX)
	if int32(r) <= 0 {
		return 96
	}
	return int(int32(r))
}

// primaryWorkArea 读主显示器**去掉任务栏**之后那块可用矩形的宽高（物理像素）。
//
// 为什么不能用上面那份 virtualScreen：那一对量的是所有显示器拼出来的外接矩形，**含**任务栏
// 那一条。拿它当上限的话，初始高度正好等于屏幕高度的窗口会把顶边压在任务栏下面（或底边压上），
// 而这一族的整个动机就是「那三枚钮第一次开机就得能点着」。
//
// 为什么走 MonitorFromWindow(GetDesktopWindow()) 而不是 SystemParametersInfoW 那一条：
// 后者答的是**调用方所在会话**的那份工作区，而桌面窗口句柄是实打实摆在哪块屏上的，
// 前者问的永远是「主显示器现在多大」。读数走这两条路在真机上量过不一致的场景
// （断开的会话里 SPI 回过一张 640x480 的幻影桌面，见 scratch/winprobe），
// 而这里的判据是「窗口会不会小到看不见」，方向上宁可读到真实的屏。
//
// 读不到时回 (0, 0)：fitToWorkArea 据此**一个都不改**，也就是回到今天这个没有上限的行为 ——
// 一次失败的探测不该把窗口弄成 0x0 那种更糟的形状。
//
// 这一条只管**开窗之前**那一步（那时还没有位置可言）。恢复路径用的是 workAreaNear：
// 那份形状可能本来就停在副屏上，按主屏夹会把一张放得下的窗每天缩一次。
func primaryWorkArea() (int, int) {
	desktop, _, _ := procGetDesktopWindow.Call()
	hmon, _, _ := procMonitorFromWindow.Call(desktop, monitorDefaultToPrimary)
	// 读不到时 workAreaOfMonitor 回零值宽高，fitToWorkArea 据此一个都不改。
	area := workAreaOfMonitor(hmon)
	return area.W, area.H
}

// primaryWorkAreaScreen 是那一对宽高配上主屏自己的原点，也就是「一块矩形」的形状 ——
// 初始形状那一步（InitialGeometry）要算居中，吃的是矩形而不是两个数。
//
// 原点写死 0,0 不是省事：Windows 里主显示器的左上角恒为整个虚拟屏幕坐标系的原点，
// 所以主屏工作区的 X/Y 只可能是 0。不再调一次 workAreaOfMonitor 的理由写在它那条上：
// MONITORINFO 的 cbSize 那个坑只许有一个生产者，多一处调用就是多一处会被抄错的地方。
//
// 读数拿不到时它回一份零值矩形，InitialGeometry 据此回 ok=false ⇒ 一个字都不动。
func primaryWorkAreaScreen() VirtualScreen {
	w, h := primaryWorkArea()
	return VirtualScreen{X: 0, Y: 0, W: w, H: h}
}

// workAreaNear 报**那个点所在（或最近）那块屏**去掉任务栏之后的矩形，绝对坐标、物理像素 ——
// 与 normalRect 量那张窗、与盘上那份 JSON 是同一套货币（见 fitRememberedInto 里那段实测比值）。
//
// 用点而不是用窗口句柄问：这一步发生在把形状贴上去**之前**，此刻窗口还在上一次落地的地方，
// 而我们要问的是「这份记忆打算落在哪块屏」。
func workAreaNear(x, y int) VirtualScreen {
	pt := point{X: int32(x), Y: int32(y)}
	hmon, _, _ := procMonitorFromPoint.Call(uintptr(unsafe.Pointer(&pt)), monitorDefaultToNearest)
	return workAreaOfMonitor(hmon)
}

// applyGeometry 把这张窗第一次露面前的形状定下来，回「真的摆上去的那一份」。
//
// 两支：盘上有可用记忆就回到用户放下的地方，没有就按主屏工作区的九成居中摆一份
// （applyInitialGeometry）。2026-10-23 之前第二支是「一个字都不动、让 Wails 那份固定尺寸生效」，
// 而那张窗在 4K 上是桌面上的一小块、在 1366×768 上又几乎顶到边 —— 用户那句「双击打开程序应该
// 根据屏幕大小显示合适的主界面」说的就是这一格。
//
// 形状这一头自己动（一次 SetWindowPos 到位），状态那一头仍然问 Wails（最大化那一位）：
// Wails 自己维护着一份「现在是不是最大化/全屏」的标记，页面那三枚钮与它同步，我们替它改
// 矩形可以、替它改状态机不行 —— 那种不一致只在点还原那一下才暴露，最难归因。
//
// 那两位的分工在最大化那一种里最明显：那种形状**不往屏幕上贴**，只往系统的还原矩形上贴
// （setNormalRect），最大化这件事仍然交给 WindowMaximise。
//
// 搬不动的时候（找不到那张窗）只说一句日志、把窗口留在 Wails 的居中位：这一族的全部价值是
// 「回到我放下的地方」，而「回到默认地方」与「搬到一个错地方」的区别就是这一句要不要硬试。
func (s *shell) applyGeometry(ctx context.Context) (WindowGeometry, bool) {
	log := common.LogOf("Desktop")
	// 账本没接线（数据根为空）只跳过读盘，不跳过下面那一次摆放：初始形状与账本无关，
	// 而「没有 rootDir 所以这张窗永远按兜底尺寸开」会是一次没人说得清的静默退化。
	saved, found := WindowGeometry{}, false
	if s.spec.GeometryFile != "" {
		saved, found = LoadGeometry(s.spec.GeometryFile)
	}
	plan := planRestore(saved, found, virtualScreen())
	if !plan.Apply {
		if found {
			// 有一份文件却没用上，只在日志里说一次：那是「记住了但没回来」唯一的线索。
			log.Infof("[desktop] 记住的窗口形状这次不可用（屏幕变了或文件被改过），按工作区摆一份")
		}
		return s.applyInitialGeometry(log)
	}
	g := plan.Geometry
	if g.Maximised {
		wailsruntime.WindowMaximise(ctx)
		// 最大化那一份盘上记的四个数字自 #81 起是「还原之后该落在哪」（见 placementRectFor），
		// 所以这里把它贴回**系统的还原矩形**那一位，而不是贴到屏幕上 —— 窗此刻仍挂在最大化。
		// 不补这一句的话，用户点还原拿到的是 Win32 自己那份（这次启动时用过的）矩形，也就是
		// 默认居中位：位置记住了、也读对了，却在看不见的那一格里丢了。
		// 夹取用同一套判据（placementRectFor → fitRememberedInto），读不到就一个字都不写：
		// 一次失败的写入不该把窗搬到谁都不知道在哪的地方。
		if placed, ok := placementRectFor(g, workAreaNear(g.X, g.Y)); ok {
			hwnd := selfWindow()
			if hwnd == 0 || !setNormalRect(hwnd, placed.X, placed.Y, placed.W, placed.H) {
				log.Infof("[desktop] 最大化那份还原矩形没写进去，这次还原回到默认位")
			}
		}
		return g, true
	}
	// 那份形状装不进**它打算落的那块屏**时才动它（放得下 ⇒ 逐字节原样，见 fitRememberedInto）。
	// 这一夹与上面 planRestore 那一条**不是同一件事**：那一条问「那份形状还回得来吗」（顶边
	// 还剩几个像素能点着），这一条问「它放不放得下」。旧形状只有前一条，所以一份 4K 上拉满的
	// 3000x2000 在拔掉外接屏的第二天会被原样贴上去，右下角整块在屏外（实测 drive58.py）。
	area := workAreaNear(g.X, g.Y)
	if fitted := fitRememberedInto(g, area); !SameShape(fitted, g) {
		log.Infof("[desktop] 记住的形状比那块屏大，这次按工作区夹了一份（%dx%d@%d,%d → %dx%d@%d,%d）",
			g.W, g.H, g.X, g.Y, fitted.W, fitted.H, fitted.X, fitted.Y)
		g = fitted
	}
	hwnd := selfWindow()
	if hwnd == 0 {
		log.Infof("[desktop] 没找到这张窗，位置没搬（用默认位置）")
		return WindowGeometry{}, false
	}
	if !setWindowRect(hwnd, g.X, g.Y, g.W, g.H) {
		log.Infof("[desktop] 那次搬窗被系统拒了，位置没变（用默认位置）")
		return WindowGeometry{}, false
	}
	return g, true
}

// applyInitialGeometry 把「没有可用记忆」的那一次摆成主屏工作区的九成、居中。
//
// 判据（九成、居中、什么时候放弃）全在纯函数 InitialGeometry 里，本函数只做翻译：读那块屏、
// 找那张窗、一次 SetWindowPos 贴上去。三条退路各自都不硬试 —— 搬错地方比不搬糟糕得多，
// 而「不搬」的结果是窗口停在 Wails 自己那份兜底尺寸的居中位上，那本来就说得过去。
//
// 这一步排在窗口第一次 Show 之前（OnStartup 那条协程里，而 Show 要等 WebView2 导航完成），
// 所以用户看不见「先按兜底尺寸闪一下、再跳到九成」那一帧；它也排在抄录协程起来之前，
// 于是这一摆**不会被记账** —— 协程第一帧读到的就是摆好的那一份，last 与它相等，
// 没动过窗口就一个字都不写盘（那一份默认位不该被钉成永久记忆）。
func (s *shell) applyInitialGeometry(log *common.Log) (WindowGeometry, bool) {
	ini, ok := InitialGeometry(primaryWorkAreaScreen())
	if !ok {
		return WindowGeometry{}, false
	}
	hwnd := selfWindow()
	if hwnd == 0 {
		log.Infof("[desktop] 没找到这张窗，初始形状没摆（用默认位置）")
		return WindowGeometry{}, false
	}
	if !setWindowRect(hwnd, ini.X, ini.Y, ini.W, ini.H) {
		log.Infof("[desktop] 初始形状那一次搬窗被系统拒了（用默认位置）")
		return WindowGeometry{}, false
	}
	return ini, true
}

// trackGeometry 抄窗口形状回盘上：静止时一秒一次，记下最后一笔之后按 200ms 追打两秒
// （两档与那段追打窗口怎么切，判据在纯函数 paceFor 里，理由也在）。
//
// 停机那一条分支**只收摊，一次都不读窗口**。这不是保守而是真机量出来的事故：geomStop 是在
// wails.Run 返回之后才关的，那一刻窗口已经销毁，而当时读尺寸走的是 Wails 的 DPI 换算
// （`winc.ScaleToDefaultDPI` = `pixels*96/GetDpiForWindow(hwnd)`，已销毁的句柄回 0）⇒
// 整数除零 panic 在这条协程里 ⇒ 整个进程带着没跑完的收尾序列一起没了（退出码 2，DB 没关、
// 日志没 flush、托盘没摘）。所以「退出前补读最后一次」这个形状比不补更糟，今天它换成了
// 「变过就立刻按 200ms 追着抄」：写进盘的一定是活着的窗口给过的形状。
// 后来读形状改成自己问那张窗的还原矩形（见 currentGeometry），销毁后的句柄只是回 FALSE、不再
// panic —— 但这条规矩留着，而且比兜底更值钱：读来的那份本来就没有意义。
//
// 于是没动过窗口就一次都不写（last 一路等于起点）：拿默认位启动、原样关掉，盘上仍然什么都
// 没有 —— 凭空产出一份账本等于把这一眼的系统默认位钉成永久记忆，用户以后换显示器都回不去。
//
// geomDone 无条件关：Run 末尾等的是这份回执，而「没有文件所以这条协程直接收摊」那一种
// 也必须有人把话说完，否则每次退出都要空等满 geometryStopWait。
func (s *shell) trackGeometry(ctx context.Context) {
	defer close(s.geomDone)
	if s.spec.GeometryFile == "" {
		return
	}
	log := common.LogOf("Desktop")
	// last 允许是「这一刻没读到可信形状」（零值）：第一次采样成功时照常写盘，
	// 而那与「记错一份」不是一回事 —— 写进去的是刚读来的真形状。
	last, _ := s.sampleGeometry(ctx)
	// moved 是「最后一次真的记下一笔」的时刻。起点直接倒拨一个追打窗口，而不是留零值：
	// 零值算出来的 time.Since 是一个饱和到 int64 上限的荒谬时长，今天它恰好也落在慢档那一支，
	// 但把开局的节奏寄托在一次溢出上不值得——开局就该慢，窗口还没被人动过。
	moved := time.Now().Add(-geometryTrail)
	// noted 是「这句失败已经为哪一份形状说过」：写盘一直坏的那几种情况下，每一拍都会重来一遍
	// 同一个失败，不挡就是每秒一行 WARN 直到进程结束（实测六秒 6 遍，判据与理由在 saveFailureSays）。
	noted := WindowGeometry{}
	// 节奏只在 for 的后置语句上算一次：continue 也走后置，所以三道闸里的任何一条放行与写盘
	// 失败都自然按「距最后一次记账过了多久」切档，不必在每个分支各写一遍（各写一遍的那一版
	// 漏掉的就是「写失败」那一条 —— 挪动明明发生了却没记上，下一拍却已经退回慢档）。
	for wait := geometryPoll; ; wait = paceFor(time.Since(moved)) {
		select {
		case <-s.geomStop:
			return
		case <-time.After(wait):
		}
		cur, ok := s.sampleGeometry(ctx)
		// 三道闸合成一条，顺序要紧：读不到（缩进任务栏、或者正在销毁）与形状不值得记，
		// 都不许动 last —— 不动，last 就还是上一次记对的那一份，而追打窗口也不被延长。
		if !ok || SameShape(cur, last) || !cur.sane() {
			continue
		}
		if err := SaveGeometry(s.spec.GeometryFile, cur); err != nil {
			// 重试照旧（last 不前进 ⇒ 下一轮同一道判据会再试一遍，盘恢复可写时那一次挪动记得上），
			// 只是同一个事实不再播报第二遍。
			if say, next := saveFailureSays(noted, cur); say {
				noted = next
				log.Warnf("[desktop] 窗口形状没存下来：%v", err)
			}
			continue
		}
		last = cur
		moved = time.Now()
		// 成功过一次 ⇒ 那句话重新变成新事实：之后哪怕同一份形状再失败也值得再说一遍。
		noted = WindowGeometry{}
	}
}

// sampleGeometry 读一份**可信**的形状；窗口缩在任务栏里、或者那一刻读不到时回 false。
//
// 不是洁癖：这一条闸门挡的是「窗不在屏幕上的那一段时间里往盘上写」。旧的一版读 GetWindowRect，
// 最小化时那条量到 (-32000, -32000)（系统把窗口挪到那个约定位置藏起来），而它照样过得了
// sane()（坐标上限放的是手改过的荒谬值，不是这种「藏起来」）⇒ 记进盘上，下一次开机
// planRestore 认它「回不来」，于是整条恢复放弃 —— 用户看见的还是「这应用不记窗口」，
// 只是这一次连他上次放下的位置都丢了。
//
// 自 #81 起读的是还原矩形，那个约定位置已经读不到了，闸门仍然留着，理由换一条但同样硬：
// 窗藏在托盘里的那一段时间里没有任何用户看得见的形状变化，而状态那一位（是否最大化）在这
// 段里可能已经和屏幕上的样子不一致 —— 那时候写盘就是拿一个没人见过的状态钉成永久记忆。
//
// 那个 recover 现在只是兜底，不再是唯一的一道：窗被销毁之后 Wails 那句 WindowGetSize 会
// 除零 panic（见 trackGeometry 里那笔账），而这一版读的是自己的 GetWindowPlacement —— 句柄失效
// 时它回 FALSE，走的是上面那条 false。留着是因为这条协程 panic 的代价是整个进程，而兜住的
// 代价是一行；Wails 也没有公开的「窗口还活着」探针可问。
func (s *shell) sampleGeometry(ctx context.Context) (g WindowGeometry, ok bool) {
	defer func() {
		if recover() != nil {
			g, ok = WindowGeometry{}, false
		}
	}()
	if wailsruntime.WindowIsMinimised(ctx) {
		return WindowGeometry{}, false
	}
	return s.currentGeometry(ctx)
}

// currentGeometry 读窗口此刻那份形状：绝对坐标 + 物理像素，与判据和盘上那份同一个单位。
//
// 为什么不走 Wails 那两个 getter（WindowGetSize / WindowGetPosition）—— 它们与判据不是同一套
// 货币，而且这条链上有两笔去不掉的账：
//   - WindowGetSize 走 `winc.ScaleToDefaultDPI` = `物理*96/GetDpiForWindow`，150% 的机器上把
//     宽度折成 2/3 交给我们；而坐标和虚拟屏幕都是物理像素。混着记的直接后果是 reachableFrom
//     拿小一号的宽去估「顶边还剩几个像素能点着」（估小），改一次显示器缩放就够踩到；
//   - 更要紧的是**往返不闭合**：那两个方向各自用截断除法（`pixels*96/dpi` 与 `pixels*dpi/96`），
//     我们在外面怎么取整都补不回来。实测把「存一次 + 恢复一次」串八趟，125% 与 150% 两档
//     最多累计缩掉 11~13px 且八趟之后仍在缩（其余各档 1~4px 后停住）—— 表现就是用户那句
//     「窗口每次开机小一点」，而它没有任何一个瞬间是坏的，只是每天坏一点。
//
// 自己量那张窗之后这两笔账都不存在：盘上那份与用户眼睛看到的那份是同一套物理像素。
// 坐标仍然是绝对坐标（还原矩形的左上角），所以也不需要 Wails 那句 SetPosition 的
// 「加在本显示器工作区左上角之上」—— 那一位在任务栏放顶上/左边的机器上是一趟一趟挪窗的根源。
//
// 最大化那一份必须单独读，不能从宽高反推（见 WindowGeometry.Maximised）：自 #81 起量的是
// **还原矩形**，最大化时它不再是「整块工作区」，而「是不是最大化」只有状态那一位知道。
func (s *shell) currentGeometry(ctx context.Context) (WindowGeometry, bool) {
	hwnd := selfWindow()
	if hwnd == 0 {
		return WindowGeometry{}, false
	}
	x, y, w, h, ok := normalRect(hwnd)
	if !ok {
		return WindowGeometry{}, false
	}
	return WindowGeometry{X: x, Y: y, W: w, H: h, Maximised: wailsruntime.WindowIsMaximised(ctx)}, true
}
