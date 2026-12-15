package workflow

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/schedule"
)

// ErrWorkflowNotFound 手动运行时点名「这个 id 不存在」——旧实现回 (nil, nil)，
// HTTP 层只会说「已触发」，界面上按钮转一圈什么也没发生，用户读成「这轮跑完了」。
var ErrWorkflowNotFound = errors.New("工作流不存在")

// ErrWorkflowInFlight 手动运行时上一轮还没跑完。过去 inflight 只护住派发那几毫秒，
// 异步执行一开始位子就还了；现在它一直占到 OnComplete 收尾，撞上必须如实回 409，
// 不能像旧版那样静默写一条 skipped 还回 200「已触发」。
var ErrWorkflowInFlight = errors.New("这条工作流上一轮还在执行，本次未触发；等它跑完再试")

// workflowAsyncWaitTimeout 在飞台账等完成回调的上限。超过就收成 interrupted，
// 免得引擎 goroutine 意外挂掉时 inflight 位永远不释放、运行记录永远停在「派发中」。
// 与 Executor 的 workflowRunTimeout 同量级；做成包级变量是为了单测能压到毫秒级。
var workflowAsyncWaitTimeout = 30 * time.Minute

// workflowRunsRetention 每条工作流保留的执行台账行数上限。
const workflowRunsRetention = 200

// Scheduler 工作流进程级调度器（无任值守）：随服务启动、随服务停止。
//
// 工作方式：周期性（默认 15s）扫描所有「enabled 且 trigger=auto」的工作流，到点（next_run_at<=now）
// 则触发一次执行；执行后按 IntervalSec 推算下一次触发并写回。manual 触发的工作流只由 RunNow 手动触发。
// 停机期间错过的触发点不补跑（与 schedule.Scheduler 同策略）。
type Scheduler struct {
	store *Store
	exec  *Executor
	log   interface {
		Infof(string, ...any)
		Warnf(string, ...any)
	}
	ticker   *time.Ticker
	stop     chan struct{}
	mu       sync.Mutex
	inflight map[string]bool
	// active 在飞的台账句柄，键是 workflow_id。Stop 时逐个收成 interrupted：
	// 过去关停只停 ticker，正在跑的那一轮连 AddRun 都来不及写就没了。
	active  map[string]*RunProgress
	started bool
	// readBroken 记「工作流表这一圈读/写是坏的」这句话已经说过没有（见 noteBrokenRead）。
	// 只在 s.mu 里读写。
	readBroken bool
	// notedCause 记每条工作流**上一次说出口的那句触发病因**（见 noteTriggerCause）。
	// 只在 s.mu 里读写。键是工作流 id，条数上限就是工作流条数，不随时间增长。
	notedCause map[string]string
}

// NewScheduler 构造。
func NewScheduler(store *Store, exec *Executor) *Scheduler {
	return &Scheduler{
		store:      store,
		exec:       exec,
		log:        common.LogOf("WorkflowScheduler"),
		stop:       make(chan struct{}),
		inflight:   map[string]bool{},
		active:     map[string]*RunProgress{},
		notedCause: map[string]string{},
	}
}

// noteTriggerCause 把「这一条工作流的自动触发退化了」说出口，且同一句病因只说一遍。
//
// 为什么必须有个闸：推不出触发点时 next_run_at 存的是 0，而 tick 对 next_run_at==0 的行
// 每圈（15 秒）都重算一次——不设闸的话同一条坏配置一天要叫 5,760 遍，把日志里别家有用的行埋掉。
// 为什么又不能不说：无任值守下没人盯着日志，「这一条从来没自动跑过」在界面上和「还没到点」
// 长得一模一样，读不出是配置坏了。
//
// 病因变空（改好了）时再说一次「恢复」：降级的一半是「收回来」，否则日志只记录了坏、
// 没记录好，事后读日志会以为它一直坏着。
func (s *Scheduler) noteTriggerCause(id, name, cause string) {
	s.mu.Lock()
	prev := s.notedCause[id]
	if prev == cause {
		s.mu.Unlock()
		return
	}
	s.notedCause[id] = cause
	s.mu.Unlock()
	switch {
	case cause == "":
		s.log.Infof("[workflow] 触发策略已恢复：%s 现在能按配置正常排下次触发", name)
	default:
		s.log.Warnf("[workflow] 自动触发退化（%s）：%s", name, cause)
	}
}

