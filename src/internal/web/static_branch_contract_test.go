package web

// 分支管理弹层（#branchPop：列分支/搜索/新建/检出 + 无仓库时的 AI 初始化两步流 +
// 目录芯片一支的「打开目录 / 切换工作目录」）的契约围栏。
//
// 与 static_workspace_contract_test.go 同一条理由：这一层全部跨语言边界，且坏法的表现是静默的——
//   · 芯片的点击接线被摘掉 → 弹层根本打不开，没有任何报错；
//   · 弹层若被挪进 #wsChips → loadWorkspaceChips 的 host.innerHTML='' 每刷一次芯片就抹掉弹层，
//     开着正打字的搜索框会凭空消失（且只在"恰好有回包"时复现）；
//   · 响应键名与后端 Put 分家 → 那一支界面整块不出现（git=false 的禁用、overGate 的警告都是判据）；
//   · POST body 的键（branch/gitignore）与 c.Body().Str 分家 → 永远 400「分支名不合法」，
//     看着像用户输入错了，其实是接线断了；
//   · 初始化两步流的承诺（plan 一个字节都不写、已有 .gitignore 只追加、写的是用户编辑过的那份）
//     是 JS 文案与 Go 行为各说一半的跨语言契约：任何一侧单独改口，另一侧的提示就变成谎话。
// 两头都从权威源码抽：Go 侧读两个 handler 文件，JS 侧走 readStatic（不钉分片文件名）。

import (
	"regexp"
	"strings"
	"testing"
)

// branchGoSrc 三个目录/分支/初始化 handler 的权威源码。
//
// 出口统一过 goStripLineComments：本文件的判据全是「某句调用/某个键还在不在」，而「把那一行注释掉」
// 是最省事、也最容易发生的回归 —— 不剥注释时 `// r.Post(...)` 照样满足 Contains，围栏在恰好该红的
// 时候绿着（变异 n13 实测就是这个假绿）。JS 侧同一条理由走 jsFn。
func branchGoSrc(t *testing.T) string {
	t.Helper()
	return goStripLineComments(readGo(t, "handler/workspace_branch_handler.go") + "\n" +
		readGo(t, "handler/workspace_init_handler.go") + "\n" +
		readGo(t, "handler/workspace_dir_handler.go"))
}

// keysFrom 收集 <obj>.<key> 形态的读点（\b 前置防 "pop." 误撞 "p."）。
func keysFrom(t *testing.T, body, obj string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, m := range regexp.MustCompile(`\b` + obj + `\.([a-zA-Z_]+)`).FindAllStringSubmatch(body, -1) {
		out[m[1]] = true
	}
	return out
}

