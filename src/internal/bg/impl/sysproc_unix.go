//go:build !windows

package impl

import (
	"os/exec"
	"syscall"

	"github.com/mowen/mowen-go/src/internal/subproc"
)

// newShellCommand 构造 shell 子进程。POSIX 交给 Go 默认的 argv 拼装（单引号本来就由 sh 自己解析），
// 并让子进程进入独立进程组 —— kill 走 `kill -9 -<pgid>` 才收得掉整棵树。
func newShellCommand(argv []string) *exec.Cmd {
	c := exec.Command(argv[0], argv[1:]...)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// 挂在整份赋值之后（NoConsole 只往里 |=，先挂会被上一行换掉）；非 Windows 上它是空函数，挂它是为了整类围栏一处不漏。
	subproc.NoConsole(c)
	return c
}
