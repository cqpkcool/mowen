package config

import (
	"embed"
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

//go:embed resources/model-default-specs.properties
var modelDefaultsFS embed.FS

// modelDefaultSpecs 模型调用参数默认值的唯一权威来源：嵌入资源
// resources/model-default-specs.properties。DefaultModelConfig() 由此派生，
// 代码内仅保留「资源缺失 / 解析失败」时的兜底值（与资源内容保持一致）。
var modelDefaultSpecs = func() props {
	p := newProps()
	b, err := modelDefaultsFS.ReadFile("resources/model-default-specs.properties")
	if err != nil {
		log.Warn("内置模型默认配置资源 model-default-specs.properties 未找到，使用代码内兜底值")
		return p
	}
	p.load(string(b))
	return p
}()

// ModelConfig 配置层：一次模型调用所需的完整参数（值对象）。
//
// 运行期的真实默认值来自数据库 global_default_model 表（可运行时修改）；
// 单个 worker 可通过 workers.model_config 局部覆盖，覆盖逻辑见 Merge。
// 新建预设 / 前端兜底渲染所需的缺省初始值由 DefaultModelConfig() 提供，
// 与 schema-unified.sql 的列 DEFAULT 保持一致。
type ModelConfig struct {
	Provider         string
	Model            string
	BaseURL          string
	APIKey           string
	Temperature      float64
	MaxTokens        int
	TimeoutMs        int
	ConnectTimeoutMs int
	MaxRetries       int
	// MaxRetryAttemptsCap 网络层重试总次数的硬上限（与「模型调用失败重试次数」独立维度）：
	// withRetry 在请求失败时按 MaxRetries 退避重试，本值封顶其总次数，防止 model.maxRetries
	// 配得过大导致长时间阻塞且无法中断。默认 5，可由 model.maxRetryAttemptsCap 配置。
	MaxRetryAttemptsCap int
	// RetryBackoffMs 网络层退避上限（毫秒）：指数退避封顶到该值，避免退避无限增长。
	// 默认 3000，可由 model.retryBackoffMs 配置。
	RetryBackoffMs int
	Thinking       bool
	// SseIdleMs 流式请求的「内容感知空闲超时」（毫秒）。独立于 TimeoutMs：
	// 非流式用 TimeoutMs 作总耗时上限；流式用 SseIdleMs 判定「多久没收到真实内容分片」算超时
	// （对齐 grok-build 的 last_content_chunk_at 内容感知 idle 超时，默认 900s / 15min）。
	// 0 表示未配置 → 回退 900000（15min）。该值应足够大以容忍模型长思考 / 长工具结果，
	// 真正「连接假活（只发心跳不吐字）」由 WireIdleMs 线路静默看门狗兜底。
	SseIdleMs int
	// WireIdleMs 流式「线路静默」看门狗超时（毫秒），与 SseIdleMs（内容感知空闲）相互独立。
	// 只关心「整条连接是否彻底无字节」：keepalive / 注释行 / 空行都算有字节、会续命；
	// 仅当完全无字节持续超时才判定死连接（TCP 半开 / 代理卡死 / 对端崩溃但连接未断）。
	// 默认 0 → 调用方回退 max(sseIdleMs*3, 900000)，即不小于 15min。
	WireIdleMs int
	// ImageURLEnabled 不支持 vision 的本地后端应关闭，图片退化为文本占位符。
	ImageURLEnabled bool
	// ReasoningEffort 推理强度（minimal/low/medium/high/maximum），空串表示「不指定 / 继承」。
	ReasoningEffort string
}

// DefaultModelConfig 模型配置的初始值（新建预设 / 全局默认 / 前端兜底渲染的统一来源）。
//
// 默认值来自嵌入资源 resources/model-default-specs.properties（权威来源），
// 并与 dao/embed/schema-unified.sql 的列 DEFAULT 保持一致；其中 temperature / thinking
// 经确认取 0.7 / true。任何需要「模型配置缺省值」的地方都应调用本函数，
// 不要再在 handler / 前端散落写死字面量，避免默认值漂移。
func DefaultModelConfig() ModelConfig {
	s := modelDefaultSpecs
	return ModelConfig{
		Temperature:         s.float("model.temperature", 0.7),
		MaxTokens:           s.num("model.maxTokens", 100000),
		TimeoutMs:           s.num("model.timeoutMs", 120000),
		ConnectTimeoutMs:    s.num("model.connectTimeoutMs", 8000),
		MaxRetries:          s.num("model.maxRetries", 1),
		MaxRetryAttemptsCap: s.num("model.maxRetryAttemptsCap", 5),
		RetryBackoffMs:      s.num("model.retryBackoffMs", 3000),
		Thinking:            s.boolean("model.thinking", true),
		ImageURLEnabled:     s.boolean("model.imageUrlEnabled", false),
		ReasoningEffort:     s.str("model.reasoningEffort", ""),
	}
}

// Copy 返回值拷贝。
func (m ModelConfig) Copy() ModelConfig { return m }

// Endpoint 调用端点（<baseUrl>/chat/completions，归一化结尾斜杠）。
func (m ModelConfig) Endpoint() string {
	b := strings.TrimRight(strings.TrimSpace(m.BaseURL), "/")
	return b + "/chat/completions"
}

// Usable 是否已具备可调用条件（至少要有 baseUrl 与 model）。
func (m ModelConfig) Usable() bool {
	return strings.TrimSpace(m.BaseURL) != "" && strings.TrimSpace(m.Model) != ""
}

// Merge 以本配置为基线，用 override 中出现的字段覆盖，返回新实例。
// nil / 空串字段视为「未指定」，不覆盖。
func (m ModelConfig) Merge(override jsonx.Object) ModelConfig {
	c := m.Copy()
	if len(override) == 0 {
		return c
	}
	c.Provider = pickStr(override, c.Provider, "provider")
	c.Model = pickStr(override, c.Model, "model", "model_name", "modelName")
	c.BaseURL = pickStr(override, c.BaseURL, "baseUrl", "base_url", "url", "endpoint")
	c.APIKey = pickStr(override, c.APIKey, "apiKey", "api_key", "key")
	c.Temperature = pickFloat(override, c.Temperature, "temperature")
	c.MaxTokens = pickPositive(override, c.MaxTokens, "maxTokens", "max_tokens")
	c.TimeoutMs = pickPositive(override, c.TimeoutMs, "timeoutMs", "timeout_ms")
	c.ConnectTimeoutMs = pickPositive(override, c.ConnectTimeoutMs, "connectTimeoutMs", "connect_timeout_ms")
	c.MaxRetries = pickPositive(override, c.MaxRetries, "maxRetries", "max_retries")
	// 网络层重试总次数硬上限 / 退避封顶：原 openai_compat.go 写死的 maxRetryAttemptsCap=5 / maxRetryBackoffMs=3000，
	// 现收口为可配置项（model.maxRetryAttemptsCap / model.retryBackoffMs），经此 Merge 透传持久化。
	c.MaxRetryAttemptsCap = pickPositive(override, c.MaxRetryAttemptsCap, "maxRetryAttemptsCap")
	c.RetryBackoffMs = pickPositive(override, c.RetryBackoffMs, "retryBackoffMs")
	c.SseIdleMs = pickPositive(override, c.SseIdleMs, "sseIdleMs", "sse_idle_ms")
	c.WireIdleMs = pickPositive(override, c.WireIdleMs, "wireIdleMs", "wire_idle_ms")
	c.Thinking = pickBool(override, c.Thinking, "thinking")
	c.ImageURLEnabled = pickBool(override, c.ImageURLEnabled, "imageUrlEnabled", "image_url_enabled")
	// 空串视为「不指定」，保留默认（与 provider/model 的继承语义一致）
	c.ReasoningEffort = pickStr(override, c.ReasoningEffort, "reasoningEffort", "reasoning_effort")
	return c
}

// ToSafeJSON 对外 JSON（脱敏：apiKey 仅返回掩码）。
func (m ModelConfig) ToSafeJSON() jsonx.Object {
	o := m.ToJSON()
	o.Put("apiKey", MaskKey(m.APIKey))
	o.Put("apiKeySet", strings.TrimSpace(m.APIKey) != "")
	return o
}

// ToJSON 完整 JSON（含明文 key，仅供内部使用）。
func (m ModelConfig) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("provider", m.Provider)
	o.Put("model", m.Model)
	o.Put("baseUrl", m.BaseURL)
	o.Put("apiKey", m.APIKey)
	o.Put("temperature", m.Temperature)
	o.Put("maxTokens", m.MaxTokens)
	o.Put("timeoutMs", m.TimeoutMs)
	o.Put("connectTimeoutMs", m.ConnectTimeoutMs)
	o.Put("maxRetries", m.MaxRetries)
	o.Put("maxRetryAttemptsCap", m.MaxRetryAttemptsCap)
	o.Put("retryBackoffMs", m.RetryBackoffMs)
	o.Put("sseIdleMs", m.SseIdleMs)
	o.Put("wireIdleMs", m.WireIdleMs)
	o.Put("thinking", m.Thinking)
	o.Put("imageUrlEnabled", m.ImageURLEnabled)
	o.Put("reasoningEffort", m.ReasoningEffort)
	return o
}

