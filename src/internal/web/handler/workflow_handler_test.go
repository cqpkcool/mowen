package handler

// 工作流 handler 的两条产品路径：出厂预设画布（前端「新建」与「自动投简历」按钮的物源）
// 与人工审核闭环（队列读 + 审核通过真投递 / 跳过）。用纯内存仓储与桩浏览器，不碰 DB / 网络。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/web/services"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

// wfTestServer 装配一个只含工作流路由的测试服务器。
func wfTestServer(t *testing.T, ap *applypilot.AutoPilot) *httptest.Server {
	t.Helper()
	router := services.NewRouter()
	NewWorkflowHandler(nil, nil, ap).register(router)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	return srv
}

// wfCall 发一次请求并把回包解成 map；断言 HTTP 状态码。
func wfCall(t *testing.T, srv *httptest.Server, method, path string, wantStatus int) map[string]any {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("%s %s: decode: %v", method, path, err)
	}
	if resp.StatusCode != wantStatus {
		t.Fatalf("%s %s 状态码 %d，应为 %d；回包=%v", method, path, resp.StatusCode, wantStatus, out)
	}
	return out
}

// wfData 取包络里的 data 对象。
func wfData(t *testing.T, out map[string]any) map[string]any {
	t.Helper()
	d, ok := out["data"].(map[string]any)
	if !ok {
		t.Fatalf("回包缺少 data 对象: %v", out)
	}
	return d
}

func TestWorkflowHandler_PresetsComeFromBackend(t *testing.T) {
	srv := wfTestServer(t, nil)

	def := wfData(t, wfCall(t, srv, "GET", "/api/ai/workflows/presets/default", 200))
	if def["id"] != "" || def["builtin"] != false {
		t.Fatalf("预设画布不该带 id / builtin（应由保存生成）: %v", def)
	}
	if nodes, _ := def["nodes"].([]any); len(nodes) != 5 {
		t.Fatalf("默认预设应有 5 个节点（开始→模型→分类→工具→结束），实得 %d", len(nodes))
	}

	app := wfData(t, wfCall(t, srv, "GET", "/api/ai/workflows/presets/auto-apply", 200))
	if app["trigger"] != "auto" {
		t.Fatalf("自动投简历预设应为自动触发，实得 %v", app["trigger"])
	}
	nodes, _ := app["nodes"].([]any)
	edges, _ := app["edges"].([]any)
	if len(nodes) < 6 || len(edges) < 5 {
		t.Fatalf("自动投简历画布节点/边过少: nodes=%d edges=%d", len(nodes), len(edges))
	}

	wfCall(t, srv, "GET", "/api/ai/workflows/presets/nope", 404)
}

func TestWorkflowHandler_ReviewQueueAndActions(t *testing.T) {
	repo := workflow.NewMemRepo()
	if err := repo.SaveCandidate(&applypilot.Candidate{ID: "c1", Name: "张三"}); err != nil {
		t.Fatalf("SaveCandidate: %v", err)
	}
	if err := repo.SaveJob(applypilot.JobPosting{
		ID: "j1", Source: "greenhouse", Company: "A 公司", Title: "Go 工程师",
		Location: "北京", ApplyURL: "https://example.com/apply",
	}); err != nil {
		t.Fatalf("SaveJob: %v", err)
	}
	for _, a := range []applypilot.Application{
		{ID: "app1", CandidateID: "c1", JobID: "j1", Status: applypilot.AppPending, CreatedAt: 2},
		{ID: "app2", CandidateID: "c1", JobID: "j1", Status: applypilot.AppNeedsHuman, CreatedAt: 1},
	} {
		if err := repo.SaveApplication(a); err != nil {
			t.Fatalf("SaveApplication: %v", err)
		}
	}
	ap := applypilot.New(applypilot.Deps{
		Repo: repo, Browser: applypilot.StubBrowser{}, Strategy: applypilot.DefaultStrategy(),
	})
	srv := wfTestServer(t, ap)

	// 队列：倒序（最新在前）且带职位摘要。
	list := wfData(t, wfCall(t, srv, "GET", "/api/ai/workflows/applications", 200))
	apps, _ := list["applications"].([]any)
	if len(apps) != 2 {
		t.Fatalf("队列应有 2 条，实得 %d", len(apps))
	}
	first := apps[0].(map[string]any)
	if first["id"] != "app1" {
		t.Fatalf("队列应按创建时间倒序，首条应为 app1，实得 %v", first["id"])
	}
	job, _ := first["job"].(map[string]any)
	if job == nil || job["company"] != "A 公司" || job["applyUrl"] != "https://example.com/apply" {
		t.Fatalf("队列条目应带职位摘要（公司 / 投递入口）: %v", first)
	}

	// 审核通过 = 真投递（桩浏览器），状态转 applied。
	got := wfData(t, wfCall(t, srv, "POST", "/api/ai/workflows/applications/app1/approve", 200))
	if got["status"] != applypilot.AppApplied {
		t.Fatalf("审核通过后应为 applied，实得 %v", got["status"])
	}

	// 跳过 = rejected。
	got = wfData(t, wfCall(t, srv, "POST", "/api/ai/workflows/applications/app2/skip", 200))
	if got["status"] != applypilot.AppRejected {
		t.Fatalf("跳过后应为 rejected，实得 %v", got["status"])
	}

	// 边界：不存在的记录 404；已终态再动 409（不许重复投递）。
	wfCall(t, srv, "POST", "/api/ai/workflows/applications/missing/approve", 404)
	wfCall(t, srv, "POST", "/api/ai/workflows/applications/app1/skip", 409)
}

