package web

// 「本地待发队列 + 插话」的前后端契约。
//
// 这一版聊天发送的语义换成了：worker 正在跑任务时，用户的新输入**留在浏览器本地**
// （localStorage），本轮结束后才按序推给服务端；期间每条可以「插话 / 编辑 / 删除」。
// 语义全靠 app.js 里几处互相咬合的判断撑着，而 Go 侧编译与单测碰不到它们：
//   - send() 改回「忙也直接 POST」→ 队列变成只读摆设，且刷新即丢；
//   - flushChatQueue 少一条守卫 → 停不下来的自动重投，或者往正在跑的会话里插任务；
//   - 后端把 409 的错误码改名 → 前端的插话回落判断静默失配，用户点插话从此没反应；
//   - 前端把路径拼接改一个字 → 插话 404，除了控制台没有任何信号。
// 所以这里钉的是接线形状，不是文案。

import (
	"regexp"
	"strings"
	"testing"
)

// jsTopFunc 抽出顶层（缩进两空格）函数体的原文，用于把断言限定在该函数内。
// 依赖本文件的书写规范：嵌套块闭合在 4 空格及以上，函数闭合恰好是 "\n  }"。
func jsTopFunc(t *testing.T, src, header string) string {
	t.Helper()
	re := regexp.MustCompile(`(?s)` + regexp.QuoteMeta(header) + `.*?\n  \}`)
	got := re.FindString(src)
	if got == "" {
		t.Fatalf("找不到 %s：函数被改名或换行方式，队列契约失去抓手", header)
	}
	return got
}

// goFuncBody 抽出一个 Go 顶层函数：从 header（含签名前缀）起，到下一个顶格 "func " 前为止。
// 与 jsTopFunc 同目的：把断言限定在该函数内，别处的同名字面串不能替它过关。
func goFuncBody(t *testing.T, src, header string) string {
	t.Helper()
	i := strings.Index(src, header)
	if i < 0 {
		t.Fatalf("未定位到 Go 函数 %q（改名或换签名需同步本围栏）", header)
	}
	rest := src[i+len(header):]
	if j := strings.Index(rest, "\nfunc "); j >= 0 {
		return src[i : i+len(header)+j]
	}
	return rest
}

func TestStaticBusySendStaysLocal(t *testing.T) {
	app := readStatic(t, "app.js")
	body := jsTopFunc(t, app, "function send() {")

	// ① 忙时的唯一动作是「入本地队列并返回」。钉整行而不是关键词：
	//    改成先 enqueue 再 POST、或改回服务端排队，都会打破这一行，而这正是本次要禁止的两种回归。
	if !strings.Contains(body, "if (S.busy) { enqueueChatQueue(text, atts); return; }") {
		t.Fatalf("send() 的忙分支不再是「只入本地队列、直接 return」：\n%s", body)
	}
	// ② send() 自己不得碰网络。发包只能走 deliver → dispatchPayload，
	//    否则很容易写成「忙也发一次，顺便入队」，队列于是变成第二条真相。
	for _, forbidden := range []string{"submitStreaming(", "submitSync(", "api("} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("send() 里出现了 %s：发送只能经 deliver/dispatchPayload 一条出口", forbidden)
		}
	}
	// ③ 队列里取出的每条都要能真的送出去：投递口必须同时覆盖同步与流式两种偏好，
	//    漏一个的话，另一种偏好的用户会发现队列永远推不完。
	disp := jsTopFunc(t, app, "function dispatchPayload(payload) {")
	for _, want := range []string{"return submitSync(payload);", "return submitStreaming(payload);"} {
		if !strings.Contains(disp, want) {
			t.Fatalf("dispatchPayload 缺少 %s：该偏好的消息将无法从队列推出", want)
		}
	}
	// ④ 投递结果要能回传给队列（失败才能把消息放回队首），所以 deliver 必须 return 那条 Promise。
	dlv := jsTopFunc(t, app, "function deliver(text, atts) {")
	if !strings.Contains(dlv, "return dispatchPayload(buildPayload(text, atts));") {
		t.Fatalf("deliver 没有把 dispatchPayload 的结果 return 出去：投递失败时队列无法把消息放回队首")
	}
}

