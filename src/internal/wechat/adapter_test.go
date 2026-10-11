package wechat

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
)

// ---- 测试替身：LoopRunner ----

type fakeRunner struct {
	mu          sync.Mutex
	calls       []runnerCall
	runToReturn *loopdao.LoopRun
	err         error
	onCall      func() // 每次 RunForWorker 被调时的回调（测试观测时序用）
}

type runnerCall struct {
	workerID  string
	task      string
	sessionID string
}

func (f *fakeRunner) RunForWorker(workerID, task, chatSessionID string, opts loopsvc.RunOptions) (*loopdao.LoopRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, runnerCall{workerID: workerID, task: task, sessionID: chatSessionID})
	if f.onCall != nil {
		f.onCall()
	}
	if f.runToReturn != nil {
		return f.runToReturn, f.err
	}
	return &loopdao.LoopRun{ID: "run-" + workerID}, f.err
}

func (f *fakeRunner) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeRunner) last() runnerCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return runnerCall{}
	}
	return f.calls[len(f.calls)-1]
}

// ---- 测试替身：日志捕获 ----

type testLogger struct {
	mu    sync.Mutex
	warns []string
	infos []string
}

func (l *testLogger) Infof(format string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.infos = append(l.infos, fmt.Sprintf(format, a...))
}

func (l *testLogger) Warnf(format string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.warns = append(l.warns, fmt.Sprintf(format, a...))
}

// ---- 构造辅助 ----

func newTestAdapter(cli Client, runner LoopRunner, workerID string) *Adapter {
	cfg := Config{Mode: "mock", PollIntervalMs: 100, MaxHistory: 10, AutoSend: true, TargetWorkerId: workerID}
	return &Adapter{
		deps: AdapterDeps{Client: cli, Engine: runner, TargetWorkerId: workerID, Config: cfg},
		cfg:  cfg.withDefaults(),
		log:  &testLogger{},
		stop: make(chan struct{}),
		seen: make(map[string]bool),
	}
}

// ---- 用例 ----

// StartAdapter 在关键依赖缺失时返回 nil，不启动后台协程。
func TestStartAdapterNilDeps(t *testing.T) {
	if a := StartAdapter(AdapterDeps{}); a != nil {
		t.Fatalf("期望 Client/Engine 为空时返回 nil，实际得到 %v", a)
	}
	cli := NewMockClient(Config{Mode: "mock"})
	if a := StartAdapter(AdapterDeps{Client: cli, Engine: nil}); a != nil {
		t.Fatalf("期望 Engine 为空时返回 nil，实际得到 %v", a)
	}
}

// 微信未就绪时不触发任何 run。
func TestAdapterStatusNotReady(t *testing.T) {
	cli := NewMockClient(Config{Mode: "mock"})
	cli.SetStatus(false)
	runner := &fakeRunner{}
	a := newTestAdapter(cli, runner, "w1")
	a.pollOnce()
	if runner.count() != 0 {
		t.Fatalf("微信未就绪时不应触发 run，实际触发 %d 次", runner.count())
	}
}

// 一条 1:1 新消息 → 触发一次 run，session=wechat-<peer>，prompt 含 peer_id / 内容 / 发送指令。
func TestAdapterTriggersRunForNewMessage(t *testing.T) {
	cli := NewMockClient(Config{Mode: "mock"})
	cli.PushInbox("peerA", "张三", "请问有现货吗？")
	runner := &fakeRunner{}
	a := newTestAdapter(cli, runner, "w1")
	a.pollOnce()

	if runner.count() != 1 {
		t.Fatalf("期望触发 1 次 run，实际 %d 次", runner.count())
	}
	last := runner.last()
	if last.workerID != "w1" {
		t.Errorf("workerID 应为 w1，实际 %q", last.workerID)
	}
	if last.sessionID != "wechat-peerA" {
		t.Errorf("sessionID 应为 wechat-peerA，实际 %q", last.sessionID)
	}
	for _, want := range []string{"peerA", "张三", "请问有现货吗？", "wechat_send_message", "peer_id"} {
		if !strings.Contains(last.task, want) {
			t.Errorf("prompt 缺少关键片段 %q：\n%s", want, last.task)
		}
	}
}

// 注入 PersistUser 后：客户消息先落库（同前端「先落库再调模型」契约），且**先于** run 触发；
// 落库成功时任务文本不再内嵌消息原文，改为指向「上一条用户消息」。
func TestAdapterPersistsUserMessageBeforeRun(t *testing.T) {
	cli := NewMockClient(Config{Mode: "mock"})
	m := cli.PushInbox("peerA", "张三", "请问有现货吗？")
	runner := &fakeRunner{}
	a := newTestAdapter(cli, runner, "w1")

	var mu sync.Mutex
	var events []string // 按发生顺序记 persist/run
	var persistedText, persistedName, persistedSession string
	a.deps.PersistUser = func(sessionID, text, sourceName string) string {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, "persist")
		persistedSession, persistedText, persistedName = sessionID, text, sourceName
		return "msg-1" // 非空 = 落库成功
	}
	runner.onCall = func() {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, "run")
	}
	a.process(m)

	mu.Lock()
	defer mu.Unlock()
	if persistedSession != "wechat-peerA" || persistedText != "请问有现货吗？" || persistedName != "张三" {
		t.Fatalf("PersistUser 应收到 (wechat-peerA, 原文, 客户昵称)，实际 (%s, %q, %s)", persistedSession, persistedText, persistedName)
	}
	if len(events) != 2 || events[0] != "persist" || events[1] != "run" {
		t.Fatalf("事件顺序应为 [persist run]，实际 %v", events)
	}
	if strings.Contains(runner.last().task, "客户: 请问有现货吗？") {
		t.Errorf("落库成功后任务文本不应再内嵌消息原文：\n%s", runner.last().task)
	}
	if !strings.Contains(runner.last().task, "上一条用户消息") {
		t.Errorf("落库成功后任务文本应指向「上一条用户消息」：\n%s", runner.last().task)
	}
	_ = m // 消息体已被 process 消费
}

