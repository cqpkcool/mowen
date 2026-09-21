package handler

import (
	"testing"

	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// TestAttachTraceRows_RoundGrouping 覆盖刷新按轮归组：一次多轮 loop 的轨迹行按「执行顺序」切轮后
// 分挂到各自轮的 assistant 消息，并标 round / roundTotal；中间轮 tool 结果打 bundled 折叠，
// 用户与各轮 assistant 保留可见。
//
// 关键：这里故意把 round 全部留 0（真实历史数据形态），走 traceRounds 的兜底分支 —— 轮次由
// assignTraceRounds 从轨迹行的执行顺序推导（首个 trace_node 名重出现即新一轮）。
// 入口节点每轮重跑的画布（普通 ReAct）才适用该兜底，见 TestAttachTraceRows_IntentRouterRounds。
func TestAttachTraceRows_RoundGrouping(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	h := &WorkerHandler{conversations: conv}

	// messages 表（按 seq 升序）：user -> assistant(轮1) -> tool -> assistant(轮2)
	conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: "user", Content: "做一件事"})
	conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: "assistant", Content: ""})
	conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: "tool", Name: "Bash", Content: "工具结果"})
	conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: "assistant", Content: "最终答复"})

	// chat_events 轨迹行（round 恒 0，模拟历史库）：轮1 = 模型节点+输出+工具节点+输出；轮2 = 模型节点+输出。
	// 轮边界 = 「模型思考」这一入口节点名再次出现（第 5 行）。
	seed := func(role, name, guid, parent, content string) {
		conv.AppendChatLogRow(&daosvc.MessageRow{
			SessionID: sid, TaskID: "t1", Role: role, Name: name, Guid: guid,
			ParentID: parent, Content: content, Status: daosvc.TraceDone, Round: 0,
		})
	}
	m1 := nodeExecGuid("run-1", "n-model", 1)
	t1 := nodeExecGuid("run-1", "n-tool", 1)
	seed(daosvc.RoleTraceNode, "模型思考", m1, "", "")
	seed(daosvc.RoleTraceOutput, "模型思考", m1+":out", m1, "轮1产出")
	seed(daosvc.RoleTraceNode, "执行工具", t1, "", "")
	seed(daosvc.RoleTraceOutput, "执行工具", t1+":out", t1, "工具结果")
	m2 := nodeExecGuid("run-1", "n-model", 2)
	seed(daosvc.RoleTraceNode, "模型思考", m2, "", "")
	seed(daosvc.RoleTraceOutput, "模型思考", m2+":out", m2, "最终答复")

	rows, err := conv.ListHistory(sid, 0, 0)
	if err != nil {
		t.Fatalf("ListHistory 失败: %v", err)
	}
	arr := jsonx.NewArray()
	for _, r := range rows {
		arr.Add(r.ToJSON())
	}
	h.attachTraceRows(sid, rows, arr)

	if arr.Size() != 4 {
		t.Fatalf("history 应 4 条消息，实际 %d", arr.Size())
	}
	// 用户消息：可见、不 bundled
	if arr.Obj(0).Str("role") != "user" || arr.Obj(0).Bool("bundled") {
		t.Fatalf("用户消息不应被 bundled: %+v", arr.Obj(0))
	}
	// 第 1 轮 assistant：挂轮1的 4 条轨迹行，标 round=1 / roundTotal=2
	a1 := arr.Obj(1)
	if a1.Str("role") != "assistant" {
		t.Fatalf("下标1应为 assistant，实际 %s", a1.Str("role"))
	}
	if a1.Arr("traceRows").Size() != 4 {
		t.Fatalf("轮1应挂 4 条轨迹行，实际 %v", a1.Arr("traceRows").Size())
	}
	if a1.Int("round") != 1 || a1.Int("roundTotal") != 2 {
		t.Fatalf("轮1 round/roundTotal 应为 1/2，实际 %d/%d", a1.Int("round"), a1.Int("roundTotal"))
	}
	if a1.Bool("bundled") {
		t.Fatal("第1轮 assistant 不应被 bundled")
	}
	// 中间轮 tool 结果：bundled 折叠
	if !arr.Obj(2).Bool("bundled") {
		t.Fatal("中间轮 tool 结果应打 bundled")
	}
	// 第 2 轮 assistant：挂轮2的 2 条轨迹行，标 round=2 / roundTotal=2
	a2 := arr.Obj(3)
	if a2.Arr("traceRows").Size() != 2 {
		t.Fatalf("轮2应挂 2 条轨迹行，实际 %v", a2.Arr("traceRows").Size())
	}
	if a2.Int("round") != 2 || a2.Int("roundTotal") != 2 {
		t.Fatalf("轮2 round/roundTotal 应为 2/2，实际 %d/%d", a2.Int("round"), a2.Int("roundTotal"))
	}
}

