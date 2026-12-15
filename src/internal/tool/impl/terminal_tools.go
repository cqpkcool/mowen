package impl

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"strings"
	"time"

	bg "github.com/mowen/mowen-go/src/internal/bg/services"
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// denyList 命令安全黑名单，命中即拒绝执行。
var denyList = []string{
	"rm -rf /", "rm -rf c:", "format ", "mkfs", "shutdown", ":(){:|:&};:", "del /s /q c:\\",
}

// ------------------------------------------------------------ run_terminal_cmd（平台二选一）

type windowsRunTerminalCmdTool struct{ *services.BaseTool }
type linuxRunTerminalCmdTool struct{ *services.BaseTool }

func NewWindowsRunTerminalCmdTool() *windowsRunTerminalCmdTool {
	return &windowsRunTerminalCmdTool{BaseTool: services.NewBaseTool("run_terminal_cmd",
		"在工作区目录下执行一条 Windows 命令（cmd.exe 语法，非 bash），返回标准输出与错误输出（合并）。"+
			"适用于构建、测试、git 等操作。mkdir 不需要 -p（会自动忽略并递归创建）；"+
			"curl 在部分 Windows 上可能不可用，下载文件建议用 PowerShell 的 Invoke-WebRequest。"+
			"启动需要长期运行的服务（如 python -m http.server、npm run dev、java -jar 服务）时，"+
			"必须设置 run_in_background=true，否则会阻塞会话直到超时；后台运行会立即返回 task_id，"+
			"之后用 get_task_output 查看输出、用 kill_task 结束。",
		false, "shell",
		services.Schema(services.Obj(
			"command", services.Str("要执行的命令"),
			"description", services.Str("这条命令做什么（一句话）"),
			"run_in_background", services.Bool("是否后台运行。启动长运行服务时务必为 true，立即返回 task_id 不阻塞会话；否则前台执行并等待结果。"),
			"timeout", services.Num("前台模式超时秒数，默认 120，最大 600"),
		), "command"))}
}

func NewLinuxRunTerminalCmdTool() *linuxRunTerminalCmdTool {
	return &linuxRunTerminalCmdTool{BaseTool: services.NewBaseTool("run_terminal_cmd",
		"在工作区目录下执行一条 shell 命令（POSIX sh 语法），返回标准输出与错误输出（合并）。"+
			"适用于构建、测试、git 等操作。"+
			"启动需要长期运行的服务（如 python -m http.server、npm run dev、java -jar 服务）时，"+
			"必须设置 run_in_background=true，否则会阻塞会话直到超时；后台运行会立即返回 task_id，"+
			"之后用 get_task_output 查看输出、用 kill_task 结束。",
		false, "shell",
		services.Schema(services.Obj(
			"command", services.Str("要执行的命令"),
			"description", services.Str("这条命令做什么（一句话）"),
			"run_in_background", services.Bool("是否后台运行。启动长运行服务时务必为 true，立即返回 task_id 不阻塞会话；否则前台执行并等待结果。"),
			"timeout", services.Num("前台模式超时秒数，默认 120，最大 600"),
		), "command"))}
}

func (t *windowsRunTerminalCmdTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	cmd := args.Str("command")
	if strings.TrimSpace(cmd) == "" {
		return "", errors.New("command 不能为空")
	}
	lower := strings.ToLower(cmd)
	for _, bad := range denyList {
		if strings.Contains(lower, bad) {
			return "", errors.New("命令被安全策略拒绝: " + bad)
		}
	}
	if msg, handled := t.normalizeMkdir(cmd, ctx); handled {
		return msg, nil
	}
	return withBrowserOpenReuse(cmd, ctx, func(eff string) (string, error) {
		return runViaBackground(normalizeMkdirSwitches(eff), args, ctx)
	})
}

func (t *linuxRunTerminalCmdTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	cmd := args.Str("command")
	if strings.TrimSpace(cmd) == "" {
		return "", errors.New("command 不能为空")
	}
	lower := strings.ToLower(cmd)
	for _, bad := range denyList {
		if strings.Contains(lower, bad) {
			return "", errors.New("命令被安全策略拒绝: " + bad)
		}
	}
	return withBrowserOpenReuse(cmd, ctx, func(eff string) (string, error) {
		return runViaBackground(eff, args, ctx)
	})
}

