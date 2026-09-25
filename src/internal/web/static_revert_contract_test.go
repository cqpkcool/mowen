package web

// 任务级回退（↩ 按钮 + 确认弹窗）与「本机没有 git 就整类隐藏」的契约围栏。
//
// 这一族的失败方式全部是静默的，而且横跨 Go/JS 两侧：
//   · 回退按钮的显示条件少一半（只看 canRevert 或只看 gitUiOn）→ 画出一个点开只会报错的按钮，
//     或在本机明明能回退的机器上按钮根本不出现；两种都不会有任何日志。
//   · 弹窗读的响应键（files/restoreCount/laterTouched/failed…）与后端 Put 分家 → 清单画成空，
//     用户读到的是「这个任务什么都没改」，而后端其实给了一份要写回 12 个文件的计划。
//   · POST 体里的参数名与 c.Str 分家 → 400「缺少 taskId」，看起来像前端没带上任务号。
//   · git 探测那一族：任何一处入口漏判 gitUiOn，就是一个点到报错的入口；而
//     `d.git === false` 写成 `!d.git` 会把「还没问到」当成「没有」，整片功能在一次请求失败后消失。
//
// 语料两头都从权威源码抽：Go 侧读 handler/workspace_revert_handler.go + worker_query_tasks.go，
// JS 侧读拼接后的 app.js（走 readStatic，分片可自由改名/合并）。样式接线读拼接后的 style.css。
//
// 文案（「确认回退」「之后又被改过」）也在钉的范围之内，但只有那些**同时是判据**的才算：
// 比如「没回退完」那句是失败路径的唯一可见物，摘掉它等于把部分成功藏起来。纯措辞不钉。

import (
	"regexp"
	"strings"
	"testing"
)

// revertGoSrc 回退那一族端点的权威定义（路由、闸门、响应键、canRevert 的产出都在这里）。
//
// worker_query_tasks.go 必须在内：canRevert 是任务列表那一行画不画按钮的唯一依据，
// 它长在 sessionTaskRows 里，只读 handler 侧会让「后端不再下发 canRevert」这一侧整体失明。
func revertGoSrc(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	for _, f := range []string{
		"handler/workspace_revert_handler.go",
		"handler/worker_query_tasks.go",
	} {
		b.WriteString(readGo(t, f))
		b.WriteString("\n")
	}
	return goStripLineComments(b.String())
}

// TestStaticRevertButtonNeedsBothConditions 任务行的 ↩ 必须同时看数据侧与机器侧两个条件。
func TestStaticRevertButtonNeedsBothConditions(t *testing.T) {
	app := readStatic(t, "app.js")
	rows := jsFn(t, app, "function renderSessionTasks(list) {")

	// ① 两个条件成对出现在同一个 if 里（拆成嵌套两个 if 也算在，但只留一个就算丢）。
	if n := len(regexp.MustCompile(`if \(t\.canRevert === true && gitUiOn\(\)\) \{`).FindAllStringIndex(rows, -1)); n != 1 {
		t.Fatalf("↩ 按钮的显示判据「canRevert === true && gitUiOn()」命中 %d 次（应为 1）：只留 canRevert 会在没装 git 的机器上画出点开只报错的按钮，只留 gitUiOn 会在没有基准的历史任务上画出同样的按钮", n)
	}
	// ② 判据不得被就地重写（`!S.gitAvailable` / `d.git`）：那是把三态当成两态。
	for _, banned := range []string{"S.gitAvailable", "!d.git", "d.git === false"} {
		if strings.Contains(rows, banned) {
			t.Fatalf("renderSessionTasks 里出现了 %q：机器侧判据只能走 gitUiOn()，直接摸状态会把「还没问到」当成「没有」", banned)
		}
	}
	// ③ 构造与图标接线成对（与同组四枚按钮同一惯例，见 static_task_row_icon_fence_test.go）。
	if n := len(regexp.MustCompile(`el\('button', 'pdel-btn revert-btn', ''\);\n\s*revBtn\.innerHTML = TK_REVERT_SVG;`).FindAllStringIndex(app, -1)); n != 1 {
		t.Fatalf("↩ 按钮的「构造 + 接上 SVG」成对出现 %d 次（应为 1）：0 = 图标没接线，画出来是个空按钮", n)
	}
	// ④ 点击必须接到 openTaskRevert：画出来了却什么都不发生是同族最常见的漏接线。
	if !strings.Contains(rows, "openTaskRevert(t);") {
		t.Fatal("↩ 按钮没接 openTaskRevert：画出来了却什么都不会发生")
	}
}

