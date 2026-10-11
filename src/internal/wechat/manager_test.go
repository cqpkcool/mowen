package wechat

import (
	"testing"
	"time"
)

// waitFor 轮询等待条件成立（adapter 是后台 ticker 协程，断言需等它跑完一轮）。
func waitFor(t *testing.T, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// 未启动时 ListenerStatus 为 false；Start 后 running 且归属正确；Stop 幂等。
func TestManagerStartStopLifecycle(t *testing.T) {
	m := NewManager(Config{Mode: "mock"})
	if _, running := m.ListenerStatus(); running {
		t.Fatal("新建 Manager 不应处于监听状态")
	}
	runner := &fakeRunner{}
	if err := m.Start("w1", Config{Mode: "mock", PollIntervalMs: 50}, runner, nil, nil); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	wid, running := m.ListenerStatus()
	if !running || wid != "w1" {
		t.Fatalf("启动后应 running 且归属 w1，实际 running=%v wid=%q", running, wid)
	}
	m.Stop()
	if _, running := m.ListenerStatus(); running {
		t.Fatal("Stop 后不应处于监听状态")
	}
	m.Stop() // 幂等：二次 Stop 不 panic
}

// targetWorkerId 留空时回落为启动它的 worker 自身：消息触发 run 的 workerID 即该 worker。
func TestManagerTargetFallsBackToStartingWorker(t *testing.T) {
	m := NewManager(Config{Mode: "mock"})
	runner := &fakeRunner{}
	if err := m.Start("w-self", Config{Mode: "mock", PollIntervalMs: 20, TargetWorkerId: ""}, runner, nil, nil); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	cli, ok := m.client.(*mockClient)
	if !ok {
		t.Fatalf("mock 模式下活跃 companion 应为 *mockClient，实际 %T", m.client)
	}
	cli.PushInbox("peerA", "张三", "你好")
	waitFor(t, 3*time.Second, func() bool { return runner.count() > 0 })
	if runner.count() == 0 {
		t.Fatal("启动者即目标：消息应触发 run")
	}
	if got := runner.last().workerID; got != "w-self" {
		t.Fatalf("run 的 workerID 应回落为启动者 w-self，实际 %q", got)
	}
	m.Stop()
}

// 全进程单监听：在另一个 worker 上 Start 自动替换旧监听，消息只触发新 worker。
func TestManagerSecondStartReplacesFirst(t *testing.T) {
	m := NewManager(Config{Mode: "mock"})
	r1 := &fakeRunner{}
	r2 := &fakeRunner{}
	if err := m.Start("w1", Config{Mode: "mock", PollIntervalMs: 20}, r1, nil, nil); err != nil {
		t.Fatalf("Start w1 失败: %v", err)
	}
	if err := m.Start("w2", Config{Mode: "mock", PollIntervalMs: 20}, r2, nil, nil); err != nil {
		t.Fatalf("Start w2 失败: %v", err)
	}
	if wid, running := m.ListenerStatus(); !running || wid != "w2" {
		t.Fatalf("第二次 Start 应替换监听为 w2，实际 running=%v wid=%q", running, wid)
	}
	cli, ok := m.client.(*mockClient)
	if !ok {
		t.Fatalf("活跃 companion 应为 *mockClient，实际 %T", m.client)
	}
	cli.PushInbox("peerB", "李四", "在吗")
	waitFor(t, 3*time.Second, func() bool { return r2.count() > 0 })
	if r1.count() != 0 {
		t.Fatalf("旧监听应已停止（w1 不应收到 run），实际 %d 次", r1.count())
	}
	if got := r2.last().workerID; got != "w2" {
		t.Fatalf("run 的 workerID 应为 w2，实际 %q", got)
	}
	m.Stop()
}

// Manager 自身满足 Client 契约（工具注册表拿它当 Client），四方法委托活跃 companion。
func TestManagerImplementsClient(t *testing.T) {
	var cli Client = NewManager(Config{Mode: "mock", AutoSend: true})
	if _, _, err := cli.Status(); err != nil {
		t.Fatalf("mock 兜底 companion 应就绪: %v", err)
	}
	msgs, err := cli.ReadNew(0)
	if err != nil || msgs == nil {
		t.Fatalf("ReadNew 委托失败: %v", err)
	}
	if err := cli.Send("peerA", "你好"); err != nil {
		t.Fatalf("Send 委托失败: %v", err)
	}
	hist, err := cli.History("peerA", 5)
	if err != nil || hist == nil {
		t.Fatalf("History 委托失败: %v", err)
	}
}