// normalizeMkdir 简单 mkdir [-p] 走 os.MkdirAll 本地创建，否则返回 ( "", false )。
func (t *windowsRunTerminalCmdTool) normalizeMkdir(cmd string, ctx *services.ToolContext) (string, bool) {
	trimmed := strings.TrimSpace(cmd)
	lower := strings.ToLower(trimmed)
	if !strings.HasPrefix(lower, "mkdir ") && !strings.HasPrefix(lower, "md ") {
		return "", false
	}
	if containsShellOperator(trimmed) {
		return "", false
	}
	idx := strings.Index(trimmed, " ")
	argsPart := strings.TrimSpace(trimmed[idx+1:])
	if argsPart == "" {
		return "", false
	}
	tokens := strings.Fields(argsPart)
	hasP := false
	var dirs []string
	for _, tok := range tokens {
		tl := strings.ToLower(tok)
		if tl == "-p" || tl == "--parents" || tl == "/p" {
			hasP = true
			continue
		}
		// 跳过 shell 命令分隔符/后台运行符，避免模型把 "mkdir src & tools & vendor"
		// 中的 "&" 误当成目录名创建。
		if tl == "&" || tl == "&&" || tl == "||" || tl == ";" || tl == "|" {
			continue
		}
		dirs = append(dirs, tok)
	}
	if len(dirs) == 0 {
		return "", false
	}
	// 回归修复（2026-09-08）：复合命令如 "mkdir -p vendor & curl -sL -o vendor/x.js URL"
	// 中 "&" 后面是下一条真实命令（curl 及其 -sL/-o 开关、路径、URL），绝不能当目录名。
	// 只要存在任何「不像纯目录名」的 token（- 开头的开关、含 / \ : 的路径/URL 等），
	// 就放弃接管，把整条命令交回 cmd.exe 原样执行（normalizeMkdirSwitches 会先剥掉 -p）。
	for _, tok := range dirs {
		if !isPlainDirName(tok) {
			return "", false
		}
	}
	var sb strings.Builder
	for _, raw := range dirs {
		abs, err := ctx.Resolve(raw)
		if err != nil {
			return "$ " + cmd + "\n[mkdir 兼容处理失败] " + raw + ": " + err.Error(), true
		}
		if err := os.MkdirAll(abs, 0o755); err != nil {
			return "$ " + cmd + "\n[mkdir 兼容处理失败] " + raw + ": " + err.Error(), true
		}
		sb.WriteString(strings.ReplaceAll(abs, `\`, "/") + "\n")
	}
	note := "（目录已创建）"
	if hasP {
		note = "（已自动忽略 -p，递归创建目录）"
	}
	return "$ " + cmd + "\n" + note + "\n" + strings.TrimRight(sb.String(), "\n"), true
}

var (
	mkdirPRe  = regexp.MustCompile(`(?i)\b(mkdir|md)(\s+)(-p|--parents|/p)\b`)
	mkdirSpRe = regexp.MustCompile(`(?i)(mkdir|md)\s{2,}`)
)

// normalizeMkdirSwitches 剥离 mkdir 的 -p / --parents / /p 等多余开关。
func normalizeMkdirSwitches(cmd string) string {
	if cmd == "" {
		return cmd
	}
	s := mkdirPRe.ReplaceAllString(cmd, "$1$2")
	return mkdirSpRe.ReplaceAllString(s, "$1 ")
}

// isPlainDirName 判断 token 是否像一个「纯目录名」——而不是开关、路径或 URL。
//
// 【红线】模型常把 "mkdir -p vendor & curl -sL -o vendor/three.module.js https://..."
// 写成一条命令。"&" 之后是另一条真实命令，其 token（curl / -sL / -o / URL）一旦被当成
// 目录名，就会在工作区建出 "curl/"、"-o/"、"-sL/" 这类垃圾目录，而真正的 curl 从未执行
// （曾导致 vendor/three.module.js 被建成目录、下载始终失败）。
// 因此：只要出现任何「不像纯目录名」的 token，normalizeMkdir 就整体放弃接管。
func isPlainDirName(tok string) bool {
	if tok == "" {
		return false
	}
	// 开关：-p / --parents / /p 之外的任意 - 或 / 开头都视为开关或绝对路径
	if strings.HasPrefix(tok, "-") || strings.HasPrefix(tok, "/") {
		return false
	}
	if strings.Contains(tok, "://") {
		return false
	}
	for _, c := range tok {
		// 路径分隔符 / 盘符冒号 / shell 通配符与重定向 / 控制字符 → 都不是纯目录名
		switch c {
		case '/', '\\', ':', '*', '?', '"', '\'', '<', '>', '|':
			return false
		}
		if c < 32 {
			return false
		}
	}
	return true
}

func containsShellOperator(cmd string) bool {
	for _, op := range []string{"&&", "||", ";", "|", "<", ">", "$(", "`"} {
		if strings.Contains(cmd, op) {
			return true
		}
	}
	return false
}

// runViaBackground 经后台任务系统托管命令执行（后台立即返回 id，前台阻塞可取消 / 超时）。
func runViaBackground(cmd string, args jsonx.Object, ctx *services.ToolContext) (string, error) {
	store := ctx.Bg()
	if store == nil {
		return "", errors.New("后台任务系统未初始化，无法执行命令")
	}
	background := args.Bool("run_in_background")
	timeout := minInt(600, maxInt(1, args.IntOr("timeout", 120)))
	cwd := ctx.WorkingDir()
	t0 := time.Now()

	task := store.StartWithEnv(ctx.SessionID(), cmd, cwd, devEnvExtraEnv(ctx))
	if background {
		return "[后台任务已启动] task_id=" + task.ID + "\n" +
			"命令: " + cmd + "\n" +
			"工作目录: " + cwd + "\n" +
			"说明: 该进程在后台独立运行，不会阻塞会话。\n" +
			"  - 用 get_task_output(task_id=\"" + task.ID + "\") 查看实时输出\n" +
			"  - 用 kill_task(task_id=\"" + task.ID + "\") 结束进程\n", nil
	}

	store.WaitFor(task.ID, int64(timeout)*1000, ctx.Cancelled)
	done := store.Get(task.ID)
	out := store.Output(task.ID)
	store.Forget(task.ID)
	ms := time.Since(t0).Milliseconds()

	var statusNote string
	if done == nil {
		statusNote = "（任务记录已释放）"
	} else if done.Status == bg.StatusKilled {
		if ctx.Cancelled() {
			statusNote = "\n[已被用户停止]"
		} else {
			statusNote = "\n[已被终止]"
		}
	} else if done.Status == bg.StatusFailed && done.ExitCode < 0 {
		statusNote = fmt.Sprintf("\n[超时 %ds，进程已被终止]", timeout)
	}
	code := -1
	if done != nil {
		code = done.ExitCode
	}
	head := "$ " + cmd + "\n(cwd=" + cwd + ", exit=" + itoa(code) + ", " + itoa(int(ms)) + "ms)" + statusNote + "\n"
	if out == "" {
		out = "（无输出）"
	}
	return head + out, nil
}

// devEnvExtraEnv 从全局配置读取开发者环境工具链路径，解析为「前置 PATH」环境覆盖（"K=V"）。
// 无配置 / config 不可用时返回 nil（不改动子进程环境）。仅纳入存在的 bin 目录，
// 把 go/python/mvn/java/node 等优先指向用户配置的工具链。
func devEnvExtraEnv(ctx *services.ToolContext) []string {
	if cfg := ctx.Config(); cfg != nil {
		if dirs := config.ResolveDevEnvBinDirs(cfg.DevEnvPaths()); len(dirs) > 0 {
			sep := string(os.PathListSeparator)
			key := "PATH"
			if runtime.GOOS == "windows" {
				key = "Path"
			}
			return []string{key + "=" + strings.Join(dirs, sep) + sep + os.Getenv(key)}
		}
	}
	return nil
}

// ------------------------------------------------------------ get_task_output

type getTaskOutputTool struct{ *services.BaseTool }

func NewGetTaskOutputTool() *getTaskOutputTool {
	return &getTaskOutputTool{BaseTool: services.NewBaseTool("get_task_output",
		"查看由 run_in_background 启动的后台任务（如 http 服务）的实时输出与状态。默认立即返回当前输出；"+
			"可传 wait_ms 阻塞等待任务结束（最多 60000ms）。返回状态、退出码与输出尾部。",
		true, "shell",
		services.Schema(services.Obj(
			"task_id", services.Str("后台任务 id（run_in_background 返回）"),
			"wait_ms", services.Num("可选，阻塞等待任务结束的毫秒数，默认 0（不等待，立即返回）；最大 60000"),
		), "task_id"))}
}

func (t *getTaskOutputTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	id := args.Str("task_id")
	if strings.TrimSpace(id) == "" {
		return "", errors.New("task_id 不能为空")
	}
	store := ctx.Bg()
	if store == nil {
		return "", errors.New("后台任务系统未初始化")
	}
	task := store.Get(id)
	if task == nil {
		return "[任务不存在] task_id=" + id + "\n可能已结束并被清理，或 id 有误。", nil
	}
	waitMs := minInt(60000, maxInt(0, args.IntOr("wait_ms", 0)))
	if waitMs > 0 && task.IsRunning() {
		store.WaitFor(id, int64(waitMs), ctx.Cancelled)
		task = store.Get(id)
	}
	var sb strings.Builder
	sb.WriteString("[后台任务] task_id=" + task.ID + "\n")
	sb.WriteString("命令: " + task.Command + "\n")
	sb.WriteString("状态: " + task.Status)
	if !task.IsRunning() {
		sb.WriteString("（退出码 " + itoa(task.ExitCode) + "）")
	}
	sb.WriteString("\n--- 输出 ---\n")
	out := store.Output(id)
	if out == "" {
		sb.WriteString("（暂无输出）")
	} else {
		sb.WriteString(out)
	}
	return sb.String(), nil
}

// ------------------------------------------------------------ kill_task

type killTaskTool struct{ *services.BaseTool }

func NewKillTaskTool() *killTaskTool {
	return &killTaskTool{BaseTool: services.NewBaseTool("kill_task",
		"强制结束一个后台任务（如调试用的 http 服务）。传入 run_in_background / get_task_output 返回的 task_id。",
		false, "shell",
		services.Schema(services.Obj(
			"task_id", services.Str("要终止的后台任务 id"),
		), "task_id"))}
}

func (t *killTaskTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	id := args.Str("task_id")
	if strings.TrimSpace(id) == "" {
		return "", errors.New("task_id 不能为空")
	}
	store := ctx.Bg()
	if store == nil {
		return "", errors.New("后台任务系统未初始化")
	}
	task := store.Get(id)
	if task == nil {
		return "[任务不存在] task_id=" + id, nil
	}
	store.Kill(id)
	return "[已发送终止信号] task_id=" + id + "\n命令: " + task.Command + "\n进程将被强制结束。", nil
}

// ------------------------------------------------------------ list_tasks

type listTasksTool struct{ *services.BaseTool }

func NewListTasksTool() *listTasksTool {
	return &listTasksTool{BaseTool: services.NewBaseTool("list_tasks",
		"列出当前（或指定）会话的后台任务，含 task_id、命令、状态、PID、端口、运行时长。用于确认长运行服务是否仍在运行。",
		true, "shell",
		services.Schema(services.Obj(
			"session_id", services.Str("可选，目标会话 id；缺省为当前会话").Put("x-source", "sessions"),
		)))}
}

func (t *listTasksTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	store := ctx.Bg()
	if store == nil {
		return "", errors.New("后台任务系统未初始化")
	}
	sid := args.Str("session_id")
	if strings.TrimSpace(sid) == "" {
		sid = ctx.SessionID()
	}
	list := store.List(sid)
	if len(list) == 0 {
		return "[无后台任务] 当前会话没有运行中的后台进程。", nil
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("[后台任务列表] 共 %d 个\n", len(list)))
	for _, tk := range list {
		extra := ""
		if tk.PID > 0 {
			extra += fmt.Sprintf(" | PID=%d", tk.PID)
		}
		if tk.Port > 0 {
			extra += fmt.Sprintf(" | 端口=%d | http://localhost:%d", tk.Port, tk.Port)
		}
		if tk.DurationMs > 0 {
			extra += fmt.Sprintf(" | 运行%dms", tk.DurationMs)
		}
		sb.WriteString(fmt.Sprintf("- task_id=%s | 状态=%s | 命令=%s%s\n", tk.ID, tk.Status, tk.Command, extra))
	}
	return sb.String(), nil
}
