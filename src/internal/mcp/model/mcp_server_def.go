// Package model 对应 Java com.mowen.chatroom.mcp.model，承载 MCP 模块的值对象。
//
// 动态 JSON 一律用 internal/jsonx.Object 表示（对齐 Java fastjson2 JSONObject），
// 不定义静态结构体，以保留「宽松取值 + 多别名兼容」语义。
package model

import (
	"errors"
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// Kind 传输方式，对应 Java McpServerDef.Kind。
type Kind int

const (
	// KindStdio 以本地子进程方式启动服务器，通过标准输入/输出做 JSON-RPC 行协议通信。
	KindStdio Kind = iota
	// KindHttp 以 Streamable HTTP 方式连接远端 MCP 服务器（POST + SSE/JSON 响应）。
	KindHttp
)

// ParseKind 解析字符串为 Kind；对齐 Java Kind.of：http/https/sse/streamable → HTTP，其余 → STDIO。
func ParseKind(s string) Kind {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "http", "https", "sse", "streamable":
		return KindHttp
	default:
		return KindStdio
	}
}

// String 返回小写的 kind 名（用于配置文件与状态展示）。
func (k Kind) String() string {
	if k == KindHttp {
		return "http"
	}
	return "stdio"
}

// McpServerDef 单个 MCP 服务器（连接）的定义，对应 Java McpServerDef。
type McpServerDef struct {
	id        string
	kind      Kind
	enabled   bool
	command   string
	args      []string
	env       map[string]string
	url       string
	headers   map[string]string
	timeoutMs int64
}

// ID 服务器唯一 id。
func (d *McpServerDef) ID() string { return d.id }

// Kind 传输方式。
func (d *McpServerDef) Kind() Kind { return d.kind }

// Enabled 是否启用。
func (d *McpServerDef) Enabled() bool { return d.enabled }

// Command STDIO 方式：启动命令。
func (d *McpServerDef) Command() string { return d.command }

// Args STDIO 方式：命令参数（返回副本，避免与内部切片共享被外部篡改）。
func (d *McpServerDef) Args() []string {
	out := make([]string, len(d.args))
	copy(out, d.args)
	return out
}

// Env STDIO 方式：额外环境变量（返回副本）。
func (d *McpServerDef) Env() map[string]string {
	out := make(map[string]string, len(d.env))
	for k, v := range d.env {
		out[k] = v
	}
	return out
}

// URL HTTP 方式：远端服务器地址。
func (d *McpServerDef) URL() string { return d.url }

// Headers HTTP 方式：请求头（返回副本）。
func (d *McpServerDef) Headers() map[string]string {
	out := make(map[string]string, len(d.headers))
	for k, v := range d.headers {
		out[k] = v
	}
	return out
}

// TimeoutMs 该服务器 init/call 的超时（毫秒）。
func (d *McpServerDef) TimeoutMs() int64 { return d.timeoutMs }

// ServerDefFromJson 由 mcp.json 中的单个服务器对象解析；缺 id 返回错误（对应 Java 抛 IllegalArgumentException）。
func ServerDefFromJson(o jsonx.Object) (*McpServerDef, error) {
	if o == nil {
		return nil, errors.New("MCP 服务器定义为空")
	}
	id := o.Str("id")
	if strings.TrimSpace(id) == "" {
		return nil, errors.New("MCP 服务器缺少 id")
	}
	kind := ParseKind(o.Str("kind"))

	env := map[string]string{}
	if ej := o.Obj("env"); ej != nil {
		for _, k := range ej.Keys() {
			env[k] = ej.Str(k) // 对齐 String.valueOf(v)
		}
	}
	headers := map[string]string{}
	if hj := o.Obj("headers"); hj != nil {
		for _, k := range hj.Keys() {
			headers[k] = hj.Str(k)
		}
	}

	return &McpServerDef{
		id:        id,
		kind:      kind,
		enabled:   o.Bool("enabled"),
		command:   o.Str("command"),
		args:      o.StrList("args"),
		env:       env,
		url:       o.Str("url"),
		headers:   headers,
		timeoutMs: o.Long("timeoutMs"),
	}, nil
}

// ToJson 序列化为 mcp.json 单服务器对象。
func (d *McpServerDef) ToJson() jsonx.Object {
	envO := jsonx.NewObject()
	for k, v := range d.env {
		envO.Put(k, v)
	}
	headersO := jsonx.NewObject()
	for k, v := range d.headers {
		headersO.Put(k, v)
	}
	return jsonx.NewObject().
		Put("id", d.id).
		Put("kind", d.kind.String()).
		Put("enabled", d.enabled).
		Put("command", d.command).
		Put("args", jsonx.StrArray(d.args)).
		Put("env", envO).
		Put("url", d.url).
		Put("headers", headersO).
		Put("timeoutMs", d.timeoutMs)
}

// ------------------------------------------------------------ builder

// Builder 对应 Java McpServerDef.Builder。
type Builder struct {
	id        string
	kind      Kind
	enabled   bool
	command   string
	args      []string
	env       map[string]string
	url       string
	headers   map[string]string
	timeoutMs int64
}

// NewBuilder 创建构造器（默认 kind=STDIO，enabled=true）。
func NewBuilder(id string) *Builder {
	return &Builder{
		id:      id,
		kind:    KindStdio,
		enabled: true,
		args:    []string{},
		env:     map[string]string{},
		headers: map[string]string{},
	}
}

// Kind 设置传输方式（nil 归一为 STDIO）。
func (b *Builder) Kind(k Kind) *Builder {
	if k != KindHttp {
		b.kind = KindStdio
	} else {
		b.kind = k
	}
	return b
}

// Enabled 设置是否启用。
func (b *Builder) Enabled(enabled bool) *Builder { b.enabled = enabled; return b }

// Command 设置启动命令。
func (b *Builder) Command(command string) *Builder { b.command = command; return b }

// Args 设置命令参数。
func (b *Builder) Args(args []string) *Builder {
	if args == nil {
		b.args = []string{}
	} else {
		b.args = append([]string{}, args...)
	}
	return b
}

// Env 设置环境变量。
func (b *Builder) Env(env map[string]string) *Builder {
	if env == nil {
		b.env = map[string]string{}
	} else {
		b.env = env
	}
	return b
}

// URL 设置远端地址。
func (b *Builder) URL(url string) *Builder { b.url = url; return b }

// Headers 设置请求头。
func (b *Builder) Headers(headers map[string]string) *Builder {
	if headers == nil {
		b.headers = map[string]string{}
	} else {
		b.headers = headers
	}
	return b
}

// TimeoutMs 设置超时。
func (b *Builder) TimeoutMs(timeoutMs int64) *Builder { b.timeoutMs = timeoutMs; return b }

// Build 产出不可变定义。
func (b *Builder) Build() *McpServerDef {
	return &McpServerDef{
		id:        b.id,
		kind:      b.kind,
		enabled:   b.enabled,
		command:   b.command,
		args:      append([]string{}, b.args...),
		env:       b.env,
		url:       b.url,
		headers:   b.headers,
		timeoutMs: b.timeoutMs,
	}
}
