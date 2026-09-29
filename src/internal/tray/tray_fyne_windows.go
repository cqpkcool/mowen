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

// 托盘的实现层，Windows 一侧：图标、右键菜单、点击的分派全部交给 fyne.io/systray。
//
// 为什么值得引这一份依赖而不是继续手写：手写那一截（RegisterClassEx / CreateWindowEx /
// Shell_NotifyIcon / TrackPopupMenu / 定时器去歧义单击与双击 / DIB 造 HICON）约六百行，
// 而且**每一条系统规矩都要有人重新踩一遍**。真实的一例：explorer 重启后要按
// wmTaskbarCreated 重登记图标，旧实现没做——任务栏进程重启一次图标就地消失，
// 服务还在跑但用户再也找不到那个把手。systray 做了这一条。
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
// 照常服务，控制台**不藏**。旧的 Win32 实现是从 NIM_ADD 的返回值直接知道这件事的；
// 两条路给宿主的承诺一样 —— 没挂上图标就绝不藏掉窗口。
const trayReadyWait = 5 * time.Second

// trayRefreshEvery 是重取现值、写回菜单与角标的周期。
//
// 为什么是轮询而不是「用户打开菜单那一刻现取」：那是旧实现的做法，而 systray 在 Windows 上
// 不提供「菜单即将弹出」这个时机 —— 库里的 TrayOpenedCh 只有 macOS 与 D-Bus 两个实现会发。
// 钩 SetOnSecondaryTapped 也不行：那个回调一旦注册就**顶替**库自己弹菜单的那一步，
// 而弹菜单的函数是私有的，于是右键再也没有菜单。
//
// 一秒这个数是这么定的：登录项被别人改（HTTP 面上点一下）、服务起来或停掉，
// 都要在一秒内反映到菜单上；而一个 tick 做的事是一次注册表读加若干次「真的变了才写」，
// 代价可以忽略。换来的口径变化要说清楚：菜单从「打开那一刻的真话」变成「一秒内的真话」。
// 但**执行**从来不用缓存 —— invoke 每次点击都重新读一遍现值再决定动作。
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
	t := &fyneTray{deps: deps, ready: make(chan struct{}), loopDone: make(chan struct{})}

	go func() {
		defer close(t.loopDone)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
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
// 顺序是刻意的：先画图标、先摆菜单，再通知宿主（OnReady → 藏控制台），最后才放行 ready。
// 反过来的表现是「黑窗没了、图标是一枚通用图标」或「图标有了但菜单是空的」，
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

	if t.deps.OnReady != nil {
		t.deps.OnReady()
	}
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
		// 形状是 BuildMenu 的不变式（TestBuildMenuShapeIsFixed 钉住八行与 id 顺序），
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

// perform 是「那一次点击」的落点：所有行、所有平台的点击都汇到这一句。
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

// stop 让托盘收尾：systray.Quit 摘掉图标，并让它自己那条消息循环退出。
//
// systray.Quit 是 quitOnce 保护的**进程级一次性**动作，所以一个进程只该跑一个托盘
// —— 这一条由单实例锁（按数据根互斥）与 startTray 只调一次共同保证。
// 第二次调用它会静默地什么都不做，表现就是「关了又开着」。
func (t *fyneTray) stop() { systray.Quit() }
