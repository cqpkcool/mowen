//go:build windows

package tray

import (
	"context"
	"fmt"
	"github.com/mowen/mowen-go/src/internal/brandmark"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Run 起托盘图标并阻塞，直到 ctx 被取消或用户点了「退出」。
//
// 整个消息循环跑在**锁定到 OS 线程**的 goroutine 上：Win32 要求窗口过程由创建该窗口的线程派发，
// 而 Go 调度器会在系统调用之间把 goroutine 换到别的线程。不锁线程的后果不是报错，
// 而是「图标在、菜单弹不出来」或偶发死锁 —— 最难查的那一类。
func Run(ctx context.Context, deps Deps) error {
	if !Supported() {
		return ErrUnsupported
	}
	if err := deps.Validate(); err != nil {
		return err
	}
	ready := make(chan func(), 1)
	result := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		result <- runLoop(deps, ready)
	}()

	var stop func()
	select {
	case stop = <-ready:
	case err := <-result:
		// 图标根本没挂上（没有桌面会话、远程桌面断开、shell 拒绝登记）。
		// 调用方记一行日志然后照常服务 —— 托盘是加分项，不是启动前置条件。
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		stop()
		return <-result
	}
}

const trayClassName = "MowenTrayMessageWindow"

// niifError 是气泡左边那枚红叉（NIIF_ERROR）。这一族动作的失败全部要显形，故只用它。
const niifError uint32 = 0x00000002

// trayApp 是一个图标实例的全部状态。所有字段只在消息循环那个线程上读写，
// 因此没有锁 —— 唯一跨线程的入口是 stop 闭包，它只往窗口里投一条 WM_CLOSE。
type trayApp struct {
	deps    Deps
	hwnd    windows.Handle
	nid     notifyIconData
	cbMsg   uint32
	hIcon   windows.Handle // 常态
	hAlert  windows.Handle // 带告警角标
	alert   bool
	items   []Item
	timerID uintptr
	// ignoreNextUp 处理一个只有真机才暴露的顺序问题：一次双击的投递顺序是
	// UP → DBLCLK → UP。最后那条 UP 若照旧走「按下后延后一个双击间隔再动」的分支，
	// 用户双击「打开主界面」之后就会看到面板又慢半拍地弹出来。
	ignoreNextUp bool
}

