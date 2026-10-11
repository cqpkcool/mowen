package web

// 「上下文用量」那一格的前端契约（方案 docs/context-compression-redesign.md §4 / §5）。
//
// 后端那一行读数（messages_compactions）改成一次主键查询之后，前端剩下的唯一职责是**如实排版**。
// 这里钉的四类失效形态，全部是这张读面历史上真出过的样子：
//   1. 拿不到读数就退回本地估算——面板上看不出那是兜底数，于是判据也以为量到了东西；
//   2. 把「没有读数」排成 0（0 是量出来就是 0，两回事）；
//   3. 分母用 maxTokens × 2.5 换算的字符容量，与 token 列两套口径并排；
//   4. 说明文案描述的是已经退场的实现（`MessageBuilder.buildDetailed` / `charBudget` 那一条链）。
//
// 断言全部限定在函数体/规则内（jsTopFunc / cssRule），别处出现同样字面串不能替它过关。
//
// 2026-09-24 用户裁定「弹窗宽度定为 300px，让悬停窗体接管交互」之后，读面只剩一扇：
// dock 里那份「上下文用量」面板整节删除，分类详情 / 消息构建说明 / 按分类手工压缩三个交互
// 全部搬到 #ctxGaugePop 上。于是这一格里最难的失效形态换成了**同一段排版的两个副本**：
// 窗体若自己手写一份 HTML，面板改一处文案就从此不说同一句话——所以下面既钉「窗体是 renderCtxUsage
// 的调用者」，也钉「renderCtxUsage 不再有只读分支」（没有第二个宿主需要被降级成只读了）。
//
// 2026-09-25 用户裁定删掉「消息构建说明」整扇弹窗（含四张 tab、按分类手工压缩按钮、
// 文本对比窗体与后端 compress-context 接口）：悬停窗体上剩下的唯一交互是分类详情。
// 删除后的守卫是反向的——那些 DOM / 函数 / 路由字面串不得在任何一侧复活（goneCtxClasses 与
// TestStaticCtxUsageBuildInfoDialogIsGone）。

import (
	"regexp"
	"strings"
	"testing"
)

// goneCtxClasses 已无生产者的 DOM：前五+中三项随快照包 / 2026-09-24 那一刀退场（dock 面板整节删除、
// 窗体接管交互），后五项随 2026-09-25 删「消息构建说明」整扇弹窗退场（含手工压缩按钮与文本对比窗体）。
// 样式规则要一并摘掉，否则 style.css 里留下无生产者的类；而说明性注释里也不许再写出这些字面串
// ——本围栏把 *.go 与 CSS 都当语料，注释里的一句「它专用的 .ctx-loading」就是一个生产者。
var goneCtxClasses = []string{
	"ctx-sub-list", "ctx-sub-item", "ctx-sub-name", "ctx-sub-pct", "ctx-sub-chars",
	"ctx-dock-body", "ctx-loading", "ctx-pop-hint",
	"ctx-build-info-modal", "ctx-build-info-row", "cbi-compress-btn",
	"ctx-text-compare-modal", "ctc-panel",
}

// TestStaticCtxUsageHasNoLocalFallbackEstimate 读数不可用时只显示「不可用」，绝不本地估算。
func TestStaticCtxUsageHasNoLocalFallbackEstimate(t *testing.T) {
	app := readStatic(t, "app.js")
	load := jsTopFunc(t, app, "function loadCtxUsage() {")
	if !strings.Contains(load, "catch") {
		t.Fatal("loadCtxUsage 已不再处理失败分支：请求出错时面板会永远停在「加载中…」")
	}
	if strings.Contains(load, "estimateCtxUsage(") {
		t.Fatal("loadCtxUsage 又回落本地估算：兜底数在面板上长得和实测一模一样，正是方案 §1 V-4 的复发点")
	}
	if !strings.Contains(load, "读数不可用") {
		t.Fatalf("loadCtxUsage 失败分支必须如实说明「读数不可用」，got:\n%s", load)
	}
	// 兜底估算的本体不得以"暂时没人调用"的形式留在仓库里。
	if strings.Contains(app, "function estimateCtxUsage") {
		t.Fatal("estimateCtxUsage 又回来了：新表一行读全之后它没有存在理由")
	}
}

