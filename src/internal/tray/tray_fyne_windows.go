//go:build windows

package tray

import (
	"context"
	"errors"
	"runtime"
	"strconv"
	"sync"
	"time"

	"fyne.io/systray"

	"github.com/mowen/mowen-go/src/internal/brandmark"
)

// 托盘的实现层，Windows 一侧：图标、点击的分派交给 fyne.io/systray；**右键那张菜单自 #99 起是我们
// 自己画的**（popup_windows.go），屏幕上再也看不到库里那张 HMENU 菜单。
//
// 为什么值得引这一份依赖而不是继续手写：手写那一截（RegisterClassEx / CreateWindowEx /
// Shell_NotifyIcon / TrackPopupMenu / 定时器去歧义单击与双击 / DIB 造 HICON）约六百行，
// 而且**每一条系统规矩都要有人重新踩一遍**。真实的一例：explorer 重启后要按
// wmTaskbarCreated 重登记图标，旧实现没做——任务栏进程重启一次图标就地消失，
// 服务还在跑但用户再也找不到那个把手。systray 做了这一条。
//
// 自绘弹层不在这一退让之内：它没有跨进程登记、没有图标、没有回调去歧义，范围比整只托盘
// 小一个数量级，而它是**换不掉的那一条路** —— HMENU 在系统手里，能改的只有主题、字体和
// 所有者绘制，给不出「与主页面一致」的那张深色卡片（#97 量的正是这件事）。
//
// 零 cgo 是这次能换的前提（它的 Windows 文件只有 syscall，没有 #import），
// 于是 CGO_ENABLED=0 与 windows/amd64、windows/arm64、linux 三档交叉编译都原样保住。
// 代价是说得出名字的：macOS 那侧的实现是 Objective-C（cgo），所以本文件带 windows 构建约束，
// 而 systray 只在带这个约束的文件里被引用（TestSystrayImportIsWindowsOnly 钉住这一条）。

// trayReadyWait 是「图标到底挂没挂上」的等待上限。
//
// 为什么必须有上限而不是等下去：systray 把初始化失败**咽进了 stdlib log** ——
// registerSystray 里 initInstance / createMenu 出错都是 log.Printf 之后直接 return，
// 既不返回给调用方，onReady 那一刻也就永远不会来。桌面构建的 stderr 是黑的，那句话等于没说。
// 而没有桌面会话的机器（服务会话、断开的远程桌面）恰好就是「NIM_ADD 被拒」那一类，
// 此刻唯一的可见证据是**它没来**。
//
// 所以这一句把契约换了个方向拿回来：超时即当作挂不上，Run 返回错误，宿主记一行日志然后
// 照常服务。旧的 Win32 实现是从 NIM_ADD 的返回值直接知道这件事的；两条路给宿主的承诺一样 ——
// 没挂上图标就是没挂上，别拿「降级成功」那一套糊过去。（这一句在 2026-10-07 之前的下半句是
// 「控制台不藏」：那时宿主收到错误后靠留着那张黑窗给人读解释，而黑窗那一族已经整删。）
const trayReadyWait = 5 * time.Second

// trayRefreshEvery 是重取现值、写回菜单与角标的周期。
//
// 【#99 之后这一拍真正管的是什么，说清楚】屏幕上那张右键菜单是弹层自己画的，它的内容在
// **弹出那一刻现取**（showPopup），不再依赖这一拍。这一拍还照旧写的是三样：提示文字、角标、
// 以及 systray 那张（现在看不见的）菜单对象的属性。后两样必须继续维护 —— 图标与提示文字的
// 宿主就是这一层的 SetIcon/SetTooltip，那张表则留着与弹层同一份 BuildMenu 产物，
// 两边任何一侧停下都会让另一侧漂。
//
// 一秒这个数是这么定的：登录项被别人改（HTTP 面上点一下）、服务起来或停掉，
// 都要在一秒内反映到角标与提示文字上；而一个 tick 做的事是一次注册表读加若干次「真的变了才写」，
// 代价可以忽略。
//
// **执行**从来不用缓存 —— invoke 每次点击都重新读一遍现值再决定动作。
const trayRefreshEvery = time.Second

// 两枚图标的槽位。一次画好、之后只换：EncodeICO 要把八档尺寸逐档画出来，128/256 那两档
// 还走 PNG(BestCompression)，跟着每秒的 tick 重画是白吃一次桌面帧。
const (
	iconSlotNormal = iota
	iconSlotAlert
)

