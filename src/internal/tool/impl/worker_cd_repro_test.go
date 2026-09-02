package impl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/bg"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// TestWorkerTerminalCwdRepro 回归「worker 写文件后 run_terminal_cmd 找不到文件」：
// 根因是用户机器 cmd.exe 配置了 AutoRun（`cd /d <某目录>`），会覆盖 cmd.Dir 与 cd 前缀，
// 导致终端命令永远跑在错误目录。修复靠 cmd.exe /D（禁用 AutoRun）+ cmd.Dir 权威落点。
//
// 这里在真实临时工作目录里 write_file 写入 solar_system.html，再用 run_terminal_cmd
// 打印 %CD% 并检测该文件是否存在，确认 worker 的终端确实 cd 进工作目录并找到文件。
func TestWorkerTerminalCwdRepro(t *testing.T) {
	base, err := os.MkdirTemp("", "wkr-cd-repro")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(base)
	wd := filepath.Join(base, "workspace")
	if err := os.MkdirAll(wd, 0o755); err != nil {
		t.Fatal(err)
	}

	ctx := services.New(wd, "w1", "s1", nil, bg.Instance(), nil)

	// 1) worker 通过 write_file 写文件（与 agent loop 同一 ctx）
	wf := NewWriteFileTool()
	_, err = wf.Execute(jsonx.NewObject().Put("file_path", "solar_system.html").
		Put("content", "<html><body>solar</body></html>"), ctx)
	if err != nil {
		t.Fatalf("write_file error: %v", err)
	}
	want := filepath.Join(wd, "solar_system.html")
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("write_file 未写入预期路径 %s: %v", want, err)
	}

	// 2) worker 通过 run_terminal_cmd 打印 cwd 并检测文件
	term := NewWindowsRunTerminalCmdTool()
	cmd := "echo WORKDIR=%CD% & if exist solar_system.html (echo FILE_FOUND) else (echo FILE_MISSING)"
	out, err := term.Execute(jsonx.NewObject().Put("command", cmd), ctx)
	if err != nil {
		t.Fatalf("run_terminal_cmd error: %v", err)
	}
	t.Logf("run_terminal_cmd 输出:\n%s", out)

	if !strings.Contains(out, "FILE_FOUND") {
		t.Errorf("worker 终端未能在工作目录找到 solar_system.html；输出:\n%s", out)
	}
	if !strings.Contains(out, wd) {
		t.Errorf("worker 终端 cwd 不是工作目录 %s；输出:\n%s", wd, out)
	}
	if strings.Contains(out, "语法不正确") {
		t.Errorf("终端命令出现 cd 语法错误（cd 前缀转义问题），需修复；输出:\n%s", out)
	}
}
