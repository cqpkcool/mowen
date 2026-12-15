package handler

// P0/P1 语义收敛的 HTTP 出口验收：台账三列、在飞 409、删除级联、触发白名单、执行漂移。
//
// 为什么走真路由而不是直接调方法：这几条的正确性全在「注册点有没有接上」——
// runs() 少 Put 一格、runNow 少判一个 error、delete 少调一句级联，包内单测都看不出来，
// 用户只会看到状态条一直空着 / 又跑了一轮却什么都没发生 / 删完工作流留下一串孤儿序列。

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/web/services"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

// wfLedgerServer 挂真仓储 + 可选调度器；chain 允许再补 .withWorkers / .withSiteFlow 等装配。
func wfLedgerServer(t *testing.T, s *workflow.Store, sched *workflow.Scheduler, chain func(*WorkflowHandler) *WorkflowHandler) *httptest.Server {
	t.Helper()
	router := services.NewRouter()
	h := NewWorkflowHandler(s, sched, nil)
	if chain != nil {
		h = chain(h)
	}
	h.register(router)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	return srv
}

func wfLedgerSave(t *testing.T, s *workflow.Store, id string) {
	t.Helper()
	if err := s.Save(&workflow.Workflow{
		ID: id, Name: "台账-" + id, Trigger: workflow.TriggerManual,
		Graph: workflow.WorkflowGraph{Nodes: []workflow.GraphNode{
			{ID: "n1", Type: workflow.NodeStart, Config: map[string]any{}},
		}},
	}); err != nil {
		t.Fatalf("Save %s: %v", id, err)
	}
}

// TestWorkflowHandler_RunsExposeExecutionLedgerFields 状态条与终止按钮全靠这三格：
// phase 判「在不在飞」、loopRunId 精确 cancel、finishedAt 判真实收尾时刻。
// 少下发任何一格，前端就只能退回「扫员工全部 run」那种会误伤别人的旧做法。
func TestWorkflowHandler_RunsExposeExecutionLedgerFields(t *testing.T) {
	s := wfMemStore(t, true)
	wfLedgerSave(t, s, "wfLedger")
	dispatched := &workflow.Run{
		WorkflowID: "wfLedger", TriggerReason: "manual", Status: workflow.RunDispatched,
		Phase: workflow.PhaseDispatched, LoopRunID: "lr-inflight", Summary: "已按固化图派发",
	}
	final := &workflow.Run{
		WorkflowID: "wfLedger", TriggerReason: "manual", Status: workflow.RunAborted,
		Phase: workflow.PhaseFinal, LoopRunID: "lr-done", FinishedAt: 1700000000123,
		DurationMs: 812, Summary: "已被终止",
	}
	for _, r := range []*workflow.Run{dispatched, final} {
		if err := s.AddRun(r); err != nil {
			t.Fatalf("AddRun: %v", err)
		}
	}
	srv := wfLedgerServer(t, s, nil, nil)

	runs := wfRunsOpsList(t, srv, "wfLedger")
	if len(runs) != 2 {
		t.Fatalf("应有两条台账，实得 %d", len(runs))
	}
	var seenFlight, seenFinal bool
	for _, raw := range runs {
		row, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("runs 元素不是对象：%v", raw)
		}
		for _, key := range []string{"phase", "loopRunId", "finishedAt"} {
			if _, ok := row[key]; !ok {
				t.Fatalf("runs 回包缺 %s 这一格：%v", key, row)
			}
		}
		switch row["loopRunId"] {
		case "lr-inflight":
			seenFlight = true
			if row["phase"] != workflow.PhaseDispatched {
				t.Fatalf("在飞那条的 phase 应为 dispatched：%v", row)
			}
			if n, _ := row["finishedAt"].(float64); n != 0 {
				t.Fatalf("在飞行不该有收尾时刻：%v", row)
			}
		case "lr-done":
			seenFinal = true
			if row["phase"] != workflow.PhaseFinal {
				t.Fatalf("已收尾那条的 phase 应为 final：%v", row)
			}
			if n, _ := row["finishedAt"].(float64); int64(n) != final.FinishedAt {
				t.Fatalf("finishedAt 没按落库值下发：%v", row)
			}
			if row["status"] != workflow.RunAborted {
				t.Fatalf("终止后状态不该还是派发：%v", row)
			}
		}
	}
	if !seenFlight || !seenFinal {
		t.Fatalf("两条台账没都读回来：%v", runs)
	}
}