// noteBrokenRead 把「工作流表这一圈读/写坏了」说一遍，且在坏着期间只说这一遍。
//
// 两个方向都是坑：一句都不说 = 调度器整模块静默停摆（无任值守下没人点，界面上只是「今天没有新记录」，
// 谁都读不出「表坏了」）；每 15 秒说一遍 = 一个坏掉的读数一天刷 5,760 行，把日志里别家有用的行埋掉。
// 收成一处还有一条好处：tick / setNext 这些调用点不必各自决定要不要提「同类故障」。
func (s *Scheduler) noteBrokenRead(what string, err error) {
	s.mu.Lock()
	first := !s.readBroken
	s.readBroken = true
	s.mu.Unlock()
	if first {
		s.log.Warnf("[workflow] %s：%v（这一圈什么都做不了；坏着期间同类故障不再重复刷屏，直到读数恢复——自动工作流在此期间不会被触发）", what, err)
	}
}

// noteReadRecovered 只在「上一圈是坏的」这一刻说一次恢复；一直好着的时候一个字都不说。
func (s *Scheduler) noteReadRecovered() {
	s.mu.Lock()
	wasBroken := s.readBroken
	s.readBroken = false
	s.mu.Unlock()
	if wasBroken {
		s.log.Infof("[workflow] 工作流表读数恢复正常，调度器继续按触发点扫描")
	}
}

// Start 启动周期扫描；interval<=0 用默认 15s。
func (s *Scheduler) Start(interval time.Duration) {
	if interval <= 0 {
		interval = 15 * time.Second
	}
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	s.started = true
	// 每次启动换一条新的停止通道：Stop 会把旧的 close 掉，复用它的话第二个 loop goroutine
	// 一进去就选中 <-stop 立刻返回——Start 回来说「已启动」，实际一次都不扫（重启调度器时整模块静默）。
	s.stop = make(chan struct{})
	s.ticker = time.NewTicker(interval)
	s.mu.Unlock()
	s.refreshAllNext()
	go s.loop()
}

// Stop 停止扫描。通道与开关在同一把锁里取、只由这里关一次（Start 负责换新）。
func (s *Scheduler) Stop() {
	s.mu.Lock()
	if !s.started {
		s.mu.Unlock()
		return
	}
	s.started = false
	tk, ch := s.ticker, s.stop
	pending := make([]*RunProgress, 0, len(s.active))
	for _, p := range s.active {
		pending = append(pending, p)
	}
	s.mu.Unlock()
	if tk != nil {
		tk.Stop()
	}
	close(ch)
	// drain：把还在等的台账收成「中断」，而不是让运行记录永远停在「派发中」。
	// 只改记录不杀 agentloop run——进程都要退出了，杀它没有意义，留一句可查的结论才重要。
	for _, p := range pending {
		p.markInterrupted("服务关停，这一轮没等到执行结果")
	}
}

func (s *Scheduler) loop() {
	for {
		select {
		case <-s.stop:
			return
		case <-s.ticker.C:
			s.tick()
		}
	}
}

func (s *Scheduler) tick() {
	wfs, err := s.store.List()
	// 整表读不出来 = 所有自动工作流这一圈一个都不会被触发。这是全模块最静默的一种坏法，
	// 必须点名（只说一遍，见 noteBrokenRead）。
	if err != nil {
		s.noteBrokenRead("扫描待触发工作流失败", err)
		return
	}
	s.noteReadRecovered()
	now := time.Now()
	for i := range wfs {
		w := &wfs[i]
		if !w.Enabled || w.Trigger != TriggerAuto {
			continue
		}
		if w.NextRunAt == 0 {
			s.setNext(w, now)
			continue
		}
		if now.UnixMilli() >= w.NextRunAt {
			s.fire(w, w.NextRunAt, "auto")
		}
	}
}