func TestWorkflowHandler_ApproveWithoutBrowserStaysNeedsHuman(t *testing.T) {
	repo := workflow.NewMemRepo()
	_ = repo.SaveCandidate(&applypilot.Candidate{ID: "c1", Name: "张三"})
	_ = repo.SaveJob(applypilot.JobPosting{ID: "j1", Company: "A 公司", Title: "Go", ApplyURL: "https://example.com/apply"})
	_ = repo.SaveApplication(applypilot.Application{ID: "app1", CandidateID: "c1", JobID: "j1", Status: applypilot.AppPending})
	// 不传 Browser：New 会装配 UnavailableBrowser——必须如实失败，不许假装投递成功。
	ap := applypilot.New(applypilot.Deps{Repo: repo})
	srv := wfTestServer(t, ap)

	out := wfCall(t, srv, "POST", "/api/ai/workflows/applications/app1/approve", 409)
	if out["code"] != "APPLYPILOT_BROWSER_UNAVAILABLE" {
		t.Fatalf("浏览器未装配应回 APPLYPILOT_BROWSER_UNAVAILABLE，实得 %v", out["code"])
	}
	rec, ok, _ := repo.FindApplicationByID("app1")
	if !ok || rec.Status != applypilot.AppNeedsHuman {
		t.Fatalf("投递失败应留在 needs_human，实得 %+v", rec)
	}
}

// wfPage 解一发 applications 请求，回（本页 id 序列, total, limit, offset）。
func wfPage(t *testing.T, srv *httptest.Server, query string) ([]string, int, int, int) {
	t.Helper()
	d := wfData(t, wfCall(t, srv, "GET", "/api/ai/workflows/applications"+query, 200))
	apps, _ := d["applications"].([]any)
	ids := make([]string, 0, len(apps))
	for _, a := range apps {
		m, _ := a.(map[string]any)
		ids = append(ids, stringOf(m["id"]))
	}
	num := func(k string) int {
		v, _ := d[k].(float64)
		return int(v)
	}
	return ids, num("total"), num("limit"), num("offset")
}

// stringOf 把 JSON 解出来的任意值转成字符串读数。
func stringOf(v any) string {
	s, _ := v.(string)
	return s
}

