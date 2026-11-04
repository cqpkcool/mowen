package applypilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/subproc"
)

// BrowserEngine Playwright 自动投递引擎接口。
//
// 对齐三项目的浏览器投递范式：
//
//	· ApplyPilot：launch_chrome() + Playwright MCP（claude --mcp-config，CDP 驱动）
//	· AutoApply：AgentFormFiller 持有 Playwright page，确定性填充后 submit
//	· career-ops：scan-dayforce.mjs 用 Playwright 绕过 403
//
// 接口化使「无浏览器」即可测试（StubBrowser / UnavailableBrowser）；生产由 PlaywrightDriver 经 node 驱动真实浏览器。
//
// 只留选择器一条填表通道：按字段名兜底（`[name=x],[id=x]`）那一份在任何一家主流 ATS 上都填不进去
// （见 autopilot.deliver 的注释），留着等于给「一格没填、按钮照点」留了第二条腿。
type BrowserEngine interface {
	Open(ctx context.Context, url string) error
	// FillSelector 按 CSS 选择器填一格（站点表单计划用）。逗号分隔的选择器列表同样可用，
	// 用来兼容一家 ATS 的多种命名；这一格找不到即整趟投递失败——计划给出的选择器是必需项。
	FillSelector(ctx context.Context, selector, value string) error
	UploadFile(ctx context.Context, selector, path string) error
	// SubmitPlan 按站点计划提交：submitSelector 为空用默认提交按钮；
	// successMarks 是 `|` 分隔的成功确认文案（任一命中才算提交成功，空 = 不校验）。
	SubmitPlan(ctx context.Context, submitSelector, successMarks string) error
	Close() error
}

// ErrBrowserUnavailable 浏览器引擎未装配：投递必须诚实失败并转人工，绝不假装成功。
var ErrBrowserUnavailable = errors.New("自动投递浏览器引擎未装配（需启用 Playwright 驱动）")

// StubBrowser 无副作用的桩（单测 / 演示用；生产装配请用 UnavailableBrowser，避免「假投递成功」）。
type StubBrowser struct{}

func (StubBrowser) Open(context.Context, string) error                 { return nil }
func (StubBrowser) FillSelector(context.Context, string, string) error { return nil }
func (StubBrowser) UploadFile(context.Context, string, string) error   { return nil }
func (StubBrowser) SubmitPlan(context.Context, string, string) error   { return nil }
func (StubBrowser) Close() error                                       { return nil }

// UnavailableBrowser 生产默认：任何动作都返回 ErrBrowserUnavailable，让 AutoPilot 如实转 needs_human。
type UnavailableBrowser struct{}

func (UnavailableBrowser) Open(context.Context, string) error { return ErrBrowserUnavailable }
func (UnavailableBrowser) FillSelector(context.Context, string, string) error {
	return ErrBrowserUnavailable
}
func (UnavailableBrowser) UploadFile(context.Context, string, string) error {
	return ErrBrowserUnavailable
}
func (UnavailableBrowser) SubmitPlan(context.Context, string, string) error {
	return ErrBrowserUnavailable
}
func (UnavailableBrowser) Close() error { return nil }

// RunnerFunc 真实的命令执行器（默认 exec.CommandContext；测试可替换为桩）。
type RunnerFunc func(ctx context.Context, name string, args ...string) ([]byte, error)

// playwrightDrainWait 是 node 进程已退出、但孙进程还握着输出管道时的收尾上限。
//
// 没有它，CommandContext 到点只 Kill 直接子进程，Wait/CombinedOutput 可能永远不返回
// （Playwright 起的浏览器 helper 会继承管道）；投递调用方手里的超时那句话说不出，
// 审核队列那条记录会一直停在「投递中」。3 秒与 git/ffmpeg 两族同档。
var playwrightDrainWait = 3 * time.Second

// PlaywrightDriver 经 node + Playwright 驱动真实浏览器。
//
// 一次投递 = Open → FillSelector/UploadFile… → SubmitPlan。动作先累积，SubmitPlan 时**只启动一次浏览器**
// 并把 goto/fill/setInputFiles/click 串成同一段脚本（旧实现每个动作各起一个进程，等于四个独立浏览器，
// 填好的表单在提交前早已丢失）。
type PlaywrightDriver struct {
	Node      string // node 可执行文件路径（空 → "node"）
	ScriptDir string // 临时脚本目录（空 → common.TempRoot()，未绑定回落系统临时目录）
	runner    RunnerFunc

	mu         sync.Mutex
	url        string
	actions    []map[string]any
	lastScript string // 最近一次构造的脚本（测试可见）
}

