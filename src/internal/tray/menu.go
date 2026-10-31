// Package tray 是桌面形态的系统托盘：托盘图标 + 一张自绘的右键菜单 + 一个 app 模式的状态面板窗口。
//
// 为什么值得在 Go 侧做（而不是前端）：装成 PWA 之后，浏览器关掉窗口不等于服务停了，
// 而用户手里没有任何「服务此刻在不在跑、我该怎么关它」的可见把手。托盘是桌面应用里
// 唯一常驻的那一面 —— 没有它，用户只能去任务管理器找 server.exe。
//
// 本包刻意分成两层：
//
//	menu.go / icon.go / browser.go / panel.go
//	menu_plan.go / invoke.go               纯逻辑，任何平台都编译、都能测
//	popup_style.go / popup_layout.go       同一族：弹层用什么颜色、多高、开在哪儿、点中第几行
//	tray_fyne_windows.go                   Windows 的壳：把上面那些决定交给 fyne.io/systray
//	popup_windows.go                       壳之外多出来的那一小截 Win32：造一张置顶临时窗、自己画菜单
//	winapi_windows.go                      壳之外剩下的那一小截 Win32（藏窗口 / 带回前台 / 剪贴板 / 弹层用的那些入口点）
//	tray_other.go                          非 Windows 的明说不支持
//
// 之所以能这么切：菜单长什么样、那一次点击该写开机自启还是关掉它、面板窗口该不该复用、
// 弹层该开在光标哪儿、哪一行能选 —— 全是纯函数就能定死的决定。真正需要桌面会话的只有
// 「把图标画上去、把消息收回来、把那一帧描出来」。
// 于是 mac / linux 上这些决定照样有测试覆盖，而不会因为编译不进那层壳就变成没测过的代码。
//
// 【菜单为什么不再是「原生」那一张】系统那张 HMENU 能改的只有主题、字体与所有者绘制，
// 给不出「与主页面一致」的那张深色卡片（#97 量的正是这件事，#99 是它的结论）。所以右键那一个
// 钩子现在挂的是我们自己的一段绘制，色板与度量的唯一出处是页面那一份 style.css，
// 等值由 web 包的 popup_palette_fence 钉着。
//
// ⚠️ 别把 cgo 依赖引到非 Windows 的文件里：systray 的 macOS 实现是 Objective-C（#import），
// 一旦在无前缀的文件里被引用，CGO_ENABLED=0 的三档交叉编译（windows/amd64、windows/arm64、
// linux）就全塌了 —— 而那条不变量是本仓库桌面路线的地基。它现在只在带 windows 构建约束的
// 文件里出现，这条边界由 TestSystrayImportIsWindowsOnly 钉着。
package tray

import (
	"errors"
	"fmt"
	"strings"
)

// ErrUnsupported 表示当前平台没有托盘形态。调用方据此**降级**（照常起服务、只是没有图标），
// 绝不能因为它而让进程退出 —— 没有桌面会话的机器（SSH、容器、CI）上跑同一个二进制是常态。
var ErrUnsupported = errors.New("本平台没有系统托盘形态（当前构建仅 Windows 支持）")

// State 是托盘在「某一刻」看到的宿主进程事实。
//
// 每个刷新 tick、每一次点击都重新取一份：托盘图标活得比任何一次点击久，
// 缓存过的事实会在用户按下那一刻说假话 —— 而这一族能力改的是操作系统的开机行为，
// 说假话的代价是一条开机时才暴露的死图标。点击那一路读的是**执行前**的现值（见 invoke.go），
// 菜单上那一行一秒之内的陈旧不会变成动作的错误。
type State struct {
	// GOOS 决定 Supported 的显示口径；由 runtime.GOOS 填，不放测试自己塞平台名。
	GOOS string
	// Serving / BaseURL 来自真正起了监听的那个 server，不是配置里「打算用的地址」。
	Serving   bool
	BaseURL   string
	Port      int
	RootDir   string
	Autostart AutostartState
}

