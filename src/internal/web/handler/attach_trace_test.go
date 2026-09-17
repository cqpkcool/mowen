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
// 关键：轮次由 assignTraceRounds 从轨迹行的执行顺序推导（首个 trace_node 名重出现即新一轮），
// **不依赖 chat_log.round 列**——故这里故意把 round 全部留 0（真实历史数据形态）。
func TestAttachTraceRows_RoundGrouping(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	h := &WorkerHandler{conversations: conv}

	// messages 表（按 seq 升序）：user -> assistant(轮1) -> tool -> assistant(轮2)
	conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: "user", Content: "做一件事"})
	conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: "assistant", Content: ""})
	conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: "tool", Name: "Bash", Content: "工具结果"})
	conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: "assistant", Content: "最终答复"})

	// chat_log 轨迹行（round 恒 0，模拟历史库）：轮1 = 模型节点+输出+工具节点+输出；轮2 = 模型节点+输出。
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

// TestAttachTraceRows_RoundsIgnoringStoredRound 锁定「不信任存储 round」：即使 chat_log.round
// 同轮内不一致（模型节点 round=0、其输出 round=1，真实中因模型重试 ROUND 事件晚到所致），
// 也应按执行顺序把它们归到同一轮，节点与其输出不被拆到不同消息。
func TestAttachTraceRows_RoundsIgnoringStoredRound(t *testing.T) {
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
