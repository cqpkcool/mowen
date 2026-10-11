package chat

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 本文件锁定 P0-1：调度池（sem）满时 Submit **不得**阻塞 HTTP 请求线程，且滞留的会话必须在
// 槽位一空出来时自己醒过来 —— 不能等用户再发一条消息才醒（那条消息早已落库排队，
// 把它吞到下次提交等于静默丢任务）。
//
// gateAgent 每次被调用都占住执行体，直到测试投给它一枚令牌才返回：这让「池满」成为一个可精确
// 控制、可重复复现的稳态，而不是靠 sleep 撞时间窗。

type gateAgent struct {
	mu     sync.Mutex
	seq    []string
	cur    int
	max    int
	seen   map[string]bool
	tokens chan struct{}
	// panicOn 该标签的执行体直接 panic（P1-4 用它模拟「任务跑到一半炸了」）。
	// 声明在这里而不是另造一个 agent：窗口/归属的收口契约对两种 agent 是同一条。
	panicOn string
}

func newGateAgent() *gateAgent {
	return &gateAgent{seen: map[string]bool{}, tokens: make(chan struct{}, 128)}
}

func (a *gateAgent) NewLoopSession(req *agentsvc.AgentRequest, l agentsvc.AgentListener, sessionID string) (agentsvc.LoopSession, error) {
	return nil, nil
}

func (a *gateAgent) runStub(req *agentsvc.AgentRequest, l agentsvc.AgentListener) *agentsvc.ChatResult {
	label := req.UserText
	a.mu.Lock()
	a.cur++
	if a.cur > a.max {
		a.max = a.cur
	}
	a.seq = append(a.seq, label)
	a.seen[label] = true
	a.mu.Unlock()
	if a.panicOn != "" && label == a.panicOn { // 模拟「任务跑到一半炸了」：不占槽，直接向上抛
		panic("gateAgent 按测试要求 panic: " + label)
	}
	<-a.tokens // 放行前这次调用一直占着它的调度槽位
	a.mu.Lock()
	a.cur--
	a.mu.Unlock()
	l.OnEvent(agentsvc.NewAgentEvent(agentsvc.DONE, jsonx.NewObject()))
	return &agentsvc.ChatResult{
		Success: true, ExitCondition: agentsvc.EXIT_STOP,
		SessionID: req.SessionID(), Content: "echo: " + label, Rounds: 1,
	}
}

func (a *gateAgent) snapshot() (seq []string, max int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.seq...), a.max
}

// inFlight 仍在执行体里占着槽位的调用数。
//
// 为什么需要它而不是看 snapshot 的 seq：seq 记录的是**进入**（append 发生在阻塞之前），一条卡在
// 令牌上的任务同样会让 len(seq)==1，于是「等到跑完」和「进去就走」这两种截然相反的结果在 seq 上
// 完全同形。判断「关闭有没有真的等收尾收完」只能用这个减法计数。
func (a *gateAgent) inFlight() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cur
}

// release 放行一个正在阻塞的调用（每投一枚令牌放行一个）。
//
// 投递必须非阻塞：通道容量只是「攒了多少没人取的放行意图」。一旦被变异成「没有在飞的调用来取」
// （会话卡死那类变异正是如此），裸发送会把**测试协程自己**挂起，表现是 go test 120s 超时倒贴一份
// goroutine dump，而不是它本来要报的那条 D 毫秒断言 —— 断言就此失去守门人（P0-3 变异 M2/M8 第一轮就踩到）。
func (a *gateAgent) release() {
	select {
	case a.tokens <- struct{}{}:
	default:
	}
}

// entered 该标签是否已进入执行体。
//
// 为什么轮询快照而不从通道里读：通道推送发生在锁外，两个 goroutine 的推送顺序可以和 seq 的
// 加锁顺序不一致，于是「等到一个不匹配的标签就丢弃」会把真正在等的标签吃掉 —— 表现是稳定误报。
func (a *gateAgent) entered(want string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.seen[want]
}

