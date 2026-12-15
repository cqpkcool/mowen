package handler

// 运行记录两条 DELETE 出口的 HTTP 形状：成功 / 归属 / 不存在 / 清空计数 / 未装配降级。
// 用真内存库 + 真路由，不做 handler 内部调用——路由注册漏了、参数名写错了，只有发请求才看得出来。

import (
	"net/http/httptest"
	"testing"

	"github.com/mowen/mowen-go/src/internal/web/services"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

func wfRunsOpsSeed(t *testing.T, s *workflow.Store) (wfA, wfB, runA, runB string) {
	t.Helper()
	for _, id := range []string{"wfRunsA", "wfRunsB"} {
		if err := s.Save(&workflow.Workflow{
			ID: id, Name: "运行记录-" + id, Trigger: workflow.TriggerManual,
			Graph: workflow.WorkflowGraph{Nodes: []workflow.GraphNode{
				{ID: "n1", Type: workflow.NodeStart, Config: map[string]any{}},
			}},
		}); err != nil {
			t.Fatalf("Save %s: %v", id, err)
		}
	}
	a := &workflow.Run{WorkflowID: "wfRunsA", TriggerReason: "manual", Status: workflow.RunOK, Summary: "A"}
	b := &workflow.Run{WorkflowID: "wfRunsB", TriggerReason: "manual", Status: workflow.RunOK, Summary: "B"}
	if err := s.AddRun(a); err != nil {
		t.Fatalf("AddRun A: %v", err)
	}
	if err := s.AddRun(b); err != nil {
		t.Fatalf("AddRun B: %v", err)
	}
	return "wfRunsA", "wfRunsB", a.ID, b.ID
}

func wfRunsOpsList(t *testing.T, srv *httptest.Server, wfID string) []any {
	t.Helper()
	out := wfCall(t, srv, "GET", "/api/ai/workflows/"+wfID+"/runs", 200)
	runs, ok := wfData(t, out)["runs"].([]any)
	if !ok {
		t.Fatalf("回包没有 runs 数组：%v", out)
	}
	return runs
}

func TestWorkflowHandler_DeleteRunIsScopedToWorkflow(t *testing.T) {
	s := wfMemStore(t, true)
	wfA, wfB, runA, runB := wfRunsOpsSeed(t, s)
	srv := wfStoreServer(t, s)

	// 拿 A 的路径删 B 的记录：必须 404，且 B 那条还在（Store 的联合条件生效）。
	out := wfCall(t, srv, "DELETE", "/api/ai/workflows/"+wfA+"/runs/"+runB, 404)
	if out["code"] != "WORKFLOW_RUN_NOT_FOUND" {
		t.Fatalf("跨工作流删除应回 WORKFLOW_RUN_NOT_FOUND，实得 %v", out["code"])
	}
	if got := len(wfRunsOpsList(t, srv, wfB)); got != 1 {
		t.Fatalf("B 的记录被动到了：%d 条", got)
	}

	wfCall(t, srv, "DELETE", "/api/ai/workflows/"+wfA+"/runs/"+runA, 200)
	if got := len(wfRunsOpsList(t, srv, wfA)); got != 0 {
		t.Fatalf("删完 A 还有 %d 条记录", got)
	}
	// 重复删同一条：404，不是静默 200（用户会以为又删了一条）。
	out = wfCall(t, srv, "DELETE", "/api/ai/workflows/"+wfA+"/runs/"+runA, 404)
	if out["code"] != "WORKFLOW_RUN_NOT_FOUND" {
		t.Fatalf("重复删应回 404，实得 %v", out["code"])
	}
}

func TestWorkflowHandler_ClearRunsRemovesAllAndReportsCount(t *testing.T) {
	s := wfMemStore(t, true)
	wfA, wfB, _, _ := wfRunsOpsSeed(t, s)
	if err := s.AddRun(&workflow.Run{
		WorkflowID: wfA, TriggerReason: "manual", Status: workflow.RunOK, Summary: "A2",
	}); err != nil {
		t.Fatalf("AddRun A2: %v", err)
	}
	srv := wfStoreServer(t, s)

	out := wfCall(t, srv, "DELETE", "/api/ai/workflows/"+wfA+"/runs", 200)
	if n, _ := wfData(t, out)["deleted"].(float64); n != 2 {
		t.Fatalf("清空应回 deleted=2，实得 %v", wfData(t, out))
	}
	if got := len(wfRunsOpsList(t, srv, wfA)); got != 0 {
		t.Fatalf("清空后 A 还有 %d 条记录", got)
	}
	if got := len(wfRunsOpsList(t, srv, wfB)); got != 1 {
		t.Fatalf("清空串到 B 了：%d 条", got)
	}
	// 再清一次是合法的空操作（不是 404）。
	wfCall(t, srv, "DELETE", "/api/ai/workflows/"+wfA+"/runs", 200)
}

func TestWorkflowHandler_RunDeletesNeedStore(t *testing.T) {
	router := services.NewRouter()
	NewWorkflowHandler(nil, nil, nil).register(router)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)

	for _, path := range []string{
		"/api/ai/workflows/wf1/runs",
		"/api/ai/workflows/wf1/runs/wr1",
	} {
		out := wfCall(t, srv, "DELETE", path, 503)
		if out["code"] != "WORKFLOW_NOT_READY" {
			t.Fatalf("%s 未装配时应回 WORKFLOW_NOT_READY，实得 %v", path, out["code"])
		}
	}
}
