package web

// 节点输入/输出接口这一族的静态契约围栏（2026-10-17）。
//
// 这一族的成立方式是「一份判据，三个读者」：判据与全部中文文案只住在
// src/internal/loop/dao/node_iface.go，前端只做查表——拖线（validateEdge）、
// 常驻右栏的「节点」名单（sidePalItem）、节点弹窗的「接口」页签、侧栏的存量诊断，
// 四格读的都是同一份 15×15 矩阵。所以本围栏盯的三类失效都不是「功能没写」，
// 而是「写了一份第二出处」或「接线断在中间」：
//   - 前端自己再判一次 `type === 'end'` → 页签说的和实际拦的开始分叉，而两边各自都「有测试」；
//   - 接口页签注册了却没随类型重画 / 清单到货前没人补画 → 用户永远停在「未加载」；
//   - dao 的 label 与画布卡片上的称呼分叉 → 拒绝理由点名了一枚画布上根本不存在的节点名。
// 逐条都用「函数体正文」而不是全文 Contains：全文里到处是同名串，Contains 会在
// 判据被整块删掉时仍然绿（同仓其他围栏的教训）。

import (
	"regexp"
	"strings"
	"testing"
)

// bundleRegion 截出一个函数体（含函数头），把后续检查限定在该函数内。
// indent 传该函数所在层的缩进宽度：agentloop.js 里弹窗闭包内的函数缩进 4，
// IIFE 顶层的函数缩进 2，终止串因此分别是 "\n    }" 与 "\n  }"。
// 定位不到就 Fatal：宁可围栏红，也不要「正则没匹配上 ⇒ 检查空转 ⇒ 假绿」。
func bundleRegion(t *testing.T, src, header string, indent int) string {
	t.Helper()
	body := regexp.MustCompile(`(?s)`+regexp.QuoteMeta(header)+`.*?\n`+strings.Repeat(" ", indent)+`\}`).FindString(src)
	if body == "" {
		t.Fatalf("未在前端正文里定位到 %q（函数改名或整体被删，本围栏失去对照物）", header)
	}
	return body
}

// daoConstMap 抽 Go 源码里的「常量名 → 字符串值」表（这里只用于 LoopNode*）。
func daoConstMap(t *testing.T, src, prefix string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, m := range regexp.MustCompile(`\b(`+regexp.QuoteMeta(prefix)+`\w*)\s*=\s*"([^"]+)"`).FindAllStringSubmatch(src, -1) {
		out[m[1]] = m[2]
	}
	if len(out) == 0 {
		t.Fatalf("Go 源码里未抽到 %s* 常量值", prefix)
	}
	return out
}

// daoIfacePairs 按 ifaceSpecs 的顺序取出「类型键 → 中文 label」。
// 顺序就是前端 AL_PALETTE 的顺序（node_iface.go 里那句注释承诺的正是这件事），
// 而 ifaceTypeKeys 与 ifaceSpecs 一旦长度不等，说明有人只补了一半——必须立刻红。
func daoIfacePairs(t *testing.T) [][2]string {
	t.Helper()
	src := readGo(t, "../loop/dao/node_iface.go")
	keysRegion := regexp.MustCompile(`(?s)var ifaceTypeKeys = \[\]string\{(.*?)\n\}`).FindStringSubmatch(src)
	if keysRegion == nil {
		t.Fatal("未定位到 ifaceTypeKeys（改名或换写法需同步本围栏）")
	}
	var keys []string
	for _, m := range regexp.MustCompile(`LoopNode\w+`).FindAllString(keysRegion[1], -1) {
		keys = append(keys, m)
	}
	specsRegion := regexp.MustCompile(`(?s)var ifaceSpecs = \[\]ifaceSpec\{(.*?)\n\}`).FindStringSubmatch(src)
	if specsRegion == nil {
		t.Fatal("未定位到 ifaceSpecs（改名或换写法需同步本围栏）")
	}
	var labels []string
	for _, m := range regexp.MustCompile(`(?m)^\s+label:\s*"([^"]+)"`).FindAllStringSubmatch(specsRegion[1], -1) {
		labels = append(labels, m[1])
	}
	if len(keys) != len(labels) {
		t.Fatalf("ifaceTypeKeys %d 项与 ifaceSpecs 的 label %d 项不等长：新增类型只补了一半", len(keys), len(labels))
	}
	values := daoConstMap(t, readGo(t, "../loop/dao/entities.go"), "LoopNode")
	out := make([][2]string, 0, len(keys))
	for i, k := range keys {
		v, ok := values[k]
		if !ok {
			t.Fatalf("%s 在 entities.go 里没有字符串值：接口声明挂到了不存在的类型键上", k)
		}
		out = append(out, [2]string{v, labels[i]})
	}
	if len(out) < 15 {
		t.Fatalf("接口声明只有 %d 类，出厂是 15 类：名单掉了一截", len(out))
	}
	return out
}

