package web

// 「用户记忆」继承链的前后端同源围栏（优化计划阶段3）。
//
// 这一栏的形状是「四层各持有一半，任何一层单独改口都没有编译期信号、也没有运行时报错」：
//   ① 全局默认（config 里的 ai.worker.defaults JSON）；
//   ② worker 列（workers.user_memory，空串＝「我继承全局」）；
//   ③ 保存侧的「与默认一致则留空」（overrideText）—— 继承语义**只在这里表达一次**；
//   ④ 运行期的取值顺序（resolveUserMemory：worker 非空 → 全局默认 → 空），以及把结果拼成
//      [用户记忆] 块塞进请求的那一处（buildMemoryMessages）。
// 任何一处断了，用户看到的都是同一个形状：界面能填、能存、下次打开还在，但模型一个字都没收到
// ——这正是阶段1 根治掉的「存得下来但不起作用」。所以这里不钉关键词，钉的是**跨层的同一性**：
// 键名两侧逐字对、继承方向整行钉、执法点按出现顺序判。
//
// 与 static_branch_contract_test.go 同一类理由：JS 侧一律走 readStatic（不钉分片文件名），
// 且都先剥注释行——「把那一行注释掉」是最省事的回归，不剥的话围栏在恰好该红的时候绿着。

import (
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// memoryChainGo 抽出继承链上的四份 Go 权威源码（各自只取自己那一段，别处的同名字面串不能替它过关）。
func memoryChainGo(t *testing.T) (resolve, inject, crud, entity string) {
	t.Helper()
	return goFuncWithDoc(t, readGo(t, "../agent/impl/loop_session.go"), "func resolveUserMemory("),
		readGo(t, "../agent/impl/recall.go"),
		goStripLineComments(readGo(t, "handler/worker_crud_handler.go")),
		readGo(t, "../dao/services/worker.go")
}

// goFuncWithDoc 在函数体之外再带上紧贴签名上方的注释块。
//
// 这里需要它是因为那条注释里点名了前端分片文件——「注释与代码指向同一个地方」本身就是这条链的一环：
// 文件改名或拆分后，注释会安静地指到空处，下一个改这一层的人按图索骥找不到抓手。
func goFuncWithDoc(t *testing.T, src, header string) string {
	t.Helper()
	body := goFuncBody(t, src, header)
	i := strings.Index(src, header)
	lines := strings.Split(src[:i], "\n")
	// src[:i] 以签名前那个换行结尾，Split 因此多出一个空尾项——先丢掉它，否则循环第一眼就断。
	if n := len(lines); n > 0 && strings.TrimSpace(lines[n-1]) == "" {
		lines = lines[:n-1]
	}
	var doc []string
	for j := len(lines) - 1; j >= 0; j-- {
		s := strings.TrimSpace(lines[j])
		if !strings.HasPrefix(s, "//") {
			break
		}
		doc = append([]string{s}, doc...)
	}
	if len(doc) == 0 {
		t.Fatalf("%s 上方没有注释块：这段说明没了，本围栏的文档指针判据也就无从可判", header)
	}
	return strings.Join(doc, "\n") + "\n" + body
}

// TestStaticOverrideTextIsTheSingleInheritanceRule 「一致则留空」这条规则在全部前端里只许有一处定义。
//
// 三行逐字钉，是因为三种改法在功能上都「看起来对」：
//   · 不 trim 就比 → 全局默认尾部多一个空格时永远判为「不一致」，于是每个 worker 都存了一份**冻结的副本**，
//     之后改全局默认再也不会传导过去（用户视角：改了默认记忆，老员工还是老的）；
//   · 返回 cur（trim 后的值）而不是原值 → 用户特意打的空格/换行被悄悄改写，下次比较又变成「一致」，
//     存进去的内容与输入框所见不一致；
//   · 返回 v 而不判 null → 未定义传进来变成字面量 "undefined"，非空、于是永远不再继承全局。
func TestStaticOverrideTextIsTheSingleInheritanceRule(t *testing.T) {
	app := readStatic(t, "app.js")
	if n := strings.Count(app, "function overrideText("); n != 1 {
		t.Fatalf("overrideText 定义了 %d 处（应为 1）：两处口径必然分叉，留空即继承会随保存入口不同而不同", n)
	}
	body := jsFn(t, app, "function overrideText(v, global) {")
	for _, want := range []string{
		"var g = (global == null ? '' : String(global)).trim();",
		"var cur = (v == null ? '' : String(v)).trim();",
		"return cur === g ? '' : (v == null ? '' : String(v));",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("overrideText 缺 %q：留空即继承的判据被改写（不 trim 会存下冻结副本；返回 cur 会改写用户输入；不判 null 会退回字面量 undefined）", want)
		}
	}
}

