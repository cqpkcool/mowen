// Package services 持久化层契约与实体（值对象）。
//
// 刻意与 impl（JDBC 行映射）分离：实体只承载数据与对外 JSON 形态，不得携带 sql 依赖。
// 对应 Java 版 com.mowen.chatroom.dao.services。
package services

import (
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// Worker 持久化层实体：worker（智能体），对应 workers 表。
type Worker struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Role          string `json:"role"`
	SystemPrompt  string `json:"systemPrompt"`
	ModelConfig   string `json:"modelConfig"` // JSON 对象字符串
	ConfigDir     string `json:"configDir"`
	WorkingDir    string `json:"workingDir"`
	Mode          string `json:"mode"`
	MemoryConfig  string `json:"memoryConfig"` // JSON 对象字符串
	DefaultSessionID string `json:"defaultSessionId"`
	// Config 员工（per-worker）运行参数覆盖：JSON 对象，仅含相对全局默认被修改的键；空 {} 表示全部继承全局。
	Config       string `json:"config"`
	UserMemory   string `json:"userMemory"`  // 用户记忆（纯文本，可编辑）
	ClientConfig string `json:"clientConfig"` // 客户配置（纯文本，可编辑）
	CreatedAt    int64  `json:"createdAt"`
	UpdatedAt    int64  `json:"updatedAt"`
	// SeedLoopType 新建员工这一刻要按哪一类默认模板铺画布（13 类字面值，空串 = standard）。
	//
	// 【不落库、不回收】workers 表没有这一列：画布类型一旦铺完就住在 agentloop_graphs.loop_type 里，
	// 之后用户在画布上切类型以那边为准，这里再存一份就是第二个事实来源。
	// 所以它只被 WorkersDao.Create 的种子那一句读走，其余场合是死值——json:"-" 也因此是刻意的：
	// 它不该出现在任何 HTTP 响应里，否则前端会以为「员工有个画布类型字段」可以回写。
	// 取值来自角色预设的 LoopType（前端套用预设时带上来），源:internal/dao/services/role_preset.go:RolePreset.LoopType
	SeedLoopType string `json:"-"`
}

// ModelConfigJSON 模型配置 JSON（解析失败返回空对象）。
//
// 【安全】返回值含明文 apiKey，仅限内部使用（落库、构造 ModelConfig）。
// 任何要进 HTTP 响应的场合必须改用 SafeModelConfigJSON()。
func (w *Worker) ModelConfigJSON() jsonx.Object {
	if o := jsonx.ParseObject(w.ModelConfig); o != nil {
		return o
	}
	return jsonx.NewObject()
}

// SafeModelConfigJSON 脱敏后的模型配置 JSON（apiKey 掩码 + apiKeySet 标志），供 HTTP 响应使用。
func (w *Worker) SafeModelConfigJSON() jsonx.Object {
	return config.MaskModelConfigJSON(w.ModelConfigJSON())
}

// MemoryConfigJSON 记忆配置 JSON（解析失败返回空对象）。
func (w *Worker) MemoryConfigJSON() jsonx.Object {
	if o := jsonx.ParseObject(w.MemoryConfig); o != nil {
		return o
	}
	return jsonx.NewObject()
}

// ConfigJSON 员工运行参数覆盖 JSON（解析失败返回空对象）。
func (w *Worker) ConfigJSON() jsonx.Object {
	if o := jsonx.ParseObject(w.Config); o != nil {
		return o
	}
	return jsonx.NewObject()
}

// Normalize 空串字段补默认值。
func (w *Worker) Normalize() {
	if w.Role == "" {
		w.Role = "assistant"
	}
	if w.Mode == "" {
		w.Mode = "assistant"
	}
	if w.ModelConfig == "" {
		w.ModelConfig = "{}"
	}
	if w.MemoryConfig == "" {
		w.MemoryConfig = "{}"
	}
	if w.Config == "" {
		w.Config = "{}"
	}
}

// ToJSON 对外 JSON（同时提供驼峰与下划线键，兼容前端两种写法）。
func (w *Worker) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", w.ID)
	o.Put("name", w.Name)
	o.Put("role", w.Role)
	o.Put("systemPrompt", w.SystemPrompt)
	o.Put("system_prompt", w.SystemPrompt)
	// 脱敏出口：不得把含明文 apiKey 的原始 modelConfig 吐给前端
	o.Put("modelConfig", w.SafeModelConfigJSON())
	o.Put("model_config", w.SafeModelConfigJSON())
	o.Put("configDir", w.ConfigDir)
	o.Put("config_dir", w.ConfigDir)
	o.Put("workingDir", w.WorkingDir)
	o.Put("working_dir", w.WorkingDir)
	o.Put("mode", w.Mode)
	o.Put("memoryConfig", w.MemoryConfigJSON())
	o.Put("defaultSessionId", w.DefaultSessionID)
	o.Put("default_session_id", w.DefaultSessionID)
	o.Put("config", w.ConfigJSON())
	o.Put("worker_config", w.ConfigJSON())
	o.Put("userMemory", w.UserMemory)
	o.Put("user_memory", w.UserMemory)
	o.Put("clientConfig", w.ClientConfig)
	o.Put("client_config", w.ClientConfig)
	o.Put("createdAt", w.CreatedAt)
	o.Put("updatedAt", w.UpdatedAt)
	return o
}

// IWorkersDao 持久化层契约：workers 表。
//
// 凡可能触发约束冲突 / 不存在的情况，均返回 error（对齐 Java 抛 BizException 的语义）：
// name 重复 → DUPLICATE_NAME；仍被外键引用 → WORKER_IN_USE；不存在 → NOT_FOUND。
type IWorkersDao interface {
	// Create 插入；name 重复时返回 DUPLICATE_NAME。
	Create(w *Worker) (*Worker, error)
	// FindByID 不存在返回 nil（数据库异常返回 error）。
	FindByID(id string) (*Worker, error)
	List() ([]*Worker, error)
	// Update 全量更新（除 id / created_at）；name 重复时返回 DUPLICATE_NAME；不存在返回 NOT_FOUND。
	Update(w *Worker) (*Worker, error)
	// Delete 物理删除；仍被外键引用时返回 WORKER_IN_USE；不存在返回 NOT_FOUND。
	Delete(id string) error
	// UpdateDefaultSession 回写默认会话 id（首次对话惰性生成）。
	UpdateDefaultSession(workerID, sessionID string) error
}
