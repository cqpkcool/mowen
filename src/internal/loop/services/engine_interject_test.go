package services_test

import (
	"strings"
	"sync"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/dao/impl"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/services"
)

// interjectLS 第一次模型调用后停住，等测试把一句「插话」投进引擎再放行。
// 这样第二次调用的实收文本就是唯一能证明注入通路走通的地方。
type interjectLS struct {
	stubCompact
	mu      sync.Mutex
	prompts []string
	first   chan struct{} //  close 于第一次 ModelStep 记录完成之后
	release chan struct{} //  被测试 close 后第一次调用才返回
}

func (s *interjectLS) ModelStep(userText string) (*model.ChatResponse, error) {
	s.mu.Lock()
	s.prompts = append(s.prompts, userText)
	n := len(s.prompts)
	s.mu.Unlock()
	if n == 1 {
		close(s.first)
		<-s.release
		return &model.ChatResponse{Content: "查一下", ToolCalls: []model.ToolCall{{ID: "c1", Name: "search", Arguments: "{}"}}}, nil
	}
	return &model.ChatResponse{Content: "最终答案"}, nil
}

func (s *interjectLS) ToolStep(calls []model.ToolCall) (bool, string, error) {
	return false, "工具结果：查到 3 条", nil
}
func (s *interjectLS) SessionID() string { return "sess-interject" }
func (s *interjectLS) Close()            {}

func (s *interjectLS) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.prompts)
}

func (s *interjectLS) promptAt(i int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i >= len(s.prompts) {
		return ""
	}
	return s.prompts[i]
}

func newInterjectEngine(t *testing.T, wid string, ls agentsvc.LoopSession) *services.Engine {
	t.Helper()
	ds, err := impl.NewDataStore(t.TempDir() + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ds.Close() })
	db := ds.DB()
	db.SetMaxOpenConns(4)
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
	return services.NewEngine(services.Deps{
		Agent:    &fakeAgentLoop{ls: ls},
		Workers:  &fakeWorkers{w: &daosvc.Worker{ID: wid, Name: "t", Mode: "assistant", ModelConfig: "{}"}},
		Sessions: &fakeSessions{},
		Loops:    g, Nodes: n, Edges: e, Runs: r, NodeRuns: rn,
	}, services.Params{CallLimit: 20, TimeLimitMs: 60000, RunRetention: 20})
}

// TestInterjectReachesNextModelCall 端到端锁住「插话」通路：run 之外投进来的话，
// 必须出现在该 run **下一次**模型调用的实收文本里。
//
// 断言刻意落在模型实收 prompt 上而不是「run 执行成功」：本项目栽过的正是
// 「上游写好了话，model 节点没人取走 PendingInject」（见 TestBudgetNoticeReachesModel 的同款口径）。
// 信箱（runState.pushExternal）与消费点（runGraph 的 model 分支）任一处断掉，这里都会红。
func TestInterjectReachesNextModelCall(t *testing.T) {
	const wid = "w-interject"
	ls := &interjectLS{first: make(chan struct{}), release: make(chan struct{})}
	eng := newInterjectEngine(t, wid, ls)
	key := services.CancelKey(wid, "sess-interject")

	done := make(chan error, 1)
	go func() {
		run, err := eng.RunForWorker(wid, "原任务", "sess-interject", services.RunOptions{CancelKey: key})
		if err != nil {
			done <- err
			return
		}
		if run.Status != loopdao.LoopStatusDone {
			done <- errStatus{run.Status, run.ErrorMsg}
			return
		}
		done <- nil
	}()

	select {
	case <-ls.first:
	case <-time.After(10 * time.Second):
		t.Fatal("前置条件不满足：模型第一次调用从未发生")
	}
	if !eng.Interject(key, "插话：请改用 sqlite") {
		t.Fatal("run 正在飞，Interject 却返回 false：插话被静默丢弃")
	}
	close(ls.release)

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunForWorker: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("run 未在预期内收尾")
	}

	// 先数次数再看内容：第二次的 userText 在没插话时可能是空串，拿「空」当「没调用」
	// 会把两种失效混成一条误导信息。
	if n := ls.count(); n < 2 {
		t.Fatalf("模型只被调用了 %d 次，插话没有下一次生成可落（第一次实收：%q）", n, ls.promptAt(0))
	}
	second := ls.promptAt(1)
	if !strings.Contains(second, "插话：请改用 sqlite") {
		t.Fatalf("插话没有到达第二次模型调用，实收文本：%q", second)
	}
	// 顺序证明：第一次调用发生在投递之前，绝不可能已经带着这句话。
	if strings.Contains(ls.promptAt(0), "插话：请改用 sqlite") {
		t.Fatal("第一次调用就带着插话：说明注入不是「下一次生成」，通路时序是假的")
	}
}

