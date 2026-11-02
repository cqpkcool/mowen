package web

// 能力自检第四页签「工具调用」的静态围栏。
//
// 命题（用户 2026-10-29 选定项逐字）：「在 #capabilityTestModal 里加一个「工具调用」页签：
// 选模型配置 + 勾几枚工具 → 真发一轮 → 显示 finish_reason、模型给的 tool_calls、本仓执行结果，
// 以及「声明了 tool_calls 却没给可执行调用」那条提醒有没有触发」。
//
// 为什么要有这条静态围栏：这一族坏的方式全是**静默**的，且每一条都能想见先例——
//   - 第四页签只加按钮不加窗体：点下去右边还是上一页的工具详情，页面照开、不报错。
//   - 三张窗体各判各的显隐（switchCapabilityTab 与 renderCapabilityList 各写一遍 tab==='call'）：
//     两处一旦分叉，就出现「进页签左边列对了、右边还是空态」，而没有人红。
//   - 左列点击仍走 selectCapabilityTool：点一下跳出参数卡、把固定窗体顶掉，勾选永远攒不起来。
//   - 前端自己重算那条提醒（比 finish_reason === 'tool_calls'）：与主循环 dropped==0 那道闸
//     只差一条分支，页面就会在「调用全残缺」这一形上直说「会补提醒」，而主循环根本不会补。
//   - 请求键名改一个字（toolNames → names）：后端只回一句「至少勾选一枚工具」，看着像用户没勾。
//   - 工作目录另起一套：工具在这一页跑在全局工作区、在 agent 里跑在 worker 目录，两处结果对不上。
// 这些都是「跑一遍看运气」抓不住的，所以逐条读盘钉死；行为那半由 e2e/run_cap_tool_call.sh 量
// （勾选→出站→回包→执行顺序→三种提醒形态，31 格）。
//
// 判据一律在**剥掉注释**的源码上跑：本族头注释里逐字写着 finish_reason、parallel_tool_calls、
// nudged 等词（那是说明，不是代码），不剥就是注释替代码说话——与 static_ocr_preview_fence_test.go 同一条理由。

import (
	"os"
	"strings"
	"testing"
)

const (
	// capCallHTMLFile 第四页签的 markup 分片（弹窗主体都在这片）。
	// 2026-11-02：自检面板的 HTML 从 03 拆成独立分片 01e，这里跟着改；读 03 会让整本
	// 断言全部 Index=-1（此前 -run 'ToolCallTab' 压根匹配不到本文件的 TestCapCall*，
	// 所以这批漂移一直是静默的）。
	capCallHTMLFile = "static/split/index.html/01e-capability-selftest-modal"
	// capCallJSFile 第四页签那一族自己的分片（用户口径：新代码不许再往 900+ 行的 13 里塞）。
	capCallJSFile = "static/split/app.js/13e-cap-tool-call.js"
	// capCallHostJSFile 宿主分片：页签切换、列表点击、行渲染三处钩子住在这里。
	capCallHostJSFile = "static/split/app.js/13-capability-selftest.js"
	// capCallCSSFile 勾选框与列宽改写的样式分片。
	capCallCSSFile = "static/split/style.css/23-capability-selftest.css"
	// capCallRoute 本轮唯一新增的接口：两条命令行与两处装配都按这个字面串对齐。
	capCallRoute = "/api/tools/call-protocol"
	// capCallHandlerFile 后端实现（相对 internal/web）。
	capCallHandlerFile = "handler/tool_call_probe_handler.go"
	// capCallFactoryFile 装配点：路由必须从工厂挂上来，且工作目录取自与 /api/tools/execute 同一份解析。
	capCallFactoryFile = "factory.go"
)

// capCallRead 读一份静态资源（路径相对 internal/web），读不到直接 Fatalf：
// 改名/挪目录时这条围栏必须炸，而不是静默返回空串让后面每条 Contains 都「通过」。
func capCallRead(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(rel)
	if err != nil {
		t.Fatalf("读不到 %s：%v（改名或挪分片需同步本围栏）", rel, err)
	}
	return string(b)
}

// capCallCode 剥掉注释后的 JS 源码。直接复用 13d 围栏那只状态机（认字符串、保行数），
// 不另抄一份：两份剥离器一旦分叉，就会出现「一边剥了注释一边没剥」的假红/假绿。
func capCallCode(t *testing.T, rel string) string {
	t.Helper()
	return ocrJSCode(capCallRead(t, rel))
}

