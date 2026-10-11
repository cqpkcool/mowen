package services

import (
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// WorkerSession 持久化层实体：worker 会话，对应 worker_sessions 表。
type WorkerSession struct {
	// StatusDeleted 软删除标记值。所有「有效会话」查询必须 WHERE status <> 'deleted'。
	StatusDeleted string `json:"-"`
	StatusActive  string `json:"-"`

	ID          string `json:"id"`
	WorkerID    string `json:"workerId"`
	Title       string `json:"title"`
	Mode        string `json:"mode"`
	Status      string `json:"status"`
	MessageCount int    `json:"messageCount"`
	CreatedAt   int64  `json:"createdAt"`
	UpdatedAt   int64  `json:"updatedAt"`
}

// 软删除 / 活跃常量。
const (
	SessionStatusDeleted = "deleted"
	SessionStatusActive  = "active"
)

// Deleted 是否已软删。
func (s *WorkerSession) Deleted() bool { return s.Status == SessionStatusDeleted }

// ToJSON 对外 JSON。
func (s *WorkerSession) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", s.ID)
	o.Put("workerId", s.WorkerID)
	o.Put("worker_id", s.WorkerID)
	o.Put("title", s.Title)
	o.Put("mode", s.Mode)
	o.Put("status", s.Status)
	o.Put("messageCount", s.MessageCount)
	o.Put("message_count", s.MessageCount)
	o.Put("createdAt", s.CreatedAt)
	o.Put("updatedAt", s.UpdatedAt)
	return o
}

// IWorkerSessionDao 持久化层契约：worker_sessions 表。
//
// 删除语义为软删（status='deleted'），保留父行以避免「删会话」与「对话在途落库」并发触发
// SQLITE_CONSTRAINT_FOREIGNKEY。因此所有「有效会话」查询都必须过滤 status <> 'deleted'。
type IWorkerSessionDao interface {
	// Insert 落库并返回真正的写结果：约束冲突（唯一可能的父行缺失）翻成 NOT_FOUND，一律上抛。
	Insert(s *WorkerSession) error
	// FindByID 不存在返回 nil；已软删的会话仍可被查到（供在途落库使用）。
	FindByID(id string) (*WorkerSession, error)
	// ListByWorker 有效会话列表（已过滤软删），按 updated_at 倒序。
	ListByWorker(workerID string) ([]*WorkerSession, error)
	// CountByWorker 有效会话数量（已过滤软删）。
	CountByWorker(workerID string) int
	// Ensure 幂等确保会话存在（用于默认会话惰性创建）；已存在则原样返回。
	Ensure(sessionID, workerID, title, mode string) (*WorkerSession, error)
	Rename(sessionID, title string) error
	// Delete 软删除：UPDATE ... SET status='deleted'，不物理删除、不触发级联。
	// 二次删除返回 NOT_FOUND。
	Delete(sessionID string) error
	// Touch 触碰 updated_at 并同步 message_count。
	Touch(sessionID string, messageCount int) error
}
