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
	started  bool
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
	s.mu.Unlock()
	if tk != nil {
		tk.Stop()
	}
	close(ch)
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

// fire 触发一次（在飞则跳过并记录）。
//
// next_run_at 从**本次执行结束的时刻**往后推，而不是从计划触发点（fireMs）推：上一轮跑得比间隔还久时，
// 旧算法会让下一轮立刻又开跑（追赶风暴），实际变成「跑完立刻再跑」。
func (s *Scheduler) fire(w *Workflow, fireMs int64, reason string) {
	s.mu.Lock()
	if s.inflight[w.ID] {
		s.mu.Unlock()
		// 「跳过」这条记录也要点名落库失败：它一旦没写进去，这一轮在界面上就是彻底的空白，
		// 而真实情况是「上一轮还在跑，本次按并发策略跳过」——两者读起来完全不同。
		if err := s.store.AddRun(&Run{WorkflowID: w.ID, TriggerReason: reason, Status: RunSkipped, Summary: "上一轮仍在运行，本次跳过（并发策略：跳过并记录）", TriggerAt: fireMs}); err != nil {
			s.log.Warnf("[workflow] 工作流 %s 的跳过记录落库失败（本轮没执行，界面上无痕）：%v", w.Name, err)
		}
		return
	}
	s.inflight[w.ID] = true
	s.mu.Unlock()

	go func() {
		defer func() {
			s.mu.Lock()
			delete(s.inflight, w.ID)
			s.mu.Unlock()
		}()
		live, err := s.store.Get(w.ID)
		// 读定义失败要点名：这一轮既没执行也没留下记录，「执行历史」一片空白，值班的人只能读成
		// 「调度器坏了」。此刻是库本身在坏（连补记录的那条 INSERT 也进不去），所以只写日志。
		// live == nil 那一支（刚被删掉）依旧静默：那是用户自己的动作，不该给他留一条孤儿记录。
		if err != nil {
			s.log.Warnf("[workflow] 工作流 %s 到点但读取定义失败，本轮没执行：%v", w.Name, err)
			return
		}
		if live == nil {
			return
		}
		res := s.exec.Execute(live, reason)
		// 下一跳从「本轮结束」往后算：interval 漂移成「跑完 + 间隔」而不是追赶风暴；
		// cron 则交给日历，跑过点就自然跳到下一个命中时刻。
		// 走带病因的那一份：本轮可能已经花了 token，跑完之后「下一轮排不出来」是最贵的一种静默，
		// 必须在结果日志旁边就说清（同一句病因只说一遍，见 noteTriggerCause）。
		nextMs, cause := NextTriggerWithCause(live, time.Now())
		if cause != "" {
			s.noteTriggerCause(live.ID, live.Name, cause)
		}
		// 两条落库失败都要点名，不许静默吞掉：这一轮可能已经花了 token（画布上有 wf_tailor），
		// 写失败却在「运行记录」里什么都不留，用户读成「这一轮没跑」，会去手动再点一次——
		// 于是同一批职位投了两遍。日志是这条链路唯一还看得见故障的地方。
		if uerr := s.store.UpdateAfterRun(live.ID, nextMs, res.Status, res.Summary); uerr != nil {
			s.log.Warnf("[workflow] 工作流 %s 回写下次触发失败：%v", live.Name, uerr)
		}
		if aerr := s.store.AddRun(&Run{WorkflowID: live.ID, TriggerReason: reason, Status: res.Status, Summary: res.Summary, TriggerAt: fireMs, DurationMs: res.DurationMs}); aerr != nil {
			s.log.Warnf("[workflow] 工作流 %s 执行记录落库失败（本轮结果：%s）：%v", live.Name, res.Status, aerr)
		}
		s.log.Infof("[workflow] 工作流 %s 执行完毕：%s（%dms）", live.Name, res.Summary, res.DurationMs)
	}()
}

// RunNow 手动立即运行（与自动触发共用同一条在飞拦截：同一工作流同一时刻只跑一轮）。
func (s *Scheduler) RunNow(workflowID string) error {
	w, err := s.store.Get(workflowID)
	if err != nil {
		return err
	}
	if w == nil {
		return ErrWorkflowNotFound
	}
	s.fire(w, time.Now().UnixMilli(), "manual")
	return nil
}
