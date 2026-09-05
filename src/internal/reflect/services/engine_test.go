package services

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/memory"
	reflectdao "github.com/mowen/mowen-go/src/internal/reflect/dao"
)

// fakeAgent 测试用假 Agent：v6 模型下「修订」与「判定」都用节点配置（同一 Role），
// 靠 userText 是否含【判定】标记区分——含标记视为质量判定（reflectFn，返回 够好/不够好），
// 否则视为产出（workFn，返回修订后的内容）。
type fakeAgent struct {
	workFn    func(req *agentsvc.AgentRequest) string
	reflectFn func(req *agentsvc.AgentRequest, call int) string
	judgeCall int
}

func (f *fakeAgent) NewLoopSession(req *agentsvc.AgentRequest, _ agentsvc.AgentListener, _ string) (agentsvc.LoopSession, error) {
	return nil, nil
}

func (f *fakeAgent) Run(req *agentsvc.AgentRequest, _ agentsvc.AgentListener) *agentsvc.ChatResult {
	if strings.Contains(req.UserText, judgeMarker) {
		f.judgeCall++
		c := "通过"
		if f.reflectFn != nil {
			c = f.reflectFn(req, f.judgeCall)
		}
		return &agentsvc.ChatResult{SessionID: sidOf(req), Content: c, Success: true, ExitCondition: agentsvc.EXIT_STOP}
	}
	c := "OK"
	if f.workFn != nil {
		c = f.workFn(req)
	}
	return &agentsvc.ChatResult{SessionID: sidOf(req), Content: c, Success: true, ExitCondition: agentsvc.EXIT_STOP}
}

func sidOf(req *agentsvc.AgentRequest) string {
	if req.Session != nil {
		return req.Session.ID
	}
	return ""
}

// testEnv 测试环境：临时库 + 真实 reflect DAO + 假 Agent。
type testEnv struct {
	eng     *Engine
	fa      *fakeAgent
	graphs  reflectdao.GraphDao
	nodes   reflectdao.NodeDao
	edges   reflectdao.EdgeDao
	runs    reflectdao.RunDao
	nodeRuns reflectdao.NodeRunDao
	rf      reflectdao.ReflectionDao
	workerID string
	cleanup func()
}

