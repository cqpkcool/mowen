package impl

import (
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/mcp/model"
	"github.com/mowen/mowen-go/src/internal/mcp/spi"
)

// 这一组用例钉的是注册表生命周期的两条底线：
// ① 建连与关闭这两段 I/O 都不许举着 r.mu（否则整个 MCP 模块连同面板一起冻住）；
// ② 被 Stop 掉的那一代连接，落地之后必须自己关掉，不许写回状态表（否则子进程漏在进程外）。
//
// 时间断言一律写成「在 D 内必须答回来」或「关完之后不再有事」，绝不写「至少花了 D」——
// 后者在一台忙起来的机器上会自己变红，那种围栏等于没有。

// fakeClient 可控的假客户端：Connect 停在门口，Close 可被卡在「已计数、未返回」。
//
// 两个门都是**通道**而不是 sleep：测试要能确定地知道「协程此刻卡在哪」。
// 用固定 sleep 去猜的话，红了分不清是被测代码坏了还是机器慢了。
type fakeClient struct {
	id         string
	entered    chan struct{} // Connect 一进来就关闭它
	holdOpen   chan struct{} // Connect 等这个门开；nil = 立即成功
	holdClosed chan struct{} // Close 计数之后再等这个门开；nil = 立即返回
	connectErr error
	connects   atomic.Int32
	closes     atomic.Int32
}

func newFakeClient(id string) *fakeClient {
	return &fakeClient{id: id, entered: make(chan struct{})}
}

func (c *fakeClient) ServerID() string { return c.id }

func (c *fakeClient) Connect() error {
	// entered 只关一次：Reload 那条用例会让同一个客户端连两遍。
	if c.connects.Add(1) == 1 {
		close(c.entered)
	}
	if c.holdOpen != nil {
		<-c.holdOpen
	}
	return c.connectErr
}

func (c *fakeClient) Connected() bool { return c.connects.Load() > 0 && c.closes.Load() == 0 }

func (c *fakeClient) ListTools() ([]*model.McpToolMeta, error) { return nil, nil }

func (c *fakeClient) CallTool(string, jsonx.Object) (*model.McpCallResult, error) {
	return nil, errors.New("本用例不关心工具调用")
}

func (c *fakeClient) Close() {
	c.closes.Add(1)
	if c.holdClosed != nil {
		<-c.holdClosed
	}
}

func (c *fakeClient) ServerInfo() jsonx.Object { return nil }

var _ spi.McpClient = (*fakeClient)(nil)

// clientSet 预先把假客户端建好，工厂只按 id 取 —— 注册表里那些客户端是并发创建的，
// 要是工厂往切片里 append，测试自己就成了数据竞争现场。
type clientSet struct {
	byID map[string]*fakeClient
}

func newClientSet(hold map[string]chan struct{}, ids ...string) *clientSet {
	s := &clientSet{byID: map[string]*fakeClient{}}
	for _, id := range ids {
		c := newFakeClient(id)
		c.holdOpen = hold[id]
		s.byID[id] = c
	}
	return s
}

func (s *clientSet) factory(def *model.McpServerDef, _ [2]int64) spi.McpClient {
	return s.byID[def.ID()]
}

func (s *clientSet) get(id string) *fakeClient { return s.byID[id] }

func (s *clientSet) totalCloses() int32 {
	var n int32
	for _, c := range s.byID {
		n += c.closes.Load()
	}
	return n
}

// newRegistry 造一台只装配假客户端的注册表。
func newRegistry(ids []string, factory McpClientFactory) *McpRegistry {
	defs := make([]*model.McpServerDef, 0, len(ids))
	for _, id := range ids {
		defs = append(defs, model.NewBuilder(id).Build())
	}
	return Of(true, defs, factory, 1000, 1000)
}

// mustAnswerWithin 在 d 内跑完 fn 才算过；否则判红。
// 被量的活儿放协程里：直着调的话，「会永久等下去」的那条先把测试挂死，红都红不到点上。
func mustAnswerWithin(t *testing.T, d time.Duration, name string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s 在 %s 内没答回来：有 I/O 被关在注册表的锁里", name, d)
	}
}

// waitFor 轮询 cond 直到成立或超时；超时判红。
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("等不到：%s", what)
}

// TestStopClosesLateArrivingConnection Stop 之后才连上的那条必须自己关掉。
//
// 这条是「握手挪到监听之后」（app.Build 的后台协程）带出来的新面：以前开机时 Stop 必然排在
// 所有连接之后，压根不存在「关机时还有握手在飞」；现在关机/重载随时可能撞上一次。
// 迟到者若照常写回状态表，那个 map 早就换成新的了、没人再关它 —— 子进程就漏在进程外面。
func TestStopClosesLateArrivingConnection(t *testing.T) {
	hold := make(chan struct{})
	clients := newClientSet(map[string]chan struct{}{"slow": hold}, "slow")
	r := newRegistry([]string{"slow"}, clients.factory)

	started := make(chan struct{})
	go func() {
		defer close(started)
		r.Start()
	}()
	waitFor(t, "握手进入门口", func() bool { return clients.get("slow").connects.Load() > 0 })

	r.Stop()    // 握手还在飞
	close(hold) // 现在让它连上
	<-started   // Start 收完尾：此时迟到者已经做过判定

	if n := r.ConnectedCount(); n != 0 {
		t.Fatalf("迟到者写回了状态表：ConnectedCount=%d（这一代早该没了）", n)
	}
	if n := len(r.AllTools()); n != 0 {
		t.Fatalf("迟到者的工具进了注册表：%d 个", n)
	}
	if n := clients.get("slow").closes.Load(); n != 1 {
		t.Fatalf("迟到者没把自己关掉：closes=%d 期望 1", n)
	}
}

