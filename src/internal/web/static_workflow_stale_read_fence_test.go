package web

import (
	"strings"
	"testing"
)

// 第 20 轮两刀的判据：前端里「错误处理自己炸掉」与「读失败留着旧读数」。
// 这两类坏法都不会让任何一趟请求失败——请求确实失败了、toast 也确实弹过，
// 所以只能在 Go 侧把形状钉住：谁在哪个作用域、谁排在谁前面。

// wfBetweenN67 取两个锚点之间的那一段源码（起止各必须恰好出现一次，且起点在前）。
// 用它是因为「同一条语句在不在」不够——声明落在哪个作用域、闸排在赋值前还是后，才是这两刀打的形状。
func wfBetweenN67(t *testing.T, src, from, to string) string {
	t.Helper()
	if n := strings.Count(src, from); n != 1 {
		t.Fatalf("起点锚 %q 应恰好 1 处，实得 %d 处", from, n)
	}
	if n := strings.Count(src, to); n != 1 {
		t.Fatalf("终点锚 %q 应恰好 1 处，实得 %d 处", to, n)
	}
	i, j := strings.Index(src, from), strings.Index(src, to)
	if i > j {
		t.Fatalf("锚点顺序反了：起点 %d > 终点 %d", i, j)
	}
	return src[i:j]
}

// TestStatic_WorkerListFailureReachesTheDropdown 挡「catch 引用兄弟作用域的局部量」：
// sel 原本只声明在内层 fill 里，catch 那份写着同一个名字却取不到 ⇒ 运行期 ReferenceError，
// 而 wfSyncBindRow 的 p.catch(function () {}) 把这条 rejection 静静吞掉——
// 「员工列表加载失败：<病因>」那句从来没画上页，读失败与「一个员工也没有」又长回一模一样。
func TestStatic_WorkerListFailureReachesTheDropdown(t *testing.T) {
	src := readSplitShard(t, wfCanvasShard2)
	body := wfBetweenN67(t, src, "  function wfLoadWorkers() {", "  function wfOnWorkerChange() {")
	countNeedle(t, body, "var sel = $('#wfWorker');", 1)
	// fill 一条、catch 一条：元素不在时两支都得早退，而不是有一支炸在赋值上。
	countNeedle(t, body, "if (!sel) return null;", 2)
	// 失败态置过 disabled = true，成功那支必须收回 false：
	// 不收就是「一次坏读永久接管这个旋钮」（第 20 轮 e2e 抓到的第三刀）。
	countNeedle(t, body, "sel.disabled = false;", 1)
	if strings.Index(body, "sel.disabled = false;") > strings.Index(body, "var keep = wfEdit") {
		t.Fatalf("收回 disabled 那句不在 fill 里（落在取旧值之后）：异步回来的候选会先被禁用掉的控件托住")
	}
	decl := strings.Index(body, "var sel = $('#wfWorker');")
	fill := strings.Index(body, "function fill(list) {")
	if decl < 0 || fill < 0 || decl > fill {
		t.Fatalf("sel 的声明(%d)没提到 fill(%d) 外面：catch 拿不到它，整段错误处理会炸", decl, fill)
	}
	cat := strings.Index(body, ".catch(function (e) {")
	if cat < 0 {
		t.Fatalf("wfLoadWorkers 里没有 catch 支：那句病因给谁写？")
	}
	guard := strings.Index(body[cat:], "if (!sel) return null;")
	dis := strings.Index(body[cat:], "sel.disabled = true;")
	if guard < 0 || dis < 0 || guard > dis {
		t.Fatalf("catch 里那条闸(%d)必须排在 sel.disabled(%d) 之前", guard, dis)
	}
	// 整片文件只该有两枚现取（本函数 + 换员工那枚）；多一处就是有人把声明又抄回了 fill 里面。
	countNeedle(t, src, "var sel = $('#wfWorker');", 2)
}

// TestStatic_WorkflowListReadFailureClearsStaleTree 挡「读失败只弹一条 toast」：
// toast 散了以后左栏照旧是上一轮那棵树（连「上次：xxx」与两枚类别徽标上的数字都是旧的），
// 用户会照着一条可能已经被别处删掉的工作流去点。读失败与「一条工作流也没有」必须长得不一样。
func TestStatic_WorkflowListReadFailureClearsStaleTree(t *testing.T) {
	src := readSplitShard(t, wfCanvasShard2)
	countNeedle(t, src, "var wfWfsReadCause = '';", 1)
	load := wfBetweenN67(t, src, "  function wfLoadWfs() {", "  function wfRenderList() {")
	countNeedle(t, load, ".catch(fail);", 0)
	countNeedle(t, load, "wfWfsReadCause = (e && e.message)", 1)
	// 成功那支必须自己把标记清掉。这一条计数是承重的：只比顺序的话，
	// 那句被整段删掉时 Index 回 -1，比较照样成立（S36 第一版就是这么活的）。
	countNeedle(t, load, "wfWfsReadCause = '';", 1)
	countNeedle(t, load, "wfWfs = [];", 1)
	countNeedle(t, load, "wfRenderList();", 2)
	countNeedle(t, load, "fail(e);", 1)
	clear := strings.Index(load, "wfWfsReadCause = '';")
	take := strings.Index(load, "wfWfs = (d && d.workflows)")
	if clear < 0 || take < 0 || clear > take {
		t.Fatalf("成功那支没先清病因标记（清=%d 取数=%d）：下一次成功读还会画着上一条病因", clear, take)
	}
	render := wfBetweenN67(t, src, "  function wfRenderList() {", "  function wfFilterList(kw) {")
	countNeedle(t, render, "if (wfWfsReadCause) {", 1)
	countNeedle(t, render, "esc(wfWfsReadCause)", 1)
	// 病因那栏必须排在正常树之前：读失败直接 return，绝不走到 wfRenderTreeInto（那会画出上一轮那棵树）。
	// 树形渲染（含折叠态，记在 box._wfCollapsed）已迁到 16k 的 wfRenderTreeInto，这里只证「病因在前」。
	cause := strings.Index(render, "if (wfWfsReadCause) {")
	tree := strings.Index(render, "wfRenderTreeInto(box)")
	if cause < 0 || tree < 0 || cause > tree {
		t.Fatalf("病因那栏必须排在正常树之前，否则新旧两棵树的读数会叠在一起")
	}
	// 真正的折叠态仍读同一枚 box._wfCollapsed（16k 的 wfRenderTreeInto 内），没被重构掉。
	countNeedle(t, readSplitShard(t, wfTreeShard), "if (!box._wfCollapsed) box._wfCollapsed = {};", 1)
	// 正常空态那条线（wf-tempty）照旧在 16k 的「目录树为空」分支；读失败那一句另写 DISTINCT 的病因文案
	// （不借用空态的含糊措辞，两者共用 wf-tempty 样式、文案不同）——「读不出来」与「还没有工作流」必须分得开。
	countNeedle(t, readSplitShard(t, wfTreeShard), "wf-tempty", 1)
	countNeedle(t, src, "wf-tempty", 1)
}
