package handler

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strings"

	"github.com/mowen/mowen-go/src/internal/desktop"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tray"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// DesktopOpenHandler 桌面形态那两条「浏览器写不了、只能由宿主代做」的路由：
// /api/desktop/open-url（把这个地址交给系统默认浏览器）与
// /api/desktop/reveal（把已经在跑的那个主界面带回屏幕上）。
//
// 两条共用同一套闸门与同一个启动器，所以住在一个 handler 里而不是一份文件两条口。
//
// 为什么必须有这一条：原生窗口里**根本没有「新窗口」这件事**。#43 在真壳里量到的形状是
// `window.open(地址,'_blank')` 不抛异常、也不返回 null，而是交回一个 object 句柄 ——
// 刚拿到时它还在 `about:blank`，一秒后再问已经变成跨源（说明它真的被导航了），
// 但 `EnumWindows`（含不可见）在这个进程名下从头到尾一个新窗口都不多，`closed` 也始终为假。
// 结构上的原因在壳那侧：整个 Wails v2.16 没有一处注册 `NewWindowRequested` 的处理器，
// 而 WebView2 的弹窗必须由宿主接住那个事件、自己建一个 CoreWebView2 挂到窗口上才看得见。
// 于是页面里那两处「点开大图 / 点开外链」（图片气泡、附件 chip、正文 markdown 链接、后台任务 URL）
// 全是**静默失效**，而且调用方拿到的是一个「已经开了」的假句柄，连没开成都判断不出来。
//
// 修法的形状与托盘「打开主界面」同一条：页面把意图交给已经在跑的宿主，宿主用它自己的脸去做，
// 启动器复用 tray.DefaultBrowserCommand（唯一出处），这里不写第二份命令行构造。
//
// 为什么不是走壳的 postMessage 那条通道：分发器住在 Wails 的 vendored 代码里，
// 认得的裸字符串是那几条窗口命令，其余的一律转给它的绑定分发器 —— 要在那上面加一条
// 「打开地址」就得引入一个绑定的 Go 对象加一套厂商线格式，而换源之后页面里连 `window.wails` 都没有。
// HTTP 这条是自家协议、自家闸门，包测试与 e2e 都量得到。
//
// 为什么这里必须有两道闸门（对端是不是本机、发起的是不是自己人）：这一条路由的副作用是**在本机上起一个进程**。
// 全站把「跨域读」当成公开风险来收敛（见 services/cors.go 的说明），但 CORS 从来挡不住
// **盲 POST**：任意第三方网页只要让用户访问它，就能不发预检地往本机接口递一个 body。
// 读被挡住不等于写被挡住，而这一条恰好是写。同源判定因此落在处理程序里，不在别处：
// 浏览器发跨源请求时**一定**带 Origin，网页脚本改不了它；同源页面发相对地址时
// 由页面自己的 origin 决定，壳里那一页与本机服务本来就是同一个 origin。
type DesktopOpenHandler struct {
	api openView
	// home 是这个进程自己的服务地址，reveal 走到「没有窗口、只有托盘」那一条退路时要开的就是它。
	home string
	// desktopOn 记下这个进程**开着桌面脸**（--window 或 --tray）。它是 reveal 那条退路的开关：
	// 一个纯后端服务不该因为有人往本机端口递了一条 POST 就起一个浏览器窗口。
	desktopOn bool
}

// openView 是本 handler 对操作系统那侧的全部依赖面（四个指针，默认实现直连真包）。
//
// 做成可换装的原因和登录项一样具体：默认实现会**真的起一个浏览器**、也真的动那张窗口，
// 包测试里跑一次就是给开发机弹一扇窗（上一族的硬规矩：测试不许弹真浏览器、不许写真注册表）。
// 四个口全在这里，「校验过了才起进程」「起失败要如实报错」「没窗口时不许起进程」才各自有判据可指。
type openView struct {
	goos    func() string
	command func(goos, url string) (string, []string, error)
	spawn   func(exe string, args []string) error
	// reveal 把此刻活着的那个原生窗口带回屏幕上，回一份两格分开答的回执（desktop.RevealResult）：
	// Shown 为假表示「这个进程没有窗口可带回」（没带 --window、构建没带壳、窗口已经收掉），
	// Foreground 为假表示「窗口出来了，但用户没看见它」（Windows 前台锁）。
	// 默认实现就是 desktop.Reveal，在未带 desktop 标签的构建里那是那个恒回零值的桩 ——
	// 所以这一格在测试与真机上是同一个口。
	reveal func() desktop.RevealResult
}

