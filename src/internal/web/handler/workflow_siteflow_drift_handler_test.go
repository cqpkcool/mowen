package handler

// 第 22 轮 N-9b：站点序列回包里那格「指向核对结果」的出口形状。
//
// 库里那一行状态照旧是 ready、节点那一格却被用户改了指向——这是这一族唯一「看不见」的坏法：
// 界面上还是那枚绿色「已验证 3 次」，执行体却会拒跑（或照旧重放，看有没有这格）。
// 判据本身只有一枚（workflow.SiteFlowTargetDrift），所以这里钉的是三条出口必须说同一句话，
// 以及「核对不了」绝不留空——留空在角标上就是「对得上、可以回放」，等于替用户担保一份没核对过的序列。

import (
	"database/sql"
	"net/http/httptest"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/web/services"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

// 画布上那枚招聘源的指向（用例只改「库里钉住的那一份」，节点这一侧固定不动）。
const (
	drSite  = "zhipin.com"
	drURL   = "https://zhipin.com/x"
	drWord  = "Go"
	drCity  = "上海"
	drSrcID = "n_src"
)

// drRow 一行 status=ready 的序列，指向由参数钉死（第 2 步只为了回包里 stepCount 非 0）。
func drRow(nodeID, site, url, keywords, city string) *applypilot.SiteFlow {
	return &applypilot.SiteFlow{
		ID: "sf_" + nodeID, NodeID: nodeID, Site: site, URL: url,
		Keywords: keywords, City: city, Status: applypilot.SiteFlowReady,
		Steps: []applypilot.SiteStep{
			{Tool: "browser_navigate", Summary: "打开入口", Args: map[string]string{"url": url}},
			{Tool: "browser_click", Summary: "点投递", Args: map[string]string{"selector": "#apply"}},
		},
		RunCount: 3, ProvenAt: 1,
	}
}

// drServer 装配一条「简历 + 一枚招聘源」的工作流路由，回服务器 / 库 / 工作流 id / 生成桩。
//
// 简历节点上直接写 resumePath：生成那条出口要过 FlowInputFromNode 的两道闸（网址 + 员工），
// 换成 candidateId 就得再装一层档案服务，而这一族钉的是指向核对，不是档案换取。
// 库单独回一份：workflow.Store 不暴露连接，而「把画布原文改坏」只能绕过写侧直接落库。
func drServer(t *testing.T, row *applypilot.SiteFlow) (*httptest.Server, *sql.DB, string, *fakeSiteGen) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open mem db: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	st := workflow.NewStore(db)
	if err := st.EnsureSchema(); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	w := &workflow.Workflow{Name: "自动投简历", Trigger: workflow.TriggerManual, WorkerID: "w1",
		Graph: workflow.WorkflowGraph{Nodes: []workflow.GraphNode{
			{ID: "n_resume", Type: workflow.NodeResume, Config: map[string]any{"resumePath": "D:/r.pdf"}},
			{ID: drSrcID, Type: workflow.NodeSource, Config: map[string]any{
				"site": drSite, "url": drURL, "keywords": drWord, "city": drCity}},
		}}}
	if err := st.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	gen := &fakeSiteGen{flow: row}
	flows := &fakeSiteFlows{row: row, found: row != nil, rows: []*applypilot.SiteFlow{row}}
	router := services.NewRouter()
	NewWorkflowHandler(st, nil, nil).withSiteFlow(gen, flows, "").register(router)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	return srv, db, w.ID, gen
}

// drListRow 读列表里那一行，并先钉住「键必须在」（缺键会被前端读成 undefined，和「没改过」同形）。
func drListRow(t *testing.T, srv *httptest.Server, id string) map[string]any {
	t.Helper()
	data := wfData(t, wfCall(t, srv, "GET", "/api/ai/workflows/"+id+"/site-flows", 200))
	arr, _ := data["siteFlows"].([]any)
	if len(arr) != 1 {
		t.Fatalf("夹具只放了一行序列，列表却回 %d 行：%v", len(arr), data)
	}
	row, _ := arr[0].(map[string]any)
	if row == nil {
		t.Fatalf("列表那一行不是对象：%v", arr[0])
	}
	if _, ok := row["driftCause"]; !ok {
		t.Fatalf("每行必须带 driftCause 这一格：%v", row)
	}
	return row
}

