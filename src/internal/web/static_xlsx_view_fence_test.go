package web

// 首页标签式 Excel 预览（2026-11-06）的静态围栏。
//
// 与 docx / pptx 那两本同形，跨了四条没有编译期联系的缝，任何一条漂了都只在用户双击一份
// Excel 时安静地坏：
//   ① 入口：openFile 必须先把六形交给 xlsxViewOpen，不能落到旧办公窗那一条；
//      老版式读者那枚判据（layoutReaderByName）也不认六形，否则文件弹窗「版式」页签仍画旧网格。
//   ② 端点：JS 请求 / handler 注册 / RouteTable 声明三处必须同名，且后端读者是独立的 xlsxview；
//   ③ 标签：动态 def 必须被 workTabDef 认得、切页时必须由 xlsxTabApply 做互斥；
//   ④ 外观：外壳模板里八枚页签与「开始」那七组、编辑栏、网格、表签栏、状态栏一件都不能少。
//
// 判据一律读盘上分片而不是产物文件：这份前端是 go:embed 拼出来的，改了分片不重建就没有信号。

import (
	"strings"
	"testing"
)

const (
	xvJsShard     = "static/split/app.js/16n-xlsx-view.js"
	xvEntryShard  = "static/split/app.js/08-files-trace.js"
	xvTabsShard   = "static/split/app.js/12f-work-tabs.js"
	xvLayoutShard = "static/split/app.js/08e-doc-layout.js"
	xvHTMLShard   = "static/split/index.html/01h-xlsx-view-shell"
	xvCSSShard    = "static/split/style.css/32-xlsx-view.css"
)

// TestXlsxViewEntryBypassesTheOldOfficeWindow ①：双击 Excel 六形走新预览，不再进暗色办公窗。
func TestXlsxViewEntryBypassesTheOldOfficeWindow(t *testing.T) {
	js := readRepoFile(t, xvEntryShard)
	const entry = `if (/\.(xlsx|xlsm|xlt|xltm|xlam|xls)$/i.test(path || '')) { xlsxViewOpen(path); return; }`
	atNew := strings.Index(js, entry)
	atOld := strings.Index(js, "if (officeKindByName(path)) { OfficeView.open(path); return; }")
	if atNew < 0 {
		t.Fatal("openFile 里没有 Excel 六形的入口：双击一份 xlsx 仍会落回旧办公窗")
	}
	if atOld < 0 {
		t.Fatal("正对照失败：旧办公窗的入口找不到了，判据的先后关系无从谈起")
	}
	if !(atNew < atOld) {
		t.Error("Excel 那一句排在旧办公窗之后：officeKindByName 先把 xlsx 接走了，新预览永远打不开")
	}
	if n := strings.Count(readStatic(t, "app.js"), "OfficeView.open("); n != 1 {
		t.Errorf("OfficeView.open( 出现 %d 次，期望 1 次（入口只有那一处）", n)
	}
	layout := readRepoFile(t, xvLayoutShard)
	const gate = `if (/\.(xlsx|xlsm|xlt|xltm|xlam|xls)$/i.test(name || '')) return null;`
	if !strings.Contains(layout, gate) {
		t.Error("layoutReaderByName 没有把 Excel 六形挡在旧版式读者之外：文件弹窗仍能画出旧网格")
	}
}

// TestXlsxViewRouteIsWiredInThreePlacesAndIndependent ②：三处同名 + 读者不复用 sheetproc.Render。
func TestXlsxViewRouteIsWiredInThreePlacesAndIndependent(t *testing.T) {
	js := readRepoFile(t, xvJsShard)
	handler := readRepoFile(t, "handler/file_handler.go")
	table := readRepoFile(t, "routes.go")
	impl := readRepoFile(t, "handler/xlsx_view.go")
	reader := readRepoFile(t, "xlsxview/render.go")
	for name, src := range map[string]string{"16n": js, "handler": handler, "routes.go": table, "xlsx_view.go": impl, "xlsxview/render.go": reader} {
		if len(src) < 200 {
			t.Fatalf("%s 只读到 %d 字节，判定没有意义", name, len(src))
		}
	}
	if !strings.Contains(js, "'/files/xlsx-view?path='") {
		t.Error("前端没有请求 /files/xlsx-view：网格拿不到独立读者产出的 HTML")
	}
	if !strings.Contains(handler, `r.Get(p+"/:id/files/xlsx-view", h.filesXlsxView)`) {
		t.Error("file_handler.go 没注册 files/xlsx-view —— 前端那一下是 404")
	}
	if !strings.Contains(table, `{"GET", "/api/ai/workers/:id/files/xlsx-view", "worker"}`) {
		t.Error("RouteTable 没登记 files/xlsx-view（表↔装配审计对它空转）")
	}
	if !strings.Contains(impl, "xlsxview.Read(abs)") {
		t.Error("新端点没调独立的 xlsxview 读者：那等于旧链换了个名字")
	}
	for _, reused := range []string{"sheetproc.Render(", "filesDocLayout", "layoutReaders", "doc_preview"} {
		if strings.Contains(impl, reused) {
			t.Errorf("新端点里出现 %q：旧预览的读引擎又接回来了", reused)
		}
	}
	// OOXML 五形必须自己逐格读，不许把 sheetproc.Render 接进这一侧；
	// 旧 .xls 二进制那一形是唯一例外，住在 legacy.go 里并由围栏单独点名。
	if !strings.Contains(reader, "excelize.OpenFile(abs)") || !strings.Contains(reader, `class="xv-cell"`) {
		t.Error("xlsxview 没有自己的逐格读数与 xv-* DOM：新预览就成了旧网格换皮")
	}
	if strings.Contains(reader, "sheetproc.") {
		t.Error("OOXML 那一路接回了 sheetproc：与 wordproc/slideproc 那两族同一次漂移")
	}
}

