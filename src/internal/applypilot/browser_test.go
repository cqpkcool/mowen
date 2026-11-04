package applypilot

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestUnavailableBrowser_IsHonest(t *testing.T) {
	b := UnavailableBrowser{}
	ctx := context.Background()
	if err := b.Open(ctx, "https://x"); !errors.Is(err, ErrBrowserUnavailable) {
		t.Fatalf("Open: %v", err)
	}
	if err := b.FillSelector(ctx, `input[name="email"]`, "a@b.c"); !errors.Is(err, ErrBrowserUnavailable) {
		t.Fatalf("FillSelector: %v", err)
	}
	if err := b.UploadFile(ctx, "input[type=file]", "r.pdf"); !errors.Is(err, ErrBrowserUnavailable) {
		t.Fatalf("UploadFile: %v", err)
	}
	if err := b.SubmitPlan(ctx, "", ""); !errors.Is(err, ErrBrowserUnavailable) {
		t.Fatalf("SubmitPlan: %v", err)
	}
	if err := b.Close(); err != nil {
		t.Fatalf("Close 应无副作用：%v", err)
	}
}

func TestPlaywrightDriver_OneBrowserPerApplication(t *testing.T) {
	calls := 0
	var ranArgs []string
	d := &PlaywrightDriver{ScriptDir: t.TempDir()}
	d.WithRunner(func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls++
		ranArgs = append([]string{name}, args...)
		return nil, nil
	})
	ctx := context.Background()
	if err := d.Open(ctx, "https://jobs.example/apply"); err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := d.FillSelector(ctx, `#email, input[name="email"]`, "a@b.c"); err != nil {
		t.Fatalf("FillSelector: %v", err)
	}
	if err := d.UploadFile(ctx, "input[type=file]", "D:/r.pdf"); err != nil {
		t.Fatalf("UploadFile: %v", err)
	}
	if err := d.SubmitPlan(ctx, "#submit_app", "application submitted"); err != nil {
		t.Fatalf("SubmitPlan: %v", err)
	}
	if calls != 1 {
		t.Fatalf("一次投递只能起一个进程（否则每个动作各开一个浏览器，表单上下文丢失），实得 %d", calls)
	}
	if len(ranArgs) != 2 || ranArgs[0] != "node" {
		t.Fatalf("命令形状错误：%v", ranArgs)
	}
	script := d.LastScript()
	for _, want := range []string{
		"chromium.launch(opt)", "p.goto", "a.selector", "setInputFiles", "p.click",
		"https://jobs.example/apply", // 目标页
		`#email, input[name=\"email\"]`,
		"#submit_app",           // 计划给的提交按钮
		"application submitted", // 计划给的成功文案
		"找不到表单字段",               // 必需格缺失必须抛错，不能静默跳过
		"找不到提交按钮",               // 不拿「页面上恰好有别的 submit」蒙混
		"未检测到成功确认",              // 「按钮点到了」不等于「申请交上去了」
	} {
		if !strings.Contains(script, want) {
			t.Errorf("单会话脚本缺少 %q：%s", want, script)
		}
	}
	if n := strings.Count(script, "chromium.launch"); n != 1 {
		t.Errorf("脚本里应只 launch 一次，实得 %d 次", n)
	}
}

func TestPlaywrightDriver_OpenResetsSession(t *testing.T) {
	calls := 0
	d := &PlaywrightDriver{ScriptDir: t.TempDir()}
	d.WithRunner(func(context.Context, string, ...string) ([]byte, error) {
		calls++
		return nil, nil
	})
	ctx := context.Background()
	_ = d.Open(ctx, "https://a")
	_ = d.FillSelector(ctx, `input[name="name"]`, "old")
	_ = d.Open(ctx, "https://b") // 新会话必须丢掉上一轮的动作
	_ = d.FillSelector(ctx, `input[name="name"]`, "new")
	if err := d.SubmitPlan(ctx, "", ""); err != nil {
		t.Fatalf("SubmitPlan: %v", err)
	}
	script := d.LastScript()
	if strings.Contains(script, "old") || !strings.Contains(script, "new") || !strings.Contains(script, "https://b") {
		t.Fatalf("Open 未重置会话：%s", script)
	}
	if calls != 1 {
		t.Fatalf("只应执行一次：%d", calls)
	}
}

// TestPlaywrightDriver_CloseAbandonsSession 关会话不执行：Close 之后不得留下可提交的会话，
// 否则「放弃这次投递」会变成「把上一半填好的表单交出去」。
func TestPlaywrightDriver_CloseAbandonsSession(t *testing.T) {
	calls := 0
	d := &PlaywrightDriver{ScriptDir: t.TempDir()}
	d.WithRunner(func(context.Context, string, ...string) ([]byte, error) {
		calls++
		return nil, nil
	})
	ctx := context.Background()
	_ = d.Open(ctx, "https://a")
	_ = d.FillSelector(ctx, `input[name="name"]`, "x")
	if err := d.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if calls != 0 {
		t.Fatalf("Close 不该启动浏览器，实得 %d 次", calls)
	}
	if err := d.SubmitPlan(ctx, "", ""); err != nil {
		t.Fatalf("SubmitPlan: %v", err)
	}
	if calls != 1 {
		t.Fatalf("Close 后应无可提交会话，实得 %d 次", calls)
	}
	if s := d.LastScript(); strings.Contains(s, "\"url\":\"https://a\"") || strings.Contains(s, "\"value\":\"x\"") {
		t.Fatalf("Close 后仍带上一轮会话：%s", s)
	}
}
