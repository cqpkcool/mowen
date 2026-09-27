package web

// 托盘状态面板页（static/tray.html）的三层契约围栏：页面 ↔ 端点 ↔ 判据出处。
//
// 为什么单独一格：这一页与主界面**故意**没有编译期联系 —— 它零外部依赖、自己解析包络、
// 自己按 id 取元素。于是它所有的失效方式都是静默的：端点改名 ⇒ 面板整块显示「读不到」，
// 回包键改名 ⇒ 那一格永远是「—」，id 改名 ⇒ 那次点击什么都不做。而它是桌面形态里
// 唯一会替用户改操作系统开机行为的界面，「按了没反应」的下一次暴露时间是明天开机。
//
// 每条都写成相邻成对 / 双向回查（同一族的教训：字符串在场 ≠ 接线生效，空集真 = 假围栏）。

import (
	"regexp"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/tray"
)

const trayPanelFile = "tray.html"

// panelAPIPaths 认出页面里出现过的 /api/ 路径（常量赋值与 fetch 实参都算一处）。
func panelAPIPaths(t *testing.T, page string) []string {
	t.Helper()
	rx := regexp.MustCompile(`'(/api/[A-Za-z0-9/_-]+)'`)
	var out []string
	for _, m := range rx.FindAllStringSubmatch(page, -1) {
		out = append(out, m[1])
	}
	if len(out) == 0 {
		t.Fatal("页面里一个 /api/ 都没认出：判据本身已经烂掉（空集真）")
	}
	return out
}

// TestTrayPanelIsEmbeddedAtThePathTrayOpens 面板页必须在嵌入资源里，而且名字与
// tray 包起窗口时用的那个路径一字不差。
//
// 这一条是两个包之间唯一的联系：改了 tray.PanelPage 或删了 static 下这个文件，
// 都只会得到一个「点了面板那一行，弹出一个 404 页的窗口」——Go 侧一行错误日志都没有。
func TestTrayPanelIsEmbeddedAtThePathTrayOpens(t *testing.T) {
	if tray.PanelPath != "/"+tray.PanelPage {
		t.Fatalf("tray 包自己的两个常量分叉了：%q != /%q", tray.PanelPath, tray.PanelPage)
	}
	page := readStatic(t, trayPanelFile)
	if !strings.Contains(page, "<!doctype html>") {
		t.Fatal("面板页不是一份 HTML 文档")
	}
	// 页面标题是任务栏与窗口上唯一看得见的身份。
	if !strings.Contains(page, "<title>mowen 状态面板</title>") {
		t.Error("面板页的标题不是「mowen 状态面板」：窗口挂在任务栏上时用户只能看到 URL")
	}
}

// TestTrayPanelEndpointsAreAllRegistered 页面打的每个接口都必须真有人注册。
// 反向也查：不许出现第三条端点 —— 面板只该读「服务活着吗」和「登录项什么状态」两份事实，
// 多接一处就多一处与主界面分叉的可能（那边读的是同一条 /api/desktop/autostart）。
func TestTrayPanelEndpointsAreAllRegistered(t *testing.T) {
	page := readStatic(t, trayPanelFile)
	table := readRepoFile(t, "routes.go")
	seen := map[string]bool{}
	for _, p := range panelAPIPaths(t, page) {
		seen[p] = true
	}
	for p := range seen {
		if !strings.Contains(table, `"`+p+`"`) {
			t.Errorf("面板调用 %s，但 RouteTable 里没有它：那一格永远显示「读不到」", p)
		}
	}
	if len(seen) != 2 {
		t.Errorf("面板只该依赖两份事实（健康 + 登录项），实际认到 %d 个端点：%v", len(seen), seen)
	}
}

