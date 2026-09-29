package handler

// 桌面壳「把这个地址交给系统默认浏览器」端点 /api/desktop/open-url 的用例。
//
// 这一族的代价与自启那族不同，但同样不对称：它唯一的副作用是**在本机上起一个进程**。
// 于是两件事必须各自有判据：
//   ① 不该起的次数一次都不起（跨源调用、非法地址、平台没有这个形态 —— 三种都要看计数，
//      只看响应码的话「先起再报错」也是 400）；
//   ② 该起的那一次，起的时候带的是**校验后那一份地址**，不是请求里原始的字符串。
//
// 真起浏览器的那一口全部换成假口：包测试里跑一次就是给开发机弹一扇窗（本族硬规矩）。
// 因此默认装配那份（真 tray.DefaultBrowserCommand + 真 tray.SpawnLauncher）只能静态钉 ——
// 假口永远照不到默认口填错，这一格与 windowEnv 那格同一条理由。

import (
	"bytes"
	"encoding/json"
	"go/parser"
	"go/printer"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/desktop"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tray"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

type fakeOpen struct {
	goos    string
	gotURLs []string
	gotExes []string
	spawnN  int
	err     error
	// revealN 记「有没有人碰过窗口」，revealRet 决定「有没有窗口可带回」，
	// revealFG 决定「带回来之后有没有真的抢到前台」。
	// 两条路由各自数一遍：reveal 的三段判定里「有窗口就不该起浏览器」是靠这两个计数才说得清的。
	revealN   int
	revealRet bool
	revealFG  bool
}

func (f *fakeOpen) view() openView {
	return openView{
		goos: func() string {
			if f.goos == "" {
				return "windows"
			}
			return f.goos
		},
		// 命令构造用**真**的 tray.DefaultBrowserCommand（它是纯函数，不 exec），
		// 这里只记下起的是哪个 exe、参数里到底有没有那一条地址。
		command: tray.DefaultBrowserCommand,
		reveal: func() desktop.RevealResult {
			f.revealN++
			return desktop.RevealResult{Shown: f.revealRet, Foreground: f.revealFG}
		},
		spawn: func(exe string, args []string) error {
			f.spawnN++
			f.gotExes = append(f.gotExes, exe)
			f.gotURLs = append(f.gotURLs, strings.Join(args, " "))
			return f.err
		},
	}
}

const openHost = "127.0.0.1:8788"

func doOpen(t *testing.T, h *DesktopOpenHandler, body, origin string) (int, string, string, jsonx.Object) {
	t.Helper()
	return doOpenFrom(t, h, body, origin, "127.0.0.1:12345")
}

// doOpenFrom 多一个入参：对端地址。这一族的第二道闸门判的就是它，而 httptest.NewRequest
// 会把 RemoteAddr 默认填成 127.0.0.1 —— 不显式写出来，「非本机被拒」那一格就没法造。
func doOpenFrom(t *testing.T, h *DesktopOpenHandler, body, origin, remote string) (int, string, string, jsonx.Object) {
	t.Helper()
	return callRoute(t, h, "/api/desktop/open-url", body, origin, remote, h.openRoute)
}

// doReveal 与 doOpenFrom 同一条管道，只是换成 reveal 那条路由。
// 两条口共用一套闸门，所以两格的造法也必须共用一个函数 —— 各写一遍的话，
// 以后给这套闸门加第三道时只会改到其中一处，另一处从此无声放行。
func doReveal(t *testing.T, h *DesktopOpenHandler, body, origin, remote string) (int, string, string, jsonx.Object) {
	t.Helper()
	return callRoute(t, h, "/api/desktop/reveal", body, origin, remote, h.revealRoute)
}

func callRoute(t *testing.T, h *DesktopOpenHandler, path, body, origin, remote string,
	route func(*services.Ctx) error) (int, string, string, jsonx.Object) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "http://"+openHost+path, strings.NewReader(body))
	r.RemoteAddr = remote
	r.Header.Set("Content-Type", "application/json")
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	c := services.NewCtx(rec, r, path, nil)
	var raw string
	func() {
		defer func() {
			if p := recover(); p != nil {
				be, ok := p.(*common.BizError)
				if !ok {
					t.Fatalf("端点 panic 了非 BizError 的值：%#v", p)
				}
				b, _ := json.Marshal(map[string]any{"ok": false, "code": be.Code, "message": be.Msg})
				raw = string(b)
			}
		}()
		if err := route(c); err != nil {
			t.Fatalf("handler 不该返回 err：%v", err)
		}
		raw = rec.Body.String()
	}()
	var env struct {
		OK      bool           `json:"ok"`
		Code    string         `json:"code"`
		Message string         `json:"message"`
		Data    map[string]any `json:"data"`
	}
	if e := json.Unmarshal([]byte(raw), &env); e != nil {
		t.Fatalf("响应不是 JSON：%s", raw)
	}
	status := rec.Code
	if !env.OK && rec.Code == 200 {
		status = common.HTTPStatus(env.Code)
	}
	if env.Data == nil {
		env.Data = map[string]any{}
	}
	return status, env.Code, env.Message, jsonx.Object(env.Data)
}

