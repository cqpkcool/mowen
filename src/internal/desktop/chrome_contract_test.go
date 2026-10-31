package desktop

// 无边框形状那条窗框的**跨语言契约**围栏（Go ⇄ 页面 ⇄ Wails 分发器）。
//
// 为什么这一族必须由围栏守着，而不是「跑一遍看看」：四段接线分处四种语言、三个文件，
// 而每一处接错的后果都是同一句话 —— 「按了没反应」。不报错、不 panic、不 404，
// 编译与单元测试全绿。下面每条判据都指着这么一种「只有这一处知道」的错法：
//
//   - Go 递了标记、页面没接 → 无边框窗口上一条把手都没有（用户只能去任务栏右键）；
//   - Go 没开 BindingsAllowedOrigins → 三枚钮与拖动全被闸门整条丢掉，日志外面一句报错都没有；
//   - close= 的两个取值改名而页面没跟 → 起了托盘的机器上点关闭把整个服务退了（或反过来）；
//   - data-edge 里打错一个字母 → 那一条边的光标对、按下去缩不动，其余七条照常，最难复现的一种。
//
// 口径照 isolation_fence_test.go：读的是**源码文件本身**（这些判断关于接线，不是关于行为，
// 行为那部分在 desktop_test.go 的纯函数用例里）。两侧都剥注释 —— 见 withoutComments 那段。

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// 这一族的四份落点。路径写死而不是扫目录：扫目录会在有人把分片改名时把判据一起改没了 ——
// 那时该红的是「找不到文件」。
var (
	chromeGoFile   = filepath.Join("internal", "desktop", "desktop.go")
	chromeImplFile = filepath.Join("internal", "desktop", "desktop_windows.go")
	chromeHTMLFile = filepath.Join("internal", "web", "static", "split", "index.html", "01-head-layout")
	chromeCSSFile  = filepath.Join("internal", "web", "static", "split", "style.css", "14-desktop-chrome.css")
	chromeJSFile   = filepath.Join("internal", "web", "static", "split", "app.js", "12d-desktop-chrome.js")
	chromeTabsFile = filepath.Join("internal", "web", "static", "split", "app.js", "12f-work-tabs.js")
)

func readRepoText(t *testing.T, rel string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(srcRootOf(t), rel))
	if err != nil {
		t.Fatalf("读 %s 失败：%v（这一族的判据没有落点时必须是红，不是跳过）", rel, err)
	}
	return string(raw)
}

// readGoCode 读一份 Go 源码并只留代码（解析走 AST，见 isolation_fence_test.go 的 codeOnly）。
func readGoCode(t *testing.T, rel string) string {
	t.Helper()
	return codeOnly(t, rel, readRepoText(t, rel))
}

// readPageText 读一份页面资产（HTML/CSS/JS 分片）并洗掉说明性文本。
func readPageText(t *testing.T, rel string) string {
	t.Helper()
	return withoutComments(readRepoText(t, rel))
}

// reLineComment 整行的注释：JS 的 //、块注释中间那些以 * 开头的续行。
// 只认「行首」是有意的 —— 行尾注释会跟着代码一起被改，本来就是判据该看见的东西，
// 而这一族四份文件里一处行尾注释都没有（实测：删掉整行注释之后字节数不变的只有说明段）。
var reLineComment = regexp.MustCompile(`(?m)^[ \t]*(?://[^\n]*|\*[^\n]*)$`)

var reBlockComment = regexp.MustCompile(`(?s)/\*.*?\*/|<!--.*?-->`)

// withoutComments 把三种「说明性文本」洗掉：/* */ 块、<!-- --> 段、整行注释。
//
// 为什么这一族必须洗：判据全是「字符串两侧相等」那一类，而这一族的文件里恰好写着
// 与被判对象同形的东西 —— desktop.go 的注释抄了一遍 shellMarker 的那两句、JS 的头注释
// 抄了一遍 close= 的取值、HTML 那段抄了 data-edge 的惯例。不洗的话，「代码改了注释没改」
// 会由注释替代码作证，那条围栏就从抓缺陷变成抓诚实 —— 越留着越危险。
func withoutComments(src string) string {
	s := reBlockComment.ReplaceAllString(src, "")
	return reLineComment.ReplaceAllString(s, "")
}

