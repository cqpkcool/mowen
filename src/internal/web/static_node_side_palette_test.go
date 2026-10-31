package web

// 画布右侧栏的「形状」契约。2026-10-05 两次裁定叠在这一处：
// 　第一次：画布换成 wxbot 那一套（96×80 图标卡片、13 类归六分类、点阵背景、小地图），
// 　　　　　左侧两列 2 字标签调色板整块撤除，换成盖在画布上的 340px 滑出抽屉；
// 　第二次（本轮）：节点面板不再盖画布——搬进常驻右栏 .rf-cv-side，做成「节点 / 信息」两枚
// 　　　　　Tab，浮层抽屉整块退役。
// 与 static_contract_test.go 同族：那条管「名单对不对」（AL_PALETTE ↔ 后端节点类型），
// 这条管「面板长什么样、颜色从哪一张表来、切页的接线断在哪一格」。
// 会静默失效的形状一共八种：
//   - 新类型进了 AL_PALETTE 却没进 AL_NODE_CAT → 它被 alNodeCat 的 || 'ext' 兜底伪装成「归扩展」，
//     而 .rf-cnode 上没人给它 --nc，卡片图标按继承色画（少一格配色不报错，只是那块颜色不对）；
//   - AL_NODE_CAT 的分类名与 CSS 的六枚 --c-* 分叉 → 侧栏那一格有色、画布卡片是另一个色、
//     小地图色块第三色，而三处本来读的是同一张表；
//   - 加了第三枚 Tab 却没有对应的面板（或反过来）→ 点了什么也不显，等于少一个入口；
//   - updateSide 把整栏 innerHTML 抹了 → Tab 头与节点面板被一起删掉，画布再也加不了节点；
//   - 选中/校验不切「信息」栏 → 那两段住在 display:none 的面板里，读不到也点不开（静默）；
//   - 搜索框只接了事件没把值递进 renderPalList → 名单一长就找不到节点；
//   - .rf-cnode 的盒子与 JS 的 RF_CV_W/RF_CV_H 分叉 → 端口、压线告警、小地图、后端自动布局四套
//     几何各说各话（连线端点画在卡片外，而「压住线」按另一尺寸判）；
//   - 文字块不再悬在盒子下方（top 回到盒内）→ 名字/摘要挤进 96×80，卡片顶成两坨。
// 一条判不到的边界：本围栏读的是源码文本，而「切页切没切到」是布局的事。面板挂着 rf-on、
// display 也确实是 block，却被 max-height:0 压成零高，或者 setSideTab 只动面板不动按钮高亮 ——
// 这两种形状在这里全绿。那两刀记在 e2e 侧（verify_compact_panel.js 的 sideTabStateIn 把类名与
// **内容盒**一起量）。量的尺子有两条坑，都实测漏过：getBoundingClientRect 与 clientHeight **都含
// padding**，所以 max-height:0 的面板仍量出 20px —— 必须自己减掉 padding；而被祖先裁掉的按钮
// 尺寸照旧正常，只能再拿中点回问 elementFromPoint。台账 run_all.py 的 S30/S31 两格 expect=green
// 就是这条边界的凭据，e2e 侧 X07/X08/X09 三格 expect=red 是另一半。
// 别为了「看起来全覆盖」把它挪进本围栏：静态侧要判显形只能去抄一份 CSS 的真值，
// 那正是这一族一直在拆的「两套表迟早分叉」。
// 文件末尾是反向禁令：左侧调色板、滑出抽屉这两种旧形状都不许回来，节点面板只许有侧栏这一个出口。

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// jsFlatTable 按「var NAME = { … }」切一张扁平表（键 → 值）。
// 刻意不复用 jsObjectEntries：那张读的是嵌套对象（条目自己带花括号），而这三张分类表里
// AL_NODE_CATS 是单行写法，^    key: { 那种切法一行都切不出来。
// 这里切到第一个 }; 为止 —— 三张表的值里都不含花括号，所以不会切早。
// 键名允许连字符：类型键 word-template 带一个杠，前端按 JS 语法必须把它写成 'word-template'，
// 所以这里除了剥引号还得把杠收进字符类——漏一处的表现都是「表里有这一格，切出来却没有」。
func jsFlatTable(t *testing.T, src, name string) map[string]string {
	t.Helper()
	region := regexp.MustCompile(`(?s)var\s+` + regexp.QuoteMeta(name) + `\s*=\s*\{(.*?)\};`).FindStringSubmatch(src)
	if region == nil {
		t.Fatalf("未定位到前端扁平表 var %s = {…};（改名或换成非字面量构造需同步本围栏）", name)
	}
	out := map[string]string{}
	for _, kv := range regexp.MustCompile(`'?([a-z0-9_-]+)'?\s*:\s*'([^']*)'`).FindAllStringSubmatch(region[1], -1) {
		out[kv[1]] = kv[2]
	}
	if len(out) == 0 {
		t.Fatalf("表 %s 里没切出任何条目", name)
	}
	return out
}

func tableKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func tableValues(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

func TestStaticNodeSidePaletteShapeAndCatColors(t *testing.T) {
	al := jsStripLineComments(readStatic(t, "agentloop.js"))
	css := readStatic(t, "style.css")
	palette := jsArrayStrings(t, al, "AL_PALETTE")
	cat := jsFlatTable(t, al, "AL_NODE_CAT")
	brief := jsFlatTable(t, al, "AL_NODE_BRIEF")
	cats := jsFlatTable(t, al, "AL_NODE_CATS")

	// ① 分类表与短说明表都必须逐类覆盖名单（双向）。漏一类 = 侧栏分组里那一格配色没人给；
	//    多一类 = 侧栏挂出名单外的类型，drop 守卫静默拒绝。
	eqSet(t, "AL_NODE_CAT ↔ AL_PALETTE", tableKeys(cat), palette)
	eqSet(t, "AL_NODE_BRIEF ↔ AL_PALETTE", tableKeys(brief), palette)
	eqSet(t, "AL_NODE_CATS ↔ AL_NODE_CAT 用到的分类", tableKeys(cats), uniq(tableValues(cat)))
	for _, typ := range palette {
		if w := alTextWidth(brief[typ]); w < 4 || w > 34 {
			t.Fatalf("侧栏里 %s 的短说明 %q 占宽 %d 单位（汉字算 2）：<4 = 那一行只剩名字（裁定要求每格带一句），>34 = 在 300px 侧栏里折行、条目高矮不齐", typ, brief[typ], w)
		}
		if brief[typ] == jsTernaryLabel(al, typ) {
			t.Fatalf("%s 的侧栏说明与名字逐字相同（%q）：那一行是填充，不是信息", typ, brief[typ])
		}
	}

	// ② 六分类色只能有一张表：分类名 ↔ CSS 的 --c-* 双向对得上。
	cssCats := map[string]string{}
	for _, m := range regexp.MustCompile(`--c-([a-z]+)\s*:\s*([^;]+);`).FindAllStringSubmatch(css, -1) {
		cssCats[m[1]] = strings.TrimSpace(m[2])
	}
	eqSet(t, "AL_NODE_CATS ↔ CSS 的 --c-* 色 token", tableKeys(cats), tableKeys(cssCats))

	// ③ 卡片配色只从 --nc 来：每一类恰好被某一格 --nc 规则覆盖，且分类与 ① 的表一致。
	//    这条同时把「按类型各刷一遍色」的老写法挡在外面。
	//    选择器名允许连字符：类型键 word-template 直接拼进 class（'rf-' + type），
	//    字符类里没有杠的话这一类就从表里消失，eqSet 会报「CSS 少一格配色」——那才是真该修的尺子。
	typeColor := map[string]string{}
	for _, blk := range regexp.MustCompile(`(?s)([^{}]+)\{([^}]*--nc:\s*var\(--c-([a-z0-9-]+)\)[^}]*)\}`).FindAllStringSubmatch(css, -1) {
		for _, sel := range strings.Split(blk[1], ",") {
			m := regexp.MustCompile(`\.rf-cnode\.rf-([a-z0-9-]+)\s*$`).FindStringSubmatch(strings.TrimSpace(sel))
			if m == nil {
				continue
			}
			if old, dup := typeColor[m[1]]; dup {
				t.Fatalf("CSS 里 %s 被两格 --nc 规则覆盖（%s 与 %s）：后写的赢，改色的人看不出来", m[1], old, blk[3])
			}
			typeColor[m[1]] = blk[3]
		}
	}
	eqSet(t, "CSS 的 --nc 规则覆盖的类型 ↔ AL_PALETTE", tableKeys(typeColor), palette)
	for _, typ := range palette {
		if typeColor[typ] != cat[typ] {
			t.Fatalf("%s 的卡片色走 %s，分类表却归 %s：侧栏分组与画布配色分叉", typ, typeColor[typ], cat[typ])
		}
	}

	// ④ 侧栏形状：常驻 300px 的 flex 列，Tab 头钉住、面板自己滚。
	//    宽度是「图标 34 + 一行短说明不折行」量出来的，① 那条 34 单位上限按这一列算。
	sideRule := cssRule(t, ".rf-cv-side")
	if w := cssPx(t, sideRule, "width"); w != 300 {
		t.Fatalf(".rf-cv-side 宽 %dpx（应为 300）：短说明的占宽上限是按这一列算的", w)
	}
	for _, want := range []string{"display: flex", "flex-direction: column"} {
		if !strings.Contains(sideRule, want) {
			t.Fatalf(".rf-cv-side 缺 %q：Tab 头会跟着名单一起划走（%s）", want, contractSnippet(sideRule, 0))
		}
	}
	if pane := cssRule(t, ".rf-side-pane"); !strings.Contains(pane, "display: none") {
		t.Fatalf(".rf-side-pane 不再是 display:none：两块面板同时显形，「切页」这件事就没有意义了（%s）", contractSnippet(pane, 0))
	}
	if on := cssRule(t, ".rf-side-pane.rf-on"); !strings.Contains(on, "display: block") {
		t.Fatalf(".rf-side-pane.rf-on 不再是 display:block：切过去的那一栏是空的（%s）", contractSnippet(on, 0))
	}
	if cp := cssRule(t, ".rf-cpal-pane.rf-on"); !strings.Contains(cp, "display: flex") {
		t.Fatalf(".rf-cpal-pane.rf-on 不再是 flex 列：搜索框会跟着名单一起滚走（%s）", contractSnippet(cp, 0))
	}

	// ⑤ Tab 头与面板必须逐一对上（两枚、且各有自己的面板），且默认停在「节点」。
	//    少面板＝那一枚点了什么也不显；少按钮＝那一栏永远进不去。两种都不报错。
	var gotTabs, gotPanes []string
	for _, m := range regexp.MustCompile(`data-cv="side-tab" data-stab="([a-z]+)"`).FindAllStringSubmatch(al, -1) {
		gotTabs = append(gotTabs, m[1])
	}
	for _, m := range regexp.MustCompile(`data-cv="side-pane" data-stab="([a-z]+)"`).FindAllStringSubmatch(al, -1) {
		gotPanes = append(gotPanes, m[1])
	}
	eqSet(t, "侧栏 Tab 按钮 ↔ 面板", gotTabs, gotPanes)
	eqSet(t, "侧栏 Tab 清单", gotTabs, []string{"pal", "info"})
	for _, want := range []string{
		`class="rf-side-tab rf-on" data-cv="side-tab" data-stab="pal"`,
		`class="rf-side-tab" data-cv="side-tab" data-stab="info"`,
		"var _cvSideTab = 'pal';",
	} {
		if !strings.Contains(al, want) {
			t.Fatalf("侧栏默认页不再是「节点」：缺 %q", want)
		}
	}

	// ⑥ 面板与切页的接线：搜索、拖动、三处自动切「信息」，以及运行中锁栏。
	//    每条都是一个能编译得过、但用户看不见的断法，所以逐条点名。
	for _, want := range []string{
		"function renderPalList(filter) {",
		"var q = (filter || '').trim().toLowerCase();",
		"renderPalList(palQ.value)",
		"function sidePalGroups() {",
		"AL_PALETTE.filter(function (t) { return alNodeCat(t) === c; })",
		`class="rf-cpal-item rf-' + type`,
		`data-nodetype="' + type`,
		`draggable="true"`,
		"renderPalList('');",
		"function setSideTab(name) {",
	} {
		if !strings.Contains(al, want) {
			t.Fatalf("侧栏面板渲染/接线缺 %q：搜索、拖动建节点或切页那一条断了", want)
		}
	}
	// 「信息」栏必须是 updateSide 与校验结果的真正写入目标；写整栏会连 Tab 头一起抹掉。
	for _, want := range []string{
		`var infoEl = side.querySelector('[data-cv="side-pane"][data-stab="info"]');`,
		"infoEl.innerHTML = h;",
		"infoEl.appendChild(el);",
	} {
		if !strings.Contains(al, want) {
			t.Fatalf("侧栏「信息」栏的落点缺 %q：统计/选中/校验结果写不回可见的那一块", want)
		}
	}
	for _, dead := range []string{"side.innerHTML", "side.appendChild"} {
		if i := strings.Index(al, dead); i >= 0 {
			t.Fatalf("侧栏还在整栏重写（%q）：那会把 Tab 头和节点面板一起抹掉 —— %s", dead, contractSnippet(al, i))
		}
	}
	// 三处「必须让人看见」的自动切页：选中、校验、以及点 ＋ 时把收起来的栏子放出来。
	sel := jsFuncBody(t, al, "function updateSelVisual() {")
	if !strings.Contains(sel, "setSideTab('info')") {
		t.Fatal("updateSelVisual 不再切「信息」：选中态（含编辑按钮、压线告警）藏在 display:none 的面板里，点了卡片等于什么都没看见")
	}
	if !strings.Contains(sel, "Object.keys(cv.selNodes).length || Object.keys(cv.selEdges).length") {
		t.Fatal("updateSelVisual 的切页丢了「有选中」这个前提：点空白清空选中也会把人从节点面板拽走")
	}
	val := jsFuncBody(t, al, "function updateSideValidation(v) {")
	if !strings.Contains(val, "setSideTab('info')") {
		t.Fatal("updateSideValidation 不再切「信息」：按了校验却什么都看不到（结果只挂在那一栏）")
	}
	open := jsFuncBody(t, al, "function alOpenPalette(parentNid) {")
	for _, want := range []string{`m.overlay.classList.remove('side-hidden')`, "setSideTab('pal')", "palQ.focus()"} {
		if !strings.Contains(open, want) {
			t.Fatalf("alOpenPalette 缺 %q：点 ＋ 之后节点面板可能仍在收起的栏子里、或仍停在「信息」页、或焦点不在搜索框", want)
		}
	}
	lock := jsFuncBody(t, al, "function applyRunLock() {")
	for _, want := range []string{"side.classList.toggle('rf-side-locked', r)", `setSideTab('info')`} {
		if !strings.Contains(lock, want) {
			t.Fatalf("applyRunLock 缺 %q：运行中「节点」栏还能点（加不出节点），或停在灰掉的那一栏", want)
		}
	}
	if rule := cssRule(t, ".rf-side-locked .rf-cpal-list, .rf-side-locked .rf-cpal-q"); !strings.Contains(rule, "pointer-events: none") {
		t.Fatalf(".rf-side-locked 那格缺 pointer-events:none：灰掉的名单照样能点（%s）", contractSnippet(rule, 0))
	}

	// ⑦ 卡片盒子尺寸 = JS 常量（JS = 后端 dao 那一份由 loop/dao/layout_test.go 钉）。
	//    文字块必须悬在盒子下方：.rf-ctext 的 top ≥ 卡片高，配合 overflow:visible。
	card := cssRule(t, ".rf-cnode")
	cw, ch := cssPx(t, card, "width"), cssPx(t, card, "height")
	jw, jh := jsNum(t, al, "RF_CV_W"), jsNum(t, al, "RF_CV_H")
	if cw != jw || ch != jh {
		t.Fatalf("卡片盒子 CSS %d×%d ≠ JS RF_CV_W/RF_CV_H %d×%d：端口/压线告警/小地图/自动布局按的是 JS 那一份", cw, ch, jw, jh)
	}
	if !strings.Contains(card, "overflow: visible") {
		t.Fatal(".rf-cnode 不再是 overflow:visible：下方两行文字无处可挂（改成 hidden 就是把文字剪掉）")
	}
	txt := cssRule(t, ".rf-ctext")
	if top := cssPx(t, txt, "top"); top < ch {
		t.Fatalf(".rf-ctext 的 top=%dpx 小于卡片高 %dpx：文字回到盒子里，图标块与名字/摘要叠在一起", top, ch)
	}

	// ⑧ 反向禁令：节点面板只许有侧栏这一个出口。左侧两列调色板（2026-09-25 那版）与
	//    盖在画布上的滑出抽屉（2026-10-05 第一版）都算旧形状，两套入口迟早分叉。
	for _, src := range []struct{ name, body string }{{"agentloop.js", al}, {"style.css", jsStripLineComments(css)}} {
		for _, dead := range []string{
			"rf-cv-palette", "rf-cv-pal-item", "rf-cv-pal-group", "rf-pal-txt", "PAL_SHORT", "palItem(", "palGroup(",
			"rf-cdrawer", "drawer-close", "alOpenAddDrawer", "renderDrawerList", "translateX(100%)",
		} {
			if i := strings.Index(src.body, dead); i >= 0 {
				t.Fatalf("%s 残留已撤除的节点面板形状 %q：%s", src.name, dead, contractSnippet(src.body, i))
			}
		}
	}
}

// jsNum 取 `<name> = <整数>` 的值（几何常量专用）。不要求 var 起头：
// 01 里那一串几何常量是同一行逗号连写的，只有第一个前面有 var。
func jsNum(t *testing.T, src, name string) int {
	t.Helper()
	m := regexp.MustCompile(regexp.QuoteMeta(name) + `\s*=\s*(\d+)`).FindStringSubmatch(src)
	if m == nil {
		t.Fatalf("前端读不到几何常量 %s（改名需同步本围栏）", name)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatalf("常量 %s 不是整数：%v", name, err)
	}
	return n
}

// uniq 去重并保持顺序（②③ 里分类名要从「每个类型各写一次」的表收敛成一份清单）。
func uniq(xs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if seen[x] {
			continue
		}
		seen[x] = true
		out = append(out, x)
	}
	return out
}

