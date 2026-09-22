package chat

// 优雅关闭的期限（P1-5）。
//
// 原缺陷：Shutdown 里是 `m.wg.Wait()` + `reviewPool.Wait()`，两条都**没有期限**。
// 在本项目这不是理论问题：默认参数允许几十小时的长任务（6a40b00），而只要有一条 wedge 路径
// （producing 窗口永不关闭、评审钩子吊在模型上、SSE 写不出去……），Ctrl-C 就杀不掉进程，
// 表现是「服务停不下来，只能强杀 + 可能损坏的收尾」。
//
// 口径（两条都得守住，缺一条就是换了个方向的 bug）：
//   - 有期限：卡住的在飞工作不能把关闭挂住；
//   - 期限不是截断：预算内跑得完的正常收尾必须照跑完，不能为了「一定按时返回」提前撒手。
// 所以两条测试方向相反：一条造死锁、一条造「慢但会好」。
//
// 时序口径沿用 P0-1/P0-2：可能卡住的那次调用放进带超时的 goroutine 里跑（shutdownWithin），
// 直接量它的耗时会在被变异成「没有期限」时让测试二进制挂到 go test 超时才红 —— 那等于没有守门人。

import (
	"strings"
	"testing"
	"time"
)

// withShutdownBudget 临时改小优雅关闭预算；返回还原函数。
func withShutdownBudget(t *testing.T, d time.Duration) {
	t.Helper()
	old := shutdownWaitBudget
	shutdownWaitBudget = d
	t.Cleanup(func() { shutdownWaitBudget = old })
}

// shutdownWithin 在 within 内跑完 mgr.Shutdown()，返回是否按时收手。
//
// 超时后不强行打断它（Shutdown 没有可取消的语义），只把结论交回断言：那条留在后台的 goroutine
// 正是「会卡住的在飞 drain」本身，由调用方在 t.Cleanup 里放行令牌收摊。
func shutdownWithin(m *ChatSessionManager, within time.Duration) bool {
	returned := make(chan struct{})
	go func() { m.Shutdown(); close(returned) }()
	select {
	case <-returned:
		return true
	case <-time.After(within):
		return false
	}
}

// TestShutdown_ReturnsWhileDrainIsWedged 在飞 drain 永不收手时，关闭必须在预算内放弃等待。
func TestShutdown_ReturnsWhileDrainIsWedged(t *testing.T) {
	const budget = 300 * time.Millisecond
	withShutdownBudget(t, budget)

	mgr, agent, f, w, closeFn := poolFixture(t, 2)
	defer closeFn()
	mustEnsure(t, f, "s20")
	// 任务提交后 drain 会卡在令牌上不放（等价于吊在模型调用里的一条在飞轮次）。
	if code, _, _ := submitAsync(mgr, w, newReq(w, "s20", "B")); code != SubmitOK {
		t.Fatalf("提交失败：code=%d", code)
	}
	if !agent.awaitEntry("B", 3*time.Second) {
		t.Fatalf("前置未建立：drain 没有进入执行体")
	}
	t.Cleanup(agent.release) // 放行那个卡住的 goroutine，别把它带进下一条测试

	start := time.Now()
	if !shutdownWithin(mgr, 5*time.Second) {
		t.Fatalf("Shutdown 没有在 5s 内返回：等待仍然无期限（预算 %v 未生效）", budget)
	}
	elapsed := time.Since(start)
	if elapsed < budget {
		t.Errorf("Shutdown 只等了 %v（预算 %v）：提前撒手等于截断正常收尾", elapsed, budget)
	}
	// 超时那一刻那轮必须**还卡着** —— 否则「按时返回」是假象（其实是任务碰巧自己跑完了）。
	// 用归属令牌判定而不是 agent.seq：seq 在 entry 时就记了一笔，区分不了「进去」和「跑完」。
	if got := mgr.strandedSessions(); len(got) == 0 {
		t.Errorf("Shutdown 返回时已经没有滞留会话：那轮其实跑完了，本条没测到 wedge")
	}
}

