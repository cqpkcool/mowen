// Package common 提供跨模块通用工具：日志、业务异常、ID 生成、路径解析、字符串助手。
package common

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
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
	logFlushReq  chan chan struct{} // FlushLog 把「排空完成」信号 chan 发进来，writer 排空后关闭它
	logExited    chan struct{}      // writer 协程退出信号（CloseLog 等待，确保文件句柄安全关闭）
	logClosed    atomic.Bool        // writer 退出后置 true：此后 emit 改为同步直写，绝不丢失
	logFlushOnce sync.Once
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
	logFlushReq = make(chan chan struct{}, 1)
	logExited = make(chan struct{})
	go logWriter()
}

// logWriter 单消费者：从 channel 取出日志并写 stdout/stderr + 文件镜像，保证顺序一致。
//
// 进程生命周期内常驻：FlushLog 仅请求「排空」而不退出，CloseLog 才发停止信号。
// 这样 FlushLog 之后仍可继续写日志（不会投递进已无人消费的 channel 而静默丢失）。
func logWriter() {
	defer close(logExited)
	for {
		select {
		case e := <-logCh:
			writeEntry(e)
		case done := <-logFlushReq:
			drainLog()
			close(done)
		case <-logStop:
			drainLog()
			return
		}
	}
}

// drainLog 排空 channel 中剩余日志（FlushLog / CloseLog 调用）。
func drainLog() {
	for {
		select {
		case e := <-logCh:
			writeEntry(e)
		default:
			return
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
//
// 仅请求 writer 排空，不退出 writer，故其后仍可继续写日志。
func FlushLog() {
	logFlushOnce.Do(func() {
		done := make(chan struct{})
		logFlushReq <- done
		<-done
	})
}

// CloseLog 关闭日志镜像文件并 flush（进程退出时调用）。幂等。
func CloseLog() {
	FlushLog()
	logCloseOnce.Do(func() {
		close(logStop)
		<-logExited // 等 writer 退出，确保残余日志已落盘、文件句柄可安全关闭
		logMu.Lock()
		if logFile != nil {
			_ = logFile.Close()
			logFile = nil
		}
		logMu.Unlock()
		logClosed.Store(true) // writer 已退出：此后 emit 同步直写，避免投递进无人消费的 channel 而丢失
	})
}

// LogOf 以调用方简单类型名（Java 的 Class.getSimpleName）为 tag 创建 logger。
func LogOf(tag string) *Log { return &Log{tag: tag} }

// Out 供 main / 冒烟脚本直接打印非日志文本。
func Out() *os.File { return os.Stdout }

func (l *Log) line(level, msg string) string {
	return time.Now().Format("15:04:05.000") + " " + level + " [" + l.tag + "] " + msg
}

// emit 异步投递日志；channel 满时退化为同步直写，绝不阻塞调用方过久、也不丢弃。
// 若 writer 已随 CloseLog 退出（logClosed），直接同步直写，避免投递进无人消费的 channel 而丢失。
func (l *Log) emit(level, msg string) {
	e := logEntry{toErr: level == "ERROR", text: l.line(level, msg)}
	if logClosed.Load() {
		writeEntry(e)
		return
	}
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
