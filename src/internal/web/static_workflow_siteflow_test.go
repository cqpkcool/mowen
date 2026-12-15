package web

import (
	"strings"
	"testing"
)

// 第 18 轮那三件界面事（新建先问类型 → 基本信息窗 → 右击生成工作流）的前端那一半判据。
//
// 为什么要在 Go 侧钉前端：这一条链的三个出口都在浏览器里——路由名、响应键名、画布形状，
// 任何一处与后端漂开都是「点了没反应」这种查不出来的坏法。这里只钉形状（不钉像素），
// 并且每条都写明它挡的是哪一种退化。

const (
	wfSiteFlowShard = "static/split/app.js/16j-workflow-siteflow.js"
	wfCanvasShard2  = "static/split/app.js/16f-workflow.js"
	wfTreeShard     = "static/split/app.js/16k-workflow-tree.js"
	wfCanvasCSS     = "static/split/style.css/06-canvas-committee-reviewer.css"
	wfFlowCSS       = "static/split/style.css/23-workflow.css"
)

// countNeedle 数一个针脚出现几次（代码与注释一起数：这片文件的注释是说人话的中文，
// 不会恰好把带引号的代码形状再写一遍，写了也算它被引用）。
func countNeedle(t *testing.T, src, needle string, want int) {
	t.Helper()
	if n := strings.Count(src, needle); n != want {
		t.Fatalf("针脚 %q 应恰好 %d 处，实得 %d 处", needle, want, n)
	}
}

// TestSiteFlow_BootFormCreatesExactlyTwoNodes 「新建工作流」落库的那张出厂画布必须只有两枚实体节点
// （简历 → 招聘源）且恰好一条连线。退化成「铺一堆投递步骤」就是回到用户已经否掉的那张画布。
// （画布结构在 16k 的 wfSeedCanvasGraph：批次 11 之前它由内联新建直接铺在右栏，现在由窗里那枚「新建」
//  随 POST 一起落库——见用户 2026-11-04 裁定「新建不弹窗」已于 2026-11-06 翻案为「弹一扇窗录基础数据」。）
func TestSiteFlow_BootFormCreatesExactlyTwoNodes(t *testing.T) {
	src := readSplitShard(t, wfTreeShard)
	countNeedle(t, src, "type: 'wf_resume'", 1)
	countNeedle(t, src, "type: 'wf_source'", 1)
	countNeedle(t, src, "edges: [{ id: 'e1', from: 'n_resume', to: 'n_source' }]", 1)
	// 节点 id 与后端出厂画布同一套语义名：FlowInputFromNode 按类型取，界面按 id 存角标读数。
	countNeedle(t, src, "id: 'n_resume'", 1)
	countNeedle(t, src, "id: 'n_source'", 1)
}