func defaultOpenView() openView {
	return openView{
		goos:    func() string { return runtime.GOOS }, // runtime.GOOS 是常量，不能直接当函数值递进来
		command: tray.DefaultBrowserCommand,
		reveal:  desktop.Reveal,
		spawn: func(exe string, args []string) error {
			// 一次性动作：不记账也不 Close。面板那一族要记账是为了「第二次点复用同一个窗口」，
			// 这里没有可复用的东西 —— SpawnLauncher 自己起了 goroutine 去 Wait，所以不留僵尸进程。
			_, err := tray.SpawnLauncher(exe, args)
			return err
		},
	}
}

// maxOpenURLLen 是交给浏览器的地址长度上限。数字本身不重要，**有上限**才重要：
// 没有它，一次调用就能把一条几 MB 的字符串塞进 argv（各平台对单参数长度还各有各的截断方式，
// 截在哪一户的哪一位上是「点了没反应」的第二种形态）。
const maxOpenURLLen = 4096

// NewDesktopOpenHandler 收两份宿主事实：home 是本进程的服务地址（reveal 的退路要开的那一页），
// desktopOn 是这个进程开没开桌面脸（--window 或 --tray 两条现值里任意一条为真）。
// 它**不是** `len(desktopFlags) > 0`：那份列表从 #68 起记的是「与开机缺省不同的那几面」，
// 一个明确关掉托盘的无头服务在里面有一条 `--no-tray`，脸却一张都没有。
// 两条路由里只有 reveal 用得到这两个字段，open-url 一个字都不看 —— 它只看调用方是谁、地址是什么。
func NewDesktopOpenHandler(home string, desktopOn bool) *DesktopOpenHandler {
	return &DesktopOpenHandler{api: defaultOpenView(), home: home, desktopOn: desktopOn}
}

func (h *DesktopOpenHandler) Register(r *services.Router) {
	r.Post("/api/desktop/open-url", h.openRoute)
	r.Post("/api/desktop/reveal", h.revealRoute)
}

// localCallOnly 是这一族两条路由**共用**的那两道闸门：先看连接的对端在不在本机，
// 再看发起的是不是本应用自己的页面。抽成一处不是省事，是因为这两道的先后与「谁该先说话」
// 是一份判据，两处各写一遍的话，以后只会有一处被改（台账 L14 量过顺序有后果）。
// 回假值时错误已经写出去了，调用方直接 return nil。
func localCallOnly(c *services.Ctx) bool {
	if !localPeer(c.R) {
		c.Fail(403, "NOT_LOCAL", "这条接口只接受本机来的请求（起进程这件事不该由网络上的另一端决定）")
		return false
	}
	if !sameOriginCall(c.R) {
		c.Fail(403, "NOT_SAME_ORIGIN", "这条接口只允许由本应用自己的页面调用（第三方网页不能借它在本机上起进程）")
		return false
	}
	return true
}

// openRoute 只做三件事：本机判定 → 同源判定 → 地址校验，然后才交给启动器。
// 顺序就是判据的顺序，反过来的话「一条乱码地址」也会先把浏览器起来一次。
func (h *DesktopOpenHandler) openRoute(c *services.Ctx) error {
	if !localCallOnly(c) {
		return nil
	}
	target, err := openableURL(c.Str("url"))
	if err != nil {
		c.Fail(400, "BAD_URL", err.Error())
		return nil
	}
	exe, args, err := h.api.command(h.api.goos(), target)
	if err != nil {
		// 走到这里一次进程都没起：DefaultBrowserCommand 是纯构造器，报错就是「这个平台没有这个形态」。
		c.Fail(400, "PLATFORM_UNSUPPORTED", err.Error())
		return nil
	}
	if err := h.api.spawn(exe, args); err != nil {
		c.Fail(500, "OPEN_FAILED", "起默认浏览器失败："+err.Error())
		return nil
	}
	o := jsonx.NewObject()
	o.Put("url", target)
	c.Ok(o)
	return nil
}

