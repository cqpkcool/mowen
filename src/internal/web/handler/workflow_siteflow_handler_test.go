package handler

// 站点工作流三条出口的判据（第 18 轮 Q-3/Q-4）。
//
// 这一族只有两种坏法值得钉：
//   - 把「库/装配的问题」说成「用户还没生成」——用户会再去点一次生成，而真凶是建表失败；
//   - 录入不齐却已经起了一轮生成——那会在库里留下一行永远读不懂的 failed。

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/web/services"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

// fakeSiteGen 生成链桩：记下收到的输入，返回值由字段给定。
type fakeSiteGen struct {
	in    workflow.GenerateInput
	flow  *applypilot.SiteFlow
	err   error
	calls int
}

func (f *fakeSiteGen) Generate(in workflow.GenerateInput) (*applypilot.SiteFlow, error) {
	f.calls++
	f.in = in
	if f.err != nil {
		return nil, f.err
	}
	return f.flow, nil
}

// fakeSiteFlows 站点序列读侧桩。
type fakeSiteFlows struct {
	row    *applypilot.SiteFlow
	found  bool
	err    error
	rows   []*applypilot.SiteFlow
	listEr error
}

func (f *fakeSiteFlows) SiteFlowForNode(_, _ string) (*applypilot.SiteFlow, bool, error) {
	return f.row, f.found, f.err
}

func (f *fakeSiteFlows) ListSiteFlows(string) ([]*applypilot.SiteFlow, error) {
	return f.rows, f.listEr
}

func (f *fakeSiteFlows) DeleteSiteFlowsByWorkflow(string) error { return nil }

// sfServer 起一条只装了两枚节点的工作流，返回 HTTP 服务与两个替身。
func sfServer(t *testing.T, gen SiteFlowGeneratorService, flows SiteFlowStoreService, cause string) (*httptest.Server, string) {
	t.Helper()
	st := openWfStore(t)
	w := &workflow.Workflow{Name: "自动投简历", Enabled: false, Trigger: workflow.TriggerManual, WorkerID: "w1",
		Graph: workflow.WorkflowGraph{Nodes: []workflow.GraphNode{
			{ID: "n_resume", Type: workflow.NodeResume, Config: map[string]any{"resumePath": "D:/r.pdf"}},
			{ID: "n_src", Type: workflow.NodeSource, Config: map[string]any{"site": "zhipin.com",
				"url": "https://zhipin.com/x", "keywords": "Go", "city": "上海"}},
			{ID: "n_other", Type: workflow.NodeTailor},
		}}}
	if err := st.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	router := services.NewRouter()
	NewWorkflowHandler(st, nil, nil).withSiteFlow(gen, flows, cause).register(router)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	return srv, w.ID
}

// TestSiteFlow_UnavailableIsNot「没生成」 存储没接 / 建表失败两种形状必须分开点名。
func TestSiteFlow_UnavailableDistinctFromMissing(t *testing.T) {
	srv, id := sfServer(t, &fakeSiteGen{}, nil, "")
	body := candRawCall(t, srv, "GET", "/api/ai/workflows/"+id+"/site-flows", "application/json", []byte("{}"), 503)
	if tag, _ := body["code"].(string); tag != "SITE_FLOW_NOT_READY" {
		t.Fatalf("没装配要回 SITE_FLOW_NOT_READY，got %v", body)
	}

	gen := &fakeSiteGen{}
	srv2, id2 := sfServer(t, gen, &fakeSiteFlows{}, "disk full")
	b2 := candRawCall(t, srv2, "POST", "/api/ai/workflows/"+id2+"/nodes/n_src/generate", "application/json", []byte("{}"), 503)
	if !strings.Contains(jStr(b2), "disk full") || !strings.Contains(jStr(b2), "不是还没生成") {
		t.Fatalf("建表失败的病因要原样带回，且要说清不是用户没操作，got %v", b2)
	}
	if gen.calls != 0 {
		t.Fatal("库没建出来时一律不许起生成")
	}
}

