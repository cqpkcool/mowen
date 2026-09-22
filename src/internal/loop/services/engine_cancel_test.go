package services_test

import (
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/dao/impl"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/services"
)

// gateLS 受控 LoopSession：首轮 ModelStep 阻塞在 release 上，令 run 确定性地处于「在飞」状态，
// 覆盖 Cancel/取消通道在运行期被调用的路径。
type gateLS struct {
	release chan struct{}
	// blockFirst 前 N 次 ModelStep 都阻塞（默认只堵首轮）。并发跑两个 run 的测试要用它，
	// 否则第二个 run 秒完、通道提前注销，「只取消一个键」那条断言就变成空断言。
	blockFirst int

	mu sync.Mutex
	n  int
}

func (s *gateLS) ModelStep(userText string) (*model.ChatResponse, error) {
	s.mu.Lock()
	s.n++
	blocked := s.n <= max(1, s.blockFirst)
	s.mu.Unlock()
	if blocked {
		<-s.release
	}
	return &model.ChatResponse{Content: "最终答案"}, nil
}
func (s *gateLS) ToolStep(calls []model.ToolCall) (bool, string, error) { return false, "", nil }
func (s *gateLS) SessionID() string                                     { return "sess-gate" }
func (s *gateLS) Close()                                                {}

func setupGateEngine(t *testing.T, wid string, ls *gateLS) (eng *services.Engine, cleanup func()) {
	t.Helper()
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	db := ds.DB()
	db.SetMaxOpenConns(4)
	now := time.Now().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		wid, wid, "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
		t.Fatal(err)
	}
	g, n, e, r, rn := loopdao.NewSqliteLoopDaos(db)
	if err := loopdao.SeedDefaultAgentLoop(db, wid, loopdao.WorkerConfig{}); err != nil {
		t.Fatal(err)
	}
	agent := &fakeAgentLoop{ls: ls}
	w := &daosvc.Worker{ID: wid, Name: "t", Mode: "assistant", ModelConfig: "{}"}
	eng = services.NewEngine(services.Deps{
		Agent: agent, Workers: &fakeWorkers{w: w}, Sessions: &fakeSessions{},
		Loops: g, Nodes: n, Edges: e, Runs: r, NodeRuns: rn,
	}, services.DefaultParams())
	return eng, func() { ds.Close() }
}