// errLoopEnded 是「消息循环自己结束了，而宿主没让它结束」。
//
// 现实的那一条路径是注销登录 / explorer 结束：窗口随之销毁，循环退出。
// 报成错误而不是返回 nil，是因为此刻服务还活着而托盘没了 —— 用户看不到任何区别，
// 运维必须在关闭日志里读到这一行，否则下一次「托盘呢」的报障只能从零查起。
var errLoopEnded = errors.New("托盘的消息循环提前结束（shell 注销或图标被系统摘掉），服务本身不受影响")

// popupQueue 是「右键点图标」排队的长度。
//
// 为什么要有队列而不是直接在回调里干活：systray 的 tappedRight 是在**消息循环线程**
// 上被调的（wndProc 里一句 `fn()`），在那里面做任何阻塞的事 —— 读注册表、画菜单 ——
// 都是把整个托盘冻住，连「退出」那一行都点不动（菜单行的点击之所以各有一条协程收，就是这个原因）。
// 为什么发送不阻塞：阻塞发送在点击协程正忙时会把消息循环卡在那一下上，与上面那条同罪。
//
// 左键不走这条队：2026-10-08 那次「左键与右键共用同一张自绘菜单」试下来，用户要的还是
// 「一下直达主窗体」—— 2026-10-19 起左键改回「打开/隐藏主界面」（见 queueIconClick），
// 弹层只归右键。队列只需要一格：连点两下右键，第二下该由弹层自己收（开着就收、没开就弹），
// 而不是排进一条「等着再弹一次」的队 —— 原生在那一格的回答是「已经开着了，这一句不该再弹」。
const popupQueue = 1

// Run 起托盘图标并阻塞，直到 ctx 被取消或用户点了「退出」。
//
// LockOSThread 必须由**调用 systray.Run 的这个 goroutine** 自己做。systray 包的 init() 里
// 也有一句 LockOSThread，但那锁的是跑包初始化的主 goroutine，与我们这个 goroutine 无关。
// 少这一句的后果不是报错，而是「图标在、右键菜单弹不出来」：窗口建在 A 线程上，
// GetMessage 在 B 线程那个空队列上转圈 —— Go 调度器会在系统调用之间把 goroutine 挪走。
// 这一族最难查的现场换实现之后依然存在（旧实现同一句话写在 runLoop 上），所以留着。
func Run(ctx context.Context, deps Deps) error {
	if !Supported() {
		return ErrUnsupported
	}
	if err := deps.Validate(); err != nil {
		return err
	}
	t := &fyneTray{deps: deps, ready: make(chan struct{}), loopDone: make(chan struct{}),
		popups: make(chan struct{}, popupQueue)}

	// 右键点图标的收件协程，也是**弹层自己的线程**。
	//
	// LockOSThread 在这里不是照抄上面那条协程的样式，是硬要求：弹层要 RegisterClassEx +
	// CreateWindowEx + 一段自己的 GetMessage 循环，而 Win32 的窗归**造它的那条线程**，
	// 消息也只能由那条线程的队列派。少这一句，Go 调度器会在系统调用之间把这条 goroutine 挪走，
	// 现场是「菜单弹出来了但一次都点不中」——与托盘图标那一族同一个形状。
	//
	// 常驻（for range）而不是每次右键起一条：弹层的消息循环是模态的，一条线程一次只服务一张菜单。
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		for range t.popups {
			t.showPopup()
		}
	}()

	go func() {
		defer close(t.loopDone)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		// 两个钩子都只许挂在这条协程里（消息循环启动之前、与它同一条线程）：tappedLeft 与
		// tappedRight 在库里都是**全局函数指针**，写在 systray.Run 之后就是两条线程无同步地
		// 读写同一个指针。
		//
		// 2026-10-08 起右键走我们自己的弹层，顶掉库里 wt.showMenu() 那一步 —— HMENU 那张菜单
		// 在系统手里，样式接口只有主题、字体和所有者绘制，给不出我们要的那张同源弹层卡片
		// （2026-10-10 起是深色圆角）。这条门是单向的（弹菜单的函数是私有的，从外面调不回来），
		// 所以「顶掉原生菜单」不再是禁令，而是这一轮的**机制**：判据从「绝对不许注册」收窄成
		// 「注册了就必须自己把菜单画出来、并且把失败报出来」，钉在
		// TestSecondaryHookReplacesTheNativeMenuAndReportsFailure 那一格里。
		// 左键那一个钩子不弹菜单：它是「打开/隐藏主界面」（见 queueIconClick）。
		systray.SetOnTapped(t.queueIconClick)
		systray.SetOnSecondaryTapped(t.queuePopupMenu)
		// onExit 留空：循环真正结束的证据是上面那个 close，不是这个回调
		// （库里 quit() 与 WM_DESTROY 都会走 onExit，走哪条、先后如何取决于退出路径）。
		systray.Run(t.onReady, func() {})
	}()

	select {
	case <-t.ready:
	case <-t.loopDone:
		// 连图标都没挂上，循环就退了。
		return errLoopEnded
	case <-time.After(trayReadyWait):
		t.stop()
		<-t.loopDone
		return errors.New("等不到托盘就绪（" + trayReadyWait.String() +
			" 内没有回执）——这个会话里可能没有通知区域；具体原因在 systray 写往 stderr 的那一行里")
	case <-ctx.Done():
		t.stop()
		<-t.loopDone
		return ctx.Err()
	}

	ticker := time.NewTicker(trayRefreshEvery)
	defer ticker.Stop()
	for {
		select {
		case <-t.loopDone:
			return errLoopEnded
		case <-ctx.Done():
			t.stop()
			// 循环自己收尾。它可能卡在「右键菜单还开在屏幕上」这类同步轨道里 —— 上限留给
			// 宿主的 Shutdown（tray_cli 那边等 3s 就继续关服务）：一层壳不该把关闭流程挂死。
			<-t.loopDone
			return ctx.Err()
		case <-ticker.C:
			t.refresh()
		}
	}
}