// NewPlaywrightDriver 以真实 exec 构造。
func NewPlaywrightDriver() *PlaywrightDriver {
	return &PlaywrightDriver{
		Node:      "node",
		ScriptDir: common.TempRoot(),
		runner: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			cmd := exec.CommandContext(ctx, name, args...)
			// 桌面壳（Wails，无控制台）下 node 一起来就会闪一枚黑窗：这一族的 spawn 必须挂 NoConsole。
			subproc.NoConsole(cmd)
			cmd.WaitDelay = playwrightDrainWait
			return cmd.CombinedOutput()
		},
	}
}

// WithRunner 注入命令执行器（测试用）。
func (d *PlaywrightDriver) WithRunner(r RunnerFunc) *PlaywrightDriver {
	d.runner = r
	return d
}

// Open 开始一次投递会话：记录目标 URL，并清空上一轮残留动作。
func (d *PlaywrightDriver) Open(_ context.Context, url string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.url = url
	d.actions = nil
	return nil
}

// FillSelector 追加一次按选择器的填表动作；该格找不到时整次投递失败（选择器是站点计划的必需项）。
func (d *PlaywrightDriver) FillSelector(_ context.Context, selector, value string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.actions = append(d.actions, map[string]any{"kind": "fill", "selector": selector, "value": value})
	return nil
}

// UploadFile 追加一次上传动作（按选择器）。
func (d *PlaywrightDriver) UploadFile(_ context.Context, selector, path string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.actions = append(d.actions, map[string]any{"kind": "upload", "selector": selector, "path": path})
	return nil
}

// SubmitPlan 按站点计划提交，并把成功确认文案一起交给脚本做校验：
// 点击之后页面若没有命中任一文案，脚本以非零退出——该次投递转 needs_human，
// 而不是把「按钮点到了」当成「申请交上去了」。
func (d *PlaywrightDriver) SubmitPlan(ctx context.Context, submitSelector, successMarks string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	spec := map[string]any{"url": d.url, "actions": d.actions}
	if submitSelector != "" {
		spec["submit"] = submitSelector
	}
	if successMarks != "" {
		spec["success"] = successMarks
	}
	b, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	d.lastScript = playwrightScript(b)
	runErr := d.exec(ctx, d.lastScript)
	d.url = ""
	d.actions = nil
	return runErr
}

// Close 放弃当前会话（不执行）；下一次 Open 重新开始。
func (d *PlaywrightDriver) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.url = ""
	d.actions = nil
	return nil
}

// LastScript 返回最近一次构造的脚本（测试可见性）。
func (d *PlaywrightDriver) LastScript() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.lastScript
}

// exec 把脚本落临时文件并执行一次（脚本内容同时留在 lastScript 供测试断言）。
func (d *PlaywrightDriver) exec(ctx context.Context, script string) error {
	if d.runner == nil {
		return errors.New("playwright 驱动缺少命令执行器")
	}
	node := d.Node
	if node == "" {
		node = "node"
	}
	dir := d.ScriptDir
	if dir == "" {
		dir = common.TempRoot()
	}
	// 暂存根可能被夹具或手工清理整棵收走：建不出目录不是这一趟投递的错，但不先确保就只剩一句
	// 「写临时脚本失败」，所以与 common.MkdirTemp 同一手，先补一次 EnsureDir。
	if err := common.EnsureDir(dir); err != nil {
		return err
	}
	tmp := filepath.Join(dir, "applypilot_"+hashSpec([]byte(script))+".js")
	if err := os.WriteFile(tmp, []byte(script), 0o600); err != nil {
		return err
	}
	defer os.Remove(tmp)
	out, err := d.runner(ctx, node, tmp)
	if err == nil {
		return nil
	}
	// 脚本把精确病因写在 console.error（「找不到表单字段：#first_name」「提交后未检测到成功确认（可能被验证码或必填项拦下）」），
	// 而非零退出交给 Go 的只有 exit status 1。丢掉那份输出 = 三种完全不同的故障（选择器改版、被验证码拦下、node 没装）
	// 在审核队列里读起来同一句，口径②要的「点名原因」停在 node 的 stdout 里没走出来。
	return withNodeOutput(err, out)
}

