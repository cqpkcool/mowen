package services_test

import (
	"strings"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/dao/impl"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/services"
)

// budgetLS 记录每次 ModelStep 真正收到的 userText，并恒产出工具调用，让 model↔tools 回环一直转到超限。
type budgetLS struct {
	stubCompact
	prompts []string
}

func (s *budgetLS) ModelStep(userText string) (*model.ChatResponse, error) {
	s.prompts = append(s.prompts, userText)
	return &model.ChatResponse{
		Content:   "再查一下",
		ToolCalls: []model.ToolCall{{ID: "c1", Name: "search", Arguments: "{}"}},
	}, nil
}
func (s *budgetLS) ToolStep(calls []model.ToolCall) (bool, string, error) { return false, "", nil }
func (s *budgetLS) SessionID() string                                     { return "sess-budget" }
func (s *budgetLS) Close()                                                {}

// TestBudgetNoticeReachesModel 端到端锁住「剩余预算告知」这条通路：引擎在接近 callLimit 时
// 注入的提示必须真的出现在下一次模型调用的输入里。
//
// 只测 budgetNotice 的纯函数逻辑不够——本项目栽过的正是「上游写好了话，model 节点只在首轮注入
// task，其余轮次没人取走 PendingInject」（见 docs 节点算法评估）。所以断言落在模型实收文本上。
func TestBudgetNoticeReachesModel(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()
	db.SetMaxOpenConns(4)

	wid := "w-budget"
	now := time.Now().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		wid, "test-worker", "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
		t.Fatal(err)
	}
	g, n, e, r, rn := loopdao.NewSqliteLoopDaos(db)
	if err := loopdao.SeedDefaultAgentLoop(db, wid, loopdao.WorkerConfig{}); err != nil {
		t.Fatal(err)
	}

	ls := &budgetLS{}
	eng := services.NewEngine(services.Deps{
		Agent:    &fakeAgentLoop{ls: ls},
		Workers:  &fakeWorkers{w: &daosvc.Worker{ID: wid, Name: "t", Mode: "assistant", ModelConfig: "{}"}},
		Sessions: &fakeSessions{},
		Loops:    g, Nodes: n, Edges: e, Runs: r, NodeRuns: rn,
	}, services.Params{CallLimit: 4, TimeLimitMs: 60000, RunRetention: 20})

	run, err := eng.RunForWorker(wid, "任务", "", services.RunOptions{})
	if err != nil {
		t.Fatalf("RunForWorker: %v", err)
	}
	if run.Status != loopdao.LoopStatusLimit {
		t.Fatalf("应因调用超限终止(limit)，实际=%s err=%s", run.Status, run.ErrorMsg)
	}
	// callLimit=4 → 4 次模型调用；75% 档在第 4 次前触发（前 3 次用量分别 0/25/50%，都不该提示）。
	if len(ls.prompts) != 4 {
		t.Fatalf("模型调用次数应为 4，实际 %d", len(ls.prompts))
	}
	for i := 0; i < 3; i++ {
		if strings.Contains(ls.prompts[i], "预算") {
			t.Fatalf("第 %d 次调用（用量 %d/4）不该出现预算提示", i+1, i)
		}
	}
	last := ls.prompts[3]
	if !strings.Contains(last, "预算") || !strings.Contains(last, "剩 1") {
		t.Fatalf("最后一次调用应收到剩余预算提示（剩 1/4），实收文本：\n%s", last)
	}
}

// TestNoBudgetNoticeWhenUnlimited 验证 callLimit=0（不限调用）时整条注入通路保持静默——
// 长任务把上限设为 0 时，不该有「预算」文案污染上下文。
func TestNoBudgetNoticeWhenUnlimited(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()
	db.SetMaxOpenConns(4)

	wid := "w-nolimit"
	now := time.Now().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		wid, "test-worker", "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
		t.Fatal(err)
	}
	g, n, e, r, rn := loopdao.NewSqliteLoopDaos(db)
	if err := loopdao.SeedDefaultAgentLoop(db, wid, loopdao.WorkerConfig{}); err != nil {
		t.Fatal(err)
	}

	ls := &finalReplyLS{}
	eng := services.NewEngine(services.Deps{
		Agent:    &fakeAgentLoop{ls: ls},
		Workers:  &fakeWorkers{w: &daosvc.Worker{ID: wid, Name: "t", Mode: "assistant", ModelConfig: "{}"}},
		Sessions: &fakeSessions{},
		Loops:    g, Nodes: n, Edges: e, Runs: r, NodeRuns: rn,
	}, services.Params{CallLimit: 0, TimeLimitMs: 60000, RunRetention: 20})

	run, err := eng.RunForWorker(wid, "任务", "", services.RunOptions{})
	if err != nil {
		t.Fatalf("RunForWorker: %v", err)
	}
	if run.Status != loopdao.LoopStatusDone {
		t.Fatalf("该轮应正常结束(done)，实际=%s err=%s", run.Status, run.ErrorMsg)
	}
	for i, p := range ls.prompts {
		if strings.Contains(p, "预算") {
			t.Fatalf("不限调用时第 %d 次调用不应收到预算提示", i+1)
		}
	}
}

// finalReplyLS 首轮产出工具调用、次轮给出纯文本答复（让画布自然走到 end）。
type finalReplyLS struct {
	stubCompact
	prompts []string
	n       int
}

func (s *finalReplyLS) ModelStep(userText string) (*model.ChatResponse, error) {
	s.prompts = append(s.prompts, userText)
	s.n++
	if s.n == 1 {
		return &model.ChatResponse{Content: "查一下", ToolCalls: []model.ToolCall{{ID: "c1", Name: "search", Arguments: "{}"}}}, nil
	}
	return &model.ChatResponse{Content: "最终答案"}, nil
}
func (s *finalReplyLS) ToolStep(calls []model.ToolCall) (bool, string, error) { return false, "", nil }
func (s *finalReplyLS) SessionID() string                                     { return "sess-final" }
func (s *finalReplyLS) Close()                                                {}
