package handler

import (
	"testing"

	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// TestAttachTraceRows_MultiRunTask 锁定「同一 task 被两次运行共享」的刷新分轮（用户截图现场）：
// run1 跑到第 3 轮中途被杀（第 3 轮只有 running 节点行、无 assistant），run2 重启后 round 从 1
// 重新计数。旧实现整 task 一次性稠密映射会把 run2 的「第 1 轮」并进 run1 的第 1 轮：
//   - run1 残留的 running 节点错挂到 run2 第一条 assistant 头上（表现为「停了的节点在下一条
//     回复上方呼吸」）；
//   - run2 末轮 assistant 收不到任何轨迹行 → 前端退化平铺（裸「（请求调用工具）」+ 裸工具卡 +
//     裸推理行，即「非正文消息没挂在节点下」）。
//
// 现在按 run 切段：run1 的进行中末轮舍弃（防错挂），run2 的行挂进自己的 assistant 窗口。
func TestAttachTraceRows_MultiRunTask(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	h := &WorkerHandler{conversations: conv}

	// 时间锚：run1 于 t=1000 起，run2 于 t=5000 起；assistant 落在各自 run 的时间窗内。
	// run1 完成 2 轮（2 条 assistant），第 3 轮模型调用未完成即被杀；run2 完成 1 轮。
	mkMsg := func(role, content string, ts int64) {
		conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: role, Content: content, CreatedAt: ts})
	}
	mkMsg("user", "做一件事", 900)
	mkMsg("assistant", "轮1答复", 1500)
	mkMsg("assistant", "轮2答复", 2500)
	mkMsg("assistant", "run2轮1答复", 6000)

	seed := func(role, name, guid, parent string, round, status int, ts int64) {
		conv.AppendChatLogRow(&daosvc.MessageRow{
			SessionID: sid, TaskID: "t1", Role: role, Name: name, Guid: guid,
			ParentID: parent, Status: status, Round: round, CreatedAt: ts,
		})
	}
	// run1：轮1 模型+输出、轮2 模型+输出、轮3 模型节点 running 中即被杀（无输出行、无 assistant）
	m1 := nodeExecGuid("lr-run1", "n-model", 1)
	m2 := nodeExecGuid("lr-run1", "n-model", 2)
	m3 := nodeExecGuid("lr-run1", "n-model", 3)
	seed(daosvc.RoleTraceNode, "模型思考", m1, "", 1, daosvc.TraceDone, 1000)
	seed(daosvc.RoleTraceOutput, "模型思考", m1+":out", m1, 1, daosvc.TraceDone, 1600)
	seed(daosvc.RoleTraceNode, "模型思考", m2, "", 2, daosvc.TraceDone, 2000)
	seed(daosvc.RoleTraceOutput, "模型思考", m2+":out", m2, 2, daosvc.TraceDone, 2600)
	seed(daosvc.RoleTraceNode, "模型思考", m3, "", 3, daosvc.TraceRunning, 3000)
	// run2：轮1 模型+输出+工具节点+输出（tools 输出行带 _tv 信封形态，这里只查挂载不查内容）
	r2m1 := nodeExecGuid("lr-run2", "n-model", 1)
	r2t1 := nodeExecGuid("lr-run2", "n-tool", 1)
	seed(daosvc.RoleTraceNode, "模型思考", r2m1, "", 1, daosvc.TraceDone, 5000)
	seed(daosvc.RoleTraceOutput, "模型思考", r2m1+":out", r2m1, 1, daosvc.TraceDone, 5200)
	seed(daosvc.RoleTraceNode, "执行工具", r2t1, "", 1, daosvc.TraceDone, 5300)
	seed(daosvc.RoleTraceOutput, "执行工具", r2t1+":out", r2t1, 1, daosvc.TraceDone, 5400)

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
	// run1 轮1/轮2 assistant：各挂 2 行（模型节点+输出），roundTotal 按 run1 的 3 轮计（进行中轮计入分母）
	a1 := arr.Obj(1)
	if got := a1.Arr("traceRows").Size(); got != 2 {
		t.Fatalf("run1轮1应挂 2 行，实际 %d", got)
	}
	if a1.Int("round") != 1 || a1.Int("roundTotal") != 3 {
		t.Fatalf("run1轮1 round/roundTotal 应为 1/3，实际 %d/%d", a1.Int("round"), a1.Int("roundTotal"))
	}
	a2 := arr.Obj(2)
	if got := a2.Arr("traceRows").Size(); got != 2 {
		t.Fatalf("run1轮2应挂 2 行，实际 %d", got)
	}
	// run2 的 assistant：拿到 run2 全部 4 行（旧实现这里一行都拿不到 → 平铺退化），且分母按 run2 计
	a3 := arr.Obj(3)
	if got := a3.Arr("traceRows").Size(); got != 4 {
		t.Fatalf("run2轮1应挂 4 行（旧实现挂 0 行导致平铺退化），实际 %d", got)
	}
	if a3.Int("round") != 1 || a3.Int("roundTotal") != 1 {
		t.Fatalf("run2轮1 round/roundTotal 应为 1/1（分母按本次运行计），实际 %d/%d", a3.Int("round"), a3.Int("roundTotal"))
	}
	// run1 残留的 running 节点行不得出现在任何消息上（错挂到 run2 头上=呼吸幽灵的根因）
	for i := 1; i <= 3; i++ {
		trs := arr.Obj(i).Arr("traceRows")
		for j := 0; j < trs.Size(); j++ {
			if trs.Obj(j).Str("guid") == m3 {
				t.Fatalf("run1 进行中第 3 轮 running 行错挂到消息 %d（应舍弃）", i)
			}
		}
	}
}

// TestAttachTraceRows_MultiRunToolNoticeBundled 同现场的另一半：run2 内 tool 结果消息在
// F1 修复后所属任务 hasTrace 成立 → 打 bundled（折叠进轨迹节点，不再独立成气泡）。
// 旧实现下消息侧本就有 hasTrace，此测试主要防 F1 把 taskOrder/hasTrace 语义改坏。
func TestAttachTraceRows_MultiRunToolNoticeBundled(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	h := &WorkerHandler{conversations: conv}

	conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: "user", Content: "x"})
	conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: "assistant", Content: "轮1"})
	conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: "tool", Name: "Bash", Content: "结果"})
	conv.AppendMessage(&daosvc.MessageRow{SessionID: sid, TaskID: "t1", Role: "assistant", Content: "轮2"})

	g := nodeExecGuid("lr-run1", "n-model", 1)
	conv.AppendChatLogRow(&daosvc.MessageRow{
		SessionID: sid, TaskID: "t1", Role: daosvc.RoleTraceNode, Name: "模型思考",
		Guid: g, Status: daosvc.TraceDone, Round: 1,
	})

	rows, _ := conv.ListHistory(sid, 0, 0)
	arr := jsonx.NewArray()
	for _, r := range rows {
		arr.Add(r.ToJSON())
	}
	h.attachTraceRows(sid, rows, arr)

	if !arr.Obj(2).Bool("bundled") {
		t.Fatal("tool 结果消息应打 bundled 折叠进轨迹")
	}
	if arr.Obj(1).Arr("traceRows").Size() != 1 {
		t.Fatal("单 run 单轮：轨迹行应挂第 1 条 assistant")
	}
	if arr.Obj(3).Bool("bundled") {
		t.Fatal("assistant 不得被 bundled")
	}
}