// TestOpenSpawnsExactlyOnceWithTheValidatedURL 该起的那一次：一次、且带的是校验后的地址。
func TestOpenSpawnsExactlyOnceWithTheValidatedURL(t *testing.T) {
	f := &fakeOpen{}
	h := &DesktopOpenHandler{api: f.view()}
	status, _, msg, data := doOpen(t, h, `{"url":"http://example.com/a?b=1"}`, "http://"+openHost)
	if status != 200 {
		t.Fatalf("同源 + 合法地址本该成，实际 %d：%s %s", status, data.Get("code"), msg)
	}
	if f.spawnN != 1 {
		t.Fatalf("起了 %d 次进程，应当恰好一次", f.spawnN)
	}
	if !strings.Contains(f.gotURLs[0], "http://example.com/a?b=1") {
		t.Errorf("启动参数里没有那条地址：%q", f.gotURLs[0])
	}
	if got := data.Get("url"); got != "http://example.com/a?b=1" {
		t.Errorf("回包里的 url=%v，与递出去的那份不一致（前端照它显示，必须同源出处）", got)
	}
	if f.gotExes[0] == "" {
		t.Error("exe 是空的：一次什么都没起的成功")
	}
}

// TestOpenRejectsCrossOrigin 这道闸门挡的是「第三方网页借本机服务起进程」。
// 浏览器发跨源请求一定带 Origin，所以这一格是网页那条路的形状。
func TestOpenRejectsCrossOrigin(t *testing.T) {
	for _, origin := range []string{
		"http://evil.example",    // 彻底的 outsider
		"http://127.0.0.1:9999",  // 同一台机器、别的端口：origin 含端口，不是同源
		"https://127.0.0.1:8788", // 只差 scheme
		"http://localhost:8788",  // 同一个 IP 的另一个名字：这是另起的服务，不是同源
	} {
		f := &fakeOpen{}
		h := &DesktopOpenHandler{api: f.view()}
		status, code, _, _ := doOpen(t, h, `{"url":"http://example.com/"}`, origin)
		if status != 403 || code != "NOT_SAME_ORIGIN" {
			t.Errorf("Origin=%s 期望 403 NOT_SAME_ORIGIN，实际 %d %s", origin, status, code)
		}
		if f.spawnN != 0 {
			t.Errorf("Origin=%s 时竟然起了进程（先起再拒 = 闸门是装饰）", origin)
		}
	}
}

// TestOpenRejectsNonLoopbackPeer 第二道闸门判的是**连接对端**，不是请求头。
//
// 为什么同源判定不够：Origin 是浏览器给的，非浏览器的客户端想写什么写什么；而监听地址可配
// （ai.server.host 配成 0.0.0.0 就是整张网卡都在听）。这一族唯一的副作用是在本机起一个进程，
// 所以「是不是本机来的」只能问 TCP 那一侧。第四格是最容易写错的一条：::1 在 Windows 上是
// 「localhost」的另一种解析结果，把它当非环回就等于把壳自己的请求拒了。
func TestOpenRejectsNonLoopbackPeer(t *testing.T) {
	for _, tc := range []struct {
		remote string
		wantOK bool
	}{
		{"203.0.113.7:44444", false}, // 同网段另一台机器
		{"10.0.5.9:52233", false},    // 内网地址
		{"[::2]:44444", false},       // 非环回的 IPv6
		{"[::1]:52233", true},        // 本机（localhost 解析成 IPv6 的那一种）
		{"127.0.0.53:1", true},       // 本机（环回段不止 127.0.0.1 一个地址）
		{"127.0.0.1", true},          // 没带端口的形态仍然认（判据不该依赖端口这一段）
		{"", false},                  // 读不到对端 = 不是本机，保守处置
		{"evil.example:443", false},  // 连 IP 都不是
	} {
		f := &fakeOpen{}
		h := &DesktopOpenHandler{api: f.view()}
		status, code, _, _ := doOpenFrom(t, h, `{"url":"https://example.com/"}`, "http://127.0.0.1:8788", tc.remote)
		if tc.wantOK {
			if status != 200 || f.spawnN != 1 {
				t.Errorf("对端 %s 是本机，期望放行且起一次，实际 %d/%s、起了 %d 次",
					tc.remote, status, code, f.spawnN)
			}
			continue
		}
		if status != 403 || code != "NOT_LOCAL" {
			t.Errorf("对端 %s 不该被放行，期望 403 NOT_LOCAL，实际 %d %s", tc.remote, status, code)
		}
		if f.spawnN != 0 {
			t.Errorf("对端 %s 时竟然起了进程（先起再拒 = 闸门是装饰）", tc.remote)
		}
	}

	// 顺序本身也要有一格：上面每条送的都是**合法**地址，把本机判定挪到白名单之后照样全绿
	// （非本机 + 合法地址 = 仍然是 403 NOT_LOCAL）—— 那是一个等价变异，台账 L14 就是这么露馅的。
	// 这一格送一条乱码地址过来：两道闸门谁在前，读数是 403 与 400 的区别，一眼分得开。
	f := &fakeOpen{}
	h := &DesktopOpenHandler{api: f.view()}
	status, code, _, _ := doOpenFrom(t, h, `{"url":"javascript:alert(1)"}`, "http://127.0.0.1:8788", "203.0.113.7:44444")
	if status != 403 || code != "NOT_LOCAL" {
		t.Errorf("非本机 + 乱码地址：期望先被本机判定拦成 403 NOT_LOCAL，实际 %d %s（先判地址 = 闸门顺序反了）", status, code)
	}
	if f.spawnN != 0 {
		t.Errorf("非本机那条路起了进程（起了 %d 次）", f.spawnN)
	}
}

