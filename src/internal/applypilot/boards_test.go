package applypilot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 这一组夹具逐字对齐 2026-11-01 的线上响应形状（不是从旧实现反推的）：
// Greenhouse 的数字 id / company_name / 实体转义 content，Lever v0 的数组与数字 salaryRange，
// Ashby 的 posting-api/job-board 字段。接口形状一旦退回旧假设，这里先红。

func TestBoardEndpointsAreRealContracts(t *testing.T) {
	if !strings.Contains(greenhouseJobsURL, "boards-api.greenhouse.io/v1/boards/%s/jobs") {
		t.Errorf("greenhouse 端点漂了：%s", greenhouseJobsURL)
	}
	if !strings.Contains(leverPostingsURL, "/v0/postings/%s") || strings.Contains(leverPostingsURL, "/v1/") {
		t.Errorf("lever 必须用 v0（v1 返回 401）：%s", leverPostingsURL)
	}
	if !strings.Contains(ashbyBoardURL, "/posting-api/job-board/%s") || strings.Contains(ashbyBoardURL, "postings-api.jobs") {
		t.Errorf("ashby 端点必须是 posting-api/job-board（旧路径返回 401）：%s", ashbyBoardURL)
	}
}

func TestGreenhouseFetch_ParsesRealShape(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("content") != "true" {
			t.Errorf("greenhouse 请求缺 content=true：%s", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jobs":[
			{"id":5456619008,"title":"Go Engineer","company_name":"Anthropic",
			 "location":{"name":"Remote"},
			 "absolute_url":"https://job-boards.greenhouse.io/anthropic/jobs/5456619008",
			 "content":"&lt;p&gt;We use Go &amp; PostgreSQL.&lt;/p&gt;",
			 "first_published":"2026-10-19T11:17:24-04:00",
			 "updated_at":"2026-10-20T11:17:24-04:00",
			 "metadata":[{"name":"Location Type","value":"Remote"}]}
		]}`))
	}))
	defer srv.Close()

	f := GreenhouseFetch("anthropic", srv.URL, 10, srv.Client())
	jobs, err := f(context.Background(), Query{})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(jobs) != 1 {
		t.Fatalf("期望 1 条，实际 %d", len(jobs))
	}
	j := jobs[0]
	if j.ID != "gh:5456619008" || j.Company != "Anthropic" || j.Title != "Go Engineer" {
		t.Errorf("字段映射错误：%#v", j)
	}
	if j.ApplyURL != "https://job-boards.greenhouse.io/anthropic/jobs/5456619008" {
		t.Errorf("ApplyURL 应回落到 absolute_url（线上没有 application_url）：%q", j.ApplyURL)
	}
	if j.Description != "We use Go & PostgreSQL." {
		t.Errorf("HTML 实体未解转义：%q", j.Description)
	}
	if !j.Remote {
		t.Errorf("Location Type=Remote 应识别为远程：%#v", j)
	}
	if j.PostedAt == 0 {
		t.Errorf("first_published 未解析成毫秒时间戳")
	}
}

func TestLeverFetch_ParsesRealShape(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("mode") != "json" {
			t.Errorf("lever 请求缺 mode=json：%s", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"id":"L1","text":"Backend Engineer","hostedUrl":"https://jobs.lever.co/acme/L1",
			 "applyUrl":"https://jobs.lever.co/acme/L1/apply",
			 "descriptionPlain":"Kafka and Go.","createdAt":1788199939703,
			 "workplaceType":"remote",
			 "categories":{"location":"Berlin","allLocations":["Berlin"]},
			 "salaryRange":{"min":85000,"max":175000,"currency":"USD","interval":"per-year-salary"}}
		]`))
	}))
	defer srv.Close()

	f := LeverFetch("acme", srv.URL, 10, srv.Client())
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
	if j.SalaryMin != 85000 || j.SalaryMax != 175000 {
		t.Errorf("数字薪资解析错误：%d~%d", j.SalaryMin, j.SalaryMax)
	}
	if j.ApplyURL != "https://jobs.lever.co/acme/L1/apply" {
		t.Errorf("ApplyURL 错误：%q", j.ApplyURL)
	}
	if !j.Remote || j.PostedAt != 1788199939703 {
		t.Errorf("远程/发布时间解析错误：%#v", j)
	}
}

