package applypilot

// BuildRegistry 的「同类型多块看板」这一支：boards.json 里列两家 greenhouse 时，
// 两块看板都要被抓到。Register 是按类型覆盖的，旧写法里前一份配置会静默失效——
// 界面读起来像「明明配了两家，怎么只来一家」，而 boards.json 本身看不出任何异常。

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// ghBoardStub 回一块最小可用的 Greenhouse 看板：职位 id 由 URL 前缀决定，使两块看板的职位不会同 id 被去重。
func ghBoardStub(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := "7001" // /alpha（含缺省）
		if r.URL.Path == "/beta/jobs" {
			id = "7002"
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jobs":[{"id":` + id + `,"title":"Go Engineer","company_name":"C` + id + `",
			"location":{"name":"Remote"},"absolute_url":"https://job-boards.greenhouse.io/acme/jobs/` + id + `"}]}`))
	}))
}

// TestBuildRegistry_FansOutSameTypeBoards 同类型两块看板合并成一个适配器，逐块都抓。
func TestBuildRegistry_FansOutSameTypeBoards(t *testing.T) {
	srv := ghBoardStub(t)
	defer srv.Close()

	reg := BuildRegistry([]BoardSpec{
		{Type: "greenhouse", Token: "acme", BaseURL: srv.URL + "/alpha", Limit: 5},
		{Type: "greenhouse", Token: "beta", BaseURL: srv.URL + "/beta", Limit: 5},
	}, srv.Client())

	jobs, err := reg.AutoApplying(context.Background(), nil, Query{})
	if err != nil {
		t.Fatalf("抓取不应报错：%v", err)
	}
	if len(jobs) != 2 {
		t.Fatalf("两块看板应各回 1 条（共 2 条），实得 %d：%+v", len(jobs), jobs)
	}
}

// TestBuildRegistry_FailingBoardKeepsTheOtherOne 同类型里一块坏了：另一块的职位照用，错误也如实上交。
func TestBuildRegistry_FailingBoardKeepsTheOtherOne(t *testing.T) {
	srv := ghBoardStub(t)
	defer srv.Close()

	good := GreenhouseFetch("acme", srv.URL+"/alpha", 5, srv.Client())
	bad := func(context.Context, Query) ([]JobPosting, error) { return nil, errors.New("502") }
	reg := BuildRegistry(nil, srv.Client())
	reg.Register(NewAdapter("greenhouse", fanOut([]FetchFunc{bad, good}), nil))

	jobs, err := reg.AutoApplying(context.Background(), nil, Query{})
	if err == nil {
		t.Fatal("一块看板失败必须上交原因")
	}
	if len(jobs) != 1 {
		t.Fatalf("坏掉的那块不许抹掉另一块的职位，实得 %d", len(jobs))
	}
}

// TestBuildRegistry_UnknownTypeIsIgnored 类型不认识时不注册空实现（空实现会被 hasFetch 判成「没配源」）。
func TestBuildRegistry_UnknownTypeIsIgnored(t *testing.T) {
	reg := BuildRegistry([]BoardSpec{{Type: "workday", Token: "x", Limit: 5}}, http.DefaultClient)
	if _, err := reg.AutoApplying(context.Background(), nil, Query{}); !errors.Is(err, ErrNoSources) {
		t.Fatalf("未知类型不应算作招聘源，实得 err=%v", err)
	}
}
