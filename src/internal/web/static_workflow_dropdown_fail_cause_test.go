package web

import (
	"strings"
	"testing"
)

// 画布编辑器绑定行那枚员工下拉所在的分片。
const wfDropdownShard = "static/split/app.js/16f-workflow.js"

// TestStatic_WorkflowDropdownFailuresAreNamed 钉住「读失败被画成没有数据」这一族的形状：
// 员工列表读不出来时下拉只剩「（未绑定）」，用户会去新建员工，而该核的是服务。
// 第二枚 agentloop 下拉连同它的「清单读不出来」那一句已于 2026-11-05 整族删除（运行期没人读），
// 员工这一支的三条判据原样保留。
func TestStatic_WorkflowDropdownFailuresAreNamed(t *testing.T) {
	src := readSplitShard(t, wfDropdownShard)

	// ① 光秃秃的失败支（丢错误对象）一处都不许留。
	for _, degenerate := range []string{
		"}).catch(function () { return fill([]); })",
		"}).catch(function () { return []; })",
	} {
		if n := strings.Count(src, degenerate); n != 0 {
			t.Fatalf("下拉的失败支又退回不点名（%s 命中 %d 处）", degenerate, n)
		}
	}

	// ② 员工那一支：收参数、带病因、并显式禁用（读不出来时不许让人以为可以选）。
	worker := "（员工列表加载失败："
	i := strings.Index(src, worker)
	if i < 0 {
		t.Fatal("员工下拉没有「加载失败：<病因>」那一句——后端 500 里点名的病因没走到人眼前")
	}
	start := strings.LastIndex(src[:i], ".catch(function (e) {")
	if start < 0 {
		t.Fatal("员工下拉那一支没接住错误对象（`.catch(function (e)` 不在）")
	}
	end := i + 260
	if end > len(src) {
		end = len(src)
	}
	seg := src[start:end]
	if !strings.Contains(seg, "e && e.message") {
		t.Fatal("员工下拉那句病因不是从错误对象取的（等于还是空话）")
	}
	if !strings.Contains(seg, "sel.disabled = true") {
		t.Fatal("读失败时下拉仍可点：选中值会被当成「不绑定员工」存下去")
	}
}
