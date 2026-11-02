package workflow

// 简历定制这一步的「画布说了算」护栏（2026-11-01 #9 批次）。
//
// 为什么要单独一本：定制会花 token，而「这一轮到底花不花」只由画布上有没有 wf_tailor 决定。
// 装配了模型 ≠ 用户要定制。这条判据若没人钉着，将来任何人把 wantsTailor 改成「有模型就定制」
// 都会安静地替用户花钱，而且摘要里凭空多出一行「定制 0」让人以为跑失败了。

import (
	"context"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
)

// tailorTestRunner 造一份真能跑完一轮的投递 runner：一条 JD、桩浏览器、不装配 LLM。
// 缺省装配（LLM=nil）正好用来验「画布没画定制节点时摘要整段不提定制」。
func tailorTestRunner(t *testing.T) *ApplyPilotRunner {
	t.Helper()
	reg := applypilot.NewRegistry()
	reg.Register(applypilot.NewAdapter("board", func(context.Context, applypilot.Query) ([]applypilot.JobPosting, error) {
		return []applypilot.JobPosting{{
			ID:             "j1",
			Company:        "A 公司",
			Title:          "高级 Go 后端工程师",
			Location:       "北京",
			Description:    "招聘高级 Go 后端工程师，要求精通 Go 与 PostgreSQL，熟悉 Redis 与 Kafka，有分布式经验；北京远程均可。",
			RequiredSkills: []string{"Go", "PostgreSQL"},
			SalaryMin:      350000,
			ApplyURL:       "https://greenhouse.io/a/1",
		}}, nil
	}, nil))
	ap := applypilot.New(applypilot.Deps{
		Registry: reg,
		Browser:  applypilot.StubBrowser{},
		Strategy: applypilot.Strategy{Threshold: 0.6},
		Repo:     NewMemRepo(),
		LLM:      nil,
		Log:      testLogger{},
	})
	return NewApplyPilotRunner(ApplyPilotRunnerDeps{
		AutoPilot: ap,
		Candidate: &applypilot.Candidate{
			ID:         "c1",
			Name:       "张三",
			Title:      "后端工程师",
			Skills:     []string{"Go", "PostgreSQL", "Redis", "Kafka"},
			ResumeText: "熟悉 Go 与 PostgreSQL，使用 Redis 做缓存，Kafka 做消息队列；有分布式系统经验。",
			Preferences: applypilot.Prefs{
				TargetRoles: []string{"后端", "Go"},
				Locations:   []string{"北京", "远程"},
				MinSalary:   300000,
				MinScore:    0.6,
			},
		},
		Query: applypilot.Query{Keywords: "Go 后端"},
		Log:   testLogger{},
	})
}

// tailorWorkflow 画一张投递画布；withTailor 决定是否画上 wf_tailor 那一格。
func tailorWorkflow(withTailor bool) *Workflow {
	nodes := []GraphNode{{ID: "n_start", Type: NodeStart, Name: "开始"}, {ID: "n_match", Type: NodeMatch, Name: "匹配评分"}}
	if withTailor {
		nodes = append(nodes, GraphNode{ID: "n_tailor", Type: NodeTailor, Name: "定制简历"})
	}
	nodes = append(nodes, GraphNode{ID: "n_end", Type: NodeEnd, Name: "结束"})
	return &Workflow{Name: "自动投简历", Graph: WorkflowGraph{Nodes: nodes}}
}

// TestWantsTailorReadsCanvas 只认画布上的 wf_tailor，不认「装没装模型」。
func TestWantsTailorReadsCanvas(t *testing.T) {
	if wantsTailor(tailorWorkflow(false)) {
		t.Fatalf("画布上没有 wf_tailor 却判成要定制")
	}
	if !wantsTailor(tailorWorkflow(true)) {
		t.Fatalf("画布上有 wf_tailor 却没判出来")
	}
}

