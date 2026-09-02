package browserexec

// ResolveBackendCDP 解析浏览器后端 CDP 地址（当未显式传 session 时）。
//
// 优先级（对齐 hermes _resolve_backend_cdp 的简化版）：
//  1. env 中已设 BU_CDP_WS / BU_CDP_URL（调用方已覆盖）→ 返回 ""（不覆盖）；
//  2. 配置 mowen.browser.cdp.url / BROWSER_CDP_URL → 使用该地址；
//  3. 都没有 → 返回 ""（CLI 自动连本地 Chrome）。
//
// 返回应写入 env 的 CDP 地址；为空表示不覆盖。
func ResolveBackendCDP(cfg *BrowserExecConfig, env map[string]string) string {
	if env != nil {
		if _, ok := env["BU_CDP_WS"]; ok {
			return ""
		}
		if _, ok := env["BU_CDP_URL"]; ok {
			return ""
		}
	}
	if cfg == nil {
		return ""
	}
	url := cfg.CdpURL()
	if url == "" {
		return ""
	}
	return url
}
