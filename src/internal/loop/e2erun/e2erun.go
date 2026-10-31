// Package e2erun 提供「脚本化 E2E 验证循环」的确定性执行层。
//
// 设计动机（见 docs/e2e-test-node.md §「能力审计」）：E2E 的判据必须是「确定性执行结果」，
// 而非模型自述的结论。本包把「浏览器启动 / 页面错误采集 / 截图 / 结果结构化」全部交给外部
// Node 脚本（resources/mowen_e2e_runner.js，经 go:embed 随二进制发布），Go 侧只负责：
//
//  1. ProbeEnv：探测本机是否具备浏览器运行时（node + Chrome + playwright-core）；
//  2. ServeDir：为静态产出（HTML）起一个 127.0.0.1 临时静态服务，拿到 baseURL；
//  3. RunSpec：把模型写出的 spec 脚本交给 runner 执行，解析出结构化结果（passed/failed/consoleErrors…）；
//
// 这样同一份 spec 任何人跑都得到同一份结果；模型只负责「写测试 + 修 bug」，测试资产落盘可进 CI。
package e2erun

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/subproc"
)

//go:embed resources/mowen_e2e_runner.js
var runnerJS []byte

var (
	runnerOnce sync.Once
	runnerPath string
	runnerErr  error

	// dataRoot 是 E2E spec 的持久化基目录（应为 config.RootDir()，默认 ./mowen）。
	// 由 server 启动时 SetDataRoot 设定一次；未设定时 SpecDir 回落系统临时目录，
	// 避免测试 / 独立场景在未初始化数据根时于工作区创建 .mowen 目录。
	dataRoot     string
	dataRootSet  bool
	dataRootOnce sync.Once
)

// SetDataRoot 设定 E2E spec / 结果 / 截图的持久化基目录（应传 config.RootDir()）。
// 设定后 SpecDir = <dataRoot>/mowen-e2e/<runID>，使 E2E 测试资产落在项目数据根内、
// 与产出同生命周期、可被排查与归档；未设定则回落 common.TempRoot()（绑定过＝数据根 temp，
// 否则系统临时目录），不污染工作区。
func SetDataRoot(dir string) {
	dataRootOnce.Do(func() {
		dataRoot = dir
		dataRootSet = true
	})
}

// ensureRunner 把内嵌的 runner 脚本惰性落盘一次，返回其路径。runner 以 CommonJS 方式
// 被 node 执行，因此需要先物化成 .js 文件（go:embed 的字节无法直接当可执行脚本传参）。
func ensureRunner() (string, error) {
	runnerOnce.Do(func() {
		dir, err := common.MkdirTemp("mowen-e2e-runner-")
		if err != nil {
			runnerErr = err
			return
		}
		p := filepath.Join(dir, "mowen_e2e_runner.js")
		if err := os.WriteFile(p, runnerJS, 0o644); err != nil {
			runnerErr = err
			return
		}
		runnerPath = p
	})
	return runnerPath, runnerErr
}

// EnvReport 浏览器运行时探测结果：OK=false 时必须显式 skipped（不可伪装通过）。
type EnvReport struct {
	OK            bool   `json:"ok"`
	NodePath      string `json:"nodePath"`
	ChromePath    string `json:"chromePath"`
	PlaywrightMod string `json:"playwrightMod"`
	Reason        string `json:"reason"`
}

// ProbeEnv 探测本机是否具备脚本化 E2E 所需的三件套：node 解释器、Chrome 可执行文件、
// playwright-core 模块。任一缺失 → OK=false 并附带原因。绝不硬编码单一路径，按候选顺序探测。
func ProbeEnv() EnvReport {
	r := EnvReport{}
	node := resolveNode()
	if node == "" {
		r.Reason = "未找到 node 解释器（PATH / MOWEN_NODE / 托管 node 目录均不存在）"
		return r
	}
	r.NodePath = node
	chrome := resolveChrome()
	if chrome == "" {
		r.Reason = "未找到 Chrome 可执行文件（可设 MOWEN_CHROME 指定其绝对路径）"
		return r
	}
	r.ChromePath = chrome
	pw := resolvePlaywright()
	if pw == "" {
		r.Reason = "未找到 playwright-core 模块（可设 MOWEN_PLAYWRIGHT_MODULE 指定其目录）"
		return r
	}
	r.PlaywrightMod = pw
	r.OK = true
	return r
}

func resolveNode() string {
	if v := os.Getenv("MOWEN_NODE"); v != "" {
		if _, err := os.Stat(v); err == nil {
			return v
		}
	}
	if p, err := exec.LookPath("node"); err == nil {
		return p
	}
	// 托管 node：~/.workbuddy/binaries/node/versions/<ver>/node.exe
	if home, err := os.UserHomeDir(); err == nil {
		base := filepath.Join(home, ".workbuddy", "binaries", "node", "versions")
		if ents, err := os.ReadDir(base); err == nil {
			for _, e := range ents {
				if !e.IsDir() {
					continue
				}
				cand := filepath.Join(base, e.Name(), "node.exe")
				if _, err := os.Stat(cand); err == nil {
					return cand
				}
			}
		}
	}
	return ""
}

