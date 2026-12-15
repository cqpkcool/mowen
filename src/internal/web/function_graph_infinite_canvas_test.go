package web

// Function Graph · 无限画布围栏（2026-11-11 用户裁定）。
//
// 用户把画布从「带虚线框的有界点阵矩形」改裁成「无限画布 + Worker Agent Loop 那种方格外观」。
// 这类改造最容易留两处暗伤：① 只换了背景图、没加 viewport/world 两层 transform，看起来像无限
// 其实节点仍钉死在第一象限；② 加了缩放却漏改某一条屏幕→世界坐标换算，缩到 60% 后拖节点、
// 拖叶子、拉连线全部错位。这里把结构、网格随动、三处坐标换算和缩放控件一并钉住。

import (
	"regexp"
	"strings"
	"testing"
)

func TestFGraphInfiniteCanvasIsServed(t *testing.T) {
	html := readStatic(t, "index.html")
	css := readStatic(t, "style.css")
	app := readStatic(t, "app.js")

	// ① 结构：viewport 包 world，SVG 与节点层都在 world 里；缩放控件留在 viewport 层。
	for _, want := range []string{
		`id="fgCanvas"`, `id="fgWorld"`, `class="fg-cv-world"`,
		`id="fgZoomOut"`, `id="fgZoomIn"`, `id="fgZoomFit"`, `id="fgZoomVal"`, `id="fgMiniSvg"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 少了无限画布的结构/控件：%s", want)
		}
	}
	iCanvas, iWorld := strings.Index(html, `id="fgCanvas"`), strings.Index(html, `id="fgWorld"`)
	iEdges, iNodes := strings.Index(html, `id="fgEdges"`), strings.Index(html, `id="fgNodes"`)
	if !(iCanvas >= 0 && iWorld > iCanvas && iEdges > iWorld && iNodes > iEdges) {
		t.Error("画布层级不对：#fgEdges / #fgNodes 必须落在 #fgWorld 内，否则 transform 缩放不到连线与节点")
	}
	for _, want := range []string{
		`id="fgZoomFit"`, `id="fgMiniSvg"`,
	} {
		if strings.Index(html, want) > strings.Index(html, `id="fgEmpty"`) {
			t.Errorf("%s 应在 viewport 层（不随 world 缩放）", want)
		}
	}

	// ② 外观：n8n 式 1px 方格铺满整格、无边框；world 层固定尺寸且 transform-origin 在左上角。
	reCanvas := regexp.MustCompile(`(?m)^[ \t]*\.fg-canvas[ \t]*\{[^}]*\}`)
	canvasRule := reCanvas.FindString(css)
	if canvasRule == "" {
		t.Fatal("style.css 找不到 .fg-canvas 规则")
	}
	for _, want := range []string{
		"linear-gradient(to right, var(--sk-cv-line) 1px, transparent 1px)",
		"background-size: 24px 24px", "overflow: hidden", "border: 0", "cursor: grab",
	} {
		if !strings.Contains(canvasRule, want) {
			t.Errorf(".fg-canvas 少了无限画布外观 %q：%s", want, canvasRule)
		}
	}
	for _, bad := range []string{"radial-gradient", "margin-right", "border: 1px solid"} {
		if strings.Contains(canvasRule, bad) {
			t.Errorf(".fg-canvas 又退回有界点阵矩形（含 %q）：%s", bad, canvasRule)
		}
	}
	for _, want := range []string{
		".fg-cv-world {", "transform-origin: 0 0", "width: 8000px",
		".fg-canvas.fg-panning", ".fg-cv-zoombar", ".fg-cv-zbtn", ".fg-cv-zoom",
		".fg-cv-mini {", ".fg-cv-mini-svg",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("style.css 少了无限画布样式 %q（新 class 必须有 CSS 规则）", want)
		}
	}

	// ③ 视图变换 + 网格随动：格距与偏移必须按 scale/tx/ty 换算，否则「节点动、格线不动」。
	for _, want := range []string{
		"var fgView = { scale: 1", "FG_CV_GRID = 24",
		"function fgApplyTransform()", "w.style.transform = 'translate(",
		"v.style.backgroundPosition = fgView.tx", "v.style.backgroundSize = (FG_CV_GRID * k)",
		"function fgScreenToWorldX(", "function fgScreenToWorldY(",
		"function fgZoomAt(", "function fgFitView()", "function fgDrawMini()",
		"function fgBindCanvasView()", "addEventListener('wheel'",
		"fgView.pan = { sx: e.clientX", "v.classList.add('fg-panning')",
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js 少了无限画布逻辑 %q", want)
		}
	}

	// ④ 三处屏幕坐标必须走世界换算：拖叶子落点、拖节点位移、连线预览终点。
	//    漏一处就是「缩放后交互错位」，而这类错位静态看不出来，只能靠围栏钉死。
	for _, want := range []string{
		"fgScreenToWorldX(e.clientX) - 20", "fgScreenToWorldY(e.clientY) - 14",
		"(ev.clientX - sx) / fgView.scale", "(ev.clientY - sy) / fgView.scale",
		"var x2 = fgScreenToWorldX(ev.clientX), y2 = fgScreenToWorldY(ev.clientY)",
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js 少了一处屏幕→世界坐标换算：%s", want)
		}
	}
	// 整图替换/打开/整理/清空都要重置视图，否则旧图的平移量会把新图推到视野外。
	if n := strings.Count(app, "fgFitView();"); n < 5 {
		t.Errorf("fgFitView 调用只剩 %d 处：打开面板、载入画布、载入模板、整理布局、导入工程都得调", n)
	}
	if !strings.Contains(app, "fgResetView();") {
		t.Error("清空或新建画布后没重置视图")
	}
	if !strings.Contains(app, "fgBindCanvasView();") {
		t.Error("IIFE 末尾没接线 fgBindCanvasView，平移/缩放/拖放全部不会生效")
	}
}

// 用户 2026-11-12 裁定「取消属性面板，把属性都放到节点上。点击可以弹出一个窗体编辑对应属性」。
// 2026-11-22 追加裁定「点运行测试不该弹窗体」：属性仍在弹窗里，但 #fgRun 从弹窗搬到主面板
// 常驻结果坞 #fgRunDock；点运行先收属性窗再展开结果坞，绝不再开一扇「运行测试」wfDialog。// 这轮最容易留的暗伤：① 只删了右栏 DOM，没把 #fgIns / #fgRun 搬进弹窗 → 属性与运行结果
// 全部静默消失；② 加载期还去 getElementById('fgIns') 绑事件 → 整个 IIFE 初始化抛错；
// ③ 节点坐标仍被 Math.max(0,...) 钉在第一象限（用户上一轮问的「往上拖拖不了」）。
// 这里把结构、动态容器、委托、负坐标与全套新 class 的 CSS 一起钉住。
func TestFGraphNodePropsOnNodeAndDialog(t *testing.T) {
	html := readStatic(t, "index.html")
	css := readStatic(t, "style.css")
	app := readStatic(t, "app.js")

	// ① 常驻右栏整块退役，画布吃满中栏。
	for _, bad := range []string{
		`class="fg-right"`, `<div class="fg-ins" id="fgIns">`, `<div class="fg-run" id="fgRun">`,
	} {
		if strings.Contains(html, bad) {
			t.Errorf("index.html 还留着常驻属性面板：%s", bad)
		}
	}
	// 运行结果坞必须在静态 DOM 里常驻，不能再靠弹窗运行时造 #fgRun。
	for _, want := range []string{
		`id="fgRunDock"`, `id="fgRunDockClose"`, `class="fg-run fg-run-dock-body" id="fgRun"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 少了常驻结果坞结构：%s", want)
		}
	}
	if !strings.Contains(css, "grid-template-columns: var(--fg-left-w, 236px) 6px minmax(0, 1fr);") {
		t.Error("style.css 的 .fg-main 还是四列：右栏取消后必须只剩左树 + 6px 拖动条 + 画布")
	}

	// ② 属性逐条上节点 + 只有「✎ 点击编辑属性」才开窗；#fgIns 只在弹窗里，#fgRun 只在静态结果坞里。
	for _, want := range []string{
		"function fgNodePropRows(", "function fgNodeBodyHtml(", "fgNodeBodyHtml(n)",
		"function fgOpenNodeDialog(", "function fgEnsureRunDialog(", "function fgRunDockHide(",
		"function fgCloseNodeDialog(", "function fgCloseNodeDialogIf(", "function fgNodeDialogBody(",
		`class="fg-node-dlg-ins" id="fgIns"`,
		"t.closest('.fg-nedit')", "fgOpenNodeDialog(nid); return;",
		"fgCloseNodeDialog(); fgEnsureRunDialog(); fgRunTest();",
		"document.addEventListener('input', function (e)", // 动态窗体的录入只能走 document 委托
		"fgNodeDragMoved = false;",
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js 少了节点属性/结果坞逻辑 %q", want)
		}
	}
	for _, bad := range []string{
		"n.x = Math.max(0,", "n.y = Math.max(0,", "Math.max(0, fgScreenToWorldX",
		"var ins = document.getElementById('fgIns');",
		"fgDialog('运行测试 · Function Graph'", // 点运行绝不再弹结果窗
		`class="fg-run fg-node-dlg-run" id="fgRun"`,
		"if (first) fgOpenNodeDialog(first.id);", // 载入模板不再自动弹属性窗
	} {
		if strings.Contains(app, bad) {
			t.Errorf("app.js 还留着旧钳制 / 旧静态绑定 / 弹运行窗 %q", bad)
		}
	}

	// ③ 新 class 一律要有 CSS 规则（36 分片末尾那一段）。
	for _, want := range []string{
		".fg-nprops {", ".fg-nprop {", ".fg-nprop-k {", ".fg-nprop-v {",
		".fg-nprop-more {", ".fg-nedit {", ".fg-node-dlg {", ".fg-node-dlg-ins {",
		".fg-node-dlg-empty {", ".fg-main.fg-main-with-results {", ".fg-run-dock {",
		".fg-run-dock[hidden]", ".fg-run-dock-head {", ".fg-run-dock-body {",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("style.css 少了新 class 的规则 %q", want)
		}
	}
}