// TestOpenWithoutOriginIsTrustedLocalCall 无 Origin = 命令行/本机脚本的特征，不是浏览器的。
// 这一格是**刻意放行**的记录，不是漏判：能命令行打到本机端口的进程本来就能直接起浏览器，
// 把它拒了只会让 --window 那条真机验证没法打这条接口 —— 而「根本不在本机」的那一类
// 由 localPeer 那道环回判定挡着（对端非环回一律 403，见上一格）。
func TestOpenWithoutOriginIsTrustedLocalCall(t *testing.T) {
	f := &fakeOpen{}
	h := &DesktopOpenHandler{api: f.view()}
	status, _, _, _ := doOpen(t, h, `{"url":"https://example.com/"}`, "")
	if status != 200 {
		t.Fatalf("无 Origin 的本机调用期望放行，实际 %d", status)
	}
	if f.spawnN != 1 {
		t.Errorf("放行却没起进程：闸门放行的是路径，不是空响应（起了 %d 次）", f.spawnN)
	}
}

// TestOpenRefusesBadURLs 白名单只有 http/https 两个 scheme。
// 每一条都要看计数：拒绝必须是**一次都没起**。
func TestOpenRefusesBadURLs(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"javascript 伪协议", `{"url":"javascript:alert(1)"}`},
		{"file 本机路径", `{"url":"file:///C:/Windows/win.ini"}`},
		{"data 内联页", `{"url":"data:text/html,<script>alert(1)</script>"}`},
		{"about 空页", `{"url":"about:blank"}`},
		{"没有 scheme", `{"url":"example.com/a"}`},
		{"空地址", `{"url":""}`},
		{"缺字段", `{}`},
		{"只有 scheme", `{"url":"http://"}`},
		{"带账号密码", `{"url":"http://admin:pass@example.com/"}`},
		{"带空白", `{"url":"http://example.com/a b"}`},
		{"带引号", `{"url":"http://example.com/\"x\""}`},
		{"换行注入", "  {\"url\":\"http://example.com/\\n evil\"}"},
		{"超长地址", `{"url":"` + "http://example.com/" + strings.Repeat("a", 5000) + `"}`},
	}
	for _, c := range cases {
		f := &fakeOpen{}
		h := &DesktopOpenHandler{api: f.view()}
		status, code, msg, _ := doOpen(t, h, c.body, "http://"+openHost)
		if status != 400 || code != "BAD_URL" {
			t.Errorf("%s：期望 400 BAD_URL，实际 %d %s（%s）", c.name, status, code, msg)
		}
		if f.spawnN != 0 {
			t.Errorf("%s：拒绝了却还是起了进程（%d 次）—— 顺序错了", c.name, f.spawnN)
		}
		if strings.TrimSpace(msg) == "" {
			t.Errorf("%s：400 没带实话，用户只看得到「点了没反应」", c.name)
		}
	}
}

// TestOpenReportsUnsupportedPlatform 没有这个形态的平台：构造器先报错，一次都不起。
func TestOpenReportsUnsupportedPlatform(t *testing.T) {
	f := &fakeOpen{goos: "plan9"}
	h := &DesktopOpenHandler{api: f.view()}
	status, code, msg, _ := doOpen(t, h, `{"url":"http://example.com/"}`, "http://"+openHost)
	if status != 400 || code != "PLATFORM_UNSUPPORTED" {
		t.Fatalf("期望 400 PLATFORM_UNSUPPORTED，实际 %d %s", status, code)
	}
	if f.spawnN != 0 {
		t.Errorf("平台不支持时起了 %d 次进程", f.spawnN)
	}
	if !strings.Contains(msg, "plan9") {
		t.Errorf("报错里该带上是哪个平台，实际：%q", msg)
	}
}