// TestStaticCtxUsageRendersAvailabilityAndNull 无读数走 available 判据，null 那一格排成「无读数」。
func TestStaticCtxUsageRendersAvailabilityAndNull(t *testing.T) {
	app := readStatic(t, "app.js")
	render := jsTopFunc(t, app, "function renderCtxUsage(d, host) {")
	if !strings.Contains(render, "!d.available") {
		t.Fatal("renderCtxUsage 不再以 available 为准（旧写法 !d.totalTokens 会把「还没读数」和「窗口是 0」混成同一种空态）")
	}
	if strings.Contains(render, "已存储") {
		t.Fatal("「已存储 N tokens」这一格不得回来：旧口径只数 messages 表的字符，与判据不是同一个数（方案 §1）")
	}
	// null 与 0 分工：pct 与 tokens 各是一格，各钉**自己那一行**。
	// 不能只 Contains("无读数")：上面「实际发送无读数 · 」那一行也含这三个字，
	// 分类行退回 0 tokens 时会被它盖住（变异 J2 第一次就是这么溜过去的）。
	if !strings.Contains(render, `c.tokens != null ? fmtChars(c.tokens) + ' tokens' : '无读数'`) {
		t.Fatal("tokens 为 null 的分类行不再显示「无读数」：会被读成「量出来就是 0 tokens」")
	}
	// pct 那一格是**另一条独立播报**，必须单独钉：只查 tokens 那一行的话，pct 退回 0.0% 没人管。
	// 源码里 else 分支写的是 \u2014 转义，两种破折号写法都认。
	if !regexp.MustCompile(`c\.pct != null \? c\.pct\.toFixed\(1\) \+ '%' : '(\\u2014|—)'`).MatchString(render) {
		t.Fatal("pct 为 null 的分类行不再显示破折号：会被读成「量出来就是 0%」")
	}
	// 自证断言 1 的可见性：Σ分段 ≠ 总量时必须有异常标记这一支。
	if !strings.Contains(render, "segmentsOk") {
		t.Fatal("renderCtxUsage 不再读 segmentsOk：分段与总量对不上时面板会各说各话")
	}
	// 估算误差只在两条读数出自同一轮时才成立。判据要跨过两行：守卫在 if 上，文案在块内，
	// 所以钉「这段守卫里长出了估算误差」，而不是要求它们同一行（那样一改排版就假红）。
	if !regexp.MustCompile(`(?s)if \(comp\.count > 0 && estAfter > 0 && sentTok > 0\) \{.*?估算误差`).MatchString(render) {
		t.Fatalf("「估算误差」不再由「三条同轮读数齐了」这段守卫包着：缺任一条就不该报差，不能拿旧值凑")
	}
}

// TestStaticCtxUsagePercentUsesTokenDenominator 占比分母必须是当次落库的窗口 token，
// 不得再出现「字符容量 = maxTokens × 2.5」这套第三口径。
func TestStaticCtxUsagePercentUsesTokenDenominator(t *testing.T) {
	app := readStatic(t, "app.js")
	popup := jsTopFunc(t, app, "function openCtxCatPopup(idx) {")
	if strings.Contains(popup, "2.5") || strings.Contains(popup, "maxChars") {
		t.Fatalf("分类详情的公式又用回字符换算分母（与顶部不同口径 ⇒ 两格各说各话）:\n%s", popup)
	}
	if !strings.Contains(popup, "tokens / ") || !strings.Contains(popup, "当次窗口") {
		t.Fatalf("分类详情的公式应写成「分段 tokens ÷ 当次窗口 tokens」:\n%s", popup)
	}
	// 参数来源表必须点名真配置键，不能再写 ai.context.maxTokens 的默认值 + charToToken 那三行假来源。
	if strings.Contains(popup, "charToToken") {
		t.Fatal("参数来源里不得再出现 charToToken：全仓只剩「真 usage」与「一个估算器」两套数")
	}
	for _, key := range []string{"ai.context.maxTokens", "ai.context.compactTriggerPercent", "ai.context.tokenBudget"} {
		if !strings.Contains(popup, key) {
			t.Fatalf("参数来源应点名真配置项 %s（否则读数没法追溯到旋钮）", key)
		}
	}
}