// TestStaticGitGateCoversWholeClass 「本机没有 git」要盖住整类入口，一处不落。
//
// 判据不是「gitUiOn 被引用了几次」，而是**逐个入口点名**：漏掉哪一处，那一处就还是点得开、
// 并且只会拿回一句 GIT_UNAVAILABLE。新增 git 入口时必须同时进这张名单。
func TestStaticGitGateCoversWholeClass(t *testing.T) {
	app := readStatic(t, "app.js")

	for _, c := range []struct{ header, want string }{
		// 芯片族：一枚早返回同时收掉分支芯片与「没有可用的本地分支」说明芯片（后者是 init 一支的入口位）。
		{"function paintWorkspaceChips(host, d) {", "if (!gitUiOn()) return;"},
		// 弹层族：dir 一支不是 git 功能，必须放行。
		{"function openBranchPop(mode) {", "if (mode !== 'dir' && !gitUiOn()) return;"},
		// 逐行 diff 的入口判据。
		{"function fileDiffable(f) {", "if (!gitUiOn()) return false;"},
		// 任务行回退按钮（整条 if 就在上面那条围栏里点名，这里只确认它引用了同一个判据）。
		{"function renderSessionTasks(list) {", "gitUiOn()"},
	} {
		body := jsFn(t, app, c.header)
		if !strings.Contains(body, c.want) {
			t.Errorf("%s 里找不到 %q：这一处 git 入口没被整类闸门盖住，没装 git 的机器上它点开就是一句报错", c.header, c.want)
		}
	}

	// 闸门定义唯一，且判据是「严格 === false 才算没有」。
	if n := len(regexp.MustCompile(`function gitUiOn\(\) \{ return S\.gitAvailable !== false; \}`).FindAllStringIndex(app, -1)); n != 1 {
		t.Fatalf("gitUiOn 的「三态里只有确认没有才算没有」定义命中 %d 次（应为 1）：写成 !S.gitAvailable 会把还没问到当成没有，整片功能随一次请求失败消失", n)
	}
	// 反向：除闸门自身与其写入方 setGitGate 外，不得有别处直接摸 S.gitAvailable。
	// 语料先剥两类注释：本族的文档注释里大量出现「别在渲染处写 !S.gitAvailable」这种**引用被禁写法**
	// 的句子，不剥的话解释自己就能把围栏喂绿（同 static_task_row_icon_fence_test.go 的口径）。
	scan := reCSSBlock.ReplaceAllString(jsStripLineComments(app), " ")
	for _, m := range regexp.MustCompile(`S\.gitAvailable`).FindAllStringIndex(scan, -1) {
		line := scan[strings.LastIndex(scan[:m[0]], "\n")+1:]
		if eol := strings.Index(line, "\n"); eol >= 0 {
			line = line[:eol]
		}
		if strings.Contains(line, "gitUiOn() {") || strings.Contains(line, "var prev") ||
			strings.Contains(line, "S.gitAvailable = ") || strings.Contains(line, "S.gitAvailable === false") {
			continue
		}
		t.Errorf("渲染处直接摸 S.gitAvailable（%s）：机器侧判据只能走 gitUiOn()", strings.TrimSpace(line))
	}

	// 写入方：翻成「确认没有」时必须把已画出来的任务列表重画一遍，否则先渲染好的 ↩ 留在原地。
	// 钉的是**整条带守卫的语句**而不是「loadSessionTasks() 还在不在」：把守卫改成 `if (false && …)`
	// 时调用原文仍在，只点名调用会被邻句的在场喂绿（M6 实测就是这么漏的）。
	setGate := jsFn(t, app, "function setGitGate(d) {")
	if !strings.Contains(setGate, "S.gitAvailable = (d && d.git === false) ? false : true;") {
		t.Fatal("setGitGate 的三态折算变了：键缺席要当成「不知道」，不能关掉整类功能")
	}
	if !strings.Contains(setGate, "if (S.gitAvailable === false && prev !== false) loadSessionTasks();") {
		t.Fatal("setGitGate 不再是「只在刚翻成确认没有时」重画任务列表：守卫被改掉后已经画出来的 ↩ 会留在原地")
	}
	// 接线：setGitGate 必须在芯片回包成功路径上被调用（不是失败路径 —— 失败等于没问到）。
	load := jsFn(t, app, "function loadWorkspaceChips() {")
	if n := len(regexp.MustCompile(`setGitGate\(`).FindAllStringIndex(load, -1)); n != 1 {
		t.Fatalf("loadWorkspaceChips 调用 setGitGate %d 次（应为 1）：0 = 整类闸门永远不会收到后端的 git 读数", n)
	}
}