func TestStaticQueueFlushGuards(t *testing.T) {
	app := readStatic(t, "app.js")
	flush := jsTopFunc(t, app, "function flushChatQueue() {")

	// 单飞：一次只推一条。少了它，done 帧与状态轮询会同时推，两条消息挤进服务端队列。
	if !strings.Contains(flush, "if (_queueFlushing || !S.worker) return;") {
		t.Fatalf("flushChatQueue 失去单飞守卫：可能并发推出多条消息")
	}
	// 这一轮真的结束了才推：busy 或仍有在飞 pending 时返回。
	if !strings.Contains(flush, "if (S.busy || (S.pending || 0) > 0) return;") {
		t.Fatalf("flushChatQueue 失去 busy/pending 守卫：会在任务执行中就把下一条推出去")
	}
	// 用户点了「停止」后不再自动往下推（否则停止像没生效，且会连续启动新任务）。
	if !strings.Contains(flush, "if (_stopRequested) return;") {
		t.Fatalf("flushChatQueue 失去 _stopRequested 守卫：点停止后队列会继续自动开跑")
	}
	// 投递失败的退避：状态流约 700ms 就刷一次，无退避等于对故障服务端死循环重投。
	if !strings.Contains(flush, "if (Date.now() < _queueRetryAt) return;") {
		t.Fatalf("flushChatQueue 失去失败退避：投递失败时会高频无限重投")
	}
	// 失败必须放回队首（不是队尾）：乱序等于把用户没说的话先说了。
	if !strings.Contains(flush, "return [item].concat(cur);") {
		t.Fatalf("flushChatQueue 不再把投递失败的消息放回队首：待发顺序会被打乱")
	}

	// 触发点：本轮收尾 + 上下文刷新。少任一处，队列会「推不完」或「换会话后不再推」。
	if !strings.Contains(app, "if (!on) scheduleQueueFlush();") {
		t.Fatalf("setBusy 不再在本轮结束时调度队列推送：待发列表会永远停在本地")
	}
	if !strings.Contains(app, "maybeFlushChatQueue(list || []);") {
		t.Fatalf("loadSessionTasks 不再按服务端任务列表尝试推送：刷新/切会话后本地队列无人唤醒")
	}
	// 服务端还排着 running/pending 时不推，避免把话投进正在执行的会话。
	maybe := jsTopFunc(t, app, "function maybeFlushChatQueue(list) {")
	if !strings.Contains(maybe, "st === 'running' || st === 'pending'") {
		t.Fatalf("maybeFlushChatQueue 不再以服务端 running/pending 为准：会与执行中的任务抢投同一条消息")
	}
}

func TestStaticQueuePersistedPerSession(t *testing.T) {
	app := readStatic(t, "app.js")
	html := readStatic(t, "index.html")

	// 键名是这份 localStorage 的唯一真相源：改名等于把存量用户的待发列表清空。
	if !strings.Contains(app, "var LS_CHAT_QUEUE = 'mowen.chatQueue';") {
		t.Fatalf("本地队列的 localStorage 键名变了：存量用户的待发列表会凭空消失")
	}
	// 按 (worker, session) 分键：只按会话会在多员工间串台。
	qk := jsTopFunc(t, app, "function queueKey() {")
	if !strings.Contains(qk, "S.worker.id") || !strings.Contains(qk, "S.sessionId") {
		t.Fatalf("queueKey 不再同时含 worker 与 session：%s", qk)
	}
	// 渲染容器必须在 HTML 里真实存在：JS 只用 $('#localQueue') 取它，取不到就整块静默失效，
	// 而 TestNoUnstyledClassTokens 只查类名有没有样式，查不出容器存不存在。
	if !strings.Contains(html, `id="localQueue"`) {
		t.Fatalf("index.html 缺少 id=\"localQueue\" 容器：待发列表无处渲染")
	}
	if !strings.Contains(app, "localStorage.setItem(LS_CHAT_QUEUE, JSON.stringify(map));") {
		t.Fatalf("writeChatQueue 不再写 LS_CHAT_QUEUE：刷新后待发列表会全丢")
	}
}