// drCauseOf 取某格回包里的指向核对结果。
func drCauseOf(t *testing.T, data map[string]any) string {
	t.Helper()
	v, ok := data["driftCause"]
	if !ok {
		t.Fatalf("回包缺少 driftCause：%v", data)
	}
	s, _ := v.(string)
	return s
}

// TestSiteFlowHandler_MatchingTargetLeavesTheCauseEmpty 对得上时那一格必须是空串。
//
// 反向对照：没有这一条，「永远回一句核对不了」的实现也能把其余四格全跑绿。
func TestSiteFlowHandler_MatchingTargetLeavesTheCauseEmpty(t *testing.T) {
	srv, _, id, _ := drServer(t, drRow(drSrcID, drSite, drURL, drWord, drCity))
	if got := drListRow(t, srv, id)["driftCause"]; got != "" {
		t.Fatalf("节点与库里指向一致时那格必须是空串，实得 %q", got)
	}
	detail := wfData(t, wfCall(t, srv, "GET", "/api/ai/workflows/"+id+"/nodes/"+drSrcID+"/site-flow", 200))
	if got := drCauseOf(t, detail); got != "" {
		t.Fatalf("详情也别说改过：指向一致，实得 %q", got)
	}
}

// TestSiteFlowHandler_MovedURLNamesBothValues 网址那一格被改掉时，两个值都得点名。
func TestSiteFlowHandler_MovedURLNamesBothValues(t *testing.T) {
	old := "https://zhipin.com/wai-overseas"
	srv, _, id, _ := drServer(t, drRow(drSrcID, drSite, old, drWord, drCity))
	row := drListRow(t, srv, id)
	if row["status"] != applypilot.SiteFlowReady {
		t.Fatalf("这一族的前提是库里那行照旧 ready（否则就是「还没生成」那一族）：%v", row)
	}
	cause, _ := row["driftCause"].(string)
	for _, want := range []string{"入口网址", old, drURL} {
		if !strings.Contains(cause, want) {
			t.Fatalf("那格必须点名是「入口网址」并把新旧两个值都摆出来（缺 %q）：%q", want, cause)
		}
	}
}

// TestSiteFlowHandler_OrphanRowIsNamedNotSilentlyMissing 库里那行还指着画布上已经删掉的节点。
//
// 这一条不许回空串：那枚节点没了，「这一行能不能放」根本无从判断，而库里那行还留着。
func TestSiteFlowHandler_OrphanRowIsNamedNotSilentlyMissing(t *testing.T) {
	srv, _, id, _ := drServer(t, drRow("n_gone", drSite, drURL, drWord, drCity))
	cause, _ := drListRow(t, srv, id)["driftCause"].(string)
	if !strings.Contains(cause, "画布上已经没有这枚节点") {
		t.Fatalf("孤儿行要说清节点没了（不是「指向没改」）：%q", cause)
	}
}

// TestSiteFlowHandler_UnreadableCanvasIsNotNothingDrifted 画布那份原文读不出来时，核对结果必须是病因。
//
// 与第 20 轮那条同一个口径：读不出来 ≠ 没改过。留空会让角标继续显示「已验证 N 次」，
// 而下一轮执行体读到的是同一份读不出来的画布——那一轮一个节点都不跑。
func TestSiteFlowHandler_UnreadableCanvasIsNotNothingDrifted(t *testing.T) {
	srv, db, id, _ := drServer(t, drRow(drSrcID, drSite, drURL, drWord, drCity))
	// 直接改库里的原文：走 store 的写侧会被重新序列化，捞不回「坏了」这个形状。
	if _, err := db.Exec(`UPDATE workflow_defs SET graph_json=? WHERE id=?`, wfBrokenGraph, id); err != nil {
		t.Fatalf("把画布改坏: %v", err)
	}
	cause, _ := drListRow(t, srv, id)["driftCause"].(string)
	if !strings.Contains(cause, "读不出来") || !strings.Contains(cause, "没法核对") {
		t.Fatalf("画布读不出来时那格必须是病因，不能留空：%q", cause)
	}
	if !strings.Contains(cause, "这不是「没改过」") {
		t.Fatalf("必须和「本来就没改过」分开说：%q", cause)
	}
}

