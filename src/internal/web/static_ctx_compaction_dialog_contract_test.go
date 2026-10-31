package web

// 「压缩前后对比 / 已移出的记录」这一族的前后端契约（用量弹层那一行入口 + 独立弹窗 + 三个接口）。
//
// 这一族全部是新增的读路与第一条往回写的路，所以它没有历史行为可以对照，只能把**口径**钉住。
// 钉的都是些编译得过、点得开、却会静默说错话的形状：
//   1. 键名各改一侧：JS 读 r.restored 而后端 Put("restoredNum")，弹窗照样打开，只是每一句
//      话术都走「没改动任何记录」那一支；
//   2. 把两份截断快照（before_json/after_json）当原文摆出来 —— 它看着像原文其实残缺，
//      而这一族存在的理由就是「让人看清被移走的是什么」；
//   3. 「全部恢复」如果在前端拿 rows.length 展开成一份具体清单，界面一被截断就变成静默漏恢复；
//      解释必须在后端（agent 层），前端只传空 ids；
//   4. 放回 0 条却去重算读数 = 把 provider 那条 sent_tokens 归零，用户多点一次按钮，
//      顶部百分比就凭空没了，而库里一个字节都没动。
//
// 与 TestStaticCtxCompactBtnShape 那一族的分工：那一份钉「压下去」，这一份钉「压完了、看的见、能反手」。

import (
	"regexp"
	"strings"
	"testing"
)

// TestStaticCtxFoldedEntryLine 用量弹层那一行入口：判据、两种标签、点击去处与 CSS 四方同源。
//
// 判据是两个数（已移出的条数 + 压过几次），不是其中一个：只看 outOfContext 会漏掉
// 「压过、但那些行后来全被放回了」那种会话 —— 那里头恰好有该给人看的对比。
func TestStaticCtxFoldedEntryLine(t *testing.T) {
	app := readStatic(t, "app.js")
	render := jsTopFunc(t, app, "function renderCtxUsage(d, host) {")

	for _, want := range []string{
		`d.outOfContext`,
		`d.compactionCount`,
		`class="ctx-folded-row"`,
		`class="ctx-folded-btn"`,
		`'已移出 ' + foldedN + ' 条 · 压缩前后对比'`,
		`'压缩前后对比'`,
	} {
		if !strings.Contains(render, want) {
			t.Fatalf("renderCtxUsage 的入口行不再含 %q：那一行的判据或两种标签与后端脱钩", want)
		}
	}
	if !strings.Contains(render, `body.querySelector('.ctx-folded-btn')`) {
		t.Fatal("入口行不再由窗体内选择器取回：弹层每 1.5s 重画一次，绑定点必须跟着重画走")
	}
	if !strings.Contains(render, "openCtxCompactionDialog()") {
		t.Fatal(".ctx-folded-btn 的 click 不再派给 openCtxCompactionDialog：那一行渲染出来但没人按得动")
	}
	// 两个数都是零就整行不画：挂一枚点开是空表的常驻按钮，等于给用户一个假的出口。
	if !strings.Contains(render, "if (foldedN > 0 || (d.compactionCount || 0) > 0) {") {
		t.Fatal("入口行的渲染判据换了：两个数都是零时这一行必须不画（挂一枚点开是空表的常驻按钮，等于给用户一个假的出口）")
	}
	for _, sel := range []string{".ctx-folded-row", ".ctx-folded-btn"} {
		cssRule(t, sel)
	}
}

