// Package common 提供跨模块通用工具：日志、业务异常、ID 生成、路径解析、字符串助手。
package common

import (
	"fmt"
	"os"
	"sync"
	"time"
)

// Log 极简日志：统一格式输出到 stdout / stderr。
//
// e2e 硬指标依赖日志文本做断言（不得出现 "FOREIGN KEY constraint failed" / "对话失败"），
// 因此保持格式稳定。Go 的标准输出天然是 UTF-8，无需 Java 版那样显式包一层 PrintStream。
type Log struct {
	tag string
}

var logMu sync.Mutex

// LogOf 以调用方简单类型名（Java 的 Class.getSimpleName）为 tag 创建 logger。
func LogOf(tag string) *Log { return &Log{tag: tag} }

// Out 供 main / 冒烟脚本直接打印非日志文本。
func Out() *os.File { return os.Stdout }

func (l *Log) line(level, msg string) string {
	return time.Now().Format("15:04:05.000") + " " + level + " [" + l.tag + "] " + msg
}

// Info 输出 INFO 级日志。
func (l *Log) Info(msg string) {
	logMu.Lock()
	defer logMu.Unlock()
	fmt.Fprintln(os.Stdout, l.line("INFO ", msg))
}

// Infof 格式化输出 INFO 级日志。
func (l *Log) Infof(format string, a ...any) { l.Info(fmt.Sprintf(format, a...)) }

// Warn 输出 WARN 级日志。
func (l *Log) Warn(msg string) {
	logMu.Lock()
	defer logMu.Unlock()
	fmt.Fprintln(os.Stdout, l.line("WARN ", msg))
}

// Warnf 格式化输出 WARN 级日志。
func (l *Log) Warnf(format string, a ...any) { l.Warn(fmt.Sprintf(format, a...)) }

// Error 输出 ERROR 级日志。
func (l *Log) Error(msg string) {
	logMu.Lock()
	defer logMu.Unlock()
	fmt.Fprintln(os.Stderr, l.line("ERROR", msg))
}

// Errorf 格式化输出 ERROR 级日志。
func (l *Log) Errorf(format string, a ...any) { l.Error(fmt.Sprintf(format, a...)) }

// ErrorErr 输出 ERROR 级日志并附加错误精简描述（对齐 Java 的 error(msg, Throwable)）。
func (l *Log) ErrorErr(msg string, err error) {
	l.Error(msg + " :: " + Brief(err))
}
