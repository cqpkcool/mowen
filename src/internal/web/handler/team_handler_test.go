package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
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
	NewTeamHandler(factory.Teams, factory.TeamMembers, factory.Workers).Register(router)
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