// fyneTray 是这一侧的全部状态。
//
// 与旧实现的关键差别：这里没有「消息循环线程独占的字段」了。onReady 跑在 systray 自己起的
// goroutine 上，每次点击跑在所属那一行的 goroutine 上，刷新跑在 Run 的 goroutine 上，
// 三者都会碰 tracked / applied / alert / tooltip，所以这几张表由 mu 保护。
// 换句话说：这把锁不是装饰，是换实现之后**真的有多个线程同时读写这几张表**。
//
// 约定（写在代码里而不是靠人记）：mu 之内只调 systray 的建表/改属性，
// 不调任何宿主注入的闭包（State / Actions / Notify）—— 抱着锁走进注册表或浏览器 spawn，
// 等于让另外两条线程排在一次外部调用后面，而它们的现场正是「图标点不动」。
type fyneTray struct {
	deps Deps

	ready    chan struct{}
	readyOne sync.Once
	loopDone chan struct{}

	mu      sync.Mutex
	icons   [][]byte // 槽位见 iconSlotNormal / iconSlotAlert，onReady 里一次画好
	tracked []*systray.MenuItem
	applied []Item
	alert   bool
	tooltip string

	// popups 是「图标上那一次点击（左键或右键）」的收件通道，长度只有 1
	// （为什么是 1，见 popupQueue）。收的那条协程同时是**弹层自己的线程**，见 Run 里那一块。
	popups chan struct{}

	// failNote 是「这一句刷新失败已经为哪一句话说过」。判据本体（refreshSays）住在没有构建
	// 约束的那一侧，所以它有行为用例；这里只负责「什么时候问它、说完把什么写回去」。
	//
	// 为什么另起一把 noteMu 而不是复用 mu：两条锁的规矩不一样。mu 之内只许调 systray 的
	// 建表/改属性（抱着它走进 State 就是让点击与刷新排在一次注册表读后面），而这里要的正好
	// 相反 —— 读格子、写格子要在锁内，**把话交出去要在锁外**。
	//
	// 为什么这份格子非锁不可（一条被行为用例纠正过的判断）：refresh 有两个调用者，
	// Run 的 ticker 那一支与 perform 里「点完自启立刻重读」那一支，那是两条不同的 goroutine。
	noteMu   sync.Mutex
	failNote string
}

