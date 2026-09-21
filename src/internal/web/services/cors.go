package services

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// 本服务是本地桌面式服务（无鉴权），任何能被外部网页跨域读到的响应都等同于公开。
//
// 【背景】全站曾无条件回写 `Access-Control-Allow-Origin: *`，且 Router 层无任何鉴权中间件。
// 后果：任意第三方网页只要让用户访问它，就能脚本化地：
//   1. GET /api/ai/workers 拉走全部模型配置；
//   2. PUT /api/mcp/config 写入任意 command 再 POST /api/mcp/reload 拉起进程（本机命令执行）。
// 这里把 CORS 收敛为「仅可信本地来源」，跨域读被浏览器阻断；本机/同源/命令行访问不受影响。

// localLoopbackHosts 可信回环主机名与 IP 字面量。
var localLoopbackHosts = map[string]bool{
	"localhost": true,
	"127.0.0.1": true,
	"::1":       true,
}

// CorsOrigin 判定请求的跨域许可，返回应当回写的 ACAO 值。
//
// 返回 "" 表示不应设置 ACAO 头（浏览器会据此拦截跨域读取，而同源与非浏览器请求完全不受影响）；
// 这是最稳的默认：既不误伤本机使用，又能实际阻断外部网页的跨域读取。
func CorsOrigin(req *http.Request) string {
	if req == nil {
		return ""
	}
	origin := strings.TrimSpace(req.Header.Get("Origin"))
	if origin == "" {
		// 无 Origin：同源请求或非浏览器客户端（curl / 本地脚本），无需 CORS 头。
		return ""
	}
	if isTrustedOrigin(origin) {
		// 可信来源：回显具体 origin（不能用 `*`，否则与凭据/私有网络语义冲突）。
		return origin
	}
	return ""
}

// IsTrustedRequest 是否来自可信本地来源（本机页面 / 命令行）。
// 无 Origin 的请求视为可信（非浏览器场景），浏览器跨域请求则必须落在回环地址上。
func IsTrustedRequest(req *http.Request) bool {
	if req == nil {
		return false
	}
	origin := strings.TrimSpace(req.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	return isTrustedOrigin(origin)
}

// isTrustedOrigin 解析 Origin 并校验其 host 是否为本机回环地址。
func isTrustedOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	// 仅允许 http/https，挡掉 file:、data: 等伪协议
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return false
	}
	host := u.Hostname()
	if host == "" {
		return false
	}
	host = strings.ToLower(host)
	// IPv6 字面量统一交给 net.ParseIP 判定（url.Hostname 已去掉方括号）
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return localLoopbackHosts[host]
}

// ApplyCors 把 CORS 头写进响应（仅当来源可信时写 ACAO）。
func ApplyCors(w http.ResponseWriter, req *http.Request) {
	h := w.Header()
	h.Set("Access-Control-Allow-Methods", "GET,POST,PUT,DELETE,OPTIONS")
	h.Set("Access-Control-Allow-Headers", "Content-Type,Authorization")
	// Vary 是逗号分隔列表，且本函数在写出前最后一步才跑：用 Set 会抹掉处理程序
	// 已经声明的维度（静态资源的 Accept-Encoding 一旦丢失，共享缓存就会把 gzip 副本
	// 发给不支持编码的客户端），故并入既有值。
	addVary(h, "Origin")
	if o := CorsOrigin(req); o != "" {
		h.Set("Access-Control-Allow-Origin", o)
		h.Set("Access-Control-Allow-Credentials", "true")
	}
}

// addVary 追加一个 Vary 维度（已存在则忽略，避免同名维度重复累积）。
func addVary(h http.Header, token string) {
	prev := h.Get("Vary")
	if prev == "" {
		h.Set("Vary", token)
		return
	}
	for _, p := range strings.Split(prev, ",") {
		if strings.EqualFold(strings.TrimSpace(p), token) {
			return
		}
	}
	h.Set("Vary", prev+", "+token)
}