// TestStaticRevertPayloadKeysMatchHandler 回退弹窗读的每个键都得是后端真下发的键。
//
// 方向判子集（后端可以多给），反向逐个点名（前端不再读某个键 = 那一截界面静默消失）。
func TestStaticRevertPayloadKeysMatchHandler(t *testing.T) {
	app := readStatic(t, "app.js")
	gosrc := revertGoSrc(t)

	var putKeys []string
	for _, m := range regexp.MustCompile(`\b(?:data|o|obj)\.Put\("([a-zA-Z_]+)"`).FindAllStringSubmatch(gosrc, -1) {
		putKeys = append(putKeys, m[1])
	}
	if len(putKeys) < 10 {
		t.Fatalf("正对照失败：Go 侧只认出 %d 个响应键，回退一族的载荷远多于此 —— 正则与写法漂移了，此时的缺失全是假的", len(putKeys))
	}
	have := map[string]bool{}
	for _, k := range putKeys {
		have[k] = true
	}

	// 弹窗三处渲染函数里读的字段名（d.<k> / f.<k> / rep.<k>）。
	reads := map[string]bool{}
	for _, fn := range []string{
		"function renderTaskRevert(d) {",
		"function trRow(f) {",
		"function trShowFailures(rep, failed) {",
	} {
		body := jsFn(t, app, fn)
		for _, m := range regexp.MustCompile(`\b(?:d|f|rep)\.([a-zA-Z_]+)`).FindAllStringSubmatch(body, -1) {
			reads[m[1]] = true
		}
	}
	if len(reads) < 8 {
		t.Fatalf("正对照失败：弹窗只认出 %d 个响应键 —— 读取方式改名会让本围栏失去抓手", len(reads))
	}
	for k := range reads {
		if !have[k] {
			t.Fatalf("前端读了回退响应里没有的键 %q（后端 Put=%v）：那一截界面会静默缺席，且没有任何报错", k, putKeys)
		}
	}
	// 反向点名：这些键一旦被前端丢掉，界面上少的是**唯一的**那一份依据。
	for _, need := range []string{"files", "restoreCount", "deleteCount", "skipCount", "totalBytes", "laterTouched", "action", "reason", "size", "restored", "deleted", "failed"} {
		if !reads[need] {
			t.Errorf("弹窗不再读 %q：汇总句/行处置/部分失败清单会缺一整块", need)
		}
	}
}

