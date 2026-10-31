//go:build windows && desktop

package desktop

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"os"
	"runtime"
	"sync"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/menu"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/sys/windows/registry"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/tray"
)

// Run 开一个原生窗口，阻塞到它收掉自己：用户从菜单里选「退出」、未设 HideOnClose 时直接关窗、
// 或者宿主那边调了 RequestQuit。
//
// 返回 ErrNoWebView2 时调用方应当**降级**：服务照常跑，日志里写清楚为什么没有窗口。
//
// 线程约束：窗口建在哪条线程上，消息循环就得在同一条线程上泵。Wails 自己不管这件事
// （RunMainLoop 就跑在调用方线程，包体只在单次 Win32 调用前后锁线程），所以这一句由本函数补。
// 调用方因此不能靠「等 wails.Run 返回」来同时等停止信号 —— 主线程被它占住了，
// 谁来读信号见 internal/app/window_cli.go。
func Run(spec Spec) error {
	if err := spec.Validate(); err != nil {
		return err
	}
	if err := webView2Ready(webview2InstalledVersion()); err != nil {
		return err
	}
	width, _ := clampSize(spec.Width, minWidth)
	height, _ := clampSize(spec.Height, minHeight)
	// 先抬到下限，再夹进主显示器的工作区。后面那一夹治的是「初始尺寸比屏幕还大」：Windows
	// 对那种尺寸的处理不是等比缩到屏内，而是夹到「整屏 + 一圈隐形边框」再按工作区居中，
	// 于是顶边被推到屏幕外二十多像素 —— 无边框窗口的三枚窗口钮和品牌条的上沿第一次开机
	// 就看不见，而且没有任何一处报错（实测读数与取舍见 fitToWorkArea）。
	// 那两头的单位不一样：上面那对是逻辑像素（Wails 之后按 dpi/96 放大），工作区是物理像素，
	// 所以 dpi 必须一起递进去，否则 150% 的机器上上限正好松 1.5 倍。
	areaW, areaH := primaryWorkArea()
	width, height = fitToWorkArea(width, height, areaW, areaH, systemDPI())
	app := &shell{spec: spec, geomStop: make(chan struct{}), geomDone: make(chan struct{})}
	// 菜单在开窗口之前建：建不出来时传 nil（Wails 对 nil 就是不画菜单栏），而不是画一格
	// 点不动的空标签 —— 整条菜单栏不见是可读的降级。
	// 无边框时压根不建：那一条栏在那种窗口上不会被画出来（判定与实测读数见 drawsNativeMenu）。
	var nativeMenu *menu.Menu
	if spec.drawsNativeMenu() {
		nativeMenu = app.initialMenu()
	}
	// 最小尺寸只在无边框时给：那种窗口的边框是页面自己画的八条带子，没有下限就能一路缩到
	// 看不见。非无边框形状沿用今天的口径（只有初始尺寸兜底，用户可以缩到任意小），
	// 0 在 Wails 里就是「不设下限」，所以这一格不是一句装饰。
	minW, minH := 0, 0
	if spec.Frameless {
		minW, minH = minWidth, minHeight
	}
	setActiveShell(app)
	defer setActiveShell(nil)
	// 锁在线程上：窗口建在调用这条线程上、消息循环也在同一条线程上泵，而 Go 会把未锁的
	// 协程在阻塞之后换到别的线程上跑 —— 「跑在主协程上」是个惯例，不是一条保证。
	runtime.LockOSThread()
	runErr := wails.Run(&options.App{
		Title:             spec.Title,
		Width:             width,
		Height:            height,
		HideWindowOnClose: spec.HideOnClose,
		Frameless:         spec.Frameless,
		MinWidth:          minW,
		MinHeight:         minH,
		// 换源之后驱动这张窗的唯一凭据：不写它，页面投进来的 drag / resize / Wm / Wt / Q
		// 全部整条被丢，窗口一动不动也不报错（见 bindingsOrigin 那段）。
		BindingsAllowedOrigins: spec.bindingsOrigin(),
		// 把浏览器缩放那一条入口关掉。不对称在 Wails 自己身上（v2.16.0
		// internal/frontend/desktop/windows/frontend.go）：两条出口是**无条件**关的 ——
		// :596 `PutAreBrowserAcceleratorKeysEnabled(false)`（Ctrl+0 / Ctrl+± 全灭）、
		// :569 右键菜单只在 debug 或显式开了 EnableDefaultContextMenu 时才画；
		// 而入口 :581~586 藏在 `if opts := f.frontendOptions.Windows; opts != nil` 里面，
		// 这个字段本仓库从没赋过值 ⇒ 「缩放控制开着」是 WebView2 的默认值，没人替我们决定过。
		//
		// 实测口径（drive75zoom + drive79ab，交付包那份 exe、1920x1291 客户区）：Ctrl+向上滚 3 格在
		// 画布之外的每个锚点都进得去，五个锚点一路滚下去，顶栏那条带 57→143 物理行、右沿那枚 1px
		// 发丝框 1→7 列（≈250%）；Ctrl+0 之后读数一字不变（那组键是 Wails 无条件关的，:596）；
		// **跨重启不残留**（停机再起来仍是 1 列 / 57 行，那份 WebView2 目录里搜不到任何带 zoom
		// 字样的键），所以「每天开机都是那张放大的脸」这条最重的后果实测不成立。反向滚能不能退回
		// 原样 **[未验]**：两轮读数形状相反，差别出在探针自己抢前台那一下（空按 ALT 会吃掉紧随其后的
		// 第一批滚轮），不拿探针的毛病记应用的账。修完之后那份 A/B 才封口：同一晚同一套通路，
		// 修复前逐段长到 7 列 / 143 行，修复后五个锚点全程 1 列 / 57 行 —— 「没动」配了正对照。
		//
		// 所以这一条不是「出不来」，是「看得见的那几条出口全被关着」：键盘那组关了、右键菜单关了、
		// 页面上没有一处缩放控件（全仓 grep 字号/界面缩放：零命中），剩下的退路是「反着再滚一次」
		// 或「退掉重开」。而代价按 CSS 像素算：八条 4px 边框带、1px 发丝框、三枚窗口钮的命中区
		// 一起跟着倍数长。
		//
		// 页面那侧补不了「看得见的复位」：唯一的 ctrlKey+wheel 处理在画布弹窗里，且它 preventDefault
		// 之后自己吃掉滚轮（split/agentloop.js/03-canvas-modal-interaction.js:227），画布之外的事件
		// 原样落到 WebView2；而「读回当前缩放值再画一条复位」只能从壳里递出来，那是这一族今天没有的
		// 第五种语言。于是取舍是**关入口**：误触这条路（笔记本触控板上 Ctrl+滚轮与双指捏合都太容易
		// 撞上）就此没有，代价是也没有了用浏览器缩放放大字的路 —— 那条路今天本来就半残（没有键盘
		// 出口、没有菜单、没有任何指示），而它一开就是上面那一整族尺寸判据跟着倍数走。
		Windows:          &windows.Options{IsZoomControlEnabled: false, DisablePinchZoom: true},
		BackgroundColour: options.NewRGB(255, 255, 255),
		AssetServer: &assetserver.Options{
			Handler: redirectHandler(spec),
		},
		Menu:      nativeMenu,
		OnStartup: app.adoptContext,
	})
	// 窗口一收掉就停那个抄形状的协程，并**等它写完**（带上限）：不等的话，用户最后一次
	// 挪动可能落在「协程还在写、进程已经退」之间 —— 表现是「刚摆好的那次没记住」，
	// 而那恰好是这一族唯一看得见的价值。上限是为了绝不让一次写盘拖住退出序列。
	//
	// 等之前先问「这一趟到底起没起那条协程」（见 stopGeometryTracking 里的 geomTracking）：
	// 没起的时候那份回执永远没有人关，退出序列就固定空等满 geometryStopWait。
	app.stopGeometryTracking()
	return runErr
}

