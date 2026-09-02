// Package jsonx 提供与 fastjson2 JSONObject / JSONArray 等价的动态 JSON 操作能力。
//
// Java 版 mowen-worker 全链路（配置、DAO、工具参数、HTTP 响应）都以 JSONObject 作为
// 通用载体。Go 侧若逐处定义静态结构体，会与 Java 的「宽松取值 + 多别名兼容」语义产生
// 大量偏差（例如 ModelConfig.merge 支持 baseUrl/base_url/url/endpoint 四种键名）。
//
// 因此这里以 map[string]any 为底层表示，复刻 JSONObject 的取值/写入/序列化行为：
//   - 取值一律「宽松转换」：字符串数字可转 int，1/0/yes/on 可转 bool
//   - 缺键返回零值而非报错（与 Java getIntValue / getString 语义一致）
//   - 保持插入无关的稳定序列化（encoding/json 对 map 按键排序，满足前端需求）
package jsonx

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Object 等价于 fastjson2 的 JSONObject。
type Object map[string]any

// Array 等价于 fastjson2 的 JSONArray。
type Array []any

// NewObject 创建空对象。
func NewObject() Object { return Object{} }

// NewArray 创建空数组。
func NewArray() Array { return Array{} }

// ------------------------------------------------------------ 解析

// ParseObject 解析 JSON 文本为 Object；失败返回 nil（对齐 Java 侧 try/catch 后置 null 的用法）。
func ParseObject(s string) Object {
	t := strings.TrimSpace(s)
	if t == "" {
		return nil
	}
	var o Object
	if err := json.Unmarshal([]byte(t), &o); err != nil {
		return nil
	}
	return o
}

// ParseArray 解析 JSON 文本为 Array；失败返回 nil。
func ParseArray(s string) Array {
	t := strings.TrimSpace(s)
	if t == "" {
		return nil
	}
	var a Array
	if err := json.Unmarshal([]byte(t), &a); err != nil {
		return nil
	}
	return a
}

// ------------------------------------------------------------ 序列化