// TestStopDrainsGenerationBeforeReturning Stop 返回前，这一代已有的连接必须全部关完
// —— 否则 cleanup 之后子进程还活着，而调用方以为已经收工。
func TestStopDrainsGenerationBeforeReturning(t *testing.T) {
	clients := newClientSet(nil, "a", "b")
	r := newRegistry([]string{"a", "b"}, clients.factory)
	r.Start()
	if n := r.ConnectedCount(); n != 2 {
		t.Fatalf("前置条件坏了：ConnectedCount=%d 期望 2", n)
	}
	r.Stop()
	for _, id := range []string{"a", "b"} {
		if n := clients.get(id).closes.Load(); n != 1 {
			t.Fatalf("%s 没被关掉：closes=%d", id, n)
		}
	}
	if n := r.ConnectedCount(); n != 0 {
		t.Fatalf("Stop 之后还报已连接：%d", n)
	}
}

// TestReloadIsNotStuckByPreviousGeneration Reload 之后必须重新连上：
// Stop 里那记 gen++ 只该把**上一代**的在飞连接判成迟到者，不能把手里这一代也一起杀了。
// 顺带钉住「Stop 复位了 started」—— 没复位的话 Start 直接早退，这里读到的就是 0。
func TestReloadIsNotStuckByPreviousGeneration(t *testing.T) {
	clients := newClientSet(nil, "only")
	r := newRegistry([]string{"only"}, clients.factory)
	r.Start()
	r.Reload()
	if n := r.ConnectedCount(); n != 1 {
		t.Fatalf("重载后没重新连上：ConnectedCount=%d", n)
	}
	if got := clients.get("only").connects.Load(); got < 2 {
		t.Fatalf("重载没真的再建一次连：connects=%d", got)
	}
}

// TestRegistryReadsNeverWaitForIO 两段 I/O 期间都不许举着 r.mu：
// ① 建连在飞时（早先的实现确实持锁做 Connect，那是一条已修的老账，这里钉住别退回去）；
// ② Close 期间（本回合改的就是这条：stdio 的 Close 要等子进程退出）。
func TestRegistryReadsNeverWaitForIO(t *testing.T) {
	t.Run("connecting", func(t *testing.T) {
		hold := make(chan struct{})
		defer close(hold)
		clients := newClientSet(map[string]chan struct{}{"slow": hold}, "slow")
		r := newRegistry([]string{"slow"}, clients.factory)
		go r.Start()
		waitFor(t, "握手进入门口", func() bool { return clients.get("slow").connects.Load() > 0 })
		answersAll(t, r)
	})

	t.Run("closing", func(t *testing.T) {
		clients := newClientSet(nil, "slow")
		r := newRegistry([]string{"slow"}, clients.factory)
		r.Start()
		// 把 Close 变成「进了就不出来」，冒充一次等子进程退出的关闭。
		hold := make(chan struct{})
		clients.get("slow").holdClosed = hold
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			r.Stop()
		}()
		waitFor(t, "Close 已进入", func() bool { return clients.totalCloses() > 0 })
		answersAll(t, r)
		close(hold)
		<-stopped
	})
}

// answersAll 三个读数走的是同一把 mu，少测一个就是留一个洞：
// Status 给 MCP 面板、AllTools 给 reload、ConnectedCount 给启动日志。
func answersAll(t *testing.T, r *McpRegistry) {
	t.Helper()
	mustAnswerWithin(t, 2*time.Second, "Status()", func() { _ = r.Status() })
	mustAnswerWithin(t, 2*time.Second, "AllTools()", func() { _ = r.AllTools() })
	mustAnswerWithin(t, 2*time.Second, "ConnectedCount()", func() { _ = r.ConnectedCount() })
}

// TestFence_StopClosesOutsideTheLock 源码形状：Stop 的锁内不许出现 Close。
//
// 上面两条用例已经能变红，这条钉的是**结构** —— 因为「Close 在锁外但 Stop 提前 return」
// 这类写法能在读到锁内状态时骗过行为用例（客户端压根没几条），而源码一眼看得穿。
func TestFence_StopClosesOutsideTheLock(t *testing.T) {
	b, err := os.ReadFile("mcp_registry.go")
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(b), "\r\n", "\n") // 工作树可能是 CRLF：不归一时切不到封口，围栏静默扩成整份文件（同 dao/memory 口径）
	sig := "func (r *McpRegistry) Stop()"
	i := strings.Index(src, sig)
	if i < 0 {
		t.Fatalf("源码里找不到 %s：这条围栏的定位需要更新", sig)
	}
	body := src[i:]
	if j := strings.Index(body, "\n}\n"); j > 0 {
		body = body[:j]
	}
	// 以第一次 Unlock() 为界：之前是临界区，之后才是 I/O 段。
	cut := strings.Index(body, "r.mu.Unlock()")
	if cut < 0 {
		t.Fatal("Stop 里没有 r.mu.Unlock()：写成 defer Unlock() 就等于全程持锁做 Close")
	}
	before, after := body[:cut], body[cut:]
	if strings.Contains(before, "Close()") {
		t.Fatal("Stop 在锁内 Close：等子进程退出期间 AllTools/Status 全在排队")
	}
	if !strings.Contains(after, "Close()") {
		t.Fatal("Stop 压根没在锁外 Close：可能变成「返回了但进程还活着」")
	}
	if !strings.Contains(body, "r.gen++") {
		t.Fatal("Stop 没有推进连接代次：在飞的握手落地时会写回已经作废的状态表")
	}
}