// shell 持有一次窗口生命期里的全部可变状态：ctx 与「菜单该长什么样」的那份现值。
type shell struct {
	spec Spec

	mu sync.Mutex
	// ctx 由 OnStartup 补上，之前是 nil（wails 只在窗口起来之后才有业务上下文）。
	ctx context.Context
	// quitRequested 记下「信号到达时窗口还没建起来」：见 adoptContext 里补的那一刀。
	quitRequested bool

	// geomStop / geomDone 是「抄窗口形状」那一条协程的开关与回执：前者由 Run 在窗口收掉时
	// 关闭，后者由那条协程收摊前关闭 —— 有回执才谈得上「等它写完最后一次」（见 Run 末尾）。
	//
	// geomTracking 是「这一趟真的起了那条协程吗」：它只在 OnStartup 走到 `go trackGeometry`
	// 那一句时才算成立，而 Run 末尾等的正是那一份回执。少了这一格，协程没起的那两种退出
	// （停止信号落在建窗口之前 / 建窗口半路失败）每次都要空等满 geometryStopWait（#83）。
	geomStop     chan struct{}
	geomDone     chan struct{}
	geomTracking bool
}

// 此刻活着的那个窗口。一个进程一张脸，所以是一个变量而不是一个表。
//
// RequestQuit 从**另一条线程**上被调（宿主把停止信号读在主线程进不去的地方），那条线程
// 手里没有 shell 的引用，只能从这里取。窗口一返回就清空：之后谁来按「退出」都不该再碰一个
// 已经没有消息循环的 shell。
var (
	activeShellMu sync.Mutex
	activeShell   *shell
)