// NextTriggerAt 按触发策略算下一次自动触发时刻（毫秒）；manual / 停用 / 无有效策略返回 0。
func NextTriggerAt(w *Workflow, from time.Time) int64 {
	next, _ := NextTriggerWithCause(w, from)
	return next
}

// NextTriggerWithCause 与 NextTriggerAt 同一条推算，额外带出「为什么排不出触发点」那句话。
//
// 病因是**读时派生**的（不入库）：cron 与间隔是用户随时会改的两格，落库的病因必然滞后于落库的
// 触发点；派生一次只是几次位运算（见 schedule.NextAfter 的按天跳），换到的是界面上的说法
// 永远与那两格当前值一致。
//
// 三种退化各说各的：
//   - 表达式合法却两年内没有任何命中时刻（如「0 0 30 2 *」）：保存校验拦不住它（语法是好的），
//     旧实现直接 return 0，**连已设的间隔都不看**——那条工作流就静默永不触发。现在回落按间隔跑，
//     并把「已改按间隔触发」说清；没设间隔就直说这一条不会自动触发。
//   - 表达式非法（存量库里旧版本写进去的坏值）：同样回落间隔 + 点名。让整条工作流停摆比按间隔继续跑更糟。
//   - 自动触发却两格都空：只有存量行会走到这（保存路径已 400 拦住新写入），点名「不会自动触发」。
//
// 返回空病因 = 一切正常（含 manual / 停用：那不是缺陷，是配置）。
func NextTriggerWithCause(w *Workflow, from time.Time) (int64, string) {
	if w == nil || !w.Enabled || w.Trigger != TriggerAuto {
		return 0, ""
	}
	byInterval := func() int64 {
		if w.IntervalSec > 0 {
			return from.Add(time.Duration(w.IntervalSec) * time.Second).UnixMilli()
		}
		return 0
	}
	expr := strings.TrimSpace(w.Cron)
	if expr == "" {
		if w.IntervalSec > 0 {
			return byInterval(), ""
		}
		return 0, "自动触发既没填 cron 表达式也没设间隔 ⇒ 这一条不会自动触发"
	}
	spec, err := schedule.ParseCron(expr)
	if err != nil {
		cause := fmt.Sprintf("cron 表达式「%s」不合法（%v）", expr, err)
		if next := byInterval(); next > 0 {
			return next, cause + fmt.Sprintf(" ⇒ 已改按间隔 %d 秒触发", w.IntervalSec)
		}
		return 0, cause + " ⇒ 这一条不会自动触发，请改表达式或设一个间隔"
	}
	if next, ok := spec.NextAfter(from); ok {
		return next.UnixMilli(), ""
	}
	if w.IntervalSec > 0 {
		return byInterval(), cronNeverFires(expr) + fmt.Sprintf(" ⇒ 已改按间隔 %d 秒触发", w.IntervalSec)
	}
	return 0, cronNeverFires(expr) + " ⇒ 这一条不会自动触发，请改表达式或设一个间隔"
}

// cronNeverFires 说「语法没问题、但日历上找不到那一天」。措辞要和「不合法」分开：
// 用户看到「不合法」会去查写法，看到「找不到命中日」才知道要查的是日期本身（2 月 30 日那种）。
func cronNeverFires(expr string) string {
	return fmt.Sprintf("cron 表达式「%s」写法合法，但近两年内没有任何命中日子（例如指定了 2 月 30 日这类不存在的日期）", expr)
}

