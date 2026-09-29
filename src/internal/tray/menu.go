// Package tray 是桌面形态的系统托盘：托盘图标 + 原生右键菜单 + 一个 app 模式的状态面板窗口。
//
// 为什么值得在 Go 侧做（而不是前端）：装成 PWA 之后，浏览器关掉窗口不等于服务停了，
// 而用户手里没有任何「服务此刻在不在跑、我该怎么关它」的可见把手。托盘是桌面应用里
// 唯一常驻的那一面 —— 没有它，用户只能去任务管理器找 server.exe。
//
// 本包刻意分成两层：
//
//	menu.go / icon.go / browser.go / panel.go
//	menu_plan.go / invoke.go               纯逻辑，任何平台都编译、都能测
//	tray_fyne_windows.go                   Windows 的壳：把上面那些决定交给 fyne.io/systray
//	winapi_windows.go                      壳之外剩下的那一小截 Win32（藏窗口 / 带回前台 / 剪贴板）
//	tray_other.go                          非 Windows 的明说不支持
//
// 之所以能这么切：菜单长什么样、那一次点击该写开机自启还是关掉它、面板窗口该不该复用
// —— 全是纯函数就能定死的决定。真正需要桌面会话的只有「把图标画上去、把消息收回来」。
// 于是 mac / linux 上这些决定照样有测试覆盖，而不会因为编译不进那层壳就变成没测过的代码。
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
	IDPanel       = "show-panel"
	IDAutostart   = "autostart-toggle"
	IDStatusLine  = "status-line"
	IDAddressLine = "address-line"
	IDQuit        = "quit"
)

// BuildMenu 把事实翻成一张菜单。它是本包最需要被钉住的函数：菜单是用户唯一的可见面，
// 而这里少一行、错一个 Enabled，界面上只是「那一项不见了」，编译与启动都不受影响。
func BuildMenu(st State) []Item {
	ready := st.Serving && strings.TrimSpace(st.BaseURL) != ""
	items := []Item{
		{ID: IDOpenMain, Label: "打开主界面", Enabled: ready},
		{ID: IDPanel, Label: "状态面板", Enabled: ready},
		{Separator: true},
	}
	if ready {
		// 这一行可以点：点一下把地址写进剪贴板。「地址就在菜单里但复制不出来」是托盘类
		// 应用最常见的别扭之处，而用户想做的往往就是「把这个地址发到别人机器上打开」。
		items = append(items, Item{ID: IDAddressLine, Label: "服务地址  " + st.BaseURL + "（点击复制）", Enabled: true})
	} else {
		items = append(items, Item{ID: IDAddressLine, Label: "服务未就绪", Enabled: false})
	}
	items = append(items, Item{Separator: true}, autostartItem(st))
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
	// OpenMain 用系统默认浏览器打开主界面（装了 PWA 时就是那个应用窗口）。
	OpenMain func(url string) error
	// ShowPanel 显示状态面板：已经在显示就要**复用**那一个窗口，不得再起第二个。
	ShowPanel func() error
	// CopyAddress 把服务地址写进剪贴板。
	CopyAddress func(url string) error
	// SetAutostart 写登录项；on 由 ToggleTarget 决定。实现方负责写完回读。
	SetAutostart func(on bool) error
	// Quit 结束宿主进程。
	Quit func()
}

// Dispatch 执行一次点击。返回的 error 全部要能被调用方**看见**（托盘这边交给宿主的提示面），
// 因为这一族操作改的是系统状态，静默失败的下一次暴露时间是「明天开机」。
func Dispatch(id string, st State, a Actions) error {
	switch id {
	case IDOpenMain:
		if a.OpenMain == nil {
			return errNoAction("打开主界面")
		}
		if !st.Serving || strings.TrimSpace(st.BaseURL) == "" {
			return errors.New("服务还没起起来，没有地址可打开")
		}
		return a.OpenMain(st.BaseURL)
	case IDPanel:
		if a.ShowPanel == nil {
			return errNoAction("状态面板")
		}
		return a.ShowPanel()
	case IDAddressLine:
		if a.CopyAddress == nil {
			return errNoAction("复制地址")
		}
		if strings.TrimSpace(st.BaseURL) == "" {
			return errors.New("还没有服务地址可复制")
		}
		return a.CopyAddress(st.BaseURL)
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
