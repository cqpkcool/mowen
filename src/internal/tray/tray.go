package tray

import (
	"errors"
	"runtime"
)

// Deps 是托盘对宿主进程的全部要求。
//
// 各件都以闭包/接口注入，默认值一律指向真系统 —— 形状照 autostart 的 autostartView：
// 「真桌面会话 + 真浏览器 + 真注册表」这三样在测试里一个都不能碰
// （注册表那侧的教训写在开机自启那一族：一台机器只有一个 HKCU\...\Run）。
type Deps struct {
	// State 每个刷新 tick、每一次点击都取一份现值。返回 error 时托盘**保留上一次的菜单**
	// 并把错误报给宿主 —— 读不到现值不等于没有现值，把菜单清空会让用户以为功能坏了。
	State func() (State, error)
	// Actions 是菜单里那几行对应的动作。
	Actions Actions
	// Notify 可选：把「点击之后发生了什么」「这一 tick 没读到什么」报给宿主。
	// 由宿主决定走哪条面（桌面构建里注入的是写日志那一份）—— 库自己没有气泡这套，
	// 旧实现里 NIF_INFO 那一路随 Win32 那一层一起退场了，所以这里只留一个闭包，不猜展示方式。
	Notify func(title, text string)
}

// Supported 报告本平台有没有托盘形态。库三平台都能画，这里只放 Windows 过；
// 为什么另外两档这一批不做，理由只写在 tray_other.go 顶上那一段。
//
// 自 #68 起这一格是**默认值的前置条件**（不写 --tray 也要挂图标），不再是「用户主动要了才查」。
// 所以它底下那张表必须能被现场问：一台 Windows 上跑的测试永远只能主张 windows 那一种答案，
// linux 那一半全靠下面那张纯表才有人说得上话。
func Supported() bool { return supportedFor(runtime.GOOS) }

// supportedFor 是「哪个平台有托盘形态」的那张表本体。
//
// 收成纯函数不是讲究：判据要在开发机上把 linux 与 darwin 那两格也主张一遍，
// 而 Supported 一旦被写成 `return true`（看着仍是「现场读」的那一跳）全仓没有一处会红 ——
// 后果是每个非 Windows 用户的默认启动都去等一次回执，并多一句「本平台没有托盘形态」。
func supportedFor(goos string) bool { return goos == "windows" }

// Validate 在起图标**之前**检查接线是否齐全。
//
// 为什么值得单独一步：接线漏一项的后果是「图标在、菜单在、点下去什么都没有」，
// 而那正是这一族最像坏了的样子。启动期就把它报成错误，比运行期静默强得多。
func (d Deps) Validate() error {
	if d.State == nil {
		return errors.New("tray: 没接线 State，菜单上不会出现任何现值")
	}
	if d.Actions.OpenMain == nil {
		return errors.New("tray: 没接线 OpenMain")
	}
	// 与 OpenMain 同一档：这一行也是**恒画**在菜单上的（不按现值增减），漏接的表现在运行期
	// 一句「没有接线」，而那件事启动期就能说。两行各管一张脸（原生窗 / 浏览器），只接其一
	// 就等于菜单上写了两件事、其中一件是假的。
	if d.Actions.OpenInBrowser == nil {
		return errors.New("tray: 没接线 OpenInBrowser，「在浏览器中打开」那一行按下去只会报错")
	}
	if d.Actions.Quit == nil {
		return errors.New("tray: 没接线 Quit，退出那一行按下去不会有任何事")
	}
	return nil
}

// Tooltip 是鼠标停在图标上那一行的内容。
//
// 自 2026-10-08 起托盘不再显示服务地址（菜单里也已经没有「服务地址」这一行），
// 只报「在不在跑」这一件事 —— 地址那一侧由「打开主界面 / 在浏览器中打开」两行自己拿着现值去打开。
func Tooltip(st State) string {
	if st.Serving {
		return "Mowen 工作台"
	}
	return "Mowen 工作台 · 服务未就绪"
}

