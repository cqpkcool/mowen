package web

// 首页标签式 PowerPoint 预览（2026-11-05）的静态围栏。
//
// 与 docx 那本同形，跨了四条没有编译期联系的缝，任何一条漂了都只在用户双击一份 .pptx 时安静地坏：
//   ① 入口：openFile 必须先把 .pptx 交给 pptxViewOpen，不能落到旧办公窗那一条；
//   ② 端点：JS 请求 / handler 注册 / RouteTable 声明三处必须同名，且后端读者是独立的 pptxview；
//   ③ 标签：动态 def 必须被 workTabDef 认得、切页时必须由 pptxTabApply 做互斥；
//   ④ 外观：外壳模板里八枚页签与「开始」那七组、左栏缩略图、白纸、状态栏一件都不能少。
//
// 判据一律读盘上分片而不是产物文件：这份前端是 go:embed 拼出来的，改了分片不重建就没有信号。

import (
	"strings"
	"testing"
)

const (
	pvJsShard     = "static/split/app.js/16m-pptx-view.js"
	pvEntryShard  = "static/split/app.js/08-files-trace.js"
	pvTabsShard   = "static/split/app.js/12f-work-tabs.js"
	pvLayoutShard = "static/split/app.js/08e-doc-layout.js"
	pvHTMLShard   = "static/split/index.html/01g-pptx-view-shell"
	pvCSSShard    = "static/split/style.css/31-pptx-view.css"
)

// TestPptxViewEntryBypassesTheOldOfficeWindow ①：双击 .pptx 走新预览，不再进暗色办公窗。
func TestPptxViewEntryBypassesTheOldOfficeWindow(t *testing.T) {
	js := readRepoFile(t, pvEntryShard)
	atNew := strings.Index(js, `if (/\.pptx$/i.test(path || '')) { pptxViewOpen(path); return; }`)
	atOld := strings.Index(js, "if (officeKindByName(path)) { OfficeView.open(path); return; }")
	if atNew < 0 {
		t.Fatal("openFile 里没有 .pptx 的入口：双击一份 pptx 仍会落回旧办公窗")
	}
	if atOld < 0 {
		t.Fatal("正对照失败：旧办公窗的入口找不到了，判据的先后关系无从谈起")
	}
	if !(atNew < atOld) {
		t.Error(".pptx 那一句排在旧办公窗之后：officeKindByName 先把 .pptx 接走了，新预览永远打不开")
	}
	if n := strings.Count(readStatic(t, "app.js"), "OfficeView.open("); n != 1 {
		t.Errorf("OfficeView.open( 出现 %d 次，期望 1 次（入口只有那一处）", n)
	}
	// 第二道闸：老版式读者那枚判据也不认 .pptx，否则文件弹窗「版式」页签仍能画出旧画布，
	// 而 officeKindByName 反查的正是这一句——两处合起来才是「老预览整条不可达」。
	layout := readRepoFile(t, pvLayoutShard)
	if !strings.Contains(layout, "if (/\\.pptx$/i.test(name || '')) return null;") {
		t.Error("layoutReaderByName 没有把 .pptx 挡在旧版式读者之外：文件弹窗仍能画出旧画布")
	}
}

// TestPptxViewRouteIsWiredInThreePlacesAndIndependent ②：三处同名 + 读者不复用 slideproc。
func TestPptxViewRouteIsWiredInThreePlacesAndIndependent(t *testing.T) {
	js := readRepoFile(t, pvJsShard)
	handler := readRepoFile(t, "handler/file_handler.go")
	table := readRepoFile(t, "routes.go")
	impl := readRepoFile(t, "handler/pptx_view.go")
	for name, src := range map[string]string{"16m": js, "handler": handler, "routes.go": table, "pptx_view.go": impl} {
		if len(src) < 200 {
			t.Fatalf("%s 只读到 %d 字节，判定没有意义", name, len(src))
		}
	}
	if !strings.Contains(js, "'/files/pptx-view?path='") {
		t.Error("前端没有请求 /files/pptx-view：纸面拿不到独立的那份读者产出的 HTML")
	}
	if !strings.Contains(handler, `r.Get(p+"/:id/files/pptx-view", h.filesPptxView)`) {
		t.Error("file_handler.go 没注册 files/pptx-view —— 前端那一下是 404")
	}
	if !strings.Contains(table, `{"GET", "/api/ai/workers/:id/files/pptx-view", "worker"}`) {
		t.Error("RouteTable 没登记 files/pptx-view（表↔装配审计对它空转）")
	}
	if !strings.Contains(impl, "pptxview.Read(abs)") {
		t.Error("新端点没调独立的 pptxview 读者：那等于旧链换了个名字")
	}
	for _, reused := range []string{"slideproc.", "filesDocLayout", "Render(", "doc_preview"} {
		if strings.Contains(impl, reused) {
			t.Errorf("新端点里出现 %q：旧预览的读引擎又接回来了", reused)
		}
	}
}