// AutostartState 是登录项的现值。字段与开机自启的 HTTP 面**同源**（都出自 autostart 包的一份构造），
// 两边各算一份「能不能开」迟早分叉 —— 分叉的表现是菜单能点而界面说不能，或反过来。
type AutostartState struct {
	Supported  bool
	Registered bool
	Matches    bool
	StaleExe   bool
	CanEnable  bool
	CanDisable bool
	// Reason 不是空串时表示「此刻不能开启」，这句话要原样出现在菜单项里。
	Reason   string
	Location string
	Summary  string
}

// Item 是一个菜单项。Separator / Enabled 的语义与 Win32 的 MF_* 一一对应，
// 但这一层不知道 Win32 存在：纯数据 ⇒ 三个平台上都能断言整张菜单的形状。
type Item struct {
	ID        string
	Label     string
	Enabled   bool
	Checked   bool
	Separator bool
}

// 菜单项 id。它们是 Win32 菜单的命令号，也是 Dispatch 的唯一输入 ——
// 所以 id 一旦被改名而 Dispatch 没跟着改，表现是「那一行按下去没有任何反应」，
// 不会有报错。围栏按「标签 ↔ 分派」成对钉住这点。
const (
	IDOpenMain    = "open-main"
	IDOpenBrowser = "open-browser"
	IDAutostart   = "autostart-toggle"
	IDStatusLine  = "status-line"
	IDQuit        = "quit"
	// IDIconClick **不是菜单上的一行**：它是图标上那一次左键的 id。
	//
	// 为什么要给它一个和菜单行同一个命名空间的 id：左键、双击与菜单行最终都汇到
	// invoke→Dispatch 那一段接线（invoke.go 顶上那一段讲的正是这件事），另开一条分派就等于
	// 把「少接一件（面板、自启、退出）的表现都是那一行按下去什么都不发生」这个教训
	// 在另一条路上重学一遍。
	IDIconClick = "icon-click"
)

// BuildMenu 把事实翻成一张菜单。它是本包最需要被钉住的函数：菜单是用户唯一的可见面，
// 而这里少一行、错一个 Enabled，界面上只是「那一项不见了」，编译与启动都不受影响。
//
// 【分隔线只许一条】2026-10-12 之前这里连发了两条（items 末尾一条 + append 又一条），
// 于是「在浏览器中打开」与「开机自启」之间是一段 18 CSS px 的空，而其它两段只有 9 ——
// 用户报的「空隙太宽」量的正是那一段。两条都是历史遗留（中间曾经住过 IDStatusLine 那一行），
// 现在由 TestBuildMenuNeverEmitsAdjacentSeparators 钉住不再回来。
func BuildMenu(st State) []Item {
	ready := st.Serving && strings.TrimSpace(st.BaseURL) != ""
	items := []Item{
		{ID: IDOpenMain, Label: "打开主界面", Enabled: ready},
		{ID: IDOpenBrowser, Label: "在浏览器中打开", Enabled: ready},
		{Separator: true},
	}
	items = append(items, autostartItem(st))
	items = append(items, Item{Separator: true}, Item{ID: IDQuit, Label: "退出", Enabled: true})
	return items
}

