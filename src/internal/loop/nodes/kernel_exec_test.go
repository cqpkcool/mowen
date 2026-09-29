package nodes

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// 真实内核测试。此前的测试只覆盖到「挑哪段代码、没代码就跳过」，一个进程都没真起来过——
// 而 CodeAct（架构 8）的全部价值恰恰在内核常驻：变量跨轮存活、超时强杀后命名空间丢失、
// 观察回喂。这里把这段补成事实。
//
// 环境适配（都是本机实测出来的）：
//   - Windows 的 python3 可能是「应用执行别名」占位程序（LookPath 命中、启动即退 9009），
//     所以可用性判定要走一次真 round-trip，而不是只看 PATH；
//   - 若 node 由版本管理器包装（nvmd/nvm 的 shim），Kill 只终结包装进程，真解释器孙进程
//     仍持有 stdout 写端 → 管道不会 EOF。因此本文件用「关 stdin 让内核自己退出」模拟进程死亡。

// asNode 把上下文切到另一个节点（run 级共享状态保持不变）——引擎里每个节点的
// ctx.Node/NodeRun 各不相同，测试串多节点链路时要显式切换，否则反思/落库会记到上一个节点头上。
func asNode(ctx *NodeContext, id, nodeType, workCfg string) {
	ctx.Node = &loopdao.LoopNode{ID: id, Type: nodeType, WorkConfigJSON: workCfg}
	ctx.NodeRun = &loopdao.LoopNodeRun{RunID: "run", NodeID: id}
}

// requireKernel 起一个真内核并做一次 round-trip；本机没有可用解释器时跳过。
func requireKernel(t *testing.T, kind string) *KernelState {
	t.Helper()
	ks := NewKernelState()
	t.Cleanup(ks.CloseAll)
	k, _, err := ks.Acquire("probe-"+kind, kind, nil)
	if err != nil {
		t.Skipf("本机无 %s 解释器：%v", kind, err)
	}
	res, err := k.Exec("1+1", DefaultKernelTimeoutMs)
	if err != nil || !res.OK {
		t.Skipf("本机 %s 解释器起不来（进程能启动但答不了）：%v / %+v", kind, err, res)
	}
	return ks
}

// TestNodeKernelKeepsVariablesAcrossRequests 锁死「持久 REPL」这一条：
// 文档 §8 明说变量不跨轮存活则 CodeAct 优势丢一半。同一 KernelState 取同一节点两次，
// 必须是同一个进程、且上一轮定义的变量这一轮读得到。
func TestNodeKernelKeepsVariablesAcrossRequests(t *testing.T) {
	ks := requireKernel(t, KernelNode)

	k1, restarted, err := ks.Acquire("n-repl", KernelNode, nil)
	if err != nil || restarted {
		t.Fatalf("首次 Acquire 期望新建成功，实际 restarted=%v err=%v", restarted, err)
	}
	res, err := k1.Exec("var rows = [{n:3},{n:4}];\nrows.reduce((a,b)=>a+b.n,0)", DefaultKernelTimeoutMs)
	if err != nil {
		t.Fatalf("Exec 出错：%v", err)
	}
	if !res.OK || res.Value != "7" {
		t.Fatalf("首轮期望 => 7，实际 %+v", res)
	}

	k2, restarted, err := ks.Acquire("n-repl", KernelNode, nil)
	if err != nil {
		t.Fatalf("第二次 Acquire 出错：%v", err)
	}
	if k2 != k1 || restarted {
		t.Fatalf("同一节点应复用常驻进程（跨轮回环的变量才得以保留）")
	}
	res, err = k2.Exec("rows.length * 100", DefaultKernelTimeoutMs)
	if err != nil {
		t.Fatalf("Exec 出错：%v", err)
	}
	if !res.OK || res.Value != "200" {
		t.Fatalf("第二轮应读到上一轮的 rows，实际 %+v", res)
	}

	// 换内核类型必须换进程（node 的变量不该被 python 节点看见）。
	if k3, r, err := ks.Acquire("n-repl", KernelPython, nil); err == nil {
		if k3 == k1 || !r {
			t.Fatalf("切换内核类型应重启进程，实际 restarted=%v", r)
		}
	}
}

