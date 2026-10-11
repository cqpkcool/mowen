package chat

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// 本文件锁定 P0-3 与 P1-4 两组承重不变量：
//
//	P0-3  producing 窗口打不开时，绝不能把「本会话有 drain 在跑」这个标记留在无人认领的状态。
//	      原代码 `if !StartProducing { return }` 一句就够让会话到重启前再也不消费 —— 而它并非理论分支：
//	      评审链过去在 flush/EndProducing **之前**就复位标志，那个空档里任何一条新提交都会撞上它。
//	P1-4  收口三件事（flush 被 hold 的 DONE / 关窗口 / 交还归属）必须无条件执行，panic 也不例外。
//	      taskDoneCb 原本是裸调用，它一炸就同时留下孤儿窗口（evictIdle 不回收 producing 总线 → 内存不释放、
//	      状态流恒报忙）与前端永远等不到的 DONE。
//
// 所有 wedge 类断言一律写成「在 D 毫秒内发生」，不写「最终会发生」：可能挂住的那次调用放在别的
// goroutine 里，超时即红。让测试快速变红比让它最终变红有用得多。

// leaseOf 读取本会话当前的单飞归属令牌（0 = 无主）。
func leaseOf(m *ChatSessionManager, key string) uint64 {
	ib := m.getInbox(key)
	ib.mu.Lock()
	defer ib.mu.Unlock()
	return ib.lease
}

// waitLeaseFree 等到归属交还；超时即 Fatal —— 令牌悬空就是「会话被永久标忙」的表征。
func waitLeaseFree(t *testing.T, m *ChatSessionManager, key string, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if leaseOf(m, key) == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s 内归属令牌未交还（lease=%d）：该会话已无人认领，后续提交全会被挡成「已排队」", within, leaseOf(m, key))
}

// waitConsumed 一路放行闸门，直到该会话 pending 归零。
func waitConsumed(t *testing.T, m *ChatSessionManager, agent *gateAgent, workerID, sid string, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if m.PendingCount(workerID, sid) == 0 {
			return
		}
		agent.release() // 每次执行都卡在令牌上，逐条放行
		time.Sleep(20 * time.Millisecond)
	}
	if p := m.PendingCount(workerID, sid); p != 0 {
		t.Fatalf("%s 内待处理任务未消费完：pending=%d（会话被卡住的直接表征）", within, p)
	}
}

