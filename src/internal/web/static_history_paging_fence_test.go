package web

// 历史分页（刷新只取最新一页 + 上翻按游标前插）的契约围栏。
//
// 这一族失败方式全是静默的，而且两种方向的后果不对称：
//   · 前端不再带 limit → 退化成整段加载，页面照旧能用，只有长会话刷新慢下来（没人会报）；
//   · 游标不前进 / 闸门掉一条 → 上翻把已经在屏上的行再插一遍，聊天区出现重复消息；
//   · 前插时顺手走了整块重画 → 在飞的 live 轨迹变孤儿，流式输出整段消失，只有刷新才恢复
//     （renderHistory 尾部那段注释记的就是这个老账）。
// 所以两头都从权威源码抽：Go 侧读 handler 两份（信封键与查询参数），JS 侧读拼装后的 app.js
// （走 readStatic：分片可自由改名/合并，这里不钉分片文件名）。

import (
	"regexp"
	"strings"
	"testing"
)

// historyPageGoSrc 分页这一侧的 Go 权威定义（查询参数 + 信封键都在这里）。
// 与 workspace 那族同口径过 goStripLineComments：把一行 Put("hasOlder", …) 注释掉是最省事的回归。
func historyPageGoSrc(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	for _, f := range []string{
		"handler/worker_query_handler.go",
		"handler/worker_handler.go",
	} {
		b.WriteString(readGo(t, f))
		b.WriteString("\n")
	}
	return goStripLineComments(b.String())
}

