package handler

// queueNotes 是审核队列备注的唯一出口：库里那份决策理由 + 只在读侧存在的「列病因」（口径②）。
//
// 生产后果：match_score 那一列读不出来时，回包里的 score 是 0。审核的人看到 0 分会读成
// 「这条匹配得最差」，直接拒掉——而实际是我们没读出来。病因必须在同一格备注里说清。
// 只在出回包时并进去、不落库：那一列下次读还是坏的，落库就会每轮重复追加同一条病因。

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

// TestQueueNotes 三种形状：没病因原样交出、有病因且备注为空只留病因、有病因且备注非空把病因括在后面。
func TestQueueNotes(t *testing.T) {
	cause := "评分快照读不出来：unexpected end of JSON input（分数显示为 0，不代表它真是 0 分）"

	if got := queueNotes(applypilot.Application{Notes: "分数够高，进入待审"}); got != "分数够高，进入待审" {
		t.Fatalf("没有病因时备注要原样交出，实得 %q", got)
	}
	if got := queueNotes(applypilot.Application{ColumnErrs: []string{cause}}); got != cause {
		t.Fatalf("备注为空时整条就是病因，实得 %q", got)
	}
	merged := queueNotes(applypilot.Application{Notes: "已投递", ColumnErrs: []string{cause, "第二条病因"}})
	if !strings.HasPrefix(merged, "已投递（") || !strings.Contains(merged, cause) || !strings.Contains(merged, "第二条病因") {
		t.Fatalf("原备注要留着、病因括在后面，实得 %q", merged)
	}
	// 多条病因之间的分隔不能和病因自己正文里的标点混成一句。
	if strings.Count(merged, "；") != 1 {
		t.Fatalf("两条病因之间只有一个分隔，实得 %q", merged)
	}
}

// TestQueueNotesBlankNotes 只有空白正文的备注按「没有备注」处理：
// 否则队列里会出现一条「（病因）」，前面空着，看着像被谁删过。
func TestQueueNotesBlankNotes(t *testing.T) {
	cause := "评分快照读不出来：boom"
	if got := queueNotes(applypilot.Application{Notes: "   ", ColumnErrs: []string{cause}}); got != cause {
		t.Fatalf("空白备注不该留下括号，实得 %q", got)
	}
}

// TestWorkflowHandler_QueueRowCarriesScoreCause 那一根线本身：队列接口的 notes 必须走 queueNotes。
//
// 只测 helper 不够——两处出回包的地方（列表页与审核动作的返回）漏掉任何一处，页面上就还是
// 一个孤零零的 0 分，读起来像「这条匹配得最差」，人会直接拒掉本该重跑的一条。
func TestWorkflowHandler_QueueRowCarriesScoreCause(t *testing.T) {
	cause := "评分快照读不出来：unexpected end of JSON input（分数显示为 0，不代表它真是 0 分）"
	repo := workflow.NewMemRepo()
	if err := repo.SaveApplication(applypilot.Application{
		ID:          "pend",
		CandidateID: "c1",
		JobID:       "j1",
		Status:      applypilot.AppPending,
		Notes:       "分数够高，进入待审",
		ColumnErrs:  []string{cause},
	}); err != nil {
		t.Fatalf("SaveApplication: %v", err)
	}
	ap := applypilot.New(applypilot.Deps{Repo: repo, Browser: applypilot.StubBrowser{}})
	srv := wfTestServer(t, ap)

	d := wfData(t, wfCall(t, srv, "GET", "/api/ai/workflows/applications", 200))
	apps, _ := d["applications"].([]any)
	if len(apps) != 1 {
		t.Fatalf("队列应回这一条，实得 %v", apps)
	}
	row, _ := apps[0].(map[string]any)
	notes, _ := row["notes"].(string)
	if !strings.Contains(notes, "分数够高，进入待审") || !strings.Contains(notes, cause) {
		t.Fatalf("回包备注要同时留着决策理由并点名读侧病因，实得 %q", notes)
	}
	// 分数读数的确是 0——正因如此那句病因必须同行：只看到 0 分的人会做出和看到病因的人不同的决定。
	if score, _ := row["score"].(float64); score != 0 {
		t.Fatalf("夹具的分数读数应为 0，实得 %v", row["score"])
	}
}

// TestWorkflowHandler_SkipRowCarriesScoreCause 第二处出回包的地方（审核动作的返回值）同样要走 queueNotes：
// 人点完「跳过」看到的那一条，也必须带着「0 分是我们没读出来」那句。
func TestWorkflowHandler_SkipRowCarriesScoreCause(t *testing.T) {
	cause := "评分快照读不出来：unexpected end of JSON input（分数显示为 0，不代表它真是 0 分）"
	repo := workflow.NewMemRepo()
	if err := repo.SaveApplication(applypilot.Application{
		ID:          "app1",
		CandidateID: "c1",
		JobID:       "j1",
		Status:      applypilot.AppPending,
		ColumnErrs:  []string{cause},
	}); err != nil {
		t.Fatalf("SaveApplication: %v", err)
	}
	ap := applypilot.New(applypilot.Deps{Repo: repo, Browser: applypilot.StubBrowser{}, Strategy: applypilot.DefaultStrategy()})
	srv := wfTestServer(t, ap)

	got := wfData(t, wfCall(t, srv, "POST", "/api/ai/workflows/applications/app1/skip", 200))
	notes, _ := got["notes"].(string)
	if !strings.Contains(notes, cause) {
		t.Fatalf("审核动作的回包备注要点名病因，实得 %q", notes)
	}
}