// TestAttachTraceRows_RoundsFromStoredRound 锁定「同一次执行内 round 错位」的归位：模型节点行
// round=0、其输出行 round=1（引擎的 running node_run 先于 ROUND 帧，录制器逐行打号所致）。
// 归组单位是「一次节点执行」（parent_id 指回节点行 guid），取组内最大 round —— 节点与其输出
// 必须落在同一条 assistant 上，不被拆到不同消息。
func TestAttachTraceRows_RoundsFromStoredRound(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	h := &WorkerHandler{conversations: conv}

	conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: "user", Content: "hello"})
	conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: "assistant", Content: "你好"})

	m := nodeExecGuid("run-9", "n-model", 1)
	b := nodeExecGuid("run-9", "n-branch", 2)
	conv.AppendChatLogRow(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: daosvc.RoleTraceNode, Name: "模型思考", Guid: m, Status: daosvc.TraceDone, Round: 0})
	conv.AppendChatLogRow(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: daosvc.RoleTraceOutput, Name: "模型思考", Guid: m + ":out", ParentID: m, Content: "你好", Status: daosvc.TraceDone, Round: 1})
	conv.AppendChatLogRow(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: daosvc.RoleTraceNode, Name: "是否调用工具", Guid: b, Status: daosvc.TraceDone, Round: 1})
	conv.AppendChatLogRow(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: daosvc.RoleTraceEdge, Name: "是否调用工具", Guid: b + ":edge", ParentID: b, Content: "已选分支：无工具", Status: daosvc.TraceDone, Round: 1})

	rows, _ := conv.ListHistory(sid, 0, 0)
	arr := jsonx.NewArray()
	for _, r := range rows {
		arr.Add(r.ToJSON())
	}
	h.attachTraceRows(sid, rows, arr)

	// 单轮：assistant 应拿到全部 4 条轨迹行（模型节点与其输出同轮、不丢节点），round=1/roundTotal=1。
	a := arr.Obj(1)
	if a.Arr("traceRows").Size() != 4 {
		t.Fatalf("单轮应把 4 条轨迹行全部挂到 assistant（含被拆分的节点），实际 %d", a.Arr("traceRows").Size())
	}
	if a.Int("round") != 1 || a.Int("roundTotal") != 1 {
		t.Fatalf("单轮 round/roundTotal 应为 1/1，实际 %d/%d", a.Int("round"), a.Int("roundTotal"))
	}
	// 模型思考节点行必须在内（否则其输出会因找不到父节点而丢）
	found := false
	trs := a.Arr("traceRows")
	for i := 0; i < trs.Size(); i++ {
		if trs.Obj(i).Str("role") == daosvc.RoleTraceNode && trs.Obj(i).Str("name") == "模型思考" {
			found = true
		}
	}
	if !found {
		t.Fatal("模型思考节点行丢失（被拆到另一轮）")
	}
}

