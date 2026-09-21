package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/orchestration"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// newTestTeamRouter 创建临时数据库 + TeamHandler 路由。
func newTestTeamRouter(t *testing.T) (*services.Router, *dao.Factory, func()) {
	t.Helper()
	dir, err := os.MkdirTemp("", "mowen-team-http-")
	if err != nil {
		t.Fatalf("创建临时目录失败: %v", err)
	}
	dbPath := filepath.Join(dir, "team.db")
	factory, err := dao.NewFactory(dbPath)
	if err != nil {
		os.RemoveAll(dir)
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	router := services.NewRouter()
	NewTeamHandler(factory.Teams, factory.TeamMembers, factory.Workers, newTestOrchestrator(factory), nil).Register(router)
	cleanup := func() { factory.Close(); os.RemoveAll(dir) }
	return router, factory, cleanup
}

// teamDoReq 发送 HTTP 请求并解析 {ok,data} 包络。
func teamDoReq(t *testing.T, router *services.Router, method, path, body string) (int, map[string]any) {
	t.Helper()
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	var resp map[string]any
	if w.Body.Len() > 0 {
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("响应 JSON 解析失败 code=%d body=%s: %v", w.Code, w.Body.String(), err)
		}
	}
	return w.Code, resp
}

// stubOrchestrator 编排器桩：不调 LLM，按团队实际成员返回固定产出，供 handler 层测路由与包络。
// 与真实 Engine 一致：运行态只在返回值里，不落库。
type stubOrchestrator struct {
	teams   daosvc.ITeamDao
	members daosvc.ITeamMemberDao
}

func newTestOrchestrator(f *dao.Factory) *stubOrchestrator {
	return &stubOrchestrator{teams: f.Teams, members: f.TeamMembers}
}

func (s *stubOrchestrator) Run(_ context.Context, req *orchestration.RunRequest) (*orchestration.RunResult, error) {
	t := s.teams.FindByID(req.TeamID)
	if t == nil {
		return nil, common.ErrNotFound("团队不存在: " + req.TeamID)
	}
	if t.ManagerWorkerID == "" {
		return nil, common.ErrBadRequest("该团队尚未设置 Manager，无法开始团队对话")
	}
	items := make([]*orchestration.Item, 0)
	for i, m := range s.members.ListByTeam(req.TeamID) {
		items = append(items, &orchestration.Item{
			ID: "i" + fmt.Sprint(i), WorkerID: m.WorkerID, Seq: i,
			Instruction: req.UserText, Status: orchestration.ItemDone, Output: "产出:" + m.WorkerID,
		})
	}
	return &orchestration.RunResult{
		RunID: "r1", Status: orchestration.StatusDone,
		Summary: "汇总: " + req.UserText, Items: items,
	}, nil
}

// createTestWorker 创建一名员工，供 team_members 外键引用。
func createTestWorker(t *testing.T, factory *dao.Factory, name string) string {
	t.Helper()
	w := &daosvc.Worker{Name: name}
	w, err := factory.Workers.Create(w)
	if err != nil {
		t.Fatalf("创建员工失败: %v", err)
	}
	return w.ID
}

func TestTeamHandler_CRUD(t *testing.T) {
	router, factory, cleanup := newTestTeamRouter(t)
	defer cleanup()

	wid := createTestWorker(t, factory, "dev-a")

	// 创建团队
	code, resp := teamDoReq(t, router, "POST", "/api/ai/teams", `{"name":"backend","description":"后端组","systemPrompt":"you are backend"}`)
	if code != 200 || !respOk(resp) {
		t.Fatalf("创建团队失败 code=%d resp=%+v", code, resp)
	}
	team := respDataMap(resp)
	id := team["id"].(string)

	// 列出
	code, resp = teamDoReq(t, router, "GET", "/api/ai/teams", "")
	if code != 200 || !respOk(resp) {
		t.Fatalf("列出团队失败 code=%d resp=%+v", code, resp)
	}
	list := respDataArray(resp)
	if len(list) != 1 {
		t.Fatalf("团队列表应有 1 条，实际 %d", len(list))
	}
	if int(list[0].(map[string]any)["memberCount"].(float64)) != 0 {
		t.Fatalf("新建团队成员数应为 0，实际 %+v", list[0])
	}

	// 获取详情
	code, resp = teamDoReq(t, router, "GET", "/api/ai/teams/"+id, "")
	if code != 200 || !respOk(resp) {
		t.Fatalf("获取团队失败 code=%d resp=%+v", code, resp)
	}
	got := respDataMap(resp)
	if got["name"] != "backend" {
		t.Fatalf("团队名不符: %+v", got)
	}

	// 更新
	code, resp = teamDoReq(t, router, "PUT", "/api/ai/teams/"+id, `{"name":"backend-renamed","description":"desc2","systemPrompt":"sp2","managerWorkerId":"`+wid+`"}`)
	if code != 200 || !respOk(resp) {
		t.Fatalf("更新团队失败 code=%d resp=%+v", code, resp)
	}
	if respDataMap(resp)["name"] != "backend-renamed" {
		t.Fatalf("更新后名不符: %+v", respDataMap(resp))
	}

	// 删除
	code, resp = teamDoReq(t, router, "DELETE", "/api/ai/teams/"+id, "")
	if code != 200 || !respOk(resp) {
		t.Fatalf("删除团队失败 code=%d resp=%+v", code, resp)
	}
	code, resp = teamDoReq(t, router, "GET", "/api/ai/teams/"+id, "")
	if code != 404 {
		t.Fatalf("删除后应 404，实际 code=%d", code)
	}
}