// TestSiteFlow_GenerateGatesOnNodeShape 三种输入形状：节点不存在 / 不是招聘源 / 网址没填。
func TestSiteFlow_GenerateGatesOnNodeShape(t *testing.T) {
	st := openWfStore(t)
	w := &workflow.Workflow{Name: "wf", Trigger: workflow.TriggerManual, Graph: workflow.WorkflowGraph{
		Nodes: []workflow.GraphNode{{ID: "n_src", Type: workflow.NodeSource}}}}
	if err := st.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	router := services.NewRouter()
	gen := &fakeSiteGen{}
	NewWorkflowHandler(st, nil, nil).withSiteFlow(gen, &fakeSiteFlows{}, "").register(router)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)

	cases := []struct {
		path string
		code string
	}{
		{"/api/ai/workflows/" + w.ID + "/nodes/nope/generate", "NODE_NOT_FOUND"},
		{"/api/ai/workflows/other/nodes/n_src/generate", "WORKFLOW_NOT_FOUND"},
		{"/api/ai/workflows/" + w.ID + "/nodes/n_src/generate", "SITE_FLOW_INPUT_INVALID"},
	}
	for _, c := range cases {
		b := candRawCall(t, srv, "POST", c.path, "application/json", []byte("{}"), httpStatusOfCode(c.code))
		if got, _ := b["code"].(string); got != c.code {
			t.Fatalf("%s：要 %s，got %v", c.path, c.code, b)
		}
	}
	if gen.calls != 0 {
		t.Fatalf("三样缺一样都不许起生成，got %d 次", gen.calls)
	}
}

// TestSiteFlow_GenerateOK 正向：把画布上两枚节点的信息组装成一次生成的输入并回那一行。
func TestSiteFlow_GenerateOK(t *testing.T) {
	gen := &fakeSiteGen{flow: &applypilot.SiteFlow{ID: "sf1", WorkflowID: "wf1", NodeID: "n_src",
		Status: applypilot.SiteFlowGenerating, Cause: "正在用浏览器摸索"}}
	srv, id := sfServer(t, gen, &fakeSiteFlows{}, "")
	b := candRawCall(t, srv, "POST", "/api/ai/workflows/"+id+"/nodes/n_src/generate", "application/json", []byte("{}"), 200)
	b = sfData(b)
	if b["status"] != applypilot.SiteFlowGenerating {
		t.Fatalf("要回那一行的状态，got %v", b)
	}
	if gen.in.ResumePath != "D:/r.pdf" || gen.in.WorkerID != "w1" || gen.in.URL != "https://zhipin.com/x" {
		t.Fatalf("生成输入要从画布两枚节点组装齐，got %+v", gen.in)
	}
	if gen.in.NodeID != "n_src" || gen.in.WorkflowID != id {
		t.Fatalf("键要是这对 (工作流,节点)，got %+v", gen.in)
	}
}

// TestSiteFlow_GenerateFailureKeepsCause 生成链报的错必须原样进回包：那一行已经被写成 failed，
// 界面拿这句病因才能解释为什么角标变红了。
func TestSiteFlow_GenerateFailureKeepsCause(t *testing.T) {
	gen := &fakeSiteGen{err: errors.New("派发给员工失败：引擎挂了")}
	srv, id := sfServer(t, gen, &fakeSiteFlows{}, "")
	b := candRawCall(t, srv, "POST", "/api/ai/workflows/"+id+"/nodes/n_src/generate", "application/json", []byte("{}"), 500)
	if !strings.Contains(jStr(b), "引擎挂了") {
		t.Fatalf("病因要带回去，got %v", b)
	}
}

// TestSiteFlow_ListPartialReading 列表的部分读数照旧交出，病因另起一句（别整表作废、也别静默少一行）。
func TestSiteFlow_ListPartialReading(t *testing.T) {
	flows := &fakeSiteFlows{rows: []*applypilot.SiteFlow{
		{ID: "sf1", WorkflowID: "wf1", NodeID: "n_src", Status: applypilot.SiteFlowReady, RunCount: 2,
			Steps: []applypilot.SiteStep{{Tool: "browser_navigate"}, {Tool: "browser_click"}}}},
		listEr: errors.New("有 1 份站点工作流的步骤读不出来（sf_bad）"),
	}
	srv, id := sfServer(t, &fakeSiteGen{}, flows, "")
	b := candRawCall(t, srv, "GET", "/api/ai/workflows/"+id+"/site-flows", "application/json", []byte("{}"), 200)
	b = sfData(b)
	arr, _ := b["siteFlows"].([]any)
	if len(arr) != 1 {
		t.Fatalf("好行不能被坏行拖走，got %v", b)
	}
	row0, _ := arr[0].(map[string]any)
	if row0["stepCount"] != float64(2) || row0["runCount"] != float64(2) {
		t.Fatalf("列表只给步数与回放次数（不灌整份序列），got %v", row0)
	}
	if _, has := row0["steps"]; has {
		t.Fatal("列表不该带整份步骤")
	}
	if !strings.Contains(jStr(b), "sf_bad") {
		t.Fatalf("坏行 id 要点名，got %v", b)
	}
}

