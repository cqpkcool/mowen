package web

// 工作区标签页（2026-10-29 用户裁定）的静态围栏：「更多」菜单里那几个维护入口不再各开一张
// 整屏覆盖区，统一开在标签栏里。
//
// 为什么这一族要单独一本：这条链的三段之间没有任何编译期联系，而每一段漂了都是「安静」的那种——
//   · 标签栏在标记里的位置（2026-10-30 起住进顶栏、挂在品牌副标题右边）——退回 .layout 里就是
//     工作区第一行又长回来，而 HTML 看起来只差一级缩进；搬出顶栏则顶栏下沿与覆盖区上沿对不上；
//   · 开合（app.js/12f 的 WORK_TABS + workTabOpen/Close）——面板与标签是两份状态，谁绕过它
//     直接改 hidden，栏上就会留下一枚点了没反应的标签；
//   · 面板自己（.modal.region.tabbed，与 Qdrant 一样铺满工作区）——自带标题条与 ✕ 随这次换形退场，
//     出口只剩标签上的 ✕ 与 Esc。
//
// 判据一律成对：先钉「标签在、开合走同一个口」，再钉「没有第二条开合路径」（直接 show/hidden、
// 面板自带 ✕、标签条被面板盖住）。后者守的是用户拍掉的形状，比前者值钱。

import (
	"regexp"
	"strings"
	"testing"
)

const (
	workTabsShard = "static/split/app.js/12f-work-tabs.js"
	workTabsHTML  = "static/split/index.html/01-head-layout"
	workTabsCSS   = "static/split/style.css/01-base-theme-forms.css"
	workTabbedCSS = "static/split/style.css/05-fullscreen-config-tables.css"
)

// ① 标签栏在标记里的位置：顶栏之内、品牌副标题之后、工作区（.layout）之前；首页那枚是静态写死的。
// 判据读的是「在整份 index.html 里谁先出现」—— 标签栏退回 .layout 里时工作区第一行又长回来，
// 而 HTML 看起来只差一级缩进；搬出顶栏时顶栏下沿与覆盖区上沿就对不上。
func TestWorkTabBarSitsInTopbarAfterTheBrand(t *testing.T) {
	html := readStatic(t, "index.html")
	topbarAt := strings.Index(html, `<header class="topbar">`)
	brandAt := strings.Index(html, `<span class="sub">本地优先 AI 对话工作台</span>`)
	barAt := strings.Index(html, `<nav class="work-tabs" id="workTabs"`)
	headerEnd := strings.Index(html, `</header>`)
	layoutAt := strings.Index(html, `<section class="layout"`)
	if topbarAt < 0 || brandAt < 0 || barAt < 0 || headerEnd < 0 || layoutAt < 0 {
		t.Fatalf("标签栏那条链缺一环：topbar=%d brand=%d work-tabs=%d headerEnd=%d layout=%d",
			topbarAt, brandAt, barAt, headerEnd, layoutAt)
	}
	if !(topbarAt < brandAt && brandAt < barAt && barAt < headerEnd && headerEnd < layoutAt) {
		t.Errorf("标签栏不在「顶栏之内、品牌副标题之后」：topbar=%d brand=%d tabs=%d headerEnd=%d layout=%d —— "+
			"退回 .layout 里时工作区第一行又长回来，搬出去则顶栏下沿与覆盖区上沿对不上",
			topbarAt, brandAt, barAt, headerEnd, layoutAt)
	}
	if !strings.Contains(html, `data-wt="home"`) || !strings.Contains(html, `<span class="wt-label">员工</span>`) {
		t.Error("静态标记里没有首页那枚「员工」标签：脚本还没跑起来的第一帧整条栏是空的，看着像坏了")
	}
}

