package web

// T-19 维护弹窗族的形状：角色预设维护 / 模型配置值表 / 全局默认配置这三张，从「居中的浮动卡片」
// 换成 Qdrant 管理面板那一种覆盖区 —— 图标条右侧、顶栏以下、一直到窗口底边那一整块。
//
// 为什么要有这一格静态围栏（e2e 那边 verify_maint_tables.js 的 T4a~T4e 也在量）：形状由两个文件
// 各出一半 —— 节点住在 index.html 的 .layout 里，几何住在 style.css/05 的一条类规则里。
// 两者分开看都「像是对的」：节点挪回 body 下面，CSS 一字未改而覆盖范围整块错位；CSS 的
// position 从 absolute 漂回默认值，节点还在 .layout 里而左栏与中栏被推进隐式行。
// 只有「同一个参照系里同时读这两处」才看得见，而这正是运行时会绿、静态会红的那一类。
//
// 四条几何是一件事的四半（与 qdrant 那本围栏同一套口径，缺哪半就换形状）：
//   · position:absolute —— 承重：在流时这张占下第 1 行第 2 列到末列那整片格子；
//   · grid-row: 1 / -1 与 inset: 0 —— 竖着到底的那一半；
//   · grid-column: 2 / -1 —— 从图标条右侧起的那一半，也是 42px 只住 .layout 一个出处的表达法。

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const (
	regionCSSName  = "static/split/style.css/05-fullscreen-config-tables.css"
	baseModalCSS   = "static/split/style.css/04-tasks-modals-trace.css"
	regionBindJS   = "static/split/app.js/11-timeline-tail-model.js"
	regionNodeMark = "<div class=\"modal region\" id=\"%s\" hidden>"
)

// regionIDs 这三张是被同一次裁定一起换形的（截图上框起来的那三行）。逐条点名而不是数个数：
// 数量钉子会被一次合法新增顶红，而漏掉的那一张永远不在名单里 —— 所以名单本身要能对得上菜单。
var regionIDs = []string{"modalRolePresets", "modalModelTable", "modalBasicInfo"}

// regionNode 取出某一家的节点正文：从它自己的开标签起，到「下一张覆盖区或 Qdrant 面板」里最先出现的那个为止。
func regionNode(t *testing.T, html, id string) string {
	t.Helper()
	bounds := append([]string{`<section class="qdrant-panel"`}, regionMarkers(regionIDs)...)
	_, body := cutAt(t, html, strings.Replace(regionNodeMark, "%s", id, 1), id+" 的覆盖区开标签")
	end := -1
	for _, m := range bounds {
		if i := strings.Index(body, m); i >= 0 && (end < 0 || i < end) {
			end = i
		}
	}
	if end < 0 {
		t.Fatalf("%s 的节点后面找不到任何边界（覆盖区清单或 Qdrant 面板区块漂了）", id)
	}
	return body[:end]
}

// regionMarkers 把 id 列表换成它们各自的开标签；自己的那条在切掉的正文里已经不存在，留着无害。
func regionMarkers(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, strings.Replace(regionNodeMark, "%s", id, 1))
	}
	return out
}

// ① 节点必须真的挂在 .layout 里（col-mid 收尾之后、Qdrant 面板之前），且一个 id 只出现一次 ——
// 挪回 body 下面就是把整套网格表达作废，而 HTML 看起来一模一样。
func TestRegionPanelsAreChildrenOfLayoutAndNotDuplicated(t *testing.T) {
	html := readStatic(t, "index.html")
	_, afterMid := cutAt(t, html, "</section><!-- /col-mid -->", "中栏收尾注释")
	inside, _ := cutAt(t, afterMid, "<section class=\"qdrant-panel\"", "Qdrant 面板区块（覆盖区的下界）")
	for _, id := range regionIDs {
		mark := strings.Replace(regionNodeMark, "%s", id, 1)
		if !strings.Contains(inside, mark) {
			t.Errorf("%s 的节点不在「中栏收尾 → Qdrant 面板」之间：%s 不再是 .layout 的子节点，"+
				"grid-column/grid-row 就落不到那块地上（覆盖会退回贴视口顶沿的那种）", id, mark)
		}
		if n := strings.Count(html, `id="`+id+`"`); n != 1 {
			t.Errorf("%s 在 index.html 里出现 %d 次（应为 1）：同一张窗有了第二个节点，"+
				"show()/hide() 与 .modal.region 的摘除各管一份，看着像没反应", id, n)
		}
	}
}

