package engine

import (
	"os"
	"strings"
	"testing"
)

// TestResolveVisionProvider 钉「协议该走哪一条」的判定表本身。
//
// 每一格都对应一种真实配置形状，缺任一格就等于放行一次「配置没错、请求发错门」：
// 第三方 Anthropic 兼容网关那格是这次改动的本体 —— 只认官方域名时，
// 用户按网关文档填了 base URL，拿回来的是一个不带「协议」主语的 404。
func TestResolveVisionProvider(t *testing.T) {
	for _, tc := range []struct {
		name     string
		explicit string
		base     string
		want     string
	}{
		{"官方 OpenAI 缺省", "", "https://api.openai.com/v1", VisionProviderOpenAI},
		{"官方 Anthropic 域名", "", "https://api.anthropic.com/v1", VisionProviderAnthropic},
		{"第三方 Anthropic 兼容网关", "", "https://api.minimax.io/anthropic", VisionProviderAnthropic},
		{"网关路径里带 anthropic 大写", "", "https://Gate.WAY/Anthropic/v1", VisionProviderAnthropic},
		{"auto 等价于空值", "auto", "https://api.minimax.io/anthropic", VisionProviderAnthropic},
		{"显式 anthropic 覆盖非 anthropic 主机", "anthropic", "https://api.openai.com/v1", VisionProviderAnthropic},
		{"claude 别名", "claude", "https://api.openai.com/v1", VisionProviderAnthropic},
		{"显式 openai 覆盖 anthropic 主机", "openai", "https://api.anthropic.com/v1", VisionProviderOpenAI},
		{"openai-compatible 别名", "openai-compatible", "https://api.anthropic.com/v1", VisionProviderOpenAI},
		{"大小写与空白的显式值", "  ANTHROPIC ", "https://api.openai.com/v1", VisionProviderAnthropic},
		{"未识别的显式值落回推断", "gemini", "https://api.anthropic.com/v1", VisionProviderAnthropic},
		{"本机回环明文 http（Ollama 那类）", "", "http://127.0.0.1:11434/v1", VisionProviderOpenAI},
		{"localhost 上自建的 anthropic 路径", "", "http://localhost:8080/anthropic", VisionProviderAnthropic},
	} {
		if got := ResolveVisionProvider(tc.explicit, tc.base); got != tc.want {
			t.Errorf("%s：ResolveVisionProvider(%q, %q) = %q，期望 %q", tc.name, tc.explicit, tc.base, got, tc.want)
		}
	}
}

// TestProviderRuleHasOneSource 是跨文件的文本围栏：判定链只许住在 vision_provider.go 一处。
//
// 为什么要钉文本而单测接不住：两处调用点各自抄一份推断时，两份都可能「测得过」（各自的
// 用例照着各自那份错写法写），而真正坏的是它们从此可以分叉 —— 本仓那条「判据单一出处」
// 的老口径。这里只验「副本没了」，值对不对由上面那张表管。
func TestProviderRuleHasOneSource(t *testing.T) {
	// 消费方两份：都得改成调那条判定链，且不许留自己的推断副本。
	consumers := []string{"ocr_byok.go", "../tool/nuphus/vision.go"}
	for _, path := range consumers {
		src := stripGoCommentsForFence(t, path)
		if !strings.Contains(src, "ResolveVisionProvider(") {
			t.Errorf("%s 没调用 ResolveVisionProvider：provider 判定在那儿有第二份副本，"+
				"两处各抄一遍时改错一处不会报错，只会让一份本来能用的配置收到 404", path)
		}
		for _, ln := range strings.Split(src, "\n") {
			// 副本的形状就是「拿 Contains 去问主机串里有没有 anthropic」；`== "anthropic"` 那种
			// 读判定结果的行不算副本（它不决定协议，只是分支）。
			if strings.Contains(ln, "Contains(") && strings.Contains(strings.ToLower(ln), "anthropic") {
				t.Errorf("%s 里留了一份推断副本：%q —— 该调 ResolveVisionProvider，别在这儿再判一次", path, strings.TrimSpace(ln))
			}
		}
	}

	// 自废守卫：规则本体必须真在规则文件里，否则上面那条「不许有副本」就成了在验空集。
	rule := stripGoCommentsForFence(t, "vision_provider.go")
	if n := strings.Count(rule, `strings.Contains(strings.ToLower(baseURL), "anthropic")`); n != 1 {
		t.Fatalf(`vision_provider.go 里那条主机推断应有 1 处、实际 %d 处：`+
			`它没了，整条判定链会静默变成「永远走 OpenAI 兼容」`, n)
	}
}

// stripGoCommentsForFence 读源码并去掉行注释与块注释：doc 注释里本来就该讲「为什么不是
// anthropic.com」，把注释也算进「副本」判据会天天假红。
func stripGoCommentsForFence(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 %s 失败：%v —— 文本围栏扫不到文件必须响，不能默默全绿", path, err)
	}
	var out []string
	inBlock := false
	for _, ln := range strings.Split(string(raw), "\n") {
		s := strings.TrimSpace(ln)
		if inBlock {
			if strings.HasSuffix(s, "*/") {
				inBlock = false
			}
			continue
		}
		if strings.HasPrefix(s, "/*") {
			if !strings.HasSuffix(s, "*/") {
				inBlock = true
			}
			continue
		}
		if strings.HasPrefix(s, "//") {
			continue
		}
		if i := strings.Index(s, "//"); i >= 0 {
			s = s[:i]
		}
		out = append(out, s)
	}
	return strings.Join(out, "\n")
}