func TestHistoryPagingContract(t *testing.T) {
	app := readStatic(t, "app.js")
	goSrc := historyPageGoSrc(t)

	// ──  跨语言：查询参数名与信封键两头必须同名（任一侧改名都不会报错，只会静默退化）──
	for _, p := range []string{`QInt("limit"`, `QInt("before"`, `Put("items"`, `Put("olderThan"`,
		`Put("hasOlder"`, `Put("sessionId"`, `QOr("sessionId"`} {
		if !strings.Contains(goSrc, p) {
			t.Fatalf("Go 侧缺 %s：刷新分页的对外契约断了一半", p)
		}
	}
	// 【安全】翻页/刷新是聊天区唯一的读口，点名会话就必须先过归属闸，且信封要真的点名会话。
	// 少第一句 = 拿 A 的 workerId 能读 B 的会话；少第二句 = 前端那条归属判据静默退化成放行。
	for _, p := range []string{`explicit && !h.owner.historySessionVisible(w, sid)`,
		`historyPageEnvelope(items, hasOlder, sid)`} {
		if !strings.Contains(goSrc, p) {
			t.Fatalf("Go 侧缺 %s：/chat-history 不再校验会话归属，或信封不再点名会话", p)
		}
	}

	load := jsFn(t, app, "function loadHistory() {")
	for _, p := range []string{"page.items", "'&limit=' + HIST_PAGE", "'?sessionId='",
		"S.worker.id !== reqWorker", "historyPageIsMine(page)"} {
		if !strings.Contains(load, p) {
			t.Fatalf("loadHistory 缺 %q：刷新不再走分页信封（不带 limit 就是整段加载，只有长会话会慢，没人会报）", p)
		}
	}
	older := jsFn(t, app, "function loadOlderHistory() {")
	for _, p := range []string{"page.items", "'&before=' + before", "'&limit=' + HIST_PAGE",
		"S.worker.id !== reqWorker", "historyPageIsMine(page)"} {
		if !strings.Contains(older, p) {
			t.Fatalf("loadOlderHistory 缺 %q：上翻取不到下一页", p)
		}
	}

	// ──  三条闸门：闸门掉一条 = 同一个游标并发拉两页，或撞完空页还接着撞 ──
	// 三条都钉**整条子句**而不是标识符名：这个开关在读侧（if 里的 || S._histOlderLoading）和写侧
	// （= true / finally 里的 = false）各出现一次，只钉名字的话「删掉读侧那半」照样绿 ——
	// 变异台账里 F3 那一格就是这么活下来的（症状：滚动连发时同一枚游标并发拉两页、前插两次）。
	gates := []string{"!S._histHasOlder ||", "!(S._histOlderThan > 0)", "|| S._histOlderLoading) return"}
	for _, g := range gates {
		if !strings.Contains(older, g) {
			t.Fatalf("loadOlderHistory 丢了闸门 %s：滚动事件连发时会并发拉同一页并重复前插", g)
		}
	}
	// 写侧那一枚也要钉住：置位那句没了 ⇒ 上面三条闸门永远为假，翻页照旧能用，只是每次都能并发撞出去。
	if !strings.Contains(older, "S._histOlderLoading = true;") {
		t.Fatal("loadOlderHistory 不再置位在飞旗：闸门读到的永远是「没在飞」，滚动连发会把同一页插两遍")
	}
	// 三条丢弃条件（世代号 / 跨会话 / 游标已被挪走）少一条，就会把别的会话或已重画过的行插进当前屏。
	for _, g := range []string{"gen !== S._histGen", "S.sessionId !== reqSession", "before !== S._histOlderThan"} {
		if !strings.Contains(older, g) {
			t.Fatalf("loadOlderHistory 丢了陈旧判定 %s：回包不再属于当前这一屏也照插", g)
		}
	}

	// ──  前插的三条硬约束 ──
	pre := jsFn(t, app, "function prependOlder(items, page) {")
	if !strings.Contains(pre, "body.insertBefore(buildHistoryFragment(items), body.firstChild)") {
		t.Fatal("prependOlder 不再前插到聊天区顶部：更旧的一页会画到底部去")
	}
	if !regexp.MustCompile(`body\.scrollTop\s*=\s*body\.scrollHeight\s*-\s*h0\s*\+\s*t0`).MatchString(pre) {
		t.Fatal("prependOlder 没做滚动补偿：前插一屏高度后用户看到的内容整屏跳走")
	}
	// 这两条是「不许做」的判据：整块重画会把在飞的 live 轨迹打成孤儿（流式输出整段消失，
	// 只有刷新才恢复），覆盖尾组清单会让运行中进度条报上一轮的步骤 —— 两者都不报错。
	if strings.Contains(pre, "innerHTML") {
		t.Fatal("prependOlder 里出现 innerHTML：上翻不许整块重画聊天区（见 renderHistory 尾部那段孤儿注释）")
	}
	if strings.Contains(pre, "setHistorySteps") {
		t.Fatal("prependOlder 覆盖了 historyStepsTodos：尾组（在飞那一轮）的清单不在更旧那一页里")
	}
	// 与整块重画共用同一份行构建，否则两条路径的渲染口径（轮次分隔 / bundled 跳过）会分叉。
	if !strings.Contains(pre, "buildHistoryFragment(items)") {
		t.Fatal("prependOlder 不再走 buildHistoryFragment：上翻与刷新的渲染口径开始分叉")
	}
	if !strings.Contains(pre, "renumberUserMid(body)") {
		t.Fatal("prependOlder 没重排 data-mid：前插的旧消息编号比屏上已有的小，「改第 N 条」会命中错的那条")
	}
	renum := jsFn(t, app, "function renumberUserMid(body) {")
	if !strings.Contains(renum, "_msgDomIdx = n") {
		t.Fatal("renumberUserMid 没把计数器对齐到总数：随后实时发的新气泡会拿到一个已存在的 mid")
	}

	// ── ④ 游标与屏同生同灭：唯一写入者 + 两个必须刷新它的地方 ──
	note := jsFn(t, app, "function noteHistoryWindow(list, page, prevHasOlder) {")
	if !strings.Contains(note, "S._histHasOlder =") || !strings.Contains(note, "S._histOlderThan =") {
		t.Fatal("noteHistoryWindow 不再是游标的写入者：分页窗口状态出现第二个出处")
	}
	// 「整屏的顶比这一页更旧」那一支必须存在且沿用上一次读数：只照抄服务端那一页，
	// 一轮 DONE 之后游标就会停在这一页的页首，下一次上翻把已在屏上的行再插一遍（消息重复）。
	for _, p := range []string{"top < min", "S._histHasOlder = !!prevHasOlder", "S._histOlderThan = S._histHasOlder ? top : 0"} {
		if !strings.Contains(note, p) {
			t.Fatalf("noteHistoryWindow 缺 %q：屏顶之上还留着更旧行时游标会指回这一页的页首，下一次上翻插出重复行", p)
		}
	}
	// 整块重画若不刷新游标，下一次上翻会把已在屏上的行再拉一遍（SSE history / DONE 帧走的就是这条）。
	// 必须是替换**之后**再记：游标读的是整屏的顶，而顶要到替换完才定得下来。
	rhBody := jsFn(t, app, "function renderHistory(list, page) {")
	if !strings.Contains(rhBody, "noteHistoryWindow(list, page, prevOlder)") {
		t.Fatal("renderHistory 不再刷新分页窗口：DONE 帧画完这一页后，上翻会重复前插")
	}
	// 这一条必须**整句**点名实参清单，不能只钉前三参：漏了第 4 个实参时窗口切分会拿上一个会话的
	// seq 继续比大小，外来会话的行被认成「更旧的自己人」而留在屏上（用户点名的现象）。
	// 为什么必须 Contains 之后再 Index：只钉前三参的老写法在这里 Index 到 -1，
	// 「-1 > 游标那句的下标」恒假 ⇒ 整条判据静默变成空转（本轮就是这么漏过去的）。
	const replaceCall = "replaceHistoryWindow(body, list, fragment, historyWindowIsForeign(page))"
	if !strings.Contains(rhBody, replaceCall) {
		t.Fatal("renderHistory 不再把「这一页属于别的会话」传给 replaceHistoryWindow：换会话时整屏换不掉")
	}
	if strings.Index(rhBody, replaceCall) > strings.Index(rhBody, "noteHistoryWindow(list, page, prevOlder)") {
		t.Fatal("renderHistory 在替换之前就记游标：那一屏的顶还没定，记到的只是这一页的页首")
	}
	if !strings.Contains(jsFn(t, app, "function clearChatBody() {"), "noteHistoryWindow(null, null)") {
		t.Fatal("clearChatBody 不作废游标：切会话时上翻会把上一个会话的行插进新会话")
	}

	// ── ⑤ 两条有界循环：去掉上界就是拿分页换一次无限翻页 ──
	fill := jsFn(t, app, "function fillHistoryViewport(done) {")
	if !strings.Contains(fill, "pages >= HIST_FILL_MAX") {
		t.Fatal("fillHistoryViewport 失去页数上界：视口未满会一路拉到底，分页退化成整段加载")
	}
	jump := jsFn(t, app, "function goHistoryTop() {")
	if !strings.Contains(jump, "pages >= HIST_JUMP_MAX") {
		t.Fatal("goHistoryTop 失去页数上界：游标失灵时「回到顶部」会变成无限循环")
	}

	// ── ⑥ 两个触发点：近顶翻页、回到顶部先拉到底 ──
	onScroll := jsFn(t, app, "onScroll: function () {")
	if !strings.Contains(onScroll, "loadOlderHistory()") {
		t.Fatal("滚动不再触发取更旧：分页只解决了首屏，长会话翻不到头")
	}
	top := jsFn(t, app, "scrollToTop: function () {")
	if !strings.Contains(top, "goHistoryTop()") {
		t.Fatal("「回到顶部」不先补拉：分页后它只滚到当前页的顶，用户按下去看到的仍是半截会话")
	}
}