func requireMatch(t *testing.T, re *regexp.Regexp, src, what string) []string {
	t.Helper()
	if !re.MatchString(src) {
		t.Fatalf("%s：认不出 %s —— 接线换了写法，判据要一起改，不能放宽", what, re)
	}
	return re.FindStringSubmatch(src)
}

// TestCloseVerdictTravelsAcrossTheBoundary 钉住 close= 那两个取值在两侧**集合相同**。
//
// 为什么判集合而不是判「两边都出现过 hide/quit 两个词」：改名单侧是最常见的一次重构
// （把 quit 换成 exit 读起来更顺），而两个词都在场时那种改动一点信号都没有 ——
// 后果是页面里那条三元永久走 else 分支，起了托盘的机器上关窗 = 退整个服务。
func TestCloseVerdictTravelsAcrossTheBoundary(t *testing.T) {
	goSrc := readGoCode(t, chromeGoFile)
	// shellMarker 里那两句赋值就是取值表：close := "quit" / close = "hide"
	goVals := map[string]bool{}
	for _, m := range regexp.MustCompile(`close\s*:?= "([a-z]+)"`).FindAllStringSubmatch(goSrc, -1) {
		goVals[m[1]] = true
	}
	if len(goVals) == 0 {
		t.Fatalf("%s 里认不出 close 的取值表（shellMarker 改写法了？）", chromeGoFile)
	}

	jsSrc := readPageText(t, chromeJSFile)
	m := requireMatch(t, regexp.MustCompile(`close=\((\w+)\|(\w+)\)`), jsSrc, "页面解析 close= 的那一段")
	jsVals := map[string]bool{m[1]: true, m[2]: true}

	if fmt.Sprint(sortedKeys(goVals)) != fmt.Sprint(sortedKeys(jsVals)) {
		t.Errorf("close= 的取值两侧分叉：Go 发 %v，页面认 %v（一侧改名而另一侧没跟，那枚关闭钮就永久走错分支）",
			sortedKeys(goVals), sortedKeys(jsVals))
	}
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// TestHideAndQuitLandOnDifferentDispatcherMessages 钉住那条三元本身：hide→WH、其余→Q。
//
// 为什么要精确到这一行的形状：两个消息码互换以后，字符串两侧都还在场、集合判据照样绿，
// 但表现是「托盘机器上点关闭把进程退了（托盘跟着不见了）」+「没托盘的机器上点关闭窗口藏了
// 而进程还在，且再也没有第二张脸能把它叫回来」—— 一侧是丢数据，一侧是丢窗口。
func TestHideAndQuitLandOnDifferentDispatcherMessages(t *testing.T) {
	js := readPageText(t, chromeJSFile)
	// Wails 分发器认的那两个裸码（v2.16.0 internal/frontend/desktop/windows/frontend.go）。
	for _, code := range []string{"'WH'", "'Q'", "'Wm'", "'Wt'", "'drag'"} {
		if !strings.Contains(js, code) {
			t.Errorf("页面里没有 %s 那条消息：那一个窗口动作没有出口", code)
		}
	}
	requireMatch(t, regexp.MustCompile(`=== *'hide' *\? *'WH' *: *'Q'`), js,
		"close 决定投哪一条消息那一句")
}

// TestResizeEdgeNamesAreTheEightTheShellAccepts 钉住八条边框带的边名。
//
// 名单住在测试里而不是从代码里推：它的另一侧是 Wails 的分发表
// （v2.16.0 internal/frontend/desktop/windows/frontend.go:694-701，八个键映射到 HTTOP 那组
// hit-test 码），升级 Wails 时这份名单要跟着对一眼。判**集合相等**：少一条是「那条边不能缩」，
// 多一条是「按下去投一个没人认的边名」，两种都不报错。
func TestResizeEdgeNamesAreTheEightTheShellAccepts(t *testing.T) {
	want := []string{"n-resize", "ne-resize", "e-resize", "se-resize", "s-resize", "sw-resize", "w-resize", "nw-resize"}
	html := readPageText(t, chromeHTMLFile)
	var got []string
	for _, m := range regexp.MustCompile(`data-edge="([^"]+)"`).FindAllStringSubmatch(html, -1) {
		got = append(got, m[1])
	}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("边框带的边名是 %v，应为 %v（一侧对不上时那条边按下去什么都不发生）", got, want)
	}
	// 边名只许写在标记上这一处：页面必须把 data-edge 原样投出去，而不是自己再摆一份八个分支。
	requireMatch(t, regexp.MustCompile(`'resize:' *\+ *\w+\.getAttribute\('data-edge'\)`),
		readPageText(t, chromeJSFile), "页面把 data-edge 原样投出去那一句")
}