// TestStaticWorkerSaveRoutesEveryMemoryFieldThroughOverride 保存 payload 里每个记忆类字段都得走 overrideText，
// 且第二参数取的是**同名**的全局默认键。
//
// 正对照（捕获到的配对集合必须恰好等于清单）而不是黑名单式 Contains：
//   · 换成 `userMemory: $('#fUserMemory').value` 的直接拷贝 —— 编译、请求、回显全都没问题，
//     只是从此这个 worker 带着一份与默认相同但独立成文的副本，全局默认再怎么改都不动它；
//   · 第二参数写串了键（clientConfig 拿 userMemory 比）—— 于是「与客户配置一致」永远判不成立，
//     每一次保存都把全文写进列里，同一条冻结副本的老问题。
func TestStaticWorkerSaveRoutesEveryMemoryFieldThroughOverride(t *testing.T) {
	app := readStatic(t, "app.js")
	save := jsFn(t, app, "function saveWorker() {")

	want := map[string]string{"userMemory": "fUserMemory", "clientConfig": "fClientConfig"}
	re := regexp.MustCompile(`(?m)^ *([A-Za-z]+): overrideText\(\$\('#([A-Za-z]+)'\)\.value, \(S\.workerDefaults \|\| \{\}\)\.([A-Za-z]+)\)`)
	got := map[string]string{}
	for _, m := range re.FindAllStringSubmatch(save, -1) {
		if m[2] != domIDFor(m[1]) {
			t.Fatalf("%s 读的是 #%s：DOM 控件与 payload 键不同名，继承判据接错了输入框", m[1], m[2])
		}
		if m[3] != m[1] {
			t.Fatalf("%s 与全局默认里的 %s 比较：键串了位，这一栏永远判为「不一致」，于是每次都存整份冻结副本", m[1], m[3])
		}
		got[m[1]] = m[2]
	}
	if len(got) != len(want) {
		t.Fatalf("继承链上的字段是 %v，应为 %v：新增一栏记忆类字段必须同时出现在这里、overrideText 调用与后端列上", got, want)
	}
	for k, id := range want {
		if got[k] != id {
			t.Fatalf("字段 %s 的输入框是 #%s，实际 %v", k, id, got)
		}
	}
	// 直接拷贝的旧写法不许复活（它只少一个函数调用，其余一模一样，是最省事的一次回归）。
	if strings.Contains(save, "userMemory: $('#fUserMemory').value") {
		t.Fatal("saveWorker 把 #fUserMemory 原样发给后端：绕开 overrideText 就绕开了「一致则留空」")
	}
}