func runLoop(deps Deps, ready chan<- func()) error {
	t := &trayApp{deps: deps}

	// 回调消息号换一个全系统唯一的；拿不到才退到 WM_USER+1（同进程里别的窗口若也占着
	// 同一个号，会得到「菜单弹在半空、什么也没点」这类查不出来源的怪事）。
	if id := registerWindowMessage("Mowen.Tray.Callback"); id != 0 {
		t.cbMsg = id
	} else {
		t.cbMsg = trayCallbackMessage
	}

	// 两枚图标一次画好，之后只切句柄。状态变化时现画会卡住消息线程。
	size := trayIconSize()
	normal, err := newHIcon(brandmark.Render(size, false))
	if err != nil {
		return fmt.Errorf("画常态图标失败: %w", err)
	}
	alert, err := newHIcon(brandmark.Render(size, true))
	if err != nil {
		destroyIcon(normal)
		return fmt.Errorf("画告警图标失败: %w", err)
	}
	t.hIcon, t.hAlert = normal, alert

	inst := getModuleHandle()
	wcx := wndClassEx{
		CbSize:        uint32(unsafe.Sizeof(wndClassEx{})),
		LpfnWndProc:   windows.NewCallback(t.wndProc),
		HInstance:     inst,
		HIcon:         normal,
		HIconSm:       normal,
		HCursor:       loadCursor(idcArrow),
		LpszClassName: utf16Ptr(trayClassName),
	}
	// 1410（类名已注册）当作成功：本进程里 runLoop 只该跑一次，但万一跑第二次
	// （例如以后支持「无托盘→插上线再挂上」），复用同一个类名才是对的，
	// 而把它当致命错误会让托盘再也挂不上去。
	if _, err := registerClassEx(&wcx); err != nil && err != errnoClassReused {
		t.freeGDI()
		return fmt.Errorf("RegisterClassExW 失败: %w", err)
	}
	hwnd, err := createWindowEx(0, utf16Ptr(trayClassName), utf16Ptr("Mowen 托盘消息窗口"), 0,
		0, 0, 0, 0, 0, inst)
	if err != nil {
		t.freeGDI()
		return fmt.Errorf("CreateWindowExW 失败（本机没有可用的窗口站/桌面会话？）: %w", err)
	}
	t.hwnd = hwnd

	t.nid = notifyIconData{
		CbSize:           uint32(unsafe.Sizeof(notifyIconData{})),
		HWnd:             hwnd,
		UID:              1,
		UFlags:           nifMessage | nifIcon | nifTip,
		UCallbackMessage: t.cbMsg,
		HIcon:            normal,
	}
	copyUTF16(t.nid.SzTip[:], Tooltip(t.snapshotOrZero()))
	// 图标挂不上来是本包**唯一**必须让宿主知道的失败：没有桌面会话（服务会话、
	// 断开连接的远程桌面）时 shell 会直接拒绝。Run 的调用方据此记一行日志并照常起服务。
	if err := shellNotifyIcon(nimAdd, &t.nid); err != nil {
		t.freeGDI()
		destroyWindow(hwnd)
		t.hwnd = 0
		return fmt.Errorf("Shell_NotifyIcon(NIM_ADD) 被拒绝（这个会话里没有通知区域？）: %w", err)
	}

	ready <- func() {
		if isWindow(hwnd) {
			postMessage(hwnd, wmClose, 0, 0)
		}
	}
	// 图标确实挂上了才通知宿主（藏控制台那类不可逆动作的时机判据，见 Deps.OnReady）。
	// 放在 ready 之后：宿主那边先拿到「循环已经活着」这一信号，回调里即使出错也不会把 Run 卡住。
	if t.deps.OnReady != nil {
		t.deps.OnReady()
	}

	var m msg
	for getMessage(&m) {
		translateMessage(&m)
		dispatchMessage(&m)
	}

	// 顺序要紧：先摘图标，再销毁窗口。反过来的话 shell 手里留下一条指向死窗口的登记，
	// 图标会继续显示在通知区域里，直到鼠标掠过才消失 —— 一个关不掉的幽灵图标。
	_ = shellNotifyIcon(nimDelete, &t.nid)
	if isWindow(hwnd) {
		destroyWindow(hwnd)
	}
	t.freeGDI()
	return nil
}

func (t *trayApp) freeGDI() {
	if t.hIcon != 0 {
		destroyIcon(t.hIcon)
		t.hIcon = 0
	}
	if t.hAlert != 0 {
		destroyIcon(t.hAlert)
		t.hAlert = 0
	}
}

func (t *trayApp) wndProc(hwnd windows.Handle, msgID uint32, wp, lp uintptr) uintptr {
	switch msgID {
	case t.cbMsg:
		switch uint32(uint16(uint32(lp))) {
		case wmLButtonUp:
			if t.ignoreNextUp {
				t.ignoreNextUp = false
				break
			}
			// 左键不当刻动手：单击要等一个双击间隔，才分得开它是双击的前半还是本意。
			t.armSingleClick()
		case wmLButtonDblClk:
			t.cancelSingleClick()
			t.ignoreNextUp = true
			t.perform(IDOpenMain)
		case wmRButtonUp, wmContextMenu:
			t.showMenu()
		}
		return 0
	case wmTimer:
		if wp == t.timerID {
			t.timerID = 0
			t.perform(IDPanel)
		}
		return 0
	case wmDestroy:
		postQuitMessage(0)
		return 0
	}
	return defWindowProc(hwnd, msgID, wp, lp)
}

func (t *trayApp) armSingleClick() {
	t.cancelSingleClick()
	t.timerID = setTimer(t.hwnd, 1, getDoubleClickTime())
}

func (t *trayApp) cancelSingleClick() {
	if t.timerID != 0 {
		killTimer(t.hwnd, t.timerID)
		t.timerID = 0
	}
}

// snapshotOrZero 取现值；取不到返回零值。只用在提示文字这种非关键处 ——
// 菜单和动作走 perform/showMenu，那里读不到现值会**明说**，不会拿零值凑。
func (t *trayApp) snapshotOrZero() State {
	st, err := t.deps.State()
	if err != nil {
		return State{}
	}
	return st
}

