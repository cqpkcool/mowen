package web

// 首页标签式 Word 预览（2026-11-05）的静态围栏。
//
// 这一族跨了四条没有编译期联系的缝，任何一条漂了都只在用户双击一份 .docx 时安静地坏：
//   ① 入口：openFile 必须先把 .docx 交给 docxViewOpen，不能落到旧办公窗那一条；
//   ② 端点：JS 请求 / handler 注册 / RouteTable 声明三处必须同名，且后端读者是独立的 docxview；
//   ③ 标签：动态 def 必须被 workTabDef 认得、切页时必须由 docxTabApply 做互斥；
//   ④ 外观：外壳模板里八枚页签与「开始」那五组、白纸、状态栏一件都不能少；
//   ⑤ 分页：纸面是块流重排（量高通道三处齐备），不是「每张纸重铺整份 HTML 再负上移」；
//   ⑥ 页眉页脚：三枚开关真的落到每张纸的那两条带子上，带子里能录字、字存得住；
//   ⑦ 主语：量高通道里躺的是一枚枚正文块，不是后端 HTML 那层壳（壳在，分页符就翻不了页）。
//
// 判据一律读盘上分片而不是产物文件：这份前端是 go:embed 拼出来的，改了分片不重建就没有信号。

import (
	"strings"
	"testing"
)

const (
	dvJsShard     = "static/split/app.js/16l-docx-view.js"
	dvInsertShard = "static/split/app.js/16u-view-insert.js"
	dvEntryShard  = "static/split/app.js/08-files-trace.js"
	dvTabsShard   = "static/split/app.js/12f-work-tabs.js"
	dvHTMLShard   = "static/split/index.html/01f-docx-view-shell"
	dvCSSShard    = "static/split/style.css/30-docx-view.css"
	// 后端那份 HTML 的出口：它写不写那层 .dv-doc 壳，直接决定前端剥壳那一步是不是空转。
	dvRenderShard = "docxview/render.go"
)

// TestDocxViewEntryBypassesTheOldOfficeWindow ①：双击 .docx 走新预览，不再进暗色办公窗。
func TestDocxViewEntryBypassesTheOldOfficeWindow(t *testing.T) {
	js := readRepoFile(t, dvEntryShard)
	atNew := strings.Index(js, `if (/\.docx$/i.test(path || '')) { docxViewOpen(path); return; }`)
	atOld := strings.Index(js, "if (officeKindByName(path)) { OfficeView.open(path); return; }")
	if atNew < 0 {
		t.Fatal("openFile 里没有 .docx 的入口：双击一份 docx 仍会落回旧办公窗")
	}
	if atOld < 0 {
		t.Fatal("正对照失败：旧办公窗的入口找不到了，判据的先后关系无从谈起")
	}
	if !(atNew < atOld) {
		t.Error(".docx 那一句排在旧办公窗之后：officeKindByName 先把 .docx 接走了，新预览永远打不开")
	}
	if n := strings.Count(readStatic(t, "app.js"), "OfficeView.open("); n != 1 {
		t.Errorf("OfficeView.open( 出现 %d 次，期望 1 次（入口只有那一处）", n)
	}
	// 第二道闸：文件弹窗那枚「版式」页签也按 layoutReaderByName 显形，漏了这一句，
	// 从弹窗那条路仍能把 .docx 送回旧版式读者，画出另一套纸面。
	layout := readRepoFile(t, "static/split/app.js/08e-doc-layout.js")
	if !strings.Contains(layout, "if (/\\.docx$/i.test(name || '')) return null;") {
		t.Error("layoutReaderByName 没有把 .docx 挡在旧版式读者之外：文件弹窗仍能画出旧纸面")
	}
}