// onReady 是 systray 确认「图标已经挂上」之后调用的那一次。
//
// 顺序是刻意的：先画图标、先摆菜单，最后才放行 ready。反过来的表现是「等回执的那一侧已经
// 往下走了、图标却还是一枚通用图标」或「图标有了但菜单是空的」，
// 而这两样都是这一族里最像坏了的样子。
func (t *fyneTray) onReady() {
	t.mu.Lock()
	t.icons = [][]byte{brandmark.EncodeICO(), brandmark.EncodeICOAlert()}
	t.mu.Unlock()
	// 常态图标与 exe / 网页图标是**同一串字节**（都出自 brandmark.EncodeICO），
	// 这条同源关系由 static_icon_parity 那一族逐字节比对钉着。
	systray.SetIcon(t.icons[iconSlotNormal])

	// 第一份现值：读不到就用零值。理由写在 snapshotOrZero —— 「服务未就绪」是真话的一半，
	// 「这一行不见了」是假话（旧实现第一次读取失败时留下的正是后者）。
	t.apply(t.deps.snapshotOrZero())

	t.readyOne.Do(func() { close(t.ready) })
}

// refresh 重取现值并写回。读不到时**保留上一张菜单**：清空会让用户以为整个功能坏了，
// 而这一次读取失败不代表没有现值（与 Deps.State 的注释同一条口径）。
//
// 同一个失败只报一次（判据本体见 refreshSays，为什么必须掐在这里写在它上面）：这一支是一秒一拍，
// 不掐的话一个「读不到注册表」的机器就是一天 86,400 行 WARN，而真正要看的那一句被埋在里面。
// 掐的是重复，不是重试 —— 换了内容的失败照说，读取恢复后再坏也照说（forgetFailures 那一支）。
func (t *fyneTray) refresh() {
	st, err := t.deps.State()
	if err != nil {
		if t.sayOnce(err.Error()) {
			t.deps.report("读不到服务状态", err.Error())
		}
		return
	}
	t.apply(st)
	t.forgetFailures()
}

// sayOnce 问「这一句该不该说」并把答案记回格子。话不在锁内交出去（规矩写在 noteMu 那一段）。
func (t *fyneTray) sayOnce(fact string) bool {
	t.noteMu.Lock()
	defer t.noteMu.Unlock()
	say, next := refreshSays(t.failNote, fact)
	t.failNote = next
	return say
}

// forgetFailures 在读取成功后清掉格子：下一次再坏是同一次故障之外的另一件事，要重新说一次。
func (t *fyneTray) forgetFailures() {
	t.noteMu.Lock()
	defer t.noteMu.Unlock()
	t.failNote = ""
}

// apply 把一份现值写成菜单 + 角标 + 提示文字，而且只写真的变了的那几行。
//
// 「变了才写」不是省 CPU：SetIcon / SetTooltip 走的是 NIM_MODIFY，每改一次 shell 就重登记一次，
// 通知区域跟着重排 —— 图标在别家之间跳位置是用户看得见的那一类毛病。
// 菜单行的属性同理：改一次就 DrawMenuBar 一次，正开着的菜单会闪。
func (t *fyneTray) apply(st State) {
	next := BuildMenu(st)

	t.mu.Lock()
	plan := PlanMenu(t.applied, next)
	switch {
	case plan.Rebuild && len(t.applied) == 0:
		t.rebuild(next)
	case plan.Rebuild:
		// 形状变了而屏幕上已经有一张菜单：这里**不重建**。
		// 原因不是懒。Remove() 会 close 那一行的 ClickedCh，而 systray 的 wndProc 在
		// 另一个线程上往那个 channel 非阻塞发送 —— 用户正点着的那一行撞上重建，
		// 就是消息循环线程上的「send on closed channel」panic，整个服务跟着没掉。
		// 形状是 BuildMenu 的不变式（TestBuildMenuShapeIsFixed 钉住九行与 id 顺序），
		// 走到这一格说明那条围栏被撞了，而此刻正确的做法是保留旧菜单并报出来。
		rows := len(next)
		t.mu.Unlock()
		t.deps.report("菜单形状变了，已保留上一张",
			"新的 BuildMenu 有 "+strconv.Itoa(rows)+" 行，与屏幕上那张对不上；"+
				"运行期重建会与点击竞态（会崩掉宿主），所以只报不改")
		return
	default:
		for _, e := range plan.Edits {
			t.edit(e)
		}
	}
	t.applied = append([]Item(nil), next...)

	if tip := Tooltip(st); tip != t.tooltip {
		t.tooltip = tip
		systray.SetTooltip(tip)
	}
	if want := AutostartNeedsAlert(st.Autostart); want != t.alert {
		t.alert = want
		if len(t.icons) > iconSlotAlert {
			slot := iconSlotNormal
			if want {
				slot = iconSlotAlert
			}
			systray.SetIcon(t.icons[slot])
		}
	}
	t.mu.Unlock()
}