// PersistUser 返回空串（未注入/落库失败）时回退旧形态：消息内嵌进任务文本，不丢话。
func TestAdapterPersistFailureFallsBackToInline(t *testing.T) {
	cli := NewMockClient(Config{Mode: "mock"})
	cli.PushInbox("peerA", "张三", "请问有现货吗？")
	runner := &fakeRunner{}
	a := newTestAdapter(cli, runner, "w1")
	a.deps.PersistUser = func(string, string, string) string { return "" } // 落库失败
	a.pollOnce()
	if runner.count() != 1 {
		t.Fatalf("落库失败也应触发 run，实际 %d 次", runner.count())
	}
	if !strings.Contains(runner.last().task, "客户: 请问有现货吗？") {
		t.Errorf("落库失败时任务文本必须内嵌消息原文：\n%s", runner.last().task)
	}
}

// 群消息被跳过，不触发 run（验证 pollOnce 的 IsGroup 过滤）。
func TestAdapterSkipsGroupMessage(t *testing.T) {
	cli := NewMockClient(Config{Mode: "mock"})
	cli.PushInboxGroup("grp1", "群聊", "在吗")
	runner := &fakeRunner{}
	a := newTestAdapter(cli, runner, "w1")
	a.pollOnce()
	if runner.count() != 0 {
		t.Fatalf("群消息不应触发 run，实际 %d 次", runner.count())
	}
}

// 同一条消息重复处理只触发一次（幂等记账）。
func TestAdapterDedupe(t *testing.T) {
	cli := NewMockClient(Config{Mode: "mock"})
	m := cli.PushInbox("peerA", "张三", "你好")
	runner := &fakeRunner{}
	a := newTestAdapter(cli, runner, "w1")
	a.process(m)
	a.process(m) // 重复
	if runner.count() != 1 {
		t.Fatalf("重复消息应只触发 1 次 run，实际 %d 次", runner.count())
	}
}

// 未配置 targetWorkerId 时不触发（仅告警），不 panic。
func TestAdapterMissingWorkerId(t *testing.T) {
	cli := NewMockClient(Config{Mode: "mock"})
	cli.PushInbox("peerA", "张三", "你好")
	runner := &fakeRunner{}
	a := newTestAdapter(cli, runner, "") // 空 workerId
	a.pollOnce()
	if runner.count() != 0 {
		t.Fatalf("未配置 workerId 时不应触发 run，实际 %d 次", runner.count())
	}
}

// 一轮运行跑完后必须通知一次「会话有变化」（force，忽略节流）。
// 这是修复「微信回复要手动点刷新才看得到」的那一环：微信触发的 run 没有客户端 SSE 生产者，
// 收尾那一次通知若丢了，前端就永远不会自己去拉历史。
func TestAdapterNotifiesSessionAfterRun(t *testing.T) {
	cli := NewMockClient(Config{Mode: "mock"})
	m := cli.PushInbox("peerA", "张三", "你好")
	a := newTestAdapter(cli, &fakeRunner{}, "w1")
	var mu sync.Mutex
	var got [][2]string
	a.deps.NotifySession = func(workerID, sessionID string) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, [2]string{workerID, sessionID})
	}
	a.process(m)

	mu.Lock()
	defer mu.Unlock()
	if len(got) == 0 {
		t.Fatal("运行结束后应至少通知一次会话变化")
	}
	want := [2]string{"w1", "wechat-peerA"}
	if got[len(got)-1] != want {
		t.Fatalf("最后一次通知应为 %v，实际 %v", want, got)
	}
}

// 未注入 NotifySession 时空操作，不 panic（单测 / 未接前端的场景）。
func TestAdapterNotifySessionNilSafe(t *testing.T) {
	cli := NewMockClient(Config{Mode: "mock"})
	m := cli.PushInbox("peerA", "张三", "你好")
	a := newTestAdapter(cli, &fakeRunner{}, "w1")
	a.process(m) // deps.NotifySession == nil
}

// notifySession 的节流语义：窗口内丢弃，force 忽略节流（收尾那一帧不能被节流吃掉）。
func TestAdapterNotifyThrottle(t *testing.T) {
	cli := NewMockClient(Config{Mode: "mock"})
	a := newTestAdapter(cli, &fakeRunner{}, "w1")
	n := 0
	a.deps.NotifySession = func(string, string) { n++ }
	a.notifySession("w1", "s", false) // 首次放行
	a.notifySession("w1", "s", false) // 节流窗内 → 丢弃
	a.notifySession("w1", "s", true)  // force → 放行
	if n != 2 {
		t.Fatalf("期望「首次 + force」共 2 次通知，实际 %d 次", n)
	}
}