// setNext 推算下一次触发时刻并写回；推不出来（manual/无策略）时清 0，不留旧触发点。
func (s *Scheduler) setNext(w *Workflow, from time.Time) {
	next, cause := NextTriggerWithCause(w, from)
	// 退化必须点名：next 为 0 时这一条永远不会自己跑，而画布上「自动触发」那颗单选钮是选中的——
	// 只有日志和界面能说出这两者的矛盾（界面上那一半见 handler 的 nextRunCause）。
	s.noteTriggerCause(w.ID, w.Name, cause)
	// 写回失败必须点名：库里 next_run_at 还停在 0/旧点，这一条工作流就永远排不上触发，
	// 而内存里 w.NextRunAt 已经推进了——界面上看到的倒计时是真的，库里那个不是。
	if err := s.store.SetNextRunAt(w.ID, next); err != nil {
		s.noteBrokenRead("回写下次触发时刻失败（"+w.Name+"）", err)
	}
	w.NextRunAt = next
}

// RefreshOne 保存 / 启停后重算**这一个**工作流的下次触发。
//
// 为什么不整表重算：那会把别的工作流的倒计时一起推迟；而旧实现只在 next_run_at 已过期时
// 才重算，用户把间隔从 1 小时改成 60 秒后仍按旧的 1 小时触发点等下去，界面上那颗旋钮
// 像是没生效。改为 manual / 停用 / 间隔归零时把 next_run_at 清 0，避免残留旧触发点。
func (s *Scheduler) RefreshOne(workflowID string) {
	w, err := s.store.Get(workflowID)
	// 这一条不套「只说一遍」的闸门：它排在用户的保存/启停动作后面，一个动作一次，
	// 点名的价值高于刷屏的担忧（真被刷的是 tick 那一圈，已经收在 noteBrokenRead 里）。
	if err != nil {
		s.log.Warnf("[workflow] 保存后重算下次触发失败（%s）：%v", workflowID, err)
		return
	}
	if w == nil {
		return
	}
	s.setNext(w, time.Now())
}

// refreshAllNext 启动时整表重算下次触发。
func (s *Scheduler) refreshAllNext() {
	wfs, err := s.store.List()
	// 只在 Start 里跑一次，故直接点名；随后第一个 tick 若还是坏的，会由 noteBrokenRead 再说一遍形状。
	if err != nil {
		s.log.Warnf("[workflow] 启动时重算下次触发失败：%v", err)
		return
	}
	now := time.Now()
	for i := range wfs {
		w := &wfs[i]
		if !w.Enabled || w.Trigger != TriggerAuto {
			continue
		}
		if w.NextRunAt == 0 || time.UnixMilli(w.NextRunAt).Before(now) {
			s.setNext(w, now)
		}
	}
}

// releaseFlight 释放某条工作流的在飞位（同步收尾或 OnComplete 收尾时调）。
func (s *Scheduler) releaseFlight(workflowID string) {
	s.mu.Lock()
	delete(s.inflight, workflowID)
	delete(s.active, workflowID)
	s.mu.Unlock()
}

