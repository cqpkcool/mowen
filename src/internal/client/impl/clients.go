package impl

import (
	"strings"
	"sync"

	"github.com/mowen/mowen-go/src/internal/client/spi"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/config"
)

// ModelClients 模型层：客户端注册表 + 工厂。
//
// 按配置中的 provider 选择实现，新增供应商只需 Register。
// 各供应商均为独立构造器（OpenAiCompatClient 为 OpenAI 兼容协议共享实现，
// NewDeepSeekClient 复用协议并固定 kind，NewMockModelClient 离线回声），
// 避免把所有供应商塞进单一工厂类（对齐 mowen-core 架构）。
type ModelClientFactory func(cfg config.ModelConfig) spi.ModelClient

var (
	// registry 供应商构造器表。
	//
	// 【并发】早期实现是裸 map：Register 写、Kinds/CreateWithKind 读，三者都无锁。
	// 运行期任意一次动态注册与并发创建客户端相遇即触发 map 并发读写 panic（Go runtime 直接终止进程）。
	// 这里改为 RWMutex 保护；init 期注册仍是无竞争的常规路径。
	registryMu  sync.RWMutex
	registry    = map[string]ModelClientFactory{}
	defaultKind = "openai"
)

func init() {
	Register("openai", func(c config.ModelConfig) spi.ModelClient { return NewOpenAiClient(c) })
	Register("mock", func(c config.ModelConfig) spi.ModelClient { return NewMockModelClient(c) })
	// DeepSeek 用独立构造器（基于 OpenAiCompatClient 复用协议，kind 固定为 deepseek）
	Register("deepseek", func(c config.ModelConfig) spi.ModelClient { return NewDeepSeekClient(c) })
	// oMLX（本机 MLX 推理服务）同样复用 OpenAI 兼容协议，kind 固定为 omlx
	Register("omlx", func(c config.ModelConfig) spi.ModelClient { return NewOmlxClient(c) })
}

// Register 注册一个供应商构造器（kind 大小写不敏感）。
func Register(kind string, factory ModelClientFactory) {
	registryMu.Lock()
	defer registryMu.Unlock()
	registry[strings.ToLower(kind)] = factory
}

// Kinds 已注册供应商集合。
func Kinds() []string {
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := make([]string, 0, len(registry))
	for k := range registry {
		out = append(out, k)
	}
	return out
}

func normalizeKind(kind string) string {
	if strings.TrimSpace(kind) == "" {
		return defaultKind
	}
	return strings.ToLower(kind)
}

// Create 按配置 provider 创建客户端。
func Create(cfg config.ModelConfig) (spi.ModelClient, error) {
	return CreateWithKind(cfg, normalizeKind(cfg.Provider))
}

// CreateWithKind 按指定供应商创建；未知取值回落到默认实现。
// 非 mock 且 baseUrl / model 缺失时返回 MODEL_NOT_CONFIGURED 错误（交由上层转 409）。
func CreateWithKind(cfg config.ModelConfig, kind string) (spi.ModelClient, error) {
	k := normalizeKind(kind)
	if k != "mock" && !cfg.Usable() {
		return nil, common.ErrModelNotConfigured("模型未配置完整：baseUrl 与 model 均不可为空")
	}
	registryMu.RLock()
	factory, ok := registry[k]
	if !ok {
		factory = registry[defaultKind]
	}
	registryMu.RUnlock()
	if factory == nil {
		return nil, common.ErrModelNotConfigured("未注册的模型供应商: " + k)
	}
	return factory(cfg), nil
}
