package handler

// 审批路径的三态读法在 HTTP 出口那一层（与 applypilot 包内那条判据配对，各管一半）：
// 包内钉的是「回哪种 error」，这里钉的是「那一层落到哪个状态码与哪句文案」。
//
// 这一族只有一条红线：投递记录「读不出来」绝不能变成 404「记录不存在」。
// 404 的语义是「这条压根没有」，人会去刷新列表、甚至以为队列在骗自己；
// 而 failApp 的映射就是拿 errors.Is(err, ErrAppNotFound) 定的 ⇒ 只要 AutoPilot 老实回 plain error，
// 出口天然是 500。这一对判据把这条链钉住，两头任一改动（包装成 ErrAppNotFound / 映射表挪位）都会红。

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

// wfReadErrRepo 只覆写要验的那两支读法，其余原样透传给内嵌仓储（不是 nil 桩，被调到也不会 panic）。
type wfReadErrRepo struct {
	applypilot.Repo
	jobErr  error
	byIDErr error
}

func (f wfReadErrRepo) GetJob(id string) (applypilot.JobPosting, bool, error) {
	if f.jobErr != nil {
		return applypilot.JobPosting{}, false, f.jobErr
	}
	return f.Repo.GetJob(id)
}

func (f wfReadErrRepo) FindApplicationByID(id string) (applypilot.Application, bool, error) {
	if f.byIDErr != nil {
		return applypilot.Application{}, false, f.byIDErr
	}
	return f.Repo.FindApplicationByID(id)
}

// ① Approve / Skip：记录读不出来 ⇒ 500（不是 404），且回包里带着那句病因。
func TestWorkflowHandler_ApproveAndSkip_UnreadableRecordIs500Not404(t *testing.T) {
	cause := errors.New("ap_applications 那一行 Scan 失败")
	for _, act := range []string{"approve", "skip"} {
		repo := wfReadErrRepo{Repo: workflow.NewMemRepo(), byIDErr: cause}
		_ = repo.SaveApplication(applypilot.Application{ID: "app1", CandidateID: "c1", JobID: "j1",
			Status: applypilot.AppPending})
		srv := wfTestServer(t, applypilot.New(applypilot.Deps{Repo: repo}))
		out := wfCall(t, srv, "POST", "/api/ai/workflows/applications/app1/"+act, 500)
		blob, _ := json.Marshal(out)
		if !strings.Contains(string(blob), cause.Error()) {
			t.Errorf("%s：底层病因要跟着回给前端，实得 %s", act, blob)
		}
		if code, _ := out["code"].(string); code == "APPLICATION_NOT_FOUND" {
			t.Errorf("%s：读不出来不许映射成 404 那一句，实得 %s", act, blob)
		}
	}
}

// ② 队列里职位快照读不出来 ⇒ 200 照常画这一行，但 jobMissing 要说「读不出来」而不是「库里没有」。
// 这一档与「库里真没这条职位」共用同一个前端字段，措辞互串就等于把库故障算成抓取没跑。
func TestWorkflowHandler_QueueJobSnapshotUnreadableSaysReadFailure(t *testing.T) {
	repo := wfReadErrRepo{Repo: workflow.NewMemRepo(), jobErr: errors.New("ap_jobs 整行坏了")}
	_ = repo.SaveApplication(applypilot.Application{ID: "app1", CandidateID: "c1", JobID: "j1",
		Status: applypilot.AppPending})
	srv := wfTestServer(t, applypilot.New(applypilot.Deps{Repo: repo}))
	d := wfData(t, wfCall(t, srv, "GET", "/api/ai/workflows/applications", 200))
	apps, _ := d["applications"].([]any)
	if len(apps) != 1 {
		t.Fatalf("职位读不出来不许把投递记录整行带走，实得 %d 条", len(apps))
	}
	row, _ := apps[0].(map[string]any)
	missing, _ := row["jobMissing"].(string)
	if !strings.Contains(missing, "读不出来") {
		t.Fatalf("jobMissing 要说「读不出来」，实得 %q", missing)
	}
	if strings.Contains(missing, "职位库里没有") {
		t.Fatalf("不许说成「库里没有这条职位」（那是另一档，要人去补抓），实得 %q", missing)
	}
	if !strings.Contains(missing, "ap_jobs 整行坏了") {
		t.Fatalf("病因要原样带上，不许只剩「读不出来」四个字，实得 %q", missing)
	}
	if _, has := row["job"]; has {
		t.Fatalf("读不出来时不许交出一份看着正常的空职位摘要：%v", row["job"])
	}
}
