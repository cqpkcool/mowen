package applypilot

// 第 15 轮（B 族）判据：招聘源 boards.json 的三态读法、逐条点名、以及「每轮现读」这根承重线。
//
// 钉住的四件事（每件都对应一处过去会骗人的读数）：
//   1) 文件不在 / 文件在但读不出来 / 写了 N 条但一条都不认得——三句话必须各不相同；
//   2) 坏行照原样交出并逐条点名，因为「丢掉」等于让用户去改一条他看不见的配置；
//   3) 接上一部分时本轮照跑，但那几条坏的必须留得下名字（BoardsRead.Issues）；
//   4) 界面上保存完看板，下一轮不重启就要真的抓到（装配期快照是这一族的旧病根）。

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ghStub 起一块假 Greenhouse 看板：n 条职位，每条都带投递入口。
// 抓取器读的是 base_url + "/jobs?content=true"，所以任意路径一律照回。
func ghStub(t *testing.T, n int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("fail") != "" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		var items []string
		for i := 0; i < n; i++ {
			items = append(items, `{"id":`+string(rune('1'+i))+`,"title":"Go Engineer","company_name":"C",`+
				`"location":{"name":"Remote"},"absolute_url":"https://job-boards.greenhouse.io/acme/jobs/1"}`)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jobs":[` + strings.Join(items, ",") + `]}`))
	}))
}

// boardsFile 往临时数据根里写一份 boards.json（body 为空 = 不写，模拟「文件不在」）。
func boardsFile(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "boards.json")
	if body == "" {
		return p
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatalf("写夹具失败：%v", err)
	}
	return p
}

// TestLoadBoards_KeepsUnusableRowsForTheUI 认不出的那条**不会被丢掉**：界面要能把它画出来并点名，
// 而 BuildRegistry 仍然不注册它（注册了就成了「有源」，抓不到东西反而更像坏掉）。
func TestLoadBoards_KeepsUnusableRowsForTheUI(t *testing.T) {
	srv := ghStub(t, 1)
	defer srv.Close()
	p := boardsFile(t, `[{"type":"Greenhouse","token":" acme ","base_url":"`+srv.URL+`/acme"},`+
		`{"type":"workday","token":"x"},{"type":"lever","token":" "}]`)
	specs, err := LoadBoards(p)
	if err != nil {
		t.Fatalf("读清单不该报错：%v", err)
	}
	if len(specs) != 3 {
		t.Fatalf("三条都该原样交出（坏的那两条要给界面点名），实得 %d", len(specs))
	}
	if specs[0].Type != "greenhouse" || specs[0].Token != "acme" {
		t.Fatalf("归一化没做（type 转小写、token 去空白）：%+v", specs[0])
	}
	issues := BoardIssues(specs)
	if len(issues) != 2 {
		t.Fatalf("该点名两条，实得 %d：%v", len(issues), issues)
	}
	if !strings.Contains(issues[0], "第 2 条") || !strings.Contains(issues[0], "类型不认识") {
		t.Errorf("第 2 条的病因没点到行序或没点名类型：%q", issues[0])
	}
	if !strings.Contains(issues[1], "第 3 条") || !strings.Contains(issues[1], "没写看板标识") {
		t.Errorf("第 3 条的病因不对：%q", issues[1])
	}
	if len(UsableBoards(specs)) != 1 {
		t.Errorf("能用的是 1 条：%+v", UsableBoards(specs))
	}
	// 至少接上一条 → 本轮不跳过（病因走 Issues 那一路，不是 Cause）。
	if block := BoardsBlock(specs); block != "" {
		t.Errorf("接上一条就不该拦整轮：%q", block)
	}
	reg := BuildRegistry(specs, srv.Client())
	// 只有那一条好看的被抓（坏的两条若被注册成空实现，这里会被 hasFetch 判成「有源」而静默回空）。
	jobs, err := reg.AutoApplying(context.Background(), nil, Query{})
	if err != nil || len(jobs) != 1 {
		t.Fatalf("该只按那一条好看的抓到 1 条：n=%d err=%v", len(jobs), err)
	}
}

// TestBoardsBlock_AllUnusableNamesEveryRow 全接不上时那一句要带上条数与逐条原因（口径②）。
func TestBoardsBlock_AllUnusableNamesEveryRow(t *testing.T) {
	specs := []BoardSpec{{Type: "workday", Token: "a"}, {Type: "greenhouse"}}
	block := BoardsBlock(specs)
	if block == "" {
		t.Fatal("两条都接不上必须拦整轮")
	}
	for _, want := range []string{"2 条没一条接上", "第 1 条", "第 2 条", "没写看板标识"} {
		if !strings.Contains(block, want) {
			t.Errorf("那句病因里缺 %q：%q", want, block)
		}
	}
	// 空清单不是「全接不上」——那是真的没配，交给 ErrNoSources 那句去点名文件本身。
	if got := BoardsBlock(nil); got != "" {
		t.Errorf("空清单该回空串（让 ErrNoSources 点名文件），实得 %q", got)
	}
}

