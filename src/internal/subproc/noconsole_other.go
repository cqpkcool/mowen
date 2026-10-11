//go:build !windows

package subproc

import "os/exec"

// NoConsole 在 POSIX 上是空实现：子进程继承父进程的控制终端，起多少个都不会多出窗口，
// 没有「各配一张控制台」这回事。留着同名函数是为了让二十来处调用点不必分平台各写一遍。
func NoConsole(cmd *exec.Cmd) {}