// rebuild 按 next 的形状从零挂一张菜单，并给每一行配一条收点击的 goroutine。
func (t *fyneTray) rebuild(next []Item) {
	t.tracked = make([]*systray.MenuItem, len(next))
	for i, it := range next {
		if it.Separator {
			systray.AddSeparator()
			continue
		}
		// Checkbox 版而不是 AddMenuItem：Windows 上两者都会画勾，差别在 mac / linux
		// （那里只有前者带复选语义）。现在不接那两个平台，但用同一个构造函数就等于
		// 日后接线时不会出现「Windows 有勾、别的平台没勾」这种分叉。
		mi := systray.AddMenuItemCheckbox(it.Label, "", it.Checked)
		if !it.Enabled {
			mi.Disable()
		}
		t.tracked[i] = mi
		// 每行一条 goroutine：systray 的 wndProc 是**非阻塞**投递（没人收就丢事件），
		// 所以收的一端必须常驻。Remove 会 close 这个 channel，for-range 随之退出，
		// 重建不会攒下读到旧 id 的僵尸协程。
		go func(id string, ch chan struct{}) {
			for range ch {
				t.perform(id)
			}
		}(it.ID, mi.ClickedCh)
	}
}

// edit 把一行的属性写成新样子。调用方（PlanMenu）已经保证只有真的变了才走到这里。
func (t *fyneTray) edit(e ItemEdit) {
	if e.Index >= len(t.tracked) {
		return // 不变式的第二道：形状没判出重建却短了，宁可跳过这一行也不越界
	}
	mi := t.tracked[e.Index]
	if mi == nil {
		return // 分隔线那格没有对象
	}
	mi.SetTitle(e.Item.Label)
	if e.Item.Enabled {
		mi.Enable()
	} else {
		mi.Disable()
	}
	if e.Item.Checked {
		mi.Check()
	} else {
		mi.Uncheck()
	}
}

// queueIconClick 是 systray 在**消息循环线程**上调的那一句：左键点图标 = 打开主界面
// （窗已经摆在屏幕上时把它收起），不再弹出菜单 —— 弹层只归右键（2026-10-19 起改回这一格）。
//
// 分派可能阻塞（读注册表、起窗），而这里是 systray 的消息循环线程：另起协程去 perform，
// 与菜单行点击的收件协程同一条规矩。菜单正开着时只把菜单收起就收工 —— 那一下不该既收菜单
// 又开窗（两件事互相抢现场：收起还没走完窗就弹出来）。跨线程递 wmAppDismiss 的理由与
// queuePopupMenu 那一条相同。
func (t *fyneTray) queueIconClick() {
	if h := popupHWND.Load(); h != 0 {
		procPostMessage.Call(uintptr(h), wmAppDismiss, 0, 0)
		return
	}
	go t.perform(IDIconClick)
}

// queuePopupMenu 是 systray 在**消息循环线程**上调的那一句（库的 tappedRight 与左键那一个是同一个
// wndProc 里派发的），所以它同样只做一次不阻塞的动作。
//
// 【两条分支，一条是收起、一条是排队】
//   - 屏幕上已经有一张开着的菜单：这一句的正确答案是**把它收起**，不是再弹一张。原生菜单在
//     那一格的回答就是这个（再点右键是 toggle），我们照抄。话不能直接写进 popupState ——
//     那几格只归弹层自己那条线程读写（见 popupState 顶上那一段），而这里是另一条线程；
//     PostMessage 到弹层的句柄就是 Win32 的跨线程正路，消息会落进它自己的循环里再处理。
//   - 没有菜单开着：排一次队，由那条常驻协程去弹。
func (t *fyneTray) queuePopupMenu() {
	if h := popupHWND.Load(); h != 0 {
		procPostMessage.Call(uintptr(h), wmAppDismiss, 0, 0)
		return
	}
	select {
	case t.popups <- struct{}{}:
	default:
		// 挤不进队只有一种走法：那条协程正在起（或正在收）一张菜单，而队里已经有一句等着。
		// 那一刻菜单**一定会出现**，所以说一句「右键没排进去」是假话 —— 与左键那一族相反，
		// 这里静默是设计。判据钉在 TestPopupMenuQueueIsNeverBlocking：不许阻塞发送，也不许
		// 在这一格里喊话。
	}
}