// TestTrayPanelFieldsAreAllProduced 页面读的每个字段，产出方必须真写过那个键。
// 拼错的一侧都不报错：JS 那边是 undefined，界面上就是那一格静默缺席。
//
// 两个出处分别查（info.* 来自 handler 的 payload，data.* 来自 factory.go 里的健康检查），
// 合在一起查会让「把 workers 改成从 autostart 回包里取」这种错位悄悄通过。
func TestTrayPanelFieldsAreAllProduced(t *testing.T) {
	page := readStatic(t, trayPanelFile)
	handler := readRepoFile(t, "handler/desktop_autostart_handler.go")
	factory := readRepoFile(t, "factory.go")

	info := map[string]bool{}
	for _, m := range regexp.MustCompile(`\binfo\.([A-Za-z][A-Za-z0-9]*)\b`).FindAllStringSubmatch(page, -1) {
		info[m[1]] = true
	}
	if len(info) < 8 {
		t.Fatalf("只从页面认出 %d 个 info.* 字段，判据可能已失效：%v", len(info), sortedKeys(info))
	}
	for k := range info {
		if !strings.Contains(handler, `o.Put("`+k+`"`) {
			t.Errorf("页面读了 info.%s，handler 的 payload 从没 Put 过这个键", k)
		}
	}

	data := map[string]bool{}
	for _, m := range regexp.MustCompile(`\bdata\.([A-Za-z][A-Za-z0-9]*)\b`).FindAllStringSubmatch(page, -1) {
		data[m[1]] = true
	}
	if len(data) < 2 {
		t.Fatalf("只从页面认出 %d 个 data.*（健康检查）字段，判据可能已失效：%v", len(data), sortedKeys(data))
	}
	for k := range data {
		if !strings.Contains(factory, `Put("`+k+`",`) {
			t.Errorf("页面读了 data.%s，/api/health 的回包里没有这个键", k)
		}
	}
}

// TestTrayPanelElementIdsAllExist 页面按 el('id') 取元素，id 改名的表现是拿到 null，
// 于是那一格永远空白、或者那一次点击根本没人接。
func TestTrayPanelElementIdsAllExist(t *testing.T) {
	page := readStatic(t, trayPanelFile)
	rx := regexp.MustCompile(`\bel\('([A-Za-z0-9_]+)'\)`)
	seen := 0
	for _, m := range rx.FindAllStringSubmatch(page, -1) {
		seen++
		if !strings.Contains(page, `id="`+m[1]+`"`) {
			t.Errorf("脚本取的是 #%s，页面里没有这个 id", m[1])
		}
	}
	if seen < 8 {
		t.Fatalf("只认出 %d 处 el('id')，判据已失效（空集真）", seen)
	}
}

// TestTrayPanelWritesOnlyOnTheExplicitClick 写入只由那一次点击发起。
// 这条退化的后果最严重：页面一加载就 enable，等于每个打开过面板的人都被静默改了开机行为。
func TestTrayPanelWritesOnlyOnTheExplicitClick(t *testing.T) {
	page := readStatic(t, trayPanelFile)
	if n := strings.Count(page, `'POST'`); n != 1 {
		t.Errorf("页面里有 %d 处 POST，只该有 1 处（点击那一条）", n)
	}
	_, after := cutAt(t, page, "function onClickToggle() {", "点击处理函数")
	end := strings.Index(after, "\n  }\n")
	if end < 0 {
		t.Fatal("认不出 onClickToggle 的结尾，无法判它内部")
	}
	fn := after[:end]
	if !strings.Contains(fn, `'POST'`) {
		t.Fatal("POST 不在 onClickToggle 里（上面那计数就只剩一处）")
	}
	for _, need := range []string{"request('POST', AUTOSTART, { action: verb })", "if (busy || !info || info.supported !== true || !allowedBy(info)) {"} {
		if !strings.Contains(fn, need) {
			t.Errorf("点击那条路少了 %s：现值没到手或不允许时也必须不动作", need)
		}
	}
	// 轮询里只许读：定时器一旦带上写，服务重启一次就把用户登录项改一遍。
	_, tail := cutAt(t, page, "window.setInterval(function () {", "轮询")
	seg := tail
	if i := strings.Index(seg, "}, POLL_MS);"); i >= 0 {
		seg = seg[:i]
	}
	if strings.Contains(seg, "request('POST'") || strings.Contains(seg, "onClickToggle") {
		t.Error("定时器里出现了写入：常驻轮询绝不能改操作系统状态")
	}
	if !strings.Contains(seg, "document.visibilityState === 'visible'") {
		t.Error("轮询没判可见性：窗口被藏起来之后还在每几秒打接口")
	}
}