// TestAttachTraceRows_InflightRoundNotAttachedToPrevious 锁定「进行中轮次不溢出并入上一条」：
// 任务执行到第 3 轮时（第 3 轮 running 节点已落库，但其 assistant 要等该轮模型调用完成才落库，
// 故只有 2 条 assistant），刷新历史时第 3 轮的 running 行不得错挂到第 2 轮 assistant 末尾——
// 否则表现为「上一轮执行工具后多出一个灰色的模型思考节点」。roundTotal 仍按 3 轮计。
func TestAttachTraceRows_InflightRoundNotAttachedToPrevious(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	h := &WorkerHandler{conversations: conv}

	// 只有 2 条 assistant（第 3 轮仍在执行、未落库）
	conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: "user", Content: "做一件事"})
	conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: "assistant", Content: "轮1"})
	conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: "assistant", Content: ""})

	// 轨迹行：轮1 = 模型+输出+工具+输出；轮2 = 模型+输出；轮3 = running 中的模型节点行（无输出）
	m1 := nodeExecGuid("run-1", "n-model", 1)
	t1 := nodeExecGuid("run-1", "n-tool", 1)
	m2 := nodeExecGuid("run-1", "n-model", 2)
	m3 := nodeExecGuid("run-1", "n-model", 3)
	seed := func(role, name, guid, parent, content string, status int) {
		conv.AppendChatLogRow(&daosvc.MessageRow{
			SessionID: sid, TaskID: "t1", Role: role, Name: name, Guid: guid,
			ParentID: parent, Content: content, Status: status, Round: 0,
		})
	}
	seed(daosvc.RoleTraceNode, "模型思考", m1, "", "", daosvc.TraceDone)
	seed(daosvc.RoleTraceOutput, "模型思考", m1+":out", m1, "轮1产出", daosvc.TraceDone)
	seed(daosvc.RoleTraceNode, "执行工具", t1, "", "", daosvc.TraceDone)
	seed(daosvc.RoleTraceOutput, "执行工具", t1+":out", t1, "工具结果", daosvc.TraceDone)
	seed(daosvc.RoleTraceNode, "模型思考", m2, "", "", daosvc.TraceDone)
	seed(daosvc.RoleTraceOutput, "模型思考", m2+":out", m2, "轮2产出", daosvc.TraceDone)
	seed(daosvc.RoleTraceNode, "模型思考", m3, "", "", daosvc.TraceRunning) // 第 3 轮执行中

	rows, err := conv.ListHistory(sid, 0, 0)
	if err != nil {
		t.Fatalf("ListHistory 失败: %v", err)
	}
	arr := jsonx.NewArray()
	for _, r := range rows {
		arr.Add(r.ToJSON())
	}
	h.attachTraceRows(sid, rows, arr)

	if arr.Size() != 3 {
		t.Fatalf("history 应 3 条消息，实际 %d", arr.Size())
	}
	// 第 1 轮 assistant：恰好轮1的 4 条轨迹行，不得混入第 3 轮的 running 行
	a1 := arr.Obj(1)
	if got := a1.Arr("traceRows").Size(); got != 4 {
		t.Fatalf("轮1应挂 4 条轨迹行，实际 %d", got)
	}
	// 第 2 轮 assistant：恰好轮2的 2 条轨迹行，running 中的第 3 轮行不得溢出挂入
	a2 := arr.Obj(2)
	if got := a2.Arr("traceRows").Size(); got != 2 {
		t.Fatalf("轮2应挂 2 条轨迹行（第 3 轮 running 行不得溢出并入），实际 %d", got)
	}
	trs := a2.Arr("traceRows")
	for i := 0; i < trs.Size(); i++ {
		if trs.Obj(i).Str("guid") == m3 {
			t.Fatal("第 3 轮 running 节点行错挂到第 2 轮 assistant（刷新多出灰色模型思考的根因）")
		}
	}
	// 总轮数仍按 3 计（前端「第 N / M 轮」分母不回退）
	if a1.Int("round") != 1 || a1.Int("roundTotal") != 3 {
		t.Fatalf("轮1 round/roundTotal 应为 1/3，实际 %d/%d", a1.Int("round"), a1.Int("roundTotal"))
	}
	if a2.Int("round") != 2 || a2.Int("roundTotal") != 3 {
		t.Fatalf("轮2 round/roundTotal 应为 2/3，实际 %d/%d", a2.Int("round"), a2.Int("roundTotal"))
	}
}

