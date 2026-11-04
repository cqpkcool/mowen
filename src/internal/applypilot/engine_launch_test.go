package applypilot

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// 这一族钉的是「脚本到底能不能在这台机器上把浏览器起起来」。
//
// 上一次端到端跑不通报的不是投递逻辑，而是脚本第一行那句 require：只认 playwright 时，
// 装了 playwright-core 的机器（本仓库 e2e 那套就是）永远投不出去；而自带浏览器没下载时，
// 机器上明明有 Chrome 也没人告诉脚本去用。两句都必须由脚本自己认，且认不出时要点名该装什么。

// scriptOf 跑一次最小投递，拿回生成出来的那段 node 脚本（不真起进程）。
func scriptOf(t *testing.T) string {
	t.Helper()
	d := &PlaywrightDriver{ScriptDir: t.TempDir()}
	d.WithRunner(func(context.Context, string, ...string) ([]byte, error) { return nil, nil })
	ctx := context.Background()
	if err := d.Open(ctx, "https://jobs.example/apply"); err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := d.SubmitPlan(ctx, "#submit_app", "thank you for applying"); err != nil {
		t.Fatalf("SubmitPlan: %v", err)
	}
	return d.LastScript()
}

// TestPlaywrightDriver_ScriptAcceptsEitherPlaywrightPackage 两档 require 与它们的先后顺序。
//
// 顺序是判据的全部意义：把 playwright-core 放在第一档，装了完整版的那台机器会拿到 core
// （不含浏览器下载器）而报「找不到可执行文件」，等于把能用的一台改坏。
func TestPlaywrightDriver_ScriptAcceptsEitherPlaywrightPackage(t *testing.T) {
	s := scriptOf(t)
	full := "require('playwright')"
	core := "require('playwright-core')"
	iFull := strings.Index(s, full)
	iCore := strings.Index(s, core)
	if iFull < 0 {
		t.Fatal("脚本不再先认完整版 playwright：装了它、也下载过浏览器的机器反而没法投")
	}
	if iCore < 0 {
		t.Fatal("脚本不认 playwright-core：这台机器只有引擎（浏览器用系统里已有的那枚），投递永远报 Cannot find module")
	}
	if iCore < iFull {
		t.Fatalf("回落顺序反了（core 在 %d、完整版在 %d）：装了完整版的机器会被降级成 core", iCore, iFull)
	}
	if !strings.Contains(s, "catch(e)") || !strings.Contains(s, "catch(e2)") {
		t.Fatal("第二档 require 不在第一档的 catch 里：完整版没装时直接抛错，压根走不到 core 那一档")
	}
	if iCore-iFull > 240 {
		t.Fatalf("两档 require 隔了 %d 字节，回落那一句大概已经不是同一层", iCore-iFull)
	}
}

// TestPlaywrightDriver_ScriptNamesTheMissingEngine 两档都认不出时必须自己点名并退非零。
//
// 留在 node 的默认报错里，用户看到的是 Cannot find module 'playwright' 一句栈——
// 既没说该装什么（playwright 或 playwright-core 任一），也没说另一条活路（NODE_PATH 指过去）。
func TestPlaywrightDriver_ScriptNamesTheMissingEngine(t *testing.T) {
	s := scriptOf(t)
	i := strings.Index(s, "catch(e2)")
	if i < 0 {
		t.Fatal("没有「两档都失败」的那一支")
	}
	iLaunch := strings.Index(s, "pw.chromium.launch")
	if iLaunch <= i {
		t.Fatalf("require 那一段里没有 pw.chromium.launch（它在 %d，catch(e2) 在 %d）：切片没界可钉：%s", iLaunch, i, s)
	}
	// 切片必须止于 launch：脚本尾部还有一句 .catch(...process.exit(1))，不限段的话
	// 「两档都认不出就直接退」被远处那句退出顶掉，判据照样绿（台账 P04 就是这么立起来的）。
	seg := s[i:iLaunch]
	for _, want := range []string{"投递引擎没装", "playwright-core", "NODE_PATH", "process.exit(1)"} {
		if !strings.Contains(seg, want) {
			t.Errorf("两档都装不上的那一句里少了 %q：%s", want, seg)
		}
	}
	if !strings.Contains(seg, "console.error") {
		t.Fatal("病因没走 console.error：Go 侧只拿得到 exit status 1，那句「该装哪个」停在 stdout 里没走出来")
	}
}

// TestPlaywrightDriver_ScriptHonorsMowenChrome 显式给了 Chrome 路径就要按它启动。
//
// 只钉「脚本里有 MOWEN_CHROME」不够：读到了却没递进 launch 的参数里，浏览器照样起不来。
// 变量名与 e2e 那套 harness（e2e/lib/harness.js 的 resolveChrome）共用一枚，别再写第二份拼法。
func TestPlaywrightDriver_ScriptHonorsMowenChrome(t *testing.T) {
	s := scriptOf(t)
	read := "process.env.MOWEN_CHROME"
	iRead := strings.Index(s, read)
	if iRead < 0 {
		t.Fatal("脚本完全不读 MOWEN_CHROME：自带浏览器没下载的那台机器只能报错，机器上明明装着 Chrome")
	}
	iPath := strings.Index(s, "executablePath")
	if iPath < 0 {
		t.Fatal("读到了路径却没递成 executablePath：launch 仍然去找 playwright 自己那枚下载版浏览器")
	}
	iLaunch := strings.Index(s, "chromium.launch(")
	if iLaunch < 0 {
		t.Fatal("脚本里没有 chromium.launch( 这一句")
	}
	if !(iRead < iPath && iPath < iLaunch) {
		t.Fatalf("顺序不对（读环境 %d → executablePath %d → launch %d）：路径没在 launch 之前落进参数", iRead, iPath, iLaunch)
	}
	if !strings.Contains(s, "launch(opt)") {
		t.Fatalf("launch 没带那份参数对象，executablePath 与 headless 都写而不用：%s", s)
	}
}

// TestPlaywrightDriver_ScriptParsesAsJS 生成出来的那段必须真能被 node 解析。
//
// 上面几条都是「子串在不在」的形状判据——多打一个右花括号照样全绿，而 node 收到的是
// SyntaxError: Unexpected token '}'，投递停在 needs_human。第 17 轮第一次端到端就是被这一条
// 卡住的（当时的红字只剩一句 exit status 1 的栈尾），所以这条判据先立起来。
//
// 没装 node 的机器上这条会 Skip（Skip 的原因点名在日志里，不许静默变绿）：
// 它是「脚本形状」这一族的兜底闸，不是投递功能的唯一读者——下面那几条子串判据照样跑。
func TestPlaywrightDriver_ScriptParsesAsJS(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skipf("PATH 里没有 node（%v），没法做语法自检；子串那几条判据仍然生效", err)
	}
	s := scriptOf(t)
	dir := t.TempDir()
	// 落 .js 而不是 .mjs：驱动真实执行时写的就是 .js（CommonJS），require 在那份里才该存在。
	f := filepath.Join(dir, "applypilot_check.js")
	if err := os.WriteFile(f, []byte(s), 0o600); err != nil {
		t.Fatalf("写校验文件：%v", err)
	}
	out, err := exec.Command(node, "--check", f).CombinedOutput()
	if err != nil {
		t.Fatalf("生成的脚本 node 解析不过（%v）：%s\n脚本：%s", err, string(out), s)
	}
}
