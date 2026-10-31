package applypilot

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGreenhouseFetch_ParsesPostings(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jobs":[
			{"id":"42","title":"Go Engineer","company":{"name":"Acme"},"location":{"name":"Remote"},
			 "absolute_url":"https://acme.com/jobs/42","application_url":"https://acme.com/jobs/42/apply",
			 "content":"<p>We use Go and PostgreSQL.</p>",
			 "salary_ranges":[{"min_amount":200000,"max_amount":300000}]}
		]}`))
	}))
	defer srv.Close()

	f := GreenhouseFetch("acme", srv.URL, 10, srv.Client())
	jobs, err := f(context.Background(), Query{})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(jobs) != 1 {
		t.Fatalf("期望 1 条，实际 %d", len(jobs))
	}
	j := jobs[0]
	if j.ID != "gh:42" || j.Company != "Acme" || j.Title != "Go Engineer" {
		t.Errorf("字段映射错误：%#v", j)
	}
	if j.ApplyURL != "https://acme.com/jobs/42/apply" {
		t.Errorf("ApplyURL 错误：%q", j.ApplyURL)
	}
	if j.SalaryMin != 200000 || j.SalaryMax != 300000 {
		t.Errorf("薪资解析错误：%d~%d", j.SalaryMin, j.SalaryMax)
	}
	if j.Description != "We use Go and PostgreSQL." {
		t.Errorf("HTML 未剥离：%q", j.Description)
	}
}

func TestLeverFetch_ParsesPostings(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"id":"L1","text":"Backend Engineer","hostedUrl":"https://lev.com/L1","applyUrl":"https://lev.com/L1/apply",
			 "descriptionPlain":"Kafka and Go.","categories":{"location":"Berlin"},
			 "salaryRange":{"min":"$100,000","max":"$150,000"}}
		]`))
	}))
	defer srv.Close()

	f := LeverFetch("lev", srv.URL, 10, srv.Client())
	jobs, err := f(context.Background(), Query{})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(jobs) != 1 {
		t.Fatalf("期望 1 条，实际 %d", len(jobs))
	}
	j := jobs[0]
	if j.ID != "lv:L1" || j.Title != "Backend Engineer" || j.Location != "Berlin" {
		t.Errorf("字段映射错误：%#v", j)
	}
	if j.SalaryMin != 100000 || j.SalaryMax != 150000 {
		t.Errorf("薪资解析错误：%d~%d", j.SalaryMin, j.SalaryMax)
	}
	if j.ApplyURL != "https://lev.com/L1/apply" {
		t.Errorf("ApplyURL 错误：%q", j.ApplyURL)
	}
}

func TestAshbyFetch_ParsesPostings(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jobs":[
			{"id":"A9","title":"Staff Engineer","companyName":"Nova","locationName":"Remote",
			 "jobUrl":"https://nova.co/A9","applyUrl":"https://nova.co/A9/apply",
			 "descriptionPlain":"Distributed systems.","isRemote":true}
		]}`))
	}))
	defer srv.Close()

	f := AshbyFetch("nova", srv.URL, 10, srv.Client())
	jobs, err := f(context.Background(), Query{})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(jobs) != 1 {
		t.Fatalf("期望 1 条，实际 %d", len(jobs))
	}
	j := jobs[0]
	if j.ID != "as:A9" || j.Company != "Nova" || !j.Remote {
		t.Errorf("字段映射错误：%#v", j)
	}
	if j.ApplyURL != "https://nova.co/A9/apply" {
		t.Errorf("ApplyURL 错误：%q", j.ApplyURL)
	}
}

func TestBuildRegistry_FromSpecs(t *testing.T) {
	specs := []BoardSpec{{Type: "greenhouse", Token: "acme", Limit: 10}}
	reg := BuildRegistry(specs, http.DefaultClient)
	if _, ok := reg.Get("greenhouse"); !ok {
		t.Fatalf("greenhouse 适配器未注册")
	}
	if reg.Detect("https://jobs.ashbyhq.com/x") != "ashby" {
		t.Errorf("Detect 路由错误")
	}
	if reg.Detect("https://api.lever.co/x") != "lever" {
		t.Errorf("Detect 路由错误(lever)")
	}
}
