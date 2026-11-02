package workflow

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// captureLog 记下 Warnf / Infof 的成形文本，供「写失败必须点名」「只说一遍」这类断言读。
// 直接赋值给 scheduler 的 log 字段（同包可见），不为此导出一个 SetLogger。
type captureLog struct {
	mu    sync.Mutex
	warns []string
	infos []string
}

func (l *captureLog) Infof(format string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.infos = append(l.infos, fmt.Sprintf(format, a...))
}

func (l *captureLog) Warnf(format string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.warns = append(l.warns, fmt.Sprintf(format, a...))
}

// hasWarn 是否出现过包含 want 的告警（轮询由调用方做，这里只读快照）。
func (l *captureLog) hasWarn(want string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, w := range l.warns {
		if strings.Contains(w, want) {
			return true
		}
	}
	return false
}

// countWarn 出现过包含 want 的告警条数：「只说一遍」这一族要盯的就是这个数，不是有没有。
func (l *captureLog) countWarn(want string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	var n int
	for _, w := range l.warns {
		if strings.Contains(w, want) {
			n++
		}
	}
	return n
}

// hasInfo 是否出现过包含 want 的普通日志（恢复那一句走 Infof）。
func (l *captureLog) hasInfo(want string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range l.infos {
		if strings.Contains(s, want) {
			return true
		}
	}
	return false
}

// blockRunner 执行到一半就停住，等测试把数据库弄坏后再收尾：
// 用来把「执行体跑成功了，但两条落库全挂」这一刻精确摆出来，而不是靠 sleep 猜时序。
type blockRunner struct {
	started chan struct{}
	release chan struct{}
}

func (r *blockRunner) RunWorkflow(context.Context, *Workflow, string) (string, string) {
	close(r.started)
	<-r.release
	return RunOK, "stub-ok-blocked"
}