// TestStaticBranchChipWiresPopEitherWay 三枚芯片各自把弹层带到正确的模式。
//
// 判据是「点击回调 + 模式串」这一整行：把 manage/init/dir 任意两者互换（点了目录芯片却打开
// 分支列表、点了"没有分支"却进了初始化向导）在结构上完全合法，只有整行钉法挡得住。
// 同时钉兄弟节点结构：#branchPop 必须是 #wsChips 的兄弟、两者共装进 #wsChipsWrap ——
// 挪进 #wsChips 里的那一刻起，弹层每次芯片刷新都会被 innerHTML='' 抹掉。
func TestStaticBranchChipWiresPopEitherWay(t *testing.T) {
	app := readStatic(t, "app.js")
	chips := jsFn(t, app, "function paintWorkspaceChips(host, d) {")

	for _, want := range []string{
		"ws.addEventListener('click', function () { openBranchPop('dir'); });",
		"br.addEventListener('click', function () { openBranchPop('manage'); });",
		"none.addEventListener('click', function () { openBranchPop('init'); });",
		"ws.classList.add('ws-chip-btn');",
		"br.classList.add('ws-chip-btn');",
		"none.classList.add('ws-chip-btn');",
		"setAttribute('role', 'button')",
	} {
		if !strings.Contains(chips, want) {
			t.Fatalf("芯片接线缺 %q：分支/目录弹层会打不开，或芯片走错模式", want)
		}
	}
	if n := strings.Count(chips, "openBranchPop("); n != 3 {
		t.Fatalf("openBranchPop 在芯片绘制里被调用 %d 次（应为 3：dir/manage/init 各一）", n)
	}
	// 目录弹层显示的路径与芯片同源：它读的是画芯片那份回包，不是自己另问一次后端。
	// 另问一次的表现是两处路径显示分叉（芯片是 A 目录、弹层写着 B 目录），且多打一个请求。
	if !strings.Contains(chips, "wsChipInfo = d || null;") {
		t.Fatal("paintWorkspaceChips 不再把回包存进 wsChipInfo：目录弹层没有可信的当前路径可显示")
	}
	// 一支一个渲染函数：少了 dir 那一格，点目录芯片会掉进初始化向导（else 兜底）。
	render := jsFn(t, app, "function renderBranchPop() {")
	if !strings.Contains(render, "else if (branchPopMode === 'dir') renderBranchDir(pop);") {
		t.Fatal("renderBranchPop 少了 dir 一支的分派：点目录芯片会渲染成初始化仓库的界面")
	}
	// 弹层必须画在 host（#wsChips）之外：paintWorkspaceChips 一进来就清 host，
	// 弹层若画在 host 里，芯片一刷新弹层就没了。
	if strings.Contains(chips, "branchPop") {
		t.Fatal("paintWorkspaceChips 里出现了 branchPop：弹层是 #wsChips 的兄弟，不该由芯片绘制函数触碰")
	}

	html := readStatic(t, "index.html")
	if !regexp.MustCompile(`id="wsChips" class="ws-chips"></div>\s*<div id="branchPop"`).MatchString(html) {
		t.Fatal(`index.html 里 #branchPop 不再是紧跟 #wsChips 的兄弟节点（挪进 #wsChips 会被芯片刷新抹掉）`)
	}
	if !strings.Contains(html, `id="wsChipsWrap" class="ws-chips-wrap"`) {
		t.Fatal("缺少 #wsChipsWrap 包装层：弹层失去定位参照")
	}

	open := jsFn(t, app, "function openBranchPop(mode) {")
	if !strings.Contains(open, "if (branchPopMode === mode) { closeBranchPop(); return; }") {
		t.Fatal("openBranchPop 失去同模式二次点击收起：再点一次芯片应当关，而不是重刷一遍")
	}
}

// TestStaticBranchPopPayloadKeysMatchHandler 弹层读的每个响应键都得是后端真 Put 出去的键。
//
// 方向判子集 + 关键键反向必-read：`git` 读了但没有 → 没装 git 的机器上"创建并切换"会
// 真的发请求然后撞 500；`overGate` 读了但没有 → 量级警告静默消失，用户对着 5 万文件的
// 目录点了"确认初始化"。这两个都是回包字段级的断链，报错渠道一个都没有。
func TestStaticBranchPopPayloadKeysMatchHandler(t *testing.T) {
	app := readStatic(t, "app.js")
	gosrc := branchGoSrc(t)

	produced := map[string]bool{}
	for _, m := range regexp.MustCompile(`\.Put\("([a-zA-Z_]+)"`).FindAllStringSubmatch(gosrc, -1) {
		produced[m[1]] = true
	}
	if len(produced) < 12 {
		t.Fatalf("正对照失败：两个分支 handler 只认出 %d 个 Put 键，正则或写法漂移了", len(produced))
	}

	// d=端点回包、b=分支行元素、p=init 预览回包、info=画芯片那份 /workspace 回包。
	// 这些字母在每个函数里都扫：回包对象会跨函数传递（renderBranchManage 拿 d、paintBranchRows 用 d.branches/d.git）。
	reads := map[string]bool{}
	for _, fn := range []string{
		"function renderBranchManage(pop) {",
		"function paintBranchRows(pop) {",
		"function renderBranchInit(pop) {",
		"function requestInitApply() {",
		"function renderBranchDir(pop) {",
		"function requestWorkdirSwitch() {",
	} {
		body := jsFn(t, app, fn)
		for _, obj := range []string{"d", "b", "p", "info"} {
			for k := range keysFrom(t, body, obj) {
				reads[k] = true
			}
		}
	}
	if !reads["git"] || !reads["branches"] {
		t.Fatal("弹层不再读回包的 git/branches：清单与降级判据双双失去依据")
	}
	// 逐行元素（b.<键>）与预览（p.<键>）也算读点，但 DOM 变量与读点混在同一函数里，
	// 白名单掉非响应键再比对，否则 classList/innerHTML 之类会把子集判断打成假红。
	local := map[string]bool{
		"appendChild": true, "addEventListener": true, "classList": true, "title": true,
		"innerHTML": true, "value": true, "trim": true, "toLowerCase": true, "indexOf": true,
		"length": true, "querySelector": true, "type": true, "rows": true, "placeholder": true,
		"id": true, "disabled": true, "message": true, "then": true, "filter": true,
	}
	for k := range reads {
		if local[k] {
			continue
		}
		if !produced[k] {
			t.Fatalf("前端读了响应里没有的键 %q：对应那一格判定会永远 undefined/false（静默降级或静默放行）", k)
		}
	}
	for _, need := range []string{"git", "branches", "name", "current", "gitignore",
		"fileCount", "totalBytes", "truncated", "overGate", "hasIgnoreFile", "branch",
		"dir", "created"} {
		if !reads[need] {
			t.Fatalf("后端 Put 了 %q 但弹层不再读它：该键的后端下发成了死码，界面上少的是判据不是装饰", need)
		}
	}
}