// TestNodeKernelCapturesStdoutValueAndError 观察回喂的三段（stdout / 返回值 / 异常栈）
// 是模型唯一的「代码跑成了什么样」信号，缺一即瞎改。
func TestNodeKernelCapturesStdoutValueAndError(t *testing.T) {
	ks := requireKernel(t, KernelNode)
	k, _, err := ks.Acquire("n-io", KernelNode, nil)
	if err != nil {
		t.Fatalf("Acquire 出错：%v", err)
	}

	res, _ := k.Exec("console.log('处理 12 行');\n12*2", DefaultKernelTimeoutMs)
	if !res.OK || !strings.Contains(res.Logs, "处理 12 行") || res.Value != "24" {
		t.Fatalf("应同时拿到 stdout 与返回值，实际 %+v", res)
	}
	obs := res.Render()
	if !strings.Contains(obs, "stdout:") || !strings.Contains(obs, "=> 24") {
		t.Fatalf("Render 应分段落出 stdout 与返回值，实际 %q", obs)
	}

	res, _ = k.Exec("throw new Error('缺少配置文件')", DefaultKernelTimeoutMs)
	if res.OK || !strings.Contains(res.Error, "缺少配置文件") {
		t.Fatalf("异常应作为观察回喂而非吞掉，实际 %+v", res)
	}
	if !strings.Contains(res.Render(), "异常:") {
		t.Fatalf("Render 应带异常段，实际 %q", res.Render())
	}
	// 异常后内核仍然活着（一次报错不等于进程报废）。
	if res, _ = k.Exec("1+1", DefaultKernelTimeoutMs); !res.OK || res.Value != "2" {
		t.Fatalf("抛异常后内核应可继续用，实际 %+v", res)
	}
}

// TestNodeKernelSandboxHasNoNodeBuiltins 诚实边界：沙箱里只有 console/print/inspect。
// 这不是安全机制（文档 §8 已声明），但必须锁住「require/process/__dirname 拿不到真值」——
// 哪天有人把它们塞进 sandbox，这条测试会立刻提醒：越界面变了。
func TestNodeKernelSandboxHasNoNodeBuiltins(t *testing.T) {
	ks := requireKernel(t, KernelNode)
	k, _, err := ks.Acquire("n-iso", KernelNode, nil)
	if err != nil {
		t.Fatalf("Acquire 出错：%v", err)
	}
	for _, code := range []string{"require('fs').readFileSync('x')", "process.exit(1)", "globalThis.__dirname"} {
		res, _ := k.Exec(code, DefaultKernelTimeoutMs)
		if res.OK && res.Value != "" {
			t.Fatalf("%s 不该在沙箱里拿到真值，实际 %+v", code, res)
		}
	}
}

// TestNodeKernelTimeoutAbortsAndKernelSurvives 死循环必须被掐断，且掐断后进程还能用：
// vm 的脚本级 timeout 能中断同步死循环，不必升级成杀进程（那是 Go 侧的最后一道）。
func TestNodeKernelTimeoutAbortsAndKernelSurvives(t *testing.T) {
	ks := requireKernel(t, KernelNode)
	k, _, err := ks.Acquire("n-timeout", KernelNode, nil)
	if err != nil {
		t.Fatalf("Acquire 出错：%v", err)
	}
	started := time.Now()
	res, execErr := k.Exec("while(true){}", 1500)
	if execErr != nil {
		t.Fatalf("脚本级超时应由内核自己回答，不该走到杀进程：%v", execErr)
	}
	if res.OK {
		t.Fatalf("死循环必须判失败，实际 %+v", res)
	}
	if spent := time.Since(started); spent > 8*time.Second {
		t.Fatalf("死循环未被掐断，耗时 %v", spent)
	}
	if res, err = k.Exec("'还活着'", DefaultKernelTimeoutMs); err != nil || !res.OK {
		t.Fatalf("掐断脚本后内核应继续可用，实际 %+v/%v", res, err)
	}
}