// TestXlsxViewTabsAreManagedByWorkTabBar ③：动态标签必须走顶栏那一套开合，不许自己显隐。
func TestXlsxViewTabsAreManagedByWorkTabBar(t *testing.T) {
	js := readRepoFile(t, xvJsShard)
	tabs := readRepoFile(t, xvTabsShard)
	for _, need := range []string{
		"function xlsxViewOpen(path)", "function xvDispose(key)", "function xlsxTabApply(key)",
		"workTabOpen(key)", "xlsxTabDefs[key]", "onClose: function () { xvDispose(key); }",
	} {
		if !strings.Contains(js, need) {
			t.Errorf("16n 缺 %q：每份 Excel 一枚可关标签那条链断了一节", need)
		}
	}
	for _, need := range []string{
		"if (typeof xlsxTabDefs !== 'undefined' && xlsxTabDefs[key]) return xlsxTabDefs[key];",
		"if (typeof xlsxTabApply === 'function') xlsxTabApply(key);",
	} {
		if !strings.Contains(tabs, need) {
			t.Errorf("12f 缺 %q：动态标签没接进顶栏的开合/互斥", need)
		}
	}
	if strings.Contains(js, "$('#xvPanel_") || strings.Contains(js, "panel.classList.add('active')") {
		t.Error("16n 自己改了面板的显隐：栏上会留下一枚点了没反应的标签")
	}
}

// TestXlsxViewShellHasExcelRibbonAndGrid ④：图 1 那七组、八枚页签、编辑栏、网格与状态栏。
func TestXlsxViewShellHasExcelRibbonAndGrid(t *testing.T) {
	html := readRepoFile(t, xvHTMLShard)
	css := readRepoFile(t, xvCSSShard)
	if !strings.Contains(html, `<template id="xvShell">`) {
		t.Error("外壳模板不在了：每份 Excel 没有可 clone 的那一枚")
	}
	tabNames := []string{"开始", "插入", "页面布局", "公式", "数据", "审阅", "视图", "帮助"}
	for _, name := range tabNames {
		if !strings.Contains(html, `data-xv-tab=`) || !strings.Contains(html, ">"+name+"</button>") {
			t.Errorf("功能区少「%s」那一枚页签", name)
		}
	}
	for _, group := range []string{"剪贴板", "字体", "对齐方式", "数字", "样式", "单元格", "编辑"} {
		if !strings.Contains(html, `<div class="xv-group-label">`+group+`</div>`) {
			t.Errorf("「开始」那一页少「%s」那一组", group)
		}
	}
	for _, need := range []string{
		`class="xv-formula"`, `class="xv-namebox"`, `class="xv-formula-input"`,
		`class="xv-workspace"`, `class="xv-scroll"`, `class="xv-sheet-tabs"`,
		`class="xv-status"`, `data-xv-zoom="in"`, `data-xv-zoom="out"`,
	} {
		if !strings.Contains(html, need) {
			t.Errorf("外壳缺 %q：图 1 的那一件没了", need)
		}
	}
	for _, need := range []string{
		".xv-panel.modal.region.tabbed {", ".xv-ribbon {", ".xv-sheet {", ".xv-status {",
		".xv-ribbon-page[hidden] {", ".xv-cell {", ".xv-tbl {",
	} {
		if !strings.Contains(css, need) {
			t.Errorf("32 里缺 %q：白底 Excel 皮或网格/显隐的规则没有着落", need)
		}
	}
}
