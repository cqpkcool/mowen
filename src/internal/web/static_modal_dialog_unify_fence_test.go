package web

// 居中浮层对话框统一皮肤（2026-11-08）的静态围栏。
//
// 病形态：同一族弹窗曾经有四套内距（基线 3px / confirmDialog inline 20px 14px /
// style.css/05 给静态窗补 12px 14px / wfDialog 与 promptDialog 什么都不补），
// 用户截图里的「提炼为工作流」正文直接贴住边框。现在三段内距统一读 --dlg-* 变量：
// 默认值留给整屏覆盖区与画布，卡片族在 .modal-box 上换一档。
//
// 钉三件事：变量化基线没被改回字面值、卡片族那一档仍只有一处声明、
// 再没有谁给单张窗 inline 写死内距（一写就又长成两套皮）。

import (
	"strings"
	"testing"
)

func TestStatic_ModalDialogUnifyKeepsOnePaddingSource(t *testing.T) {
	css := readRepoFile(t, "static/split/style.css/04-tasks-modals-trace.css")
	css05 := readRepoFile(t, "static/split/style.css/05-fullscreen-config-tables.css")
	dlgJS := readRepoFile(t, "static/split/app.js/02-dialogs-ctx-usage.js")

	for _, want := range []string{
		"padding: var(--dlg-head-pad, 6px)",
		"padding: var(--dlg-body-pad, 3px)",
		"gap: var(--dlg-body-gap, 10px)",
		"padding: var(--dlg-foot-pad, 12px 14px)",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("弹窗三段基线的内距不再读 --dlg-* 变量（缺 %q）：覆盖区旧几何与卡片族会重新分叉", want)
		}
	}

	for _, want := range []string{
		"--dlg-head-pad: 13px 18px",
		"--dlg-body-pad: 18px",
		"--dlg-body-gap: 14px",
		"--dlg-foot-pad: 12px 18px",
		// style.css/23 的 .wf-boot-foot{padding-left:0} 会把左内距单独吃掉，必须显式钉回来。
		"padding-left: 18px; padding-right: 18px",
		".modal.dialog-overlay.wf-dialog-scoped > .modal-box",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("统一皮肤缺 %q：弹窗会退回贴边或半套皮", want)
		}
	}
	if n := strings.Count(css, "--dlg-body-pad: 18px"); n != 1 {
		t.Errorf("卡片族 18px 那一档声明了 %d 处，应该只有一处", n)
	}

	if !strings.Contains(css05, "padding: var(--dlg-body-pad, 12px 14px)") {
		t.Error("style.css/05 那四张静态表单窗没跟着读变量：它们会卡在旧那档 12px 14px")
	}
	if strings.Contains(dlgJS, "body.style.padding") {
		t.Error("confirmDialog 又把内距 inline 写死了：这一族应该只由 --dlg-body-pad 发号")
	}
}
