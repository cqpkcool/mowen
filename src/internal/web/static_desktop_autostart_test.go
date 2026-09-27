package web

// 桌面形态「开机自启」开关的三层契约围栏：菜单项（index.html）↔ 分片（app.js/12c）↔ 端点
// （handler/desktop_autostart_handler.go）。
//
// 为什么值得单独一格：这三层之间没有任何编译期联系。前端拼错一个字段名、后端改了一个回包键、
// 菜单项的 id 被改名 —— 全都不会报错，表现只有两种：那一行字永远不出现，或者按下去什么也不发生。
// 而这一族改的是操作系统的开机行为，「按了没反应」的用户下一次开机才发现图标是死的。
//
// 每条断言都刻意写成相邻成对 / 双向回查，避免「字符串在场≠生效」那类假围栏。

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const autostartShard = "static/split/app.js/12c-desktop-autostart.js"
const autostartHandler = "handler/desktop_autostart_handler.go"

// autostartEndpointPaths 端点路径的三份出处：JS 调它、Go 注册它、RouteTable 声明它。
func TestAutostartEndpointPathAgreesAcrossThreePlaces(t *testing.T) {
	js := readRepoFile(t, autostartShard)
	src := readRepoFile(t, autostartHandler)
	table := readRepoFile(t, "routes.go")
	const p = "/api/desktop/autostart"
	// 分片的两条调用按「调用形状」分别查：整串 Contains 会被另一处盖住 ——
	// 只把 GET 那半改错时，POST 里同一串路径仍让围栏绿着，而菜单一展开就是 404。
	for _, call := range []string{"api('GET', '" + p + "'", "api('POST', '" + p + "'"} {
		if !strings.Contains(js, call) {
			t.Errorf("分片里没有 %s：前端与端点已经分叉，那一格静默 404", call)
		}
	}
	for _, c := range []struct{ what, blob string }{
		{"RouteTable 声明", table},
	} {
		if !strings.Contains(c.blob, p) {
			t.Errorf("%s 里没有 %s —— 三层已经分叉，点下去是 404", c.what, p)
		}
	}
	// 后端两条路由都必须在（少一条 POST = 只能看不能改）
	for _, need := range []string{`r.Get("` + p + `"`, `r.Post("` + p + `"`} {
		if !strings.Contains(src, need) {
			t.Errorf("handler 缺 %s", need)
		}
	}
}

// TestAutostartFieldsTheShardReadsAreAllProduced 前端读 info.x 时，后端必须真 Put 过 x。
// 拼错的一侧不会报错，只会 undefined → 界面上那一格静默缺席。
func TestAutostartFieldsTheShardReadsAreAllProduced(t *testing.T) {
	js := readRepoFile(t, autostartShard)
	go_ := readRepoFile(t, autostartHandler)
	// info./d. 都是 api() 的那一份回包（d 是 then 里的形参）
	re := regexp.MustCompile(`\b(?:info|d|autostartInfo)\.([a-zA-Z][a-zA-Z0-9]*)\b`)
	found := map[string]bool{}
	for _, m := range re.FindAllStringSubmatch(js, -1) {
		found[m[1]] = true
	}
	if len(found) < 6 {
		t.Fatalf("只从分片里认出 %d 个字段，判据本身可能已经烂掉：%v", len(found), autostartKeysOf(found))
	}
	for k := range found {
		if !strings.Contains(go_, `o.Put("`+k+`"`) {
			t.Errorf("分片读了 info.%s，但 handler 从没 Put 过这个键（回包缺它，界面那一格静默缺席）", k)
		}
	}
}

// TestAutostartHtmlIdsTheShardQueriesExist 分片按 id 取元素；id 改名的表现是
// $('#…') 拿到 null，于是整个功能静默不接线（连一行错都不会有）。
func TestAutostartHtmlIdsTheShardQueriesExist(t *testing.T) {
	js := readRepoFile(t, autostartShard)
	html := readStatic(t, "index.html")
	re := regexp.MustCompile(`\$\('#([A-Za-z0-9_-]+)'\)`)
	seen := 0
	for _, m := range re.FindAllStringSubmatch(js, -1) {
		seen++
		if !strings.Contains(html, `id="`+m[1]+`"`) {
			t.Errorf("分片取的是 #%s，index.html 里没有这个 id", m[1])
		}
	}
	if seen == 0 {
		t.Fatal("分片里一个 $('#id') 都没认出：围栏判据已失效")
	}
}

