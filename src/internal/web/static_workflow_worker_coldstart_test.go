package web

import (
	"strings"
	"testing"
)

// TestStatic_WorkerDropdownIsFilledOnPanelOpen 钉「新装用户走不到需求第一步」这一族（第 31 轮 N-17）。
//
// 病因形状：填员工候选的 wfSyncBindRow 原先只在 wfRenderEditor 里被叫到，也就是「打开了某条工作流」之后。
// 于是盘上一条工作流都没有时（新装的第一次），绑定行 #wfWorker 那一列一直是空的，界面上说的是
// 「没有可选员工，先在别处建一个员工」——员工其实存在（本机实测：HTTP 建了两名，下拉仍为 0 项），
// 这句话把「没读到」说成了「没有」。
//
// 现在的落点（批次 11，2026-11-06）：编辑器里的绑定行整族删除，员工候选只被
// 「新建工作流 / 基本信息」那一扇窗消费（16k 的 wfInfoDialog → 16f 的 wfWorkerOptsHtml）。
// 而窗是按需才开的，所以这一条判据换成两问：
//  ① openWorkflowModal 里那一次预取还在不在（面板一开就把清单读回来，窗随后随时开得动）；
//  ② 那一扇窗自己会不会在候选没备好时现拉（预取还在路上就点「＋ 新建」是冷启动的正命现场）。
func TestStatic_WorkerDropdownIsFilledOnPanelOpen(t *testing.T) {
	canvas := readSplitShard(t, wfCanvasShard2)

	// ① 打开面板这一路：预取员工清单这一句必须在。
	i := strings.Index(canvas, "function openWorkflowModal() {")
	if i < 0 {
		t.Fatal("找不到 openWorkflowModal——面板入口改名了，这一族的判据要跟着重定")
	}
	j := strings.Index(canvas[i:], "\n  }\n")
	if j < 0 {
		t.Fatal("openWorkflowModal 的函数体收不出来")
	}
	body := canvas[i : i+j]
	if !strings.Contains(body, "wfLoadWorkers();") {
		t.Fatal("面板打开时不预读员工清单：零条工作流的新装用户，新建窗里那枚下拉会一直空着")
	}
	// 绑定行那两枚旧函数已经随控件删掉；留着调用就是绑一枚不存在的下拉（绑空）。
	for _, gone := range []string{"wfBindRow();", "wfSyncBindRow();"} {
		if strings.Contains(body, gone) {
			t.Errorf("openWorkflowModal 还在叫 %s：那一枚常驻下拉已经不在这页上了", gone)
		}
	}

	// ② 窗里那枚下拉在候选为空时要自己补一次现拉。
	tree := readSplitShard(t, "static/split/app.js/16k-workflow-tree.js")
	if !strings.Contains(tree, "wfLoadWorkers().then(function () {") {
		t.Error("窗打开时不补现拉：预取还在路上就点「＋ 新建」，那一枚下拉只有「（请选择员工）」")
	}
}

// TestStatic_NewWfHeaderEntryPassesNoEvent 钉「＋ 新建」这一枚入口的实参（第 37 轮 N-22）。
//
// 病因形状：wfNewWf(folderId) 的第一形参是**目录 id**，而头部那枚「＋」把它直接交给
// addEventListener——于是点一次就是 MouseEvent 对象当 folderId 传进去，一路 JSON.stringify
// 成 {"isTrusted":true} 落进 workflow_defs.folder_id（探针实测回包就是这个字面值），
// 新建的工作流从此挂在一个不存在的目录上。右键「在此新建工作流」那条传的是真目录 id，
// 所以只有头部这一枚坏——坏得还看不见（画布照样铺、保存照样成）。
//
// 判据按整类给：整份绑定分片里凡「把 wfNewWf 直接当监听器递出去」的形状一律为零。
func TestStatic_NewWfHeaderEntryPassesNoEvent(t *testing.T) {
	bind := readSplitShard(t, "static/split/app.js/12-bind.js")
	if n := strings.Count(bind, "addEventListener('click', wfNewWf)"); n != 0 {
		t.Errorf("「＋ 新建」又把点击事件当目录 id 递进去了（命中 %d 处）：库里那枚 folder_id 会存成 {\"isTrusted\":true}", n)
	}
	if n := strings.Count(bind, "wfNewWf('')"); n != 1 {
		t.Errorf("「＋ 新建」包一层传空目录这一句出现 %d 次，应为 1（头部按钮建到根层）", n)
	}
}
