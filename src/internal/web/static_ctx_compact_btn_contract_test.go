package web

// 「手动压缩」这一枚按钮的前端契约（悬停窗体底部那一行 + 它的回包话术）。
//
// 这格按钮历史上出过的失效形态，全都是「按下去什么也没变，但界面不报错」那一种：
//   1. 窗体每 1.5s 被重画一次（流式期取数），按钮是每次新建的 DOM —— 把进行中标记写进
//      renderCtxUsage 的局部变量，下一次重画就把它清零了，于是双击并发两次压缩；
//   2. 压缩成功却不重取读数：后端明明按折叠后的上下文重写了一行，面板还挂着压之前那几个数
//      （用户 2026-10-06 报的就是这一形态：「显示数据没有变化」）；
//   3. 把「读数没刷新成功」说成「已清成尚无回传」——那是假话，也是唯一能让用户察觉半失败的出口；
//   4. 顶部那枚百分比走的是 provider 回传（sent_tokens），手动压缩后旧发送量描述的已经不是
//      当前这份请求，必须归零成「尚无回传」；这时窗体里估算与分类那些格子都是有数的，
//      所以空态那句不能说「这个会话还没有用量读数」。
//
// 断言全部限定在函数体/规则内（jsTopFunc / cssRule）：别处出现同样字面串不能替它过关。
//
// 2026-10-08 用户裁定「立即生效」：这一枚（与同一行的「上下文消息」）不再随 S.busy 禁用 ——
// 运行中改的是「哪几条进上下文」，每回合重新查库组装，从本轮后续回合起生效。原先那两条
// 「S.busy ⇒ disabled + 提示本轮结束后再压」的断言随之反向：现在禁用的唯一理由是 ctxCompacting
// （这一次压缩还在飞），服务端也不许再判运行中。
//
// 注意与 TestStaticCtxUsageBuildInfoDialogIsGone 的分工：那一条禁的是 2026-09-25 用户裁定删掉的
// 「按分类手工压缩」（compress-context 接口 + 分类勾选 + 文本对比窗体）——那一条写的是模拟读数；
// 这一条是 2026-10-06 用户裁定重做的真压缩：移的是库里的上下文成员，读数按同一口径重量过。

import (
	"strings"
	"testing"
)

// TestStaticCtxCompactBtnShape 按钮那一行的形状：判据、两种标签、两种提示与 CSS 四方同源。
//
// 「disabled 只看 ctxCompacting」是关键：运行中也要能点（2026-10-08 裁定），把 S.busy 加回判据
// 就等于把这条裁定又撤了。提示仍分两支 —— 运行中那一支必须说清「立即生效、从后续回合起」，
// 空闲那一支仍是软删口径（行不删）。
func TestStaticCtxCompactBtnShape(t *testing.T) {
	app := readStatic(t, "app.js")
	render := jsTopFunc(t, app, "function renderCtxUsage(d, host) {")

	for _, want := range []string{
		`class="ctx-compact-btn"`,
		`(ctxCompacting ? ' disabled' : '')`,
		`(ctxCompacting ? '压缩中…' : '手动压缩')`,
		`(S.busy ? '运行中立即生效，本轮后续回合即用新上下文' : '压掉的行不删，聊天记录照旧可见')`,
	} {
		if !strings.Contains(render, want) {
			t.Fatalf("renderCtxUsage 的按钮行不再含 %q：禁用判据、两种标签或软删口径（行不删）与后端脱钩", want)
		}
	}
	// 反向：S.busy 不许再出现在禁用判据里（运行中禁用是 2026-10-08 之前的旧口径）。
	if strings.Contains(render, "S.busy || ctxCompacting") {
		t.Fatal("按钮的禁用判据又加回了 S.busy：运行中点不动，等于撤掉「立即生效」这条裁定")
	}
	// 空态那一条不得画按钮：没有读数就没有「压什么」的靶子，按下去只会得到一句 blocked。
	if i := strings.Index(render, "ctx-empty"); i >= 0 {
		if j := strings.Index(render[i:], "ctx-compact-btn"); j >= 0 && j < strings.Index(render[i:], "return;") {
			t.Fatal("renderCtxUsage 的空态分支里出现了压缩按钮：那一支连读数都没有，按钮点到的是未知原因")
		}
	}

	if !strings.Contains(render, `body.querySelector('.ctx-compact-btn')`) {
		t.Fatal("按钮不再由 window 内的选择器取回：窗体是每次新建的 DOM，绑定点必须跟着重画走")
	}
	if !strings.Contains(render, "compactContextNow()") {
		t.Fatal(".ctx-compact-btn 的 click 不再派给 compactContextNow：按钮渲染出来但没人按得动")
	}
	// ctxCompacting 必须是模块级：写进 renderCtxUsage 局部就等于每 1.5s 重画时清零。
	if n := strings.Count(app, "var ctxCompacting = false;"); n != 1 {
		t.Fatalf("模块级 ctxCompacting 标记应恰好声明 1 次，实际 %d 次 —— 0 次＝状态随重画丢失，2 次＝两份真相", n)
	}
	if strings.Contains(render, "var ctxCompacting") {
		t.Fatal("renderCtxUsage 里又出现了局部 ctxCompacting：下一次重画会把它清零，压缩中可以再点一次")
	}

	for _, sel := range []string{".ctx-compact-row", ".ctx-compact-btn", ".ctx-compact-btn:disabled", ".ctx-compact-hint"} {
		cssRule(t, sel)
	}
	// :disabled 那条真有内容才算数：只存在选择器而规则体为空，禁用态看起来与可点态一模一样。
	if rule := cssRule(t, ".ctx-compact-btn:disabled"); !strings.Contains(rule, "cursor: not-allowed") {
		t.Fatalf("禁用态没有 cursor: not-allowed：%s", contractSnippet(rule, 0))
	}
}