// ② 四条几何齐不齐（少一条就换形状），且这块 CSS 没把图标条那 42px 抄第二遍。
func TestRegionGeometryIsTheSameFourHalvesAsTheQdrantPanel(t *testing.T) {
	css := readRepoFile(t, regionCSSName)
	_, rule := cutAt(t, css, ".modal.region {", "覆盖区那条几何规则")
	rule, _ = cutAt(t, rule, "\n}", "规则收尾花括号")
	for _, need := range []string{
		"position: absolute;", "grid-row: 1 / -1;", "grid-column: 2 / -1;", "inset: 0;",
	} {
		if !strings.Contains(rule, need) {
			t.Errorf(".modal.region 缺 %s：覆盖范围就不再是「图标条右侧到右缘、竖着到底」", need)
		}
	}
	if strings.Contains(rule, "42px") {
		t.Error(".modal.region 里写了 42px：图标条宽度就有了第二个出处，两处一起改才对得齐")
	}
}

// ③ 旧卡片那一半必须真的没了：定宽/定高与圆角投影是同一个形状的两面，留着就是第二套货币。
func TestRegionCardShellAndSecondCopyOfGeometryAreGone(t *testing.T) {
	css := readRepoFile(t, regionCSSName)
	for _, gone := range []string{"980px", "70vh"} {
		if strings.Contains(css, gone) {
			t.Errorf("%s 里还有 %s：这三张的宽度/高度有了第二个出处（覆盖区的尺寸只住在网格与 .modal.region > .modal-box 那两条里）",
				regionCSSName, gone)
		}
	}
	base := readRepoFile(t, baseModalCSS)
	if strings.Contains(base, "#modalBasicInfo .modal-box") {
		t.Error("04 里还留着 #modalBasicInfo .modal-box 的定宽定高：id 选择器压过 .modal.region > .modal-box，那张会缩回居中的卡片")
	}
	_, box := cutAt(t, css, ".modal.region > .modal-box {", "覆盖区里那层盒子")
	box, _ = cutAt(t, box, "\n}", "规则收尾花括号")
	for _, need := range []string{"width: 100%;", "max-width: none;", "border-radius: 0;", "box-shadow: none;"} {
		if !strings.Contains(box, need) {
			t.Errorf(".modal.region > .modal-box 缺 %s：.modal-box 的 460px/92vw/圆角/投影会从下面顶回来", need)
		}
	}
}

// ④ 层叠序号是严格递增的三段：菜单点进来的那张要盖过 Qdrant 面板，而「选择模型预设」那张又要盖过
// 「全局默认配置」。判语义（三个数严格递增）而不是判字面 —— 把 122 改成 121 时两边同层，
// 按字面各钉一个常数恰好都放过。
func TestRegionStackingIsStrictlyIncreasing(t *testing.T) {
	z := func(t *testing.T, css, sel, file string) int {
		t.Helper()
		re := regexp.MustCompile(`(?s)` + regexp.QuoteMeta(sel) + `\s*\{[^}]*z-index:\s*(\d+)`)
		m := re.FindStringSubmatch(css)
		if m == nil {
			t.Fatalf("%s 里找不到 %s 的 z-index：层叠关系没有判据了", file, sel)
		}
		v, err := strconv.Atoi(m[1])
		if err != nil {
			t.Fatalf("%s 的 z-index 不是整数：%q", sel, m[1])
		}
		return v
	}
	q := z(t, readRepoFile(t, qdrantCSSFile), ".qdrant-panel", qdrantCSSFile)
	r := z(t, readRepoFile(t, regionCSSName), ".modal.region", regionCSSName)
	mt := z(t, readRepoFile(t, baseModalCSS), "#modalModelTable", baseModalCSS)
	if !(q < r && r < mt) {
		t.Errorf("层叠序号 %d < %d < %d 不成立：qdrant=%d region=%d modelTable=%d —— "+
			"中间那一档决定「从更多菜单点进来的窗」是否盖过面板，最右那一档决定预设选择器是否盖过全局默认配置",
			q, r, mt, q, r, mt)
	}
}