// TestOpenReportsSpawnFailure 启动失败要如实报错：默认浏览器不存在时的表现就是
// 「地址栏里的链接点了没反应」，静默吞掉等于把这条缺陷留给用户去猜。
func TestOpenReportsSpawnFailure(t *testing.T) {
	f := &fakeOpen{err: os.ErrPermission}
	h := &DesktopOpenHandler{api: f.view()}
	status, code, msg, _ := doOpen(t, h, `{"url":"http://example.com/"}`, "http://"+openHost)
	if status != 500 || code != "OPEN_FAILED" {
		t.Fatalf("期望 500 OPEN_FAILED，实际 %d %s", status, code)
	}
	if !strings.Contains(msg, "permission") {
		t.Errorf("原始错误没带出来：%q", msg)
	}
	if f.spawnN != 1 {
		t.Errorf("失败那一路也该只起一次（实际 %d）", f.spawnN)
	}
}

// TestOpenableURLNormalizes 校验与规范化是一份不是两份：递给启动器的必须是 u.String() 那一份。
// 三条期望各有用途：首尾空白抹掉（命令行里带空格的参数是另一回事）、
// 大写 scheme 归一（`HTTP://` 在白名单上算 http，递出去时也得以小写递）、
// 非 ASCII 路径转百分号（argv 里带裸中文在不同宿主上的处置不一致，规范化之后只有一种写法）。
func TestOpenableURLNormalizes(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"  http://example.com/x  ", "http://example.com/x"},
		{"HTTP://example.com/a", "http://example.com/a"},
		{"http://example.com/你好", "http://example.com/%E4%BD%A0%E5%A5%BD"},
		{"http://example.com", "http://example.com"},
		// https 这一格是**生产上最常见的那一条**（页面递出来的绝对地址基本都是它），
		// 全表只写 http 的话，「白名单里少放一个协议」这种改法在这份用例上是绿的 ——
		// 台账 L2 那一格就是这么被抓到没抓到的分界。
		{"https://example.com/x?y=1#z", "https://example.com/x?y=1#z"},
	} {
		got, err := openableURL(c.in)
		if err != nil {
			t.Errorf("%q 本该合法：%v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("规范化结果：%q 应为 %q", got, c.want)
		}
	}
}

// TestDefaultOpenViewPointsAtTheRealLauncher 默认口是本族唯一「填错也编译得过」的地方：
// 把 spawn 写成空函数、或把 command 换成自己另编的一条命令行，假口永远照不到，
// 表现是测试全绿而真机上一次浏览器都不起（与 windowEnv 那格同一条理由，所以只能静态钉）。
func TestDefaultOpenViewPointsAtTheRealLauncher(t *testing.T) {
	body := goCodeWithoutComments(t, "desktop_open_handler.go")
	for _, need := range []string{
		`command:\s+tray\.DefaultBrowserCommand\b`,
		`spawn:\s+func\(exe string, args \[\]string\) error`,
		`tray\.SpawnLauncher\(`,
	} {
		if !regexp.MustCompile(need).MatchString(body) {
			t.Errorf("默认装配里少了 %s —— 启动器与真包分叉了", need)
		}
	}
	// 反向：不许在这一族里另写一条启动命令行。三条字面值都只可能出现在**注释**里
	// （正文的说明就写着 xdg-open），所以判据必须先剥注释再比 —— 拿原文比会是恒红，
	// 而把它放宽成「也允许注释」就又变成一条不会说话的围栏。
	for _, forbid := range []string{"rundll32", "xdg-open", `"open",`} {
		if strings.Contains(body, forbid) {
			t.Errorf("默认装配的代码里出现了 %s：启动命令只有 tray.DefaultBrowserCommand 一份出处", forbid)
		}
	}
}