// TestDocxViewRouteIsWiredInThreePlacesAndIndependent ②：三处同名 + 读者不复用 wordproc。
func TestDocxViewRouteIsWiredInThreePlacesAndIndependent(t *testing.T) {
	js := readRepoFile(t, dvJsShard)
	handler := readRepoFile(t, "handler/file_handler.go")
	table := readRepoFile(t, "routes.go")
	impl := readRepoFile(t, "handler/docx_view.go")
	for name, src := range map[string]string{"16l": js, "handler": handler, "routes.go": table, "docx_view.go": impl} {
		if len(src) < 200 {
			t.Fatalf("%s 只读到 %d 字节，判定没有意义", name, len(src))
		}
	}
	if !strings.Contains(js, "'/files/docx-view?path='") {
		t.Error("前端没有请求 /files/docx-view：纸面拿不到独立的那份读者产出的 HTML")
	}
	if !strings.Contains(handler, `r.Get(p+"/:id/files/docx-view", h.filesDocxView)`) {
		t.Error("file_handler.go 没注册 files/docx-view —— 前端那一下是 404")
	}
	if !strings.Contains(table, `{"GET", "/api/ai/workers/:id/files/docx-view", "worker"}`) {
		t.Error("RouteTable 没登记 files/docx-view（表↔装配审计对它空转）")
	}
	if !strings.Contains(impl, "docxview.Read(abs)") {
		t.Error("新端点没调独立的 docxview 读者：那等于旧链换了个名字")
	}
	for _, reused := range []string{"wordproc.Default()", "docproc.", "filesDocLayout", "RenderHTML"} {
		if strings.Contains(impl, reused) {
			t.Errorf("新端点里出现 %q：旧预览的读引擎又接回来了", reused)
		}
	}
}

// TestDocxViewTabsAreManagedByWorkTabBar ③：动态标签必须走顶栏那一套开合，不许自己显隐。
func TestDocxViewTabsAreManagedByWorkTabBar(t *testing.T) {
	js := readRepoFile(t, dvJsShard)
	tabs := readRepoFile(t, dvTabsShard)
	for _, need := range []string{
		"function docxViewOpen(path)", "function dvDispose(key)", "function docxTabApply(key)",
		"workTabOpen(key)", "docxTabDefs[key]", "onClose: function () { dvDispose(key); }",
	} {
		if !strings.Contains(js, need) {
			t.Errorf("16l 缺 %q：每份 docx 一枚可关标签那条链断了一节", need)
		}
	}
	for _, need := range []string{
		"if (typeof docxTabDefs !== 'undefined' && docxTabDefs[key]) return docxTabDefs[key];",
		"if (typeof docxTabApply === 'function') docxTabApply(key);",
	} {
		if !strings.Contains(tabs, need) {
			t.Errorf("12f 缺 %q：动态标签没接进顶栏的开合/互斥", need)
		}
	}
	if strings.Contains(js, "$('#dvPanel_") || strings.Contains(js, "panel.classList.add('active')") {
		t.Error("16l 自己改了面板的显隐：栏上会留下一枚点了没反应的标签")
	}
}

// TestDocxViewShellHasWordRibbonAndPaper ④：图 1 那五组、八枚页签、白纸与状态栏。
func TestDocxViewShellHasWordRibbonAndPaper(t *testing.T) {
	html := readRepoFile(t, dvHTMLShard)
	css := readRepoFile(t, dvCSSShard)
	if !strings.Contains(html, `<template id="dvShell">`) {
		t.Error("外壳模板不在了：每份 docx 没有可 clone 的那一枚")
	}
	tabNames := []string{"开始", "插入", "设计", "布局", "引用", "邮件", "审阅", "视图"}
	for _, name := range tabNames {
		if !strings.Contains(html, `data-dv-tab=`) || !strings.Contains(html, ">"+name+"</button>") {
			t.Errorf("功能区少「%s」那一枚页签", name)
		}
	}
	for _, group := range []string{"剪贴板", "字体", "段落", "样式", "编辑"} {
		if !strings.Contains(html, `<div class="dv-group-label">`+group+`</div>`) {
			t.Errorf("「开始」那一页少「%s」那一组", group)
		}
	}
	for _, need := range []string{
		`class="dv-paper dv-measure"`, `class="dv-paper-stack"`, `class="dv-status"`,
		`data-dv-zoom="in"`, `data-dv-zoom="out"`,
		`class="dv-font-family"`, `class="dv-font-size"`,
	} {
		if !strings.Contains(html, need) {
			t.Errorf("外壳缺 %q：图 1 的那一件没了", need)
		}
	}
	for _, need := range []string{
		".dv-panel.modal.region.tabbed {", ".dv-ribbon {", ".dv-paper {", ".dv-status {",
		".dv-ribbon-page[hidden] {", ".dv-paper.dv-paged {",
	} {
		if !strings.Contains(css, need) {
			t.Errorf("30 里缺 %q：白底 Word 皮或分页/显隐的规则没有着落", need)
		}
	}
}