func TestLeverFetch_AcceptsStringSalary(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"id":"L2","text":"X","hostedUrl":"https://x.co/2",
			"salaryRange":{"min":"$100,000","max":"120.5k","interval":"per-year-salary"}}]`))
	}))
	defer srv.Close()

	jobs, err := LeverFetch("acme", srv.URL, 10, srv.Client())(context.Background(), Query{})
	if err != nil || len(jobs) != 1 {
		t.Fatalf("fetch: err=%v jobs=%d", err, len(jobs))
	}
	if jobs[0].SalaryMin != 100000 || jobs[0].SalaryMax != 120500 {
		t.Errorf("字符串薪资解析错误：%d~%d", jobs[0].SalaryMin, jobs[0].SalaryMax)
	}
}

func TestAshbyFetch_ParsesRealShape(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("includeCompensation") != "true" {
			t.Errorf("ashby 请求缺 includeCompensation=true：%s", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jobs":[
			{"id":"A9","title":"Staff Engineer","location":"New York, NY (HQ)",
			 "jobUrl":"https://jobs.ashbyhq.com/nova/A9",
			 "applyUrl":"https://jobs.ashbyhq.com/nova/A9/application",
			 "descriptionHtml":"<p>Distributed systems.</p>",
			 "publishedAt":"2026-04-07T17:12:35.753+00:00",
			 "isListed":true,"isRemote":false,"workplaceType":"Hybrid",
			 "secondaryLocations":[{"location":"Remote (US)"}],
			 "compensation":{"compensationTiers":[{"components":[
				{"compensationType":"Salary","interval":"1 YEAR","minValue":211400,"maxValue":290600}
			 ]}]}},
			{"id":"A10","title":"Internal Only","jobUrl":"https://jobs.ashbyhq.com/nova/A10","isListed":false}
		]}`))
	}))
	defer srv.Close()

	f := AshbyFetch("nova", srv.URL, 10, srv.Client())
	jobs, err := f(context.Background(), Query{})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(jobs) != 1 {
		t.Fatalf("未发布职位应被过滤，期望 1 条，实际 %d", len(jobs))
	}
	j := jobs[0]
	if j.ID != "as:A9" || j.Company != "nova" || j.Location != "New York, NY (HQ)" {
		t.Errorf("字段映射错误：%#v", j)
	}
	if j.ApplyURL != "https://jobs.ashbyhq.com/nova/A9/application" {
		t.Errorf("ApplyURL 错误：%q", j.ApplyURL)
	}
	if j.SalaryMin != 211400 || j.SalaryMax != 290600 {
		t.Errorf("薪资解析错误：%d~%d", j.SalaryMin, j.SalaryMax)
	}
	if j.Description != "Distributed systems." {
		t.Errorf("descriptionHtml 未剥离：%q", j.Description)
	}
	if j.PostedAt == 0 {
		t.Errorf("publishedAt 未解析成毫秒时间戳")
	}
}

func TestMoneyValue_AcceptsNumberAndText(t *testing.T) {
	var v struct {
		A moneyValue `json:"a"`
		B moneyValue `json:"b"`
	}
	if err := json.Unmarshal([]byte(`{"a":85000,"b":"$120,000"}`), &v); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if v.A != 85000 || v.B != 120000 {
		t.Errorf("moneyValue 解析错误：%d / %d", v.A, v.B)
	}
	for in, want := range map[string]int{
		"":         0,
		"$120,000": 120000,
		"100.5k":   100500,
		"1.2m":     1200000,
		"面议":       0,
	} {
		if got := parseMoney(in); got != want {
			t.Errorf("parseMoney(%q)=%d，想要 %d", in, got, want)
		}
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