func setActiveShell(s *shell) {
	activeShellMu.Lock()
	defer activeShellMu.Unlock()
	activeShell = s
}

// RequestQuit 请当前那个窗口收掉自己：宿主的停止信号（Ctrl+C、托盘菜单上的「退出」）到达时走这里。
//
// 为什么不由宿主直接收尾：退出序列只有一条（翻未就绪 → 收托盘 → 停服务 → 释放实例锁 →
// flush 日志），从窗口另开一条必漏步骤，而漏掉的那一步只在别人的机器上暴露。这里只让
// wails.Run 返回，收尾仍然由调用方按它自己的顺序跑完。
//
// 没有窗口可关时静默返回：构建没带壳、或者窗口已经关了 —— 两种情况下宿主都在走自己
// 的收尾路径，这里再报错只会把那一条路径搅浑。
func RequestQuit() {
	activeShellMu.Lock()
	s := activeShell
	activeShellMu.Unlock()
	if s != nil {
		s.requestQuit()
	}
}

// Reveal 把此刻活着的那个窗口带回前台，回一份**两格分开答**的回执（见 RevealResult）：
// Shown 说「有没有窗口、显示出来了没有」，Foreground 说「用户是不是真的看见它了」。
//
// 为什么托盘这一族需要它：挂着托盘时点标题栏的 X 是**藏起来**（HideOnClose 严格取自 trayOn），
// 而菜单是画在窗口上的 —— 窗口一藏，那三行跟着不见了，用户手里只剩托盘里的「打开主界面」。
// 那一行原本只做一件事：叫默认浏览器开 http://127.0.0.1:…/。于是屏幕上多出一张浏览器的脸，
// 而它本该带回来的那张脸仍在原地藏着，并且再也回不来。
//
// Shown 为假让调用方去走它自己的退路，而**这一族今天为假的情形**只剩「这一次压根没建窗」：
// 构建没带壳、用户明写了 `--window=false`，以及带了参数的脚本/登录项拉起（那一种按裁定不开窗）。
// 裸启动（双击图标）自 2026-10-23 起**一定**建窗且露面，所以托盘那一行「打开主界面」在双击
// 起来的那个进程里问得到窗 —— 它把用户自己藏起来的那张脸带回来，而不是另起一扇浏览器。
// 「窗口已经被收掉」不为假：HideOnClose 把它藏起来而不是销毁，没挂托盘时进程本来就跟着窗口一起退了。
// Foreground 为假则是另一回事：窗口在屏幕上，只是没抢到前台，调用方该说的是实话而不是退路。
func Reveal() RevealResult {
	activeShellMu.Lock()
	s := activeShell
	activeShellMu.Unlock()
	if s == nil {
		return RevealResult{}
	}
	return s.show()
}

