package handler

import (
	"strings"

	clientimpl "github.com/mowen/mowen-go/src/internal/client/impl"
	"github.com/mowen/mowen-go/src/internal/client/spi"
	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// modelClientFactory 构造 LLM client 的工厂钩子。
//
// 默认走 client/impl.Create（OpenAI 兼容 / mock / DeepSeek 工厂，由 impl 的 init 注册）。
// handler 里需要「代发一次模型调用」的路径（角色预设自动生成、画布模板整理）走这个钩子
// 而非直接 import clientimpl.Create，使单测可替换为 stub（mock provider 只回声，
// 无法产生 tool_calls；需要专用 stub 才能验证 LLM 完整路径）。
var modelClientFactory = func(mc config.ModelConfig) (spi.ModelClient, error) {
	return clientimpl.Create(mc)
}

// resolveWorkerModelConfig 解析 worker 自己的 modelConfig JSON；空 / 解析失败回退全局默认。
func resolveWorkerModelConfig(worker *daosvc.Worker, owner *WorkerHandler) (config.ModelConfig, error) {
	mc := config.DefaultModelConfig()
	if s := strings.TrimSpace(worker.ModelConfig); s != "" && s != "{}" {
		if obj := jsonx.ParseObject(s); obj != nil {
			if v := obj.Str("provider"); v != "" {
				mc.Provider = v
			}
			if v := obj.Str("model"); v != "" {
				mc.Model = v
			}
			if v := obj.Str("baseUrl"); v != "" {
				mc.BaseURL = v
			}
			if v := obj.Str("apiKey"); v != "" {
				mc.APIKey = v
			}
		}
	}
	// 回退：worker 没配 / 配了但 provider/model 为空 → 继续走 client.Create，
	// 让它在 baseUrl/model 缺失时返回 MODEL_NOT_CONFIGURED（对齐 CreateWithKind 行为）。
	return mc, nil
}

// truncateRunes 按 rune 截断（超长时追加省略号）。
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
