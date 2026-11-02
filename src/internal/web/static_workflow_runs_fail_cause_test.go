package web

import (
	"strings"
	"testing"
)

// 运行记录那条读失败的分片（拆本后的单一读者在这）。
const wfRunsShard = "static/split/app.js/16f-workflow.js"

// TestStatic_WorkflowRunsFailureRendersServerCause 钉住「运行记录」读失败那一句的形状：
// 后端 `h.runs` 在读失败时回 500 `WORKFLOW_RUNS_FAILED` 并带原始错误，前端必须把那句病因画上页——
// 光秃秃的「运行记录加载失败」会把「这一页没读出来」显示成「这条工作流没跑过」（口径②：降级要点名）。
// 判据读分片原文，不靠 e2e 才看得见：窗口里要同时有收参数的 `.catch(function (e)` 与 `e && e.message`，
// 且退化形状（不带冒号、不接病因的那句）必须一处都不在。
func TestStatic_WorkflowRunsFailureRendersServerCause(t *testing.T) {
	src := readSplitShard(t, wfRunsShard)
	if n := strings.Count(src, "运行记录加载失败</div>"); n != 0 {
		t.Fatalf("读失败那句又退回不点名的光秃秃文案（命中 %d 处）", n)
	}
	i := strings.Index(src, "运行记录加载失败：")
	if i < 0 {
		t.Fatal("页面上没有「运行记录加载失败：<病因>」那一句——后端点名的病因没走到人眼前")
	}
	// 窗口按锚点切，不按固定字节半径：中间那几行中文注释一枚就吃掉三十来字节，写死 120 会把
	// `.catch` 那行甩在窗口外（判据自己坏掉，不是产品坏）。
	ci := strings.LastIndex(src[:i], "}).catch(function (e) {")
	if ci < 0 {
		t.Fatal("失败支没有接住错误对象（`.catch(function (e)` 不在）——病因拿不到，页面上只剩一句「加载失败」")
	}
	if gap := i - ci; gap > 900 {
		t.Fatalf("失败支与那句文案隔了 %d 字节，窗口已失去意义（这一支大概被拆到别处了）", gap)
	}
	head := src[ci:i]
	if !strings.Contains(head, "}).catch(function (e) {") {
		t.Fatalf("失败支那一支的开头读不出来（命中 %s）", "}).catch(function (e) {")
	}
	// 病因是拼在文案后面的那一截（`+ esc((e && e.message) || '服务未响应') +`），所以按顺序钉：
	// catch 收参数 → 那句冒号文案 → 拿到错误对象的 message。少了第三段，页面上只有半句「加载失败：」。
	mi := strings.Index(src[i:], "e && e.message")
	if mi < 0 {
		t.Fatal("那句文案后面没接 `e && e.message`——后端点名的病因被丢在回包里")
	}
	if mi > 200 {
		t.Fatalf("文案与病因之间隔了 %d 字节，这一支大概已经不是拼接的那一句", mi)
	}
	if !strings.Contains(src[i:i+mi], "esc(") {
		t.Fatal("病因没走 `esc()`——服务端原文直接进 innerHTML")
	}
}
