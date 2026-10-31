package workflow

import (
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
)

// Scheduler 工作流进程级调度器（无任值守）：随服务启动、随服务停止。
//
// 工作方式：周期性（默认 15s）扫描所有「enabled 且 trigger=auto」的工作流，到点（next_run_at<=now）
// 则触发一次执行；执行后按 IntervalSec 推算下一次触发并写回。manual 触发的工作流只由 RunNow 手动触发。
// 停机期间错过的触发点不补跑（与 schedule.Scheduler 同策略）。
type Scheduler struct {
	store    *Store
	exec     *Executor
	log      interface {
		Infof(string, ...any)
		Warnf(string, ...any)
	}
	ticker  *time.Ticker
	stop    chan struct{}
	mu      sync.Mutex
	inflight map[string]bool
	started  bool
}

// NewScheduler 构造。
func NewScheduler(store *Store, exec *Executor) *Scheduler {
	return &Scheduler{
		store:    store,
		exec:     exec,
		log:      common.LogOf("WorkflowScheduler"),
		stop:     make(chan struct{}),
		inflight: map[string]bool{},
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
	s.ticker = time.NewTicker(interval)
	s.mu.Unlock()
	s.refreshAllNext()
	go s.loop()
}

// Stop 停止扫描。
func (s *Scheduler) Stop() {
	s.mu.Lock()
	started := s.started
	s.started = false
	s.mu.Unlock()
	if !started {
		return
	}
	if s.ticker != nil {
		s.ticker.Stop()
	}
	select {
	case <-s.stop:
	default:
		close(s.stop)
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
	if err != nil {
		return
	}
	now := time.Now()
	for i := range wfs {
		w := &wfs[i]
		if !w.Enabled || w.Trigger != TriggerAuto || w.IntervalSec <= 0 {
			continue
		}
		if w.NextRunAt == 0 {
			s.setNext(w, now)
			continue
		}
		if now.UnixMilli() >= w.NextRunAt {
			s.fire(w, w.NextRunAt, false)
		}
	}
}

// setNext 推算下一次触发时刻并写回（now + IntervalSec）。
func (s *Scheduler) setNext(w *Workflow, from time.Time) {
	next := from.Add(time.Duration(w.IntervalSec) * time.Second)
	_ = s.store.SetNextRunAt(w.ID, next.UnixMilli())
	w.NextRunAt = next.UnixMilli()
}

// Refresh 外部（保存/启停后）主动刷新一次全部 auto 工作流的 next_run_at。
func (s *Scheduler) Refresh() { s.refreshAllNext() }

func (s *Scheduler) refreshAllNext() {
	wfs, err := s.store.List()
	if err != nil {
		return
	}
	now := time.Now()
	for i := range wfs {
		w := &wfs[i]
		if !w.Enabled || w.Trigger != TriggerAuto || w.IntervalSec <= 0 {
			continue
		}
		if w.NextRunAt == 0 || time.UnixMilli(w.NextRunAt).Before(now) {
			s.setNext(w, now)
		}
	}
}

// fire 触发一次（在飞则跳过并记录）。
func (s *Scheduler) fire(w *Workflow, fireMs int64, force bool) {
	s.mu.Lock()
	if !force && s.inflight[w.ID] {
		s.mu.Unlock()
		_ = s.store.AddRun(&Run{WorkflowID: w.ID, TriggerReason: "auto", Status: RunSkipped, Summary: "上一轮仍在运行，本次跳过（并发策略：跳过并记录）", TriggerAt: fireMs})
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
		if err != nil || live == nil {
			return
		}
		reason := "auto"
		if force {
			reason = "manual"
		}
		res := s.exec.Execute(live, reason)
		// 推算下一次触发
		var nextMs int64
		if live.IntervalSec > 0 {
			nextMs = time.UnixMilli(fireMs).Add(time.Duration(live.IntervalSec) * time.Second).UnixMilli()
		}
		_ = s.store.UpdateAfterRun(live.ID, nextMs, res.Status, res.Summary)
		_ = s.store.AddRun(&Run{WorkflowID: live.ID, TriggerReason: reason, Status: res.Status, Summary: res.Summary, TriggerAt: fireMs})
		s.log.Infof("[workflow] 工作流 %s 执行完毕：%s", live.Name, res.Summary)
	}()
}

// RunNow 手动立即运行（绕过在飞拦截，对齐「立即运行」）。
func (s *Scheduler) RunNow(workflowID string) error {
	w, err := s.store.Get(workflowID)
	if err != nil {
		return err
	}
	if w == nil {
		return nil
	}
	s.fire(w, time.Now().UnixMilli(), true)
	return nil
}
