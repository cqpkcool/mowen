package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// TestRequestHandler 调试代理：POST /api/ai/test-request
//
// 用途：评审跑次明细的「▶ 测试本次请求」弹窗。前端把「目标 URL + apiKey + 可编辑的请求体」
// 交给本接口，由**服务端**发起真实 HTTP 请求并把原始响应原样回传。
//
// 为什么不在浏览器里直接 fetch：模型端点大多不放行 CORS（本地 ollama / lmstudio、
// 各种自建 OpenAI 兼容网关尤其如此），浏览器直连会被同源策略拦掉，表现为莫名其妙的
// "Failed to fetch"。经服务端中转即无此限制。
type TestRequestHandler struct{}

func NewTestRequestHandler() *TestRequestHandler { return &TestRequestHandler{} }

func (h *TestRequestHandler) Register(r *services.Router) {
	r.Post("/api/ai/test-request", h.do)
}

// 响应体大小上限 4MB：调试工具不需要更大的，防止端点返回巨型内容把内存吃满。
const testRespMaxBytes = 4 << 20

func (h *TestRequestHandler) do(c *services.Ctx) error {
	body := c.Body()
	rawURL := strings.TrimSpace(body.Str("url"))
	apiKey := strings.TrimSpace(body.Str("apiKey"))
	timeoutMs := body.IntOr("timeoutMs", 60000)
	if timeoutMs <= 0 || timeoutMs > 300000 {
		timeoutMs = 60000
	}

	out := jsonx.NewObject()
	out.Put("url", rawURL)

	if rawURL == "" {
		out.Put("ok", false)
		out.Put("error", "缺少 url")
		c.Ok(out)
		return nil
	}
	if blocked, why := guardTestURL(rawURL); blocked {
		out.Put("ok", false)
		out.Put("error", why)
		c.Ok(out)
		return nil
	}

	// 请求体：前端传来的已解析 JSON（object/array/…），原样重新序列化后转发。
	payload := body.Get("body")
	payloadBytes, mErr := json.Marshal(payload)
	if mErr != nil {
		out.Put("ok", false)
		out.Put("error", "请求体序列化失败：" + mErr.Error())
		c.Ok(out)
		return nil
	}

	req, rErr := http.NewRequest("POST", rawURL, bytes.NewReader(payloadBytes))
	if rErr != nil {
		out.Put("ok", false)
		out.Put("error", "构造请求失败：" + rErr.Error())
		c.Ok(out)
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	// 与 client/impl/openai_compat 一致：apiKey 只走 Authorization 头，绝不进 body。
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer " + apiKey)
	}

	client := &http.Client{
		Timeout: time.Duration(timeoutMs) * time.Millisecond,
		// 不跟随重定向：重定向目标可能在校验范围之外（如被 302 到内网地址），
		// 跟随等于绕过 guardTestURL。调试工具不需要自动跟随。
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 1 {
				return errors.New("禁止跟随重定向（避免绕过地址校验）")
			}
			return nil
		},
	}

	t0 := time.Now()
	resp, dErr := client.Do(req)
	elapsed := time.Since(t0).Milliseconds()
	out.Put("elapsedMs", elapsed)
	if dErr != nil {
		out.Put("ok", false)
		out.Put("error", dErr.Error())
		c.Ok(out)
		return nil
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, testRespMaxBytes))
	out.Put("ok", true)
	out.Put("status", resp.StatusCode)
	out.Put("statusText", http.StatusText(resp.StatusCode))
	out.Put("body", string(respBytes))
	out.Put("bytes", len(respBytes))
	c.Ok(out)
	return nil
}

// guardTestURL 调试代理专用的地址校验。
//
// 与 common.IsBlockedURL 的关键差异：**放行回环与私有网段**。
// IsBlockedURL 服务于 mcp.json / probe 的 baseUrl（外部输入、持久化配置），必须严格拦内网；
// 而本工具的头号场景恰恰是本机模型服务（ollama :11434、lmstudio :1234 及各类自建网关），
// 若套用 IsBlockedURL 会把最主要的使用场景全挡掉。
//
// 因此这里只挡两件真正危险的事：
//  1. 非 http/https scheme（挡 file://、gopher:// 等协议型 SSRF）
//  2. 云元数据端点 169.254.0.0/16（SSRF 里危害最大的目标，可窃取实例凭证）
func guardTestURL(raw string) (bool, string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return true, "地址不合法"
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return true, "仅允许 http/https 地址"
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil {
		if v4 := ip.To4(); v4 != nil && v4[0] == 169 && v4[1] == 254 {
			return true, "禁止访问云元数据地址 169.254.0.0/16"
		}
	}
	return false, ""
}