// ② 工作区只剩一行：标签住进顶栏之后，.layout 不再给标签留一行，--wtab-h 整枚退场；
// 三列与两张覆盖区都铺满这一行，左侧拖动条从 0 起。
func TestLayoutKeepsOneRowBecauseTabsMovedIntoTopbar(t *testing.T) {
	css := readRepoFile(t, workTabsCSS)
	root := css[:strings.Index(css, "}")+1]
	if strings.Contains(root, "--wtab-h") {
		t.Error(":root 里还有 --wtab-h：标签条住在顶栏（--topbar-h），再留一个行高变量就是第二条货币")
	}
	if n := strings.Count(css, "--wtab-h"); n != 0 {
		t.Errorf("--wtab-h 仍被引用 %d 次：标签条离开 .layout 之后这个数没有任何读者了", n)
	}
	for _, need := range []string{
		"grid-template-rows: minmax(0, 1fr);",
		"#colLeft { grid-column: 2; grid-row: 1; }",
		".col-mid { grid-column: 3; grid-row: 1; }",
	} {
		if !strings.Contains(css, need) {
			t.Errorf("01 里缺 %q：工作区只剩一行这件事没有网格表达", need)
		}
	}
	if strings.Contains(css, ".work-tabs { grid-column") {
		t.Error("01 里还有 .work-tabs 的网格定位：它已经在顶栏里，那两条网格声明落不到地上")
	}
	_, resizer := cutAt(t, css, ".col-resizer {", "左侧拖动条")
	resizer, _ = cutAt(t, resizer, "\n}", "规则收尾花括号")
	if !strings.Contains(resizer, "top: 0;") {
		t.Error("左侧拖动条的起点不是 0：标签不走 .layout 之后，它上面那条 30px 的空档没人占了")
	}
	// 面板铺满整块：标签在顶栏里，覆盖区不再给不存在的第一行让位。
	region := readRepoFile(t, workTabbedCSS)
	if strings.Contains(region, ".modal.region.tabbed {") {
		t.Error("05 里还有 .modal.region.tabbed 的独立规则：覆盖区不再给标签让出一行，几何归基线那条")
	}
	qdrant := readRepoFile(t, "static/split/style.css/16-qdrant-panel.css")
	if !strings.Contains(qdrant, "grid-row: 1 / -1;") {
		t.Error("16 里 .qdrant-panel 不是 grid-row: 1 / -1：面板会给一条不存在的标签行留白")
	}
}

// ③ 面板清单与开合口：五个面板各在 WORK_TABS 里有一条，首页不可关；
// 关标签那支必须真拦住首页（closable === false），否则一次误点就是整个工作区没了。
func TestWorkTabsCoverEveryPanelAndProtectHome(t *testing.T) {
	js := readRepoFile(t, workTabsShard)
	for _, need := range []string{
		"key: 'home'", "closable: false",
		"sel: '#modalRolePresets'", "sel: '#modalModelTable'", "sel: '#modalBasicInfo'",
		"sel: '#modalScheduledTasks'", "sel: '#qdrantPanel'",
	} {
		if !strings.Contains(js, need) {
			t.Errorf("12f 的 WORK_TABS 缺 %q：那一张面板就没有标签页（菜单点开后会无家可归）", need)
		}
	}
	for _, need := range []string{
		"function workTabOpen(key)", "function workTabClose(key)", "function workTabActivate(key)",
		"if (!def || def.closable === false) return;",
		"closest('[data-wt-close]')", "closest('.wt-tab')",
	} {
		if !strings.Contains(js, need) {
			t.Errorf("12f 缺 %q：开合/保护首页/关闭命中那条链断了一节", need)
		}
	}
	// 互斥：一次只亮一张（其余一律收起），否则两层压在同一块地上，上面那层收不到点击。
	if !strings.Contains(js, "if (d.key !== 'home') workTabShowPanel(d, d.key === key);") {
		t.Error("workTabActivate 不再把其余面板收起：同一块地皮上会同时亮着两张")
	}
}

