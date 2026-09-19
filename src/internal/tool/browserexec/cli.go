package browserexec

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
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
	merged := environMap()
	merged["PLAYWRIGHT_BROWSERS_PATH"] = pw
	if _, ok := merged["ANONYMIZED_TELEMETRY"]; !ok {
		merged["ANONYMIZED_TELEMETRY"] = "false"
	}
	ecmd.Env = osEnviron(merged)
	ecmd.Stdout = os.Stdout
	ecmd.Stderr = os.Stderr
	common.LogOf("BrowserExec").Infof("[browser_exec] 本地 Chromium 缺失，开始自动下载到 %s ...", pw)
	if err := ecmd.Run(); err != nil {
		common.LogOf("BrowserExec").Errorf("[browser_exec] 自动下载异常: %v", err)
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
