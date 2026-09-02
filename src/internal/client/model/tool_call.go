package model

import (
	"sort"
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// ToolCall 模型层值对象：一次 function calling 调用。
type ToolCall struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// FromJSON 由 JSON 对象解析（对齐 fastjson2 的 JSONObject.getJSONObject("function")）。
func ToolCallFromJSON(o jsonx.Object) ToolCall {
	c := ToolCall{}
	if o == nil {
		return c
	}
	c.ID = o.Str("id")
	c.Type = o.StrOr("type", "function")
	if fn := o.Obj("function"); fn != nil {
		c.Name = fn.Str("name")
		args := fn.Get("arguments")
		switch a := args.(type) {
		case nil:
			c.Arguments = ""
		case string:
			c.Arguments = a
		default:
			c.Arguments = jsonx.ToString(args)
		}
	}
	return c
}

// ToJSON 序列化（对齐 Java toJson：外层 id/type + 内层 function{name,arguments}）。
func (c ToolCall) ToJSON() jsonx.Object {
	fn := jsonx.NewObject()
	fn.Put("name", c.Name)
	fn.Put("arguments", c.Arguments)
	o := jsonx.NewObject()
	o.Put("id", c.ID)
	o.Put("type", c.TypeOr("function"))
	o.Put("function", fn)
	return o
}

// TypeOr 取类型，空白时回退 def（默认 function）。
func (c ToolCall) TypeOr(def string) string {
	if strings.TrimSpace(c.Type) == "" {
		return def
	}
	return c.Type
}

// Args 安全解析参数，失败返回空对象。
func (c ToolCall) Args() jsonx.Object {
	t := strings.TrimSpace(c.Arguments)
	if t == "" {
		return jsonx.NewObject()
	}
	if o := jsonx.ParseObject(t); o != nil {
		return o
	}
	return jsonx.NewObject()
}

// ArgsValid 参数是否为合法 JSON。
//
// 模型输出撞上 max_tokens 时，arguments 可能断在 JSON 中间；此时 Args 会静默退化成空对象、
// 工具以「缺少参数」失败，模型往往原样重试而打转。主循环应先用本方法识别并丢弃这类残缺调用。
// 无参调用视为合法。
func (c ToolCall) ArgsValid() bool {
	t := strings.TrimSpace(c.Arguments)
	if t == "" {
		return true
	}
	return jsonx.ParseObject(t) != nil
}

// Fingerprint 「连续相同调用」防打转判定指纹。
func (c ToolCall) Fingerprint() string {
	return c.Name + "|" + normalizeArguments(c.Arguments)
}

// normalizeArguments 对参数做键序归一化：解析为 JSON 树后按 key 字典序递归重建，
// 再稳定序列化，使「逻辑相同但键序/空白不同」的调用被判定为同一指纹（修复漏判）。
// 非 JSON 或解析失败则回退为 trim 后的原文，避免影响非结构化参数。
func normalizeArguments(args string) string {
	t := strings.TrimSpace(args)
	if t == "" {
		return ""
	}
	if !strings.HasPrefix(t, "{") && !strings.HasPrefix(t, "[") {
		return t
	}
	if obj := jsonx.ParseObject(t); obj != nil {
		return toJSON(canonicalize(obj))
	}
	if arr := jsonx.ParseArray(t); arr != nil {
		return toJSON(canonicalize(arr))
	}
	return t
}

// canonicalize 递归把 JSON 树按 key 字典序归并（数组保序），便于稳定序列化比较。
func canonicalize(v any) any {
	switch t := v.(type) {
	case jsonx.Object:
		keys := t.Keys()
		sort.Strings(keys)
		m := make(jsonx.Object, len(keys))
		for _, k := range keys {
			m[k] = canonicalize(t[k])
		}
		return jsonx.Object(m)
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		m := make(jsonx.Object, len(keys))
		for _, k := range keys {
			m[k] = canonicalize(t[k])
		}
		return jsonx.Object(m)
	case jsonx.Array:
		out := make(jsonx.Array, len(t))
		for i, e := range t {
			out[i] = canonicalize(e)
		}
		return out
	case []any:
		out := make(jsonx.Array, len(t))
		for i, e := range t {
			out[i] = canonicalize(e)
		}
		return out
	default:
		return v
	}
}

// toJSON 把 canonicalize 的产物稳定序列化为 JSON 文本。
func toJSON(v any) string {
	switch t := v.(type) {
	case jsonx.Object:
		return t.JSON()
	case jsonx.Array:
		return t.JSON()
	default:
		return jsonx.ToString(v)
	}
}
