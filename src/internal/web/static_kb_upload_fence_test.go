package web

// 知识库「面板上传入库 + 管理三 Tab」这一族的跨语言围栏（2026-10-10）。
//
// 这一族从头到尾没有编译期信号：路径、multipart 字段名、覆盖几何、三道顺序、三枚滑块初值全是字符串。
// 漂任何一处的表现都不是报错，而是「点了按钮什么都没进去」「面板只盖住半屏」或
// 「预览按抄来的 500 切、真入库按配置 600 切」——所以下面每条都两头取，并且成对钉反面
// （该没有的东西不许出现），因为只钉正面时「把那一行删掉」也能让整格变绿（正面还在别处）。
//
// 判据分组：
//   - 端点：JS 拼的前缀 ⇔ handler 的字面 ⇔ RouteTable 的整条路径（含 verbs 与 kinds 双向，同 kind 多动词去重）。
//   - multipart 字段名：Go 的 kbUploadField + 七枚 FormValue 字面 ⇔ JS 的 fd.append 七枚同名（含 title/text/maxChars/overlapChars）。
//   - 上传必须裸 fetch + 信封自己拆（api() 只发 JSON；裸 fetch 得 {ok,data,...}）。
//   - 覆盖几何出流：absolute + inset:0 + 宿主 relative + 压过小地图那一层。
//   - 入口只在知识域卡片那一行，且运行中不给；按钮与委托两头都在（孤儿按钮=点了没反应）。
//   - 后端三道顺序：Ready → 整批校验 → 第一枚落盘 → Ingest，且 planUploads 一个字都不写盘。
//   - 三 Tab 形状：JS 有 .kbmp-tabs 三枚 tab、CSS 有 .kbmp-pane 显形判据；三格 HTML 工厂都在 02b/02c 里。
//   - 三枚滑块初值唯一出处是回包里的 chunk/search 那两份；抄字面量就有第二个尺子。
//   - ownBase/mustDoc 两道归属闸三条读侧 + 删除共用，一条不查就是「读别人名下的篇目与磁盘路径」。
//   - 删除那句 rescanWillRestore 从后端 docJSON/onDisk 判据到前端那句原话，一条链只有一处判据。

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const (
	kbUploadShard   = "static/split/agentloop.js/02b-kb-upload-panel.js"
	kbManageShard   = "static/split/agentloop.js/02c-kb-manage-panel.js"
	kbColAdminShard = "static/split/agentloop.js/02d-kb-collection-admin.js"
	kbUploadCSSName = "17-kb-upload-panel.css"
	kbManageCSSName = "18-kb-manage-panel.css"
	kbCoreUploadGo  = "../kb/upload.go"
	kbHandlerGo     = "handler/knowledge_handler.go"
)

// jsCanvasFn 抽出画布闭包内（缩进四格）的那枚函数体。
// 不能复用现成的 jsFnRange：它按「顶层两格」的收尾切，而 02b 整片都住在 alRenderCanvasModal
// 里面，那样取会一路吞到闭包收尾——「这一段里没有 X」的反面判据就会扫到别处的文字而假绿。
func jsCanvasFn(t *testing.T, src, name string) string {
	t.Helper()
	body := regexp.MustCompile(`(?s)function\s+` + regexp.QuoteMeta(name) + `\(.*?\n    \}`).FindString(src)
	if body == "" {
		t.Fatalf("前端未定位到画布闭包内的函数 %s（改名或换缩进需同步本围栏）", name)
	}
	return body
}

// jsIndexOf 取某个 JS 端点前缀常量的字面值（app.js 与 handler 两侧各有一份声明，比的是值不是名字）。
func jsIndexOf(t *testing.T, src, decl, name string) string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(decl) + `\s+` + regexp.QuoteMeta(name) + `\s*=\s*'([^']+)'`).FindStringSubmatch(src)
	if m == nil {
		t.Fatalf("前端未找到 %s %s 的字符串字面量（改成双引号、模板串或挪去别处需同步本围栏）", decl, name)
	}
	return m[1]
}

func goIndexOf(t *testing.T, src, decl, name string) string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(decl) + `\s+` + regexp.QuoteMeta(name) + `\s*=\s*"([^"]+)"`).FindStringSubmatch(src)
	if m == nil {
		t.Fatalf("Go 侧未找到 %s %s 的字符串字面量（改名或换写法需同步本围栏）", decl, name)
	}
	return m[1]
}

// kbUploadRouteKinds 从 RouteTable 推出 knowledge 那组路由：末段 kind → 该 kind 上注册的所有动词
// （同一末段可能 GET+DELETE 两条都在，比如 /docs：GET 列文档、DELETE 逐篇删）。
// 顺带校验整条形状——多一段少一段都会让「JS 拼出来的那一条」与表里的那一条不是同一件事。
func kbUploadRouteKinds(t *testing.T) map[string]map[string]bool {
	t.Helper()
	src := readRepoFile(t, "routes.go")
	out := map[string]map[string]bool{}
	for _, m := range regexp.MustCompile(`\{"(GET|POST|PUT|DELETE)",\s*"([^"]*knowledge[^"]*)"`).FindAllStringSubmatch(src, -1) {
		segs := strings.Split(m[2], "/")
		if len(segs) != 7 || segs[1] != "api" || segs[2] != "ai" || segs[3] != "workers" || segs[4] != ":workerId" || segs[5] != "knowledge" {
			t.Fatalf("knowledge 那条路由不再是 /api/ai/workers/:workerId/knowledge/<kind> 的形状：%q —— 本围栏按段比对 JS 拼法，先改形状就得同步改这里", m[2])
		}
		if out[segs[6]] == nil {
			out[segs[6]] = map[string]bool{}
		}
		out[segs[6]][m[1]] = true
	}
	// 下限闸：认到 0 条时下面的双向比对会退化成「空集 == 空集」，那是最安静的假绿。
	if len(out) < 2 {
		t.Fatalf("只从 RouteTable 认出 %d 条 knowledge 路由，扫描已脱节：%v", len(out), out)
	}
	return out
}

