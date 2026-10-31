//go:build !windows

package tray

// 非 Windows 没有托盘形态（tray_other.go 顶上那一段），主界面窗也就没有「居中」可算：
// 回空串，调用方不带这枚参数。
func mainWindowPositionFlag(w, h int) string { return "" }