// revealRoute 是「请把主界面带回屏幕上」，由**第二个实例**调用（用户在桌面上又双击了一次图标）。
//
// 为什么要有这一条：单实例锁拒掉第二个进程之后，它只往 stdout 与日志文件里各写一句就退出
// （退出码 3 是给自动拉起器看的，不是给人的）。屏幕上的后果是「双击了，什么都没发生」——
// 而那一刻黑窗可能已经闪过去了。所有商用桌面应用在这一步做的都是同一件事：把已经在跑的那一个
// 叫回前台。跨进程没有别的通道，但锁的身份文件里存着对方的服务地址，于是这条路是现成的。
//
// 三段判定与托盘「打开主界面」那一条**同一个口径**（见 internal/app/impl.go 里 Reveal 那一段）：
//  1. 有活窗口 → 带回前台，回 mode=window。这一档今天**只在 `--window --tray` 一起开、或裸启动
//     而托盘没开**那两种形状下可达：2026-10-06 起挂着托盘的默认不再建那张没露面的窗（形状照
//     wxbot），所以「双击图标叫起一个已经在跑的托盘态进程」得到的是一扇浏览器，不是原生窗；
//  2. 没有窗口但开着桌面脸（带壳构建只起托盘、构建没带壳、或用户明写了 `--window=false`）→
//     把自己的地址交给默认浏览器，回 mode=browser；这一步复用的还是 tray.DefaultBrowserCommand
//     那一份命令行；
//  3. 一个桌面入口都没开（纯后端服务、e2e 里那些 server）→ 回 mode=none，**一次进程都不起**。
//     这一格承重的不是返回值而是那个 0：这一条接口和 open-url 一样能被本机任意进程打到，
//     少了 desktopOn 那道判定，一条乱发的 POST 就能在服务器上弹出浏览器。
//
// 闸门与 open-url 共用 localCallOnly 那两道（对端环回 + 同源）。副作用只到「换一下 z 序 /
// 起一个浏览器看自家页面」，比那条的「按调用方给的地址起进程」小，但不因此免检：
// 地址是自家常量，可起进程这件事本身仍然只该由本机的自己人决定。
//
// mode=window 那一份多带一个 foreground：说那句话的人（第二个实例）与做这件事的人（本进程）
// 不是同一个，而「窗口显示出来了」与「用户看见它了」是两件事 —— 前台锁会让后者失败，
// 而 Wails 自己不看那一句的返回值（见 desktop.RevealResult）。少了这一格，对面就只能永远
// 说「已带回前台」，而屏幕上什么都没变。
func (h *DesktopOpenHandler) revealRoute(c *services.Ctx) error {
	// 一条都不读请求体：这条口的语义是「带回**你自己的**主界面」，不是「打开我给的地址」。
	// 读它就等于给 open-url 开了一个绕过白名单的别名。
	if !localCallOnly(c) {
		return nil
	}
	if r := h.api.reveal(); r.Shown {
		c.Ok(revealWindow(r.Foreground))
		return nil
	}
	if !h.desktopOn || h.home == "" {
		c.Ok(revealMode("none"))
		return nil
	}
	exe, args, err := h.api.command(h.api.goos(), h.home)
	if err != nil {
		c.Fail(400, "PLATFORM_UNSUPPORTED", err.Error())
		return nil
	}
	if err := h.api.spawn(exe, args); err != nil {
		c.Fail(500, "OPEN_FAILED", "起默认浏览器失败："+err.Error())
		return nil
	}
	c.Ok(revealMode("browser"))
	return nil
}

func revealMode(mode string) jsonx.Object {
	o := jsonx.NewObject()
	o.Put("mode", mode)
	return o
}

// revealWindow 是 mode=window 那一份回执：mode 之外必须带 foreground。
//
// 只有 window 这一档带它：browser / none 两档里本进程压根没有窗口，「抢到前台」这件事
// 无从谈起，而调用方也只在 mode=window 时才读这一格（见 internal/app/wake_cli.go）。
func revealWindow(foreground bool) jsonx.Object {
	o := revealMode("window")
	o.Put("foreground", foreground)
	return o
}

// DesktopHomeURL 把「监听地址 + 端口」翻成**这条本机服务自己打得开的地址**。
//
// 需要这么一格是因为配好的 host 常常不是一个能填进浏览器的值：`0.0.0.0` / `::` 的语义是
// 「这张网卡上所有地址都听」，把它原样写进地址栏，浏览器给的是「无法访问此网站」。
// 环回那几种写法统一换成 127.0.0.1（`localhost` 在双栈机器上会先试 ::1，而服务的
// Origin 判定按 127.0.0.1 走，两半不必同 —— 这一格只负责「开得出页面」）。
// 其余值（用户显式绑的某个内网 IP）原样保留：那是他唯一可达的地址。
func DesktopHomeURL(host string, port int) string {
	if port <= 0 {
		// 随机端口（冒烟模式）：这一刻还没有地址可拼，回空串 = reveal 那条退路不走。
		// 编一个 http://127.0.0.1:0/ 出去，用户看到的是一张「连不上」的浏览器页面。
		return ""
	}
	h := strings.TrimSpace(host)
	switch h {
	case "", "0.0.0.0", "::", "*", "localhost":
		h = "127.0.0.1"
	}
	return fmt.Sprintf("http://%s:%d/", h, port)
}

