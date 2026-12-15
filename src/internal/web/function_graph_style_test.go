package web

// Function Graph · 参考页（skill-node-editor.html）风格迁移围栏（2026-11-11）。
//
// 用户裁定「录入框、节点字体、按钮、布局都按这张页面」：石板蓝色板收在 36 分片的 --sk-*
// 变量里，主界面靠 #modalFunctionGraph 作用域内的规则换皮，四扇 FG 弹窗靠 fgDialog() 挂
// .fg-dialog 后吃同一组变量。**不覆盖 :root 的 Darcula 变量**是刻意的——全站几十张窗共用
// 那组变量，改一处就全变色。这条围栏钉住色板出处、关键几何与两处容易被「整理 CSS」抹掉的
// 特异性链；真机外观由 tmp/verify_fgraph_style.js 覆盖。

import (
	"strings"
	"testing"
)

func TestFGraphSkillEditorStyleIsServed(t *testing.T) {
	css := readStatic(t, "style.css")
	for _, want := range []string{
		// ① 局部色板：只新增 --sk-*，不许回头改 :root 的 Darcula 值
		"--sk-font:", "--sk-panel: #20282e", "--sk-input: #11191f",
		"--sk-btn: #303a42", "--sk-canvas: #151e24", "--sk-mint: #9bd5c9",
		"#modalFunctionGraph { font-family: var(--sk-font); font-size: 12px;",
		// ② 布局：40px 工具条 / 36px 面板头 / 4px 缝。
		//    画布外观 2026-11-11 由用户重新裁定为「无限画布 + Worker Agent Loop 那种方格」，
		//    原先的行内两条（点阵 radial-gradient / margin-right + 边框）已作废，
		//    新判据独立在 function_graph_infinite_canvas_test.go，别在这里再钉回去。
		"height: 40px; flex: 0 0 40px", "height: 36px; flex: 0 0 36px",
		"padding: 4px; background: var(--sk-app)",
		// ③ 按钮 / 录入框：4px 圆角同款皮，聚焦边必须补齐 :not() 链
		"#modalFunctionGraph .btn {", "#modalFunctionGraph .btn.primary {",
		"#modalFunctionGraph input:not([type=checkbox]):not([type=range]):not([type=file]):focus",
		// ④ 节点卡：7px 圆角 + 30px 彩色标题条
		".fg-node { position: absolute;", "border-radius: 7px; background: var(--sk-node)",
		".fg-nhead { height: 30px; box-sizing: border-box;",
		".fg-node-io .fg-nhead { background: var(--sk-head-blue); }",
		// ⑤ 四扇 FG 弹窗同款：外壳、录入框、底栏按钮
		".modal.dialog-overlay.fg-dialog > .modal-box {",
		".modal.dialog-overlay.fg-dialog > .modal-box > .modal-body input:focus",
		".fg-dialog .modal-foot .btn {",
		".fg-dialog .modal-foot .btn.primary {",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("style.css 少了参考页风格规则 %q", want)
		}
	}

	app := readStatic(t, "app.js")
	for _, want := range []string{
		"function fgDialog(title, width, bodyHtml) {",
		"ov.classList.add('fg-dialog')",
		"fgDialog('Function Graph · 用法', 680, body)",
		"fgDialog('AI 生成函数 · Function Graph', 560, body)",
		"fgDialog('Function Graph · 内置模板（'",
		"fgDialog('载入内置模板', 420,",
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js 少了 FG 弹窗换皮接线 %q", want)
		}
	}
	// 四处调用必须走 fgDialog，不许有人图省事直接改回 wfDialog（弹窗会退回棕壳 + 蓝按钮）。
	if strings.Count(app, "fgDialog(") < 5 {
		t.Errorf("fgDialog 调用数不足：helper + 四扇弹窗应在 app.js 里留 5 处")
	}

	// 左栏标题 2026-11-11 由用户裁定搬进「我的画布 / 资源树」两枚页签：旧面板标题与上下
	// 两块分区整族退役，结构判据改在 function_graph_tabs_test.go（需求变更要同步改契约）。
	if !strings.Contains(readStatic(t, "index.html"), `class="wf-tabs fg-tabs"`) {
		t.Error("index.html 少了左栏两页签（样式不再与工作流 .wf-tabs 统一）")
	}
}