// TestStaticBranchPostBodyKeysMatchHandler 四个写端点的 body 键与 c.Body().Str 同名。
//
// 与查询参数那条同种病：键名分家不 404，而是永远撞「分支名不合法/忽略清单为空/请先选择一个目录」，
// 用户被误导成自己输错了，排查方向整个反了。
func TestStaticBranchPostBodyKeysMatchHandler(t *testing.T) {
	app := readStatic(t, "app.js")
	gosrc := branchGoSrc(t)

	cases := []struct{ suffix, jsKey, goFn, bodyKey string }{
		{"checkout", "branch", "func (h *FileHandler) workspaceCheckout(c *services.Ctx) error {", "branch"},
		{"branch-create", "branch", "func (h *FileHandler) workspaceBranchCreate(c *services.Ctx) error {", "branch"},
		{"init-apply", "gitignore", "func (h *FileHandler) workspaceInitApply(c *services.Ctx) error {", "gitignore"},
		{"workdir-switch", "dir", "func (h *FileHandler) workspaceWorkdirSwitch(c *services.Ctx) error {", "dir"},
	}
	for _, cs := range cases {
		pattern := "'/workspace/" + cs.suffix + "', { " + cs.jsKey + ":"
		if !strings.Contains(app, pattern) {
			t.Fatalf("前端 POST /workspace/%s 的 body 不再以 %s 携带参数", cs.suffix, cs.jsKey)
		}
		body := goFuncBody(t, gosrc, cs.goFn)
		if !strings.Contains(body, `c.Body().Str("`+cs.bodyKey+`")`) {
			t.Fatalf("后端 %s 不再用 c.Body().Str(%q) 取参：与前端 body 键分家，请求会永远 400", cs.goFn, cs.bodyKey)
		}
	}
}