// TestKernelProcessDeathForcesRestartAndLosesNamespace 进程没了以后的语义必须诚实：
// Exec 报错 → 下次 Acquire 重启 → restarted=true 且旧变量全丢（Render 首行明确警告）。
// 这条被改坏的话，模型会以为上一轮的数据帧还在，反复引用不存在的变量。
func TestKernelProcessDeathForcesRestartAndLosesNamespace(t *testing.T) {
	ks := requireKernel(t, KernelNode)
	k, _, err := ks.Acquire("n-kill", KernelNode, nil)
	if err != nil {
		t.Fatalf("Acquire 出错：%v", err)
	}
	if res, _ := k.Exec("var cache = {big:true}", DefaultKernelTimeoutMs); !res.OK {
		t.Fatalf("预埋变量失败：%+v", res)
	}

	// 关掉 stdin 让内核自己收尾退出（两个 harness 都是「stdin EOF 即结束」）。
	if err := k.stdin.Close(); err != nil {
		t.Fatalf("关闭内核 stdin 失败：%v", err)
	}
	waitKernelExit(t, k)

	if _, err := k.Exec("cache", DefaultKernelTimeoutMs); err == nil {
		t.Fatalf("进程已退出，Exec 必须返回错误以便上层重建")
	}

	k2, restarted, err := ks.Acquire("n-kill", KernelNode, nil)
	if err != nil || !restarted {
		t.Fatalf("期望 restarted=true（让模型知道命名空间丢了），实际 restarted=%v err=%v", restarted, err)
	}
	if k2 == k {
		t.Fatalf("死亡进程不该继续复用")
	}
	res, _ := k2.Exec("cache", DefaultKernelTimeoutMs)
	if res.OK || !strings.Contains(res.Error, "cache is not defined") {
		t.Fatalf("重启后旧变量必须不存在，实际 %+v", res)
	}

	// restarted 由 ReplExecutor 补上，Render 必须给出「变量全部丢失」的警告。
	res.Restarted = true
	if warn := res.Render(); !strings.Contains(warn, "变量全部丢失") {
		t.Fatalf("重启应显式警告，实际 %q", warn)
	}
}

// waitKernelExit 等内核进程真正退出（子进程死后 stdout 写端全关，扫描协程关闭 channel）。
func waitKernelExit(t *testing.T, k *Kernel) {
	t.Helper()
	deadline := time.After(15 * time.Second)
	for {
		select {
		case _, ok := <-k.lines:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("内核进程未在 15s 内退出")
		}
	}
}

// TestKernelExecReportsProcessExit 进程退出（被 OOM 回收 / 自己崩了）后 channel 关闭：
// Exec 必须回「内核已退出」并带上 stderr 线索。用假管道确定性复现，不依赖 OS 级 Kill。
func TestKernelExecReportsProcessExit(t *testing.T) {
	lines := make(chan string)
	close(lines)
	stderr := &syncBuffer{}
	_, _ = stderr.Write([]byte("FATAL: out of memory\n"))
	k := &Kernel{kind: KernelNode, stdin: nopPipe{}, lines: lines, stderr: stderr, pid: 4242}

	res, err := k.Exec("1+1", 1000)
	if err == nil || !strings.Contains(err.Error(), "内核已退出") {
		t.Fatalf("应报「内核已退出」，实际 err=%v res=%+v", err, res)
	}
	if !strings.Contains(err.Error(), "out of memory") {
		t.Fatalf("错误里应带 stderr 线索供排查，实际 %v", err)
	}
	if !k.dead {
		t.Fatalf("退出的进程必须标记为死，否则下轮还会写进僵尸")
	}

	// 已 close 的内核（stdin 被置空）再提交：回错误而不是 nil panic。
	closed := &Kernel{kind: KernelNode, lines: make(chan string), stderr: &syncBuffer{}}
	if _, err := closed.Exec("1", 1000); err == nil {
		t.Fatalf("已关闭内核应返回错误而不是 panic")
	}
	// 标记为死但句柄还在：同样不能继续提交。
	marked := &Kernel{kind: KernelNode, stdin: nopPipe{}, lines: make(chan string), stderr: &syncBuffer{}, dead: true}
	if _, err := marked.Exec("1", 1000); err == nil {
		t.Fatalf("已判死的内核应返回错误")
	}
}