// jsTernaryLabel 从 alNodeLabel 那串 `t === 'x' ? '名'` 里取某一类的名字。
// 取不到返回空串——名单本身由 TestStaticNodeTypeLabelsEverywhere 逐类钉过，这里只借它做
// 「说明与名字逐字相同」的比对，不再重复判存在。
func jsTernaryLabel(src, typ string) string {
	m := regexp.MustCompile(`t === '` + regexp.QuoteMeta(typ) + `' \? '([^']*)'`).FindStringSubmatch(src)
	if m == nil {
		return ""
	}
	return m[1]
}

// alTextWidth 粗估一行占宽：码位 ≥ U+2E80（CJK 与全角标点）算 2 单位，其余算 1 单位。
// 侧栏那一列可用宽 220px（300 − 面板内边距 20 − 列表内边距 4 − 条目内边距 12 − 图标 34 − 间距 10），
// 11px 字号下一个汉字≈11px、半角≈5.5px ⇒ 20 汉字 = 40 单位一行；上限钉 34 是留足余量，
// 让「把 NODE_DESCRIPTIONS 的整段说明抄进短说明」这种回退一定红。
func alTextWidth(s string) int {
	w := 0
	for _, r := range s {
		if r >= 0x2E80 {
			w += 2
			continue
		}
		w++
	}
	return w
}