// TestSiteFlowHandler_ThreeExitsSayTheSameSentence 列表 / 详情 / 生成回执必须共用同一枚判据。
//
// 这里做的是差分而不是逐字文案：三处各写一份核对逻辑时，只要有一份漂了（比如生成那支忘了比关键词），
// 逐字断言抓不到，而「三句必须一模一样」抓到。
func TestSiteFlowHandler_ThreeExitsSayTheSameSentence(t *testing.T) {
	row := drRow(drSrcID, drSite, drURL, "Golang 后端", drCity)
	srv, _, id, _ := drServer(t, row)

	listCause, _ := drListRow(t, srv, id)["driftCause"].(string)
	detailCause := drCauseOf(t, wfData(t, wfCall(t, srv, "GET",
		"/api/ai/workflows/"+id+"/nodes/"+drSrcID+"/site-flow", 200)))
	genCause := drCauseOf(t, wfData(t, candRawCall(t, srv, "POST",
		"/api/ai/workflows/"+id+"/nodes/"+drSrcID+"/generate", "application/json", []byte("{}"), 200)))

	if !strings.Contains(listCause, "搜索关键词") {
		t.Fatalf("关键词那一格改了必须点名：%q", listCause)
	}
	if listCause != detailCause || listCause != genCause {
		t.Fatalf("三条出口说的是两样：%q / %q / %q", listCause, detailCause, genCause)
	}
}

// TestSiteFlowHandler_NoCauseFieldNeverReachesTheBadge 回包形状：每行都得带这一格，一次漏都不许。
func TestSiteFlowHandler_NoCauseFieldNeverReachesTheBadge(t *testing.T) {
	st := openWfStore(t)
	w := &workflow.Workflow{Name: "两个源", Trigger: workflow.TriggerManual, WorkerID: "w1",
		Graph: workflow.WorkflowGraph{Nodes: []workflow.GraphNode{
			{ID: "a", Type: workflow.NodeSource, Config: map[string]any{"site": "zhipin.com", "url": "https://zhipin.com/a"}},
			{ID: "b", Type: workflow.NodeSource, Config: map[string]any{"site": "lagou.com", "url": "https://lagou.com/b"}},
		}}}
	if err := st.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	// a 对得上、b 改过：两行必须各自说各自的，不能整表只回一句（那会把没改过的也说成改过）。
	rows := []*applypilot.SiteFlow{
		drRow("a", "zhipin.com", "https://zhipin.com/a", "", ""),
		drRow("b", "zhipin.com", "https://lagou.com/b", "", ""),
	}
	gen := &fakeSiteGen{flow: rows[1]}
	router := services.NewRouter()
	NewWorkflowHandler(st, nil, nil).withSiteFlow(gen,
		&fakeSiteFlows{row: rows[0], found: true, rows: rows}, "").register(router)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)

	data := wfData(t, wfCall(t, srv, "GET", "/api/ai/workflows/"+w.ID+"/site-flows", 200))
	arr, _ := data["siteFlows"].([]any)
	if len(arr) != 2 {
		t.Fatalf("两行都要回：%v", data)
	}
	by := map[string]string{}
	for _, e := range arr {
		m, _ := e.(map[string]any)
		nd, _ := m["nodeId"].(string)
		cause, _ := m["driftCause"].(string)
		if _, ok := m["driftCause"]; !ok {
			t.Fatalf("节点 %s 那行没有 driftCause 这一格：%v", nd, m)
		}
		by[nd] = cause
	}
	if by["a"] != "" {
		t.Fatalf("a 没改过就该留空，实得 %q", by["a"])
	}
	// b 的域名从 lagou.com 改成了 zhipin.com：网站那一格必须点名，网址也必须摆出来。
	if !strings.Contains(by["b"], "网站") || !strings.Contains(by["b"], "lagou.com") {
		t.Fatalf("b 改过必须点名网站与旧值：%q", by["b"])
	}
}
