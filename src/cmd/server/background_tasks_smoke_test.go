package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/app"
	"github.com/mowen/mowen-go/src/internal/bg"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/smoke"
)

// TestBackgroundTasksPanelEndpoints 真实启动 Web 服务，校验后台任务管理面板的三个 HTTP 端点：
//   - GET  /api/ai/workers/:id/background-tasks      （列表：含 PID / 端口 / URL / 状态）
//   - GET  /api/ai/workers/:id/background-tasks/:tid/output
//   - POST /api/ai/workers/:id/background-tasks/:tid/kill
//
// 不依赖 AI 模型：进程级 bg.Instance() 直接 Start 真实子进程，绕过 worker 对话流。
func TestBackgroundTasksPanelEndpoints(t *testing.T) {
	tmp, err := os.MkdirTemp("", "mowen-bgtest")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)

	config := cfg.CreateFromArgs([]string{"--rootDir=" + tmp})
	// 第三个 false = 这个测试进程不开任何桌面脸（reveal 因此只会回 none，不起浏览器）。
	a, err := app.Build(config, filepath.Join(tmp, "worker.db"), 0, false)
	if err != nil {
		t.Fatalf("build 失败: %v", err)
	}
	if err := a.Server.Start(); err != nil {
		a.Cleanup()
		t.Fatalf("服务启动失败: %v", err)
	}
	base := a.Server.BaseURL()
	defer func() { a.Server.Stop(); a.Cleanup() }()

	client := &http.Client{Timeout: 30 * time.Second}

	// 1) 创建一个 worker（面板挂靠 worker 模块）
	code, body := smoke.HTTPCall(client, "POST", base+"/api/ai/workers",
		fmt.Sprintf(`{"name":"bgtest-%d","system_prompt":"hi"}`, time.Now().UnixMilli()))
	if code != 200 {
		t.Fatalf("创建 worker 失败: %d %s", code, smoke.Clip(body))
	}
	var created struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		t.Fatalf("解析 worker 响应失败: %v | %s", err, body)
	}
	wid := created.Data.ID
	if wid == "" {
		t.Fatalf("worker id 为空: %s", body)
	}
	t.Logf("创建 worker id=%s", wid)

	// 2) 直接往进程级后台 store 注入两个真实任务（绕过 AI 对话流）
	//    任务 A：真实长进程（验证 PID / 状态 running）；任务 B：带端口的命令（验证端口检测 + URL 推断）
	realProc := bg.Instance().Start("sess-bg", `cmd /c ping -n 120 127.0.0.1`, tmp)
	portProc := bg.Instance().Start("sess-bg", `python -m http.server 8099`, tmp)
	if realProc == nil || portProc == nil {
		t.Fatal("bg.Instance().Start 返回 nil")
	}
	t.Logf("注入任务 A=%s B=%s", realProc.ID, portProc.ID)

	// 3) 列表端点：应返回两个任务，且含 PID/端口/URL/状态
	code, body = smoke.HTTPCall(client, "GET", base+"/api/ai/workers/"+wid+"/background-tasks", "")
	if code != 200 {
		t.Fatalf("listTasks 失败: %d %s", code, smoke.Clip(body))
	}
	var listResp struct {
		Data struct {
			Tasks []struct {
				ID        string `json:"id"`
				Status    string `json:"status"`
				PID       int    `json:"pid"`
				Port      int    `json:"port"`
				URL       string `json:"url"`
				Command   string `json:"command"`
				Name      string `json:"name"`
				DurationMs int64 `json:"durationMs"`
			} `json:"tasks"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &listResp); err != nil {
		t.Fatalf("解析 list 响应失败: %v | %s", err, body)
	}
	if len(listResp.Data.Tasks) < 2 {
		t.Fatalf("期望至少 2 个后台任务，实际 %d: %s", len(listResp.Data.Tasks), body)
	}

	byID := map[string]struct {
		Status     string
		PID        int
		Port       int
		URL        string
		Name       string
		DurationMs int64
	}{}
	for _, tsk := range listResp.Data.Tasks {
		byID[tsk.ID] = struct {
			Status     string
			PID        int
			Port       int
			URL        string
			Name       string
			DurationMs int64
		}{tsk.Status, tsk.PID, tsk.Port, tsk.URL, tsk.Name, tsk.DurationMs}
	}
	aA, okA := byID[realProc.ID]
	if !okA {
		t.Fatalf("列表未包含任务 A(%s): %s", realProc.ID, body)
	}
	aB, okB := byID[portProc.ID]
	if !okB {
		t.Fatalf("列表未包含任务 B(%s): %s", portProc.ID, body)
	}
	if aA.Status != "running" {
		t.Errorf("任务 A 状态应为 running，实际 %q", aA.Status)
	}
	if aA.PID <= 0 {
		t.Errorf("任务 A PID 应 > 0，实际 %d", aA.PID)
	}
	if aB.Port != 8099 {
		t.Errorf("任务 B 端口应检测为 8099，实际 %d", aB.Port)
	}
	if aB.URL != "http://localhost:8099" {
		t.Errorf("任务 B URL 应推断为 http://localhost:8099，实际 %q", aB.URL)
	}
	if aB.Name == "" {
		t.Errorf("任务 B name 不应为空")
	}
	t.Logf("列表校验通过: A(PID=%d,status=%s) B(port=%d,url=%s,name=%s)",
		aA.PID, aA.Status, aB.Port, aB.URL, aB.Name)

	// 4) 输出端点：真实进程应已有输出（ping 会打印 Reply）。先等 1.5s 让首行 Reply 产出。
	time.Sleep(1500 * time.Millisecond)
	code, body = smoke.HTTPCall(client, "GET",
		base+"/api/ai/workers/"+wid+"/background-tasks/"+realProc.ID+"/output", "")
	if code != 200 {
		t.Fatalf("getOutput 失败: %d %s", code, smoke.Clip(body))
	}
	var outResp struct {
		Data struct {
			Output string `json:"output"`
			Length int    `json:"length"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &outResp); err != nil {
		t.Fatalf("解析 output 响应失败: %v | %s", err, body)
	}
	t.Logf("任务 A 输出长度=%d", outResp.Data.Length)

	// 5) 终止端点：kill 任务 A
	code, body = smoke.HTTPCall(client, "POST",
		base+"/api/ai/workers/"+wid+"/background-tasks/"+realProc.ID+"/kill", "")
	if code != 200 {
		t.Fatalf("killTask 失败: %d %s", code, smoke.Clip(body))
	}
	var killResp struct {
		Data struct {
			Killed bool `json:"killed"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &killResp); err != nil {
		t.Fatalf("解析 kill 响应失败: %v | %s", err, body)
	}
	if !killResp.Data.Killed {
		t.Errorf("kill 响应 killed 应为 true: %s", body)
	}

	// 6) 终止后再次列表：任务 A 应不再是 running（killed 或 done）
	time.Sleep(400 * time.Millisecond)
	code, body = smoke.HTTPCall(client, "GET", base+"/api/ai/workers/"+wid+"/background-tasks", "")
	if code != 200 {
		t.Fatalf("listTasks(2) 失败: %d %s", code, smoke.Clip(body))
	}
	var list2 struct {
		Data struct {
			Tasks []struct {
				ID     string `json:"id"`
				Status string `json:"status"`
			} `json:"tasks"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &list2); err != nil {
		t.Fatalf("解析 list2 响应失败: %v | %s", err, body)
	}
	for _, tsk := range list2.Data.Tasks {
		if tsk.ID == realProc.ID && tsk.Status == "running" {
			t.Errorf("任务 A 已被 kill，状态不应再为 running，实际 %q", tsk.Status)
		}
	}

	// 7) 清理：kill 任务 B，避免残留监听进程
	_, _ = smoke.HTTPCall(client, "POST",
		base+"/api/ai/workers/"+wid+"/background-tasks/"+portProc.ID+"/kill", "")
}