// TestStaticPrefillWorkerValueWinsOverGlobal 回填的方向：worker 自有值优先，空才落全局默认。
//
// 方向反了（`wd.userMemory || w.userMemory`）在功能测试里极难发现：默认值为空时行为完全一样，
// 只有「全局默认非空 + worker 也填了自己的记忆」这一格才会露出——而那一格的表现是
// 用户改的记忆每次打开弹窗都被覆盖回全局默认，保存却成功。整行钉，是因为这两个操作数互换
// 在语法上同样合法。
func TestStaticPrefillWorkerValueWinsOverGlobal(t *testing.T) {
	app := readStatic(t, "app.js")
	modal := jsFn(t, app, "function openWorkerModal(w) {")
	if !strings.Contains(modal, "var wd = (S.workerDefaults || {});") {
		t.Fatal("openWorkerModal 不再从 S.workerDefaults 取基座：回填的参照物与保存时的比较对象不再是同一份")
	}
	for _, want := range []string{
		"$('#fUserMemory').value = (w && (w.userMemory || w.user_memory)) ? (w.userMemory || w.user_memory) : (wd.userMemory || '');",
		"$('#fClientConfig').value = (w && (w.clientConfig || w.client_config)) ? (w.clientConfig || w.client_config) : (wd.clientConfig || '');",
	} {
		if !strings.Contains(modal, want) {
			t.Fatalf("回填缺整行 %q：worker 自有值必须优先于全局默认", want)
		}
	}
	// 两种拼写都得读：Go 的 ToJSON 同时 Put 了 camel 与 snake 两个键，读一侧就等于只兼容一半历史数据。
	for _, pair := range [][2]string{{"w.userMemory", "w.user_memory"}, {"w.clientConfig", "w.client_config"}} {
		if !strings.Contains(modal, pair[0]) || !strings.Contains(modal, pair[1]) {
			t.Fatalf("回填只读 %v：另一种键名写法的存量 worker 会被当成「未填」而回落全局默认", pair)
		}
	}
}

// TestStaticGlobalDefaultsPanelRoundTripsTheSameKeys 「基础信息维护」里那一份全局默认：读、写、规范化三处键名同源。
//
// Go 侧补键的名单与 JS 侧补键的名单是两份代码（一个在 config/aimgmt.go，一个在 app.js），它们对不上时的
// 失效是静默的：前端 normalize 把缺的键填成 ''，下一次保存就把服务端那一份**清空**，而且回显一切正常
// （清空后的空串正是它自己填进去的值）。所以这里做集合相等对账，不是 Contains。
func TestStaticGlobalDefaultsPanelRoundTripsTheSameKeys(t *testing.T) {
	app := readStatic(t, "app.js")
	load := jsFn(t, app, "function loadGlobalConfig() {")
	panel := jsFn(t, app, "function openGlobalConfigModal() {")
	save := jsFn(t, app, "function saveGlobalConfig() {")
	norm := jsFn(t, app, "function normalizeWorkerDefaults(o) {")

	if !strings.Contains(load, "S.workerDefaults = normalizeWorkerDefaults(d.values && d.values.workerDefaults);") {
		t.Fatal("loadGlobalConfig 不再规范化服务端回包：S.workerDefaults 可能是 undefined，继承比较的那一侧变成空")
	}
	if !strings.Contains(panel, "var wd = normalizeWorkerDefaults(d.values && d.values.workerDefaults);") {
		t.Fatal("全局默认面板不再从服务端回包规范化：面板预填与运行期读的 WorkerDefaults 分家")
	}

	// #gUserMemory / #gClientConfig 一读一写，键名必须与规范化后的对象同名。
	for _, f := range []struct{ id, key string }{{"gUserMemory", "userMemory"}, {"gClientConfig", "clientConfig"}} {
		write := "$('#" + f.id + "').value = wd." + f.key + " || '';"
		readBack := f.key + ": $('#" + f.id + "').value,"
		if !strings.Contains(panel, write) {
			t.Fatalf("面板预填缺 %q：这一栏每次打开都是空的，保存一次即抹掉服务端已有的默认记忆", write)
		}
		if !strings.Contains(save, readBack) {
			t.Fatalf("saveGlobalConfig 的 workerDefaults 里缺 %q：面板上改了这一栏但没发给后端", readBack)
		}
		if !strings.Contains(norm, f.key+": o."+f.key+" || '',") {
			t.Fatalf("normalizeWorkerDefaults 没补 %s 键：服务端回包缺这一键时前端把它当 undefined，继承比较与预填同时失去参照", f.key)
		}
	}
	if !strings.Contains(save, "body.workerDefaults = {") {
		t.Fatal(`saveGlobalConfig 不再发出 workerDefaults 那一节：全局默认面板整块变成只读`)
	}

	// 两侧补键名单逐字对账（顺序也要求一致：两份名单本来就是同一批字段各抄一遍）。
	jsKeys := literalKeys(t, norm, `^ *([A-Za-z]+): o\.[A-Za-z]+ \|\| '',`)
	goSrc := readGo(t, "../config/aimgmt.go")
	goBody := goFuncBody(t, goSrc, "func normalizeWorkerDefaults(raw string) jsonx.Object {")
	goKeys := quotedIn(t, goBody, `range \[\]string\{([^}]*)\}`)
	if strings.Join(jsKeys, ",") != strings.Join(goKeys, ",") {
		t.Fatalf("两侧补键名单不同源：JS %v vs Go %v —— 名单不一致时前端会把服务端那一份里前端不认识的键清空", jsKeys, goKeys)
	}
	if len(jsKeys) < 3 {
		t.Fatalf("只认出 %d 个默认键（下限闸 3）：写法漂移，这条对账已失去抓手", len(jsKeys))
	}

	// 服务端接收侧：patch 里的键名必须与前端发出的那条一致，否则整包被静默丢弃。
	if !strings.Contains(goSrc, `if patch.Has("workerDefaults")`) {
		t.Fatal(`aimgmt.go 不再认 patch 里的 "workerDefaults"：全局默认面板保存后什么也不会变`)
	}
	if n := strings.Count(goSrc, `c.props.get("ai.worker.defaults")`); n < 2 {
		t.Fatalf(`aimgmt.go 里 "ai.worker.defaults" 只读 %d 次（应≥2：WorkerDefaults 与 UpdateConfig 各一次）：两者基座分家`, n)
	}
}