// perform 是执行一个菜单动作的**唯一出口**：左键、双击、右键菜单三条路全汇到这里。
// 只留一条路是因为这三条路的差别应当只有「哪个 id」，而不是「哪一套接线」——
// 两套接线里少接一件（面板、自启、退出），表现都是那一项按下去什么都不发生。
func (t *trayApp) perform(id string) {
	st, err := t.deps.State()
	if err != nil {
		t.balloon("读不到服务状态", err.Error())
		return
	}
	actions := t.deps.Actions
	if id == IDPanel {
		if !t.deps.panelEnabled() {
			t.balloon("面板起不来", ErrNoBrowser.Error())
			return
		}
		actions.ShowPanel = func() error { return t.deps.ShowPanel(st) }
	}
	if err := Dispatch(id, st, actions); err != nil {
		t.balloon("操作没有完成", err.Error())
		return
	}
	if id == IDAutostart {
		// 写完必须重读现值再刷角标：Enable 返回 nil 不等于登记真的落上了
		// （与 HTTP 面、CLI 同一条口径）。
		if fresh, err := t.deps.State(); err == nil {
			t.refreshAlert(fresh)
		}
	}
}

func (t *trayApp) showMenu() {
	st, err := t.deps.State()
	if err != nil {
		// 读不到现值时**保留上一张菜单**：把菜单清空会让用户以为整个功能坏了。
		t.balloon("读不到服务状态", err.Error())
	} else {
		t.items = BuildMenu(st)
		t.refreshAlert(st)
	}
	if len(t.items) == 0 {
		return
	}
	menu, ok := createPopupMenu()
	if !ok {
		t.balloon("菜单弹不出来", "CreatePopupMenu 失败")
		return
	}
	for i, it := range t.items {
		if it.Separator {
			appendMenu(menu, mfSeparator, 0, nil)
			continue
		}
		flags := mfString
		if !it.Enabled {
			flags |= mfGrayed
		}
		if it.Checked {
			flags |= mfChecked
		}
		// 命令号用「下标+1」而不是 0：0 是 TrackPopupMenu 表示「什么都没选」的返回值，
		// 拿 0 当命令号会让取消菜单被当成点了第一项。
		appendMenu(menu, flags, uintptr(i+1), utf16Ptr(it.Label))
	}
	// 文档要求：TrackPopupMenu 前把本线程的窗口带到前台，否则用户点了别处之后
	// 菜单会一直挂在屏幕上不消失。
	setForegroundWindow(t.hwnd)
	pt, ok := getCursorPos()
	if !ok {
		// 拿不到光标（部分远程桌面会话）时退回屏幕左上角：至少菜单出来，
		// 静默 return 的表现是「右键没反应」。
		pt = point{X: 0, Y: 0}
	}
	cmd := trackPopupMenu(menu, tpmRightButton|tpmReturnCmd|tpmBottomAlign, pt.X, pt.Y, t.hwnd)
	destroyMenu(menu)
	if cmd <= 0 || int(cmd) > len(t.items) {
		return // 0 = 用户点了别处把菜单关掉
	}
	it := t.items[cmd-1]
	if !it.Enabled {
		return // 灰项按不到，Win32 也会把它吞掉；这里再挡一道是防 id 漂移
	}
	t.perform(it.ID)
}

// refreshAlert 按现值切换角标。只在真的变了才 NIM_MODIFY：
// 每次弹菜单都改一次 shell 登记会让通知区域重排，图标在别家之间跳位置。
func (t *trayApp) refreshAlert(st State) {
	want := AutostartNeedsAlert(st.Autostart)
	if want == t.alert {
		return
	}
	t.alert = want
	icon := t.hIcon
	if want {
		icon = t.hAlert
	}
	t.nid.UFlags = nifMessage | nifIcon | nifTip
	t.nid.HIcon = icon
	copyUTF16(t.nid.SzTip[:], Tooltip(st))
	// 切换角标失败不再往上抛：此刻用户看的已经是菜单/界面，弹一条气泡说「角标没换成」
	// 只会盖掉他正在读的那条结论。
	_ = shellNotifyIcon(nimModify, &t.nid)
}

// balloon 用托盘自己的气泡报错：报错的发起者和显示者是同一个记号，
// 用户不必去猜「刚弹出来这条是谁说的」。
func (t *trayApp) balloon(title, text string) {
	if t.deps.Notify != nil {
		t.deps.Notify(title, text)
		return
	}
	t.nid.UFlags = nifInfo
	copyUTF16(t.nid.SzInfo[:], text)
	copyUTF16(t.nid.SzInfoTitle[:], title)
	t.nid.DwInfoFlags = niifError
	_ = shellNotifyIcon(nimModify, &t.nid)
}