// nopPipe 写得进去、永不回内容的管道（对应「进程没了、响应流已关」）。
type nopPipe struct{}

func (nopPipe) Write(p []byte) (int, error) { return len(p), nil }
func (nopPipe) Close() error                { return nil }

// TestKernelStateCloseAllReleasesProcessesAndTempDir run 收尾必须还干净：
// 常驻进程泄漏在长任务（24h 参数档）里会攒成几十个 node/python。
func TestKernelStateCloseAllReleasesProcessesAndTempDir(t *testing.T) {
	ks := requireKernel(t, KernelNode)
	k, _, err := ks.Acquire("n-close", KernelNode, nil)
	if err != nil {
		t.Fatalf("Acquire 出错：%v", err)
	}
	dir := ks.dir
	if dir == "" {
		t.Fatalf("Acquire 后应已建好内核脚本目录")
	}
	if _, err := os.Stat(filepath.Join(dir, "kernel_harness.mjs")); err != nil {
		t.Fatalf("harness 应已落盘供解释器执行：%v", err)
	}
	ks.CloseAll()
	if len(ks.procs) != 0 {
		t.Fatalf("CloseAll 应清空内核池，实际 %d 个", len(ks.procs))
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("CloseAll 应删掉临时目录 %s，实际 stat=%v", dir, err)
	}
	ks.CloseAll() // 幂等
	if _, err := k.Exec("1", DefaultKernelTimeoutMs); err == nil {
		t.Fatalf("已关闭的内核不该继续接受提交")
	}
	// 关闭后同一池可再用（run 收尾后节点试跑的兜底路径）。
	if _, _, err := ks.Acquire("n-close", KernelNode, nil); err != nil {
		t.Fatalf("CloseAll 后应能重新起内核：%v", err)
	}
}

// TestPythonKernelPersistsNamespace Python 侧同款语义（本项目两个内核都得站得住）。
func TestPythonKernelPersistsNamespace(t *testing.T) {
	ks := requireKernel(t, KernelPython)
	k, _, err := ks.Acquire("n-py", KernelPython, nil)
	if err != nil {
		t.Fatalf("Acquire 出错：%v", err)
	}
	res, err := k.Exec("import math\nprint('ready')", DefaultKernelTimeoutMs)
	if err != nil {
		t.Fatalf("Exec 出错：%v", err)
	}
	// 多语句块按 exec 走，本身没有值（真 REPL 也一样）；stdout 必须照收。
	if !res.OK || !strings.Contains(res.Logs, "ready") || res.Value != "" {
		t.Fatalf("python 首轮应成功且只回 stdout，实际 %+v", res)
	}
	// 纯表达式才有返回值，且读得到上一轮 import 的东西。
	if res, _ = k.Exec("math.floor(7.9)", DefaultKernelTimeoutMs); !res.OK || res.Value != "7" {
		t.Fatalf("python 期望 => 7，实际 %+v", res)
	}
	// 语句块（无值）与表达式（有值）共用同一命名空间。
	if res, _ = k.Exec("rows = [1,2,3,4]", DefaultKernelTimeoutMs); !res.OK || res.Value != "" {
		t.Fatalf("赋值语句应成功且无返回值，实际 %+v", res)
	}
	if res, _ = k.Exec("sum(rows) * 10", DefaultKernelTimeoutMs); res.Value != "100" {
		t.Fatalf("跨请求变量应存活，实际 %+v", res)
	}
	if res, _ = k.Exec("undefined_name", DefaultKernelTimeoutMs); res.OK || !strings.Contains(res.Error, "NameError") {
		t.Fatalf("异常栈应回喂（含 NameError），实际 %+v", res)
	}
}