// TestSiteFlow_RoutesMatchRouteTable 前端拼的三条站点工作流路由必须逐字住在路由表里。
// 这是「点了没反应」的第一号坏法：JS 里改了路径而 Go 侧没改，页面只会拿到 404。
func TestSiteFlow_RoutesMatchRouteTable(t *testing.T) {
	src := readSplitShard(t, wfSiteFlowShard)
	want := [][2]string{
		{"'POST', '/api/ai/workflows/' + wfEdit.id + '/nodes/' + nid + '/generate'", "/api/ai/workflows/:id/nodes/:nid/generate"},
		{"'GET', '/api/ai/workflows/' + wfId + '/site-flows'", "/api/ai/workflows/:id/site-flows"},
		{"'GET', '/api/ai/workflows/' + wfId + '/nodes/' + nid + '/site-flow'", "/api/ai/workflows/:id/nodes/:nid/site-flow"},
	}
	for _, pair := range want {
		js, pattern := pair[0], pair[1]
		if !strings.Contains(src, js) {
			t.Fatalf("前端没按这个形状拼路由（%s）：整条链会在 404 上静默", js)
		}
		found := false
		for _, d := range RouteTable {
			if d.Pattern == pattern {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("路由表里没有 %s：前端那句拼得再对也是 404", pattern)
		}
	}
	// 列表与详情两条读法都只有一个形状，别在别处另抄一份 URL 拼接。
	countNeedle(t, src, "/site-flows'", 1)
	countNeedle(t, src, "/site-flow'", 2)
}

// TestSiteFlow_ResponseKeysAreTheHandlerShape 前端读的键名必须就是 siteFlowJSON / 列表信封回的那些。
// 键名漂开的坏法是「角标永远显未生成」——它在界面上与真的没生成长得一模一样。
func TestSiteFlow_ResponseKeysAreTheHandlerShape(t *testing.T) {
	src := readSplitShard(t, wfSiteFlowShard)
	for _, k := range []string{"d.siteFlows", "f.stepCount", "f.status", "f.cause", "f.nodeId", "d.found", "f.driftCause", "d.driftCause", "f.stepsCause"} {
		if !strings.Contains(src, k) {
			t.Fatalf("前端没读 %s：这个键是后端回包里的形状，读不到就会把「有」显成「没有」", k)
		}
	}
	// found:false 那一条是「确实没生成」，与「读不出来」两条话术不许混（口径②）。
	countNeedle(t, src, "f.found === false", 1)
	countNeedle(t, src, "d.found === false", 1)
	if !strings.Contains(src, "这不是「还没生成」，是现在读不出来") {
		t.Fatal("整表读不出来时那句归因没了：用户会把「读不到」读成「还没生成」")
	}
}

// TestSiteFlow_DriftBadgeIsADistinctKind 第 22 轮 N-9c：指向核对不过的那一行必须换一档显示。
//
// 库里那一行 status 照旧是 ready，界面上却不能再报「已验证 N 步 / 回放成功 M 次」——
// 那是这一族唯一看不见的坏法（执行体同一趟会拒跑，用户却看着绿灯等投递）。
// 这里钉的是形状 + 可达顺序：四把出口都得先看那一格，再看 status。
func TestSiteFlow_DriftBadgeIsADistinctKind(t *testing.T) {
	src := readSplitShard(t, wfSiteFlowShard)
	css := readSplitShard(t, wfFlowCSS)
	countNeedle(t, src, "if (f.driftCause) return 'stale';", 1)
	countNeedle(t, src, "if (f.driftCause) return '指向待核对';", 1)
	countNeedle(t, src, "if (f && f.driftCause) return '重新生成工作流（'", 1)
	if !strings.Contains(src, "if (f.driftCause) return f.driftCause + '（这一轮这一枚一步都不会回放）';") {
		t.Fatal("角标悬浮句没了：鼠标停上去读不出到底哪一格改了，只看见一句「待核对」")
	}
	if !strings.Contains(src, "if (f.driftCause) return f.driftCause + '——这一轮这一枚一步都不会回放") {
		t.Fatal("属性弹窗那行不再点名指向已改：它会照旧显「已验证 N 步，回放成功 M 次」")
	}
	// 可达顺序：drift 那几条必须排在 status==='ready' 那几条之前，否则那一支先命中、这里全白写。
	for _, pair := range [][2]string{
		{"if (f.driftCause) return 'stale';", "if (f.status === 'ready') return 'ok';"},
		{"if (f.driftCause) return '指向待核对';", "if (f.status === 'ready') return '已验证 '"},
		{"if (f.driftCause) return f.driftCause + '——", "return '已验证 ' + f.stepCount + ' 步，回放成功"},
	} {
		a, b := strings.Index(src, pair[0]), strings.Index(src, pair[1])
		if a < 0 || b < 0 {
			t.Fatalf("围栏针脚自己失效了（%d, %d）：%q / %q", a, b, pair[0], pair[1])
		}
		if a > b {
			t.Fatalf("%q 排在 %q 之后：ready 那一支先命中，指向核对就成了装饰品", pair[0], pair[1])
		}
	}
	// 步骤表那张窗也要带出来（用户在那里核对的是序列本身）。
	countNeedle(t, src, "d.driftCause ? ('<div class=\"wf-flow-line stale\">", 1)
	countNeedle(t, src, "esc(d.driftCause)", 1)
	// 一档新形状必须有 CSS：缺规则时它继承 .wf-flow-badge 的灰底，与「未生成」同形。
	for _, sel := range []string{".wf-flow-badge.stale", ".wf-flow-line.stale"} {
		if !strings.Contains(css, sel) {
			t.Fatalf("%s 里没有 %s：那一档没有形状，等于和「未生成」一个颜色", wfFlowCSS, sel)
		}
	}
	if strings.Contains(css, ".wf-flow-badge.stale { color: var(--success)") {
		t.Fatal("stale 不许显成绿色：那与「已验证」同形")
	}
	// 整条规则逐字钉住：配色之外它还有那条虚线边，删掉一半就等于和 busy 的实线橙分不开。
	countNeedle(t, css, ".wf-flow-badge.stale { color: var(--cv-info, var(--text-dim)); "+
		"border-color: var(--cv-info, var(--text-dim)); border-style: dashed; }", 1)
	countNeedle(t, css, ".wf-flow-line.stale { color: var(--cv-info, var(--text-dim)); font-weight: 600; }", 1)
}

// TestSiteFlow_NodeMetaUsesExistingCardClasses 两枚新节点只能借 style.css/06 里已有的卡片类。
// 自己发明一个 rf 名不会报错，只会让 --nc 失效、图标变透明——那是最难看出来的一种坏法。
func TestSiteFlow_NodeMetaUsesExistingCardClasses(t *testing.T) {
	src := readSplitShard(t, wfSiteFlowShard)
	css := readSplitShard(t, wfCanvasCSS)
	countNeedle(t, src, "WF_NODE_META.wf_resume", 1)
	countNeedle(t, src, "WF_NODE_META.wf_source", 1)
	for _, rf := range []string{"word-template", "e2e"} {
		if !strings.Contains(src, "rf: '"+rf+"'") {
			t.Fatalf("简历 / 招聘源没再借 %s 那套卡片类", rf)
		}
		if !strings.Contains(css, ".rf-"+rf) {
			t.Fatalf("style.css/06 里没有 .rf-%s：这个 rf 名是自造的，图标会画成透明", rf)
		}
	}
}

// TestSiteFlow_ResumeNodeStoresReferenceOnly 简历那一格只许存 candidateId 引用。
// 存第二份正文 / 路径就等于再造一次 P-5：档案页改了，画布上那份还留着旧的。
// （新建画布那枚节点在 16k 的 wfSeedCanvasGraph；窗里保存之后只回写 candidateId，见 16h 的 wfResumeNodePoint。）
func TestSiteFlow_ResumeNodeStoresReferenceOnly(t *testing.T) {
	src := readSplitShard(t, wfTreeShard)
	countNeedle(t, src, "config: { candidateId: '' }", 1)
	for _, bad := range []string{"candidateText", "resumeText:", "resumePath:"} {
		if strings.Contains(src, bad) {
			t.Fatalf("简历那格里出现了 %q：档案的真相只有 /candidate 那一条路由，画布只存引用", bad)
		}
	}
}

// TestSiteFlow_SaveGateAllowsSourceOnlyCanvas 保存校验要放行「没有开始节点」的那张投递画布，
// 同时不许把别的画布一起放进来的：闸门挂在「没有开始节点 且 画布上有招聘源」这一条判据上。
func TestSiteFlow_SaveGateAllowsSourceOnlyCanvas(t *testing.T) {
	src := readSplitShard(t, wfCanvasShard2)
	countNeedle(t, src, "var sourceOnly = starts === 0 && wfEdit.nodes.some(function (n) { return n.type === 'wf_source'; });", 1)
	countNeedle(t, src, "if (starts !== 1 && !sourceOnly)", 1)
	// 可达性那条判据只在有开始节点时成立，整段被 sourceOnly 兜住才算对。
	countNeedle(t, src, "if (!sourceOnly) {", 1)
	countNeedle(t, src, "var seen = wfReachable();", 1)
}

// TestSiteFlow_OneContextMenuImplementation 右键菜单只能有一处实现（共用的 mowenCtxOpen）。
// 那套东西的承重部分是「什么时候收起」四条腿，自己另起一份就会先在那一条上漂开。
func TestSiteFlow_OneContextMenuImplementation(t *testing.T) {
	src := readSplitShard(t, wfSiteFlowShard)
	countNeedle(t, src, "mowenCtxOpen(", 1)
	// 只有这两类节点有条目：其它节点右键没菜单，比显一张空方块好。
	countNeedle(t, src, "if (!items.length) return;", 1)
}

// TestSiteFlow_PollStopsItself 轮询必须自己收，且每一条出口都收：新起一枚之前、切到别的工作流、
// 等满十分钟、状态离开 generating、读数断了——五处一处不能少，重开工作流时还要整表清场。
// 留着任何一条不出手的出口，那一格角标就永久挂在「生成中」，既不是「未生成」也不是「失败」。
//
// 第 30 轮（N-14）把句柄从全局一枚改成「每枚节点一格」，那句柄与帮手的形状（表怎么声明、两枚
// helper 各定义一次、收完删键、旧全局名绝迹）归 `internal/workflow/siteflow_poll_fence_test.go`
// 那四条钉。这一条只数「收口的条数」与「收回来的那句点名」，两边判据不重叠：
// 上一版正是重叠了——它拿着旧的 `clearInterval(wfFlowTimer)` 数到 6，第 30 轮改了实现没改它，
// 于是一路红到第 32 跑整包才照出来（见文档 §27）。
func TestSiteFlow_PollStopsItself(t *testing.T) {
	src := readSplitShard(t, wfSiteFlowShard)
	if !strings.Contains(src, "if (!wfEdit || wfEdit.id !== wfId)") {
		t.Fatal("切工作流没停旧轮询：上一份的读数会画到当前这张画布上")
	}
	// 五处逐节点收口：新轮询前先清旧的、切走或关掉、等满十分钟、状态落定、读数断了。
	countNeedle(t, src, "wfPollStop(nid);", 5)
	// 清场那一处：重开一条工作流时把所有在跑的轮询一次收掉（形状归 workflow 那族，条数归这里）。
	countNeedle(t, src, "wfPollStopAll();", 1)
	if !strings.Contains(src, "生成还没结束（等了十分钟") {
		t.Fatal("轮询到头没句点名：用户只会看见角标一直挂着「生成中」")
	}
	// 重开一条工作流要先清干净，否则旧读数与新读数混在一张画布上（顶部那枚 var 声明不算）。
	countNeedle(t, src, "\n    wfSiteFlows = {};", 1)
}

// TestSiteFlow_BootFormDoesNotWipeCandidateLineage 落档案时必须带着盘上那份的
// id / created_at / status / resume_path / resume_text 五个来历：少一个就是一次「新建」把已有档案抹薄。
// （第 18 轮那两处入口——基本信息窗一枚上传钮 + 简历节点窗里再一枚——已整族拆除，来历现在只由 16h 的
//  wfCandIdentity 一处交出，所以判据的宿主也从 16j 搬回 16h。）
func TestSiteFlow_BootFormDoesNotWipeCandidateLineage(t *testing.T) {
	src := jsStripLineComments(readSplitShard(t, wfResumeJS))
	ident := wfShardWindow(t, src, "function wfCandIdentity", "wfCandIdentity")
	for _, k := range []string{
		"id: wfCandMeta.id,",
		"created_at: wfCandMeta.createdAt,",
		"status: wfCandMeta.status || 'active',",
		"resume_path: wfCandMeta.resumePath,",
		"resume_text: wfCandMeta.resumeText",
	} {
		if !strings.Contains(ident, k) {
			t.Fatalf("来历那几格里没带 %s：这是把盘上档案的来历抹掉的一种写法", k)
		}
	}
	// 唯一的写出口必须过这一处；少这一次转接，PUT 交出去的就没有来历。
	outlet := wfShardWindow(t, src, "function wfResumeBody", "wfResumeBody")
	countNeedle(t, outlet, "var body = wfCandIdentity();", 1)
	// 16j 那扇窗里不许再长出第二条 PUT：两把入口、两种落盘写法（一把带来历、一把靠继承）正是这一轮拆掉的东西。
	site := jsStripLineComments(readSplitShard(t, wfSiteFlowShard))
	countNeedle(t, site, "api('PUT', '/api/ai/workflows/candidate'", 0)
	countNeedle(t, site, "wfBootPutCandidate", 0)
}

// TestSiteFlow_TriggerPolicyReachableFromSourceNode 「自动投递简历」那张画布没有开始节点
// （只有简历 + 招聘源两枚），但基本信息窗给它交的是 trigger=auto / intervalSec=3600——
// 后台每小时真的自己去站点投一份。这一条挡两种退化：
//   - 那三格只留给开始节点：自动投递在界面上既看不见也改不了；
//   - 只换渲染处、没换接监听处：画出一个空框，用户敲进去的值不落进 wfEdit，保存时交的还是旧值。
func TestSiteFlow_TriggerPolicyReachableFromSourceNode(t *testing.T) {
	src := readSplitShard(t, wfCanvasShard2)
	countNeedle(t, src, "function wfCarriesTriggerPolicy(node) {", 1)
	countNeedle(t, src, "node.type === 'wf_start' || node.type === 'wf_source'", 1)
	// 渲染处与接监听处各一处，合起来恰好两处；旧的单节点条件一处都不许留。
	countNeedle(t, src, "if (wfCarriesTriggerPolicy(node)) {", 2)
	countNeedle(t, src, "if (node.type === 'wf_start') {", 0)
	// 三格还是那三格，且改的是工作流级字段（不是这枚节点的 config）——触发策略本来就是一条工作流一份。
	countNeedle(t, src, `id="wfTrigSel"`, 1)
	countNeedle(t, src, `id="wfCron"`, 1)
	countNeedle(t, src, `id="wfIntervalSec"`, 1)
	if !strings.Contains(src, "wfEdit.trigger = sel.value") {
		t.Fatalf("触发方式那格没写回 wfEdit.trigger：界面上切了手动，保存交的还是 auto")
	}
	render := strings.Index(src, "if (wfCarriesTriggerPolicy(node)) {\n      var auto")
	bind := strings.Index(src, "if (wfCarriesTriggerPolicy(node)) {\n      var sel")
	if render < 0 || bind < 0 || render > bind {
		t.Fatalf("渲染处(%d)与接监听处(%d) 的形状或顺序不对：两枚条件必须同时换成同一个判据", render, bind)
	}
}

// TestSiteFlow_RoundCapShowsArchiveNotCanvas 「每轮最多投几家」这道闸门只读档案（见
// workflow/runner_siteflow.go 里那条裁定：画布与档案两边不同值，用户以为设了 5 结果投了 20）。
// 招聘源的属性窗曾经照这个 label 再挂一枚 number 输入框，写进 node.config.limit 而全仓没有任何
// 读者——那是一件装饰品，违反用户裁定「加了旋钮就要真生效」。这一条挡五种退化：
//   - 那枚没人读的输入框被加回来（画布一份、档案一份，用户改的是不动的那份）；
//   - 只画占位行、没接那次现读（窗口永远停在「正在读…」）；
//   - 档案里没填时把缺省 20 说成是档案配的（读数说谎）；
//   - 档案读不出来时不说病因，或反过来说成「按缺省 20 条」（口径②：降级要点名）；
//   - 那句落点指向「投递设置」页签（那一枚 2026-11-05 起就没了，批次 12 回来的三枚只有画布／人工审核／
//     运行记录，指过去就是把人领到一个不存在的地方）。
func TestSiteFlow_RoundCapShowsArchiveNotCanvas(t *testing.T) {
	src := readSplitShard(t, wfSiteFlowShard)
	countNeedle(t, src, "wfNodeLimit", 0)
	countNeedle(t, src, "node.config.limit", 0)
	countNeedle(t, src, `id="wfNodeRoundCap"`, 1)
	countNeedle(t, src, "querySelector('#wfNodeRoundCap')", 2)
	// 那枚「去投递设置页签」的钮不许回来：它指的地方已经不存在了。
	countNeedle(t, src, `id="wfNodeProfileTab"`, 0)
	countNeedle(t, src, "wfSwitchTab", 0)
	// 这个数只有从档案来才算数：preferences.max_per_round 一格，且只在属性窗那段读一次。
	countNeedle(t, src, "c.preferences.max_per_round", 1)
	// 三态读数各一句：有值 / 没配（缺省 20 得说清是谁的缺省）/ 盘上还没档案。
	countNeedle(t, src, "档案里没填，闸门按缺省 20 条", 1)
	countNeedle(t, src, "盘上还没有档案，闸门按缺省 20 条走", 1)
	countNeedle(t, src, "别按缺省 20 条理解", 1)
	// 改它的那一格现在在简历窗的「投到哪为止」那一节：落点要说清是哪扇窗、哪一节。
	countNeedle(t, src, "改它在「简历」节点那扇窗的「投到哪为止」那一节", 1)
	// 真正生效的那一枚在唯一的写出口里，且发的是档案那一族键（不是画布节点的 config）。
	res := jsStripLineComments(readSplitShard(t, wfResumeJS))
	outlet := wfShardWindow(t, res, "function wfResumeBody", "wfResumeBody")
	countNeedle(t, outlet, "max_per_round: candNum('#wfCandMaxRound', report)", 1)
	countNeedle(t, src, "body.preferences.max_per_round = limit", 0)
	bind := strings.Index(src, "function wfNodePopExtraBind")
	capAt := strings.Index(src, "querySelector('#wfNodeRoundCap')")
	if bind < 0 || capAt < 0 || capAt < bind {
		t.Fatalf("现读档案那段没接在属性窗的监听里（bind=%d cap=%d）：只画占位行会得到一句永远在「正在读」的谎话", bind, capAt)
	}
}

// TestSiteFlow_UnreadableRowAndDeadPollAreVisible 第 25 轮 N-12b/N-12c：两种「读不出」都要看得见。
//
// N-12b：库里某一行 steps_json 坏了 → 后端交出 status=ready + 空步骤 + 那一行自己的病因。
// 前端若只看 status，角标会画绿色的「已验证 0 步」，把一次坏读洗成一份「很短但已验证」的序列。
// N-12c：轮询超时 / 读数断了 / 那一行没了 → 缓存里上一份「已验证 9 步」必须作废；
// 「重新生成」一落库就把好序列覆盖成 0 步，留着旧缓存就是缺了「收回来」的那半句。
func TestSiteFlow_UnreadableRowAndDeadPollAreVisible(t *testing.T) {
	src := readSplitShard(t, wfSiteFlowShard)
	countNeedle(t, src, "if (f.stepsCause) return '步骤读不出来';", 1)
	countNeedle(t, src, "if (f.stepsCause) return 'bad';", 1)
	countNeedle(t, src, "if (f && f.stepsCause) return f.stepsCause + '（这不是「没生成」", 1)
	countNeedle(t, src, "if (f.stepsCause) return f.stepsCause + '——这一轮的步数", 1)
	// 可达顺序：四把出口都要先认坏读，再看 status==='ready'，否则 ready 那一支先命中、全白写。
	for _, pair := range [][2]string{
		{"if (f.stepsCause) return '步骤读不出来';", "if (f.status === 'ready') return '已验证 '"},
		{"if (f.stepsCause) return 'bad';", "if (f.status === 'ready') return 'ok';"},
		{"if (f.stepsCause) return f.stepsCause + '", "return '已验证 ' + f.stepCount + ' 步，回放成功"},
	} {
		a, b := strings.Index(src, pair[0]), strings.Index(src, pair[1])
		if a < 0 || b < 0 {
			t.Fatalf("围栏针脚自己失效了（%d, %d）：%q / %q", a, b, pair[0], pair[1])
		}
		if a > b {
			t.Fatalf("%q 排在 %q 之后：ready 那一支先命中，坏读就被洗成了「已验证」", pair[0], pair[1])
		}
	}
	// 坏读那一档要有颜色：缺规则时它继承 .wf-flow-badge 的灰底，与「未生成」同形。
	css := readSplitShard(t, wfFlowCSS)
	if !strings.Contains(css, ".wf-flow-badge.bad") {
		t.Fatalf("%s 里没有 .wf-flow-badge.bad：那一档没有形状", wfFlowCSS)
	}
	// N-12c 的形状：一格本轮读数 + 三处收口都要清缓存并 repaint。
	countNeedle(t, src, "var wfFlowStale = {};", 1)
	countNeedle(t, src, "\n    wfFlowStale = {};", 1)
	countNeedle(t, src, "b.textContent = st ? '读数断了' : wfFlowBadgeText(f);", 1)
	countNeedle(t, src, "b.title = st || wfFlowBadgeTitle(nid, f);", 1)
	countNeedle(t, src, "delete wfSiteFlows[nid];", 3)
	// 「整表读不出来」那句只在没有本轮坏读时才顶上来，两条话术不许互相盖。
	countNeedle(t, src, "if (wfFlowCause && !f && !st) b.textContent = '读不出来';", 1)
}
