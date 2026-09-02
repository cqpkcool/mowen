// Package debug 对应 Java com.mowen.chatroom.debug：运行时调试扩展（探针收集服务 / 会话 / 工具 / 跟踪状态）。
//
// 唯一出口是 factory.go 的 Source / Create / Start，供宿主服务装配调试扩展；
// 探针本身只通过 spi.DebugSource 取快照，从而与 DAO / MCP / Skill 等内部结构解耦。
package debug

// DebugException 调试扩展异常，对应 Java com.mowen.chatroom.debug.exception.DebugException。
//
// 在 Go 侧以普通 error 类型表达（无受检异常）。DebugExtension.Start() 返回 error，
// 调用方（factory.Start）会吞掉该错误以保证调试能力缺失不阻断服务启动。
type DebugException struct {
	msg   string
	cause error
}

// NewDebugException 仅消息的构造。
func NewDebugException(msg string) *DebugException {
	return &DebugException{msg: msg}
}

// NewDebugExceptionCause 带原因的构造。
func NewDebugExceptionCause(msg string, cause error) *DebugException {
	return &DebugException{msg: msg, cause: cause}
}

// Error 实现 error 接口。
func (e *DebugException) Error() string {
	if e.cause != nil {
		return e.msg + ": " + e.cause.Error()
	}
	return e.msg
}

// Unwrap 支持 errors.Is / errors.As。
func (e *DebugException) Unwrap() error {
	return e.cause
}
