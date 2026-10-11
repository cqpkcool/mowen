package web

// 工具调用折叠卡「实时流 = 刷新流」的契约围栏（docs/render-stream-consistency.md §7）。
//
// 失效形态（本仓库刚修掉的 D1/D3）：实时 tool_start/tool_end 与刷新 buildFromRows 各自拼一遍
// 工具卡 DOM，两边对 class 后缀、摘要截断、失败判据（缺 ok 算失败还是成功）的理解一点点分叉，
// 表现是同一次工具调用在运行中和刷新后长得不一样、甚至红绿相反。这类分叉不报错，只能靠围栏钉住
// 「三方共用同一对构建函数」这个结构本身。

import (
	"regexp"
	"strings"
	"testing"
)

// TestStaticToolCallCardSingleSource 工具折叠卡的两个消费方（实时 SSE 帧 / 刷新轨迹重建）
// 必须都经 buildToolCallInline，且轨迹路径上不得再出现第二处 toolcard DOM 拼装。
func TestStaticToolCallCardSingleSource(t *testing.T) {
	app := jsStripLineComments(readStatic(t, "app.js"))
	trace := jsStripLineComments(readStatic(t, "trace.js"))

	// ① 唯一出处与跨闭包接缝：app.js 导出、trace.js 按窗口钩子**调用**（脚本序 app.js 先加载）。
	//    注意钉的是调用点而不是标识符在场 —— `if (typeof window.__X === 'function')` 一行里
	//    钩子名自己就出现了一次，把调用短路成 `if (false)` 时按「名字查得到」判会假绿（变异 W1 抓空即此）。
	for _, wire := range []string{
		"window.__buildToolCallInline = buildToolCallInline;",
	} {
		if !strings.Contains(app, wire) {
			t.Fatalf("app.js 导出接缝换了写法：%s（trace.js 靠它与实时共用构建器）", wire)
		}
	}
	// 守卫与调用必须**相邻成对**：注释里也抄了一遍 `typeof window.__buildToolCallInline === 'function'`，
	// 只查标识符在场时把调用短路（守卫改成假条件、调用行删掉）围栏照样绿（变异 W1 第一轮就是这么漏的）。
	if !reHas(trace, `typeof window\.__buildToolCallInline === 'function'\s*\)\s*\{[\s\S]{0,160}window\.__buildToolCallInline\(it\)`) {
		t.Fatal("trace.js 的 __buildToolCallInline 守卫与调用不再成对在场 → 刷新侧回到各拼一遍（D1 复发）")
	}
	// __reasonPreview 接缝（导出 + 真调用）由 TestStaticReasonPreviewSingleSource 整条管，
	// 不在这里重复判 —— 同一条变异被两个用例先后 t.Fatal，变异验证会分不清归属。

	// ② 实时两帧：toolStart 用 running 半成品、toolEnd 用成品整行重建后原地替换。
	//    钉整段调用形状：改成「只改 class/文案」的旧原地变异路径就等于回到两边各拼一遍。
	for _, call := range []string{
		"var inline = buildToolCallInline(startT);",
		"var fresh = buildToolCallInline({ name: fname, args: pt.args || '', ok: d.ok, ms: d.ms, output: out || '' });",
	} {
		if !strings.Contains(app, call) {
			t.Fatalf("07-stream-frames 的 toolStart/toolEnd 不再调用该形状（唯一出处被绕开）：%s", call)
		}
	}

	// ③ 不得出现第二处 toolcard DOM 拼装：两文件里直接给元素挂 toolcard class 的，
	//    只允许 reasoning-card（思维链卡，另一条共用 reasonPreview 的形态）与平铺回退
	//    路径上那一处原地更新（toolEnd 的 body-append 分支——它没有刷新侧对应物，刻意保留）。
	//    轨迹折叠路径的终态整段走 ② 的 buildToolCallInline 重建，出现任何新的 className 写法即红。
	for name, src := range map[string]string{"app.js": app, "trace.js": trace} {
		for _, m := range regexp.MustCompile(`className\s*=\s*['"][^'"]*toolcard[^']*'?[^\n]*`).FindAllString(src, -1) {
			if strings.Contains(m, "reasoning-card") ||
				strings.HasPrefix(m, "className = 'toolcard ' + (d.ok === false ? 'fail' : 'ok');") {
				continue
			}
			t.Fatalf("%s 出现未被认领的 toolcard DOM 拼装：%s（工具卡必须由 buildToolCallInline 单点产出）", name, strings.TrimSpace(m))
		}
	}

	// ④ toolEnd 兜底倒序扫描也必须按「执行中…」识别共享构建器的半成品（判据同源）。
	if !strings.Contains(app, `.textContent === '执行中…'`) {
		t.Fatal("toolEnd 的 DOM 兜底不再识别「执行中…」（buildToolCallCard running 态的 tstate 文案变了就得同步这里）")
	}
}