// sortedUnique 把 JS 侧扫出的 kinds 去重再排序——同一种 kind（如 docs）在 JS 里被 GET 和 DELETE
// 各调一次，如果不去重，与 RouteTable 推出的 kinds 集合比就会因数目不等而假红。
// 反面（多写一支 JS 用了但表没登记的 kind）由下面的 eqSet 抓到——去重只消掉重复项、不消掉新项。
func sortedUnique(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// TestKbUploadEndpointAgreesAcrossJsHandlerAndRouteTable 一条路径的三个出处必须拼出同一件事。
//
// 漂了的形状是「前端确实发了、后端 404」，而面板只会说「上传入库失败」——谁也不会去对路径。
func TestKbUploadEndpointAgreesAcrossJsHandlerAndRouteTable(t *testing.T) {
	js := readStatic(t, "agentloop.js")
	app := readStatic(t, "app.js")
	hs := readRepoFile(t, kbHandlerGo)

	// ① 前缀：JS 的 API_WORKER ⇔ Go 的 WORKER_KB_PREFIX ⇔ RouteTable 整条路径的前三段。
	jsPrefix := jsIndexOf(t, app, "var", "API_WORKER")
	goPrefix := goIndexOf(t, hs, "var", "WORKER_KB_PREFIX")
	if jsPrefix != goPrefix {
		t.Fatalf("前缀分叉：前端 API_WORKER=%q，handler WORKER_KB_PREFIX=%q", jsPrefix, goPrefix)
	}
	kinds := kbUploadRouteKinds(t)
	for kind := range kinds {
		want := jsPrefix + "/:workerId/knowledge/" + kind
		if !strings.Contains(readRepoFile(t, "routes.go"), `"`+want+`"`) {
			t.Fatalf("RouteTable 里没有 %s：kinds 是从表里推的，这条对不上说明表被改坏了", want)
		}
	}
	// ② JS 只经唯一那一处拼接出口取地址（写两条整串路径时，改前缀只会对上一半）。
	urlFn := jsCanvasFn(t, js, "alKbUploadUrl")
	if !strings.Contains(urlFn, `API_WORKER + '/' + encodeURIComponent(alWid()) + '/knowledge/' + kind`) {
		t.Fatalf("alKbUploadUrl 不再是「前缀 + 员工 id + /knowledge/ + kind」那一种拼法：%s", urlFn)
	}
	// ③ 两侧 kinds 双向对齐：JS 少用一支 = 那条路径没人调；多写一支 = 按下去就是 404。
	// JS 里同一 kind 可能被 GET 与 DELETE 各调一次（docs），先按 sortedUnique 去重再比。
	var jsKindsRaw []string
	for _, m := range regexp.MustCompile(`alKbUploadUrl\('(\w+)'\)`).FindAllStringSubmatch(js, -1) {
		jsKindsRaw = append(jsKindsRaw, m[1])
	}
	jsKinds := sortedUnique(jsKindsRaw)
	var goKinds []string
	for k := range kinds {
		goKinds = append(goKinds, k)
	}
	eqSet(t, "JS 调用的 knowledge 端点末段 ↔ RouteTable 登记的末段", jsKinds, goKinds)

	// ④ 动词两头都要对上：uploads 是 POST（fetch 的 method），bases 是 GET（api('GET'…）；
	// docs 同时挂 GET 与 DELETE（读列表 + 逐篇删），两种调用都得在 JS 里出现，否则一侧就是假旋钮。
	if !kinds["uploads"]["POST"] {
		t.Fatalf("RouteTable 里 uploads 没有登记 POST，围栏按 POST 钉的（改了动词这一族要一起改）：%v", kinds["uploads"])
	}
	if !strings.Contains(js, "fetch(alKbUploadUrl('uploads'), { method: 'POST', body: fd })") {
		t.Error("JS 那一句 fetch 不再是 POST + FormData：路径或方法改了没同步本围栏，症状是 405 或 415")
	}
	// bases 那一次 GET 自 2026-10-10 起随路带上节点两格原话（?sourcePath=&name=，listBases 用它
	// 推「这颗节点运行时读哪条台账」），所以这里钉「GET + 仍走 alKbUploadUrl 这个唯一拼接出口」，
	// 不再钉整条无查询串的字面量——钉死了，节点绑定读数就递不上去。
	if !strings.Contains(js, "api('GET', alKbUploadUrl('bases')") {
		t.Error("JS 没有以 GET 调 bases：上传口径（认哪些扩展名、单篇上限）就读不到，面板只会显示「还没读到」")
	}
	// ⑤ handler 那侧的注册点：声明了没人注册，与注册了没声明，都只在点击时暴露。
	for _, want := range []string{
		`r.Get(p+"/:workerId/knowledge/bases", h.listBases)`,
		`r.Post(p+"/:workerId/knowledge/bases", h.ingestBase)`,
		`r.Post(p+"/:workerId/knowledge/uploads", h.uploadDocs)`,
		`r.Post(p+"/:workerId/knowledge/preview", h.previewChunks)`,
		`r.Post(p+"/:workerId/knowledge/search", h.searchTest)`,
		`r.Get(p+"/:workerId/knowledge/docs", h.listDocs)`,
		`r.Delete(p+"/:workerId/knowledge/docs", h.deleteDoc)`,
		`r.Get(p+"/:workerId/knowledge/media", h.serveMedia)`,
		`r.Get(p+"/:workerId/knowledge/chunks", h.listChunks)`,
		`r.Post(p+"/:workerId/knowledge/chunks", h.addChunk)`,
		`r.Put(p+"/:workerId/knowledge/chunks", h.editChunk)`,
		`r.Delete(p+"/:workerId/knowledge/chunks", h.deleteChunks)`,
		`r.Get(p+"/:workerId/knowledge/refined", h.refinedKnowledgePoints)`,
	} {
		if !strings.Contains(hs, want) {
			t.Errorf("handler 没有 %s：RouteTable 与前端都在，唯独这条没注册", want)
		}
	}
	// 反面：出口只有这十三条（含块级写侧三条复用 chunks 末段的 POST/PUT/DELETE，与媒体预览那条 GET media，
	// 以及整理结果预览那条 GET refined——它读 sidecar 不连向量库，是读侧第五条挂 GET 的末段）。
	// 多一条就是多一个没被拍掉的动作面（建库、清库属此列）。
	// 数的是 `r.Get(`/`r.Post(`/`r.Put(`/`r.Delete(` 而不是带引号的那一种：handler 拼的是 `p+"/…"`，前缀是变量。
	if n := strings.Count(hs, `r.Get(`) + strings.Count(hs, `r.Post(`) + strings.Count(hs, `r.Put(`) + strings.Count(hs, `r.Delete(`); n != 13 {
		t.Errorf("handler 注册了 %d 条路由，期望恰好 13 条（读账 + 灌目录 + 传文件 + 预览 + 检索 + 读篇 + 删篇 + 媒体预览 + 读块 + 增块 + 改块 + 删块 + 整理结果预览）：多一条就是多一个没拍掉的动作面", n)
	}
	// JS 侧调用 kinds 也要覆盖到这五支新端点——只 RouteTable 注册、JS 里没调用 = 死代码，面板摸不到。
	for _, kind := range []string{"preview", "search", "docs", "chunks"} {
		if n := strings.Count(js, "alKbUploadUrl('"+kind+"')"); n == 0 {
			t.Errorf("JS 里没有 alKbUploadUrl(%q) 调用：那条路由在 RouteTable 与 handler 都注册了，面板从不发，等于给面板加了一条看不见的死代码", kind)
		}
	}
	// 逐动词配对：每一支读/写都得到处有对应的字面量动词调用。少了哪一支，界面上那一枚就是假旋钮；
	// 把动词写错会得到 405（新增与编辑都复用 chunks 末段，只有动词分开它们——所以动词必须逐条钉死）。
	// 2026-10-11 左侧文档列表加分页：GET docs 的 URL 由 kbId/page/pageSize/q 动态拼成，
	// 但仍必须同时出现 alKbUploadUrl('docs') 与 api('GET' 才证得到这条调用；其余端点保持原字面量钉法。
	if !strings.Contains(js, `alKbUploadUrl('docs')`) || !strings.Contains(js, `api('GET'`) {
		t.Error("JS 里缺 GET /docs 调用：分页后这条端点仍必须真发出去")
	}
	for _, want := range []string{
		`api('DELETE', alKbUploadUrl('docs')`,
		`api('GET', alKbUploadUrl('chunks')`,
		`api('POST', alKbUploadUrl('chunks')`,
		`api('PUT', alKbUploadUrl('chunks')`,
		`api('DELETE', alKbUploadUrl('chunks')`,
		`api('POST', alKbUploadUrl('preview')`,
		`api('POST', alKbUploadUrl('search')`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("JS 里缺 %q：那一支端点在表里注册了却没有对应的动词调用", want)
		}
	}
}

