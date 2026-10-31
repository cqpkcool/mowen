package schedule

import (
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
)

// Scheduler 进程级单例调度器：随服务启动、随服务停止（符合 R4）。
//
// 工作方式：周期性（默认 15s）扫描所有启用的任务，计算每个任务的下一个触发时刻（本地时区），
// 到点则触发画布执行一次。停机期间错过的触发点不补跑（NextAfter 永远算「晚于现在」的下一个）。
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
	inflight map[string]bool // 正在执行（进行中）的任务 id，用于「跳过并记录」
	started bool
}

// NewScheduler 构造。
func NewScheduler(store *Store, exec *Executor) *Scheduler {
	return &Scheduler{
		store:    store,
		exec:     exec,
		log:      common.LogOf("TaskScheduler"),
		stop:     make(chan struct{}),
		inflight: map[string]bool{},
	}
}

// Start 启动周期性扫描。interval<=0 时用默认 15s。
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
	// 启动即刷新一次所有启用任务的 next_run_at（面板立刻能看到下次触发）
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

// tick 一轮扫描：刷新 next_run_at，到点则触发。
func (s *Scheduler) tick() {
	tasks, err := s.store.List()
	if err != nil {
		s.log.Warnf("[schedule] 列举任务失败：%v", err)
		return
	}
	now := time.Now()
	for i := range tasks {
		t := &tasks[i]
		if !t.Enabled || t.Cron == "" {
			continue
		}
		spec, err := ParseCron(t.Cron)
		if err != nil {
			continue
		}
		loc := LoadLocation(t.Timezone)
		nowLoc := now.In(loc)
		next := s.nextFor(t, spec, loc, nowLoc)
		if t.NextRunAt != next.UnixMilli() {
			_ = s.store.SetNextRunAt(t.ID, next.UnixMilli())
			t.NextRunAt = next.UnixMilli()
		}
		if !next.After(nowLoc) {
			s.fire(t, next.UnixMilli(), false)
		}
	}
}

// nextFor 计算该任务的下一次触发（晚于 nowLoc）。已存 next_run_at 且仍晚于现在则沿用，否则重算。
func (s *Scheduler) nextFor(t *Task, spec *CronSpec, loc *time.Location, nowLoc time.Time) time.Time {
	if t.NextRunAt > 0 {
		if cand := time.UnixMilli(t.NextRunAt).In(loc); cand.After(nowLoc) {
			return cand
		}
	}
	if n, ok := spec.NextAfter(nowLoc); ok {
		return n
	}
	return time.UnixMilli(0)
}

// Refresh 由外部（保存/启停任务后）主动触发一次全量 next_run_at 刷新，确保面板立即看到下次触发。
func (s *Scheduler) Refresh() { s.refreshAllNext() }

// refreshAllNext 启动与新增/修改后刷新所有启用任务的 next_run_at。
func (s *Scheduler) refreshAllNext() {
	tasks, err := s.store.List()
	if err != nil {
		return
	}
	now := time.Now()
	for i := range tasks {
		t := &tasks[i]
		if !t.Enabled || t.Cron == "" {
			continue
		}
		spec, err := ParseCron(t.Cron)
		if err != nil {
			continue
		}
		loc := LoadLocation(t.Timezone)
		next := s.nextFor(t, spec, loc, now.In(loc))
		if t.NextRunAt != next.UnixMilli() {
			_ = s.store.SetNextRunAt(t.ID, next.UnixMilli())
		}
	}
}

// fire 触发一次执行（按并发策略：在飞则跳过并记录）。force=true 用于手动立即运行，绕过在飞拦截。
func (s *Scheduler) fire(t *Task, fireMs int64, force bool) {
	s.mu.Lock()
	if !force && s.inflight[t.ID] {
		s.mu.Unlock()
		_ = s.store.AddRun(&Run{
			TaskID:        t.ID,
			TriggerReason: "schedule",
			Status:        RunStatusSkipped,
			Summary:       "上一轮仍在运行，本次触发跳过（并发策略：跳过并记录）",
			TriggerAt:     fireMs,
		})
		return
	}
	s.inflight[t.ID] = true
	s.mu.Unlock()

	go func() {
		defer func() {
			s.mu.Lock()
			delete(s.inflight, t.ID)
			s.mu.Unlock()
		}()
		live, err := s.store.Get(t.ID)
		if err != nil || live == nil {
			return
		}
		reason := "schedule"
		if force {
			reason = "manual"
		}
		res := s.exec.Execute(live, reason)
		// 计算下一次触发并存档
		nextMs := int64(0)
		if spec, perr := ParseCron(live.Cron); perr == nil {
			if n, ok := spec.NextAfter(time.UnixMilli(fireMs).In(LoadLocation(live.Timezone))); ok {
				nextMs = n.UnixMilli()
			}
		}
		_ = s.store.UpdateAfterRun(live.ID, nextMs, res.SinceTS, res.Status, res.Summary)
		_ = s.store.AddRun(&Run{
			TaskID:        live.ID,
			TriggerReason: reason,
			Status:        res.Status,
			Summary:       res.Summary,
			TriggerAt:     fireMs,
			DurationMs:    0,
		})
		s.log.Infof("[schedule] 任务 %s 执行完毕：%s", live.Name, res.Summary)
	}()
}

// RunNow 手动立即运行（绕过并发拦截，与 FR-6 的「立即运行」对齐）。
func (s *Scheduler) RunNow(taskID string) error {
	t, err := s.store.Get(taskID)
	if err != nil {
		return err
	}
	if t == nil {
		return nil
	}
	s.fire(t, time.Now().UnixMilli(), true)
	return nil
}