// TestStaticToolCardOkTriState 卡片「失败」判据与 recorder 落库、trace.js 平铺文案三方同口径：
// 帧缺 ok = 成功（三态），任何一侧把「缺字段」读成 false 都会让老数据刷新后红绿翻转。
func TestStaticToolCardOkTriState(t *testing.T) {
	app := jsStripLineComments(readStatic(t, "app.js"))
	trace := jsStripLineComments(readStatic(t, "trace.js"))
	rec := readGo(t, "../web/handler/trace_recorder.go")

	if !reHas(rec, `if d\.Has\("ok"\) \{\s*\n\s*it\.Put\("ok", d\.Bool\("ok"\)\)`) {
		t.Fatal("recorder 不再按 d.Has(\"ok\") 三态落段：帧缺 ok 会被伪造成 false，刷新后卡片变红")
	}
	card := jsFn(t, app, "function buildToolCallCard(t) {")
	if !strings.Contains(card, "failed = !t.running && t.ok === false") {
		t.Fatalf("buildToolCallCard 的失败判据变了（须与 live toolEnd 的 d.ok === false、recorder 的 Has(\"ok\") 三方一致）：%s",
			contractSnippet(card, strings.Index(card, "failed")))
	}
	if !strings.Contains(trace, "it.ok === false") {
		t.Fatal("trace.js 信封段平铺文案（flatten 前身的 toolSegText）失败判据不再与卡构建器同形")
	}
	// 后端「节点执行明细」平铺走的 flattenTraceOutput 也必须同判据（成功/失败两个词只能由 === false 分岔）。
	flat := jsOrGoStrings(regexp.MustCompile(`(?s)func flattenTraceOutput\(.*?\n\}\n`).FindString(
		readGo(t, "../web/handler/worker_query_trace.go")))
	if strings.Join(flat, "|") == "" || !strings.Contains(strings.Join(flat, "|"), "失败") {
		t.Fatal("flattenTraceOutput 未产出「成功/失败」文案（判据或词汇变更需同步前端 toolSegText）")
	}
}

// TestStaticFinishLiveMdSyncFlush D5：done 收口前必须**同步**补渲染最后一条气泡的 markdown。
//
// 最后一个 delta 排的 md 慢路径走 rAF；若 done 帧先到，回调守卫（S.live !== lv）会跳过渲染，
// 气泡停在原始 markdown 上。此时若 history 安全网又拒绝覆盖（historyCoversDom=false），
// 这条分叉就永久留在屏幕上——刷新后同一句话却是渲染过的。摘掉这段同步收口即复发。
func TestStaticFinishLiveMdSyncFlush(t *testing.T) {
	app := readStatic(t, "app.js")
	if !reHas(app, `(?s)function finishLive\(d\) \{.{0,400}?if \(S\.live && S\.live\.text && S\.live\.bubble\) \{.{0,240}?lvd\._mdQueued = false;.{0,240}?if \(hasMd\(lvd\.text\)\) lvd\.bubble\.innerHTML = md\(lvd\.text\);`) {
		// 尾部钉**整条语句原文**：上一版只钉到 `hasMd(lvd.text)…innerHTML = md(...)`，
		// 中间插 `&& false` 把分支短路掉仍能匹配（变异 W8 第一轮就是这么假绿的）。
		t.Fatal("finishLive 入口不再无条件同步补渲染最后气泡（D5：尾帧 rAF 竞态会留下原始 markdown；安全网拒绝覆盖的路径将永远显示未渲染文本）")
	}
}

// TestStaticReasonPreviewSingleSource 推理摘要口径唯一：app.js 的 reasonPreview（120/117），
// trace.js 必须经窗口接缝取用，其兜底常量不得漂移。
func TestStaticReasonPreviewSingleSource(t *testing.T) {
	app := jsStripLineComments(readStatic(t, "app.js"))
	trace := jsStripLineComments(readStatic(t, "trace.js"))

	fn := jsFn(t, app, "function collapsePreview(text) {")
	if !strings.Contains(fn, "t.length > 120 ? t.slice(0, 117) + '...' : t") {
		t.Fatalf("collapsePreview 截断口径变了：%s（trace.js 兜底与历史数据展示要跟着同步）", contractSnippet(fn, strings.Index(fn, "length")))
	}
	// 摘要口径的唯一原语：reasonPreview（推理行）与 buildToolSummary（工具行）都必须薄封装委托，
	// 120/117 两个常量在 app.js 只允许出现在原语里一次。
	for _, header := range []string{"function reasonPreview(text) {", "function buildToolSummary(name, content) {"} {
		if body := jsFn(t, app, header); !strings.Contains(body, "collapsePreview(") {
			t.Fatalf("%s 不再经 collapsePreview（第三处手写截断 = 漂移种子）", header)
		}
	}
	// 全仓库只允许这一处定义 + trace.js 兜底一处同常量：第三处手写 117 就是在私设第二个口径。
	if n := strings.Count(app, "slice(0, 117)"); n != 1 {
		t.Fatalf("app.js 里 120/117 截断应只在 reasonPreview 出现一次，实际 %d 次（第三处摘要口径 = 漂移种子）", n)
	}
	if !strings.Contains(app, "window.__reasonPreview = reasonPreview;") {
		t.Fatal("app.js 的 __reasonPreview 导出接缝被摘除或改名 → trace.js 刷新侧拿不到统一摘要")
	}
	// 同 W1 的教训：typeof 探测行自带钩子名，须钉「探测 + 真调用」相邻成对。
	if !reHas(trace, `typeof window\.__reasonPreview === 'function'\s*\?\s*window\.__reasonPreview\(text\)`) {
		t.Fatal("trace.js 的 __reasonPreview 探测与真调用不再成对在场 → 刷新侧摘要接缝被短路（D3 复发）")
	}
	if n := strings.Count(trace, "slice(0, 117)"); n > 1 {
		t.Fatalf("trace.js 里手写 117 截断出现 %d 次（接缝兜底只允许 1 次）", n)
	}
	// 实时 onReasoning 与刷新 buildReasoningInline 的标签前缀同源（两侧都写「推理 <preview>」）。
	if !strings.Contains(app, "'推理 ' + reasonPreview(") {
		t.Fatal("实时推理折叠行标签不再经 reasonPreview（回到各截各的 80/120 就是 D3 复发）")
	}
	if !strings.Contains(trace, "label.textContent = '推理 ' + preview;") {
		t.Fatal("刷新侧重建推理行的标签接线变了")
	}
}
