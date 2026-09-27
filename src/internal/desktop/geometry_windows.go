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
	procGetSystemMetrics         = user32.NewProc("GetSystemMetrics")
	procFindWindowExW            = user32.NewProc("FindWindowExW")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	procGetWindowRect            = user32.NewProc("GetWindowRect")
	procSetWindowPos             = user32.NewProc("SetWindowPos")
)

// 这一族自己动的那三条 user32 调用（找窗、量窗、搬窗）全都是 NT 时代就在的函数，没有
// 「老系统上这条 API 还没有」那一档风险 —— 那是 GetDpiForSystem（Win10 1607 起）才有的问题，
// 而这一版根本不再问 DPI：见 currentGeometry 那一段。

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

// windowRect 读那张窗此刻的外接矩形：屏幕**绝对**坐标、**物理**像素。
// 读不到（句柄已失效）回 false，让采样那一步把这一刻当「没有可信形状」。
func windowRect(hwnd uintptr) (x, y, w, h int, ok bool) {
	var r winRect
	rc, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	if rc == 0 {
		return 0, 0, 0, 0, false
	}
	return int(r.Left), int(r.Top), int(r.Right - r.Left), int(r.Bottom - r.Top), true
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

// virtualScreen 读所有显示器拼出来的那个外接矩形（物理像素、绝对坐标，与 windowRect 量的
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

// applyGeometry 把记住的那份形状贴到刚建好的窗口上，回「贴成功时那份形状」。
//
// 形状这一头自己动（一次 SetWindowPos 到位），状态那一头仍然问 Wails（最大化那一位）：
// Wails 自己维护着一份「现在是不是最大化/全屏」的标记，页面那三枚钮与它同步，我们替它改
// 矩形可以、替它改状态机不行 —— 那种不一致只在点还原那一下才暴露，最难归因。
//
// 搬不动的时候（找不到那张窗）只说一句日志、把窗口留在 Wails 的居中位：这一族的全部价值是
// 「回到我放下的地方」，而「回到默认地方」与「搬到一个错地方」的区别就是这一句要不要硬试。
func (s *shell) applyGeometry(ctx context.Context) (WindowGeometry, bool) {
	if s.spec.GeometryFile == "" {
		return WindowGeometry{}, false
	}
	saved, found := LoadGeometry(s.spec.GeometryFile)
	plan := planRestore(saved, found, virtualScreen())
	if !plan.Apply {
		if found {
			// 有一份文件却没用上，只在日志里说一次：那是「记住了但没回来」唯一的线索。
			common.LogOf("Desktop").Infof("[desktop] 记住的窗口形状这次不可用（屏幕变了或文件被改过），用默认位置")
		}
		return WindowGeometry{}, false
	}
	g := plan.Geometry
	if g.Maximised {
		wailsruntime.WindowMaximise(ctx)
		return g, true
	}
	log := common.LogOf("Desktop")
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

// trackGeometry 抄窗口形状回盘上：静止时一秒一次，记下最后一笔之后按 200ms 追打两秒
// （两档与那段追打窗口怎么切，判据在纯函数 paceFor 里，理由也在）。
//
// 停机那一条分支**只收摊，一次都不读窗口**。这不是保守而是真机量出来的事故：geomStop 是在
// wails.Run 返回之后才关的，那一刻窗口已经销毁，而当时读尺寸走的是 Wails 的 DPI 换算
// （`winc.ScaleToDefaultDPI` = `pixels*96/GetDpiForWindow(hwnd)`，已销毁的句柄回 0）⇒
// 整数除零 panic 在这条协程里 ⇒ 整个进程带着没跑完的收尾序列一起没了（退出码 2，DB 没关、
// 日志没 flush、托盘没摘）。所以「退出前补读最后一次」这个形状比不补更糟，今天它换成了
// 「变过就立刻按 200ms 追着抄」：写进盘的一定是活着的窗口给过的形状。
// 后来读形状改成自己量 GetWindowRect（见 currentGeometry），销毁后的句柄只是回 FALSE、不再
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
			log.Warnf("[desktop] 窗口形状没存下来：%v", err)
			continue // last 不前进：下一轮同一道判据会把它再试一遍
		}
		last = cur
		moved = time.Now()
	}
}

// sampleGeometry 读一份**可信**的形状；窗口缩在任务栏里、或者那一刻读不到时回 false。
//
// 不是洁癖：最小化之后 Win32 的矩形是 (-32000, -32000)（系统把窗口挪到那个约定位置藏起来），
// 而它照样过得了 sane()（坐标上限放的是手改过的荒谬值，不是这种「藏起来」）。抄下来就等于
// 把它记进盘上，下一次开机 planRestore 认它「回不来」，于是整条恢复放弃 ——
// 用户看见的还是「这应用不记窗口」，只是这一次连他上次放下的位置都丢了。
//
// 那个 recover 现在只是兜底，不再是唯一的一道：窗被销毁之后 Wails 那句 WindowGetSize 会
// 除零 panic（见 trackGeometry 里那笔账），而这一版读的是自己的 GetWindowRect —— 句柄失效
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
// 自己量 GetWindowRect 之后这两笔账都不存在：盘上那份与用户眼睛看到的那份是同一套物理像素。
// 坐标仍然是绝对坐标（GetWindowRect 的左上角），所以也不需要 Wails 那句 SetPosition 的
// 「加在本显示器工作区左上角之上」—— 那一位在任务栏放顶上/左边的机器上是一趟一趟挪窗的根源。
//
// 最大化那一份必须单独读，不能从宽高反推（见 WindowGeometry.Maximised）：最大化时读到的是
// 工作区尺寸，存成普通尺寸会让下一次「还原」比用户放下的样子小一圈。
func (s *shell) currentGeometry(ctx context.Context) (WindowGeometry, bool) {
	hwnd := selfWindow()
	if hwnd == 0 {
		return WindowGeometry{}, false
	}
	x, y, w, h, ok := windowRect(hwnd)
	if !ok {
		return WindowGeometry{}, false
	}
	return WindowGeometry{X: x, Y: y, W: w, H: h, Maximised: wailsruntime.WindowIsMaximised(ctx)}, true
}