// TestHistoryFramePageContract 钉的是「内嵌历史帧也必须是一页」这半边。
//
// 这一半比刷新那半边更要命：同步 /chat 的回包、DONE 帧、热重连的 history 帧每一轮都会走到，
// 只要其中一处还发整段，一轮收尾就把刚分页好的那一屏整块重画一遍 ——
// 「刷新不一次画完」这条策略在用户眼里当场失效，而且没有任何报错。
func TestHistoryFramePageContract(t *testing.T) {
	app := readStatic(t, "app.js")
	chat := goStripLineComments(readGo(t, "handler/chat_handler.go"))
	handler := goStripLineComments(readGo(t, "handler/worker_handler.go"))

	// ── Go 侧：四处内嵌历史全部走尾页装配，且整段下发那两条真的不在了 ──
	if !strings.Contains(handler, "const historyTailPage = 13") {
		t.Fatal("historyTailPage 没定义或改了值：内嵌帧的页数与前端 HIST_PAGE 分叉，两侧窗口口径不一致")
	}
	if n := strings.Count(chat, "historyPageFrame(sid)") + strings.Count(chat, "historyForReconnect(sid)"); n < 4 {
		t.Fatalf("chat_handler 只有 %d 处走尾页装配（应为 4）：剩下的那处还在下发整段历史", n)
	}
	if strings.Contains(chat, `historyJson(sid, 0, 0)`) {
		t.Fatal("chat_handler 里仍出现 historyJson(sid, 0, 0)：又一处整段下发")
	}
	// safeHistory 的返回类型必须是信封对象；退回 jsonx.Array 就是「DONE 帧又发裸数组」，
	// 前端读到 page.items=undefined 会当场跳过重建（静默：页面对话照常，只是每次收尾不重画）。
	if !strings.Contains(chat, "frame jsonx.Object") {
		t.Fatal("safeHistory 不再返回信封对象：DONE 帧的 history 退回裸数组，前端整帧重建静默失效")
	}
	// sessionId 是前端那条准判据的唯一来源，而它现在只有一个装配点（信封本体，三处出口共用）。
	// 这一格钉「不许长出第二个出处」：两处内嵌帧各自再 Put 一次，后写就把前写盖掉了，
	// 而「某条路径漏盖」不报错，只是那一路静默失去归属判据。
	if n := strings.Count(handler, `out.Put("sessionId", sid)`); n != 1 {
		t.Fatalf("信封里点名会话的装配点有 %d 处（应为 1，住在 historyPageEnvelope）：出现第二个出处就是两份写覆盖", n)
	}
	if n := strings.Count(handler, "historyPageEnvelope(items, hasOlder, sid)"); n != 2 {
		t.Fatalf("内嵌帧走带会话名的信封装配的有 %d 处（应为 2：historyPageFrame 与 historyForReconnect）：少一处就是那条路径不回 sessionId", n)
	}

	// ── JS 侧：三处重建都改吃信封，且判据只有一个出处 ──
	for _, fn := range []string{"function submitSync(payload) {", "function onHistory(data) {", "function finishLive(d) {"} {
		body := jsFn(t, app, fn)
		if !strings.Contains(body, "historyPageUsable(") || !strings.Contains(body, "renderHistory(") {
			t.Fatalf("%s 不再同时走 historyPageUsable + renderHistory：这一处重建少了陈旧判定", fn)
		}
		if strings.Contains(body, "data.history.length") || strings.Contains(body, "d.history.length") {
			t.Fatalf("%s 还把 history 当数组用（.length）：信封化后这条判据恒假", fn)
		}
	}
	// 只禁「还在被调用/还定义着」，注释里点名旧判据是允许的（那条判据为什么必须退场，正是这一族的来历）。
	if strings.Contains(app, "historyCoversDom(") {
		t.Fatal("historyCoversDom 还在被调用：分页后「页里没有那句更旧的正文」成了常态，这条子串判据会天天误拦重建")
	}
	usage := jsFn(t, app, "function historyPageUsable(page) {")
	for _, p := range []string{"historyPageIsMine(page)", "pageMax < domMax"} {
		if !strings.Contains(usage, p) {
			t.Fatalf("historyPageUsable 缺判据 %q：陈旧/跨会话的帧会被拿来替换窗口", p)
		}
	}
	// 判据本体只许住在一个地方：上翻（loadOlderHistory）与整帧重建共用它。
	// 抄成两份的后果不是「两份都错」，而是改一处另一处仍按旧口径渲染 —— 那正是「别的会话被画进来」。
	mine := jsFn(t, app, "function historyPageIsMine(page) {")
	for _, p := range []string{"page.sessionId !== S.sessionId", "return false"} {
		if !strings.Contains(mine, p) {
			t.Fatalf("historyPageIsMine 缺 %q：会话归属判据没了，翻页取到别人的会话也会照画", p)
		}
	}

	// ── 窗口替换：只换窗口那一段，更旧的行原地留着 ──
	rh := jsFn(t, app, "function renderHistory(list, page) {")
	if strings.Contains(rh, "innerHTML") {
		t.Fatal("renderHistory 里又出现 innerHTML：整块清空会把上翻前插进来的更旧行一起抹掉")
	}
	if !strings.Contains(rh, "replaceHistoryWindow(body, list, fragment, historyWindowIsForeign(page))") {
		t.Fatal("renderHistory 不走 replaceHistoryWindow：窗口切分丢了，等于回到整块重画")
	}
	if !strings.Contains(rh, "renumberUserMid(body)") {
		t.Fatal("renderHistory 没整屏重排 data-mid：保留段还在而编号从 1 重来，「改第 N 条」会命中错的那条")
	}
	replace := jsFn(t, app, "function replaceHistoryWindow(body, list, fragment, wholeScreen) {")
	if !strings.Contains(replace, "while (body.children.length > cut) body.removeChild(body.lastChild)") {
		t.Fatal("replaceHistoryWindow 不删切点之后的行：新旧两份窗口同时挂在屏上（消息重复）")
	}
	// 未落库的流式气泡没有 data-seq，必须被这道切分顺带删掉，否则它与页里那条已落库的行重复。
	// 判据落在这里：只有「seq>0 且 seq<页首」才算更旧段，缺 seq 一律归到要替换的那一半。
	if !strings.Contains(replace, "min > 0 && s > 0 && s < min") {
		t.Fatal("replaceHistoryWindow 的切分判据变了：没有 data-seq 的行不再被替换，DONE 重建会画出重复气泡")
	}
	// data-seq 必须由共用构建器盖上（前插与重建同一份），且分隔线跟它下面那条消息同 seq，
	// 否则切点停在分隔线上，留下一条没有归属的孤线。
	frag := jsFn(t, app, "function buildHistoryFragment(list) {")
	if !strings.Contains(frag, "stampSeq(renderMessage(m), m.seq, m.taskId)") ||
		!strings.Contains(frag, "stampSeq(buildRoundSep(m.round, m.roundTotal), m.seq, m.taskId)") {
		t.Fatal("buildHistoryFragment 不再盖 data-seq：窗口边界在 DOM 里没有落点，切不出更旧段")
	}
}