// TestStaticCtxCompactionPayloadKeysMatchJS 三个回包的键名两侧同字。
//
// 逐条列出而不是拿正则扫全集：这里的每一条都是界面上某个具体格子唯一的出处，
// 少一个键的症状各不相同（少 folded → 「移出 0 条」；少 tokens → 「全部恢复」不知代价）。
func TestStaticCtxCompactionPayloadKeysMatchJS(t *testing.T) {
	handler := readGo(t, "handler/worker_context_compact_handler.go")
	usage := readGo(t, "handler/worker_query_handler.go")
	app := readStatic(t, "app.js")
	action := jsTopFunc(t, app, "function cxhActionText(it) {")
	history := jsTopFunc(t, app, "function cxhRenderHistory(list) {")
	detail := jsTopFunc(t, app, "function cxhDetail(it) {")
	folded := jsTopFunc(t, app, "function cxhRenderFolded(d, byId) {")
	result := jsTopFunc(t, app, "function cxhResultText(r) {")
	histBody := goFuncBody(t, handler, "func (h *WorkerQueryHandler) contextCompactions(")
	foldedBody := goFuncBody(t, handler, "func (h *WorkerQueryHandler) contextFolded(")
	restoreBody := goFuncBody(t, handler, "func (h *WorkerQueryHandler) contextRestore(")

	// 压过哪几次：读的是那一次动了几条、没动的原因、前后两个时刻的读数、当时生效的参数与归属。
	for _, k := range []string{"acted", "folded", "blocked", "blockedText", "target", "mode",
		"round", "runId", "reason", "threshold", "ratio", "params",
		"estBefore", "estAfter", "lenBefore", "lenAfter", "createdAt", "id"} {
		if !strings.Contains(histBody, `Put("`+k+`"`) {
			t.Fatalf("contextCompactions 不再回传 %q：上半区那一行只能显示一个假的 0 或空白", k)
		}
	}
	for _, k := range []string{"acted", "folded", "blockedText", "blocked", "target", "mode",
		"round", "runId", "reason", "threshold", "ratio", "params",
		"estBefore", "estAfter", "lenBefore", "lenAfter", "createdAt", "id"} {
		jsSide := action + history + detail + jsTopFunc(t, app, "function cxhRender(hist, folded) {")
		if regexp.MustCompile(`\.`+regexp.QuoteMeta(k)+`\b`).FindString(jsSide) == "" {
			t.Fatalf("弹窗不再读 %s：后端还在给，界面却不显示 —— 键名一侧改了", k)
		}
	}
	// 已移出的行：那一列的量是「全部恢复」唯一能说清代价的依据。
	for _, k := range []string{"items", "tokens", "unattributed", "count", "sessionId"} {
		if !strings.Contains(foldedBody, `Put("`+k+`"`) {
			t.Fatalf("contextFolded 不再回传 %q：弹窗那一列会缺原文/缺代价/缺「查不到归属」的交代", k)
		}
	}
	for _, k := range []string{"items", "tokens", "unattributed"} {
		if regexp.MustCompile(`d\.`+regexp.QuoteMeta(k)+`\b`).FindString(folded) == "" {
			t.Fatalf("cxhRenderFolded 不再读 d.%s：那一格是唯一说清代价的地方", k)
		}
	}
	// 逐行归属：后端算好了 compactionId，界面必须用得上它，否则那一趟配对是白跑。
	if !strings.Contains(foldedBody, `Put("compactionId"`) {
		t.Fatal("contextFolded 不再标出每一行属于哪一次压缩：unattributed 那句「只能逐条挑」就成了假话")
	}
	if !strings.Contains(jsTopFunc(t, app, "function cxhRow(m, byId) {"), "m.compactionId") {
		t.Fatal("弹窗不再读 m.compactionId：归属算出来了却没地方显示，那一列还是认不出是谁压的")
	}
	// 放回的回包：三个方向相反的数加一句为什么。
	for _, k := range []string{"requested", "restored", "kept", "blocked", "blockedText",
		"estBefore", "estAfter", "readingUpdated"} {
		if !strings.Contains(restoreBody, `Put("`+k+`"`) {
			t.Fatalf("contextRestore 不再回传 %q：那一句结果话术就缺一个它必须交代的量", k)
		}
		if regexp.MustCompile(`r\.`+regexp.QuoteMeta(k)+`\b`).FindString(result) == "" &&
			!strings.Contains(jsTopFunc(t, app, "function cxhRestore(ids) {"), "r."+k) {
			t.Fatalf("前端不再读回包里的 %s：后端给了也没人看，那一句话会走错分支", k)
		}
	}
	// 用量接口那两个数（入口行的判据）。
	for _, k := range []string{"outOfContext", "compactionCount"} {
		if n := strings.Count(usage, `Put("`+k+`"`); n != 2 {
			t.Fatalf("contextUsage 里 %s 应恰好回传 2 次（有读数行 / 无读数行两支各一次），实际 %d 次 —— 少一支就是那一支的入口行永远不出现", k, n)
		}
	}
}