// TestTrayPanelTakesTheVerdictFromTheServer 面板上那句话必须照抄服务端，
// 「能不能点」只能用服务端的旗子 —— 本页不许自己再折一遍判定。
//
// 这一条与「判定收成一份」那条同批：判据在 autostart.Judge，界面（app.js/12c）、
// 托盘（tray_cli.go 的 State）、面板（这一页）都只是它的投影。任何一处开始自说自话，
// 表现是三块屏幕上同一件事三种说法。
func TestTrayPanelTakesTheVerdictFromTheServer(t *testing.T) {
	page := readStatic(t, trayPanelFile)
	for _, need := range []string{
		// 三句给人看的话全部原样落到三个节点上
		`put('asSummary', info.summary ||`, `put('asReason', info.reason || '')`, `put('asHint', info.hint || '')`,
		// 能不能点：只用那两面旗子，且按要写的哪一边各取一面（成对相邻，单查会被别处撑着）
		`return actionOf(info) === 'enable' ? info.canEnable === true : info.canDisable === true;`,
		`btn.disabled = !allowed || busy;`,
	} {
		if !strings.Contains(page, need) {
			t.Errorf("页面不再照抄服务端那份判定：%s", need)
		}
	}
	// 动词与文字必须同源于现值：漂移那一格说的是「改回本机」，那一下就得写 enable。
	if !strings.Contains(page, "if (info.registered === true && info.matches === true) return 'disable';") {
		t.Error("关闭的判据不是「registered && matches」：文字说「改回本机」，点下去却在摘登记")
	}
	if !strings.Contains(page, "return '改为指向本机这套';") {
		t.Error("漂移那一格没有对应的动词（按钮会写着「开启」，而系统里其实已经有一条）")
	}
	// 现值必须**整份**换掉，且读失败时置空：留着上一份的话，按钮上的动词还在替用户
	// 看不见的那一边说话，而挤进来的那一次点击会照它写下去。
	if !strings.Contains(page, "current = r[1].err ? null : (r[1].data || null);") {
		t.Error("读取失败时不再丢掉上一份现值：陈旧的那份会喂给按钮一个已不成立的动词")
	}
}

// TestTrayPanelIsSelfContained 面板页零外部依赖：不引主界面那套 bundle、不引样式表。
//
// 为什么不嫌麻烦钉住：一旦它开始共享主界面的样式表，主界面改版就会改变这个 392x560 窗口的
// 滚动条与换行 —— 那是托盘这一族最不想要的不确定性；而共享 app.js 会把「面板只要两个读数」
// 变成「面板加载上兆字节」，第一次弹出的等待时间也会跟着回来。
func TestTrayPanelIsSelfContained(t *testing.T) {
	page := readStatic(t, trayPanelFile)
	for _, bad := range []string{"<script src=", "<link rel=\"stylesheet\"", "import(", "require(", "/app.js", "/style.css", "split/"} {
		if strings.Contains(page, bad) {
			t.Errorf("面板页引用了外部资源（%s）：它必须是独立的一页", bad)
		}
	}
	if n := strings.Count(page, "<script>"); n != 1 {
		t.Errorf("页面里有 %d 个 <script>，只该有内联的那一个", n)
	}
	// 「零外部依赖」的正面一半：连浏览器**自己**会去要的那样东西（favicon）也得当场了断。
	// 不写这一行不会有任何编译期或测试期信号，只有打开面板时控制台里多出的那条 404 ——
	// 而静态面里本来就没有 favicon.ico，所以那条 404 是这一页多出来的，不是环境给的。
	if !strings.Contains(page, `<link rel="icon" href="data:,">`) {
		t.Error(`面板页没有把 favicon 就地了断（<link rel="icon" href="data:,">）：每次打开都发一条 404`)
	}
	// 包络解析与主界面同约定（ok / data / message）：同一个后端两套规则早晚分叉成
	// 「面板能读、主界面读不到」。
	for _, need := range []string{"j.ok !== true", "return j.data;"} {
		if !strings.Contains(page, need) {
			t.Errorf("页面没有按 ok/data 包络解析响应：%s", need)
		}
	}
}
