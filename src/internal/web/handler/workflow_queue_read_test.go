package handler

// C 族：审核队列那一页「没读出来」必须回 500，不能回一张空表。
//
// 空列表的读法是「这一轮什么都没投」；实际是队列根本没读出来——两件事差得远。
// 归因口径与同文件 get／update 一致：读失败 500，真不存在才 404。

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

// badPageRepo 只让队列那一页坏掉，其余读写照常（产品里这就是一条 Query 报错的形状）。
type badPageRepo struct {
	*workflow.MemRepo
}

func (b *badPageRepo) ListApplicationPage(statuses []string, limit, offset int) ([]applypilot.Application, int, error) {
	return nil, 0, applypilot.ErrNothingToSubmit
}

func TestWorkflowHandler_ApplicationsReadFailureIs500(t *testing.T) {
	repo := workflow.NewMemRepo()
	_ = repo.SaveCandidate(&applypilot.Candidate{ID: "c1", Name: "张三"})
	_ = repo.SaveApplication(applypilot.Application{
		ID: "app1", CandidateID: "c1", JobID: "j1", Status: applypilot.AppPending, CreatedAt: 1,
	})
	ap := applypilot.New(applypilot.Deps{
		Repo: &badPageRepo{MemRepo: repo}, Browser: applypilot.StubBrowser{}, Strategy: applypilot.DefaultStrategy(),
	})
	srv := wfTestServer(t, ap)

	out := wfCall(t, srv, "GET", "/api/ai/workflows/applications", 500)
	if out["code"] != "APPLICATIONS_LOAD_FAILED" {
		t.Fatalf("队列读不出来应回 APPLICATIONS_LOAD_FAILED，实得 %v", out["code"])
	}
	msg, _ := out["message"].(string)
	if !strings.Contains(msg, "投递记录读不出来") {
		t.Fatalf("回包必须点名是「读不出来」而不是空列表：%v", msg)
	}
}
