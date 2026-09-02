package browserexec

import "time"

// BrowserExecResult 一次 browser_exec 的结构化结果。
type BrowserExecResult struct {
	Success  bool
	ExitCode int
	Output   string
	Stderr   string
	Started  time.Time
}