// TestShutdown_StillWaitsForSlowButHealthyDrain 有期限不等于提前放弃：预算内跑得完的必须跑完。
//
// 这条是上一条的镜像。只写「超时能返回」的话，把预算改成 0 也能全绿 —— 那就是把 wedge 修成了
// 「优雅关闭不再优雅」，评审链和落库收尾会被无声截断。
func TestShutdown_StillWaitsForSlowButHealthyDrain(t *testing.T) {
	withShutdownBudget(t, 10*time.Second)

	mgr, agent, f, w, closeFn := poolFixture(t, 2)
	defer closeFn()
	mustEnsure(t, f, "s21")
	if code, _, _ := submitAsync(mgr, w, newReq(w, "s21", "B")); code != SubmitOK {
		t.Fatalf("提交失败：code=%d", code)
	}
	if !agent.awaitEntry("B", 3*time.Second) {
		t.Fatalf("前置未建立：drain 没有进入执行体")
	}
	// 让它在关闭开始后才收手：等待必须真的等到它跑完，而不是按点放弃。
	time.Sleep(200 * time.Millisecond)
	go func() { time.Sleep(300 * time.Millisecond); agent.release() }()

	if !shutdownWithin(mgr, 8*time.Second) {
		t.Fatalf("Shutdown 没有在 8s 内返回：健康的在飞轮次也会把关闭挂住")
	}
	// 「等到跑完」只能靠减法计数判定。seq 记录的是**进入**（append 在阻塞之前），把预算变异成
	// 「不等」（deadline 取当下）时那轮照样进过执行体、len(seq) 照样是 1，PendingCount 也看不到
	// 正在跑的那条（它只数未开始的）—— 于是这条镜像用例整条绿着漏掉了 M5。
	if n := agent.inFlight(); n != 0 {
		t.Errorf("Shutdown 返回时仍有 %d 个在飞调用：有期限被改成了「不等」，评审与落库收尾会被截断", n)
	}
	var stranded []string
	deadline := time.Now().Add(2 * time.Second)
	for {
		stranded = mgr.strandedSessions()
		if len(stranded) == 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(stranded) != 0 {
		t.Errorf("关闭返回后仍报滞留会话 %v：归属令牌没有随收尾交还", stranded)
	}
	if n := mgr.owner.Tasks().PendingCount("w1", "s21"); n != 0 {
		t.Errorf("关闭后仍有 %d 条 pending，说明收尾被截断", n)
	}
}

// TestStrandedSessions_NamesLeaseHolders 超时日志必须点得出卡在哪个会话。
// 没有这份明细，「优雅关闭超时」是一条无法行动的告警：只知道没关成，不知道谁不放。
func TestStrandedSessions_NamesLeaseHolders(t *testing.T) {
	mgr, agent, f, w, closeFn := poolFixture(t, 2)
	defer closeFn()
	mustEnsure(t, f, "s22")
	mustEnsure(t, f, "s23")
	if code, _, _ := submitAsync(mgr, w, newReq(w, "s22", "C")); code != SubmitOK {
		t.Fatalf("提交失败：code=%d", code)
	}
	if !agent.awaitEntry("C", 3*time.Second) {
		t.Fatalf("前置未建立：drain 没有进入执行体")
	}
	t.Cleanup(agent.release)

	// 轮询而不是立刻断言：令牌是 drain 认领后才挂上的，但 awaitEntry 已保证它进到了执行体。
	var got []string
	deadline := time.Now().Add(2 * time.Second)
	for {
		got = mgr.strandedSessions()
		if len(got) > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(got) != 1 {
		t.Fatalf("应恰好列出 1 个滞留会话，实际 %v", got)
	}
	if want := strings.ReplaceAll(keyOf("w1", "s22"), "\x00", "/"); got[0] != want {
		t.Errorf("滞留明细应是 worker/session（裸 \\x00 分隔在日志里读不出边界），实际 %q", got[0])
	}

	agent.release()
	waitConsumed(t, mgr, agent, "w1", "s22", 8*time.Second)
	waitLeaseFree(t, mgr, keyOf("w1", "s22"), 8*time.Second)
	if got := mgr.strandedSessions(); len(got) != 0 {
		t.Errorf("令牌交还后不应再列出滞留会话，实际 %v", got)
	}
}

// TestFence_ShutdownWaitsAreBounded 静态钉住「关闭路径上没有无期限的等待」。
func TestFence_ShutdownWaitsAreBounded(t *testing.T) {
	src := fenceSource(t, "chat_session_manager.go")
	body := funcBody(t, src, "func (m *ChatSessionManager) Shutdown()")
	for _, bare := range []string{"m.wg.Wait()", "reviewPool.Wait()"} {
		if strings.Contains(body, bare) {
			t.Errorf("Shutdown 里有无期限的等待 %s：一次 wedge 就会让 Ctrl-C 杀不掉进程", bare)
		}
	}
	for _, want := range []string{"waitWithin(&m.wg, time.Until(deadline))", "WaitWithin(time.Until(deadline))"} {
		if !strings.Contains(body, want) {
			t.Errorf("Shutdown 缺少有界等待 %s", want)
		}
	}
	// 两段必须共用同一个 deadline：各自 `Add(shutdownWaitBudget)` 会把总时长翻倍，
	// 而调用方（HTTP server 优雅关闭）容忍的是固定的总时长。
	if n := strings.Count(body, "time.Now().Add("); n != 1 {
		t.Errorf("两处等待各自取预算会把关闭总时长翻倍：实际有 %d 处取时", n)
	}
	if n := strings.Count(body, "time.Until(deadline)"); n != 2 {
		t.Errorf("两段等待都要按剩余时间收口（time.Until(deadline)），实际 %d 处", n)
	}

	helper := funcBody(t, src, "func waitWithin(")
	for _, want := range []string{"g.Wait()", "time.After"} {
		if !strings.Contains(helper, want) {
			t.Errorf("waitWithin 缺少 %s：它自己就会变成新的无期限等待", want)
		}
	}
	// 等待必须发生在另一个 goroutine 里，否则 select 的超时分支根本拿不到控制权。
	if !strings.Contains(helper, "go func()") {
		t.Errorf("waitWithin 必须把 g.Wait() 放进独立 goroutine，否则超时分支永远轮不到")
	}
	// 明细函数不能瞎报：只列还持有归属令牌的那会话。
	disp := fenceSource(t, "chat_session_dispatch.go")
	stranded := funcBody(t, disp, "func (m *ChatSessionManager) strandedSessions()")
	if !strings.Contains(stranded, "ib.lease") {
		t.Errorf("strandedSessions 必须按归属令牌判定滞留（lease != 0）")
	}
	if !strings.Contains(stranded, "ib.mu.Lock()") {
		t.Errorf("strandedSessions 读 lease 未持锁：日志路径上的数据竞争")
	}
}