// TestStaticCtxCompactCallRefreshesReading 按下那一路：并发闸、先 repaint 再发请求、成功必重取读数、
// 失败也要拆标记。
func TestStaticCtxCompactCallRefreshesReading(t *testing.T) {
	app := readStatic(t, "app.js")
	call := jsTopFunc(t, app, "function compactContextNow() {")

	if !strings.Contains(call, "if (!S.worker || ctxCompacting) return;") {
		t.Fatal("入口少了「已在压缩中就返回」那道闸：模块级标记管不住两个标签页，但至少得挡住这一台的重入")
	}
	if !strings.Contains(call, `api('POST', API + '/' + S.worker.id + '/compact-now', { sessionId: S.sessionId || '' })`) {
		t.Fatal("请求不再是 compact-now + sessionId：不带 sessionId 时后端回落 default 会话，压掉的是别人的上下文")
	}

	// 先重画成「压缩中…」，再发请求：反过来就是回包之前那一段按钮仍可点。
	paint := strings.Index(call, "paintCtxGauge(S_ctxUsage)")
	req := strings.Index(call, "api('POST'")
	if paint < 0 || req < 0 || paint > req {
		t.Fatalf("压缩中重画必须发生在发请求之前（paint=%d req=%d）：否则请求在飞的这一百毫秒能连点", paint, req)
	}

	// 这一条是用户报的那个缺陷的正解：后端已经改写了读数行，面板不重新取一次就还是旧数。
	if !strings.Contains(call, "loadCtxUsage()") {
		t.Fatal("压缩成功后不再重取读数：库里已经换了一行，屏幕上那几个数就是压之前的（「显示数据没有变化」）")
	}
	if i, j := strings.Index(call, "toast(compactResultText(r)"), strings.Index(call, "loadCtxUsage()"); j < 0 || i < 0 || j < i {
		t.Fatal("重取读数发生在播报之前：那一句话引用的 estBefore/estAfter 还是上一次回包里的旧一对")
	}

	// 拆标记只许挂在链路末端的 .then：挂在成功分支里，一次 409 就把按钮永久钉在「压缩中…」。
	failIdx := strings.Index(call, ".catch(function (e) { fail(e); })")
	resetIdx := strings.Index(call, "ctxCompacting = false;")
	if failIdx < 0 || resetIdx < 0 || resetIdx < failIdx {
		t.Fatalf("ctxCompacting=false 必须在末端 .then（catch=%d reset=%d）：成功分支那一条兜不到 409 与网络失败", failIdx, resetIdx)
	}
	if tail := call[resetIdx:]; !strings.Contains(tail, "paintCtxGauge(S_ctxUsage)") {
		t.Fatal("拆掉标记后没有补一次重画：回包那次重画发生在标记还是 true 时，按钮会永远停在「压缩中…」")
	}
}

