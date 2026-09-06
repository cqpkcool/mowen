// Package common 提供跨模块通用工具：日志、业务异常、ID 生成、路径解析、字符串助手。
package common

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Log 极简日志：统一格式异步输出到 stdout / stderr，并可镜像到 <rootDir>/log/server.log。
//
// 异步实现：所有日志先格式化后投递到带缓冲的 channel，由独立的 writer 协程落终端/文件，
// 调用方永不因 I/O 阻塞（channel 满时退化为同步直写，避免丢弃与无界增长）。
//
// e2e 硬指标依赖 stdout 文本做断言（不得出现 "FOREIGN KEY constraint failed" / "对话失败"），
// 因此 stdout 输出始终保留、格式稳定。Go 的标准输出天然是 UTF-8，无需 Java 版那样显式包一层 PrintStream。
//
// 文件镜像由 SetLogDir 开启，默认路径 <rootDir>/log/server.log（rootDir 缺省即 .\.mowen\）。
// 任何写入失败都静默回退到仅 stdout/stderr，绝不阻断主链路。
type Log struct {
	tag string
}

const logBufSize = 4096

var (
	logMu        sync.Mutex
	logFile      *os.File // 可选的文件镜像接收器（<rootDir>/log/server.log）
	logCh        chan logEntry
	logStop      chan struct{}
	logDrained   chan struct{}
	logCloseOnce sync.Once
)

// logEntry 单条日志（已格式化）。toErr 决定写 stderr 还是 stdout。
type logEntry struct {
	toErr bool
	text  string
}

func init() {
	logCh = make(chan logEntry, logBufSize)
	logStop = make(chan struct{})
	logDrained = make(chan struct{})
	go logWriter()
}

// logWriter 单消费者：从 channel 取出日志并写 stdout/stderr + 文件，保证顺序一致。
func logWriter() {
	for {
		select {
		case e := <-logCh:
			writeEntry(e)
		case <-logStop:
			// 排空剩余日志后退出
			for {
				select {
				case e := <-logCh:
					writeEntry(e)
				default:
					close(logDrained)
					return
				}
			}
		}
	}
}

// writeEntry 在持锁下把一条日志写到对应终端与文件镜像。
func writeEntry(e logEntry) {
	logMu.Lock()
	defer logMu.Unlock()
	if e.toErr {
		fmt.Fprintln(os.Stderr, e.text)
	} else {
		fmt.Fprintln(os.Stdout, e.text)
	}
	if logFile != nil {
		fmt.Fprintln(logFile, e.text)
	}
}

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

// FlushLog 阻塞直到缓冲中的日志全部写出（进程退出前调用，确保不丢日志）。幂等。
func FlushLog() {
	logCloseOnce.Do(func() {
		close(logStop)
		<-logDrained
	})
}

// CloseLog 关闭日志镜像文件并 flush（进程退出时调用）。
func CloseLog() {
	FlushLog()
	logMu.Lock()
	if logFile != nil {
		_ = logFile.Close()
		logFile = nil
	}
	logMu.Unlock()
}

// LogOf 以调用方简单类型名（Java 的 Class.getSimpleName）为 tag 创建 logger。
func LogOf(tag string) *Log { return &Log{tag: tag} }

// Out 供 main / 冒烟脚本直接打印非日志文本。
func Out() *os.File { return os.Stdout }

func (l *Log) line(level, msg string) string {
	return time.Now().Format("15:04:05.000") + " " + level + " [" + l.tag + "] " + msg
}

// emit 异步投递日志；channel 满时退化为同步直写，绝不阻塞调用方过久、也不丢弃。
func (l *Log) emit(level, msg string) {
	e := logEntry{toErr: level == "ERROR", text: l.line(level, msg)}
	select {
	case logCh <- e:
	default:
		writeEntry(e)
	}
}

// Info 输出 INFO 级日志。
func (l *Log) Info(msg string) { l.emit("INFO ", msg) }

// Infof 格式化输出 INFO 级日志。
func (l *Log) Infof(format string, a ...any) { l.Info(fmt.Sprintf(format, a...)) }

// Warn 输出 WARN 级日志。
func (l *Log) Warn(msg string) { l.emit("WARN ", msg) }

// Warnf 格式化输出 WARN 级日志。
func (l *Log) Warnf(format string, a ...any) { l.Warn(fmt.Sprintf(format, a...)) }

// Error 输出 ERROR 级日志。
func (l *Log) Error(msg string) { l.emit("ERROR", msg) }

// Errorf 格式化输出 ERROR 级日志。
func (l *Log) Errorf(format string, a ...any) { l.Error(fmt.Sprintf(format, a...)) }

// ErrorErr 输出 ERROR 级日志并附加错误精简描述（对齐 Java 的 error(msg, Throwable)）。
func (l *Log) ErrorErr(msg string, err error) {
	l.Error(msg + " :: " + Brief(err))
}