// ⑤ 标题条那一半：qp-head/qp-title/qp-close 三件齐，且关闭钮带 data-close（走的是 bindModals 那套
// 生命周期，不是新造第二套开合）。
func TestRegionHeadsAreQpHeadWithIconClose(t *testing.T) {
	html := readStatic(t, "index.html")
	for _, id := range regionIDs {
		node := regionNode(t, html, id)
		for _, need := range []string{`class="modal-head qp-head"`, `class="qp-title"`,
			`class="qp-close" data-close`, `<svg class="i-svg"`} {
			if !strings.Contains(node, need) {
				t.Errorf("%s 的标题条缺 %s：这一族的头部就有了第二种形状（而 .modal-head span 那个选择器也读不到标题）", id, need)
			}
		}
	}
}

// ⑥ .i-svg 本体在这个仓库里没有宽高（规矩是由容器给，见 14 里 .sb-btn .i-svg 那条同病同治的注释）。
// 不给就退回 SVG 的默认盒 300×150：钮 24×24，图标盒高出十倍，看不见的那片还会吃掉点击。
func TestQpCloseIconIsSizedByItsContainer(t *testing.T) {
	css := readRepoFile(t, qdrantCSSFile)
	_, rule := cutAt(t, css, ".qp-close .i-svg {", "关闭钮里图标的尺寸")
	rule, _ = cutAt(t, rule, "}", "规则收尾")
	for _, p := range []string{"width:", "height:"} {
		if !strings.Contains(rule, p) {
			t.Errorf(".qp-close .i-svg 缺 %s 声明：那一枚图标会退回 300×150 的默认盒", p)
		}
	}
}

// ⑦ 关闭那一路的命中测试：data-close 挂在 <button> 上，而点下去事件目标是里面的 <svg>/<line>。
// 所以判断必须往上走（closest），停在最内层那个节点上就永远关不掉 —— 这条换形的按钮正是这种结构。
func TestRegionCloseHitTestWalksUpToTheButton(t *testing.T) {
	js := readRepoFile(t, regionBindJS)
	_, body := cutAt(t, js, "function bindModals() {", "弹窗开合绑定")
	body, _ = cutAt(t, body, "\n  }", "函数收尾")
	if !strings.Contains(body, "closest('[data-close]')") {
		t.Error("bindModals 不再用 closest('[data-close]')：点覆盖区标题条里那枚关闭钮（命中的是 svg）关不掉窗")
	}
	if strings.Contains(body, "hasAttribute('data-close')") {
		t.Error("bindModals 里还留着 hasAttribute('data-close')：只问最内层那个节点，图标按钮那条路是死的")
	}
}

// ⑧ 同一块地皮只有一个主人：起 Qdrant 面板时先把还开着的覆盖区摘掉。反方向是刻意的 ——
// 覆盖区那档层叠序号更高（见 ④），窗开着时面板就在下面等着，关掉窗又露回来，不必双向互斥。
func TestQdrantPanelEvictsOpenRegionPanels(t *testing.T) {
	js := readRepoFile(t, qdrantShard)
	_, body := cutAt(t, js, "function qdrantOpenPanel() {", "面板开")
	body, _ = cutAt(t, body, "\n  }", "函数收尾")
	if !strings.Contains(body, "$$('.modal.region')") || !strings.Contains(body, "hidden = true") {
		t.Error("qdrantOpenPanel 不再摘掉开着的 .modal.region：点「Qdrant 管理」眼前仍是那张维护窗（按了没反应）")
	}
	if strings.Index(body, "$$('.modal.region')") > strings.Index(body, "panel.classList.add('active')") {
		t.Error("qdrantOpenPanel 里的顺序反了：先显形再摘窗，中间那一帧两层同时压在那块地上")
	}
}