// localPeer 判定这条请求是从**本机的环回地址**进来的（127.0.0.1 / ::1）。
//
// 为什么同源判定之外还要这一道：Origin 只挡得住「浏览器里的别的站点」，挡不住「不在浏览器里的
// 网络客户端」—— curl 想带什么 Origin 就带什么。而监听地址是可配的（`ai.server.host`，
// 配成 0.0.0.0 就是整张网卡都在听），一旦如此，同网段里任何一台机器都能往这条口递一个地址、
// 让本机起一个进程。全站无鉴权，这一条又是唯一会起进程的，所以判据落在连接的对端上，不落在头里。
//
// 默认形态不受影响：那个键的默认值是 127.0.0.1（resources/ai-default-specs.properties 里那一行），
// 绑到网卡地址是用户自己改配置改出来的 —— 真那么配的人本来就该知道整个服务都没有鉴权。
//
// 收窄到环回不伤任何正常调用方，这条理由本身有两半：一，这条接口的用途只有一个 —— 桌面壳那一页把
// 地址交给**同一台机器**的默认浏览器，而壳的页面地址本身就是 127.0.0.1/localhost（::1 也算环回）；
// 二，页面那两层代理只在壳标记 `#mowen-shell=1` 在场时才装（见 split/app.js/12d-desktop-chrome.js
// 开头那道判定）—— 从别的机器上用浏览器打开这一套的人，`window.open` 走的是原生那条路、本来就好，
// 根本不会打到这条口上。所以「服务被有意绑到网卡地址给局域网用」那种部署也不在此列的代价里。
// RemoteAddr 读不到具体 IP（空、或没有端口的形态）一律按「不是本机」处置：真经过 net.Listen
// 进来的请求必带它。
func localPeer(r *http.Request) bool {
	if r == nil {
		return false
	}
	host := r.RemoteAddr
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	return ip != nil && ip.IsLoopback()
}

// sameOriginCall 判定这次调用是不是由同一页面的脚本发出的。
//
// 无 Origin 也放行：那是命令行/本机脚本的特征，而不是浏览器的（浏览器发跨源请求一定带 Origin），
// 而能命令行打到本机端口的进程本来就能直接起浏览器 —— 真正的「不在本机的客户端」由 localPeer
// 那道环回判定挡在外面，这一道只管「在浏览器里的自己人 vs 在浏览器里的别人」。
func sameOriginCall(r *http.Request) bool {
	if r == nil {
		return false
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	// 比的是 scheme://host，端口也在里面：同一个 IP 上换端口就不是同一个 origin。
	return strings.EqualFold(u.Scheme+"://"+u.Host, requestOrigin(r))
}

// requestOrigin 复原请求自己的 origin。TLS 在这台服务上不存在（本地明文 HTTP），
// 但写死 http 会在将来加 TLS 的那一刻变成「同源判定永远失败」，所以照 X-Forwarded-Proto 与
// r.TLS 判一次 —— 三行，换来这条判据不依赖「本站永远不上 TLS」这个假设。
func requestOrigin(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if v := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); v != "" {
		scheme = v
	}
	return scheme + "://" + r.Host
}

// openableURL 校验并规范化「可以交给系统浏览器」的地址。
//
// 允许的只有 http/https 两个 scheme，而且是**白名单**不是黑名单：
// `javascript:`、`data:`、`file:`、`about:` 这些在浏览器里各有各自的杀伤面（前两个能带页面脚本，
// 后两个能带本机路径），而操作系统那侧的 FileProtocolHandler / xdg-open 认的就是「一个本机看得见的地址」，
// 页面脚本能递什么过去完全由它决定。scheme 不在两个之内就是一句拒绝。
func openableURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errBadURL("没有地址可打开")
	}
	if len(s) > maxOpenURLLen {
		return "", errBadURL("地址太长（上限 4096 字符）")
	}
	// 带空白与引号的地址在这一族里没有正当用途：它们要么本该被编码过，
	// 要么就是有人在试探启动器那一侧怎么切参数。挡在这里比挡在 shell 里便宜。
	if strings.ContainsAny(s, " \t\r\n\"'`<>") {
		return "", errBadURL("地址里有未编码的空白或引号")
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", errBadURL("不是合法地址：" + err.Error())
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return "", errBadURL("只能用 http 或 https 地址（当前是 " + displayScheme(u.Scheme) + "）")
	}
	if u.Host == "" {
		return "", errBadURL("地址里没有主机名")
	}
	if u.User != nil {
		// 带账号密码的地址交给操作系统之后各家浏览器的处置不一致（有的会弹一次确认），
		// 而这一族的用途只有「打开一个网页」，不需要为它保留这条路。
		return "", errBadURL("地址里不许带账号密码")
	}
	return u.String(), nil
}

func displayScheme(s string) string {
	if strings.TrimSpace(s) == "" {
		return "没有 scheme"
	}
	return s
}

// errBadURL 收成一个类型而不是裸 errors.New：调用方拿到的一定是 400，
// 「哪一种写法不行」写在消息里给用户看，判据则只看这一类。
type errBadURL string

func (e errBadURL) Error() string { return string(e) }