// TestStaticCtxUsageBuildInfoDialogIsGone 「消息构建说明」整扇弹窗（含四张 tab、按分类手工压缩、
// 文本对比窗体）与后端 compress-context 接口已于 2026-09-25 按用户裁定删除。
// 这里反向钉住删除本身：任何一侧单独复活（前端长回按钮、后端长回路由）都会让点击落到 404/死 DOM 上。
func TestStaticCtxUsageBuildInfoDialogIsGone(t *testing.T) {
	app := readStatic(t, "app.js")
	for _, gone := range []string{
		"openCtxBuildInfoPopup", "closeCtxBuildInfoPopup", "cbiCompressAndShowText",
		"openTextCompareModal", "applyCtxCompress", "markCbiCompressed",
		"ctxBuildInfoRow", "ctxBuildInfoModal", "data-cbi-cat", "消息构建说明", "compress-context",
	} {
		if strings.Contains(app, gone) {
			t.Fatalf("app.js 里又出现 %q：这套「消息构建说明」交互已整链删除，单独复活前端只会点到 404 或死 DOM", gone)
		}
	}
	goSrc := readGo(t, "handler/worker_query_handler.go")
	for _, gone := range []string{"compressContext", "snapshotCategoryStats", "simulateProjectedAfter", "compress-context"} {
		if strings.Contains(goSrc, gone) {
			t.Fatalf("worker_query_handler.go 里又出现 %q：前端已无任何调用者，这条接口是零读面的写库通道", gone)
		}
	}
}

// TestStaticCtxUsageNoDeadSubClasses 已退场的 DOM 两侧都要摘干净：JS/CSS 里不得再出现，
// index.html 里也不得留着那两枚只服务于 dock 面板的元素（面板没了，它们是纯死 markup）。
func TestStaticCtxUsageNoDeadSubClasses(t *testing.T) {
	app := readStatic(t, "app.js")
	css := readStatic(t, "style.css")
	for _, cls := range goneCtxClasses {
		if strings.Contains(app, cls) {
			t.Fatalf("app.js 里又出现了 %s：后端已不再返回 sub 那层，生产者不存在", cls)
		}
		if strings.Contains(css, "."+cls) {
			t.Fatalf("style.css 里残留 .%s：它已无生产者（死 CSS 不得复活）", cls)
		}
	}
	html := readStatic(t, "index.html")
	for _, id := range []string{"ctxDockBody", "btnReloadCtxUsage", `data-acc="context"`} {
		if strings.Contains(html, id) {
			t.Fatalf("index.html 里残留 %s：「上下文用量」那一节已整节删除，悬停窗体是唯一读面", id)
		}
	}
	for _, sym := range []string{"ctxDockBody", "btnReloadCtxUsage", "openCtxDockFromGauge"} {
		if strings.Contains(app, sym) {
			t.Fatalf("app.js 里残留 %s：它引用的那节 DOM 已经不存在，点到就是一句 TypeError", sym)
		}
	}
}

// ------------------------------------------------------------ 输入框行右端那枚进度条（2026-09-24）
//
// 面板有了缩略版（#ctxGauge + 悬停窗体）之后，多出一类比「面板自己」更难的坑：两处显示同一份读数，
// 于是任何一条口径都可以只在一侧生效。下面七条围栏全部围绕「同源」二字：
// 请求同源（带 sessionId）、排版同源（窗体调 renderCtxUsage，不另写一份 HTML）、
// 分档同源（阈值只住 ctxLevel 一处）、配色同源（.low/.mid/.high 一条规则点名两处）、
// 三态同源（没有读数画灰「—」，不画 0%）、DOM 结构（本体每次整段重建，窗体必须是它的兄弟）、
// 取数时机同源（什么时候发这一次请求，只有一个地方说了算）。
//
// 后两条里还藏着「唯一读面」这一刀带来的两个新坑，两条都只在 CSS 里、编译与测试都看不见：
// 窗体宽到 420px 会横着盖住半条对话（用户据此把宽度定死 300px），而芯片与窗体之间那 6px 缝隙
// 不属于任何一个元素——指针穿过缝隙的那一刻 :hover 就掉了，窗体在人还没碰到它之前收起，
// 「接管交互」四字直接落空。最后一条钉住新的取数时机，并要求旧的 dock 委托链零残留。