// TestStaticBranchOpsRefuseWhileBusyOrWithoutGit 检出/新建的闸门：忙 409、无 git 明确拒绝，
// 且前端禁用只是体验、后端判据才是真相。
//
// 后端侧：判据必须与状态流同源（dispatcher.RunningItems + bus.IsProducingAny）——
// 换成别的"看着忙"的信号，会出现前端没禁、后端却拒（或反过来演一次成功但文件被 agent 正在用）。
// requireGitBin 不许被"没有 git 也照样改 refs 文件"的野路子替代。
// 前端侧：忙时那一行必须禁用（bp-row-off、无 click），git=false 时新建行整排消失 ——
// 摘掉任何一格的表现都是"点了就撞 409/500，用户以为界面坏了"。
func TestStaticBranchOpsRefuseWhileBusyOrWithoutGit(t *testing.T) {
	app := readStatic(t, "app.js")
	gosrc := branchGoSrc(t)

	busy := goFuncBody(t, gosrc, "func (h *FileHandler) workerBusy(workerID string) bool {")
	for _, want := range []string{"dispatcher.RunningItems(", "bus.IsProducingAny("} {
		if !strings.Contains(busy, want) {
			t.Fatalf("workerBusy 缺 %s：与状态流的忙判据分家后，前后端会一边禁一边放", want)
		}
	}
	require := goFuncBody(t, gosrc, "func (h *FileHandler) requireGitBin() *filesnap.Snapshooter {")
	if !strings.Contains(require, "HasGitBin()") || !strings.Contains(require, `"GIT_UNAVAILABLE"`) {
		t.Fatal("requireGitBin 不再同时判 fileSnap 装配与 HasGitBin，或丢了 GIT_UNAVAILABLE 错误码")
	}
	for _, fn := range []string{
		"func (h *FileHandler) workspaceCheckout(c *services.Ctx) error {",
		"func (h *FileHandler) workspaceBranchCreate(c *services.Ctx) error {",
	} {
		body := goFuncBody(t, gosrc, fn)
		for _, want := range []string{"h.rejectWhileBusy(w.ID)", "h.requireGitBin()", "filesnap.Branch(dir); !isRepo"} {
			if !strings.Contains(body, want) {
				t.Fatalf("%s 缺 %q：检出/新建少了某道闸门", fn, want)
			}
		}
	}
	// apply 也要挡忙：初始化的 git init + 全量提交对正在跑任务的目录同样是灾难。
	apply := goFuncBody(t, gosrc, "func (h *FileHandler) workspaceInitApply(c *services.Ctx) error {")
	if !strings.Contains(apply, "h.rejectWhileBusy(w.ID)") {
		t.Fatal("workspaceInitApply 不再挡在飞任务：agent 读写到一半目录被 init + add -A")
	}

	rows := jsFn(t, app, "function paintBranchRows(pop) {")
	if !strings.Contains(rows, "if (S.busy) {") || !strings.Contains(rows, "} else if (d.git) {") {
		t.Fatal("分支行的忙/git 缺失降级判据不在（S.busy → 禁点、!d.git → 禁点）")
	}
	if strings.Index(rows, "if (S.busy) {") > strings.Index(rows, "submitCheckout(b.name)") {
		t.Fatal("忙检查排到了挂 click 之后：跑任务时点分支照样发检出请求")
	}
	if n := strings.Count(rows, "bp-row-off"); n != 2 {
		t.Fatalf("分支行禁用态出现 %d 次（应恰为 2：忙、无 git 各一）", n)
	}

	mgmt := jsFn(t, app, "function renderBranchManage(pop) {")
	if !strings.Contains(mgmt, "if (!d.git) {") ||
		strings.Index(mgmt, "if (!d.git) {") > strings.Index(mgmt, "submitBranchCreate(v)") {
		t.Fatal("无 git 时新建分支入口没有整排禁用（或禁用判断排在了提交之后）")
	}
}

