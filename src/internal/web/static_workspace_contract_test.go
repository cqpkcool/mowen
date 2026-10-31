package web

// 输入框区常驻指示器（运行中进度条 + 工作区/分支芯片）的契约围栏。
//
// 这一层全部跨语言边界，且后端「问不出就不给值」的口径决定了它的失败方式一定是**静默**：
//   · 端点路径少一段、查询参数名拼错 → 请求 404，进度条永远只有「步骤」，文件段整块缺席，
//     前端 catch 掉错误，用户只看到「怎么不显示改了多少文件」；
//   · 响应键名（dir/name/branch/repo/active/files）与后端 Put 分家 → 同一枚芯片整枚不出现；
//   · 轮询的生命周期（忙时起、空闲停、回包时轮次已结束要作废）错了不会报错，
//     要么定时器泄漏后台一直打 /workspace-diff，要么下一轮带着上一轮的数字开跑。
// 所以这里两头都从**权威源码**抽：Go 侧读 handler/workspace*.go 六份（只读芯片 / 在飞改动 /
// 分支与初始化 / 工作目录切换 / 逐行 diff / 任务级回退），JS 侧读拼接后的 app.js
// （走 readStatic：分片可自由改名/合并，测试不钉分片文件名）。
//
// 文案（「步骤 」「个文件已修改」「运行中…」）不在这里钉：Go 侧无同源物，钉它等于自己抄自己。
// 它在 e2e 里按真 DOM 断言，那才是用户看到的那一层。

import (
	"regexp"
	"sort"
	"strings"
	"testing"
)

// workspaceGoSrc workspace 一族端点的权威定义（路由、查询参数、响应键都在这里）。
//
// 每一支都得进来：分支管理（workspace_branch_handler.go）、AI 初始化仓库（workspace_init_handler.go）、
// 目录切换（workspace_dir_handler.go）、逐行 diff（workspace_file_diff_handler.go）与任务级回退
// （workspace_revert_handler.go）都把 /:id/workspace/<子段> 注册在 registerWorkspace 里，
// 少列一个文件会让下面「注册了但没人问」的方向对该支新增路由整体失明。
//
// 出口过 goStripLineComments：这族围栏全是「某个路由/某个键还在不在」的判定，而把那一行注释掉
// 是最省事的回归 —— 不剥注释时 `// r.Get(...)` 照样满足正则，围栏该红却绿（同 branchGoSrc 口径）。
func workspaceGoSrc(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	for _, f := range []string{
		"handler/workspace_handler.go",
		"handler/workspace_branch_handler.go",
		"handler/workspace_init_handler.go",
		"handler/workspace_dir_handler.go",
		"handler/workspace_file_diff_handler.go",
		"handler/workspace_revert_handler.go",
	} {
		b.WriteString(readGo(t, f))
		b.WriteString("\n")
	}
	return goStripLineComments(b.String())
}