// TestStaticCtxUsageRequestCarriesSession 拉读数必须带上当前会话：后端缺该参数时回落 default 会话。
func TestStaticCtxUsageRequestCarriesSession(t *testing.T) {
	load := jsTopFunc(t, readStatic(t, "app.js"), "function loadCtxUsage() {")
	if !strings.Contains(load, "'/context-usage?sessionId='") || !strings.Contains(load, "encodeURIComponent(S.sessionId") {
		t.Fatal("loadCtxUsage 不再把 sessionId 带进查询串：面板与进度条会永远显示 default 会话的用量")
	}
	// 三条出口都要喂进度条：进门前（避免每 1.5s 闪空窗）、回包、失败。
	for _, want := range []string{"paintCtxGauge(S_ctxUsage);", "paintCtxGauge(d);", "paintCtxGauge(null);"} {
		if !strings.Contains(load, want) {
			t.Fatalf("loadCtxUsage 缺 %s：请求失败时进度条会停在旧读数上，看起来像读数还在涨", want)
		}
	}
}

// TestStaticCtxGaugePopReusesPanelLayout 悬停窗体必须是那份排版的唯一宿主，不是第二份排版。
//
// 语料级不变量（不是函数内 Contains）：这是唯一能抓住「在窗体里手写一份 HTML」的写法——
// 那种改法会让 syncCtxGaugePop 里一个 ctx-pct 都不出现，只在函数内断言照样绿。
//
// 2026-09-24 改判：dock 面板删掉之后 renderCtxUsage 只剩一个调用者，于是它那个「只读」参数
// 也一起删了。这里因此反向钉一次「interactive 这个概念不许回来」——它一旦回来，
// 下一句「窗体里点不动」就有了合法的藏身处（那些交互正是靠它被跳过整个绑定段的）。
func TestStaticCtxGaugePopReusesPanelLayout(t *testing.T) {
	app := readStatic(t, "app.js")
	pop := jsTopFunc(t, app, "function syncCtxGaugePop(d, mine) {")
	if !strings.Contains(pop, "renderCtxUsage(d, pop)") {
		t.Fatal("悬停窗体不再走 renderCtxUsage(d, pop)：读数排版长出了第二份真相，两处早晚分叉")
	}
	// 窗体自己只许写空态那一行；写出第二行 ctx-* 排版就是分叉的第一步。
	if n := strings.Count(pop, `<div class="ctx-`); n > 1 {
		t.Fatalf("syncCtxGaugePop 手写了 %d 行 ctx-* 排版（只许空态那 1 行）：面板改一处文案，窗体从此不说同一句话", n)
	}
	// 空态要真的走 ctxEmptyText 那一个出处：进度带的 title 与窗体的那一行必须同一句话。
	if !strings.Contains(pop, "ctxEmptyText(mine, d)") {
		t.Fatal("syncCtxGaugePop 的空态不再复用 ctxEmptyText：芯片 title 说「正在读取」、窗体说「没有读数」，同一格两种说法")
	}
	render := jsTopFunc(t, app, "function renderCtxUsage(d, host) {")
	// 「大百分比」那一行在 render 里有两行源码（有读数/无读数各一支），所以判据是「一处都不许落在 render 之外」，
	// 而不是「全文件只出现一次」——后者会被这个 if/else 自己撞红。
	inRender := strings.Count(render, `<div class="ctx-pct">`)
	if inRender < 1 {
		t.Fatal("renderCtxUsage 不再产出「大百分比」那一行：面板与窗体都会没有主读数")
	}
	if n := strings.Count(app, `<div class="ctx-pct">`); n != inRender {
		t.Fatalf("app.js 里有 %d 处「大百分比」HTML 长在 renderCtxUsage 之外（共 %d 处）：进度条那侧手写了一份排版", n-inRender, n)
	}
	// 分类详情交互（2026-09-25 起窗体上只剩这一个）现在只能长在这一扇窗上，
	// 所以它必须**无条件**绑定：没有第二个宿主，也就没有「这一份是只读的」那一条分支。
	for _, want := range []string{"openCtxCatPopup(idx);"} {
		if !strings.Contains(render, want) {
			t.Fatalf("renderCtxUsage 不再无条件产出/绑定 %q：悬停窗体是唯一的读面，少一处绑定就是永久失去那个交互", want)
		}
	}
	if strings.Contains(app, "interactive") {
		t.Fatal("「只读模式」这个概念又回来了：dock 面板已删，renderCtxUsage 没有第二个宿主需要被降级成只读")
	}
}

