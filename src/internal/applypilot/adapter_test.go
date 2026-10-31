package applypilot

import (
	"context"
	"testing"
)

func TestRegistry_Builtins(t *testing.T) {
	r := NewRegistry()
	list := r.List()
	if len(list) != 5 {
		t.Fatalf("应有 5 个内置适配器，实得 %v", list)
	}
	for _, want := range []string{"board", "greenhouse", "lever", "ashby", "workday"} {
		if _, ok := r.Get(want); !ok {
			t.Fatalf("缺少内置适配器 %s", want)
		}
	}
}

func TestRegistry_Detect(t *testing.T) {
	r := NewRegistry()
	cases := map[string]string{
		"https://jobs.greenhouse.io/a":       "greenhouse",
		"https://boards.greenhouse.io/b":     "greenhouse",
		"https://jobs.lever.co/c":            "lever",
		"https://careers.ashbyhq.com/d":      "ashby",
		"https://acme.wd1.myworkdayjobs.com": "workday",
		"https://example.com/job":            "board",
	}
	for url, want := range cases {
		if got := r.Detect(url); got != want {
			t.Fatalf("Detect(%s)=%s，期望 %s", url, got, want)
		}
	}
}

func TestRegistry_FetchAndApply(t *testing.T) {
	r := NewRegistry()
	gh, _ := r.Get("greenhouse")
	// 注入桩抓取/投递
	gh = gh.(*adapter).WithFetch(func(ctx context.Context, q Query) ([]JobPosting, error) {
		return []JobPosting{{ID: "gh1", Source: "greenhouse", Company: "G", Title: "Go 后端", ApplyURL: "https://gh.co/1"}}, nil
	}).WithSubmit(func(ctx context.Context, j JobPosting, a Application, p string) error {
		return nil
	})
	r.Register(gh)

	jobs, err := r.AutoApplying(context.Background(), []string{"greenhouse"}, Query{Limit: 5})
	if err != nil || len(jobs) != 1 {
		t.Fatalf("抓取应返回 1 条，err=%v jobs=%v", err, jobs)
	}
	if jobs[0].Source != "greenhouse" {
		t.Fatalf("来源应为 greenhouse，实得 %s", jobs[0].Source)
	}
}

func TestRegistry_AutoApplyingDedup(t *testing.T) {
	r := NewRegistry()
	mk := func(typ string) SiteAdapter {
		a := (&adapter{t: typ}).WithFetch(func(ctx context.Context, q Query) ([]JobPosting, error) {
			return []JobPosting{{ID: "same", Source: typ, Title: "Go", ApplyURL: "https://x.co/1"}}, nil
		})
		return a
	}
	r.Register(mk("greenhouse"))
	r.Register(mk("lever"))
	// 两源都返回同 ID 职位，合并后只留 1 条（去重）
	jobs, _ := r.AutoApplying(context.Background(), []string{"greenhouse", "lever"}, Query{})
	if len(jobs) != 1 {
		t.Fatalf("跨源去重后应只剩 1 条，实得 %d", len(jobs))
	}
}