// TestOpenRouteIsRegisteredAndDeclared 运行期真实路由表里必须有这一条，
// 且与 routes.go 的声明、分片里前端调用的是同一个字符串 —— 三层里任何一层拼错都只是静默 404。
func TestOpenRouteIsRegisteredAndDeclared(t *testing.T) {
	const path = "/api/desktop/open-url"
	fac := goCodeWithoutComments(t, "../factory.go")
	if !regexp.MustCompile(`handler\.NewDesktopOpenHandler\(\s*handler\.DesktopHomeURL\(d\.Config\.Host\(\), d\.Port\),\s*d\.DesktopOn,\s*\)\.Register\(router\)`).MatchString(fac) {
		t.Errorf("factory 没有把两份宿主事实递给 DesktopOpenHandler（reveal 那条退路因此永远回 none 或永远起浏览器）")
	}
	// 反向：那道闸门不许从 DesktopFlags 的长度推出来。两份列表回答的是两个问题 ——
	// #68 之后 `--no-tray` 也在登记偏离项里，于是「长度>0」在一个一张脸都没有的无头服务上为真，
	// 表现就是 e2e 的 C22/C24：往本机端口乱发一条 POST 也能让服务器起一个浏览器。
	if strings.Contains(fac, "len(d.DesktopFlags)") {
		t.Error("reveal 的闸门又改成看 DesktopFlags 的长度了：那是登录项的偏离清单，不是「开着几张脸」")
	}
	// 这里的 \s+ 不是随手写的：printer 在剥掉注释后会把相邻字段名的类型列对齐，
	// 「DesktopOn」与「bool」之间在打印结果里是四个空格，而源文件里是一个。
	if !regexp.MustCompile(`DesktopOn\s+bool`).MatchString(fac) {
		t.Error("web.Deps 里没有 DesktopOn 这一格了，上面的判据要一起改")
	}
	table := readRepoSource(t, "../routes.go")
	if !strings.Contains(table, `{"POST", "`+path+`", "desktop"}`) {
		t.Errorf("routes.go 的 RouteTable 里没声明 POST %s", path)
	}
	shard := pageCodeWithoutComments(t, "../static/split/app.js/12d-desktop-chrome.js")
	if !strings.Contains(shard, `api('POST', '`+path+`'`) {
		t.Errorf("分片里没有 api('POST', '%s'：前后端已经分叉", path)
	}
	src := goCodeWithoutComments(t, "desktop_open_handler.go")
	if !regexp.MustCompile(`r\.Post\("` + regexp.QuoteMeta(path) + `"`).MatchString(src) {
		t.Errorf("handler 的 Register 里没有这条路由")
	}
}

// TestOpenSchemeGateSitsBetweenResolveAndPost 页面那一道协议闸门必须**夹在**「解析成绝对地址」
// 与「发请求」之间。这个顺序不是讲究：写在解析之前，协议相对写法（//host/x，解析后才是 https:）
// 会被自己的闸门挡在外面，外链照旧静默失效 —— 也就是这一族开工前要治的那个病，原样复发。
func TestOpenSchemeGateSitsBetweenResolveAndPost(t *testing.T) {
	shard := pageCodeWithoutComments(t, "../static/split/app.js/12d-desktop-chrome.js")
	iResolve := strings.Index(shard, "abs = new URL(raw, location.href).href")
	iGate := strings.Index(shard, "openableRe.test(abs)")
	iPost := strings.Index(shard, "api('POST', '/api/desktop/open-url'")
	if iResolve < 0 || iGate < 0 || iPost < 0 {
		t.Fatalf("三句里有哪一句被改名了：解析=%d 闸门=%d 发请求=%d（-1 就是没找到）", iResolve, iGate, iPost)
	}
	if !(iResolve < iGate && iGate < iPost) {
		t.Errorf("闸门不在中间：解析 %d / 判协议 %d / 发请求 %d", iResolve, iGate, iPost)
	}
}

// TestOpenSchemeAllowlistsAgreeOnBothSides 两张协议表必须是**同一集合**。这条与上面那条
// 管的不是同一件事：闸门位置判的是「有没有放行到服务侧」，这条判的是「放行了哪几种」。
// 页面多放行一种（典型是有人往 openableSchemes 里加 file/mailto）就是页面发出去、
// 服务侧一律 400 —— 于是那条链又变回静默失效，而且只在真机上看得见。
// 判据走集合而不是逐字节比字符串：case 那一行被 gofmt 拆成两行是本分内的事，不该红。
func TestOpenSchemeAllowlistsAgreeOnBothSides(t *testing.T) {
	shard := pageCodeWithoutComments(t, "../static/split/app.js/12d-desktop-chrome.js")
	jsSet := quotedItems(t,
		regexp.MustCompile(`var openableSchemes = \[([^\]]*)\]`).FindStringSubmatch(shard),
		"页面那张协议表")
	src := goCodeWithoutComments(t, "desktop_open_handler.go")
	goSet := quotedItems(t,
		regexp.MustCompile(`(?s)case\s+((?:"[a-z]+",\s*)+"[a-z]+")\s*:`).FindStringSubmatch(src),
		"服务侧白名单")
	if !sameStringSet(jsSet, goSet) {
		t.Errorf("两侧协议集合分叉：页面 %v / 服务 %v", jsSet, goSet)
	}
}

func quotedItems(t *testing.T, sub []string, what string) []string {
	t.Helper()
	if len(sub) < 2 {
		t.Errorf("没解析出 %s —— 那一侧的写法被改了，围栏该跟着改而不是沉默", what)
		return nil
	}
	var out []string
	for _, m := range regexp.MustCompile(`['"]([a-z]+)['"]`).FindAllStringSubmatch(sub[1], -1) {
		out = append(out, m[1])
	}
	return out
}

