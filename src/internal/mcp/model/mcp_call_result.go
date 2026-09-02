package model

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// McpCallResult 一次 tools/call 的返回结果，对应 Java McpCallResult。
//
// MCP 返回 content 内容块数组（文本/资源/图片等），外加可选的 isError 与 structuredContent；
// 本类型将其规约为「一段可读文本 + 是否错误」，并保留原始块供上层精细渲染。
type McpCallResult struct {
	text string
	err  bool
	raw  []jsonx.Object
}

func newMcpCallResult(text string, err bool, raw []jsonx.Object) *McpCallResult {
	if raw == nil {
		raw = []jsonx.Object{}
	}
	return &McpCallResult{text: text, err: err, raw: raw}
}

// McpCallResultOk 成功结果（对齐 Java McpCallResult.ok）。
func McpCallResultOk(text string) *McpCallResult {
	if text == "" {
		text = ""
	}
	return newMcpCallResult(text, false, nil)
}

// McpCallResultFail 失败结果（对齐 Java McpCallResult.fail）。
func McpCallResultFail(text string) *McpCallResult {
	return newMcpCallResult(text, true, nil)
}

// Text 规约后的可读文本。
func (r *McpCallResult) Text() string { return r.text }

// IsError 是否为错误结果。
func (r *McpCallResult) IsError() bool { return r.err }

// Raw 原始 content 块（可能为 nil）。
func (r *McpCallResult) Raw() []jsonx.Object { return r.raw }

// McpCallResultFromJson 由 tools/call 的 result 对象解析。
func McpCallResultFromJson(result jsonx.Object) *McpCallResult {
	if result == nil {
		return newMcpCallResult("", false, nil)
	}
	err := result.Bool("isError")
	content := result.Arr("content")

	var sb strings.Builder
	raw := []jsonx.Object{}
	for _, c := range content.Objects() {
		if c == nil {
			continue
		}
		raw = append(raw, c)
		switch c.Str("type") {
		case "text":
			if t := c.Str("text"); t != "" {
				sb.WriteString(t)
			}
		case "resource":
			if res := c.Obj("resource"); res != nil {
				// 对齐 Java：text 非 null 用 text，否则回退 blob
				var rt string
				if res.Has("text") {
					rt = res.Str("text")
				} else {
					rt = res.Str("blob")
				}
				if rt != "" {
					sb.WriteString(rt)
				}
			}
		}
	}
	// 没有任何文本内容时，回退到结构化内容
	if sb.Len() == 0 {
		if sc := result.Obj("structuredContent"); sc != nil {
			sb.WriteString(sc.JSON())
		}
	}
	return newMcpCallResult(sb.String(), err, raw)
}