// TestCapCallTabMarkup 第四页签的按钮与窗体都得在，且窗体住在 #capabilityTestModal **内部**、默认收起。
// 挂在 body 上会绕过弹窗那套层序（9999 档），关窗时也不会跟着收。
func TestCapCallTabMarkup(t *testing.T) {
	html := capCallRead(t, capCallHTMLFile)

	if !strings.Contains(html, `data-cattab="call"`) {
		t.Fatal("缺第四枚页签按钮 data-cattab=\"call\"（用户口径：在能力自检弹窗里加一个「工具调用」页签）")
	}
	panel := strings.Index(html, `id="ctCallPanel"`)
	if panel < 0 {
		t.Fatal("缺结果窗体 #ctCallPanel：只加按钮不加窗体，点下去右边还是上一页的工具详情")
	}
	host := strings.Index(html, `id="capabilityTestModal"`)
	if host < 0 || panel < host {
		t.Fatalf("窗体 #ctCallPanel 必须住在 #capabilityTestModal 内部（host=%d panel=%d）", host, panel)
	}
	if next := strings.Index(html[host:], `<div class="fullscreen-modal"`); next > 0 {
		if tail := host + next; panel > tail {
			t.Fatalf("窗体 #ctCallPanel 落在了下一张全屏弹窗里（panel=%d 下一张起于 %d）", panel, tail)
		}
	}
	// 默认收起：三张窗体互斥靠 hidden 表达，不留「先显形再藏」的一帧。
	if !strings.Contains(html, `class="ct-detail" id="ctCallPanel" hidden`) {
		t.Fatal("窗体 #ctCallPanel 必须默认 hidden（与 #ctDetail 同一套互斥）")
	}
	// 一路要用到的控件：少一枚就不是「选模型 + 勾工具 + 真发一轮 + 看现场」。
	for _, id := range []string{
		"ctCallModel", "ctCallPrompt", "ctCallRun", "ctCallPicks",
		"ctCallResult", "ctCallBody", "ctCallMeta", "ctCallCopy",
	} {
		if !strings.Contains(html, `id="`+id+`"`) {
			t.Fatalf("窗体缺 #%s", id)
		}
	}
}

// TestCapCallTabSwitchSingleSource 三张窗体的显隐只在 switchCapabilityTab 里判一次。
// 判据：那个函数体里同时出现 tab==='call'、#ctCallPanel、#ctEmpty 与 #ctDetail 四样。
func TestCapCallTabSwitchSingleSource(t *testing.T) {
	body := ocrFuncBody(t, capCallCode(t, capCallHostJSFile), "function switchCapabilityTab(")
	for _, want := range []string{"'call'", "#ctCallPanel", "#ctEmpty", "#ctDetail"} {
		if !strings.Contains(body, want) {
			t.Fatalf("switchCapabilityTab 里没同时管三种窗体（缺 %s）：两处各判一遍的结局是「左边列对了、右边还是空态」", want)
		}
	}
	if !strings.Contains(body, "enterCapToolCallTab(") {
		t.Fatal("切进第四页签时要通知 13e 那一族（填提示词、拉模型清单），否则窗体是空的")
	}
}

// TestCapCallListClickPicks 左列在第四页签里点一下是勾选/取消，不是「点开去测试」。
// 判据：列表点击那一支里有 currentCapTab === 'call' 且紧跟 toggle 调用并 return（不许再落到 selectCapabilityTool）。
func TestCapCallListClickPicks(t *testing.T) {
	code := capCallCode(t, capCallHostJSFile)
	body := ocrFuncBody(t, code, "function initCapabilityTestModal(")
	i := strings.Index(body, "currentCapTab === 'call'")
	if i < 0 {
		t.Fatal("列表点击没有按页签分流：第四页签里点一行会跳出参数卡，勾选攒不起来")
	}
	branch := body[i:]
	if end := strings.Index(branch, "return"); end < 0 || !strings.Contains(branch[:end], "toggleCapToolCallPick(") {
		t.Fatal("第四页签那一支必须调 toggleCapToolCallPick 并 return，不许继续走 selectCapabilityTool")
	}
}

// TestCapCallPickRowsRendered 勾选形态只由 pick 决定，且勾选集是一张扁平表（工具名 → true）。
// 改名/换结构时这里先红，免得「勾了三枚、只发两枚」这种静默差。
func TestCapCallPickRowsRendered(t *testing.T) {
	code := capCallCode(t, capCallHostJSFile)
	list := ocrFuncBody(t, code, "function renderCapabilityList(")
	if !strings.Contains(list, "pick ? capTools.slice()") {
		t.Fatal("第四页签的列表要列全部工具（技能与 MCP 也是发给模型的工具），不能按 capArgsPageOf 过滤")
	}
	if !strings.Contains(list, "classList.toggle('ct-list-pick'") {
		t.Fatal("列表没切进勾选形态：CSS 的列宽改写挂在 #ctList.ct-list-pick 上")
	}
	group := ocrFuncBody(t, code, "function buildCapTestGroup(")
	if !strings.Contains(group, `class="ct-li-check"`) || !strings.Contains(group, "capToolCallPicked[") {
		t.Fatal("工具行没有按 pick 画勾选框 / 没读勾选集")
	}
}

