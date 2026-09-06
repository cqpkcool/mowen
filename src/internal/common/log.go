// Package common 提供跨模块通用工具：日志、业务异常、ID 生成、路径解析、字符串助手。
package common

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Log 极简日志：统一格式输出到 stdout / stderr，并可镜像到 <rootDir>/log/server.log。
//
// e2e 硬指标依赖 stdout 文本做断言（不得出现 "FOREIGN KEY constraint failed" / "对话失败"），
// 因此 stdout 输出始终保留、格式稳定。Go 的标准输出天然是 UTF-8，无需 Java 版那样显式包一层 PrintStream。
//
// 文件镜像由 SetLogDir 开启，默认路径 <rootDir>/log/server.log（rootDir 缺省即 .\.mowen\）。
// 任何写入失败都静默回退到仅 stdout/stderr，绝不阻断主链路。
type Log struct {
	tag string
}

var (
	logMu   sync.Mutex
	logFile *os.File // 可选的文件镜像接收器（<rootDir>/log/server.log）
)

// SetLogDir 把运行日志额外镜像写入 <rootDir>/log/server.log（与 stdout/stderr 并存）。
// 必须在 common.Log 首次打印之前调用；任何失败都静默回退到仅 stdout/stderr。
func SetLogDir(rootDir string) {
	if rootDir == "" {
		return
	}
	dir := filepath.Join(rootDir, "log")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, "server.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	logMu.Lock()
	if logFile != nil {
		_ = logFile.Close()
	}
	logFile = f
	logMu.Unlock()
}

// CloseLog 关闭日志镜像文件（进程退出时调用）。
func CloseLog() {
	logMu.Lock()
	defer logMu.Unlock()
	if logFile != nil {
		_ = logFile.Close()
		logFile = nil
	}
}

// LogOf 以调用方简单类型名（Java 的 Class.getSimpleName）为 tag 创建 logger。
func LogOf(tag string) *Log { return &Log{tag: tag} }

// Out 供 main / 冒烟脚本直接打印非日志文本。
func Out() *os.File { return os.Stdout }

func (l *Log) line(level, msg string) string {
	return time.Now().Format("15:04:05.000") + " " + level + " [" + l.tag + "] " + msg
}

// emit 写 stdout/stderr 的同时镜像到日志文件（若已开启），全程持锁保证顺序一致。
func (l *Log) emit(s string, toErr bool) {
	logMu.Lock()
	defer logMu.Unlock()
	if toErr {
		fmt.Fprintln(os.Stderr, s)
	} else {
		fmt.Fprintln(os.Stdout, s)
	}
	if logFile != nil {
		fmt.Fprintln(logFile, s)
	}
}

// Info 输出 INFO 级日志。
func (l *Log) Info(msg string) { l.emit(l.line("INFO ", msg), false) }

// Infof 格式化输出 INFO 级日志。
func (l *Log) Infof(format string, a ...any) { l.Info(fmt.Sprintf(format, a...)) }

// Warn 输出 WARN 级日志。
func (l *Log) Warn(msg string) { l.emit(l.line("WARN ", msg), false) }

// Warnf 格式化输出 WARN 级日志。
func (l *Log) Warnf(format string, a ...any) { l.Warn(fmt.Sprintf(format, a...)) }

// Error 输出 ERROR 级日志。
func (l *Log) Error(msg string) { l.emit(l.line("ERROR", msg), true) }

// Errorf 格式化输出 ERROR 级日志。
func (l *Log) Errorf(format string, a ...any) { l.Error(fmt.Sprintf(format, a...)) }

// ErrorErr 输出 ERROR 级日志并附加错误精简描述（对齐 Java 的 error(msg, Throwable)）。
func (l *Log) ErrorErr(msg string, err error) {
	l.Error(msg + " :: " + Brief(err))
}
