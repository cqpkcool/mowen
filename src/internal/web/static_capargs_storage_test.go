package web

// 「测试工具」弹窗的参数存档：保存那颗钮、键的拼法、点开即回显、以及三条静默路径显形。
//
// 命题（用户口径逐字）：每个函数的「测试」按钮后面加一枚「保存」，把录入的参数存进前端 storage，
// 下次点开同一枚函数如果有数据就加载它，键 = 页面名 + 函数名。
//
// 这条为什么会烂掉（都是本轮真实会撞上的）：
//   - 键只写函数名 → 技能/MCP 与内部工具同名时互相盖档，用户觉得「存了又没了」；
//   - 页签归属两处各数一遍（列表过滤一处、存档键一处）→ 存进 skills/foo、点开按 tools 找；
//   - 读档失败当「没存过」静默回落 demo → 坏档永远看不见；
//   - 保存失败只 console 一句 → 页面上「保存」这颗钮和没按一样。
// 所以这里既钉正向（按钮/键/读档/写档/状态字），也钉反向（不许出现第二套页签判据、
// 不许有后端出口、重置不许清档）。
//
// 变异验证：见仓库外台账 scratch/capargsmut/run_all.py（把每条逐个改回坏形状，每格必须红）。

import (
	"strings"
	"testing"
)

const (
	capArgsShard     = "static/split/app.js/13-capability-selftest.js"
	capArgsStoreShrd = "static/split/app.js/13c-cap-args-storage.js"
	// 2026-11-02：自检面板的 HTML 从 03 拆成独立分片 01e（与「主页面标签页」同批），
	// 三颗按钮现在住在 01e 里；继续读 03 会全部 Index=-1（整本测试静默空跑）。
	capArgsHTMLShard = "static/split/index.html/01e-capability-selftest-modal"
	capArgsCSSShard  = "static/split/style.css/23-capability-selftest.css"
)

// readSplitShard 按仓库现状读一枚分片（分片是逐字节拼进 app.js 的，读到的就是浏览器拿到的）。
// 走 readRepoFile（同包既有出处）：它把 CRLF 归一成 LF，下面所有锚点只按 \n 写。
func readSplitShard(t *testing.T, rel string) string {
	t.Helper()
	return readRepoFile(t, rel)
}

// TestCapArgsSaveButtonExistsAfterRun 「保存参数」必须排在「测试」之后、「重置参数」之前，
// 并且和卡片头上那枚状态字同批存在——按钮没有可见反馈就等于没接。
func TestCapArgsSaveButtonExistsAfterRun(t *testing.T) {
	html := readSplitShard(t, capArgsHTMLShard)
	run := strings.Index(html, `id="ctRunOne"`)
	save := strings.Index(html, `id="ctSaveArgs"`)
	reset := strings.Index(html, `id="ctResetArgs"`)
	note := strings.Index(html, `id="ctArgsNote"`)
	if run < 0 || save < 0 || reset < 0 {
		t.Fatalf("三颗按钮缺枚：测试=%d 保存=%d 重置=%d", run, save, reset)
	}
	if !(run < save && save < reset) {
		t.Errorf("保存按钮排在 测试(%d)/重置(%d) 之外（实=%d）：用户点完测试要顺手保存，位置口径是「测试按钮后」", run, reset, save)
	}
	if note < 0 {
		t.Error("参数卡片头没有 #ctArgsNote：载入/保存/失败三态没有落点，存档状态全静默")
	}
	js := jsStripLineComments(readSplitShard(t, capArgsShard))
	if !strings.Contains(js, "if (e.target.id === 'ctSaveArgs') saveCapArgs();") {
		t.Error("#ctSaveArgs 没接进弹窗的点击委托：按钮在，点了什么都不写")
	}
}

// TestCapArgsKeyIsPagePlusName 钉键的形状：前缀 + 页签名 + '.' + 函数名，且页签名出自 capArgsPageOf。
func TestCapArgsKeyIsPagePlusName(t *testing.T) {
	js := jsStripLineComments(readSplitShard(t, capArgsStoreShrd))
	if !strings.Contains(js, "var LS_CAP_ARGS_PREFIX = 'mowen.captest.args.';") {
		t.Error("存档前缀不是一处常量：键名散着拼的话，清档与排错都无从下手")
	}
	want := "return LS_CAP_ARGS_PREFIX + capArgsPageOf(t) + '.' + ((t && t.name) || '');"
	if !strings.Contains(js, want) {
		t.Errorf("键不再由「页签名+函数名」拼出（应含 %s）：技能/MCP 与内部工具同名时会互相盖档", want)
	}
	for _, frag := range []string{"if (g === 'skill') return 'skills';", "if (g === 'mcp') return 'mcp';", "return 'tools';"} {
		if !strings.Contains(js, frag) {
			t.Errorf("capArgsPageOf 缺 %s：三个页签少一档，存档会落到不存在的页面名下", frag)
		}
	}
}

