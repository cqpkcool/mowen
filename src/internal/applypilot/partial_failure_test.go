package applypilot

// 这一本文件钉的是「一部分坏了」时的诚实形状：坏掉的那一份要点名，取回的那一份不许跟着一起消失。
//
// 三条口径都源自同一个生产后果——投递记录一旦写进库里就是「我们对雇主做过这件事」的说法：
//   - 抓取半路失败却把已取回的职位丢掉 ⇒ 这一轮看起来什么都没发生，用户以为今天没坑；
//   - 一格没填也点提交 ⇒ 页面回一句「thank you」就记成 applied，雇主那边是张空表；
//   - 职位快照没进库 ⇒ 审核通过时只说「职位缺少投递入口」，原因指错了地方。

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// TestRegistry_AutoApplyingKeepsJobsFromFailingSource 一家源报错但已经交回过职位时，
// 那些职位必须留在合并结果里，同时错误也原样上交（两个都不许被对方抹掉）。
func TestRegistry_AutoApplyingKeepsJobsFromFailingSource(t *testing.T) {
	r := NewRegistry()
	gh, _ := r.Get("greenhouse")
	r.Register(gh.(*adapter).WithFetch(func(context.Context, Query) ([]JobPosting, error) {
		js, _ := stubFetch(context.Background(), Query{})
		return js[:1], errors.New("第 2 页读取超时")
	}))

	jobs, err := r.AutoApplying(context.Background(), []string{"greenhouse"}, Query{})
	if err == nil || !strings.Contains(err.Error(), "第 2 页读取超时") {
		t.Fatalf("失败原因要带出，实得 err=%v", err)
	}
	if len(jobs) != 1 {
		t.Fatalf("已取回的 1 条职位不许因为一句超时就被扔掉，实得 %d", len(jobs))
	}
	if jobs[0].ID != "good" {
		t.Fatalf("保留的应是那条取回的职位，实得 %s", jobs[0].ID)
	}
}

// TestRegistry_AutoApplyingAllSourcesFailKeepsAggregateError 全部源都挂、一条没取回时，
// 回的是「所有招聘源抓取失败」而不是空列表 + nil——上层要靠这句区分「今天没职位」与「源坏了」。
func TestRegistry_AutoApplyingAllSourcesFailKeepsAggregateError(t *testing.T) {
	r := NewRegistry()
	gh, _ := r.Get("greenhouse")
	lv, _ := r.Get("lever")
	boom := func(context.Context, Query) ([]JobPosting, error) { return nil, errors.New("502") }
	r.Register(gh.(*adapter).WithFetch(boom))
	r.Register(lv.(*adapter).WithFetch(boom))

	jobs, err := r.AutoApplying(context.Background(), nil, Query{})
	if err == nil || !strings.Contains(err.Error(), "所有招聘源抓取失败") {
		t.Fatalf("全源失败应回聚合错误，实得 err=%v", err)
	}
	if len(jobs) != 0 {
		t.Fatalf("全源失败不该编出职位：%+v", jobs)
	}
	// 两家的原因都要在句子里——只报第一条会把「lever 也坏了」说成只有 greenhouse 坏了。
	if !strings.Contains(err.Error(), "greenhouse") || !strings.Contains(err.Error(), "lever") {
		t.Fatalf("聚合错误要逐源点名：%v", err)
	}
}

// TestAutoPilot_RoundUsesJobsFromPartiallyFailedSource 引擎这一轮要吃得下「部分失败」：
// 有源报错但别家取回了高分职位时，本轮照常评估并记录，而不是整轮空转回一个错误。
func TestAutoPilot_RoundUsesJobsFromPartiallyFailedSource(t *testing.T) {
	r := NewRegistry()
	gh, _ := r.Get("greenhouse")
	r.Register(gh.(*adapter).WithFetch(func(context.Context, Query) ([]JobPosting, error) {
		js, _ := stubFetch(context.Background(), Query{})
		return js[:1], errors.New("第 2 页读取超时")
	}))
	repo := newMemRepo()
	ap := New(Deps{
		Registry: r, Browser: &recBrowser{}, Repo: repo,
		Strategy: Strategy{AutoSubmit: true, Threshold: 0.6}, Log: discardLogger{},
	})
	apps, err := ap.RunRound(context.Background(), sampleCandidate(), Query{}, RoundOptions{})
	if err != nil {
		t.Fatalf("部分源失败不应让整轮报错：%v", err)
	}
	if len(apps) == 0 {
		t.Fatal("失败源已取回的职位必须进本轮评估，否则读起来像「今天没职位」")
	}
	if _, ok, _ := repo.FindApplication("c1", "good"); !ok {
		t.Fatalf("good 这条应已记录：%+v", repo.apps)
	}
}

