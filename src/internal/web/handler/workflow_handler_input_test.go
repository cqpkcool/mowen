package handler

// 聊天录入节点：HTTP 层必须把这一轮的新需求原样递到执行体的 ctx。
// 漏了这根线，界面上弹出录入窗、用户改了内容，后端仍按原任务重放——
// 「录入新需求走同一流程」就成了只看得见输入框、看不见效果的假功能。

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/workflow"
)

type inputCaptureRunner struct {
	ch chan string
}

func (r *inputCaptureRunner) RunWorkflow(ctx context.Context, _ *workflow.Workflow, _ string) (string, string) {
	r.ch <- workflow.RunInputFrom(ctx)
	return workflow.RunOK, "跑完"
}

func wfPostRun(t *testing.T, srv string, body string) {
	t.Helper()
	resp, err := http.Post(srv+"/api/ai/workflows/wfInput/run", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("立即运行应 200，实得 %d：%v", resp.StatusCode, out)
	}
}

func TestWorkflowHandler_RunNowCarriesChatInput(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"用户录入新需求", `{"inputText":"打开 google 搜索 gpt"}`, "打开 google 搜索 gpt"},
		{"按原任务重放", `{"inputText":""}`, ""},
		{"老客户端不带 body", `{}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 每档一套独立 store/scheduler：fire 是异步的，共用一套会被 inflight 的 409 干扰。
			s := wfMemStore(t, true)
			wfLedgerSave(t, s, "wfInput")
			runner := &inputCaptureRunner{ch: make(chan string, 1)}
			srv := wfLedgerServer(t, s, workflow.NewScheduler(s, workflow.NewExecutor(runner)), nil)
			wfPostRun(t, srv.URL, tc.body)
			select {
			case got := <-runner.ch:
				if got != tc.want {
					t.Fatalf("执行体收到的录入文本应是 %q，实得 %q", tc.want, got)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("执行体没被派发")
			}
		})
	}
}