// TestHistoryPageCeilingContract 钉「每页有硬行数天花板」，以及切开半截轮之后的三处补偿。
//
// 天花板是这次改动的本体：一个超长任务曾把「13 行的一页」撑成整段历史，刷新侧当场退化回分页
// 之前的行为，而且一句报错都没有。三处补偿是它的代价，每一处都能被静默改回去：
//
//	· 轨迹轮次归属改按时间锚点平移（attach_trace.go 的 roundBaseAt）——把 r0 钉回常量 1 只在超长轮里露馅；
//	· 热重连把窗口锚在最后一条提问之后——退化成「先读进来再截掉」时页首 seq 会与游标不一致；
//	· 步骤收据芯片不许给「已经上了屏那一轮」的更旧半截盖第二枚（stampTurnSteps 的 openTailTask）——
//	  少了它只是芯片挂在错的那条消息上，没人会报。
func TestHistoryPageCeilingContract(t *testing.T) {
	dao := goStripLineComments(readGo(t, "../dao/impl/conversation_dao_message.go"))
	svc := readGo(t, "../dao/services/conversation.go")
	attach := goStripLineComments(readGo(t, "handler/attach_trace.go"))
	handler := goStripLineComments(readGo(t, "handler/worker_handler.go"))
	app := readStatic(t, "app.js")

	// ── 天花板本体：上限就是 limit，hasOlder 由同一支探针顺带给出 ──
	if !strings.Contains(dao, "hasOlder := len(probe) > limit") {
		t.Fatal("DAO 每页硬天花板的判据变了：页大小重新由任务长度决定，一个超长一轮就能把一页撑成整段历史")
	}
	if !strings.Contains(dao, "probe = probe[:limit]") {
		t.Fatal("DAO 没丢掉探针多取的那一行：它就是页外的第一行，留在页里等于每页都多画一条")
	}
	// 整轮回填那套必须真的不在：它一回来，上面的上限就形同不存在，hasOlder 也跟着说谎。
	for _, gone := range []string{"listTaskRowsBefore", "existsOlder(", "repeatPlaceholders("} {
		if strings.Contains(dao, gone) {
			t.Fatalf("DAO 里仍有 %s：按整轮回填就是把「对齐整轮」换回天花板的代价，分页对超长轮彻底失效", gone)
		}
	}
	// 服务接口那半边同步口径：它不参与运行，却是「边界可以切在半轮」唯一写给后来人的声明。
	if !strings.Contains(svc, "返回行数有硬天花板") || !strings.Contains(svc, "LastUserSeq(sessionID string) int") {
		t.Fatal("DAO 接口这半边没跟上：页大小口径与热重连锚点都在服务接口上声明，改实现不改这里，下一处调用会照着旧口径写")
	}

	// ── 补偿一：段内窗口的首条 assistant 可以从第 r0 轮起，映射整体平移 ──
	for _, p := range []string{
		"roundBaseAt(seg.rows, rounds, rows[win[0]].CreatedAt)",
		"k := rounds[i] - r0",
		"if k < 0 {",
		"if k >= len(win) {",
	} {
		if !strings.Contains(attach, p) {
			t.Fatalf("attach_trace 缺 %q：页从一轮中间切开时轨迹会整轮错挂到下一条消息上（刷新后节点串轮）", p)
		}
	}

	// ── 补偿二：热重连把窗口锚在最后一条提问之后，而不是先读进页里再截掉 ──
	for _, p := range []string{"h.conversations.LastUserSeq(sid)", "before = lastUser + 1",
		"h.historyJsonPage(sid, before, historyTailPage)"} {
		if !strings.Contains(handler, p) {
			t.Fatalf("historyForReconnect 缺 %q：重连帧不再以提问收尾，在飞那轮的行会被画成两条已完成气泡", p)
		}
	}

	// ── 补偿三：DOM 每行带任务戳，前插的更旧一页据此认出「屏上那一轮的更旧半截」 ──
	stamp := jsFn(t, app, "function stampSeq(node, seq, taskId) {")
	if !strings.Contains(stamp, "node.setAttribute('data-htask', taskId)") {
		t.Fatal("stampSeq 不再盖 data-htask：半截轮在前插的页尾没有识别键，同一轮会盖出第二枚步骤收据")
	}
	// 刻意不复用 data-task-id：那个属性在聊天气泡与任务行上是两个读者各自的键，给每行历史盖上它
	// 等于扩大那两处判据的命中集合，一次正常上翻就能让后续同任务的气泡被当成重复而永久漏渲染。
	if strings.Contains(stamp, "'data-task-id'") {
		t.Fatal("stampSeq 把任务戳盖到了 data-task-id 上：聊天气泡与任务行的去重都会跟着误判")
	}
	pre := jsFn(t, app, "function prependOlder(items, page) {")
	if !strings.Contains(pre, "stampTurnSteps(items, headTask)") {
		t.Fatal("prependOlder 不再传屏上最旧那行的任务：更旧一页的尾组会被当成整轮收尾来盖芯片")
	}
	// 读取时机承重：插完之后屏顶就是这一页自己的第一行，判据会永远命中「同轮」而谁都不盖。
	if strings.Index(pre, "var headTask = domHeadTask();") > strings.Index(pre, "body.insertBefore(") {
		t.Fatal("prependOlder 在前插之后才读 domHeadTask：判据读到的是新页自己，半截轮的识别整个失效")
	}
	chip := jsFn(t, app, "function stampTurnSteps(list, openTailTask) {")
	for _, p := range []string{"msgs[0].taskId === openTailTask", "if (todos && !halfOpen)", "tail = halfOpen ? null : todos"} {
		if !strings.Contains(chip, p) {
			t.Fatalf("stampTurnSteps 缺 %q：同一步骤收据会在半截轮与真收尾那两个位置各画一枚", p)
		}
	}
	// 判据只许作用在尾组：中间每一组都在下一条 user 处封口，那一定是完整一轮，一律照盖。
	if strings.Count(chip, "close(true)") != 1 || !strings.Contains(chip, "close(false)") {
		t.Fatal("stampTurnSteps 的半截判据不再只作用在尾组：中间那些完整轮次也会被跳过，芯片整族静默消失")
	}
	// 刷新整屏重画那一支必须不传判据：那一屏的尾组就是最新一轮，芯片正该盖在它身上。
	rh := jsFn(t, app, "function renderHistory(list, page) {")
	if !strings.Contains(rh, "stampTurnSteps(list)") || strings.Contains(rh, "stampTurnSteps(list, ") {
		t.Fatal("renderHistory 也把屏上任务传进了 stampTurnSteps：最新一轮的收据会被自己判成半截而不盖")
	}
}