// blockingRunner 只用来制造「上一轮真在跑」的形状：占住 inflight 位直到测试放行。
// 不伪造异步台账（attach/finish 是包内私有），这里验的是 HTTP 层把 ErrWorkflowInFlight
// 翻成 409 而不是 200「已触发」。
type blockingRunner struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (r *blockingRunner) RunWorkflow(ctx context.Context, _ *workflow.Workflow, _ string) (string, string) {
	r.once.Do(func() { close(r.entered) })
	select {
	case <-r.release:
	case <-ctx.Done():
	}
	return workflow.RunOK, "放行后完成"
}

// TestWorkflowHandler_RunNowInFlightIs409 上一轮在跑时再点「立即运行」必须收到冲突，
// 而不是一句「已触发」加一条 skipped：用户会以为自己又跑了一轮。
func TestWorkflowHandler_RunNowInFlightIs409(t *testing.T) {
	s := wfMemStore(t, true)
	wfLedgerSave(t, s, "wfBusy")
	runner := &blockingRunner{entered: make(chan struct{}), release: make(chan struct{})}
	sched := workflow.NewScheduler(s, workflow.NewExecutor(runner))
	srv := wfLedgerServer(t, s, sched, nil)
	t.Cleanup(func() {
		select {
		case <-runner.release:
		default:
			close(runner.release)
		}
	})

	wfCall(t, srv, "POST", "/api/ai/workflows/wfBusy/run", 200)
	select {
	case <-runner.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("执行体没被派发，inflight 的形状没造出来")
	}
	out := wfCall(t, srv, "POST", "/api/ai/workflows/wfBusy/run", 409)
	if out["code"] != "WORKFLOW_IN_FLIGHT" {
		t.Fatalf("在飞时应回 WORKFLOW_IN_FLIGHT，实得 %v", out)
	}
	msg, _ := out["message"].(string)
	if !strings.Contains(msg, "上一轮") {
		t.Fatalf("409 没说清是上一轮还在跑：%q", msg)
	}
}

// ledgerSiteFlows 记录级联删除有没有真的被调用。ap_site_flows 没有外键指向工作流，
// 漏了这句就是一串孤儿行 + UNIQUE(workflow_id,node_id) 让下次同名新建读到旧序列。
type ledgerSiteFlows struct {
	mu    sync.Mutex
	calls []string
	err   error
}

func (f *ledgerSiteFlows) SiteFlowForNode(string, string) (*applypilot.SiteFlow, bool, error) {
	return nil, false, nil
}
func (f *ledgerSiteFlows) ListSiteFlows(string) ([]*applypilot.SiteFlow, error) { return nil, nil }
func (f *ledgerSiteFlows) DeleteSiteFlowsByWorkflow(id string) error {
	f.mu.Lock()
	f.calls = append(f.calls, id)
	f.mu.Unlock()
	return f.err
}

func TestWorkflowHandler_DeleteCascadesSiteFlows(t *testing.T) {
	s := wfMemStore(t, true)
	wfLedgerSave(t, s, "wfCascade")
	spy := &ledgerSiteFlows{}
	srv := wfLedgerServer(t, s, nil, func(h *WorkflowHandler) *WorkflowHandler {
		return h.withSiteFlow(nil, spy, "")
	})

	wfCall(t, srv, "DELETE", "/api/ai/workflows/wfCascade", 200)
	spy.mu.Lock()
	got := append([]string(nil), spy.calls...)
	spy.mu.Unlock()
	if len(got) != 1 || got[0] != "wfCascade" {
		t.Fatalf("删除工作流没显式清理 ap_site_flows：%v", got)
	}
	out := wfCall(t, srv, "GET", "/api/ai/workflows/wfCascade", 404)
	if out["code"] != "WORKFLOW_NOT_FOUND" {
		t.Fatalf("定义本身没删掉：%v", out)
	}
}