// literalKeys 按声明顺序抽出正则捕获组 1（用于两侧同序对账）。
func literalKeys(t *testing.T, body, pat string) []string {
	t.Helper()
	ms := regexp.MustCompile(`(?m)` + pat).FindAllStringSubmatch(body, -1)
	out := make([]string, 0, len(ms))
	for _, m := range ms {
		out = append(out, m[1])
	}
	if len(out) == 0 {
		t.Fatalf("按 %q 在源码里一个都没抽到：写法漂移，本条对账失去抓手", pat)
	}
	return out
}

// quotedIn 抽出捕获组 1 那一串里的全部双引号字面量。
func quotedIn(t *testing.T, body, pat string) []string {
	t.Helper()
	sub := regexp.MustCompile(pat).FindStringSubmatch(body)
	if sub == nil {
		t.Fatalf("按 %q 没抽到那段：写法漂移，本条对账失去抓手", pat)
	}
	out := make([]string, 0, 4)
	for _, m := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(sub[1], -1) {
		out = append(out, m[1])
	}
	return out
}

// TestStaticGoResolvesInheritanceAndInjects 运行期那一半：取值顺序 + 真的进了请求 + 键名跨语言对齐。
//
// 四条各钉一件事：
//   · 顺序：worker 自有值必须**先于**全局默认（先读 WorkerDefaults 的话，worker 记忆被全局盖住，
//     而界面预填是 worker 优先 —— 两处口径分叉，用户看到的与模型收到的不是同一份）；
//   · 执法点：resolveUserMemory 的产物必须喂进 userMemoryBlock，且那一块受 ContextUserMemoryEnabled 管；
//     只定义不接线＝「有列、有 CRUD、没有读者」，正是阶段1 要根治的那件事本身；
//   · 键名：JS 回填读的那两种拼写（userMemory / user_memory）都得由 ToJSON Put 出来；
//   · 文档指针：resolveUserMemory 的注释点名了那个分片文件，文件改名/拆分后注释会指空处。
func TestStaticGoResolvesInheritanceAndInjects(t *testing.T) {
	resolve, inject, crud, entity := memoryChainGo(t)

	wIdx := strings.Index(resolve, `strings.TrimSpace(w.UserMemory) != ""`)
	gIdx := strings.Index(resolve, `c.WorkerDefaults()`)
	if wIdx < 0 || gIdx < 0 {
		t.Fatalf("resolveUserMemory 认不出两级来源（worker=%d global=%d）：读取端被改名，本围栏失去抓手", wIdx, gIdx)
	}
	if wIdx > gIdx {
		t.Fatal("resolveUserMemory 先读全局默认再读 worker 自有值：worker 自己的记忆会被全局默认盖住")
	}
	if !strings.Contains(resolve, `wd.Str("userMemory")`) {
		t.Fatal(`resolveUserMemory 不再读 WorkerDefaults 里的 "userMemory"：前端面板写的和运行期读的不是同一个键`)
	}

	if !strings.Contains(inject, "umOn := c.ContextUserMemoryEnabled()") {
		t.Fatal("buildMemoryMessages 不再有用户记忆开关读数：那一栏的常驻注入开关变成摆设")
	}
	if !strings.Contains(inject, "userMemoryBlock(resolveUserMemory(c, w))") {
		t.Fatal("resolveUserMemory 的产物没有喂进 userMemoryBlock：这一栏存得下来但不起作用")
	}
	if !strings.Contains(inject, "if umOn {") {
		t.Fatal("注入点不再受 umOn 保护：关不掉的那一块不叫开关")
	}

	// 键名跨语言对账：JS 回填读 w.userMemory / w.user_memory，两者都必须是 ToJSON 真 Put 出去的键。
	modal := jsFn(t, readStatic(t, "app.js"), "function openWorkerModal(w) {")
	reads := map[string]bool{}
	for _, m := range regexp.MustCompile(`\bw\.([A-Za-z_]+)`).FindAllStringSubmatch(modal, -1) {
		if isMemoryColumnKey(m[1]) {
			reads[m[1]] = true
		}
	}
	if len(reads) != 4 {
		t.Fatalf("回填一共只认出 %d 个记忆类键名（应为 4：两种拼写 × 两栏）：%v", len(reads), reads)
	}
	for key := range reads {
		if !regexp.MustCompile(`o\.Put\("` + key + `", w\.(UserMemory|ClientConfig)\)`).MatchString(entity) {
			t.Fatalf(`回填读了 w.%s，但 dao/services 的 ToJSON 不 Put 这个键：该写法的历史 worker 会被当成「未填」而回落全局默认`, key)
		}
	}
	// 保存方向：两个写入口（POST 新建、PUT 修改）都得同时认 camel 与 snake 两种请求键。
	// 按函数体判而不是按整份文件判：两处调用点各写一半时全文 Contains 照样绿，
	// 而漏掉的那一条入口是真会静默丢值（变异 N15 实测就是这么躲过上一版判据的）。
	for _, f := range []struct{ name, body string }{
		{"create", goFuncBody(t, crud, "func (h *WorkerCrudHandler) create(")},
		{"update", goFuncBody(t, crud, "func (h *WorkerCrudHandler) update(")},
	} {
		for _, want := range []string{`c.Str("userMemory", "user_memory")`, `c.Str("clientConfig", "client_config")`} {
			if !strings.Contains(f.body, want) {
				t.Fatalf("%s 缺 %s：前端换一种键名写法，这条入口就静默丢掉这一栏", f.name, want)
			}
		}
	}
	// PUT 的「这次到底改没改」判据必须与取值用同一批键名：只查 camel 时，snake 写法的请求
	// 走进 has()==false 那一支，回包 200、值原封不动——最难查的那种「保存成功」。
	updateFn := goFuncBody(t, crud, "func (h *WorkerCrudHandler) update(")
	for _, want := range []string{`has(b, "userMemory", "user_memory")`, `has(b, "clientConfig", "client_config")`} {
		if !strings.Contains(updateFn, want) {
			t.Fatalf("update 缺 %s：存在性判据与取值判据键名不同源，另一种写法会被判成「没要改」", want)
		}
	}

	// 注释里点名的分片必须还在（docs 指向空处＝下一个改这一层的人按图索骥找不到东西）。
	for _, m := range regexp.MustCompile(`static/split/app\.js/[0-9A-Za-z._-]+\.js`).FindAllString(resolve, -1) {
		if _, err := fs.Stat(staticFS, m); err != nil {
			t.Fatalf("resolveUserMemory 的注释指向 %s，但嵌入资源里没有它：%v", m, err)
		}
	}
}

