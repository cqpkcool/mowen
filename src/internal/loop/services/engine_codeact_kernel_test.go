package services_test

import (
	"strings"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/dao/impl"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/nodes"
	"github.com/mowen/mowen-go/src/internal/loop/services"
)

// codeActLS 按脚本产出「一段代码」，并记录每次 ModelStep 实收的 userText。
type codeActLS struct {
	stubCompact
	given   []string
	prompts []string
}

func (s *codeActLS) ModelStep(userText string) (*model.ChatResponse, error) {
	s.prompts = append(s.prompts, userText)
	i := len(s.prompts) - 1
	out := ""
	if i < len(s.given) {
		out = s.given[i]
	}
	return &model.ChatResponse{Content: out, FinishReason: "stop"}, nil
}
func (s *codeActLS) ToolStep([]model.ToolCall) (bool, string, error) { return false, "", nil }
func (s *codeActLS) SessionID() string                               { return "codeact-engine" }
func (s *codeActLS) Close()                                          {}

// TestEngineRunsCodeActCanvasWithRealKernel 把两半缝起来测：nodes 包测过「repl 节点连跑两段代码」，
// services 包测过「branch 按 attempts 选边」，但**引擎驱动真内核进程跨轮回环**此前没有任何测试覆盖。
//
// 脚本刻意设计成只有「内核真的常驻」才可能通过：
// 第 1 轮代码先定义 seed、再引用不存在的名（报错，但 seed 已经进命名空间）；
// 第 2 轮只用 seed——若内核每轮重开（或超时被杀），这里必然 ReferenceError，永远到不了 => 42。
func TestEngineRunsCodeActCanvasWithRealKernel(t *testing.T) {
	if !engineKernelUsable(t) {
		t.Skip("本机无可用的 node 内核")
	}
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()
	db.SetMaxOpenConns(4)

	wid := "w-codeact"
	now := time.Now().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		wid, "codeact", "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
		t.Fatal(err)
	}
	if err := loopdao.SeedAgentLoopOfType(db, wid, loopdao.LoopTypeCodeAct, loopdao.WorkerConfig{}); err != nil {
		t.Fatal(err)
	}
	g, n, e, r, rn := loopdao.NewSqliteLoopDaos(db)
	_, ns, _, err := loopdao.ListLoopGraph(db, wid)
	if err != nil {
		t.Fatal(err)
	}
	replID := ""
	for _, nd := range ns {
		if nd.Type == loopdao.LoopNodeRepl {
			replID = nd.ID
		}
	}
	if replID == "" {
		t.Fatal("codeact 模板没有 repl 节点")
	}

	ls := &codeActLS{given: []string{
		"```js\nvar seed = 21;\nseed + noSuchName\n```",
		"```js\nseed * 2\n```",
	}}
	eng := services.NewEngine(services.Deps{
		Agent:    &fakeAgentLoop{ls: ls},
		Workers:  &fakeWorkers{w: &daosvc.Worker{ID: wid, Name: "t", Mode: "assistant", ModelConfig: "{}"}},
		Sessions: &fakeSessions{},
		Loops:    g, Nodes: n, Edges: e, Runs: r, NodeRuns: rn,
	}, services.DefaultParams())

	run, err := eng.RunForWorker(wid, "算出 42", "", services.RunOptions{})
	if err != nil {
		t.Fatalf("RunForWorker 出错：%v", err)
	}
	if run.Status != loopdao.LoopStatusDone {
		t.Fatalf("期望 done，实际 %s / %s", run.Status, run.ErrorMsg)
	}

	runs, err := rn.ListByRun(run.ID)
	if err != nil {
		t.Fatalf("ListByRun 出错：%v", err)
	}
	var obs []string
	for _, nr := range runs {
		if nr.NodeID == replID {
			obs = append(obs, nr.Output)
		}
	}
	if len(obs) != 2 {
		t.Fatalf("repl 节点应执行两轮，实际 %d 轮（观察=%v）", len(obs), obs)
	}
	if !strings.Contains(obs[0], "异常") || !strings.Contains(obs[0], "noSuchName") {
		t.Fatalf("首轮观察应含异常，实际 %q", obs[0])
	}
	if !strings.Contains(obs[1], "=> 42") {
		t.Fatalf("第二轮必须靠上一轮的 seed 才算内核常驻，实际 %q", obs[1])
	}

	// 回环的输入侧：修复轮模型必须看到上一轮的异常，否则「针对异常修复」无从谈起。
	if len(ls.prompts) != 2 {
		t.Fatalf("模型应被调用两次，实际 %d", len(ls.prompts))
	}
	if !strings.Contains(ls.prompts[1], "noSuchName") {
		t.Fatalf("第二轮生成应收到异常观察，实际 %q", ls.prompts[1])
	}
	if strings.Contains(ls.prompts[0], "=> 42") {
		t.Fatalf("第一轮不该看到尚未发生的观察")
	}
}

// engineKernelUsable 起一次真内核做 round-trip；本机没有可用解释器时返回 false（用例跳过）。
func engineKernelUsable(t *testing.T) bool {
	t.Helper()
	ks := nodes.NewKernelState()
	defer ks.CloseAll()
	k, _, err := ks.Acquire("probe", nodes.KernelNode, nil)
	if err != nil {
		return false
	}
	res, err := k.Exec("1+1", nodes.DefaultKernelTimeoutMs)
	return err == nil && res.OK && res.Value == "2"
}