// TestDocxPaperIsBlockFlowPagination ⑤：分页是块流重排，不是「每张纸重铺整份 HTML 再负上移」。
//
// 为什么钉这一条：旧那台机器里每张 .dv-paper.dv-paged 都显示同一份正文，只是上移 i×一页高，
// 所以「插入分页符」在结构上不可能翻页——用户 2026-11-06 点名的正是这一件。
// 新形状是三处齐备的量高通道：外壳那枚 .dv-measure、30 里把它移出流外的那条规则、
// 以及 16l 里把块从纸上进出重排的 dvReflow。缺任何一处，症状都是「分页符没反应」。
func TestDocxPaperIsBlockFlowPagination(t *testing.T) {
	js := readRepoFile(t, dvJsShard)
	css := readRepoFile(t, dvCSSShard)
	html := readRepoFile(t, dvHTMLShard)
	for _, need := range []string{`class="dv-paper dv-measure"`, `class="dv-paper-stack"`} {
		if !strings.Contains(html, need) {
			t.Errorf("外壳缺 %q：块流分页没有那条量高通道", need)
		}
	}
	if !strings.Contains(css, ".dv-paper.dv-measure {") || !strings.Contains(css, "left: -20000px") {
		t.Error("30 里没有把量高通道移出流外的规则：底本会被当成第一页显示出来")
	}
	for _, need := range []string{
		"function dvReflow(st)", "function dvCap(st)", "function dvBlockH(",
		"function dvNewPage(", "function dvSplitTable(", "function dvSliceBlock(",
		"function dvNumberPages(", "function dvMergeFrags(", "dvAnnotate(st)",
	} {
		if !strings.Contains(js, need) {
			t.Errorf("16l 缺 %q：块流分页那台机器少一节（分页符/超长表格/页码都会跟着哑）", need)
		}
	}
	// 后端那份 HTML 只许在「纸上还没有块」时吃进去一次；出现第二处就说明又有人改成
	// 「每次重画都回读后端」——那会把用户在预览里插的东西和改过的字全部洗掉。
	if n := strings.Count(js, "d.html"); n != 1 {
		t.Errorf("后端那份 HTML 在 16l 里出现 %d 次，期望 1 次：多出来的那一处就是「整页重铺」那种假翻页", n)
	}
	if !strings.Contains(js, "dv-page-break") || !strings.Contains(css, ".dv-page-break {") {
		t.Error("分页符那条类名两头都缺：插进去的 break 块没人认，也就没人翻面")
	}
	// 文末那枚分页符也必须翻出一页。不翻的话，「没选任何东西就点分页」这一枚按下去屏上什么都不变，
	// 而那正是用户日常点它的方式——2026-11-06 那句「插入分页符没有真正的分页」的最后一块拼图。
	for _, need := range []string{"endedWithBreak = true", "if (endedWithBreak) put("} {
		if !strings.Contains(js, need) {
			t.Errorf("16l 缺 %q：文末的分页符不再翻页，插入点空着时那一枚就成了空钮", need)
		}
	}
}

// TestDocxHeadFootAreRealBands ⑥：页眉/页脚/页码是每张纸上的两条带子，不是一句回执。
//
// 用户 2026-11-06：「页眉页脚也不对」。判据按链条走：开关在状态上（headOn/footOn/pnOn）→
// dvNewPage 按开关画带子 → 带子里那条段落可录字 → 录进去的字存在 st.hf 并由 input 监听回写 →
// 页码字段由 dvNumberPages 现算真页序。断一条，纸面上就没有那两条带子。
func TestDocxHeadFootAreRealBands(t *testing.T) {
	js := readRepoFile(t, dvJsShard)
	ins := readRepoFile(t, dvInsertShard)
	css := readRepoFile(t, dvCSSShard)
	for _, need := range []string{
		"headOn: false, footOn: false, pnOn: false, hf: {}",
		"if (st.headOn)", "if (st.footOn || st.pnOn)", "dvHfPara(st, 'dv-head-para')",
		"el('span', 'dv-pagenum', '')", "function dvNumberPages(st)",
	} {
		if !strings.Contains(js, need) {
			t.Errorf("16l 缺 %q：那两条带子或页码字段没有着落", need)
		}
	}
	for _, need := range []string{
		".dv-head, .dv-foot {", ".dv-hf { margin: 0; }", ".dv-pagenum { display: block; }",
	} {
		if !strings.Contains(css, need) {
			t.Errorf("30 缺 %q：带子住在页边距里那一条没实现", need)
		}
	}
	if !strings.Contains(ins, "st.headOn = !st.headOn") || !strings.Contains(ins, "st.footOn = !st.footOn") ||
		!strings.Contains(ins, "st.pnOn = !st.pnOn") {
		t.Error("16u 的 ovHf 没有翻那三枚开关：页眉/页脚/页码三枚钮仍旧只报一句话")
	}
	if !strings.Contains(ins, "ovActivateEditable(panel, key, p)") {
		t.Error("点「页眉」没把插入点送进带子：进去了也录不了字")
	}
	if !strings.Contains(js, "ovHfRemember(panel, st.key, t)") {
		t.Error("16l 的 input 监听没回写带子里的字：下一次重排会把用户刚写的洗掉")
	}
	if !strings.Contains(ins, "st.hf[cls] = node.textContent") {
		t.Error("16u 的 ovHfRemember 没落到 st.hf：带子重建时字就没了")
	}
	// 存住之外还要当场铺：真 Word 的页眉是一整篇共用的一条（Same as Previous），
	// 只在第一页显形、别张等下一次重排，用户读到的就是「页眉只对一页生效」。
	if !strings.Contains(ins, "ovQA(panel, '.dv-paper.dv-paged:not(.dv-msg):not(.dv-measure) .' + cls)") {
		t.Error("16u 的 ovHfRemember 没把字铺到其余各张纸的同一条带子：第一页打完字，第二页仍旧空白")
	}
}

