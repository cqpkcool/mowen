package web

import (
	"context"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// Q-5 生产执行器的桥接判据：注册表那一侧的每一种「不行」都必须换成 error 走出来。
//
// 注册表（impl.DefaultToolRegistry.Invoke）按设计不抛异常，失败只写成 ToolResult{Ok:false, 文本}，
// 因为它面向模型、要让模型自己纠正。回放这一路不吃这一套：Ok=false 若被当成一步跑完，
// 那份序列就会带着「每一步都成了」去记 applied —— 下面这几格钉的就是那句不许被吞掉。

// replayCall 注册表收到的一次调用（断言工具名、参数原样、工作目录都靠它）。
type replayCall struct {
	name string
	args jsonx.Object
	wd   string
}

// replayRegistry 只覆写 Invoke 的工具注册表替身：其余方法回放这一路用不到（嵌进来只为满足接口）。
type replayRegistry struct {
	tsvc.ToolRegistry
	calls  []replayCall
	out    string   // 每次调用的缺省文本
	outs   []string // 按次序给定的文本（比缺省优先，用来造「第 1 步成、第 2 步坏」）
	ok     bool     // 不被 failAt 命中时回什么成败
	failAt int      // 第几次调用（1 基）回 Ok=false；0 = 每次都按 ok 那格回
}

func (r *replayRegistry) Invoke(name string, args jsonx.Object, ctx *tsvc.ToolContext) tsvc.ToolResult {
	r.calls = append(r.calls, replayCall{name: name, args: args, wd: ctx.WorkingDir()})
	n := len(r.calls)
	out := r.out
	if n <= len(r.outs) {
		out = r.outs[n-1]
	}
	ok := r.ok
	if r.failAt > 0 && n == r.failAt {
		ok = false
	}
	return tsvc.NewToolResult(name, ok, out, 1)
}

// replayCfg 只覆写回放会用到的那三格目录（其余方法一路不碰）。
type replayCfg struct {
	cfg.ConfigService
	ws string
}

func (c *replayCfg) Workspace() string  { return c.ws }
func (c *replayCfg) WorkDir() string    { return c.ws + "/work" }
func (c *replayCfg) UploadsDir() string { return c.ws + "/work/uploads" }

// newReplayRunner 造一条接到替身注册表上的执行器（工作目录走临时目录，不落真盘）。
func newReplayRunner(t *testing.T, reg tsvc.ToolRegistry) *browserStepRunner {
	t.Helper()
	return NewBrowserStepRunner(reg, &replayCfg{ws: t.TempDir()}, nil, "")
}

// TestBrowserStepRunnerNamesRegistryFailureAsError Ok=false 那一句必须还原成 error 并带回原文。
func TestBrowserStepRunnerNamesRegistryFailureAsError(t *testing.T) {
	cause := "启动 Chrome 失败（请确认已安装 Chrome 且可被发现，或用 NUPHUS_CHROME_PATH 指定）"
	reg := &replayRegistry{failAt: 1, out: cause}
	r := newReplayRunner(t, reg)
	out, err := r.RunStep(context.Background(), applypilot.SiteStep{
		Tool: "browser_navigate", Args: map[string]string{"url": "https://zhipin.com/job/1"},
	})
	if err == nil {
		t.Fatalf("注册表报了失败却回 nil error，输出=%q", out)
	}
	if !strings.Contains(err.Error(), cause) {
		t.Errorf("病因没带上注册表那句话：%q", err.Error())
	}
	if out != cause {
		t.Errorf("失败那一步的输出被丢了：%q", out)
	}
}

// TestBrowserStepRunner_BlankFailureStillErrors 失败却没给任何详情：不许读成「空输出但成功了」。
func TestBrowserStepRunner_BlankFailureStillErrors(t *testing.T) {
	reg := &replayRegistry{ok: false, out: "   "}
	r := newReplayRunner(t, reg)
	_, err := r.RunStep(context.Background(), applypilot.SiteStep{Tool: "browser_click"})
	if err == nil {
		t.Fatal("Ok=false 且输出为空却回了 nil error")
	}
	if !strings.Contains(err.Error(), "没给出任何详情") {
		t.Errorf("没说出「失败但没详情」这一档：%q", err.Error())
	}
}

// TestBrowserStepRunner_RefusesNonBrowserTool 口径①：只有 browser_* 那一族能动，
// 而且这一步在调用注册表之前就被挡下（万一序列里混进一条 API 调用，它一次都不该发出去）。
func TestBrowserStepRunner_RefusesNonBrowserTool(t *testing.T) {
	reg := &replayRegistry{ok: true, out: "{}"}
	r := newReplayRunner(t, reg)
	_, err := r.RunStep(context.Background(), applypilot.SiteStep{Tool: "greenhouse_api_post"})
	if err == nil {
		t.Fatal("非浏览器工具却被放行了")
	}
	for _, w := range []string{"不是浏览器工具", "公开 API"} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("病因没点名「%s」：%q", w, err.Error())
		}
	}
	if len(reg.calls) != 0 {
		t.Errorf("挡下了还发给了注册表 %d 次", len(reg.calls))
	}
}

// TestBrowserStepRunner_RefusesBlankToolName 序列里那一格 tool 是空的：点名「没有工具名」，
// 而不是让注册表回一句「未知工具: 」那种读起来像我们坏了的样子。
func TestBrowserStepRunner_RefusesBlankToolName(t *testing.T) {
	reg := &replayRegistry{ok: true, out: "{}"}
	r := newReplayRunner(t, reg)
	if _, err := r.RunStep(context.Background(), applypilot.SiteStep{Tool: "  "}); err == nil {
		t.Fatal("空工具名回不了错误")
	}
	if len(reg.calls) != 0 {
		t.Errorf("空工具名却调了注册表 %d 次", len(reg.calls))
	}
}

