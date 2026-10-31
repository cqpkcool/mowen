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

// Log 极简日志：统一格式异步写入 <rootDir>/log/server.log。
//
// 异步实现：所有日志先格式化后投递到带缓冲的 channel，由独立的 writer 协程落盘，
// 调用方永不因 I/O 阻塞（channel 满时退化为同步直写，避免丢弃与无界增长）。
//
// 【2026-10-07 起只有文件这一个出口】此前每一条还往 stdout/stderr 各拷一份。交付的 exe 是
// GUI 子系统（两份桌面构建都带 -ldflags "-H=windowsgui"），名下压根没有控制台，那一份拷贝
// 写进的是一个无效句柄；而为了在开发终端里还能看见它，本仓养过一整套「把双击出来的黑窗藏起来」
// 的机器（tray.HideConsole / ConsoleIsOwn + 等宿主回执），它与这一半一起退场。
// 于是 SetLogDir 从「可选的镜像」变成「唯一的出口」：调用方必须在第一条日志之前把数据根交进来
// （internal/app 的 Run 第一句就是这件事），否则那些日志没有任何去处。
//
// 判据的口径跟着换了一次：e2e 的硬指标（不得出现 "FOREIGN KEY constraint failed" / "对话失败"）
// 读的是这份文件而不是 stdout，见 e2e/lib/harness.sh。行格式一个字没动，所以那一侧只是换了个路径。
//
// 打开失败时静默丢弃：没有第二个出口可退，而写日志绝不许阻断主链路。
type Log struct {
	tag string
}

const logBufSize = 4096

var (
	logMu       sync.Mutex
	logLifeMu   sync.Mutex // writer 的起停与 logClosed 的翻转串行化：FlushLog / CloseLog / 换接收器共用一把
	logFile     *os.File   // 唯一的出口（<rootDir>/log/server.log）；nil = 还没人把数据根交进来
	logCh       chan string
	logStop     chan struct{}
	logFlushReq chan chan struct{} // FlushLog 把「排空完成」信号 chan 发进来，writer 排空后关闭它
	logExited   chan struct{}      // writer 协程退出信号（CloseLog 等待，确保文件句柄安全关闭）
	logClosed   atomic.Bool        // writer 退出后置 true：此后 emit 改为同步直写，绝不丢失
)

func init() {
	logCh = make(chan string, logBufSize)
	logStop = make(chan struct{})
	logFlushReq = make(chan chan struct{}, 1)
	logExited = make(chan struct{})
	go logWriter()
}

// logWriter 单消费者：从 channel 取出日志并落盘，保证顺序一致。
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

// writeEntry 在持锁下把一条日志写进那份文件。没有接收器就什么都不做（见 Log 顶注）。
func writeEntry(text string) {
	logMu.Lock()
	defer logMu.Unlock()
	if logFile != nil {
		fmt.Fprintln(logFile, text)
	}
}

