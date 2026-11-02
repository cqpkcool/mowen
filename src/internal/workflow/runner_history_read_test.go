package workflow

// A 族：跨轮去重与每家公司上限那份读，「读不出来」不再等于「没投过」。
//
// 判据都走整链（仓储 → AutoPilot → 本轮摘要），只测 helper 抓不到接线。

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
)

// badHistoryRepo 只让「全量读投递记录」这一条坏掉，写入照常落到内层 MemRepo。
//
// 这就是产品里那条读的真实坏法：表在、行没读出来（查询报错或某行解码断在半路）。
type badHistoryRepo struct {
	*MemRepo
	cause error
}

func (b *badHistoryRepo) ListApplications() ([]applypilot.Application, error) {
	return nil, b.cause
}

// wfHistoryApplyWorkflow 含 wf_match 节点，走投递链（discover→score→decide）。
func wfHistoryApplyWorkflow() *Workflow {
	return &Workflow{Name: "自动投简历", Graph: WorkflowGraph{
		Nodes: []GraphNode{
			{ID: "n_start", Type: NodeStart, Name: "开始"},
			{ID: "n_match", Type: NodeMatch, Name: "匹配评分"},
			{ID: "n_end", Type: NodeEnd, Name: "结束"},
		},
	}}
}

// wfHistoryHarness 装一台「一家看板、一条高分 JD」的投递机，返回 runner 与内层库。
//
// autoSubmit=true 是有意为之：只有本来会自动投的那一条，才看得出降级为需人工有没有真发生。
func wfHistoryHarness(t *testing.T, repo applypilot.Repo, autoSubmit bool) *ApplyPilotRunner {
	t.Helper()
	reg := applypilot.NewRegistry()
	reg.Register(applypilot.NewAdapter("board", func(ctx context.Context, q applypilot.Query) ([]applypilot.JobPosting, error) {
		return []applypilot.JobPosting{{
			ID: "j1", Company: "A 公司", Title: "高级 Go 后端工程师", Location: "北京",
			Description: "招聘高级 Go 后端工程师，要求精通 Go 与 PostgreSQL，熟悉 Redis 与 Kafka；北京远程均可。",
			// 四项硬性技能与候选人技能逐字对齐 ⇒ 重合度 1.0，加上地点/标题/薪资/技能四条规则分，
			// 评分稳定越过阈值——只有本来会自动投的那一条，才看得出降级为需人工有没有真发生。
			RequiredSkills: []string{"Go", "PostgreSQL", "Redis", "Kafka"},
			SalaryMin:      350000,
			SalaryMax:      500000,
			ApplyURL:       "https://greenhouse.io/a/1",
		}}, nil
	}, nil))
	cand := &applypilot.Candidate{
		ID: "c1", Name: "张三", Title: "后端工程师",
		Skills:     []string{"Go", "PostgreSQL", "Redis", "Kafka"},
		ResumeText: "熟悉 Go 与 PostgreSQL，使用 Redis 做缓存，Kafka 做消息队列。",
		Preferences: applypilot.Prefs{
			TargetRoles: []string{"后端", "Go"}, Locations: []string{"北京"}, MinSalary: 300000, MinScore: 0.6,
		},
	}
	ap := applypilot.New(applypilot.Deps{
		Registry: reg,
		Browser:  applypilot.StubBrowser{},
		Strategy: applypilot.Strategy{Threshold: 0.6, AutoSubmit: autoSubmit},
		Repo:     repo,
		Log:      testLogger{},
	})
	return NewApplyPilotRunner(ApplyPilotRunnerDeps{
		AutoPilot: ap,
		Candidate: cand,
		Query:     applypilot.Query{Keywords: "Go 后端"},
		Log:       testLogger{},
	})
}

