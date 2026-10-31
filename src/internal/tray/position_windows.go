//go:build windows

package tray

// mainWindowPositionFlag 用主屏工作区算主界面窗的居中参数。
//
// 问屏走弹层那一份现成的 workAreaFor，不另抄一条 MONITORINFO：光标取 (0,0) —— Win32 里
// 主显示器的原点**恒**是 (0,0)（副屏才拿负坐标或大坐标），所以这一点永远落在主屏上。
// workAreaFor 读不到时会自己退到整块虚拟屏：那一档的「居中」含任务栏那一条，会略偏，
// 但方向仍是「桌面中间」，可接受。
func mainWindowPositionFlag(w, h int) string {
	area := workAreaFor(popupPoint{X: 0, Y: 0})
	return CenteredPositionFlag(area.Left, area.Top,
		area.Right-area.Left, area.Bottom-area.Top, w, h)
}