// TestWindow_ForeignHolderWakesDrainByEvent 外部持有 producing 窗口时（唯一合法来源：同步
// POST /chat 的 runSyncChat），提交必须照常落库、drain 不得被卡住，且**窗口一放开就自己醒**：
// 不需要用户再发一条消息才动。
func TestWindow_ForeignHolderWakesDrainByEvent(t *testing.T) {
	mgr, agent, f, w, closeFn := poolFixture(t, 2)
	defer closeFn()
	mustEnsure(t, f, "s1")
	key := keyOf("w1", "s1")

	if !mgr.bus.StartProducing("w1", "s1") {
		t.Fatalf("夹具未能占据 producing 窗口")
	}
	code, _, d := submitAsync(mgr, w, newReq(w, "s1", "A"))
	if code != SubmitOK {
		t.Fatalf("窗口被他人占用时提交仍须落库：code=%d", code)
	}
	if d > 200*time.Millisecond {
		t.Errorf("Submit 不得等窗口，实际耗时 %s", d)
	}
	// 窗口仍被外部持有 → A 只能等着（给足时间，确认它没有在跑）
	deadline := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(deadline) {
		if agent.entered("A") {
			t.Fatalf("窗口还被外部持有时 drain 就抢跑了：A 已进入执行体")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if mgr.bus.IsProducing("w1", "s1") != true {
		t.Fatalf("夹具窗口意外丢失")
	}

	mgr.bus.EndProducing("w1", "s1") // 事件驱动唤醒：不该等到预算上限
	agent.runUntil("A", 3*time.Second)
	seq, _ := agent.snapshot()
	if got := strings.Count(strings.Join(seq, ","), "A"); got != 1 {
		t.Fatalf("窗口放开后 A 应被消费恰好一次，实际 %d 次：seq=%v", got, seq)
	}
	waitConsumed(t, mgr, agent, "w1", "s1", 5*time.Second)
	waitLeaseFree(t, mgr, key, 5*time.Second)
}

// TestWindow_BudgetGiveUpReleasesLease 窗口永不放开（真·病态持有）时，等待预算耗尽后必须
// **交还归属**：宁可等下一次提交唤醒，也不留一个无人认领的永久忙。
func TestWindow_BudgetGiveUpReleasesLease(t *testing.T) {
	old := windowWaitBudget
	windowWaitBudget = 200 * time.Millisecond
	defer func() { windowWaitBudget = old }()

	mgr, agent, f, w, closeFn := poolFixture(t, 2)
	defer closeFn()
	mustEnsure(t, f, "s2")
	key := keyOf("w1", "s2")

	if !mgr.bus.StartProducing("w1", "s2") {
		t.Fatalf("夹具未能占据 producing 窗口")
	}
	if code, _, _ := submitAsync(mgr, w, newReq(w, "s2", "A")); code != SubmitOK {
		t.Fatalf("提交应被接纳：code=%d", code)
	}
	// 预算到点后交还令牌（原代码是永远交还不了）
	waitLeaseFree(t, mgr, key, 3*time.Second)
	if p := mgr.PendingCount("w1", "s2"); p != 1 {
		t.Errorf("放弃调度不该把任务吃掉，实际 pending=%d", p)
	}

	mgr.bus.EndProducing("w1", "s2") // 外部持有者终于收手
	if code, _, _ := submitAsync(mgr, w, newReq(w, "s2", "B")); code != SubmitOK {
		t.Fatalf("放弃后再次提交应被接纳：code=%d", code)
	}
	// 会话没有被卡住：两条（放弃的那条 + 新提交）都要跑掉
	waitConsumed(t, mgr, agent, "w1", "s2", 8*time.Second)
	seq, _ := agent.snapshot()
	for _, label := range []string{"A", "B"} {
		if n := strings.Count(strings.Join(seq, ","), label); n != 1 {
			t.Errorf("%s 应恰好执行一次，实际 %d 次：seq=%v", label, n, seq)
		}
	}
}

// TestTeardownGap_SubmitIsNotSwallowed 收口顺序的判别式用例。
//
// 从「末次 flush 的 DONE 回调」里再提交一条 —— 那一刻正处在收口过程内部，也就是原代码
// 「标志已复位、窗口还开着」的那个空档。原代码路径：Submit 起新 drain → StartProducing 必然失败 →
// `return` 把新一次的归属留成无主的 true → 这条消息永不消费，且整个会话到重启前再也不消费。
// 现在要求：不动任何别的东西（不再发第三条），B 也必须在 D 毫秒内被跑掉。
func TestTeardownGap_SubmitIsNotSwallowed(t *testing.T) {
	mgr, agent, f, w, closeFn := poolFixture(t, 1)
	defer closeFn()
	mustEnsure(t, f, "s3")
	key := keyOf("w1", "s3")

	// 回调在 drain 协程里跑，写 gapTaskID 与主协程的读不在同一条 happens-before 上：
	// 裸变量在 -race 下必报竞争（实测踩过），所以这里显式加锁，而不是靠「release 之后应该写完了」。
	var once sync.Once
	var gapMu sync.Mutex
	var gapTaskID string
	unsub := mgr.bus.Subscribe("w1", "s3", func(e agentsvc.AgentEvent) {
		if e.Name != agentsvc.DONE {
			return
		}
		once.Do(func() {
			code, id := mgr.Submit(w, newReq(w, "s3", "B")) // 收口途中提交：只落库，没人顺带消费
			if code != SubmitOK {
				t.Errorf("收口途中的提交应被接纳：code=%d", code)
			}
			gapMu.Lock()
			gapTaskID = id
			gapMu.Unlock()
		})
	})
	defer unsub()

	if code, _, _ := submitAsync(mgr, w, newReq(w, "s3", "A")); code != SubmitOK {
		t.Fatalf("首条提交失败：code=%d", code)
	}
	agent.runUntil("A", 3*time.Second)
	agent.release()

	gapMu.Lock()
	gotGapID := gapTaskID
	gapMu.Unlock()
	if gotGapID == "" {
		t.Fatalf("DONE 回调没有触发，本用例的前置（收口途中提交）没建立起来")
	}
	waitConsumed(t, mgr, agent, "w1", "s3", 8*time.Second)
	waitLeaseFree(t, mgr, key, 5*time.Second)
	seq, _ := agent.snapshot()
	for _, label := range []string{"A", "B"} {
		if n := strings.Count(strings.Join(seq, ","), label); n != 1 {
			t.Errorf("%s 应恰好执行一次，实际 %d 次：seq=%v", label, n, seq)
		}
	}
	// 收口之后窗口也必须关掉（前端才不会一直「生成中」）
	if mgr.bus.IsProducing("w1", "s3") {
		t.Errorf("任务全部消费完，producing 窗口却还开着")
	}
}

// TestReviewPanic_StillClosesWindowAndReleases P1-4：评审钩子 panic 后三件收口都必须完成。
func TestReviewPanic_StillClosesWindowAndReleases(t *testing.T) {
	for _, async := range []bool{false, true} { // 同步（drain goroutine）与异步（评审池）两条路径同契约
		t.Run(strconv.FormatBool(async), func(t *testing.T) {
			mgr, agent, f, w, closeFn := poolFixture(t, 2)
			defer closeFn()
			mgr.SetReviewAsync(async)
			sid := "s-rv" + strconv.FormatBool(async)
			mustEnsureW(t, f, sid, "w1")
			key := keyOf("w1", sid)
			mgr.SetTaskDoneCallback(func(workerID, sessionID, taskID string) *ReviewOutcome {
				panic("评审服务炸了")
			})

			var doneFrames int
			done := make(chan struct{}, 4)
			unsub := mgr.bus.Subscribe("w1", sid, func(e agentsvc.AgentEvent) {
				if e.Name == agentsvc.DONE {
					doneFrames++
					select {
					case done <- struct{}{}:
					default:
					}
				}
			})
			defer unsub()

			if code, _, _ := submitAsync(mgr, w, newReq(w, sid, "A")); code != SubmitOK {
				t.Fatalf("提交失败：code=%d", code)
			}
			agent.runUntil("A", 3*time.Second)
			agent.release()

			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatalf("评审 panic 后客户端再没收到 DONE：前端会永远停在「生成中」")
			}
			waitLeaseFree(t, mgr, key, 5*time.Second)
			// 孤儿窗口的代价是双份的：evictIdle 只回收非 producing 总线（缓冲+订阅永不释放），
			// 且 IsProducingAny 会让整个 worker 恒报忙碌。
			deadline := time.Now().Add(5 * time.Second)
			for mgr.bus.IsProducing("w1", sid) && time.Now().Before(deadline) {
				time.Sleep(20 * time.Millisecond)
			}
			if mgr.bus.IsProducing("w1", sid) {
				t.Fatalf("评审 panic 后 producing 窗口成为孤儿")
			}
			if n := mgr.bus.IsProducingAny("w1"); n {
				t.Fatalf("该会话窗口已关，worker 级 IsProducingAny 仍报忙")
			}
			// 会话必须还能接活：再来一条要正常跑完
			if code, _, _ := submitAsync(mgr, w, newReq(w, sid, "C")); code != SubmitOK {
				t.Fatalf("panic 后提交应仍被接纳：code=%d", code)
			}
			agent.runUntil("C", 5*time.Second)
			agent.release()
			waitConsumed(t, mgr, agent, "w1", sid, 8*time.Second)
		})
	}
}

// TestTaskPanic_StillClosesWindowAndReleases P1-4 的另一半：任务执行途中 panic（runOne 的 recover
// 会吞下它并把该任务置 failed），会话仍须完整收口——关窗、交还归属、接下一条。
//
// 这里刻意用「任务 panic」而不是「drain 自己 panic」：drain 循环体里除 runOne 外全是我们可控的
// 调用，没有一条真实路径会炸；为测试在生产代码里塞一个 panic 钩子，代价大于收益。
// drain 自身那层 recover（窗口已开、runOne 之外炸掉）改由 TestFence_DrainRecoversAfterWindowOpen 钉住。
func TestTaskPanic_StillClosesWindowAndReleases(t *testing.T) {
	mgr, agent, f, w, closeFn := poolFixture(t, 2)
	defer closeFn()
	mustEnsure(t, f, "s4")
	key := keyOf("w1", "s4")
	agent.panicOn = "BOOM"

	if code, _, _ := submitAsync(mgr, w, newReq(w, "s4", "BOOM")); code != SubmitOK {
		t.Fatalf("提交失败：code=%d", code)
	}
	waitLeaseFree(t, mgr, key, 5*time.Second)
	if mgr.bus.IsProducing("w1", "s4") {
		t.Fatalf("任务 panic 后 producing 窗口没关")
	}
	// panic 的那条按既有语义停在 failed，但会话本身必须还能接活
	if code, _, _ := submitAsync(mgr, w, newReq(w, "s4", "D")); code != SubmitOK {
		t.Fatalf("panic 后提交应仍被接纳：code=%d", code)
	}
	agent.panicOn = ""
	agent.runUntil("D", 5*time.Second)
	agent.release()
	waitConsumed(t, mgr, agent, "w1", "s4", 8*time.Second)
	waitLeaseFree(t, mgr, key, 8*time.Second)
}

// TestShutdown_WakesWindowWaiter 优雅关闭必须能把「等窗口」的 drain 叫醒：否则一个永不关窗的
// 持有者会把 Ctrl-C 挂死（wg.Wait 在等它，它在等一个不会来的事件）。
func TestShutdown_WakesWindowWaiter(t *testing.T) {
	old := windowWaitBudget
	windowWaitBudget = time.Hour // 故意设成不可用的长度：只能靠 quit 醒来
	defer func() { windowWaitBudget = old }()

	mgr, _, f, w, closeFn := poolFixture(t, 2)
	defer closeFn()
	mustEnsure(t, f, "s5")
	key := keyOf("w1", "s5")
	if !mgr.bus.StartProducing("w1", "s5") {
		t.Fatalf("夹具未能占据 producing 窗口")
	}
	if code, _, _ := submitAsync(mgr, w, newReq(w, "s5", "A")); code != SubmitOK {
		t.Fatalf("提交失败：code=%d", code)
	}
	deadline := time.Now().Add(400 * time.Millisecond)
	for leaseOf(mgr, key) == 0 && time.Now().Before(deadline) { // 等 drain 认领并卡在窗口上
		time.Sleep(10 * time.Millisecond)
	}
	if leaseOf(mgr, key) == 0 {
		t.Fatalf("前置未建立：drain 没有卡在等待窗口上")
	}

	returned := make(chan struct{})
	go func() { mgr.Shutdown(); close(returned) }()
	select {
	case <-returned:
	case <-time.After(3 * time.Second):
		t.Fatalf("Shutdown 3s 内没返回：等窗口的 drain 没被 quit 叫醒，进程杀不掉")
	}
	waitLeaseFree(t, mgr, key, 2*time.Second)
}

// TestBus_ProducingIdleLifecycle 关窗信号的完整生命周期。
// 漏掉「换新的空通道」这一步的后果是下一次的等待会立刻返回、于是一边 StartProducing 失败
// 一边自旋，把预算花在忙等上。
func TestBus_ProducingIdleLifecycle(t *testing.T) {
	bus := &SessionOutputBus{}
	if got := bus.ProducingIdle("w", "s"); got != nil {
		t.Errorf("未生产时不该给出等待信号，实际非 nil")
	}
	if !bus.StartProducing("w", "s") {
		t.Fatalf("StartProducing 应成功")
	}
	idle1 := bus.ProducingIdle("w", "s")
	if idle1 == nil {
		t.Fatalf("生产中必须给出关窗信号")
	}
	bus.EndProducing("w", "s")
	select {
	case <-idle1:
	default:
		t.Errorf("EndProducing 没有关闭上一轮的信号通道")
	}
	if got := bus.ProducingIdle("w", "s"); got != nil {
		t.Errorf("关窗后信号必须置 nil（否则等的是一个已经过去的信号）")
	}

	bus.StartProducing("w", "s")
	idle2 := bus.ProducingIdle("w", "s")
	if idle2 == nil {
		t.Fatalf("第二轮生产中缺少信号")
	}
	select {
	case <-idle2:
		t.Fatalf("新一轮窗口复用了已关闭的通道：等待方会立刻醒来空转")
	default:
	}
	// Remove（会话删除）也必须关掉仍开着的窗口信号，否则等它放开的 drain 只能等满自己的预算
	bus.Remove("w", "s")
	select {
	case <-idle2:
	case <-time.After(time.Second):
		t.Errorf("Remove 没有关闭仍开着的窗口信号")
	}
	if bus.IsProducing("w", "s") {
		t.Errorf("Remove 之后该会话不应仍在生产中")
	}
}

// TestBus_ClearAllClosesWindows 服务关闭清场时不能留下开着的窗口（否则等窗者白等预算）。
func TestBus_ClearAllClosesWindows(t *testing.T) {
	bus := &SessionOutputBus{}
	bus.StartProducing("w", "s1")
	idle := bus.ProducingIdle("w", "s1")
	if idle == nil {
		t.Fatalf("缺少关窗信号")
	}
	bus.ClearAll()
	select {
	case <-idle:
	case <-time.After(time.Second):
		t.Errorf("ClearAll 没有关闭窗口信号")
	}
}

// fenceSource 读本包某个非测试文件的源码（静态围栏用）。
func fenceSource(t *testing.T, name string) string {
	t.Helper()
	// 绝对路径直接放行：行尾阳性对照要喂「同一份正文的 LF 与 CRLF 两份」（fence_line_ending_test.go），
	// 那两份只能落在 t.TempDir() 里；相对路径的既有调用方行为不变。
	p := name
	if !filepath.IsAbs(p) {
		p = filepath.Join(fenceDir(t), name)
	}
	src, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("Read %s: %v", name, err)
	}
	return strings.ReplaceAll(string(src), "\r\n", "\n") // 仓库是 CRLF：不先归一化，带 \n 的锚点会静默不匹配
}