// Visible 回答「此刻那张窗在屏幕上看得见吗」。没有壳、没有 ctx（窗口还没建起来）、
// 或者找不到那张窗时一律回假 —— 回假的口径是「看不见」，不是「没有窗」。
//
// 为什么这一格必须现量而不是记一个布尔：托盘左键那一下要判的是「该带回来还是该收掉」，
// 而这两件事的现场证据只有系统手里的 WS_VISIBLE 与 IsIconic。自己记一份「我上次是 Show 还是
// Hide」的账，第一次让用户用标题栏那枚 X、或者最小化、或者被系统强制隐藏之后就永久说假话，
// 表现是「图标越按越不对」，而且没有任何一处报错。
func Visible() bool {
	activeShellMu.Lock()
	s := activeShell
	activeShellMu.Unlock()
	if s == nil {
		return false
	}
	return s.visible()
}

// Hide 把那张窗从屏幕上收掉（是**藏**，不是销毁 —— 与标题栏那枚 X 在托盘态下的行为同一个口径）。
// 回假 = 这一刻没有窗可藏（没带壳 / 窗口还没建起来），调用方据此说话，不许静默。
func Hide() bool {
	activeShellMu.Lock()
	s := activeShell
	activeShellMu.Unlock()
	if s == nil {
		return false
	}
	return s.hide()
}

// ShellBuilt 在这个文件里恒真 —— 它能被编译进来本身就是答案：`windows && desktop` 两个标签
// 都齐了，窗口这一族在二进制里。
//
// 与桩那份同源的一个导出口，给的是「这次的构建带不带壳」这一份事实。调用方拿它定「裸启动
// （在资源管理器里双击图标）要不要默认开一个窗口」：没有壳的时候那条默认必须不成立，
// 否则 desktopFlagsOf 会把一张从来没开起来的窗口登记进登录项，开机后那张窗口照样开不出来
// （该出现的仍只是一枚默认挂着的图标，见 app 包的 resolveTrayFlag）。
// 它**不**回答「本机有没有 WebView2 Runtime」—— 那是 Run 里探测注册表之后才知道的事，
// 而那一刻已经开了窗口或已经报了降级，不在这一格的管辖内（见 openWindow 的降级路径）。
func ShellBuilt() bool { return true }

// adoptContext 收下 wails 在启动那一刻给的业务上下文。
//
// 菜单回调拿不到自己的 context（menu.CallbackData 里只有 MenuItem），所以运行期要用的一切
// ——显示窗口、弹错误框、退出—— 都得从这里转交一次。
//
// 顺带补上「信号落在建窗口之前」那一刀：Ctrl+C 按在 WebView2 初始化的几百毫秒里时，
// runtime.Quit 还无从下手，只记下意愿；上下文一建立就立刻执行。不补这一句的后果是
// 进程对着一个再没人读的通道一直活着，用户只能去任务管理器里杀 —— 而杀掉就没有 flush。
//
// 同一刀也不起那条抄形状的协程：窗口连一帧都还没画过，没有一次挪动值得抄。geomTracking 因此
// 因此留在 false，而 Run 末尾据此就不等那份永远不会来的回执（#83）。
func (s *shell) adoptContext(ctx context.Context) {
	s.mu.Lock()
	s.ctx = ctx
	pending := s.quitRequested
	s.mu.Unlock()
	if pending {
		wailsruntime.Quit(ctx)
		return
	}
	// 回到上次放下的地方，并开始把之后的每一次挪动抄回盘上（没给文件时那条协程立刻自己收摊，
	// 但仍然会把 geomDone 关掉 —— Run 末尾那一句等的是它，不能等一个不会来的回执）。
	//
	// 「起了协程」这件事必须在**起之前**、在锁里说一次：Run 末尾问的就是它，先 go 后记的话那一刻
	// 可能读到「没起」，于是「等最后一次写盘」这条保险又被悄悄拆回去 —— 而拆掉它不留任何报错。
	//
	// 搬窗口必须排在起抄录协程之前：反过来的话，「回到上次放下的地方」那一次挪动自己会被抄回盘上，
	// 而「记住位置」这件事的全部价值就是「它在我放下的地方」。
	s.applyGeometry(ctx)
	s.mu.Lock()
	s.geomTracking = true
	s.mu.Unlock()
	go s.trackGeometry(ctx)
}