// TestStaticCtxGaugeNoReadingIsDashNotZero 「没有读数」画空轨道 + 灰「—」，不画 0%（用户 2026-09-24 裁定）。
//
// 0% 是一句断言（这个会话一点上下文都没占），而它几乎必然为假；把「不知道」画成「没有」
// 是这条产品线上反复出现的同一个错（见分支芯片那三态、分类行的 null）。
//
// 2026-09-24 同日改判的是**形状**、不是那条口径：原来空态连轨道一起省掉，那一格塌成一枚圆圈里的
// 孤零零破折号（用户截图报「没有数据的时候这里显示不正常」），且第一次读到数时芯片从 ~22px 跳到 ~80px
// ——正是 `.ctx-gauge-bar` 固定 56px 要防的那次抖。所以现在要求：轨道照画（里面不许有填充）、
// 数字位是灰「—」（不许是百分比），并且两态同宽 —— 宽度这条只在真浏览器里量得到，CSS 那两条是它的成因。
func TestStaticCtxGaugeNoReadingIsDashNotZero(t *testing.T) {
	paint := jsTopFunc(t, readStatic(t, "app.js"), "function paintCtxGauge(d) {")
	m := regexp.MustCompile(`(?s)if \(!maxTok \|\| !sentTok\) \{(.*?)return;`).FindStringSubmatch(paint)
	if m == nil {
		t.Fatal("paintCtxGauge 不再有「缺分子或缺分母 ⇒ 早退」这一支：没有读数的会话会被排成 0%")
	}
	dashBranch := m[1]
	if !strings.Contains(dashBranch, "ctx-gauge-none") {
		t.Fatalf("无读数那一支不再画灰「—」（0 与 null 又同形了）:\n%s", dashBranch)
	}
	// 「不画 0%」的两条落点各钉一遍：不许有填充，也不许有百分比数字。
	for _, banned := range []string{"ctx-gauge-fill", "ctx-gauge-pct", "toFixed"} {
		if strings.Contains(dashBranch, banned) {
			t.Fatalf("无读数那一支又长出 %s：会被读成「量出来就是 0」\n%s", banned, dashBranch)
		}
	}
	// 轨道照画是这一改的全部目的：空态与读数态同形，第一次读到数时整行不抖、那一格也认得出是仪表。
	if !strings.Contains(dashBranch, "ctx-gauge-bar") {
		t.Fatalf("无读数那一支又不画轨道了：那一格会塌成一枚圆圈里的孤零零破折号\n%s", dashBranch)
	}
	if r := cssRule(t, ".ctx-gauge-bar"); !strings.Contains(r, "width: 56px") {
		t.Fatalf(".ctx-gauge-bar 不再是固定 56px，读数一变就带动整条 chip 行抖:\n%s", r)
	}
	if r := cssRule(t, ".ctx-gauge-pct, .ctx-gauge-none"); !strings.Contains(r, "min-width") {
		t.Fatalf("数字位失去共享的 min-width：空态的「—」与读数态的百分比不同宽，跳变只是从轨道挪到了数字位\n%s", r)
	}
	// 两种空要说得清是哪一种：这个会话确实没读数 / 手上这份还不是当前会话的。
	// 2026-09-24 起两句文案收进 ctxEmptyText 一个出处（芯片 title 与窗体空态共用同一句），
	// 所以 paint 侧钉「调了它」、常量侧钉 ctxEmptyText 里全覆盖。
	if !strings.Contains(paint, "ctxEmptyText(mine, d)") {
		t.Fatal("paintCtxGauge 的空态不再走 ctxEmptyText：芯片 title 与窗体那一行会各说各话")
	}
	empty := jsTopFunc(t, readStatic(t, "app.js"), "function ctxEmptyText(mine, d) {")
	for _, want := range []string{"CTX_GAUGE_NO_READING", "CTX_GAUGE_PENDING"} {
		if !strings.Contains(empty, want) {
			t.Fatalf("ctxEmptyText 不再区分 %s：灰「—」只有一句文案时，用户分不清是没数据还是数据还没到", want)
		}
	}
	// 回包自证归属：切会话与上一次回包撞上时，不许把上一个会话的用量画在当前会话的位置上。
	if !strings.Contains(paint, "d.sessionId === S.sessionId") {
		t.Fatal("paintCtxGauge 不再用回包里的 sessionId 自证归属：换会话的瞬间会闪一下旧会话的百分比")
	}
	if !regexp.MustCompile(`maxTok = mine && `).MatchString(paint) || !regexp.MustCompile(`sentTok = mine && `).MatchString(paint) {
		t.Fatal("mine 判据不再同时压制分子与分母：不是当前会话的回包仍会画出进度带")
	}
}