// fenceDir 本包目录（go test 的工作目录就是包目录，但显式 Abs 以免依赖隐式约定）。
func fenceDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(".")
	if err != nil {
		t.Fatalf("Abs: %v", err)
	}
	return dir
}

// chatSessionSrc 把调度层/会话管理/收口三个同包文件的源码拼成一份给围栏用。
//
// 为什么按前缀取而不是写死文件名：chat_session_manager.go 越过体量围栏后按职责拆成了三个文件，
// 写死单个文件名的围栏会在拆分当天「找不到函数」而红，或者更糟 —— 悄悄只覆盖剩下那一半。
// 按前缀取则只多不少，之后再有搬运也不需要改围栏。
func chatSessionSrc(t *testing.T) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(fenceDir(t), "chat_session*.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("没有找到 chat_session*.go：围栏已失去被测代码（err=%v）", err)
	}
	var sb strings.Builder
	for _, p := range files {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("Read %s: %v", p, err)
		}
		sb.WriteString(strings.ReplaceAll(string(b), "\r\n", "\n"))
		sb.WriteString("\n\n")
	}
	return sb.String()
}

// funcBody 切出某个函数体的源码（从它的签名行到下一个顶层 func 之前）。
func funcBody(t *testing.T, src, sig string) string {
	t.Helper()
	i := strings.Index(src, sig)
	if i < 0 {
		t.Fatalf("找不到函数 %q：围栏的锚点已随重构失效", sig)
	}
	rest := src[i+len(sig):]
	if j := strings.Index(rest, "\nfunc "); j >= 0 {
		return rest[:j]
	}
	return rest
}