// TestCapArgsPageBucketsHaveOneSource 页签归属在「列表过滤」与「存档键」两处必须同一出处。
func TestCapArgsPageBucketsHaveOneSource(t *testing.T) {
	list := jsStripLineComments(readSplitShard(t, capArgsShard))
	store := jsStripLineComments(readSplitShard(t, capArgsStoreShrd))
	if !strings.Contains(list, "capTools.filter(function (t) { return capArgsPageOf(t) === tab; })") {
		t.Error("测试工具列表不再走 capArgsPageOf 过滤：列表与存档键两套页签判据，存的档和点的页面对不上")
	}
	// 反向：旧那三条按 t.group 的判据不许在 13 里再留一份。
	if strings.Contains(list, "if (tab === 'skills') return t.group === 'skill';") {
		t.Error("13 里还留着第二套页签判据（按 t.group 硬比）：分叉的根因又长回来了")
	}
	if !strings.Contains(store, "capArgsPageOf(t)") {
		t.Error("存档键不再由 capArgsPageOf 现推：页签名与列表分桶各写一份")
	}
}

// TestCapArgsLoadOnOpen 点开一枚函数时必须先读本机存档，有就用它，并把来源报到卡片头上。
// demo 那份（capDemoArgs）要留在覆盖之前赋好，否则「重置参数」会把本机存档当 demo 灌回去。
func TestCapArgsLoadOnOpen(t *testing.T) {
	js := jsStripLineComments(readSplitShard(t, capArgsShard))
	body := funcBody(js, "function selectCapabilityTool(name, group) {")
	for _, want := range []string{
		"capDemoArgs = JSON.parse(JSON.stringify(args));",
		"var stored = readCapArgs(tool);",
		"if (stored.state === 'ok') args = stored.args;",
		"renderSchemaForm(tool.parameters, args);",
		"showCapArgsLoaded(tool, stored);",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("selectCapabilityTool 少了 %s：点开一项不读本机档（或读了不显形），保存等于没保存", want)
		}
	}
	if strings.Index(body, "capDemoArgs = JSON.parse(JSON.stringify(args));") >
		strings.Index(body, "if (stored.state === 'ok') args = stored.args;") {
		t.Error("capDemoArgs 在存档覆盖之后才赋：demo 被本机那份污染，「重置参数」再也回不到真 demo")
	}
	if strings.Index(body, "showCapArgsLoaded(tool, stored);") <
		strings.Index(body, "renderSchemaForm(tool.parameters, args);") {
		t.Error("状态字在画表单之前就把 stored 用掉了：卡片头上报的来源和屏上那份不是同一次读")
	}
}

// TestCapArgsSaveWritesStorageAndReports 保存这一路：写 localStorage、失败三条各有文案、且绝不碰后端。
func TestCapArgsSaveWritesStorageAndReports(t *testing.T) {
	js := jsStripLineComments(readSplitShard(t, capArgsStoreShrd))
	body := funcBody(js, "function saveCapArgs() {")
	if !strings.Contains(body, "localStorage.setItem(capArgsKeyOf(capCurrentTool), JSON.stringify(args));") {
		t.Error("saveCapArgs 不再按当前工具写 localStorage：按钮在而什么都不存")
	}
	for _, want := range []string{"参数 JSON 解析失败，未保存", "参数必须是 JSON 对象，未保存", "本机存储不可用（配额或隐私模式），未保存"} {
		if !strings.Contains(body, want) {
			t.Errorf("保存的失败路径少了「%s」：静默失败会让用户以为存过了", want)
		}
	}
	if !strings.Contains(js, "本机存档不是合法 JSON") || !strings.Contains(js, "本机存储读不出（隐私模式或配额）") {
		t.Error("读档的两条坏形状（不是合法 JSON / 读不出）没有文案：坏档被当成没存过，永远看不见")
	}
	// 后端零参与：这一族的出口只有 localStorage。
	for _, banned := range []string{"api('POST'", "api('PUT'", "fetch("} {
		if strings.Contains(js, banned) {
			t.Errorf("参数存档里出现了后端出口 %s：测试参数常带真实路径与密钥形状，不该离开本机", banned)
		}
	}
}