// TestAttachTraceRows_NoTaskIDFallback 退化路径：轨迹行缺失 task_id 时全部挂到最后一条 assistant（单块）。
// TestAttachTraceRows_IntentRouterRounds 覆盖意图路由画布的刷新分轮（用户截图「刷新后所有轮次
// 挤进一条回复」的现场）：入口节点「意图识别」只在第 1 轮执行一次，第 2 轮起从下游「任务处理」
// 进入 —— 「入口节点名重出现」这条兜底规则在此永不成立，整段轨迹会被并成一轮。
// 权威来源只能是 round 列（按一次执行取最大值归位）。
func TestAttachTraceRows_IntentRouterRounds(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	h := &WorkerHandler{conversations: conv}

	// 3 轮 = 3 条 assistant（每轮模型调用落一条）
	conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: "user", Content: "用html模拟k线图"})
	conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: "assistant", Content: "轮1"})
	conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: "assistant", Content: "轮2"})
	conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: "assistant", Content: "轮3"})

	// 与运行库实测同构：节点行拿上一轮的号、输出行拿本轮号；首个模型调用前的意图识别整组为 0。
	seed := func(role, name, guid, parent string, round int) {
		conv.AppendChatLogRow(&daosvc.MessageRow{
			SessionID: sid, TaskID: "t1", Role: role, Name: name, Guid: guid,
			ParentID: parent, Status: daosvc.TraceDone, Round: round,
		})
	}
	exec := func(node string, step, nodeRound, outRound int) {
		g := nodeExecGuid("run-1", node, step)
		nm := map[string]string{"n-intent": "意图识别", "n-model": "任务处理", "n-judge": "是否调用工具", "n-tool": "执行工具"}[node]
		seed(daosvc.RoleTraceNode, nm, g, "", nodeRound)
		seed(daosvc.RoleTraceOutput, nm, g+":out", g, outRound)
		if node == "n-intent" || node == "n-judge" {
			seed(daosvc.RoleTraceEdge, nm, g+":edge", g, outRound)
		}
	}
	// 第 1 轮：意图识别(0/0) → 任务处理(0/1) → 是否调用工具(1/1) → 执行工具(1/1) = 10 行
	exec("n-intent", 1, 0, 0)
	exec("n-model", 2, 0, 1)
	exec("n-judge", 3, 1, 1)
	exec("n-tool", 4, 1, 1)
	// 第 2 轮：任务处理(1/2) → 是否调用工具(2/2) → 执行工具(2/2) = 7 行
	exec("n-model", 5, 1, 2)
	exec("n-judge", 6, 2, 2)
	exec("n-tool", 7, 2, 2)
	// 第 3 轮：任务处理(2/3) = 2 行
	exec("n-model", 8, 2, 3)

	rows, err := conv.ListHistory(sid, 0, 0)
	if err != nil {
		t.Fatalf("ListHistory 失败: %v", err)
	}
	arr := jsonx.NewArray()
	for _, r := range rows {
		arr.Add(r.ToJSON())
	}
	h.attachTraceRows(sid, rows, arr)

	want := []struct {
		idx   int
		rows  int
		round int
	}{
		{1, 10, 1}, // 意图识别留在第 1 轮，不被单切成一块、也不被丢掉
		{2, 7, 2},
		{3, 2, 3},
	}
	for _, w := range want {
		obj := arr.Obj(w.idx)
		if got := obj.Arr("traceRows").Size(); got != w.rows {
			t.Fatalf("assistant#%d 应挂 %d 条轨迹行，实际 %d", w.idx, w.rows, got)
		}
		if obj.Int("round") != w.round {
			t.Fatalf("assistant#%d round 应为 %d，实际 %d", w.idx, w.round, obj.Int("round"))
		}
		if obj.Int("roundTotal") != 3 {
			t.Fatalf("assistant#%d roundTotal 应为 3，实际 %d", w.idx, obj.Int("roundTotal"))
		}
	}
	// 第 2 轮的首行必须真的是第 2 轮那一次执行（step=5），而不是第 1 轮尾部被错切过来的
	trs := arr.Obj(2).Arr("traceRows")
	if trs.Obj(0).Str("name") != "任务处理" {
		t.Fatalf("第 2 轮首行应为任务处理，实际 %s", trs.Obj(0).Str("name"))
	}
	if trs.Obj(0).Str("guid") != nodeExecGuid("run-1", "n-model", 5) {
		t.Fatalf("第 2 轮应挂 step=5 那次模型执行，实际 %s", trs.Obj(0).Str("guid"))
	}
}

func TestAttachTraceRows_NoTaskIDFallback(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	h := &WorkerHandler{conversations: conv}

	conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: "user", Content: "x"})
	conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: "assistant", Content: "答"})
	conv.AppendChatLogRow(&daosvc.MessageRow{
		SessionID: sid, Role: daosvc.RoleTraceNode, Name: "模型思考",
		Guid: nodeExecGuid("run-9", "n-model", 1), Status: daosvc.TraceDone, Round: 0,
	})
	rows, _ := conv.ListHistory(sid, 0, 0)
	arr := jsonx.NewArray()
	for _, r := range rows {
		arr.Add(r.ToJSON())
	}
	h.attachTraceRows(sid, rows, arr)
	if arr.Obj(1).Arr("traceRows").Size() != 1 {
		t.Fatal("退化路径应把单条历史轨迹行挂到最后 assistant")
	}
}