// TestFence_FinishReviewClosesWindowBeforeReleasingLease 静态钉住收口顺序。
// 行为用例（TestTeardownGap_*）要撞上时序才看得见，这条在读代码阶段就拦住「顺手把复位挪回前面」。
func TestFence_FinishReviewClosesWindowBeforeReleasingLease(t *testing.T) {
	src := chatSessionSrc(t)
	body := funcBody(t, src, "func (m *ChatSessionManager) finishReview(")
	open := strings.Index(body, "m.bus.EndProducing(")
	give := strings.Index(body, "m.releaseLease(")
	if open < 0 || give < 0 {
		t.Fatalf("收口缺少关窗或交还令牌的调用：EndProducing@%d releaseLease@%d", open, give)
	}
	if open > give {
		t.Errorf("必须先关 producing 窗口再交还归属令牌（否则新提交会撞上必然失败的 StartProducing）")
	}
	if strings.Index(body, "PendingCount(") < give {
		t.Errorf("交还令牌之后必须补看 pending（收口途中落库的那条要靠它续跑，否则等于吞消息）")
	}
	if strings.Contains(body, "dispatching") {
		t.Errorf("收口里不应再出现布尔式复位")
	}
}

// enclosingFuncSig 往上找到包住第 i 行的顶层 func 签名（静态围栏用它把一行代码归到它的函数）。
func enclosingFuncSig(lines []string, i int) string {
	for j := i; j >= 0; j-- {
		if strings.HasPrefix(lines[j], "func ") {
			return lines[j]
		}
	}
	return ""
}