// TestAutostartMenuEntryIsConditional 这一行必须默认不显示：
// 不支持的平台（三平台之外）读回来 supported=false 就整项收起，而不是画一枚按了报错的开关。
func TestAutostartMenuEntryIsConditional(t *testing.T) {
	html := readStatic(t, "index.html")
	_, after := cutAt(t, html, `id="tsMenuAutostart"`, "开机自启菜单项")
	if !strings.HasPrefix(after, ` style="display:none;"`) {
		t.Fatalf("菜单项必须默认 display:none（实得 %q）：读不到状态时它是常驻元素", first60(after))
	}
	js := readRepoFile(t, autostartShard)
	// 隐藏与「不是支持的平台」必须挨在一起成对，单查两个字符串会被别处撑着
	if !strings.Contains(js, "info.supported !== true") || !strings.Contains(js, "item.style.display = 'none'") {
		t.Fatal("分片里没有「supported 不为真 → 整项不画」这一环")
	}
	// 问失败也要收起：把 info 清空再由 paint 决定可见性
	if !strings.Contains(js, "autostartInfo = null;\n      log('warn', 'autostart'") {
		t.Fatal("读状态失败时没把上一次的回包清掉（会用旧数据画出一个已经不再成立的开关）")
	}
}

// TestAutostartClickRuleMatchesTheLabelPromise 四种状态里只有一种是「关」：
// 已登记**且**指向本机现值。漂移/失活那两种，界面上的文字承诺的是「点一下改回本机」，
// 所以那一下必须走 enable —— 写成只看 registered 就会把「修好」变成「摘掉」。
func TestAutostartClickRuleMatchesTheLabelPromise(t *testing.T) {
	js := readRepoFile(t, autostartShard)
	if !strings.Contains(js, "var wantOff = info.registered === true && info.matches === true;") {
		t.Fatal("wantOff 的判据不是「registered && matches」：文字说「改回本机」，点下去却在摘登记")
	}
	if !strings.Contains(js, "{ action: wantOff ? 'disable' : 'enable' }") {
		t.Fatal("点击没有按 wantOff 二选一（两个动作写死一个，另一态就永远走不到）")
	}
	// 文字里的「点一下改回」要与 enable 分支同时存在：删掉任一半，这一行就变成谎话
	// （失活那句带「本机」，漂移那句只带「改回」—— 两句各钉一种状态）
	for _, need := range []string{"点一下改回本机", "（点一下改回）"} {
		if !strings.Contains(js, need) {
			t.Fatalf("漂移/失活两种状态的文字缺 %q", need)
		}
	}
}

// TestAutostartWriteIsExplicitOnly 页面加载时不许自己读/写：读挂在菜单展开上，写只在点击里。
// 这条如果退化成「启动就 enable」，等于每个访问者都被静默改了开机行为。
func TestAutostartWriteIsExplicitOnly(t *testing.T) {
	js := readRepoFile(t, autostartShard)
	if strings.Contains(js, "addEventListener('DOMContentLoaded'") || strings.Contains(js, "window.addEventListener('load'") {
		t.Fatal("分片里出现了加载期监听：开机自启的读与写都必须由用户动作发起")
	}
	// GET 挂在菜单按钮、POST 挂在菜单项，两处各一次，不许反过来
	getAt := strings.Index(js, `api('GET'`)
	postAt := strings.Index(js, `api('POST'`)
	wire := strings.Index(js, `autostartMenuBtn.addEventListener('click'`)
	toggle := strings.Index(js, `autostartItem.addEventListener('click', autostartToggle)`)
	if getAt < 0 || postAt < 0 || wire < 0 || toggle < 0 {
		t.Fatalf("读/写/两处接线缺一环：GET=%d POST=%d 菜单接线=%d 项接线=%d", getAt, postAt, wire, toggle)
	}
	if postAt < getAt {
		t.Error("写请求的代码出现在读之前：这一族的顺序是「先问，再按」")
	}
	// 只有 autostartToggle 里才允许出现 POST：别处多一处就多一个隐式写入点
	if n := strings.Count(js, "api('POST'"); n != 1 {
		t.Errorf("分片里有 %d 处 POST，只该有 1 处（用户显式点击那一条）", n)
	}
}

// TestAutostartShardFileExists 分片按文件名顺序拼接；12c 排在 12b 之后、13 之前才轮得到它。
// 名字被人改成 13c 之类的，拼接顺序就变了（依赖 12-bind 的接线会读不到 $）。
func TestAutostartShardFileExists(t *testing.T) {
	b, err := os.Stat(filepath.Join("static", "split", "app.js", "12c-desktop-autostart.js"))
	if err != nil {
		t.Fatalf("分片不在了：%v", err)
	}
	if b.Size() == 0 {
		t.Fatal("分片是空文件")
	}
}

func autostartKeysOf(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
