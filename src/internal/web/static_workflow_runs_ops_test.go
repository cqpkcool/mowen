package web

// 运行记录页「删除 / 状态 / 终止」的接线围栏。
//
// 这一族最危险的退化不是接口报错，而是「按钮点了没反应」与「点了返回 200 但员工照跑」：
// 后者的根因在 runner 的 RunOptions 没带 CancelCh，前端单测和 DELETE 接口测试都照绿。
// 所以这里把跨文件的那条线单独钉住，e2e 只负责真机表象。

import (
	"strings"
	"testing"
)

const (
	runsOpsShard  = "static/split/app.js/16x-workflow-runs-ops.js"
	runsOpsCanvas = "static/split/app.js/16f-workflow.js"
	runsOpsBind   = "static/split/app.js/12-bind.js"
	runsOpsModal  = "static/split/index.html/01d-workflow-modal"
	runsOpsCSS    = "static/split/style.css/23-workflow.css"
)

func runsOpsNeed(t *testing.T, src, needle, why string) {
	t.Helper()
	if !strings.Contains(src, needle) {
		t.Fatalf("缺 %q：%s", needle, why)
	}
}

// TestStatic_WorkflowRunsOpsAreWired 六处落点少一处，界面就少一个能点的出口。
func TestStatic_WorkflowRunsOpsAreWired(t *testing.T) {
	modal := readSplitShard(t, runsOpsModal)
	runsOpsNeed(t, modal, `id="wfClearRuns"`, "运行记录页没有「清空记录」按钮")
	runsOpsNeed(t, modal, `id="wfRunWorkerState"`, "运行记录页没有员工运行状态条")

	canvas := readSplitShard(t, runsOpsCanvas)
	runsOpsNeed(t, canvas, "<th>操作</th>", "运行记录表没有「操作」列")
	runsOpsNeed(t, canvas, "data-wfrun-del=", "每行没有可点的删除按钮")
	runsOpsNeed(t, canvas, "wfDeleteRun(id,", "删除按钮没接到删除函数")
	// 状态条改吃台账回包（wfRenderRunState(runs)），不再在拉记录时另起一趟员工级查询：
	// 后者的 running 没有 workflow_id 维度，会把同员工别的工作流一起当成「这条在跑」。
	runsOpsNeed(t, canvas, "wfRenderRunState(runs);", "拉运行记录时没把台账回包交给状态条，会退回按员工扫全部在飞 run")
	runsOpsNeed(t, canvas, "dispatched: ['派发中'", "运行记录表没画出在飞态，派发成功会被读成执行完成")
	runsOpsNeed(t, canvas, "r.phase === 'dispatched' ? '进行中'", "在飞行还显示派发那几毫秒的耗时，不是真实执行时长")

	ops := readSplitShard(t, runsOpsShard)
	runsOpsNeed(t, ops, "function wfClearRuns()", "清空函数不在新分片里")
	runsOpsNeed(t, ops, "function wfDeleteRun(", "删单条函数不在新分片里")
	runsOpsNeed(t, ops, "function wfLoadWorkerRunState()", "员工状态读取不在新分片里")
	runsOpsNeed(t, ops, "wfLoadRuns(wfEdit.id)", "状态条刷新没重拉台账，会一直显示上一次的 phase")
	runsOpsNeed(t, ops, "function wfStopRuns()", "终止执行函数不在新分片里")
	runsOpsNeed(t, ops, "confirmDialog(", "删除 / 终止没走页面内确认（原生 confirm 被围栏禁）")

	bind := readSplitShard(t, runsOpsBind)
	runsOpsNeed(t, bind, "$('#wfClearRuns').addEventListener('click', wfClearRuns)", "清空按钮没绑事件")

	css := readSplitShard(t, runsOpsCSS)
	runsOpsNeed(t, css, "td.wf-run-summary", "摘要列样式还在依赖 td:last-child（加了操作列会错位）")
	runsOpsNeed(t, css, ".wf-run-worker-busy", "运行中没有可读样式")
}

// TestStatic_WorkflowRunCancellationIsWired 工作流派发的 run 必须进取消索引。
// engine_run.go 只在 opts.CancelCh != nil 时登记；空 RunOptions 会让所有 Cancel* 变空操作。
func TestStatic_WorkflowRunCancellationIsWired(t *testing.T) {
	runner := readRepoFile(t, "../workflow/runner_applypilot.go")
	countNeedle(t, runner, "func replayRunOptions(", 1)
	runsOpsNeed(t, runner, "CancelCh:  make(chan struct{})", "派发没带取消通道，终止按钮回 200 也是空操作")
	runsOpsNeed(t, runner, "CancelKey: loopsvc.CancelKey(", "派发没带会话级取消键，按会话停会打掉别的运行")
	countNeedle(t, runner, "replayRunOptions(wf, workerID, p)", 2) // runReplay + runGeneric 两条派发
	runsOpsNeed(t, runner, "opts.TaskID = p.ID", "台账 id 没写进 LoopRun.TaskID，两表还是 join 不上")
	runsOpsNeed(t, runner, "opts.OnComplete = func(", "没把 agentloop 终态接回执行台账")
	if strings.Contains(runner, "loopsvc.RunOptions{}") {
		t.Fatal("又出现空 RunOptions 派发：那一轮 agentloop run 不在取消索引里，终止按钮会变成假的")
	}

	ops := readSplitShard(t, runsOpsShard)
	// 状态条改读执行台账：phase=dispatched 的行才是这条工作流真正在飞的轮次。
	// 扫 /workers/:wid/agentloop/runs 的 running 会误伤同员工别的工作流。
	runsOpsNeed(t, ops, "r.phase === 'dispatched'", "状态条读的不是台账 phase，会退回按员工扫全部在飞 run")
	runsOpsNeed(t, ops, "r.loopRunId", "终止按钮拿不到台账上的 agentloop run id")
	runsOpsNeed(t, ops, "+ '/cancel'", "终止没打到 agentloop runs/:rid/cancel 出口")
	runsOpsNeed(t, ops, `id="wfStopRuns"`, "运行中没有「终止执行」按钮")
	runsOpsNeed(t, ops, "_wfRunStateTimer", "在飞时没有跟随刷新，状态条会一直停在「运行中」")

	wh := readRepoFile(t, "handler/workflow_handler.go")
	runsOpsNeed(t, wh, `Put("phase", r.Phase)`, "runs 回包没下发 phase，台账状态在界面上读不到")
	runsOpsNeed(t, wh, `Put("loopRunId", r.LoopRunID)`, "runs 回包没下发 loopRunId，终止按钮无从寻址")

	// cancelRun 的 Engine 与工作流 runner 派发用的必须是同一实例：两个引擎各持一张
	// 取消索引时，按钮会回 200 却关不到工作流那一轮。
	factory := readRepoFile(t, "factory.go")
	runsOpsNeed(t, factory, "Loop: d.LoopEngine", "工作流 runner 没接到主引擎")
	runsOpsNeed(t, factory, "NewAgentLoopHandler(d.LoopEngine", "cancelRun 那个 handler 没接主引擎")
}