// MaskKey 掩码 API key：长度 ≤8 全掩，否则保留首尾 4 位。
func MaskKey(key string) string {
	if strings.TrimSpace(key) == "" {
		return ""
	}
	if len(key) <= 8 {
		return "****"
	}
	return key[:4] + "****" + key[len(key)-4:]
}

// IsMaskedKey 判断一个字符串是否为掩码占位符（含 ****）。
// 用于识别前端回传或 DB 中已被污染的 apiKey。
func IsMaskedKey(key string) bool {
	return strings.Contains(strings.TrimSpace(key), "****")
}

// String 便于日志（key 已掩码）。
func (m ModelConfig) String() string {
	return "ModelConfig{" + m.Provider + "/" + m.Model + " @ " + m.BaseURL + ", key=" + MaskKey(m.APIKey) + "}"
}

// modelConfigKeyAliases modelConfig JSON 中表示 API 密钥的键名（兼容驼峰与下划线两种写法）。
var modelConfigKeyAliases = []string{"apiKey", "api_key", "apikey"}

// MaskModelConfigJSON 对模型配置 JSON 做出口脱敏：把 apiKey 换成掩码值，并补 apiKeySet 标志。
//
// 【安全红线】任何面向 HTTP 响应的出口（Worker / StudioPersona / PersonaSnapshot / Reviewer 的 ToJSON）
// 都必须经过本函数。早期实现直接把落库的原始串（含明文 apiKey）吐回前端，
// GET /api/ai/workers 即可批量拉取全部密钥。
func MaskModelConfigJSON(o jsonx.Object) jsonx.Object {
	if o == nil {
		return jsonx.NewObject()
	}
	raw := ""
	for _, k := range modelConfigKeyAliases {
		if v := o.Str(k); v != "" {
			raw = v
			break
		}
	}
	for i, k := range modelConfigKeyAliases {
		if i == 0 {
			o.Put(k, MaskKey(raw))
			continue
		}
		// 只清理实际存在的别名键，避免给下划线风格的前端凭空多出字段
		if _, ok := o[k]; ok {
			o.Put(k, MaskKey(raw))
		}
	}
	o.Put("apiKeySet", strings.TrimSpace(raw) != "")
	return o
}