// TestChromeSelectorsSurviveOnBothSides 钉住 JS 摸到的每个 id 都在标记里、标记里的每个 sb id 都被摸。
//
// 两个方向各有代价：JS 摸一个不存在的 id 是「代码跑了、界面上什么都没有」（在 classic script 里
// 还会顺手把后面所有分片的初始化炸掉）；标记里挂一个没人摸的 id 是「那块 DOM 永远 hidden」，
// 于是这一族在桌面上根本不出现，而下一次清理会把它当残留删掉。
func TestChromeSelectorsSurviveOnBothSides(t *testing.T) {
	js := readPageText(t, chromeJSFile)
	html := readPageText(t, chromeHTMLFile)
	seen := map[string]bool{}
	for _, m := range regexp.MustCompile(`\$\('#(sb[A-Za-z]*)'\)`).FindAllStringSubmatch(js, -1) {
		seen[m[1]] = true
		if !strings.Contains(html, `id="`+m[1]+`"`) {
			t.Errorf("页面摸了 #%s，标记里没有这个元素", m[1])
		}
	}
	if len(seen) == 0 {
		t.Fatal("页面里一处 $('#sb…') 都没有：这条围栏在空集上恒真")
	}
	for _, m := range regexp.MustCompile(`id="(sb[A-Za-z]*)"`).FindAllStringSubmatch(html, -1) {
		if !seen[m[1]] {
			t.Errorf("标记里有 #%s，页面却从不摸它：那块把手永远藏在 hidden 后面", m[1])
		}
	}
}

// TestFramelessClassIsBothEmittedAndConsumed 那个开关 class 两侧都要在。
//
// 只钉在场不够，要钉**成对**：JS 不加这个 class 时 CSS 那三条让位规则（外沿留白、禁选文字）
// 整族空转，界面贴着窗口边、右边滚动条最外 5px 落进 ew-resize —— 用户按下去缩的是窗口；
// CSS 没有这个 class 时反过来，把手画出来了而界面一寸都没让，被那八条带子挡住。
func TestFramelessClassIsBothEmittedAndConsumed(t *testing.T) {
	requireMatch(t, regexp.MustCompile(`classList\.add\('sb-frameless'\)`),
		readPageText(t, chromeJSFile), "页面挂上开关 class 那一句")
	css := readPageText(t, chromeCSSFile)
	if !strings.Contains(css, "html.sb-frameless") {
		t.Error("CSS 里没有 html.sb-frameless 这一族规则：无边框形状的让位与禁选整族空转")
	}
}