// SetLogDir 打开运行日志的唯一出口 <rootDir>/log/server.log。
//
// 必须在 common.Log 首次打印之前调用 —— 它是唯一的出口，早于它的那些日志无处可去。
// internal/app 的 Run 第一句就是它（排在参数判非法那几条之前，理由写在那里）。
// 失败静默返回：数据根建不出目录或开不出文件时，日志就此没有去处，而服务照常跑
// （它多半也在同一步坏掉，而那一格由启动路径自己报）。
func SetLogDir(rootDir string) {
	if rootDir == "" {
		return
	}
	dir := filepath.Join(rootDir, logDirName)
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

// FlushLog 阻塞直到缓冲中的日志全部写出（进程退出前调用，确保不丢日志）。可重复调用。
//
// 仅请求 writer 排空，不退出 writer，故其后仍可继续写日志。
// writer 已随 CloseLog 退出时它是空操作 —— 那一刻 emit 走的是同步直写，没有缓冲可排，
// 而「立刻返回」这条性质必须守住：main.go 与各条早退路径都在 os.Exit 前等它。
//
// 不按「第一次冲过就算冲完」记（旧接线用一把 sync.Once 守这里）：Run 里三条早退路径与
// main.go 的收尾各要冲一次，Once 让后几次静默不冲，正好把最需要留下的那一句留在缓冲里。
func FlushLog() {
	logLifeMu.Lock()
	defer logLifeMu.Unlock()
	if logClosed.Load() {
		return
	}
	done := make(chan struct{})
	logFlushReq <- done
	<-done
}

// CloseLog 关闭日志镜像文件并 flush（进程退出时调用）。可重复调用，也可在其后再次 SetLogDir。
//
// 判据是「writer 还在不在」而不是「这辈子关过没有」：Once 让第二次 CloseLog 永久空转，
// 于是第二次 SetLogDir 开的那个句柄一直握到进程结束 —— Windows 上 Go 打开文件不给
// FILE_SHARE_DELETE，那份 log/server.log 就此删不掉、数据根也清不干净。
// 单周期进程看不出差别，所以这条只在同一进程里跑第二个周期时才露头。
func CloseLog() {
	logLifeMu.Lock()
	defer logLifeMu.Unlock()
	if logClosed.Load() {
		// writer 早退出了，但其后可能又开过一份镜像：句柄照样要放。
		closeLogFile()
		return
	}
	close(logStop)
	<-logExited // 等 writer 退出，确保残余日志已落盘（它退出前自己排空）、文件句柄可安全关闭
	finishLogClose()
}

// finishLogClose 是 CloseLog 的收尾半段：两遍尾抽夹着翻旗，最后放句柄。
//
// 它补的是 #88 那条窄竞态：writer 在退出前自己排空过一次，但从那一刻到旗子立起来之间，
// 仍可能有一条 emit 把日志投进这**无人再取**的缓冲 —— 那条 emit 在很久之前就读过
// 「还没关」，它自己不知道消费者已经走了。投得进去（缓冲没满），也写得没人看，
// 于是那句话就这样消失，而它往往正是停机那几句里最该留下的一条。
//
// 补法只在冷路径上做两件事：翻旗之前抽一遍、翻旗之后再抽一遍。翻旗之后 emit 一律同步直写，
// 不再往缓冲里放，所以第二遍捞的就是「读旗与投递之间被切走」那一小批。
// 剩下的窗口只剩「在旗子翻转前读到旧值、又在两遍抽干之后才投进去」那一种 ——
// **这不是数学上的零**，是把窗口从「整个停机过程」压到几条指令之内；
// 热路径 emit 因此一把锁都不加（这条取舍的理由见 emit 的注释）。
//
// 单独成一段不只是为了好看：竞态落在 writer 退出**之后**，从测试外面插不进去，
// 只有把这一段露出来，才有人能现场造出「消费者已走、缓冲里还躺着一条」那个状态
// （见 log_stranded_test.go）。
func finishLogClose() {
	drainLog()
	logClosed.Store(true) // writer 已退出：此后 emit 同步直写，避免投递进无人消费的 channel 而丢失
	drainLog()
	closeLogFile()
}

// closeLogFile 放掉当前那份镜像文件的句柄并把接收器清空。
// 清空是必须的：emit 在 logMu 下按 logFile != nil 决定要不要往文件里写。
func closeLogFile() {
	logMu.Lock()
	if logFile != nil {
		_ = logFile.Close()
		logFile = nil
	}
	logMu.Unlock()
}

// LogOf 以调用方简单类型名（Java 的 Class.getSimpleName）为 tag 创建 logger。
func LogOf(tag string) *Log { return &Log{tag: tag} }

func (l *Log) line(level, msg string) string {
	return time.Now().Format("15:04:05.000") + " " + level + " [" + l.tag + "] " + msg
}

// emit 异步投递日志；channel 满时退化为同步直写，绝不阻塞调用方过久、也不丢弃。
// 若 writer 已随 CloseLog 退出（logClosed），直接同步直写，避免投递进无人消费的 channel 而丢失。
//
// 「读旗」与「投递」之间不加锁（这一条是刻意的取舍，见 finishLogClose 顶注）：停机那几微秒
// 留给尾抽去捞，热路径不为了一个窗口去加锁。
func (l *Log) emit(level, msg string) {
	text := l.line(level, msg)
	if logClosed.Load() {
		writeEntry(text)
		return
	}
	select {
	case logCh <- text:
	default:
		writeEntry(text)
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
