package common

import (
	"net"
	"net/url"
	"strconv"
	"strings"
)

// SSRF 防护：凡是从外部输入（mcp.json 的 url、前端 probe 的 baseUrl）拿到的地址，
// 在真正发起请求前必须过 IsBlockedHost。此前这些地址被原样用于 http.Client，
// 可探测内网服务与云元数据端点（169.254.169.254），并把 Authorization 头带过去。

// IsBlockedHost 判断 host（可含端口、可为 IP 字面量或域名）是否指向内网/回环/链路本地地址。
// 解析失败时保守地视为「不受信任但放行域名」——返回 false，交由调用方决定是否解析 DNS 后再判。
func IsBlockedHost(host string) bool {
	h := strings.TrimSpace(host)
	if h == "" {
		return true
	}
	// 去端口：IPv6 字面量带方括号，不能用裸 LastIndex(":")
	if hostname, _, err := net.SplitHostPort(h); err == nil {
		h = hostname
	}
	h = strings.Trim(h, "[]")
	if h == "" {
		return true
	}
	ip := net.ParseIP(h)
	if ip == nil {
		// 域名：先按字面量特征挡一批（十进制/八进制整数 IP 写法，如 http://2130706433/）
		if ipFromNumeric(h) {
			return true
		}
		return isBlockedHostname(h)
	}
	return isBlockedIP(ip)
}

// ipFromNumeric 识别无点分十进制的 IP 写法（2130706433 / 0x7F000001 / 017700000001）。
func ipFromNumeric(h string) bool {
	if strings.Contains(h, ".") {
		return false
	}
	lower := strings.ToLower(h)
	var n uint64
	var err error
	switch {
	case strings.HasPrefix(lower, "0x"):
		n, err = strconv.ParseUint(lower[2:], 16, 32)
	case strings.HasPrefix(h, "0") && len(h) > 1:
		n, err = strconv.ParseUint(h, 8, 32)
	default:
		n, err = strconv.ParseUint(h, 10, 32)
	}
	if err != nil {
		return false
	}
	ip := net.IPv4(byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
	return isBlockedIP(ip)
}

// isBlockedHostname 域名级黑名单（含常见内网后缀与云元数据名）。
func isBlockedHostname(h string) bool {
	h = strings.ToLower(strings.TrimSuffix(h, "."))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if strings.HasSuffix(h, ".internal") || strings.HasSuffix(h, ".local") {
		return true
	}
	if h == "metadata.google.internal" || h == "metadata" {
		return true
	}
	return false
}

// isBlockedIP IP 级判定：回环 / 私有网段 / 链路本地 / IPv6 ULA / 未指定 / 组播 / 保留段。
func isBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		switch {
		case v4[0] == 10:
			return true // 10.0.0.0/8
		case v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31:
			return true // 172.16.0.0/12
		case v4[0] == 192 && v4[1] == 168:
			return true // 192.168.0.0/16
		case v4[0] == 169 && v4[1] == 254:
			return true // 169.254.0.0/16（云元数据）
		case v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127:
			return true // 100.64.0.0/10 CGNAT
		case v4[0] >= 224:
			return true // 组播与保留
		case v4[0] == 0:
			return true
		}
		return false
	}
	// IPv6：ULA fc00::/7
	if len(ip) == net.IPv6len && ip[0]&0xfe == 0xfc {
		return true
	}
	return false
}

// IsBlockedURL 解析 URL 后判定其 host 是否受限；同时要求 scheme 为 http/https。
// 返回 (是否阻断, 出错原因)。
func IsBlockedURL(raw string) (bool, string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return true, "地址不合法"
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return true, "仅允许 http/https 地址"
	}
	if IsBlockedHost(u.Host) {
		return true, "禁止访问内网/回环/链路本地地址"
	}
	return false, ""
}