// awaitEntry 只等待、不放行（放行会提前结束占位调用，破坏「池已满」这个前置条件）。
func (a *gateAgent) awaitEntry(want string, within time.Duration) bool {
	deadline := time.Now().Add(within)
	for {
		if a.entered(want) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// runUntil 一路投令牌放行（每次放行让一个在飞调用结束、并把槽位改接给下一个），直到 want 进入执行体。
// 多投的令牌只会让后续调用不阻塞，不影响「并发上限」断言（那是槽位数决定的）。
func (a *gateAgent) runUntil(want string, within time.Duration) bool {
	deadline := time.Now().Add(within)
	for {
		if a.entered(want) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		a.release()
		time.Sleep(10 * time.Millisecond)
	}
}

// poolFixture 造一套「真 DAO + 闸门口 agent」的调度器，threads 为调度池容量。
func poolFixture(t *testing.T, threads int) (*ChatSessionManager, *gateAgent, *dao.Factory, *daosvc.Worker, func()) {
	t.Helper()
	owner, f, closeFn := newTestOwner(t)
	agent := newGateAgent()
	owner.agent = agent
	mgr := NewChatSessionManager(owner, &SessionOutputBus{}, threads)
	w := &daosvc.Worker{ID: "w1", Name: "w1", SystemPrompt: "x", WorkingDir: t.TempDir()}
	return mgr, agent, f, w, closeFn
}

func mustEnsure(t *testing.T, f *dao.Factory, sid string) {
	t.Helper()
	mustEnsureW(t, f, sid, "w1")
}

func mustEnsureW(t *testing.T, f *dao.Factory, sid, wid string) {
	t.Helper()
	// 会话行有外键指向 workers，父行不在则 Ensure 直接报错（它不把失败翻成 nil）
	mustSeedWorker(t, f, wid)
	if _, err := f.Sessions.Ensure(sid, wid, "t-"+sid, "assistant"); err != nil {
		t.Fatalf("Ensure %s: %v", sid, err)
	}
}

func newReq(w *daosvc.Worker, sid, text string) *agentsvc.AgentRequest {
	return &agentsvc.AgentRequest{Worker: w, Session: &daosvc.WorkerSession{ID: sid}, UserText: text, Mode: "agent"}
}

// submitAsync 在独立 goroutine 里调用 Submit，回传结果与耗时；2 秒内不返回即判超时。
//
// 为什么必须这样测：若 Submit 会因池满挂住，直接调用它就等于让整条 test 二进制挂到 go test 的
// 十分钟超时才红 —— 一个「要等十分钟才报错」的守门人等于没有守门人。
func submitAsync(m *ChatSessionManager, w *daosvc.Worker, req *agentsvc.AgentRequest) (int, string, time.Duration) {
	type res struct {
		code   int
		taskID string
	}
	ch := make(chan res, 1)
	t0 := time.Now()
	go func() {
		code, taskID := m.Submit(w, req)
		ch <- res{code, taskID}
	}()
	select {
	case r := <-ch:
		return r.code, r.taskID, time.Since(t0)
	case <-time.After(2 * time.Second):
		return -1, "", time.Since(t0)
	}
}

// TestPoolFull_SubmitNeverBlocks 池子被一个不放行的任务占满后，后续提交必须立刻返回 SubmitOK。
func TestPoolFull_SubmitNeverBlocks(t *testing.T) {
	mgr, agent, f, w, closeFn := poolFixture(t, 1)
	defer closeFn()
	mustEnsure(t, f, "s1")
	mustEnsure(t, f, "s2")
	mustEnsure(t, f, "s3")

	// 第一个任务占住唯一的槽位（不投令牌 ⇒ 它永远不会自己结束）。
	if code, _, d := submitAsync(mgr, w, newReq(w, "s1", "A")); code != SubmitOK {
		t.Fatalf("占位提交应被接纳，实际 code=%d 耗时=%s", code, d)
	}
	if !agent.awaitEntry("A", 3*time.Second) {
		t.Fatalf("占位任务 A 未进入执行体，前置条件不成立")
	}

	// 池已满：这两次提交必须在毫秒级返回，而不是挂在调度槽上。
	code2, task2, d2 := submitAsync(mgr, w, newReq(w, "s2", "B"))
	if d2 > 500*time.Millisecond {
		t.Errorf("池满时 Submit 阻塞了 %s（原实现会永久挂住 HTTP 请求线程）", d2)
	}
	if code2 != SubmitOK || task2 == "" {
		t.Errorf("池满时提交仍应落库排队并回执 OK，实际 code=%d taskID=%q", code2, task2)
	}
	if code3, _, d3 := submitAsync(mgr, w, newReq(w, "s3", "C")); code3 != SubmitOK || d3 > 500*time.Millisecond {
		t.Errorf("第二次池满提交同样不得阻塞：code=%d 耗时=%s", code3, d3)
	}

	if n := mgr.starvedCount(); n != 2 {
		t.Errorf("两个会话应滞留在调度队列，实际 starved=%d", n)
	}
	// 滞留在内存队列里的同时，任务必须在任务表里可见（重启不丢，前端 pending 也对得上）。
	if p := mgr.PendingCount("w1", "s2"); p != 1 {
		t.Errorf("滞留会话的 pending 应为 1，实际 %d", p)
	}
	agent.release() // 放行 A：槽位一空出来就该交给滞留会话，不需要用户再发一条消息
	if !agent.awaitEntry("B", 5*time.Second) {
		seq, _ := agent.snapshot()
		t.Fatalf("放行 A 后滞留会话 B 未自动续跑（槽位没被改接）：seq=%v", seq)
	}
	if !agent.runUntil("C", 5*time.Second) {
		seq, _ := agent.snapshot()
		t.Fatalf("滞留会话 C 未续跑：seq=%v", seq)
	}
	agent.release()
}

// TestPoolFull_HandoffIsFIFO 槽位按提交顺序改接，避免后来的会话插队把先排队的饿死。
func TestPoolFull_HandoffIsFIFO(t *testing.T) {
	mgr, agent, f, w, closeFn := poolFixture(t, 1)
	defer closeFn()
	mustEnsure(t, f, "s1")
	for _, label := range []string{"B", "C", "D"} {
		mustEnsure(t, f, "s"+label)
	}
	if code, _, _ := submitAsync(mgr, w, newReq(w, "s1", "A")); code != SubmitOK {
		t.Fatalf("占位提交失败 code=%d", code)
	}
	if !agent.awaitEntry("A", 5*time.Second) {
		t.Fatalf("占位任务 A 未进入执行体")
	}
	for _, label := range []string{"B", "C", "D"} {
		if code, _, _ := submitAsync(mgr, w, newReq(w, "s"+label, label)); code != SubmitOK {
			t.Fatalf("排队提交 %s 失败 code=%d", label, code)
		}
	}
	// 一次只放行一个：下一个必须正好是队首，插队即失败。
	for _, want := range []string{"B", "C", "D"} {
		agent.release()
		if !agent.awaitEntry(want, 5*time.Second) {
			seq, _ := agent.snapshot()
			t.Fatalf("队首 %s 未获改接（槽位被插队或没交接）：seq=%v", want, seq)
		}
		if seq, _ := agent.snapshot(); strings.Contains(strings.Join(seq, ","), ",D,") && want != "D" {
			t.Fatalf("D 在 %s 之前插队：seq=%v", want, seq)
		}
	}
	seq, max := agent.snapshot()
	if got := strings.Join(seq, ","); got != "A,B,C,D" {
		t.Errorf("续跑顺序应为 A,B,C,D，实际 %s", got)
	}
	if max > 1 {
		t.Errorf("threads=1 却出现 %d 个并发执行体（槽位被超发）", max)
	}
	agent.release()
}

// TestPoolFull_SameSessionConsumedByOneDrain 同一会话反复提交时，第一条起 drain、其余由该 drain
// 顺序消费（每条各跑一次，不多不少）——这正是「忙时发的消息不会丢也不会重跑」的调度层契约。
//
// 注意这条**测不到**滞留队列的按 key 去重：同会话的第二条提交拿不到单飞令牌，被挡在 dispatch 之外，
// 压根不会走到 pushStarved。去重由下面的 TestStarveQueue_DedupesByKey 直接钉。
func TestPoolFull_SameSessionConsumedByOneDrain(t *testing.T) {
	mgr, agent, f, w, closeFn := poolFixture(t, 1)
	defer closeFn()
	mustEnsure(t, f, "s1")
	mustEnsure(t, f, "s9")
	if code, _, _ := submitAsync(mgr, w, newReq(w, "s1", "A")); code != SubmitOK {
		t.Fatalf("占位提交失败 code=%d", code)
	}
	if !agent.awaitEntry("A", 5*time.Second) {
		t.Fatalf("占位任务 A 未进入执行体")
	}
	for i := 0; i < 3; i++ {
		if code, _, d := submitAsync(mgr, w, newReq(w, "s9", "Q")); code != SubmitOK {
			t.Fatalf("同会话第 %d 次提交应被接纳：code=%d 耗时=%s", i, code, d)
		}
	}
	if n := mgr.starvedCount(); n != 1 {
		t.Errorf("同一会话至多滞留一条，实际 starved=%d", n)
	}
	agent.release()
	// 那个 drain 会把 s9 的三条一并消费掉（ClaimOldest 循环），每条各执行一次。
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if p := mgr.PendingCount("w1", "s9"); p == 0 {
			break
		}
		agent.release() // 每次执行都卡在令牌上，逐条放行
		time.Sleep(20 * time.Millisecond)
	}
	if p := mgr.PendingCount("w1", "s9"); p != 0 {
		t.Fatalf("同会话的滞留任务未全部消费：pending=%d", p)
	}
	seq, _ := agent.snapshot()
	if got := strings.Count(strings.Join(seq, ","), "Q"); got != 3 {
		t.Errorf("三条提交应各执行一次，实际 Q 出现 %d 次：seq=%v", got, seq)
	}
}

// TestStarveQueue_DedupesByKey 滞留队列必须按会话 key 去重：同一 key 排两次会让它被起两次 drain，
// 第二次撞上互斥的 producing 窗口 → 白拿一个调度槽还回去（更糟的情况是留下无人认领的归属令牌）。
// 走白盒而不是走 Submit：三个 dispatch 调用点都被单飞令牌挡着，正常路径根本到不了第二次 push。
func TestStarveQueue_DedupesByKey(t *testing.T) {
	mgr, _, _, _, closeFn := poolFixture(t, 1)
	defer closeFn()
	for i := 0; i < 3; i++ {
		mgr.pushStarved("w1\x00s1", "w1", "s1", uint64(i+1))
	}
	if n := mgr.starvedCount(); n != 1 {
		t.Errorf("同一会话重复登记应只留一条，实际 starved=%d", n)
	}
	// 不同会话各算一条（去重不能顺手把别人也吞了）。
	mgr.pushStarved("w1\x00s2", "w1", "s2", 9)
	if n := mgr.starvedCount(); n != 2 {
		t.Errorf("不同会话应各留一条，实际 starved=%d", n)
	}
}

// TestPoolFull_NeverOverIssuesSlots 池容量是硬上限：threads=2 时并发执行体不得超过 2。
// 改成非阻塞取槽位后最容易引入的错就是「拿不到槽位也照样起 drain」。
// 每个任务用不同 worker：同 worker 会被 workerGates 额外串行化，看不出 sem 的上限。
func TestPoolFull_NeverOverIssuesSlots(t *testing.T) {
	mgr, agent, f, _, closeFn := poolFixture(t, 2)
	defer closeFn()
	const n = 6
	for i := 0; i < n; i++ {
		tag := string(rune('a' + i))
		wid := "w" + tag
		sid := "s" + tag
		mustEnsureW(t, f, sid, wid)
		w := &daosvc.Worker{ID: wid, Name: wid, SystemPrompt: "x", WorkingDir: t.TempDir()}
		if code, _, d := submitAsync(mgr, w, newReq(w, sid, "T"+tag)); code != SubmitOK {
			t.Fatalf("提交 %s 失败 code=%d 耗时=%s", tag, code, d)
		}
	}
	// 6 个任务、2 个槽：必须全部最终跑完（滞留的靠改接手逐个放行），且并发数不越 2。
	// 这里不校验先后次序（只校验「都跑到 + 不超发」），所以用 runUntil 一路放行。
	for i := 0; i < n; i++ {
		tag := string(rune('a' + i))
		if !agent.runUntil("T"+tag, 8*time.Second) {
			seq, max := agent.snapshot()
			t.Fatalf("第 %d 个任务未获调度：seq=%v max=%d starved=%d", i, seq, max, mgr.starvedCount())
		}
	}
	// 全部结束后滞留队列必须清空（否则就是改接路径漏了人，会留下永久滞留）。
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && mgr.starvedCount() > 0 {
		agent.release()
		time.Sleep(20 * time.Millisecond)
	}
	if left := mgr.starvedCount(); left != 0 {
		t.Errorf("全部跑完后滞留队列应清空，实际剩余 %d", left)
	}
	_, max := agent.snapshot()
	if max > 2 {
		t.Errorf("threads=2 却出现 %d 个并发执行体（槽位超发）", max)
	}
}

// TestDispatchSem_IsAcquiredNonBlocking 静态围栏：调度槽只能非阻塞获取、且只有一个归还点。
// 语义围栏（上面的用例）要等运行时撞出池满才知道，这条在读代码阶段就拦住「顺手写回阻塞发送」。
func TestDispatchSem_IsAcquiredNonBlocking(t *testing.T) {
	dir, err := filepath.Abs(".")
	if err != nil {
		t.Fatalf("Abs: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	var acquire, release []string
	// 只钉 worker 调度槽 m.sem：那是 HTTP 请求线程会碰的那一个。
	// reviewPool 的 p.sem 有意在自己的 goroutine 里阻塞等池（评审不该把请求线程挂住，也早有独立用例）。
	reBlockSend := regexp.MustCompile(`(?m)^\s*m\.sem <- struct\{\}\{\}`)
	reRelease := regexp.MustCompile(`(?m)^\s*<-m\.sem`)
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("Read %s: %v", name, err)
		}
		for i, line := range strings.Split(string(src), "\n") {
			if reBlockSend.MatchString(line) {
				acquire = append(acquire, name+":"+strconv.Itoa(i+1)+" "+strings.TrimSpace(line))
			}
			if reRelease.MatchString(line) {
				release = append(release, name+":"+strconv.Itoa(i+1))
			}
		}
	}
	if len(acquire) > 0 {
		t.Errorf("调度槽必须非阻塞获取（select+default），发现裸阻塞发送：\n  %s", strings.Join(acquire, "\n  "))
	}
	if len(release) != 1 {
		t.Errorf("<-m.sem 归还点必须唯一（releaseSlot），实际 %d 处：%v", len(release), release)
	}
}