// TestStaticInitTwoStepPromises plan/apply 两步流对用户许下的三句话，两句是跨语言的。
//
// ① JS 在请求模型前就展示「不写入任何文件」，依据必须是 plan 端点真的一个字节都不写
//    （不出现 InitRepo/mergeGitignore/WriteFile）——哪天有人往 plan 里塞落盘优化，
//    界面提示当场变成谎话；
// ② 「确认后才写入」的"那一份"必须是用户编辑过的 textarea 现值，而不是重新生成或
//    原始回包 —— 否则编辑框白做，落盘的永远是模型初稿；
// ③ JS 警告「只会**追加**新规则，原文一字不动」，依据必须是 Go 侧 O_APPEND 且原文
//    只走读 —— 改成覆盖写的话，用户在界面上看着"追加"，文件却被整个换掉。
//
// 过场判据（idle→planning→preview→applying）也钉这里：阶段机断了的表现是"确认初始化"
// 按钮出现在还没拿到预览的时候，点了只得到一句空清单报错。
func TestStaticInitTwoStepPromises(t *testing.T) {
	app := readStatic(t, "app.js")
	gosrc := branchGoSrc(t)

	plan := goFuncBody(t, gosrc, "func (h *FileHandler) workspaceInitPlan(c *services.Ctx) error {")
	for _, forbidden := range []string{"InitRepo(", "mergeGitignore(", "CommitAll(", "os.WriteFile(", "os.OpenFile("} {
		if strings.Contains(plan, forbidden) {
			t.Fatalf("plan 端点里出现了 %q：弹层正拿着「不写入任何文件」的承诺给用户看预览", forbidden)
		}
	}
	apply := goFuncBody(t, gosrc, "func (h *FileHandler) workspaceInitApply(c *services.Ctx) error {")
	for _, want := range []string{"s.InitRepo(dir)", "mergeGitignore(dir, ignore)", "s.CommitAll(dir,"} {
		if !strings.Contains(apply, want) {
			t.Fatalf("apply 端点缺 %q（裁定①的三步动作）", want)
		}
	}
	// 所见即所得：apply 全文来自请求体，且后端不再问模型。
	if !strings.Contains(apply, `c.Body().Str("gitignore")`) || strings.Contains(apply, "cli.Chat(") {
		t.Fatal("apply 不再是「落盘请求体里那份、不再问模型」：编辑框的内容说了不算")
	}
	if !strings.Contains(apply, "initIgnoreMaxBytes") || !strings.Contains(apply, `ignore == ""`) {
		t.Fatal("apply 丢了空清单/超长校验：确认按钮会替用户写出一个没法用的 .gitignore")
	}
	// 半成功要如实分开报：init 成功、commit 失败 ≠ 什么都没发生。
	if !strings.Contains(apply, "仓库已初始化，但首次提交失败") {
		t.Fatal("apply 不再把「init 成功 + 提交失败」分开报：重跑会撞「已是仓库」，用户无从知道真相")
	}

	merge := goFuncBody(t, gosrc, "func mergeGitignore(dir, generated string) (bool, error) {")
	if !strings.Contains(merge, "os.O_APPEND|os.O_WRONLY") {
		t.Fatal("mergeGitignore 不再以 O_APPEND 打开：追加承诺变覆盖写")
	}
	if !strings.Contains(merge, "os.IsNotExist(err)") {
		t.Fatal("mergeGitignore 的整文件写入不再是「仅当原文件不存在」")
	}
	for _, want := range []string{"have[strings.TrimSpace(l)] = true", "have[t]", "由 mowen 仓库初始化补充"} {
		if !strings.Contains(merge, want) {
			t.Fatalf("mergeGitignore 缺 %q：逐行去重或追加段标记丢了，文件会越滚越长或分不清原文/补充", want)
		}
	}

	init := jsFn(t, app, "function renderBranchInit(pop) {")
	for _, want := range []string{"ta.value = p.gitignore;", "p.gitignore = ta.value;", "if (p.overGate) {", "if (p.hasIgnoreFile) {"} {
		if !strings.Contains(init, want) {
			t.Fatalf("init 预览缺 %q：编辑不生效、或警告格子失去判据", want)
		}
	}
	if !strings.Contains(init, "bp-ignore-edit") ||
		strings.Index(init, "bp-ignore-edit") > strings.Index(init, "requestInitApply") {
		t.Fatal("「确认初始化」出现在预览文本框之前（或预览框没了）：阶段机断了")
	}
	applyJS := jsFn(t, app, "function requestInitApply() {")
	if !strings.Contains(applyJS, "{ gitignore: branchInitPlan.gitignore }") {
		t.Fatal("apply 发送的不再是编辑过的 branchInitPlan.gitignore：用户在 textarea 里改的字不会被落盘")
	}
	// 阶段机与单飞：没拿到预览不许进 applying；在飞时再点不许叠第二个请求。
	if !strings.Contains(applyJS, "if (branchPopBusy || !S.worker || !branchInitPlan) return;") {
		t.Fatal("requestInitApply 失去「无预览/在飞」守卫：确认按钮会发出一份没有 gitignore 的请求")
	}
	if !strings.Contains(applyJS, "branchInitStage = 'applying';") {
		t.Fatal("requestInitApply 不再置 applying 阶段：按钮不会禁用，用户会连点数次初始化")
	}
	failed := jsFn(t, app, "function requestInitPlan() {")
	if !strings.Contains(failed, "branchInitStage = 'planning';") {
		t.Fatal("requestInitPlan 不再置 planning：点完按钮界面毫无反应")
	}
}

