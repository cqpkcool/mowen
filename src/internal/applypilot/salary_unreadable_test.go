package applypilot

// B 族：薪资「写了但读不出来」不再等于「没披露」。
//
// 后果落在用户的 min_salary 闸门上： SalaryMin/Max 都为 0 时评分发 0.25 加分、决策放行自动投，
// 那两句说的都是「薪资没公开，不扣分」。若站点其实写了薪资（"Competitive"／"面议"）只是我们
// 认不出那串文本，放行就等于替他签了他没签的字——而投出去的申请收不回来。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// httpJSON 起一台只回一份固定 JSON 的看板服务器（形状照线上响应，不从实现反推）。
func httpJSON(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestLeverFetch_UnreadableSalaryIsNamedAgainstAbsent 三种形状要分开说：读出数 / 没披露 / 写了读不出来。
func TestLeverFetch_UnreadableSalaryIsNamedAgainstAbsent(t *testing.T) {
	srv := httpJSON(t, `[
		{"id":"L1","text":"A","hostedUrl":"https://x.co/1","applyUrl":"https://x.co/1/apply",
		 "salaryRange":{"min":85000,"max":175000,"interval":"per-year-salary"}},
		{"id":"L2","text":"B","hostedUrl":"https://x.co/2","applyUrl":"https://x.co/2/apply",
		 "salaryRange":{"min":null,"max":null,"interval":"per-year-salary"}},
		{"id":"L3","text":"C","hostedUrl":"https://x.co/3","applyUrl":"https://x.co/3/apply",
		 "salaryRange":{"min":"面议","max":"Competitive","interval":"per-year-salary"}}
	]`)
	jobs, err := LeverFetch("acme", srv.URL, 10, srv.Client())(context.Background(), Query{})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(jobs) != 3 {
		t.Fatalf("期望 3 条，实得 %d", len(jobs))
	}
	by := map[string]JobPosting{}
	for _, j := range jobs {
		by[j.ID] = j
	}
	if by["lv:L1"].SalaryMin != 85000 || by["lv:L1"].SalaryUnreadable {
		t.Fatalf("正常薪资不该被牵连：%#v", by["lv:L1"])
	}
	if by["lv:L2"].SalaryMin != 0 || by["lv:L2"].SalaryUnreadable {
		t.Fatalf("null = 没披露，不许标成读不出来：%#v", by["lv:L2"])
	}
	if by["lv:L3"].SalaryMin != 0 || by["lv:L3"].SalaryMax != 0 || !by["lv:L3"].SalaryUnreadable {
		t.Fatalf("写了「面议」这一格必须点名读不出来：%#v", by["lv:L3"])
	}
}

// TestLeverFetch_OneSideReadableIsNotCalledUnreadable 只要有一边读出数，闸门就还能核对，不许整条标坏。
func TestLeverFetch_OneSideReadableIsNotCalledUnreadable(t *testing.T) {
	srv := httpJSON(t, `[{"id":"L4","text":"D","hostedUrl":"https://x.co/4","applyUrl":"https://x.co/4/apply",
		"salaryRange":{"min":"$120,000","max":"Competitive","interval":"per-year-salary"}}]`)
	jobs, err := LeverFetch("acme", srv.URL, 10, srv.Client())(context.Background(), Query{})
	if err != nil || len(jobs) != 1 {
		t.Fatalf("fetch: err=%v len=%d", err, len(jobs))
	}
	if jobs[0].SalaryMin != 120000 || jobs[0].SalaryUnreadable {
		t.Fatalf("下限读得出来就该照常用： %#v", jobs[0])
	}
}

// TestAshbyFetch_SalaryTierWithoutNumbersIsNamed compensationTiers 有 Salary 组件却一个数都没读出 ⇒ 点名。
func TestAshbyFetch_SalaryTierWithoutNumbersIsNamed(t *testing.T) {
	srv := httpJSON(t, `{"jobs":[
		{"id":"A1","title":"Go","jobUrl":"https://a.co/1","applyUrl":"https://a.co/1/apply",
		 "descriptionPlain":"Go and PostgreSQL.",
		 "compensation":{"compensationTiers":[{"components":[
			{"compensationType":"Salary","interval":"ANNUAL","minValue":"Varies","maxValue":"Varies"}]}]}},
		{"id":"A2","title":"Go","jobUrl":"https://a.co/2","applyUrl":"https://a.co/2/apply",
		 "descriptionPlain":"Go and PostgreSQL.",
		 "compensation":{"compensationTiers":[{"components":[
			{"compensationType":"Bonus","interval":"ANNUAL","minValue":null,"maxValue":null}]}]}},
		{"id":"A3","title":"Go","jobUrl":"https://a.co/3","applyUrl":"https://a.co/3/apply",
		 "descriptionPlain":"Go and PostgreSQL.","compensation":{"compensationTiers":[]}}
	]}`)
	jobs, err := AshbyFetch("acme", srv.URL, 10, srv.Client())(context.Background(), Query{})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	by := map[string]JobPosting{}
	for _, j := range jobs {
		by[j.ID] = j
	}
	if len(by) != 3 {
		t.Fatalf("期望 3 条，实得 %d", len(by))
	}
	if !by["as:A1"].SalaryUnreadable {
		t.Fatalf("有 Salary 组件却读不出数，必须点名：%#v", by["as:A1"])
	}
	// 只有奖金组件／整块空缺：那是「没披露薪资」，不是「读不出来」，别替站点认错。
	if by["as:A2"].SalaryUnreadable || by["as:A3"].SalaryUnreadable {
		t.Fatalf("没写薪资的条目不该被标成读不出来：%#v / %#v", by["as:A2"], by["as:A3"])
	}
}

// TestScoreJob_UnreadableSalaryLosesBonusButAbsentKeepsIt 那 0.25 只发给「确实满足期望或未披露」。
func TestScoreJob_UnreadableSalaryLosesBonusButAbsentKeepsIt(t *testing.T) {
	c := sampleCandidate() // 期望下限 300000：这正是会被薪资那一栏拦住的用户配置
	base := JobPosting{ID: "j1", Title: "Go 后端工程师", Location: "北京",
		Description:    "招聘 Go 后端工程师，要求精通 Go 与 PostgreSQL，具备分布式系统经验；北京或远程均可。",
		RequiredSkills: []string{"Go", "PostgreSQL"}, ApplyURL: "https://gh.co/j1"}
	absent := base
	unreadable := base
	unreadable.ID = "j2"
	unreadable.SalaryUnreadable = true

	sa := ScoreJob(c, &absent)
	if sa.RuleBonus != 1 {
		t.Fatalf("夹具本身要四条规则分全拿到，才看得出少了哪一条：实得 %v（%v）", sa.RuleBonus, sa.Reasons)
	}
	su := ScoreJob(c, &unreadable)
	if su.RuleBonus != 0.75 {
		t.Fatalf("读不出来时不该照发薪资那 0.25：实得 %v", su.RuleBonus)
	}
	if su.Final >= sa.Final {
		t.Fatalf("分数必须真的掉下来（%v vs %v）", su.Final, sa.Final)
	}
	joined := strings.Join(su.Reasons, "|")
	if !strings.Contains(joined, "薪资写了但读不出来") {
		t.Fatalf("掉分要点名原因，否则读起来像「薪资不达标」：%s", joined)
	}
	if strings.Contains(strings.Join(sa.Reasons, "|"), "读不出来") {
		t.Fatalf("没披露的条目不许出现这句：%v", sa.Reasons)
	}
}

// TestAutoPilot_UnreadableSalaryStopsInReviewQueue 整链一条：开着自动投，这一条也只能停在审核队列。
//
// 只测 Decide 抓不到接线——RunRound 那一份 dec.Reason 才是审核队列里人看到的话。
func TestAutoPilot_UnreadableSalaryStopsInReviewQueue(t *testing.T) {
	reg := NewRegistry()
	reg.Register(NewAdapter("greenhouse", func(_ context.Context, _ Query) ([]JobPosting, error) {
		return []JobPosting{{
			ID: "j1", Source: "greenhouse", Company: "G", Title: "Go 高级后端工程师", Location: "北京",
			Description: "我们招聘 Go 后端工程师，要求精通 PostgreSQL 与 Redis，熟悉 Kafka 消息队列，" +
				"具备分布式系统经验；北京或远程均可。这段文字够长，不会触发 JD 过短的降权。",
			RequiredSkills:   []string{"Go", "PostgreSQL", "Redis", "Kafka"},
			SalaryUnreadable: true, // 站点写了「面议」：一分没读出，也不等于没披露
			ApplyURL:         "https://gh.co/j1",
		}}, nil
	}, nil))
	c := sampleCandidate()
	c.Preferences.MinScore = 0.4 // 档案阈值压过装配默认值，这里把闸门放低到这条能过评分的位置

	repo := newMemRepo()
	ap := New(Deps{Registry: reg, Browser: StubBrowser{},
		Strategy: Strategy{Threshold: 0.4, AutoSubmit: true}, Repo: repo, Log: discardLogger{}})
	apps, err := ap.RunRound(context.Background(), c, Query{}, RoundOptions{})
	if err != nil {
		t.Fatalf("RunRound: %v", err)
	}
	if len(apps) != 1 {
		t.Fatalf("期望 1 条记录，实得 %d", len(apps))
	}
	if apps[0].Status != AppPending {
		t.Fatalf("读不出来时不许自动投递，应停在待审核，实得 %s（备注：%s）", apps[0].Status, apps[0].Notes)
	}
	if !strings.Contains(apps[0].Notes, "薪资写了但读不出来") {
		t.Fatalf("审核队列那条备注必须点名： %s", apps[0].Notes)
	}
	st := ap.Status()
	if st.AppliedCount != 0 || st.HumanCount != 1 {
		t.Fatalf("一条都没投出去才算数：applied=%d human=%d", st.AppliedCount, st.HumanCount)
	}
}

// TestStrategy_NeverAutoSubmitsUnreadableSalary 闸门：配了下限又读不出来时，自动投那条路必须堵住。
func TestStrategy_NeverAutoSubmitsUnreadableSalary(t *testing.T) {
	c := &Candidate{Preferences: Prefs{MinSalary: 300000}}
	job := JobPosting{SalaryUnreadable: true, ApplyURL: "https://x.co/1"}
	auto := Strategy{Threshold: 0.4, AutoSubmit: true}
	d := auto.Decide(MatchScore{Final: 0.9}, job, c)
	if d.Action != ActReview {
		t.Fatalf("读不出来时不许自动投，应留在人工那一栏，实得 %s", d.Action)
	}
	if !strings.Contains(d.Reason, "薪资写了但读不出来") || !strings.Contains(d.Reason, "300000") {
		t.Fatalf("理由必须点名是哪一栏拦住的：%s", d.Reason)
	}
	// 两条对照：没配下限（无从违反）与薪资读得出来（照旧自动投）各一条，防止闸门写宽。
	if got := auto.Decide(MatchScore{Final: 0.9}, job, &Candidate{}); got.Action != ActAuto {
		t.Fatalf("候选人没配薪资下限时不该拦，实得 %s", got.Action)
	}
	if got := auto.Decide(MatchScore{Final: 0.9}, JobPosting{SalaryMin: 400000, ApplyURL: "https://x.co/1"}, c); got.Action != ActAuto {
		t.Fatalf("薪资读得出来且达标时该自动投，实得 %s", got.Action)
	}
}