// awaitFinished 轮询 run 直到离开 running 态或超时。
func awaitFinished(t *testing.T, dao loopdao.LoopRunDao, id string) *loopdao.LoopRun {
	t.Helper()
	deadline := time.After(15 * time.Second)
	for {
		got, err := dao.FindByID(id)
		if err == nil && got != nil && got.Status != loopdao.LoopStatusRunning {
			return got
		}
		select {
		case <-deadline:
			t.Fatalf("run %s 未在超时内收尾", id)
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// TestCancelManualRunNoPanic 回归：手动 run（RunOptions 未提供 CancelCh）时，Cancel(runID)
// 不得因索引里的 nil channel 触发 close(nil) panic；run 应正常完成，且 totalCalls 由引擎回写。
func TestCancelManualRunNoPanic(t *testing.T) {
	ls := &gateLS{release: make(chan struct{})}
	eng, cleanup := setupGateEngine(t, "w-cancel-nil", ls)
	defer cleanup()

	run, err := eng.RunForWorkerAsync("w-cancel-nil", "任务", "", services.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}

	// Cancel 命中「在飞但通道为 nil」的 run：修复前此处 close(nil) panic 直接杀死测试进程。
	eng.Cancel(run.ID)
	close(ls.release)

	got := awaitFinished(t, eng.Runs(), run.ID)
	if got.Status != loopdao.LoopStatusDone {
		t.Fatalf("无取消通道的 run 应正常完成，实际 status=%s err=%s", got.Status, got.ErrorMsg)
	}
	if got.TotalCalls < 1 {
		t.Fatalf("run.TotalCalls 应回写实际模型调用次数，实际=%d", got.TotalCalls)
	}
}

// TestCancelWithChannelAbortsRun 回归：提供 CancelCh 的运行，Cancel(runID) 关闭通道后
// run 以 aborted 干净收尾（与 CancelByWorker 语义一致）。
func TestCancelWithChannelAbortsRun(t *testing.T) {
	ls := &gateLS{release: make(chan struct{})}
	eng, cleanup := setupGateEngine(t, "w-cancel-ch", ls)
	defer cleanup()

	ch := make(chan struct{})
	run, err := eng.RunForWorkerAsync("w-cancel-ch", "任务", "", services.RunOptions{CancelCh: ch})
	if err != nil {
		t.Fatal(err)
	}
	eng.Cancel(run.ID) // 关闭 ch：run 在下一个 mustAbort 检查点收敛为 aborted
	close(ls.release)

	got := awaitFinished(t, eng.Runs(), run.ID)
	if got.Status != loopdao.LoopStatusAborted {
		t.Fatalf("取消后应以 aborted 收尾，实际=%s", got.Status)
	}
}

// TestCancelIsIdempotentUnderConcurrentCallers 回归 2026-09-21 的 `panic: close of closed
// channel`：一次「停止」会同时触发调用方的 CancelByKey 与 HTTP 层的 CancelByWorker
// （画布上还有 Cancel(runID)），三者指向**同一个**通道。close 必须只发生一次。
//
// 关闭动作已收拢到 Engine.closeCancel（先从三个索引摘除、再 close，两步同在 e.mu 里），
// 摘不到就是空操作。任何一路改回「先看 <-ch 再 close」都会让本测试直接 panic 掉测试进程，
// 这就是它比 err 断言更硬的地方。
func TestCancelIsIdempotentUnderConcurrentCallers(t *testing.T) {
	ls := &gateLS{release: make(chan struct{})}
	eng, cleanup := setupGateEngine(t, "w-cancel-race", ls)
	defer cleanup()

	ch := make(chan struct{})
	key := services.CancelKey("w-cancel-race", "s-race")
	run, err := eng.RunForWorkerAsync("w-cancel-race", "任务", "s-race",
		services.RunOptions{CancelCh: ch, CancelKey: key})
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	start := make(chan struct{}) // 齐发栅栏：24 路取消同一瞬间撞上，双关窗口拉到最大
	for i := 0; i < 8; i++ {
		wg.Add(3)
		go func() { defer wg.Done(); <-start; eng.Cancel(run.ID) }()
		go func() { defer wg.Done(); <-start; eng.CancelByWorker("w-cancel-race") }()
		go func() { defer wg.Done(); <-start; eng.CancelByKey(key) }()
	}
	close(start)
	wg.Wait()

	select {
	case <-ch:
	default:
		t.Fatal("三路并发取消后通道仍未关闭：没有任何一家真正执行了取消")
	}
	close(ls.release)
	if got := awaitFinished(t, eng.Runs(), run.ID); got.Status != loopdao.LoopStatusAborted {
		t.Fatalf("取消后应以 aborted 收尾，实际=%s", got.Status)
	}
	// run 已收尾、索引已注销：再取消必须是空操作（不得 panic，也不得误关后来的同名键）。
	eng.CancelByKey(key)
	eng.Cancel(run.ID)
	eng.CancelByWorker("w-cancel-race")
}

// TestCancelByKeyOnlyHitsItsOwnRun 键寻址的爆炸半径：只按 (worker, session) 取消，
// 不能顺手打掉同 worker 其他会话的在飞运行（对话区「停止一个会话」的语义）。
func TestCancelByKeyOnlyHitsItsOwnRun(t *testing.T) {
	ls := &gateLS{release: make(chan struct{}), blockFirst: 2} // 两个 run 都堵在飞
	eng, cleanup := setupGateEngine(t, "w-cancel-key", ls)
	defer cleanup()

	mine, theirs := make(chan struct{}), make(chan struct{})
	run, err := eng.RunForWorkerAsync("w-cancel-key", "任务", "",
		services.RunOptions{CancelCh: mine, CancelKey: services.CancelKey("w-cancel-key", "s-a")})
	if err != nil {
		t.Fatal(err)
	}
	// 同 worker 的另一次运行（另一会话）：不该被 s-a 的取消波及。
	other, err := eng.RunForWorkerAsync("w-cancel-key", "任务2", "",
		services.RunOptions{CancelCh: theirs, CancelKey: services.CancelKey("w-cancel-key", "s-b")})
	if err != nil {
		t.Fatal(err)
	}
	eng.CancelByKey(services.CancelKey("w-cancel-key", "s-a"))

	select {
	case <-mine:
	default:
		t.Fatal("目标 run 的通道未关闭")
	}
	select {
	case <-theirs:
		t.Fatal("CancelByKey 打掉了别的会话：键寻址失去了爆炸半径")
	default:
	}
	close(ls.release)
	if got := awaitFinished(t, eng.Runs(), run.ID); got.Status != loopdao.LoopStatusAborted {
		t.Fatalf("被取消的 run 应 aborted，实际=%s", got.Status)
	}
	if got := awaitFinished(t, eng.Runs(), other.ID); got.Status != loopdao.LoopStatusDone {
		t.Fatalf("未被取消的 run 应正常 done，实际=%s/%s", got.Status, got.ErrorMsg)
	}
}

// TestCallersMustNotCloseEngineChannels 静态围栏：取消通道的关闭者全进程只能有引擎一个。
// 调用方（聊天主链路）一旦又写回 close(cancelCh)，与 CancelByWorker 撞车就是
// 进程级 panic——这类回归编译器抓不到、单跑一次也不一定复现，所以按源码文本钉死。
// 清单里的文件都要求存在：调用方被删除时（团队编排已随模块下线）同步删掉该项，
// 否则围栏会静默失去对象。
func TestCallersMustNotCloseEngineChannels(t *testing.T) {
	for _, f := range []struct{ path, name string }{
		{"../../web/handler/worker_handler.go", "聊天主链路 RunChat"},
	} {
		b, err := os.ReadFile(f.path)
		if err != nil {
			t.Fatalf("读不到 %s（文件被挪走，围栏也就失效了）：%v", f.path, err)
		}
		src := string(b)
		if strings.Contains(src, "close(cancelCh)") {
			t.Fatalf("%s 又自己 close 取消通道了：引擎的 CancelByWorker 也关同一个通道，会 panic", f.name)
		}
		if !strings.Contains(src, "CancelByKey(") {
			t.Fatalf("%s 不再经引擎取消（缺 CancelByKey 调用），停止信号可能已经丢了", f.name)
		}
	}
}

// stripLineComments 去掉整行 // 注释：围栏数的是**代码**里的调用次数，注释里复述旧写法
// （「早先这里无条件 CancelByWorker(w.ID)」）不该把计数顶起来。
func stripLineComments(src string) string {
	lines := strings.Split(src, "\n")
	kept := lines[:0]
	for _, ln := range lines {
		if strings.HasPrefix(strings.TrimSpace(ln), "//") {
			continue
		}
		kept = append(kept, ln)
	}
	return strings.Join(kept, "\n")
}

// TestSessionScopedStopUsesKeyedCancel 静态围栏：HTTP「停止」带 sessionId 时只能按
// (worker, session) 键取消，不带 sessionId 才允许整 worker 广播。
//
// 钉的是爆炸半径而不是崩溃：早先 cancel 收尾无条件 CancelByWorker(w.ID)，于是停一个会话
// 会顺手打掉同 worker 其他会话在飞的 run（另一路会话表现为莫名 aborted）。编译器抓不到，
// 引擎级单测也管不着（引擎两个方法都对），所以按 /stop-task 处理函数的源码文本钉死顺序。
func TestSessionScopedStopUsesKeyedCancel(t *testing.T) {
	const path = "../../web/handler/task_handler.go"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读不到 %s（文件被挪走，围栏也就失效了）：%v", path, err)
	}
	src := string(b)
	start := strings.Index(src, "func (h *TaskHandler) cancel(")
	if start < 0 {
		t.Fatal("TaskHandler.cancel 已不存在，停止接口的爆炸半径没人管了")
	}
	end := strings.Index(src[start:], "\n}")
	if end < 0 {
		t.Fatal("找不到 cancel 函数结尾")
	}
	fn := stripLineComments(src[start : start+end])

	for _, pair := range []struct {
		needle string
		want   int
		why    string
	}{
		{"CancelByWorker(", 1, "只应出现在「不带 sessionId」分支各一次"},
		{"CancelByKey(", 1, "带 sessionId 时必须按键取消"},
	} {
		if n := strings.Count(fn, pair.needle); n != pair.want {
			t.Fatalf("cancel 里 %s 出现 %d 次，应为 %d 次：%s", pair.needle, n, pair.want, pair.why)
		}
	}
	guard := strings.Index(fn, "isBlank(sid)") // 分支判据：空 sid = 整 worker
	iWorker := strings.Index(fn, "CancelByWorker(")
	iKey := strings.Index(fn, "CancelByKey(")
	// 取紧邻 CancelByKey 的那个 else：函数里前面还有一个「校验会话存在」的 else，
	// 用 LastIndex(前缀) 才能钉住把两个取消调用分开的那一层分支。
	iElse := strings.LastIndex(fn[:iKey], "} else {")
	if guard < 0 || !(guard < iWorker && iWorker < iElse && iElse < iKey) {
		t.Fatalf("停止接口的取消范围错位（isBlank(sid)=%d / CancelByWorker=%d / else=%d / CancelByKey=%d）："+
			"整 worker 广播只能留在不带 sessionId 的分支，带 sessionId 必须按 (worker,session) 键取消",
			guard, iWorker, iElse, iKey)
	}
}

// TestFence_CancelIndexCriticalSectionsUseDefer 静态围栏（P2-7）：取消索引的临界区必须 defer 解锁。
//
// 为什么只靠静态检查：内联的 `Lock() … Unlock()` 在 RunLoop 里跑的是「登记三张索引」，
// 途中任何一次 panic 都会把 e.mu 永久握住 —— 而 e.mu 同时被「停止」「插话」「列在飞运行」走查，
// 后果不是这一轮失败，而是**整个引擎再也取消不掉**（进程级 wedge）。
// 要造出「登记途中 panic」得往生产代码里塞测试钩子，代价大于收益，所以钉形状：
// 登记/摘除只能是带 defer 的小函数，RunLoop 只能通过它们碰索引。
func TestFence_CancelIndexCriticalSectionsUseDefer(t *testing.T) {
	runSrc := stripLineComments(engineSourceForFence(t, "engine_run.go"))

	// 1) engine_run.go 里出现的每一次加锁，下一行必须是 defer 解锁（没有「锁着往下走十行」的写法）。
	lines := strings.Split(runSrc, "\n")
	seen := 0
	for i, l := range lines {
		if !strings.Contains(l, "e.mu.Lock()") {
			continue
		}
		seen++
		if i+1 >= len(lines) || !strings.Contains(lines[i+1], "defer e.mu.Unlock()") {
			t.Errorf("engine_run.go:%d 加锁后没有立刻 defer 解锁：%q / %q", i+1, l, nextNonBlankLine(lines, i))
		}
	}
	if seen == 0 {
		t.Errorf("engine_run.go 里已经没有 e.mu.Lock()：这条围栏的被测对象搬走了，请把它一起挪过去")
	}
	// 2) 索引只能经登记的出入口改，不许在 RunLoop 里就地写。
	for _, needle := range []string{"e.cancel[", "e.workerCancel[", "e.keyCancel["} {
		if strings.Contains(runSrc, needle) {
			t.Errorf("engine_run.go 直接操作了 %s：绕过 indexRunCancel/unindexRunCancel 就等于绕过 defer 解锁", needle)
		}
	}
	for _, needle := range []string{"e.inter[", "delete(e.inter"} {
		if strings.Contains(runSrc, needle) {
			t.Errorf("engine_run.go 直接操作了 %s：插话索引必须走 indexRunInterject/unindexRunInterject", needle)
		}
	}

	// 3) 四个出入口自身都必须是 defer 解锁，且不得在解锁后再碰索引（那是另一条无锁写)。
	cancelSrc := engineSourceForFence(t, "engine_cancel.go")
	for _, sig := range []string{
		"func (e *Engine) indexRunCancel(", "func (e *Engine) unindexRunCancel(",
		"func (e *Engine) indexRunInterject(", "func (e *Engine) unindexRunInterject(",
	} {
		body := engineFuncBodyForFence(t, cancelSrc, sig)
		if !strings.Contains(body, "defer e.mu.Unlock()") {
			t.Errorf("%s 没有 defer 解锁：登记途中的 panic 会永久握住 e.mu", sig)
		}
	}
}

// nextNonBlankLine 取第 i 行之后的第一行非空行（报错时给的是它，而不是中间夹的空行）。
func nextNonBlankLine(lines []string, i int) string {
	for j := i + 1; j < len(lines); j++ {
		if strings.TrimSpace(lines[j]) != "" {
			return strings.TrimSpace(lines[j])
		}
	}
	return ""
}

// engineSourceForFence 读本包源码并归一化行尾（不剥注释：注释里出现 e.mu 是有意的说明）。
func engineSourceForFence(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("读不到 %s（文件被挪走，围栏也就失效了）：%v", name, err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

// engineFuncBodyForFence 切出某个方法的函数体（从签名到下一个顶层 func 之前）。
func engineFuncBodyForFence(t *testing.T, src, sig string) string {
	t.Helper()
	i := strings.Index(src, sig)
	if i < 0 {
		t.Fatalf("找不到 %q：围栏的锚点已随重构失效", sig)
	}
	rest := src[i+len(sig):]
	if j := strings.Index(rest, "\nfunc "); j >= 0 {
		return rest[:j]
	}
	return rest
}