// TestStaticCtxCompactionRoutesAndHandlers 三个接口在路由表与登记处都在，且各只有一处登记。
//
// 与 TestStaticCtxCompactBackendWiring 同一手法：routes.go 那份清单是接口唯一的对外说明，
// register() 里多出来的一处就是私接的第二入口（权限表管不到它）。
func TestStaticCtxCompactionRoutesAndHandlers(t *testing.T) {
	routes := readGo(t, "routes.go")
	reg := readGo(t, "handler/worker_query_handler.go")
	handler := readGo(t, "handler/worker_context_compact_handler.go")

	for _, want := range []struct {
		table, mount string
	}{
		{`{"GET", "/api/ai/workers/:id/context-compactions", "worker"}`, `r.Get(p+"/:id/context-compactions", h.contextCompactions)`},
		{`{"GET", "/api/ai/workers/:id/context-folded", "worker"}`, `r.Get(p+"/:id/context-folded", h.contextFolded)`},
		{`{"POST", "/api/ai/workers/:id/context-restore", "worker"}`, `r.Post(p+"/:id/context-restore", h.contextRestore)`},
	} {
		if !strings.Contains(routes, want.table) {
			t.Fatalf("routes.go 的 RouteTable 少了 %s：接口不在权限表里就没有对外说明", want.table)
		}
		if n := strings.Count(reg, want.mount); n != 1 {
			t.Fatalf("worker_query_handler.go 里 %s 的登记应恰好 1 次，实际 %d 次", want.mount, n)
		}
	}
	for _, sig := range []string{"func (h *WorkerQueryHandler) contextCompactions(",
		"func (h *WorkerQueryHandler) contextFolded(", "func (h *WorkerQueryHandler) contextRestore("} {
		if !strings.Contains(handler, sig) {
			t.Fatalf("handler 里找不到 %s：登记与实现分家了", sig)
		}
	}
	// 前端调的三个 URL 必须与登记的三个路径同字（拼错的那一支是 404，症状是弹窗一句「读不出压缩记录」）。
	app := readStatic(t, "app.js")
	open := jsTopFunc(t, app, "function openCtxCompactionDialog() {")
	call := jsTopFunc(t, app, "function cxhRestore(ids) {")
	for _, want := range []string{`base + '/context-compactions' + q`, `base + '/context-folded' + q`,
		`API + '/' + S.worker.id + '/context-restore'`} {
		if !strings.Contains(open+call, want) {
			t.Fatalf("前端不再按 %s 请求：那一支接口没人调，弹窗只会显示空表", want)
		}
	}
}

// TestStaticCtxCompactionNeverSendsTruncatedSnapshots 那两份按内容截断过的快照不过线。
//
// 这一条禁的是最容易「顺手就加」的一种改法：审计表里就有 before_json/after_json，接口把它们带回来
// 编译得过、界面上也真有东西显示，而那份「压缩前的原文」其实每段都被 clip 过（usageJSONByteCap +
// entryCap）。用户拿它当原文去决定要不要放回，就是被一份残缺快照骗了。
func TestStaticCtxCompactionNeverSendsTruncatedSnapshots(t *testing.T) {
	handler := readGo(t, "handler/worker_context_compact_handler.go")
	app := readStatic(t, "app.js")

	hist := goFuncBody(t, handler, "func (h *WorkerQueryHandler) contextCompactions(")
	for _, banned := range []string{"before_json", "after_json", `"beforeJson"`, `"afterJson"`, "BeforeJSON", "AfterJSON"} {
		if strings.Contains(hist, banned) {
			t.Fatalf("contextCompactions 开始回传 %s：那是按内容截断过的快照，逐条原文只能走 context-folded（读 messages 现值）", banned)
		}
	}
	if strings.Contains(app, "beforeJson") || strings.Contains(app, "afterJson") {
		t.Fatal("前端出现了 beforeJson/afterJson：弹窗里那些「原文」的出处必须是 messages 现值，不是审计快照")
	}
	// 反向那一格：接口必须真的读轻列集，否则「列出压过哪几次」每刷一次就把整表 JSON 搬回内存。
	dao := readGo(t, "../dao/impl/conversation_dao_compaction.go")
	body := goFuncBody(t, dao, "func (d *ConversationDao) ListCompactions(")
	if !strings.Contains(body, "compactionLightCols") {
		t.Fatal("ListCompactions 不再用轻列集：审计表每压一次多一行，前后两份 JSON 单行可达 2 MiB")
	}
	if strings.Contains(body, "before_json") || strings.Contains(body, "after_json") {
		t.Fatal("ListCompactions 的列集里出现了那两份 JSON：列表那一读不该搬原文")
	}
}

