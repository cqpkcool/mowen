package handler

// 2026-11-07 线上事故的另一半：老库迁移失败时 EnsureSchema 返回错误，factory 跳过
// SetWorkflow，两个 handler 一律 503「未装配」。用户看到的是一句无从排查的话，
// 真因（CREATE INDEX ... phase 上老库没有这列）只躺在 27MB 的日志里。
// 这里钉住：降级必须把装配期病因原样带回界面，且注册点不能漏接这根线。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/web/services"
)

const wfNotReadyCause = "建工作流表失败: CREATE INDEX IF NOT EXISTS idx_workflow_runs_phase ON workflow_runs(phase, trigger_at)"

func wfNotReadyDecode(t *testing.T, resp *http.Response) (string, string) {
	t.Helper()
	defer resp.Body.Close()
	var out struct {
		OK      bool   `json:"ok"`
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("503 回包不是 JSON：%v", err)
	}
	return out.Code, out.Message
}

func TestWorkflowHandler_NotReadyExplainsAssemblyFailure(t *testing.T) {
	srv := wfLedgerServer(t, nil, nil, func(h *WorkflowHandler) *WorkflowHandler {
		return h.withInitCause(wfNotReadyCause)
	})
	resp, err := http.Get(srv.URL + "/api/ai/workflows")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 503 {
		t.Fatalf("期望 503，实得 %d", resp.StatusCode)
	}
	code, msg := wfNotReadyDecode(t, resp)
	if code != "WORKFLOW_NOT_READY" || !strings.Contains(msg, wfNotReadyCause) || !strings.Contains(msg, "重启服务") {
		t.Fatalf("降级没带上真病因：code=%s msg=%s", code, msg)
	}
}

func TestWorkflowExperienceHandler_NotReadyExplainsAssemblyFailure(t *testing.T) {
	x := &WorkflowExperienceHandler{initCause: wfNotReadyCause}
	router := services.NewRouter()
	x.register(router)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)

	for _, path := range []string{
		"/api/ai/workflows/experience/preview",
		"/api/ai/workflows/experience",
		"/api/ai/workflows/experience/apply",
	} {
		resp, err := http.Post(srv.URL+path, "application/json", strings.NewReader(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != 503 {
			t.Fatalf("%s 期望 503，实得 %d", path, resp.StatusCode)
		}
		code, msg := wfNotReadyDecode(t, resp)
		if code != "EXPERIENCE_NOT_READY" || !strings.Contains(msg, wfNotReadyCause) {
			t.Fatalf("%s 降级没带上真病因：code=%s msg=%s", path, code, msg)
		}
	}

	// 没有装配期病因时，至少要点名缺了哪个 DAO，不能又糊成一句「未装配」。
	plain := (&WorkflowExperienceHandler{}).notReadyCause()
	if !strings.Contains(plain, "工作流存储") || !strings.Contains(plain, "任务台账") {
		t.Fatalf("未点名缺失依赖：%s", plain)
	}
}

// 静态针脚：factory 失败分支与两个注册点都必须接上病因，否则上面两条只会测到空壳。
func TestWorkflowNotReadyCauseIsWiredAtAssembly(t *testing.T) {
	b, err := os.ReadFile("../factory.go")
	if err != nil {
		t.Fatal(err)
	}
	factory := string(b)
	if !strings.Contains(factory, "workerHandler.SetWorkflowCause(err.Error())") {
		t.Fatal("factory 的 EnsureSchema 失败分支没把病因递给 WorkerHandler")
	}
	wh, err := os.ReadFile("worker_handler.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(wh)
	for _, pin := range []string{"wfInitCause", "withInitCause(h.wfInitCause)"} {
		if !strings.Contains(src, pin) {
			t.Fatalf("WorkerHandler 注册点漏了 %q", pin)
		}
	}
	xe, err := os.ReadFile("workflow_experience_handler.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(xe), "initCause:          h.wfInitCause") {
		t.Fatal("经验提炼 handler 没接上装配期病因")
	}
}
