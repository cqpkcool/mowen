package browserexec

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/subproc"
)

// Find 定位可执行的 browser_exec 运行时。
//
// 优先使用项目自包含的本地 harness（venv python + mowen_browser_harness.py），
// 缺失时回退到 browser-use / uvx。返回可直接传给 exec.Command 的参数；找不到返回 nil。
func Find(cfg *BrowserExecConfig) []string {
	if cfg != nil && cfg.HasLocalHarness() {
		return []string{cfg.PythonCmd(), cfg.HarnessPath()}
	}
	if onPath := which("browser-use"); onPath != "" {
		return []string{onPath}
	}
	if uvx := which("uvx"); uvx != "" {
		return []string{uvx, "browser-use"}
	}
	return nil
}

// IsAvailable 是否有可用运行时。
func IsAvailable() bool {
	return Find(NewBrowserExecConfig()) != nil
}

// procDrainWait 是「子进程已经没了、但管道还被人握着」这段等待的上界。
//
// 为什么必须有：exec.CommandContext 到点只 Kill **直接子进程**，而这里的直接子进程是个
// 启动器（python harness / browser-use / uvx），它拉起的浏览器与 node 子进程继承了同一根
// stdout 写端。那些孙子还活着时 cmd.Wait() 就收不到 EOF ⇒ 超时与「用户停止」那两句
// 人话永远说不出口，调用方（工具线程、调度槽、产出窗口）一直吊在那里。
// 本机实测：不设 WaitDelay 时 20 秒过去 Wait 还没返回；设成 2s 后 4s 内返回且已收集的
// 输出一个字节不少（探针 scratch/brkill/probe.go）。
//
// 写成 var 而不是常量：用例要能把这一段调小来判「到点真的会返回」，而不是真等满三秒。
var procDrainWait = 3 * time.Second

// Exec 把 code 经 stdin 喂给 CLI，返回结构化结果。超时抛 error（由调用方作为工具错误翻译）。
func Exec(cmd []string, code string, timeoutS int, cfg *BrowserExecConfig, env map[string]string, stop func() bool) (*BrowserExecResult, error) {
	if timeoutS <= 0 {
		timeoutS = defaultTimeoutS
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutS)*time.Second)
	defer cancel()
	// 用户点「停止」时立即取消底层进程（与超时共用 cancel），避免长浏览器执行阻塞停止。
	if stop != nil {
		go func() {
			ticker := time.NewTicker(200 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if stop() {
						cancel()
						return
					}
				}
			}
		}()
	}

	full := append([]string{}, cmd...)
	ecmd := exec.CommandContext(ctx, full[0], full[1:]...)
	subproc.NoConsole(ecmd)
	ecmd.WaitDelay = procDrainWait

	// 合并环境（继承系统 + 自定义）。
	merged := make(map[string]string)
	for k, v := range environMap() {
		merged[k] = v
	}
	for k, v := range env {
		merged[k] = v
	}
	if cfg != nil {
		if pw := cfg.PlaywrightDir(); pw != "" {
			merged["PLAYWRIGHT_BROWSERS_PATH"] = pw
		}
	}
	if _, ok := merged["ANONYMIZED_TELEMETRY"]; !ok {
		merged["ANONYMIZED_TELEMETRY"] = "false"
	}
	ecmd.Env = osEnviron(merged)

	stdin, err := ecmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("打开 stdin 失败: %w", err)
	}
	var stdout, stderr strings.Builder
	ecmd.Stdout = &stdout
	ecmd.Stderr = &stderr

	started := time.Now()
	if err := ecmd.Start(); err != nil {
		return nil, fmt.Errorf("启动浏览器运行时失败: %w", err)
	}
	// 写入 stdin（代码）后关闭，让 CLI 读到 EOF
	go func() {
		defer stdin.Close()
		_, _ = io.WriteString(stdin, code)
	}()

	waitErr := ecmd.Wait()
	if ctx.Err() == context.Canceled {
		return nil, fmt.Errorf("浏览器执行已取消（用户停止）")
	}
	if ctx.Err() == context.DeadlineExceeded {
		return nil, fmt.Errorf("浏览器执行超时（%ds）。可增大 timeout_s，或把任务拆分为多次、将中间结果追加到工作区文件后分批执行。", timeoutS)
	}
	if errors.Is(waitErr, exec.ErrWaitDelay) {
		// 进程自己已经退干净了（退出码 0），是它拉起的某个东西还握着那根管道。
		// 这不是「运行时异常」：谎报异常会让调用方整轮重跑，而重跑正是这一族最贵的事。
		// 输出照原样交回，只在 stderr 上补一句 —— 那一格确实可能少了最后一截，不能当成干净的成功。
		stderr.WriteString("\n（子进程已退出，但它拉起的进程还占着输出管道；上面的输出可能少了最后一截）")
		waitErr = nil
	}
	exitCode := 0
	if exitErr, ok := waitErr.(*exec.ExitError); ok {
		exitCode = exitErr.ExitCode()
	} else if waitErr != nil {
		return nil, fmt.Errorf("浏览器运行时异常: %w", waitErr)
	}
	return &BrowserExecResult{
		Success:  exitCode == 0,
		ExitCode: exitCode,
		Output:   stdout.String(),
		Stderr:   stderr.String(),
		Started:  started,
	}, nil
}

