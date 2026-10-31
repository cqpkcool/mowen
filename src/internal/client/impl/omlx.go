package impl

import (
	"github.com/mowen/mowen-go/src/internal/config"
)

// oMLX 本地推理服务客户端（Apple Silicon 上的 MLX 后端，github.com/jundot/omlx）。
//
// oMLX 的 /v1/chat/completions 与 OpenAI 协议兼容（含 image_url 多模态块），
// 因此直接复用 OpenAiCompatClient 的通用协议处理，不重写一遍收发。
//
// 独立成构造器（而非在注册表里直接复用 openai）与 deepseek 同理：
//   - kind 恒为 omlx，保证状态栏 / 调用追踪里的 provider 字段能认出这是本机推理服务；
//   - 为 oMLX 特有行为预留扩展点（OCR 白名单模型、/v1/mcp/* 等）。
//
// baseUrl 由用户在「模型配置」里填服务根地址（如 http://localhost:8000/v1），
// 端点拼接沿用 ModelConfig.Endpoint() 的 baseUrl + "/chat/completions" 规则，本构造器不改写。
func NewOmlxClient(cfg config.ModelConfig) *OpenAiCompatClient {
	c := NewOpenAiCompatClient(cfg)
	c.kindValue = "omlx"
	return c
}
