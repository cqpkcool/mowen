package handler

// 运行记录里的「已派发给员工 w-xxxx」是落库文本：旧记录存的是内部 ID，用户读不出是谁。
// 名册解析放在读侧（不回写库）：历史行、新行、列表「上次运行」三条读路径一处收口。
// 员工改名后旧记录跟着显示新名字；员工删掉 / 名册读不出来则原样保留 ID，绝不显示空白。

import (
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/web/services"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

const (
	wfNameWID     = "w-mow69f9h3764"
	wfNameWorker  = "周报小助手"
	wfNameSummary = "通用工作流「周报」已派发给员工 " + wfNameWID + "（1 个步骤；异步执行）"
)

// wfNameWorkers 只实现 List()；其余方法由嵌入的接口提供（这几条读路径用不到）。
type wfNameWorkers struct {
	daosvc.IWorkersDao
	rows  []*daosvc.Worker
	err   error
	calls int
}

func (s *wfNameWorkers) List() ([]*daosvc.Worker, error) {
	s.calls++
	return s.rows, s.err
}

func wfNameRoster() *wfNameWorkers {
	return &wfNameWorkers{rows: []*daosvc.Worker{
		{ID: wfNameWID, Name: wfNameWorker},
		{ID: "w-another99", Name: "另一位员工"},
	}}
}

func wfNameServer(t *testing.T, s *workflow.Store, roster daosvc.IWorkersDao) *httptest.Server {
	t.Helper()
	router := services.NewRouter()
	NewWorkflowHandler(s, nil, nil).withWorkers(roster).register(router)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	return srv
}

func wfNameSeed(t *testing.T, s *workflow.Store) *workflow.Workflow {
	t.Helper()
	w := &workflow.Workflow{
		ID: wfNameWID + "-wf", Name: "周报", Trigger: workflow.TriggerManual,
		WorkerID: wfNameWID, LastStatus: workflow.RunOK, LastSummary: wfNameSummary,
	}
	if err := s.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := s.AddRun(&workflow.Run{
		WorkflowID: w.ID, TriggerReason: "manual", Status: workflow.RunOK,
		Summary: wfNameSummary, DurationMs: 5,
	}); err != nil {
		t.Fatalf("AddRun: %v", err)
	}
	return w
}

func wfNameRunSummary(t *testing.T, out map[string]any) string {
	t.Helper()
	runs, ok := wfData(t, out)["runs"].([]any)
	if !ok || len(runs) == 0 {
		t.Fatalf("回包没有 runs 数组: %v", out)
	}
	row, ok := runs[0].(map[string]any)
	if !ok {
		t.Fatalf("runs[0] 形状不对: %v", runs[0])
	}
	s, _ := row["summary"].(string)
	return s
}

func wfNameListSummary(t *testing.T, out map[string]any) string {
	t.Helper()
	rows, ok := wfData(t, out)["workflows"].([]any)
	if !ok || len(rows) == 0 {
		t.Fatalf("回包没有 workflows 数组: %v", out)
	}
	row, ok := rows[0].(map[string]any)
	if !ok {
		t.Fatalf("workflows[0] 形状不对: %v", rows[0])
	}
	s, _ := row["lastSummary"].(string)
	return s
}

// TestWorkflowHandler_RunSummariesShowWorkerName 三条读路径都把员工 ID 换成名称。
func TestWorkflowHandler_RunSummariesShowWorkerName(t *testing.T) {
	s := wfMemStore(t, true)
	w := wfNameSeed(t, s)
	roster := wfNameRoster()
	srv := wfNameServer(t, s, roster)

	runSum := wfNameRunSummary(t, wfCall(t, srv, "GET", "/api/ai/workflows/"+w.ID+"/runs", 200))
	if !strings.Contains(runSum, wfNameWorker) || strings.Contains(runSum, wfNameWID) {
		t.Fatalf("运行记录摘要没换成员工名称：%q", runSum)
	}
	// 名称之外那句人话必须原样留着（不是把整句摘要换掉）。
	if !strings.Contains(runSum, "1 个步骤；异步执行") {
		t.Fatalf("替换把摘要正文改坏了：%q", runSum)
	}

	listSum := wfNameListSummary(t, wfCall(t, srv, "GET", "/api/ai/workflows", 200))
	if !strings.Contains(listSum, wfNameWorker) || strings.Contains(listSum, wfNameWID) {
		t.Fatalf("列表上次运行摘要没换成员工名称：%q", listSum)
	}

	getOut := wfCall(t, srv, "GET", "/api/ai/workflows/"+w.ID, 200)
	getSum, _ := wfData(t, getOut)["lastSummary"].(string)
	if !strings.Contains(getSum, wfNameWorker) || strings.Contains(getSum, wfNameWID) {
		t.Fatalf("单条详情摘要没换成员工名称：%q", getSum)
	}
}

// TestWorkflowHandler_RosterIsReadOncePerListRequest 列表有 N 条工作流也只查一次名册。
func TestWorkflowHandler_RosterIsReadOncePerListRequest(t *testing.T) {
	s := wfMemStore(t, true)
	wfNameSeed(t, s)
	for i := 0; i < 3; i++ {
		if err := s.Save(&workflow.Workflow{
			Name: "另一条", Trigger: workflow.TriggerManual,
			WorkerID: wfNameWID, LastSummary: wfNameSummary,
		}); err != nil {
			t.Fatalf("Save %d: %v", i, err)
		}
	}
	roster := wfNameRoster()
	srv := wfNameServer(t, s, roster)
	wfCall(t, srv, "GET", "/api/ai/workflows", 200)
	if roster.calls != 1 {
		t.Fatalf("列表请求查名册 %d 次，应为 1 次（逐行 wfJSON 会放大成 N 次 SQL）", roster.calls)
	}
}

// TestWorkflowHandler_WorkerRenameShowsUpInOldRuns 改名后历史记录也读新名字（不缓存名册）。
func TestWorkflowHandler_WorkerRenameShowsUpInOldRuns(t *testing.T) {
	s := wfMemStore(t, true)
	w := wfNameSeed(t, s)
	roster := wfNameRoster()
	srv := wfNameServer(t, s, roster)
	path := "/api/ai/workflows/" + w.ID + "/runs"

	first := wfNameRunSummary(t, wfCall(t, srv, "GET", path, 200))
	if !strings.Contains(first, wfNameWorker) {
		t.Fatalf("第一次没显示名称：%q", first)
	}
	roster.rows[0].Name = "改名后的周报助手"
	second := wfNameRunSummary(t, wfCall(t, srv, "GET", path, 200))
	if !strings.Contains(second, "改名后的周报助手") || strings.Contains(second, wfNameWorker) {
		t.Fatalf("改名后历史记录仍显示旧名：%q", second)
	}
}

// TestWorkflowHandler_MissingWorkerKeepsRawID 员工被删 / 名册读失败 / 没装配名册：一律保留原文。
func TestWorkflowHandler_MissingWorkerKeepsRawID(t *testing.T) {
	for _, tc := range []struct {
		name   string
		roster daosvc.IWorkersDao
	}{
		{"员工已删除", &wfNameWorkers{rows: []*daosvc.Worker{{ID: "w-other12345", Name: "别人"}}}},
		{"名册读失败", &wfNameWorkers{err: errors.New("workers 表读不出来")}},
		{"名册没装配", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := wfMemStore(t, true)
			w := wfNameSeed(t, s)
			srv := wfNameServer(t, s, tc.roster)
			got := wfNameRunSummary(t, wfCall(t, srv, "GET", "/api/ai/workflows/"+w.ID+"/runs", 200))
			if got != wfNameSummary {
				t.Fatalf("查不到员工时摘要应原样保留：%q", got)
			}
		})
	}
}