// TestDocxMeasureLaneIsBlockNotWholeDoc ⑦：量高通道里躺着的必须是一枚枚正文块，
// 不是「一整份文档那一块」。
//
// 这一条钉的是 2026-11-07 那次的根因，也是 ⑤ 那条判据够不着的一层：⑤ 只看 dvReflow 自己
// 那台机器在不在，而机器完好、喂进去的主语却是后端 HTML 外面那层 <div class="dv-doc">
// （docxview/render.go 的出口），症状仍旧一模一样——页高只跟一份巨型块比大小，分页符
// 永远「插不进块与块之间」，屏上看不到任何翻页。
//
// 所以判据跨四条缝：后端仍写那层壳 → 前端认得那两层壳名 → dvPaint 落完 HTML 当场剥壳 →
// 剥壳只在「纸上还没有块」那一次里做（做晚了会把用户插的东西一起搬空）。
func TestDocxMeasureLaneIsBlockNotWholeDoc(t *testing.T) {
	js := readRepoFile(t, dvJsShard)
	back := readRepoFile(t, dvRenderShard)
	if !strings.Contains(back, `<div class="dv-doc">`) {
		t.Error("docxview/render.go 不再写那层 .dv-doc 壳了：前端 dvUnwrapDocShell 就变成空转，" +
			"两处必须一起改，别只动一头")
	}
	if !strings.Contains(js, "function dvUnwrapDocShell(lane)") {
		t.Error("16l 缺 dvUnwrapDocShell 的声明：后端那层壳没人剥，整份文档在分页机器里就是一块")
	}
	// 剥壳必须紧跟在「后端 HTML 落进通道」那一行后面，而且在同一次落盘里。
	lane := ovBetween(t, js, "if (!dvQA(st.panel, '.dv-paper.dv-paged:not(.dv-msg) .dv-doc').length && !lane.children.length) {", "\n    }\n")
	for _, need := range []string{"lane.innerHTML = d.html || '';", "dvUnwrapDocShell(lane);"} {
		if !strings.Contains(lane, need) {
			t.Errorf("16l 首次落盘那一段缺 %q：壳没在落盘当场剥掉，分页符就又只在块流外兜圈", need)
		}
	}
	// 认壳的那两个类名要跟后端/通道两边都对得上：只认 .dv-doc 会漏掉 .dv-body 那一支。
	// 「只有壳这一块」那道闸也钉住：把它改成永真/永假，剥壳就成了空操作，症状回到分页符不翻页。
	for _, need := range []string{"contains('dv-doc')", "contains('dv-body')", "kids.length !== 1"} {
		if !strings.Contains(js, need) {
			t.Errorf("dvUnwrapDocShell 缺 %s：那一种壳没被认出来，剥壳就成了空操作", need)
		}
	}
	// 只搬一次：lane.children.length 那道闸在，第二次重画不许再把屏上的块重排进通道。
	if n := strings.Count(js, "dvUnwrapDocShell(lane);"); n != 1 {
		t.Errorf("dvUnwrapDocShell 的调用在 16l 里有 %d 处，期望 1 处：多出来的那一次会把用户插进去的东西当壳内容搬来搬去", n)
	}
}