// TestAutoPilot_Approve_DistinguishesMissingSnapshotFromMissingURL 职位「快照没进库」与
// 「快照在、但站点没给申请入口」是两回事：前者下一轮重新抓到就能投，后者要人去补地址。
func TestAutoPilot_Approve_DistinguishesMissingSnapshotFromMissingURL(t *testing.T) {
	cases := []struct {
		name string
		job  *JobPosting // nil = 库里根本没有这条职位快照
		want string
	}{
		{"快照缺失", nil, "职位快照不在库里"},
		{"缺投递入口", &JobPosting{ID: "j2", Source: "greenhouse"}, "职位缺少投递入口"},
	}
	for _, tc := range cases {
		repo := newMemRepo()
		_ = repo.SaveCandidate(sampleCandidate())
		if tc.job != nil {
			_ = repo.SaveJob(*tc.job)
		}
		_ = repo.SaveApplication(Application{ID: "a_" + tc.name, CandidateID: "c1",
			JobID: func() string {
				if tc.job != nil {
					return tc.job.ID
				}
				return "j_missing"
			}(),
			Status: AppPending})
		ap := New(Deps{Registry: NewRegistry(), Repo: repo, Log: discardLogger{}})
		_, err := ap.Approve(context.Background(), "a_"+tc.name)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s：错误要点名「%s」，实得 %v", tc.name, tc.want, err)
		}
	}
}

// TestAutoPilot_Deliver_RefusesEmptyForm 档案姓名/邮箱/电话全空且没有简历文件时，
// 一次点击都不许发生：空表单照样能让页面回出一句「thank you」，那会被记成一次成功投递。
func TestAutoPilot_Deliver_RefusesEmptyForm(t *testing.T) {
	rb := &recBrowser{}
	ap := New(Deps{Registry: NewRegistry(), Browser: rb, Repo: newMemRepo(), Log: discardLogger{}})
	err := ap.deliver(context.Background(),
		JobPosting{Source: "greenhouse", ApplyURL: "https://boards.greenhouse.io/acme/jobs/1"},
		&Candidate{ID: "c_empty"}, &Application{}, "")
	if !errors.Is(err, ErrNothingToSubmit) {
		t.Fatalf("一格没填时不许提交，应回 ErrNothingToSubmit，实得 %v", err)
	}
	if len(rb.fills) != 0 {
		t.Errorf("空表不该有填表动作：%+v", rb.fills)
	}
	if rb.submitSel != "" {
		t.Errorf("空表绝不能点提交：页面回的那句 thank you 不是我们投递成功的凭据，实得提交选择器 %q", rb.submitSel)
	}
}

// TestAutoPilot_RunRound_ResumeSaveFailureIsVisible 定制稿写库失败时，记录里的备注要点名这句：
// app.ResumeVersion 已经指向那个 ID，库里缺这一行时后续任何「查看这一份简历」都只会说找不到。
func TestAutoPilot_RunRound_ResumeSaveFailureIsVisible(t *testing.T) {
	r, repo := tailorRepo(t)
	repo.rvSaveErr = errors.New("磁盘已满")
	tl := &stubTailor{text: "# 张三 · 后端工程师\n"}
	ap := New(Deps{Registry: r, Browser: &recBrowser{}, Repo: repo, LLM: tl,
		Strategy: Strategy{AutoSubmit: true, Threshold: 0.6}, Log: discardLogger{}})
	if _, err := ap.RunRound(context.Background(), sampleCandidate(), Query{}, RoundOptions{Tailor: true}); err != nil {
		t.Fatalf("RunRound 不应报错：%v", err)
	}
	ex, ok, _ := repo.FindApplication("c1", "good")
	if !ok {
		t.Fatal("应记录 good 这条投递")
	}
	if len(repo.rvs) != 0 {
		t.Fatalf("写库失败时不该有定制版本落库：%+v", repo.rvs)
	}
	if !strings.Contains(ex.Notes, "定制简历记录未入库") || !strings.Contains(ex.Notes, "磁盘已满") {
		t.Errorf("备注要点名写库失败及原因：%q", ex.Notes)
	}
}

// TestAutoPilot_RunRound_StopsAtDeadline 本轮的钟（workflowRunTimeout 那条 ctx）到点后，
// 剩余职位必须原地收手：它们一个都没被试过，走完全程只会在审核队列里堆出一串
// 「context canceled」的假失败，把真被站点拒掉的那几条淹了。
func TestAutoPilot_RunRound_StopsAtDeadline(t *testing.T) {
	r := NewRegistry()
	gh, _ := r.Get("greenhouse")
	// 抓取桩件不看 ctx（真实抓取器会被取消打断），这样切断点才落在「评估循环」这一侧。
	r.Register(gh.(*adapter).WithFetch(func(context.Context, Query) ([]JobPosting, error) {
		js, _ := stubFetch(context.Background(), Query{})
		return js, nil
	}))
	repo := newMemRepo()
	rb := &recBrowser{}
	ap := New(Deps{Registry: r, Browser: rb, Repo: repo,
		Strategy: Strategy{AutoSubmit: true, Threshold: 0.6}, Log: discardLogger{}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	apps, err := ap.RunRound(ctx, sampleCandidate(), Query{}, RoundOptions{})
	if err != nil {
		t.Fatalf("被时限切断不是错误，整轮状态由上层判定：%v", err)
	}
	if len(apps) != 0 {
		t.Fatalf("时限已过，一条投递记录都不该写，实得 %d 条：%+v", len(apps), apps)
	}
	if len(repo.apps) != 0 {
		t.Errorf("库里也不许出现这轮的假记录：%+v", repo.apps)
	}
	if rb.submitSel != "" {
		t.Errorf("被切断的一轮绝不能点提交，实得提交选择器 %q", rb.submitSel)
	}
}