// ------------------------------------------------------------ 取值助手

// pickStr 按多个候选键取首个非空白字符串，均缺失返回 def。
func pickStr(o jsonx.Object, def string, keys ...string) string {
	for _, k := range keys {
		if v, ok := o[k]; ok {
			if s, isStr := v.(string); isStr && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return def
}

// pickPositive 按多个候选键取首个「> 0」的整数（对齐 Java num() 只接受正数的语义）。
func pickPositive(o jsonx.Object, def int, keys ...string) int {
	for _, k := range keys {
		v, ok := o[k]
		if !ok || v == nil {
			continue
		}
		if n, ok2 := jsonx.TryInt(v); ok2 && n > 0 {
			return n
		}
	}
	return def
}

// pickFloat 按多个候选键取首个可解析浮点数。
func pickFloat(o jsonx.Object, def float64, keys ...string) float64 {
	for _, k := range keys {
		v, ok := o[k]
		if !ok || v == nil {
			continue
		}
		if f, ok2 := jsonx.TryFloat(v); ok2 {
			return f
		}
	}
	return def
}

// pickBool 按多个候选键取首个可解析布尔值。
func pickBool(o jsonx.Object, def bool, keys ...string) bool {
	for _, k := range keys {
		v, ok := o[k]
		if !ok || v == nil {
			continue
		}
		if b, ok2 := jsonx.TryBool(v); ok2 {
			return b
		}
	}
	return def
}
