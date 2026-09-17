package tool

import (
	"fmt"
	"os"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// TestToolFactorySmoke 对齐 Java ToolFactory.main：在临时目录里跑一遍全部文件类工具，并验证越权路径被拒。
func TestToolFactorySmoke(t *testing.T) {
	tmp, err := os.MkdirTemp("", "mowen-tool-smoke")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)

	reg := CreateDefault()
	ctx := services.Of(tmp)

	n := len(reg.List())
	if n == 0 {
		t.Fatalf("未注册任何工具")
	}
	fmt.Printf("[smoke] 工作目录 = %s\n", tmp)
	fmt.Printf("[smoke] 已注册工具 = %d 个\n", n)
	fmt.Printf("[smoke] specs 条数 = %d\n", reg.Specs(false).Size())
	fmt.Printf("[smoke] 只读工具 = %d 个\n", reg.Specs(true).Size())

	run := func(name string, args jsonx.Object) services.ToolResult {
		r := reg.Invoke(name, args, ctx)
		fmt.Printf("[smoke] %s ok=%v (%dms) -> %s\n", name, r.Ok, r.DurationMs, oneLine(r.Output))
		return r
	}

	run("write_file", jsonx.NewObject().Put("file_path", "a/b/hello.txt").Put("content", "第一行\n第二行\n"))
	run("read_file", jsonx.NewObject().Put("target_file", "a/b/hello.txt"))
	run("list_dir", jsonx.NewObject().Put("target_directory", ".").Put("depth", 2))
	run("grep", jsonx.NewObject().Put("pattern", "第二行"))
	run("search_replace", jsonx.NewObject().Put("file_path", "a/b/hello.txt").Put("old_string", "第二行").Put("new_string", "改过的第二行"))
	run("read_file", jsonx.NewObject().Put("target_file", "a/b/hello.txt"))
	run("run_terminal_cmd", jsonx.NewObject().Put("command", "echo smoke-ok").Put("timeout", 15))

	// 越权访问必须被拒
	esc := reg.Invoke("read_file", jsonx.NewObject().Put("target_file", "../../etc/passwd"), ctx)
	fmt.Printf("[smoke] 越权读取 ok=%v -> %s\n", esc.Ok, oneLine(esc.Output))
	if esc.Ok {
		t.Errorf("严重：越权路径未被拦截！")
	}

	// 无会话时 todo_write 应优雅降级而非抛异常
	todo := reg.Invoke("todo_write",
		jsonx.NewObject().Put("todos", jsonx.ObjArray([]jsonx.Object{
			jsonx.NewObject().Put("title", "示例").Put("status", "pending"),
		})), ctx)
	fmt.Printf("[smoke] todo_write(no session) ok=%v -> %s\n", todo.Ok, oneLine(todo.Output))
	// 无会话是真实的「无法执行」失败：应标记为 Ok=false（前端正确标红），且仍返回友好提示而非崩溃（优雅降级）。
	if todo.Ok {
		t.Errorf("todo_write 无会话应标记为失败（Ok=false），但得到 ok=true: %s", todo.Output)
	}
	if todo.Output == "" {
		t.Errorf("todo_write 无会话应返回友好提示而非崩溃")
	}

	fmt.Println("[smoke] OK")
}

func oneLine(s string) string {
	out := ""
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' {
			out += " "
		} else {
			out += string(r)
		}
	}
	if len(out) > 160 {
		return out[:160] + "…"
	}
	return out
}
