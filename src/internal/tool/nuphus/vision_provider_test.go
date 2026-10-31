package nuphus

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/engine"
)

// TestLoadVisionConfigUsesSharedProviderRule 钉住「nuphus 那侧的配置入口真的走了那条判定链」。
//
// 上一轮的缺陷形状是：engine 侧与 nuphus 侧各抄一份 base URL 判定，nuphus 侧只认
// anthropic.com，于是同一个环境变量组合在两个入口给出不同协议 —— 而 desktop_vision
// 用的是 nuphus 侧那份。这里按环境变量喂真形状，验的是接线，不是判定表本身
// （判定表住在 engine 包的 TestResolveVisionProvider）。
func TestLoadVisionConfigUsesSharedProviderRule(t *testing.T) {
	t.Setenv("NUPHUS_MCP_VISION_PROVIDER", "")
	t.Setenv("NUPHUS_MCP_VISION_BASE_URL", "https://api.minimax.io/anthropic")
	t.Setenv("NUPHUS_MCP_VISION_API_KEY", "k")
	t.Setenv("NUPHUS_MCP_VISION_MODEL", "m")
	if got := loadVisionConfig().Provider; got != engine.VisionProviderAnthropic {
		t.Errorf("第三方 Anthropic 兼容网关应判成 anthropic 原生协议，实际 %q："+
			"判成 openai 时请求会打到 /chat/completions，拿回一个不带「协议」主语的 404", got)
	}

	// 显式值优先于主机推断：这一格防的是「把判定链接上之后顺手忽略了 NUPHUS_MCP_VISION_PROVIDER」。
	t.Setenv("NUPHUS_MCP_VISION_PROVIDER", "openai")
	if got := loadVisionConfig().Provider; got != engine.VisionProviderOpenAI {
		t.Errorf("显式 openai 没赢过主机推断，实际 %q", got)
	}

	// 官方 OpenAI 主机 + 空显式值：不能被推断链反向带跑。
	t.Setenv("NUPHUS_MCP_VISION_PROVIDER", "")
	t.Setenv("NUPHUS_MCP_VISION_BASE_URL", "https://api.openai.com/v1")
	if got := loadVisionConfig().Provider; got != engine.VisionProviderOpenAI {
		t.Errorf("官方 OpenAI 主机应判成 openai，实际 %q", got)
	}
}