// fire 触发一次（在飞则跳过并记录）。
//
// 2026-11-07 语义收敛：执行体返回 RunDispatched 时只写一条「派发中」台账，
// next_run_at / last_* / inflight 一概留到 completeRun（agentloop 的 OnComplete）再动。
// 过去这三件事在**派发返回的那几毫秒**就做了，于是：
//
//	· 运行记录永远是绿色 ok（真失败只写在 agentloop_runs）；
//	· 短间隔 auto + 长 loop run 会一轮叠一轮派发（inflight 只护住派发窗口）；
//	· DurationMs 记的是派发耗时而不是执行耗时。
//
// 同步执行体（applypilot / 站点序列回放）不走这一支，行为不变。
func (s *Scheduler) fire(w *Workflow, fireMs int64, reason string, input ...string) error {
	s.mu.Lock()
	if s.inflight[w.ID] {
		s.mu.Unlock()
		// 「跳过」这条记录也要点名落库失败：它一旦没写进去，这一轮在界面上就是彻底的空白，
		// 而真实情况是「上一轮还在跑，本次按并发策略跳过」——两者读起来完全不同。
		if err := s.store.AddRun(&Run{
			WorkflowID: w.ID, TriggerReason: reason, Status: RunSkipped,
			Summary: "上一轮仍在运行，本次跳过（并发策略：跳过并记录）", TriggerAt: fireMs,
			Phase: PhaseFinal, FinishedAt: time.Now().UnixMilli(),
		}); err != nil {
			s.log.Warnf("[workflow] 工作流 %s 的跳过记录落库失败（本轮没执行，界面上无痕）：%v", w.Name, err)
		}
		return ErrWorkflowInFlight
	}
	s.inflight[w.ID] = true
	s.mu.Unlock()

	go func() {
		live, err := s.store.Get(w.ID)
		// 读定义失败要点名：这一轮既没执行也没留下记录，「执行历史」一片空白，值班的人只能读成
		// 「调度器坏了」。此刻是库本身在坏（连补记录的那条 INSERT 也进不去），所以只写日志。
		// live == nil 那一支（刚被删掉）依旧静默：那是用户自己的动作，不该给他留一条孤儿记录。
		if err != nil {
			s.log.Warnf("[workflow] 工作流 %s 到点但读取定义失败，本轮没执行：%v", w.Name, err)
			s.releaseFlight(w.ID)
			return
		}
		if live == nil {
			s.releaseFlight(w.ID)
			return
		}
		res := s.exec.Execute(live, reason, input...)
		p := res.Progress
		runID := ""
		if p != nil {
			runID = p.ID
		}
		rec := &Run{
			ID: runID, WorkflowID: live.ID, TriggerReason: reason, TriggerAt: fireMs,
			Status: res.Status, Summary: res.Summary, DurationMs: res.DurationMs,
		}

		// ⚠ 判据是「执行体确实异步派发过」，不是 IsAsync()（已派发 && 未完成）。
		// 真机上 agentloop 的 OnComplete 可能比 Execute 返回还快：finished 先置 true，
		// IsAsync() 就变 false，这一轮会被当成同步结果写进 phase=final/status=dispatched
		// 的僵尸行，FinishRun 又只收 phase=dispatched 的行，界面永远停在「派发中」。
		// 这里照旧落在飞台账 + SetCompletion：已经完成的句柄会在注册回调时立刻补跑收尾。
		if res.Status == RunDispatched && p.WasDispatched() {
			// 在飞：台账先落地，把 loopRunID 一并记上（终止按钮据此精确寻址）。
			rec.Status = RunDispatched
			rec.Phase = PhaseDispatched
			rec.LoopRunID = p.LoopRunID()
			if err := s.store.AddRun(rec); err != nil {
				s.log.Warnf("[workflow] 工作流 %s 的在飞台账落库失败（本轮已派发，界面上无痕）：%v", live.Name, err)
				s.releaseFlight(live.ID)
				return
			}
			s.mu.Lock()
			s.active[live.ID] = p
			s.mu.Unlock()
			var once sync.Once
			p.SetCompletion(func(pp *RunProgress) {
				once.Do(func() { s.completeRun(live, rec.ID, pp) })
			})
			// 完成回调没来（引擎 goroutine 意外退出）也不能让台账永远挂在「派发中」。
			go func() {
				timer := time.NewTimer(workflowAsyncWaitTimeout)
				defer timer.Stop()
				select {
				case <-p.Done():
				case <-timer.C:
					p.markInterrupted("超过 " + workflowAsyncWaitTimeout.String() + " 没收到执行结果")
				}
			}()
			s.log.Infof("[workflow] 工作流 %s 已派发（台账 %s / agentloop %s），等执行结果", live.Name, rec.ID, rec.LoopRunID)
			return // inflight 由 completeRun 释放
		}

		// 同步执行体：结果当场就定，走原来的收尾。
		rec.Phase = PhaseFinal
		rec.FinishedAt = time.Now().UnixMilli()
		s.finishSync(live, rec, res.Status, res.Summary, res.DurationMs)
		s.releaseFlight(live.ID)
	}()
	return nil
}

