package services

import (
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// ModelConfigRow 持久化层实体：一条模型配置（基本 URL 类型 / 默认模型），对应 model_configs 表。
type ModelConfigRow struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Provider   string `json:"provider"`
	Model      string `json:"model"`
	BaseURL    string `json:"baseUrl"`
	APIKey     string `json:"apiKey"`
	Temperature float64 `json:"temperature"`
	MaxTokens  int    `json:"maxTokens"`
	TimeoutMs  int    `json:"timeoutMs"`
	ConnectTimeoutMs int `json:"connectTimeoutMs"`
	MaxRetries int    `json:"maxRetries"`
	Thinking   bool   `json:"thinking"`
	ImageURLEnabled bool `json:"imageUrlEnabled"`
	// ReasoningEffort 推理强度（分级）：minimal/low/medium/high/maximum，空串表示不指定。
	ReasoningEffort string `json:"reasoningEffort"`
	BuiltIn   bool   `json:"builtIn"`
	SortOrder int    `json:"sortOrder"`
	CreatedAt int64  `json:"createdAt"`
}

// ToModelConfig 转为运行期值对象（明文 key 仅内部使用）。
func (r *ModelConfigRow) ToModelConfig() config.ModelConfig {
	return config.ModelConfig{
		Provider:         r.Provider,
		Model:            r.Model,
		BaseURL:          r.BaseURL,
		APIKey:           r.APIKey,
		Temperature:      r.Temperature,
		MaxTokens:        r.MaxTokens,
		TimeoutMs:        r.TimeoutMs,
		ConnectTimeoutMs: r.ConnectTimeoutMs,
		MaxRetries:       r.MaxRetries,
		Thinking:         r.Thinking,
		ImageURLEnabled:  r.ImageURLEnabled,
		ReasoningEffort:  r.ReasoningEffort,
	}
}

// ApplyModelConfig 把运行期值对象写回本实体（保留 id / 元数据 / 创建时间不变）。
func (r *ModelConfigRow) ApplyModelConfig(c *config.ModelConfig) {
	if c == nil {
		return
	}
	r.Provider = c.Provider
	r.Model = c.Model
	r.BaseURL = c.BaseURL
	r.APIKey = c.APIKey
	r.Temperature = c.Temperature
	r.MaxTokens = c.MaxTokens
	r.TimeoutMs = c.TimeoutMs
	r.ConnectTimeoutMs = c.ConnectTimeoutMs
	r.MaxRetries = c.MaxRetries
	r.Thinking = c.Thinking
	r.ImageURLEnabled = c.ImageURLEnabled
	r.ReasoningEffort = c.ReasoningEffort
}

// ToJSON 对外 JSON（脱敏，不含明文 key）。
func (r *ModelConfigRow) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", r.ID)
	o.Put("name", r.Name)
	o.Put("label", r.Name)
	o.Put("provider", r.Provider)
	o.Put("model", r.Model)
	o.Put("baseUrl", r.BaseURL)
	o.Put("apiKeySet", r.APIKey != "")
	if r.APIKey != "" {
		if len(r.APIKey) > 6 {
			o.Put("apiKey", r.APIKey[:6]+"****")
		} else {
			o.Put("apiKey", "****")
		}
	}
	o.Put("builtIn", r.BuiltIn)
	o.Put("temperature", r.Temperature)
	o.Put("maxTokens", r.MaxTokens)
	o.Put("timeoutMs", r.TimeoutMs)
	o.Put("connectTimeoutMs", r.ConnectTimeoutMs)
	o.Put("maxRetries", r.MaxRetries)
	o.Put("thinking", r.Thinking)
	o.Put("imageUrlEnabled", r.ImageURLEnabled)
	o.Put("reasoningEffort", r.ReasoningEffort)
	return o
}

// GlobalDefaultModelRow 持久化层实体：全局默认模型配置（global_default_model 表，单行）。
//
// 与 model_configs「预设值表」彻底解耦：选择预设时仅把预设字段拷贝到本实体。
type GlobalDefaultModelRow struct {
	ID         string  `json:"id"`
	Provider   string  `json:"provider"`
	Model      string  `json:"model"`
	BaseURL    string  `json:"baseUrl"`
	APIKey     string  `json:"apiKey"`
	Temperature float64 `json:"temperature"`
	MaxTokens  int     `json:"maxTokens"`
	TimeoutMs  int     `json:"timeoutMs"`
	ConnectTimeoutMs int `json:"connectTimeoutMs"`
	MaxRetries int     `json:"maxRetries"`
	Thinking   bool    `json:"thinking"`
	ImageURLEnabled bool `json:"imageUrlEnabled"`
	ReasoningEffort string `json:"reasoningEffort"`
}