// TestKbUploadFieldNamesMatchHandler multipart 的八字段两头同源（1 文件 + 7 表单键）。
//
// 字段名错了的那一头形状最难查：前端确实传了文件，后端收到零枚，而零枚那句报错
// 长得像「用户没选文件」——没人会去接线上看一眼。四枚新键（title/text/maxChars/overlapChars）
// 同一条：错了就静默丢，最贵的形态是「参数面板上有、发出去后端读不到」——用户以为滑块生效了，
// 而真入库按配置里那份切。
func TestKbUploadFieldNamesMatchHandler(t *testing.T) {
	js := readStatic(t, "agentloop.js")
	hs := readRepoFile(t, kbHandlerGo)

	field := goIndexOf(t, hs, "const", "kbUploadField")
	if !strings.Contains(js, "fd.append('"+field+"', files[i])") {
		t.Fatalf("JS 传文件的字段名不是后端取的那一枚（Go=%q）：后端会收到零枚文件，并报成「用户没选文件」", field)
	}
	// 七格表单键：Go 用 FormValue 取，JS 用同名 append。双向比，多一侧就是假旋钮或丢参数。
	var goForm []string
	for _, m := range regexp.MustCompile(`c\.R\.FormValue\("(\w+)"\)`).FindAllStringSubmatch(hs, -1) {
		goForm = append(goForm, m[1])
	}
	// JS 侧只扫 02b 那一片：全 corpus 扫会把**别的族**的 fd.append 也算进来。
	// 简历模板库那颗「上传 HTML 文档」就是这样撞上的（04a 里多一枚 prompt，整条围栏按「七枚」判死）——
	// 症状是「另一族加了一个 multipart 字段，知识库这族的接线漂没漂都看不出来」。
	// 收窄到本族那一片不会放过真漂移：七枚 append 搬出 02b 时这里认出 0 枚，照样红。
	var jsForm []string
	for _, m := range regexp.MustCompile(`fd\.append\('(\w+)'`).FindAllStringSubmatch(readRepoFile(t, kbUploadShard), -1) {
		if m[1] != field {
			jsForm = append(jsForm, m[1])
		}
	}
	// 两侧都去重——handler 里同名 FormValue 出现多次不算「多一个键」，只是同一次读；
	// 反过来，去重后如果两侧数不等才是真的接线漂了。
	goFormSet := sortedUnique(goForm)
	jsFormSet := sortedUnique(jsForm)
	if len(goFormSet) != 7 || len(jsFormSet) != 7 {
		t.Fatalf("表单键数量脱节：Go FormValue 认出 %v，JS append 认出 %v（期望各去重后 7 枚，不含文件字段 %s）", goFormSet, jsFormSet, field)
	}
	eqSet(t, "handler 取的表单键 ↔ 面板 append 的表单键", jsFormSet, goFormSet)
	// 逐行配对：每一枚键只该读它自己那一格。上面的集合比对看不出交换——
	// 把「库名」与「数据目录」两格的取值对调，两个键名都还在集合里、字段数也还是七个，
	// 而实际发出去的是「库名＝一份目录」：那次上传会另起一条台账，节点读的还是旧的那一条。
	// 四枚新键各管一段：title 拼文件名、text 决定 paste 走不走、max/overlap 决定切块尺子。
	for _, pair := range [][2]string{
		{"sourcePath", "path"}, {"name", "name"}, {"serverUrl", "url"},
		{"title", "title"}, {"text", "text"},
		{"maxChars", "max"}, {"overlapChars", "overlap"},
	} {
		if !strings.Contains(js, "fd.append('"+pair[0]+"', alKbUploadVal('"+pair[1]+"'))") {
			t.Errorf("面板里 %q 不是从 %q 那一格取的：键名与个数都还在集合里，配对却串了格（集合比对看不见交换）", pair[0], pair[1])
		}
	}
	// 反面：那七格不许用「猜来的别名」（source_path/sourceDir/server_url/pasteBody/chunk_size 之类）
	// ——handler 只认这七个字面。多一枚就是多一桩静默丢弃。
	for _, banned := range []string{"source_path", "sourceDir", "server_url", "pasteBody", "chunkSize", "chunkOverlap"} {
		if strings.Contains(js, "fd.append('"+banned+"'") {
			t.Errorf("面板 append 了 %q：handler 没有 FormValue(%q)，这一格发过去就是静默丢弃", banned, banned)
		}
	}
}

// TestKbUploadUsesRawFetchAndUnwrapsEnvelope 上传那一趟必须是裸 fetch，且信封自己拆。
//
// api() 只发 JSON：走它的话 Content-Type 就不是 multipart，后端 ParseMultipartForm 直接 400，
// 而那句 400 会写成「上传要用 multipart/form-data」——一条前端永远不该收到的提示。
// 另一头：裸 fetch 拿到的是整份 {ok,code,message,data}，不拆就把信封当结果画，
// 计数全是 undefined（本仓 e2e 裸 fetch 也踩过同一条）。
func TestKbUploadUsesRawFetchAndUnwrapsEnvelope(t *testing.T) {
	js := readStatic(t, "agentloop.js")
	submit := jsCanvasFn(t, js, "alKbUploadSubmit")
	if !strings.Contains(submit, "fetch(alKbUploadUrl('uploads')") {
		t.Fatal("提交那一步没走 fetch：multipart 只能裸 fetch")
	}
	if strings.Contains(submit, "api('POST'") {
		t.Fatal("提交又用回 api()：那只会发 JSON，后端按 multipart 解必失败")
	}
	for _, want := range []string{"j.ok !== true", "j.message", "return j.data || {}"} {
		if !strings.Contains(submit, want) {
			t.Errorf("回包拆解缺 %q：信封没拆干净，界面上就是一串 undefined", want)
		}
	}
	// 回包不是 JSON 时（网关页、堆栈页）不许把 SyntaxError 当「上传失败」递给人看。
	if !strings.Contains(submit, "回包不是 JSON") {
		t.Error("没有「回包不是 JSON」那一句：SyntaxError 原文会顶掉真正的失败原因")
	}
	// 逐枚点名住在回包的 written 上（核心层 UploadResult.Written 的投影）。
	if !strings.Contains(js, "d.written") {
		t.Error("面板没读 written：同名覆盖那一次，用户看不出自己顶掉了哪一份")
	}
	if !strings.Contains(readRepoFile(t, kbHandlerGo), `Put("written", jsonx.StrArray(res.Written))`) {
		t.Error("handler 没把 Written 投影成 written：前端那句点名读的是空气")
	}
}

// cssNoComments 剥掉 /* */ 注释。这一族的判据里有「这一段里不许出现 X」与「数值要从这一块读」，
// 留着注释就会有两种假案：一句解释性的「06 的 z-index:8」能顶掉真正的声明被读到，
// 也能让反面判据因为注释里提过那个词而误红。
func cssNoComments(css string) string {
	return regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(css, " ")
}