// TestStaticRevertRequestParamsMatchHandler 两条路由的归属参数名两头同名。
//
// 参数名错了的两种坏法都不响：GET 少参数 → 400 一句话，用户以为「这个任务回退不了」；
// POST 少参数 → 同样 400，但那时弹窗上已经列好了一份清单，读起来像「按了没反应」。
func TestStaticRevertRequestParamsMatchHandler(t *testing.T) {
	app := readStatic(t, "app.js")
	gosrc := revertGoSrc(t)

	open := jsFn(t, app, "function openTaskRevert(t) {")
	run := jsFn(t, app, "function runTaskRevert(btn) {")

	// GET 的查询串：两个参数名都要在，且拼在 task-revert-plan 那条 URL 上。
	for _, want := range []string{"'/workspace/task-revert-plan'", "?sessionId=", "&taskId=", "encodeURIComponent"} {
		if !strings.Contains(open, want) {
			t.Fatalf("openTaskRevert 缺 %q：预览请求会 400 或漏掉转义（路径/中文 id 拼进查询串）", want)
		}
	}
	// POST 的体：走 api() 的是**对象**，不是 JSON.stringify 过的字符串 —— api 自己会 stringify，
	// 提前 stringify 会把整个体再包一层引号，后端读到的是空参数，表现是「点了确认没反应」。
	if strings.Contains(run, "JSON.stringify(") {
		t.Fatal("runTaskRevert 对 api() 的请求体自己 stringify：会被二次编码，后端收到的参数是空的")
	}
	post := regexp.MustCompile(`api\('POST'[^,]*,\s*API[^,]*,\s*\{([^}]*)\}`).FindStringSubmatch(run)
	if post == nil {
		t.Fatal("未定位到 runTaskRevert 的 POST 体（改成变量拼装需同步本围栏，但别让体失去抓手）")
	}
	for _, k := range []string{"sessionId", "taskId"} {
		if !regexp.MustCompile(`\b` + k + `\s*:`).MatchString(post[1]) {
			t.Errorf("POST 体里没有 %s：后端会 400「缺少 sessionId 或 taskId」", k)
		}
	}
	// 后端取参数的那两行就是判据来源。
	for _, k := range []string{`c.Str("sessionId", "session_id")`, `c.Str("taskId", "task_id")`} {
		if !strings.Contains(gosrc, k) {
			t.Errorf("后端不再按 %s 取参数：与前端的键名分家需两头一起改", k)
		}
	}
	// 体的形状口径：只有这两个键。带上传感清单（files/paths）就等于把「删哪个文件」交给浏览器决定。
	for _, banned := range []string{"files", "paths", "trPlan"} {
		if strings.Contains(post[1], banned) {
			t.Fatalf("POST 体里出现了 %q：清单必须由服务端重算，客户端回传的路径会被真的删掉", banned)
		}
	}
}

