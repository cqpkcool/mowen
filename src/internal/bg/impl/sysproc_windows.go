//go:build windows

package impl

import (
	"os/exec"
	"syscall"

	"github.com/mowen/mowen-go/src/internal/subproc"
)

// newShellCommand 构造 cmd.exe 子进程，并**自己组装原始命令行**（Windows 上不需要进程组：
// kill 走 `taskkill /T /F` 递归结束整棵树）。
//
// 为什么不能交给 Go 默认拼装（缺陷 M1）：整条用户命令是 argv 的**最后一个参数**，
// Go 的 syscall.makeCmdLine 会把它内部的 `"` 转义成 `\"`，而 cmd.exe 不按 `\"` 解析 ⇒
// 路径含空格时模型唯一能写的形式直接报废：
//
//	"C:/Program Files/node.exe" hello.js   →   \"C:/Program Files/node.exe\" hello.js   ✗
//
// 自己拼之后引号归我们管：最外层补一对（配合 shellArgv 的 /s，cmd.exe 会剥掉首尾这一对），
// 内部引号原样交下去。
func newShellCommand(argv []string) *exec.Cmd {
	c := exec.Command(argv[0], argv[1:]...)
	c.SysProcAttr = &syscall.SysProcAttr{CmdLine: shellCmdLine(c.Path, argv)}
	// 必须排在赋值之后：NoConsole 是把标志位 |= 进已有那份 SysProcAttr，先调会被上一行整份换掉。
	subproc.NoConsole(c)
	return c
}
