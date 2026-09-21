package impl

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// TestListRoundTracesByTasks 任务链过滤：同会话多任务的 round_traces 按任务链子集查询，
// 只返回链内任务的行且按 seq 正序（跨任务混合依然是真实时间顺序）。
func TestListRoundTracesByTasks(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	const sid = "s-test"

	conv.AppendRoundTrace(&services.RoundTrace{SessionID: sid, TaskID: "taskA", Round: 1})
	conv.AppendRoundTrace(&services.RoundTrace{SessionID: sid, TaskID: "taskB", Round: 1})
	conv.AppendRoundTrace(&services.RoundTrace{SessionID: sid, TaskID: "taskA", Round: 2})

	got, err := conv.ListRoundTracesByTasks(sid, "", []string{"taskA"}, 200)
	if err != nil {
		t.Fatalf("ListRoundTracesByTasks 失败: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("链[taskA]应返回 2 行，实际 %d", len(got))
	}
	if got[0].Round != 1 || got[1].Round != 2 {
		t.Fatalf("应按 seq 正序，实际 round=%d,%d", got[0].Round, got[1].Round)
	}

	got, err = conv.ListRoundTracesByTasks(sid, "", []string{"taskA", "taskB"}, 200)
	if err != nil || len(got) != 3 {
		t.Fatalf("链[taskA,taskB]应返回 3 行，实际 %d, err=%v", len(got), err)
	}

	got, err = conv.ListRoundTracesByTasks(sid, "", nil, 200)
	if err != nil || got != nil {
		t.Fatalf("空任务链应返回 nil，实际 %v, err=%v", got, err)
	}
}

// TestListTraceRowsByTasks 执行轨迹行按任务链过滤：只返回链内任务的 trace_node 行。
func TestListTraceRowsByTasks(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	const sid = "s-test"

	conv.AppendChatLogRow(&services.MessageRow{SessionID: sid, TaskID: "taskA", Role: services.RoleTraceNode, Name: "模型思考", Guid: "r1:n1:1"})
	conv.AppendChatLogRow(&services.MessageRow{SessionID: sid, TaskID: "taskB", Role: services.RoleTraceNode, Name: "模型思考", Guid: "r2:n1:1"})
	conv.AppendChatLogRow(&services.MessageRow{SessionID: sid, TaskID: "taskA", Role: services.RoleTraceOutput, Content: "输出", Guid: "r1:n1:1:out", ParentID: "r1:n1:1"})

	got, err := conv.ListTraceRowsByTasks(sid, []string{"taskA"})
	if err != nil {
		t.Fatalf("ListTraceRowsByTasks 失败: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("链[taskA]应返回 2 行，实际 %d", len(got))
	}
	for _, r := range got {
		if r.TaskID != "taskA" {
			t.Fatalf("不应混入 taskB 的行，实际 taskId=%s", r.TaskID)
		}
	}
}