// stopGeometryTracking 收掉抄录协程的开关，并只在它真的起过时等那份回执。
//
// 开关无条件关：留着它没有任何读者，而「这一刻之后才起的协程」本来就该立刻收到停机信号。
// 等则要看 geomTracking —— 那两种协程压根没起的退出里 geomDone 永远无人关，无条件等就是每次
// 白等满上限（#83：没有 WebView2 Runtime 的那一次，用户在等的正是紧随其后的那句解释，
// 而这一次空等把它推后了半秒）。
func (s *shell) stopGeometryTracking() {
	close(s.geomStop)
	s.mu.Lock()
	started := s.geomTracking
	s.mu.Unlock()
	waitTrackerReceipt(s.geomDone, started, geometryStopWait)
}

func (s *shell) context() (context.Context, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ctx, s.ctx != nil
}

// requestQuit 结束窗口那一段：wails.Run 因此返回，进程收尾交回调用方。
func (s *shell) requestQuit() {
	s.mu.Lock()
	s.quitRequested = true
	ctx := s.ctx
	s.mu.Unlock()
	if ctx != nil {
		wailsruntime.Quit(ctx)
	}
}

// initialMenu 备开窗口时那份菜单；建不出来时返回 nil，把菜单栏整条不画。
//
// 为什么不是「先交一张空的、失败就算了」：空的 *menu.Menu 会让 Wails 画出一条没有任何
// 内容的菜单栏高度，而 nil 是「这一条本来就没有」—— 用户对着一个空条条会以为程序坏了，
// 对着没有条条不会。失败本身照旧要喊出来（degrade）。
func (s *shell) initialMenu() *menu.Menu {
	m, err := s.buildMenu()
	if err != nil {
		s.degrade(err)
		return nil
	}
	return m
}

// buildMenu 把 tray 模型里的三行翻成原生菜单项。
//
// 标签、灰不灰、有没有勾，一个都不在这里决定 —— 那些决定住在 tray.BuildMenu，
// 与托盘那张菜单同源。这里只做一次形状转换。
//
// 三行必须挂在**一个下拉里面**，不能摆在菜单栏的根上：Wails 在 Windows 上把每个根项都
// 当成一个下拉（processMenu 对根项只调 AddSubMenu(menuItem.Label)，OnClick 只接到子项上），
// 摆在根上会得到三格写着标签、点开是空的、也点不动的东西。真机实测出来的形状。
func (s *shell) buildMenu() (*menu.Menu, error) {
	rows, err := s.rows()
	if err != nil {
		return nil, fmt.Errorf("原生菜单建不出来：%w", err)
	}
	m := menu.NewMenu()
	// 根上那一格写窗口标题：它同时是任务栏上认人的依据，这里不再另起一个名字。
	drop := m.AddSubmenu(s.spec.Title)
	for _, row := range rows {
		id := row.ID
		item := drop.AddText(row.Label, nil, func(data *menu.CallbackData) { s.click(id) })
		if !row.Enabled {
			item.Disable()
		}
		if row.Checked {
			// SetChecked 不只是打个勾：它把项的 Type 翻成 CheckboxType，而 Wails 只对
			// CheckboxType 调 SetCheckable —— 换句话说少了这一句，托盘那边有勾、窗口里没有。
			item.SetChecked(true)
		}
	}
	return m, nil
}

// rows 现取一份状态、现算一遍那三行。
func (s *shell) rows() ([]tray.Item, error) {
	st, err := s.spec.State()
	if err != nil {
		return nil, err
	}
	return MenuRows(st), nil
}

