//go:build windows

package impl

import (
	"strings"
	"testing"
)

// TestNewShellCommandWiresCmdLine 接线层：拼装函数（shellCmdLine）单独测是绿的，
// 但调用点一旦被「顺手简化」回 exec.Command(argv...)，M1 就原地复活而拼装层测试照样绿。
// 这条只钉一件事：子进程确实带着我们那份原始命令行。
func TestNewShellCommandWiresCmdLine(t *testing.T) {
	command := `"C:/Program Files/node.exe" hello.js`
	c := newShellCommand(shellArgv(command))
	if c.SysProcAttr == nil || c.SysProcAttr.CmdLine == "" {
		t.Fatal("newShellCommand 没有设置 SysProcAttr.CmdLine ⇒ 命令行会交给 Go 的 argv 转义（M1 复活）")
	}
	if want := `"` + command + `"`; !strings.HasSuffix(c.SysProcAttr.CmdLine, want) {
		t.Fatalf("挂上去的命令行末尾应是成对包住的原命令，期望后缀 %s 实际 %s", want, c.SysProcAttr.CmdLine)
	}
}