// TestSiteFlow_ListWholeFailure 整表读不出来是 500，不许回一张空表当「还没生成」。
func TestSiteFlow_ListWholeFailure(t *testing.T) {
	srv, id := sfServer(t, &fakeSiteGen{}, &fakeSiteFlows{listEr: errors.New("库锁住了")}, "")
	b := candRawCall(t, srv, "GET", "/api/ai/workflows/"+id+"/site-flows", "application/json", []byte("{}"), 500)
	if !strings.Contains(jStr(b), "库锁住了") {
		t.Fatalf("got %v", b)
	}
}

// TestSiteFlow_DetailThreeStates 单节点详情的三态：读到（带整份步骤）/ 确实没有 / 读不出来。
func TestSiteFlow_DetailThreeStates(t *testing.T) {
	srv, id := sfServer(t, &fakeSiteGen{}, &fakeSiteFlows{
		row: &applypilot.SiteFlow{ID: "sf1", NodeID: "n_src", Status: applypilot.SiteFlowReady,
			Steps: []applypilot.SiteStep{{Tool: "browser_navigate", Summary: "打开", Args: map[string]string{"url": "https://z"}}}},
		found: true}, "")
	b := candRawCall(t, srv, "GET", "/api/ai/workflows/"+id+"/nodes/n_src/site-flow", "application/json", []byte("{}"), 200)
	b = sfData(b)
	steps, _ := b["steps"].([]any)
	if len(steps) != 1 {
		t.Fatalf("详情要带整份步骤，got %v", b)
	}
	s0, _ := steps[0].(map[string]any)
	args, _ := s0["args"].(map[string]any)
	if args["url"] != "https://z" {
		t.Fatalf("args 要能回放，got %v", s0)
	}

	srv2, id2 := sfServer(t, &fakeSiteGen{}, &fakeSiteFlows{found: false}, "")
	b2 := candRawCall(t, srv2, "GET", "/api/ai/workflows/"+id2+"/nodes/n_src/site-flow", "application/json", []byte("{}"), 200)
	b2 = sfData(b2)
	if b2["found"] != false || !strings.Contains(jStr(b2), "还没生成") {
		t.Fatalf("确实没有要说「还没生成」并给出下一步，got %v", b2)
	}

	srv3, id3 := sfServer(t, &fakeSiteGen{}, &fakeSiteFlows{err: errors.New("步骤读不出来")}, "")
	candRawCall(t, srv3, "GET", "/api/ai/workflows/"+id3+"/nodes/n_src/site-flow", "application/json", []byte("{}"), 500)
}

// sfData 剥掉统一信封：成功回包把业务字段放在 data 里，错误回包则是顶层 code/message。
func sfData(m map[string]any) map[string]any {
	if d, ok := m["data"].(map[string]any); ok {
		return d
	}
	return m
}

// jStr 把回包摊成文本用于「这句病因在不在里面」的判据。
func jStr(m map[string]any) string {
	b, _ := json.Marshal(m)
	return string(b)
}

// httpStatusOfCode 错误码到 HTTP 状态的对应（404 找不到、400 用户录入、500 服务端）。
func httpStatusOfCode(code string) int {
	switch code {
	case "NODE_NOT_FOUND", "WORKFLOW_NOT_FOUND":
		return 404
	case "SITE_FLOW_INPUT_INVALID", "NOT_A_SOURCE_NODE":
		return 400
	default:
		return 500
	}
}

// TestSiteFlow_BadRowPointsAtItself 列表里那一行步骤读不出来时，回包要指得到那一枚节点。
//
// 只在整表末尾说一句「有 N 份读不出来」不够：那枚节点照旧带着 status=ready + 空步骤，
// 角标会画成绿色的「已验证 0 步」——一次坏读被洗成了「这份序列只有 0 步」。
func TestSiteFlow_BadRowPointsAtItself(t *testing.T) {
	flows := &fakeSiteFlows{rows: []*applypilot.SiteFlow{
		{ID: "sf_bad", WorkflowID: "wf1", NodeID: "n_src", Status: applypilot.SiteFlowReady,
			RunCount: 3, StepsCause: "库里这一行的步骤读不出来（坏 JSON）"},
	}}
	srv, id := sfServer(t, &fakeSiteGen{}, flows, "")
	b := sfData(candRawCall(t, srv, "GET", "/api/ai/workflows/"+id+"/site-flows", "application/json", []byte("{}"), 200))
	arr, _ := b["siteFlows"].([]any)
	if len(arr) != 1 {
		t.Fatalf("got %v", b)
	}
	row0, _ := arr[0].(map[string]any)
	cause, _ := row0["stepsCause"].(string)
	if !strings.Contains(cause, "读不出来") {
		t.Fatalf("那一行要带自己的坏读，got %v", row0)
	}
}
