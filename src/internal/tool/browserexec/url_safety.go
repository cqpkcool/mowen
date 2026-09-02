package browserexec

import (
	"regexp"
	"strings"
)

// urlRe 匹配代码中的 http(s) URL 字面量。
var urlRe = regexp.MustCompile(`https?://[^\s"'<>()]+`)

// blockedURLs 需拦截的地址关键字（云元数据 / 内网管理面等）。
var blockedURLs = []string{
	"169.254.169.254",         // 云元数据服务
	"metadata.google.internal", //
	"metadata.azure.internal", //
	"localhost:22",            // 本地敏感服务示例
	"127.0.0.1:22",
}

// FirstBlocked 返回命中的第一个危险 URL，未命中返回 ""。
func FirstBlocked(code string) string {
	if code == "" {
		return ""
	}
	for _, m := range urlRe.FindAllString(code, -1) {
		for _, b := range blockedURLs {
			if strings.Contains(m, b) {
				return m
			}
		}
	}
	return ""
}