// TestFence_ProducingReadsAreLocked 布尔裸读 producing 是数据竞争，也是一切「过期 false」的来源。
func TestFence_ProducingReadsAreLocked(t *testing.T) {
	src := fenceSource(t, "session_output_bus.go")
	for _, sig := range []string{
		"func (b *SessionOutputBus) IsProducing(",
		"func (b *SessionOutputBus) ProducingIdle(",
		"func (b *SessionOutputBus) HasBuffer(",
	} {
		body := funcBody(t, src, sig)
		if !strings.Contains(body, "sb.mu.Lock()") {
			t.Errorf("%s 未持 sb.mu 读窗口状态", sig)
		}
	}
	// 写侧同理：任何一处直接赋值 producing 都必须待在加了 sb.mu 的函数里。
	// 这里按「所在函数」判定而不是「之前的文本」：曾用 src[:行号] 判前缀，行号不是字节偏移，
	// 于是除首行外全都拿不到 Lock() —— 一条把被测代码换成任何别的写法都会红的围栏等于没围栏。
	lines := strings.Split(src, "\n")
	for i, line := range lines {
		tline := strings.TrimSpace(line)
		if !strings.HasPrefix(tline, "sb.producing =") {
			continue
		}
		sig := enclosingFuncSig(lines, i)
		if sig == "" {
			t.Errorf("producing 赋值不在任何函数内，围栏无法判定它的锁：%s", tline)
			continue
		}
		if !strings.Contains(funcBody(t, src, sig), "sb.mu.Lock()") {
			t.Errorf("producing 赋值未持锁：%s（%s）", tline, sig)
		}
	}
}

