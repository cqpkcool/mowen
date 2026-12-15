package web

// Function Graph · 左栏两页签围栏（2026-11-11 用户裁定）。
//
// 「我的画布 / 资源树」从上下两块分区改成两枚互斥页签，皮肤统一用工作流那套
// .wf-tabs / .wf-tab / .wf-tab.active（23-workflow.css），不另造第二张皮。
// 钉三件事：① 结构与 id 不丢（两棵树、三枚动作键、搜索框、统计都还在）；
// ② 互斥由 fgSwitchTab 切 .active + hidden，且 hidden 必须显式配 display:none；
// ③ 旧分区族不许改回来 —— 那样左栏会同时出现页签与旧标题行，CSS 里残留的
//    规则也会变成没有生产者的死类。

import (
	"strings"
	"testing"
)

func TestFGraphLeftTabsAreServed(t *testing.T) {
	html := readStatic(t, "index.html")
	for _, want := range []string{
		`class="wf-tabs fg-tabs"`,
		`class="wf-tab active" type="button" data-fgtab="canvases"`,
		`class="wf-tab" type="button" data-fgtab="resources"`,
		`class="fg-tabpane" data-fgpane="canvases"`,
		`class="fg-tabpane" data-fgpane="resources" hidden`,
		`id="fgCanvasTree"`, `id="fgTree"`, `id="fgSearch"`,
		`id="fgNewFolder"`, `id="fgNewCanvas"`, `id="fgSave"`, `id="fgCount"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 少了左栏两页签结构 %q", want)
		}
	}

	app := readStatic(t, "app.js")
	for _, want := range []string{
		"function fgSwitchTab(name) {",
		`document.querySelectorAll('#modalFunctionGraph [data-fgtab]')`,
		`document.querySelectorAll('#modalFunctionGraph [data-fgpane]')`,
		"b.classList.toggle('active', b.getAttribute('data-fgtab') === name)",
		"p.hidden = p.getAttribute('data-fgpane') !== name",
		"fgSwitchTab('canvases')",
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js 少了左栏页签切换接线 %q", want)
		}
	}

	css := readStatic(t, "style.css")
	for _, want := range []string{
		".fg-tabs .wf-tab {",
		".fg-tabpane[hidden] { display: none !important; }",
		".wf-tab.active { background: var(--editor-bg)",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("style.css 少了左栏页签规则 %q", want)
		}
	}
	for _, gone := range []string{
		".fg-panel-title {", ".fg-canvastree-wrap {", ".fg-tree-divider {", ".fg-tooltree-wrap {",
	} {
		if strings.Contains(css, gone) {
			t.Errorf("style.css 又出现已退役的旧分区规则 %q", gone)
		}
	}
}
