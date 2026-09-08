package common

import "errors"

// 业务错误码常量。错误码 → HTTP 状态码的映射见 HTTPStatus。
const (
	CodeNotFound            = "NOT_FOUND"
	CodeBadRequest          = "BAD_REQUEST"
	CodeEmptyMessage        = "EMPTY_MESSAGE"
	CodeInternal            = "INTERNAL"
	CodeDuplicateName       = "DUPLICATE_NAME"
	CodeWorkerInUse         = "WORKER_IN_USE"
	CodeModelNotConfigured  = "MODEL_NOT_CONFIGURED"
	CodeQueueFull           = "QUEUE_FULL"
	CodeForbidden           = "FORBIDDEN"
	CodeConflict            = "CONFLICT"
)

// BizError 统一业务异常：携带业务码，由 Web 层按 HTTPStatus 映射为 HTTP 状态码。
//
// 历史教训：早期实现把全部业务异常统一映射为 409，导致 NOT_FOUND 被前端误判为
// 外键冲突。本类型把映射规则集中在一处，避免再次发散。
type BizError struct {
	Code  string
	Msg   string
	Cause error
}

func (e *BizError) Error() string { return e.Msg }

func (e *BizError) Unwrap() error { return e.Cause }

// NewBizError 构造业务异常；code 为空归一为 INTERNAL。
func NewBizError(code, msg string) *BizError {
	if code == "" {
		code = CodeInternal
	}
	return &BizError{Code: code, Msg: msg}
}

// WrapBizError 构造带 cause 的业务异常。
func WrapBizError(code, msg string, cause error) *BizError {
	if code == "" {
		code = CodeInternal
	}
	return &BizError{Code: code, Msg: msg, Cause: cause}
}

// ------------------------------------------------------------ 工厂

// ErrNotFound 资源不存在。
func ErrNotFound(msg string) *BizError { return NewBizError(CodeNotFound, msg) }

// ErrBadRequest 请求参数非法。
func ErrBadRequest(msg string) *BizError { return NewBizError(CodeBadRequest, msg) }

// ErrEmptyMessage 消息内容为空。
func ErrEmptyMessage() *BizError { return NewBizError(CodeEmptyMessage, "消息内容为空") }

// ErrDuplicateName 名称重复（通用，不限于 worker）。
func ErrDuplicateName(name string) *BizError {
	return NewBizError(CodeDuplicateName, "名称已存在: "+name)
}

// ErrInUse worker 仍被外键引用。
func ErrInUse(msg string) *BizError { return NewBizError(CodeWorkerInUse, msg) }

// ErrModelNotConfigured 模型未配置。
func ErrModelNotConfigured(msg string) *BizError {
	return NewBizError(CodeModelNotConfigured, msg)
}

// ErrQueueFull 入站队列已满。
func ErrQueueFull(msg string) *BizError { return NewBizError(CodeQueueFull, msg) }

// ErrForbidden 请求来源/权限不被允许（如非本机来源触发高危动作）。
func ErrForbidden(msg string) *BizError { return NewBizError(CodeForbidden, msg) }

// ErrConflict 状态冲突：资源当前状态不允许该操作（如运行已结束后再指定跳过、节点已开工后再跳）。
func ErrConflict(msg string) *BizError { return NewBizError(CodeConflict, msg) }

// ErrInternal 内部错误。
func ErrInternal(msg string, cause error) *BizError {
	return WrapBizError(CodeInternal, msg, cause)
}

// AsBizError 从错误链中提取 BizError；不存在返回 nil。
func AsBizError(err error) *BizError {
	var be *BizError
	if errors.As(err, &be) {
		return be
	}
	return nil
}

// HTTPStatus 业务码 → HTTP 状态码。
func HTTPStatus(code string) int {
	switch code {
	case CodeNotFound:
		return 404
	case CodeBadRequest, CodeEmptyMessage:
		return 400
	case CodeForbidden:
		return 403
	case CodeDuplicateName, CodeWorkerInUse, CodeModelNotConfigured, CodeQueueFull, CodeConflict:
		return 409
	default:
		return 500
	}
}

// ErrHTTPStatus 从任意错误推导 HTTP 状态码：业务异常按码映射，其余 500。
func ErrHTTPStatus(err error) int {
	if be := AsBizError(err); be != nil {
		return HTTPStatus(be.Code)
	}
	return 500
}

// ErrCode 从任意错误提取业务码；非业务异常返回 INTERNAL。
func ErrCode(err error) string {
	if be := AsBizError(err); be != nil {
		return be.Code
	}
	return CodeInternal
}
