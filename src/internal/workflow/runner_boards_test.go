package workflow

// 第 15 轮（B 族）在 runner 侧的那一半：招聘源那一格的三句话必须各长各的。
//
// 用户看到的那句摘要住在这里，而不是 applypilot：引擎只交出哨兵与病因，「去哪儿改、这一轮跑没跑」
// 是画布层的说法。四条判据钉的是同一族旧病——「文件在但接不上」被说成「没配」，
// 于是用户去覆盖那份还能救的原文；以及接上一部分时那个「抓取 N」没人说得出分母。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
)

// boardsRoundRunner 造一台只接了「每轮现读招聘源」的 runner：档案给一份可用的，
// 让判定一路走到招聘源那一格（档案那格的三态在第 14 轮已有判据）。
func boardsRoundRunner(t *testing.T, path string, client *http.Client) *ApplyPilotRunner {
	t.Helper()
	ap := applypilot.New(applypilot.Deps{
		Boards:   applypilot.NewBoardSource(func() string { return path }, client),
		Registry: applypilot.BuildRegistry(nil, client), // 装配期那份是空的：现读必须盖过它
		Repo:     NewMemRepo(),
		Strategy: applypilot.DefaultStrategy(),
	})
	src := &roundSource{cand: &applypilot.Candidate{ID: "c1", Name: "probe", Email: "p@example.com"}}
	return NewApplyPilotRunner(ApplyPilotRunnerDeps{AutoPilot: ap, Candidates: src.get, Log: testLogger{}})
}

// ghJobsStub 一块只会回一条职位的假 Greenhouse 看板（任意路径都照回）。
func ghJobsStub(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jobs":[{"id":7001,"title":"Go Engineer","company_name":"C",` +
			`"location":{"name":"Remote"},"absolute_url":"https://job-boards.greenhouse.io/acme/jobs/7001"}]}`))
	}))
}

func writeBoardsAt(t *testing.T, dir, body string) string {
	t.Helper()
	p := filepath.Join(dir, "boards.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatalf("写看板夹具失败：%v", err)
	}
	return p
}

// TestRunApply_BoardsThreeSentencesAreDistinct 三态各一句话，且互不串门。
func TestRunApply_BoardsThreeSentencesAreDistinct(t *testing.T) {
	dir := t.TempDir()

	// ① 文件不在 = 真的没配：指路去「招聘源」节点窗配一条，而不是让人去修一份不存在的文件。
	status, summary := boardsRoundRunner(t, filepath.Join(dir, "boards.json"), http.DefaultClient).
		RunWorkflow(context.Background(), applyWf(), "auto")
	if status != RunSkipped {
		t.Fatalf("没配招聘源要跳过，实得 %s", status)
	}
	if !strings.Contains(summary, "未配置招聘源") || !strings.Contains(summary, "boards.json") {
		t.Errorf("「没配」那句要点名文件：%q", summary)
	}
	if strings.Contains(summary, "不能用") {
		t.Errorf("没配不许说成「不能用」（那会把人指去修一份不存在的文件）：%q", summary)
	}

	// ② 文件在、读不出来 = 必须说得出是哪一份坏了，并指回那扇窗。
	p := writeBoardsAt(t, dir, `[{"type":`)
	_, summary = boardsRoundRunner(t, p, http.DefaultClient).RunWorkflow(context.Background(), applyWf(), "auto")
	if !strings.Contains(summary, "招聘源不能用") || !strings.Contains(summary, "读不出来") {
		t.Errorf("坏读要点名病因：%q", summary)
	}
	if strings.Contains(summary, "未配置招聘源") {
		t.Errorf("「在但读不出来」不许说成「没配」（用户会去覆盖那份还能救的原文）：%q", summary)
	}
	if !strings.Contains(summary, "招聘源」") {
		t.Errorf("要说上去哪儿改：%q", summary)
	}

	// ③ 写了 N 条、一条都不认得：既不是没配，也不是读不出来，是「接不上」。
	p = writeBoardsAt(t, dir, `[{"type":"workday","token":"x"}]`)
	_, summary = boardsRoundRunner(t, p, http.DefaultClient).RunWorkflow(context.Background(), applyWf(), "auto")
	if !strings.Contains(summary, "1 条没一条接上") || !strings.Contains(summary, "类型不认识") {
		t.Errorf("全接不上要逐条点名：%q", summary)
	}
	if strings.Contains(summary, "未配置招聘源") {
		t.Errorf("明明配过一条，不许说成没配：%q", summary)
	}
}

// TestRunApply_PartialBoardsIssueNamesTheDenominator 接上一部分时本轮照跑，
// 但摘要必须说出「抓取 N」不是全部源的结果。
func TestRunApply_PartialBoardsIssueNamesTheDenominator(t *testing.T) {
	srv := ghJobsStub(t)
	defer srv.Close()
	dir := t.TempDir()
	p := writeBoardsAt(t, dir, `[{"type":"greenhouse","token":"acme","base_url":"`+srv.URL+`/acme","limit":5},`+
		`{"type":"workday","token":"x"}]`)

	status, summary := boardsRoundRunner(t, p, srv.Client()).RunWorkflow(context.Background(), applyWf(), "auto")
	if status != RunOK {
		t.Fatalf("接上一条就该跑，实得 %s / %q", status, summary)
	}
	if !strings.Contains(summary, "抓取 1") {
		t.Errorf("摘要该带上真抓到的条数：%q", summary)
	}
	if !strings.Contains(summary, "另有 1 条招聘源") || !strings.Contains(summary, "第 2 条") {
		t.Errorf("没接上的那条必须进摘要（否则「抓取 1」读起来像只配了一家）：%q", summary)
	}

	// 全接上时那一句整段消失，不留「另有 0 条」。
	p = writeBoardsAt(t, dir, `[{"type":"greenhouse","token":"acme","base_url":"`+srv.URL+`/acme","limit":5}]`)
	_, summary = boardsRoundRunner(t, p, srv.Client()).RunWorkflow(context.Background(), applyWf(), "auto")
	if strings.Contains(summary, "另有 ") {
		t.Errorf("没有坏源就不该出现那句：%q", summary)
	}
}

// TestApplySourcesNote_Wording 摘要那句的形状：空 → 整段消失；两条 → 逐条带上并修正分母。
func TestApplySourcesNote_Wording(t *testing.T) {
	if got := applySourcesNote(nil); got != "" {
		t.Errorf("没坏源要回空串，实得 %q", got)
	}
	got := applySourcesNote([]string{"第 1 条：类型不认识（workday）", "第 3 条：没写看板标识（token）"})
	for _, want := range []string{"另有 2 条", "第 1 条", "第 3 条", "不是全部源的结果"} {
		if !strings.Contains(got, want) {
			t.Errorf("那句缺 %q：%q", want, got)
		}
	}
}
