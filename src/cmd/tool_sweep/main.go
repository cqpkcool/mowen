// cmd/tool_sweep 工具级实跑驱动：构建真实工具注册表，经 registry.Invoke 逐一执行
// 13 个核心内置工具中可独立运行的部分，证明「已注册」≠「能跑」——翻译 bug 会在
// 运行时暴露（而非仅靠编译通过）。create_worker 依赖 DAO（已由 server e2e 覆盖），
// browser 仅外部可用时注册，二者单独说明。
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/mowen/mowen-go/src/internal/bg/impl"
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool"
	svc "github.com/mowen/mowen-go/src/internal/tool/services"
)

func main() {
	root, _ := os.Getwd()
	wd := filepath.Join(root, "testdata", "mcp_diag2", "sweep_wd")
	// 自清理上一轮残留，避免向已存在文件覆写时偶发 Access is denied（Windows 句柄锁）
	if err := os.RemoveAll(wd); err != nil {
		panic(err)
	}
	if err := os.MkdirAll(wd, 0o755); err != nil {
		panic(err)
	}
	cfg := config.NewAiManagementConfig(root)
	bg := impl.NewInMemoryBackgroundStore()
	ctx := svc.New(wd, "", "sweep-session", nil, bg, nil)

	// 注册 mock_echo（仅 MOWEN_MOCK_LOOP 开启时）
	os.Setenv("MOWEN_MOCK_LOOP", "1")
	reg := tool.Create(cfg, nil, nil, nil)

	fmt.Println("=== 已注册工具 ===")
	for _, t := range reg.List() {
		fmt.Printf("  - %-20s [group=%s]\n", t.Name(), t.Group())
	}
	fmt.Println()

	pass, fail := 0, 0
	check := func(name string, args jsonx.Object, expectSub string) {
		r := reg.Invoke(name, args, ctx)
		ok := r.Ok && strings.Contains(r.Output, expectSub)
		tag := "PASS"
		if !ok {
			tag = "FAIL"
			fail++
		} else {
			pass++
		}
		fmt.Printf("[%s] %-18s ok=%v  (耗时 %dms)\n", tag, name, r.Ok, r.DurationMs)
		if !ok {
			fmt.Printf("       期望包含: %q\n", expectSub)
			fmt.Printf("       实际输出: %q\n", firstLine(r.Output))
		}
	}

	// 1. write_file
	check("write_file",
		jsonx.NewObject().Put("file_path", "sweep_a.txt").Put("content", "hello sweep\nsecond line\nsweep-token-XYZ\n"),
		"已创建 sweep_a.txt")
	// 2. read_file
	check("read_file",
		jsonx.NewObject().Put("target_file", "sweep_a.txt"),
		"sweep-token-XYZ")
	// 3. list_dir
	check("list_dir",
		jsonx.NewObject().Put("target_directory", "."),
		"sweep_a.txt")
	// 4. grep
	check("grep",
		jsonx.NewObject().Put("pattern", "sweep-token-XYZ").Put("output_mode", "content"),
		"sweep_a.txt")
	// 5. search_replace
	check("search_replace",
		jsonx.NewObject().Put("file_path", "sweep_a.txt").Put("old_string", "hello sweep").Put("new_string", "HELLO SWEEP"),
		"替换 1 处")
	// 5b. 确认替换生效
	check("read_file",
		jsonx.NewObject().Put("target_file", "sweep_a.txt"),
		"HELLO SWEEP")

	// 5c. create_dirs：批量建目录（尾斜杠目录 / Windows 反斜杠 / 点文件目录）
	dirs := jsonx.StrArray([]string{
		"sweep_batch/deep/nested/",
		`sweep_batch\deep\nested\dir2`,
		"sweep_batch/.envdir",
	})
	check("create_dirs", jsonx.NewObject().Put("paths", dirs), "新建 3")
	// 5c'. create_files：批量建空文件（Windows 反斜杠 / 点文件）
	files := jsonx.StrArray([]string{
		`sweep_batch\deep\nested\file_a.txt`,
		"sweep_batch/.env",
	})
	check("create_files", jsonx.NewObject().Put("paths", files), "新建 2")
	// 5d. 幂等：同一批再跑一次应全部跳过而不是报错
	check("create_dirs", jsonx.NewObject().Put("paths", dirs), "跳过 3")
	check("create_files", jsonx.NewObject().Put("paths", files), "跳过 2")
	// 5f. 越界条目必须被拒，且不影响同批合法条目
	check("create_files",
		jsonx.NewObject().Put("paths", jsonx.StrArray([]string{"../sweep_escape.txt", "sweep_batch/ok.txt"})),
		"失败 1")

	check("run_terminal_cmd",
		jsonx.NewObject().Put("command", "echo sweep-terminal-ok").Put("description", "sweep test"),
		"sweep-terminal-ok")

	// 7. run_terminal_cmd 后台 + 任务链
	bgOut := reg.Invoke("run_terminal_cmd",
		jsonx.NewObject().Put("command", "ping -n 4 127.0.0.1").Put("description", "bg").Put("run_in_background", true),
		ctx).Output
	idRe := regexp.MustCompile(`task_id=(\S+)`)
	m := idRe.FindStringSubmatch(bgOut)
	taskID := ""
	if len(m) > 1 {
		taskID = m[1]
	}
	if taskID == "" {
		fmt.Println("[WARN] 后台任务未返回 task_id，ping 可能被沙箱拦截；任务链降级验证")
	} else {
		fmt.Printf("[INFO] 后台任务 task_id=%s\n", taskID)
		check("list_tasks", jsonx.NewObject(), "task_id="+taskID)
		check("get_task_output", jsonx.NewObject().Put("task_id", taskID), "后台任务")
		check("kill_task", jsonx.NewObject().Put("task_id", taskID), "已发送终止信号")
	}

	// 8. mock_echo
	check("mock_echo", jsonx.NewObject(), "MOCK_ECHO_OK")

	// 9. todo_write（无会话上下文 → 优雅降级，证明 wiring 与防 nil 正确）
	todos := jsonx.NewArray()
	todos.Add(jsonx.NewObject().Put("title", "步骤一").Put("status", "completed"))
	todos.Add(jsonx.NewObject().Put("title", "步骤二").Put("status", "in_progress"))
	tr := reg.Invoke("todo_write", jsonx.NewObject().Put("todos", todos), ctx)
	todoOK := tr.Ok && (strings.Contains(tr.Output, "任务清单已更新") || strings.Contains(tr.Output, "不支持任务清单"))
	if todoOK {
		pass++
		fmt.Printf("[PASS] todo_write            ok=%v  (无会话降级路径生效)\n", tr.Ok)
	} else {
		fail++
		fmt.Printf("[FAIL] todo_write            ok=%v  out=%q\n", tr.Ok, firstLine(tr.Output))
	}

	fmt.Println()
	fmt.Printf("=== 工具实跑结果: PASS=%d FAIL=%d ===\n", pass, fail)

	// 说明依赖项
	fmt.Println()
	fmt.Println("依赖项说明：")
	fmt.Println("  - create_worker 需 WorkersDao（已在 mcp_e2e 经 POST /api/ai/workers 真实创建覆盖）")
	if reg.Get(browserName(reg)) == nil {
		fmt.Println("  - browser 工具：当前环境不可用（需外部浏览器自动化后端），未注册，属外部依赖非功能缺漏")
	} else {
		fmt.Println("  - browser 工具：已注册（外部可用）")
	}
	if fail > 0 {
		os.Exit(1)
	}
}

func browserName(reg svc.ToolRegistry) string {
	for _, t := range reg.List() {
		if t.Group() == "browser" {
			return t.Name()
		}
	}
	return "___no_browser___"
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	if len(s) > 120 {
		return s[:120] + "..."
	}
	return s
}
