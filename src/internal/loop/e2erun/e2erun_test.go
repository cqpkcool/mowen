package e2erun

import (
	"os"
	"path/filepath"
	"testing"
)

// TestProbeEnv 验证探测逻辑不 panic，并如实反映本机是否具备浏览器运行时。
// 无运行时时 OK=false 且带原因（调用方据此显式 skipped，而非伪装通过）。
func TestProbeEnv(t *testing.T) {
	r := ProbeEnv()
	if !r.OK {
		t.Logf("本机无浏览器运行时（预期跳过）：%s", r.Reason)
		return
	}
	if r.NodePath == "" || r.ChromePath == "" || r.PlaywrightMod == "" {
		t.Fatalf("OK=true 但三件套路径有空：%+v", r)
	}
}

// TestRunSpec_PassingDataURLSpec 仅在有浏览器运行时执行：用一个断言恒真的 spec 验证
// runner 管道（node + Chrome + playwright-core + 结构化结果）端到端打通。
// 无运行时则 t.Skip，保证 CI 无浏览器也能编译通过。
func TestRunSpec_PassingDataURLSpec(t *testing.T) {
	env := ProbeEnv()
	if !env.OK {
		t.Skip("本机无浏览器运行时，跳过 runner 端到端测试：" + env.Reason)
	}
	dir, err := os.MkdirTemp("", "mowen-e2e-spec-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	spec := filepath.Join(dir, "e2e.spec.js")
	// 用 data: URL 打开一个最小页面，断言标题存在；无需任何静态服务。
	src := `module.exports = async function ({ page, assert, goto }) {
  await goto('data:text/html,<title>ok</title><h1>hello</h1>');
  const title = await page.title();
  assert('页面有标题', title === 'ok', 'title=' + title);
  const h1 = await page.textContent('h1');
  assert('h1 内容正确', h1 === 'hello', 'h1=' + h1);
};
`
	if err := os.WriteFile(spec, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := RunSpec(RunSpecRequest{SpecPath: spec, Env: env, TimeoutMs: 60000})
	if err != nil {
		t.Fatalf("RunSpec 返回错误：%v", err)
	}
	if !res.OK {
		t.Fatalf("runner 自身报错（非断言失败）：%s", res.Error)
	}
	if res.Failed != 0 {
		t.Fatalf("应通过但断言失败：%+v", res.Failures)
	}
	if res.Total != 2 {
		t.Fatalf("应通过 2 条断言，实际 total=%d", res.Total)
	}
}

// TestRunSpec_MissingSpecFile 验证 spec 文件不存在时返回 error（而非空结果）。
func TestRunSpec_MissingSpecFile(t *testing.T) {
	env := ProbeEnv()
	if !env.OK {
		t.Skip("本机无浏览器运行时，跳过")
	}
	if _, err := RunSpec(RunSpecRequest{SpecPath: filepath.Join(os.TempDir(), "nope-e2e-spec-xyz.js"), Env: env}); err == nil {
		t.Fatal("spec 文件不存在应返回 error")
	}
}

// TestSpecPath_IsolatedPerRun 验证不同 runID 使用隔离目录，且 sanitize 不溢出。
func TestSpecPath_IsolatedPerRun(t *testing.T) {
	p1, err := SpecPath("run-A")
	if err != nil {
		t.Fatal(err)
	}
	p2, err := SpecPath("run-B")
	if err != nil {
		t.Fatal(err)
	}
	if p1 == p2 {
		t.Fatal("不同 runID 应得到不同 spec 路径")
	}
	// runID 含非法字符时不应 panic。
	if _, err := SpecPath("../../evil"); err != nil {
		t.Fatal(err)
	}
}
