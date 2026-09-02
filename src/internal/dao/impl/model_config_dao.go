package impl

import (
	"database/sql"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

const modelConfigCols = "id,name,provider,model,base_url,api_key,temperature,max_tokens,timeout_ms," +
	"connect_timeout_ms,max_retries,thinking,image_url_enabled,reasoning_effort," +
	"built_in,sort_order,created_at"

// ModelConfigDao 持久化层实现：model_configs 预设值表 + global_default_model 全局默认配置。
type ModelConfigDao struct {
	ds *DataStore
}

var _ services.IModelConfigDao = (*ModelConfigDao)(nil)

// NewModelConfigDao 构造。
func NewModelConfigDao(ds *DataStore) *ModelConfigDao { return &ModelConfigDao{ds: ds} }

// Create 插入。
func (d *ModelConfigDao) Create(r *services.ModelConfigRow) (*services.ModelConfigRow, error) {
	now := time.Now().UnixMilli()
	if r.ID == "" {
		r.ID = common.IDOf("mc")
	}
	r.CreatedAt = now
	err := d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec(
			"INSERT INTO model_configs("+modelConfigCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			r.ID, r.Name, r.Provider, r.Model, r.BaseURL, r.APIKey, r.Temperature, r.MaxTokens,
			r.TimeoutMs, r.ConnectTimeoutMs, r.MaxRetries, boolToInt(r.Thinking),
			boolToInt(r.ImageURLEnabled), orEmpty(r.ReasoningEffort), boolToInt(r.BuiltIn),
			r.SortOrder, r.CreatedAt)
		return e
	})
	if err != nil {
		return nil, err
	}
	return r, nil
}

