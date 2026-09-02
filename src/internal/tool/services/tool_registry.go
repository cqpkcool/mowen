package services

import "github.com/mowen/mowen-go/src/internal/jsonx"

// ToolRegistry 工具注册表契约。
type ToolRegistry interface {
	// Register 注册工具（名称不合法或重复前缀会被忽略）。
	Register(tool Tool)
	// Get 按名称取工具。
	Get(name string) Tool
	// List 全部工具。
	List() []Tool
	// ReplaceGroup 用 tools 整体替换 group 分组下的全部工具（先摘旧、再挂新）。返回替换后该分组的工具数量。
	ReplaceGroup(group string, tools []Tool) int
	// Specs 传给模型的 tools 数组；readOnlyOnly=true 时只暴露只读工具。
	Specs(readOnlyOnly bool) jsonx.Array
	// SpecsWithPolicy 按策略过滤后传给模型的 tools 数组。
	SpecsWithPolicy(policy ToolPolicy) jsonx.Array
	// Invoke 执行一次工具调用。不抛异常：工具失败以文本形式回给模型，让其自行纠正。
	Invoke(name string, args jsonx.Object, ctx *ToolContext) ToolResult
}

// ToolResult 工具执行结果。
type ToolResult struct {
	Name       string
	Ok         bool
	Output     string
	DurationMs int64
}

// NewToolResult 构造结果。
func NewToolResult(name string, ok bool, output string, durationMs int64) ToolResult {
	return ToolResult{Name: name, Ok: ok, Output: output, DurationMs: durationMs}
}

// ToJSON 转为 JSON 对象。
func (r ToolResult) ToJSON() jsonx.Object {
	return jsonx.NewObject().
		Put("name", r.Name).
		Put("ok", r.Ok).
		Put("output", r.Output).
		Put("durationMs", r.DurationMs)
}
