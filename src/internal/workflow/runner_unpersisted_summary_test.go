package workflow

// 本轮「投递记录没写进库」的那几条必须走到人眼前（口径②：降级要点名，摘要不许装着什么都没发生）。
//
// 生产后果：RunRound 交回的那一份记录是四档计数的唯一来源，写库失败的那几条已被引擎摘掉。
// 于是执行记录上写着「抓取 1 / 投递 0」，读起来像「这一轮什么都没发生」，
// 而实际是雇主那边可能真收到了申请、库里一条都没有。摘要必须另说一句它们存在。

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
)

// breakSaveRepo 只把「投递记录写库」这一条改坏，其余读写照走那份内存仓储。
type breakSaveRepo struct{ applypilot.Repo }

func (b breakSaveRepo) SaveApplication(a applypilot.Application) error {
	return errors.New("ap_applications 写不进去：disk I/O error")
}

// TestBuildApplySummary_NamesUnpersistedRows 落不进库的那几条要单独成一句，且带记录 id 与病因。
func TestBuildApplySummary_NamesUnpersistedRows(t *testing.T) {
	apps := []applypilot.Application{{Status: applypilot.AppApplied}}
	out := buildApplySummary("自动投简历", 2, apps, false, false, 0, nil, "",
		[]string{"app_x（applied）：ap_applications 写不进去：database is locked"})
	if !strings.Contains(out, "本轮结果没写进库") {
		t.Fatalf("这一档整段没出现：%s", out)
	}
	for _, want := range []string{"app_x", "database is locked", "applied"} {
		if !strings.Contains(out, want) {
			t.Fatalf("摘要要点名 %q（是哪一条、本来什么状态、为什么没落库）：%s", want, out)
		}
	}
	// 它刻意排在四档计数之后：那几档没把这条算进去，先数完再补一句才是诚实的读法。
	i := strings.Index(out, "投递")
	j := strings.Index(out, "本轮结果没写进库")
	if i < 0 || j < 0 || i > j {
		t.Fatalf("这一句必须排在计数之后（counts=%d clause=%d）：%s", i, j, out)
	}
}

// TestBuildApplySummary_CleanRoundAddsNoUnpersistedClause 全都落进库时不许凭空冒出一句「没写进库」。
func TestBuildApplySummary_CleanRoundAddsNoUnpersistedClause(t *testing.T) {
	out := buildApplySummary("自动投简历", 1,
		[]applypilot.Application{{Status: applypilot.AppApplied}}, false, false, 0, nil, "", nil)
	if strings.Contains(out, "没写进库") {
		t.Fatalf("这一轮一条都落进了库，摘要却报了这一档：%s", out)
	}
}

// TestApplyPilotRunner_SummaryCarriesUnpersistedRows 整链那一格：仓储写不进去 → AutoPilot 状态 →
// 本轮摘要。少了最后那根线，引擎里那句 Warnf 只落在日志文件里（本 app 无人值守，日志没有读者），
// 用户在「执行历史」里读到的仍是一句什么都没说出来的「投递 0 条」。
func TestApplyPilotRunner_SummaryCarriesUnpersistedRows(t *testing.T) {
	reg := applypilot.NewRegistry()
	reg.Register(applypilot.NewAdapter("board", func(context.Context, applypilot.Query) ([]applypilot.JobPosting, error) {
		return []applypilot.JobPosting{{ID: "j1", Company: "A 公司", Title: "Go 后端", ApplyURL: "https://gh.io/1"}}, nil
	}, nil))
	ap := applypilot.New(applypilot.Deps{
		Registry: reg,
		Browser:  applypilot.StubBrowser{},
		Repo:     breakSaveRepo{NewMemRepo()},
		Log:      testLogger{},
	})
	cand := &applypilot.Candidate{ID: "c1", Name: "张三", ResumePath: "D:/orig.pdf"}
	runner := NewApplyPilotRunner(ApplyPilotRunnerDeps{AutoPilot: ap, Candidate: cand, Log: testLogger{}})
	wf := &Workflow{Name: "自动投简历", Graph: WorkflowGraph{
		Nodes: []GraphNode{{ID: "n_match", Type: NodeMatch, Name: "匹配评分"}},
	}}
	status, summary := runner.RunWorkflow(context.Background(), wf, "manual")
	if status != RunOK {
		t.Fatalf("整链应跑通（写库失败是本轮的一笔账，不是这一轮跑不动），实得 status=%s；summary=%s", status, summary)
	}
	if !strings.Contains(summary, "本轮结果没写进库") || !strings.Contains(summary, "disk I/O error") {
		t.Fatalf("写库失败那条必须由状态带进本轮摘要：%s", summary)
	}
	// 「投递 0」这句不许单独成立：那几条被摘出计数了，摘要必须同时说出它们去了哪里。
	if strings.Contains(summary, "投递 0") && !strings.Contains(summary, "本轮结果没写进库") {
		t.Fatalf("摘要把这一档算成了「什么都没发生」：%s", summary)
	}
}