// TestFence_NoBareDispatchingFlag 归属令牌迁移必须彻底：留着布尔就是留着「无主覆盖」的入口。
func TestFence_NoBareDispatchingFlag(t *testing.T) {
	dir, err := filepath.Abs(".")
	if err != nil {
		t.Fatalf("Abs: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	var hits []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("Read %s: %v", name, err)
		}
		for i, line := range strings.Split(strings.ReplaceAll(string(src), "\r\n", "\n"), "\n") {
			// 注释里提旧标志是本次改造的说明文字（「取代原先的 dispatching bool」），不是残留代码；
			// 不先剥掉注释，这条围栏会在自己同事的 doc comment 上恒红 —— 恒红的围栏等于没有围栏。
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			for _, pat := range []string{"dispatching ", "dispatching =", "dispatching bool", ".dispatching"} {
				if strings.Contains(line, pat) {
					hits = append(hits, name+":"+strconv.Itoa(i+1)+" "+strings.TrimSpace(line))
					break
				}
			}
		}
	}
	if len(hits) > 0 {
		t.Errorf("dispatching 布尔标志必须已被归属令牌（inbox.lease）取代：\n  %s", strings.Join(hits, "\n  "))
	}
}

// TestFence_DrainWindowFailureReleasesLease drain 打不开窗口时唯一的出路是「交还归属」，
// 而不是原样 return（那正是本次要修的 wedge）。
func TestFence_DrainWindowFailureReleasesLease(t *testing.T) {
	src := chatSessionSrc(t)
	drain := funcBody(t, src, "func (m *ChatSessionManager) drain(")
	if strings.Contains(drain, "m.bus.StartProducing(") {
		t.Errorf("drain 里不该再直接 StartProducing：窗口获取必须走 openProducingWindow（失败路径会交还归属）")
	}
	wait := funcBody(t, src, "func (m *ChatSessionManager) openProducingWindow(")
	giveUp := strings.Index(wait, "remaining <= 0")
	if giveUp < 0 {
		t.Fatalf("等待窗口缺少预算判据 remaining <= 0：一个永不放开的持有者会把 drain 挂死")
	}
	release := strings.Index(wait[giveUp:], "m.releaseLease(")
	if release < 0 {
		t.Fatalf("等待预算到点后没有交还归属令牌：会话将永久标忙，Submit/ContinueTask/ResumeAll 全被挡")
	}
	// 判「中间隔着什么」而不是「隔了多少个字符」：超时日志是一串很长的中文，按字符距离会误判，
	// 而真正致命的变异是把 releaseLease 挪进下面的 select（那样它就只在有人关窗时才执行）。
	if between := wait[giveUp : giveUp+release]; strings.Contains(between, "case ") || strings.Contains(between, "select") {
		t.Errorf("预算到点后必须立刻交还归属，中间不得插入 select：\n%s", between)
	}
	if !strings.Contains(wait, "idle == nil") {
		t.Errorf("StartProducing 失败到取信号之间窗口可能恰好放开；不判 idle == nil 就会在 nil 通道上睡满整个预算")
	}
	if !strings.Contains(wait, "<-m.quit") {
		t.Errorf("等窗口必须可被优雅关闭叫醒，否则 Shutdown 会被一个永不关窗的持有者挂死")
	}
	// 单飞的三个入口都必须经 takeLeaseIfFree 认领，不得再有裸置位
	for _, sig := range []string{
		"func (m *ChatSessionManager) Submit(",
		"func (m *ChatSessionManager) ContinueTask(",
		"func (m *ChatSessionManager) ResumeAll(",
	} {
		body := funcBody(t, src, sig)
		if !strings.Contains(body, "takeLeaseIfFree(") || !strings.Contains(body, "m.dispatch(") {
			t.Errorf("%s 未经归属令牌认领或没把令牌传给 dispatch", sig)
		}
	}
}

