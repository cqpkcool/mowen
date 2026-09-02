// Package model 对应 Java com.mowen.chatroom.debug.model：调试探针的元信息与执行结果值类型。
package model

import "github.com/mowen/mowen-go/src/internal/jsonx"

// Kind 探针类型：只读诊断 vs 会变更状态 / 注入合成事件的动作。
// 对应 Java DebugProbeMeta.Kind。
type Kind int

const (
	// KindDiagnostic 只读诊断：列举内部状态，不改变服务。
	KindDiagnostic Kind = iota
	// KindAction 动作：可能置位标志、注入合成事件，会变更服务状态。
	KindAction
)

// String 返回小写名（对齐 Java kind.name().toLowerCase()）。
func (k Kind) String() string {
	switch k {
	case KindAction:
		return "action"
	default:
		return "diagnostic"
	}
}

// DebugProbeMeta 探针元信息（名称、描述、类型、入参说明）。
// 对应 Java DebugProbeMeta（不可变值对象）。
type DebugProbeMeta struct {
	Name        string
	Description string
	Kind        Kind
	ArgHint     string
}

// NewMeta 构造元信息；描述 / 入参说明缺省为空串（对齐 Java builder 的 null→"" 语义）。
func NewMeta(name, desc string, kind Kind, argHint string) DebugProbeMeta {
	if desc == "" {
		desc = ""
	}
	if argHint == "" {
		argHint = ""
	}
	return DebugProbeMeta{
		Name:        name,
		Description: desc,
		Kind:        kind,
		ArgHint:     argHint,
	}
}

// ToJSON 序列化为前端展示用 JSON：{name, description, kind, argHint}。
func (m DebugProbeMeta) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("name", m.Name)
	o.Put("description", m.Description)
	o.Put("kind", m.Kind.String())
	o.Put("argHint", m.ArgHint)
	return o
}
