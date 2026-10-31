// Package desktop 是桌面外壳：一个原生窗口，里面装的是自家服务吐出的那个页面。
//
// 为什么页面不走 Wails 的 assetserver（这是本包存在的头号约束）：Wails 在 Windows 上
// 交给 handler 的 responseWriter 只有一个 bytes.Buffer、没有 Flush，整条响应要攒到
// handler 返回才交出去。本产品每条回答都靠 SSE 逐 token 往下推，从 assetserver 走一遍
// 就成了「回答写完才一次性显示」—— 不报错，只是不像活的。所以窗口只负责一次跳转，
// 落到 127.0.0.1 的真 HTTP 上，之后页面的每个请求都和浏览器里打开时一字不差。
//
// 为什么要构建标签：这层壳依赖 WebView2（只有 Windows 有），而仓库要能裸 `go build`
// 出 linux/mac 的包。真实现因此钉在 `windows && desktop` 后面，其它任何组合编到的都是
// desktop_stub.go 那个「不支持」。不带标签的构建里不应该有一行 Wails 代码。
package desktop

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/mowen/mowen-go/src/internal/tray"
)

// 窗口尺寸的兜底值：尺寸给 0 时 WebView2 会建出一个看不见也点不着的窗口，
// 那种「进程活着、什么都没有」比直接报错难查得多，所以宁可可读地小一圈。
const (
	minWidth  = 640
	minHeight = 480
)

// Spec 描述一个窗口和它那份原生菜单该会做什么。
//
// URL 是**服务地址**而不是磁盘路径 —— 外壳不持有前端，前端始终由那个已经在监听的
// HTTP 服务供给。这也是「同一个 exe」这条口径能成立的前提：壳和服务是一个进程，
// 但页面走的还是那条真连接。
//
// State / Actions 直接借用 tray 那两个类型，不在这里另立一份菜单模型：
// 同一台机器上托盘和窗口菜单是**同一个宿主进程的两张脸**，「开机自启现在是什么状态、
// 这一行该写什么话、点下去该写还是不写」只能有一处答案。两处各算一份的后果在开机自启
// 那一族已经写过：菜单能点而界面说不能，或者反过来。
//
// 这里**没有**「建一张但先不放上屏幕」那一格（2026-09-29 立、2026-10-06 删、2026-10-08 又立、
// 2026-10-23 再删）：它存在的唯一理由是让托盘态也有一扇 Reveal 指得到的原生窗，代价是用户
// 双击图标之后屏幕上什么都没有、必须再点一次托盘图标才看得到界面。最后那一次的裁定是
// 「双击一个图标这个动作本身就是在说：把这个应用给我看」，于是托盘态照样建窗、照样露面，
// 只是**不写进登录项**（开机拉起的那一次仍然只挂托盘）。要不要建窗的判据因此全部住在 app
// 那一侧，唯一一处（resolveWindowFace）。
type Spec struct {
	// URL 是窗口要落到的服务地址（形如 http://127.0.0.1:8080/）。
	URL string
	// Title 是窗口标题，同时是任务栏与原生菜单里认人的依据。
	Title string
	// Width / Height 建窗那一刻的尺寸，小于 minWidth/Height 会被抬到可读值。
	//
	// 它只是**兜底**：窗口第一次 Show 之前还会被摆一次 —— 有记住的形状就回到用户放下的地方，
	// 没有就按主屏工作区的九成居中（InitialGeometry，由 applyGeometry 落地）。两条都走
	// SetWindowPos，而那一步排在 Wails 首次 Show 之前，所以这一对数字用户看不见；
	// 它剩下的用途是「屏幕读数拿不到时按什么建窗」。
	Width  int
	Height int
	// HideOnClose 关窗时隐藏而不是退出。**只有同时起了托盘时才该为真**：
	// 没有托盘的那张脸，窗口一关用户手里就再也没有把手了。
	HideOnClose bool
	// State 每次弹菜单、每次点击时现取一份现值（口径同 tray.Deps.State：缓存过的事实
	// 会在用户按下那一刻说假话）。
	State func() (tray.State, error)
	// Actions 里壳只借用 SetAutostart：写登录项要知道现在的 exe 与端口，那是宿主的事。
	// OpenMain 与 Quit 由壳自己认领 —— 在窗口这一侧它们的意思是「把这个窗口带回前台」
	// 和「让 Run 返回」，而只有拿着窗口上下文的人才做得到。
	Actions tray.Actions
	// Frameless 把边框、标题栏、最小化/最大化/关闭那三枚按钮整条交给页面去画。
	//
	// 这一格不是「好看一点」的开关，它换的是**谁在管这张窗**：原生边框由 Windows 画，
	// 拖动与缩放是免费的；无边框则由 WM_NCCALCSIZE 把整块窗口让成客户区，页面自己画一条
	// 标题条，拖动和缩放要由页面把消息投回壳（口径见 shellMarker 与 bindingsOrigin）。
	// 两半必须一起翻：只翻 Go 侧会得到一张没有边框也没有任何把手的窗，只翻前端会得到
	// 一条叠在原生标题栏下面的假标题条。
	Frameless bool
	// GeometryFile 是「这张窗上次被放在哪儿、多大」那份 JSON 的路径，由宿主给（数据根里）。
	//
	// 留空就是整族不启用：不读也不写。这一格为什么不该由壳自己算文件名 —— 路径来自数据根，
	// 而数据根是宿主的事实（`--rootDir`、配置层都在它上面），壳只知道一张 Spec。
	GeometryFile string
}

