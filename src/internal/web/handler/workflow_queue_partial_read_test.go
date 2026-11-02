package handler

// 第 11 轮 · ⑦：审核队列的「部分读数」必须回 200 并点名，而不是整页 500 或整页静默。
//
// 仓储交出来的有两种错：一条也没读到（队列没读出来 → 500，见 workflow_queue_read_test.go），
// 以及读到几条但这一页不可信（坏行被跳过 / 总数没读出来）。后者手里的行正是人要点的
// 「通过并投递」，整页判死等于「读出来也不给看」；悄悄当没错误又会让人以为总数就是回包那个数。
// 所以这一支回 200，并把病因放进 readPartial 交给页面点名。

import (
	"errors"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

// partialPageRepo 让那一页只读出一条、同时报错（产品里就是「有坏行被跳过」的形状）。
type partialPageRepo struct {
	*workflow.MemRepo
}

func (p *partialPageRepo) ListApplicationPage(statuses []string, limit, offset int) ([]applypilot.Application, int, error) {
	list, _, _ := p.MemRepo.ListApplicationPage(statuses, limit, offset)
	if len(list) > 1 {
		list = list[:1]
	}
	total := 0 // 总数那条查询坏了：交的是 0，caller 不许拿它当读数
	return list, total, errors.New("投递记录有条目读不出来，这一页不完整")
}

func TestWorkflowHandler_ApplicationsPartialReadIs200WithCause(t *testing.T) {
	repo := workflow.NewMemRepo()
	_ = repo.SaveCandidate(&applypilot.Candidate{ID: "c1", Name: "张三"})
	_ = repo.SaveApplication(applypilot.Application{
		ID: "app1", CandidateID: "c1", JobID: "j1", Status: applypilot.AppPending, CreatedAt: 2,
	})
	_ = repo.SaveApplication(applypilot.Application{
		ID: "app2", CandidateID: "c1", JobID: "j2", Status: applypilot.AppPending, CreatedAt: 1,
	})
	ap := applypilot.New(applypilot.Deps{
		Repo: &partialPageRepo{MemRepo: repo}, Browser: applypilot.StubBrowser{}, Strategy: applypilot.DefaultStrategy(),
	})
	srv := wfTestServer(t, ap)

	out := wfData(t, wfCall(t, srv, "GET", "/api/ai/workflows/applications", 200))
	cause, _ := out["readPartial"].(string)
	if !strings.Contains(cause, "条目读不出来") {
		t.Fatalf("部分读数必须把病因放进 readPartial，实得 %q", cause)
	}
	apps, _ := out["applications"].([]any)
	if len(apps) != 1 {
		t.Fatalf("已读到的那一行要交出去（不能整页判死），实得 %d 条", len(apps))
	}
	// total 是那句坏查询留下的 0：靠 readPartial 声明它不可信，而不是被谁当成「共 0 条」。
	if got, _ := out["total"].(float64); got != 0 {
		t.Fatalf("夹具的 total 应为 0，实得 %v", out["total"])
	}
}

// TestWorkflowHandler_ApplicationsCleanReadCarriesNoCause 全页可信时 readPartial 必须是空串：
// 否则每一页都挂着「不完整」，点名就废了（也挡住「无条件带病因」这类变异体）。
func TestWorkflowHandler_ApplicationsCleanReadCarriesNoCause(t *testing.T) {
	repo := workflow.NewMemRepo()
	_ = repo.SaveCandidate(&applypilot.Candidate{ID: "c1", Name: "张三"})
	_ = repo.SaveApplication(applypilot.Application{
		ID: "app1", CandidateID: "c1", JobID: "j1", Status: applypilot.AppPending, CreatedAt: 1,
	})
	ap := applypilot.New(applypilot.Deps{
		Repo: repo, Browser: applypilot.StubBrowser{}, Strategy: applypilot.DefaultStrategy(),
	})
	srv := wfTestServer(t, ap)

	out := wfData(t, wfCall(t, srv, "GET", "/api/ai/workflows/applications", 200))
	if got, ok := out["readPartial"].(string); !ok || got != "" {
		t.Fatalf("可信的一页不该带病因，实得 %#v", out["readPartial"])
	}
	if got, _ := out["total"].(float64); got != 1 {
		t.Fatalf("可信的一页 total 照旧是 1，实得 %v", out["total"])
	}
}