type errStatus struct {
	status string
	msg    string
}

func (e errStatus) Error() string { return "run 未正常收尾 status=" + e.status + " err=" + e.msg }

// TestInterjectRefusesWhenNoLiveRun 没有在飞 run 时 Interject 必须返回 false。
// 这是 /chat/interject 回 409、前端回落成普通发送的唯一依据——
// 若这里改成「true 但没人取走」，用户点的是插话、得到的却是凭空消失的一句话。
func TestInterjectRefusesWhenNoLiveRun(t *testing.T) {
	const wid = "w-interject-idle"
	eng := newInterjectEngine(t, wid, &plainLS{})
	key := services.CancelKey(wid, "sess-interject")

	if eng.Interject(key, "没人听的话") {
		t.Fatal("run 还没起来，Interject 不该声称投进去了")
	}
	if eng.Interject("", "空键") {
		t.Fatal("空键必须直接拒绝")
	}
	// 不带 CancelKey 的 run（手动「运行画布」）没有插话对象：投不进，也不该 panic。
	if _, err := eng.RunForWorker(wid, "任务", "sess-interject", services.RunOptions{}); err != nil {
		t.Fatalf("RunForWorker: %v", err)
	}
	if eng.Interject(key, "没登记键的话") {
		t.Fatal("未登记 CancelKey 的 run 不该被插话命中")
	}
	// run 收尾后索引必须摘掉（runGraph 的 defer 注销），否则话会投进一个没人跑的信箱。
	if _, err := eng.RunForWorker(wid, "任务", "sess-interject", services.RunOptions{CancelKey: key}); err != nil {
		t.Fatalf("RunForWorker: %v", err)
	}
	if eng.Interject(key, "事后插话") {
		t.Fatal("run 已收尾，Interject 仍声称成功：/chat/interject 会吞掉用户的插话")
	}
}

// plainLS 一次调用即给出最终答复（不卡门），用于只关心「有没有在飞 run」的测试。
type plainLS struct {
	stubCompact
}

func (s *plainLS) ModelStep(userText string) (*model.ChatResponse, error) {
	return &model.ChatResponse{Content: "答案"}, nil
}
func (s *plainLS) ToolStep(calls []model.ToolCall) (bool, string, error) { return false, "", nil }
func (s *plainLS) SessionID() string                                     { return "sess-plain" }
func (s *plainLS) Close()                                                {}

// TestInterjectConcurrentIsRaceFree 并发插话（模拟用户连点 + 多个标签页）在 -race 下必须干净：
// 信箱是 run 之外唯一的共享可写状态，pendingInject 仍然只有 run 自己的 goroutine 碰。
func TestInterjectConcurrentIsRaceFree(t *testing.T) {
	const wid = "w-interject-race"
	ls := &interjectLS{first: make(chan struct{}), release: make(chan struct{})}
	eng := newInterjectEngine(t, wid, ls)
	key := services.CancelKey(wid, "sess-interject")

	finished := make(chan struct{})
	go func() {
		_, _ = eng.RunForWorker(wid, "任务", "sess-interject", services.RunOptions{CancelKey: key})
		close(finished)
	}()
	<-ls.first

	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			eng.Interject(key, "并发插话 "+strings.Repeat("x", i%5))
			eng.Interject(key, "   ") // 空白必须被忽略，不能塞出空段落
		}(i)
	}
	wg.Wait()
	close(ls.release)

	select {
	case <-finished:
	case <-time.After(20 * time.Second):
		t.Fatal("run 未收尾")
	}
	second := ls.promptAt(1)
	if n := strings.Count(second, "并发插话"); n != 32 {
		t.Fatalf("32 条并发插话应全部到达且一条不丢，实际 %d 条", n)
	}
	if strings.Contains(second, "   ") {
		t.Fatal("空白插话被投进了模型输入")
	}
}