// TestStaticCtxGaugeTooltipStatesAllThreeReadings 悬停那一句必须给全三件读数
// —— 已用量 / 总容量 / 百分比（用户 2026-09-26 裁定）。芯片面上只有一根轨道加一个百分比，
// 「92%」答不了「还剩多少 tokens」，而这一格是唯一的读面（dock 那一节已删）。
//
// 刻意只判**有读数那一段**：空态那一支的 title 走 ctxEmptyText，两态各说各的话是设计。
// 百分比也不许在标题里另折一遍 —— 与芯片同一枚 pct 的同一个 toFixed(1)：两处各算一次，
// 迟早差 0.1，变成「芯片写 91.7%、悬停写 91.8%」（同一族缺陷在进度条那一族真发生过）。
func TestStaticCtxGaugeTooltipStatesAllThreeReadings(t *testing.T) {
	paint := jsTopFunc(t, readStatic(t, "app.js"), "function paintCtxGauge(d) {")
	// 这一支里有两个 host.title：空态那句走 ctxEmptyText，有读数那句才是要判的。
	// （别按「第一个 return;」切：函数开头就有一句 `if (!host) return;`，切完两态混在一段里。）
	var tip string
	for _, m := range regexp.MustCompile(`(?s)host\.title = (.*?);`).FindAllStringSubmatch(paint, -1) {
		if !strings.Contains(m[1], "ctxEmptyText") {
			tip = m[1]
		}
	}
	if tip == "" {
		t.Fatal("有读数那一支不再给芯片挂 title：悬停没有任何读数可说")
	}
	for _, want := range []string{"已用量", "总容量", "fmtChars(sentTok)", "fmtChars(maxTok)", "pct.toFixed(1)"} {
		if !strings.Contains(tip, want) {
			t.Fatalf("悬停标题少了 %s（三件读数要一句说全）:\n%s", want, tip)
		}
	}
	if n := strings.Count(paint, "pct.toFixed(1)"); n != 2 {
		t.Fatalf("pct 在这函数里被折了 %d 次（只该 2 次：芯片数字 + 悬停标题）：两处各算一遍就会分叉", n)
	}
}

// TestStaticCtxGaugeLevelThresholdsHaveOneSource 水位阈值（60/85）只住 ctxLevel 一处。
func TestStaticCtxGaugeLevelThresholdsHaveOneSource(t *testing.T) {
	app := readStatic(t, "app.js")
	level := jsTopFunc(t, app, "function ctxLevel(pct) {")
	if !strings.Contains(level, "60") || !strings.Contains(level, "85") {
		t.Fatalf("ctxLevel 不再持有 60/85 两个阈值:\n%s", level)
	}
	for _, fn := range []string{"function renderCtxUsage(d, host) {", "function paintCtxGauge(d) {"} {
		body := jsTopFunc(t, app, fn)
		if !strings.Contains(body, "ctxLevel(") {
			t.Fatalf("%s 不再调 ctxLevel：两处水位配色会各按各的阈值长色", fn)
		}
		if strings.Contains(body, "< 60 ?") {
			t.Fatalf("%s 里又内联了一份阈值判断：阈值长出第二个生产者", fn)
		}
	}
}