// shellMarker 是跳转地址上那一段「你在桌面壳里，而且是无边框的那一种」。
//
// 为什么走地址片段而不是新加一条 HTTP 接口：这一族要的是**壳告诉页面一件事**，反过来的
// 那条路（页面问服务）要么开一个无鉴权的读接口、要么靠 CORS —— 而本产品所有接口都没有
// 鉴权，任何新增的可达路径都会被本机任意进程用一条简单跨源 POST 命中。地址片段不出网络、
// 不进服务端日志，且全仓现在没有一处用 location.hash（实测：src 下 hash/hashchange 零命中），
// 占它不抢任何人的路。
//
// 两个字段都是有用的，没有一个「顺手」：
//   - shell=1：页面据此画不画那条自绘标题条。浏览器与 PWA 那张脸拿不到这一段，
//     于是同一份前端在三张脸上各自长对了样子，不需要任何 UA 嗅探。
//   - close=hide|quit：那枚关闭按钮该投哪条消息。口径直接取自 HideOnClose ——
//     起了托盘时关窗是「藏起来，托盘还能带回前台」，没起托盘时关窗就是「退出」，
//     因为那时窗口一关用户手里再也没有任何把手（同一条判定在 Spec.HideOnClose 上写着）。
//     这两件事如果各说一遍，前端就会在只 `--window` 的机器上「关掉窗口但进程还在」。
//
// 非无边框时返回空串：那时候原生标题栏还在，投这些消息反而会和原生那套打架。
func (s Spec) shellMarker() string {
	if !s.Frameless {
		return ""
	}
	close := "quit"
	if s.HideOnClose {
		close = "hide"
	}
	return "#mowen-shell=1&close=" + close
}