// TestStaticCtxRestoreCallKeepsTheSameDiscipline 放回那一路沿压缩那一路的四条规矩（都出过事）。
//
//  1. cxhBusy 是模块级：写进渲染函数就等于每 1.5s 重画时清零，连点两次就是两次落库；
//  2. 拆标记只许挂在链路末端：挂在成功分支里，一次 409 就把这一族永久钉在「正在放回…」；
//  3. 服务端自己判运行中（另一个标签页/后台任务正在跑时，中途改 in_context 会让
//     「本轮发了什么」与库里剩什么分叉）；
//  4. 真的放回成功了必须重取读数 —— 面板那一行的「已移出 N 条」与弹窗自己都在旧数上。
func TestStaticCtxRestoreCallKeepsTheSameDiscipline(t *testing.T) {
	app := readStatic(t, "app.js")
	handler := readGo(t, "handler/worker_context_compact_handler.go")
	call := jsTopFunc(t, app, "function cxhRestore(ids) {")
	body := goFuncBody(t, handler, "func (h *WorkerQueryHandler) contextRestore(")

	if n := strings.Count(app, "var cxhBusy = false;"); n != 1 {
		t.Fatalf("模块级 cxhBusy 应恰好声明 1 次，实际 %d 次 —— 0 次＝状态随重画丢失，2 次＝两份真相", n)
	}
	if !strings.Contains(call, "if (!S.worker || cxhBusy) return;") {
		t.Fatal("cxhRestore 少了「已在放回中就返回」那道闸：连点会出两次落库，第二次的条数是假的")
	}
	if !strings.Contains(body, "h.owner.cancels.Busy(sid) || h.owner.cancels.Busy(w.ID)") {
		t.Fatal("放回不再由服务端判运行中：本轮在跑时改 in_context，模型收到的那份历史与库里剩的会分叉")
	}
	if !strings.Contains(body, "agentsvc.ManualRestorer") {
		t.Fatal("放回不再走 ManualRestorer 类型断言：agent 不支持时会当成「放好了」播报成功")
	}
	// 两个分支各自拆标记（这一路是 .then(onOk, onErr) 那种写法，没有末端 .then）。
	// 漏拆任何一支 = 这一族永久钉在「正在放回…」：409 与网络失败走的正是后一支。
	if n := strings.Count(call, "cxhBusy = false;"); n != 2 {
		t.Fatalf("cxhRestore 里拆标记应恰好 2 次（成功支与失败支各一次），实际 %d 次 —— 少哪一支，那一支按完就再也点不动", n)
	}
	errBranch := strings.Index(call, "}, function (e) {")
	if errBranch < 0 || !strings.Contains(call[errBranch:], "cxhBusy = false;") {
		t.Fatal("失败那一支没拆 cxhBusy：一次 409（本轮仍在运行）之后「恢复所选/全部恢复」就永久点不动了")
	}
	if !strings.Contains(call, "loadCtxUsage()") {
		t.Fatal("放回成功后不再重取读数：入口行那句「已移出 N 条」住在 context-usage 的回包里，不重读就是旧数")
	}
	// 只放回成功了才重读：restored=0 时库里没动，重读会把一次空点击画成「刚刚改过什么」。
	if i, j := strings.Index(call, "if (!r || r.restored > 0) {"), strings.Index(call, "loadCtxUsage()"); i < 0 || j < i {
		t.Fatal("loadCtxUsage 不在 restored>0 那一支里：一条都没改也去重读，把空点击洗成一次动作")
	}
}