// TestSubstituteWorkerNames_Guards 短 ID 不误伤人话、空名称不制造空白、长 ID 优先。
func TestSubstituteWorkerNames_Guards(t *testing.T) {
	names := map[string]string{
		"w1":            "短 ID 员工",
		"w-long-1234":   "长名员工",
		"w-long-1234-x": "更长员工",
		"w-blank-9999":  "   ",
	}
	if got := substituteWorkerNames("w1 说了一句 workflow", names); got != "w1 说了一句 workflow" {
		t.Fatalf("短 ID 把正文改坏了：%q", got)
	}
	if got := substituteWorkerNames("派给 w-long-1234-x 与 w-blank-9999", names); got != "派给 更长员工 与 w-blank-9999" {
		t.Fatalf("长 ID 优先 / 空名称保留原 ID 没生效：%q", got)
	}
	if got := substituteWorkerNames("", names); got != "" {
		t.Fatalf("空摘要不该凭空长字：%q", got)
	}

	// 会话默认 id 里嵌着员工 id：复合串不能改坏，独立出现的那一个照样换。
	embedded := map[string]string{wfNameWID: wfNameWorker}
	if got := substituteWorkerNames("会话 default-"+wfNameWID+" 派给员工 "+wfNameWID+"。", embedded); got != "会话 default-"+wfNameWID+" 派给员工 "+wfNameWorker+"。" {
		t.Fatalf("复合 ID 被改坏 / 独立 ID 没换：%q", got)
	}
}

// TestWorkflowHandler_ProductionRegistersWorkerRoster 单测能自己注入名册，
// 但生产装配漏了 withWorkers 的话界面照样只看到 ID——把那一行钉住。
func TestWorkflowHandler_ProductionRegistersWorkerRoster(t *testing.T) {
	src, err := os.ReadFile("worker_handler.go")
	if err != nil {
		t.Fatalf("读 worker_handler.go: %v", err)
	}
	if !strings.Contains(string(src), ".withWorkers(h.workers)") {
		t.Fatal("WorkerHandler.Register 没把员工名册注入 WorkflowHandler：运行记录会退回显示内部 ID")
	}
}