// autostartItem 是那一行开关的全部显示决策。每种现值各有各的说法，而灰着的那几种必须带原因：
// 灰掉而不写原因，用户只会以为功能坏了。
func autostartItem(st State) Item {
	a := st.Autostart
	if !a.Supported {
		return Item{ID: IDAutostart, Label: "开机自启（本平台暂不支持）", Enabled: false}
	}
	switch {
	case a.Registered && a.Matches:
		// 已开启且指向正确：再点一次是关掉它。
		return Item{ID: IDAutostart, Label: "开机自启（已开启）", Enabled: a.CanDisable, Checked: true}
	case realigns(a) && a.StaleExe:
		// 比「指向别处」更坏的一种：那条路径上的程序**整个不在盘上**，开机压根不会起来。
		// 界面那一侧（`12c-desktop-autostart.js` 的 autostartText）早就把这两种分成两句话，
		// 而 `StaleExe` 一路递到这里却只有角标读它（icon.go）—— 菜单含糊成「不一致」，
		// 同一件事就在桌面上出现两种说法：托盘「对齐一下就好」，界面「那个程序已经没了」。
		label := "开机自启（指向的程序已不在 → 点一下改回本机）"
		if !a.CanEnable {
			label = "开机自启（指向的程序已不在，但暂时改不回：" + reasonOr(a.Reason) + "）"
		}
		return Item{ID: IDAutostart, Label: label, Enabled: a.CanEnable, Checked: true}
	case realigns(a):
		// 现值与当前配置不一致 = 换过安装目录或端口。这正是「开机起了个不存在的路径」那条
		// 死图标的成因，所以这一行的承诺必须是「点一下对齐」，而不是含糊的「已开启」。
		label := "开机自启（指向与当前配置不一致 → 点一下对齐）"
		if !a.CanEnable {
			label = "开机自启（指向不一致，但暂时无法对齐：" + a.Reason + "）"
		}
		return Item{ID: IDAutostart, Label: label, Enabled: a.CanEnable, Checked: true}
	case a.CanEnable:
		return Item{ID: IDAutostart, Label: "开机自启（未开启）", Enabled: true}
	default:
		reason := strings.TrimSpace(a.Reason)
		if reason == "" {
			reason = "当前状态无法登记"
		}
		return Item{ID: IDAutostart, Label: "开机自启（" + reason + "）", Enabled: false}
	}
}

// realigns 是「这一行的承诺是写回现值，而不是摘掉登记」那一个谓词，说法与动作都问它：
// 菜单文字（autostartItem）与点击方向（ToggleTarget）必须同源，否则会出现
// 「行上写着点一下改回、那一下却把登记摘掉」—— 用户按字面点完，明天开机还是起不来。
func realigns(a AutostartState) bool { return a.Registered && !a.Matches }

// ToggleTarget 决定「那一次点击」到底该写什么。
//
// 这是整个包里最容易写错、错了又最难被发现的一处： realigns 那一支必须判成
// on=true（重新登记成现配置），因为用户此刻看到的是一行写着「已开启」的勾选项 ——
// 若把它当成「关掉」，那条指向别处的登记就永远留在盘上，开机照样起不来，
// 而用户以为他已经处理过了。菜单上那句「点一下」问的是同一个谓词（见 realigns）。
func ToggleTarget(st State) (on bool, err error) {
	a := st.Autostart
	switch {
	case !a.Supported:
		return false, fmt.Errorf("平台 %s 没有开机自启形态", st.GOOS)
	case realigns(a):
		if !a.CanEnable {
			return false, fmt.Errorf("登记项指向别处，但当前无法重新对齐：%s", reasonOr(a.Reason))
		}
		return true, nil
	case a.Registered:
		if !a.CanDisable {
			return false, errors.New("系统里那条登记项读不到，无法确认能否摘除")
		}
		return false, nil
	default:
		if !a.CanEnable {
			return false, fmt.Errorf("现在开不了：%s", reasonOr(a.Reason))
		}
		return true, nil
	}
}

func reasonOr(s string) string {
	if strings.TrimSpace(s) == "" {
		return "未知原因"
	}
	return s
}

