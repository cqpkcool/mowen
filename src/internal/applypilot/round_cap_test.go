package applypilot

// 这一本钉的是「一轮到底碰几条职位」这条闸门。
//
// 生产后果：画布上有 wf_tailor 时，被碰过的每一条都可能换来一次模型调用——
// 上限写死在源码里的话，用户既看不见也改不了，token 支出就不由他决定（口径①的延伸：
// 画了那一步才花钱，花几次也要能封顶）。取值来自档案，与 MinScore / MaxPerCompany 同一配置面。

import (
	"context"
	"strconv"
	"testing"
)

// manyFetch 造 n 条同型高分职位（技能与档案全对上，不会被阈值跳过），按抓取顺序编号。
func manyFetch(n int) FetchFunc {
	return func(context.Context, Query) ([]JobPosting, error) {
		out := make([]JobPosting, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, JobPosting{
				ID:             "job_" + strconv.Itoa(i),
				Source:         "greenhouse",
				Company:        "G 公司",
				Title:          "高级 Go 后端工程师",
				Location:       "北京",
				Description:    "我们招聘高级 Go 后端工程师，要求精通 Go 与 PostgreSQL，熟悉 Redis 与 Kafka 消息队列，有分布式系统经验；薪资 400k，北京远程均可。",
				RequiredSkills: []string{"Go", "PostgreSQL"},
				SalaryMin:      350000,
				ApplyURL:       "https://gh.co/job_" + strconv.Itoa(i),
			})
		}
		return out, nil
	}
}

// capHarness 装一轮只接 greenhouse 的执行体，抓取固定 n 条。
func capHarness(t *testing.T, n int, repo *memRepo) *AutoPilot {
	t.Helper()
	r := NewRegistry()
	gh, _ := r.Get("greenhouse")
	r.Register(gh.(*adapter).WithFetch(manyFetch(n)))
	return New(Deps{
		Registry: r,
		Browser:  StubBrowser{},
		Strategy: Strategy{Threshold: 0.6},
		Repo:     repo,
		Log:      discardLogger{},
	})
}

// TestAutoPilot_RunRound_HonoursMaxPerRound 档案写了 max_per_round 就按它封顶：
// 抓 25 条、只处理前 3 条（高分在前），其余一条都不碰——不写记录、不调模型。
func TestAutoPilot_RunRound_HonoursMaxPerRound(t *testing.T) {
	repo := newMemRepo()
	ap := capHarness(t, 25, repo)
	c := sampleCandidate()
	c.Preferences.MaxPerRound = 3

	apps, err := ap.RunRound(context.Background(), c, Query{}, RoundOptions{})
	if err != nil {
		t.Fatalf("RunRound: %v", err)
	}
	if len(apps) != 3 {
		t.Fatalf("本轮最多处理 3 条，实际产出 %d 条", len(apps))
	}
	if len(repo.apps) != 3 {
		t.Fatalf("库里也只该有 3 条记录，实际 %d 条", len(repo.apps))
	}
	// 抓取侧不受这一闸门影响：闸门只管「决策 + 投递 + 定制」几条，别把它读成「只抓了 3 条」。
	if st := ap.Status(); st.JobsFetched != 25 {
		t.Fatalf("JobsFetched 应仍是抓取数 25，实际 %d", st.JobsFetched)
	}
	// 闸门本身要进状态：摘要靠它说「其余 22 条一条没碰」，不记就等于把这处降级藏了。
	if st := ap.Status(); st.RoundCap != 3 {
		t.Fatalf("Status().RoundCap 应记下本轮闸门 3，实际 %d", st.RoundCap)
	}
	for i, a := range apps {
		if a.JobID != "job_"+strconv.Itoa(i) {
			t.Fatalf("封顶应取高分在前（此处同分即抓取序），第 %d 条却是 %s", i, a.JobID)
		}
	}
}

// TestAutoPilot_RunRound_DefaultCapWhenUnset 档案没写 max_per_round 时沿用缺省 20：
// 老档案不配这个键，行为必须与改动前逐字一致（少一条或多一条都算改坏）。
func TestAutoPilot_RunRound_DefaultCapWhenUnset(t *testing.T) {
	repo := newMemRepo()
	ap := capHarness(t, 25, repo)

	apps, err := ap.RunRound(context.Background(), sampleCandidate(), Query{}, RoundOptions{})
	if err != nil {
		t.Fatalf("RunRound: %v", err)
	}
	if len(apps) != defaultMaxPerRound {
		t.Fatalf("未配置时应处理 %d 条，实际 %d 条", defaultMaxPerRound, len(apps))
	}
	if st := ap.Status(); st.RoundCap != defaultMaxPerRound {
		t.Fatalf("缺省闸门也要进状态（应为 %d），实际 %d", defaultMaxPerRound, st.RoundCap)
	}
}