func TestTeamHandler_Members(t *testing.T) {
	router, factory, cleanup := newTestTeamRouter(t)
	defer cleanup()

	wid1 := createTestWorker(t, factory, "m1")
	wid2 := createTestWorker(t, factory, "m2")

	code, resp := teamDoReq(t, router, "POST", "/api/ai/teams", `{"name":"team-m"}`)
	if code != 200 || !respOk(resp) {
		t.Fatalf("创建团队失败: %+v", resp)
	}
	id := respDataMap(resp)["id"].(string)

	// 添加成员
	code, resp = teamDoReq(t, router, "POST", "/api/ai/teams/"+id+"/members", `{"workerId":"`+wid1+`","roleInTeam":"lead","priority":10}`)
	if code != 200 || !respOk(resp) {
		t.Fatalf("添加成员失败 code=%d resp=%+v", code, resp)
	}
	code, resp = teamDoReq(t, router, "POST", "/api/ai/teams/"+id+"/members", `{"workerId":"`+wid2+`","roleInTeam":"dev","priority":5}`)
	if code != 200 || !respOk(resp) {
		t.Fatalf("添加成员2失败 code=%d resp=%+v", code, resp)
	}

	// 列表中的 memberCount 应聚合为 2
	code, resp = teamDoReq(t, router, "GET", "/api/ai/teams", "")
	list := respDataArray(resp)
	if len(list) != 1 || int(list[0].(map[string]any)["memberCount"].(float64)) != 2 {
		t.Fatalf("团队列表成员数应为 2，实际 %+v", list)
	}

	// 列出成员
	code, resp = teamDoReq(t, router, "GET", "/api/ai/teams/"+id+"/members", "")
	if code != 200 || !respOk(resp) {
		t.Fatalf("列出成员失败 code=%d resp=%+v", code, resp)
	}
	ms := respDataArray(resp)
	if len(ms) != 2 {
		t.Fatalf("成员应有 2 条，实际 %d", len(ms))
	}

	// 删除成员
	code, resp = teamDoReq(t, router, "DELETE", "/api/ai/teams/"+id+"/members/"+wid1, "")
	if code != 200 || !respOk(resp) {
		t.Fatalf("删除成员失败 code=%d resp=%+v", code, resp)
	}
	code, resp = teamDoReq(t, router, "GET", "/api/ai/teams/"+id+"/members", "")
	ms = respDataArray(resp)
	if len(ms) != 1 {
		t.Fatalf("删除后成员应有 1 条，实际 %d", len(ms))
	}

	// 删除团队后成员应级联清空
	teamDoReq(t, router, "DELETE", "/api/ai/teams/"+id, "")
	if factory.TeamMembers.CountByTeam(id) != 0 {
		t.Fatal("团队删除后成员未级联清空")
	}
}

func TestTeamHandler_SetManager(t *testing.T) {
	router, factory, cleanup := newTestTeamRouter(t)
	defer cleanup()

	wid := createTestWorker(t, factory, "mgr")
	code, resp := teamDoReq(t, router, "POST", "/api/ai/teams", `{"name":"team-mgr"}`)
	if code != 200 || !respOk(resp) {
		t.Fatalf("创建团队失败: %+v", resp)
	}
	id := respDataMap(resp)["id"].(string)

	code, resp = teamDoReq(t, router, "PUT", "/api/ai/teams/"+id+"/manager", `{"managerWorkerId":"`+wid+`"}`)
	if code != 200 || !respOk(resp) {
		t.Fatalf("设置 manager 失败 code=%d resp=%+v", code, resp)
	}
	code, resp = teamDoReq(t, router, "GET", "/api/ai/teams/"+id, "")
	got := respDataMap(resp)
	if got["managerWorkerId"] != wid {
		t.Fatalf("manager 设置未生效: %+v", got)
	}
}