// Actions 是托盘能要求宿主进程做的六件事。全部以闭包注入：
// 测试装一套假动作就能把「点某一行 → 发生某件事」整条链钉死，
// 而不需要真的有一个桌面会话、一个注册表项、一个浏览器进程。
type Actions struct {
	// OpenMain 打开**应用自己那张界面**，三档按优先级：有原生窗口就把它带回屏幕；
	// 没有就起一张自己的 app 模式窗（无标签页、无地址栏）；本机连一个可记账的浏览器都没有，
	// 才退回系统默认打开方式。
	//
	// 它与 OpenInBrowser 是**两张脸**，不是一条命令行的两个名字：这一行给的是「应用的一张窗」，
	// 那一行给的是「默认浏览器里的一个标签页」。把它们并成一处就是用户报的那个缺陷。
	OpenMain func(url string) error
	// OpenInBrowser 永远用系统默认浏览器打开主界面，不问窗口 —— 这一行存在的理由就是
	// 「我此刻要用浏览器那张脸」（要看地址栏、要 F12、要把某一页单独开成标签）。
	OpenInBrowser func(url string) error
	// WindowVisible 问「此刻那张原生窗在屏幕上看得见吗」，只给图标上那一次左键用。
	// nil = 这一族在本机构不上（无壳构建）：左键因此恒等于「打开主界面」，与菜单那一行同一条退路。
	WindowVisible func() bool
	// HideWindow 把那张窗从屏幕上收掉（藏，不是销毁）。只在 WindowVisible 回真时才会被问到，
	// 所以它回错的后果是「按了一下没反应」—— 调用方必须回一个 error，不许静默。
	HideWindow func() error
	// SetAutostart 写登录项；on 由 ToggleTarget 决定。实现方负责写完回读。
	SetAutostart func(on bool) error
	// Quit 结束宿主进程。
	Quit func()
}

// Dispatch 执行一次点击。返回的 error 全部要能被调用方**看见**（托盘这边交给宿主的提示面），
// 因为这一族操作改的是系统状态，静默失败的下一次暴露时间是「明天开机」。
func Dispatch(id string, st State, a Actions) error {
	switch id {
	case IDOpenMain, IDIconClick:
		// 左键那一下比菜单那一行多问一句「窗此刻就摆在屏幕上吗」：在 → 收掉；不在 → 走同一条
		// 「先问原生窗、原生窗给不了才叫界面」的路（叫到哪一张界面由宿主那侧的 OpenMain 定，
		// 见 tray_cli.go 里那三档 —— 本包不猜屏幕上有没有浏览器窗）。
		//
		// 菜单那一行**不问**这一格是刻意的：它的承诺是「把界面带给你」，窗已经开着时再 Show
		// 一次也只是抢一次前台；把「已经开着」读成「该收掉」的只能是那一下左键 —— 用户按它
		// 的时候看见的就是那张窗，他要的是把它挪开。
		if id == IDIconClick && a.WindowVisible != nil && a.WindowVisible() {
			if a.HideWindow == nil {
				return errNoAction("隐藏主界面")
			}
			return a.HideWindow()
		}
		if a.OpenMain == nil {
			return errNoAction("打开主界面")
		}
		if !st.Serving || strings.TrimSpace(st.BaseURL) == "" {
			return errors.New("服务还没起起来，没有地址可打开")
		}
		return a.OpenMain(st.BaseURL)
	case IDOpenBrowser:
		if a.OpenInBrowser == nil {
			return errNoAction("在浏览器中打开")
		}
		if !st.Serving || strings.TrimSpace(st.BaseURL) == "" {
			return errors.New("服务还没起起来，没有地址可打开")
		}
		return a.OpenInBrowser(st.BaseURL)
	case IDAutostart:
		if a.SetAutostart == nil {
			return errNoAction("开机自启")
		}
		on, err := ToggleTarget(st)
		if err != nil {
			return err
		}
		return a.SetAutostart(on)
	case IDQuit:
		if a.Quit == nil {
			return errNoAction("退出")
		}
		a.Quit()
		return nil
	default:
		// 展示行与未知 id 都落这里。菜单项由 BuildMenu 生成，二者对不上就是接线断了，
		// 必须响，不能「什么都不发生」。
		return fmt.Errorf("菜单项 %q 没有对应的动作", id)
	}
}

func errNoAction(what string) error {
	return fmt.Errorf("宿主进程没有接线 %s —— 托盘菜单里那一行不该出现", what)
}