// ④ 第二条开合路径：谁绕过标签栏直接 show()/hidden，栏上就会留下一枚点了没反应的标签。
// 判据按字面扫整份 app.js —— 五张面板的显隐只许出现在 12f 与各自的开/关函数里（后者也必须走 workTab*）。
func TestNoShardBypassesTheTabManager(t *testing.T) {
	js := readStatic(t, "app.js")
	for _, banned := range []string{
		"show('#modalRolePresets')", "show('#modalModelTable')", "show('#modalBasicInfo')",
		"show('#modalScheduledTasks')", "$('#modalModelTable').hidden",
		"$('#modalBasicInfo').setAttribute('hidden'", "panel.classList.add('active')",
	} {
		if strings.Contains(js, banned) {
			t.Errorf("app.js 里还有 %q：面板的显隐绕过标签栏（栏上会留下一枚点了没反应的标签）", banned)
		}
	}
	for _, c := range []struct{ want, file string }{
		{"workTabOpen('rp')", "static/split/app.js/13b-role-preset-maint.js"},
		{"workTabOpen('mt')", "static/split/app.js/13-capability-selftest.js"},
		{"workTabClose('mt')", "static/split/app.js/13-capability-selftest.js"},
		{"workTabOpen('cfg')", "static/split/app.js/14-model-table-config.js"},
		{"workTabClose('cfg')", "static/split/app.js/14-model-table-config.js"},
		{"workTabOpen('tasks')", "static/split/app.js/16e-scheduled-tasks.js"},
		{"workTabOpen('qdrant')", "static/split/app.js/12e-qdrant-admin.js"},
	} {
		if !strings.Contains(readRepoFile(t, c.file), c.want) {
			t.Errorf("%s 里没有 %s：那一张面板不再从标签栏进出", c.file, c.want)
		}
	}
}

// ⑤ Esc 那一刀之后栏要跟着走：bindModals 把 .modal 全藏了，标签不能还立着。
// 同步口只有这一处调用（别处单张面板的隐藏都是 workTabShowPanel 干的，不需要反推）。
func TestEscapeSweepsTheTabBarThroughOneSync(t *testing.T) {
	js := readRepoFile(t, "static/split/app.js/11-timeline-tail-model.js")
	_, body := cutAt(t, js, "function bindModals() {", "弹窗开合绑定")
	body, _ = cutAt(t, body, "\n  }", "函数收尾")
	if !strings.Contains(body, "workTabsSyncFromPanels()") {
		t.Error("bindModals 的 Esc 没有调 workTabsSyncFromPanels：一次「全关」之后栏上还立着几枚点了没反应的标签")
	}
	tabs := readRepoFile(t, workTabsShard)
	_, sync := cutAt(t, tabs, "function workTabsSyncFromPanels() {", "回读口")
	sync, _ = cutAt(t, sync, "\n  }", "函数收尾")
	if !strings.Contains(sync, "workTabVisible(def)") {
		t.Error("回读口不按「面板是否看得见」过滤：标签与面板各数一份，迟早对不上")
	}
	if !strings.Contains(sync, "def.closable === false") {
		t.Error("回读口没有拦住首页：Esc 一次会把「员工」那枚一起撤掉")
	}
	// 12f 里只有定义那一处写着带括号的名字（别处提到它时不带括号）：多一个调用点就是
	// 第二个「什么时候整栏重算」的判断。
	if n := strings.Count(tabs, "workTabsSyncFromPanels()"); n != 1 {
		t.Errorf("12f 里 workTabsSyncFromPanels() 出现 %d 次，期望 1 次（只有定义；唯一调用点在 bindModals）", n)
	}
}

// ⑥ 标签上的 ✕ 复用 QP_CLOSE_SVG，不抄第三份：那对本是「重复 y1 就少一条腿」的病根，
// 抄写处越少越好。判据只看「12f 里没有新的 <line 字面」。
func TestWorkTabCloseIconIsNotACopy(t *testing.T) {
	js := readRepoFile(t, workTabsShard)
	if regexp.MustCompile(`<line `).MatchString(js) {
		t.Error("12f 里写了 <line 字面：标签的 ✕ 应复用 01 的 QP_CLOSE_SVG（字形只有一处出处）")
	}
	if !strings.Contains(js, "x.innerHTML = QP_CLOSE_SVG;") {
		t.Error("标签的 ✕ 没有接上 QP_CLOSE_SVG：那一枚要么是空的，要么是另一份字形")
	}
}
