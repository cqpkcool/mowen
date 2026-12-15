package web

import (
	"strings"
	"testing"
)

// 员工候选的读取侧所在分片（批次 11 之后顶行下拉整族删除，读清单这一半留在 16f）。
const wfDropdownShard = "static/split/app.js/16f-workflow.js"

// TestStatic_WorkflowDropdownFailuresAreNamed 钉住「读失败被画成没有数据」这一族的形状。
//
// 批次 11 换了出口：员工那一格不再是编辑器顶行的常驻下拉，而是「新建／基本信息」窗里那枚（16k）。
// 于是旧尺子里的「下拉被显式禁用」也随之换形——现在坏读的可见出口有两处：
// 窗里那一枚下拉念病因（static_workflow_stale_read_fence_test.go 钉候选的拼法），
// 以及「确定」按不下去时那句拒绝得分清是服务的锅还是没人选（本文件）。
// 第二枚 agentloop 下拉连同它的「清单读不出来」那一句已于 2026-11-05 整族删除（运行期没人读）。
func TestStatic_WorkflowDropdownFailuresAreNamed(t *testing.T) {
	src := readSplitShard(t, wfDropdownShard)
	tree := readSplitShard(t, wfTreeShard)

	// ① 取病因那一步不许退回光秃秃的失败支：接不住错误对象，后面两处出口都只能念一句空话。
	load := wfBetweenN67(t, src, "  function wfLoadWorkers() {", "  function wfWorkerOptsHtml(")
	if n := strings.Count(load, "catch(function () {"); n != 0 {
		t.Fatalf("读员工清单的失败支不接错误对象（命中 %d 处）：病因这一路从这一步就断了", n)
	}
	countNeedle(t, load, "wfWorkersCause = (e && e.message) || '服务未响应';", 1)

	// ② 「必填」现在落在按钮上：没员工就不许 POST 出一条行。
	//    旧形状是 disabled（点了也没值），新形状是拒绝——顺序闸保的就是「闸在写之前」，
	//    闸挪到 POST 之后等于没有闸：行已经生成了，屏上只多一句红字。
	gate := wfBetweenN67(t, tree, "    okBtn.addEventListener('click', function () {", "      if (isNew) {")
	need := strings.Index(gate, "if (!wid) {")
	if need < 0 {
		t.Fatal("窗里不校验执行员工：必填这一条（用户 2026-11-06 裁定「不选不给确定」）没生效")
	}
	if !strings.Contains(gate, "say(wfWorkersCause") {
		t.Fatal("缺员工那句拒绝不看候选读数：一次坏读会被念成「你没选员工」")
	}

	// ③ 两档念法各恰好一处——「读不出来」与「没人选」不许合成一句（口径②）。
	countNeedle(t, tree, "'员工列表读不出来：' + wfWorkersCause", 1)
	countNeedle(t, tree, "'执行员工要选一位（不选就没有人来跑这张画布）'", 1)
	// disabled 那一族整删：窗里再禁下拉就是第二把尺子，而它禁不掉「确定」（② 才是闸）。
	if n := strings.Count(tree, "disabled"); n != 0 {
		t.Errorf("16k 里出现 disabled（%d 处）：这一族的可见出口已换成按钮拒绝，禁用下拉只会被当成「没有员工」", n)
	}
}
