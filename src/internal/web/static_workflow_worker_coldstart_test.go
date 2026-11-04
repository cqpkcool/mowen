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
// 修复：openWorkflowModal 里显式调一次 wfSyncBindRow()，面板一开就把清单读回来。这一条钉的就是
// 那两个调用是否还在 openWorkflowModal 里（接监听 wfBindRow + 读候选 wfSyncBindRow）。
func TestStatic_WorkerDropdownIsFilledOnPanelOpen(t *testing.T) {
	canvas := readSplitShard(t, wfCanvasShard2)

	// ① 打开面板这一路：接监听 + 读候选，两句都要在。
	//    次序不钉——一句只加监听、一句只填候选，谁先谁后都不影响结果，钉它就是在钉一个等价形状。
	i := strings.Index(canvas, "function openWorkflowModal() {")
	if i < 0 {
		t.Fatal("找不到 openWorkflowModal——面板入口改名了，这一族的判据要跟着重定")
	}
	j := strings.Index(canvas[i:], "\n  }\n")
	if j < 0 {
		t.Fatal("openWorkflowModal 的函数体收不出来")
	}
	body := canvas[i : i+j]
	if !strings.Contains(body, "wfBindRow();") {
		t.Fatal("面板打开时不再接绑定行的监听（换员工就不会整批改 agentloop 候选）")
	}
	if !strings.Contains(body, "wfSyncBindRow();") {
		t.Fatal("面板打开时不读员工清单：零条工作流的新装用户，绑定行会一直是空的")
	}
}