// TestErrorSummaryPicksActionableLine 异常摘要必须落到「错在哪」那一行：
// Node 栈首行是位置头、Python 栈首行是 Traceback 提示，两者喂回模型都毫无价值。
func TestErrorSummaryPicksActionableLine(t *testing.T) {
	cases := []struct{ in, want string }{
		{"repl.js:1\nnotDefinedAtAll\n^\n\nReferenceError: notDefinedAtAll is not defined\n    at repl.js:1:1",
			"ReferenceError: notDefinedAtAll is not defined"},
		{"Traceback (most recent call last):\n  File \"k.py\", line 1, in <module>\nNameError: name 'x' is not defined",
			"NameError: name 'x' is not defined"},
		{"SyntaxError: invalid syntax", "SyntaxError: invalid syntax"},
		{"某种非标准报错", "某种非标准报错"},
		{"", ""},
	}
	for _, c := range cases {
		if got := errorSummary(c.in); got != c.want {
			t.Fatalf("errorSummary(%q)=%q want %q", clip(c.in, 40), got, c.want)
		}
	}
}

// TestPythonKernelGoSideDeadlineKillsProcess python 内核内部没有超时机制（harness 是普通解释器），
// 卡死只能由 Go 侧到期强杀。这是 Exec 超时分支唯一的真实覆盖。
func TestPythonKernelGoSideDeadlineKillsProcess(t *testing.T) {
	ks := requireKernel(t, KernelPython)
	k, _, err := ks.Acquire("n-sleep", KernelPython, nil)
	if err != nil {
		t.Fatalf("Acquire 出错：%v", err)
	}
	started := time.Now()
	res, execErr := k.Exec("import time\ntime.sleep(30)", 1000)
	if execErr != nil {
		t.Fatalf("超时应对内返回观察而非抛错：%v", execErr)
	}
	if res.OK || !strings.Contains(res.Error, "强制重启") {
		t.Fatalf("期望「内核已被强制重启」，实际 %+v", res)
	}
	if spent := time.Since(started); spent > 15*time.Second {
		t.Fatalf("到期即杀进程，不该等 sleep 跑完，耗时 %v", spent)
	}
	if !k.dead {
		t.Fatalf("卡死内核必须标记为死，否则下轮会写进僵尸进程")
	}
	k2, restarted, err := ks.Acquire("n-sleep", KernelPython, nil)
	if err != nil || !restarted || k2 == k {
		t.Fatalf("期望换一个可用内核，实际 restarted=%v err=%v", restarted, err)
	}
	if res, _ = k2.Exec("6*7", DefaultKernelTimeoutMs); !res.OK || res.Value != "42" {
		t.Fatalf("重启后的内核应能执行，实际 %+v", res)
	}
}

