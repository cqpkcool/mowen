package tray

import (
	"strings"
)

// ShowPanel 显示状态面板：活着就带回前台，没有才起一个。
//
// 它是 Deps 的方法而不是 Actions 里的一个闭包，因为「面板只有一个」这件事只有 Panel 自己知道，
// 而它需要**当下**的服务地址 —— 地址在 State 里，State 又要现取。
// app 那侧把它接到 Actions.ShowPanel 上，菜单里那一行和图标左键就走同一条路。
func (d Deps) ShowPanel(st State) error {
	if !d.panelEnabled() {
		return ErrNoBrowser
	}
	url, err := PanelURL(st.BaseURL)
	if err != nil {
		return err
	}
	return d.Panel.Show(PanelSpec{Exe: d.PanelExe, URL: url, ProfileDir: d.PanelProfile})
}

// PanelURL 见 browser.go；这里只补一句形状约定：面板页是**独立的一份 HTML**（/tray.html），
// 不是主界面 index.html 的某个路由。理由是主界面会加载整套前端（二十多个分片），
// 为一个六行的小面板付这个代价不值，而且它一旦被主界面的样式表牵住，
// 面板尺寸/滚动条就会随主界面改版而变化 —— 那是托盘这一族最不想要的不确定性。
const PanelPath = "/tray.html"

func joinURL(base, path string) string {
	return strings.TrimRight(base, "/") + path
}