// TestStaticCtxRestoreAllIsBackendsJob 「全部恢复」传空 ids，展开成具体清单是 agent 层的事。
//
// 前端拿 rows.length 展开是编译得过、点得开的一种改法，而它的后果是一次静默的漏恢复：
// 列表若被截断（或回包路上又有新行被压掉），恢复的就只有看得见的那几条，界面还报「放回了」。
func TestStaticCtxRestoreAllIsBackendsJob(t *testing.T) {
	app := readStatic(t, "app.js")
	folded := jsTopFunc(t, app, "function cxhRenderFolded(d, byId) {")

	if !strings.Contains(folded, "cxhRestore([])") {
		t.Fatal("「全部恢复」不再传空 ids：那一步一旦在前端展开成具体清单，界面上看不见的行就成了静默的漏恢复")
	}
	if regexp.MustCompile(`cxhRestore\(\s*(cxhRows|rows)\.map`).FindString(folded) != "" {
		t.Fatal("「全部恢复」改成了在前端摊开行 id：这一族的总数只能由后端按当前库里 in_context=0 的那些行来定")
	}
	if !strings.Contains(folded, "不是只放列表里看得见的这些") {
		t.Fatal("「全部恢复」那句 title 没了：这枚按钮的语义（全部 vs 可见）是唯一能在人按下之前说清的地方")
	}
	// 后端那一层的解释也要在：空 ids → 取当前全部已移出的行（DAO 收到空清单仍然是 0 条）。
	manual := readGo(t, "../agent/impl/context_compact_manual.go")
	restore := goFuncBody(t, manual, "func (a *DefaultAgent) RestoreContextRows(")
	if !strings.Contains(restore, "a.conversationDao.ListOutOfContext(sid)") {
		t.Fatal("RestoreContextRows 不再把空 ids 展开成当前全部已移出的行：前端传空就成了「什么都不做」")
	}
	if !strings.Contains(restore, "nothing_to_restore") {
		t.Fatal("没有可放回的行不再被说成一句原因：回包会带着 restored=0 与空白 blocked 出门")
	}
}

// TestStaticCtxCompactionDialogIsRegionOverlay 这一族的两张（压缩前后对比 / 上下文消息管理）用的是
// 仓库那张覆盖区，不是自建窄盒，也不再是满屏层。
//
// 为什么值得钉：明细一摊开（十几颗旋钮 + 逐条名单），760px 的窄盒就把内容撑成横向滚动，
// 而「压掉的是哪几条」恰恰是要逐字读的东西。换层的动作没有行为测试量得到（接口一字未改），
// 只能钉形状 —— 于是这里同时钉 CSS 那一侧：类名改了而样式没跟，界面上就是一张没样式的裸层。
//
// 2026-10-13 那次裁定把它从 .fullscreen-modal 换到 .modal.region：那张满屏层的标题画成了一枚
// **选中状态的页签**（2px 下划线 + 抬到行底），而页签说的是「同一块地皮上有几份可切换」，这一族
// 一份都不切。换形之后的三条承重各自有后果，所以三条都钉：
//   · 宿主是 section.layout（`$('.layout').appendChild`）—— grid-column: 2 / -1 只有当它是那块
//     网格的子节点才落得下，挂回 body 下面图标条那 42px 会被整块盖住，而 HTML 看起来一模一样；
//   · 开合走 hidden —— .modal 家族的显示闸门是 [hidden]，再写 classList.add('active') 等于没打开；
//   · Esc 在**捕获**阶段自己截住 —— bindModals 那条「Esc 把 .modal 一次全关」只置 hidden，
//     而这两张的 close 还要清各自的筛选态（cxhOpen/cxhOnly、cmmSel/cmmExpanded），漏清就是
//     下一次打开时旧筛选留在一份新名单上。
func TestStaticCtxCompactionDialogIsRegionOverlay(t *testing.T) {
	app := readStatic(t, "app.js")
	for _, sh := range []struct {
		build, open, closeFn, id, title string
	}{
		{"function cxhShell() {", "function openCtxCompactionDialog() {", "function cxhClose() {",
			"ctxCompactionModal", "压缩前后对比"},
		{"function cmmShell() {", "function openCtxMessagesDialog() {", "function cmmClose() {",
			"ctxMsgsModal", "上下文消息管理"},
	} {
		shell := jsTopFunc(t, app, sh.build)
		for _, want := range []string{"'modal region'", sh.id, `class="modal-box"`,
			`class="modal-head qp-head"`, `class="qp-title">` + sh.title,
			`class="qp-close" data-close`, "QP_CLOSE_SVG", `class="mowen-content"`,
			`$('.layout').appendChild(root);`} {
			if !strings.Contains(shell, want) {
				t.Fatalf("%s 不再含 %q：这一张要靠回满屏层或自建窄盒 —— 单页的东西画成一枚页签，挂回 body 又会让图标条那块地皮失去主人",
					sh.build, want)
			}
		}
		for _, banned := range []string{"'fullscreen-modal'", `class="fm-title"`, `class="modal-header"`,
			"document.body.appendChild"} {
			if strings.Contains(shell, banned) {
				t.Fatalf("%s 里又出现了 %q：满屏层与覆盖区不能同时是这张弹窗的壳", sh.build, banned)
			}
		}
		if !strings.Contains(jsTopFunc(t, app, sh.open), "s.root.hidden = false;") {
			t.Fatalf("%s 不再置 hidden=false：.modal 家族的显示闸门就是 [hidden]，写别的等于没打开", sh.open)
		}
		closeBody := jsTopFunc(t, app, sh.closeFn)
		if !strings.Contains(closeBody, "s.root.hidden = true;") {
			t.Fatalf("%s 不再置 hidden=true：这张层盖住整块工作区，关不掉等于把那片界面锁死", sh.closeFn)
		}
		esc := regexp.MustCompile(`(?s)document\.addEventListener\('keydown', function \(e\) \{.*?Escape.*?\}, true\);`).FindString(shell)
		if esc == "" || !strings.Contains(esc, "e.stopPropagation()") {
			t.Fatalf("%s 的 Esc 不再是捕获阶段且截住冒泡：bindModals 那条「一次全关」只置 hidden，" +
				"这一族的筛选态就没人清了", sh.build)
		}
	}
	for _, sel := range []string{".cxh-detail-box", ".cxh-kv", ".cxh-mini-row", ".cxh-filter"} {
		cssRule(t, sel)
	}
	// 那两条从 .fullscreen-modal 里搬出来的规则：前缀留着就是拿旧层的名字圈已经不在那层里的节点，
	// 静默失明的正是「状态行没字号」这种看得见的错。
	if r := cssRule(t, ".qp-head .cxh-sub"); !strings.Contains(r, "font-size") {
		t.Error(".qp-head .cxh-sub 没有字号：那条状态行会按继承的 13px 粗体长，读起来像第二个标题")
	}
	if r := cssRule(t, ".cxh-body"); !strings.Contains(r, "font:") {
		t.Error(".cxh-body 不再换回界面字体：正文会落在 .mowen-content 那套等宽字体上读对话原文")
	}
}