// TestReplExecutorRunsRealCodeAcrossRounds 端到端锁住架构 8 的两件事：
//  1. ReplExecutor 在同一 ctx 上连跑两段代码，第二段读得到第一段的数据（跨画布回环的数据帧留在内核）；
//  2. 执行观察确实经 Inject 落到下游 model 的 userText——lastOutput 从不进上下文，
//     这条通路正是本项目反复出问题的地方。
func TestReplExecutorRunsRealCodeAcrossRounds(t *testing.T) {
	ctx, stub := injectCtx(loopdao.LoopNodeRepl, "n-repl", `{"kernel":"node"}`,
		[]string{"收到，我按这个结果继续"}, true)
	requireLiveKernel(t, ctx, KernelNode)

	ctx.SetLastOutput("```js\nconst frames = [12, 30];\nframes.reduce((a, b) => a + b, 0)\n```")
	out, finish, err := (&ReplExecutor{}).Execute(ctx)
	if err != nil || finish != "passed" {
		t.Fatalf("首轮期望 passed/nil，实际 %q/%v", finish, err)
	}
	if !strings.Contains(out, "=> 42") {
		t.Fatalf("首轮观察应含返回值，实际 %q", out)
	}
	if j := ctx.LastJudgeVal(); j == nil || !j.Pass || j.Skipped || j.Score < 100 {
		t.Fatalf("代码跑通应判 pass/满分，实际 %+v", j)
	}
	dir := ctx.Kernel.dir
	ctx.Step = 1

	// 第二轮：只引用上一轮的变量——只有真常驻内核才可能通过。
	ctx.SetLastOutput("```js\nframes[1] * 10\n```")
	out2, _, err := (&ReplExecutor{}).Execute(ctx)
	if err != nil {
		t.Fatalf("第二轮 Execute 出错：%v", err)
	}
	if !strings.Contains(out2, "=> 300") {
		t.Fatalf("第二轮应读到上一轮的 frames，实际 %q", out2)
	}
	if ctx.Kernel.dir != dir {
		t.Fatalf("同一节点不该重开目录（那意味着换了进程）")
	}
	if !strings.Contains(ctx.NodeRun.ResponseJSON, `"ok":true`) {
		t.Fatalf("应留下执行记录供 UI 查看，实际 %s", ctx.NodeRun.ResponseJSON)
	}

	// 观察必须进模型：repl 自身 0 调用，模型是唯一读者。
	before := *ctx.Calls
	asModel(ctx, "n-work")
	if _, _, err := (&ModelExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("model Execute 出错：%v", err)
	}
	if *ctx.Calls != before+1 {
		t.Fatalf("model 应产生 1 次调用，实际 %d", *ctx.Calls)
	}
	got := stub.prompts[len(stub.prompts)-1]
	if !strings.Contains(got, "=> 42") || !strings.Contains(got, "=> 300") {
		t.Fatalf("下游模型应收到两轮执行观察，实际 %q", got)
	}

	// 第三轮：代码报错 → 判定必须翻成 fail（branch 据此走修复边），异常栈进观察。
	// 回到 repl 节点本身（引擎里每个节点的 ctx.Node 各自独立，这里手工切回）。
	asNode(ctx, "n-repl", loopdao.LoopNodeRepl, `{"kernel":"node"}`)
	ctx.Step = 2
	ctx.SetLastOutput("```js\nnotDefinedAtAll\n```")
	out3, _, err := (&ReplExecutor{}).Execute(ctx)
	if err != nil {
		t.Fatalf("报错也该正常返回，实际 %v", err)
	}
	if !strings.Contains(out3, "异常") || !strings.Contains(out3, "notDefinedAtAll") {
		t.Fatalf("异常栈应回喂，实际 %q", out3)
	}
	j3 := ctx.LastJudgeVal()
	if j3 == nil || j3.Pass || j3.Skipped || j3.Score >= 100 {
		t.Fatalf("代码失败必须判 fail，实际 %+v", j3)
	}
	if len(j3.Issues) == 0 || !strings.Contains(j3.Issues[0], "ReferenceError") {
		t.Fatalf("issue 应是可行动的异常摘要（不是 repl.js:1 位置头），实际 %+v", j3)
	}
	if ctx.Reflect.AttemptsOf("n-repl") != 1 {
		t.Fatalf("失败应被反思层记 1 次归因，实际 %d", ctx.Reflect.AttemptsOf("n-repl"))
	}

	// 修复回环的输入：下一轮生成必须看到异常，否则「针对异常修复」只能空想。
	asModel(ctx, "n-fix")
	if _, _, err := (&ModelExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("修复轮 model Execute 出错：%v", err)
	}
	fix := stub.prompts[len(stub.prompts)-1]
	if !strings.Contains(fix, "notDefinedAtAll") {
		t.Fatalf("修复轮应收到异常线索，实际 %q", fix)
	}
}

// requireLiveKernel 给上下文装一个真内核池；本机缺解释器时跳过。
func requireLiveKernel(t *testing.T, ctx *NodeContext, kind string) {
	t.Helper()
	if firstWorkingInterpreter("node") == "" {
		t.Skip("本机无 node 解释器")
	}
	ks := NewKernelState()
	t.Cleanup(ks.CloseAll)
	ctx.Kernel = ks
}

