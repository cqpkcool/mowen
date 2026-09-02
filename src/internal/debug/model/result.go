package model

import "github.com/mowen/mowen-go/src/internal/jsonx"

// DebugResult 一次调试探针执行的返回结果（值类型）。
// 对应 Java com.mowen.chatroom.debug.model.DebugResult。
type DebugResult struct {
	Ok    bool
	Data  jsonx.Object
	Error string
}

// Success 成功结果（携带诊断 / 动作回显数据），data 为 nil 时退化为空对象。
func Success(data jsonx.Object) DebugResult {
	if data == nil {
		data = jsonx.NewObject()
	}
	return DebugResult{Ok: true, Data: data}
}

// SuccessEmpty 成功结果（无数据）。
func SuccessEmpty() DebugResult {
	return DebugResult{Ok: true, Data: jsonx.NewObject()}
}

// Error 失败结果（携带错误原因）。
func Error(msg string) DebugResult {
	return DebugResult{Ok: false, Error: msg}
}

// OK 是否成功（对齐 Java ok() getter）。
func (r DebugResult) OK() bool {
	return r.Ok
}