// TestStaticCtxCompactResultHonestAboutReading 结果那一句话必须分得清「读数量到了」与「读数没刷新」。
func TestStaticCtxCompactResultHonestAboutReading(t *testing.T) {
	app := readStatic(t, "app.js")
	text := jsTopFunc(t, app, "function compactResultText(r) {")

	if !strings.Contains(text, "r.readingUpdated") {
		t.Fatal("播报不再分 readingUpdated 两支：读数量失败被吞成「压缩完成」，用户没有任何途径知道面板还是旧数")
	}
	for _, want := range []string{
		"顶部百分比已清成「尚无回传」",
		"但面板读数没能刷新，上面那些数还是压之前的",
		"已移出 ",
		"提交前估算 ",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("结果话术少了 %q：那一句是这一格唯一说清「动了什么、按什么口径重量过」的出口", want)
		}
	}
	// 已作废的旧口径：那句「顶部百分比要下一轮才反映」描述的是「读数行刻意不写」的设计，
	// 2026-10-06 用户裁定之后它变成假话（估算这一格当场就变了）。
	if strings.Contains(text, "要下一轮才") {
		t.Fatal("结果话术里回来了「要下一轮才…」：手动压缩已经按折叠后的上下文重算并落库，这句是假话")
	}
	// folded=0 必须说清「为什么一条都没移出」，不许显示成成功。
	if !strings.Contains(text, "r.blockedText") {
		t.Fatal("folded=0 不再带出 blockedText：阶梯停在只截断的那两级与压根没动手是两件事")
	}
}

// TestStaticCtxGaugeDistinguishesNoSentFromNoReading 归零 sent_tokens 之后，进度条那一格
// 拿到的是「有读数行、唯独没有 provider 回传」，空态话术必须与「这个会话还没有用量读数」分开。
func TestStaticCtxGaugeDistinguishesNoSentFromNoReading(t *testing.T) {
	app := readStatic(t, "app.js")
	text := jsTopFunc(t, app, "function ctxEmptyText(mine, d) {")

	if !strings.Contains(text, "if (d && d.available) return CTX_GAUGE_NO_SENT;") {
		t.Fatal("ctxEmptyText 少了 available 那一支：手动压缩之后窗体里估算/分类都有数，却说「还没有用量读数」")
	}
	// 顺序判据：available 那一支必须在通用兜底之前，否则有读数的那一次仍然会被报成「没有读数」。
	guard := strings.Index(text, "CTX_GAUGE_NO_SENT")
	fallback := strings.Index(text, "CTX_GAUGE_NO_READING")
	if guard < 0 || fallback < 0 || guard > fallback {
		t.Fatalf("「有读数但无回传」必须排在通用兜底之前（NO_SENT=%d NO_READING=%d）", guard, fallback)
	}
	if !strings.Contains(app, "CTX_GAUGE_NO_SENT = '这一轮还没有 provider 回传的发送量") {
		t.Fatal("这一句要同时交代两件事：顶部百分比为什么没了、下面的估算为什么是有数的")
	}
}

