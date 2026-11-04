package web

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// 第 18 轮 Q-5：把「确定性回放」的那一步落到真浏览器上。
//
// 这一格为什么住在装配层而不是 applypilot 里：
//   - 全局 ToolRegistry 与「哪个员工的工作目录」都只在这一层才有（见 Deps.Ext.Tools 与
//     resolveToolExecuteWorkdir），领域包要拿到它们仍得由这里递进去，搬过去只是多绕一手；
//   - 本仓库既有的形状就是这样：applypilot 只声明自己的缝（BrowserEngine / LLMRunner /
//     ResumeRenderer / StepRunner），真实现一律在 web/apply_*.go 里桥接（模型、docproc、
//     boards）。少一条缝外的依赖，领域包的单测就不必起工具层。
//   - 结果是不再写第二份 chromedp：那 19 个 browser_* 工具（tool/nuphus/defs.go）与常驻 Chrome
//     （tool/nuphus/manager.go）就是生成那一路在用的同一批，回放照用。

// browserStepRunner 一步浏览器操作的执行器：按工具名在全局注册表上真调用那一步。
type browserStepRunner struct {
	// tools 全局工具注册表（function / skill / mcp / nuphus 全在这一张表上）。nil = 没装配。
	tools tsvc.ToolRegistry
	// config 全局配置：员工工作目录与沙箱第二圈（<数据根>/work）都由它定。
	config cfg.ConfigService
	// workers worker DAO，只为把 workerID 解析成该员工的工作目录；nil 时退回全局工作区。
	workers daosvc.IWorkersDao
	// workerID 以哪个员工的身份跑（简历、截图那些文件参数是相对它的工作目录解析的）；
	// 空 = 全局工作区。填错不会假装成功：文件在圈外时工具的沙箱围栏会照实拒绝。
	workerID string
}

// 编译期确认这一族真的满足领域包那条缝（签名一漂移，装配处立刻编译不过，而不是回一句假成功）。
var _ applypilot.StepRunner = (*browserStepRunner)(nil)

// NewBrowserStepRunner 构造回放用的浏览器执行器。
//
// 参数一个都不校验「能不能跑」：tools 为空这件事由每一步自己点名（见 RunStep），
// 因为构造发生在装配期，那一刻把模块整段关掉不如让每一轮说清它跑不了。
func NewBrowserStepRunner(tools tsvc.ToolRegistry, config cfg.ConfigService,
	workers daosvc.IWorkersDao, workerID string) *browserStepRunner {
	return &browserStepRunner{tools: tools, config: config, workers: workers, workerID: workerID}
}

// RunStep 实现 applypilot.StepRunner：把一步交给注册表上那个真浏览器工具。
//
// 三条不许含糊的判据（口径①②）：
//   - 只认 browser_* 一族：招聘站的公开 API 一律不碰，回放在产品上就是「用浏览器把人那一路点出来」；
//   - 注册表把失败压成一句文本（ToolResult.Ok=false，见 impl.DefaultToolRegistry.Invoke），
//     这里必须还原成 error——回一条 nil 就等于替这一步报「成了」，整份序列会被记成投递成功；
//   - 「注册表没装配」「这一步没工具名」都点名是哪一步、为什么，绝不退化成空输出。
func (r *browserStepRunner) RunStep(ctx context.Context, step applypilot.SiteStep) (string, error) {
	name := strings.TrimSpace(step.Tool)
	if r == nil || r.tools == nil {
		return "", fmt.Errorf("工具注册表未装配（回放要用的是那 19 个 browser_* 工具本体），这一步 %q 没执行", name)
	}
	if r.config == nil {
		// 没有配置就定不出工作目录，工具的文件参数（file_path / 截图 path）会解析到谁也说不清的地方。
		// 与其拿一个猜出来的目录去点，不如这一趟就停下并说清是没装配。
		return "", fmt.Errorf("全局配置未装配，回放定不出工作目录，这一步 %q 没执行", name)
	}
	if name == "" {
		return "", errors.New("这一步没有工具名（序列里那一格的 tool 是空的），没有东西可执行")
	}
	if !strings.HasPrefix(name, "browser_") {
		return "", fmt.Errorf("工具「%s」不是浏览器工具：回放只走 browser_* 那一条真浏览器通道，不调任何招聘站公开 API", name)
	}
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("这一步 %q 没开始：%w", name, err)
	}
	res := r.tools.Invoke(name, siteStepArgs(step), r.stepContext(ctx))
	if !res.Ok {
		out := strings.TrimSpace(res.Output)
		if out == "" {
			// 失败却没给任何详情，这句必须自己说出来：留空会被读成「没失败，只是没内容」。
			out = "工具回了失败，却没给出任何详情"
		}
		return res.Output, errors.New(out)
	}
	return res.Output, nil
}

// stepContext 一次工具调用的上下文：员工工作目录 + 公共 work 那一圈 + 停止信号。
//
// cancel 直接挂在调用方的 ctx 上（nuphus 的浏览器操作会轮询 ToolContext.Cancelled），
// 于是用户点「停止」时正在等页面加载的那一步会真的断掉，而不是等它自己超时。
// work 那一圈与 uploads 目录必须一并装上（与 agent/impl/loop_session.go 同一只手）：
// 少了它们，简历在 <数据根>/work 之下时 browser_upload 会被沙箱围栏当成越界拒掉。
func (r *browserStepRunner) stepContext(ctx context.Context) *tsvc.ToolContext {
	wd := resolveToolExecuteWorkdir(r.config, r.workers, r.workerID)
	c := tsvc.New(wd, r.workerID, "", nil, nil, func() bool { return ctx.Err() != nil })
	c.SetWorkRoot(r.config.WorkDir())
	c.SetUploadsDir(r.config.UploadsDir())
	return c
}

// siteStepArgs 把序列里那一步的参数摊成工具入参。
//
// 参数在库里存成 map[string]string（生成那一路把 JSON 里的数字/布尔文本化了，见
// workflow.stringifyArgs），这里原样交出即可：工具取值走 jsonx 的宽松转换
// （Str / IntOr / Bool 都认字符串形态的 "5000"、"true"）。刻意不把文本再解析回数字——
// 表单里一格 "0012"（邮编、工号）被当成数字写回去就少了一位，而那正是填错的一张申请表。
func siteStepArgs(step applypilot.SiteStep) jsonx.Object {
	o := jsonx.NewObject()
	for k, v := range step.Args {
		o.Put(k, v)
	}
	return o
}