// TestNewBoardSource_ThreeStates 现读闭包的三态：不在 / 读不出来 / 写了但全不认识。
func TestNewBoardSource_ThreeStates(t *testing.T) {
	srv := ghStub(t, 1)
	defer srv.Close()

	absent := boardsFile(t, "")
	srcAbsent := NewBoardSource(func() string { return absent }, srv.Client())
	rd := srcAbsent()
	if rd.Cause != "" || rd.Registry == nil {
		t.Fatalf("文件不在=真的没配（无病因 + 空注册表），实得 %+v", rd)
	}
	if _, err := rd.Registry.AutoApplying(context.Background(), nil, Query{}); !errors.Is(err, ErrNoSources) {
		t.Fatalf("没配时应回 ErrNoSources 那句点名文件，实得 %v", err)
	}

	corrupt := boardsFile(t, `{"jobs":`) // 是文件、但不是清单的形状
	rd = NewBoardSource(func() string { return corrupt }, srv.Client())()
	if !strings.Contains(rd.Cause, "读不出来") || !strings.Contains(rd.Cause, "解析 boards.json 失败") {
		t.Fatalf("坏文件必须点名「读不出来 + 原文错误」，实得 %q", rd.Cause)
	}
	if strings.Contains(rd.Cause, "未配置任何招聘源") {
		t.Errorf("坏读不许被说成没配：%q", rd.Cause)
	}

	allBad := boardsFile(t, `[{"type":"workday","token":"x"}]`)
	rd = NewBoardSource(func() string { return allBad }, srv.Client())()
	if !strings.Contains(rd.Cause, "1 条没一条接上") {
		t.Fatalf("写了但全不认识要点名条数与原因，实得 %q", rd.Cause)
	}

	good := boardsFile(t, `[{"type":"greenhouse","token":"acme","base_url":"`+srv.URL+`/acme","limit":5}]`)
	rd = NewBoardSource(func() string { return good }, srv.Client())()
	if rd.Cause != "" {
		t.Fatalf("好看板不该有病因：%q", rd.Cause)
	}
	jobs, err := rd.Registry.AutoApplying(context.Background(), nil, Query{})
	if err != nil || len(jobs) != 1 {
		t.Fatalf("现读的那一份要真抓到 1 条，实得 %d err=%v", len(jobs), err)
	}
}

// TestRunRound_BoardsSourceTakesEffectWithoutRestart 承重线：界面上保存看板只改盘，
// 不改装配期那份注册表——不接每轮现读，用户加完看板点「立即运行」照样回「未配置招聘源」。
func TestRunRound_BoardsSourceTakesEffectWithoutRestart(t *testing.T) {
	srv := ghStub(t, 2)
	defer srv.Close()

	dir := t.TempDir()
	p := filepath.Join(dir, "boards.json")
	calls := 0
	src := func() BoardsRead {
		calls++
		return NewBoardSource(func() string { return p }, srv.Client())()
	}
	ap := New(Deps{
		Boards:   src,
		Registry: BuildRegistry(nil, srv.Client()), // 装配期那份是空的：本轮必须靠现读，不靠它
		Browser:  StubBrowser{},
		Strategy: Strategy{Threshold: 0.6},
		Repo:     newMemRepo(),
		Log:      discardLogger{},
	})

	if _, err := ap.Run(context.Background(), sampleCandidate(), Query{}); !errors.Is(err, ErrNoSources) {
		t.Fatalf("盘上还没有文件时该回「未配置」，实得 %v", err)
	}

	// 用户在界面上保存了一条看板（这里直接落盘，等价于 PUT 之后）。
	if err := os.WriteFile(p, []byte(`[{"type":"greenhouse","token":"acme","base_url":"`+srv.URL+`/acme","limit":5}]`), 0o600); err != nil {
		t.Fatalf("写看板夹具失败：%v", err)
	}
	if _, err := ap.Run(context.Background(), sampleCandidate(), Query{}); err != nil {
		t.Fatalf("保存后不重启，这一轮就该抓到：%v", err)
	}
	if st := ap.Status(); st.JobsFetched != 2 {
		t.Fatalf("现读到的那份看板该抓到 2 条，实得 %d", st.JobsFetched)
	}
	if calls < 2 {
		t.Errorf("每轮都要现读一次（两轮至少两次），实得 %d", calls)
	}
}