func isMemoryColumnKey(k string) bool {
	switch k {
	case "userMemory", "user_memory", "clientConfig", "client_config":
		return true
	}
	return false
}

// domIDFor 由 payload 键推出界面控件 id：userMemory → fUserMemory（前缀 f + 首字母大写）。
// 这条命名约定本身就是判据的一部分：写成小写前缀（fuserMemory）的话选择器落到 null，
// `.value` 抛 TypeError，整个保存按钮按下去没反应——而报错只出现在浏览器控制台。
func domIDFor(key string) string {
	if key == "" {
		return "f"
	}
	return "f" + strings.ToUpper(key[:1]) + key[1:]
}

// TestStaticNoTruncatedUnicodeEscape 中文文案的 \uXXXX 转义被截断时，页面显示的是字母残渣。
//
// 本仓库实测的来历：批量替换脚本吃掉 `\u5efa` 的反斜杠前缀，留下 `'\u521befa '`——语法完全合法
// （\u521b 是 4 位十六进制，后面三个字母只是普通字符），编译、lint、单测全过，用户看到「已创efa 张三」。
// 残渣不报错，只在那一句被弹出的那一秒被人看见。
//
// 判据取「转义紧跟小写字母」这一形状，并把已复核的合法写法列进 reviewedGluedEscapes：
// 合法写法（中文词后直接接英文单词，如「删除worker」）与残渣在语法上无法机械区分，所以给清单而不是给猜测。
// 两个方向都要闸：出现新站点＝红；清单里的站点消失了也＝红（否则清单烂在那儿，下一个读它的人以为源码里还有）。
// 阳性对照用 app.js 里 \u 转义总数下界，防止正则漂到零命中还一路绿灯。
func TestStaticNoTruncatedUnicodeEscape(t *testing.T) {
	glued := regexp.MustCompile(`\\u[0-9a-fA-F]{4}[a-z]+`)
	esc := regexp.MustCompile(`\\u[0-9a-fA-F]{4}`)
	// reviewedGluedEscapes 已逐个看过、确认是「中文后紧跟英文单词」的合法写法。
	reviewedGluedEscapes := map[string]bool{`\u9664worker`: true}

	var offenders []string
	seenReviewed := map[string]bool{}
	err := fs.WalkDir(staticFS, "static/split/app.js", func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() || !strings.HasSuffix(p, ".js") {
			return nil
		}
		b, err := fs.ReadFile(staticFS, p)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(lf(string(b)), "\n") {
			for _, m := range glued.FindAllString(line, -1) {
				if reviewedGluedEscapes[m] {
					seenReviewed[m] = true
					continue
				}
				offenders = append(offenders, p+":"+strconv.Itoa(i+1)+" "+m)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("遍历嵌入前端分片失败: %v", err)
	}
	if len(offenders) > 0 {
		t.Fatalf("发现 %d 处 \\uXXXX 转义后紧跟字母残渣（多半是批量替换吃掉了前缀）：%v", len(offenders), offenders)
	}
	for k := range reviewedGluedEscapes {
		if !seenReviewed[k] {
			t.Fatalf("复核清单里的 %s 在源码中已找不到：写法变了就删掉它或补新条目，别留僵尸", k)
		}
	}
	if n := len(esc.FindAllString(readStatic(t, "app.js"), -1)); n < 100 {
		t.Fatalf("app.js 里只剩 %d 处 \\u 转义（下界 100）：文案写法整体变了，本判据已失去抓手", n)
	}
}