// TestHistoryWindowIdentityContract 钉「窗口切分只在同一个会话的行之间切」这一族（缺陷 A 的围栏）。
//
// 用户报的现象是「文档管理那个会话的内容，切到别的员工身上还挂在屏幕上」。这一族的失败方式全静默：
// 屏上多留了一段别人的行、游标跟着那个假屏顶走，页面照旧能用，只是新会话更旧的行从此再也翻不上来。
//
// 根因不在「没带 workerId/sessionId」——请求两侧都带了，服务端也过了归属闸，前端那三条陈旧判定
// （世代号 / S.sessionId / 游标）同样都在。它们全都是「回包 vs 当下」的比较，而切换动作早于回包
// 就把 S.sessionId 挪走了，于是比较恒等成立、一条都不命中。真正承重的是另一件事：
//
//	· messages.seq 是**会话内**序号（appendMessageOn 取 MAX(seq) WHERE session_id=? 再 +1），
//	  两个会话都有 seq=1，所以「屏顶比这一页的页首更旧」在跨会话时照样成立 ——
//	  replaceHistoryWindow 就把上一个会话的行当成了「我这一屏更旧的那一段」整段保留。
//
// 于是这一族要钉的是：屏有一个会话身份、这个身份只有一个写入者、切分前必须按它判一次外来。
func TestHistoryWindowIdentityContract(t *testing.T) {
	app := readStatic(t, "app.js")

	// ── ① 身份是 S 上的一个字段，初值必须「说不清属于谁」 ──
	// 这里不钉字面写法（'' / null 都是「说不清」，钉死排版只会让等价改写变红），钉的是两件事：
	// 字段得在 S 上声明，且初值不许抄当前会话 —— 非空初值会让首屏那一次重建把自己判成外来，
	// 于是每次刷新都整屏重画，上翻前插进来的更旧行被一起抹掉（分页的另一半当场失效，且不报错）。
	decl := ""
	for _, line := range strings.Split(app, "\n") {
		if strings.Contains(line, "_histWinSid:") && !strings.Contains(line, "S._histWinSid") {
			decl = strings.TrimSpace(line)
		}
	}
	if decl == "" || strings.Contains(decl, "S.") {
		t.Fatal("S._histWinSid 没在状态对象里声明，或初值抄了当前会话：窗口会话身份没有「未知」这一态")
	}

	// ── ② 唯一写入者：整份 app.js 只许有一处写它，且那一处住在 noteHistoryWindow 里 ──
	// 抄成第二处的后果不是「两处都错」，而是改一处另一处仍按旧身份切分 —— 那正是「别的会话被拼进来」。
	const write = "S._histWinSid = (page && page.sessionId) || '';"
	if n := strings.Count(app, "S._histWinSid ="); n != 1 {
		t.Fatalf("窗口会话身份有 %d 处写入（应为 1，住在 noteHistoryWindow）：出现第二个出处就是两份写互相覆盖", n)
	}
	note := jsFn(t, app, "function noteHistoryWindow(list, page, prevHasOlder) {")
	if !strings.Contains(note, write) {
		t.Fatal("noteHistoryWindow 不再从信封里记会话身份：游标与身份分了家，切分判据读的是上一屏的身份")
	}
	// 三个整屏重画/作废口都必须经过这位唯一写入者，否则身份会与屏上的行脱钩。
	for fn, msg := range map[string]string{
		"function renderHistory(list, page) {": "renderHistory 不记身份：换会话后第一次重建仍按旧身份切",
		"function prependOlder(items, page) {": "prependOlder 不记身份：前插后身份停在旧屏",
		"function clearChatBody() {":           "clearChatBody 不作废游标：切会话时上翻会把上一个会话的行插进新会话",
		"function resetChatState() {":          "resetChatState 不作废身份：切走之后 S._histWinSid 还指着上一个会话",
	} {
		if !strings.Contains(jsFn(t, app, fn), "noteHistoryWindow(") {
			t.Fatal(msg)
		}
	}

	// ── ③ 判据本体：只许比「屏上的身份 vs 这一页点名的会话」 ──
	foreign := jsFn(t, app, "function historyWindowIsForeign(page) {")
	if !strings.Contains(foreign, "!!sid && !!S._histWinSid && sid !== S._histWinSid") {
		t.Fatal("historyWindowIsForeign 的判据变了：任一侧说不清会话时不再放行，或跨会话不再拦")
	}
	// 不许拿 S.sessionId 当参照：那正是这个 bug 的整个来历 —— 切换动作在回包之前就把 S.sessionId
	// 挪到了新会话，「回包 vs 当下」这一族比较因此恒等成立。屏上的行属于谁，只有屏自己知道。
	if strings.Contains(foreign, "S.sessionId") {
		t.Fatal("historyWindowIsForeign 改成和 S.sessionId 比：切完再画时两者已经相等，这一条恒不成立")
	}

	// ── ④ 切分侧：外来身份必须真的把切点钉回 0，两处都得在 ──
	replace := jsFn(t, app, "function replaceHistoryWindow(body, list, fragment, wholeScreen) {")
	// 第一处：cut 的初值。只改这一处的话循环仍会把 cut 抬起（屏顶那些「更旧的假行」被判成更旧段），
	// 于是整屏换掉变成只换掉后半屏 —— 症状与修复前一模一样。
	if !strings.Contains(replace, "cut = wholeScreen ? 0 : kids.length") {
		t.Fatal("replaceHistoryWindow 的切点初值不再认 wholeScreen：外来会话的屏只换掉后半截")
	}
	// 第二处：循环闸门。少了它，屏顶第一行只要 seq<页首就会被当成更旧段留着。
	if !strings.Contains(replace, "for (var i = 0; !wholeScreen && i < kids.length; i++)") {
		t.Fatal("replaceHistoryWindow 的切分循环不再看 wholeScreen：假屏顶仍然会把 cut 抬起来")
	}
	// 传参那一头：renderHistory 必须在替换之前算这个实参（见它那一行的注释）——
	// 判据读的就是 S._histWinSid，而 noteHistoryWindow 一跑就把它覆盖成这一页的会话了。
	rh := jsFn(t, app, "function renderHistory(list, page) {")
	if strings.Index(rh, "replaceHistoryWindow(body, list, fragment, historyWindowIsForeign(page))") >
		strings.Index(rh, "noteHistoryWindow(list, page, prevOlder)") {
		t.Fatal("renderHistory 先记身份再判外来：判据读到的是刚被覆盖的同一份，恒说自己不是外来的")
	}

	// ── ⑤ 切走那一刻就把屏清空（回包之前就生效的那一半） ──
	// 渲染侧那一条要等新的一页到了才起作用；中间这段时间屏上挂着的就是别人的会话（用户截图那一幕）。
	reset := jsFn(t, app, "function resetChatState() {")
	if !strings.Contains(reset, "chatBody.innerHTML = ''") {
		t.Fatal("resetChatState 不再清空聊天区：切员工后旧会话的行要一直挂到新历史回包（或永远挂着）")
	}
	// 清空之后必须走唯一写入者作废游标：直接改 S._hist* 会留下「屏空着、游标还指着上一个会话」，
	// 下一次上翻就拿错 before（那条 query 会把上一个会话的行要回来）。
	if !strings.Contains(reset, "noteHistoryWindow([], null, false)") {
		t.Fatal("resetChatState 不作废分页窗口：清完屏游标还指着上一个会话的更旧段")
	}

	// ── ⑥ 测试出口：这一族的判据要能在真浏览器里被点名（e2e HP-33 吃的就是它） ──
	// 不挂出来的话 e2e 只能自己重算一遍「什么算外来」，那就变成测测试自己的口径。
	seam := jsFn(t, app, "window.__histPagingForTest = {")
	if !strings.Contains(seam, "historyWindowIsForeign: historyWindowIsForeign") {
		t.Fatal("__histPagingForTest 不再交出 historyWindowIsForeign：跨会话切分在真浏览器里不可测")
	}
}
