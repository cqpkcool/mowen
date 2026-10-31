// Package services 定义工具层契约：Tool 接口、参数 Schema 辅助、ToolContext 路径沙箱、
// ToolPolicy 可用性策略、ToolRegistry 注册表与 ToolResult。
package services

import (
	"fmt"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// ToolSemantics 工具语义分类，供护栏区分「相同结果是否预期」。
type ToolSemantics int

const (
	// READ_ONLY 只读 / 幂等工具（读文件、列目录、查任务、echo 等）：
	// 相同结果属正常，不计入停滞检测；纯调用打转仍由 loop 检测器兜底。
	READ_ONLY ToolSemantics = iota
	// MUTATING 变更型工具（写文件、执行命令、建员工、改待办等）：
	// 相同结果 = 强卡死信号，正常走停滞反馈 / 终止流程。
	MUTATING
)

// Tool 一个可被模型 function calling 调用的工具。
type Tool interface {
	// Name 工具名，模型可见，须匹配 ^[a-zA-Z0-9_-]+$。
	Name() string
	// Description 工具描述，模型可见。
	Description() string
	// Parameters 参数的 JSON Schema。
	Parameters() jsonx.Object
	// Execute 执行；返回给模型的文本结果。
	Execute(args jsonx.Object, ctx *ToolContext) (string, error)
	// ReadOnly 只读工具在 ask / plan 模式下仍可调用。
	ReadOnly() bool
	// Semantics 语义分类：默认按 ReadOnly 推导。
	Semantics() ToolSemantics
	// Group 分组，仅用于前端展示。
	Group() string
	// Spec 转为 OpenAI tools 数组中的一项。
	Spec() jsonx.Object
}

// BaseTool 工具公共字段与默认方法实现（对齐 Java Tool 接口里的 default 方法）。
//
// 各工具嵌入 *BaseTool 即可获得 Name/Description/ReadOnly/Group/Semantics/Parameters/Spec，
// 仅需补上 Execute 与构造时填好的元数据。需要覆盖默认行为时（如 Group 不同）在自身声明同名方法即可。
type BaseTool struct {
	name        string
	description string
	readOnly    bool
	group       string
	params      jsonx.Object
}

// NewBaseTool 构造工具公共底座。
func NewBaseTool(name, description string, readOnly bool, group string, params jsonx.Object) *BaseTool {
	return &BaseTool{name: name, description: description, readOnly: readOnly, group: group, params: params}
}

func (b *BaseTool) Name() string           { return b.name }
func (b *BaseTool) Description() string     { return b.description }
func (b *BaseTool) ReadOnly() bool          { return b.readOnly }
func (b *BaseTool) Parameters() jsonx.Object { return b.params }

func (b *BaseTool) Group() string {
	if b.group == "" {
		return "core"
	}
	return b.group
}

func (b *BaseTool) Semantics() ToolSemantics {
	if b.readOnly {
		return READ_ONLY
	}
	return MUTATING
}

func (b *BaseTool) Spec() jsonx.Object {
	fn := jsonx.NewObject().
		Put("name", b.name).
		Put("description", b.description).
		Put("parameters", b.params)
	return jsonx.NewObject().Put("type", "function").Put("function", fn)
}

// ------------------------------------------------------------ schema 辅助（对齐 Tool.obj/schema/str/num/bool/arr）

// Obj 构造扁平键值对象（奇数位 key，偶数位 value）。
func Obj(kv ...any) jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.Put(fmt.Sprint(kv[i]), kv[i+1])
	}
	return o
}

// Schema 构造 object 类型参数 Schema。
func Schema(properties jsonx.Object, required ...string) jsonx.Object {
	return jsonx.NewObject().
		Put("type", "object").
		Put("properties", properties).
		Put("required", jsonx.StrArray(required)).
		Put("additionalProperties", false)
}

// Str 字符串参数描述。
func Str(desc string) jsonx.Object {
	return Obj("type", "string", "description", desc)
}

// Num 整数参数描述。
func Num(desc string) jsonx.Object {
	return Obj("type", "integer", "description", desc)
}

// Float 带小数的数值参数描述。
//
// 与 Num 分开是因为那是 integer：磅值与倍数天生带小数（10.5pt 字号、1.5 倍行距、
// 2.54cm 边距），挂成 integer 就是让模型只能交整，而它交得出的整数量子化得看不见。
func Float(desc string) jsonx.Object {
	return Obj("type", "number", "description", desc)
}

// Bool 布尔参数描述。
func Bool(desc string) jsonx.Object {
	return Obj("type", "boolean", "description", desc)
}

// Arr 数组参数描述。
func Arr(desc string, items jsonx.Object) jsonx.Object {
	return Obj("type", "array", "description", desc, "items", items)
}