// TestStaticCtxCompactionRepaintStaysLocal 展开与筛选只重画本地那两份回包，绝不再问接口。
//
// 这一条拦的是一种看着更「勤快」的改法：点一行明细就重新 GET 一次。它编译得过、也真能刷新，
// 但会把用户正在读的那一屏换成分页外的另一份数 —— 而这一族没有轮询，一次打开读到的就是
// 这一屏唯一的依据。所以判据是「重画路径上零次 api(」。
func TestStaticCtxCompactionRepaintStaysLocal(t *testing.T) {
	app := readStatic(t, "app.js")
	for _, sig := range []string{"function cxhRenderHistory(list) {", "function cxhDetail(it) {",
		"function cxhRenderFolded(d, byId) {", "function cxhRender(hist, folded) {"} {
		body := jsTopFunc(t, app, sig)
		for _, banned := range []string{"api(", "openCtxCompactionDialog("} {
			if strings.Contains(body, banned) {
				t.Fatalf("%s 里出现了 %s：重画改成了重新问接口，用户读的那一屏会被换成另一份数", sig, banned)
			}
		}
	}
	// 而重画确实只有那一条路：展开与筛选都走 cxhRender，不是各自 innerHTML 一遍。
	if n := strings.Count(app, "cxhRender(cxhLast.hist, cxhLast.folded);"); n < 2 {
		t.Fatalf("按本地缓存重画的出口应至少 2 处（展开、筛选），实际 %d 处", n)
	}
}