// TestCapCallVerdictsReadFromBackend 那条提醒的结论只读回包（nudged/announced/droppedCorrupt），
// 前端不许自己比 finish_reason 重算一遍：主循环是「先摘残缺、再判自报、dropped==0 才补」三步，
// 少一步就会在「调用全残缺」这一形上直说「会补提醒」而主循环根本不补。
func TestCapCallVerdictsReadFromBackend(t *testing.T) {
	code := capCallCode(t, capCallJSFile)
	for _, want := range []string{"d.nudged", "d.announced", "d.droppedCorrupt"} {
		if !strings.Contains(code, want) {
			t.Fatalf("提醒结论没读回包的 %s：页面不能自己算那三步", want)
		}
	}
	for _, banned := range []string{"finishReason === 'tool_calls'", `finishReason === "tool_calls"`} {
		if strings.Contains(code, banned) {
			t.Fatalf("第四页签在重算提醒判据（%s）：唯一出处是后端 ToolCallProbeHandler", banned)
		}
	}
}

// TestCapCallShowsAllEvidence 结果区必须同时摊出用户点名的那四样：
// finish_reason、模型给的 tool_calls、本仓执行结果、提醒有没有触发；外加出站串行声明的读数。
func TestCapCallShowsAllEvidence(t *testing.T) {
	code := capCallCode(t, capCallJSFile)
	for _, want := range []string{
		"'finish_reason：'",
		"'【模型给的 tool_calls】'",
		"'【本仓执行结果】'",
		"'「声明了 tool_calls 却没给可执行调用」提醒：'",
		"d.declaredSerial",
	} {
		if !strings.Contains(code, want) {
			t.Fatalf("结果区缺 %s（用户点名要看的那几样）", want)
		}
	}
}

// TestCapCallRequestShapeMatchesHandler 请求键名与路由两条边各写一份字面串，必须逐字对上。
// 键名改一个字后端只回「至少勾选一枚工具」，看着像用户没勾——这是本族最容易静默的一处。
func TestCapCallRequestShapeMatchesHandler(t *testing.T) {
	js := capCallCode(t, capCallJSFile)
	if !strings.Contains(js, "'"+capCallRoute+"'") {
		t.Fatalf("前端没有打到 %s", capCallRoute)
	}
	h := capCallRead(t, capCallHandlerFile)
	if !strings.Contains(h, `r.Post("`+capCallRoute+`"`) {
		t.Fatalf("后端没有挂 %s", capCallRoute)
	}
	for _, key := range []string{"modelId", "toolNames", "prompt", "workerId"} {
		if !strings.Contains(js, key+":") {
			t.Fatalf("前端请求体缺键 %s", key)
		}
		if !strings.Contains(h, `"`+key+`"`) {
			t.Fatalf("后端没有读 %s", key)
		}
	}
	// 工作目录必须取出与 /api/tools/execute 同一份解析，否则这一页的执行现场不反映 agent 里会发生什么。
	f := capCallRead(t, capCallFactoryFile)
	if !strings.Contains(f, "NewToolCallProbeHandler(") {
		t.Fatal("工厂没有装配 ToolCallProbeHandler（路由不会挂上去）")
	}
	if !strings.Contains(f, "resolveToolExecuteWorkdir(config, workers, workerID)") {
		t.Fatal("第四页签的工作目录必须复用 resolveToolExecuteWorkdir（与 /api/tools/execute 同源）")
	}
	// 模型来源：值表那条或全局默认，两处都在后端；前端不许自己读 config.properties。
	if strings.Contains(js, "GetGlobalDefault") || strings.Contains(js, "config.properties") {
		t.Fatal("前端不许自己解析模型来源：值表与全局默认的解释权在后端")
	}
}

// TestCapCallPickCSS 勾选框的样式必须在：没有列宽改写，勾选框会挤掉名字列（三列 grid 变两列）。
func TestCapCallPickCSS(t *testing.T) {
	css := capCallRead(t, capCallCSSFile)
	for _, want := range []string{
		".ct-list.ct-list-pick .ct-list-item",
		"grid-template-areas: \"check name ro\" \"check desc desc\"",
		".ct-li-check",
		".ct-list-item.ct-li-picked .ct-li-check",
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("样式分片缺 %s", want)
		}
	}
}