// TestRunRound_CorruptBoardsIsNotNoSources 坏文件那一轮的错误必须带病因、且不带「未配置」那句。
// runner 靠 errors.Is(ErrBoardsConfig) 把它翻成「去招聘源节点窗看这句」，而不是「去配一份」。
func TestRunRound_CorruptBoardsIsNotNoSources(t *testing.T) {
	p := boardsFile(t, `[{"type":`)
	ap := New(Deps{
		Boards:   NewBoardSource(func() string { return p }, http.DefaultClient),
		Browser:  StubBrowser{},
		Strategy: Strategy{Threshold: 0.6},
		Repo:     newMemRepo(),
	})
	_, err := ap.Run(context.Background(), sampleCandidate(), Query{})
	if !errors.Is(err, ErrBoardsConfig) {
		t.Fatalf("该回 ErrBoardsConfig 哨兵，实得 %v", err)
	}
	if !strings.Contains(err.Error(), "读不出来") || strings.Contains(err.Error(), "未配置任何招聘源") {
		t.Errorf("那句必须是病因而不是「没配」：%q", err.Error())
	}
	if st := ap.Status(); st.Running {
		t.Errorf("拦在闸门前的这一轮不该把状态留在 running")
	}
}

// TestRunRound_NoRegistrySaysNoSourcesNotBadConfig 「压根没有源」这一支（注册表与现读闭包都没接上）
// 说的是「没配」那一句，不许混进「配置不能用」。两句各指各的路径：前者让用户去「招聘源」节点窗里那张表加一行，
// 后者让用户去改那份已经存在、却一条都接不上的文件。把它们并成一句，用户就会去修一份不存在的文件。
func TestRunRound_NoRegistrySaysNoSourcesNotBadConfig(t *testing.T) {
	ap := New(Deps{
		Browser:  StubBrowser{},
		Strategy: Strategy{Threshold: 0.6},
		Repo:     newMemRepo(),
	})
	_, err := ap.Run(context.Background(), sampleCandidate(), Query{})
	if !errors.Is(err, ErrNoSources) {
		t.Fatalf("没注册表也没现读闭包时该回「未配置」，实得 %v", err)
	}
	if errors.Is(err, ErrBoardsConfig) {
		t.Errorf("这一支不是「文件在却接不上」，别把它说成配置不能用：%q", err.Error())
	}
}

// TestRunRound_PartialIssuesLandInStatus 接上一部分：本轮照跑，坏的那几条要留进状态供摘要点名。
func TestRunRound_PartialIssuesLandInStatus(t *testing.T) {
	srv := ghStub(t, 1)
	defer srv.Close()
	p := boardsFile(t, `[{"type":"greenhouse","token":"acme","base_url":"`+srv.URL+`/acme","limit":5},{"type":"workday","token":"x"}]`)
	ap := New(Deps{
		Boards:   NewBoardSource(func() string { return p }, srv.Client()),
		Browser:  StubBrowser{},
		Strategy: Strategy{Threshold: 0.6},
		Repo:     newMemRepo(),
	})
	if _, err := ap.Run(context.Background(), sampleCandidate(), Query{}); err != nil {
		t.Fatalf("接上一条就不该拦整轮：%v", err)
	}
	st := ap.Status()
	if st.JobsFetched != 1 {
		t.Fatalf("该抓到 1 条，实得 %d", st.JobsFetched)
	}
	if len(st.SourcesIssues) != 1 || !strings.Contains(st.SourcesIssues[0], "第 2 条") {
		t.Fatalf("坏掉的那条要进状态给摘要点名，实得 %v", st.SourcesIssues)
	}
}

// TestProbeBoard_NamesTheStepThatFailed 试抓出口：条数、坏类型、站点 5xx 三种结果各说各话。
func TestProbeBoard_NamesTheStepThatFailed(t *testing.T) {
	srv := ghStub(t, 3)
	defer srv.Close()

	n, err := ProbeBoard(context.Background(), BoardSpec{Type: "greenhouse", Token: "acme", BaseURL: srv.URL + "/acme", Limit: 10}, srv.Client())
	if err != nil || n != 3 {
		t.Fatalf("好看板该回 3 条，实得 n=%d err=%v", n, err)
	}

	n, err = ProbeBoard(context.Background(), BoardSpec{Type: "workday", Token: "x"}, srv.Client())
	if err == nil || !strings.Contains(err.Error(), "类型不认识") || n != 0 {
		t.Fatalf("不认识的类型要当场点名，实得 n=%d err=%v", n, err)
	}

	n, err = ProbeBoard(context.Background(), BoardSpec{Type: "greenhouse", Token: "acme", BaseURL: srv.URL + "/acme?fail=1", Limit: 10}, srv.Client())
	if err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("站点侧 5xx 要把状态码带回来，实得 n=%d err=%v", n, err)
	}
}
