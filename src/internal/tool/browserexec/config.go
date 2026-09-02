// Package browserexec 实现 browser_exec 工具：把一段 Python 代码经 stdin 喂给浏览器运行时执行，
// 由运行时内预导入的助手驱动真实浏览器（导航 / 交互 / 截图）。
//
// 这是 Hermes Agent「Browser Use CLI 3.0」模式的移植：模型只拿到这一个浏览器工具，
// 通过一段 Python 代码（print() 取回数据）完成自动化，而非一组细粒度 browser_* 工具。
package browserexec

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// 后端模式常量（对齐 BrowserExecConfig）。
const (
	BackendAuto      = "auto"        // 默认，CLI 可用即启用
	BackendUse       = "browser-use" // 强制启用
	BackendOff       = "off"         // 禁用
	defaultTimeoutS  = 300
	minTimeoutS      = 5
	maxTimeoutS      = 1800
)

// BrowserExecConfig browser_exec 的运行期配置。
//
// 配置来源（优先级从高到低）：环境变量（含 mowen.browser.* 与 BROWSER_* 两种键名）/ 内置默认值。
// 刻意不依赖 ConfigService，避免把浏览器逻辑与全局配置强耦合。
type BrowserExecConfig struct {
	backend         string
	cdpURL          string
	defaultTimeout  int
	playwrightDir   string
	pythonCmd       string
	harnessPath     string
}

// NewBrowserExecConfig 从环境变量构造配置。
func NewBrowserExecConfig() *BrowserExecConfig {
	cwd, err := os.Getwd()
	if err != nil || cwd == "" {
		cwd = "."
	}
	pw := propOrEnv("mowen.browser.playwright.dir", "MOWEN_PLAYWRIGHT_DIR",
		filepath.Join(cwd, ".mowen", "Playwright"))
	python := propOrEnv("mowen.browser.python", "MOWEN_BROWSER_PYTHON",
		filepath.Join(pw, "venv", "Scripts", "python.exe"))
	harness := propOrEnv("mowen.browser.harness", "MOWEN_BROWSER_HARNESS",
		filepath.Join(pw, "mowen_browser_harness.py"))
	t := parseIntSafe(propOrEnv("mowen.browser.timeout", "BROWSER_TIMEOUT", strconv.Itoa(defaultTimeoutS)), defaultTimeoutS)
	return &BrowserExecConfig{
		backend:        propOrEnv("mowen.browser.backend", "BROWSER_BACKEND", BackendAuto),
		cdpURL:         propOrEnv("mowen.browser.cdp.url", "BROWSER_CDP_URL", ""),
		defaultTimeout: clamp(t, minTimeoutS, maxTimeoutS),
		playwrightDir:  pw,
		pythonCmd:      python,
		harnessPath:    harness,
	}
}

// Backend 后端模式。
func (c *BrowserExecConfig) Backend() string { return c.backend }

// CdpURL 显式 CDP 地址（可空）。
func (c *BrowserExecConfig) CdpURL() string { return c.cdpURL }

// DefaultTimeoutS 默认超时秒数。
func (c *BrowserExecConfig) DefaultTimeoutS() int { return c.defaultTimeout }

// MaxTimeoutS 最大超时秒数。
func (c *BrowserExecConfig) MaxTimeoutS() int { return maxTimeoutS }

// MinTimeoutS 最小超时秒数。
func (c *BrowserExecConfig) MinTimeoutS() int { return minTimeoutS }

// PlaywrightDir 本地 Chromium 目录绝对路径。
func (c *BrowserExecConfig) PlaywrightDir() string { return c.playwrightDir }

// PythonCmd 本地自包含 Python 解释器（venv 内 python.exe）。
func (c *BrowserExecConfig) PythonCmd() string { return c.pythonCmd }

// HarnessPath 本地自包含驱动脚本（mowen_browser_harness.py）。
func (c *BrowserExecConfig) HarnessPath() string { return c.harnessPath }

// HasLocalHarness 本地自包含 harness 是否齐备（python + harness 脚本均存在）。
func (c *BrowserExecConfig) HasLocalHarness() bool {
	if strings.TrimSpace(c.pythonCmd) == "" || strings.TrimSpace(c.harnessPath) == "" {
		return false
	}
	return fileExists(c.pythonCmd) && fileExists(c.harnessPath)
}

// HasLocalChromium 本地目录是否已存在可用的 Chromium。
func (c *BrowserExecConfig) HasLocalChromium() bool {
	entries, err := os.ReadDir(c.playwrightDir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		n := e.Name()
		if strings.HasPrefix(n, "chromium-") || strings.HasPrefix(n, "chromium_headless_shell-") {
			return true
		}
	}
	return false
}

// Enabled 该模式是否应启用（后端未关闭）。
func (c *BrowserExecConfig) Enabled() bool {
	return !strings.EqualFold(c.backend, BackendOff)
}

// Forced 是否强制启用（backend=browser-use）。
func (c *BrowserExecConfig) Forced() bool {
	return strings.EqualFold(c.backend, BackendUse)
}

// ClampTimeout 把模型请求的超时夹取到合法区间。
func (c *BrowserExecConfig) ClampTimeout(requested int) int {
	if requested <= 0 {
		return c.defaultTimeout
	}
	return clamp(requested, minTimeoutS, maxTimeoutS)
}

// ------------------------------------------------------------ 内部

func propOrEnv(prop, env, def string) string {
	if v := strings.TrimSpace(os.Getenv(prop)); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv(env)); v != "" {
		return v
	}
	return def
}

func parseIntSafe(s string, def int) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return def
	}
	return n
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}
