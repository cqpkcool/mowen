package handler

// 第 18 轮 Q-5 的那一格引用翻译：画布上的简历节点只存 candidateId，生成要的却是文件路径。
//
// 为什么值得单独钉：界面上的档案只有一个真相（candidate.json），把路径抄进画布就会有两份真相
// （用户重新上传简历后，画布里那份旧路径还会被当成「要上传的文件」）。所以画布存引用、
// 生成前一刻才去档案里换回原件路径。这一格换不回路径的后果是静默的——提示词会走
// 「这一轮没有简历文件」那一支，生成的序列里从此没有上传那一步，回放再准也发不出简历。

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/web/services"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

// sfRefServer 起一条「简历节点只存 candidateId」的画布，档案那一路由 cs 顶着。
func sfRefServer(t *testing.T, gen SiteFlowGeneratorService, cs CandidateService) (*httptest.Server, string) {
	t.Helper()
	st := openWfStore(t)
	w := &workflow.Workflow{Name: "自动投简历", Trigger: workflow.TriggerManual, WorkerID: "w1",
		Graph: workflow.WorkflowGraph{Nodes: []workflow.GraphNode{
			{ID: "n_resume", Type: workflow.NodeResume, Config: map[string]any{"candidateId": "c1"}},
			{ID: "n_src", Type: workflow.NodeSource, Config: map[string]any{"site": "zhipin.com",
				"url": "https://www.zhipin.com/job"}},
		}}}
	if err := st.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	router := services.NewRouter()
	NewWorkflowHandler(st, nil, nil).withSiteFlow(gen, &fakeSiteFlows{}, "").withCandidate(cs, nil).register(router)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	return srv, w.ID
}

func TestSiteFlow_CandidateIdBecomesTheUploadedFile(t *testing.T) {
	gen := &fakeSiteGen{flow: &applypilot.SiteFlow{ID: "sf1", Status: applypilot.SiteFlowGenerating}}
	cs := &fakeCandSvc{load: &applypilot.Candidate{ID: "c1", ResumePath: `D:\data\work\uploads\up_1.docx`}}
	srv, id := sfRefServer(t, gen, cs)
	candRawCall(t, srv, "POST", "/api/ai/workflows/"+id+"/nodes/n_src/generate", "application/json", []byte("{}"), 200)
	if gen.in.ResumePath != `D:\data\work\uploads\up_1.docx` {
		t.Fatalf("引用没换成原件路径，生成的序列里就不会有上传那一步：got %+v", gen.in)
	}
}

// TestSiteFlow_ReferenceDriftedIsRefused 简历节点指的 id 与盘上那份对不上时不去生成。
//
// 这不是「还没上传」：照原样生成会上传一份用户没在这枚节点上选过的文件，而那已经点下去的提交撤不回来。
func TestSiteFlow_ReferenceDriftedIsRefused(t *testing.T) {
	gen := &fakeSiteGen{}
	cs := &fakeCandSvc{load: &applypilot.Candidate{ID: "c_new", ResumePath: `D:\other.docx`}}
	srv, id := sfRefServer(t, gen, cs)
	b := candRawCall(t, srv, "POST", "/api/ai/workflows/"+id+"/nodes/n_src/generate", "application/json", []byte("{}"), 400)
	msg := jStr(b)
	if !strings.Contains(msg, "c1") || !strings.Contains(msg, "c_new") {
		t.Fatalf("两个 id 都要点出来，否则用户不知道该去改哪一格：%v", b)
	}
	if gen.calls != 0 {
		t.Fatal("引用对不上时一律不许起生成")
	}
}

// TestSiteFlow_NoArchiveStillGenerates 盘上没档案（或档案服务没装配）时照旧起生成，只是没有附件那一步。
//
// 这一档的降级文案由生成提示词自己给（「这一轮没有简历文件，附件那一步只做到定位到上传控件」），
// 这里刻意不再编一句——两处各写一遍必然分叉。判据钉的是「不许 400、不许把路径编出来」。
func TestSiteFlow_NoArchiveStillGenerates(t *testing.T) {
	gen := &fakeSiteGen{flow: &applypilot.SiteFlow{ID: "sf1", Status: applypilot.SiteFlowGenerating}}
	srv, id := sfRefServer(t, gen, &fakeCandSvc{})
	candRawCall(t, srv, "POST", "/api/ai/workflows/"+id+"/nodes/n_src/generate", "application/json", []byte("{}"), 200)
	if gen.in.ResumePath != "" {
		t.Fatalf("没有档案就不许凭空给一个路径：%+v", gen.in)
	}
}

// TestSiteFlow_UnreadableArchiveIsRefused 档案「读不出来」时不去生成，而不是当成「没有」。
//
// 走错那一支的后果是静默的：第五道闸整道跳过，序列里没有上传那一步，照样判 ready、
// 角标画「已验证 N 步」，而用户以为这一轮真投出去了一份简历。
func TestSiteFlow_UnreadableArchiveIsRefused(t *testing.T) {
	gen := &fakeSiteGen{}
	cs := &fakeCandSvc{cause: "candidate.json 解析不了"}
	srv, id := sfRefServer(t, gen, cs)
	b := candRawCall(t, srv, "POST", "/api/ai/workflows/"+id+"/nodes/n_src/generate", "application/json", []byte("{}"), 400)
	msg := jStr(b)
	if !strings.Contains(msg, "读不出来") {
		t.Fatalf("病因要点名「读不出来」，否则和「没有档案」分不出：%v", b)
	}
	if !strings.Contains(msg, "candidate.json") {
		t.Fatalf("档案自己那句病因要原样带出来，否则不知道该去修哪一处：%v", b)
	}
	if gen.calls != 0 {
		t.Fatal("档案读不出来时一律不许起生成")
	}
}