// TestStaticRevertFailurePathsStayVisible 三条「看不了 / 没做成」都必须说出来。
//
// 空清单是这一族最坏的坏法：弹窗画成「这个任务没有可回退的文件改动」，而后端的原话是
// 「本机当时没有可用的 git」或「影子库被清理过」—— 两句出路完全不同。
func TestStaticRevertFailurePathsStayVisible(t *testing.T) {
	app := readStatic(t, "app.js")
	open := jsFn(t, app, "function openTaskRevert(t) {")
	run := jsFn(t, app, "function runTaskRevert(btn) {")

	// ① 预览失败：把后端那句话就地写进弹窗，而不是 toast 后关掉。
	if !strings.Contains(open, "(e && e.message)") || !strings.Contains(open, "bp-hint") {
		t.Fatal("openTaskRevert 的失败分支不再把后端原话写进弹窗：用户读到的是弹窗空白，而不是「为什么回退不了」")
	}
	// ② 回包路上换了行要丢弃：否则上一行的清单画在当前行上，确认按钮落的却是另一条链。
	if n := len(regexp.MustCompile(`if \(trTask !== t\) return;`).FindAllStringIndex(open, -1)); n != 2 {
		t.Fatalf("openTaskRevert 的陈旧回包丢弃命中 %d 次（应为 2：成功与失败两条回调各一次）", n)
	}
	// ③ 执行的部分失败绝不报成功：failed 非空时必须先分流、且**就地 return**。
	//    钉成对的「分流 + 紧接一句 return」而不是「分流在 toast 之前出现」：只把 return 删掉的话
	//    两句都在、顺序也对，代码却会接着往下弹「已回退 N 个」（M12 实测就是这么漏的）。
	if !strings.Contains(run, "failed.length") {
		t.Fatal("runTaskRevert 不再按 failed 分流：一半文件没写成也会弹「已回退 N 个」")
	}
	if !strings.Contains(run, "trShowFailures(rep, failed);\n        return;") {
		t.Fatal("runTaskRevert 的失败分流后没有紧跟 return：部分失败会继续走到成功 toast 并关掉弹窗")
	}
	// ④ 在飞标记成对归还：漏一条 = 弹窗永远不再接受第二次点击（trBusy 再也翻不回来）。
	if n := len(regexp.MustCompile(`trBusy = false;`).FindAllStringIndex(run, -1)); n != 2 {
		t.Fatalf("runTaskRevert 里 trBusy = false 命中 %d 次（应为 2：成功与失败回调各一次）：漏一条后按钮永久失效", n)
	}
	if n := len(regexp.MustCompile(`trBusy = false;`).FindAllStringIndex(open, -1)); n != 2 {
		t.Fatalf("openTaskRevert 里 trBusy = false 命中 %d 次（应为 2）", n)
	}
	// ⑤ 成功后要重问的两处读数：任务行（canRevert）与芯片（盘上内容已经变了）。
	for _, want := range []string{"loadSessionTasks();", "loadWorkspaceChips();"} {
		if !strings.Contains(run, want) {
			t.Errorf("回退成功后没有 %s：界面上留的是回退之前那份读数", want)
		}
	}
	// ⑥ 后端侧配套：整批失败不回「部分成功」的账，只回 409 那一句。
	if !strings.Contains(revertGoSrc(t), `common.ErrConflict("回退中途失败`) {
		t.Fatal("执行侧不再把整批失败折算成 409：半份账比没账更容易让人做错决定")
	}
}

