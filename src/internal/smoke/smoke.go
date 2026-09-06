// Package smoke 提供 Web 服务核心 HTTP 接口的冒烟自检能力。
//
// 设计定位：app 组合根（internal/app）只负责「装配 + 模式分派」，不应混着自测工具函数。
// 冒烟探针列表与 HTTP 调用 / 字符串截断等纯工具函数抽到本包，使 app 保持薄、可单测。
//
// 依赖约束：本包只依赖 internal/common（日志），不反向依赖 internal/app，避免循环引用。
// 探针列表与日志前缀 / 对齐格式保持原样，以便 e2e 仍可 grep [smoke] 文本。
package smoke

import (
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
)

// Run 执行核心 HTTP 接口冒烟探针列表，baseURL 为已启动的服务地址。
//
// 对应 Java WebFactory.main 的临时库自检逻辑：不触碰正式数据，随机端口避免冲突。
// 探针列表含 GET/POST 两类，覆盖 workers / config / tools / mcp / skills / debug / fs 等核心域。
func Run(baseURL string) error {
	common.LogOf("Smoke").Infof("[smoke] 服务地址 = %s", baseURL)

	client := &http.Client{Timeout: 20 * time.Second}
	checks := []struct {
		method, path, payload string
	}{
		{"GET", "/", ""},
		{"GET", "/api/health", ""},
		{"GET", "/api/ai/config", ""},
		{"GET", "/api/ai/config/providers", ""},
		{"POST", "/api/ai/workers", `{"name":"web冒烟-` + time.Now().Format("150405") + `","system_prompt":"你好"}`},
		{"GET", "/api/ai/workers", ""},
		{"GET", "/api/ai/workers/xxx", ""},
		{"GET", "/api/ai/role-presets", ""},
		{"GET", "/api/tools", ""},
		{"GET", "/api/mcp/servers", ""},
		{"GET", "/api/mcp/tools", ""},
		{"GET", "/api/skills", ""},
		{"GET", "/api/skills/dirs", ""},
		{"POST", "/api/skills/reload", "{}"},
		{"GET", "/api/debug/probes", ""},
		{"GET", "/api/debug/server", ""},
		{"GET", "/api/debug/nope", ""},
		{"GET", "/api/fs/workspace", ""},
	}
	for _, ck := range checks {
		code, body := HTTPCall(client, ck.method, baseURL+ck.path, ck.payload)
		common.LogOf("Smoke").Infof("[smoke] %-4s %-26s -> %d %s", ck.method, ck.path, code, Clip(body))
	}
	return nil
}

// HTTPCall 发一次 HTTP 请求，返回状态码与响应体。导出供冒烟测试复用。
func HTTPCall(client *http.Client, method, url, payload string) (int, string) {
	var body io.Reader
	if payload != "" {
		body = strings.NewReader(payload)
	}
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		return 0, err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	buf, rerr := io.ReadAll(resp.Body)
	if rerr != nil {
		return resp.StatusCode, rerr.Error()
	}
	return resp.StatusCode, string(buf)
}

// Clip 截断过长字符串用于日志。导出供冒烟测试复用。
func Clip(s string) string {
	r := []rune(strings.ReplaceAll(s, "\n", " "))
	if len(r) <= 160 {
		return string(r)
	}
	return string(r[:160]) + "…"
}