// TestTopbarDragGuardSkipsTheWorkTabBar 钉住「顶栏兼作拖动区」与「标签栏住在顶栏里」之间那条接缝。
//
// 病是 2026-10-30 标签栏搬进顶栏之后才有的，且只在桌面壳的无边框形状里出现：顶栏 mousedown
// 投 drag → Wails 侧 ReleaseCapture + WM_NCLBUTTONDOWN(HTCAPTION) 进了操作系统的移动循环，
// 那一下的 mouseup 再也到不了页面 ⇒ 标签的 click 永远等不到。表现是「每枚标签点了没反应」，
// 而同一排的 ✕ 是 <button>（被白名单放行）所以关得掉 —— 半边活半边死，最难归因的一种。
//
// 为什么要三段一起钉：守卫写着 [role="tab"] 而标签没带那个角色时，这条白名单一条也拦不到，
// 而源码看起来是「对齐的」。所以「守卫按角色认人」与「角色真的挂在两处标签上」必须成对。
func TestTopbarDragGuardSkipsTheWorkTabBar(t *testing.T) {
	js := readPageText(t, chromeJSFile)
	for _, ev := range []string{"mousedown", "dblclick"} {
		body := topbarListenerBody(t, js, ev)
		if !strings.Contains(body, `[role="tab"]`) {
			t.Errorf("顶栏 %s 的拖动白名单没排掉 role=tab：工作区标签是 <div role=\"tab\">，"+
				"点它等于拖窗口，click 永远等不到（body=%q）", ev, body)
		}
		if !strings.Contains(body, "closest('button") {
			t.Errorf("顶栏 %s 的白名单不再放行 <button>：三枚窗口钮按下去会先把窗口拖走（body=%q）", ev, body)
		}
	}
	// 角色的两个来源：静态首页那一枚（脚本起来前就在）与 12f 生成的那些。
	if !strings.Contains(readPageText(t, chromeHTMLFile), `data-wt="home" role="tab"`) {
		t.Error("标记里的首页标签没有 role=\"tab\"：12d 的白名单按它认人，认不到就把它当成拖动区")
	}
	if !strings.Contains(readPageText(t, chromeTabsFile), `setAttribute('role', 'tab')`) {
		t.Error("12f 生成的标签没有 role=\"tab\"：12d 的白名单按它认人，认不到就把「点标签」变成「拖窗口」")
	}
}

// topbarListenerBody 取 12d 里某一条顶栏监听的函数体（从 addEventListener 起、到那一段的 }); 止）。
func topbarListenerBody(t *testing.T, js, event string) string {
	t.Helper()
	head := "topbar.addEventListener('" + event + "'"
	at := strings.Index(js, head)
	if at < 0 {
		t.Fatalf("%s 里认不出 %s 那条监听：顶栏兼作拖动区这件事没有落点了", chromeJSFile, head)
	}
	rest := js[at:]
	end := strings.Index(rest, "});")
	if end < 0 {
		t.Fatalf("%s 那条监听的收尾对不上（顶栏拖动口径换了写法，判据要一起改）", head)
	}
	return rest[:end]
}

// TestChromeStartsHiddenAndStaysHiddenWithoutTheMarker 浏览器与 PWA 那两张脸拿不到把手。
//
// 两条各挡一半：标记里不带 hidden → 普通浏览器标签顶上多三枚按了没反应的钮；
// CSS 里少了那条 [hidden]{display:none} → 因为 .sb-btns 自己写着 display:flex，
// 它把 [hidden] 的默认值盖掉了，hidden 就成了一个不生效的属性，光有标记那半也是白搭。
func TestChromeStartsHiddenAndStaysHiddenWithoutTheMarker(t *testing.T) {
	html := readPageText(t, chromeHTMLFile)
	css := readPageText(t, chromeCSSFile)
	for _, id := range []string{"sbBtns", "sbEdges"} {
		tag := regexp.MustCompile(`<[^>]*id="` + id + `"[^>]*>`)
		m := requireMatch(t, tag, html, "#"+id+" 那个标签")
		if !strings.Contains(m[0], "hidden") {
			t.Errorf("#%s 不带 hidden：浏览器与 PWA 那张脸上也会长出桌面壳的把手", id)
		}
	}
	for _, cls := range []string{"sb-btns", "sb-edges"} {
		if !regexp.MustCompile(`\.` + cls + `\[hidden\] *\{[^}]*display: *none`).MatchString(css) {
			t.Errorf("CSS 里缺 .%s[hidden]{{display:none}}：同族的 display 会盖掉 hidden，那块把手在浏览器里照样出现", cls)
		}
	}
}