// TestBrowserStepRunner_UnassembledShapesEachSayWhichPart 两种装配缺口（注册表 / 配置）各点名自己。
func TestBrowserStepRunner_UnassembledShapesEachSayWhichPart(t *testing.T) {
	t.Run("注册表为空", func(t *testing.T) {
		r := newReplayRunner(t, nil)
		_, err := r.RunStep(context.Background(), applypilot.SiteStep{Tool: "browser_navigate"})
		if err == nil || !strings.Contains(err.Error(), "工具注册表未装配") {
			t.Errorf("没说出注册表没接：%v", err)
		}
	})
	t.Run("配置为空", func(t *testing.T) {
		r := NewBrowserStepRunner(&replayRegistry{ok: true}, nil, nil, "")
		_, err := r.RunStep(context.Background(), applypilot.SiteStep{Tool: "browser_navigate"})
		if err == nil || !strings.Contains(err.Error(), "全局配置未装配") {
			t.Errorf("没说出配置没接（那一步的目录就定不出来）：%v", err)
		}
	})
}

// TestBrowserStepRunner_PassesArgsAndWorkdir 参数原样交给工具，且以解析出来的工作目录执行。
func TestBrowserStepRunner_PassesArgsAndWorkdir(t *testing.T) {
	reg := &replayRegistry{ok: true, out: `{"waited":"#apply"}`}
	r := newReplayRunner(t, reg)
	out, err := r.RunStep(context.Background(), applypilot.SiteStep{
		Tool: "browser_wait_for",
		Args: map[string]string{"selector": "#apply", "timeout_ms": "5000"},
	})
	if err != nil {
		t.Fatalf("成功的一次回了错误：%v", err)
	}
	if out != `{"waited":"#apply"}` {
		t.Errorf("工具输出没交回给回放：%q", out)
	}
	if len(reg.calls) != 1 {
		t.Fatalf("调用次数 %d，想要 1", len(reg.calls))
	}
	c := reg.calls[0]
	if c.name != "browser_wait_for" {
		t.Errorf("调的是 %q，序列里写的是 browser_wait_for", c.name)
	}
	if c.args.Str("selector") != "#apply" {
		t.Errorf("selector 参数丢了：%q", c.args.Str("selector"))
	}
	// 数字参数在库里是文本（生成那一路把 JSON 文本化过），这里原样交出、由工具自己认。
	if got := c.args.IntOr("timeout_ms", 0); got != 5000 {
		t.Errorf("timeout_ms 传过去读不成 5000（拿到 %d）：参数形状与工具的读法对不上", got)
	}
	if c.wd == "" {
		t.Error("工具上下文的工作目录是空的（文件参数会解析到谁也说不清的地方）")
	}
}

// TestBrowserStepRunner_HonorsCanceledContext 用户点停止 / 整轮时限到：这一步不该再发出去。
func TestBrowserStepRunner_HonorsCanceledContext(t *testing.T) {
	reg := &replayRegistry{ok: true, out: "{}"}
	r := newReplayRunner(t, reg)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.RunStep(ctx, applypilot.SiteStep{Tool: "browser_click"}); err == nil {
		t.Fatal("钟已经到了却回了成功")
	}
	if len(reg.calls) != 0 {
		t.Errorf("停止之后还发了 %d 次工具调用", len(reg.calls))
	}
}

// TestReplayFlowThroughBrowserStepRunner 缝与回放接得上：第 2 步在真工具那一侧坏了，
// 结果必须报出「第 2 步（browser_click）失败」并带上注册表那句原文，一步都不许多跑。
func TestReplayFlowThroughBrowserStepRunner(t *testing.T) {
	reg := &replayRegistry{ok: true, failAt: 2, outs: []string{"已打开职位页", "无法找到元素 #apply"}}
	f := &applypilot.SiteFlow{
		ID:     "sf_1",
		Status: applypilot.SiteFlowReady,
		Steps: []applypilot.SiteStep{
			{Tool: "browser_navigate", Args: map[string]string{"url": "https://zhipin.com/job/1"}},
			{Tool: "browser_click", Args: map[string]string{"selector": "#apply"}},
			{Tool: "browser_extract"},
		},
	}
	res, err := applypilot.ReplayFlow(context.Background(), newReplayRunner(t, reg), f)
	if err == nil || res.Applied {
		t.Fatalf("第 2 步坏了却报投递成功：%+v err=%v", res, err)
	}
	for _, w := range []string{"第 2 步", "browser_click", "无法找到元素"} {
		if !strings.Contains(res.Cause, w) {
			t.Errorf("病因没点名「%s」：%q", w, res.Cause)
		}
	}
	if res.FailedAt != 2 || res.StepsRun != 1 {
		t.Errorf("FailedAt=%d StepsRun=%d，想要停在第 2 步、只跑完第 1 步", res.FailedAt, res.StepsRun)
	}
	if len(reg.calls) != 2 {
		t.Errorf("失败后还多发了 %d 次调用（想要一共 2 次）", len(reg.calls))
	}
	// 停在那一步时手上最后见过的文本必须留着：那是「页面确实动过」的唯一现场证据。
	if res.Output == "" {
		t.Error("失败那一步现场一个字都没留下，审核时无从判断这一家收到没有")
	}
}
