package tray

import (
	"errors"
	"runtime"
	"strings"
)

// Deps 是托盘对宿主进程的全部要求。
//
// 各件都以闭包/接口注入，默认值一律指向真系统 —— 形状照 autostart 的 autostartView：
// 「真桌面会话 + 真浏览器 + 真注册表」这三样在测试里一个都不能碰
// （注册表那侧的教训写在开机自启那一族：一台机器只有一个 HKCU\...\Run）。
type Deps struct {
	// State 每次要弹菜单、每次要刷新图标时取一份现值。返回 error 时托盘**保留上一次的菜单**
	// 并把错误显示成气泡 —— 读不到现值不等于没有现值，把菜单清空会让用户以为功能坏了。
	State func() (State, error)
	// Actions 是菜单里那几行对应的动作。
	Actions Actions
	// Panel 是状态面板窗口；nil 表示本平台起不了面板（那一行菜单会灰掉而不是按了没反应）。
	Panel *Panel
	// PanelExe / PanelProfile 由平台层填（浏览器路径、数据根下的配置目录）。
	PanelExe     string
	PanelProfile string
	// Notify 可选：把「点击之后发生了什么」报给用户（Windows 走气泡，其它平台走日志）。
	Notify func(title, text string)
	// OnReady 可选：**图标真的挂上了**之后调用一次（Shell_NotifyIcon(NIM_ADD) 成功）。
	//
	// 为什么需要这个时刻而不是「Run 一进去就算就绪」：宿主进程里唯一依赖托盘的
	// 不可逆动作是「把控制台窗口藏起来」。在没有桌面会话的机器上（服务会话、断开的远程桌面）
	// shell 会拒绝登记，托盘根本不会出现 —— 那一刻先把控制台藏掉，用户得到的就是一个
	// 既没有图标也没有输出的服务进程，而这恰恰是桌面版最像「坏了」的样子。
	//
	// 它跑在消息循环线程上，必须**不阻塞**：在这里等一个网络请求等于冻住整个托盘。
	OnReady func()
}

// ErrNoBrowser 表示本机没找到能起面板的浏览器。
var ErrNoBrowser = errors.New("找不到可用的浏览器，状态面板暂时起不来")

// Supported 报告本平台有没有托盘形态。
func Supported() bool { return runtime.GOOS == "windows" }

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
	if d.Actions.Quit == nil {
		return errors.New("tray: 没接线 Quit，退出那一行按下去不会有任何事")
	}
	return nil
}

// panelEnabled 报告面板那一行该不该是活的。三件输入都按 TrimSpace 判：
// 只判 != "" 的话，一个只有空格的配置目录会一路走到 spawn，得到一个空白浏览器窗口。
func (d Deps) panelEnabled() bool {
	return d.Panel != nil && strings.TrimSpace(d.PanelExe) != "" && strings.TrimSpace(d.PanelProfile) != ""
}

// Tooltip 是鼠标停在图标上那一行的内容。
//
// 带地址是刻意的：托盘存在的意义就是「我知道服务在不在、在哪」，
// 而只有图标的一行名字（「Mowen 工作台」）在两个实例并存时毫无区分度
// （单实例锁按数据根互斥，换根目录跑第二个是完全合法的用法）。
func Tooltip(st State) string {
	name := "Mowen 工作台"
	url := strings.TrimSpace(st.BaseURL)
	if !st.Serving || url == "" {
		return name + " · 服务未就绪"
	}
	return name + " · " + url
}

// PanelURL 拼出面板页地址。尾斜杠先剥掉再拼：BaseURL() 带不带斜杠取决于装配时怎么拼，
// 拼出双斜杠会得到一个 404 的 app 窗口，而 404 页面上的字样和「面板坏了」长得一模一样。
func PanelURL(baseURL string) (string, error) {
	base := strings.TrimSpace(baseURL)
	if base == "" {
		return "", errors.New("还没有服务地址，面板没有可加载的页面")
	}
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		return "", errors.New("服务地址不是一个 http(s) 地址：" + base)
	}
	return strings.TrimRight(base, "/") + "/" + PanelPage, nil
}

// PanelPage 是面板页的静态文件名。三层（这个常量 / static 下真实文件 / 围栏）必须同批改。
const PanelPage = "tray.html"
