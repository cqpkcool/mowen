package common

import (
	"regexp"
	"strings"
)

// 字符串小工具：把散落各处的 nz / isBlank / firstNonBlank / clip / snippet / brief 收口到单一真源。

// Nz null/空白安全取值。Go 无 null string，保留同名以对齐 Java 调用点语义。
func Nz(s string) string { return s }

// IsBlank 判断是否为空或纯空白。
func IsBlank(s string) bool { return strings.TrimSpace(s) == "" }

// NotBlank 判断是否非空白。
func NotBlank(s string) bool { return !IsBlank(s) }

// FirstNonBlank 多个候选取首个非空非空白；全为空返回空串。
func FirstNonBlank(vals ...string) string {
	for _, v := range vals {
		if NotBlank(v) {
			return v
		}
	}
	return ""
}

// Clip 截断过长字符串用于日志，超长追加省略号（默认 160）。按 rune 截断避免切坏中文。
func Clip(s string) string { return ClipN(s, 160) }

// ClipN 按指定长度截断。
func ClipN(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

var wsRe = regexp.MustCompile(`\s+`)

// Snippet 压缩空白并截断，用于日志打印 HTTP 响应体片段。
func Snippet(s string) string {
	t := strings.TrimSpace(wsRe.ReplaceAllString(s, " "))
	r := []rune(t)
	if len(r) <= 300 {
		return t
	}
	return string(r[:300]) + "..."
}

// Brief 错误精简描述，便于日志。
func Brief(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// Truncate 按 rune 硬截断到 max（不加省略号）；max<=0 返回空串。
func Truncate(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// TruncateWithNote 截断并追加剩余量提示，用于工具输出回喂模型上下文。
func TruncateWithNote(s string, max int) string {
	r := []rune(s)
	if max <= 0 || len(r) <= max {
		return s
	}
	return string(r[:max]) + "\n…[已截断，共 " + itoa(len(r)) + " 字符]"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [24]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// RuneLen 返回字符数（非字节数），用于对齐 Java String.length() 的语义。
func RuneLen(s string) int { return len([]rune(s)) }