// showPopup 弹这一轮的菜单，并把用户选中的那一行交给 perform。
//
// 它跑在弹层自己那条 LockOSThread 的协程上，**不是** systray 的消息循环线程 —— 所以这里可以
// 阻塞：整段弹层从弹出到收起都是阻塞的（那一段消息循环就在 showPopupMenu 里面转），
// 而 systray 的图标和菜单行在此期间照常响应。这一句是 #99 换掉 HMENU 之后新长的位置，
// 放错线程的现场是「菜单弹出来了，但托盘图标连同它自己的菜单一起冻住」。
//
// 【菜单内容取的是这一刻的现值，不是缓存】旧的轮询（trayRefreshEvery）是为了为原生菜单刷出
// 属性变化，那份刷现在还在（systray 的菜单对象仍然要维护，见 rebuild/edit）。这里改成
// 「弹出那一刻现取」是回到旧实现那条更准的口径：勾与灰不灰在用户点开的那一瞬就该是真话。
// 读不到时退回零值而不是不弹 —— 零值那一行写的是「服务未就绪」，是真话的一半，而「右键没有菜单」
// 是假话（同 snapshotOrZero 那一段的取舍）。要紧的不是这一份读数：**动作**在 invoke 里重新读一遍，
// 所以判据与执行不会因为这份缓存而走偏。
func (t *fyneTray) showPopup() {
	chosen, err := showPopupMenu(BuildMenu(t.deps.snapshotOrZero()))
	if err != nil {
		// 这一句必须说：自绘弹层没有「系统兜底」那一条退路（原生菜单已经被我们顶掉了），
		// 它失败的结果就是点了图标什么都没发生 —— 这一族最贵的四个字。
		t.deps.report("托盘菜单没弹出来", err.Error())
		return
	}
	if chosen == "" {
		return // Esc / 点了菜单外 / 失焦：这不是失败，别报
	}
	t.perform(chosen)
}

// perform 是「用户从弹出的菜单里选了某一行」的落点。
//
// 图标上的左键不再走这里（2026-10-08 起左键只负责弹出菜单），只有菜单项的点击才会进入。
// 接线漏一处的表现是「按下去什么都不发生」，所以这里仍然只汇到 invoke 一条路径。
func (t *fyneTray) perform(id string) {
	refresh, err := invoke(id, t.deps)
	if err != nil {
		t.deps.report(actionTitle(err), err.Error())
		return
	}
	if refresh {
		// 写完必须重读现值再刷菜单与角标：SetAutostart 返回 nil 不等于登记真的落上了
		// （与 HTTP 面、CLI 同一条口径）。等下一个 tick 也算对，但用户此刻正盯着那一行。
		t.refresh()
	}
}

// stop 让托盘收尾：先收起还开着的菜单，再摘图标，并让 systray 自己那条消息循环退出。
//
// 那一句收起不是装饰：宿主此刻正在收尾（关服务、冲日志），而那张 topmost 的临时窗会一直留在
// 屏幕上到进程结束 —— 中间那几秒它已经没人能点了（perform 走的是正在结束的这条通道），
// 用户看到的是一张「点了没反应的菜单」。投 wmAppDismiss 而不是直接 DestroyWindow：
// 那张窗归弹层自己那条线程，跨线程的正路只有消息队列（同 queuePopupMenu 那一条）。
//
// systray.Quit 是 quitOnce 保护的**进程级一次性**动作，所以一个进程只该跑一个托盘
// —— 这一条由单实例锁（按数据根互斥）与 startTray 只调一次共同保证。
// 第二次调用它会静默地什么都不做，表现就是「关了又开着」。
func (t *fyneTray) stop() {
	if h := popupHWND.Load(); h != 0 {
		procPostMessage.Call(uintptr(h), wmAppDismiss, 0, 0)
	}
	systray.Quit()
}