// TestStaticBranchPopVisibilityAndDismiss 弹层的开合与就地报错：三处断链都静默。
//
//   · JS 加 'open' 类但 CSS 的 .branch-pop.open 没有 display 规则 → 弹层永远不出现，
//     点芯片什么也不发生，控制台干净得像什么都没接；
//   · 错误改成 toast 后「装作没事」是参照产品没有的口径 —— 本弹层的约定是就地 bp-err，
//     检出 409 的文案（含「先停止任务」那条出路）就靠这一格送达；
//   · 点外面不收 → 遮住输入框发送区，用户唯一的出路是刷新页面。
func TestStaticBranchPopVisibilityAndDismiss(t *testing.T) {
	app := readStatic(t, "app.js")
	render := jsFn(t, app, "function renderBranchPop() {")
	for _, want := range []string{
		"if (!branchPopMode) { pop.classList.remove('open'); return; }",
		"pop.classList.add('open');",
		"if (branchPopErr) pop.appendChild(el('div', 'bp-err', branchPopErr));",
	} {
		if !strings.Contains(render, want) {
			t.Fatalf("renderBranchPop 缺 %q：弹层开合/就地错误断了", want)
		}
	}
	if !strings.Contains(cssRule(t, ".branch-pop.open"), "display: block") {
		t.Fatal(".branch-pop.open 没有 display: block：JS 加了类弹层也不会出现")
	}

	// 就地错误的两条来源（检出被 409、初始化失败）都得把后端 message 端上来：
	// ApiError.message 就是 409 的文案，前端换成自造话术等于把「先停止任务」这条出路弄丢。
	for _, fn := range []string{"function submitCheckout(name) {", "function submitBranchCreate(name) {", "function requestInitApply() {"} {
		body := jsFn(t, app, fn)
		if !strings.Contains(body, "branchPopErr = (e && e.message)") {
			t.Fatalf("%s 的失败分支不再原样上抛后端 message：409 里的出路（等本轮结束/先停止）到不了用户眼前", fn)
		}
	}

	// 点弹层与芯片之外才收起：三条豁免缺一不可。
	// 断言必须过 jsFn（先把整行注释剥掉再 Contains）：直接扫全文时，把豁免行注释掉
	// 依旧满足 Contains —— 变异 m12 实测就是这个假绿。
	// isConnected 那条是 e2e 实测抓出来的：内层处理器重画弹层后 ev.target 成了游离节点，
	// pop.contains 对它恒为 false —— 没有这条，「＋新建分支」在同一次点击派发里
	// 先展开、再被随后到达的 document 监听器当场关闭（浏览器里表现为点了没反应）。
	listener := jsFn(t, app, "document.addEventListener('click', function (ev) {")
	for _, want := range []string{
		"if (t && t.nodeType === 1 && !t.isConnected) return;",
		"if (pop && pop.contains(t)) return;",
		"if (chips && chips.contains(t)) return;",
	} {
		if !strings.Contains(listener, want) {
			t.Fatalf("点外收起的豁免断了 %q：任何一条丢了都会把刚点开的弹层当场打死", want)
		}
	}
}

