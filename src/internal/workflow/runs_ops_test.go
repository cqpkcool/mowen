package workflow

// 运行记录页的「删除」与「终止执行」两条后端不变量：
//   ① 删单条必须带 workflow_id 归属，不能拿 A 的路径删掉 B 的记录；
//   ② 清空只清列表，不动 last_* / next_run_at（否则自动触发会凭空错过一轮）；
//   ③ 派发出去的 run 必须带取消通道，否则「终止执行」点了只是 200 空操作。

import (
	"testing"

	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
)

func runsOpsWorkflow(id string) *Workflow {
	return &Workflow{
		ID: id, Name: "运行记录操作-" + id, Enabled: true, Trigger: TriggerManual,
		Graph: WorkflowGraph{Nodes: []GraphNode{{ID: "n1", Type: NodeStart, Config: map[string]any{}}}},
	}
}

func TestStore_DeleteRunRequiresOwnership(t *testing.T) {
	s := newTestStore(t)
	a, b := runsOpsWorkflow("wfA"), runsOpsWorkflow("wfB")
	if err := s.Save(a); err != nil {
		t.Fatalf("Save A: %v", err)
	}
	if err := s.Save(b); err != nil {
		t.Fatalf("Save B: %v", err)
	}
	ra := &Run{WorkflowID: a.ID, TriggerReason: "manual", Status: RunOK, Summary: "A 的记录"}
	rb := &Run{WorkflowID: b.ID, TriggerReason: "manual", Status: RunOK, Summary: "B 的记录"}
	if err := s.AddRun(ra); err != nil {
		t.Fatalf("AddRun A: %v", err)
	}
	if err := s.AddRun(rb); err != nil {
		t.Fatalf("AddRun B: %v", err)
	}

	ok, err := s.DeleteRun(a.ID, rb.ID)
	if err != nil {
		t.Fatalf("跨工作流删除不该报错：%v", err)
	}
	if ok {
		t.Fatal("拿 A 的路径删掉了 B 的记录：DeleteRun 没做 workflow_id 归属校验")
	}
	bs, err := s.ListRuns(b.ID, 50)
	if err != nil || len(bs) != 1 {
		t.Fatalf("B 的记录被动到了：len=%d err=%v", len(bs), err)
	}

	ok, err = s.DeleteRun(a.ID, ra.ID)
	if err != nil || !ok {
		t.Fatalf("删自己那条应返回 true：ok=%v err=%v", ok, err)
	}
	as, err := s.ListRuns(a.ID, 50)
	if err != nil || len(as) != 0 {
		t.Fatalf("删除后 A 仍有记录：len=%d err=%v", len(as), err)
	}
	ok, err = s.DeleteRun(a.ID, ra.ID)
	if err != nil || ok {
		t.Fatalf("重复删应回 false（handler 据此回 404）：ok=%v err=%v", ok, err)
	}
}

func TestStore_ClearRunsKeepsSiblingAndRunReadout(t *testing.T) {
	s := newTestStore(t)
	a := runsOpsWorkflow("wfA")
	a.LastStatus, a.LastSummary, a.NextRunAt = RunOK, "上次跑完了", 123456789
	if err := s.Save(a); err != nil {
		t.Fatalf("Save A: %v", err)
	}
	b := runsOpsWorkflow("wfB")
	if err := s.Save(b); err != nil {
		t.Fatalf("Save B: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := s.AddRun(&Run{WorkflowID: a.ID, TriggerReason: "manual", Status: RunOK, Summary: "A"}); err != nil {
			t.Fatalf("AddRun A %d: %v", i, err)
		}
	}
	if err := s.AddRun(&Run{WorkflowID: b.ID, TriggerReason: "manual", Status: RunOK, Summary: "B"}); err != nil {
		t.Fatalf("AddRun B: %v", err)
	}

	n, err := s.ClearRuns(a.ID)
	if err != nil || n != 2 {
		t.Fatalf("清空 A 应删 2 行：n=%d err=%v", n, err)
	}
	as, _ := s.ListRuns(a.ID, 50)
	bs, _ := s.ListRuns(b.ID, 50)
	if len(as) != 0 || len(bs) != 1 {
		t.Fatalf("清空串到别的工作流了：A=%d B=%d", len(as), len(bs))
	}
	got, err := s.Get(a.ID)
	if err != nil || got == nil {
		t.Fatalf("Get A: %v", err)
	}
	if got.LastSummary != "上次跑完了" || got.NextRunAt != 123456789 || got.LastStatus != RunOK {
		t.Fatalf("清空把工作流的上次运行读数/下次触发时间也抹了：%+v", got)
	}
	n, err = s.ClearRuns(a.ID)
	if err != nil || n != 0 {
		t.Fatalf("空表再清应回 0：n=%d err=%v", n, err)
	}
}

func TestReplayRunOptionsRegistersCancellation(t *testing.T) {
	wf := &Workflow{ID: "wf_1"}
	// p=nil = 直接调 runner 的旧路径（没有执行台账句柄）。
	o, sid := replayRunOptions(wf, "w-1", nil)
	if o.CancelCh == nil {
		t.Fatal("派发参数没带 CancelCh：引擎不会登记取消索引，终止按钮回 200 也是空操作")
	}
	wantKey := loopsvc.CancelKey("w-1", "wf-wf_1")
	if o.CancelKey != wantKey || sid != "wf-wf_1" {
		t.Fatalf("CancelKey=%q sid=%q，期望与派发时的 chatSessionID 对齐（%q）", o.CancelKey, sid, wantKey)
	}
	o2, _ := replayRunOptions(wf, "w-1", nil)
	if o2.CancelCh == o.CancelCh {
		t.Fatal("两次派发共用了同一个通道：停其中一轮会连另一轮一起关掉")
	}

	// 生产路径：每轮一个句柄，会话键与取消键都带上台账 id，同工作流连跑两次也不误伤。
	p1, p2 := newRunProgress(), newRunProgress()
	a, sid1 := replayRunOptions(wf, "w-1", p1)
	b, sid2 := replayRunOptions(wf, "w-1", p2)
	if sid1 == sid2 || a.CancelKey == b.CancelKey {
		t.Fatal("两轮复用了同一个会话/取消键：终止第 1 轮会连第 2 轮一起停掉")
	}
	if a.TaskID != p1.ID || b.TaskID != p2.ID {
		t.Fatal("LoopRun.TaskID 没带上台账 id：agentloop run 与执行台账还是 join 不上")
	}
	if a.OnComplete == nil || b.OnComplete == nil {
		t.Fatal("没挂 OnComplete：这一轮永远拿不到 agentloop 终态，台账会一直停在「派发中」")
	}
}