// TestStaticInterjectRouteWiredEndToEnd 钉住「插话」这条链的三处接线：
// 前端拼的 URL ≡ routes.go 声明 ≡ handler 注册，以及 409 错误码前后端同名。
// 引擎侧「注入真的到达下一次模型调用」由 loop/services 的
// TestInterjectReachesNextModelCall 用真实 run 循环证明，这里不重复。
func TestStaticInterjectRouteWiredEndToEnd(t *testing.T) {
	app := readStatic(t, "app.js")
	routes := readGo(t, "routes.go")
	handler := readGo(t, "handler/chat_handler.go")

	// 前端这一侧只在 interjectQueueEntry 函数体里比对：app.js 里有十几处
	// api('POST', API + '/' + S.worker.id + …) 的同形调用，全局正则会抓到第一个，
	// 于是「代码一挪位置，围栏就在比另一条路由」。
	call := jsTopFunc(t, app, "function interjectQueueEntry(id) {")
	base := regexp.MustCompile(`(?m)^  var API = '([^']+)';$`).FindStringSubmatch(app)
	if len(base) != 2 {
		t.Fatalf("app.js 的 API 基址常量形状变了，插话路由契约失去比对依据")
	}
	sfx := regexp.MustCompile(`api\('POST', API \+ '/' \+ S\.worker\.id \+ '([^']+)'`).FindStringSubmatch(call)
	if len(sfx) != 2 {
		t.Fatalf("interjectQueueEntry 里没有发往 worker 聊天端点的 POST：前端不再发插话请求")
	}
	want := base[1] + "/:id" + sfx[1] // /api/ai/workers/:id/chat/interject
	if !strings.Contains(routes, `{"POST", "`+want+`"`) {
		t.Fatalf("routes.go 未登记 POST %s（前端却在调它，插话会 404）", want)
	}
	if !strings.Contains(handler, `r.Post(p+"`+strings.TrimPrefix(want, base[1])+`", h.interject)`) {
		t.Fatalf("chat_handler.go 未注册 %s 路由", strings.TrimPrefix(want, base[1]))
	}
	// 没有在飞任务时后端回 NOT_RUNNING，前端据此回落成普通发送；改名字前端就再也接不上。
	// 两侧都限定在插话处理函数内，免得别处同名错误码替它背书。
	goBody := goFuncBody(t, handler, "func (h *ChatHandler) interject(")
	if !strings.Contains(goBody, `"NOT_RUNNING"`) {
		t.Fatalf("chat_handler.go 的插话拒绝不再用 NOT_RUNNING 错误码")
	}
	if !strings.Contains(call, "e.code === 'NOT_RUNNING'") {
		t.Fatalf("app.js 不再按 NOT_RUNNING 判定插话回落：任务刚好收尾时用户点插话会只剩一条报错")
	}
	// 插话成功后必须把这条从本地队列摘掉，否则它会再被 flush 推一次（一句话执行两遍）。
	// 钉成功回调那一行：catch 分支里也有 removeQueueEntry（409 回落前摘除），
	// 只判「函数里出现过这个名字」会被它顶包——变异验证时就绿过一次。
	if !strings.Contains(call, "}).then(function () {\n      removeQueueEntry(id);") {
		t.Fatalf("插话的成功回调不再摘除队列条目：同一条话会被再自动推送一次")
	}
}

// TestStaticEnterSendGuardsIME 「回车即发送」的多行输入框入口都要挡输入法组词。
// 中文输入下按回车确认候选词，漏守卫就是把半截拼音发出去。
// 判据取 `!e.shiftKey`（多行 composer 的签名）：弹窗里「Enter = 点主按钮」的那几处不是这类入口。
// Go 的 RE2 不支持先行断言，所以取整行再判行内有没有守卫。
func TestStaticEnterSendGuardsIME(t *testing.T) {
	var guarded int
	for _, f := range []string{"app.js", "agentloop.js", "trace.js"} {
		src := readStatic(t, f)
		lines := regexp.MustCompile(`e\.key === 'Enter' && !e\.shiftKey[^\n]*`).FindAllString(src, -1)
		for _, ln := range lines {
			if !strings.Contains(ln, "!e.isComposing") {
				t.Fatalf("%s 的回车发送缺少 e.isComposing 守卫（中文输入法组词会误发）：%s", f, strings.TrimSpace(ln))
			}
			guarded++
		}
	}
	// 反向兜底：命中数不能是 0，否则「全部合规」只是判据扑空。
	// 两处 = 聊天输入框 + 消息就地重发框。
	if guarded < 2 {
		t.Fatalf("只找到 %d 处带 IME 守卫的回车发送，预期至少 2 处：判据已扑空，本围栏形同虚设", guarded)
	}
	// 队列行的就地编辑框（单行 input，不走 shiftKey 判据）也要守：回车=提交该条。
	ed := jsTopFunc(t, readStatic(t, "app.js"), "function editQueueEntry(id, row) {")
	if !strings.Contains(ed, "e.key === 'Enter' && !e.isComposing") {
		t.Fatalf("队列就地编辑框的回车没有 e.isComposing 守卫：组词回车会把半截输入提交进待发列表")
	}
}