// TestWailsOptionsCarryBothFramelessHalves 递进 wails.Run 的那两半。
//
// 只钉「字段名在场」会被两种错法骗过去：把值写死（Frameless: true 而 spec.Frameless 没人读，
// 于是 Spec 那一格是死的、测试全绿）和只接一半。两半各有一种静默：
//   - 只接 Frameless 不接允许的源 → 无边框窗口建出来了，而页面投进来的每一条消息都被
//     闸门整条丢掉，拖动、三枚钮、八条边一起失灵；
//   - 只接允许的源不接 Frameless → 原生标题栏还在，而页面已经按无边框那套画了把手，
//     于是两条标题条叠在一起，且标记里那句 close= 让关闭钮去投 hide/Q 而不是走原生那一下。
func TestWailsOptionsCarryBothFramelessHalves(t *testing.T) {
	impl := readGoCode(t, chromeImplFile)
	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`Frameless: *spec\.Frameless`),
		regexp.MustCompile(`BindingsAllowedOrigins: *spec\.bindingsOrigin\(\)`),
		// 标记必须真的拼在跳转地址上：这一句是整条链最深的那一环，断了以后上面每一环都自证生效。
		regexp.MustCompile(`spec\.URL *\+ *spec\.shellMarker\(\)`),
	} {
		if !re.MatchString(impl) {
			t.Errorf("壳的实现里少了 %s：无边框那一族会在窗口上少半条接线，且不报错", re)
		}
	}
}

// reWindowsOptions 取 `Windows: &windows.Options{…}` 那一段的花括号内容。
var reWindowsOptions = regexp.MustCompile(`Windows: *&windows\.Options\{([^{}]*)\}`)

// TestWailsOptionsCloseTheBrowserZoomEntry 钉住「缩放入口是关的」这一格，并且只认字面量里的值。
//
// 这一族的不对称：Wails 无条件关掉两条**出口**（Ctrl+0 那组键、右键菜单），而「入口」
// （Ctrl+滚轮 / 双指捏合把整张页面按比例放大）藏在 `if frontendOptions.Windows != nil` 里面，
// 于是这个字段一栏空着 = 入口开着。后果不是「字大了」而是「出不来」：这一族的尺寸判据
// 全是 CSS 像素（八条 4px 边框带、1px 发丝框、三枚钮的命中区），一次误触就整族跟着倍数长，
// 而壳里没有任何一处能把它按回 100%。
//
// 判据为什么长成这样（三条各有对应的错法）：
//   - 只钉两个字段名在场 → 写成 `IsZoomControlEnabled: true` 也绿，而那正是缺陷本身；
//     所以钉的是**键值成对**，且两个值一个都不许省（省略 = 零值 = 入口开着，静默）。
//   - 只在整个文件里搜 → 有人把这段挪去别的结构体（比如自己包一层 helper）也算过，
//     所以先把范围切到 `wails.Run(&options.App{` 之后，字面量必须真的递进那一次调用。
//   - 整段被删 → 文件里一个 `Windows:` 都没有，那时该红的是「找不到入口」，
//     而不是「两个字段都没匹配上」顺带绿过去 ⇒ 空集这一格必须自己 Fatalf。
func TestWailsOptionsCloseTheBrowserZoomEntry(t *testing.T) {
	impl := readGoCode(t, chromeImplFile)
	at := strings.Index(impl, "wails.Run(&options.App{")
	if at < 0 {
		t.Fatalf("%s 里认不出 wails.Run(&options.App{{ 那一次调用：这一族的判据没有落点了", chromeImplFile)
	}
	sel := reWindowsOptions.FindStringSubmatch(impl[at:])
	if sel == nil {
		t.Fatal("递进 wails.Run 的选项里没有 Windows: 那一段 —— 缩放入口就此回到 WebView2 的默认值「开着」，" +
			"而两条出口是 Wails 无条件关掉的（出不来的那一种静默）")
	}
	body := sel[1]
	for _, want := range []string{`IsZoomControlEnabled: *false`, `DisablePinchZoom: *true`} {
		re := regexp.MustCompile(want)
		if !re.MatchString(body) {
			t.Errorf("Windows.Options 里缺 %s：这一族的缩放入口没有关上（body=%q）", re, body)
		}
	}
}