// TestNodeIfaceLabelsMatchCanvasNames dao 的 label 必须与画布卡片上 alNodeLabel 的称呼逐字相同。
// 失效长相：拒绝理由写「执行工具」，而卡片上那枚叫「工具」——用户按理由去找节点，找不到。
func TestNodeIfaceLabelsMatchCanvasNames(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	checked := 0
	for _, p := range daoIfacePairs(t) {
		if !strings.Contains(al, "t === '"+p[0]+"'") {
			t.Fatalf("画布 alNodeLabel 不认识类型 %s，接口页签却给它登记了名字", p[0])
		}
		got := jsTernaryLabel(al, p[0])
		if got != p[1] {
			t.Errorf("类型 %s：dao 接口声明的 label=%q，画布卡片显示 %q——拒绝理由会点名一枚画布上不存在的节点名", p[0], p[1], got)
		}
		checked++
	}
	if checked < 15 {
		t.Fatalf("正对照失败：只比对了 %d 类称呼", checked)
	}
}

// TestNodeIfaceVerdictIsLookedUpNotRecomputed 拖线判据必须是一次查表，且**不再**留任何自造的类型判断。
// 这里刻意反向检查：validateEdge 函数体里出现 `=== 'end'` 或 `=== 'start'` 就是红的——
// 那正是接入矩阵前那一版的写法，留着它就等于「服务端矩阵 + 前端老规矩」两份判据同时生效。
func TestNodeIfaceVerdictIsLookedUpNotRecomputed(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	ve := bundleRegion(t, al, "function validateEdge(fromId, toId) {", 4)
	if !strings.Contains(ve, "alIfaceVerdict(") {
		t.Fatal("validateEdge 没有走 alIfaceVerdict：拖线判据与页签/名单分成了两份")
	}
	for _, bad := range []string{"=== 'end'", "=== 'start'", "不能作为连线"} {
		if strings.Contains(ve, bad) {
			t.Errorf("validateEdge 里残留自造判据 %q：矩阵之外又长出一份判据", bad)
		}
	}
	// 查表函数本身不许去算集合——它只许读矩阵那一格。
	iv := bundleRegion(t, al, "function alIfaceVerdict(fromType, toType) {", 2)
	if !strings.Contains(iv, "_alIfaceDoc.matrix") {
		t.Error("alIfaceVerdict 没读 _alIfaceDoc.matrix：它不再查服务端那张表")
	}
	for _, bad := range []string{".requires", ".provides", "missingSignals"} {
		if strings.Contains(iv, bad) {
			t.Errorf("alIfaceVerdict 里出现 %q：它在重算集合包含关系，判据就有了第二个主人", bad)
		}
	}
}

// TestNodeIfaceTabRegisteredAndRepainted 「接口」页签必须真的挂在节点弹窗上，且随类型切换重画。
// 只注册不重画的失效长相：先开「模型」再改类型成「判定」，页签还写着模型那一套。
func TestNodeIfaceTabRegisteredAndRepainted(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	if !strings.Contains(al, "{ id: 'iface', label: '接口'") {
		t.Fatal("节点弹窗没有注册「接口」页签")
	}
	ut := bundleRegion(t, al, "function updateTabs() {", 4)
	if !strings.Contains(ut, "iface: true") {
		t.Error("updateTabs 的 show 表没有 iface：页签会被整块隐藏")
	}
	if !strings.Contains(ut, "alRenderNodeIface(ifaceEl") {
		t.Error("updateTabs 没重画接口页签：切类型后那一格还留着上一类的接口")
	}
	// 到货前必须显式说「未加载」，且到货后自己补画一次；少了补画，首开弹窗的人会永久停在占位文案。
	render := bundleRegion(t, al, "function alRenderNodeIface(el, type) {", 2)
	if !strings.Contains(render, "alLoadNodeInterfaces()") || !strings.Contains(render, "el.parentNode") {
		t.Error("alRenderNodeIface 缺异步补画那一步（或没判容器是否还在）")
	}
	// 同一份正文要**画两次**：一次立即、一次到货后。只数函数名的话，「补画那一路被提前 return
	// 挡死」这种变异在文本上完全隐形，而用户看到的就是永远停在占位文案。
	if strings.Count(render, "alNodeIfaceHtml(type)") < 2 {
		t.Error("alNodeIfaceHtml 只被调用一次：到货后的补画没了")
	}
	if !strings.Contains(al, "接口清单未加载") {
		t.Error("清单未到货时没有可见文案：用户会把空表读成「本节点没有接口」")
	}
}

