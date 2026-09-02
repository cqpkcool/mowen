package handler

import "testing"

// guardTestURL 是调试代理（POST /api/ai/test-request）的地址校验边界，安全语义特殊：
// 与 common.IsBlockedURL 相反，它**放行**回环与私有网段（本地模型服务是头号场景），
// 只挡非 http(s) scheme 与云元数据。这里把这三条边界钉死，防止后人"顺手"换成
// IsBlockedURL 把本地 ollama / lmstudio 全挡掉，或反过来把 169.254 放过去。
func TestGuardTestURL(t *testing.T) {
	cases := []struct {
		name    string
		url     string
		blocked bool
	}{
		// —— 放行：本机与局域网模型服务（本工具的主要场景）——
		{"放行本机 ollama", "http://127.0.0.1:11434/v1/chat/completions", false},
		{"放行 localhost", "http://localhost:1234/v1/chat/completions", false},
		{"放行局域网网关", "http://192.168.1.50:8000/v1/chat/completions", false},
		{"放行公网 https", "https://api.openai.com/v1/chat/completions", false},

		// —— 拦截：协议型 SSRF ——
		{"拦 file 协议", "file:///etc/passwd", true},
		{"拦 gopher 协议", "gopher://127.0.0.1:6379/_INFO", true},
		{"拦无 scheme", "127.0.0.1:11434/v1/chat/completions", true},

		// —— 拦截：云元数据（SSRF 里危害最大的目标）——
		{"拦云元数据 169.254.169.254", "http://169.254.169.254/latest/meta-data/", true},
		{"拦云元数据 169.254.1.1", "http://169.254.1.1/latest/meta-data/", true},

		// —— 拦截：畸形输入 ——
		{"拦空串", "", true},
		{"拦非法 URL", "http://", true},
	}
	for _, c := range cases {
		blocked, why := guardTestURL(c.url)
		if blocked != c.blocked {
			t.Errorf("%s: guardTestURL(%q) blocked=%v want %v (why=%q)",
				c.name, c.url, blocked, c.blocked, why)
		}
	}
}

// 回归：确认 guardTestURL 与 common.IsBlockedURL 的语义**故意不同** ——
// 后者会拦回环，本工具必须放行，否则本机模型服务一个都测不了。
func TestGuardTestURLDiffersFromIsBlockedURL(t *testing.T) {
	const loopback = "http://127.0.0.1:11434/v1/chat/completions"
	if blocked, _ := guardTestURL(loopback); blocked {
		t.Errorf("guardTestURL 不应拦回环地址（本地模型服务是主要场景）：%s", loopback)
	}
}