// TestApplyPilotRunner_HistoryReadFailureDowngradesToNeedsHuman 那份快照读不出来时，本轮一条都不自动投。
//
// 钉的是「重复投递」这条不可逆的后果：去重与上限说的都是「我们已经对这家投过什么」，
// 那份知识没了还照旧自动投，就是对同一个雇主发第二份申请——收不回来。
func TestApplyPilotRunner_HistoryReadFailureDowngradesToNeedsHuman(t *testing.T) {
	inner := NewMemRepo()
	cause := errors.New("投递记录整表读不出来：no such table")
	runner := wfHistoryHarness(t, &badHistoryRepo{MemRepo: inner, cause: cause}, true)

	status, summary := runner.RunWorkflow(context.Background(), wfHistoryApplyWorkflow(), "manual")
	if status != RunOK {
		t.Fatalf("读失败不拦评估，本轮仍应记 ok（降级由摘要与记录说），实得 %s：%s", status, summary)
	}
	rows, _ := inner.ListApplications() // 直读内层 MemRepo，绕开那枚坏掉的覆盖实现
	if len(rows) != 1 {
		t.Fatalf("本轮应产出 1 条记录，实得 %d", len(rows))
	}
	if rows[0].Status != applypilot.AppNeedsHuman {
		t.Fatalf("快照读不出来时不许自动投递，应转人工，实得 %s（备注：%s）", rows[0].Status, rows[0].Notes)
	}
	if !strings.Contains(rows[0].Notes, "跨轮去重与每家公司上限本轮读不出来") {
		t.Fatalf("记录备注必须点名降级原因：%s", rows[0].Notes)
	}
	if !strings.Contains(summary, "跨轮去重与每家公司上限没生效") || !strings.Contains(summary, "no such table") {
		t.Fatalf("本轮摘要必须点名那份读的病因：%s", summary)
	}
}

// TestApplyPilotRunner_SnapshotDedupeSkipsSettledJob 去重改吃同一份快照后，终态那条照旧不再碰。
//
// 这一条钉的是「快照替代逐条 FindApplication」没把去重弄丢：库里已有一条 applied，
// 本轮就一条都不该再产出——再产一条等于对同一个职位投第二遍。
func TestApplyPilotRunner_SnapshotDedupeSkipsSettledJob(t *testing.T) {
	inner := NewMemRepo()
	if err := inner.SaveApplication(applypilot.Application{
		ID: "app_prev", CandidateID: "c1", JobID: "j1", Status: applypilot.AppApplied, CreatedAt: 1,
	}); err != nil {
		t.Fatalf("SaveApplication: %v", err)
	}
	if err := inner.SaveJob(applypilot.JobPosting{ID: "j1", Company: "A 公司", Title: "Go"}); err != nil {
		t.Fatalf("SaveJob: %v", err)
	}
	runner := wfHistoryHarness(t, inner, true)

	status, summary := runner.RunWorkflow(context.Background(), wfHistoryApplyWorkflow(), "manual")
	if status != RunOK {
		t.Fatalf("应记 ok，实得 %s：%s", status, summary)
	}
	after, _ := inner.ListApplications()
	if len(after) != 1 || after[0].ID != "app_prev" {
		t.Fatalf("已投过的职位不该再产第二条：%+v（summary=%s）", after, summary)
	}
}

// TestBuildApplySummary_NamesHistoryErr 摘要那句点名：读得出来时一个字都不多。
func TestBuildApplySummary_NamesHistoryErr(t *testing.T) {
	apps := []applypilot.Application{{Status: applypilot.AppNeedsHuman}}
	on := buildApplySummary("自动投简历", 3, apps, false, false, 3, nil, "投递记录有条目读不出来", nil)
	for _, want := range []string{"跨轮去重与每家公司上限没生效", "全部转人工", "投递记录有条目读不出来"} {
		if !strings.Contains(on, want) {
			t.Fatalf("summary missing %q: %s", want, on)
		}
	}
	off := buildApplySummary("自动投简历", 3, apps, false, false, 3, nil, "", nil)
	if strings.Contains(off, "跨轮去重") {
		t.Fatalf("那份读得好好的，摘要不许无中生有：%s", off)
	}
}
