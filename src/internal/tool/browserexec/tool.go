package browserexec

import (
	"errors"
	"regexp"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// sessionRe 命名会话名格式校验。
var sessionRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// CLIExists 是否有可用运行时（供 ToolFactory 注册门控使用）。
func CLIExists() bool {
	return Find(NewBrowserExecConfig()) != nil
}

// BrowserExecTool 浏览器自动化工具：把 Python 代码经 stdin 喂给浏览器运行时执行。
type BrowserExecTool struct {
	*services.BaseTool
	cfg *BrowserExecConfig
}

// NewBrowserExecTool 构造（使用默认环境变量配置）。
func NewBrowserExecTool() *BrowserExecTool {
	cfg := NewBrowserExecConfig()
	return &BrowserExecTool{
		BaseTool: services.NewBaseTool("browser_exec",
			"执行一段 Python 代码来驱动真实浏览器（导航、点击、填表、执行 JS、截图等）。"+
				"代码逐字经 stdin 传给运行时，其预导入了 new_tab / goto_url / page_info / js / fill_input /"+
				"capture_screenshot / cdp 等助手；用 print() 取回文本数据。"+
				"优先使用项目自包含的本地 harness（.mowen/Playwright 下的 venv python + mowen_browser_harness.py，"+
				"直接驱动本地 Chromium，不依赖 browser-use / uvx / 网络）；缺失时回退 browser-use CLI。"+
				"工作目录跨调用保留（但 Python 变量不保留）；长任务应拆分多次、把中间结果追加到工作区文件。"+
				"首行以 # 注释可作为步骤说明。"+
				"何时用：需要真实浏览器访问网页、抓取页面内容、自动化交互、保存截图等场景。",
			true, "browser",
			services.Schema(services.Obj(
				"code", services.Str("要执行的 Python 代码（逐字传给浏览器运行时，用 print() 取回数据）。首行 # 注释作为步骤说明。"),
				"session", services.Str("命名浏览器会话（设置 BU_NAME）；省略则用默认本地会话/后端。"),
				"timeout_s", services.Num("执行超时秒数，默认 300，最大 1800"),
			), "code")),
		cfg: cfg,
	}
}

// IsAvailable 是否应注册该工具：backend 未关闭，且（强制模式或 CLI 可用）。
func (t *BrowserExecTool) IsAvailable() bool {
	if !t.cfg.Enabled() {
		return false
	}
	return t.cfg.Forced() || CLIExists()
}

// Execute 执行浏览器代码。
func (t *BrowserExecTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	code := args.Str("code")
	if code == "" {
		return "", errors.New("code 不能为空")
	}

	// 1. URL 安全扫描（exec 前静态拦截）
	if bad := FirstBlocked(code); bad != "" {
		return "", errors.New("代码包含被拦截的 URL（安全策略拒绝）: " + bad)
	}

	// 2. 运行时发现（优先本地自包含 harness，缺失回退 browser-use / uvx）
	cmd := Find(t.cfg)
	if cmd == nil {
		return "", errors.New("未找到可用的浏览器运行时。请确认：\n" +
			"  本地自包含环境：.mowen/Playwright/venv/Scripts/python.exe 与 mowen_browser_harness.py 存在；\n" +
			"  或安装其一：pip install browser-use / uvx browser-use（uv 或 hermes/bin 在 PATH）。")
	}

	// 3. 组装环境
	env := make(map[string]string)
	session := args.Str("session")
	if session != "" && sessionRe.MatchString(session) {
		env["BU_NAME"] = session
	} else {
		if cdp := ResolveBackendCDP(t.cfg, env); cdp != "" {
			env["BU_CDP_URL"] = cdp
		}
	}
	ws := ctx.WorkingDir()
	env["BH_AGENT_WORKSPACE"] = ws

	// 4. 超时夹取
	timeout := t.cfg.ClampTimeout(args.IntOr("timeout_s", t.cfg.DefaultTimeoutS()))

	// 5. 执行（本地 Chromium 缺失或版本不匹配时，尝试自动下载后重试一次）
	r, err := Exec(cmd, code, timeout, t.cfg, env, func() bool { return ctx.Cancelled() })
	if err != nil {
		browserMissing := !t.cfg.HasLocalChromium()
		if browserMissing && ProvisionChromium(t.cfg) {
			r, err = Exec(cmd, code, timeout, t.cfg, env, func() bool { return ctx.Cancelled() })
		}
		if err != nil {
			return "", err
		}
	}

	// 6. 截图发现
	shot := FindScreenshot(r.Output, r.Started)

	// 7. 组装回给模型的文本（JSON，便于解析）
	out := jsonx.NewObject()
	out.Put("success", r.Success)
	out.Put("exit_code", r.ExitCode)
	out.Put("output", r.Output)
	out.Put("workspace", ws)
	if session != "" {
		out.Put("session", session)
	}
	if r.Stderr != "" {
		if len(r.Stderr) > 4000 {
			out.Put("stderr", r.Stderr[:4000])
		} else {
			out.Put("stderr", r.Stderr)
		}
	}
	if shot != "" {
		out.Put("screenshot_path", shot)
	}
	return out.JSON(), nil
}