// TestApplyPilotRunner_SummaryMentionsTailorOnlyWhenCanvasAsks 端到端一份：
// 没画定制节点的画布，摘要里不许出现「定制」二字（哪怕引擎本身能定制）。
func TestApplyPilotRunner_SummaryMentionsTailorOnlyWhenCanvasAsks(t *testing.T) {
	runner := tailorTestRunner(t)
	status, summary := runner.RunWorkflow(context.Background(), tailorWorkflow(false), "manual")
	if status != RunOK {
		t.Fatalf("应跑成功，实得 %s；summary=%s", status, summary)
	}
	if strings.Contains(summary, "定制") {
		t.Fatalf("画布没画 wf_tailor，摘要却提了定制（等于替用户宣告花了一份 token）：%s", summary)
	}
	// 画上定制节点后必须提，且这一轮一条都没定制成功时要老实报 0，不许整段消失。
	status2, summary2 := runner.RunWorkflow(context.Background(), tailorWorkflow(true), "manual")
	if status2 != RunOK {
		t.Fatalf("带定制节点的画布也应跑成功，实得 %s；summary=%s", status2, summary2)
	}
	if !strings.Contains(summary2, "定制 0") {
		t.Fatalf("画了定制这一步就要看得见它成了几条（这里是一条都没成）：%s", summary2)
	}
	// 没接模型时点名原因，否则「定制 0」会被读成「定制全失败」。
	if !strings.Contains(summary2, "未接入模型") {
		t.Fatalf("未装配模型时摘要必须点名原因：%s", summary2)
	}
}

// TestBuildApplySummaryCountsThisRoundOnly 计数吃本轮产出的 Application，不吃跨轮累计读数。
func TestBuildApplySummaryCountsThisRoundOnly(t *testing.T) {
	apps := []applypilot.Application{
		{Status: applypilot.AppApplied, ResumeVersion: "rv1"},
		{Status: applypilot.AppPending},
		{Status: applypilot.AppNeedsHuman},
		{Status: applypilot.AppRejected},
	}
	out := buildApplySummary("自动投简历", 9, apps, true, true, 9, nil, "", nil)
	for _, want := range []string{"抓取 9", "投递 1", "人工 2", "跳过 1", "本轮新决策 4", "定制 1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("摘要缺少读数 %q：%s", want, out)
		}
	}
	if strings.Contains(out, "未接入模型") {
		t.Fatalf("已装配模型却报未接入：%s", out)
	}
	// 抓取数没超过闸门时不许出现「一条没碰」那句（那是无中生有的降级）。
	if strings.Contains(out, "一条没碰") {
		t.Fatalf("抓取 9 / 闸门 9 不该报未评估：%s", out)
	}
	// tailor=false 时整段不提定制，也不提「未接入模型」。
	off := buildApplySummary("自动投简历", 9, apps, false, false, 0, nil, "", nil)
	if strings.Contains(off, "定制") {
		t.Fatalf("这一轮没定制却提了定制：%s", off)
	}
}

// TestBuildApplySummary_NamesUntouchedJobs 闸门挡住了一部分抓取时，摘要必须点名「其余几条一条没碰」。
//
// 不点名的读法差得很远：「抓取 25 / 本轮新决策 3」看着像 25 条里只有 3 条匹配得上，
// 实际是我们自己按档案 max_per_round 只看了高分前 3 条——剩下的连评分都没进过。
func TestBuildApplySummary_NamesUntouchedJobs(t *testing.T) {
	apps := []applypilot.Application{
		{Status: applypilot.AppPending},
		{Status: applypilot.AppPending},
		{Status: applypilot.AppNeedsHuman},
	}
	out := buildApplySummary("自动投简历", 25, apps, false, false, 3, nil, "", nil)
	for _, want := range []string{"抓取 25", "本轮新决策 3", "只评估高分前 3 条", "其余 22 条一条没碰", "max_per_round"} {
		if !strings.Contains(out, want) {
			t.Fatalf("摘要缺少闸门读数 %q：%s", want, out)
		}
	}
}