func resolveChrome() string {
	cands := []string{
		os.Getenv("MOWEN_CHROME"),
		os.Getenv("CHROME_PATH"),
		`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(os.Getenv("PROGRAMFILES"), "Google", "Chrome", "Application", "chrome.exe"),
		"/usr/bin/google-chrome",
		"/usr/bin/google-chrome-stable",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
	}
	for _, c := range cands {
		if c == "" {
			continue
		}
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}

func resolvePlaywright() string {
	cands := []string{os.Getenv("MOWEN_PLAYWRIGHT_MODULE")}
	if np := os.Getenv("NODE_PATH"); np != "" {
		for _, p := range filepath.SplitList(np) {
			if p != "" {
				cands = append(cands, filepath.Join(p, "playwright-core"))
			}
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		cands = append(cands, filepath.Join(home, ".workbuddy", "binaries", "node", "workspace", "node_modules", "playwright-core"))
	}
	for _, c := range cands {
		if c == "" {
			continue
		}
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}

// Failure 单条断言失败记录。
type Failure struct {
	Name  string `json:"name"`
	Error string `json:"error"`
	Stack string `json:"stack"`
}

// RunResult runner 产出的结构化测试结果（字段与 mowen_e2e_runner.js 输出对齐）。
// OK=false 表示「运行器自身出错」（浏览器起不来 / spec 语法错），与「断言失败」（Failed>0）严格区分。
type RunResult struct {
	OK            bool      `json:"ok"`
	Passed        int       `json:"passed"`
	Failed        int       `json:"failed"`
	Total         int       `json:"total"`
	Failures      []Failure `json:"failures"`
	ConsoleErrors []string  `json:"consoleErrors"`
	PageErrors    []string  `json:"pageErrors"`
	Screenshot    string    `json:"screenshot"`
	Error         string    `json:"error"`
}

// RunSpecRequest 执行一次 spec 的请求参数。
type RunSpecRequest struct {
	SpecPath  string // spec 脚本绝对路径（CommonJS 模块）
	BaseURL   string // 待测页面 baseURL（静态服务地址；为空则 spec 自行 goto file:// 或远程地址）
	Env       EnvReport
	TimeoutMs int // <=0 时回落 DefaultSpecTimeoutMs
	// ScreenshotPath 失败时截图落盘路径（可选）
	ScreenshotPath string
}

// DefaultSpecTimeoutMs 单次 spec 执行的默认上限（毫秒）。
// 可被 e2e 节点的 WorkConfigJSON.timeoutMs 覆盖（见 loop/nodes/e2e.go 的 e2eSpecTimeoutMs）：
// 断言多、页面重的被测产物需要更长的跑测时间，写死的 120s 会让复杂 spec 永远跑不完并被当成跳过。
const DefaultSpecTimeoutMs = 120000

// runnerGraceMs Go 侧强杀相对 runner 自身 --timeout 的额外宽限（毫秒）：
// 留给 runner 按自己的超时正常收尾（关浏览器、写结果 JSON），只有真卡死才被强杀。
const runnerGraceMs = 15000

// RunSpec 执行 spec 脚本并把结果结构化返回。
//   - spec 文件不存在 → 返回 (nil, error)，调用方应据此判为「未产出可测 spec」；
//   - runner 自身报错（浏览器起不来 / spec 语法错）→ 返回 OK=false 的 RunResult（非 nil），
//     与「断言失败」严格区分——调用方不应把基础设施错误当成测试失败。
func RunSpec(req RunSpecRequest) (*RunResult, error) {
	rp, err := ensureRunner()
	if err != nil {
		return nil, fmt.Errorf("e2e runner 未就绪: %w", err)
	}
	if req.SpecPath == "" {
		return nil, fmt.Errorf("spec 路径为空")
	}
	if _, err := os.Stat(req.SpecPath); err != nil {
		return nil, fmt.Errorf("spec 文件不存在: %w", err)
	}
	timeout := req.TimeoutMs
	if timeout <= 0 {
		timeout = DefaultSpecTimeoutMs
	}
	outPath := req.SpecPath + ".result.json"

	args := []string{rp, "--spec", req.SpecPath, "--out", outPath}
	if req.BaseURL != "" {
		args = append(args, "--base-url", req.BaseURL)
	}
	if req.Env.ChromePath != "" {
		args = append(args, "--chrome", req.Env.ChromePath)
	}
	if req.Env.PlaywrightMod != "" {
		args = append(args, "--pw", req.Env.PlaywrightMod)
	}
	if req.ScreenshotPath != "" {
		args = append(args, "--screenshot", req.ScreenshotPath)
	}
	args = append(args, "--timeout", fmt.Sprintf("%d", timeout))

	// 让 runner 内的 require('playwright-core') 能解析：NODE_PATH 指向 playwright-core 的父目录（node_modules）。
	var env []string
	if req.Env.PlaywrightMod != "" {
		env = append(os.Environ(), "NODE_PATH="+filepath.Dir(req.Env.PlaywrightMod))
	}

	timedOut, stderr := runBounded(req.Env.NodePath, args, env, timeout, runnerGraceMs)

	data, rerr := os.ReadFile(outPath)
	if rerr != nil {
		if timedOut {
			return &RunResult{OK: false, Error: fmt.Sprintf("spec 执行超过 %dms 已被强制终止（未产出结果文件）", timeout)}, nil
		}
		return &RunResult{OK: false, Error: "无法读取 runner 结果: " + rerr.Error() + "; stderr=" + firstLines(stderr, 3)}, nil
	}
	var r RunResult
	if err := json.Unmarshal(data, &r); err != nil {
		return &RunResult{OK: false, Error: "runner 结果解析失败: " + err.Error() + "; stderr=" + firstLines(stderr, 3)}, nil
	}
	return &r, nil
}

// runBounded 启动 runner 子进程，并保证至多 timeoutMs+graceMs 后必定返回（timedOut 标识是否被强杀）。
//
// 超时必须由 Go 侧强制生效，不能只把 --timeout 托付给子进程：runner 若卡死在原生调用 / 泄漏的浏览器里
// 就再也不会退出，而 agent loop 引擎只在**节点之间**检查取消与上限（见 loop/services.mustAbort），
// 一个卡住的 e2e 子进程会把整轮长任务永久钉死在这个节点上。
// CommandContext 到点默认 Kill 掉进程；WaitDelay 再兜住「进程已被杀、但 stderr 管道仍被它继承出去的
// 浏览器进程握着」导致 cmd.Wait 悬挂的情况。graceMs 留给 runner 按自身 --timeout 正常收尾
// （关浏览器 + 把结果 JSON 落盘），使强杀只用于真卡死，不误伤正常收尾。
func runBounded(nodePath string, args, env []string, timeoutMs, graceMs int) (timedOut bool, stderr string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs+graceMs)*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, nodePath, args...)
	subproc.NoConsole(cmd)
	if len(env) > 0 {
		cmd.Env = env
	}
	var sb strings.Builder
	cmd.Stderr = &sb
	cmd.WaitDelay = time.Duration(graceMs) * time.Millisecond
	// runner 自身异常（非 0 退出）时仍会把 JSON 写到 outPath / stdout，这里不把退出码当失败。
	_ = cmd.Run()
	return ctx.Err() == context.DeadlineExceeded, sb.String()
}

// ServeDir 在 127.0.0.1 临时端口起一个静态文件服务，根目录为 root，返回 baseURL 与停止函数。
// 用于让 spec 经 http 加载相对资源（css/js/图片），比 file:// 更贴近真实部署。
func ServeDir(root string) (baseURL string, stop func(), err error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	srv := &http.Server{Handler: http.FileServer(http.Dir(root))}
	go func() { _ = srv.Serve(ln) }()
	port := ln.Addr().(*net.TCPAddr).Port
	baseURL = fmt.Sprintf("http://127.0.0.1:%d/", port)
	stop = func() {
		// 注意：此处 root 是用户的真实产出目录（prepareArtifacts 传入的 HTML 所在目录），
		// 只可关闭静态服务与监听，绝不可 os.RemoveAll(root) —— 否则 E2E 结束时会把用户产出删掉。
		_ = srv.Close()
		_ = ln.Close()
	}
	return baseURL, stop, nil
}

func firstLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, "\n")
}

// SpecDir 返回某次运行的 spec 暂存目录（按 runID 隔离，重跑覆盖写）。
// 基目录优先级：SetDataRoot 已设定 → <dataRoot>/mowen-e2e/<runID>（落在项目数据根内，
// 例：./.mowen/mowen-e2e/<runID>）；未设定 → <common.TempRoot>/mowen-e2e/<runID>（测试 / 独立场景；
// 进程绑定过暂存中枢时这也是一条数据根内的路，2026-10-27）。
func SpecDir(runID string) (string, error) {
	var base string
	if dataRootSet && dataRoot != "" {
		base = filepath.Join(dataRoot, "mowen-e2e", sanitize(runID))
	} else {
		base = filepath.Join(common.TempRoot(), "mowen-e2e", sanitize(runID))
	}
	if err := os.MkdirAll(base, 0o755); err != nil {
		return "", err
	}
	return base, nil
}

// SpecPath 返回某次运行使用的 spec 绝对路径（模型被要求把 spec 写入此路径）。
func SpecPath(runID string) (string, error) {
	dir, err := SpecDir(runID)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "e2e.spec.js"), nil
}

func sanitize(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	if b.Len() == 0 {
		return "run"
	}
	return b.String()
}
