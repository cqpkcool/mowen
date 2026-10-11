//go:build windows && desktop

package desktop

// 这一格只回答一个问题：窗口显示出来之后，**用户真的看见它了吗**。
//
// 为什么必须自己问一遍：Wails 的 WindowShow 走的是 frontend.go 里 ShowWindow() 的末尾两句
// —— `w32.SetForegroundWindow(...)` 与 `w32.SetFocus(...)`，两个返回值**都不看**。
// 而 Windows 的前台锁让 SetForegroundWindow 在大多数情况下返回 FALSE：调用它的进程若不是
// 此刻的前台进程（且没人给它授权），系统只让任务栏图标闪一下，用户手上那个程序仍在前台。
// 于是「窗口从隐藏里出来了」与「用户看见它了」是两件事，只回一个布尔的话第二种失败会被
// 读成成功 —— 屏幕上什么都没变，而日志写着「已带回前台」。真机实测到的正是这一格（#54）。
//
// 为什么不复用 tray.ForegroundByPID（它做的三步与此处相同）：它把两种失败揉成一句话，
// 「这个进程没有可见窗口」与「前台锁拒绝」在调用方看来都是 error，而这两种必须说不同的话 ——
// 前者是我们自己的窗口没找着（该喊出来），后者是系统按规则拒绝（该闪任务栏并如实告知用户）。
// 这里按 wailsWindow 类名 + 本进程 pid 找自己那一张（selfWindow，与几何那一族同一个出处），
// 两步分得开。
//
// 授权那半在**另一个进程**里：被叫醒的这一个不是前台进程，它抢不到前台是规则而不是故障，
// 所以第二个实例在发请求之前调 tray.AllowForeground 把权限交过来（那是文档化的握手）。
// 交得成的时候下面这一次 SetForegroundWindow 就会被放行；交不成（用户已经切走了）就落到
// 闪任务栏那一步 —— 两条路都不弹任何额外窗体。

import (
	"os"
	"unsafe"

	"github.com/mowen/mowen-go/src/internal/common"
)

// swRestore 是 ShowWindow 的「从最小化还原」。还原必须先于抢前台：对一张最小化的窗口调
// SetForegroundWindow 只会点亮任务栏图标（tray.ForegroundByPID 那条注释记的是同一件事）。
const swRestore int32 = 9

// FlashWindowEx 的两个位：FLASHW_TRAY（闪任务栏按钮）| FLASHW_TIMERNOFG（一直闪到这张窗
// 回到前台为止，不需要谁来停）。
//
// 不闪标题栏（FLASHW_CAPTION）：抢不到前台的那一刻，这张窗很可能正被用户的程序整个盖住，
// 闪在那儿等于没闪；任务栏按钮是那一刻唯一确定看得见的地方。
const flashwTrayTimerNoFG uint32 = 0x2 | 0xC

var (
	procGetForegroundWindow = user32.NewProc("GetForegroundWindow")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	procIsIconic            = user32.NewProc("IsIconic")
	procIsWindowVisible     = user32.NewProc("IsWindowVisible")
	procShowWindow          = user32.NewProc("ShowWindow")
	procFlashWindowEx       = user32.NewProc("FlashWindowEx")
)

// flashwInfo 的字段顺序与宽度必须和 Win32 的 FLASHWINFO 一致（它是按 CbSize 交上去的）。
// 第二个字段是 HWND，在 64 位上占 8 字节并把自己对齐到 8 —— 于是 CbSize 之后有 4 字节填充，
// 整个结构 32 字节。Go 的对齐规则与此相同，所以这里不需要手写填充。
type flashwInfo struct {
	CbSize    uint32
	Hwnd      uintptr
	DwFlags   uint32
	UCount    uint32
	DwTimeout uint32
}

// raiseToForeground 把本进程那张窗送到用户眼前，回真值表示「此刻前台就是它」。
//
// 回假的时候它已经把能做的都做了（还原、抢一次前台、闪任务栏），所以调用方不必再补什么，
// 只需要**如实说话**：这一格的返回值最终会变成日志与唤醒回执里的那一句。
func raiseToForeground() bool {
	hwnd := selfWindow()
	if hwnd == 0 {
		// 业务上下文已经建立（窗口建过了）却找不到 wailsWindow 类名的那一张：这不是前台锁，
		// 是我们自己的读数出了问题。喊一句 —— 静默回假会让这一格看起来像「系统拒绝了」。
		common.LogOf("Desktop").Warnf("[desktop] 找不到本进程的主窗口（pid %d），没法判断它有没有回到前台", os.Getpid())
		return false
	}
	if foregroundWindow() == hwnd {
		return true // Wails 那一次 SetForegroundWindow 成了，不必再动
	}
	if isIconic(hwnd) {
		procShowWindow.Call(hwnd, uintptr(swRestore))
	}
	// 量到 TRUE 还不够，还要再问一遍前台是谁：这一句的返回值在「系统决定只闪一下」的那几档里
	// 也可能给 TRUE，而用户看见的事实只有 GetForegroundWindow 答得出来。
	if setForegroundWindow(hwnd) && foregroundWindow() == hwnd {
		return true
	}
	flashTaskbar(hwnd)
	return false
}

func foregroundWindow() uintptr {
	r, _, _ := procGetForegroundWindow.Call()
	return r
}

func isIconic(hwnd uintptr) bool {
	r, _, _ := procIsIconic.Call(hwnd)
	return r != 0
}

// windowVisible 问的是 WS_VISIBLE 那一位。**它不等于「用户看得见」**：最小化的窗这一位仍是真，
// 而一张被别的程序整个盖住的窗也仍是真 —— 后者是这一族不管的（前台锁那一段讲的是另一件事），
// 前者由 onScreen 折掉。
func windowVisible(hwnd uintptr) bool {
	r, _, _ := procIsWindowVisible.Call(hwnd)
	return r != 0
}

func setForegroundWindow(hwnd uintptr) bool {
	r, _, _ := procSetForegroundWindow.Call(hwnd)
	return r != 0
}

// flashTaskbar 让任务栏上那颗按钮闪起来。失败无处可退（那已经是这一条路的最后一格），
// 只记一笔：日志里能看出「连闪都没闪成」，比把回假的原因藏起来便宜。
func flashTaskbar(hwnd uintptr) {
	fi := flashwInfo{CbSize: uint32(unsafe.Sizeof(flashwInfo{})), Hwnd: hwnd, DwFlags: flashwTrayTimerNoFG}
	r, _, _ := procFlashWindowEx.Call(uintptr(unsafe.Pointer(&fi)))
	if r == 0 {
		common.LogOf("Desktop").Warnf("[desktop] 任务栏图标没能闪起来（窗口 %d）：用户手上没有任何线索", hwnd)
	}
}
