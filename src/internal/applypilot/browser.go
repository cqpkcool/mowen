package applypilot

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
)

// BrowserEngine Playwright 自动投递引擎接口。
//
// 对齐三项目的浏览器投递范式：
//   · ApplyPilot：launch_chrome() + Playwright MCP（claude --mcp-config，CDP 驱动）
//   · AutoApply：AgentFormFiller 持有 Playwright page，确定性填充后 submit
//   · career-ops：scan-dayforce.mjs 用 Playwright 绕过 403
//
// 接口化使「无浏览器」即可测试（StubBrowser）；生产由 PlaywrightDriver 经 node 驱动真实浏览器。
type BrowserEngine interface {
	Open(ctx context.Context, url string) error
	FillForm(ctx context.Context, fields map[string]string) error
	UploadFile(ctx context.Context, selector, path string) error
	Submit(ctx context.Context) error
	Close() error
}

// StubBrowser 无副作用的桩（单测 / 演示默认用）。
type StubBrowser struct{}

func (StubBrowser) Open(context.Context, string) error        { return nil }
func (StubBrowser) FillForm(context.Context, map[string]string) error { return nil }
func (StubBrowser) UploadFile(context.Context, string, string) error  { return nil }
func (StubBrowser) Submit(context.Context) error              { return nil }
func (StubBrowser) Close() error                              { return nil }

// RunnerFunc 真实的命令执行器（默认 exec.CommandContext；测试可替换为桩）。
type RunnerFunc func(ctx context.Context, name string, args ...string) ([]byte, error)

// PlaywrightDriver 经 node + Playwright 驱动真实浏览器。
//
// 生产装配时把 commandRunner 设为真实 exec；单测注入桩即可断言「是否构造了正确的投递脚本」，
// 而不会真的拉起浏览器（与本项目「单测零外部依赖」红线一致）。
type PlaywrightDriver struct {
	Node       string // node 可执行文件路径（空 → "node"）
	ScriptDir  string // 临时脚本目录（空 → os.TempDir）
	runner     RunnerFunc
	lastScript string // 最近一次构造的脚本（测试可见）
}

// NewPlaywrightDriver 以真实 exec 构造。
func NewPlaywrightDriver() *PlaywrightDriver {
	return &PlaywrightDriver{
		Node:      "node",
		ScriptDir: os.TempDir(),
		runner: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).CombinedOutput()
		},
	}
}

// WithRunner 注入命令执行器（测试用）。
func (d *PlaywrightDriver) WithRunner(r RunnerFunc) *PlaywrightDriver {
	d.runner = r
	return d
}

// Open 打开投递页（构造脚本：到该 URL 等待表单）。
func (d *PlaywrightDriver) Open(ctx context.Context, url string) error {
	return d.run(ctx, map[string]any{"action": "open", "url": url})
}

// FillForm 填表（字段名 → 值）。
func (d *PlaywrightDriver) FillForm(ctx context.Context, fields map[string]string) error {
	return d.run(ctx, map[string]any{"action": "fill", "fields": fields})
}

// UploadFile 上传简历文件（按选择器）。
func (d *PlaywrightDriver) UploadFile(ctx context.Context, selector, path string) error {
	return d.run(ctx, map[string]any{"action": "upload", "selector": selector, "path": path})
}

// Submit 提交表单。
func (d *PlaywrightDriver) Submit(ctx context.Context) error {
	return d.run(ctx, map[string]any{"action": "submit"})
}

// Close 关闭浏览器。
func (d *PlaywrightDriver) Close() error { return nil }

// run 把一次动作写成 Playwright 脚本并执行（脚本内容存 lastScript 供测试断言）。
func (d *PlaywrightDriver) run(ctx context.Context, spec map[string]any) error {
	b, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	d.lastScript = string(b)
	script := "const s=" + string(b) + ";require('playwright').chromium.launch().then(async b=>{const p=await b.newPage();if(s.url)await p.goto(s.url);for(const k in (s.fields||{})){await p.fill('[name='+k+']',s.fields[k]);}if(s.path){await p.setInputFiles(s.selector||'input[type=file]',s.path);}if(s.action==='submit'){await p.click('button[type=submit]');}await b.close();});"
	tmp := filepath.Join(d.ScriptDir, "applypilot_"+hashSpec(b)+".js")
	if err := os.WriteFile(tmp, []byte(script), 0o600); err != nil {
		return err
	}
	defer os.Remove(tmp)
	_, err = d.runner(ctx, d.Node, tmp)
	return err
}

// LastScript 返回最近构造的脚本（测试可见性）。
func (d *PlaywrightDriver) LastScript() string { return d.lastScript }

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