// TestFence_DrainRecoversAfterWindowOpen 「窗口一开，收口就必须已经挂上」。
//
// drain 里 runOne 之外的调用没有一条真实路径会 panic（runOne 自己已经 recover），所以这条不变量
// 没法用行为用例造出来 —— 为它往生产代码里塞一个测试钩子，代价大于收益，改由静态围栏钉住。
func TestFence_DrainRecoversAfterWindowOpen(t *testing.T) {
	src := chatSessionSrc(t)
	drain := funcBody(t, src, "func (m *ChatSessionManager) drain(")
	open := strings.Index(drain, "m.openProducingWindow(")
	rec := strings.Index(drain, "recover()")
	if open < 0 {
		t.Fatalf("drain 已不再经 openProducingWindow 开窗口")
	}
	if rec < 0 {
		t.Fatalf("drain 缺少带 recover 的收口 defer：窗口开着之后任何 panic 都会留下孤儿窗口")
	}
	if rec < open {
		t.Errorf("recover defer 挂在开窗口之前（defer 是后注册先执行，窗口打开那一刻它必须已生效）")
	}
	if !strings.Contains(drain[rec:], "m.finishReview(") {
		t.Errorf("recover 分支必须走同一条收口 finishReview（关窗 + 交还归属 + 续跑），不能只记日志")
	}
}

// 编译期兜底：本文件用到的 DAO 类型确实来自被测路径（防止夹具漂移后测试静默少跑）。
var _ = daosvc.TaskRow{}