// TestScheduler_RunRecordWriteFailuresAreLogged 一轮真的跑过之后两条落库必须点名将：
//
//   - AddRun 挂 →「运行记录」页是空的。用户读成「这一轮没跑」，于是手动再点一次，
//     同一批职位就投了两遍——这条是本模块最贵的一种静默。
//   - UpdateAfterRun 挂 → next_run_at 停在旧点上，下一个 tick 会立刻再触发一次。
//
// 两条都只写日志不重试：重试要引入状态机，而这一轮的结果（ok/failed + 摘要）已经拿到手了，
// 让值班的人看得见，比自作主张再写一次更符合「无任值守不藏故障」的口径。
func TestScheduler_RunRecordWriteFailuresAreLogged(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{Name: "自动投简历", Enabled: true, Trigger: TriggerManual,
		Graph: WorkflowGraph{Nodes: []GraphNode{{ID: "n1", Type: NodeStart, Name: "开始", Config: map[string]any{}}}}}
	if err := s.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}

	runner := &blockRunner{started: make(chan struct{}), release: make(chan struct{})}
	sched := NewScheduler(s, NewExecutor(runner))
	logger := &captureLog{}
	sched.log = logger

	if err := sched.RunNow(w.ID); err != nil {
		t.Fatalf("RunNow: %v", err)
	}
	// 等到执行体真的跑起来（此刻调度侧的 Get 已成功，坏库只会打在两条写落库上）。
	select {
	case <-runner.started:
	case <-time.After(2 * time.Second):
		t.Fatal("执行体没被调用")
	}
	if err := s.db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	close(runner.release)

	deadline := time.Now().Add(2 * time.Second)
	for {
		if logger.hasWarn("执行记录落库失败") && logger.hasWarn("回写下次触发失败") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("两条落库失败没有被点名，实得告警：%v", logger.warns)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestScheduler_UnreadableWorkflowDefinitionIsNamed 到点后连定义都读不出来时，本轮必须点名。
//
// 静默 return 的形状是「执行历史」一片空白 + 下次触发照旧推进：值班的人分不清这是「这一轮没排上」
// 还是「调度器读不到自己的表」，而后者整模块都在坏。故障形状用 DROP TABLE workflow_defs 现造
// ——那会让 Get 真报错（而不是回 nil），与「用户刚删掉这条工作流」（nil，合法静默）分开。
// 这一轮不补执行记录：库正在坏，那条 INSERT 同样进不去，日志是唯一还看得见故障的地方。
func TestScheduler_UnreadableWorkflowDefinitionIsNamed(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{Name: "自动投简历", Enabled: true, Trigger: TriggerAuto, IntervalSec: 3600,
		Graph: WorkflowGraph{Nodes: []GraphNode{{ID: "n1", Type: NodeStart, Name: "开始", Config: map[string]any{}}}}}
	if err := s.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	sched := NewScheduler(s, NewExecutor(&stubRunner{}))
	logger := &captureLog{}
	sched.log = logger
	if _, err := s.db.Exec(`DROP TABLE workflow_defs`); err != nil {
		t.Fatalf("DROP TABLE: %v", err)
	}
	// 直接走 fire：RunNow 自己那次 Get 会先把错误还给 HTTP 层（那条路径本就有判据），
	// 这里要盯的是「已经排上了、在飞 goroutine 里读定义失败」这一支。
	sched.fire(w, time.Now().UnixMilli(), "auto")

	deadline := time.Now().Add(2 * time.Second)
	for {
		if logger.hasWarn("读取定义失败") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("读不到定义没有被点名，实得告警：%v", logger.warns)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// 形状钉住：这一轮确实一条记录都没留（改成「补一条 failed 记录」时这条判据会红，逼来者重新决策）。
	runs, err := s.ListRuns(w.ID, 20)
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 0 {
		t.Fatalf("读不到定义的那一轮不该留下执行记录，实得 %+v", runs)
	}
}

// TestScheduler_SkipRecordWriteFailureIsNamed 「上一轮还在跑，本次跳过」那条记录写不进库时也要点名：
// 它的后果是并发拦截在界面上无痕——用户看到「什么都没发生」，实际是「跑不了第二次」。
// 在飞位由一枚跑到一半停住的 blockRunner 占住；RunNow 自己的 Get 会先撞上坏库，所以第二次触发直接调 fire。
func TestScheduler_SkipRecordWriteFailureIsNamed(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{Name: "自动投简历", Enabled: true, Trigger: TriggerManual,
		Graph: WorkflowGraph{Nodes: []GraphNode{{ID: "n1", Type: NodeStart, Name: "开始", Config: map[string]any{}}}}}
	if err := s.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	runner := &blockRunner{started: make(chan struct{}), release: make(chan struct{})}
	sched := NewScheduler(s, NewExecutor(runner))
	logger := &captureLog{}
	sched.log = logger

	if err := sched.RunNow(w.ID); err != nil {
		t.Fatalf("RunNow: %v", err)
	}
	select {
	case <-runner.started:
	case <-time.After(2 * time.Second):
		t.Fatal("执行体没被调用，在飞位没占上")
	}
	defer close(runner.release)

	if err := s.db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	sched.fire(w, time.Now().UnixMilli(), "auto")

	deadline := time.Now().Add(2 * time.Second)
	for {
		if logger.hasWarn("跳过记录落库失败") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("跳过记录写失败没有被点名，实得告警：%v", logger.warns)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestScheduler_TickListFailureIsNamedOnceThenOnRecovery 整表读不出来的那一圈：说，且只说一遍；
// 恢复时再说一遍；恢复之后再次坏掉还要重新点名（闸门不许一次性，否则第二次故障又静默了）。
//
// 两个方向都是真事故：一句都不说 = 无任值守的调度器停摆而日志无痕，用户只看到「今天没有新记录」；
// 每 15 秒说一遍 = 一天 5,760 行把别家有用的行埋掉。tick 是同步的，故用 DROP TABLE 现造故障、
// 连打三圈数条数，不需要任何 sleep。
func TestScheduler_TickListFailureIsNamedOnceThenOnRecovery(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{Name: "自动投简历", Enabled: true, Trigger: TriggerAuto, IntervalSec: 3600,
		Graph: WorkflowGraph{Nodes: []GraphNode{{ID: "n1", Type: NodeStart, Name: "开始", Config: map[string]any{}}}}}
	if err := s.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	sched := NewScheduler(s, NewExecutor(&stubRunner{}))
	logger := &captureLog{}
	sched.log = logger

	if _, err := s.db.Exec(`DROP TABLE workflow_defs`); err != nil {
		t.Fatalf("DROP TABLE: %v", err)
	}
	sched.tick()
	sched.tick()
	sched.tick()
	if n := logger.countWarn("扫描待触发工作流失败"); n != 1 {
		t.Fatalf("整表读失败要说且只说一遍，实得 %d 遍：%v", n, logger.warns)
	}
	if logger.hasInfo("恢复正常") {
		t.Fatalf("读数还坏着就宣布恢复：%v", logger.infos)
	}
	// 表建回来（EnsureSchema 是 CREATE TABLE IF NOT EXISTS，幂等）：这一圈读得动，必须是「恢复」而不是没声音。
	if err := s.EnsureSchema(); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	sched.tick()
	if !logger.hasInfo("恢复正常") {
		t.Fatalf("读数恢复那一句没出现：%v", logger.infos)
	}
	if _, err := s.db.Exec(`DROP TABLE workflow_defs`); err != nil {
		t.Fatalf("第二次 DROP TABLE: %v", err)
	}
	sched.tick()
	if n := logger.countWarn("扫描待触发工作流失败"); n != 2 {
		t.Fatalf("恢复之后再次坏掉必须重新点名（闸门不许一次性），实得 %d 遍：%v", n, logger.warns)
	}
}

// TestScheduler_SetNextWriteFailureIsNamed 下次触发时刻写不回去必须点名：
// 内存里 w.NextRunAt 已经推进，库里还停在 0，于是界面上的倒计时是真的、库里的不是，
// 而这条工作流永远排不上触发——症状要等到「一小时都没跑」才被发现就太晚了。
func TestScheduler_SetNextWriteFailureIsNamed(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{Name: "自动投简历", Enabled: true, Trigger: TriggerAuto, IntervalSec: 3600,
		Graph: WorkflowGraph{Nodes: []GraphNode{{ID: "n1", Type: NodeStart, Name: "开始", Config: map[string]any{}}}}}
	if err := s.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	sched := NewScheduler(s, NewExecutor(&stubRunner{}))
	logger := &captureLog{}
	sched.log = logger
	if err := s.db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	sched.setNext(w, time.Now())
	if logger.countWarn("回写下次触发时刻失败") != 1 {
		t.Fatalf("下次触发写回失败没有被点名，实得告警：%v", logger.warns)
	}
}

// TestScheduler_RefreshOneReadFailureIsNamed 保存/启停之后重算触发点这一趟读不到定义时要点名：
// 它紧跟着用户的动作（「我刚把间隔改成 60 秒，怎么没反应」），这一句是唯一的答案。
func TestScheduler_RefreshOneReadFailureIsNamed(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{Name: "自动投简历", Enabled: true, Trigger: TriggerAuto, IntervalSec: 3600,
		Graph: WorkflowGraph{Nodes: []GraphNode{{ID: "n1", Type: NodeStart, Name: "开始", Config: map[string]any{}}}}}
	if err := s.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	sched := NewScheduler(s, NewExecutor(&stubRunner{}))
	logger := &captureLog{}
	sched.log = logger
	if _, err := s.db.Exec(`DROP TABLE workflow_defs`); err != nil {
		t.Fatalf("DROP TABLE: %v", err)
	}
	sched.RefreshOne(w.ID)
	if !logger.hasWarn("保存后重算下次触发失败") {
		t.Fatalf("保存后重算失败没有被点名，实得告警：%v", logger.warns)
	}
}

// TestScheduler_StartupRefreshFailureIsNamed 启动时整表重算读不出来也要点名：
// 这一趟是调度器上线的第一件事，静默失败的形状是「服务起来了，但没人排上触发点」。
func TestScheduler_StartupRefreshFailureIsNamed(t *testing.T) {
	s := newTestStore(t)
	if err := s.Save(&Workflow{Name: "自动投简历", Enabled: true, Trigger: TriggerAuto, IntervalSec: 3600,
		Graph: WorkflowGraph{Nodes: []GraphNode{{ID: "n1", Type: NodeStart, Name: "开始", Config: map[string]any{}}}}}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	sched := NewScheduler(s, NewExecutor(&stubRunner{}))
	logger := &captureLog{}
	sched.log = logger
	if _, err := s.db.Exec(`DROP TABLE workflow_defs`); err != nil {
		t.Fatalf("DROP TABLE: %v", err)
	}
	sched.refreshAllNext()
	if !logger.hasWarn("启动时重算下次触发失败") {
		t.Fatalf("启动时整表重算失败没有被点名，实得告警：%v", logger.warns)
	}
}
