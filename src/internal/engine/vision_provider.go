package engine

import "strings"

// 视觉模型的两种协议后端（与 nuphus vision.rs 的 VisionProvider 同义，取值为小写串，
// 直接进 JSON 请求体与响应解析的分支判断）。
const (
	VisionProviderOpenAI    = "openai"
	VisionProviderAnthropic = "anthropic"
)

// ResolveVisionProvider 是「这条请求该走哪种协议」的唯一出处。
//
// 为什么只能有一处：判定结果决定的是**请求体的形状**（OpenAI 的 image_url data URL 对
// Anthropic 的 base64 source block）与**鉴权头**（authorization Bearer 对 x-api-key +
// anthropic-version）。两处各抄一遍时，改错的那一处不会报错，只会让一份本来能用的配置
// 收到 404/400 —— 症状看起来像 key 坏了或模型名写错，实际是协议发错了门。
//
// explicit 是 NUPHUS_MCP_VISION_PROVIDER 的原值；识别 `anthropic`/`claude` 为原生 Messages，
// `openai`/`openai-compatible` 为兼容 Chat Completions，空值与 `auto` 按 baseURL 推断。
// 未识别的 explicit 值不报错也不生效（落回推断），与这两处调用点原本的宽松读法一致；
// 需要严格校验的话应在配置入口做，不该由这条判定链承担。
//
// 推断那一步认的是主机串里**含不含 `anthropic`**，不是 `anthropic.com`：第三方
// Anthropic 兼容网关（如 api.minimax.io/anthropic、anyrouter 那类以 /anthropic 结尾的
// 反代）走的确实是原生 Messages 协议，只认官方域名的话它们会被当 OpenAI 兼容发出去，
// 而那种失败不带「协议错了」这个主语。参照实现见 nuphus-mcp crates/nuphus-mcp/src/vision.rs:53。
func ResolveVisionProvider(explicit, baseURL string) string {
	switch strings.ToLower(strings.TrimSpace(explicit)) {
	case "anthropic", "claude":
		return VisionProviderAnthropic
	case "openai", "openai-compatible":
		return VisionProviderOpenAI
	}
	if strings.Contains(strings.ToLower(baseURL), "anthropic") {
		return VisionProviderAnthropic
	}
	return VisionProviderOpenAI
}
