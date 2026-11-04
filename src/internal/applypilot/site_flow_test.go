package applypilot

import (
	"strings"
	"testing"
)

// sfRepo 建一个只带 ap_site_flows 的内存库仓库（这一族的判据不需要 candidates 那五张表）。
func sfRepo(t *testing.T) *SQLiteRepo {
	t.Helper()
	repo := NewSQLiteRepo(openTestDB(t))
	if err := repo.EnsureSiteFlowSchema(); err != nil {
		t.Fatalf("EnsureSiteFlowSchema: %v", err)
	}
	return repo
}

// TestSiteFlow_ThreeStateRead 钉住三态读法：没这一行 ≠ 读不出来。
func TestSiteFlow_ThreeStateRead(t *testing.T) {
	repo := sfRepo(t)

	// 空表：确实没有，不是错误。
	f, ok, err := repo.SiteFlowForNode("wf1", "n_src")
	if ok || err != nil || f != nil {
		t.Fatalf("空表要读成「没有这一份」，got ok=%v err=%v", ok, err)
	}

	if err := repo.SaveSiteFlow(&SiteFlow{WorkflowID: "wf1", NodeID: "n_src", Site: "zhipin.com",
		Status: SiteFlowReady, Steps: []SiteStep{{Tool: "browser_navigate", Args: map[string]string{"url": "https://x"}}}}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	f, ok, err = repo.SiteFlowForNode("wf1", "n_src")
	if !ok || err != nil || f == nil || len(f.Steps) != 1 || f.Steps[0].Args["url"] != "https://x" {
		t.Fatalf("要读回刚存的那一份（含 args），got ok=%v err=%v f=%+v", ok, err, f)
	}

	// 另一枚节点上没有：也不能把 wf1/n_src 那份错交出来。
	if f2, ok2, err2 := repo.SiteFlowForNode("wf1", "other"); ok2 || err2 != nil || f2 != nil {
		t.Fatalf("同库不同节点要读成「没有」，got ok=%v err=%v", ok2, err2)
	}
}

// TestSiteFlow_UpsertByBusinessKey 同一 (workflow_id,node_id) 只许一行：重新生成要覆盖旧序列。
func TestSiteFlow_UpsertByBusinessKey(t *testing.T) {
	repo := sfRepo(t)
	first := &SiteFlow{WorkflowID: "wf1", NodeID: "n_src", Status: SiteFlowGenerating, Cause: "生成中"}
	if err := repo.SaveSiteFlow(first); err != nil {
		t.Fatalf("Save1: %v", err)
	}
	id := first.ID
	second := &SiteFlow{ID: id, WorkflowID: "wf1", NodeID: "n_src", Status: SiteFlowReady,
		Steps: []SiteStep{{Tool: "browser_navigate"}, {Tool: "browser_click"}}}
	if err := repo.SaveSiteFlow(second); err != nil {
		t.Fatalf("Save2: %v", err)
	}
	var n int
	if err := repo.db.QueryRow(`SELECT COUNT(*) FROM ap_site_flows`).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 1 {
		t.Fatalf("同一节点重新生成必须覆盖那一行，现在有 %d 行", n)
	}
	list, err := repo.ListSiteFlows("wf1")
	if err != nil || len(list) != 1 || list[0].Status != SiteFlowReady || len(list[0].Steps) != 2 {
		t.Fatalf("覆盖后应读到 ready + 2 步，got err=%v list=%+v", err, list)
	}
}

// TestSiteFlow_SaveRequiresBusinessKey 缺 workflow_id/node_id 时必须报错，不许写进一条谁都读不到的行。
func TestSiteFlow_SaveRequiresBusinessKey(t *testing.T) {
	repo := sfRepo(t)
	if err := repo.SaveSiteFlow(&SiteFlow{NodeID: "n"}); err == nil {
		t.Fatal("缺 workflow_id 要报错")
	}
	if err := repo.SaveSiteFlow(&SiteFlow{WorkflowID: "wf"}); err == nil {
		t.Fatal("缺 node_id 要报错")
	}
	var n int
	if err := repo.db.QueryRow(`SELECT COUNT(*) FROM ap_site_flows`).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 0 {
		t.Fatalf("报错前不许留下半行，现在有 %d 行", n)
	}
}

// TestSiteFlow_OverCapacityIsRefused 超过上限整份拒收，并且一行都不留。
//
// 旧做法是静默截成最后 60 步：库里那行照旧 ready，可那份序列被切掉了开头，回放时前面的页面
// 从没打开过——界面上那句绿色的「已验证 60 步」就是把一次容量溢出说成了一次成功。
func TestSiteFlow_OverCapacityIsRefused(t *testing.T) {
	repo := sfRepo(t)
	var steps []SiteStep
	for i := 0; i < MaxSiteFlowSteps+5; i++ {
		steps = append(steps, SiteStep{Tool: "browser_scroll", Summary: string(rune('a' + i%26))})
	}
	err := repo.SaveSiteFlow(&SiteFlow{WorkflowID: "wf1", NodeID: "n_src", Status: SiteFlowReady, Steps: steps})
	if err == nil {
		t.Fatal("超上限要整份拒收，不许静默截头")
	}
	if !strings.Contains(err.Error(), "整份拒收") {
		t.Fatalf("病因要说出「整份拒收」，got %v", err)
	}
	if _, ok, e := repo.SiteFlowForNode("wf1", "n_src"); ok || e != nil {
		t.Fatalf("拒收之后不许留下半行，got ok=%v err=%v", ok, e)
	}
}

// TestSiteFlow_BadStepsJSONNamed 步骤列坏掉时：单行读要当「读不出来」，列表要带着坏行 id 点名。
func TestSiteFlow_BadStepsJSONNamed(t *testing.T) {
	repo := sfRepo(t)
	if err := repo.SaveSiteFlow(&SiteFlow{ID: "sf_ok", WorkflowID: "wf1", NodeID: "n_a", Status: SiteFlowReady,
		Steps: []SiteStep{{Tool: "browser_navigate"}}}); err != nil {
		t.Fatalf("Save ok: %v", err)
	}
	if err := repo.SaveSiteFlow(&SiteFlow{ID: "sf_bad", WorkflowID: "wf1", NodeID: "n_b", Status: SiteFlowReady,
		Steps: []SiteStep{{Tool: "browser_click"}}}); err != nil {
		t.Fatalf("Save bad: %v", err)
	}
	if _, err := repo.db.Exec(`UPDATE ap_site_flows SET steps_json='[{坏' WHERE id='sf_bad'`); err != nil {
		t.Fatalf("corrupt: %v", err)
	}

	if _, ok, err := repo.SiteFlowForNode("wf1", "n_b"); ok || err == nil {
		t.Fatal("坏行要读成「读不出来」，既不交半截序列也不说「没有」")
	} else if !strings.Contains(err.Error(), "sf_bad") {
		t.Fatalf("病因要点名坏行 id: %v", err)
	}

	list, err := repo.ListSiteFlows("wf1")
	if err == nil || !strings.Contains(err.Error(), "sf_bad") {
		t.Fatalf("列表要交出好行并点名坏行，got err=%v", err)
	}
	if len(list) != 2 {
		t.Fatalf("好行不能被坏行拖走，got %d 行", len(list))
	}
	// 整表那一句只说得出「有几份坏了」；那一行自己也得带上坏读，界面才能单独画坏那一枚节点
	// （否则它带着 status=ready + 空步骤交回界面，角标会画成绿色的「已验证 0 步」）。
	var bad *SiteFlow
	for _, f := range list {
		if f.ID == "sf_bad" {
			bad = f
		} else if f.StepsCause != "" {
			t.Fatalf("好行不许带上坏读：%+v", f)
		}
	}
	if bad == nil || !strings.Contains(bad.StepsCause, "读不出来") {
		t.Fatalf("坏行要带着自己那句病因，got %+v", bad)
	}
}

// TestSiteFlow_DeleteByWorkflow 删工作流要连带清掉它的序列（留孤儿行会被下一个同名工作流读到旧序列）。
func TestSiteFlow_DeleteByWorkflow(t *testing.T) {
	repo := sfRepo(t)
	for _, nid := range []string{"n_a", "n_b"} {
		if err := repo.SaveSiteFlow(&SiteFlow{WorkflowID: "wf1", NodeID: nid, Status: SiteFlowReady}); err != nil {
			t.Fatalf("Save %s: %v", nid, err)
		}
	}
	if err := repo.SaveSiteFlow(&SiteFlow{WorkflowID: "wf2", NodeID: "n_a", Status: SiteFlowReady}); err != nil {
		t.Fatalf("Save wf2: %v", err)
	}
	if err := repo.DeleteSiteFlowsByWorkflow("wf1"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	var n int
	if err := repo.db.QueryRow(`SELECT COUNT(*) FROM ap_site_flows`).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 1 {
		t.Fatalf("只该删掉 wf1 那两行，剩 %d 行", n)
	}
}

// TestSiteFlow_NilSaveIsNoop 传 nil 不当错误：调用方那一路已经另有病因，这里不该再叠一句看不懂的库错。
func TestSiteFlow_NilSaveIsNoop(t *testing.T) {
	repo := sfRepo(t)
	if err := repo.SaveSiteFlow(nil); err != nil {
		t.Fatalf("nil 保存该静默返回，got %v", err)
	}
	var n int
	if err := repo.db.QueryRow(`SELECT COUNT(*) FROM ap_site_flows`).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 0 {
		t.Fatalf("nil 不该落行，剩 %d 行", n)
	}
}