// jsFn 抽出函数体并剥掉注释行，再交给断言。
//
// 为什么必须在 Contains 之前剥：本围栏钉的全是「某个调用还在不在」，而「把调用注释掉」是最省事、
// 也最容易发生的回归（临时调试注释掉、后来忘了恢复）。不剥的话 `// renderRunPill();` 依然满足
// Contains("renderRunPill();")，围栏在恰好该红的时候绿着 —— 变异 M23 实测就是这个假绿。
// 只处理整行注释（trim 后以 // 开头）与 ` // ` 行尾注释：这些函数体里没有含 " // " 的字符串字面量。
func jsFn(t *testing.T, src, header string) string {
	t.Helper()
	body := jsTopFunc(t, src, header)
	var out []string
	for _, line := range strings.Split(body, "\n") {
		s := strings.TrimSpace(line)
		if strings.HasPrefix(s, "//") {
			continue
		}
		if i := strings.Index(line, " // "); i >= 0 {
			line = line[:i]
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// TestStaticWorkspaceRoutesMatchHandlerRegistration JS 拼出的 URL 必须落在后端注册的路径上。
//
// 钉整条链而不是钉一个关键词：前端少写 API 前缀、把 id 写成 workerId、把 workspace-diff 拼成
// workspaceDiff，结果都只是一个静默 404 —— 没有报错、没有失败日志，只有芯片再也不出现。
func TestStaticWorkspaceRoutesMatchHandlerRegistration(t *testing.T) {
	app := readStatic(t, "app.js")
	gosrc := workspaceGoSrc(t)

	// 后端：r.Get/r.Post(p+"/:id/workspace…") —— 抓 /:id 之后那段后缀。
	// 字符类必须含 '/'：分支弹层注册的是两段式 /:id/workspace/branches，
	// 旧的单段式正则对它零命中，「后端注册了但前端没人问」的方向会整体失明。
	var registered []string
	for _, m := range regexp.MustCompile(`r\.(?:Get|Post)\(p\+"/:id(/[a-z/-]+)"`).FindAllStringSubmatch(gosrc, -1) {
		registered = append(registered, m[1])
	}
	if len(registered) == 0 {
		t.Fatal("handler 里未注册任何 /:id/workspace* 路由（registerWorkspace 改名或换写法需同步本测试）")
	}
	sort.Strings(registered)

	// 前端：API + '/' + <worker.id> + '/workspace…'（可带 ?query）。只捞 workspace 这一族 —— app.js 里同一个
	// 拼接写法还服务于 chat/sessions/files 等十几个端点，全量比对会变成另一条（不属于本围栏的）测试。
	// '[a-z/-]* 同上：要能吞下 /workspace/branches 这类两段式请求。
	prefix := regexp.MustCompile(`API \+ '/' \+ [\w.]+ \+ '(/workspace[a-z/-]*)`)
	var requested []string
	for _, m := range prefix.FindAllStringSubmatch(app, -1) {
		requested = append(requested, m[1])
	}
	if len(requested) == 0 {
		t.Fatal("app.js 不再按 API + '/' + <workerId> + '/workspace…' 拼 URL（写法变更需同步本测试）")
	}
	// 正对照（量级）：两侧都到不了这个数是正则失明的典型症状（章节/写法改名 → 切出接近空的集，
	// 双向比对两边都「恰好空」→ 假绿）。当前真实规模：注册 11 条（含任务级回退那两条）、前端请求 11 条全覆盖。
	if len(registered) < 11 || len(requested) < 11 {
		t.Fatalf("正对照失败：认出注册 %d 条 / 前端请求 %d 条，低于 workspace 一族的既有规模 11 —— 正则与写法漂移了，此时的「漏」全是假的", len(registered), len(requested))
	}
	// 前缀本身也要对上：worker_handler.PREFIXES 改了值而 app.js 的 API 常量还写着旧值时，
	// 上面的后缀比对会照样通过（等于整条 URL 全 404 而围栏全绿）。
	// 判**逐个前缀全等**，不用 Contains：`/api/ai/workers` 包含 `/api/ai/worker`，
	// 用包含判断正好会放过「少写一个 s」这种最像真事的拼写错误。
	apiConst := regexp.MustCompile(`var API = '([^']+)'`).FindStringSubmatch(app)
	if apiConst == nil {
		t.Fatal("未定位到 app.js 的 API 常量（改名需同步本测试）")
	}
	decl := regexp.MustCompile(`var PREFIXES = \[\]string\{([^}]*)\}`).FindStringSubmatch(
		readGo(t, "handler/worker_handler.go"))
	if decl == nil {
		t.Fatal("未定位到 handler.PREFIXES（worker 路由前缀改名需同步本测试）")
	}
	var prefixes []string
	for _, m := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(decl[1], -1) {
		prefixes = append(prefixes, m[1])
	}
	matched := false
	for _, p := range prefixes {
		matched = matched || p == apiConst[1]
	}
	if !matched {
		t.Fatalf("前端 API=%q 与后端路由前缀 %v 没有一个全等：所有 worker 端点会整体 404", apiConst[1], prefixes)
	}

	set := map[string]bool{}
	for _, r := range registered {
		set[r] = true
	}
	for _, q := range requested {
		if !set[q] {
			t.Fatalf("前端请求 %q，后端只注册了 %v：请求会 404，芯片整块静默不显示", q, registered)
		}
	}
	// 后端挂了但前端一次都不问 = 白写的端点。
	for _, r := range registered {
		asked := false
		for _, q := range requested {
			asked = asked || q == r
		}
		if !asked {
			t.Fatalf("后端注册了 %q 但前端不再请求：在飞改动/工作区信息没人消费，端点成了死码", r)
		}
	}
}

// TestStaticWorkspaceDiffQueryKeyMatchesHandler /workspace-diff 的会话查询参数名两头必须同名。
//
// 这是全套里最阴的一种失配：参数名错了后端**照样 200**，只是 liveSnapOf 查不到会话，
// 于是 active=false、files=[]，进度条永远不显示文件段 —— 没有 404、没有报错、没有失败日志。
func TestStaticWorkspaceDiffQueryKeyMatchesHandler(t *testing.T) {
	app := readStatic(t, "app.js")
	poll := jsFn(t, app, "function pollRunPill() {")

	jsKeys := regexp.MustCompile(`/workspace-diff\?([A-Za-z_]+)=`).FindStringSubmatch(poll)
	if jsKeys == nil {
		t.Fatal("pollRunPill 不再用 '/workspace-diff?<参数>=' 传会话号（改成路径参数需同步本测试）")
	}
	goKeys := regexp.MustCompile(`c\.QOr\("([A-Za-z_]+)"`).FindStringSubmatch(
		goFuncBody(t, workspaceGoSrc(t), "func (h *FileHandler) workspaceDiff("))
	if goKeys == nil {
		t.Fatal("workspaceDiff 不再用 c.QOr(\"sessionId\", …) 取会话号（写法变更需同步本测试）")
	}
	if jsKeys[1] != goKeys[1] {
		t.Fatalf("查询参数名分家：前端=%q 后端=%q —— 后端会当成「会话不在飞」返回空清单，进度条永久缺文件段", jsKeys[1], goKeys[1])
	}
}

// TestStaticWorkspacePayloadKeysMatchHandler 前端读的每个响应键都得是后端真 Put 出去的键。
//
// 方向只判子集（后端可以多给字段不上界面），但反过来一个都不许多：前端读 d.branch 而后端
// 改叫 d.ref，分支芯片就永远不出现，且这种缺失是「按无值即无芯片」设计的，不会有任何报错。
func TestStaticWorkspacePayloadKeysMatchHandler(t *testing.T) {
	app := readStatic(t, "app.js")
	gosrc := workspaceGoSrc(t)

	var putKeys []string
	for _, m := range regexp.MustCompile(`data\.Put\("([a-z_]+)"`).FindAllStringSubmatch(gosrc, -1) {
		putKeys = append(putKeys, m[1])
	}
	if len(putKeys) == 0 {
		t.Fatal("handler 里没有 data.Put(...)（响应组装方式变更需同步本测试）")
	}

	reads := map[string]bool{}
	for _, fn := range []string{"function pollRunPill() {", "function paintWorkspaceChips(host, d) {"} {
		body := jsFn(t, app, fn)
		for _, m := range regexp.MustCompile(`\bd\.([a-z_]+)`).FindAllStringSubmatch(body, -1) {
			reads[m[1]] = true
		}
	}
	if len(reads) == 0 {
		t.Fatal("前端不再按 d.<键> 读取 workspace 响应（改成解构/改名需同步本测试）")
	}
	have := map[string]bool{}
	for _, k := range putKeys {
		have[k] = true
	}
	for k := range reads {
		if !have[k] {
			t.Fatalf("前端读了响应里没有的键 %q（后端 Put 的键=%v）：对应那枚芯片会整枚静默消失", k, putKeys)
		}
	}
	// 反向：后端下发了却没人读的字段是白给。dir 只用作 title，也必须真被读到。
	for _, need := range []string{"active", "files", "dir", "name", "branch", "repo"} {
		if !reads[need] {
			t.Fatalf("前端不再读响应的 %q 字段：该字段后端仍在下发，界面上却少了那一截", need)
		}
	}
}

// TestStaticRunPillSharesChipComputations 进度条的步骤数与行数一律复用收据那两处算法。
//
// 运行中的「+829 -173」和这轮结束后脚部芯片的「+829 -173」是同一件事的两次呈现。
// 各自算一份 = 早晚会分叉（一个跳过 binary、一个不跳；一个数 completed、一个数 in_progress）。
// 所以这里钉死：进度条只许调 stepStats / fileTotals，数字不许自己攒。
func TestStaticRunPillSharesChipComputations(t *testing.T) {
	app := readStatic(t, "app.js")
	paint := jsFn(t, app, "function paintRunPill(host) {")

	if !strings.Contains(paint, "stepStats(pillStepTodos(), false)") {
		t.Fatal("paintRunPill 不再用 stepStats 算步骤：与脚部收据的口径分叉，运行中的 i/n 会和事后不一致")
	}
	if !strings.Contains(paint, "fileTotals(runPillFiles)") {
		t.Fatal("paintRunPill 不再用 fileTotals 算改动：与脚部收据的 +/- 行数分叉")
	}
	// 自己攒数字的最典型写法就是直接摸字段/累加，这一条防的是「日后有人图省事在 pill 里就地求和」。
	for _, banned := range []string{"additions", "deletions", ".length)", "completed"} {
		if strings.Contains(paint, banned) {
			t.Fatalf("paintRunPill 里出现了 %q：进度条不该自己算，请回到 stepStats/fileTotals", banned)
		}
	}
}

// TestStaticRunPillStepsFallbackKeepsTurnIdentity 进度条步骤段的「历史兜底」那一半：一个写入者、
// 一个读数出口、新一轮开始必须作废。
//
// 根因（2026-10-07，用户截图「缺少任务进度呢」）：liveStepsTodos 只活在浏览器内存里，唯一写入点是
// SSE 的 todo_write 帧，而后端重放只保留最近 800 条事件（chat/session_output_bus.go maxBuffer）。
// 长任务里那一帧被挤出窗口 ⇒ 刷新 / 重开窗口 / 第二个客户端看同一个在飞任务时，进度条上
// 「N 个文件已修改」还在（那一段每 4s 现问服务端），「步骤 i / n」整段消失。
// 实测同一个 run：第 12 轮刷新能恢复（帧还在窗口内）、第 14 轮刷新就没了。
//
// 补的是「同一张清单的第二来源」，所以三条形状缺一不可，每条都对应一种静默撒谎：
//  1. 唯一读数出口 —— 两处渲染各读各的，会出现「条上有进度、点开明细是空的」；
//  2. 唯一写入者 —— 兜底值一旦能被第二处增量合并，就会变成「上一轮的清单活到这一轮」；
//  3. 新一轮开始作废 —— 漏了这一条，用户发完新消息、模型还没写清单的那一段，进度条报的是
//     上一轮的任务清单（数字看着合理，全是假的）。
func TestStaticRunPillStepsFallbackKeepsTurnIdentity(t *testing.T) {
	app := readStatic(t, "app.js")

	// ① 唯一读数出口，且顺序是「实时优先、历史兜底」。
	helper := jsFn(t, app, "function pillStepTodos() {")
	if !strings.Contains(helper, "return liveStepsTodos || historyStepsTodos;") {
		t.Fatal("pillStepTodos 的优先序变了：反过来会让历史压过实时帧，进度停在上一张清单不动")
	}
	for _, c := range []struct{ where, body string }{
		{"paintRunPill", jsFn(t, app, "function paintRunPill(host) {")},
		{"syncRunPillPop", jsFn(t, app, "function syncRunPillPop() {")},
	} {
		if strings.Contains(c.body, "liveStepsTodos") || strings.Contains(c.body, "historyStepsTodos") {
			t.Fatalf("%s 里直接摸了其中一个变量：绕开 pillStepTodos 就是第二个读数出口，条上那段与点开的明细早晚不一致", c.where)
		}
	}

	// ② 唯一写入者：整个 app.js 里对兜底值的赋值只许出现在 setHistorySteps 内部
	//   （减去那一格 `var … = null` 的声明，它不是写入者）。
	if n := strings.Count(app, "historyStepsTodos =") - strings.Count(app, "var historyStepsTodos = null;"); n != 1 {
		t.Fatalf("historyStepsTodos 被赋值 %d 次（只许 1 次，且在 setHistorySteps 里）：多一个写入者就多一个「上一轮清单漏进这一轮」的入口", n)
	}
	if !strings.Contains(jsFn(t, app, "function setHistorySteps(todos) {"), "historyStepsTodos =") {
		t.Fatal("setHistorySteps 不再是那唯一的赋值点")
	}
	// 派生值必须整体重算，不做增量：尾组没有 todo_write 时 close() 要交出 null。
	stamp := jsFn(t, app, "function stampTurnSteps(list, openTailTask) {")
	// 「tail = halfOpen ? null : todos」这一句同时承两件事：尾组整体重算（不增量、不保留上一组），
	// 以及页边界切在半轮时那一半截**不把自己的清单交给进度条**（DAO 每页有硬行数天花板之后才有的分支）。
	for _, want := range []string{"tail = halfOpen ? null : todos;", "msgs.length ? lastTurnTodos(msgs) : null", "return tail;"} {
		if !strings.Contains(stamp, want) {
			t.Fatalf("stampTurnSteps 缺 %q：尾组一旦做增量或保留上一组的值，进度条会报上一轮的任务清单", want)
		}
	}
	if !strings.Contains(jsFn(t, app, "function renderHistory(list, page) {"), "setHistorySteps(stampTurnSteps(list))") {
		t.Fatal("renderHistory 不再把尾组清单交给 setHistorySteps：兜底整条断源，刷新后进度段照旧会消失")
	}

	// ③ 作废点逐条点名（下限闸只数调用点，不数本测试文件自己的字面量）。
	invalidate := map[string]string{
		"renderHistory":   jsFn(t, app, "function renderHistory(list, page) {"),
		"resetChatState":  jsFn(t, app, "function resetChatState() {"),
		"submitSync":      jsFn(t, app, "function submitSync(payload) {"),
		"submitStreaming": jsFn(t, app, "function submitStreaming(payload) {"),
	}
	for fn, body := range invalidate {
		if !strings.Contains(body, "setHistorySteps(") {
			t.Fatalf("%s 里没有 setHistorySteps：切会话或新一轮开始时兜底清单不作废，进度条会拿上一轮的清单画", fn)
		}
	}
	if n := strings.Count(app, "setHistorySteps(") - 1; n < len(invalidate) {
		t.Fatalf("setHistorySteps 的调用点只有 %d 处（<%d）：上面点名的作废/写入点被摘掉了", n, len(invalidate))
	}
}

// TestStaticRunPillLifecycleStopsAndInvalidates 进度条的定时器与缓存必须随忙态收口。
//
// 三种回归都静默：
//   · 空闲不收定时器 → 页面开着就每 4s 打一次 /workspace-diff，影子 git 每 4s 被现拍一次；
//   · 进忙态不清上一轮缓存 → 新一轮先显示上一轮的文件数，几秒后才被回包纠正；
//   · 回包时轮次已结束还画 → 已收空的条被重新点亮，或把上一轮尾巴画进下一轮。
func TestStaticRunPillLifecycleStopsAndInvalidates(t *testing.T) {
	app := readStatic(t, "app.js")

	render := jsFn(t, app, "function renderRunPill() {")
	for _, want := range []string{"if (!S.busy) {", "stopRunPillPolling();", "host.innerHTML = '';", "runPillFiles = null;", "runPillPopKind = 'files';"} {
		if !strings.Contains(render, want) {
			t.Fatalf("renderRunPill 空闲分支缺 %q：进度条会在轮次结束后继续挂着/继续轮询/带着上一轮数字或上一轮那一段明细", want)
		}
	}
	// 弹层的 kind 只在「退出忙态」这一处归零，不在进入忙态时再写一遍：轮次结束必然经过空闲分支，
	// 两处都写等于给同一个状态找两个主人。少这一格的最坏表现是 e2e 的 C4c —— 上一轮的步骤明细
	// 挂在已经收掉的进度条下面，open 已经是 false 所以看不见，直到下一次点开才露出来。
	if !strings.Contains(render, "if (wasHidden) runPillFiles = null;") {
		t.Fatal("renderRunPill 不再在「刚进入忙态」时作废文件缓存：新一轮会先显示上一轮的改动数")
	}

	stop := jsFn(t, app, "function stopRunPillPolling() {")
	if !strings.Contains(stop, "clearInterval(runPillTimer)") || !strings.Contains(stop, "runPillTimer = null") {
		t.Fatal("stopRunPillPolling 没有真正清掉定时器并置空：置空是「不重复注册」的前提，否则 startRunPillPolling 永远早退")
	}
	start := jsFn(t, app, "function startRunPillPolling() {")
	if !strings.Contains(start, "if (runPillTimer) return;") {
		t.Fatal("startRunPillPolling 失去单飞守卫：每个 todo_write 帧都会再加一个定时器")
	}

	poll := jsFn(t, app, "function pollRunPill() {")
	if !strings.Contains(poll, "if (runPillInflight ||") {
		t.Fatal("pollRunPill 失去在飞守卫：影子 git 变慢时请求会一层层叠上去")
	}
	if !strings.Contains(poll, "if (!S.busy) return;") {
		t.Fatal("pollRunPill 不再丢弃轮次结束后的迟到回包：会把上一轮的改动画到已经收掉的条上")
	}
	if !strings.Contains(poll, "d.active && d.files && d.files.length") {
		t.Fatal("pollRunPill 不再以 active + 非空清单为准：空数组会被当成「0 个文件已修改」画出来，而真相是「问不出来」")
	}
	// 问不到必须静默：轮询每 4s 一次，抛错就是每 4s 一条 console.error + 一条红 toast。
	rej := regexp.MustCompile(`,\s*function \(\) \{[^}]*\}`).FindString(poll)
	if rej == "" || strings.Contains(rej, "fail(") || strings.Contains(rej, "toast(") {
		t.Fatalf("pollRunPill 的失败分支不再是静默（实际=%q）：高频轮询会把错误提示刷屏", rej)
	}
}

// TestStaticRunPillAndChipsAreWiredToStateTransitions 三个入口调不到就一切白搭：忙态、切会话、换员工。
//
// 这里钉的是「谁在什么时机驱动它们」，而不是它们内部怎么写（上面两条管内部）。
// 漏一处的表现分别是：进度条根本不出现 / 切会话后芯片还是上一个员工的目录 /
// agent 自己切了分支而芯片不变 / 切会话后进度条还挂着上一轮的数。
func TestStaticRunPillAndChipsAreWiredToStateTransitions(t *testing.T) {
	app := readStatic(t, "app.js")

	setBusy := jsFn(t, app, "function setBusy(on) {")
	if !strings.Contains(setBusy, "renderRunPill();") {
		t.Fatal("setBusy 不再驱动 renderRunPill：进度条永远不会出现")
	}
	if !strings.Contains(setBusy, "if (!on) loadWorkspaceChips();") {
		t.Fatal("setBusy 不再在轮次结束时复核分支芯片：agent 切了分支，界面上的分支还是旧的")
	}
	reset := jsFn(t, app, "function resetChatState() {")
	if !strings.Contains(reset, "renderRunPill();") {
		t.Fatal("resetChatState 不再收掉进度条：它绕过 setBusy 直接写 S.busy，条会挂在新会话上")
	}
	header := jsFn(t, app, "function renderChatHeader() {")
	if !strings.Contains(header, "loadWorkspaceChips();") {
		t.Fatal("renderChatHeader 不再刷新工作区芯片：切员工后目录名还是上一个员工的")
	}

	// 芯片按世代号作废：切员工后旧回包不许画到新员工身上（和列表页竞态同一条理由）。
	load := jsFn(t, app, "function loadWorkspaceChips() {")
	if !strings.Contains(load, "var gen = ++wsChipsGen;") || !strings.Contains(load, "if (gen !== wsChipsGen) return;") {
		t.Fatal("loadWorkspaceChips 失去世代号守卫：快速切员工时旧回包会画到新员工的输入框下方")
	}
	if !strings.Contains(load, "if (!S.worker) return;") {
		t.Fatal("loadWorkspaceChips 失去「未选员工」守卫：会对 /api/ai/workers/undefined/workspace 发请求")
	}
}

// TestStaticLiveStepChipExistsOnlyInPill 「步骤 i / n」在任一时刻只能有一处实时呈现。
//
// 曾经有两处：助手气泡里的实时芯片 + 输入框上方的进度条。两处各自刷同一个 todo 清单，
// 于是同一屏会出现两枚转圈的「步骤 1 / 4」，且滚动时两枚的读数会不一致（各自的重绘时机不同）。
// 实时的那一枚收掉后，气泡脚部只留轮次结束才出现的静态收据。
func TestStaticLiveStepChipExistsOnlyInPill(t *testing.T) {
	app := readStatic(t, "app.js")

	for _, gone := range []string{"function mountLiveSteps(", "function sealLiveSteps(", "liveStepsEl"} {
		if strings.Contains(app, gone) {
			t.Fatalf("app.js 里又出现了 %q：气泡内的实时步骤芯片已经撤掉，两处实时呈现会各画各的", gone)
		}
	}
	// 步骤清单仍然要驱动进度条，否则「至多一处」变成「一处也没有」。
	refresh := jsFn(t, app, "function refreshLiveSteps(todos) {")
	if !strings.Contains(refresh, "renderRunPill();") {
		t.Fatal("refreshLiveSteps 不再驱动 renderRunPill：todo_write 帧到了，进度条的步骤数却不动")
	}
}

// TestStaticBranchChipEmptyStateSaysNoNotUnknown 「没有可用的本地分支」是一句断言，
// 只许在后端确定「这个目录没有 .git」时出现。branch 为空的三种来源必须分开对待：
//
//	repo=false              → 画说明芯片（用户要的正是这一格：工作区不是仓库）
//	repo=true 且 branch 为空 → 不画（是仓库但 HEAD 读不出 = 不知道，不许说成「没有」）
//	端点失败 / repo 键缺失   → 不画（同上，连「是不是仓库」都没问到）
//
// 这里钉判据写法而不是文案：文案由 e2e 按真 DOM 断言。而「改成 !d.branch 当判据」在界面上和
// 正确写法长得一模一样，只有 repo=true 而分支读不出那一格会露馅——等用户截图来报就晚了。
// 所以近似写法必须在静态层就被挡掉，包括那几个看着更简洁的（== false、!== true）。
func TestStaticBranchChipEmptyStateSaysNoNotUnknown(t *testing.T) {
	app := readStatic(t, "app.js")
	chips := jsFn(t, app, "function paintWorkspaceChips(host, d) {")

	if !strings.Contains(chips, "} else if (d.repo === false) {") {
		t.Fatal(`分支说明芯片的判据不再是 "} else if (d.repo === false) {"：非仓库 / 读不出 HEAD / 键缺失三态必须只在第一种画`)
	}
	for _, approx := range []string{"!d.repo", "d.repo !== true", "d.repo == false", "!d.branch"} {
		if strings.Contains(chips, approx) {
			t.Fatalf("芯片判据里出现了 %q：这几种写法都会把「问不出来」画成「确定没有分支」", approx)
		}
	}
	// 与真分支芯片互斥（各自一个独立 if 的话，有分支的仓库也会多冒一枚说明芯片）。
	if n := strings.Count(chips, "ws-branch-none"); n != 1 {
		t.Fatalf("空态芯片在 paintWorkspaceChips 里出现 %d 次：应当只有一处，且与真分支芯片互斥", n)
	}

	// 判据的依据得真从后端来：Branch 的第二返回值（是不是仓库）必须落到响应的 repo 键上。
	info := goFuncBody(t, workspaceGoSrc(t), "func (h *FileHandler) workspaceInfo(")
	assign := regexp.MustCompile(`(\w+), (\w+) := filesnap\.Branch\(`).FindStringSubmatch(info)
	if assign == nil {
		t.Fatal("workspaceInfo 不再用双返回值接 filesnap.Branch：拿不到「是不是仓库」，说明芯片就没有依据")
	}
	if put := `data.Put("repo", ` + assign[2] + `)`; !strings.Contains(info, put) {
		t.Fatalf("后端没把 Branch 的第二返回值下发（缺少 %s）：前端那枚说明芯片会永远不出现", put)
	}

	// JS 画出来的类名得有对应样式：空态芯片必须比真分支芯片淡一档，否则用户会把「这里没有」
	// 当成一枚叫「没有可用的本地分支」的分支名。
	if !strings.Contains(readStatic(t, "style.css"), ".ws-branch-none {") {
		t.Fatal("style.css 缺少 .ws-branch-none 规则：空态芯片会沿用 .ws-chip 默认色，与真分支芯片看不出区别")
	}
}

// cssRule 取出一条 CSS 规则的声明块（含首尾花括号），取不到就 t.Fatal。
func cssRule(t *testing.T, sel string) string {
	t.Helper()
	got := regexp.MustCompile(`(?s)` + regexp.QuoteMeta(sel) + ` \{.*?\}`).FindString(readStatic(t, "style.css"))
	if got == "" {
		t.Fatalf("style.css 里找不到规则 %q（改名或换写法需同步本围栏）", sel)
	}
	return got
}

// TestStaticFilePopRowShowsDetailAndOpensDiff 逐文件明细那一行：hover 要能读全，点击要能打开。
//
// 两个缺口都是静默的：路径列被 .pop-path 的 ellipsis 截断（长路径在界面上永远读不完整，
// 而用户唯一想知道的就是「到底是哪个文件」），整枚芯片的 click 又只负责展开收起
// （点到行上什么也不发生）。所以这里钉三层，缺一层就退回「看着有明细、其实读不全也点不开」：
//  1. title 里带完整路径 + 类型 + 行数，且真的挂到行上；
//  2. 能点的行挂 openFileDiff（本轮逐行改动），并挡住冒泡；
//  3. 不能点的判据集中在 fileDiffable 一处，且要在 title 里说出为什么——
//     有 title 的行点了没反应，用户只会当成界面坏了。
//
// 2026-09-26 裁定把这一行的入口从「整份文件预览」换成了「本轮 git 逐行增减」，所以本围栏反过来
// 禁 openFile：换回预览是编译得过去、e2e 也照样点得开的一种退法（点开确实有东西，只是那一整份
// 当前内容跟「这一轮改了什么」根本不是一件事，删除的文件更是永远打不开）。
// 预览本身没死：文件 dock 与轨迹产物还在用它，禁的范围只到 filePopRow 这一条。
func TestStaticFilePopRowShowsDetailAndOpensDiff(t *testing.T) {
	app := readStatic(t, "app.js")
	row := jsFn(t, app, "function filePopRow(f, ref) {")
	prev := jsFn(t, app, "function fileDiffable(f) {")

	if !strings.Contains(row, "row.title = tip;") {
		t.Fatal("filePopRow 不再给明细行挂 title：被截断的路径没有补全处")
	}
	if !strings.Contains(row, "(f.path || '（路径未知）')") {
		t.Fatal("明细行的 title 里不再含完整路径：hover 看到的还是那串省略号")
	}
	for _, want := range []string{"if (fileDiffable(f)) {", "row.classList.add('clickable');", "openFileDiff(path, ref, row);", "e.stopPropagation();"} {
		if !strings.Contains(row, want) {
			t.Fatalf("filePopRow 缺 %q：明细行只能看不能点，或点完弹窗顺手把那枚芯片收起", want)
		}
	}
	if strings.Contains(row, "openFile(") {
		t.Fatal("filePopRow 又挂回整份文件预览：裁定要的是本轮逐行增减")
	}
	// 本轮删除的文件必须还在「能点」这一类里：工作区已经没有它，diff 是看它被删掉了什么的唯一出口。
	if strings.Contains(prev, "if (f.kind === 'deleted') return false;") {
		t.Fatal("fileDiffable 又把删除的文件判成不可点：预览撤了，删除行就什么都没得看了")
	}
	for _, want := range []string{"if (!f || !f.path) return false;", "if (f.binary) return false;"} {
		if !strings.Contains(prev, want) {
			t.Fatalf("fileDiffable 缺 %q：二进制没有逐行可比，没路径的行点了只得到一句报错", want)
		}
	}
	for _, why := range []string{"二进制文件，没有逐行改动可看", "后端没给出路径"} {
		if !strings.Contains(row, why) {
			t.Fatalf("明细行不再说明「为什么这一行点不开」（缺少 %q）", why)
		}
	}
	// 可点与不可点必须看得出区别：判据在 JS，样式在 CSS，中间只靠 clickable 这一个类名接上。
	if !strings.Contains(cssRule(t, ".pop-row.clickable"), "cursor: pointer") {
		t.Fatal(".pop-row.clickable 没有 cursor: pointer：可点的行与不可点的行长得一模一样")
	}
}

// TestStaticFileDiffModalReadsThatRoundOnly 逐行改动弹窗：两条入口的基准不同，且都只认后端给的 patch。
//
// 钉这几条的理由：这个弹窗是新长的，它一旦在自己手里攒出行号、或者收据那一份漏掉 messageId，
// 编译与全部既有用例都照样绿，而用户看到的是「点第 1 轮的收据，读出的是到最新一轮为止的改动」。
func TestStaticFileDiffModalReadsThatRoundOnly(t *testing.T) {
	app := readStatic(t, "app.js")
	url := jsFn(t, app, "function fdUrl(path, ref) {")
	open := jsFn(t, app, "function openFileDiff(path, ref, fromRow) {")
	render := jsFn(t, app, "function renderFileDiff(s, d) {")
	hunk := jsFn(t, app, "function fdParseHunk(line) {")

	// ① 请求里必须带 path 与 sessionId，且 mid 是「有就带」而不是永远不带。
	for _, want := range []string{"'/workspace-file-diff'", "'?sessionId='", "encodeURIComponent(path)", "if (ref && ref.mid)"} {
		if !strings.Contains(url, want) {
			t.Fatalf("fdUrl 缺 %q：要么读错了轮次，要么路径没进沙箱口径", want)
		}
	}
	// ② 基准来源只有一个：后端给的 patch。前端自己拿两份内容比 = 与影子库口径分叉。
	for _, banned := range []string{"files/read", "files/raw", "FileModal"} {
		if strings.Contains(open, banned) || strings.Contains(render, banned) {
			t.Fatalf("diff 弹窗里出现了 %q：它又去读当前文件内容自己比，看到的就不再是那一轮", banned)
		}
	}
	// ③ 行号只从 hunk 头取一次，且认不出 hunk 头时不许继续编号（从 0 开始会把每行位置说错）。
	if !strings.Contains(hunk, "/^@@ -(\\d+)(?:,\\d+)? \\+(\\d+)(?:,\\d+)? @@/") {
		t.Fatal("fdParseHunk 的 hunk 头判据变了：git 换写法时行号会静默错位")
	}
	if !strings.Contains(render, "if (!inHunk) return;") {
		t.Fatal("renderFileDiff 不再跳过 diff/---/+++ 头部：文件头会被画成一行上下文")
	}
	// ④ 内容一律走 textContent（patch 里是用户文件内容，拼进 innerHTML 等于让文件内容写页面）。
	if strings.Contains(render, "innerHTML +=") || strings.Contains(render, ".innerHTML = r.text") {
		t.Fatal("renderFileDiff 用 innerHTML 塞行内容：文件里的 HTML 会被当成标记执行")
	}
	// ⑤ 空 patch 与截断都要有可见说法：只画一个空框，用户读到的是「这个文件那一轮没改」。
	for _, want := range []string{"这一轮这个文件没有逐行改动可显示", "d.truncated"} {
		if !strings.Contains(render, want) {
			t.Fatalf("renderFileDiff 缺 %q：看不了与没改动又长得一样", want)
		}
	}
	// ⑥ 样式接得上：类名由 JS 现拼，判死语料又把 web 包的 *.go 算进生产者，所以必须显式钉。
	if !strings.Contains(render, "el('div', 'fd-row fd-' + r.k)") {
		t.Fatal("diff 行不再挂 fd-row/fd-<kind>：颜色全丢，增删与上下文长得一样")
	}
	for _, sel := range []string{".fd-add", ".fd-del", ".fd-hunk", ".fd-ctx", ".fd-no", ".fd-sign", ".fd-text", ".fd-note", ".fd-trunc", ".fd-box", ".fd-title", ".fd-sub", ".modal-body.fd-body"} {
		if !strings.Contains(readStatic(t, "style.css"), sel+" ") && !strings.Contains(readStatic(t, "style.css"), sel+" {") && !strings.Contains(readStatic(t, "style.css"), sel+",") && !strings.Contains(readStatic(t, "style.css"), sel+" .") {
			t.Fatalf("style.css 里找不到 %q：JS 画出来的行没有对应样式", sel)
		}
	}
	// ⑦ patch 末尾那个 \n 先被切掉 ⇒ 最后一行的 \r 落单，整串归一化够不着它。CRLF 工作区里
	//    最后一行永远带一个看不见的回车：判据必须是逐行剥，缺这一条 e2e 的 add 行文本就多个 \r。
	if !strings.Contains(render, "line = line.replace(/\\r$/, '')") {
		t.Fatal("renderFileDiff 不再逐行剥尾部 \\r：CRLF 文件的最后一行会带一个多余的回车")
	}
	// ⑧ 收据那一份 ref 必须带 mid：只带 sid 时后端走的是「开工快照 vs 此刻现拍」，点第 1 轮的
	//    收据会读出到最新一轮为止的改动 —— 界面一切正常，数字却是错的，且不会有任何报错。
	foot := jsFn(t, app, "function buildTurnFoot(m) {")
	if !strings.Contains(foot, "buildFilesChip(m.files, { sid: m.sessionId, mid: m.id })") {
		t.Fatal("轮末收据不再把 messageId 交给明细行：两枚入口的基准会塌成同一条（在飞现拍）")
	}
}

// TestStaticPillDetailSharesChipRows 运行中进度条的明细必须与轮末收据共用一份行构造。
//
// 挂这个围栏的理由不是「代码重复」，而是两处会分叉：pill 每 4s 整段重绘，收据芯片一轮只画一次，
// 各自攒行的话，早晚变成「轮末那枚能点开、运行中那枚打不开」——而用户在长任务里问的正是运行中。
// 分叉可以是任意一侧先动手，所以两侧都钉：chip 与 sync 都必须把建行交给 filePopRows/filePopRow。
func TestStaticPillDetailSharesChipRows(t *testing.T) {
	app := readStatic(t, "app.js")
	sync := jsFn(t, app, "function syncRunPillPop() {")
	paint := jsFn(t, app, "function paintRunPill(host) {")
	render := jsFn(t, app, "function renderRunPill() {")

	if !strings.Contains(sync, "filePopRows(runPillFiles, { sid: S.sessionId })") {
		t.Fatal("进度条明细不再复用 filePopRows，或丢了在飞那一份 ref：两处各写一遍，title 与点击判据会分叉")
	}
	// 共享是双向的：pill 那份实时明细要有对齐物，收据芯片也不能退回自己攒行。
	// 一旦 chip 里重新出现 pop-row/pop-kind，它绕过的正是上面那条 title/点击判据。
	chip := jsFn(t, app, "function buildFilesChip(files, ref) {")
	if !strings.Contains(chip, "filePopRows(files, ref)") {
		t.Fatal("轮末收据不再复用 filePopRows，或把自己的 ref 丢了：它又自己攒行，实时明细与轮末明细会分叉")
	}
	for _, banned := range []string{"pop-row", "pop-kind", "pop-path"} {
		if strings.Contains(chip, banned) {
			t.Fatalf("buildFilesChip 里出现了 %q：这一处绕过了 filePopRow 的 title 与可点判据", banned)
		}
	}
	for _, banned := range []string{"pop-kind", "pk-add", "additions", "deletions", "chip-mark", "mk-done", "pop-text", "（无标题）"} {
		if strings.Contains(sync, banned) {
			t.Fatalf("syncRunPillPop 里出现了 %q：弹层自己在攒行，请回到 filePopRows/stepPopRows", banned)
		}
	}
	if !strings.Contains(paint, "syncRunPillPop();") {
		t.Fatal("paintRunPill 不再同步弹层：文件数每 4s 在涨，展开的明细却一直停在第一次那份")
	}
	if !strings.Contains(paint, "setRunPillPopKind('files')") {
		t.Fatal("进度条的文件段没挂悬停入口：它又变回一个不带明细的数字（2026-10-08 起入口交互是悬停）")
	}
	// 展开方式是悬停（2026-10-08 用户裁定，与 #ctxGaugePop 同一套）：开合归 CSS :hover，
	// 所以 sync 里不许再出现 .open 类的开合 —— 那是点击机制留下的旧状态机。
	if strings.Contains(sync, "classList.add('open')") || strings.Contains(sync, "classList.remove('open')") {
		t.Fatal("syncRunPillPop 里还在挂/摘 .open 类：显示已归 .run-pill-wrap:hover，这两句是点击时代的残留")
	}
	if !strings.Contains(cssRule(t, ".run-pill-wrap:hover .rp-pop"), "display: block") {
		t.Fatal("style.css 缺少 .run-pill-wrap:hover .rp-pop 的显示规则：明细弹层永远悬停不出来")
	}
	// 光把变量归零不够：弹层是本体的兄弟节点，host.innerHTML='' 碰不到它，必须显式再同步一次。
	// 这一条是被 e2e 的变异证明补上的 —— 摘掉那句同步后 45 条静态断言全绿，只有 C4c 红了，
	// 说明「上一轮的明细挂在收尾后的进度条下面」这个界面缺陷原本只有一层防护。
	if !strings.Contains(render, "syncRunPillPop();") {
		t.Fatal("renderRunPill 空闲分支不再同步弹层：进度条收掉了，明细那一叠还留在输入框上方")
	}
}

// TestStaticStepDetailSharedByPillAndChip 「步骤 i / n」的明细：**只说一遍**，且两处同一份口径。
//
// 用户在长任务里问的第一句往往不是「改了几个文件」而是「到哪一步了」，而「步骤 1 / 4」这四个字
// 一个字也答不了。所以进度条那一段与轮末收据那枚芯片都要给整张清单，而且必须是同一份：
//   · 明细行两处都走 stepPopRows（理由同 filePopRows：两处各写一遍，早晚一处能点开一处不能）；
//   · 三态判据只许住在 stepState 一处：谁直接摸 t.status，谁就和「收尾把 in_progress 算作完成」
//     脱钩，而脱钩的表现是同一个状态在两处画成两样。
//
// 【①那一格为什么是禁令而不是要求】2026-09-30 用户裁定：悬停那枚白色气泡去掉 —— 它是系统画的
// `title`，内容与点开那张深色弹层一字不差，同一份清单在同一界面上说两遍、还是两种完全不同的长相。
// 所以这一族现在钉的是「进度条那一层与步骤芯片上都不许再出现 title」，而不是原来那条「两处都从
// stepsTip 拿摘要」（那个纯函数已随之删除）。**深色弹层里逐行的 title 不在禁令内**：那一行是
// 被 .pop-path 的省略号截断的完整路径，弹层里读不全，删了就是真丢信息。
// 实测过的边界（probe102，1400px 视口）：.rp-pop 宽 738px，60 字的步骤标题一个字都截不断；
// .chip-pop 宽 460px，标题超过 ~34 个汉字才开始截 —— 那一格全文出口从此没了，是这条裁定的已知代价，
// 待用户裁定（换行显示 vs 逐行 title），本围栏不替用户改口径。
//
// 弹层是两段共用的那一个节点，所以 kind 必须进重建签名：步骤 3/3 与「3 个文件」凑出同一个数字
// 不算新鲜，切段不重建 = 点步骤段却看到上一段那叠文件。
func TestStaticStepDetailSharedByPillAndChip(t *testing.T) {
	app := readStatic(t, "app.js")
	paint := jsFn(t, app, "function paintRunPill(host) {")
	kindFn := jsFn(t, app, "function setRunPillPopKind(kind) {")
	sync := jsFn(t, app, "function syncRunPillPop() {")
	chip := jsFn(t, app, "function buildStepsChip(todos, isFinal) {")
	state := jsFn(t, app, "function stepState(t, isFinal) {")

	// ① 白色系统气泡：进度条整条（本体 + 两段触发器 + 它灌的那个弹层）与步骤芯片上都不许再挂 title。
	//   钉的是「这几段函数体里不出现 .title」而不是「那句赋值不出现」—— 换一种写法
	//   （chip.setAttribute('title', …)）也一样会冒出那个白框，所以两条都禁。
	//   范围要盖到 toggle/sync：只禁 paintRunPill 的话，把赋值挪进同层的另一段函数照样冒泡，
	//   而那一手在界面上与原来一模一样（台账 M12 实测过这条逃生口）。
	for _, c := range []struct{ where, body string }{
		{"paintRunPill（进度条本体与两段触发器）", paint},
		{"setRunPillPopKind（两段共用的切段入口）", kindFn},
		{"syncRunPillPop（往共用弹层里灌行的那一段）", sync},
		{"buildStepsChip（轮末收据那枚步骤芯片）", chip},
	} {
		if strings.Contains(c.body, ".title") || strings.Contains(c.body, "setAttribute('title'") {
			t.Fatalf("%s 里又出现了 title：悬停会重新冒出那个白色系统气泡，而它说的整张清单深色弹层里已经有了（2026-09-30 用户裁定去掉）", c.where)
		}
	}
	if strings.Contains(app, "function stepsTip(") {
		t.Fatal("stepsTip 又回来了：它存在的唯一理由就是喂那枚白色气泡，气泡没了它就是第二套清单文案（早晚与 stepPopRows 分叉）")
	}
	// ② 悬停切换：步骤段是第二个入口（2026-10-08 起入口交互是悬停，与 ctxGauge 同一套）。
	//   切段必须真的换弹层内容 —— 悬停步骤段却看到上一段那叠文件，比没有入口更糟。
	if !strings.Contains(paint, "setRunPillPopKind('steps')") {
		t.Fatal("进度条的步骤段没挂悬停入口：清单在深色弹层里只剩这一个出口，把它摘了就没人答「到哪一步了」")
	}
	if !strings.Contains(kindFn, "runPillPopKind = kind;") || !strings.Contains(kindFn, "syncRunPillPop();") {
		t.Fatal("setRunPillPopKind 缺「记 kind + 立即同步弹层」：切段后要等下一次 4s 轮询才换内容，用户看到的是别的段的清单")
	}
	// ③ 行构造与重建签名。
	for _, want := range []string{"filePopRows(runPillFiles, { sid: S.sessionId })", "stepPopRows(pillStepTodos(), false)", "sig = 'steps:'", "sig = 'files:'"} {
		if !strings.Contains(sync, want) {
			t.Fatalf("syncRunPillPop 缺 %q：弹层要么自己攒行，要么切段时不重建", want)
		}
	}
	if !strings.Contains(chip, "stepPopRows(todos, isFinal)") {
		t.Fatal("buildStepsChip 不再把建行交给 stepPopRows：轮末那枚与运行中那枚会分叉")
	}
	// ④ 三态判据只此一处，且那一格「收尾把 in_progress 算成完成」就是它的全部语义 —— 丢了的表现为
	//    被「停止」打断的一轮永远挂着一行转圈，而计数已经写 3 / 3（自相矛盾，且没人会去点明细看）。
	if !strings.Contains(state, "t.status") ||
		!strings.Contains(state, "if (s === 'in_progress') return isFinal ? 'completed' : 'in_progress';") {
		t.Fatal("stepState 不再直接读 t.status、或丢了「收尾把 in_progress 收口」那一格：三态判据的落点变了，本围栏需同步")
	}
	for _, fn := range []string{"function stepStats(todos, isFinal) {", "function stepPopRow(t, isFinal) {"} {
		if strings.Contains(jsFn(t, app, fn), ".status") {
			t.Fatalf("%s 里直接读了 .status：绕开 stepState 的那份判据会把 in_progress 算成两种结果", fn)
		}
	}
	// 收据芯片同理不许就地攒行（禁词与 buildFilesChip 那一条对称）。
	for _, banned := range []string{"chip-mark", "pop-row", "（无标题）"} {
		if strings.Contains(chip, banned) {
			t.Fatalf("buildStepsChip 里出现了 %q：它又自己攒行，两处明细早晚分叉", banned)
		}
	}
	// ⑤ 样式接得上：步骤段要和文件段一样看着可点，悬停哪一段哪一段提亮（开合归 :hover，
	//   2026-10-08 起不再有 .rp-seg-open 点亮态 —— 悬停本身就是「正看着这一段」的高亮）。
	//   类名这一格必须显式钉：TestNoDeadCSSClasses 的判死语料把 web 包自己的 *.go 也算进去了
	//   （后端确实会直接拼 HTML 片段），于是本围栏里写下的 "rp-steps-btn" 这个字面量本身就成了一枚
	//   「生产者」—— 把 JS 退回裸 span 时它照样绿。变异 M17 实测就是这么漏的，只能在这里直接钉。
	if !strings.Contains(paint, "el('span', 'rp-steps-btn')") {
		t.Fatal("步骤段不再是 .rp-steps-btn 那枚可悬停容器：入口都还在，界面上却看着完全不能碰")
	}
	if r := cssRule(t, ".rp-steps-btn"); !strings.Contains(r, "cursor: pointer") {
		t.Fatal(".rp-steps-btn 没有 cursor: pointer：能悬停的步骤段与不能碰的文本长得一样")
	}
	if r := cssRule(t, ".rp-steps-btn:hover"); !strings.Contains(r, "var(--text-strong)") {
		t.Fatal(".rp-steps-btn:hover 没有提亮样式：悬停两段中的哪一段，用户看不出下面那一叠是谁的")
	}
}

// TestStaticRunPillPopIsSiblingOfPill 明细弹层必须是进度条本体的兄弟节点，且整块在待发队列之上。
//
// 两条都是「界面上看得见一半」的那种坑：
//   - .run-pill 带 overflow:hidden（整行不许撑破输入框），弹层做成它的子节点会被裁掉半截；
//     所以它挂在 #runPillWrap 上，wrap 提供定位参照（position:relative）。
//   - 上下顺序是用户 2026-09-23 按参照产品裁定的：进度条 → 待发队列 → 输入框。
//     顺序错回去不会报错，只会在任务一跑起来时把队列整块顶下去。
func TestStaticRunPillPopIsSiblingOfPill(t *testing.T) {
	html := readStatic(t, "index.html")
	iWrap := strings.Index(html, `id="runPillWrap"`)
	iPill := strings.Index(html, `<div id="runPill" class="run-pill"></div>`)
	iPop := strings.Index(html, `id="runPillPop"`)
	iQueue := strings.Index(html, `id="localQueue"`)
	iComposer := strings.Index(html, `class="composer-box"`)
	if iWrap < 0 || iPill < 0 || iPop < 0 || iQueue < 0 || iComposer < 0 {
		t.Fatalf("index.html 的输入框区结构变了（wrap=%d 本体=%d 弹层=%d 队列=%d 输入框=%d）：本围栏的抓手需同步",
			iWrap, iPill, iPop, iQueue, iComposer)
	}
	if !(iWrap < iPill && iPill < iPop && iPop < iQueue && iQueue < iComposer) {
		t.Fatalf("输入框区顺序不对：应为 进度条容器(%d) → 本体(%d) → 明细弹层(%d) → 待发队列(%d) → 输入框(%d)",
			iWrap, iPill, iPop, iQueue, iComposer)
	}
	if wrap := cssRule(t, ".run-pill-wrap"); !strings.Contains(wrap, "position: relative") {
		t.Fatal(".run-pill-wrap 没有 position: relative：弹层会以整个聊天区为参照，弹到别处去")
	}
	if pill := cssRule(t, ".run-pill"); !strings.Contains(pill, "overflow: hidden") {
		t.Fatal(".run-pill 的 overflow: hidden 被去掉了：本围栏的前提（弹层不能做成它的子节点）不再成立，需同步结构")
	}
	if !strings.Contains(cssRule(t, ".run-pill-wrap:hover .rp-pop"), "display: block") {
		t.Fatal("style.css 缺少 .run-pill-wrap:hover .rp-pop 的显示规则：进度条的明细永远悬停不出来")
	}
}