// TestTeamHandler_AutoManager 设计文档 §7 验收标准 3/4：
//   - 首个加入的成员自动成为 manager；
//   - 已有 manager 时新增成员不夺权；
//   - 移除 manager 后自动推举剩余 priority 最高者；
//   - 移除最后一名成员后 manager 置空。
func TestTeamHandler_AutoManager(t *testing.T) {
	router, factory, cleanup := newTestTeamRouter(t)
	defer cleanup()

	lead := createTestWorker(t, factory, "auto-lead")   // priority 10
	senior := createTestWorker(t, factory, "auto-mid")  // priority 8
	junior := createTestWorker(t, factory, "auto-juni") // priority 1

	code, resp := teamDoReq(t, router, "POST", "/api/ai/teams", `{"name":"team-auto"}`)
	if code != 200 || !respOk(resp) {
		t.Fatalf("创建团队失败: %+v", resp)
	}
	id := respDataMap(resp)["id"].(string)
	managerOf := func() string {
		_, r := teamDoReq(t, router, "GET", "/api/ai/teams/"+id, "")
		m, _ := respDataMap(r)["managerWorkerId"].(string)
		return m
	}

	// 1) 首个成员自动成为 manager
	code, resp = teamDoReq(t, router, "POST", "/api/ai/teams/"+id+"/members", `{"workerId":"`+junior+`","priority":1}`)
	if code != 200 || !respOk(resp) {
		t.Fatalf("添加成员失败 code=%d resp=%+v", code, resp)
	}
	if got := managerOf(); got != junior {
		t.Fatalf("首个成员应自动成为 manager，实际 %q", got)
	}

	// 2) 后续更高 priority 成员加入不动 manager（已有 manager 不自动夺权）
	teamDoReq(t, router, "POST", "/api/ai/teams/"+id+"/members", `{"workerId":"`+lead+`","priority":10}`)
	teamDoReq(t, router, "POST", "/api/ai/teams/"+id+"/members", `{"workerId":"`+senior+`","priority":8}`)
	if got := managerOf(); got != junior {
		t.Fatalf("已有 manager 时新增成员不应改 manager，实际 %q", got)
	}

	// 3) 移除 manager 后自动推举剩余 priority 最高者（lead=10）
	code, resp = teamDoReq(t, router, "DELETE", "/api/ai/teams/"+id+"/members/"+junior, "")
	if code != 200 || !respOk(resp) {
		t.Fatalf("移除 manager 失败 code=%d resp=%+v", code, resp)
	}
	if got := managerOf(); got != lead {
		t.Fatalf("移除 manager 后应推举 priority 最高者 %s，实际 %q", lead, got)
	}

	// 4) 再移除 manager 推举次高者（senior=8）
	teamDoReq(t, router, "DELETE", "/api/ai/teams/"+id+"/members/"+lead, "")
	if got := managerOf(); got != senior {
		t.Fatalf("应推举次高 priority %s，实际 %q", senior, got)
	}

	// 5) 移除最后一名成员后 manager 置空
	teamDoReq(t, router, "DELETE", "/api/ai/teams/"+id+"/members/"+senior, "")
	if got := managerOf(); got != "" {
		t.Fatalf("无成员时 manager 应置空，实际 %q", got)
	}
}

// TestWorkerHandler_TeamRefGuard 设计文档 §7 验收标准 5：
// 被团队引用的 worker 不允许删除（RESTRICT），且错误是可读的业务错误而非裸 SQLite 报错。
func TestWorkerHandler_TeamRefGuard(t *testing.T) {
	_, factory, cleanup := newTestTeamRouter(t)
	defer cleanup()

	wid := createTestWorker(t, factory, "ref-worker")
	team := &daosvc.Team{Name: "team-ref"}
	team, err := factory.Teams.Create(team)
	if err != nil {
		t.Fatalf("创建团队失败: %v", err)
	}

	// 未装配 teamMembers 时退化为不预检（不误伤未启用团队模块的场景）
	bare := &WorkerHandler{}
	if err := bare.checkWorkerNotInTeam(wid); err != nil {
		t.Fatalf("未装配 teamMembers 时应跳过预检，实际返回 %v", err)
	}

	h := &WorkerHandler{teamMembers: factory.TeamMembers}

	// 未被引用 → 放行
	if err := h.checkWorkerNotInTeam(wid); err != nil {
		t.Fatalf("未被团队引用时应放行，实际返回 %v", err)
	}

	// 加入团队后 → 拦截
	factory.TeamMembers.Save(&daosvc.TeamMember{TeamID: team.ID, WorkerID: wid, Priority: 1})
	err = h.checkWorkerNotInTeam(wid)
	if err == nil {
		t.Fatal("被团队引用时应拦下删除")
	}
	if common.AsBizError(err) == nil {
		t.Fatalf("应返回业务错误，实际 %T: %v", err, err)
	}
	if !strings.Contains(err.Error(), "请先从团队中移除") {
		t.Fatalf("错误文案应可操作，实际: %v", err)
	}

	// 移除成员后 → 重新放行
	factory.TeamMembers.Delete(team.ID, wid)
	if err := h.checkWorkerNotInTeam(wid); err != nil {
		t.Fatalf("移除成员后应放行，实际返回 %v", err)
	}
}

