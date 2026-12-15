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

// TestStatic_WorkerListFailureReachesTheDropdown 挡「员工清单读不出来」被说成「没有员工」（第 20 轮 N-6 第三刀 → 批次 11 换形）。
//
// 旧形状里这一族钉的是「catch 引用兄弟作用域的局部量 sel」：那一枚常驻下拉没了以后，
// 同一个病换了长相——候选缓存留着上一轮那份、或者病因没记下，窗里那枚下拉就只剩
// 「（请选择员工）」，与「盘上真的一位员工都没有」一模一样。于是这一条改钉四问：
//  ① 失败那支既清缓存又记病因（留着旧候选就是拿一轮坏读冒充这一轮的名单）；
//  ② 成功那支把病因收回空串（否则一次坏读之后永远念着那句谎）；
//  ③ 拼候选时先看病因、后拼清单（顺序反了就是拿空清单冒充「读不出来」）；
//  ④ 窗里那句必填点名分两档（服务的锅 vs 让用户补一格）。
func TestStatic_WorkerListFailureReachesTheDropdown(t *testing.T) {
	src := readSplitShard(t, wfCanvasShard2)
	load := wfBetweenN67(t, src, "  function wfLoadWorkers() {", "  function wfWorkerOptsHtml(")
	ca := strings.Index(load, ".catch(function (e) {")
	if ca < 0 {
		t.Fatal("wfLoadWorkers 里没有 catch 支：那句病因给谁写？")
	}
	tail := load[ca:]
	if strings.Index(tail, "wfWorkers = [];") < 0 {
		t.Fatal("失败那支不作废缓存：坏读之后窗里念的还是上一轮那份名单，看着像「这一轮读到了」")
	}
	if strings.Index(tail, "wfWorkersCause = ") < 0 {
		t.Fatal("失败那支不记病因：窗里只能把「读不出来」说成「没有员工」")
	}
	if c := strings.Count(load[:ca], "wfWorkersCause = '';"); c != 1 {
		t.Errorf("成功那支收回病因那句出现 %d 次，应为 1：不收回就是一次坏读永久接管这句话", c)
	}

	opts := wfBetweenN67(t, src, "  function wfWorkerOptsHtml(", "  function wfShowHint(msg, kind) {")
	cause := strings.Index(opts, "if (wfWorkersCause) {")
	empty := strings.Index(opts, "（请选择员工）")
	if cause < 0 || empty < 0 || cause > empty {
		t.Fatalf("候选那格先看病因(%d)没排在空清单(%d)之前：读不出来会被画成「没有可选员工」", cause, empty)
	}
	// 编辑器里那枚常驻下拉整族删除：任何一片再现取它，就是第二把写者。
	for _, rel := range []string{wfCanvasShard2, "static/split/app.js/12-bind.js", "static/split/app.js/16k-workflow-tree.js"} {
		if c := strings.Count(readSplitShard(t, rel), "$('#wfWorker')"); c != 0 {
			t.Errorf("%s 里又现取 #wfWorker（%d 处）：那一枚控件已经不在这页上，取了就是绑空", rel, c)
		}
	}
	tree := readSplitShard(t, "static/split/app.js/16k-workflow-tree.js")
	if c := strings.Count(tree, "wfWorkersCause"); c < 2 {
		t.Errorf("窗里点名病因 %d 处，应至少 2（下拉里那一条 + 「确定」按下去那一档）：只念一处就是用户在窗里看着「确定」没反应", c)
	}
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
