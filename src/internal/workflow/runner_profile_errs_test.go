package workflow

// 档案的「列病因」必须搭上本轮摘要（口径②：任何降级都要点名原因）。
//
// 生产后果：preferences 那一列读不出来时，本轮的条数闸门是缺省 20，不是用户在档案里配的数，
// 而摘要上一句刚写完「其余 N 条一条没碰：档案 max_per_round」——不补一句病因，那句就是谎话。
// 同理 skills 读不出来时匹配分按「没填技能」算，分数偏低却没有原因，人只会以为「今天职位都不合适」。

import (
	"context"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
)

// TestBuildApplySummary_NamesProfileCauses 病因进摘要，且排在闸门归因之后（后者要被修正）。
func TestBuildApplySummary_NamesProfileCauses(t *testing.T) {
	apps := []applypilot.Application{{Status: applypilot.AppPending}}
	errs := []string{
		"档案 skills 列读不出来：unexpected end of JSON input（本轮按没有技能算重合度，匹配分会偏低）",
		"档案 preferences 列读不出来：cannot unmarshal string（阈值与每轮条数闸门本轮按缺省，条数闸门按缺省 20 条，不是档案里配的 max_per_round）",
	}
	out := buildApplySummary("自动投简历", 25, apps, false, false, 20, errs, "", nil)
	if !strings.Contains(out, "本轮档案读不出来") {
		t.Fatalf("病因段整段没出现：%s", out)
	}
	for _, want := range []string{"skills", "preferences", "缺省 20 条"} {
		if !strings.Contains(out, want) {
			t.Fatalf("摘要要点名 %q：%s", want, out)
		}
	}
	// 顺序是承重的：闸门那句把来源归给「档案 max_per_round」，病因那句才是修正，倒了读者会先信错的。
	i := strings.Index(out, "档案 max_per_round")
	j := strings.Index(out, "本轮档案读不出来")
	if i < 0 || j < 0 || i > j {
		t.Fatalf("病因要排在闸门归因之后：attribution=%d causes=%d summary=%s", i, j, out)
	}
}

// TestBuildApplySummary_CleanProfileAddsNoCause 档案全都读得出来时不许凭空冒出一句降级。
func TestBuildApplySummary_CleanProfileAddsNoCause(t *testing.T) {
	out := buildApplySummary("自动投简历", 5, []applypilot.Application{{Status: applypilot.AppPending}}, false, false, 0, nil, "", nil)
	if strings.Contains(out, "读不出来") {
		t.Fatalf("档案没问题却报病因：%s", out)
	}
}

// TestApplyPilotRunner_SummaryCarriesProfileCauses 整链那一格：档案的病因要从仓储走到
// AutoPilot.Status().ProfileErrs，再走到本轮摘要里。少了最后那根线，四处点名全都只停在库里，
// 用户在执行记录里看到的还是「抓取 1 / 投递 0」这样一句什么都没说出来的话。
func TestApplyPilotRunner_SummaryCarriesProfileCauses(t *testing.T) {
	reg := applypilot.NewRegistry()
	reg.Register(applypilot.NewAdapter("board", func(context.Context, applypilot.Query) ([]applypilot.JobPosting, error) {
		return []applypilot.JobPosting{{ID: "j1", Company: "A 公司", Title: "Go 后端", ApplyURL: "https://gh.io/1"}}, nil
	}, nil))
	cand := &applypilot.Candidate{
		ID:   "c1",
		Name: "张三",
		ColumnErrs: []string{
			"档案 preferences 列读不出来：cannot unmarshal string（条数闸门按缺省 20 条，不是档案里配的 max_per_round）",
		},
	}
	ap := applypilot.New(applypilot.Deps{
		Registry: reg,
		Browser:  applypilot.StubBrowser{},
		Repo:     NewMemRepo(),
		Log:      testLogger{},
	})
	runner := NewApplyPilotRunner(ApplyPilotRunnerDeps{AutoPilot: ap, Candidate: cand, Log: testLogger{}})
	wf := &Workflow{Name: "自动投简历", Graph: WorkflowGraph{
		Nodes: []GraphNode{{ID: "n_match", Type: NodeMatch, Name: "匹配评分"}},
	}}
	status, summary := runner.RunWorkflow(context.Background(), wf, "manual")
	if status != RunOK {
		t.Fatalf("整链应跑通，实得 status=%s；summary=%s", status, summary)
	}
	if !strings.Contains(summary, "本轮档案读不出来") || !strings.Contains(summary, "preferences") {
		t.Fatalf("档案病因必须由状态带进本轮摘要：%s", summary)
	}
}