// ToModelConfig 转为运行期值对象（明文 key 仅内部使用）。
func (r *GlobalDefaultModelRow) ToModelConfig() config.ModelConfig {
	return config.ModelConfig{
		Provider:         r.Provider,
		Model:            r.Model,
		BaseURL:          r.BaseURL,
		APIKey:           r.APIKey,
		Temperature:      r.Temperature,
		MaxTokens:        r.MaxTokens,
		TimeoutMs:        r.TimeoutMs,
		ConnectTimeoutMs: r.ConnectTimeoutMs,
		MaxRetries:       r.MaxRetries,
		Thinking:         r.Thinking,
		ImageURLEnabled:  r.ImageURLEnabled,
		ReasoningEffort:  r.ReasoningEffort,
	}
}

// ApplyModelConfig 把运行期值对象写回本实体。
func (r *GlobalDefaultModelRow) ApplyModelConfig(c *config.ModelConfig) {
	if c == nil {
		return
	}
	r.Provider = c.Provider
	r.Model = c.Model
	r.BaseURL = c.BaseURL
	r.APIKey = c.APIKey
	r.Temperature = c.Temperature
	r.MaxTokens = c.MaxTokens
	r.TimeoutMs = c.TimeoutMs
	r.ConnectTimeoutMs = c.ConnectTimeoutMs
	r.MaxRetries = c.MaxRetries
	r.Thinking = c.Thinking
	r.ImageURLEnabled = c.ImageURLEnabled
	r.ReasoningEffort = c.ReasoningEffort
}

// ToJSON 对外 JSON（脱敏，不含明文 key）。
func (r *GlobalDefaultModelRow) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("provider", r.Provider)
	o.Put("model", r.Model)
	o.Put("baseUrl", r.BaseURL)
	o.Put("apiKeySet", r.APIKey != "")
	if r.APIKey != "" {
		if len(r.APIKey) > 6 {
			o.Put("apiKey", r.APIKey[:6]+"****")
		} else {
			o.Put("apiKey", "****")
		}
	}
	o.Put("temperature", r.Temperature)
	o.Put("maxTokens", r.MaxTokens)
	o.Put("timeoutMs", r.TimeoutMs)
	o.Put("connectTimeoutMs", r.ConnectTimeoutMs)
	o.Put("maxRetries", r.MaxRetries)
	o.Put("thinking", r.Thinking)
	o.Put("imageUrlEnabled", r.ImageURLEnabled)
	o.Put("reasoningEffort", r.ReasoningEffort)
	return o
}

// IModelConfigDao 持久化层契约：model_configs 预设值表 + global_default_model 全局默认配置。
type IModelConfigDao interface {
	// Create 插入。
	Create(r *ModelConfigRow) (*ModelConfigRow, error)
	// FindByID 按 id 查找，不存在返回 nil（数据库异常返回 error）。
	FindByID(id string) (*ModelConfigRow, error)
	// List 列出全部配置（按 sort_order 升序）。
	List() ([]*ModelConfigRow, error)
	// Update 全量更新（除 id / created_at / built_in）；不存在返回 NOT_FOUND。
	Update(r *ModelConfigRow) (*ModelConfigRow, error)
	// Delete 删除非内置配置；内置配置不允许删除（返回 BAD_REQUEST）；不存在返回 NOT_FOUND。
	Delete(id string) error
	// EnsureBuiltIns 确保内置基本 URL 类型已初始化（幂等）。
	EnsureBuiltIns()
	// GetGlobalDefault 读取全局默认模型配置（global_default_model 单行；不存在返回 nil）。
	GetGlobalDefault() (*GlobalDefaultModelRow, error)
	// SaveGlobalDefault 写入全局默认模型配置（global_default_model 单行，幂等 upsert）。
	SaveGlobalDefault(r *GlobalDefaultModelRow) error
}