// TestStaticDirPopOpensAndSwitchesSafely 目录芯片那一支：打开目录 + 切换工作目录。
//
// 这一支的失败方式全是静默或静默伤害，所以逐格钉：
//   · 「打开目录」走的是既有 POST /:id/files/open（沙箱内、path='.' 即工作目录根）。
//     前端把 URL 少写一段 → 404，而按钮点了没反应，没有任何日志；
//   · 切换目录是**改员工持久配置**的写操作：相对路径会被通用保存口静默解析到服务进程的 cwd
//     （用户以为切到了 D:\x，其实切到了 server.exe 所在目录），所以后端必须只收绝对路径；
//   · 忙闸门必须排在任何磁盘动作之前 —— 排在 MkdirAll 之后的话，被拒的请求仍在磁盘上建出一个目录；
//   · 成功后要三处一起收口：弹层收起、芯片重问、文件面板回到新目录的根。
//     少一件的表现分别是「还看着旧目录」「文件列表指向一个已经不属于这个员工的目录」。
func TestStaticDirPopOpensAndSwitchesSafely(t *testing.T) {
	app := readStatic(t, "app.js")
	gosrc := branchGoSrc(t)

	// ① 打开目录：JS 的 URL 与后端注册逐段对齐（本端点不在 /workspace 族里，路由围栏看不见它）。
	if !strings.Contains(app, "'/files/open', { path: '.' }") {
		t.Fatal("目录弹层不再以 path='.' 请求 /files/open：打开的不是这个员工的工作目录根")
	}
	if !strings.Contains(goStripLineComments(readGo(t, "handler/file_handler.go")), `r.Post(p+"/:id/files/open"`) {
		t.Fatal(`file_handler 不再注册 POST /:id/files/open：目录弹层那个按钮会 404，且点了毫无反应`)
	}

	// ② 后端收紧：绝对路径 + 危险目录拒绝 + 缓存失效 + 持久化，四格各一句。
	sw := goFuncBody(t, gosrc, "func (h *FileHandler) workspaceWorkdirSwitch(c *services.Ctx) error {")
	for _, want := range []string{
		`filepath.IsAbs(raw)`,
		"common.IsForbiddenWorkingDir(raw)",
		"h.owner.workers.Update(w)",
		"h.owner.InvalidateWorkerCache(w.ID)",
	} {
		if !strings.Contains(sw, want) {
			t.Fatalf("workspaceWorkdirSwitch 缺 %q：切目录会退化成「相对路径悄悄落到服务进程 cwd」或不落库/不失效缓存", want)
		}
	}
	// 闸门顺序：rejectWhileBusy 必须早于 MkdirAll。写成 MkdirAll 在前时，忙时被拒的那一次
	// 仍然在磁盘上留了一个空目录 —— 测试用例钉的是结果，这一格钉的是源码顺序。
	iBusy := strings.Index(sw, "h.rejectWhileBusy(w.ID)")
	iMkdir := strings.Index(sw, "os.MkdirAll(dir")
	if iBusy < 0 || iMkdir < 0 || iBusy > iMkdir {
		t.Fatalf("忙闸门（%d）没有排在建目录（%d）之前：被拒的切换仍会建出目录", iBusy, iMkdir)
	}
	// 数量也要钉死：位置判据只看**第一次**出现。有人在后面又补一道闸门时，第一处仍然排在
	// MkdirAll 之前、顺序格照样绿，而磁盘动作已经发生了一半 —— 「恰好一处」才是那条不变量。
	if n := strings.Count(sw, "h.rejectWhileBusy(w.ID)"); n != 1 {
		t.Fatalf("忙闸门出现 %d 次（应恰为 1）：多一处会让上面的位置判据失去意义", n)
	}

	// ③ 忙时前端禁用，且不挂 click —— 与分支行同一条口径：禁用只是体验，409 才是判据。
	dir := jsFn(t, app, "function renderBranchDir(pop) {")
	if !strings.Contains(dir, "if (S.busy) {") || !strings.Contains(dir, "bp-dir-off") {
		t.Fatal("renderBranchDir 失去忙时禁用：跑任务时点「切换到其他目录」只得到一句 409")
	}
	if strings.Index(dir, "if (S.busy) {") > strings.Index(dir, "requestWorkdirSwitch") {
		t.Fatal("忙检查排到了挂 click 之后：跑任务时照样发出切换请求")
	}
	if n := strings.Count(dir, "bp-dir-off"); n != 1 {
		t.Fatalf("禁用类在 renderBranchDir 里出现 %d 次（应恰为 1）：两分支都挂类名的话按钮永远是灰的", n)
	}

	// ④ 成功后的三处收口 + 复位浏览位置；起点要传当前目录（选完回来还在原地附近）。
	switchJS := jsFn(t, app, "function requestWorkdirSwitch() {")
	for _, want := range []string{
		"if (branchPopBusy || !S.worker) return;",
		"DirPicker.open((wsChipInfo && wsChipInfo.dir) || ''",
		"DirPicker.close();",
		"S.fileDir = '.';",
		"closeBranchPop();",
		"loadWorkspaceChips();",
		"loadFiles('.')",
		"branchPopErr = (e && e.message)",
	} {
		if !strings.Contains(switchJS, want) {
			t.Fatalf("requestWorkdirSwitch 缺 %q：切完目录芯片/文件面板不跟着走，或错误被吞掉", want)
		}
	}
	if !strings.Contains(jsFn(t, app, "function openWorkspaceDir() {"), "if (branchPopBusy || !S.worker) return;") {
		t.Fatal("openWorkspaceDir 失去在飞/未选员工守卫：连点会 spawn 一串 explorer 进程")
	}

	// ⑤ 类名→样式的接线要显式钉：判死 CSS 的语料含本包 *.go，本围栏写下的 "bp-dir-off"
	//   字面量自己就算一个「生产者」，不显式钉的话 JS 退回不禁用态时这条链照样绿。
	if r := cssRule(t, ".bp-dir-off"); !strings.Contains(r, "cursor: default") {
		t.Fatal(".bp-dir-off 没有 cursor: default：忙时禁用的切换按钮看着仍可点")
	}
	if r := cssRule(t, ".bp-dir-btn"); !strings.Contains(r, "cursor: pointer") {
		t.Fatal(".bp-dir-btn 没有 cursor: pointer：目录弹层里两个动作看着像两行文本")
	}
	// 路径行有落点即可（cssRule 取不到就 Fatal，不再重复判返回值）。
	cssRule(t, ".bp-dir-path")}