func sameStringSet(a, b []string) bool {
	seen := map[string]bool{}
	for _, s := range a {
		seen[s] = true
	}
	for _, s := range b {
		if !seen[s] {
			return false
		}
		delete(seen, s)
	}
	return len(seen) == 0
}

// ------------------------------------------------------------------ 读源码的三只手

//
// 三条都有存在的理由，不是礼节：
//   - 判「接线在不在」拿**带注释**的原文比，就会被自己写下的说明文字撑成恒真或恒红
//     （这一族的注释里就写着 xdg-open、写着这条路由的路径）。
//   - Go 那侧走 parser：字符串字面量里有 `//`（每一条 http:// 地址），按行切注释会连正文一起切掉。
//   - 页面那侧按整行切：分片的注释全是独立整行，而 JS 的字符串里同样有 `//`。

func readRepoSource(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(rel)
	if err != nil {
		t.Fatalf("读不到 %s：%v", rel, err)
	}
	return string(b)
}

// goCodeWithoutComments 用 go/parser 读完再打回来，注释不参与打印。
func goCodeWithoutComments(t *testing.T, rel string) string {
	t.Helper()
	fset := token.NewFileSet()
	// 关键在**解析时就不要收注释**（mode 传 0，不是 parser.ParseComments）：
	// 只把 f.Comments 抹成 nil 是没用的 —— 文档注释还挂在每个节点的 Doc 字段上，
	// printer 照样把它们打回来，于是这条「先剥注释」的围栏在原地变成一条不说话的围栏，
	// 而它报出来的红看起来像「代码里真的写着第二条启动命令」。
	f, err := parser.ParseFile(fset, rel, nil, 0)
	if err != nil {
		t.Fatalf("解析 %s 失败：%v", rel, err)
	}
	var buf bytes.Buffer
	if err := printer.Fprint(&buf, fset, f); err != nil {
		t.Fatalf("打印 %s 失败：%v", rel, err)
	}
	return buf.String()
}

