package workflow

// #24 的两条底线：库里那份 graph_json 读不出来时
//   ① 必须标记并留下原文，且**不拖垮整表读数**（F 族口径：一条坏了不许让列表整片红）；
//   ② 一次无关的保存（改个间隔）不许把还能靠外部修好的原文覆盖成 {}。

import (
	"testing"
)

const wfBrokenGraphJSON = `{"nodes":[{"id":"n_start","type":"wf_start"`

// wfPoisonGraph 把某条工作流的 graph_json 换成读到一半就断的字节（模拟外部改库/换格式）。
func wfPoisonGraph(t *testing.T, s *Store, id string) {
	t.Helper()
	if _, err := s.db.Exec(`UPDATE workflow_defs SET graph_json=? WHERE id=?`, wfBrokenGraphJSON, id); err != nil {
		t.Fatalf("poison graph_json: %v", err)
	}
}

// wfRawGraph 直接从盘上看那份字节，验证覆盖有没有真的被挡住。
func wfRawGraph(t *testing.T, s *Store, id string) string {
	t.Helper()
	var raw string
	if err := s.db.QueryRow(`SELECT graph_json FROM workflow_defs WHERE id=?`, id).Scan(&raw); err != nil {
		t.Fatalf("read raw graph_json: %v", err)
	}
	return raw
}

func TestStore_UnreadableGraphIsMarkedAndListSurvives(t *testing.T) {
	s := newTestStore(t)
	good := &Workflow{ID: "wf_good", Name: "好的", Graph: WorkflowGraph{
		Nodes: []GraphNode{{ID: "n_start", Type: NodeStart, Name: "开始"}},
	}}
	bad := &Workflow{ID: "wf_bad", Name: "坏的", Graph: WorkflowGraph{
		Nodes: []GraphNode{{ID: "n_start", Type: NodeStart, Name: "开始"}},
	}}
	if err := s.Save(good); err != nil {
		t.Fatalf("save good: %v", err)
	}
	if err := s.Save(bad); err != nil {
		t.Fatalf("save bad: %v", err)
	}
	wfPoisonGraph(t, s, "wf_bad")

	got, err := s.Get("wf_bad")
	if err != nil {
		t.Fatalf("坏画布不该让整条读失败（用户就再也看不到这一行）：%v", err)
	}
	if !got.GraphUnreadable {
		t.Fatalf("读不出来必须标记，否则与「用户没画」一模一样：%q", got.GraphRaw)
	}
	if got.GraphErr == "" {
		t.Fatal("必须留下解析病因，否则运维无从修起")
	}
	if len(got.Graph.Nodes) != 0 {
		t.Fatalf("半解析出来的画布要作废，实得 %d 个节点", len(got.Graph.Nodes))
	}
	if got.GraphRaw != wfBrokenGraphJSON {
		t.Fatalf("原文必须留着（还能捞回来），实得 %q", got.GraphRaw)
	}

	list, err := s.List()
	if err != nil {
		t.Fatalf("一条坏画布不许拖垮列表：%v", err)
	}
	if len(list) != 2 {
		t.Fatalf("列表应有两条，实得 %d", len(list))
	}
	var sawBad bool
	for _, w := range list {
		if w.ID == "wf_bad" {
			sawBad = w.GraphUnreadable
		}
	}
	if !sawBad {
		t.Fatal("列表里那条坏画布没被标记，界面上就成了「用户没画」")
	}
}

func TestStore_SaveKeepsUnreadableGraphRawUntilNewCanvasArrives(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{ID: "wf_bad2", Name: "坏的2", Graph: WorkflowGraph{
		Nodes: []GraphNode{{ID: "n_start", Type: NodeStart, Name: "开始"}},
	}}
	if err := s.Save(w); err != nil {
		t.Fatalf("save: %v", err)
	}
	wfPoisonGraph(t, s, "wf_bad2")

	got, err := s.Get("wf_bad2")
	if err != nil || got == nil {
		t.Fatalf("get: %v", err)
	}
	// 用户只是改个间隔：这一趟保存不该把盘上那份原文洗成 {}。
	got.IntervalSec = 60
	if err := s.Save(got); err != nil {
		t.Fatalf("save after interval change: %v", err)
	}
	if raw := wfRawGraph(t, s, "wf_bad2"); raw != wfBrokenGraphJSON {
		t.Fatalf("一次无关保存把还能修的原文覆盖掉了，盘上现在是 %q", raw)
	}

	// 真在界面上重画了（交回一份非空画布）才落新画布，并就此丢掉坏标记。
	again, err := s.Get("wf_bad2")
	if err != nil {
		t.Fatalf("get#2: %v", err)
	}
	again.Graph = WorkflowGraph{Nodes: []GraphNode{
		{ID: "n_start", Type: NodeStart, Name: "开始"},
		{ID: "n_model", Type: NodeModel, Name: "模型思考"},
	}}
	if err := s.Save(again); err != nil {
		t.Fatalf("save redraw: %v", err)
	}
	raw := wfRawGraph(t, s, "wf_bad2")
	if raw == wfBrokenGraphJSON {
		t.Fatal("用户重画之后仍写着那份坏原文，新画布等于没保存")
	}
	after, err := s.Get("wf_bad2")
	if err != nil {
		t.Fatalf("get#3: %v", err)
	}
	if after.GraphUnreadable || len(after.Graph.Nodes) != 2 {
		t.Fatalf("重画后应恢复成正常读数，实得 unreadable=%v nodes=%d", after.GraphUnreadable, len(after.Graph.Nodes))
	}
}
