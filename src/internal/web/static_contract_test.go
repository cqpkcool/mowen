package web

// 前后端「画布元数据」契约测试。
//
// 为什么需要（与 route_dump_test.go 同一类缺口）：前端是 go:embed 进二进制的多文件 SPA，
// 后端加一种节点类型 / 分支规则类型时，前端没有任何编译期信号——只会在画布上静默失能：
//   - 调色板漏一项 → 节点建不出来；
//   - 分支规则下拉漏一项 → 打开既有节点再保存，会把这条规则**改写成别的类型**（本轮就发现
//     toolcalls 规则在旧下拉框里根本无法表达）；
//   - 轨迹标签漏一项 → 节点跑完在节点执行明细里显示成英文裸类型。
// 因此这里把权威定义直接从 Go 源码里抽出来比对，而不是在测试里再抄一份清单。

import (
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/web/webstatic"
)

// lf 把 CRLF 折成 LF。围栏一律在**读盘边界**上折，而不是把每条正则改成 `\r?\n`：
// 仓库存的是 LF，但本机 `core.autocrlf=true`，谁用 Windows 编辑器存一次就整文件翻成 CRLF，
// 而且行尾翻转**不进 `git diff`**（改前实测：工作树 578 个源文件里 196 个整文件是 CRLF，
// HEAD 里抽查 400 个一个都没有）⇒ 翻没翻看不出来，只能让判据不依赖它。
// `\r` 在 Go/JS/CSS/SQL 里不承载语义，折它不削弱任何一条断言的判别力。
func lf(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }

// readStatic 读嵌入的前端文件（测试工作目录 = 本包目录）。
// 走 webstatic.Read 而非直接读 embed：文件被拆成 static/split/<name>/ 分片时，这里拿到的
// 仍是浏览器会拿到的同一份拼接结果，契约测试因此不必跟着文件结构改。
func readStatic(t *testing.T, name string) string {
	t.Helper()
	b, err := webstatic.Read(staticFS, "static/"+name)
	if err != nil {
		t.Fatalf("读取 static/%s 失败：%v", name, err)
	}
	return lf(string(b))
}

// readGo 读同模块其它包的源码（权威定义所在处）。
func readGo(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(rel)
	if err != nil {
		t.Fatalf("读取 %s 失败：%v", rel, err)
	}
	return lf(string(b))
}

// readGoPkg 拼接一个 Go 包目录下全部非测试源码。
// 需要它是因为权威定义可能被拆到同包的多个文件里（engine.go → engine_run/engine_branch/engine_cancel）；
// 按包读而不是按文件读，符号就能在包内自由搬家，不会再打破这里的正则 pin。
func readGoPkg(t *testing.T, dir string) string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取目录 %s 失败：%v", dir, err)
	}
	var names []string
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		names = append(names, e.Name())
	}
	if len(names) == 0 {
		t.Fatalf("%s 下没有 .go 源文件", dir)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		b.WriteString(readGo(t, dir+"/"+n))
		b.WriteByte('\n')
	}
	return b.String()
}

// jsArrayStrings 抽出 `var NAME = ['a', 'b']` 里的字符串字面量。
func jsArrayStrings(t *testing.T, src, name string) []string {
	t.Helper()
	m := regexp.MustCompile(`(?s)var\s+` + regexp.QuoteMeta(name) + `\s*=\s*\[(.*?)\]`).FindStringSubmatch(src)
	if m == nil {
		t.Fatalf("前端未找到数组 %s（被改名或删除？契约测试需要一并更新）", name)
	}
	var out []string
	for _, s := range regexp.MustCompile(`'([^']*)'|"([^"]*)"`).FindAllStringSubmatch(m[1], -1) {
		if s[1] != "" {
			out = append(out, s[1])
		} else {
			out = append(out, s[2])
		}
	}
	return out
}

// goConstValues 抽出 `LoopNodeXxx = "value"` 形态常量的取值集合。
func goConstValues(t *testing.T, src, prefix string) []string {
	t.Helper()
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(prefix) + `\w*\s*=\s*"([^"]+)"`)
	var out []string
	for _, m := range re.FindAllStringSubmatch(src, -1) {
		out = append(out, m[1])
	}
	if len(out) == 0 {
		t.Fatalf("Go 源码里未抽到 %s* 常量（改名或换写法需同步本测试）", prefix)
	}
	return out
}

// matchRuleCaseTypes 抽出 matchRule 外层 switch 的规则类型集合（权威定义）。
// 只取缩进一级的 `case "x":`——嵌套在 when/op 里的分支同样写作 case，但它们不是规则类型。
func matchRuleCaseTypes(t *testing.T, src string) []string {
	t.Helper()
	body := regexp.MustCompile(`(?s)func matchRule\(.*?\n\tdefault:\n`).FindString(src)
	if body == "" {
		t.Fatal("未定位到 matchRule 函数体（签名或结构变更需同步本测试）")
	}
	var out []string
	for _, m := range regexp.MustCompile(`(?m)^\tcase "([a-z0-9]+)":`).FindAllStringSubmatch(body, -1) {
		out = append(out, m[1])
	}
	if len(out) == 0 {
		t.Fatal("matchRule 未抽到任何规则类型")
	}
	return out
}

