package handler

// toggle 那条路由的两条分支必须分开：库里读不出来（500）与真没这条工作流（404）。
//
// 前端启停走的是 PUT /api/ai/workflows/:id，这条 POST 全仓只有路由声明、上面的 register
// 和这两份判据引用它。正因界面上撞不到，归因写错了没人会发现——只有日志默默说谎：
// 库在坏的时候回 404「工作流不存在」，值班的人会去反复确认 id 有没有打错。

import (
	"database/sql"
	"net/http/httptest"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/mowen/mowen-go/src/internal/web/services"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

// wfMemStore 起一枚内存库工作流仓储；ensureSchema=false 时整张 workflow_defs 不存在，
// 任何读路径都会失败——这就是「库读不出来」的故障形状，不必为测试导出 Store 的 *sql.DB。
func wfMemStore(t *testing.T, ensureSchema bool) *workflow.Store {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open mem db: %v", err)
	}
	// 内存库必须限制单连接，否则建表与写入不在同一库里（与 workflow 包同一条口径）。
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	s := workflow.NewStore(db)
	if ensureSchema {
		if err := s.EnsureSchema(); err != nil {
			t.Fatalf("EnsureSchema: %v", err)
		}
	}
	return s
}

// wfStoreServer 挂一个真仓储（scheduler 留 nil：toggle 不该碰调度器）的路由。
func wfStoreServer(t *testing.T, s *workflow.Store) *httptest.Server {
	t.Helper()
	router := services.NewRouter()
	NewWorkflowHandler(s, nil, nil).register(router)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	return srv
}

func TestWorkflowHandler_ToggleMissingWorkflowIs404(t *testing.T) {
	out := wfCall(t, wfStoreServer(t, wfMemStore(t, true)), "POST", "/api/ai/workflows/wf_absent/toggle", 404)
	if out["code"] != "WORKFLOW_NOT_FOUND" {
		t.Fatalf("确实没有这条工作流时才该回 WORKFLOW_NOT_FOUND，实得 %v", out["code"])
	}
}

// TestWorkflowHandler_ToggleReadFailureIsNot404 钉住「读失败 ≠ 不存在」：
// 库读不出来必须回 500 并把病因带在 message 里，不许套上「工作流不存在」。
func TestWorkflowHandler_ToggleReadFailureIsNot404(t *testing.T) {
	out := wfCall(t, wfStoreServer(t, wfMemStore(t, false)), "POST", "/api/ai/workflows/wf_any/toggle", 500)
	if out["code"] != "WORKFLOW_LOAD_FAILED" {
		t.Fatalf("读失败应回 WORKFLOW_LOAD_FAILED，实得 %v（回包=%v）", out["code"], out)
	}
	msg, _ := out["message"].(string)
	if strings.Contains(msg, "工作流不存在") {
		t.Fatalf("读失败被归成「不存在」，用户会去查 id 而该查的是库：%q", msg)
	}
	if !strings.Contains(msg, "查询工作流失败") {
		t.Fatalf("message 没带上病因，读不出来的那一圈仍然无痕：%q", msg)
	}
}