// TestPptxViewTabsAreManagedByWorkTabBar ③：动态标签必须走顶栏那一套开合，不许自己显隐。
func TestPptxViewTabsAreManagedByWorkTabBar(t *testing.T) {
	js := readRepoFile(t, pvJsShard)
	tabs := readRepoFile(t, pvTabsShard)
	for _, need := range []string{
		"function pptxViewOpen(path)", "function pvDispose(key)", "function pptxTabApply(key)",
		"workTabOpen(key)", "pptxTabDefs[key]", "onClose: function () { pvDispose(key); }",
	} {
		if !strings.Contains(js, need) {
			t.Errorf("16m 缺 %q：每份 pptx 一枚可关标签那条链断了一节", need)
		}
	}
	for _, need := range []string{
		"if (typeof pptxTabDefs !== 'undefined' && pptxTabDefs[key]) return pptxTabDefs[key];",
		"if (typeof pptxTabApply === 'function') pptxTabApply(key);",
	} {
		if !strings.Contains(tabs, need) {
			t.Errorf("12f 缺 %q：动态标签没接进顶栏的开合/互斥", need)
		}
	}
	if strings.Contains(js, "$('#pvPanel_") || strings.Contains(js, "panel.classList.add('active')") {
		t.Error("16m 自己改了面板的显隐：栏上会留下一枚点了没反应的标签")
	}
}

// TestPptxViewShellHasImpressRibbonAndCanvas ④：图 1 那七组、八枚页签、左栏、白纸与状态栏。
func TestPptxViewShellHasImpressRibbonAndCanvas(t *testing.T) {
	html := readRepoFile(t, pvHTMLShard)
	css := readRepoFile(t, pvCSSShard)
	if !strings.Contains(html, `<template id="pvShell">`) {
		t.Error("外壳模板不在了：每份 pptx 没有可 clone 的那一枚")
	}
	tabNames := []string{"开始", "插入", "动画", "切换", "幻灯片放映", "审阅", "视图", "设计"}
	for _, name := range tabNames {
		if !strings.Contains(html, `data-pv-tab=`) || !strings.Contains(html, ">"+name+"</button>") {
			t.Errorf("功能区少「%s」那一枚页签", name)
		}
	}
	for _, group := range []string{"剪贴板", "新建", "字体", "段落", "插入", "幻灯片", "视图"} {
		if !strings.Contains(html, `<div class="pv-group-label">`+group+`</div>`) {
			t.Errorf("「开始」那一页少「%s」那一组", group)
		}
	}
	for _, need := range []string{
		`class="pv-thumb-pane"`, `class="pv-stage"`, `class="pv-status"`,
		`data-pv-zoom="in"`, `data-pv-zoom="out"`, `class="pv-font-family"`, `class="pv-font-size"`,
	} {
		if !strings.Contains(html, need) {
			t.Errorf("外壳缺 %q：图 1 的那一件没了", need)
		}
	}
	for _, need := range []string{
		".pv-panel.modal.region.tabbed {", ".pv-ribbon {", ".pv-slide {", ".pv-status {",
		".pv-ribbon-page[hidden] {", ".pv-thumb-paper {", ".pv-shape {",
	} {
		if !strings.Contains(css, need) {
			t.Errorf("31 里缺 %q：白底 PPT 皮或画布/显隐的规则没有着落", need)
		}
	}
}

// TestPptxViewCSSStylesSmartArt ⑤：后端把 drawingN.xml 摊成形状后，三枚新容器必须有样式。
func TestPptxViewCSSStylesSmartArt(t *testing.T) {
	css := readRepoFile(t, pvCSSShard)
	for _, need := range []string{
		".pv-diagram {", ".pv-diagram-shape {", ".pv-diagram-shape .pv-text {", ".pv-diagram-img {",
	} {
		if !strings.Contains(css, need) {
			t.Errorf("31 里缺 %q：SmartArt 形状会退回无定位的普通 div", need)
		}
	}
}
