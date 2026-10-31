package tplimport

// testhelp_test.go：这一包测试共用的那两枚小工具。
//
// 原先住在骨架化/槽位化的测试文件里（那两路 2026-10-27 已退场），
// 而 vision_test.go 仍在用 clip——单独立一本，免得哪天再删一本测试文件把别人带倒。

// clip 截断一段文本（报错里只放前若干字，免得把整份 HTML 打进测试输出）。
func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