func eqSet(t *testing.T, what string, got, want []string) {
	t.Helper()
	g, w := append([]string{}, got...), append([]string{}, want...)
	sort.Strings(g)
	sort.Strings(w)
	if !reflect.DeepEqual(g, w) {
		t.Fatalf("%s 不一致：前端=%v 后端=%v", what, g, w)
	}
}

// retiredNodeTypes 后端还留着常量、但画布上不再创建、引擎也不再执行的节点类型。
// 唯一来源是 v10 迁移摘掉的那种（见 dao/impl/migrate_v10.go）：常量得留着辨认存量数据，
// 调色板和卡片标签却必须没有它——否则用户又能在画布上拖出一个执行不了的节点。
var retiredNodeTypes = []string{"compact"}

// canvasNodeTypes 画布上真的能存在的节点类型 = 后端全部类型 - 已退役类型。
func canvasNodeTypes(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, v := range goConstValues(t, readGo(t, "../loop/dao/entities.go"), "LoopNode") {
		if !stringIn(v, retiredNodeTypes) {
			out = append(out, v)
		}
	}
	return out
}

func stringIn(s string, xs []string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// TestStaticPaletteMatchesBackendNodeTypes 调色板必须与后端可创建的节点类型一一对应（不多不少）。
// 后端新增一种节点而前端漏改时，节点在画布上根本创建不出来，且不会有任何报错。
func TestStaticPaletteMatchesBackendNodeTypes(t *testing.T) {
	want := canvasNodeTypes(t)
	got := jsArrayStrings(t, readStatic(t, "agentloop.js"), "AL_PALETTE")
	eqSet(t, "节点调色板 AL_PALETTE ↔ loopdao.LoopNode*", got, want)
	// 反方向也钉一次：退役类型一旦出现在调色板/标签里，就是「撤掉的节点又复活了」。
	for _, r := range retiredNodeTypes {
		if stringIn(r, got) {
			t.Fatalf("退役节点类型 %s 又出现在 AL_PALETTE 里", r)
		}
	}
}

// TestStaticRuleEditorCoversEngineRuleTypes 分支规则编辑器必须能表达引擎支持的全部规则类型。
// 这里抓的是最坏的一类漂移：下拉框少一项 → 用户打开既有节点点保存，那条规则被静默改写成默认类型。
func TestStaticRuleEditorCoversEngineRuleTypes(t *testing.T) {
	src := readStatic(t, "agentloop.js")
	want := matchRuleCaseTypes(t, readGoPkg(t, "../loop/services"))
	got := jsArrayStrings(t, src, "AL_RULE_TYPE_ORDER")
	eqSet(t, "规则类型下拉 AL_RULE_TYPE_ORDER ↔ engine.matchRule", got, want)

	// 每种需要「值」的规则都必须有：值字段名 + 中文标签（否则渲染出无意义的空控件）。
	for _, typ := range want {
		if typ == "always" {
			continue
		}
		if !reHas(src, `AL_RULE_VAL_ATTR\s*=\s*\{[^}]*\b`+typ+`\s*:`) {
			t.Fatalf("规则类型 %s 在前端 AL_RULE_VAL_ATTR 里没有值字段映射", typ)
		}
		if !reHas(src, `AL_RULE_TYPE_LABEL\s*=\s*\{[^}]*\b`+typ+`\s*:`) {
			t.Fatalf("规则类型 %s 在前端 AL_RULE_TYPE_LABEL 里没有中文标签", typ)
		}
	}
	// count 规则的四个统计口径与五种比较符必须与后端 countRuleTarget/op switch 对齐，
	// 否则配出来的规则在后端永不吃到（of 拼错）或直接不命中（op 拼错）。
	eqSet(t, "count 统计口径", jsObjectKeys(src, "AL_RULE_COUNT_OF"),
		[]string{"exec", "attempts", "streak", "turns"})
	eqSet(t, "count 比较符", jsObjectKeys(src, "AL_RULE_COUNT_OP"),
		[]string{"lt", "le", "gt", "ge", "eq"})
	// skip 三态：判定/E2E 规则的下拉必须有「不适用」，否则用户只能把 skip 表达成 fail → 无解修复回环。
	for _, typ := range []string{"judge", "e2e"} {
		if !reHas(src, `(?m)`+typ+`\s*:\s*\[[^\]]*'skip'`) {
			t.Fatalf("规则 %s 的候选值缺 skip（三态判定在 UI 上不可表达）", typ)
		}
	}
}

// reHas 正则命中判定。
func reHas(src, pattern string) bool { return regexp.MustCompile(pattern).MatchString(src) }

// hasJSKey 判定 JS 对象字面量里是否存在某个键（单行与多行写法都覆盖）。
//
// 键名允许带引号：类型键 word-template 有连字符，JS 里不加引号就是语法错误，而围栏若只认裸写法，
// 表现是「面板里明明有这一格，测试却说没有」——那种红会把人引去改前端，而该改的是这把尺子。
func hasJSKey(src, key string) bool { return reHas(src, `[,{]\s*'?`+regexp.QuoteMeta(key)+`'?\s*:`) }

// jsObjectKeys 抽出对象字面量 `var NAME = { a: '...', b: '...' }` 的键集合。
func jsObjectKeys(src, name string) []string {
	m := regexp.MustCompile(`(?s)var\s+` + regexp.QuoteMeta(name) + `\s*=\s*\{(.*?)\}`).FindStringSubmatch(src)
	if m == nil {
		return nil
	}
	var out []string
	for _, k := range regexp.MustCompile(`[,{]\s*([a-z]+)\s*:`).FindAllStringSubmatch("{"+m[1], -1) {
		out = append(out, k[1])
	}
	return out
}

// TestStaticNodeTypeLabelsEverywhere 每种节点类型都要在「节点卡片标签 / 弹窗描述 / 弹窗帮助 /
// 节点执行明细类型名 / 运行详情标签」五处有中文名。漏一处的表现各不相同，但都会让用户看到裸英文。
//
// 前三处属于画布编辑器，只按可创建的类型要求；退役类型（compact）如果还挂在那里，用户就能
// 拖出一个引擎不执行的节点。后两处是历史轨迹：v10 只改存量画布，不改已落库的 node_run，
// 老会话里压缩节点的记录还要能显示成中文，所以它们照旧要求全集。
func TestStaticNodeTypeLabelsEverywhere(t *testing.T) {
	types := canvasNodeTypes(t)
	all := goConstValues(t, readGo(t, "../loop/dao/entities.go"), "LoopNode")
	al := readStatic(t, "agentloop.js")
	app := readStatic(t, "app.js")
	trace := readStatic(t, "trace.js")
	appMap := jsObjectRegion(t, app, "function nodeTypeLabel(type) {\n    var map = ")
	traceMap := jsObjectRegion(t, trace, "var NODE_TYPE_LABEL = ")
	for _, typ := range types {
		if !strings.Contains(al, "t === '"+typ+"'") {
			t.Fatalf("agentloop.js alNodeLabel 缺节点类型 %s（画布卡片会显示裸类型）", typ)
		}
		for _, obj := range []string{"NODE_DESCRIPTIONS", "NODE_HELP"} {
			region := regexp.MustCompile(`(?s)var\s+` + obj + `\s*=\s*\{(.*?)\n  \};`).FindString(al)
			if region == "" {
				t.Fatalf("未定位到前端对象 %s", obj)
			}
			if !hasJSKey("{"+region, typ) {
				t.Fatalf("%s 缺节点类型 %s", obj, typ)
			}
		}
	}
	for _, typ := range all {
		if !hasJSKey(appMap, "'"+typ+"'") {
			t.Fatalf("app.js nodeTypeLabel 缺节点类型 %s", typ)
		}
		if !hasJSKey(traceMap, typ) {
			t.Fatalf("trace.js NODE_TYPE_LABEL 缺节点类型 %s", typ)
		}
	}
	for _, r := range retiredNodeTypes {
		if strings.Contains(al, "t === '"+r+"'") {
			t.Fatalf("agentloop.js alNodeLabel 仍认识退役类型 %s（独立节点已撤除，画布不该再画得出它）", r)
		}
	}
}

// jsObjectRegion 截出「以 prefix 开头的对象字面量」正文（用于把键检查限定在该对象内，
// 避免同名键在别处出现而被误判为已覆盖）。
func jsObjectRegion(t *testing.T, src, prefix string) string {
	t.Helper()
	i := strings.Index(src, prefix)
	if i < 0 {
		t.Fatalf("前端未找到对象：%s", prefix)
	}
	rest := src[i+len(prefix):]
	end := strings.Index(rest, "\n  };")
	if end < 0 {
		end = strings.Index(rest, "};")
	}
	if end < 0 {
		t.Fatalf("对象 %s 未正常闭合", prefix)
	}
	return "{" + rest[:end]
}
// TestStaticNodeCatsClosesItsOwnContainer 节点弹窗的两栏骨架必须自己关干净。
//
// 为什么单独立一条（而非靠 e2e 兜）：alNodeCatsHTML 拼出的串会被直接塞进 .modal-body，
// 后面紧跟的 .modal-foot 与它**同级**。少关一个 </div> 时 HTML 不报任何错，浏览器只是把
// foot 认作 .modal-body 的子孙 —— 弹窗从此少一行 flex，「保存」按钮在内容高的分类上
// （模型节点「配置」的压缩段：一个下拉 + 七个参数框、e2e 的工具清单、规则多的分支）被 overflow:hidden 整条裁掉。
// 这类失效没有编译期信号、也没有 API 信号，只有像素，所以在这里断言字符串层面的配平。
//
// 2026-10-21 弹窗从顶部横页签（alTabsHTML/.al-tabs）改成「全局默认配置」两栏样式
// （alNodeCatsHTML：左 .wm-cats 分类 + .col-resizer + 右 .wm-form），判据随函数一并更新：
// 函数整体 div 配平 + return 的 </div> 数 = 两个 var 声明未闭的（wm-cat-list + wm-form 共 2）
// + return 自己开的（col-resizer 那一颗，1）。
func TestStaticNodeCatsClosesItsOwnContainer(t *testing.T) {
	src := jsStripLineComments(readStatic(t, "agentloop.js"))
	body := regexp.MustCompile(`(?s)function\s+alNodeCatsHTML\s*\(tabs\)\s*\{(.*?)\n  \}`).FindStringSubmatch(src)
	if body == nil {
		t.Fatal("未定位到 agentloop.js 的 alNodeCatsHTML(tabs)（改名或换签名需同步本测试）")
	}
	fn := body[1]

	open, close := strings.Count(fn, "<div"), strings.Count(fn, "</div>")
	if open != close {
		t.Fatalf("alNodeCatsHTML 的 div 标签不配平：<div>=%d </div>=%d —— 少关的那个会让弹窗 .modal-foot 掉进 .modal-body，按钮被裁", open, close)
	}
	if open < 4 {
		t.Fatalf("alNodeCatsHTML 只数到 %d 个 <div>，结构已变（至少要有 wm-cats / wm-cat-list / wm-form 三类容器），本测试需一并更新", open)
	}

	// return 必须自己关掉 var 声明里开着没关的容器，再加上 return 自己开的那一些。
	// 口径从源码推：`var cats|panes = '...'` 声明里「<div 数 − </div> 数」就是留给 return 的未闭数
	// （cats 留 wm-cat-list 一只、panes 留 wm-form 一只），return 里 col-resizer 自带闭合不占名额。
	decls := regexp.MustCompile(`(?m)^\s*var\s+(cats|panes)\s*=\s*'([^']*)';`).FindAllStringSubmatch(fn, -1)
	if len(decls) != 2 {
		t.Fatalf("alNodeCatsHTML 的 var 声明不再是 cats/panes 两个（现有 %d 个）：判据口径失效，需重写本测试", len(decls))
	}
	unclosed := 0
	for _, d := range decls {
		unclosed += strings.Count(d[2], "<div") - strings.Count(d[2], "</div>")
	}
	ret := regexp.MustCompile(`(?m)^\s*return\s.*$`).FindString(fn)
	if ret == "" {
		t.Fatal("alNodeCatsHTML 未找到 return 语句")
	}
	wantCloses := unclosed + strings.Count(ret, "<div")
	if got := strings.Count(ret, "</div>"); got != wantCloses {
		t.Fatalf("alNodeCatsHTML 的 return 未关掉声明里开着的容器：需要 %d 个 </div>（%d 个来自未闭的 var 声明 + return 自开的 %d 个），实际 %d 个：%s",
			wantCloses, unclosed, strings.Count(ret, "<div"), got, strings.TrimSpace(ret))
	}
}

// jsFuncBody 取前端函数体：从 `header` 起，到下一个同级（4 空格缩进）`function ` 声明前为止。
// 这些画布函数都定义在弹窗工厂内部的同一层缩进上，所以「下一个同级 function」就是它的右边界。
// 定位不到 header 直接 t.Fatal —— 改名必须让本围栏红，不能静默放行。
func jsFuncBody(t *testing.T, src, header string) string {
	t.Helper()
	i := strings.Index(src, header)
	if i < 0 {
		t.Fatalf("未定位到前端函数 %q（改名或换签名需同步本测试）", header)
	}
	rest := src[i+len(header):]
	if j := strings.Index(rest, "\n    function "); j >= 0 {
		return src[i : i+len(header)+j]
	}
	return rest
}

// TestStaticEdgeOverlapDetectionWired 压线判定的承重点必须还在。四条各打一枪（变异验证见注释）：
//  1. renderEdges 每次重画连线都调用 markEdgeOverlaps(geo)，但**拖拽期间跳过**（`if (!cv.drag)`）——
//     它按节点数逐个 querySelector，放进 mousemove 就是「节点数 × 拖动步数」次查找（J⑤）。
//     把守卫删掉 ⇒ 回到逐帧全量检测；把调用整条删掉 ⇒ 描边永不更新。两种都要红。
//  2. 松手时必须用最后一次几何补算一遍（markEdgeOverlaps(_cvGeo)），且排在刷侧栏之前 ——
//     顺序反了侧栏显示的是旧结论。这条同时堵死「为了不逐帧跑而把检测整个删掉」：
//     e2e 侧配套断言「松手后节点查找数 ∈ [节点数, 2×节点数+4]」，删掉就是 0 次、必红。
//  3. markEdgeOverlaps 内部保留「边的自身端点跳过」—— 拿掉它，每条边的两端都会为自己参与的
//     那条线告警（连线本来就接在它的端口上），告警立刻沦为噪声。
//  4. 拖动过程中卡片元素只查一次（按下时缓存进 base、onMove 用 b.el）—— 回到每帧查一遍
//     就等于把 1 省下的开销吃回去一半，所以也要钉住。
//
// 1/3/4 与原有的两处由 e2e 套件 canvas_edge_overlap 的变异体验证过：注掉 1 → 8 项红；废掉 2 → 4 项红。
// 工作量侧的红绿由 e2e/run_ui_budget.sh（G 场景）钉。
func TestStaticEdgeOverlapDetectionWired(t *testing.T) {
	src := jsStripLineComments(readStatic(t, "agentloop.js"))

	edges := jsFuncBody(t, src, "function renderEdges() {")
	if !strings.Contains(edges, "markEdgeOverlaps(geo)") {
		t.Fatal("renderEdges 不再调用 markEdgeOverlaps(geo)：压线描边不会随画布重画更新")
	}
	if regexp.MustCompile(`if\s*\(\s*!cv\.drag\s*\)\s*markEdgeOverlaps\(geo\)`).FindString(edges) == "" {
		t.Fatal("renderEdges 的压线检测不再按拖拽状态跳过：每次 mousemove 都会逐节点查 DOM（J⑤ 的卡顿回来了）")
	}
	if !strings.Contains(edges, "_cvGeo = geo") {
		t.Fatal("renderEdges 不再缓存几何：松手后无从补算压线（_cvGeo 这条链断了）")
	}

	up := jsFuncBody(t, src, "function onUp() {")
	calc := strings.Index(up, "markEdgeOverlaps(_cvGeo)")
	side := strings.Index(up, "updateSide()")
	if calc < 0 {
		t.Fatal("onUp 不再补做压线检测：拖拽期间被跳过的判定再也没人补，描边会停在拖动前的结论")
	}
	if side >= 0 && calc > side {
		t.Fatalf("onUp 里 markEdgeOverlaps(_cvGeo) 排在 updateSide() 之后（%d>%d）：侧栏会显示拖动前的旧结论", calc, side)
	}

	drag := jsFuncBody(t, src, "function startNodeDrag(nid, e) {")
	if !strings.Contains(drag, "el: world.querySelector(") {
		t.Fatal("startNodeDrag 不再缓存被拖卡片元素：onMove 会退化成每帧一次 querySelector")
	}
	move := jsFuncBody(t, src, "function onMove(e) {")
	if strings.Contains(move, "querySelector('.rf-cnode[data-nid=") {
		t.Fatal("onMove 里出现了逐帧的卡片 querySelector：拖 30 步就查 30 次，J⑤ 白修了")
	}
	if !strings.Contains(move, "b.el") {
		t.Fatal("onMove 不再使用按下时缓存的卡片引用 b.el")
	}

	hit := jsFuncBody(t, src, "function markEdgeOverlaps(geo) {")
	if regexp.MustCompile(`if\s*\(\s*g\.from === n\.id \|\| g\.to === n\.id\s*\)\s*continue`).FindString(hit) == "" {
		t.Fatal(`markEdgeOverlaps 丢掉了「边自己的两端 continue」：连线本来就接在端点卡片上，端点会被成片误报`)
	}
	// 采样必须与绘制共用同一套控制点，否则「判压线」和「画出来的线」是两条曲线。
	if !strings.Contains(hit, "RF_CV_ONEDGE_INSET") {
		t.Fatal("markEdgeOverlaps 不再使用 RF_CV_ONEDGE_INSET：擦边角即告警的过敏判定回来了")
	}
	if !strings.Contains(edges, "edgeSamples(") {
		t.Fatal("renderEdges 不再用 edgeSamples 采样：压线判定与绘制的线形会漂移")
	}
}

// TestStaticEdgeMidpointPaintsTransparent 连线中点上的那两样东西都不许填实色：
// ✕ 删除钮的底盘（JS 里那枚 circle）与分支出边标签的底板（CSS 的 .rf-cv-edge-label-bg）。
// 两者画在**同一个中点**上，实心填色会把连线拦腰截断，标签底板还会把 ✕ 整个盖在底下
// （2026-10-05 用户按截图裁定「背景改成透明」）。
//
// 判据各取那一枚元素自己的属性表，不往整段函数体里扫 `fill: 'none'`：✕ 的两笔本来就填 none，
// 扫整段会让「圆盘换回实心」这一刀照样绿。
func TestStaticEdgeMidpointPaintsTransparent(t *testing.T) {
	edges := jsFuncBody(t, jsStripLineComments(readStatic(t, "agentloop.js")), "function renderEdges() {")
	badge := regexp.MustCompile(`svgNode\('circle', \{ r: 10[^\n]*\}\)`).FindString(edges)
	if badge == "" {
		t.Fatal("renderEdges 里找不到 ✕ 徽章那枚 circle（r: 10）：徽章形状改了要同步本判据")
	}
	if !strings.Contains(badge, "fill: 'none'") {
		t.Fatal("✕ 徽章底盘不再是透明的（fill: 'none'）：实心圆盘会截断连线")
	}
	if bg := cssRule(t, ".rf-cv-edge-label-bg"); !strings.Contains(bg, "fill: transparent") {
		t.Fatal(".rf-cv-edge-label-bg 不再是透明的：标签底板会把连线和同位置那枚 ✕ 一起盖掉")
	}
}

// TestStaticEdgeDeleteBadgeAvoidsLabel ✕ 徽章要让开分支标签芯片，且让开之后仍然点得着。
//
// 两者原本都落在 (midX, midY)，芯片在可见层里后画、盖在徽章之上 ⇒ 悬停时根本看不见那枚 ✕
// （2026-10-05 裁定「把 X 的位置也一起修了」）。挪位置带来一个新的静默面：可见徽章画在
// translate(xgX,xgY)，命中圆却是另一处 cx/cy——挪其一忘其二就变成「看得见点不着」，
// 而 hover 态由命中层触发，用户连徽章都看不到，等于整枚删除钮失效且没有任何报错。
// 所以这里钉四条：
//  1. 徽章与命中圆引用同一对坐标变量（位置只有一个出处）；
//  2. 命中圆不许再钉回几何中点；
//  3. 退让量取自芯片宽度、并按边长夹住（短边不能把徽章推到源卡片上）；
//  4. 芯片宽度 lblW 是标签底板与退让量共同的出处——alBranchEdgeLabel 在 renderEdges 里只许调一次，
//     两处各算各的会让「避让的宽度」和「画出来的宽度」分叉。
func TestStaticEdgeDeleteBadgeAvoidsLabel(t *testing.T) {
	edges := jsFuncBody(t, jsStripLineComments(readStatic(t, "agentloop.js")), "function renderEdges() {")

	if !strings.Contains(edges, "translate(' + xgX + ',' + xgY + ')") {
		t.Fatal("✕ 徽章不再按 xgX/xgY 定位：避让分支标签的那次挪位被改掉了")
	}
	if !strings.Contains(edges, "cx: xgX, cy: xgY") {
		t.Fatal("✕ 的命中圆没跟着徽章挪位：徽章画在芯片外、能点中的还在中点，删除钮等于失效")
	}
	if strings.Contains(edges, "cx: midX") {
		t.Fatal("命中圆还钉在几何中点 midX 上：与徽章的 xgX 是两个点")
	}
	if !strings.Contains(edges, "lblW / 2 + 14") {
		t.Fatal("退让量不再由芯片宽度推出：徽章与标签会重新叠回同一个点上")
	}
	if !strings.Contains(edges, "Math.min(lblW / 2 + 14, len * 0.28)") {
		t.Fatal("退让量不再按边长夹住：短边的徽章会被推到源卡片上")
	}
	if n := len(regexp.MustCompile(`alBranchEdgeLabel\(`).FindAllString(edges, -1)); n != 1 {
		t.Fatalf("renderEdges 里 alBranchEdgeLabel 被调用 %d 次（只许 1 次）：避让宽度与芯片宽度会分叉", n)
	}
	if !strings.Contains(edges, "rect.setAttribute('width', lblW)") {
		t.Fatal("标签底板宽度不再用 lblW：芯片实际画多宽和徽章让开多宽成了两个数")
	}
}

// goPutKeysAt 取某个 Go 函数体里所有顶层 `o.Put("key"` 的键名（定位失败即 Fatal）。
// 只认顶层对象 o：内层 `item.Put(...)` 是子对象（artifactCalls 的元素）的键，另行断言。
func goPutKeysAt(t *testing.T, src, header string) []string {
	t.Helper()
	i := strings.Index(src, header)
	if i < 0 {
		t.Fatalf("未定位到 Go 函数 %q（改名或换写法需同步本测试）", header)
	}
	rest := src[i:]
	j := strings.Index(rest, "\n}")
	if j < 0 {
		t.Fatalf("%q 之后未找到函数结尾", header)
	}
	var out []string
	for _, m := range regexp.MustCompile(`(?m)^\s*o\.Put\("([^"]+)"`).FindAllStringSubmatch(rest[:j], -1) {
		out = append(out, m[1])
	}
	if len(out) == 0 {
		t.Fatalf("%q 函数体里没有任何 o.Put(\"key\", …)：落库结构已变，本测试需一并更新", header)
	}
	return out
}

// TestStaticE2EDetailKeysMatchRecord 详情面板的 E2E 小节只能读 e2e 节点真落库的键。
//
// 背景（缺陷③）：e2e 节点此前从不写 RequestJSON / ResponseJSON，而 app.js 早已按
// responseJson.content、responseJson.toolCalls 渲染——两侧「格式都对」却对不上号，
// 面板里「提交给 LLM 的请求 / LLM 返回结果 / 工具执行结果」三节恒空，
// 用户据此判定「E2E 节点没调用工具」。这条围栏把两侧的键名双向钉死：
//   - 后端 Put 出来的键必须有人在界面上读（否则等于白落库）；
//   - 前端读的键必须有人在后端写（否则面板永远空白，且不会有任何报错）。
func TestStaticE2EDetailKeysMatchRecord(t *testing.T) {
	node := readGo(t, "../loop/nodes/e2e.go")
	app := readStatic(t, "app.js")

	written := map[string]bool{}
	for _, hdr := range []string{"func recordE2EResponse(", "func recordE2EGate("} {
		for _, k := range goPutKeysAt(t, node, hdr) {
			written[k] = true
		}
	}
	for _, k := range []string{"artifacts", "artifactCalls", "specWritten", "specPath", "iteration", "maxIterations", "skippedBeforeModel", "skipReason"} {
		if !written[k] {
			t.Fatalf("e2e.go 不再往 ResponseJSON 写 %q：详情面板对应的 E2E 信息会静默消失", k)
		}
	}
	for k := range written {
		if !strings.Contains(app, "e2eResp."+k) {
			t.Fatalf("e2e.go 落了 %q 但 app.js 不读它：数据进了库、用户看不见", k)
		}
	}
	// artifactCalls 的元素是子对象（顶层扫描刻意不含它），两个键同样必须两侧对得上：
	// 后端 item.Put("name"/"paths") ⇔ 前端 t.name / t.paths。
	for _, pair := range [][2]string{{`item.Put("name"`, "t.name"}, {`item.Put("paths"`, "t.paths"}} {
		if !strings.Contains(node, pair[0]) {
			t.Fatalf("e2e.go 不再写子对象键 %s：工具调用条目会显示成 unknown / 无路径", pair[0])
		}
		if !strings.Contains(app, pair[1]) {
			t.Fatalf("app.js 不再读 %s：后端落的工具调用条目在界面上不可见", pair[1])
		}
	}

	sec := regexp.MustCompile(`(?s)if \(nodeType === 'e2e'\) \{.*?\n      \}`).FindString(app)
	if sec == "" {
		t.Fatal("未定位到 app.js 的 e2e 小节（nodeType 判断改名需同步本测试）")
	}
	// ChatResponse.ToJSON 自带的键（非本节点显式 Put）。
	fromModel := map[string]bool{"content": true, "reasoning": true, "toolCalls": true, "finishReason": true, "usage": true}
	refs := 0
	for _, m := range regexp.MustCompile(`e2eResp\.([A-Za-z_][A-Za-z0-9_]*)`).FindAllStringSubmatch(sec, -1) {
		k := m[1]
		refs++
		if written[k] || fromModel[k] {
			continue
		}
		t.Fatalf("app.js 读了 responseJson.%s，但 e2e 节点从不写它：该节会恒空", k)
	}
	if refs < 8 {
		t.Fatalf("app.js 的 e2e 小节只读了 %d 个 responseJson 键，明显缺失（产物清单/工具调用/spec 都应可见）", refs)
	}

	// 「评估请求 / 响应」小节必须**按内容**判空，而不是按「responseJson 非空」判。
	// 三条早退闸门也会写 responseJson（skippedBeforeModel / skipReason / artifacts），
	// 按非空判 ⇒ 闸门路径挂出一个标题声称「问过模型」、正文却全空的小节
	// （e2e_detail_panel 套件的 D5 在真浏览器里就是这样抓到的）。
	// 上面的键名双向比对抓不到这种失效（content 本就在模型回包白名单里），故直接钉守卫式。
	if !strings.Contains(sec, "if (e2eReqMsgs.length || e2eResp.content) {") {
		t.Fatal("app.js 的「模型请求 / 响应」小节不再按「请求消息数 || 模型 content」判空：会挂出声称问过模型、内容全空的空小节")
	}
	if !strings.Contains(sec, "var e2eReqMsgs = (e2eReq.messages && e2eReq.messages.length) ? e2eReq.messages : [];") {
		t.Fatal("app.js 里 e2eReqMsgs 的取值式变了：它与守卫式同承重，改一处必须同步改本断言")
	}
	// 小节标题不得再声称「独立 eval 会话」：2026-09-22 拆掉节点内循环后，ask 阶段走的是**主会话**，
	// 工具调用交画布 [执行工具] 节点执行。judge/validate 节点仍用 eval 会话，所以只禁 e2e 这一段。
	// 这类失效键名比对抓不到——标题是纯文案，却直接决定用户怎么看「E2E 到底测了什么」。
	if strings.Contains(sec, "eval 会话") {
		t.Fatal("app.js 的 e2e 小节标题又声称「独立 eval 会话」：e2e 节点现在走主会话单次调用，工具由画布执行")
	}

	// 落库链路本身：Execute 里必须真的调用两个记录函数，且请求侧靠 lastRequestExposer 探测。
	for _, call := range []string{"recordE2EResponse(ctx", "recordE2ERequest(ctx", "recordE2EGate(ctx"} {
		if !strings.Contains(node, call) {
			t.Fatalf("e2e.go 不再调用 %s：落库链路断开，面板回到恒空状态", call)
		}
	}
	if !strings.Contains(node, "lastRequestExposer") {
		t.Fatal("recordE2ERequest 不再通过 lastRequestExposer 取请求：RequestJSON 会退化成空")
	}
}

// TestStaticRouteDecisionKeysMatchEngine 「路由决策」小节只能读引擎真落库的键。
//
// 背景（2026-09-23）：用户贴截图问「分支节点是否有调用模型来做判断，若是节点缺少提交信息模型参数等」。
// 分支节点压根不调模型（BranchExecutor 只透传），但面板既没自证、又空着一块，于是被读成数据丢了；
// 同时「走向」把节点 ID 当类型喂给 nodeTypeLabel，渲染成「ln-xxxx节点（ln-xxxx）」。
// 这条围栏把三件事钉死：引擎写的键必须有人在界面上读、界面读的键必须有人写、
// 且那两个已修的失效形态（裸 ID 当类型名、`e2e.pass=<bool>` 把不适用说成通过）不得复活。
func TestStaticRouteDecisionKeysMatchEngine(t *testing.T) {
	branch := readGo(t, "../loop/services/engine_branch.go")
	run := readGo(t, "../loop/services/engine_run.go")
	app := readStatic(t, "app.js")

	start := strings.Index(app, "if (nodeType === 'branch' || nodeType === 'intent')")
	end := strings.Index(app[start:], "body.appendChild(decSec);")
	if start < 0 || end < 0 {
		t.Fatal("未定位到 app.js 的分支/意图「路由决策」小节（改名需同步本测试）")
	}
	sec := app[start : start+end]

	// ① 引擎落库的键 ⇔ 前端读取，逐一对应。
	for _, k := range []string{"noModel", "nextName", "nextType"} {
		if !strings.Contains(run, `Put("`+k+`"`) {
			t.Fatalf("engine_run.go 不再写 %s：路由决策对应的信息会消失", k)
		}
		if !strings.Contains(sec, "dec."+k) && !strings.Contains(app, "o."+k) {
			t.Fatalf("app.js 不读 %s：该键白落库了", k)
		}
	}
	for _, pair := range [][2]string{
		{`o.Put("rules", list)`, "dec.rules"},
		{`o.Put("signals", ruleEnvSignals(env))`, "dec.signals"},
		{`row.Put("toName"`, "o.toName"},
		{`row.Put("toType"`, "o.toType"},
		{`row.Put("state", state)`, "r.state"},
		{`s.Put("toolCalls"`, "sig.toolCalls"},
		{`s.Put("outputChars"`, "sig.outputChars"},
		{`s.Put("planRemaining"`, "sig.planRemaining"},
		{`j.Put("verdict"`, "sj.verdict"},
		{`j.Put("skipReason"`, "sj.skipReason"},
		{`j.Put("issues"`, "sj.issues"},
		{`j.Put("intent"`, "sj.intent"},
	} {
		if !strings.Contains(branch, pair[0]) {
			t.Fatalf("engine_branch.go 不再写 %s：面板对应字段会空", pair[0])
		}
		if !strings.Contains(app, pair[1]) {
			t.Fatalf("app.js 不再读 %s：引擎落的决策依据在界面上不可见", pair[1])
		}
	}

	// ② 求值状态是两侧约定的枚举，少一侧就有人读到「?」。
	for _, s := range []string{"hit", "miss", "unreached"} {
		if !strings.Contains(branch, `"`+s+`"`) {
			t.Fatalf("engine_branch.go 不再产出求值状态 %q", s)
		}
		if !strings.Contains(app, `'`+s+`'`) {
			t.Fatalf("app.js routeRuleStateText 不认 %q：规则行会显示成问号", s)
		}
	}

	// ③ 两个已修的失效形态不得复活。
	if strings.Contains(sec, "nodeTypeLabel(dec.nextNode)") {
		t.Fatal("app.js 又把节点 ID 当类型喂给 nodeTypeLabel：走向会渲染成「ln-xxxx节点（ln-xxxx）」")
	}
	for _, bad := range []string{`"e2e.pass="`, `"judge.pass="`} {
		if strings.Contains(branch, bad) {
			t.Fatalf("engine_branch.go 的理由又退回裸布尔串 %s：skipped 会被读成「测试通过」", bad)
		}
	}
	// 分支节点不调模型这件事必须由界面自己说出来（空着会被读成数据丢了）。
	if !strings.Contains(sec, "不调用模型") {
		t.Fatal("app.js 的分支小节不再自证「不调用模型」：用户会继续找不存在的提交信息/模型参数")
	}
	// 三态文案与判定徽章同源：verdictLabel 的三个词必须在界面上有对应表达。
	for _, w := range []string{"不适用", "通过", "不通过"} {
		if !strings.Contains(branch, `"`+w+`"`) || !strings.Contains(app, w) {
			t.Fatalf("三态文案 %q 两侧对不上（verdictLabel ⇔ 判定徽章）", w)
		}
	}
}