// withNodeOutput 把命令输出的尾部（脚本那句病因，它总是打在最后）并进错误。
//
// 只留尾部、且按 rune 截：Playwright 的 dump 能到几百 KB，整份塞进库里那条备注会把界面那一行撑坏；
// 按字节切会把中文截成半个字（备注里出现乱码比少几个字更糟）。空白压成一格是因为备注是单行文本。
func withNodeOutput(err error, out []byte) error {
	tail := strings.Join(strings.Fields(string(out)), " ")
	if tail == "" {
		return err
	}
	r := []rune(tail)
	if len(r) > nodeErrTailRunes {
		tail = "…" + string(r[len(r)-nodeErrTailRunes:])
	}
	return fmt.Errorf("%w：%s", err, tail)
}

// nodeErrTailRunes 是并进错误的那句输出的上限（与 filesnap.briefOut 同一档，够装下一整句 console.error）。
const nodeErrTailRunes = 200

// playwrightScript 生成单会话脚本：launch 一次 → goto → 逐条动作 → click 提交 → 校验成功文案 → close。
//
// 三条硬口径：
//   - 填表 / 上传找不到控件就抛错（站点计划给出的选择器是必需项，静默跳过等于漏填后照交）；
//   - 提交按钮找不到同样抛错，不拿「页面上恰好有别的 submit」蒙混；
//   - 配了成功文案就必须在提交后的页面里命中一条，否则以非零退出——「按钮点到了」不是投递成功。
//
// 引擎来源与浏览器本体（两条都得由脚本自己认，缺一枚就永远投不出去）：
//   - require 先认 playwright（自带下载的浏览器），再认 playwright-core（只有引擎、浏览器用机器上已有的）。
//     只认前者的那份装配在「装了 core 没装全」的环境里每次投递都只回一句 Cannot find module 'playwright'，
//     而那台机器其实完全能投；两档都认不出时脚本自己点名该装哪个，不留在 node 的栈里。
//   - MOWEN_CHROME 给出可执行文件路径时按它启动（与 e2e 那套 harness 同一个变量名）。playwright 自带的那枚
//     浏览器版本钉死，装不上它就该用系统 Chrome，而不是让用户去猜哪一枚浏览器没下载。
func playwrightScript(spec []byte) string {
	return "const s=" + string(spec) + ";" +
		"const pw=(function(){try{return require('playwright')}" +
		"catch(e){try{return require('playwright-core')}" +
		"catch(e2){console.error('投递引擎没装：装 playwright 或 playwright-core 任一（npm i playwright-core），" +
		"或把 node_modules 指到装有它们的那一份（NODE_PATH）。node 报的是 '+e2.message);process.exit(1)}}})();" +
		"const opt={headless:true};" +
		"if(process.env.MOWEN_CHROME)opt.executablePath=process.env.MOWEN_CHROME;" +
		"pw.chromium.launch(opt).then(async b=>{try{const p=await b.newPage();" +
		"if(s.url)await p.goto(s.url,{waitUntil:'domcontentloaded'});" +
		"for(const a of (s.actions||[])){if(a.kind==='fill'){const loc=p.locator(a.selector).first();if(!(await loc.count()))throw new Error('找不到表单字段：'+a.selector);await loc.fill(a.value);}" +
		"else if(a.kind==='upload'){const loc=p.locator(a.selector||'input[type=file]').first();if(!(await loc.count()))throw new Error('找不到上传控件：'+(a.selector||'input[type=file]'));await loc.setInputFiles(a.path);}}" +
		"const btnSel=s.submit||'button[type=submit],input[type=submit]';" +
		"if(!(await p.locator(btnSel).first().count()))throw new Error('找不到提交按钮：'+btnSel);" +
		"await p.click(btnSel);" +
		"await p.waitForLoadState('networkidle',{timeout:15000}).catch(()=>{});" +
		"const marks=(s.success||'').split('|').filter(Boolean);" +
		"if(marks.length){const body=((await p.innerText('body').catch(()=>''))||'').toLowerCase();" +
		"if(!marks.some(m=>body.indexOf(m.toLowerCase())>=0))throw new Error('提交后未检测到成功确认（可能被验证码或必填项拦下）');}" +
		"}finally{await b.close();}})" +
		".catch(e=>{console.error(e&&e.message||e);process.exit(1)});"
}

// hashSpec 小工具：把 spec 散成文件名片段（避免同目录脚本撞名）。
func hashSpec(b []byte) string {
	var h uint32 = 2166136261
	for _, c := range b {
		h ^= uint32(c)
		h *= 16777619
	}
	return itoa(int(h))
}

func itoa(n int) string {
	if n < 0 {
		n = -n
	}
	if n == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
