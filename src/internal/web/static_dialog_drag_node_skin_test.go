package web

// 运行时弹窗「可拖动 + 节点化皮肤」围栏（2026-11-12）。
//
// 用户裁定：.modal.dialog-overlay 这一类弹出窗要能拖（拖标题条整扇走），标题条照画布节点卡
// .fg-nhead 那款（蓝绿底 + 薄荷三角 + 粗体名 + 细 ×），整窗方角、不要圆角与金色描边框，
// 底栏与标题条同高同色，底栏按钮方角同款、收成 24px。
//
// 三个容易被「整理代码」抹掉的点：
//   ① 拖动必须走 document 委托（一处覆盖 wfDialog / confirmDialog / promptDialog），
//      不许退回「只在某个工厂里接线」——那会留下一批换了皮却拖不动的窗。
//   ② 04 分片那三条 :is() 不能再把 .modal.dialog-overlay 列进去：ID 选择子会把 :is()
//      提到 (1,2,0)，运行时窗的标题字号与 × 尺寸就再也压不回来（静态小窗外观不变）。
//   ③ 位移只写 transform，不许改成 left/top 定位（.modal 是 flex 居中，改定位窗会跳）。

import (
	"strings"
	"testing"
)

func TestStatic_RuntimeDialogsAreDraggableAndNodeSkinned(t *testing.T) {
	app := readStatic(t, "app.js")
	css := readStatic(t, "style.css")
	css04 := readRepoFile(t, "static/split/style.css/04-tasks-modals-trace.css")

	for _, want := range []string{
		"bindRuntimeDialogDrag",
		"document.addEventListener('pointerdown'",
		"document.addEventListener('pointermove'",
		"document.addEventListener('pointerup', finish)",
		"document.addEventListener('pointercancel', finish)",
		".modal.dialog-overlay > .modal-box > .modal-head",
		"head.setPointerCapture(e.pointerId)",
		"st.head.isConnected",
		"box.style.transform = 'translate('",
		"classList.add('dlg-dragging')",
		"classList.remove('dlg-dragging')",
		"r.right < 80",
	} {
		if !strings.Contains(app, want) {
			t.Errorf("运行时弹窗拖动接线少了 %q：会退回「弹出窗拖不动」", want)
		}
	}

	for _, want := range []string{
		"content: '◀'; flex: none; color: var(--sk-mint)",
		"height: 32px; box-sizing: border-box; flex: 0 0 32px",
		"background: var(--sk-head-blue); border-bottom: 1px solid var(--sk-node-line)",
		"height: 24px; box-sizing: border-box; padding: 0 12px",
		".modal.dialog-overlay > .modal-box > .modal-foot .btn.primary {",
		".modal.dialog-overlay > .modal-box.dlg-dragging {",
		// 2026-11-11 那轮围栏钉住的 FG 专属选择器，别顺手删掉。
		".modal.dialog-overlay.fg-dialog > .modal-box {",
		".fg-dialog .modal-foot .btn {",
		".fg-dialog .modal-foot .btn.primary {",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("节点化皮肤少了 %q", want)
		}
	}
	if strings.Count(css, "border-radius: 0;") < 4 {
		t.Error("整窗 / × / 底栏按钮的方角声明不足：会退回圆角卡片")
	}

	if strings.Contains(css04, ":is(.modal.dialog-overlay, #modalRpCreate") {
		t.Error("04 的 :is() 又把 .modal.dialog-overlay 列回去了：(1,2,0) 会压住节点化标题条")
	}
	for _, want := range []string{
		":is(#modalRpCreate, #modalRpEdit, #modalModelForm, #modalModel, #modalRolePicker)",
		"--dlg-body-pad: 18px",
	} {
		if !strings.Contains(css04, want) {
			t.Errorf("04 分片统一皮肤缺 %q", want)
		}
	}

	// 只在这段 helper 里查：别处（画布节点、右键菜单）合法地写 style.left / style.top。
	from := strings.Index(app, "function bindRuntimeDialogDrag")
	to := strings.Index(app, "// ==================== 自定义对话框")
	if from < 0 || to < from {
		t.Fatal("找不到拖动 helper 的完整段落，无法核对其位移写法")
	}
	seg := app[from:to]
	if strings.Contains(seg, "box.style.left") || strings.Contains(seg, "box.style.top") {
		t.Error("拖动改成 left/top 定位了：.modal 是 flex 居中，窗会跳")
	}
}