// TestWorkflowHandler_ApplicationsFilterAndPaging 审核队列的服务端过滤与分页口径：
// 缺省只给「还能操作」的三类、total 是全量命中数、limit 封顶、offset 负数归零。
// 这四条都要在服务端成立：客户端过滤在翻页时会把「这一页」当成「全部」再切一遍。
func TestWorkflowHandler_ApplicationsFilterAndPaging(t *testing.T) {
	repo := workflow.NewMemRepo()
	_ = repo.SaveCandidate(&applypilot.Candidate{ID: "c1", Name: "张三"})
	_ = repo.SaveJob(applypilot.JobPosting{ID: "j1", Company: "A 公司", Title: "Go", ApplyURL: "https://example.com/apply"})
	// 五种状态各一条，创建时间从新到旧：pend(5) hum(4) apr(3) apl(2) rej(1)。
	seed := []applypilot.Application{
		{ID: "pend", CandidateID: "c1", JobID: "j1", Status: applypilot.AppPending, CreatedAt: 5},
		{ID: "hum", CandidateID: "c1", JobID: "j1", Status: applypilot.AppNeedsHuman, CreatedAt: 4},
		{ID: "apr", CandidateID: "c1", JobID: "j1", Status: applypilot.AppApproved, CreatedAt: 3},
		{ID: "apl", CandidateID: "c1", JobID: "j1", Status: applypilot.AppApplied, CreatedAt: 2},
		{ID: "rej", CandidateID: "c1", JobID: "j1", Status: applypilot.AppRejected, CreatedAt: 1},
	}
	for _, a := range seed {
		if err := repo.SaveApplication(a); err != nil {
			t.Fatalf("SaveApplication(%s): %v", a.ID, err)
		}
	}
	ap := applypilot.New(applypilot.Deps{Repo: repo, Browser: applypilot.StubBrowser{}})
	srv := wfTestServer(t, ap)

	// 缺省 = 可操作的三类，终态两条不许混进来。
	if ids, total, limit, offset := wfPage(t, srv, ""); len(ids) != 3 || ids[0] != "pend" || ids[2] != "apr" ||
		total != 3 || limit != applicationsDefaultLimit || offset != 0 {
		t.Fatalf("缺省应回三类可操作记录（倒序），实得 ids=%v total=%d limit=%d offset=%d", ids, total, limit, offset)
	}
	// 显式空值与缺省同义（前端「清空筛选」发的是 status=）。
	if ids, total, _, _ := wfPage(t, srv, "?status="); len(ids) != 3 || total != 3 {
		t.Fatalf("status= 应等同缺省，实得 %v / total=%d", ids, total)
	}
	// all = 全量（审计读法），total 跟着变。
	if ids, total, _, _ := wfPage(t, srv, "?status=all"); len(ids) != 5 || total != 5 {
		t.Fatalf("status=all 应回 5 条，实得 %v / total=%d", ids, total)
	}
	// 点名两种（含空格与空项也要能吃）。
	if ids, total, _, _ := wfPage(t, srv, "?status=pending%20,%20applied%20,"); len(ids) != 2 || total != 2 ||
		ids[0] != "pend" || ids[1] != "apl" {
		t.Fatalf("点名两类应回 pend/apl，实得 %v / total=%d", ids, total)
	}
	// 分页：total 始终是全量命中数，不是本页条数。
	if ids, total, _, offset := wfPage(t, srv, "?status=all&limit=2"); len(ids) != 2 || total != 5 || offset != 0 {
		t.Fatalf("第一页应 2 条 / total=5，实得 %v / total=%d", ids, total)
	}
	if ids, total, _, _ := wfPage(t, srv, "?status=all&limit=2&offset=2"); len(ids) != 2 || total != 5 ||
		ids[0] != "apr" || ids[1] != "apl" {
		t.Fatalf("第二页应 apr/apl，实得 %v", ids)
	}
	if ids, _, _, _ := wfPage(t, srv, "?status=all&limit=2&offset=4"); len(ids) != 1 || ids[0] != "rej" {
		t.Fatalf("末页应只剩 rej，实得 %v", ids)
	}
	// 越界与脏参数：offset 越界回空页不报错；limit 封顶；负 offset 归零。
	if ids, total, _, _ := wfPage(t, srv, "?status=all&offset=99"); len(ids) != 0 || total != 5 {
		t.Fatalf("offset 越界应回空页（total 照旧），实得 %v / total=%d", ids, total)
	}
	if _, _, limit, _ := wfPage(t, srv, "?limit=99999"); limit != applicationsMaxLimit {
		t.Fatalf("limit 必须封顶在 %d，实得 %d", applicationsMaxLimit, limit)
	}
	if _, _, limit, offset := wfPage(t, srv, "?limit=-1&offset=-7"); limit != applicationsDefaultLimit || offset != 0 {
		t.Fatalf("脏参数应回落缺省（limit=%d offset=%d），实得 %d/%d", applicationsDefaultLimit, 0, limit, offset)
	}
	// limit=0 也是脏参数：仓储那边 0 表示「不限量」，放过闸门就是整库一页吐出去。
	if _, _, limit, _ := wfPage(t, srv, "?status=all&limit=0"); limit != applicationsDefaultLimit {
		t.Fatalf("limit=0 应回落缺省 %d，实得 %d", applicationsDefaultLimit, limit)
	}
}

// TestWorkflowHandler_ApplicationsWithoutEngineIs503 投递引擎没装配要回 503 点名原因。
//
// 少了这道闸就是 200 + 空列表：审核队列照画「暂无待审核的投递」，用户以为今天没活儿，
// 实际是引擎压根没起来（与 approve 那条 409 同一个口径——跑不动必须看得见）。
func TestWorkflowHandler_ApplicationsWithoutEngineIs503(t *testing.T) {
	out := wfCall(t, wfTestServer(t, nil), "GET", "/api/ai/workflows/applications", 503)
	if out["code"] != "WORKFLOW_NOT_READY" {
		t.Fatalf("引擎未装配应回 WORKFLOW_NOT_READY，实得 %v", out["code"])
	}
}