// TestNodeIfaceLoadCalledAtCanvasOpen 开画布就要拉清单。三个读者（拖线、页签、名单灰态）
// 都在第一次点击前需要它；只靠 alOpenPalette 那一次异步补货的话，首根连线会用「放行」兜底。
func TestNodeIfaceLoadCalledAtCanvasOpen(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	if strings.Count(al, "alLoadNodeInterfaces(") < 3 {
		t.Fatalf("alLoadNodeInterfaces 只有 %d 处调用点：开画布那一次必须补上", strings.Count(al, "alLoadNodeInterfaces("))
	}
	if !strings.Contains(al, "\n    alLoadNodeInterfaces();\n") {
		t.Error("开画布那一次裸调用不在：清单要等用户去碰面板才开始拉")
	}
}

// TestNodeIfacePaletteDimsAndRefuses 常驻右栏名单：不兼容的条目要灰、点它要说理由、
// 但绝不能吃掉事件（拖到空白处单独建节点这条出口必须照常能用）。
func TestNodeIfacePaletteDimsAndRefuses(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	item := bundleRegion(t, al, "function sidePalItem(type, parentType) {", 4)
	if !strings.Contains(item, "rf-cpal-off") || !strings.Contains(item, "alIfaceVerdict(parentType, type)") {
		t.Error("名单条目没按接口判据出灰态")
	}
	click := bundleRegion(t, al, "function alAddFromPalette(type) {", 4)
	if !strings.Contains(click, "toast(v.reason") {
		t.Error("点击出口没有把拒绝理由 toast 出来：灰态就成了「这枚节点坏了」")
	}
	css := readStatic(t, "style.css")
	off := regexp.MustCompile(`\.rf-cpal-item\.rf-cpal-off[^}]*\}`).FindString(css)
	if off == "" {
		t.Fatal("style.css 里没有 .rf-cpal-off 规则")
	}
	if strings.Contains(off, "pointer-events:none") || strings.Contains(off, "pointer-events: none") {
		t.Error(".rf-cpal-off 用 pointer-events 吃掉事件：点不出理由、悬停也读不到 title")
	}
}

// TestNodeIfaceLegacyEdgesListedAndDeletable 存量不兼容连线必须在侧栏「信息」里点名且可删；
// 粘贴被拒的连线必须数出来报账（原来那条空 catch 会让「少接了三根线」静默发生）。
func TestNodeIfaceLegacyEdgesListedAndDeletable(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	side := bundleRegion(t, al, "function updateSide() {", 4)
	if !strings.Contains(side, "接口不兼容的连线") {
		t.Fatal("侧栏没有存量不兼容连线诊断：按裁定这一族只列不拦，列出就是它唯一的可见出口")
	}
	// 标题只是文案，真正决定「列不列这一条」的是那一次查表——它必须在侧栏里发生。
	if !strings.Contains(side, "alIfaceVerdict(") {
		t.Error("侧栏诊断没查矩阵：那一截标题就成了硬编码清单，与判据无关")
	}
	// 删除按钮要落在**诊断那一段**里：整个 updateSide 别处本来就有 del-edge（选中连线那一段），
	// 全文 Contains 会让「诊断只写了标题、每行其实按不下去」这一格照旧绿。
	staleStart := strings.Index(side, "接口不兼容的连线")
	staleEnd := strings.Index(side, "var sn = Object.keys")
	if staleStart < 0 || staleEnd < 0 || staleEnd <= staleStart {
		t.Fatal("定位不到存量诊断那一段（段落边界漂了，本围栏失去对照物）")
	}
	stale := side[staleStart:staleEnd]
	if !strings.Contains(stale, `data-cv="del-edge"`) {
		t.Error("存量诊断行没有删除按钮：点到问题后仍然只能回画布上找那根线")
	}
	if !strings.Contains(stale, "rf-onedge-text") {
		t.Error("存量诊断行没画出拒绝理由：标题说了不兼容，却没说缺哪一格")
	}
	paste := bundleRegion(t, al, "function pasteSelection() {", 4)
	if strings.Contains(paste, "catch(function () {})") {
		t.Error("粘贴里还留着空的 catch：被接口判据拒掉的连线会静默消失")
	}
	if !strings.Contains(paste, "pasteRejects") {
		t.Error("粘贴没统计被拒连线")
	}
}

// TestNodeIfaceBackendRouteServesDoc HTTP 出口与路由表必须同在：漏一条就是前端 404、
// 而失效长相恰好是「接口页签永远显示未加载」——和「后端没数据」长得一模一样。
func TestNodeIfaceBackendRouteServesDoc(t *testing.T) {
	routes := readGo(t, "routes.go")
	if !strings.Contains(routes, "/node-interfaces") {
		t.Fatal("routes.go 没有 node-interfaces 路由")
	}
	h := readGo(t, "handler/loop_handler_iface.go")
	if !strings.Contains(h, "NodeInterfaceDocOf()") {
		t.Error("handler 没把 dao 那份文档递出去：多半是改成了前端自造清单")
	}
	ce := readGo(t, "handler/loop_handler_run.go")
	if !strings.Contains(ce, "EdgeVerdictOf(") {
		t.Error("createEdge 没接 EdgeVerdictOf：服务端不再兜底，前端查表放行就成了无人拦截")
	}
}
