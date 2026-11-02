package web

import (
	"strings"
	"testing"
)

// 画布编辑器那两枚下拉（员工 / agentloop）所在的分片。
const wfDropdownShard = "static/split/app.js/16f-workflow.js"

// TestStatic_WorkflowDropdownFailuresAreNamed 钉住「读失败被画成没有数据」这一族的形状：
// 员工列表读不出来时下拉只剩「（未绑定）」，用户会去新建员工，而该核的是服务；
// agentloop 两份读失败时那句「该员工暂无可选 agentloop」是对员工的断言，却是我们没读到。
// 两处必须各自点名，而「真读到空清单」那句原话不许一起删掉——它是唯一能让用户相信「确实没配画布」的话。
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

	// ③ agentloop 那一支：失败标记要能在 then 里认出来，且「暂无可选」只许在真读到空清单时说。
	if n := strings.Count(src, "wfErr"); n < 3 {
		t.Fatalf("两份并行读的失败标记只剩 %d 处（错误被丢回 [] 就等于没发生）", n)
	}
	if !strings.Contains(src, "wfBindHint(failed ? 'agentloop 清单读不出来：'") {
		// 只钉「有这句话」不够：那句挂在三元表达式的哪一支才是病灶——永远走另一支时，读失败仍被说成「这个员工没画布」。
		t.Fatal("「agentloop 清单读不出来」那一句不是由 failed 把关的（读失败与真读到空清单又并成一支）")
	}
	if !strings.Contains(src, "该员工暂无可选 agentloop") {
		t.Fatal("真读到空清单那句原话被删了：读失败与「这个员工没画布」又不能区分了")
	}
	if !strings.Contains(src, "Array.isArray(r[0])") {
		t.Fatal("失败支回的是标记对象而不是数组，没做 Array.isArray 就把对象当清单去 map")
	}
}