// ProvisionChromium 本地 Chromium 缺失时，把匹配版本的 Chromium 下载到 playwrightDir。
// 走本地 venv python -m playwright install chromium（优先）或 uvx 包装。需联网；离线返回 false。
func ProvisionChromium(cfg *BrowserExecConfig) bool {
	if cfg == nil {
		return false
	}
	pw := cfg.PlaywrightDir()
	if pw == "" {
		common.LogOf("BrowserExec").Error("[browser_exec] 自动下载失败：playwrightDir 为空")
		return false
	}
	var cmdArgs []string
	python := cfg.PythonCmd()
	if python != "" && fileExists(python) {
		cmdArgs = []string{python, "-m", "playwright", "install", "chromium"}
	} else {
		uvx := which("uvx")
		if uvx == "" {
			common.LogOf("BrowserExec").Error("[browser_exec] 自动下载失败：未找到 venv python 与 uvx")
			return false
		}
		cmdArgs = []string{uvx, "--with", "browser-use", "python", "-m", "playwright", "install", "chromium"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 240*time.Second)
	defer cancel()
	ecmd := exec.CommandContext(ctx, cmdArgs[0], cmdArgs[1:]...)
	subproc.NoConsole(ecmd)
	ecmd.WaitDelay = procDrainWait
	merged := environMap()
	merged["PLAYWRIGHT_BROWSERS_PATH"] = pw
	if _, ok := merged["ANONYMIZED_TELEMETRY"]; !ok {
		merged["ANONYMIZED_TELEMETRY"] = "false"
	}
	ecmd.Env = osEnviron(merged)
	// 下载进度**不许**接到本进程的 stdout/stderr 上：交付的 exe 是 GUI 子系统，双击起来时
	// 那两个句柄压根无效，把它们塞进 STARTUPINFO 会让 CreateProcess 直接失败
	// （"The handle is invalid."）—— 现场是「本地 Chromium 缺失」永远补不上，而日志里只剩
	// 一句「自动下载异常」。收进缓冲、失败时把尾巴记进日志：那里是这一族唯一的交代。
	var out strings.Builder
	ecmd.Stdout = &out
	ecmd.Stderr = &out
	common.LogOf("BrowserExec").Infof("[browser_exec] 本地 Chromium 缺失，开始自动下载到 %s ...", pw)
	if err := ecmd.Run(); err != nil {
		common.LogOf("BrowserExec").Errorf("[browser_exec] 自动下载异常: %v（下载器最后几行：%s）", err, tailLines(out.String(), 8))
		return false
	}
	return cfg.HasLocalChromium()
}

// ------------------------------------------------------------ PATH 发现

// which 在 PATH 中查找可执行文件（含 Windows 常见可执行扩展名）。
func which(name string) string {
	pathEnv := os.Getenv("PATH")
	if pathEnv == "" {
		pathEnv = os.Getenv("Path")
	}
	if pathEnv == "" {
		return ""
	}
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" {
			continue
		}
		p := filepath.Join(dir, name)
		if isExecutable(p) {
			return p
		}
		for _, ext := range []string{".exe", ".cmd", ".bat"} {
			pe := p + ext
			if isExecutable(pe) {
				return pe
			}
		}
	}
	return ""
}

func isExecutable(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// environMap 把 os.Environ 转为 map。
func environMap() map[string]string {
	m := make(map[string]string)
	for _, kv := range os.Environ() {
		if i := strings.IndexByte(kv, '='); i >= 0 {
			m[kv[:i]] = kv[i+1:]
		}
	}
	return m
}

// osEnviron 把 map 还原为 []string{ "K=V", ... }。
func osEnviron(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	return out
}

// tailLines 取 s 的最后 n 行（首尾空白先抹掉），供「子进程失败时把它自己说的话带进日志」用：
// 下载器那种输出前面几十行全是进度条，有用的只有末尾那一句。
func tailLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}