// TestStaticCtxGaugePopIsSiblingAndHoverDriven 结构：窗体是本体的兄弟、由 :hover 驱动、配色与面板同一条规则。
func TestStaticCtxGaugePopIsSiblingAndHoverDriven(t *testing.T) {
	html := readStatic(t, "index.html")
	iChips := strings.Index(html, `<div id="wsChips" class="ws-chips"></div>`)
	iWrap := strings.Index(html, `id="ctxGaugeWrap"`)
	iPill := strings.Index(html, `<div id="ctxGauge" class="ctx-gauge"></div>`)
	iPop := strings.Index(html, `id="ctxGaugePop"`)
	if iChips < 0 || iWrap < 0 || iPill < 0 || iPop < 0 {
		t.Fatalf("芯片行结构变了（wsChips=%d 容器=%d 本体=%d 窗体=%d）：本围栏抓手需同步", iChips, iWrap, iPill, iPop)
	}
	// wsChips 必须是那枚空 div：进度条一旦做成它的子节点，loadWorkspaceChips 的 host.innerHTML='' 会连它一起清掉。
	if !(iChips < iWrap && iWrap < iPill && iPill < iPop) {
		t.Fatalf("顺序不对：应为 芯片行(%d) → 用量容器(%d) → 本体(%d) → 窗体(%d)", iChips, iWrap, iPill, iPop)
	}
	if !strings.Contains(cssRule(t, ".ctx-gauge-wrap"), "position: relative") {
		t.Fatal(".ctx-gauge-wrap 没有 position: relative：窗体会以整个聊天区为参照，弹到别处去")
	}
	if !strings.Contains(cssRule(t, ".ctx-gauge-wrap:hover .ctx-gauge-pop"), "display: block") {
		t.Fatal("缺少 :hover 展开规则：悬停什么也不出，图二那扇窗等于没做")
	}
	// 窗体宽度是用户裁定（2026-09-24）：这一格常驻在输入框上方，窗体一宽就横着盖住半条对话。
	// 只钉 width 不够——当初写成 min(420px, 88vw) 也是「有宽度」，所以要连那条 .chip-pop 的
	// max-width 一起钉：不覆盖掉继承来的 max-width: min(460px,78vw)，窄屏上两处会各按各的算法。
	if r := cssRule(t, ".ctx-gauge-pop"); !strings.Contains(r, "width: 300px") || !strings.Contains(r, "max-width: none") {
		t.Fatalf(".ctx-gauge-pop 不再是「定死 300px 且取消继承的 max-width」:\n%s", r)
	}
	// 缝隙桥：没有它，鼠标从芯片走向窗体的途中 :hover 就断了，窗体里的分类详情点不到。
	// 桥必须挂在不裁剪的外层 .ctx-gauge-wrap 上：窗体自身是 overflow:auto 的滚动容器，挂在它身上的
	// top:100% 伪元素落在内容盒之外、会被自己裁掉——这正是原实现（.ctx-gauge-pop::before）静默失效、
	// 用户「移不进窗体、点不了分类」的成因（实测缝隙 8.5px 无人接管）。两条一起钉：正向钉 wrap 上有桥、
	// 且它接的是窗体那一侧的 bottom；反向钉桥不许再回到会被裁掉的窗体身上。
	if r := cssRule(t, ".ctx-gauge-wrap::after"); !strings.Contains(r, "bottom: 100%") || !strings.Contains(r, "height:") {
		t.Fatalf("缺少盖住那 6px 缝隙的 wrap 命中桥：指针还没走到窗体，:hover 已经掉了\n%s", r)
	}
	if regexp.MustCompile(`\.ctx-gauge-pop::before\s*\{`).MatchString(readStatic(t, "style.css")) {
		t.Fatal("缝隙桥又搬回窗体自己身上：.ctx-gauge-pop 是 overflow:auto，top:100% 的伪元素会被它裁掉，桥等于没架")
	}
	css := readStatic(t, "style.css")
	if strings.Contains(css, "ctx-gauge-pop.open") {
		t.Fatal("窗体又长出了 .open 态：这一格是仪表盘，读一次不该改任何状态（#runPillPop 与 #ctxGaugePop 现在同为悬停展开，都不挂 .open）")
	}
	// 配色只有一份真值：任何点名 .ctx-gauge-fill.<档> 的规则必须同时点名面板那一根。
	// 按行扫选择器，不按整串 Contains——另起一条只给进度条上色的规则，Contains 是抓不到的。
	for _, line := range strings.Split(css, "\n") {
		if !strings.Contains(line, "ctx-gauge-fill.") {
			continue
		}
		if !strings.Contains(line, "{") || strings.Contains(line, "ctx-bar-fill.") {
			continue
		}
		t.Fatalf("有一条规则只给进度条那根条定了水位色，没和面板共用同一条：\n%s", strings.TrimSpace(line))
	}
	if !regexp.MustCompile(`\.ctx-gauge-fill\.low, \.ctx-bar-fill\.low|\.ctx-bar-fill\.low, \.ctx-gauge-fill\.low`).MatchString(css) {
		t.Fatal("绿档那条规则没有同时点名两处条形（或选择器顺序被换成本围栏没覆盖的写法）：请同步本围栏")
	}
}

