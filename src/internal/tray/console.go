package tray

// 「这个控制台窗口是不是我们自己的」——判定与平台无关，因此住在不带标签的文件里（三个
// 平台都编得到、都在本机跑测试；藏窗口那一句才钉在 console_windows.go 里）。
//
// 为什么必须有这一句判定：藏窗口原本是 `--tray` 独占的动作，而图标挂不挂得上只有托盘自己
// 知道（systray 的就绪回执；等不到它的上限见 tray_fyne_windows.go 里的 trayReadyWait）。
// 窗口那一族没有这样的回执 —— 它能问的只有「控制台归谁」。
// Windows 上 GetConsoleProcessList 答得正好：
//   - 只有我们自己挂着 ⇒ 这个控制台是为这个进程新建的（资源管理器双击、登录项开机拉起、
//     `start` 拉起），那张黑窗就是用户截图里「主界面后面跟着的小黑窗体」，该收掉；
//   - 还挂着别人（cmd / PowerShell / 拉起我们的那条脚本）⇒ 那是**用户自己的终端**，
//     收掉它就是当着开发者的面把他的工作现场变没（他还得盲打才能关窗）；
//   - 名单读不到 ⇒ 同样不动。猜错的方向是不该猜的：留着黑窗只是难看，藏错窗口是丢了别人的东西。

// consoleIsOwn 判断 attached 这份名单里是不是**只有** self 一个进程。
//
// 空名单回假：GetConsoleProcessList 失败与「只有我们」在盘上长得一样（都是没读到第二个 PID），
// 但前者该保守。重复的 self 回真：一条名单里同一个 PID 出现两次仍是「只有我们」。
func consoleIsOwn(self uint32, attached []uint32) bool {
	if len(attached) == 0 {
		return false
	}
	for _, pid := range attached {
		if pid != self {
			return false
		}
	}
	return true
}
