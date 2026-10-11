// Package services 定义后台任务存储的契约与快照值对象（对齐 Java bg.services）。
//
// 后台任务用于存储 shell 命令的异步执行：独立 goroutine 运行，绝不占住会话 actor 线程。
// run_terminal_cmd（后台模式）经 Start 拉起进程并立即返回 task_id；
// 前台模式经 Start 拉起后再 WaitFor 阻塞等待（可被取消 / 超时打断）。
package services

// 后台任务状态常量（对齐 BackgroundTask.java）。
const (
	StatusRunning = "running"
	StatusDone    = "done"
	StatusKilled  = "killed"
	StatusFailed  = "failed"
)

// BackgroundTask 后台任务快照（不可变值对象）。
//
// 由 IBackgroundStore 产出，供 run_terminal_cmd（后台模式）/ get_task_output /
// kill_task / list_tasks 等工具读取。字段均为只读快照，状态演进由 store 内部维护。
type BackgroundTask struct {
	ID        string
	SessionID string
	Command   string
	Cwd       string
	Status    string
	ExitCode  int // 未结束时为 -1

	// 扩展字段（面板管理用）
	PID       int    // 进程 ID，运行中有效；未启动或已结束为 0
	StartedAt string // 启动时间（ISO 8601）
	Port      int    // 从命令自动检测的端口号，0 表示未检测到
	URL       string // 推断出的首页 URL（基于 port + cwd），空表示无
	DurationMs int64 // 运行时长（毫秒），运行中持续增长
}

// IsRunning 是否仍在运行。
func (t *BackgroundTask) IsRunning() bool { return t.Status == StatusRunning }

// IBackgroundStore 后台任务存储接口。
//
// 进程级单例，由 bg.Backgrounds 提供；工具在 ToolContext.Bg() 处按需取用，
// 未初始化时返回 nil（工具需做防御）。
type IBackgroundStore interface {
	// Start 启动一个后台命令，返回任务 id。
	Start(sessionID, command, cwd string) *BackgroundTask
	// StartWithEnv 同 Start，但 extraEnv（"K=V" 形式）会覆盖进子进程环境（仅覆盖同名键，
	// 其余环境变量保留）。终端工具用以把开发者环境的工具链路径前置注入 PATH。
	StartWithEnv(sessionID, command, cwd string, extraEnv []string) *BackgroundTask
	// Get 取任务快照（已结束且被 Forget 后返回 nil）。
	Get(id string) *BackgroundTask
	// Output 取截至当前的累积输出（已 Forget 后返回 ""）。
	Output(id string) string
	// Forget 释放任务记录（前台同步任务无需保留在后台列表）。
	Forget(id string)
	// WaitFor 阻塞等待任务结束或超时。ms<=0 表示不等待立即返回。cancelled 为 true 时立即终止进程。返回是否已在超时前结束。
	WaitFor(id string, ms int64, cancelled func() bool) bool
	// Kill 强杀任务（先 SIGTERM 后由 destroyForcibly 兜底 SIGKILL）。
	Kill(id string)
	// List 列出某会话的后台任务（不含已 Forget 的）。sessionID 为空时列出全部。
	List(sessionID string) []*BackgroundTask
}