// TestWorkflowHandler_TriggerWhitelist 调度器只认 auto 一支、其余静默跳过；
// 写入非法 trigger 会让界面显示「已启用」却永远等不到触发点，必须在入库前 400 拦住。
func TestWorkflowHandler_TriggerWhitelist(t *testing.T) {
	for _, tc := range []struct {
		trigger string
		wantErr bool
	}{
		{"", false}, {workflow.TriggerManual, false}, {workflow.TriggerAuto, false},
		{"on-demand", true}, {"AUTO", true}, {"event", true}, {"manual ", true},
	} {
		msg := validateWorkflowTrigger(tc.trigger, "", 3600)
		if (msg != "") != tc.wantErr {
			t.Errorf("trigger=%q 校验结果 %q，wantErr=%v", tc.trigger, msg, tc.wantErr)
		}
	}
	s := wfMemStore(t, true)
	srv := wfLedgerServer(t, s, nil, nil)
	out := candRawCall(t, srv, "POST", "/api/ai/workflows", "application/json",
		[]byte(`{"name":"坏触发","trigger":"on-demand","intervalSec":60}`), 400)
	if out["code"] != "WORKFLOW_TRIGGER_INVALID" {
		t.Fatalf("非法 trigger 应回 WORKFLOW_TRIGGER_INVALID，实得 %v", out)
	}
	if !strings.Contains(out["message"].(string), "manual") {
		t.Fatalf("400 没告诉用户合法取值：%v", out)
	}
	rows, ok := wfData(t, wfCall(t, srv, "GET", "/api/ai/workflows", 200))["workflows"].([]any)
	if !ok || len(rows) != 0 {
		t.Fatalf("被拒的那条不该落库：%v", rows)
	}
}

// TestWorkflowHandler_ExecutionDriftAndBoundary 快照固化的是生成时刻的模型指纹，
// 换模型后界面必须点名漂移；旧格式（没记指纹）也要给一句「重新提炼」而不是假装一致。
func TestWorkflowHandler_ExecutionDriftAndBoundary(t *testing.T) {
	s := wfMemStore(t, true)
	p := &workflow.ExperiencePlaybook{
		Version: 1, Title: "经验回放", Summary: "摘要", Steps: []string{"第一步"},
		Source: workflow.ExperienceSource{
			WorkerID: "w-fingerprint",
			Execution: workflow.ExecutionBundle{
				ModelFingerprint: "openai/gpt-4o", SnapshotTakenAt: 1700000000000,
				AttachmentNames: []string{"简历.pdf"}, GraphNodeCount: 7,
			},
		},
	}
	w, err := workflow.NewExperienceWorkflow("经验回放", "w-fingerprint", "", p)
	if err != nil {
		t.Fatalf("构造经验工作流：%v", err)
	}
	if err := s.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	srv := wfLedgerServer(t, s, nil, func(h *WorkflowHandler) *WorkflowHandler {
		return h.withWorkerFingerprint(func(string) string { return "anthropic/claude-3" })
	})

	d := wfData(t, wfCall(t, srv, "GET", "/api/ai/workflows/"+w.ID, 200))
	drift, _ := d["executionDrift"].(string)
	if !strings.Contains(drift, "openai/gpt-4o") || !strings.Contains(drift, "anthropic/claude-3") {
		t.Fatalf("换模型后没点名漂移：%q", drift)
	}
	boundary, _ := d["executionBoundary"].(string)
	if !strings.Contains(boundary, "附件") || !strings.Contains(boundary, "密钥") {
		t.Fatalf("没下发执行包边界说明：%q", boundary)
	}

	// 同一模型不该弹警告，避免每次打开编辑器都看见一句假的「环境已变化」。
	same := wfLedgerServer(t, s, nil, func(h *WorkflowHandler) *WorkflowHandler {
		return h.withWorkerFingerprint(func(string) string { return "openai/gpt-4o" })
	})
	d2 := wfData(t, wfCall(t, same, "GET", "/api/ai/workflows/"+w.ID, 200))
	if d2["executionDrift"] != "" {
		t.Fatalf("模型没变却报漂移：%v", d2["executionDrift"])
	}
	if d2["executionBoundary"] == "" {
		t.Fatal("模型没变时边界说明也不该丢")
	}

	// 旧格式：生成时没记执行环境，要明说「重新提炼一次」。
	old := &workflow.ExperiencePlaybook{
		Version: 1, Title: "旧经验", Steps: []string{"第一步"},
	}
	ow, err := workflow.NewExperienceWorkflow("旧经验", "w-fingerprint", "", old)
	if err != nil {
		t.Fatalf("构造旧格式：%v", err)
	}
	if err := s.Save(ow); err != nil {
		t.Fatalf("Save old: %v", err)
	}
	d3 := wfData(t, wfCall(t, srv, "GET", "/api/ai/workflows/"+ow.ID, 200))
	if !strings.Contains(d3["executionDrift"].(string), "重新提炼") {
		t.Fatalf("旧格式没提示重新提炼：%v", d3["executionDrift"])
	}
	if d3["executionBoundary"] != "" {
		t.Fatalf("旧格式没有执行包，不该编一句边界说明：%v", d3["executionBoundary"])
	}
}