// TestCapArgsResetKeepsArchive 「重置参数」只回 demo，不许顺手清档；改了参数则要把「已保存」那句收回。
func TestCapArgsResetKeepsArchive(t *testing.T) {
	js := jsStripLineComments(readSplitShard(t, capArgsShard))
	if strings.Contains(js, "localStorage.removeItem") {
		t.Error("13 里出现 localStorage.removeItem：「重置参数」把本机存档清了，用户下次点开只剩 demo")
	}
	body := funcBody(js, "function resetCapArgs() {")
	if !strings.Contains(body, "setCapArgsNote('已按 demo 重填（本机存档没动，下次点开仍会载入）', '');") {
		t.Error("重置后没交代存档没动：用户会以为 demo 就是存下来的那份")
	}
	sync := funcBody(js, "function syncFormToJson() {")
	if !strings.Contains(sync, "clearCapArgsNote();") {
		t.Error("表单一改不收「已保存」状态字：刚改的值挂在「已保存到本机」那句话下面，是假成功")
	}
	init := funcBody(js, "function initCapabilityTestModal() {")
	if strings.Count(init, "clearCapArgsNote();") < 1 {
		t.Error("JSON 模式手改正文不收状态字：同上，那条路也得认脏")
	}
}

// TestCapArgsShardWithinSizeFence 新分片存在且不把任何一枚撞破体量围栏（13 是 900+ 那一枚）。
func TestCapArgsShardWithinSizeFence(t *testing.T) {
	for _, rel := range []string{capArgsShard, capArgsStoreShrd, capArgsHTMLShard} {
		src := readSplitShard(t, rel)
		if n := strings.Count(src, "\n"); n > 1000 {
			t.Errorf("%s 行数 %d 超 1,000 体量围栏：要再加东西先拆片", rel, n)
		}
	}
}

// TestCapArgsNoteThreeColors 状态字三态必须分得开：灰（没交代）／绿（存了、载入了）／红（没存成、坏档）。
// 只钉「三条规则都在且两两不同色」，不钉具体色号——色号换了是样式调整，三态同色才是把显形改回静默。
func TestCapArgsNoteThreeColors(t *testing.T) {
	css := readSplitShard(t, capArgsCSSShard)
	base := cssRuleColor(css, ".ct-args-note {")
	okc := cssRuleColor(css, ".ct-args-note.ok {")
	errc := cssRuleColor(css, ".ct-args-note.err {")
	if base == "" || okc == "" || errc == "" {
		t.Fatalf("状态字三态颜色缺枚：缺省=%q ok=%q err=%q", base, okc, errc)
	}
	if okc == base || errc == base || okc == errc {
		t.Errorf("三态同色（缺省=%s ok=%s err=%s）：存了／坏了／没交代在页面上一个样，状态字等于没写", base, okc, errc)
	}
}

// TestCapArgsNoteReportsSource 载入来源与两条坏档必须各有一句人话，且 ok/err 两枚类名真挂上去
// （不挂类名，CSS 那两条色规则就是死代码，页面上三态仍是一色）。
func TestCapArgsNoteReportsSource(t *testing.T) {
	js := jsStripLineComments(readSplitShard(t, capArgsStoreShrd))
	loaded := funcBody(js, "function showCapArgsLoaded(t, stored) {")
	if !strings.Contains(loaded, "'已载入本机保存的参数：' + capArgsKeyName(t)") {
		t.Error("载入本机档后没上报键名：用户分不清屏上这份是 demo 还是自己上次存的那份")
	}
	if !strings.Contains(loaded, "stored.reason + '，已按 demo 打开'") {
		t.Error("坏档只报了原因、没报「已按 demo 打开」：屏上那份从哪来的还得用户自己猜")
	}
	setter := funcBody(js, "function setCapArgsNote(text, cls) {")
	for _, want := range []string{"classList.toggle('ok', cls === 'ok')", "classList.toggle('err', cls === 'err')"} {
		if !strings.Contains(setter, want) {
			t.Errorf("状态字少了 %s：类名不挂，三态颜色规则就是死代码", want)
		}
	}
}

// cssRuleColor 取出某条规则里 color: 的取值（去空白，含 var(...) 整串）；规则或属性不在则回 ""。
func cssRuleColor(css, selector string) string {
	i := strings.Index(css, selector)
	if i < 0 {
		return ""
	}
	body := css[i+len(selector):]
	end := strings.Index(body, "}")
	if end >= 0 {
		body = body[:end]
	}
	j := strings.Index(body, "color:")
	if j < 0 {
		return ""
	}
	v := body[j+len("color:"):]
	if k := strings.IndexAny(v, ";\n"); k >= 0 {
		v = v[:k]
	}
	return strings.TrimSpace(v)
}

// funcBody 摘出一段函数正文（从签名起，到与之配对的行首单空格缩进的 } 为止）。
// 只用于「这段规矩还住在这个函数里」这种点名判据，不是 JS 解析器。
func funcBody(src, signature string) string {
	i := strings.Index(src, signature)
	if i < 0 {
		return ""
	}
	rest := src[i:]
	end := strings.Index(rest, "\n  }")
	if end < 0 {
		return rest
	}
	return rest[:end]
}