// TestTeamHandler_OrchestrationAPI Phase 2 编排 API：POST /:id/chat（运行态不落库，无历史查询入口）。
func TestTeamHandler_OrchestrationAPI(t *testing.T) {
	router, factory, cleanup := newTestTeamRouter(t)
	defer cleanup()

	mgr := createTestWorker(t, factory, "orch-mgr")
	dev := createTestWorker(t, factory, "orch-dev")

	code, resp := teamDoReq(t, router, "POST", "/api/ai/teams", `{"name":"team-orch"}`)
	if code != 200 || !respOk(resp) {
		t.Fatalf("创建团队失败: %+v", resp)
	}
	id := respDataMap(resp)["id"].(string)

	// 未设 manager → 拒绝
	code, resp = teamDoReq(t, router, "POST", "/api/ai/teams/"+id+"/chat", `{"text":"做登录页","sessionId":"s1"}`)
	if code == 200 {
		t.Fatalf("未设 manager 应拒绝，实际 %+v", resp)
	}
	if !strings.Contains(fmt.Sprint(resp["message"]), "Manager") {
		t.Fatalf("错误文案应提示 Manager，实际: %+v", resp)
	}

	// 加两个成员（首个自动成为 manager）
	for _, w := range []string{mgr, dev} {
		code, resp = teamDoReq(t, router, "POST", "/api/ai/teams/"+id+"/members", `{"workerId":"`+w+`","priority":1}`)
		if code != 200 || !respOk(resp) {
			t.Fatalf("添加成员失败 code=%d resp=%+v", code, resp)
		}
	}

	// 发起团队对话
	code, resp = teamDoReq(t, router, "POST", "/api/ai/teams/"+id+"/chat", `{"text":"做登录页","sessionId":"s1"}`)
	if code != 200 || !respOk(resp) {
		t.Fatalf("团队对话失败 code=%d resp=%+v", code, resp)
	}
	data := respDataMap(resp)
	if data["status"] != orchestration.StatusDone {
		t.Fatalf("状态应为 done，实际 %+v", data["status"])
	}
	if data["summary"] != "汇总: 做登录页" {
		t.Fatalf("汇总不符: %+v", data["summary"])
	}
	items, _ := data["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("派发项应为 2，实际 %d", len(items))
	}
	// 前端 renderTeamChatResult 直接渲染 workerName/workerId/status/output/error，键名即契约
	first := items[0].(map[string]any)
	if first["workerName"] == nil || first["status"] != orchestration.ItemDone {
		t.Fatalf("派发项应带 workerName 且成功: %+v", first)
	}
	if _, ok := first["output"]; !ok {
		t.Fatalf("派发项应带 output: %+v", first)
	}
	if runID, _ := data["runId"].(string); runID == "" {
		t.Fatal("应返回 runId")
	}

	// 派发历史接口已随 team_runs / team_run_items 两表一并删除 → 404
	for _, p := range []string{"/api/ai/teams/" + id + "/runs", "/api/ai/teams/runs/r1"} {
		if code, _ = teamDoReq(t, router, "GET", p, ""); code != 404 {
			t.Fatalf("%s 应已下线（404），实际 %d", p, code)
		}
	}
}

func respOk(resp map[string]any) bool {
	if resp == nil {
		return false
	}
	v, ok := resp["ok"]
	return ok && v == true
}

func respDataMap(resp map[string]any) map[string]any {
	if resp == nil {
		return nil
	}
	d, _ := resp["data"].(map[string]any)
	return d
}

func respDataArray(resp map[string]any) []any {
	if resp == nil {
		return nil
	}
	d, _ := resp["data"].([]any)
	return d
}
