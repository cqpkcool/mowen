// Package chat 会话级「生产-消费」调度层（后端任务处理端 / 消费线程池）。
//
// 对应 Java com.mowen.chatroom.chat。本包只依赖 ChatEngineOwner 接口与既有 agent / dao /
// config / client 模块，不反向依赖 web 层，从而可独立存在、独立测试。
package chat

import (
	"sync"
	"time"
)

// CancelRegistry 「停止」信号登记处。对应 Java chat.CancelRegistry。
//
// 前端点停止走的是另一条 HTTP 连接，无法打断正在推流的 SSE，因此用共享标记：
// 对话循环每轮轮询 Cancelled，看到标记就收尾。标记按 workerId 与 sessionId 两维度登记，任一命中即取消。
type CancelRegistry struct {
	mu      sync.Mutex
	flags   map[string]int64 // 取消标记时间
	running map[string]int64 // 运行中标记时间
}

// NewCancelRegistry 构造。
func NewCancelRegistry() *CancelRegistry {
	return &CancelRegistry{flags: map[string]int64{}, running: map[string]int64{}}
}

func nowMs() int64 { return time.Now().UnixMilli() }

func notBlank(s string) bool { return s != "" }

// MarkRunning 标记某 (worker,session) 进入运行；同时清掉旧取消标记（新一轮运行不应被上轮取消信号影响）。
func (r *CancelRegistry) MarkRunning(workerID, sessionID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if notBlank(workerID) {
		r.running[workerID] = nowMs()
	}
	if notBlank(sessionID) {
		r.running[sessionID] = nowMs()
	}
	r.clearLocked(workerID, sessionID)
}

// MarkDone 标记运行结束，移除 running 标记并清取消标记。
func (r *CancelRegistry) MarkDone(workerID, sessionID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if notBlank(workerID) {
		delete(r.running, workerID)
	}
	if notBlank(sessionID) {
		delete(r.running, sessionID)
	}
	r.clearLocked(workerID, sessionID)
}

// Busy 该 key（worker 或 session）是否正在运行。
func (r *CancelRegistry) Busy(key string) bool {
	if !notBlank(key) {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.running[key]
	return ok
}

// Cancel 登记一次取消请求。
func (r *CancelRegistry) Cancel(key string) {
	if !notBlank(key) {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.flags[key] = nowMs()
}

// Cancelled 该 (worker,session) 任一维度被取消即返回 true。
func (r *CancelRegistry) Cancelled(workerID, sessionID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if notBlank(workerID) {
		if _, ok := r.flags[workerID]; ok {
			return true
		}
	}
	if notBlank(sessionID) {
		if _, ok := r.flags[sessionID]; ok {
			return true
		}
	}
	return false
}

// Clear 清除该 (worker,session) 两维度的取消标记。
func (r *CancelRegistry) Clear(workerID, sessionID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clearLocked(workerID, sessionID)
}

// clearLocked 必须在持有 mu 时调用（避免与 MarkRunning/MarkDone 的锁重入死锁）。
func (r *CancelRegistry) clearLocked(workerID, sessionID string) {
	if notBlank(workerID) {
		delete(r.flags, workerID)
	}
	if notBlank(sessionID) {
		delete(r.flags, sessionID)
	}
}