// click 处理一次菜单点击：先现取状态，再交给 tray.Dispatch。
//
// 每次点击都重读状态是这个包对 tray 那条口径的照搬（菜单活得比任何一次点击久）。
// 点完之后整张菜单重画一遍：开机自启那一行的标签里有四种现值，勾也有两种来源，
// 只有重画才不会出现「勾已经打上但标签还写着未开启」。
func (s *shell) click(id string) {
	st, err := s.spec.State()
	if err != nil {
		s.degrade(fmt.Errorf("读不到当前状态，这一行没执行：%w", err))
		return
	}
	actions := s.spec.Actions
	switch id {
	case tray.IDOpenMain:
		// 窗口这一侧的「打开主界面」是把窗口带回前台，不是另起一个外部浏览器。
		actions.OpenMain = func(string) error {
			s.show()
			return nil
		}
	case tray.IDQuit:
		// 退出由壳收：让 wails.Run 返回，宿主进程随即按它自己的收尾顺序关服务。
		actions.Quit = func() { s.requestQuit() }
	}
	if err := tray.Dispatch(id, st, actions); err != nil {
		s.degrade(err)
	}
	s.refresh()
}

// refresh 按现值重画菜单栏。
//
// 重画失败时**留在原地**，不清空：读一次注册表抖一下就把手菜单栏抹掉，用户接下来连
// 「退出」那一格都找不到 —— 那比看到一次旧标签严重得多。
func (s *shell) refresh() {
	ctx, ok := s.context()
	if !ok {
		return
	}
	m, err := s.buildMenu()
	if err != nil {
		s.degrade(err)
		return
	}
	wailsruntime.MenuSetApplicationMenu(ctx, m)
}

// show 把窗口从隐藏/最小化里带回屏幕上。Shown 为假 = 业务上下文还没建立（窗口尚未起来），
// 这一刻谁也叫不出那个窗口，调用方该走自己的退路而不是假装窗口回来了。
//
// Foreground 是**现量的**，不是「调了 WindowShow 就算成了」：WindowShow 末尾那一次
// SetForegroundWindow 的返回值 Wails 不看，而它被前台锁拒掉是常态（理由与量法见
// foreground_windows.go）。这一格就是这一族不撒谎的全部依据。
func (s *shell) show() RevealResult {
	ctx, ok := s.context()
	if !ok {
		return RevealResult{}
	}
	// 带回来时**不搬位置**：那张窗要么是用户自己放下的地方，要么是第一次露面时按工作区摆好的
	// 那一份（见 applyGeometry），两种都不是这里该改的。2026-10-19 曾在此处按主屏工作区居中
	// （当时那张窗是 StartHidden 建出来的、从没被摆过），2026-10-23 那条改判把「藏着的窗」
	// 换成了「用户自己藏起来的窗」，居中于是一次次把用户放下的位置抹掉 —— 抄录协程还会把
	// 那一跳当成手动挪动写回盘上，等于「记住位置」这条承诺被自己人推翻。
	wailsruntime.WindowShow(ctx)
	wailsruntime.WindowUnminimise(ctx)
	return RevealResult{Shown: true, Foreground: raiseToForeground()}
}

// visible 现量那张窗的两条系统读数，再交给 onScreen 折成一句人话（判据本体在无标签那一侧，
// 所以它有行为用例）。
//
// 句柄找不到时回假，并**喊一句**：ctx 已经建立就意味着窗建过，那一刻按类名 + 本进程 pid
// 找不着，是我们自己的读数出了问题，不是「窗真的不见了」—— 静默回假会被调用方读成后者，
// 于是左键那一下变成「再 Show 一次」，而屏幕上什么都不动（与 raiseToForeground 同一族的处理）。
func (s *shell) visible() bool {
	if _, ok := s.context(); !ok {
		return false
	}
	hwnd := selfWindow()
	if hwnd == 0 {
		common.LogOf("Desktop").Warnf("[desktop] 找不到本进程的主窗口（pid %d），只能按「看不见」处理", os.Getpid())
		return false
	}
	return onScreen(windowVisible(hwnd), isIconic(hwnd))
}

