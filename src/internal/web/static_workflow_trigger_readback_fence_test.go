package web

import (
	"strings"
	"testing"
)

// 第 21 轮 N-5 的盘上围栏：cron「写法合法、日历上却找不到那一天」（如 2 月 30 日）时，
// 「这一条为什么不会自动触发」必须一路带到画布上。这条链有三处，断在任何一处的外观都一样——
// 填了表达式、界面什么都没说、后台一次没跑，而用户只能读成「还没到点」：
//   后端不发字段（workflow_handler_cause_envelope_test.go 已挡）
//   前端接了字段却不画（本文件第一、二条）
//   画了但没有可见的病因样式（本文件第三条）
//
// 这里只钉形状：谁在哪个作用域、病因行挂在哪根 class、健康那支带不带病因。像素归 e2e 第 19 节。

const (
	// 自动触发读数回带所在的两枚分片（CSS 那枚只借文字色，不新增布局规则）。
	wfTriggerCSSShard = "static/split/style.css/23-workflow.css"
	wfThemeCSSShard   = "static/split/style.css/01-base-theme-forms.css"
)

// TestStatic_TriggerCauseLineIsPaintedOnlyWhenThereIsOne 病因那行必须是「有条件挂上」的：
// 少一层 if 就是每一次健康读都带着一条橙色警告（口径②的另一半——退化要看得见，
// 没退化不许装看得见）；整个 if 被删掉则是永远不画，读失败又缩回「和没到点一个样」。
func TestStatic_TriggerCauseLineIsPaintedOnlyWhenThereIsOne(t *testing.T) {
	src := readSplitShard(t, wfCanvasShard2)
	body := wfBetweenN67(t, src, "  function wfTriggerReadbackHtml() {", "  function wfRenderNodePopBody(node) {")
	countNeedle(t, src, "function wfTriggerReadbackHtml() {", 1)
	countNeedle(t, body, "id=\"wfTrigReadback\"", 1)
	countNeedle(t, body, "id=\"wfTrigCause\"", 1)
	// 病因只从后端带过来的那格取（前端不许自己重算 cron：两处各算一份迟早分叉）。
	countNeedle(t, body, "var cause = (wfEdit && wfEdit.nextRunCause) || '';", 1)
	// 承重那条：整段带 if 的形状恰好一处。写成两条独立计数时，「if 没了、语句留下」会两支都绿。
	countNeedle(t, body, "if (cause) html += '<div class=\"wf-nc-note wf-trig-cause\"", 1)
	countNeedle(t, body, "esc(cause)", 1)
	base := strings.Index(body, "var html = '<div class=\"wf-nc-note\" id=\"wfTrigReadback\"")
	take := strings.Index(body, "var cause = ")
	gated := strings.Index(body, "if (cause) html +=")
	if base < 0 || take < 0 || gated < 0 {
		t.Fatalf("读数回带三段缺一（基础行=%d 取病因=%d 条件挂=%d）", base, take, gated)
	}
	if base > take || take > gated {
		t.Fatalf("顺序应为 基础行(%d)→取病因(%d)→条件挂(%d)", base, take, gated)
	}
	// 「排不出点」也要有话可说：下次触发为 0 时不许画 0 或空串。
	countNeedle(t, body, "var at = Number(wfEdit && wfEdit.nextRunAt) || 0;", 1)
	countNeedle(t, body, "at > 0 ? esc(fmtTime(at)) : esc(", 1)
}

// TestStatic_TriggerReadbackIsCarriedAndRendered 挡「字段接到了但没画进自动触发那一格」：
// 落点必须在 #wfAutoWrap 里——挂在外面就是一条常驻文本，用户切回「手动触发」还看见「下次自动触发：…」，
// 而那条读数此时根本不该存在。
func TestStatic_TriggerReadbackIsCarriedAndRendered(t *testing.T) {
	src := readSplitShard(t, wfCanvasShard2)
	// 接字段：从工作流读回那一格。批次 11 之后编辑器状态只有这一个出生地——
	// 「新建」先把行 POST 进库、再 wfSelectWf 读回来，所以连新建的空白板也走这条读回，
	// nextRunAt/nextRunCause 由这同一处补空串，不会再出现「另一个构造点漏了初值」的 undefined。
	countNeedle(t, src, "wfEdit = wfParseFromWf(t);", 1)
	// 16k 里再出现一枚手拼的 wfEdit 就是第二个写者：它绕开读回，那两格初值只能自己抄一遍。
	countNeedle(t, readSplitShard(t, wfTreeShard), "wfEdit = {", 0)
	countNeedle(t, src, "nextRunCause: t.nextRunCause || '',", 1)
	pop := wfBetweenN67(t, src, "  function wfRenderNodePopBody(node) {", "  function wfSave() {")
	countNeedle(t, pop, "wfTriggerReadbackHtml() +", 1)
	wrap := strings.Index(pop, "<div id=\"wfAutoWrap\"")
	call := strings.Index(pop, "wfTriggerReadbackHtml() +")
	tail := strings.Index(pop, "if (typeof wfNodePopExtraHtml === 'function')")
	if wrap < 0 || call < 0 || tail < 0 {
		t.Fatalf("自动触发格(%d)/回带调用(%d)/属性弹窗尾部锚(%d)缺一：回带没画进属性弹窗", wrap, call, tail)
	}
	if wrap > call || call > tail {
		t.Fatalf("回带必须落在 wfAutoWrap(%d) 与属性弹窗尾部(%d) 之间，实得调用位 %d", wrap, tail, call)
	}
}

// TestStatic_TriggerCauseRowHasItsOwnColor 挡「画了，但和正常说明行一模一样」：
// 病因只借文字色示警（不新增布局规则），所以 class 与那条颜色规则、以及 --warning 这个 token
// 的本体定义，三处缺一都会让「读不出来」和「还没到点」重新长成同一个样子。
func TestStatic_TriggerCauseRowHasItsOwnColor(t *testing.T) {
	css := readSplitShard(t, wfTriggerCSSShard)
	countNeedle(t, css, ".wf-trig-cause { color: var(--warning); }", 1)
	// 颜色 token 必须真有其人：用了未定义变量时 CSS 静默回落继承色，界面照样「说完了」但没人看得出。
	theme := readSplitShard(t, wfThemeCSSShard)
	countNeedle(t, theme, "--warning:", 1)
	// 花注释配平：一条没关上的 /* 会把它下面所有规则一起吞掉（第 20 轮那本台账抓过同族）。
	if n := strings.Count(css, "/*"); n != strings.Count(css, "*/") || n == 0 {
		t.Fatalf("CSS 分片注释不配平：%d 枚 /* 对 %d 枚 */", n, strings.Count(css, "*/"))
	}
}