// TestStaticRevertModalSharesRowAndShellClasses 弹窗复用既有行/壳子类，新类必须接到样式上。
//
// 判死 CSS 的语料把 web 包的 *.go 也算成生产者（见 frontend_deadcode_test.go），所以这里
// 写下的类名自己就能替自己过关 —— 于是正向断言逐条钉「JS 真的画了这个类」，反向钉样式在场。
func TestStaticRevertModalSharesRowAndShellClasses(t *testing.T) {
	app := readStatic(t, "app.js")
	css := reCSSBlock.ReplaceAllString(readStatic(t, "style.css"), " ")
	shell := jsFn(t, app, "function trShell() {")
	render := jsFn(t, app, "function renderTaskRevert(d) {")
	row := jsFn(t, app, "function trRow(f) {")

	// ① 壳子与弹窗类都复用既有那几枚（不复用就得再抄一份 CSS，且外观会和 diff 弹窗分叉）。
	for _, want := range []string{"modal-box tr-box", "modal-head", "bp-title", "fd-sub", "modal-body tr-body"} {
		if !strings.Contains(shell, want) {
			t.Errorf("trShell 缺 %q：弹窗与逐行 diff 弹窗/分支弹层的外观会分叉", want)
		}
	}
	// ② 行的字母位复用 pop-kind + pk-*（改动类型那一族的配色），但**处置**字母是新算的。
	if !strings.Contains(row, "el('div', 'pop-row tr-row')") {
		t.Fatal("回退清单的行不再挂 pop-row/tr-row：行排版会退回默认块级，与改动明细那一族长得不一样")
	}
	for _, want := range []string{"pk-mod", "pk-del", "tr-skip"} {
		if !strings.Contains(row, want) {
			t.Errorf("trRow 缺 %q：写回/删除/不动三种处置看不出区别", want)
		}
	}
	// 反向：这里的字母不能是 files_json 的 kind（那是「这一轮相对上一轮」，与「相对基准」可以相反）。
	for _, banned := range []string{"f.kind === 'added'", "f.kind === 'deleted'", "fileKindText"} {
		if strings.Contains(row, banned) {
			t.Fatalf("trRow 里出现了 %q：它又拿轮内 kind 当处置依据，added + restore 这种组合会被画错", banned)
		}
	}
	// ③ 类名↔样式**两头都钉**：判死 CSS 的语料把本包 *.go 算成生产者（frontend_deadcode_test.go），
	//    所以这条围栏里写下 .tr-size 就等于替它申报了生产者 —— 只钉 CSS 在场的话，
	//    JS 侧改名会两头都绿（CSS 变成没人用的死码而我这份文件替它作保）。
	for _, p := range []struct{ jsFnHeader, jsEmits, cssSel string }{
		{"function trShell() {", "modal-box tr-box", ".tr-box"},
		{"function trShell() {", "modal-body tr-body", ".tr-body"},
		{"function renderTaskRevert(d) {", "el('div', 'tr-list')", ".tr-list"},
		{"function renderTaskRevert(d) {", "el('div', 'tr-later',", ".tr-later"},
		{"function renderTaskRevert(d) {", "'bp-create-btn tr-go'", ".tr-go"},
		{"function trRow(f) {", "el('div', 'pop-row tr-row')", ".tr-row"},
		{"function trRow(f) {", "letter.classList.add('tr-skip')", ".tr-skip"},
		{"function trRow(f) {", "el('span', 'tr-size'", ".tr-size"},
		{"function trRow(f) {", "el('span', 'tr-tag'", ".tr-tag"},
		{"function trRow(f) {", "el('span', 'tr-why'", ".tr-why"},
		{"function renderSessionTasks(list) {", "'pdel-btn revert-btn'", "#sessionTaskList .task-row .revert-btn:hover"},
	} {
		if !strings.Contains(jsFn(t, app, p.jsFnHeader), p.jsEmits) {
			t.Errorf("%s 不再产出 %q：样式那侧的 %s 成了没人用的死码，界面上这一截没有外观", p.jsFnHeader, p.jsEmits, p.cssSel)
		}
		if !strings.Contains(css, p.cssSel) {
			t.Errorf("style.css 里找不到 %q：JS 画出来的这一截没有样式", p.cssSel)
		}
	}
	// ④ 两处判据写在样式里：清单可滚动（上百个文件不能顶出屏幕）、按钮禁用态看得出来。
	if !strings.Contains(cssRule(t, ".tr-list"), "overflow: auto") {
		t.Fatal(".tr-list 不再可滚动：一次改上百个文件时弹窗会顶出屏幕，确认按钮看不见")
	}
	if !strings.Contains(css, ".tr-go:disabled") {
		t.Fatal("style.css 缺 .tr-go:disabled：确认按钮在请求在飞期间被禁用却看不出来，用户会连点")
	}
	// ⑤ JS 侧确实会禁用它（与 ④ 成对：只有一侧在场都过关不了这条口径）。
	if !strings.Contains(jsFn(t, app, "function runTaskRevert(btn) {"), "btn.disabled = true;") {
		t.Fatal("runTaskRevert 不再禁用确认按钮：在飞期间连点会打出两次落盘请求")
	}
	// ⑥ 汇总句里的体积走 fmtSize（与产物清单同一份格式化），且 skipped 那一条是「另有 N 条不会动」。
	if !strings.Contains(render, "fmtSize(Number(d.totalBytes)") {
		t.Fatal("汇总句不再用 fmtSize 给体积：字节数会以裸数字出现，与界面别处不一致")
	}
	if !strings.Contains(render, "'，另有 ' + skips + ' 条不会动'") {
		t.Fatal("汇总句不再说明「有 N 条不会动」：越界/符号链接那几行会在清单里出现却在汇总句上被算成没提")
	}
}