// TestReplExecutorKernelFailureIsSkippedNotFailed 内核起不来 / 通信断掉属环境问题，
// 不是模型这段代码的缺陷 → 必须记 skipped，否则「修复代码」的回环会无解空转（R-16）。
func TestReplExecutorKernelFailureIsSkippedNotFailed(t *testing.T) {
	t.Run("启动失败", func(t *testing.T) {
		ctx, _ := injectCtx(loopdao.LoopNodeRepl, "n-repl", `{"kernel":"node"}`, nil, true)
		ctx.SetLastOutput("```js\n1+1\n```")
		ks := NewKernelState()
		ks.dirErr = errors.New("模拟：临时目录不可用")
		ctx.Kernel = ks

		out, finish, err := (&ReplExecutor{}).Execute(ctx)
		if err != nil || finish != "passed" {
			t.Fatalf("内核起不来不该让节点失败：%q/%v", finish, err)
		}
		if !strings.Contains(out, "内核启动失败") || !strings.Contains(*ctx.PendingInject, "内核启动失败") {
			t.Fatalf("故障原因应回喂下游，实际 out=%q inject=%q", out, *ctx.PendingInject)
		}
		if j := ctx.LastJudgeVal(); j == nil || !j.Skipped || !j.Pass {
			t.Fatalf("应记 skipped 且 skipped 归一为 Pass=true，实际 %+v", j)
		}
		if *ctx.Calls != 0 {
			t.Fatalf("repl 自身不调模型，实际 %d", *ctx.Calls)
		}
	})

	t.Run("通信失败", func(t *testing.T) {
		ctx, _ := injectCtx(loopdao.LoopNodeRepl, "n-repl", `{"kernel":"node"}`, nil, true)
		ctx.SetLastOutput("```js\n1+1\n```")
		ks := NewKernelState()
		// 池里放一个「看着活着但 stdin 写不动」的内核：进程被外部回收后的真实形态。
		// quit/waited 必须给全 —— 它进池后 CloseAll 会走一遍 closeLocked，那里要 close(quit)。
		broken := &Kernel{kind: KernelNode, stdin: errPipe{}, lines: make(chan string),
			stderr: &syncBuffer{}, pid: -1, quit: make(chan struct{}), waited: make(chan struct{})}
		ks.procs["n-repl"] = broken
		ctx.Kernel = ks
		t.Cleanup(ks.CloseAll)

		out, finish, err := (&ReplExecutor{}).Execute(ctx)
		if err != nil || finish != "passed" {
			t.Fatalf("内核通信失败不该让节点失败：%q/%v", finish, err)
		}
		if !strings.Contains(out, "内核执行失败") {
			t.Fatalf("应回喂通信故障，实际 %q", out)
		}
		if !broken.dead {
			t.Fatalf("写失败的进程应被标记为死，下一轮回环才能重建")
		}
		if j := ctx.LastJudgeVal(); j == nil || !j.Skipped || !j.Pass {
			t.Fatalf("应记 skipped，实际 %+v", j)
		}
	})
}

// errPipe 一个永远写失败的管道。
type errPipe struct{}

func (errPipe) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }
func (errPipe) Close() error              { return nil }

// TestFirstWorkingInterpreterProbesBeforeCaching 解释器探活：LookPath 命中不等于能跑
// （Windows 的 python3 占位程序即如此），必须逐个试起来、只缓存可用的那个。
func TestFirstWorkingInterpreterProbesBeforeCaching(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("本机无 node")
	}
	if got := firstWorkingInterpreter("definitely-not-an-interpreter-x", "node"); got == "" {
		t.Fatalf("候选里有可用项就该返回它")
	}
	// 全不可用 → 空串（repl 据此走 skipped，而不是起一个必死的进程）。
	if got := firstWorkingInterpreter("definitely-not-an-interpreter-x", "definitely-not-y"); got != "" {
		t.Fatalf("不存在的解释器应返回空串，实际 %q", got)
	}
	// 失败结果同样缓存：坏解释器不该每次提交都重试一遍。
	key := "definitely-not-an-interpreter-x\x00definitely-not-y"
	interpMu.Lock()
	cached, ok := interpCache[key]
	interpMu.Unlock()
	if !ok || cached != "" {
		t.Fatalf("不可用的候选串应被缓存为空串，实际 ok=%v value=%q", ok, cached)
	}
}
