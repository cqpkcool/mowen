package impl

import "fmt"

// noteBag 一次转换过程的 warning 记账。四种格式共用它：
// 「哪里降级了」必须跟着结果一起出去，而不是只打在日志里——日志不是用户看得见的地方。
type noteBag struct {
	warnings []string
}

func (d *noteBag) warn(f string, args ...any) {
	d.warnings = append(d.warnings, fmt.Sprintf(f, args...))
}