// pageCodeWithoutComments 剥掉整行注释（`//` 开头、`/* … */` 独占行、jsdoc 的 `*` 续行）。
// 只在**整行**层面判断，绝不去动行内的 `//` —— 那正好是每条 http:// 地址的写法。
func pageCodeWithoutComments(t *testing.T, rel string) string {
	t.Helper()
	raw := readRepoSource(t, rel)
	var out []string
	inBlock := false
	for _, line := range strings.Split(raw, "\n") {
		t0 := strings.TrimLeft(line, " \t")
		t0 = strings.TrimRight(t0, "\r")
		switch {
		case inBlock:
			if strings.HasPrefix(t0, "*/") || strings.Contains(t0, "*/") {
				inBlock = false
			}
			continue
		case strings.HasPrefix(t0, "/*"):
			if !strings.Contains(t0, "*/") {
				inBlock = true
			}
			continue
		case strings.HasPrefix(t0, "//"), strings.HasPrefix(t0, "*"):
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// ───────────────────────── /api/desktop/reveal（第二个实例该做的事）

func revealHandler(f *fakeOpen, home string, desktopOn bool) *DesktopOpenHandler {
	return &DesktopOpenHandler{api: f.view(), home: home, desktopOn: desktopOn}
}

// TestRevealRejectsNonLocalAndForeignOrigin 两条闸门对 reveal 同样成立，且被拒时**一次都没碰窗口**。
// 只看响应码不够：先带回前台再报 403 的那一种实现，用户在屏幕上看见的是「窗口自己跳出来了」，
// 而发起这件事的是网络上（或浏览器里）的别人。
func TestRevealRejectsNonLocalAndForeignOrigin(t *testing.T) {
	cases := []struct {
		name   string
		remote string
		origin string
		code   string
	}{
		{"对端在网段里", "10.0.5.9:52233", "http://127.0.0.1:8788", "NOT_LOCAL"},
		{"对端在公网", "203.0.113.7:44444", "", "NOT_LOCAL"},
		{"第三方网页发的", "127.0.0.1:12345", "http://evil.example", "NOT_SAME_ORIGIN"},
		{"同机别的端口", "127.0.0.1:12345", "http://127.0.0.1:9999", "NOT_SAME_ORIGIN"},
	}
	for _, tc := range cases {
		f := &fakeOpen{revealRet: true}
		h := revealHandler(f, "http://127.0.0.1:8788/", true)
		status, code, _, _ := doReveal(t, h, "{}", tc.origin, tc.remote)
		if status != 403 || code != tc.code {
			t.Errorf("%s：期望 403 %s，实际 %d %s", tc.name, tc.code, status, code)
		}
		if f.revealN != 0 || f.spawnN != 0 {
			t.Errorf("%s：被拒之后碰了窗口 %d 次、起了进程 %d 次（闸门必须是第一道，不是装饰）",
				tc.name, f.revealN, f.spawnN)
		}
	}
}

// TestRevealPrefersLiveWindowOverAnyLauncher 有活窗口时**只**带回窗口，一次进程都不起。
// 这条顺序是这一格的全部价值：反过来的话「窗口被藏起来」的机器上用户会同时拿到
// 一张回到前台的窗口和一扇多出来的浏览器页面。
func TestRevealPrefersLiveWindowOverAnyLauncher(t *testing.T) {
	f := &fakeOpen{revealRet: true, revealFG: true}
	h := revealHandler(f, "http://127.0.0.1:8788/", true)
	status, _, _, data := doReveal(t, h, "{}", "", "127.0.0.1:12345")
	if status != 200 || data.Get("mode") != "window" {
		t.Fatalf("有窗口时期望 200 mode=window，实际 %d %v", status, data)
	}
	if f.revealN != 1 {
		t.Errorf("带回前台该正好一次，实际 %d 次", f.revealN)
	}
	if f.spawnN != 0 {
		t.Errorf("窗口已经回来了还起了 %d 次进程（屏幕上多一张脸）", f.spawnN)
	}
}

// TestRevealCarriesTheForegroundVerdict mode=window 那一份回执必须把「有没有真的抢到前台」
// 原样带出去，两个方向都要。
//
// 这一格是 #54 的承重点：说那句话的人（第二个实例）在另一个进程里，它能说的完全取决于这里
// 递过去什么。少了 foreground 这个键，唤醒那一句就只能永远说「已带回前台」—— 而真机上
// SetForegroundWindow 被前台锁拒掉是常态，屏幕上什么都没变。
// 两个方向都钉是因为它们的坏法不同：恒真就是原来那个谎；恒假则让每一次成功的唤醒
// 都多说一句「任务栏图标在闪」，用户会去找一个没在闪的图标。
func TestRevealCarriesTheForegroundVerdict(t *testing.T) {
	for _, tc := range []struct {
		name string
		fg   bool
	}{
		{"抢到前台了要说抢到", true},
		{"没抢到前台不许说抢到", false},
	} {
		f := &fakeOpen{revealRet: true, revealFG: tc.fg}
		h := revealHandler(f, "http://127.0.0.1:8788/", true)
		status, _, _, data := doReveal(t, h, "{}", "", "127.0.0.1:12345")
		if status != 200 || data.Get("mode") != "window" {
			t.Fatalf("%s：期望 200 mode=window，实际 %d %v", tc.name, status, data)
		}
		if !data.Has("foreground") {
			t.Fatalf("%s：回执里没有 foreground 这个键（%v）—— 对面只能按最乐观的那一句转述", tc.name, data)
		}
		if data.Bool("foreground") != tc.fg {
			t.Errorf("%s：foreground=%v，壳给的是 %v", tc.name, data.Bool("foreground"), tc.fg)
		}
	}
}

// TestRevealForegroundIsOnlyClaimedForAWindow browser / none 两档不许带 foreground：
// 那两种情况本进程压根没有窗口，「抢到前台」这件事无从谈起，而带上一个恒假的键会让
// 读它的人以为「窗口出来了但没抢到」—— 那是比不说更糟的误导。
func TestRevealForegroundIsOnlyClaimedForAWindow(t *testing.T) {
	for _, tc := range []struct {
		name      string
		home      string
		desktopOn bool
		mode      string
	}{
		{"起了浏览器", "http://127.0.0.1:8788/", true, "browser"},
		{"纯后端服务", "http://127.0.0.1:8788/", false, "none"},
	} {
		f := &fakeOpen{}
		h := revealHandler(f, tc.home, tc.desktopOn)
		status, _, _, data := doReveal(t, h, "{}", "", "127.0.0.1:12345")
		if status != 200 || data.Get("mode") != tc.mode {
			t.Fatalf("%s：期望 200 mode=%s，实际 %d %v", tc.name, tc.mode, status, data)
		}
		if data.Has("foreground") {
			t.Errorf("%s：mode=%s 却带了 foreground=%v（没有窗口，这一格不该有答案）",
				tc.name, tc.mode, data.Bool("foreground"))
		}
	}
}

// TestRevealFallsBackToBrowserOnlyWhenADesktopFaceIsOpen 没有窗口时的三段退路。
// 最后那一段（纯后端服务）是 e2e 与真服务器共同依赖的那一条：**一次都不许起**，
// 否则这条口就成了「本机任意进程 → 在这台机器上弹浏览器」。
func TestRevealFallsBackToBrowserOnlyWhenADesktopFaceIsOpen(t *testing.T) {
	cases := []struct {
		name      string
		home      string
		desktopOn bool
		mode      string
		spawns    int
	}{
		{"开着托盘、没窗口 → 交给默认浏览器", "http://127.0.0.1:8788/", true, "browser", 1},
		{"纯后端服务 → none 且一次都不起", "http://127.0.0.1:8788/", false, "none", 0},
		{"开着桌面脸但地址还没定（随机端口）→ none", "", true, "none", 0},
	}
	for _, tc := range cases {
		f := &fakeOpen{}
		h := revealHandler(f, tc.home, tc.desktopOn)
		status, _, _, data := doReveal(t, h, "{}", "", "127.0.0.1:12345")
		if status != 200 || data.Get("mode") != tc.mode {
			t.Errorf("%s：期望 200 mode=%s，实际 %d %v", tc.name, tc.mode, status, data)
		}
		if f.spawnN != tc.spawns {
			t.Errorf("%s：期望起进程 %d 次，实际 %d 次", tc.name, tc.spawns, f.spawnN)
		}
		if f.revealN != 1 {
			t.Errorf("%s：退路之前没问过有没有窗口（revealN=%d）—— 有窗口时它会一直被当成没窗口", tc.name, f.revealN)
		}
	}
}

// TestRevealOpensItsOwnHomeNotWhateverTheCallerSays 这条口**不读请求体里的地址**。
// 它是 open-url 的兄弟，不是别名：body 里递一条外部 URL 进来，起浏览器时带出去的
// 仍然只能是对面那个进程自己的主页。少了这一格，「reveal」就成了一个绕过白名单的 open-url。
func TestRevealOpensItsOwnHomeNotWhateverTheCallerSays(t *testing.T) {
	f := &fakeOpen{}
	h := revealHandler(f, "http://127.0.0.1:8788/", true)
	status, _, _, data := doReveal(t, h, `{"url":"http://evil.example/","mode":"window"}`, "", "127.0.0.1:12345")
	if status != 200 || data.Get("mode") != "browser" {
		t.Fatalf("期望 200 mode=browser，实际 %d %v", status, data)
	}
	if f.spawnN != 1 {
		t.Fatalf("期望正好起一次，实际 %d 次", f.spawnN)
	}
	if !strings.Contains(f.gotURLs[0], "127.0.0.1:8788") {
		t.Errorf("起浏览器带出去的不是自家地址：%q", f.gotURLs[0])
	}
	if strings.Contains(f.gotURLs[0], "evil") {
		t.Errorf("请求体里的地址被当成了要打开的目标（reveal 成了 open-url 的别名）：%q", f.gotURLs[0])
	}
}

// TestRevealRouteIsDeclaredAndRegistered 与 open-url 同一套三层接线：routes.go 声明、
// handler 挂载。前端这一侧没有调用方（是**另一个进程**调），所以第三层换成「被拒那一侧的调用点在 app 包里」。
func TestRevealRouteIsDeclaredAndRegistered(t *testing.T) {
	const path = "/api/desktop/reveal"
	src := goCodeWithoutComments(t, "desktop_open_handler.go")
	if !regexp.MustCompile(`r\.Post\("` + regexp.QuoteMeta(path) + `"`).MatchString(src) {
		t.Errorf("handler 的 Register 里没有 POST %s", path)
	}
	if !strings.Contains(readRepoSource(t, "../routes.go"), `{"POST", "`+path+`", "desktop"}`) {
		t.Errorf("routes.go 的 RouteTable 里没声明 POST %s", path)
	}
	wake := goCodeWithoutComments(t, "../../app/wake_cli.go")
	if !strings.Contains(wake, `revealPath = "`+path+`"`) {
		t.Errorf("app 那一侧没有把 %s 写成常量 —— 两边各拼一遍迟早分叉", path)
	}
}

// TestDesktopHomeURLNormalizesUnlistableHosts 监听地址翻不成能打开的地址这一格，
// 后果是「用户双击图标之后浏览器开到 http://0.0.0.0:8788/ 然后报打不开」。
func TestDesktopHomeURLNormalizesUnlistableHosts(t *testing.T) {
	cases := []struct{ host, want string }{
		{"0.0.0.0", "http://127.0.0.1:8788/"},
		{"", "http://127.0.0.1:8788/"},
		{"::", "http://127.0.0.1:8788/"},
		{"localhost", "http://127.0.0.1:8788/"},
		{"  127.0.0.1 ", "http://127.0.0.1:8788/"},
		{"192.168.1.20", "http://192.168.1.20:8788/"}, // 用户显式绑的地址要原样留着
	}
	for _, tc := range cases {
		if got := DesktopHomeURL(tc.host, 8788); got != tc.want {
			t.Errorf("host=%q 期望 %s，实际 %s", tc.host, tc.want, got)
		}
	}
	if got := DesktopHomeURL("127.0.0.1", 0); got != "" {
		t.Errorf("随机端口不该拼出一个没人听的地址，实际 %q", got)
	}
}