// JSON 序列化为紧凑 JSON 文本；失败返回 "{}"。
func (o Object) JSON() string {
	if o == nil {
		return "{}"
	}
	b, err := json.Marshal(o)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// JSON 序列化数组为紧凑 JSON 文本；失败返回 "[]"。
func (a Array) JSON() string {
	if a == nil {
		return "[]"
	}
	b, err := json.Marshal(a)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func (o Object) String() string { return o.JSON() }
func (a Array) String() string  { return a.JSON() }

// ------------------------------------------------------------ 基础操作

// Put 写入键值并返回自身，便于链式调用。
func (o Object) Put(k string, v any) Object {
	if o != nil {
		o[k] = v
	}
	return o
}

// Has 判断键是否存在（等价 containsKey）。
func (o Object) Has(k string) bool {
	if o == nil {
		return false
	}
	_, ok := o[k]
	return ok
}

// Get 取原始值。
func (o Object) Get(k string) any {
	if o == nil {
		return nil
	}
	return o[k]
}

// Remove 删除键。
func (o Object) Remove(k string) {
	if o != nil {
		delete(o, k)
	}
}

// IsEmpty 判断是否为空。
func (o Object) IsEmpty() bool { return len(o) == 0 }

// Keys 返回全部键（顺序不保证，与 Java HashMap 语义一致）。
func (o Object) Keys() []string {
	ks := make([]string, 0, len(o))
	for k := range o {
		ks = append(ks, k)
	}
	return ks
}

// Copy 返回浅拷贝。
func (o Object) Copy() Object {
	c := make(Object, len(o))
	for k, v := range o {
		c[k] = v
	}
	return c
}

// PutAll 合并另一对象的全部键（覆盖式）。
func (o Object) PutAll(src Object) Object {
	for k, v := range src {
		o[k] = v
	}
	return o
}

// ------------------------------------------------------------ 宽松取值（对齐 fastjson2）

// Str 取字符串；缺键或类型不符返回空串。数字/布尔会被格式化为字符串。
func (o Object) Str(k string) string { return ToString(o.Get(k)) }

// StrOr 取字符串，空白时返回 def。
func (o Object) StrOr(k, def string) string {
	v := o.Str(k)
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

// Int 取 int；无法解析返回 0。
func (o Object) Int(k string) int { return ToInt(o.Get(k)) }

// IntOr 取 int；缺键或不可解析返回 def。
func (o Object) IntOr(k string, def int) int {
	v := o.Get(k)
	if v == nil {
		return def
	}
	n, ok := TryInt(v)
	if !ok {
		return def
	}
	return n
}

// Long 取 int64。
func (o Object) Long(k string) int64 { return ToLong(o.Get(k)) }

// LongOr 取 int64；缺键或不可解析返回 def。
func (o Object) LongOr(k string, def int64) int64 {
	v := o.Get(k)
	if v == nil {
		return def
	}
	n, ok := TryLong(v)
	if !ok {
		return def
	}
	return n
}

// Float 取 float64。
func (o Object) Float(k string) float64 { return ToFloat(o.Get(k)) }

// FloatOr 取 float64；缺键或不可解析返回 def。
func (o Object) FloatOr(k string, def float64) float64 {
	v := o.Get(k)
	if v == nil {
		return def
	}
	f, ok := TryFloat(v)
	if !ok {
		return def
	}
	return f
}

// Bool 取布尔；支持 true/1/yes/on。
func (o Object) Bool(k string) bool { return ToBool(o.Get(k)) }

// BoolOr 取布尔；缺键返回 def。
func (o Object) BoolOr(k string, def bool) bool {
	v := o.Get(k)
	if v == nil {
		return def
	}
	b, ok := TryBool(v)
	if !ok {
		return def
	}
	return b
}

// Obj 取子对象；不存在或类型不符返回 nil（对齐 getJSONObject）。
func (o Object) Obj(k string) Object { return ToObject(o.Get(k)) }

// ObjOrNew 取子对象；不存在则返回新空对象（不写回）。
func (o Object) ObjOrNew(k string) Object {
	if s := o.Obj(k); s != nil {
		return s
	}
	return NewObject()
}

// Arr 取子数组；不存在或类型不符返回 nil。
func (o Object) Arr(k string) Array { return ToArray(o.Get(k)) }

// StrList 取字符串数组；非字符串元素被格式化为字符串，nil 元素跳过。
func (o Object) StrList(k string) []string { return ToStrList(o.Get(k)) }

// ------------------------------------------------------------ Array 操作

// Add 追加元素。
func (a *Array) Add(v any) { *a = append(*a, v) }

// Size 返回长度。
func (a Array) Size() int { return len(a) }

// Obj 取下标处的对象。
func (a Array) Obj(i int) Object {
	if i < 0 || i >= len(a) {
		return nil
	}
	return ToObject(a[i])
}

// Str 取下标处的字符串。
func (a Array) Str(i int) string {
	if i < 0 || i >= len(a) {
		return ""
	}
	return ToString(a[i])
}

// Objects 把数组视为对象列表（跳过非对象元素）。
func (a Array) Objects() []Object {
	out := make([]Object, 0, len(a))
	for _, v := range a {
		if o := ToObject(v); o != nil {
			out = append(out, o)
		}
	}
	return out
}

// StrArray 由字符串切片构造 Array。
func StrArray(ss []string) Array {
	a := make(Array, 0, len(ss))
	for _, s := range ss {
		a = append(a, s)
	}
	return a
}

// ObjArray 由对象切片构造 Array。
func ObjArray(os []Object) Array {
	a := make(Array, 0, len(os))
	for _, o := range os {
		a = append(a, o)
	}
	return a
}

// ------------------------------------------------------------ 类型转换工具

// ToObject 尽力把任意值转为 Object。
func ToObject(v any) Object {
	switch t := v.(type) {
	case nil:
		return nil
	case Object:
		return t
	case map[string]any:
		return Object(t)
	case string:
		return ParseObject(t)
	}
	return nil
}

// ToArray 尽力把任意值转为 Array。
func ToArray(v any) Array {
	switch t := v.(type) {
	case nil:
		return nil
	case Array:
		return t
	case []any:
		return Array(t)
	case []Object:
		return ObjArray(t)
	case []string:
		return StrArray(t)
	case string:
		return ParseArray(t)
	}
	return nil
}

// ToStrList 把任意值转为字符串切片。
func ToStrList(v any) []string {
	arr := ToArray(v)
	if arr == nil {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, e := range arr {
		if e == nil {
			continue
		}
		out = append(out, ToString(e))
	}
	return out
}

// ToString 把任意值格式化为字符串。float64 整数值不带小数点（避免 1 变成 1.0）。
func ToString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case bool:
		return strconv.FormatBool(t)
	case float64:
		if t == math.Trunc(t) && math.Abs(t) < 1e15 {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case float32:
		return ToString(float64(t))
	case int:
		return strconv.Itoa(t)
	case int32:
		return strconv.FormatInt(int64(t), 10)
	case int64:
		return strconv.FormatInt(t, 10)
	case json.Number:
		return t.String()
	case Object:
		return t.JSON()
	case Array:
		return t.JSON()
	case map[string]any:
		return Object(t).JSON()
	case []any:
		return Array(t).JSON()
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(b)
}

// TryInt 尝试转 int。
func TryInt(v any) (int, bool) {
	n, ok := TryLong(v)
	return int(n), ok
}

// floatToInt64 浮点 → int64 的安全转换：非有限值（NaN/±Inf）或超出 int64 范围一律视为转换失败。
func floatToInt64(f float64) (int64, bool) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	// 用 math.MaxInt64 的浮点上界做比较，避免 f == math.MaxInt64 附近因精度丢失误判
	if f >= math.MaxInt64 || f <= math.MinInt64 {
		return 0, false
	}
	return int64(f), true
}

// TryLong 尝试转 int64，支持字符串形式与浮点截断。
//
// 【健壮性】浮点数转整数前先做范围校验。早期实现直接 int64(t)，
// JSON 中的 1e30 / NaN / ±Inf 会转成未定义的垃圾值，
// 一路污染 token 统计与 offset/limit/timeout 等参数。
func TryLong(v any) (int64, bool) {
	switch t := v.(type) {
	case nil:
		return 0, false
	case float64:
		return floatToInt64(float64(t))
	case float32:
		return floatToInt64(float64(t))
	case int:
		return int64(t), true
	case int32:
		return int64(t), true
	case int64:
		return t, true
	case bool:
		if t {
			return 1, true
		}
		return 0, true
	case json.Number:
		if n, err := t.Int64(); err == nil {
			return n, true
		}
		if f, err := t.Float64(); err == nil {
			return int64(f), true
		}
		return 0, false
	case string:
		s := strings.TrimSpace(t)
		if s == "" {
			return 0, false
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return n, true
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return int64(f), true
		}
		return 0, false
	}
	return 0, false
}

// TryFloat 尝试转 float64。
func TryFloat(v any) (float64, bool) {
	switch t := v.(type) {
	case nil:
		return 0, false
	case float64:
		return t, true
	case float32:
		return float64(t), true
	case int:
		return float64(t), true
	case int32:
		return float64(t), true
	case int64:
		return float64(t), true
	case json.Number:
		if f, err := t.Float64(); err == nil {
			return f, true
		}
		return 0, false
	case string:
		s := strings.TrimSpace(t)
		if s == "" {
			return 0, false
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f, true
		}
		return 0, false
	}
	return 0, false
}

// TryBool 尝试转布尔：true/1/yes/on 为真，false/0/no/off 为假。
func TryBool(v any) (bool, bool) {
	switch t := v.(type) {
	case nil:
		return false, false
	case bool:
		return t, true
	case float64:
		return t != 0, true
	case int:
		return t != 0, true
	case int64:
		return t != 0, true
	case json.Number:
		if f, err := t.Float64(); err == nil {
			return f != 0, true
		}
		return false, false
	case string:
		s := strings.ToLower(strings.TrimSpace(t))
		switch s {
		case "true", "1", "yes", "on":
			return true, true
		case "false", "0", "no", "off":
			return false, true
		}
		return false, false
	}
	return false, false
}

// ToInt 宽松转 int，失败返回 0。
func ToInt(v any) int { n, _ := TryInt(v); return n }

// ToLong 宽松转 int64，失败返回 0。
func ToLong(v any) int64 { n, _ := TryLong(v); return n }

// ToFloat 宽松转 float64，失败返回 0。
func ToFloat(v any) float64 { f, _ := TryFloat(v); return f }

// ToBool 宽松转 bool，失败返回 false。
func ToBool(v any) bool { b, _ := TryBool(v); return b }