// hide 收掉那张窗。先确认句柄找得着再动手：找不着时回假，让调用方说一句「没做成」，
// 而不是对着一个已经不在的窗口调一次 WindowHide 然后回报成功。
func (s *shell) hide() bool {
	ctx, ok := s.context()
	if !ok {
		return false
	}
	if selfWindow() == 0 {
		return false
	}
	wailsruntime.WindowHide(ctx)
	return true
}

// degrade 把一件「用户点了、但没做成」的事显示出来。
//
// 优先走原生错误框：这一族动作里有一半改的是系统状态（开机自启），静默失败的下一次
// 暴露时间是「明天开机」。只有在连框都弹不出来的时候（上下文还没建立）才退回运行日志 ——
// 那条日志本身也可能没人看，所以它是兜底而不是答案。
func (s *shell) degrade(err error) {
	msg := fmt.Sprintf("这一项没做成：%v", err)
	if ctx, ok := s.context(); ok {
		if _, derr := wailsruntime.MessageDialog(ctx, wailsruntime.MessageDialogOptions{
			Type:    wailsruntime.ErrorDialog,
			Title:   s.spec.Title,
			Message: msg,
		}); derr != nil {
			msg = fmt.Sprintf("%s（错误框也没弹出来：%v）", msg, derr)
		}
	}
	common.LogOf("Desktop").Errorf("[desktop] %s", msg)
}

// redirectHandler 供一页「立刻换成服务地址」。
//
// 为什么是页面里的 location.replace 而不是 http.Redirect(302)：WebView2 的自定义资源
// 响应通道（Wails 挂的就是这条）不执行 HTTP 重定向，302 到真 origin 会被吃掉、窗口停在
// 空页上。能被执行的只有页面自己的脚本，所以跳转写进文档里。
//
// 一律 location.replace 而非 assign：窗口里一旦能退回这一页，用户就困在一个白屏上。
// 路径不做分辨：窗口最初只会要根路径，跳走之后连地址栏都是真服务的了。
//
// 地址末尾带上 shellMarker：那是「页面该不该画自己那条标题条、那枚关闭钮该投哪条消息」的
// 唯一出处。它必须拼在**这一处**而不是让页面自己去猜（例如嗅探 window.chrome.webview）——
// WebView2 的组件在装了 Edge 的浏览器里同样存在，猜出来的结论会在普通浏览器标签上
// 画出一条假标题条。
func redirectHandler(spec Spec) http.Handler {
	page := fmt.Sprintf(`<!doctype html><html><head><meta charset="utf-8"><title>%s</title></head>`+
		`<body><script>location.replace(%q)</script></body></html>`,
		html.EscapeString(spec.Title), spec.URL+spec.shellMarker())
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	})
}

// WebView2 Runtime 的安装信息登记在 Edge 更新器那三个键下，值是 pv（产品版本串）。
//
// 为什么要自己探而不是「让 wails.Run 去失败」：它失败的方式是返回一个内部错误，
// 而那之后的表现取决于调用方怎么转述 —— 提前探一次能把话说明白（「本机没有 WebView2
// Runtime」），并把整段开窗口流程干净地跳过，服务照常监听。
//
// 三个位置按「用户级安装 → 机器级 32 位视图 → 机器级 64 位视图」排：精简过的系统里
// 只有其中一个存在是常态，而不是异常。
var webview2Keys = []struct {
	key  registry.Key
	path string
}{
	{registry.CURRENT_USER, `Software\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`},
	{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`},
	{registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`},
}

// webview2InstalledVersion 返回第一个读得到的版本串；读不到时给 (失败原因, err)。
//
// "0.0.0.0" 是更新器写下的「未安装」占位值，判定住在纯函数 webView2Ready 里（那里能测）。
func webview2InstalledVersion() (string, error) {
	var lastErr error
	for _, k := range webview2Keys {
		hk, err := registry.OpenKey(k.key, k.path, registry.READ)
		if err != nil {
			lastErr = err
			continue
		}
		v, _, err := hk.GetStringValue("pv")
		_ = hk.Close()
		if err != nil {
			lastErr = err
			continue
		}
		return v, nil
	}
	return "", fmt.Errorf("三个登记位置都没读到 pv：%v", lastErr)
}