// bindingsOrigin 是这一族唯一的入口闸门值：页面所在那个循环源的**精确** origin。
//
// 为什么非要写这一格：换源之后那个文档不再在 wails.localhost 上，而 Wails 在 Windows 上
// 收到任何一条 postMessage 都先拿 sender.GetSource() 与 topSource 两个源去过
// BindingsAllowedOrigins 这道闸门（v2.16.0 的 frontend.go:705 那一段），不过就整条丢掉，
// 只在日志里留一句 "Blocked request from unauthorized origin"。于是无边框窗口的拖动、
// 缩放、最小化、最大化、关闭全都不会生效 —— 不报错，只是不动。
//
// 为什么只给这一个源、且不带通配符：这道闸门是「本机任意进程之外的唯一屏障」。写成
// `http://127.0.0.1:*` 或者留空让 startURL 兜底，等于把窗口控制开放给任意端口上的任意
// 本机页面；而精确 origin（含端口）是这一族实测过的最小够用值。
//
// 解析失败时返回空串而不是编一个：Validate 会先把这种 Spec 拒掉，这里再报错只会把归因搅浑。
func (s Spec) bindingsOrigin() string {
	u, err := url.Parse(s.URL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// drawsNativeMenu 是「这张窗还挂不挂那条原生菜单栏」。
//
// 答案是无边框时不挂，而且这不是审美：实测过（scratch/frametest 那一轮）—— 带菜单与不带
// 菜单两次跑，外框与客户区**逐字节相同**（620x460 / 620x461），菜单项数一份是 0 一份是 5。
// WM_NCCALCSIZE 返回 0 之后整块窗口都是客户区，那条菜单栏既不占高度也不被画出来，
// 于是它是「挂上了、读得到、谁也点不到」的三行。继续建它就是说谎：
// 用户看不见菜单，而代码里有一份会随状态变化的菜单模型。
//
// 那三行的去处（不是丢了，是各有更合适的脸）：开机自启在页面的「更多」菜单里本来就有，
// 打开主界面与退出在托盘上 —— 无边框只在起了托盘的形状下才是默认值，那两张脸都在。
func (s Spec) drawsNativeMenu() bool { return !s.Frameless }

// 窗口菜单的三行，以及它们的顺序。
//
// 为什么不自己拼标签：标签、灰不灰、有没有勾，全在 tray.BuildMenu 那一份决定里
// （开机自启那一行有四种现值、其中两种要灰掉并写明原因）。这里只挑行，不造行。
var windowMenuRows = []string{tray.IDOpenMain, tray.IDAutostart, tray.IDQuit}

// MenuRows 从托盘那份菜单模型里挑出窗口菜单要渲染的行，顺序照 windowMenuRows。
//
// 这里不设「找不到某行就报错」：三行同不同源是静态一眼能判的事，判据住在
// TestMenuRowsFailsLoudlyWhenAnItemIsMissing；而那一行真的不见了的时候，
// 缺的就是缺的，报个错也变不出一个勾来。
func MenuRows(st tray.State) []tray.Item {
	built := tray.BuildMenu(st)
	byID := make(map[string]tray.Item, len(built))
	for _, it := range built {
		if !it.Separator {
			byID[it.ID] = it
		}
	}
	rows := make([]tray.Item, 0, len(windowMenuRows))
	for _, id := range windowMenuRows {
		if it, ok := byID[id]; ok {
			rows = append(rows, it)
		}
	}
	return rows
}

// Validate 在开窗口**之前**检查接线：三类「开出来才知道」的输入 —— 标题为空、
// 地址不成样子、菜单动作没接全。
//
// 空标题的后果是任务栏那一格是空白的，用户没法把它和别的窗口区分开；地址给了
// file:// 或相对路径时窗口会停在壳自己那一页上 —— 那正是本包开头那段「页面必须走真
// HTTP」要避免的形状，不能靠运气；而 Actions 漏接的后果是「菜单上有那一行、按下去
// 什么都没有」，这一族最像坏了的样子。
func (s Spec) Validate() error {
	if strings.TrimSpace(s.Title) == "" {
		return errors.New("desktop: 窗口标题为空，任务栏里会认不出这是哪个窗口")
	}
	if s.URL == "" {
		return errors.New("desktop: 没有给服务地址，窗口无处可去")
	}
	u, err := url.Parse(s.URL)
	if err != nil {
		return fmt.Errorf("desktop: 服务地址 %q 解析失败：%w", s.URL, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("desktop: 服务地址协议是 %q，只接受 http/https（页面必须由真 HTTP 服务供给，见本包注释）", u.Scheme)
	}
	if u.Host == "" {
		return fmt.Errorf("desktop: 服务地址 %q 没有主机", s.URL)
	}
	if s.State == nil {
		return errors.New("desktop: 没接线 State，菜单上那行开机自启会永远说假话")
	}
	if s.Actions.SetAutostart == nil {
		return errors.New("desktop: 没接线 SetAutostart，「开机自启」那一行按下去不会有任何事")
	}
	return nil
}

// clampSize 把尺寸抬到最小可读值，并返回是否动过（调用方要不要为此记一句话）。
func clampSize(v, min int) (int, bool) {
	if v < min {
		return min, true
	}
	return v, false
}

// onScreen 把两条 Win32 读数折成一句人话：**此刻这张窗在屏幕上看得见吗**。
//
// 为什么最小化算「看不见」：问它的是托盘图标上那一次左键，承诺是「看不见就带回来、
// 看得见就收掉」。而一张最小化在任务栏里的窗，系统那一侧仍是 visible（WS_VISIBLE 没被清，
// IsWindowVisible 回真）—— 用户手上看见的却是别的程序。少折这一半，表现就是
// 「窗在任务栏里躺着，我点图标，它反而从我视野里消失了」。
//
// 判据放在**不带构建标签**的这一侧：它底下那两条读数只有 windows+desktop 才编得到，
// 而一条只长在带标签文件里的判据没有行为用例（本包 isolation_fence 那一族交过学费的地方）。
func onScreen(visible, iconic bool) bool { return visible && !iconic }

// RevealResult 是一次「把窗口带回屏幕」的**诚实回执**：两件事分开答。
//
// 为什么要分成两格：只显示成功是不够的。Windows 的前台锁让 SetForegroundWindow 在
// 大多数情况下**返回 FALSE**（调用方不是前台进程时系统只让任务栏图标闪一下），而
// Wails 的 WindowShow 调完那一句**不看返回值**（v2.16 frontend.go 的 ShowWindow 末尾）。
// 于是「窗口从隐藏里出来了」和「用户真的看见它了」是两件事：只回一个布尔的话，
// 第二种失败会被读成成功，用户拿到的那句话就是假的 —— 屏幕上什么都没变，日志却写着
// 「已带回前台」。真机实测出来的正是这一格（#54）。
//
// Shown 为假时 Foreground 一定为假：连窗口都没有，谈不上抢到前台。
// 反过来不成立，而那一格正是本类型存在的理由。
type RevealResult struct {
	// Shown 表示这个进程**有一张原生窗口**，并且已经把它从隐藏/最小化里显示出来。
	// 回假的调用方该走它自己的退路（叫浏览器）。
	Shown bool
	// Foreground 表示显示出来之后，操作系统真的把前台给了它 —— 用户此刻看见的就是这张窗。
	// 为假时窗口在屏幕上（或在任务栏上闪），但用户正在用的那个程序仍在前台。
	Foreground bool
}

// ErrUnsupported 表示这次编进来的构建没有壳：不是 Windows，或者 Windows 但没带 desktop 标签。
//
// 它必须是一个可由调用方**比对**的值，而不是随手 errors.New 出来的一次性错误：
// app 那头的口径是「--window 在无壳的构建里降级成一句日志、服务照常跑」，
// 拿哨兵比对才分得清「构建没带壳」和「壳起来了但 WebView2 出问题」——
// 后一种该报错，前一种不该。
//
// 声明在纯文件里而不是桩文件里：调用方比对它的那一句是无条件编译的，值只存在于
// 未带标签的构建里时，带上标签的构建就编不过（这条是 vet 在 -tags desktop 下实测出来的）。
var ErrUnsupported = errors.New("desktop: 本次构建没有桌面外壳（需要 windows + desktop 构建标签）")

// ErrNoWebView2 表示这台机器没有可用的 WebView2 Runtime —— 窗口开不了，但服务一切正常。
//
// 它单独成一个哨兵而不是混进 wails.Run 的错误：调用方据此**降级**（照常驻留、日志里
// 写清楚为什么没有窗口），而不是让一个后端进程因为缺一个浏览器组件而退出。
// 没有 Runtime 是真实存在的机器状态（没装过 Edge/Chrome 的精简系统、LTSC、容器）。
var ErrNoWebView2 = errors.New("desktop: 本机没有可用的 WebView2 Runtime，窗口开不了；服务照常运行")

// webView2Ready 是「能不能开窗口」的判定，探针结果由调用方给（测试不碰注册表）。
//
// 版本串为 "0.0.0.0" 是 Edge 更新器写下的「未安装」占位值 —— 只判「非空」的话
// 这一台机器会被判成能开，然后 wails.Run 在几十毫秒后崩在一个更难看的错误上。
func webView2Ready(version string, err error) error {
	if err != nil {
		return fmt.Errorf("%w（探测注册表时就失败了：%v）", ErrNoWebView2, err)
	}
	v := strings.TrimSpace(version)
	if v == "" || v == "0.0.0.0" {
		return ErrNoWebView2
	}
	return nil
}