// TestStaticCtxGaugeOwnsItsLoadTiming 取数时机现在只有两个主人：第一次悬停、点一下进度条。
//
// 原来那一条链是「点进度条 → 找 dock 里「上下文用量」那一节的标题栏 → 假装用户点了它」，
// 之所以要绕这一圈，是因为展开语义（互斥收起、记展开态、「展开时顺便拉数据」）全住在标题栏里，
// 自己摘 collapsed 会长出第二套 dock 行为。面板整节删掉之后那套语义没有宿主了，
// 于是本围栏改判为**反向**：委托链与那两枚只服务于旧面板的按钮一律不许回来，
// 同时钉住新的两个触发点——它们是全页唯一的取数入口，静默失效的表现是窗体永远停在灰「—」。
func TestStaticCtxGaugeOwnsItsLoadTiming(t *testing.T) {
	app := readStatic(t, "app.js")
	// ① 悬停第一次才拉：常驻在输入框上方的东西不该在每次进会话时就先发一次请求。
	// ② 点击本体 = 立刻重拉（旧面板那枚「刷新」的语义搬到这里）。
	for _, want := range []string{
		"ctxGaugeWrap.addEventListener('mouseenter'",
		"if (S.worker && !ctxLoaded) loadCtxUsage();",
		"ctxGauge.addEventListener('click', function () { if (S.worker) loadCtxUsage(); });",
	} {
		if !strings.Contains(app, want) {
			t.Fatalf("进度条的取数时机缺 %q：要么每次进会话都发一次没人看的请求，要么悬停永远是空态", want)
		}
	}
	// 点击必须绑在本体、不能绑在外层：窗体里分类详情那一格的点击也会冒泡到 wrap，
	// 挂外层的后果是「点开一份分类详情，顺带把整份读数重画一遍」。
	if strings.Contains(app, "ctxGaugeWrap.addEventListener('click'") {
		t.Fatal("click 又绑回外层 wrap：悬停窗体里每一次点击都会连带重拉并重排整份读数")
	}
	// 退场的委托链：dock 那一节已经没有宿主，这几串字面回来就是死引用（点到一句 TypeError）。
	for _, gone := range []string{"openCtxDockFromGauge", "btnReloadCtxUsage", `data-acc="context"`} {
		if strings.Contains(app, gone) {
			t.Fatalf("app.js 里又出现 %q：它委托的那个 dock 面板已整节删除", gone)
		}
	}
	// 切员工必须把「问过了」这个标记一起清掉：否则新员工的这一格永远显示上一个会话的读数。
	sel := jsTopFunc(t, app, "function selectWorker(id, opts) {")
	for _, want := range []string{"ctxLoaded = false;", "S_ctxUsage = null;", "ctxLoadErr = '';", "paintCtxGauge(null);"} {
		if !strings.Contains(sel, want) {
			t.Fatalf("selectWorker 缺 %s：换员工时那一格会留着上一个会话的读数", want)
		}
	}
}