// cssBlockStrict 取「选择器后面直接跟 {」的那一块。
// 现成的 cssBlock 允许选择器中间夹别的段（`.a .b`、`.a.active`），于是 `.kbup-panel` 会先撞上
// `.kbup-panel .qp-body`，`.rf-cv-mini` 会撞上 `.rf-cv-mini-svg`——拿到错的块就把判据搬了家。
func cssBlockStrict(t *testing.T, css, selector string) string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^[ \t]*` + regexp.QuoteMeta(selector) + `\s*\{([^}]*)\}`).FindStringSubmatch(css)
	if m == nil {
		t.Fatalf("style.css 里找不到恰好以 %q 为选择器的那条规则：这一族的出处改了名字，判据要一起改", selector)
	}
	return m[1]
}

// cssBlocksAll 取出同名选择在整份 style.css 里的**每一处**声明块（允许 `.sel .x` 那种复合写法）。
// 分片拼接后同名选择器合法地出现多次，层叠会把声明并起来；只取第一处就会把「后来那片补上的
// 那一条」读成缺失——本轮的 position:relative 正是 17 那片补的，06 那片里只有 display:flex。
func cssBlocksAll(t *testing.T, css, selector string) []string {
	t.Helper()
	ms := regexp.MustCompile(`(?m)^[ \t]*`+regexp.QuoteMeta(selector)+`[^{]*\{([^}]*)\}`).FindAllStringSubmatch(css, -1)
	if len(ms) == 0 {
		t.Fatalf("style.css 里一处都找不到选择器 %q（改名或换写法需同步本围栏）", selector)
	}
	var out []string
	for _, m := range ms {
		out = append(out, m[1])
	}
	return out
}

// TestKbUploadPanelCoversWholeCanvasModal 覆盖几何：出流、盖满整张弹窗、宿主有包含块。
//
// 这一条不是审美：2026-10-10 用户裁定面板要盖在 rf-modal rf-canvas-modal 上面。曾经宿主是画布那一格
// （.rf-cv-body），结果标题栏「Worker Agent Loop 画布」与那一排工具条还露在面板上方——只有量 rect 与
// 回问 elementFromPoint 才看得见「盖的是哪一片」。宿主换成 .modal-box 后 inset:0 等于整张弹窗。
func TestKbUploadPanelCoversWholeCanvasModal(t *testing.T) {
	css := cssNoComments(readStatic(t, "style.css"))
	panel := cssBlockStrict(t, css, ".kbup-panel")
	for _, want := range []string{"position: absolute", "inset: 0", "display: none", "flex-direction: column"} {
		if !strings.Contains(panel, want) {
			t.Errorf(".kbup-panel 缺 %q：那一块不再是「盖满并可关闭的面板」（块内容：%q）", want, strings.TrimSpace(panel))
		}
	}
	active := cssBlockStrict(t, css, ".kbup-panel.active")
	if !strings.Contains(active, "display: flex") {
		t.Errorf(".kbup-panel.active 没把 display 换回 flex：显形判据永远是假的那一支")
	}
	// 宿主必须是整张画布弹窗的对话框壳子（.rf-canvas-modal 的 .modal-box），且给了 position:relative
	// 让 inset:0 _bound 到它——挂在 .rf-cv-body 那一格就只盖住画布、标题栏与工具条还露在外面。
	var hosted bool
	for _, b := range cssBlocksAll(t, css, ".rf-canvas-modal .modal-box") {
		if strings.Contains(b, "position: relative") {
			hosted = true
		}
	}
	if !hosted {
		t.Fatal("没有任何一条 .rf-canvas-modal .modal-box 规则给了 position:relative：absolute + inset:0 会以更外层为包含块，面板盖不住整张弹窗")
	}
	// 层序：面板要压过画布内最高的一层（小地图），否则地图浮在面板之上、点击先被地图吃掉。
	zPanel := cssInt(t, panel, "z-index")
	zMini := cssInt(t, cssBlockStrict(t, css, ".rf-cv-mini"), "z-index")
	if zPanel <= zMini {
		t.Fatalf("面板 z-index=%d 没高过小地图 z-index=%d：那块浮层会盖在面板之上", zPanel, zMini)
	}
	// 挂载点两头同源：面板 append 的那个宿主，就是上面带 position:relative 的那枚 .modal-box。
	// 正面判据已足够钉死宿主——退回旧的 pane-canvas 那格时这里就取不到 .modal-box，红。
	js := readStatic(t, "agentloop.js")
	build := jsCanvasFn(t, js, "alKbUploadBuild")
	if !strings.Contains(build, `m.overlay.querySelector('.modal-box')`) {
		t.Fatal(`alKbUploadBuild 不再按 .modal-box 取宿主：换宿主后要么挂错一片（盖不住标题栏），要么 querySelector 返回 null 当场抛错`)
	}
}

// cssInt 取「属性: <整数>」（z-index 这类不带 px 的数值声明；现成的 cssPx 只认 px 后缀）。
func cssInt(t *testing.T, block, prop string) int {
	t.Helper()
	m := regexp.MustCompile(`(?:^|;|\s)` + regexp.QuoteMeta(prop) + `:\s*(-?[0-9]+)`).FindStringSubmatch(block)
	if m == nil {
		t.Fatalf("这段规则里没有 %s: <整数>：判据没有落点（块内容：%q）", prop, strings.TrimSpace(block))
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatalf("%s 的值读不出整数：%v", prop, err)
	}
	return n
}

// TestKbUploadEntryIsKnowledgeOnlyAndWired 「入库」那颗钮的入口形状：
// 只有知识域卡片那一行给、运行中不给，且按钮与委托两头都在。
//
// 少了委托 = 孤儿按钮，点下去什么也不发生（这颗钮正是本轮加在既有那一行的，最容易只加一半）；
// 少了两条守卫 = 别的节点也挂上钮，按下去面板不知该灌进哪一份账。
func TestKbUploadEntryIsKnowledgeOnlyAndWired(t *testing.T) {
	js := readStatic(t, "agentloop.js")
	if n := strings.Count(js, `data-cv="kb-upload"`); n != 1 {
		t.Fatalf("入口按钮出现 %d 次，期望恰好 1 次：两处各挂一枚时，用户会在两个地方看到两颗行为不同的同名钮", n)
	}
	// 按钮那一行必须同时带两条守卫（四格都在同一行拼接里，逐行扫而不是整块 Contains）。
	var lined bool
	for _, line := range strings.Split(js, "\n") {
		if strings.Contains(line, `data-cv="kb-upload"`) &&
			strings.Contains(line, "isRunning() || n.type !== 'knowledge'") {
			lined = true
		}
	}
	if !lined {
		t.Fatal("「入库」那颗钮没有同时按 isRunning() 与节点类型拦：运行中给得出可写的入口，或别的节点也挂得上它")
	}
	if !strings.Contains(js, `act === 'kb-upload'`) {
		t.Fatal("侧栏委托里没有 kb-upload 分支：那颗钮按下去没有任何动作")
	}
	if !strings.Contains(js, "alKbUploadOpen(findNodeIn(t.getAttribute(\"data-nid\")))") &&
		!strings.Contains(js, "alKbUploadOpen(findNodeIn(t.getAttribute('data-nid')))") {
		t.Fatal("委托分支没把选中那行上的 data-nid 递给面板：面板拿不到那颗节点，三格初值就是空的")
	}
	// 反面：这条入口只住在「信息」栏那一行，不许再给画布挂一枚常驻元素（卡片上的 ＋ 已经够多了）。
	shard := readRepoFile(t, kbUploadShard)
	if strings.Contains(shard, "rf-cplus") || strings.Contains(shard, "rf-cv-toolbar") {
		t.Error("面板分片里出现了卡片角标或工具栏：本轮裁定入口只挂在信息栏那一行，不再加常驻元素")
	}
}

// TestKbUploadPanelNeverWritesNodeConfig 面板只决定「这一次灌进哪儿」，不回写那颗节点。
//
// 这条承诺原来写在面板尾注里（那句「不改画布上那颗节点的配置」）。漂移的表现是静默的两种：
// 用户以为画布跟着换了目录，下一轮跑的还是旧的那一份；或者面板替用户改配置，
// 而「编辑」那枚按钮存的那条链与面板存的是两处。
//
// 2026-10-10 末轮：用户裁定尾注那三行连同「灌进这颗节点绑定的库」那一行只读摘要都不再显示，
// 于是承诺的载体换了——不再是「写一句话解释」，而是「面板上根本没有一格能填灌进哪儿」：
// 目录/库名/地址三格收在 data-kbup="kb-target" 里且被 paint 整体 display:none。误解因此无从
// 发生，而写一句已经不成立的承诺（上面几格…）比不写更糟。这里改钉这一件结构性事实。
func TestKbUploadPanelNeverWritesNodeConfig(t *testing.T) {
	js := readStatic(t, "agentloop.js")
	for _, name := range []string{"alKbUploadSubmit", "alKbUploadOpen", "alKbUploadAsk"} {
		body := jsCanvasFn(t, js, name)
		for _, banned := range []string{"alBase()", "'/nodes", "alSaveNode"} {
			if strings.Contains(body, banned) {
				t.Errorf("%s 里出现了 %q：画布存盘那条链不该被入库面板碰到", name, banned)
			}
		}
	}
	// 正面：三格仍收在这一包里（值仍被提交/检索 override/块级写侧读），且 paint 把它整包收起。
	if !strings.Contains(js, `data-kbup="kb-target"`) {
		t.Fatal(`面板里没有 data-kbup="kb-target" 那一包：三格（目录/库名/地址）该收在它里面`)
	}
	if !strings.Contains(js, `alKbUploadEl('kb-target')`) || !strings.Contains(js, "tg.style.display") {
		t.Error("面板没有把 kb-target 那包收起：露出三格就等于给了用户第二个「灌进哪儿」的出处")
	}
	// 反面：末轮摘掉的那三块不许以任何形式复辟（藏着也算——textContent 读得到，但用户看不见，
	// 于是「写了承诺」与「承诺成立」两件事在测试面上分不开）。
	for _, gone := range []string{`data-kbup="target-line"`, `data-kbup="list"`, `<footer class="qp-foot">`, "不改画布上那颗节点的配置"} {
		if strings.Contains(js, gone) {
			t.Errorf("面板里还留着 %q：末轮已裁定这一块不显示（面板没有一格能改灌进哪儿，那句承诺也就无从误解）", gone)
		}
	}
}

// TestKbUploadCoreOrderIsReadyThenWholeBatchThenWrite 后端那三道顺序（注释在 kb/upload.go 头部）。
//
// 「A 排在 B 之前」是纯顺序判据，对 defer 结构性失明，所以这里两头补：
//   - 正面按 index 比先后；
//   - 反面钉那一块里一个 defer 都没有（有 defer 时顺序判据就作废，必须先改围栏再改代码）。
//
// 换序的后果都不是报错：Ready 后置 ⇒ 环境没就位时先把文件写进去，用户重试一次就叠一份；
// 校验后置 ⇒ 只收能收的，用户以为整批都进去了；落盘后置 ⇒ 内存入库，那就有第二个账本。
func TestKbUploadCoreOrderIsReadyThenWholeBatchThenWrite(t *testing.T) {
	src := readRepoFile(t, kbCoreUploadGo)
	_, body := cutAt(t, src, "func (s *Service) IngestUploadAt(", "IngestUploadAt")
	body, _ = cutAt(t, body, "\n}\n", "函数收尾")
	if strings.Contains(body, "defer ") {
		t.Fatal("IngestUploadAt 里出现了 defer：本围栏的「A 在 B 之前」对 defer 失明，请先给这一格换形再动代码")
	}
	steps := []struct{ needle string }{
		{"svc.Ready()"},
		{"svc.planUploads(abs, files)"},
		{"os.MkdirAll("},
		{"os.WriteFile("},
		{"svc.Ingest(ctx, workerID, name, abs)"},
	}
	prev := -1
	for _, st := range steps {
		i := strings.Index(body, st.needle)
		if i < 0 {
			t.Fatalf("IngestUploadAt 里没有 %s：那一步被搬走或改名，顺序判据失去落点", st.needle)
		}
		if i < prev {
			t.Fatalf("%s 排到了上一步之前：三道顺序（Ready → 整批校验 → 落盘 → 入库）换不得，见本文件与 upload.go 头部", st.needle)
		}
		prev = i
	}
	// 校验那一步一个字都不写盘：整批退回的承诺全靠它，写成「先落盘再挑不收的」就没有退回可言。
	_, plan := cutAt(t, src, "func (s *Service) planUploads(", "planUploads")
	plan, _ = cutAt(t, plan, "\n}\n", "函数收尾")
	for _, banned := range []string{"os.WriteFile", "os.Mkdir", "os.Create", "os.Remove"} {
		if strings.Contains(plan, banned) {
			t.Errorf("planUploads 里有 %s：整批校验那一步一旦写盘，「一份都没写」那句退回文案就成了假话", banned)
		}
	}
	// 退回那句必须点名「几枚」与「整批」，否则用户不知道是部分收了还是全退了。
	for _, want := range []string{"已整批退回（一份都没有写盘）", "IsRejectedUpload"} {
		found := strings.Contains(src, want) || strings.Contains(readRepoFile(t, kbHandlerGo), want)
		if !found {
			t.Errorf("上传退回那一条链里没有 %q：部分收/整批退在界面上分不开", want)
		}
	}
	// 上传文件名净化只有一处：两处各净化一遍时，后一处会静默覆盖前一处的判断。
	// 计数含定义那一行本身（`func SafeUploadName(`），所以「定义 + 唯一调用」是 2 次。
	if n := strings.Count(src, "SafeUploadName("); n != 2 {
		t.Fatalf("SafeUploadName 在 kb/upload.go 里出现 %d 次（期望 2：定义一次 + 调用一次）：净化收敛到一处，两处就有两种结果", n)
	}
}

// TestKbUploadPolicyIsReadNotCopied 面板那三条口径（扩展名、单篇上限、子目录名）只能照抄回包。
//
// 抄进 accept 属性就是第二个出处：改了 ai.kb.includeExts 之后界面上还按旧清单拦人，
// 而那与「后端真的不收」在界面上完全一样。子目录名同理——它住在核心层的常量里。
func TestKbUploadPolicyIsReadNotCopied(t *testing.T) {
	js := readStatic(t, "agentloop.js")
	paint := jsCanvasFn(t, js, "alKbUploadPaint")
	for _, want := range []string{"pol.exts", "pol.maxBytes", "pol.subDir", "pol.defaultSourcePath"} {
		if !strings.Contains(paint, want) {
			t.Errorf("alKbUploadPaint 没读 %s：这一格读数不再照抄回包，多半是被抄成了字面量", want)
		}
	}
	// accept 那一格单独钉：它是「抄一份清单」最容易落的地方——一行属性，看着像 UI 细节，
	// 而上面那四条读数照旧取自回包，整条链看起来仍然只有一处出处。
	if !strings.Contains(paint, `box.setAttribute('accept', pol.exts.join(','))`) {
		t.Error("accept 不再是「照抄回包那份 exts」：写死成字面清单时，改了 ai.kb.includeExts 界面上还按旧清单拦人")
	}
	shard := readRepoFile(t, kbUploadShard)
	// 只认**带引号的那一种**：字面量抄进 JS 才是第二个出处，而 r.txt 这种变量名不是。
	for _, banned := range []string{`'.md'`, `'.txt'`, `'.pdf'`, `'kb-uploads'`, `'8MB'`, `'64MB'`} {
		if strings.Contains(shard, banned) {
			t.Errorf("面板分片里出现了字面量 %s：口径的唯一出处是 GET 回包（handler 从 UploadPolicy 取），抄一份就会漂", banned)
		}
	}
	// 后端那一头：回包里的四样必须都在，否则前端读到的就是 undefined。
	hs := readRepoFile(t, kbHandlerGo)
	for _, want := range []string{`Put("exts", jsonx.StrArray(exts))`, `Put("maxBytes", maxBytes)`,
		`Put("subDir", kb.UploadDirName)`, `Put("defaultSourcePath", h.defaultCorpusDir(workerID))`} {
		if !strings.Contains(hs, want) {
			t.Errorf("listBases 的 upload 那一份里没有 %s：面板的 accept/上限/落点读不到值", want)
		}
	}
	// UploadPolicy 是唯一出处：核心层不许再从别处拼一份清单。
	if !strings.Contains(readRepoFile(t, kbCoreUploadGo), "func (s *Service) UploadPolicy()") {
		t.Fatal("kb/upload.go 里没有 UploadPolicy：面板那三条口径失去了唯一出处")
	}
}

// ───────────────────────── 管理面板三 Tab 那五条判据（2026-10-10） ─────────────────────────

// TestKbManagePanelIsThreeTabs 三 Tab 的形状两头都在：JS 挂 tab 与 pane、CSS 有显形判据。
//
// 少了 pane 显形规则 = 三格一起显出来叠在同一屏，「点了 Tab 什么也没换」只是最轻的那种；
// 少了 JS 那三枚 tab 之一 = 一格永远摸不到，用户会以为功能没做（比缺 CSS 那一档更难复盘）。
// 反面：不许再挂第四枚 tab——本轮拍板就是三格，加一格就多一处接线要维护。
func TestKbManagePanelIsThreeTabs(t *testing.T) {
	js := readStatic(t, "agentloop.js")
	// 三枚 tab 与三枚 pane 各自逐字对上；两头的名字漂了就会「点 tab 找不到 pane」——那种形状在
	// classList.toggle 里静默，界面上看着像「Tab 条存在但按下去没反应」。
	tabNames := []string{"docs", "upload", "search", "info"}
	for _, n := range tabNames {
		if !strings.Contains(js, `data-kbup-tab="`+n+`"`) {
			t.Errorf("面板里没有 data-kbup-tab=%q 那一枚 Tab 按钮：三格里有一格永远摸不到", n)
		}
		if !strings.Contains(js, `data-kbup-pane="`+n+`"`) {
			t.Errorf("面板里没有 data-kbup-pane=%q 那一格：Tab 条按下去找不到要显形的 pane", n)
		}
	}
	// 四枚：文档块 / 导入文档 / 检索测试 / 库信息。枚数由 tabNames 推出而不是写死 4——
	// 加一格 Tab 却忘了给 pane，或反过来，都是「Tab 条在、按下去没反应」那种静默，
	// 于是这里两头一起数，任何一边多出来都会当场报出来。
	if n := strings.Count(js, "data-kbup-tab="); n != len(tabNames) {
		t.Errorf("Tab 按钮出现 %d 次，期望 %d 次：多一枚就是有格子没接 pane，少一枚就是有一格永远摸不到",
			n, len(tabNames))
	}
	if n := strings.Count(js, "data-kbup-pane="); n != len(tabNames) {
		t.Errorf("pane 出现 %d 次，期望 %d 次：Tab 与 pane 必须一一对应", n, len(tabNames))
	}
	// 02c 里两格 pane 的 HTML 工厂必须都在，否则 02b 的 build 会引用 undefined 函数当场抛。
	shard02c := readRepoFile(t, kbManageShard)
	for _, want := range []string{"function alKbManageDocsPaneHTML()", "function alKbManageSearchPaneHTML()"} {
		if !strings.Contains(shard02c, want) {
			t.Errorf("02c 里没有 %s：02b 的 build 会调一枚 undefined 函数（症状：面板打不开）", want)
		}
	}
	// CSS 18：Tab 条 + pane 显形 + 文档两栏 + 命中行四段各一条；少了任何一段就是形状漂了。
	css := cssNoComments(readStatic(t, "style.css"))
	tabBlock := cssBlockStrict(t, css, ".kbmp-tabs")
	for _, want := range []string{"display: flex"} {
		if !strings.Contains(tabBlock, want) {
			t.Errorf(".kbmp-tabs 缺 %q：Tab 条不再是一行铺开", want)
		}
	}
	paneBlock := cssBlockStrict(t, css, ".kbmp-pane")
	if !strings.Contains(paneBlock, "display: none") {
		t.Error(".kbmp-pane 没有 display:none：三格会同时显形叠在一起")
	}
	paneActive := cssBlockStrict(t, css, ".kbmp-pane.active")
	if !strings.Contains(paneActive, "display: block") && !strings.Contains(paneActive, "display: flex") {
		t.Error(".kbmp-pane.active 没有把 display 换回 block/flex：显形判据永远是假的那一支")
	}
	// 挂载宿主：面板 append 到整张弹窗的 .modal-box（17 给它 position:relative），三 Tab 不改几何源头。
	if n := strings.Count(css, ".rf-canvas-modal .modal-box"); n == 0 {
		t.Fatal("CSS 里没有 .rf-canvas-modal .modal-box 相关规则：面板覆盖整张弹窗的宿主判据失效")
	}
}

// TestKbManageSliderSeedsFromConfig 三枚滑块（chunk 两枚 + search 两枚）初值唯一出处是 listBases 回包。
//
// 抄字面量就是第二个尺子——症状有两层：改了 ai.kb.chunkChars，滑块还停在 600；
// 以及预览按抄来的那份切、真入库按配置那份切（账面 vs 实际对不上，本域最贵那一档）。
// 反面：JS 分片里不许出现任何「600」「80」「5」「0.7」这类字面量。
func TestKbManageSliderSeedsFromConfig(t *testing.T) {
	js := readStatic(t, "agentloop.js")
	seed := jsCanvasFn(t, js, "alKbUploadSeedSliders")
	for _, want := range []string{"chunk.maxChars", "chunk.overlapChars", "srch.topK", "srch.minScore"} {
		if !strings.Contains(seed, want) {
			t.Errorf("alKbUploadSeedSliders 没读 %s：那一枚滑块的初值不再从回包抄，多半是被抄成了字面量", want)
		}
	}
	// 「拖过」旗是 Config 覆盖 vs 用户改动的唯一区分点——少了它，用户拖到 900 再刷新一次就被抄回 600。
	// 读侧与写侧必须逐字同名：只钉「旗出现过」会放过「读 data-altered / 写 data-touched」那种漂移——
	// 写侧那枚仍在文本里，Contains 照旧命中（W41 那条变异正是只改读侧，恒绿）。
	if !strings.Contains(seed, `getAttribute('data-touched')`) {
		t.Error("alKbUploadSeedSliders 的读侧没有 getAttribute('data-touched')：拖过旗读不出，paint 把用户改过的滑块覆盖回 Config")
	}
	if !strings.Contains(seed, `setAttribute('data-touched', '1')`) {
		t.Error("alKbUploadSeedSliders 的写侧没有 setAttribute('data-touched', '1')：拖过旗从没被置上，判据永远命中「没拖」")
	}
	// 两处分片里都不许出现四个出厂默认值（600/80/5/0.7）作为字面量。
	// 允许在 range 属性里出现 min/max/step（那是滑块的量程而不是「出厂默认」）。
	for _, shard := range []string{readRepoFile(t, kbUploadShard), readRepoFile(t, kbManageShard)} {
		for _, banned := range []string{`= 600`, `= 80`, `= 0.7`, `'600'`, `'80'`, `'0.7'`} {
			if strings.Contains(shard, banned) {
				t.Errorf("面板分片里出现了字面量 %s：三枚滑块初值唯一出处是 Config（handler 从 Service.Config 取），抄一份就会漂", banned)
			}
		}
	}
	// handler 那一头：回包里的四样必须都在，否则前端读到的就是 undefined。
	hs := readRepoFile(t, kbHandlerGo)
	for _, want := range []string{
		`kc := f.Config()`,
		`out.Put("chunk", jsonx.NewObject()`,
		`Put("maxChars", kc.ChunkChars)`,
		`Put("overlapChars", kc.ChunkOverlapChars)`,
		`out.Put("search", jsonx.NewObject()`,
		`Put("topK", kc.DefaultTopK)`,
		`Put("minScore", kc.DefaultMinScore)`,
	} {
		if !strings.Contains(hs, want) {
			t.Errorf("listBases 的 chunk/search 那两份里没有 %s：三枚滑块的初值失去了唯一出处", want)
		}
	}
	// Config 必须住在窄接口上——装配点用替身时那一条链要能过（测试里 stub 提供 Config）；
	// 少了这一句，接口漂成「只读回包里的两枚数」，测试通过而真 Service 报 undefined。
	face := readRepoFile(t, kbHandlerGo)
	if !strings.Contains(face, "Config() kb.Config") {
		t.Fatal("knowledgeFace 里没有 Config() kb.Config：三枚滑块的初值没有可注入的出口")
	}
}

// TestKbManageOwnBaseAndMustDocGuards 三条读侧 + 删除共用同一道归属闸；漏一条就是「读别人名下的账」。
//
// 地址里的 :workerId 换一枚并不换库——kbId 是 BaseID(workerId, 库名) 推出来的，把 URL 里的 wid
// 换成自己的、kbId 填别人名下那一枚，若不查归属就能列出他人文档的标题与磁盘路径（本仓里 worker
// 之间没有强隔离，但这条形状是"任何写侧都能读写他人"的入口）。
// mustDoc 那一头：不查就是「拿一枚拼错的 docId 走到底 → 200 + 删了 0 块」，与真删掉了看不出区别。
func TestKbManageOwnBaseAndMustDocGuards(t *testing.T) {
	hs := readRepoFile(t, kbHandlerGo)
	// ownBase 被九处调用（读侧 searchTest / listChunks / listDocs / deleteDoc / serveMedia /
	// refinedKnowledgePoints，写侧 addChunk / editChunk / deleteChunks）——少一处就是那一条端点漂了。
	// 块级写侧三条都动别人的账，比读侧更需要这道闸；media 递的是**盘上文件字节**，不查归属等于把任意
	// 文件读取开在路由表上；refined 递的是**大模型整理出的整篇知识点正文**（比块正文更完整的一份），
	// 不查归属就是把别人名下篇目的整理结果整份读走。
	// 定义那一行 `func (h *KnowledgeHandler) ownBase` 也命中 `h.ownBase(`？不，那是 `) ownBase(`——
	// 只有调用点是 `h.ownBase(`；期望恰好 9 次。
	if n := strings.Count(hs, "h.ownBase("); n != 9 {
		t.Fatalf("h.ownBase( 在 handler 里出现 %d 次（期望 9：读侧 6 + 块级写侧 3）：一条不查就是那条能读写他人账", n)
	}
	// mustDoc 被七处调用（listChunks + deleteDoc + serveMedia + refinedKnowledgePoints + addChunk 的
	// docId 分支 + editChunk + deleteChunks，七条"按 docId 读/写/递文件"的路径）；定义那一行是
	// `) mustDoc(` 而不是 `h.mustDoc(`，计数只落在调用点上。media 不点名就 404 的话，回包那条路会
	// 顺着一枚谁也不是的 docID 把文件递出去；refined 同口径——不点名就变成「拿错 docId 也回一整篇知识点」。
	if n := strings.Count(hs, "h.mustDoc("); n != 7 {
		t.Fatalf("h.mustDoc( 在 handler 里出现 %d 次（期望 7：读 4 + 写 3）：少一处就是「删/写给没点名的篇也算成功」", n)
	}
	// 归属那道闸必须给「未装配台账」留一档 400（不是 500）——装配漂了要看得见是哪里。
	_, ownBaseBody := cutAt(t, hs, "func (h *KnowledgeHandler) ownBase(", "ownBase")
	ownBaseBody, _ = cutAt(t, ownBaseBody, "\n}\n", "ownBase 收尾")
	for _, want := range []string{"common.ErrBadRequest", "common.ErrNotFound", "common.ErrForbidden"} {
		if !strings.Contains(ownBaseBody, want) {
			t.Errorf("ownBase 里没有 %s：三档失败（未装配 / 找不到 / 不属于本员工）得各有状态码", want)
		}
	}
	// 那句「不属于这个员工」必须点名是"归属"这一档（403），不能与"找不到"（404）合并——
	// 两者合一时，探测他人 kbId 的调用方拿到 404，看起来像"这个 kbId 不存在"，
	// 而实际是"存在但别人名下"——这一档泄漏本身就是本围栏存在的理由。
	if !strings.Contains(ownBaseBody, "不属于这个员工") {
		t.Error("ownBase 里没有那句「不属于这个员工」：403 与 404 会共用文案")
	}
	// mustDoc 那一句「台账里没有这一篇」——与「不属于本员工」分开；两者共用会让「刚被下一次扫描剪掉」
	// 那种可达态看起来像越权。
	_, mustDocBody := cutAt(t, hs, "func (h *KnowledgeHandler) mustDoc(", "mustDoc")
	mustDocBody, _ = cutAt(t, mustDocBody, "\n}\n", "mustDoc 收尾")
	if !strings.Contains(mustDocBody, "common.ErrNotFound") {
		t.Error("mustDoc 里没有 common.ErrNotFound：docId 拼错会伪装成 500（那是 bug 那一档）")
	}
}

// TestKbManageDeleteHonestRescan 删完那句"会被扫回"从判据到 UI 一条链：DocOnDisk → docJSON.onDisk +
// rescanWillRestore → JS 那句原文。少了任何一段，"允许删 + 如实提示"就成了假话。
//
// 用户拍板的是"允许删 + 如实提示（推荐）"——磁盘上那份源文件还在 ⇒ 下一次整目录扫描会把这一篇灌回来。
// 判据只有 kb.DocOnDisk 一处；面板与 handler 都不许自己拼 os.Stat（那就是第二个出处，两条读盘
// 链各有判据时，扫描侧根本不认面板说的那句"还在"）。
func TestKbManageDeleteHonestRescan(t *testing.T) {
	hs := readRepoFile(t, kbHandlerGo)
	js := readStatic(t, "agentloop.js")
	// 后端 deleteDoc 回包必须把那句旗递出去。
	if !strings.Contains(hs, `Put("rescanWillRestore", kb.DocOnDisk(doc.SourcePath))`) {
		t.Error("deleteDoc 没把 rescanWillRestore 投影出去（判据必须直接调 kb.DocOnDisk，不能在这里现算 os.Stat）")
	}
	// docJSON 里那一列 onDisk 也必须同源（列表里"盘上还有没有"这一列与 rescanWillRestore 用同一判据）。
	if !strings.Contains(hs, `Put("onDisk", kb.DocOnDisk(d.SourcePath))`) {
		t.Error("docJSON 没投影 onDisk：文档栏里那一句「盘上已无」读不到，用户看不出哪几篇源文件已删")
	}
	// 核心层必须有 DocOnDisk 那一支（面板不许拼判据；扫描侧 os.Stat 判据要与之同源）。
	manage := readRepoFile(t, "../kb/manage.go")
	if !strings.Contains(manage, "func DocOnDisk(") {
		t.Fatal("kb/manage.go 里没有 DocOnDisk：那句如实提示失去了唯一判据")
	}
	del := jsCanvasFn(t, js, "alKbManageDocsDelete")
	if !strings.Contains(del, "alKbManageDocsAsk(true)") {
		t.Error(`alKbManageDocsDelete 没有以 alKbManageDocsAsk(true) 刷新：删完那句「会被扫回」会被紧随的刷新抹成空`)
	}
	askFn := jsCanvasFn(t, js, "alKbManageDocsAsk")
	if !strings.Contains(askFn, "if (!keepNotice) _kbup.docs.error = '';") {
		t.Error(`alKbManageDocsAsk 没有把清 error 收在 keepNotice 之下：任何一次刷新都无差别抹掉 caller 刚递出的实话`)
	}
	// 刷新会自动选中第一篇并走到 Pick —— 那一条 keepNotice 必须继续往下递，否则 Pick 里无条件抹 error，
	// 那句「会被扫回」在紧随的刷新里二次夭折（正是 e2e 段 9 量到的：静态只盯 Ask 会全绿而真机为空）。
	if !strings.Contains(askFn, "return alKbManageDocsPick(_kbup.docs.sel, true, keepNotice);") {
		t.Error(`alKbManageDocsAsk 刷新时没把 keepNotice 递给 Pick：选中第一篇那一步会把删完那句实话再抹一次`)
	}
	pickFn := jsCanvasFn(t, js, "alKbManageDocsPick")
	if !strings.Contains(pickFn, "if (!keepNotice) _kbup.docs.error = '';") {
		t.Error(`alKbManageDocsPick 没有把清 error 收在 keepNotice 之下：点击那一篇照常抹，但 Ask 刷新的那一次也跟着抹`)
	}
	// Ask 刷新会自动选中第一篇并走到 Pick（fromAsk=true）。Pick 必须把「读块正文」那一串 promise **返回**，
	// 让 Ask 链尾的 paint 等 chunks 真回来才跑——少了这个 return，那一次 paint 跑在 GET 之前、画一帧空态，
	// 而 fromAsk 又压制了 Pick 自己的收尾 paint ⇒ 块正文永远补不上（正是本轮布局 e2e 逼出来的那条真缺陷）。
	if !strings.Contains(pickFn, "return api('GET', alKbUploadUrl('chunks')") {
		t.Error(`alKbManageDocsPick 没有 return 那一次块正文 GET 的 promise：Ask 链尾会跑在 GET 之前，选中那一篇的块卡永远不显形`)
	}
	// JS 那一头：必须按回包那句 rescanWillRestore 分两支说话，且提到"下一次整目录扫描"。
	for _, want := range []string{"rescanWillRestore", "下一次整目录扫描", "盘上"} {
		if !strings.Contains(del, want) {
			t.Errorf("alKbManageDocsDelete 里没有 %q：删完那句如实提示就只剩「或整段没有」这一支", want)
		}
	}
}

// TestKbManageDocsLayoutIsImageOneShape 文档块那一格按用户「文档这一块按图一布局来实现」（2026-10-10）
// 的形状钉住：左栏一枚筛选框 + 一句「全部文档块 / N 块」汇总，右栏一枚「在已加载的文档块中查找关键词」。
//
// 三条承重口径各配一枚牙：
//   ① 汇总那个块数读的是 listDocs 回包里的 base.chunkCount（唯一出处），不在左栏对 list 求第二次和——
//      「列表 7 篇、顶部写着 8 篇」那一档就是同一份账两个出处漂出来的（handler listDocs 头部已写明）；
//   ② 两把筛子是纯前端的（只收窄「已加载的篇/块」、不发请求），所以它们的值在 paint 时从 DOM 现读、
//      且必须有 input 监听触发重画——少一处监听就是「打字没反应」的假框；
//   ③ 图一里的写侧控件（新增文档块 / 编辑 / 删除所选 / 全选 / 标签）现在有对应端点（POST/PUT/DELETE
//      chunks，见 handler 块级写侧三条），这一格反向钉翻案成正向钉：pane 摆出这三枚工具栏控件、
//      paint 摆出逐行勾选＋编辑/删除＋标签 chip；缺一枚就是截图那族功能没接上。
func TestKbManageDocsLayoutIsImageOneShape(t *testing.T) {
	js := readStatic(t, "agentloop.js")
	pane := jsCanvasFn(t, js, "alKbManageDocsPaneHTML")
	// 2026-10-10 重排（用户裁定「其它两个 page 的布局也应该是这样」）：左栏「文档」提成三格共用的
	// 常驻侧栏（alKbManageRailHTML），三格挂进总壳（alKbManageShellHTML）——读数出处跟着搬，意图不变：
	// 筛标题/汇总仍只住左栏一处、关键词筛框仍只住文档块格一处，各只有一个尺子。
	rail := jsCanvasFn(t, js, "alKbManageRailHTML")
	for _, want := range []string{
		`data-kbup-docs="filter"`, `placeholder="筛选文档标题"`, `data-kbup-docs="sum"`,
	} {
		if !strings.Contains(rail, want) {
			t.Errorf("常驻左栏缺 %q：那一处前端读落在左栏，漂了就成了第二个尺子", want)
		}
	}
	shell := jsCanvasFn(t, js, "alKbManageShellHTML")
	for _, want := range []string{
		`alKbManageRailHTML()`, `data-kbup-pane="docs"`, `data-kbup-pane="upload"`, `data-kbup-pane="search"`,
	} {
		if !strings.Contains(shell, want) {
			t.Errorf("总壳缺 %q：左栏常驻 + 三格切换的那层壳掉了，三格会各带一套侧栏或丢侧栏", want)
		}
	}
	for _, want := range []string{
		`data-kbup-docs="chunkq"`, `placeholder="在已加载的文档块中查找关键词"`,
	} {
		if !strings.Contains(pane, want) {
			t.Errorf("图一形状的文档格缺 %q：那一处前端读落在这一格，漂了就成了第二个尺子", want)
		}
	}
	// ③（2026-10-10 翻案）工具栏那三枚写侧控件现在都有真端点（POST/PUT/DELETE chunks），
	// 反向禁令换成正向钉：pane 里必须摆出「新增 / 删除所选 / 全选」三枚，且各自带一个 data-kbup 动作。
	// 少摆一枚就是截图上那个功能没接；摆上去却没接端点才是假旋钮——那一条由上面 TestKbUploadEndpoint…
	// 的逐动词字面量调用钉住（这一格只管「界面上摆没摆」）。
	for _, want := range []string{
		`data-kbup="docs-add"`, `新增文档块`,
		`data-kbup="docs-batch"`, `删除所选`,
		`data-kbup="docs-all"`, `全选`,
	} {
		if !strings.Contains(pane, want) {
			t.Errorf("文档格工具栏缺 %q：截图那一族摆的控件在这里掉了", want)
		}
	}
	// 块卡片（在 paint 里渲染，不在 pane 骨架里）：逐行勾选 + 编辑/删除 + 标签 chip 三样都得有，
	// 且勾选与操作都按块 idx 定位（编辑/删除/批量删靠它，缺 idx 就会「改错一块」或「删一半」）。
	paint := jsCanvasFn(t, js, "alKbUploadPaintDocs")
	for _, want := range []string{
		`data-kbup-pick="`, `data-kbup-edit="`, `data-kbup-delchunk="`, `class="kbmp-tag"`,
	} {
		if !strings.Contains(paint, want) {
			t.Errorf("块卡片缺 %q：截图那一族的逐行控件（勾选/编辑/删除/标签）掉了", want)
		}
	}
	// ① 汇总块数只从回包 base 抄一次。
	ask := jsCanvasFn(t, js, "alKbManageDocsAsk")
	if !strings.Contains(ask, `d.base && d.base.chunkCount`) {
		t.Error(`alKbManageDocsAsk 没从回包 base.chunkCount 抄汇总块数：那一格数字失去唯一出处`)
	}
	if !strings.Contains(paint, `_kbup.docs.total`) {
		t.Error(`alKbUploadPaintDocs 的汇总那一句没读 _kbup.docs.total：多半是在左栏对 list 又求了一次和（第二个出处）`)
	}
	if strings.Contains(paint, "reduce(") {
		t.Error("alKbUploadPaintDocs 里对 list 求了 reduce：汇总块数应当抄 base，而不是自己再算一遍")
	}
	// ② 标题筛子（filter）2026-10-11 改走后端 LIKE 过滤：输入即重置到第 1 页并调 alKbManageDocsAsk，
	// 不再由 paint 现读；块正文筛子（chunkq）仍是纯前端，paint 里必须现读。
	if !strings.Contains(paint, `data-kbup-docs="chunkq"`) {
		t.Error(`alKbUploadPaintDocs 没从 DOM 现读 data-kbup-docs="chunkq"：那把筛子读不到用户正打的字`)
	}
	build := jsCanvasFn(t, js, "alKbUploadBuild")
	if !strings.Contains(build, `k === 'filter'`) || !strings.Contains(build, `k === 'chunkq'`) {
		t.Error("alKbUploadBuild 没把 filter/chunkq 两把筛子的 input 接到动作：打字没反应，就是一枚假框")
	}
	if !strings.Contains(build, `alKbManageDocsAsk()`) {
		t.Error("filter 输入后没有调 alKbManageDocsAsk：改走后端过滤后必须发请求")
	}
}


// ───────────────── 知识点整理预览（GET /knowledge/refined）的前端接线 ─────────────────
//
// 2026-10-22 用户裁定「上传 PDF 要先由大模型整理成知识点才入向量库」，于是整理出的全文要能在
// 「导入文档」面板里直接看。这一条的前端完全靠字符串接线（端点末段、PDF 判据、渲染插入点、
// 展开钮的委托），漂任何一处的表现都不是报错：
//   - 端点名字打错 → 请求 404，面板安静地什么都不显示（与「这篇没有整理结果」同一个样子）；
//   - 漏了 PDF 判据 → 每次点篇都白跑一跳（后端回空串，界面上看不出）；
//   - 渲染插在块正文**之后** → 整理结果沉到几十块下面，用户根本看不见；
//   - 展开钮没进委托 → 点了没反应，且全篇铺开时一屏放不下。
// 所以下面每条都按「字面形状 + 相邻上下文」钉，反面钉「只在这一处发」。
func TestKbRefinedPreviewWiring(t *testing.T) {
	manage := readRepoFile(t, kbManageShard)
	upload := readRepoFile(t, kbUploadShard)
	css := readRepoFile(t, "static/split/style.css/"+kbManageCSSName)

	// ① 端点末段叫 refined，且全片只发一次（多一处＝多一条没被拍掉的出口）。
	if n := strings.Count(manage, `alKbUploadUrl('refined')`); n != 1 {
		t.Fatalf("02c 里 alKbUploadUrl('refined') 出现 %d 次，期望恰好 1 次（唯一那条读口）", n)
	}
	pick := jsCanvasFn(t, manage, "alKbManageDocsPick")
	if !strings.Contains(pick, `alKbUploadUrl('refined')`) {
		t.Error("alKbManageDocsPick 里没有 refined 那一跳：选中一篇 PDF 时面板不会去拉整理结果")
	}
	// ② PDF 判据必须在请求**之前**：否则非 PDF 也白跑一跳（后端回空串，界面看不出）。
	pdfAt := strings.Index(pick, "if (isPdf) _kbup.docs.refinedBusy = true;")
	askAt := strings.Index(pick, `alKbUploadUrl('refined')`)
	if pdfAt < 0 || askAt < 0 || pdfAt > askAt {
		t.Errorf("PDF 判据没排在请求之前（pdfAt=%d askAt=%d）：非 PDF 也会白跑一跳", pdfAt, askAt)
	}
	if !strings.Contains(pick, `if (!isPdf) return null;`) || !strings.Contains(pick, `alKbIsPdfName(row.name)`) {
		t.Error("alKbManageDocsPick 里的 PDF 闸不是「按篇名判 alKbIsPdfName + 不是 PDF 就 return」那一种")
	}
	// ③ 切篇必须把上一份清掉：不清就是「点下一篇时先看到上一篇的知识点全文」。
	if !strings.Contains(pick, `_kbup.docs.refined = ''; _kbup.docs.refinedBusy = false; _kbup.docs.refinedOpen = false;`) {
		t.Error("切篇没有复位 refined/refinedBusy/refinedOpen：会拿上一篇的整理结果顶在下一篇头上")
	}
	// ④ 判据本身：扩展名小写后比对 'pdf'（大写 .PDF 也要认）。
	pdfFn := jsCanvasFn(t, manage, "alKbIsPdfName")
	if !strings.Contains(pdfFn, `.toLowerCase() === 'pdf'`) || !strings.Contains(pdfFn, `split('.')`) {
		t.Errorf("alKbIsPdfName 不是「取最后一段扩展名 + 小写后比 'pdf'」：%s", pdfFn)
	}
	// ⑤ 渲染插入点：refinedHtml 必须拼在 g（块卡片串）**之前**——整理结果是整篇的另一层，摆在块之上。
	if !strings.Contains(manage, "detail.innerHTML = refinedHtml + g;") {
		t.Error("detail.innerHTML 不再是 refinedHtml + g：整理结果被拼到块正文后面（用户要滚几十块才看得见）")
	}
	if !strings.Contains(manage, `var refinedHtml = '';`) || !strings.Contains(manage, `class="kbmp-refined"`) {
		t.Error("右栏没有 .kbmp-refined 那一块的渲染（class 名是 CSS 的唯一勾子）")
	}
	// ⑥ 展开钮：委托选择器要在、处理要给（孤儿按钮＝点了没反应）。
	if !strings.Contains(upload, `[data-kbup-refined]`) {
		t.Error("02b 的点击委托里没有 [data-kbup-refined]：整理结果那枚「展开」点了不会有任何反应")
	}
	if !strings.Contains(upload, `_kbup.docs.refinedOpen = !_kbup.docs.refinedOpen;`) {
		t.Error("展开钮的处理没写进委托：refinedOpen 永远不会翻")
	}
	// ⑦ 两个新状态位必须在面板打开时复位（否则上次那一篇的整理结果会留在下一次打开的面板上）。
	if !strings.Contains(upload, "refined: '', refinedBusy: false, refinedOpen: false") {
		t.Error("alKbUploadReset 那处 docs 复位没有带 refined 三格：重开面板会看到上一趟的正文")
	}
	// ⑧ CSS：那一块的卡片形状与块卡同族（描边 + 圆角 + panel-2 底），左沿一道主蓝区分层次。
	if !strings.Contains(css, ".kbmp-refined {") || !strings.Contains(css, ".kbmp-refined-title") ||
		!strings.Contains(css, ".kbmp-refined-meta") {
		t.Error("18-kb-manage-panel.css 里缺 .kbmp-refined 那一族样式（标题/读数/卡片）")
	}
}