// FindByID 按 id 查找，不存在返回 nil。
func (d *ModelConfigDao) FindByID(id string) (*services.ModelConfigRow, error) {
	if id == "" {
		return nil, nil
	}
	var out *services.ModelConfigRow
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query("SELECT "+modelConfigCols+" FROM model_configs WHERE id=?", id)
		if e != nil {
			return e
		}
		defer rows.Close()
		if rows.Next() {
			r, e2 := mapModelConfig(rows)
			if e2 != nil {
				return e2
			}
			out = r
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// GetGlobalDefault 读取全局默认模型配置（global_default_model 单行；不存在返回 nil）。
func (d *ModelConfigDao) GetGlobalDefault() (*services.GlobalDefaultModelRow, error) {
	var out *services.GlobalDefaultModelRow
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(
			"SELECT id,provider,model,base_url,api_key,temperature,max_tokens,timeout_ms," +
				"connect_timeout_ms,max_retries,thinking,image_url_enabled,reasoning_effort " +
				"FROM global_default_model WHERE id='global'")
		if e != nil {
			return e
		}
		defer rows.Close()
		if rows.Next() {
			r, e2 := mapGlobalDefault(rows)
			if e2 != nil {
				return e2
			}
			out = r
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// SaveGlobalDefault 写入全局默认模型配置（global_default_model 单行，幂等 upsert）。
func (d *ModelConfigDao) SaveGlobalDefault(r *services.GlobalDefaultModelRow) error {
	return d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec(
			"INSERT INTO global_default_model(id,provider,model,base_url,api_key,temperature,"+
				"max_tokens,timeout_ms,connect_timeout_ms,max_retries,thinking,"+
				"image_url_enabled,reasoning_effort) VALUES('global',?,?,?,?,?,?,?,?,?,?,?,?) "+
				"ON CONFLICT(id) DO UPDATE SET "+
				"provider=excluded.provider,model=excluded.model,base_url=excluded.base_url,"+
				"api_key=excluded.api_key,temperature=excluded.temperature,max_tokens=excluded.max_tokens,"+
				"timeout_ms=excluded.timeout_ms,connect_timeout_ms=excluded.connect_timeout_ms,"+
				"max_retries=excluded.max_retries,thinking=excluded.thinking,"+
				"image_url_enabled=excluded.image_url_enabled,reasoning_effort=excluded.reasoning_effort",
			r.Provider, r.Model, r.BaseURL, r.APIKey, r.Temperature, r.MaxTokens, r.TimeoutMs,
			r.ConnectTimeoutMs, r.MaxRetries, boolToInt(r.Thinking), boolToInt(r.ImageURLEnabled),
			orEmpty(r.ReasoningEffort))
		return e
	})
}

// List 列出全部配置（按 sort_order 升序）。
func (d *ModelConfigDao) List() ([]*services.ModelConfigRow, error) {
	var out []*services.ModelConfigRow
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(
			"SELECT "+modelConfigCols+" FROM model_configs ORDER BY sort_order ASC, created_at ASC")
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			r, e2 := mapModelConfig(rows)
			if e2 != nil {
				return e2
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Update 全量更新（除 id / created_at / built_in）；不存在返回 NOT_FOUND。
func (d *ModelConfigDao) Update(r *services.ModelConfigRow) (*services.ModelConfigRow, error) {
	var affected int64
	err := d.ds.Exec(func(db *sql.DB) error {
		res, e := db.Exec(
			"UPDATE model_configs SET name=?,provider=?,model=?,base_url=?,api_key=?,"+
				"temperature=?,max_tokens=?,timeout_ms=?,connect_timeout_ms=?,max_retries=?,"+
				"thinking=?,image_url_enabled=?,reasoning_effort=? WHERE id=?",
			r.Name, r.Provider, r.Model, r.BaseURL, r.APIKey, r.Temperature, r.MaxTokens,
			r.TimeoutMs, r.ConnectTimeoutMs, r.MaxRetries, boolToInt(r.Thinking),
			boolToInt(r.ImageURLEnabled), orEmpty(r.ReasoningEffort), r.ID)
		if e != nil {
			return e
		}
		affected, _ = res.RowsAffected()
		return nil
	})
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		return nil, common.ErrNotFound("模型配置不存在: " + r.ID)
	}
	return r, nil
}

// Delete 删除非内置配置；内置配置不允许删除。
func (d *ModelConfigDao) Delete(id string) error {
	existing, err := d.FindByID(id)
	if err != nil {
		return err
	}
	if existing == nil {
		return common.ErrNotFound("模型配置不存在: " + id)
	}
	if existing.BuiltIn {
		return common.ErrBadRequest("内置模型配置不允许删除")
	}
	return d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec("DELETE FROM model_configs WHERE id=?", id)
		return e
	})
}

// EnsureBuiltIns 确保内置基本 URL 类型已初始化（幂等）。
func (d *ModelConfigDao) EnsureBuiltIns() {
	if list, err := d.List(); err == nil && len(list) == 0 {
		d.seedBuiltIns()
	}
	d.ensureGlobalDefault()
}

func (d *ModelConfigDao) seedBuiltIns() {
	now := time.Now().UnixMilli()
	order := 0
	// 基本 URL 类型（种子）。全局默认配置独立存于 global_default_model 表。
	builtIns := [][4]string{
		{"DeepSeek 官方", "deepseek", "deepseek-v4-flash", "https://api.deepseek.com"},
		{"内网 MLX", "openai", "Qwen3.6-35B-A3B-8bit", "http://192.168.8.223:8883/v1"},
		{"离线回声（自检）", "mock", "mock", "mock://local"},
	}
	def := config.DefaultModelConfig()
	for _, bi := range builtIns {
		r := &services.ModelConfigRow{
			ID:                common.IDOf("mc"),
			Name:              bi[0],
			Provider:          bi[1],
			Model:             bi[2],
			BaseURL:           bi[3],
			BuiltIn:           true,
			SortOrder:         order,
			CreatedAt:         now,
			Temperature:       def.Temperature,
			MaxTokens:         def.MaxTokens,
			TimeoutMs:         def.TimeoutMs,
			ConnectTimeoutMs:  def.ConnectTimeoutMs,
			MaxRetries:        def.MaxRetries,
			Thinking:          def.Thinking,
			ImageURLEnabled:   def.ImageURLEnabled,
			ReasoningEffort:   def.ReasoningEffort,
		}
		_, _ = d.Create(r)
		order++
	}
}

// ensureGlobalDefault 确保全局默认配置行存在（仅当为空时 seed）。
func (d *ModelConfigDao) ensureGlobalDefault() {
	if g, err := d.GetGlobalDefault(); err == nil && g != nil {
		return // 已初始化
	}
	all, err := d.List()
	if err != nil || len(all) == 0 {
		return
	}
	// 优先以「本地/内网端点」的内置预设作为种子默认值；否则回退到第一个内置预设。
	var seed *services.ModelConfigRow
	var firstBuiltIn *services.ModelConfigRow
	for _, r := range all {
		if !r.BuiltIn {
			continue
		}
		if firstBuiltIn == nil {
			firstBuiltIn = r
		}
		if r.BaseURL != "" && (strings.Contains(r.BaseURL, "192.168") || strings.Contains(r.BaseURL, "localhost") ||
			strings.Contains(r.BaseURL, "127.0.0.1")) {
			seed = r
			break
		}
	}
	if seed == nil {
		if firstBuiltIn != nil {
			seed = firstBuiltIn
		} else {
			seed = all[0]
		}
	}
	g := &services.GlobalDefaultModelRow{
		ID:               "global",
		Provider:         seed.Provider,
		Model:            seed.Model,
		BaseURL:          seed.BaseURL,
		APIKey:           seed.APIKey,
		Temperature:      seed.Temperature,
		MaxTokens:        seed.MaxTokens,
		TimeoutMs:        seed.TimeoutMs,
		ConnectTimeoutMs: seed.ConnectTimeoutMs,
		MaxRetries:       seed.MaxRetries,
		Thinking:         seed.Thinking,
		ImageURLEnabled:  seed.ImageURLEnabled,
		ReasoningEffort:  seed.ReasoningEffort,
	}
	_ = d.SaveGlobalDefault(g)
}
