package tray

import (
	"errors"

	"github.com/mowen/mowen-go/src/internal/common"
)

// actionError 是「这一次点击没做成，而且该显示的标题是这句」。
//
// 为什么标题要跟着错误一起走：托盘这一族报失败的地方原先是气泡（title + text 两段），
// 现在那条话进的是宿主的日志。丢掉标题，日志里就只剩一串 error 文本 ——
// 「读不到服务状态」和「操作没有完成」是两件不同的事，前者用户什么也不该做，后者要回头看是哪一行。
type actionError struct {
	title string
	err   error
}

func (e *actionError) Error() string { return e.err.Error() }
func (e *actionError) Unwrap() error { return e.err }

// actionTitle 取出这条失败该配的标题；不是 invoke 报出来的错给一个通用标题。
func actionTitle(err error) string {
	var ae *actionError
	if errors.As(err, &ae) {
		return ae.title
	}
	return "操作没有完成"
}

// invoke 执行一次菜单动作：读现值 → 接线 → 分派。它是**所有**点击路径的唯一出口。
//
// 为什么收成平台无关的一个函数（它原本长在 tray_windows.go 的方法上）：菜单行、左键、
// 双击这几条路最终都该走同一段接线。两套接线的差别应当只有「哪个 id」，少接一件
// （面板、自启、退出）的表现都是那一行按下去什么都不发生 —— 编译与启动都不响，
// 只有用户点第二下才发现。放在没有构建约束的文件里，mac / linux 上也能把这段测穿。
//
// 第二个返回值告诉调用方「要不要立刻重读现值刷新」：IDAutostart 之后必须刷 ——
// SetAutostart 返回 nil 不等于登记真的落上了（与 HTTP 面、CLI 同一条口径）。
func invoke(id string, d Deps) (refresh bool, err error) {
	st, err := d.State()
	if err != nil {
		return false, &actionError{title: "读不到服务状态", err: err}
	}
	actions := d.Actions
	if id == IDPanel {
		if !d.panelEnabled() {
			return false, &actionError{title: "面板起不来", err: ErrNoBrowser}
		}
		actions.ShowPanel = func() error { return d.ShowPanel(st) }
	}
	if err := Dispatch(id, st, actions); err != nil {
		return false, err
	}
	return id == IDAutostart, nil
}

// snapshotOrZero 取现值；取不到返回零值。只用在提示文字、初始菜单这种**非关键**处 ——
// 关键的是 invoke：那里读不到现值会明说，不拿零值凑。
//
// 零值不是「瞎编一份」：State{} 的 Serving 为假，于是菜单那一行写的是「服务未就绪」、
// 提示文字是「Mowen 工作台 · 服务未就绪」。这一次读取确实失败了，说「未就绪」是真话的一半，
// 而把菜单整个清空（旧实现在第一次读取失败时就是那样）说的是「没有这个功能」——那是假话。
func (d Deps) snapshotOrZero() State {
	st, err := d.State()
	if err != nil {
		return State{}
	}
	return st
}

// refreshSays 报「这一轮刷新里的失败该不该说给用户」，并回说完之后「已经为哪一句说过」的新值。
//
// 住在没有构建约束的这一侧，理由与第 4 维那族的 `paceFor` / `waitTrackerReceipt` /
// `saveFailureSays` 是同一条：判据只长在带标签的那一份里的话，它就没有行为用例 ——
// 换实现、改名、被人「顺手简化」都不会有任何一格拦它。
//
// 口径与那一批同源：**只掐重复，不掐重试**。刷新照旧每一拍都读（注册表恢复可读之后，
// 菜单要立刻自己变回来，这一条不能为了安静而牺牲），掐掉的只有「同一个事实再说一遍」。
// 一秒一拍（`trayRefreshEvery`）的重播一天是 86,400 行，而日志同时落文件与控制台，
// 后果不是难看，是**别的行再也读不出来**。
//
// 什么算「同一个事实」：那一条失败原因本身（err 的正文）。标题不进键 —— 刷新这一支今天
// 只有一个标题（「读不到服务状态」），把它一起编进去是一格谁也杀不掉的保险，而它换来的是
// 「同一条正文换个标题就能再说一遍」这条谁也不会想起的规矩。以后要是刷新这一支开始报两种
// 标题，判据得改成带标题的那一整句，那时这一条要跟着改。
//   - 同一个原因连续失败：只说第一遍；
//   - 原因变了：新事实，再说一遍（换了被拒的键、多了一个类型不符的值，是另一件事）；
//   - 成功过一次之后格子清空（见 `tray_fyne_windows.go` 里 `forgetFailures` 那一处）：
//     之后同样的失败重新是新事实 —— 「恢复了又坏掉」本身值得有一行。
//
// 零值 `""` 只表示「还没说过」：调用方只在 err != nil 时问，那条 err 的正文不会是空串。
func refreshSays(noted, fact string) (say bool, next string) {
	if noted == fact {
		return false, noted
	}
	return true, fact
}

// report 把「那一次点击之后发生了什么」交出去：宿主接了 Notify 就用 Notify，否则写日志。
//
// 旧实现这里还有一条内置兜底：直接 Shell_NotifyIcon(NIF_INFO) 弹一枚气泡。那条路随 Win32
// 那一层一起退场 —— systray 没有气泡 API。**产品可见行为一字未变**：组合根注入的 Notify
// 本来就是日志版（见 app/tray_cli.go 里那句 log.Warnf），气泡分支在真实接线里从未走到。
// 退场的只是「宿主没接 Notify 时自己弹气泡」这一格，现在它写日志。
func (d Deps) report(title, text string) {
	if d.Notify != nil {
		d.Notify(title, text)
		return
	}
	common.LogOf("Tray").Warnf("[tray] %s：%s", title, text)
}
