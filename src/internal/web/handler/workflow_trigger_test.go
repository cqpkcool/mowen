package handler

// 触发策略校验：cron 必须能被调度器解析；auto 必须有 cron 或正间隔。
// 这两条是「启用但永不触发」的唯一入口——坏表达式或全空的 auto 记录一旦落库，
// 界面上看不出任何异常，只能等用户发现它一直没跑过。

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/mowen/mowen-go/src/internal/web/services"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

// openWfStore 开一个内存 SQLite 上的工作流 store（建表即就绪）。
func openWfStore(t *testing.T) *workflow.Store {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open mem db: %v", err)
	}
	db.SetMaxOpenConns(1) // 内存库必须单连接，否则建表与读写各连各的 :memory:
	t.Cleanup(func() { _ = db.Close() })
	st := workflow.NewStore(db)
	if err := st.EnsureSchema(); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	return st
}

// wfServe 用给定 store + 调度器装配一条只含工作流路由的测试服务器。
func wfServe(t *testing.T, st *workflow.Store, sched *workflow.Scheduler) *httptest.Server {
	t.Helper()
	router := services.NewRouter()
	NewWorkflowHandler(st, sched, nil).register(router)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	return srv
}

// wfTriggerServer 装配一个带真实（内存 SQLite）store 的工作流路由服务器（不装调度器）。
func wfTriggerServer(t *testing.T) (*httptest.Server, *workflow.Store) {
	t.Helper()
	st := openWfStore(t)
	return wfServe(t, st, nil), st
}

// wfSend 发一次带 JSON body 的请求，返回状态码与解出的包络。
func wfSend(t *testing.T, srv *httptest.Server, method, path, body string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("%s %s: decode: %v", method, path, err)
	}
	return resp.StatusCode, out
}

func TestWorkflowHandler_TriggerValidation(t *testing.T) {
	srv, st := wfTriggerServer(t)
	cases := []struct {
		name string
		body string
		want int
	}{
		{"非法 cron", `{"name":"bad-cron","trigger":"auto","cron":"61 * * * *"}`, 400},
		{"auto 既无 cron 也无间隔", `{"name":"no-schedule","trigger":"auto","cron":"","intervalSec":0}`, 400},
		{"合法 cron", `{"name":"ok-cron","trigger":"auto","cron":"0 9 * * *"}`, 200},
		{"合法间隔", `{"name":"ok-interval","trigger":"auto","intervalSec":60}`, 200},
		{"手动不要求调度", `{"name":"manual","trigger":"manual"}`, 200},
	}
	for _, c := range cases {
		status, out := wfSend(t, srv, "POST", "/api/ai/workflows", c.body)
		if status != c.want {
			t.Fatalf("%s：状态码 %d，应为 %d；回包=%v", c.name, status, c.want, out)
		}
		if status == 400 && out["code"] != "WORKFLOW_TRIGGER_INVALID" {
			t.Fatalf("%s：错误码应为 WORKFLOW_TRIGGER_INVALID，实得 %v", c.name, out["code"])
		}
	}

	// 存量库里可能躺着旧版本写入的「auto 但没有任何调度策略」记录：
	// 启用这条动作也必须拦住，不能让它以「已启用」的样子永远等不到触发。
	legacy := &workflow.Workflow{Name: "legacy", Enabled: false, Trigger: workflow.TriggerAuto}
	if err := st.Save(legacy); err != nil {
		t.Fatalf("Save legacy: %v", err)
	}
	status, out := wfSend(t, srv, "POST", "/api/ai/workflows/"+legacy.ID+"/toggle", `{"enabled":true}`)
	if status != 400 || out["code"] != "WORKFLOW_TRIGGER_INVALID" {
		t.Fatalf("启用无调度策略的 auto 记录应回 400/WORKFLOW_TRIGGER_INVALID，实得 %d/%v", status, out["code"])
	}
}

// TestWorkflowHandler_RunNowUnknownIdIs404 手动运行一条不存在的工作流要点名 404。
//
// 调度器对未知 id 交不出任何东西（既不触发也不写执行记录），旧写法把这种情况当成成功：
// 界面回 200、按钮转一圈什么也没发生，用户读成「这一轮跑完了」。
func TestWorkflowHandler_RunNowUnknownIdIs404(t *testing.T) {
	st := openWfStore(t)
	// 调度器装好但从不 Start：这条路由只验「找不到这条工作流」的判定，不需要真实 tick。
	srv := wfServe(t, st, workflow.NewScheduler(st, workflow.NewExecutor(nil)))
	status, out := wfSend(t, srv, "POST", "/api/ai/workflows/wf_missing/run", "")
	if status != 404 || out["code"] != "WORKFLOW_NOT_FOUND" {
		t.Fatalf("未知 id 手动运行应回 404/WORKFLOW_NOT_FOUND，实得 %d/%v", status, out["code"])
	}
}

// TestWorkflowHandler_UpdateHonoursEmptyGraph 保存时「传了画布」按有没有这一格判，不按节点数判。
//
// 新建时空画布会回落默认图（那是出厂画布的唯一入口），但更新不能：那时 len(g.Nodes)>0 的写法
// 会把「存一份空画布」当成「没传」而保留旧图——将来若有清空白板的入口，界面表现为怎么清都清不掉。
func TestWorkflowHandler_UpdateHonoursEmptyGraph(t *testing.T) {
	srv, st := wfTriggerServer(t)
	status, out := wfSend(t, srv, "POST", "/api/ai/workflows", `{"name":"清空试验","trigger":"manual"}`)
	if status != 200 {
		t.Fatalf("新建失败：%v", out)
	}
	created, _ := out["data"].(map[string]any)
	id, _ := created["id"].(string)
	if nodes, _ := created["nodes"].([]any); len(nodes) == 0 {
		t.Fatalf("新建应带回落到默认图的节点：%v", out)
	}

	status, out = wfSend(t, srv, "PUT", "/api/ai/workflows/"+id,
		`{"name":"清空试验","trigger":"manual","graph":{"nodes":[],"edges":[]}}`)
	if status != 200 {
		t.Fatalf("保存空画布失败：%v", out)
	}
	saved, _ := out["data"].(map[string]any)
	if nodes, _ := saved["nodes"].([]any); len(nodes) != 0 {
		t.Fatalf("回包应报空画布，实得 %d 个节点", len(nodes))
	}
	w, err := st.Get(id)
	if err != nil || w == nil {
		t.Fatalf("Get: %v / %v", w, err)
	}
	if len(w.Graph.Nodes) != 0 {
		t.Fatalf("库里也应存成空画布，实得 %+v", w.Graph.Nodes)
	}
}
