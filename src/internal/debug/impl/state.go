package impl

import (
	"sync"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// DebugState 进程级共享调试状态（标志位 + 计数器）。
//
// 对应 Java DebugState（ConcurrentHashMap<String,Boolean> + ConcurrentHashMap<String,AtomicLong>）。
// 模拟 grok-build 调试扩展里用 AtomicBool 置位的 force_compact 开关：由 arm 探针置位 / 清除，
// 由 server 探针快照读取，供本地联调观察。
//
// Java 用 ConcurrentHashMap + AtomicLong 保证并发安全；Go 侧以 sync.Mutex 保护两个 map，语义等价。
type DebugState struct {
	mu       sync.Mutex
	flags    map[string]bool
	counters map[string]int64
}

// NewDebugState 构造空状态。
func NewDebugState() *DebugState {
	return &DebugState{
		flags:    make(map[string]bool),
		counters: make(map[string]int64),
	}
}

// Arm 置位一个调试标志（如 verbose）。
func (s *DebugState) Arm(flag string) {
	if isBlank(flag) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flags[flag] = true
}

// Clear 清除标志；flag 为空白时清空全部。
func (s *DebugState) Clear(flag string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if isBlank(flag) {
		for k := range s.flags {
			delete(s.flags, k)
		}
		return
	}
	delete(s.flags, flag)
}

// IsArmed 该标志是否已置位。
func (s *DebugState) IsArmed(flag string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.flags[flag]
}

// Bump 累加某计数器（如 arm 调用次数）。
func (s *DebugState) Bump(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.counters[key]++
}

// Count 读取某计数器。
func (s *DebugState) Count(key string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.counters[key]
}

// Snapshot 快照为前端 / server 探针可读的 JSON：{flags:{...}, counters:{...}}。
func (s *DebugState) Snapshot() jsonx.Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := jsonx.NewObject()
	for k, v := range s.flags {
		f.Put(k, v)
	}
	c := jsonx.NewObject()
	for k, v := range s.counters {
		c.Put(k, v)
	}
	o := jsonx.NewObject()
	o.Put("flags", f)
	o.Put("counters", c)
	return o
}
