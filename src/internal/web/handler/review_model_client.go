package handler

import (
	clientimpl "github.com/mowen/mowen-go/src/internal/client/impl"
	"github.com/mowen/mowen-go/src/internal/client/spi"
	"github.com/mowen/mowen-go/src/internal/config"
)

// modelClientFactory 构造 LLM client 的工厂钩子。
//
// 默认走 client/impl.Create（OpenAI 兼容 / mock / DeepSeek 工厂，由 impl 的 init 注册）。
// 自动生成评审员 handler 走这个钩子而非直接 import clientimpl.Create，使单测可替换为 stub
// （mock provider 只回声，无法产生 tool_calls；需要专用 stub 才能验证 LLM 完整路径）。
var modelClientFactory = func(mc config.ModelConfig) (spi.ModelClient, error) {
	return clientimpl.Create(mc)
}