// finishSync 同步结果：推进 next_run_at、回填 last_*、写台账、淘汰旧行。
func (s *Scheduler) finishSync(live *Workflow, rec *Run, status, summary string, durationMs int64) {
	nextMs, cause := NextTriggerWithCause(live, time.Now())
	if cause != "" {
		s.noteTriggerCause(live.ID, live.Name, cause)
	}
	if uerr := s.store.UpdateAfterRun(live.ID, nextMs, status, summary); uerr != nil {
		s.log.Warnf("[workflow] 工作流 %s 回写下次触发失败：%v", live.Name, uerr)
	}
	if aerr := s.store.AddRun(rec); aerr != nil {
		s.log.Warnf("[workflow] 工作流 %s 执行记录落库失败（本轮结果：%s）：%v", live.Name, status, aerr)
	}
	if _, err := s.store.PruneRuns(live.ID, workflowRunsRetention); err != nil {
		s.log.Warnf("[workflow] 工作流 %s 淘汰旧执行记录失败：%v", live.Name, err)
	}
	s.log.Infof("[workflow] 工作流 %s 执行完毕：%s（%dms）", live.Name, summary, durationMs)
}

// completeRun 异步轮次的真正收尾：由引擎 OnComplete（或超时 / 关停的中断）触发。
// next_run_at 从「本轮真跑完」往后推，而不是从派发那几毫秒推——这正是旧版追赶风暴的根因。
func (s *Scheduler) completeRun(live *Workflow, runID string, p *RunProgress) {
	defer s.releaseFlight(live.ID)
	status, summary, durationMs, finishedAt := p.Snapshot()
	if status == "" {
		status = RunInterrupted
	}
	if ok, err := s.store.FinishRun(live.ID, runID, status, summary, durationMs, finishedAt); err != nil {
		s.log.Warnf("[workflow] 工作流 %s 的台账 %s 收尾失败（本轮结果 %s）：%v", live.Name, runID, status, err)
	} else if !ok {
		// 记录被用户手删了 / 已被超时清扫收过：不要再写第二遍，但仍要推进调度读数。
		s.log.Infof("[workflow] 工作流 %s 的台账 %s 已不在在飞态，跳过重复收尾", live.Name, runID)
	}
	nextMs, cause := NextTriggerWithCause(live, time.Now())
	if cause != "" {
		s.noteTriggerCause(live.ID, live.Name, cause)
	}
	if uerr := s.store.UpdateAfterRun(live.ID, nextMs, status, summary); uerr != nil {
		s.log.Warnf("[workflow] 工作流 %s 回写下次触发失败：%v", live.Name, uerr)
	}
	if _, err := s.store.PruneRuns(live.ID, workflowRunsRetention); err != nil {
		s.log.Warnf("[workflow] 工作流 %s 淘汰旧执行记录失败：%v", live.Name, err)
	}
	s.log.Infof("[workflow] 工作流 %s 执行收尾：%s / %s（%dms）", live.Name, status, summary, durationMs)
}

// RunNow 手动立即运行（与自动触发共用同一条在飞拦截：同一工作流同一时刻只跑一轮）。
func (s *Scheduler) RunNow(workflowID string, input ...string) error {
	w, err := s.store.Get(workflowID)
	if err != nil {
		return err
	}
	if w == nil {
		return ErrWorkflowNotFound
	}
	return s.fire(w, time.Now().UnixMilli(), "manual", input...)
}

// VerifyWorkflow 给「提炼生成」用的那一次试跑：接内存里还没落库的那张流水线，
// 不查 store、不写台账、不占 inflight。跑通与否由调用方决定要不要真的落库。
func (s *Scheduler) VerifyWorkflow(w *Workflow, input string) (status, summary string) {
	if s == nil || s.exec == nil {
		return RunFailed, "工作流执行器未装配，这条流水线一次都没跑"
	}
	return s.exec.Verify(w, input)
}