// TestStaticCtxCompactionDetailShowsThatRecordsOwnRows 展开的那一格里摆的必须是**那一次**自己的东西。
//
// 满屏层换来的全部价值就是「点一行能看全」，而这里最容易塌成两种看着完整的假话：
//  1. 明细里那份「这一次移走的每一条」如果配对读的不是这一条记录自己的 id（比如图省事传了
//     cxhOnly、或传了会话里最新那一次），用户勾的就是**别一次**压缩的行 —— 放回之后水位
//     回到哪都不知道，而界面还在说「这是这一次移走的」；
//  2. 上半区那一行把「动了手却没省出行」写成「移出 0 条」。手动那一路是「只改写了正文」，
//     自动那几级压根只在内存里折、库里一条没动，两者对「能不能恢复」的答案完全不同，
//     而「移出 0 条」把它们抹成了同一种，症状还是唯一可见的那一格。
//
// 顺带把两条话术各自的原文钉住：它们与 cxhActionText 里的分支是一一对应的，改文案要一起改。
func TestStaticCtxCompactionDetailShowsThatRecordsOwnRows(t *testing.T) {
	app := readStatic(t, "app.js")
	detail := jsTopFunc(t, app, "function cxhDetail(it) {")
	action := jsTopFunc(t, app, "function cxhActionText(it) {")
	foldedOf := jsTopFunc(t, app, "function cxhFoldedOf(cid) {")

	if !strings.Contains(detail, "cxhFoldedOf(it.id)") {
		t.Fatal("明细不再按这一条记录自己的 id 配对：那一格里列出的行属于另一次压缩，勾着放回就放错了批")
	}
	if !strings.Contains(foldedOf, "m.compactionId === cid") {
		t.Fatal("cxhFoldedOf 不再按后端算好的 compactionId 配对：明细那份名单的来源没了，只能整份清单照抄")
	}
	// 动了手、一条行都没省掉：按 mode 分两支各说各话。
	for _, want := range []string{"it.mode === 'force'", "只改写文本，没移出整行", "只在内存里折，未改动库里的行"} {
		if !strings.Contains(action, want) {
			t.Fatalf("cxhActionText 不再含 %q：手动「只改写」与自动「只在内存折」被抹成同一种话，"+
				"而它们对「这里有没有可恢复的行」的答案相反", want)
		}
	}
	if strings.Contains(action, "'移出 0 条'") {
		t.Fatal("出现了字面「移出 0 条」：那一格说没省出行，界面却挂着这一族唯一的恢复出口，用户读到的是「按钮坏了」")
	}
	// 明细里那两个只在「哪一次」说得清的数：阈值水位与当时生效的参数。
	for _, want := range []string{"it.threshold", "cxhParamsText(it.params)", "it.runId"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("明细不再读 %s：满屏层摊开的那一片就缺了复盘「为什么压成这样」唯一的那几格", want)
		}
	}
}

// TestStaticCtxFoldedRoleFilterLivesInTheDao 「哪几行算被移出」只在 DAO 判一次。
//
// 界面上再判一遍 role 就是第二个货币：DAO 那侧的 outOfContextPred 改了（比如新增一种只展示的角色），
// 弹窗还是会把老规则筛出来的行列出来，而面板那行计数已经换了口径 —— 两处各自自洽、拼起来对不上。
func TestStaticCtxFoldedRoleFilterLivesInTheDao(t *testing.T) {
	app := readStatic(t, "app.js")
	folded := jsTopFunc(t, app, "function cxhRenderFolded(d, byId) {")
	row := jsTopFunc(t, app, "function cxhRow(m, byId) {")
	if strings.Contains(folded+row, "'notice'") || strings.Contains(folded+row, `"notice"`) {
		t.Fatal("弹窗开始自己按 role 筛了：那道判据的唯一出处是 DAO 的 outOfContextPred，两处各筛就是两套口径")
	}
	dao := readGo(t, "../dao/impl/conversation_dao_message.go")
	for _, sig := range []string{"func (d *ConversationDao) ListOutOfContext(",
		"func (d *ConversationDao) CountOutOfContext(", "func (d *ConversationDao) RestoreIntoContext("} {
		if !strings.Contains(dao, sig) {
			t.Fatalf("DAO 里找不到 %s：三个读者少了一个，剩下的两个会开始量不同的行", sig)
		}
	}
	if n := len(regexp.MustCompile(`\+\s*outOfContextPred\b`).FindAllString(dao, -1)); n != 3 {
		t.Fatalf("outOfContextPred 应被 3 处 SQL 拼接引用（清单 / 计数 / 放回），实际 %d 处 —— 少一处就是有人抄了一份字符串，那两处开始量不同的行", n)
	}
}
