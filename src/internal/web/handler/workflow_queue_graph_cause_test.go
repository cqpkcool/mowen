package handler

// W 族①：两处「读不出来」必须在出口点名，不能和「本来就没有」同形。
//
//   - 详情回包不带 graphUnreadable：库里那份 graph_json 坏掉时前端只看到空 nodes，
//     画布与「用户还没画」一模一样，而保存会把还能捞回来的原文盖成 {}。
//   - 队列行不带 jobMissing：职位快照整条查不到时前端只能挂一句「（职位标题缺失）」，
//     用户会把账算在「这一轮没抓到职位标题」上，实际是职位表里根本没这条记录。

import (
	"database/sql"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

// wfBrokenGraph 一份截断的 JSON：解析必失败，盘上原文却还在。
const wfBrokenGraph = `{"nodes":[{"id":"n_start","type":"wf_start"`

func TestWorkflowHandler_DetailCarriesUnreadableGraphCause(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open mem db: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	s := workflow.NewStore(db)
	if err := s.EnsureSchema(); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	w := &workflow.Workflow{
		ID: "wf_bad", Name: "坏画布", Trigger: workflow.TriggerManual, Enabled: true,
		Graph: workflow.WorkflowGraph{Nodes: []workflow.GraphNode{{ID: "n_start", Type: "wf_start", Name: "开始"}}},
	}
	if err := s.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if _, err := db.Exec(`UPDATE workflow_defs SET graph_json=? WHERE id=?`, wfBrokenGraph, "wf_bad"); err != nil {
		t.Fatalf("把画布改坏: %v", err)
	}

	srv := wfStoreServer(t, s)
	d := wfData(t, wfCall(t, srv, "GET", "/api/ai/workflows/wf_bad", 200))
	if d["graphUnreadable"] != true {
		t.Fatalf("库里读不出来必须回 graphUnreadable=true，实得 %v（空画布会被读成「用户没画」）", d["graphUnreadable"])
	}
	cause, _ := d["graphErr"].(string)
	if strings.TrimSpace(cause) == "" {
		t.Fatal("graphErr 必须带上解析失败的原话，否则前端点名不了病因")
	}
	if nodes, _ := d["nodes"].([]any); len(nodes) != 0 {
		t.Fatalf("读不出来时不该画出节点，实得 %d 个", len(nodes))
	}
}

func TestWorkflowHandler_QueueRowNamesMissingJob(t *testing.T) {
	repo := workflow.NewMemRepo()
	_ = repo.SaveCandidate(&applypilot.Candidate{ID: "c1", Name: "张三"})
	// 一条挂在不存在的职位上，另一条职位查得到——两行必须在回包里分得开。
	_ = repo.SaveApplication(applypilot.Application{ID: "app_gone", CandidateID: "c1", JobID: "j_gone", Status: applypilot.AppPending, CreatedAt: 2})
	_ = repo.SaveApplication(applypilot.Application{ID: "app_ok", CandidateID: "c1", JobID: "j_ok", Status: applypilot.AppPending, CreatedAt: 1})
	_ = repo.SaveJob(applypilot.JobPosting{ID: "j_ok", Company: "某公司", Title: "Go 工程师"})

	ap := applypilot.New(applypilot.Deps{
		Repo: repo, Browser: applypilot.StubBrowser{}, Strategy: applypilot.DefaultStrategy(),
	})
	srv := wfTestServer(t, ap)
	d := wfData(t, wfCall(t, srv, "GET", "/api/ai/workflows/applications?status=all", 200))

	list, _ := d["applications"].([]any)
	if len(list) != 2 {
		t.Fatalf("应有两条待办，实得 %d 条", len(list))
	}
	byID := map[string]map[string]any{}
	for _, it := range list {
		o, _ := it.(map[string]any)
		id, _ := o["id"].(string)
		byID[id] = o
	}
	gone := byID["app_gone"]
	missing, _ := gone["jobMissing"].(string)
	if !strings.Contains(missing, "j_gone") {
		t.Fatalf("职位查不到的那行必须点名是哪条 jobId，实得 %q", missing)
	}
	if _, ok := gone["job"]; ok {
		t.Fatal("查不到职位却回带了 job 对象")
	}
	okRow := byID["app_ok"]
	if v, _ := okRow["jobMissing"].(string); v != "" {
		t.Fatalf("职位查得到时不许挂病因：%q", v)
	}
	job, _ := okRow["job"].(map[string]any)
	if job["title"] != "Go 工程师" {
		t.Fatalf("职位查得到必须回带职位快照，实得 %v", okRow["job"])
	}
}