func setup(t *testing.T) *testEnv {
	t.Helper()
	tmp, err := os.MkdirTemp("", "reflect-test")
	if err != nil {
		t.Fatal(err)
	}
	factory, err := dao.NewFactory(filepath.Join(tmp, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	fa := &fakeAgent{}
	memStore := memory.NewMemoryStore(factory.Conversations, factory.Sessions)
	g, n, e, r, nr, rf := reflectdao.NewSqliteReflectDaos(factory.DB())
	eng := NewEngine(Deps{
		Agent:    fa,
		Memory:   memStore,
		Sessions: factory.Sessions,
		Workers:  factory.Workers,
		Config:   nil,
		Graphs:   g, Nodes: n, Edges: e, Runs: r, NodeRuns: nr, Reflections: rf,
	}, DefaultParams())

	w := &daosvc.Worker{Name: "host", Role: "worker", Mode: "assistant", ModelConfig: "{}", WorkingDir: tmp}
	created, err := factory.Workers.Create(w)
	if err != nil {
		t.Fatal(err)
	}
	return &testEnv{eng: eng, fa: fa, graphs: g, nodes: n, edges: e, runs: r, nodeRuns: nr, rf: rf,
		workerID: created.ID, cleanup: func() { _ = factory.Close(); _ = os.RemoveAll(tmp) }}
}

func (e *testEnv) mkGraph(t *testing.T, mode string) *reflectdao.Graph {
	g := &reflectdao.Graph{WorkerID: e.workerID, Name: "g", Mode: mode, Status: reflectdao.GraphStatusIdle}
	created, err := e.graphs.Create(g)
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func (e *testEnv) mkNode(t *testing.T, gid, typ, task string, enableReflect bool, reflectRole string) *reflectdao.Node {
	n := &reflectdao.Node{GraphID: gid, Type: typ, TaskDesc: task, EnableReflect: enableReflect, ReflectRole: reflectRole}
	created, err := e.nodes.Create(n)
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func (e *testEnv) mkEdge(t *testing.T, gid, from, to string) {
	ed := &reflectdao.Edge{GraphID: gid, FromNode: from, ToNode: to}
	if _, err := e.edges.Create(ed); err != nil {
		t.Fatal(err)
	}
}

// mkEdgeSeq 建一条带显式序号的连线（R-4：连线序号决定分支的执行顺序）。
func (e *testEnv) mkEdgeSeq(t *testing.T, gid, from, to string, seq int) {
	ed := &reflectdao.Edge{GraphID: gid, FromNode: from, ToNode: to, Seq: seq}
	if _, err := e.edges.Create(ed); err != nil {
		t.Fatal(err)
	}
}

// ----------------------------------------------------------- v6 规则回归（R-25/R-30/R-22/A-36/E5）

func boolPtr(b bool) *bool { return &b }

// R-25 判定用语 v6：结论为「够好 / 不够好」，且按第一行取结论。
// judgePrompt 要求编号三段式输出，结论行与分数行不得被误当成「待改进点」——
// 因为 R-25 以「有没有具体待改进点」为准，误收会把每一轮都裁成不够好。
func TestParseJudgmentV6Vocabulary(t *testing.T) {
	cases := []struct {
		name    string
		text    string
		wantOK  bool
		wantSay *bool // 模型声称的结论
		wantRes bool  // Resolve() 冲突裁决后的最终结果
		wantIss int
	}{
		{"结论够好", "够好\n分数：95", true, boolPtr(true), true, 0},
		{"结论不够好有改进点", "不够好\n- 少了边界处理\n分数：60", true, boolPtr(false), false, 1},
		{"三段式够好", "1. 结论：够好\n2. 待改进点：无\n3. 分数：95", true, boolPtr(true), true, 0},
		{"三段式不够好", "1. 结论：不够好\n2. 待改进点：\n- 逻辑漏洞\n- 遗漏分支\n3. 分数：55", true, boolPtr(false), false, 2},
		{"冲突-够好但有改进点", "够好\n- 还有小瑕疵", true, boolPtr(true), false, 1},
		{"冲突-不够好但无改进点", "不够好\n分数：40", true, boolPtr(false), true, 0},
		{"无法解析", "输出格式异常，没有结论", false, nil, false, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			j := ParseJudgment(c.text, 3)
			if j.OK != c.wantOK {
				t.Fatalf("OK 期望 %v 实际 %v（text=%q）", c.wantOK, j.OK, c.text)
			}
			if c.wantSay != nil {
				if j.StatedPass == nil || *j.StatedPass != *c.wantSay {
					t.Fatalf("声称结论不符（text=%q）: %+v", c.text, j.StatedPass)
				}
			}
			if got := j.Resolve(); got != c.wantRes {
				t.Fatalf("R-25 裁决期望 %v 实际 %v（text=%q issues=%v）", c.wantRes, got, c.text, j.Issues)
			}
			if len(j.Issues) != c.wantIss {
				t.Fatalf("待改进点条数期望 %d 实际 %d（text=%q issues=%v）", c.wantIss, len(j.Issues), c.text, j.Issues)
			}
		})
	}
}

// R-4/R-30/R-32：分叉的分支按连线序号升序串行执行，聊天回复取「最后跑完」的结束节点。
func TestBranchOrderBySeq(t *testing.T) {
	env := setup(t)
	defer env.cleanup()
	var order []string
	env.fa.reflectFn = func(req *agentsvc.AgentRequest, call int) string { return "够好" }
	env.fa.workFn = func(req *agentsvc.AgentRequest) string {
		switch {
		case strings.Contains(req.UserText, "END1"):
			order = append(order, "E1")
			return "out-END1"
		case strings.Contains(req.UserText, "END2"):
			order = append(order, "E2")
			return "out-END2"
		}
		return "V0"
	}

	g := env.mkGraph(t, reflectdao.GraphModeStrict)
	s := env.mkNode(t, g.ID, reflectdao.NodeTypeStart, "START", false, "")
	m := env.mkNode(t, g.ID, reflectdao.NodeTypeMiddle, "MIDDLE", false, "")
	e1 := env.mkNode(t, g.ID, reflectdao.NodeTypeEnd, "END1", true, "checker")
	e2 := env.mkNode(t, g.ID, reflectdao.NodeTypeEnd, "END2", true, "checker")
	env.mkEdge(t, g.ID, s.ID, m.ID)
	env.mkEdgeSeq(t, g.ID, m.ID, e1.ID, 1)
	env.mkEdgeSeq(t, g.ID, m.ID, e2.ID, 2)

	run, err := env.eng.Execute(ExecuteOptions{WorkerID: env.workerID, GraphID: g.ID, Task: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != reflectdao.GraphStatusDone {
		t.Fatalf("期望 done，实际 %s", run.Status)
	}
	if len(order) != 2 || order[0] != "E1" || order[1] != "E2" {
		t.Fatalf("分支应按连线序号升序执行，期望 [E1 E2] 实际 %v", order)
	}
	if run.LastOutput != "out-END2" {
		t.Fatalf("R-32 应取最后跑完的结束节点输出，期望 out-END2 实际 %q", run.LastOutput)
	}
}

// R-22/A-5：N=3 的最坏路径为「v0→修订①→判定不够好→修订②→判定不够好→修订③→带病交付」，
// 即修订 3 轮、判定 3 次，初稿只产 1 次。
func TestMaxRevisionRoundsA5(t *testing.T) {
	env := setup(t)
	defer env.cleanup()
	reviseCalls, judgeCalls := 0, 0
	env.fa.reflectFn = func(req *agentsvc.AgentRequest, call int) string {
		judgeCalls++
		return "不够好\n- 一直有问题"
	}
	env.fa.workFn = func(req *agentsvc.AgentRequest) string {
		if strings.Contains(req.UserText, "MIDDLE") {
			reviseCalls++
			return "revised-" + itoa(reviseCalls)
		}
		return "V0" // 开始节点产出初稿
	}

	g := env.mkGraph(t, reflectdao.GraphModeStrict)
	s := env.mkNode(t, g.ID, reflectdao.NodeTypeStart, "START", false, "")
	m := env.mkNode(t, g.ID, reflectdao.NodeTypeMiddle, "MIDDLE", true, "reflector")
	m.MaxReviews = 3
	if _, err := env.nodes.Update(m); err != nil {
		t.Fatal(err)
	}
	en := env.mkNode(t, g.ID, reflectdao.NodeTypeEnd, "END", false, "")
	env.mkEdge(t, g.ID, s.ID, m.ID)
	env.mkEdge(t, g.ID, m.ID, en.ID)

	run, err := env.eng.Execute(ExecuteOptions{WorkerID: env.workerID, GraphID: g.ID, Task: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if reviseCalls != 3 {
		t.Fatalf("A-5 应修订 3 轮，实际 %d", reviseCalls)
	}
	if judgeCalls != 3 {
		t.Fatalf("A-5 每轮修订后判定一次，应判定 3 次，实际 %d", judgeCalls)
	}
	if run.Status != reflectdao.GraphStatusDone {
		t.Fatalf("用尽不算失败（X-2），应 done，实际 %s", run.Status)
	}
	if !run.MarkerBad {
		t.Fatal("用尽应打带病交付标记")
	}
	nrs, _ := env.nodeRuns.ListByRun(run.ID)
	for _, nr := range nrs {
		if nr.NodeID == m.ID {
			if nr.Status != reflectdao.NodeRunExhausted {
				t.Fatalf("中间节点应 exhausted，实际 %s", nr.Status)
			}
			if nr.Round != 3 {
				t.Fatalf("中间节点应停在第 3 轮，实际 %d", nr.Round)
			}
			if nr.Output != "revised-3" {
				t.Fatalf("带病交付应带上最后一轮的修订结果，实际 %q", nr.Output)
			}
		}
	}
}

// A-36：节点配为「不反思」时不修订、不切换人设，当前答案原样传下游，且不产生带病标记。
func TestNoReflectPassThroughA36(t *testing.T) {
	env := setup(t)
	defer env.cleanup()
	agentCalls := 0
	env.fa.workFn = func(req *agentsvc.AgentRequest) string {
		agentCalls++
		return "V0"
	}

	g := env.mkGraph(t, reflectdao.GraphModeStrict)
	s := env.mkNode(t, g.ID, reflectdao.NodeTypeStart, "START", false, "")
	m := env.mkNode(t, g.ID, reflectdao.NodeTypeMiddle, "MIDDLE", false, "")
	en := env.mkNode(t, g.ID, reflectdao.NodeTypeEnd, "END", false, "")
	env.mkEdge(t, g.ID, s.ID, m.ID)
	env.mkEdge(t, g.ID, m.ID, en.ID)

	run, err := env.eng.Execute(ExecuteOptions{WorkerID: env.workerID, GraphID: g.ID, Task: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if agentCalls != 1 {
		t.Fatalf("不反思节点不应发起模型调用（仅开始节点产初稿 1 次），实际 %d", agentCalls)
	}
	if run.LastOutput != "V0" {
		t.Fatalf("答案应原样透传到结束节点，期望 V0 实际 %q", run.LastOutput)
	}
	if run.MarkerBad {
		t.Fatal("不反思节点不应产生带病标记")
	}
	nrs, _ := env.nodeRuns.ListByRun(run.ID)
	if len(nrs) != 3 {
		t.Fatalf("应留下 3 个节点运行记录，实际 %d", len(nrs))
	}
	for _, nr := range nrs {
		if nr.Status != reflectdao.NodeRunPassed {
			t.Fatalf("节点 %s 应 passed，实际 %s", nr.NodeID, nr.Status)
		}
		if nr.Output != "V0" {
			t.Fatalf("节点 %s 应透传 V0，实际 %q", nr.NodeID, nr.Output)
		}
	}
}

// R-36/E5/A-37：节点反思用尽且配为「整图停止并报错」→ 整图用尽停止，
// 产物与记录保留，并标出是哪一站用尽（不是故障，与出错停止区分）。
func TestExhaustStopRecordsStationE5(t *testing.T) {
	env := setup(t)
	defer env.cleanup()
	env.fa.reflectFn = func(req *agentsvc.AgentRequest, call int) string { return "不够好\n- 一直有问题" }

	g := env.mkGraph(t, reflectdao.GraphModeStrict)
	s := env.mkNode(t, g.ID, reflectdao.NodeTypeStart, "START", false, "")
	m := env.mkNode(t, g.ID, reflectdao.NodeTypeMiddle, "MIDDLE-关键审查", true, "reflector")
	m.MaxReviews = 1
	m.ExhaustAction = "stop" // P-7 可选例外：用尽即停
	if _, err := env.nodes.Update(m); err != nil {
		t.Fatal(err)
	}
	en := env.mkNode(t, g.ID, reflectdao.NodeTypeEnd, "END", false, "")
	env.mkEdge(t, g.ID, s.ID, m.ID)
	env.mkEdge(t, g.ID, m.ID, en.ID)

	run, err := env.eng.Execute(ExecuteOptions{WorkerID: env.workerID, GraphID: g.ID, Task: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != reflectdao.GraphStatusExhausted {
		t.Fatalf("应整图用尽停止，实际 %s", run.Status)
	}
	if run.Status == reflectdao.GraphStatusError {
		t.Fatal("用尽停止 ≠ 出错停止（A-37）")
	}
	if !contains(run.ErrorMsg, "MIDDLE-关键审查") {
		t.Fatalf("应标出是哪一站用尽，实际 ErrorMsg=%q", run.ErrorMsg)
	}
	// 用尽站点之后的下游节点不再执行。
	nrs, _ := env.nodeRuns.ListByRun(run.ID)
	for _, nr := range nrs {
		if nr.NodeID == en.ID {
			t.Fatal("用尽即停后不应再执行下游结束节点")
		}
	}
	// 摘要（R-62）应能说出用尽站点。
	sm, err := env.eng.Summarize(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(sm.Summary, "用尽") {
		t.Fatalf("摘要应如实说明用尽，实际 %q", sm.Summary)
	}
}

// ----------------------------------------------------------- 用例

// 线性两节点（均不反思）→ 一次过，运行 done。
func TestExecuteLinearPass(t *testing.T) {
	env := setup(t)
	defer env.cleanup()
	g := env.mkGraph(t, reflectdao.GraphModeStrict)
	s := env.mkNode(t, g.ID, reflectdao.NodeTypeStart, "start", false, "")
	en := env.mkNode(t, g.ID, reflectdao.NodeTypeEnd, "end", false, "")
	env.mkEdge(t, g.ID, s.ID, en.ID)

	run, err := env.eng.Execute(ExecuteOptions{WorkerID: env.workerID, GraphID: g.ID, Task: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != reflectdao.GraphStatusDone {
		t.Fatalf("期望 done，实际 %s", run.Status)
	}
	nrs, _ := env.nodeRuns.ListByRun(run.ID)
	if len(nrs) != 2 {
		t.Fatalf("期望 2 个节点运行，实际 %d", len(nrs))
	}
	for _, nr := range nrs {
		if nr.Status != reflectdao.NodeRunPassed {
			t.Fatalf("节点 %s 状态应为 passed，实际 %s", nr.NodeID, nr.Status)
		}
	}
	if run.MarkerBad {
		t.Fatalf("不应带病交付")
	}
}

// 中间节点反思失败→修复→再审视通过，下游继续。
func TestReflectFailFixPass(t *testing.T) {
	env := setup(t)
	defer env.cleanup()
	env.fa.reflectFn = func(req *agentsvc.AgentRequest, call int) string {
		if call == 1 {
			return "不通过\n- 问题A：少了校验"
		}
		return "通过\n分数：90"
	}
	env.fa.workFn = func(req *agentsvc.AgentRequest) string { return "已修复" }

	g := env.mkGraph(t, reflectdao.GraphModeStrict)
	s := env.mkNode(t, g.ID, reflectdao.NodeTypeStart, "start", false, "")
	m := env.mkNode(t, g.ID, reflectdao.NodeTypeMiddle, "middle", true, "reflector")
	en := env.mkNode(t, g.ID, reflectdao.NodeTypeEnd, "end", false, "")
	env.mkEdge(t, g.ID, s.ID, m.ID)
	env.mkEdge(t, g.ID, m.ID, en.ID)

	run, err := env.eng.Execute(ExecuteOptions{WorkerID: env.workerID, GraphID: g.ID, Task: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != reflectdao.GraphStatusDone {
		t.Fatalf("期望 done，实际 %s", run.Status)
	}
	nrs, _ := env.nodeRuns.ListByRun(run.ID)
	var mid *reflectdao.NodeRun
	for _, nr := range nrs {
		if nr.NodeID == m.ID {
			mid = nr
		}
	}
	if mid == nil {
		t.Fatal("未找到中间节点运行")
	}
	if mid.Status != reflectdao.NodeRunPassed {
		t.Fatalf("中间节点应最终通过，实际 %s", mid.Status)
	}
	if mid.Round != 2 {
		t.Fatalf("中间节点应审视 2 轮，实际 %d", mid.Round)
	}
}

// 反思用尽（始终不通过）→ 带病交付（X-2），整图仍走完。
func TestReflectExhausted(t *testing.T) {
	env := setup(t)
	defer env.cleanup()
	env.fa.reflectFn = func(req *agentsvc.AgentRequest, call int) string {
		return "不通过\n- 一直有问题"
	}
	g := env.mkGraph(t, reflectdao.GraphModeStrict)
	s := env.mkNode(t, g.ID, reflectdao.NodeTypeStart, "start", false, "")
	m := env.mkNode(t, g.ID, reflectdao.NodeTypeMiddle, "middle", true, "reflector")
	m.MaxReviews = 2 // P-1 默认 3，这里压到 2 加快
	env.nodes.Update(m)
	en := env.mkNode(t, g.ID, reflectdao.NodeTypeEnd, "end", false, "")
	env.mkEdge(t, g.ID, s.ID, m.ID)
	env.mkEdge(t, g.ID, m.ID, en.ID)

	run, err := env.eng.Execute(ExecuteOptions{WorkerID: env.workerID, GraphID: g.ID, Task: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != reflectdao.GraphStatusDone {
		t.Fatalf("用尽不算失败，应 done，实际 %s", run.Status)
	}
	if !run.MarkerBad {
		t.Fatalf("用尽应打带病交付标记")
	}
	nrs, _ := env.nodeRuns.ListByRun(run.ID)
	var mid *reflectdao.NodeRun
	for _, nr := range nrs {
		if nr.NodeID == m.ID {
			mid = nr
		}
	}
	if mid == nil || mid.Status != reflectdao.NodeRunExhausted {
		t.Fatalf("中间节点应为 exhausted，实际 %+v", mid)
	}
}

// 反思输出无法解析且无可重试 → E2，整图 error（X-3 如实上报）。
func TestParseFailE2(t *testing.T) {
	env := setup(t)
	defer env.cleanup()
	env.eng.params.ParseRetry = 0 // 关闭重试，一次解析失败即 E2
	env.fa.reflectFn = func(req *agentsvc.AgentRequest, call int) string {
		return "输出格式异常，无法识别结论"
	}
	g := env.mkGraph(t, reflectdao.GraphModeStrict)
	s := env.mkNode(t, g.ID, reflectdao.NodeTypeStart, "start", false, "")
	m := env.mkNode(t, g.ID, reflectdao.NodeTypeMiddle, "middle", true, "reflector")
	env.nodes.Update(m)
	en := env.mkNode(t, g.ID, reflectdao.NodeTypeEnd, "end", false, "")
	env.mkEdge(t, g.ID, s.ID, m.ID)
	env.mkEdge(t, g.ID, m.ID, en.ID)

	run, err := env.eng.Execute(ExecuteOptions{WorkerID: env.workerID, GraphID: g.ID, Task: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != reflectdao.GraphStatusError {
		t.Fatalf("解析失败应 error，实际 %s", run.Status)
	}
}

// R-25 冲突裁决：结论「通过」但列出了问题 → 视为不通过，进入修复。
func TestR25Conflict(t *testing.T) {
	env := setup(t)
	defer env.cleanup()
	env.fa.reflectFn = func(req *agentsvc.AgentRequest, call int) string {
		if call == 1 {
			return "通过\n- 这里有点小瑕疵" // 结论通过但带了问题 → 冲突，判不通过
		}
		return "通过" // 第二轮无问题 → 真通过
	}
	g := env.mkGraph(t, reflectdao.GraphModeStrict)
	s := env.mkNode(t, g.ID, reflectdao.NodeTypeStart, "start", false, "")
	m := env.mkNode(t, g.ID, reflectdao.NodeTypeMiddle, "middle", true, "reflector")
	env.nodes.Update(m)
	en := env.mkNode(t, g.ID, reflectdao.NodeTypeEnd, "end", false, "")
	env.mkEdge(t, g.ID, s.ID, m.ID)
	env.mkEdge(t, g.ID, m.ID, en.ID)

	run, err := env.eng.Execute(ExecuteOptions{WorkerID: env.workerID, GraphID: g.ID, Task: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != reflectdao.GraphStatusDone {
		t.Fatalf("期望 done，实际 %s", run.Status)
	}
	nrs, _ := env.nodeRuns.ListByRun(run.ID)
	var mid *reflectdao.NodeRun
	for _, nr := range nrs {
		if nr.NodeID == m.ID {
			mid = nr
		}
	}
	if mid == nil || mid.Status != reflectdao.NodeRunPassed || mid.Round != 2 {
		ns, _ := env.nodes.ListByGraph(g.ID)
		es, _ := env.edges.ListByGraph(g.ID)
		t.Logf("R25 debug: run.status=%s run.id=%s middle.ID=%q nrs=%d nodes=%d edges=%d starts=%d",
			run.Status, run.ID, m.ID, len(nrs), len(ns), len(es), len(startNodes(buildModel(g, ns, es))))
		for _, nr := range nrs {
			t.Logf("  nr nodeID=%q status=%s round=%d", nr.NodeID, nr.Status, nr.Round)
		}
		t.Fatalf("冲突应触发修复并第 2 轮通过，实际 %+v", mid)
	}
}

// 调用上限（E6）→ 运行 limit，打超限标记。
func TestCallLimit(t *testing.T) {
	env := setup(t)
	defer env.cleanup()
	env.eng.params.CallLimit = 2 // 仅允许 2 次模型调用
	env.fa.reflectFn = func(req *agentsvc.AgentRequest, call int) string {
		return "不通过\n- 问题" // 永不通过，刷次数
	}
	g := env.mkGraph(t, reflectdao.GraphModeStrict)
	s := env.mkNode(t, g.ID, reflectdao.NodeTypeStart, "start", false, "")
	m := env.mkNode(t, g.ID, reflectdao.NodeTypeMiddle, "middle", true, "reflector")
	env.nodes.Update(m)
	en := env.mkNode(t, g.ID, reflectdao.NodeTypeEnd, "end", false, "")
	env.mkEdge(t, g.ID, s.ID, m.ID)
	env.mkEdge(t, g.ID, m.ID, en.ID)

	run, err := env.eng.Execute(ExecuteOptions{WorkerID: env.workerID, GraphID: g.ID, Task: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != reflectdao.GraphStatusLimit {
		t.Fatalf("超调用上限应 limit，实际 %s", run.Status)
	}
	if !run.MarkerLimit {
		t.Fatalf("应打超限标记")
	}
}

// R-55 智能生成图草稿：模型返回合法 JSON → 解析为草稿且通过校验。
func TestGenerateDraftOK(t *testing.T) {
	env := setup(t)
	defer env.cleanup()
	env.fa.workFn = func(req *agentsvc.AgentRequest) string {
		return `{"name":"前端反思流","nodes":[` +
			`{"tempId":"n1","type":"start","taskDesc":"实现页面","reflectRole":"实现者","enableReflect":true,"reflectPrompt":"检查逻辑漏洞"},` +
			`{"tempId":"n2","type":"middle","taskDesc":"复审","reflectRole":"严谨复审者","enableReflect":true,"reflectPrompt":"边界情况"},` +
			`{"tempId":"n3","type":"end","taskDesc":"收尾","enableReflect":false}],` +
			`"edges":[{"from":"n1","to":"n2","seq":1},{"from":"n2","to":"n3","seq":1}]}`
	}
	d, err := env.eng.GenerateDraft(env.workerID, "做一个写前端的反思流")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Nodes) != 3 {
		t.Fatalf("期望 3 个节点，实际 %d", len(d.Nodes))
	}
	if !d.Valid {
		t.Fatalf("合法草稿应 valid，violations=%+v", d.Violations)
	}
	if d.Name != "前端反思流" {
		t.Fatalf("草稿名未解析，实际 %q", d.Name)
	}
}

// R-55 生成/解析失败 → 回落确定性模板草稿（至少可落库可运行），不向上抛错。
func TestGenerateDraftFallback(t *testing.T) {
	env := setup(t)
	defer env.cleanup()
	env.fa.workFn = func(req *agentsvc.AgentRequest) string {
		return "模型抽风，输出了一堆乱码，没有 JSON"
	}
	d, err := env.eng.GenerateDraft(env.workerID, "随便")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Nodes) < 2 {
		t.Fatalf("回落模板至少 2 节点，实际 %d", len(d.Nodes))
	}
	if !d.Valid {
		t.Fatalf("回落模板应通过校验，violations=%+v", d.Violations)
	}
}

// ----------------------------------------------------------- 接聊天（R-61/R-62/R-66）

// mkDefaultGraph 造一张「默认 + 启用 + 严格」的图，供聊天自动挂载。
func (e *testEnv) mkDefaultGraph(t *testing.T) *reflectdao.Graph {
	g := &reflectdao.Graph{WorkerID: e.workerID, Name: "默认图", Mode: reflectdao.GraphModeStrict,
		Status: reflectdao.GraphStatusIdle, Enabled: true, IsDefault: true}
	created, err := e.graphs.Create(g)
	if err != nil {
		t.Fatal(err)
	}
	return created
}

// R-61 聊天自动挂载：存在默认图 → DefaultGraphForChat 返回它，ExecuteForChat 挂载并跑完。
func TestChatMountAndSummarize(t *testing.T) {
	env := setup(t)
	defer env.cleanup()
	g := env.mkDefaultGraph(t)
	s := env.mkNode(t, g.ID, reflectdao.NodeTypeStart, "start", false, "")
	m := env.mkNode(t, g.ID, reflectdao.NodeTypeMiddle, "middle", true, "reflector")
	en := env.mkNode(t, g.ID, reflectdao.NodeTypeEnd, "end", false, "")
	env.mkEdge(t, g.ID, s.ID, m.ID)
	env.mkEdge(t, g.ID, m.ID, en.ID)

	// DefaultGraphForChat 应命中默认图。
	dg, err := env.eng.DefaultGraphForChat(env.workerID)
	if err != nil || dg == nil {
		t.Fatalf("应有默认图，err=%v dg=%+v", err, dg)
	}
	if dg.ID != g.ID {
		t.Fatalf("默认图 ID 不符，期望 %s 实际 %s", g.ID, dg.ID)
	}

	// ExecuteForChat 应挂载并走完。
	run, mounted, err := env.eng.ExecuteForChat(env.workerID, "", "hello", make(chan struct{}))
	if err != nil {
		t.Fatal(err)
	}
	if !mounted || run == nil {
		t.Fatalf("应挂载成功，mounted=%v run=%+v", mounted, run)
	}
	if run.Status != reflectdao.GraphStatusDone {
		t.Fatalf("期望 done，实际 %s", run.Status)
	}

	// Summarize（R-62）应聚合 3 站打磨、无负向标记。
	s2, err := env.eng.Summarize(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s2.Passed != 3 {
		t.Fatalf("期望 3 站打磨，实际 passed=%d (skipped=%d exhausted=%d errored=%d)", s2.Passed, s2.Skipped, s2.Exhausted, s2.Errored)
	}
	if s2.Markers["bad"] || s2.Markers["skip"] || s2.Markers["novision"] || s2.Markers["limit"] {
		t.Fatalf("正常跑完不应带负向标记: %+v", s2.Markers)
	}
	if !contains(s2.Summary, "打磨") {
		t.Fatalf("摘要应含『打磨』，实际 %q", s2.Summary)
	}
}

// R-61 退化：无默认图 → ExecuteForChat 返回 mounted=false，调用方走普通对话。
func TestChatMountDegradeNoDefault(t *testing.T) {
	env := setup(t)
	defer env.cleanup()
	// 不造默认图。
	if dg, _ := env.eng.DefaultGraphForChat(env.workerID); dg != nil {
		t.Fatalf("无默认图时 DefaultGraphForChat 应返回 nil，实际 %+v", dg)
	}
	run, mounted, err := env.eng.ExecuteForChat(env.workerID, "", "hello", make(chan struct{}))
	if err != nil {
		t.Fatal(err)
	}
	if mounted || run != nil {
		t.Fatalf("无默认图应退化，mounted=%v run=%+v", mounted, run)
	}
}

// R-66 兜底文案：整图因某节点用尽且配置整图停止 → 摘要如实说明。
func TestBuildSummaryTextExhausted(t *testing.T) {
	run := &reflectdao.Run{Status: reflectdao.GraphStatusExhausted, ErrorMsg: "节点 middle 反思用尽"}
	s := &RunSummary{RunID: "r1", Status: run.Status, Markers: map[string]bool{}}
	got := buildSummaryText(run, s)
	if !contains(got, "反思次数用尽") && !contains(got, "终止") {
		t.Fatalf("R-66 应如实说明用尽终止，实际 %q", got)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// ----------------------------------------------------------- 运行中途动态调跳过（R-80）

// 运行途中、中间节点尚未开始时，人工指定跳过 → 引擎到达该节点按 R-53 直通，
// 产生 skipped 节点运行并打 marker_skip、保留动态指定原因。
func TestDynamicSkipMidRun(t *testing.T) {
	env := setup(t)
	defer env.cleanup()
	g := env.mkGraph(t, reflectdao.GraphModeStrict)
	s := env.mkNode(t, g.ID, reflectdao.NodeTypeStart, "start", false, "")
	m := env.mkNode(t, g.ID, reflectdao.NodeTypeMiddle, "middle", false, "") // 不反思，跑完即过
	en := env.mkNode(t, g.ID, reflectdao.NodeTypeEnd, "end", false, "")
	env.mkEdge(t, g.ID, s.ID, m.ID)
	env.mkEdge(t, g.ID, m.ID, en.ID)

	// 开始节点干活阶段阻塞，给测试留出「运行途中」的窗口。
	blockCh := make(chan struct{})
	env.fa.workFn = func(req *agentsvc.AgentRequest) string {
		if req.UserText == "hello" { // 开始节点 firstInBranch：userText == run.Task
			<-blockCh
		}
		return "OK"
	}

	run, err := env.eng.Submit(ExecuteOptions{WorkerID: env.workerID, GraphID: g.ID, Task: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != reflectdao.GraphStatusRunning {
		t.Fatalf("提交后应 running，实际 %s", run.Status)
	}

	// 运行途中、中间节点尚未开始 → 人工指定跳过。
	if err := env.eng.SkipNode(run.ID, m.ID, "临时不需要"); err != nil {
		t.Fatalf("SkipNode 应成功，实际 %v", err)
	}
	// 应已落库 dynamic_skips。
	upd, _ := env.runs.FindByID(run.ID)
	if upd.DynamicSkips == "" || !contains(upd.DynamicSkips, m.ID) {
		t.Fatalf("dynamic_skips 应记录中间节点，实际 %q", upd.DynamicSkips)
	}
	if !contains(upd.DynamicSkips, "临时不需要") {
		t.Fatalf("dynamic_skips 应保留跳过原因，实际 %q", upd.DynamicSkips)
	}

	close(blockCh) // 放行开始节点，引擎推进到中间节点 → 应被跳过

	// 等待运行收尾。
	deadline := time.Now().Add(3 * time.Second)
	for {
		r2, _ := env.runs.FindByID(run.ID)
		if r2 != nil && r2.Status != reflectdao.GraphStatusRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("运行未在预期时间内收尾")
		}
		time.Sleep(20 * time.Millisecond)
	}

	nrs, _ := env.nodeRuns.ListByRun(run.ID)
	var mid *reflectdao.NodeRun
	for _, nr := range nrs {
		if nr.NodeID == m.ID {
			mid = nr
		}
	}
	if mid == nil {
		t.Fatal("未找到中间节点运行")
	}
	if mid.Status != reflectdao.NodeRunSkipped {
		t.Fatalf("中间节点应 skipped，实际 %s", mid.Status)
	}
	if !mid.MarkerSkip {
		t.Fatalf("应打 marker_skip")
	}
	if mid.SkipReason != "临时不需要" {
		t.Fatalf("跳过原因应保留，实际 %q", mid.SkipReason)
	}
	// 整体仍应正常收尾（不引入第二执行体、不改聊天回复语义）。
	runFinal, _ := env.runs.FindByID(run.ID)
	if runFinal.Status != reflectdao.GraphStatusDone {
		t.Fatalf("运行应 done，实际 %s", runFinal.Status)
	}
}

// 运行途中已开始的节点不可再被跳过（CONFLICT）。
func TestSkipNodeRejectsStartedWhileRunning(t *testing.T) {
	env := setup(t)
	defer env.cleanup()
	g := env.mkGraph(t, reflectdao.GraphModeStrict)
	s := env.mkNode(t, g.ID, reflectdao.NodeTypeStart, "start", false, "")
	m := env.mkNode(t, g.ID, reflectdao.NodeTypeMiddle, "middle", false, "")
	en := env.mkNode(t, g.ID, reflectdao.NodeTypeEnd, "end", false, "")
	env.mkEdge(t, g.ID, s.ID, m.ID)
	env.mkEdge(t, g.ID, m.ID, en.ID)

	// 中间节点干活阶段阻塞，制造「已开始但未结束」的状态。
	blockCh := make(chan struct{})
	env.fa.workFn = func(req *agentsvc.AgentRequest) string {
		if req.UserText == "middle" { // 中间节点非 firstInBranch：userText == node.TaskDesc
			<-blockCh
		}
		return "OK"
	}

	run, err := env.eng.Submit(ExecuteOptions{WorkerID: env.workerID, GraphID: g.ID, Task: "hello"})
	if err != nil {
		t.Fatal(err)
	}

	// 等待中间节点开工（产生 NodeRun 且阻塞）。
	deadline := time.Now().Add(3 * time.Second)
	for {
		nr, _ := env.nodeRuns.FindByRunNode(run.ID, m.ID)
		if nr != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("中间节点未开始")
		}
		time.Sleep(20 * time.Millisecond)
	}

	// 此时中间节点已开始执行 → 跳过应被拒绝（CONFLICT）。
	if err := env.eng.SkipNode(run.ID, m.ID, "x"); err == nil {
		t.Fatal("已开始节点应拒绝跳过")
	} else if common.ErrCode(err) != common.CodeConflict {
		t.Fatalf("已开始节点应返回 CONFLICT，实际 %v", err)
	}

	close(blockCh) // 放行，收尾

	deadline2 := time.Now().Add(3 * time.Second)
	for {
		r2, _ := env.runs.FindByID(run.ID)
		if r2 != nil && r2.Status != reflectdao.GraphStatusRunning {
			break
		}
		if time.Now().After(deadline2) {
			t.Fatalf("运行未在预期时间内收尾")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// SkipNode 守卫：
//   - 已完成 run 的任何跳过都按状态优先拒绝（CONFLICT）；
//   - 运行途中（running）则按节点类型守卫：开始 / 结束节点、非法节点（不属于该 run 的图）均拒绝（BAD_REQUEST）。
func TestSkipNodeGuards(t *testing.T) {
	env := setup(t)
	defer env.cleanup()
	g := env.mkGraph(t, reflectdao.GraphModeStrict)
	s := env.mkNode(t, g.ID, reflectdao.NodeTypeStart, "start", false, "")
	m := env.mkNode(t, g.ID, reflectdao.NodeTypeMiddle, "middle", false, "")
	en := env.mkNode(t, g.ID, reflectdao.NodeTypeEnd, "end", false, "")
	env.mkEdge(t, g.ID, s.ID, m.ID)
	env.mkEdge(t, g.ID, m.ID, en.ID)

	// 先同步跑完（run 进入 done）：任何跳过都按状态优先拒绝（CONFLICT）。
	run, err := env.eng.Execute(ExecuteOptions{WorkerID: env.workerID, GraphID: g.ID, Task: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.eng.SkipNode(run.ID, m.ID, "x"); err == nil {
		t.Fatal("已完成 run 应拒绝跳过")
	} else if common.ErrCode(err) != common.CodeConflict {
		t.Fatalf("已完成 run 应返回 CONFLICT，实际 %v", err)
	}

	// 运行途中（start 阻塞）测节点类型守卫。
	blockCh := make(chan struct{})
	env.fa.workFn = func(req *agentsvc.AgentRequest) string {
		if req.UserText == "hello" { // 开始节点 firstInBranch：userText == run.Task
			<-blockCh
		}
		return "OK"
	}
	run2, err := env.eng.Submit(ExecuteOptions{WorkerID: env.workerID, GraphID: g.ID, Task: "hello"})
	if err != nil {
		t.Fatal(err)
	}

	// 开始节点 → 拒绝（BAD_REQUEST）。
	if err := env.eng.SkipNode(run2.ID, s.ID, "x"); err == nil {
		t.Fatal("开始节点应拒绝跳过")
	} else if common.ErrCode(err) != common.CodeBadRequest {
		t.Fatalf("开始节点应返回 BAD_REQUEST，实际 %v", err)
	}
	// 结束节点 → 拒绝（BAD_REQUEST）。
	if err := env.eng.SkipNode(run2.ID, en.ID, "x"); err == nil {
		t.Fatal("结束节点应拒绝跳过")
	} else if common.ErrCode(err) != common.CodeBadRequest {
		t.Fatalf("结束节点应返回 BAD_REQUEST，实际 %v", err)
	}
	// 非法节点（不存在）→ 拒绝（BAD_REQUEST）。
	if err := env.eng.SkipNode(run2.ID, "no-such-node", "x"); err == nil {
		t.Fatal("非法节点应拒绝跳过")
	} else if common.ErrCode(err) != common.CodeBadRequest {
		t.Fatalf("非法节点应返回 BAD_REQUEST，实际 %v", err)
	}

	close(blockCh)
	deadline := time.Now().Add(3 * time.Second)
	for {
		r2, _ := env.runs.FindByID(run2.ID)
		if r2 != nil && r2.Status != reflectdao.GraphStatusRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("运行未在预期时间内收尾")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