// TestStaticCtxCompactBackendWiring 跨语言那三只钉子：回包键名两侧同字、接口两处登记、
// 服务端**不再**判运行中（2026-10-08 裁定）。
func TestStaticCtxCompactBackendWiring(t *testing.T) {
	handler := readGo(t, "handler/worker_context_compact_handler.go")
	reg := readGo(t, "handler/worker_query_handler.go")
	routes := readGo(t, "routes.go")
	// 两只钉子都限定在 compactNow 的函数体内：v16 的 contextRestore 逐字带着同一个键、同一对
	// Busy 判据，整文件 Contains 会让「压缩那一路把这两处删了」照样绿（变异台账 H01/H02 抓到的）。
	now := goFuncBody(t, handler, "func (h *WorkerQueryHandler) compactNow(")

	// JS 读的是 r.readingUpdated：键名各改一侧编译得过、点得开，只是那句话永远走「没刷新」那一支。
	if !strings.Contains(now, `out.Put("readingUpdated", res.ReadingUpdated)`) {
		t.Fatal("compactNow 不再回传 readingUpdated：前端那两支护栏合成一支，读数失败与成功长得一模一样")
	}
	if !strings.Contains(routes, `{"POST", "/api/ai/workers/:id/compact-now", "worker"}`) {
		t.Fatal("routes.go 的 RouteTable 少了 compact-now：TestRouteTableSync 之外，这份清单是接口唯一的对外说明")
	}
	if n := strings.Count(reg, `r.Post(p+"/:id/compact-now", h.compactNow)`); n != 1 {
		t.Fatalf("worker_query_handler.go 里 compact-now 的登记应恰好 1 次，实际 %d 次 —— 多出来的一处就是私接的第二入口", n)
	}
	// 2026-10-08 用户裁定「立即生效」：compactNow 不再判运行中（反向断言，见
	// TestStaticCtxRowOpsRunWhileBusy 里那条更全的钉子）。
	if strings.Contains(now, "cancels.Busy") {
		t.Fatal("compactNow 又判起了运行中：运行中压缩是明确要放开的（2026-10-08 裁定），加回这道闸就是撤回裁定")
	}
	// 已作废的文档口径：这一条现在确实会写 messages_compactions（重算那一行读数），
	// 留着那句「不碰任何一个格子」就是把改判说成原样。
	if strings.Contains(handler, "不碰 messages_compactions") {
		t.Fatal("handler 文档里残留「不碰 messages_compactions」：手动压缩已改为按折叠后的上下文重算并落库")
	}
}

// TestStaticCtxRowOpsRunWhileBusy 用量面板底部那一行的两枚操作**跑起来也能点**，服务端也不再判运行中。
//
// 2026-10-08 用户裁定「立即生效」把「本轮在跑就拒绝」这条判据整个撤了（原本是对的：中途改上下文会让
// 已经发出去的那份请求与库里剩什么分叉；现在被明确选掉，改由读数口径兜住，见 messages_handler 文件头）。
// 两个方向都得钉住，否则下一次改这里只能靠人记得「这一族是特例」：
//  1. 前端：「上下文消息」入口不带 disabled（点不开的话，弹窗里那四个操作再能用也没有入口）、
//     压缩按钮的判据里没有 S.busy（见 TestStaticCtxCompactBtnShape）；
//  2. 服务端：compact-now 与 context-message-* 都不含 cancels.Busy；而 context-restore 必须仍然含 ——
//     那一族（压缩前后对比里的「放回」）没有跟着放开，改它是另一条裁定。
func TestStaticCtxRowOpsRunWhileBusy(t *testing.T) {
	app := readStatic(t, "app.js")
	render := jsTopFunc(t, app, "function renderCtxUsage(d, host) {")

	// 形状写死：紧跟提示、margin-left:auto 之外不许再多一个属性位 —— 加 disabled 就得改这一行。
	if !strings.Contains(render,
		`class="ctx-compact-btn ctx-msgs-btn" style="margin-left:auto">上下文消息</button>`) {
		t.Fatal("「上下文消息」入口的形状变了：它必须紧跟在提示之后、不带 disabled（运行中也要能打开）")
	}

	compact := readGo(t, "handler/worker_context_compact_handler.go")
	if now := goFuncBody(t, compact, "func (h *WorkerQueryHandler) compactNow("); strings.Contains(now, "cancels.Busy") {
		t.Fatal("compactNow 又判起了运行中：运行中压缩要立即生效（2026-10-08 裁定）")
	}
	msgs := readGo(t, "handler/worker_context_messages_handler.go")
	if strings.Contains(msgs, "cancels.Busy") {
		t.Fatal("上下文消息那一族又有端点判运行中了：编辑/新增/移出/删除在运行中都要能用（2026-10-08 裁定）")
	}
	// 分组分界：放回那一族必须仍然判运行中 —— 这条断言的用处是「别把放开顺手扩到它身上」。
	restore := goFuncBody(t, compact, "func (h *WorkerQueryHandler) contextRestore(")
	if !strings.Contains(restore, "cancels.Busy") {
		t.Fatal("contextRestore 不再判运行中：放回没有跟着放开，改它要先有裁定")
	}
}
