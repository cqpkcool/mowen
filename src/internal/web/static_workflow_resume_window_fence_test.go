package web

// 批次 5（2026-11-05）·「双击节点就在它自己的窗里录入」这一族的前端契约。
//
// 形状的来源是用户那句话：上一批把简历拆成「简历」「投递设置」两枚页签格、又加了「招聘源」格，
// 他判的是「把 tab 页都去了，录入用双击节点来录入对应数据，排版按照截图来排版」。
// 于是这一族现在是：
//   - 简历那一整张表（含投递那几个控制项，同一张表、同一枚保存钮）住在「简历」节点的双击窗里；
//   - 站点四格 + 本轮上限读数 + 公开看板那张表住在「招聘源」节点的双击窗里；
//   - 画布 / 人工审核 / 运行记录三格：批次 5 拆成「画布 + 一条常驻运行带」，2026-11-06 批次 12 用户
//     又裁定「还是做成以前 tab 样式」，于是这三格重新摆成互斥页签，那条常驻带（.wf-runstrip）整族退役。
//     换的只有「三格读数摆不摆成 tab」这一半——录入走双击节点那一半一个字没动。
//
// 为什么只能钉盘上原文：这一片全是嵌进二进制的 JS 与静态标记，Go 侧的接口测试证不到
// 「窗里是不是只有一处能改姓名」「这扇窗开起来有没有现读盘上那一份」。而这三件事正是这一族的风险：
//   - 录入的格长回页签（三枚之外多一枚）＝同一份数据两处入口，窗里那份与格里那份各写各的；
//   - 第二把写出口（wfDeliverBody 那一类）回来了＝一次保存只发一半，另一半被屏上那份盖掉；
//   - 窗里的表不现读盘上那一份＝用户拿上一次那一份当现状，按下保存把旧值盖回去。
//
// 判据钉的是谓词与键名（`host.classList.add('wf-form-open')` 这一眼、`candNum(` 的笔数），
// 不钉整段文案的字节半径：文案改字不该让围栏红，但把闸门拆掉必须红。

import (
	"strings"
	"testing"
)

const (
	wfResumeJS     = "static/split/app.js/16h-workflow-candidate.js"
	wfBoardsJS     = "static/split/app.js/16i-workflow-boards.js"
	wfBoardsSiteJS = "static/split/app.js/16j-workflow-siteflow.js"
	wfResumeHostJS = "static/split/app.js/16f-workflow.js"
	wfResumeBindJS = "static/split/app.js/12-bind.js"
	wfResumeHTML   = "static/split/index.html/01d-workflow-modal"
	wfResumeCSS    = "static/split/style.css/23-workflow.css"
)

// TestStatic_WorkflowEditorHasThreeTabs 编辑区三页签这一族在四处落点（静态标记 / 样式 / 切换逻辑 / 绑定）
// 必须逐处齐，且缺一处、多一处都红。
//
// 2026-11-06 批次 12 用户裁定「画布、人工审核、运行记录还是做成以前 tab 样式」——这一族从「不许回来」
// 换成「必须齐」，判据按**枚数与名字对应**给，不按某枚控件的存在给：
//   - nav 三枚与 pane 三格的名字逐一对得上：nav 里有而 pane 里没有＝按下去两格都不显形，
//     pane 里有而 nav 里没有＝那一格永远看不见（两族都由同一把 wfSwitchTab 切，切不到就是隐形格）；
//   - 页签与格子各恰好三枚：只对名字不数枚数，第四枚读数入口能悄悄长回来（批次 5 砍掉的正是它）；
//   - 那条常驻带 .wf-runstrip 整族退役：样式里一处都不许留（留着既没人认领，它那条 max-height:38vh
//     又正是当年把历史压成一条的手）；
//   - 互斥开关只认这三个名字：多认一个名字就会有两格同时显形，少认一个就是按下去没反应。
//
// 录入那一半没动，这里仍钉它：录入区还是 #wfEdit 的直接孩子、排在三格之后。它要是被挪进某一格里，
// 切页就把它一起藏掉，而 2026-11-05 那条「不要弹出窗体」要的是它始终在流里。
func TestStatic_WorkflowEditorHasThreeTabs(t *testing.T) {
	html := readSplitShard(t, wfResumeHTML)
	js := readSplitShard(t, wfResumeHostJS)
	bind := readSplitShard(t, wfResumeBindJS)
	css := readSplitShard(t, wfResumeCSS)

	// ① 静态标记：nav 一枚、三枚页签与三格的名字逐一对应，缺省显形的只有画布那一组。
	countNeedle(t, html, `<nav class="wf-tabs">`, 1)
	for _, name := range []string{"canvas", "review", "runs"} {
		countNeedle(t, html, `data-wftab="`+name+`"`, 1)
		countNeedle(t, html, `data-wfpane="`+name+`"`, 1)
	}
	// 枚数也得钉：上面那个循环只认「这三个名字各出现一枚」，第四枚页签、第四格都躲得过它，
	// 而「多一处读数入口」正是批次 5 那一刀砍掉的东西，绝不能从这一族里悄悄长回来。
	if got := strings.Count(html, "data-wftab="); got != 3 {
		t.Errorf("静态标记里 data-wftab= 有 %d 枚，应为 3：多一枚就是第四格读数混进了页签条", got)
	}
	if got := strings.Count(html, "data-wfpane="); got != 3 {
		t.Errorf("静态标记里 data-wfpane= 有 %d 枚，应为 3：多一枚就是永远切不到的隐形格", got)
	}
	countNeedle(t, html, `class="wf-tab active"`, 1)
	countNeedle(t, html, `class="wf-pane active"`, 1)
	// 三格各自的落点不能被拆页那一刀带走：审核与运行两格的读数仍在页面上有唯一的 id。
	for _, need := range []string{`id="wfReviews"`, `id="wfReviewBar"`, `id="wfRuns"`,
		`id="wfRefreshRuns"`, `id="wfNodePop"`, `id="wfCanvas"`} {
		if !strings.Contains(html, need) {
			t.Errorf("静态标记里没有 %s：摆页签时把这一处落点一起带走了", need)
		}
	}
	// 顺序：画布那一格 → 三格之后才是录入区（DOM 顺序就是视觉顺序）。
	if wfOrder(html, `data-wfpane="runs"`, `id="wfNodePop"`) < 0 {
		t.Error("录入区不排在三格之后：它八成被挪进了某一格，切页签会连录入区一起藏掉")
	}

	// ② 样式：这一族的档位必须与静态标记同步（不同步的那一族只会留下没人认领的规则）。
	for _, need := range []string{".wf-tabs {", ".wf-tab {", ".wf-tab.active {",
		".wf-pane { display: none;", ".wf-pane.active {", `.wf-pane[data-wfpane="review"]`,
		// 本仓没有全局 [hidden] 兜底：角标自写了 display，就得自己配那一条收起规则，
		// 少了它「没有待处理」会画成一枚带边框的空胶囊而不是消失。
		".wf-tab-badge[hidden] {"} {
		if !strings.Contains(css, need) {
			t.Errorf("样式里没有 %q：页签的形状或互斥档位缺一条，屏上就会出现两格同时显形或钮没有形状", need)
		}
	}
	// 常驻带退役钉的是「选择器那一行」而不是裸名：本片注释里三处提到 .wf-runstrip 说的是它的历史
	// （批次 5 怎么长的、批次 12 为什么退役），数裸名会把注释当成产品形状，第一版就是这么自红的。
	if got := strings.Count(css, "\n.wf-runstrip"); got != 0 {
		t.Errorf("样式里还有 %d 条以 .wf-runstrip 开头的规则：那条常驻带批次 12 已整族退役，留着就是死规则", got)
	}
	if got := strings.Count(css, ".wf-tab-badge {"); got != 1 {
		t.Errorf("角标的档位 %d 处，应为 1", got)
	}

	// ③ 切换逻辑：定义一枚，且只认这三个名字。
	countNeedle(t, js, "function wfSwitchTab(name) {", 1)
	countNeedle(t, js, "if (name !== 'canvas' && name !== 'review' && name !== 'runs') return;", 1)
	// 切进哪一格就现读哪一格：两格吃的都是服务端回包，留着上一份就会与「后台刚跑过一轮」并存。
	countNeedle(t, js, "if (name === 'review') wfLoadReviews();", 1)
	countNeedle(t, js, "if (name === 'runs' && wfEdit && wfEdit.id) wfLoadRuns(wfEdit.id);", 1)
	// 互斥由这两眼 toggle 给：任何一枚改成「只加 active 不摘 active」都会两格同显。
	countNeedle(t, js, "b.classList.toggle('active', b.getAttribute('data-wftab') === name);", 1)
	countNeedle(t, js, "p.classList.toggle('active', p.getAttribute('data-wfpane') === name);", 1)
	// 换一条工作流回画布那一格：不重置的话，点下一条时首屏还是上一条那两格的读数。
	countNeedle(t, js, "wfSwitchTab('canvas');", 1)

	// ④ 绑定：nav 里每一枚都接得到。这一句在 DOM 上找不到目标时是静默的（绑空＝按下去什么都不发生），
	// 所以钉循环本身，而不钉「某枚钮存在」。
	countNeedle(t, bind, "document.querySelectorAll('#modalWorkflow .wf-tab')", 1)
	countNeedle(t, bind, "wfSwitchTab(b.getAttribute('data-wftab'))", 1)

	// 用户 2026-11-05 那句「弹出窗体覆盖在这个区域，不要弹出窗体」钉的就是留在流里：
	// 整片样式里 position:absolute 只许有 7 处（勾选滑块、画布空态、两枚连线层、卡片移除 ×、角标，
	// 加批次 8 那一枚只盖录入区那一格的预览遮罩 .modal.wf-dialog-scoped），多一处必是录入区又脱了流。
	if got := strings.Count(css, "position: absolute"); got != 7 {
		t.Errorf("样式里 position:absolute 有 %d 处，应为 7：第 7 枚的出处是预览遮罩，多出来的一处八成是 .wf-node-pop 改回了浮层窗", got)
	}
	// 那一枚 absolute 必须住在遮罩那一条里，而不是录入区本体：只数总数的话，
	// 「删掉 scoped 那条、把 .wf-node-pop 改成 absolute」这一刀会照样数到 7 处，把整族回退还放过。
	if strings.Contains(wfCssRule(t, css, ".wf-node-pop"), "position: absolute") {
		t.Error(".wf-node-pop 自己用了 absolute：批次 6 那条「录入区必须留在流里」被绕开，预览窗又会变回盖整页的浮层")
	}
	if !strings.Contains(wfCssRule(t, css, ".modal.wf-dialog-scoped"), "position: absolute") {
		t.Error("第 7 枚 absolute 不在预览遮罩那条规则里： scoped 没了档位，窗就只能挂在整片视口上")
	}
	// .wf-edit 那条 position:relative 以前只给浮层窗当定位父级，窗没了它就是死 CSS（评分账会记）。
	if strings.Contains(css, ".wf-edit { position: relative;") {
		t.Error(".wf-edit 又带回 position:relative：它唯一的用处是给那扇 absolute 的窗定位，窗已整族删除")
	}
}

// TestStatic_InputIsHostedInNodeWindows 两枚节点双击之后展开的那一格就是各自的录入处：
// 正文由 16j 按节点类型拼上 16h / 16i 的表单构造器，16f 只管开合那一格并收放画布。
func TestStatic_InputIsHostedInNodeWindows(t *testing.T) {
	site := jsStripLineComments(readSplitShard(t, wfBoardsSiteJS))
	host := jsStripLineComments(readSplitShard(t, wfResumeHostJS))
	resume := jsStripLineComments(readSplitShard(t, wfResumeJS))
	boards := jsStripLineComments(readSplitShard(t, wfBoardsJS))
	css := readSplitShard(t, wfResumeCSS)

	pop := wfShardWindow(t, site, "function wfNodePopExtraHtml", "wfNodePopExtraHtml")
	if !strings.Contains(pop, "return wfResumeFormHtml();") {
		t.Error("简历节点那扇窗没拼 16h 那张表：双击节点进去还是旧的那几格，录入没地方做")
	}
	if !strings.Contains(pop, "wfBoardsFormHtml();") {
		t.Error("招聘源那扇窗没拼 16i 那张看板表：公开看板又回到了「手抄 JSON 再重启进程」")
	}
	// 两扇窗各自接一次监听 + 现读一次盘上那一份（宿主在那两片，这里只验调用点）。
	bind := wfShardWindow(t, site, "function wfNodePopExtraBind", "wfNodePopExtraBind")
	if got := strings.Count(bind, "wfResumeFormOpen();"); got != 1 {
		t.Errorf("简历窗的开窗那一步调用 %d 次，应为 1：0 次＝窗里的钮按不动，2 次＝同一批元素挂两遍监听", got)
	}
	if got := strings.Count(bind, "wfBoardsFormOpen();"); got != 1 {
		t.Errorf("招聘源窗里看板表那一步调用 %d 次，应为 1", got)
	}
	// 两张表各自只有一处画法，别处不许再抄一份表单（抄了就有第二处要改、第二处会漂）。
	if got := strings.Count(resume, "function wfResumeFormHtml"); got != 1 {
		t.Errorf("16h 里 wfResumeFormHtml 的定义 %d 处，应为 1", got)
	}
	if got := strings.Count(boards, "function wfBoardsFormHtml"); got != 1 {
		t.Errorf("16i 里 wfBoardsFormHtml 的定义 %d 处，应为 1", got)
	}
	// 开窗挂类名、关窗摘掉：两头各钉一眼。这一枚类名现在改的是几何（其余格子退场），
	// 少任何一头都会让录入区开在一份「顶上行与画布都还在」的形状里，出口被顶出屏幕。
	if got := strings.Count(host, "var host = $('#wfEdit'); if (host) host.classList.add('wf-form-open');"); got != 1 {
		t.Errorf("开窗时挂 wf-form-open 的那一眼 %d 次，应为 1：少一次就是录入区还是画布下方那一条，关闭钮可能被顶出屏幕", got)
	}
	if got := strings.Count(host, "var host = $('#wfEdit'); if (host) host.classList.remove('wf-form-open');"); got != 1 {
		t.Errorf("关窗时摘 wf-form-open 的那一眼 %d 次，应为 1：忘摘的话画布与顶上行收了就再也还不回来", got)
	}
	if strings.Contains(css, "wf-np-wide") {
		t.Error("样式里还有 wf-np-wide：宽窄两档是那扇浮层窗的画法，内联区吃满编辑区，留着就是没人认领的规则")
	}
	// 整区自己不滚、滚的是正文那一格：标题带与底部那条动作带必须一直够得着。
	if !strings.Contains(css, ".wf-node-pop .wf-np-body { flex: 1 1 auto; min-height: 0; overflow-y: auto; }") {
		t.Error("录入区没有把滚动交给正文那一格：整区一起滚会划到看不见关闭钮")
	}
	// 批次 10（2026-11-06 裁定「录入简历覆盖区域应该到新建工作流打开的整个 panel 上」＋「一切节点展开
	// 都铺满」）：JS 那一眼上面已钉，这里钉它有没有真的改到几何——只挂类名不写规则，实测录入区只有
	// 419px，是编辑面板 860px 的 49%，用户据此否掉了那一版。
	if !strings.Contains(css, ".wf-edit.wf-form-open > :not(.wf-node-pop):not(.wf-save-hint):not(.wf-toolbar) { display: none; }") {
		t.Error("样式里没有那条让其余格子退场的规则：录入区吃不到整块编辑面板，就还是画布下面那一条")
	}
	// 那句提示那一格现在收这一族三写者（画布校验、窗里那一份的回执、执行前缺项），它要是跟着退场，
	// 形状就变成「点了钮，什么也没发生」；批次 13 把「保存这张画布」搬回顶栏以后它也不再需要排序——
	// DOM 次序本身就是视觉次序（提示就在工具栏正下方），而它平时带 hidden，被那条 [hidden] 收成 0 高。
	for _, need := range []string{".wf-save-hint.ok { color: var(--success); }",
		".wf-save-hint.warn { color: var(--warning); }",
		".wf-save-hint.err { color: var(--error); font-weight: 600; }"} {
		if !strings.Contains(css, need) {
			t.Errorf("样式里少了 %s：那一刻的话没有档位，缺省那档落回正文色，报错看着像说明（口径②）", need)
		}
	}
	// 旧那条 order:1 随底部出口带一起退役：它把读数推到整块面板下沿，而现在出口在顶栏、读数就在顶栏正下方。
	if strings.Contains(css, ".wf-edit.wf-form-open > .wf-save-hint") {
		t.Error("样式里还有给提示排 order 的那一条：底部出口带已退役，它现在只会把话推到下沿")
	}
	// 旧那两条「把画布与运行条各压成一条」的形状不许回来：与铺满是同一件事的两种走形，留着就是死样式。
	// 名单按整类给（批次 12 之后 #wfEdit 里新长的两格也在内）：退场靠的是那条 :not() 规则，
	// 任何一格再要一条「各压一条」的档位，就是把铺满改回半屏两块的旧走形。
	for _, gone := range []string{".wf-form-open .wf-canvas-wrap", ".wf-form-open .wf-runstrip",
		".wf-form-open .wf-tabs", ".wf-form-open .wf-pane"} {
		if strings.Contains(css, gone) {
			t.Errorf("样式里还有 %q：录入区铺满之后其余格子是退场的，不再需要各压一条", gone)
		}
	}
}

// TestStatic_ResumeWindowHasNoSecondNameWriter 旧的平铺档案字段整族不许回来：
// 姓名那五格只住在 resume_data.basic，屏上再留一把顶层姓名输入框＝两处都能改。
// 表单本体已经从静态标记搬进 16h，所以两处都要查——只查 HTML 会放过 JS 里新长出来的那一把。
func TestStatic_ResumeWindowHasNoSecondNameWriter(t *testing.T) {
	html := readSplitShard(t, wfResumeHTML)
	js := jsStripLineComments(readSplitShard(t, wfResumeJS))
	for _, gone := range []string{
		`id="wfCandName"`, `id="wfCandEmail"`, `id="wfCandTitle"`,
		`id="wfCandPhone"`, `id="wfCandLocation"`, `id="wfCandSummary"`,
	} {
		if strings.Contains(html, gone) {
			t.Errorf("静态标记里还有 %s：与 resume_data.basic 重复的第二把入口，两处都能改＝会串台", gone)
		}
		if strings.Contains(js, strings.ReplaceAll(gone, `id="`, `#`)) {
			t.Errorf("JS 还引用 %s：画它的那格已经删了，这一句只会静默读空", gone)
		}
	}
	if strings.Contains(html, `wf-cand-grid`) || strings.Contains(js, `wf-cand-grid`) {
		t.Error("旧那张两列平铺网格（wf-cand-grid）的残骸还在：它与截图那套分节版式是两套形状")
	}
	// 新形状的五格必须在窗里那张表中，且键名与 render.ResumeBasic 的 json tag 逐字相同（basic 是唯一的写者）。
	form := wfShardWindow(t, js, "function wfResumeFormHtml", "wfResumeFormHtml")
	for _, id := range []string{"wfRsName", "wfRsTitle", "wfRsEmail", "wfRsPhone", "wfRsLocation"} {
		if !strings.Contains(form, `id="`+id+`"`) {
			t.Errorf("简历窗那张表没有 # %s：这一栏改不了", id)
		}
	}
}

// TestStatic_OneWriteOutletCoversBothFamilies 一次保存把两族键同一批交出（用户 2026-11-05 裁定
// 「全塞进简历窗同一节，不分投递设置」）：
//   - 第二条出口 wfDeliverBody 不许回来——它一旦存在，「只存投递设置」就会拿屏上那份（可能是白表）
//     盖掉盘上的简历，而后端那条继承分支只认「这一轮没带这一族键」。
//   - 唯一出口必须真的把两族都发齐：少一枚键＝窗里那一栏改了不生效（屏上有读数，盘上还是旧值）。
func TestStatic_OneWriteOutletCoversBothFamilies(t *testing.T) {
	js := jsStripLineComments(readSplitShard(t, wfResumeJS))
	boards := jsStripLineComments(readSplitShard(t, wfBoardsJS))

	if strings.Contains(js, "wfDeliverBody") {
		t.Error("wfDeliverBody 回来了：两族键分成两次 PUT 就是回到「另一半场靠继承接住」那一版，中间态会抹掉简历")
	}
	if got := strings.Count(js, "api('PUT', '/api/ai/workflows/candidate'"); got != 1 {
		t.Errorf("档案的 PUT 出口共 %d 处，应为 1：每多一处就多一把只发一半的写法", got)
	}

	body := wfShardWindow(t, js, "function wfResumeBody", "wfResumeBody")
	for _, needle := range []string{
		"var body = wfCandIdentity();",
		"body.resume_data = wfRsCollect();",
		"body.resume_theme = wfRsTheme;",
		"body.preferences = {",
		"max_per_round: candNum('#wfCandMaxRound', report)",
	} {
		if !strings.Contains(body, needle) {
			t.Errorf("唯一的写出口少了 %s：窗里那一栏改了不会落到盘上", needle)
		}
	}
	// 覆盖面要真的齐：数字五枚（年限/最低年薪/阈值/每家上限/单轮上限）、列表四枚（技能/职位/城市/排除词）。
	if got := strings.Count(body, "candNum("); got != 5 {
		t.Errorf("按数字收的格子 %d 枚，应为 5（年限/最低年薪/阈值/每家上限/单轮上限）", got)
	}
	if got := strings.Count(body, "candList("); got != 4 {
		t.Errorf("按列表收的格子 %d 枚，应为 4（技能/目标职位/城市/排除词）", got)
	}
	if !strings.Contains(body, "remote_ok:") {
		t.Error("没发 remote_ok：「接受远程」那枚勾选成了装饰品")
	}
	// 看板那张表写的是另一个文件，它一旦带上简历键就会与上面这一枚抢同一份 candidate.json。
	if got := strings.Count(boards, "api('PUT', '/api/ai/workflows/boards'"); got != 1 {
		t.Errorf("看板的 PUT 出口 %d 处，应为 1", got)
	}
	for _, banned := range []string{"resume_data", "candidate"} {
		if strings.Contains(boards, banned) {
			t.Errorf("16i 带了 %s：那一格只改 boards.json，带上就去抢同一份档案", banned)
		}
	}
}

// TestStatic_NodeWindowReloadsFromDisk 窗开一次就现读一次盘上那一份，且监听只在这条路上挂：
// 现读是承重的——窗里画的是盘上那一份，不是上一次开窗时留在内存里的那一份。
// 「绑定从 load 里挪到 open 里」这一眼也要钉：两处都绑＝窗体每重开一次，同一批元素多叠一遍监听，
// 按一次保存会发 N 次 PUT（16h/16i 两片同因，各钉一处）。
func TestStatic_NodeWindowReloadsFromDisk(t *testing.T) {
	resume := jsStripLineComments(readSplitShard(t, wfResumeJS))
	boards := jsStripLineComments(readSplitShard(t, wfBoardsJS))

	open := wfShardWindow(t, resume, "function wfResumeFormOpen", "wfResumeFormOpen")
	if wfOrder(open, "wfBindCandidate();", "wfLoadCandidate();") < 0 {
		t.Error("简历窗的「接监听 + 现读」那两步要么缺一枚，要么顺序反了（先读会画到还没监听的元素上）")
	}
	load := wfShardWindow(t, resume, "function wfLoadCandidate", "wfLoadCandidate")
	if strings.Contains(load, "wfBindCandidate()") {
		t.Error("wfLoadCandidate 又自己绑了一次：开窗那条路上每开一次就叠一遍监听")
	}
	bOpen := wfShardWindow(t, boards, "function wfBoardsFormOpen", "wfBoardsFormOpen")
	if wfOrder(bOpen, "wfBindBoards();", "wfLoadBoards();") < 0 {
		t.Error("招聘源窗里看板表那两步缺一枚")
	}
	bLoad := wfShardWindow(t, boards, "function wfLoadBoards", "wfLoadBoards")
	if strings.Contains(bLoad, "wfBindBoards()") {
		t.Error("wfLoadBoards 又自己绑了一次：同一批钮被叠监听")
	}
}

// TestStatic_ResumeCollectKeepsForeignKeys 屏上只覆盖它认的那四条路径，其余键必须原样带着。
//
// 反过来的形状是真实坏法：把 `var out = rsPick(wfRs, [])` 改成 `var out = {}`，界面照旧「保存成功」，
// 但项目经历、技能正文、版式自己的 globalSettings 会在第一次保存时被抹掉——那几栏不由这张表画，
// 也就永远不会有测试从窗里发现它们没了。
func TestStatic_ResumeCollectKeepsForeignKeys(t *testing.T) {
	js := jsStripLineComments(readSplitShard(t, wfResumeJS))
	collect := wfShardWindow(t, js, "function wfRsCollect", "wfRsCollect")

	for _, needle := range []string{
		"var out = rsPick(wfRs, []);",
		"var basic = rsPick(wfRs.basic, []);",
		"var cd = rsPick(wfRs.customData, []);",
	} {
		if got := strings.Count(collect, needle); got != 1 {
			t.Errorf("收成那一步少了 %s（出现 %d 次，应为 1）：整份重建会把这一页不画的栏目抹掉", needle, got)
		}
	}
	// 这一页 owns 的顶层键就那四枚；多一枚就得先想清楚它是否与别处重复写者。
	if got := strings.Count(collect, "out."); got != 4 {
		t.Errorf("wfRsCollect 里 out. 的赋值共 %d 处，应为 4（basic/customData/experience/selfEvaluationContent）："+
			"每加一栏都要先确认没有第二把入口", got)
	}
	for _, needle := range []string{
		"out.basic = basic;",
		"out.customData = cd;",
		"out.experience = wfRsNormRows(wfRsExp, WF_RS_EXP_COLS, WF_RS_EXP_LONG);",
		"out.selfEvaluationContent = candVal('#wfRsSummary');",
		"cd['教育经历'] = wfRsNormRows(wfRsEdu, WF_RS_EDU_COLS, WF_RS_EDU_LONG);",
	} {
		if !strings.Contains(collect, needle) {
			t.Errorf("收成那一步少了 %s", needle)
		}
	}
	// 平铺那几格由后端从 basic 派生；窗里只填这五枚，键名要与 render 那侧的 json tag 逐字相同。
	for _, key := range []string{"name", "title", "email", "phone", "location"} {
		if got := strings.Count(collect, "basic."+key+" = candVal("); got != 1 {
			t.Errorf("basic.%s 被赋值 %d 次，应为 1", key, got)
		}
	}
}

// TestStatic_ThemeListIsReadNotHandwritten 版式清单只问后端，前端不许抄一份主题名常量；
// 库里读不到盘上那一枚时必须单独列出来并选中，不许悄悄换成第一枚（那样预览显示的是另一套版式）。
func TestStatic_ThemeListIsReadNotHandwritten(t *testing.T) {
	js := jsStripLineComments(readSplitShard(t, wfResumeJS))
	if strings.Contains(js, "WF_RS_THEME") {
		t.Error("前端又抄了一份主题清单常量：模板库里加一套就得改这里，漏改是静默的")
	}
	win := wfShardWindow(t, js, "function wfLoadThemes", "wfLoadThemes")
	if !strings.Contains(win, "/api/ai/workflows/candidate/themes") {
		t.Error("版式清单没走那条 GET：下拉里的东西来路不明")
	}
	for _, needle := range []string{
		"list.some(function (t) { return t.id === want; })",
		"sel.appendChild(miss);",
	} {
		if !strings.Contains(win, needle) {
			t.Errorf("少了 %s：盘上选的版式被删掉时会静默换成库里第一枚", needle)
		}
	}
	if strings.Contains(win, "sel.selectedIndex = 0") {
		t.Error("用 selectedIndex = 0 兜底：那正是「悄悄换成另一套版式」的写法")
	}
}

// wfOrder 顺序判据的尺子：两枚锚点都读得到、且 first 在 second 之前才回非负。
//
// 为什么不能直接比 strings.Index：找不到时它回 -1，而 -1 比任何正数都小，
// 「闸门排在请求之前」会被判成成立——把那一眼整枚删掉反而能让围栏闭嘴（顺序判据必须自带缺席检查）。
func wfOrder(src, first, second string) int {
	a, b := strings.Index(src, first), strings.Index(src, second)
	if a < 0 || b < 0 {
		return -1
	}
	if a > b {
		return -2
	}
	return 1
}

// TestStatic_PreviewAndExportSayWhatTheyDid 预览与导出的三态读数：
// 空表不去敲后端（否则回一张空白页，看着像「模板坏了」），部分失败不许念成全成功。
func TestStatic_PreviewAndExportSayWhatTheyDid(t *testing.T) {
	js := jsStripLineComments(readSplitShard(t, wfResumeJS))

	pre := wfShardWindow(t, js, "function wfRsPreview", "wfRsPreview")
	if wfOrder(pre, "rsBlank(data)", "candidate/preview") < 0 {
		t.Error("预览的判空闸门要么排在请求之后（空表会敲后端，屏上得到一张空白页），要么那一眼整个不见了")
	}
	if got := strings.Count(pre, "rsFrame('');"); got != 2 {
		t.Errorf("预览里清空白框的那一眼出现 %d 次，应为 2（空表与失败两支都要清，"+
			"留着上一次渲染就是让用户对着旧内容改新表）", got)
	}

	exp := wfShardWindow(t, js, "function wfRsExport", "wfRsExport")
	if wfOrder(exp, "rsBlank(data)", "candidate/export") < 0 {
		t.Error("导出的判空闸门要么排在请求之后（空表会导出一份空白文件还报成功），要么那一眼整个不见了")
	}
	for _, needle := range []string{
		"formats: [fmt]",
		"if (!files.length) bad.push(",
		"if (ok.length && !bad.length) {",
		"} else if (ok.length) {",
	} {
		if !strings.Contains(exp, needle) {
			t.Errorf("导出回执的读数少了 %s：部分失败会被念成全部成功", needle)
		}
	}
	dl := wfShardWindow(t, js, "function wfRsDownload", "wfRsDownload")
	for _, needle := range []string{"a.download = f.name || '';", "a.parentNode.removeChild(a);"} {
		if !strings.Contains(dl, needle) {
			t.Errorf("下载那一步少了 %s：文件名丢了就落成一串随机名，节点不摘会在 DOM 里攒死链接", needle)
		}
	}

	// 批次 7 以后预览是「点出来的窗」：填完表不许自己重渲（那会在用户眼前凭空弹一扇盖住录入区的窗，
	// 还会白敲一次后端），但必须收掉开着的那一扇——它渲的是重画之前的一版，
	// 留着一窗旧成稿对着新表，与「旧读数盖在坏读上」同一类坏法（口径②）。
	fill := wfShardWindow(t, js, "function wfFillCandForm", "wfFillCandForm")
	if got := strings.Count(fill, "wfRsPreview();"); got != 0 {
		t.Errorf("填表那一步里的重渲出现 %d 次，应为 0：非 0 就是载入/保存/导入当场弹窗盖住这一格", got)
	}
	if got := strings.Count(fill, "wfRsClosePreview();"); got != 1 {
		t.Errorf("填表那一步收旧预览窗出现 %d 次，应为 1：少一次就是让用户对着上一版成稿改这一版表", got)
	}
}

// TestStatic_PreviewFrameIsSandboxed 预览框必须带 sandbox：里面那份 HTML 是后端按用户数据现渲的，
// 不给沙箱就等于让简历正文里的一段脚本能在主页面上下文里跑。
//
// 这一枚现在由 16h 现画（表整个搬进窗里以后静态标记不再有它），
// 所以判据跟着换宿主：HTML 里那枚反而要验没有——留着就是两处各画一个预览框，读数只喂给其中一个。
func TestStatic_PreviewFrameIsSandboxed(t *testing.T) {
	html := readSplitShard(t, wfResumeHTML)
	js := jsStripLineComments(readSplitShard(t, wfResumeJS))
	if strings.Contains(html, `id="wfRsFrame"`) {
		t.Error("静态标记里还有 #wfRsFrame：预览框现在由 16h 现画，两处各一枚就有一处永远不刷")
	}
	frame := `'<iframe class="wf-rs-frame" id="wfRsFrame" title="简历预览" sandbox=""></iframe>'`
	if got := strings.Count(js, frame); got != 1 {
		t.Errorf("窗里那张表的预览框那一句出现 %d 次，应为 1（少了就是预览没有落点）", got)
	}
	if strings.Contains(js, `id="wfRsFrame" src=`) {
		t.Error("预览框写成 src：每次刷新预览都会换路由，读数与 iframe 就对不上")
	}
	if strings.Contains(js, `id="wfRsFrame"`) && !strings.Contains(js, `sandbox=""`) {
		t.Error("预览框没带 sandbox：现渲的简历 HTML 会在主页面上下文里跑")
	}
}

// wfCssRule 取样式里那一条规则：从选择器那一段起，到自己的那个 } 为止。
//
// 形状判据必须按规则取，不能整片 Contains：选择器与被删掉的那一栏同名时
// （.wf-rs-view 与 .wf-rs-view-head），整片读会把它当成「还在」。
func wfCssRule(t *testing.T, css, sel string) string {
	t.Helper()
	i := strings.Index(css, sel+" {")
	if i < 0 {
		t.Fatalf("样式里找不到规则 %s：这一族的形状没有出处了", sel)
	}
	j := strings.Index(css[i:], "}")
	if j < 0 {
		t.Fatalf("规则 %s 找不到结尾：样式在这一条上被截断了", sel)
	}
	return css[i : i+j]
}

// TestStatic_ResumeFormIsFullWidthAndPreviewIsWindowed 批次 7（2026-11-05 用户那句
// 「按照这个布局把录入框对齐分类好，不要弄得那么丑」+「点击弹出一个窗体来预览」）。
//
// 「丑」上一版有四张可对证的靶子，全部由这一枚钉住，因为它们都是「CSS 改回两栏就红」
// 那种能现算的形状，而不是文案：
//   - 右栏常驻预览把表单挤到 ~620px ⇒ 三列各 ~180px、标签缩成 11.5px；
//   - 分节只是「左端一道竖条 + 一行小字」，与参照图那枚坐在整宽下划线上的实心色块无关；
//   - 行表把列名塞回每格上方，没有表头行与序号列；
//   - 480px 高的预览框落在 ~430px 的内联带里，只露得出 60px。
func TestStatic_ResumeFormIsFullWidthAndPreviewIsWindowed(t *testing.T) {
	js := jsStripLineComments(readSplitShard(t, wfResumeJS))
	css := readSplitShard(t, wfResumeCSS)
	form := wfShardWindow(t, js, "function wfResumeFormHtml", "wfResumeFormHtml")

	// ① 表单里不许再嵌常驻预览那一栏：预览只住在弹出的窗里，那张表才吃得到整幅宽度。
	for _, gone := range []string{"wf-rs-main", "wf-rs-view", "wf-rs-form", "wfRsFrame"} {
		if strings.Contains(form, gone) {
			t.Errorf("简历窗那张表里还有 %q：预览栏一回表单，三列就重新被挤成窄条", gone)
		}
	}
	// 旧两栏那三条规则也不许留在样式里：没人认领的那一条一旦被重新挂上就是半屏表单。
	for _, gone := range []string{".wf-rs-main", ".wf-rs-view {", ".wf-rs-form", ".wf-rs-grid2", ".wf-rs-cell"} {
		if strings.Contains(css, gone) {
			t.Errorf("样式里还留着 %s：那是上一版「左表右预览」两栏的残骸", gone)
		}
	}

	// ② 六节都画成实心色块 tab，tab 坐在一条整宽下划线上、右侧用斜纹补足（参照图那几节栏目）。
	//    「六节」与 e2e 那格同分母：少一枚是漏画一节，多一枚通常是把说明行误当标题。
	if got := strings.Count(form, `class="wf-rs-tab"`); got != 6 {
		t.Errorf("表单里的实心分节 tab %d 枚，应为 6（六节各一枚）", got)
	}
	if got := strings.Count(form, `class="wf-rs-rule"`); got != 6 {
		t.Errorf("分节头右侧那段斜纹 %d 枚，应为 6：tab 与斜纹是同一行的两个孩子，缺一就不同形", got)
	}
	tab := wfCssRule(t, css, ".wf-rs-tab")
	for _, need := range []string{"background: var(--accent)", "color: #fff"} {
		if !strings.Contains(tab, need) {
			t.Errorf(".wf-rs-tab 少了 %s：色块不再是「实心蓝底白字」那一枚，就退回一行没底色的小字", need)
		}
	}
	rule := wfCssRule(t, css, ".wf-rs-rule")
	if !strings.Contains(rule, "repeating-linear-gradient(") {
		t.Error(".wf-rs-rule 少了那道斜纹")
	}
	if !strings.Contains(rule, "flex: 1 1 auto") {
		t.Error(".wf-rs-rule 没吃剩下的整幅：斜纹只画一小截，那一条下划线就补不满")
	}
	grid := wfCssRule(t, css, ".wf-rs-grid")
	if !strings.Contains(grid, "repeat(3, minmax(0, 1fr))") {
		t.Error("字段那一族 grid 不是三列等宽：参照图是三列，且 minmax(0,1fr) 才保证长值不撑破列")
	}

	// ③ 两张行表：表头行 + 序号列，列数由 JS 按列 spec 写进变量、表头与行共用同一条 grid。
	host := wfShardWindow(t, js, "function wfRenderRowHost", "wfRenderRowHost")
	if !strings.Contains(host, "wf-rs-thead") {
		t.Error("行表没有表头行：列名只能塞回每格上方那行小字，与参照图那张带表头的表格不同形")
	}
	// 表头那一行还得真的挂上宿主：只画不挂等于列名永远不上屏，而屏上有行号、没列名。
	if got := strings.Count(host, "host.appendChild(head);"); got != 1 {
		t.Errorf("表头行挂上去那一句出现 %d 次，应为 1：0 次就是画了表头没上屏", got)
	}
	// 序号那一列：定义一枚 + 表头与行各用一次。只画一头就会把行号与表头错开一行。
	if got := strings.Count(js, "rsIdxEl("); got != 3 {
		t.Errorf("序号列构造器出现 %d 次，应为 3（定义 + 表头 + 行）：少一枚就是表头有序号、行没有", got)
	}
	if got := strings.Count(host, "'--wf-rs-cols', String(cols.length)"); got != 1 {
		t.Errorf("列数现算那一句出现 %d 次，应为 1：写死一个数字的话，加一栏就表头与行各长一列，错开半格", got)
	}
	shared := wfCssRule(t, css, ".wf-rs-thead, .wf-rs-row")
	if !strings.Contains(shared, "repeat(var(--wf-rs-cols), minmax(0, 1fr))") {
		t.Error("表头与行没共用那条按列数展开的 grid")
	}
	// 「＋ 添加」排在表格下方：这一格的 DOM 顺序就是它的视觉顺序（参照图也是先表后钮）。
	if wfOrder(form, `id="wfRsEduRows"`, `id="wfRsEduAdd"`) < 0 {
		t.Error("教育经历那枚「＋ 添加」不在表格下方")
	}
	if wfOrder(form, `id="wfRsExpRows"`, `id="wfRsExpAdd"`) < 0 {
		t.Error("工作经历那枚「＋ 添加」不在表格下方")
	}

	// ④ 批次 8 那条「保存条搬出滚动口」的做法整族换形：批次 13 把窗级钮搬进工具栏以后，滚动口里
	//    再也没有一条保存带，2026-11-07 又按「框起来的部分不要放工具栏调整到下面来」把简历那一排
	//    搬回录入区顶部那条 .wf-rs-tools（不是底带、不钉底沿，跟着正文一起滚）。
	//    因此这三条旧底带样式一处不许留，而新工具行必须真的画在表单里、样式里有一条认它。
	for _, gone := range []string{".wf-cand-foot", ".wf-np-foot", ".wf-canvas-foot"} {
		if strings.Contains(css, gone) {
			t.Errorf("样式里还留着 %s：那是录入区底部那条动作带的档位，工具行在表顶、没有宿主了", gone)
		}
	}
	if !strings.Contains(form, `class="wf-rs-tools"`) || !strings.Contains(form, "wfResumeToolbarHtml()") {
		t.Error("简历窗表单顶部少了 .wf-rs-tools 那一行（或没调 wfResumeToolbarHtml）：那一排工具又退回顶栏了")
	}
	if got := strings.Count(form, `class="wf-rs-tools"`); got != 1 {
		t.Errorf("表单里 .wf-rs-tools 画了 %d 行，应为 1：两行就是同一批 id 画两遍，绑定按 id 只找得到第一行", got)
	}
	if wfOrder(form, `class="wf-rs-tools"`, `class="wf-rs-tab"`) < 0 {
		t.Error(".wf-rs-tools 没排在第一枚分节 tab 之前：那一排工具又落到表格下面，用户要的是「调整到下面来」的表顶")
	}
	if got := strings.Count(css, ".wf-rs-tools {"); got != 1 {
		t.Errorf("样式里 .wf-rs-tools 的规则 %d 条，应为 1：0 条是五枚钮挤成一行没样式，2 条是两处各画一排", got)
	}
	for _, need := range []string{".wf-rs-tools { display: flex; flex-wrap: wrap;",
		".wf-rs-tools .btn {", ".wf-rs-tools .wf-rs-sel {"} {
		if !strings.Contains(css, need) {
			t.Errorf("样式里少了 %s：工具行换了宿主，按钮与版式下拉的档位却还钉在旧宿主或整个退场", need)
		}
	}
	if strings.Contains(form, "wfCandSave") {
		t.Error("录入那张表里还画保存钮：写盘出口只剩顶栏那一枚，表里那一份会把底带一起带回来")
	}

	// ⑤ 预览只在弹出的窗里：那枚钮接的是「开窗 + 渲染」，换版式只在窗开着时重画。
	bind := wfShardWindow(t, js, "function wfBindCandidate", "wfBindCandidate")
	if !strings.Contains(bind, "wfCandOn('#wfRsPreview', wfRsOpenPreview);") {
		t.Error("「预览成稿」那枚钮没接开窗那一步：按下去只敲后端，屏上没有落点，看着像钮坏了")
	}
	if strings.Contains(bind, "wfCandOn('#wfRsPreview', wfRsPreview);") {
		t.Error("钮还直接接在渲染那一步：窗没开着就渲染，回执只写进被盖住的那条读数")
	}
	if !strings.Contains(bind, "if (wfRsFrameEl()) wfRsPreview();") {
		t.Error("换版式没看窗开没开就重画：那会在用户改表的过程中凭空弹一扇盖住录入区的窗")
	}
	build := wfShardWindow(t, js, "function wfRsBuildPreview", "wfRsBuildPreview")
	if !strings.Contains(build, "wfDialog(") {
		t.Error("预览窗没走 wfDialog：步骤明细那扇窗用的就是它，另起一栋就多一套遮罩档位与 Esc 走法")
	}
	if got := strings.Count(js, "wf-rs-frame"); got != 1 {
		t.Errorf("预览框那枚 iframe 出现 %d 次，应为 1（窗里那一枚）：两处各一枚就有一处永远不刷", got)
	}
	// 版式下拉只此一枚：窗里再放一份就成了两处选、两个真身（wfRsTheme 只有一把写入者）。
	if got := strings.Count(js, `id="wfRsTheme"`); got != 1 {
		t.Errorf("版式下拉画了 %d 枚，应为 1：窗里那一份改了不回填表单，保存用的还是表单那枚", got)
	}
	// 预览窗与工具栏下方那一格各一条：批次 13 之前这里是两处 rsNoticeTo——录入表顶上还常驻着一条
	// .wf-rs-notice，正是被框掉的那一格。它退役以后回执只剩两头，而两头都不写就只在 console 里：
	// 窗开着时录入表被它整片盖住，只写窗里那条就是「按了没反应」；只写那一格则回执躲在盖住的那一侧。
	notice := wfShardWindow(t, js, "function setRsNotice", "setRsNotice")
	if got := strings.Count(notice, "rsNoticeTo('#wfRsFrameNotice',"); got != 1 {
		t.Errorf("预览窗里那条读数写了 %d 处，应为 1：0 处就是窗开着却看不见回执", got)
	}
	if got := strings.Count(notice, "wfShowHint(msg, kind);"); got != 1 {
		t.Errorf("回执转给工具栏下方那一格 %d 次，应为 1：0 次就是窗一关这句话跟着窗一起没了", got)
	}
}

// TestStatic_EntryRegionIsOneTitleWithScopedPreview 批次 8（2026-11-06 用户那句
// 「简历下面又一个简历，覆盖区域与我说的不一样，审核一下简历录入用户界面布局合理」与随后的裁定 A）。
//
// 上一批把整张表搬进录入区以后长出三件与那句裁定相违的形状，全部是实测出来的：
//   - 区头 #wfNodePopTitle 下面又画了一枚 .wf-nc-head，同一句「简历」上屏两次（实测 copies=2）；
//   - 保存条 sticky 在滚动口底沿，把正文最后一格整个盖住（实测那条带 57px 与三格各重叠 38px，中点回问命中的是它）；
//   - 预览那扇窗吃的是整片视口（实测遮罩 1400×860），画布、右栏节点面板与运行条全被罩住，
//     而用户要的是「覆盖在这个区域」——只有录入区那一格，其余三处当留着看得见、按得着。
//
// 这一枚因此钉六件事：标题只画一次、底带整族退役、简历工具行由 16h 一处现画、
// 关闭出口只剩窗头那一枚 ×、预览窗带宿主走 scoped 遮罩、窗头念的是版式的显示名而不是那个 id。
func TestStatic_EntryRegionIsOneTitleWithScopedPreview(t *testing.T) {
	site := jsStripLineComments(readSplitShard(t, wfBoardsSiteJS))
	host := jsStripLineComments(readSplitShard(t, wfResumeHostJS))
	js := jsStripLineComments(readSplitShard(t, wfResumeJS))
	bind := jsStripLineComments(readSplitShard(t, wfResumeBindJS))
	html := readSplitShard(t, wfResumeHTML)
	css := readSplitShard(t, wfResumeCSS)
	body := wfShardWindow(t, host, "function wfRenderNodePopBody", "wfRenderNodePopBody")
	form := wfShardWindow(t, js, "function wfResumeFormHtml", "wfResumeFormHtml")
	build := wfShardWindow(t, js, "function wfRsBuildPreview", "wfRsBuildPreview")

	// ① 「哪几枚节点自带录入本体」只许有一个谓词：省标题与交底部带两处都问它。
	//    两处各数一遍就会长成「标题省了、保存条没接上」的半截形状。
	if got := strings.Count(site, "function wfNodePopOwnsForm"); got != 1 {
		t.Errorf("16j 里 wfNodePopOwnsForm 的定义 %d 处，应为 1：多一处就是分派名单长成两份，加一类录入节点只改得动一份", got)
	}
	if got := strings.Count(host, "wfNodePopOwnsForm(node)"); got != 1 {
		t.Errorf("16f 问那枚谓词 %d 次，应为 1：0 次就是节标题无条件照画，简历下面是第二枚「简历」", got)
	}
	if got := strings.Count(body, `class="wf-nc-head"`); got != 1 {
		t.Errorf("渲染正文那一步画了 %d 枚 .wf-nc-head，应为 1：2 枚是两处各画，0 枚是别类节点连节名都没了", got)
	}
	// 那一枚必须排在谓词之后：顺序反了等于先画再问，画上屏就收不回去。
	if wfOrder(body, "wfNodePopOwnsForm", `class="wf-nc-head"`) < 0 {
		t.Error(".wf-nc-head 没排在 wfNodePopOwnsForm 之后：自带录入本体的那两枚节点又会多出一枚标题")
	}
	// 方向也要钉：谓词为真的那一支给的是空串。只数「问没问」与「画了几枚」时，
	// 把守卫整个丢掉（`var html = '' + '<div class="wf-nc-head">'…`）两处都照样成立，
	// 而屏上正是用户报的那一句——简历下面又长出一枚「简历」。
	if !strings.Contains(body, "var html = ownsForm ? '' :") {
		t.Error("节标题那一步没按谓词给空串：自带录入本体的节点又会多画一枚节标题")
	}
	if wfOrder(body, `class="wf-nc-head"`, "wfNodePopExtraHtml") < 0 {
		t.Error("节标题拼在录入本体之后：那样它会落在整张表下面，成为第二行「简历」")
	}

	// ② 批次 13（2026-11-06 裁定「按钮都放到工具栏」）之后又改了一刀：2026-11-07 用户框着简历那一整排
	//    判「框起来的部分不要放工具栏调整到下面来」，于是顶栏那一组只归招聘源，简历那一排由表单自己画。
	//    录入区底部那条常驻动作带仍整族退役——静态标记里的空壳、16j 的构造器、16f 那份画布出口
	//    与 .wf-np-foot 那条样式一处不剩。钉「只剩一处」要同时钉两件事：钮画在哪、窗开合时那一组跟着走不走。
	if got := strings.Count(html, `id="wfToolbarNode"`); got != 1 {
		t.Errorf("静态标记里 #wfToolbarNode 有 %d 枚，应为 1：它是窗级钮唯一的宿主，两枚就是一次点击进两遍", got)
	}
	for _, gone := range []string{`id="wfNodePopFoot"`, `id="wfCanvasSave"`, `id="wfCandSave"`, `id="wfCandReload"`} {
		if strings.Contains(html, gone) {
			t.Errorf("静态标记里还有 %s：窗级钮按节点类型现画，写回静态标记就成了两处画法", gone)
		}
	}
	// 三枚构造器各一处：分派一枚（16f）+ 两类窗各自一枚（16h 简历 / 16i 招聘源）。
	if got := strings.Count(host, "function wfRenderToolbarActions"); got != 1 {
		t.Errorf("16f 里 wfRenderToolbarActions 的定义 %d 处，应为 1：两处分派就是一次双击填两遍工具栏", got)
	}
	tb := wfShardWindow(t, host, "function wfRenderToolbarActions", "wfRenderToolbarActions")
	for _, need := range []string{"$('#wfToolbarNode')", "wfBoardsToolbarHtml()"} {
		if !strings.Contains(tb, need) {
			t.Errorf("分派那一步少了 %s：招聘源那一类的窗级钮不会出现在工具栏里", need)
		}
	}
	// 这一刀的正面判据：简历那一排不许再从分派里填回顶栏，只能由表单顶部那条工具行画出来。
	if strings.Contains(tb, "wfResumeToolbarHtml()") {
		t.Error("分派还在往 #wfToolbarNode 里填简历那一排：用户框掉的正是「这一排住在工具栏」那张图")
	}
	if !strings.Contains(form, "wfResumeToolbarHtml()") || !strings.Contains(form, `class="wf-rs-tools"`) {
		t.Error("简历表单顶部没有 .wf-rs-tools 那一行：那一排工具既不在顶栏也没落到下面，等于整族消失")
	}
	if strings.Count(form, `class="wf-rs-tools"`) != 1 {
		t.Error("表单里 .wf-rs-tools 画了不止一行：同一批 id 会被画两遍，绑定按 id 只找得到第一行")
	}
	if strings.Count(form, "wfResumeToolbarHtml()") != 1 {
		t.Error("表单里 wfResumeToolbarHtml 调了不止一次：同一批 id 会被画两遍，绑定按 id 只找得到第一枚")
	}
	if got := strings.Count(tb, "box.innerHTML = '';"); got != 1 {
		t.Errorf("分派第一步先清空那一组 %d 次，应为 1：0 次就是换一类节点时上一类的钮还悬在工具栏里", got)
	}
	if got := strings.Count(js, "function wfResumeToolbarHtml"); got != 1 {
		t.Errorf("16h 里 wfResumeToolbarHtml 的定义 %d 处，应为 1", got)
	}
	brd := jsStripLineComments(readSplitShard(t, wfBoardsJS))
	if got := strings.Count(brd, "function wfBoardsToolbarHtml"); got != 1 {
		t.Errorf("16i 里 wfBoardsToolbarHtml 的定义 %d 处，应为 1", got)
	}
	// 批次 14（2026-11-06 用户那句「这个不是一个简历，编辑保存吗？搞两个保存不管是业务逻辑还是
	// 用户来用都要懵逼」）：这一族只剩顶栏那一枚「保存」，窗里那两枚写盘的钮整族退役。
	// 钉三件事——钮没画出来、监听没接上、那句「去按上方那枚保存」也不许在文案里复活。
	for _, gone := range []string{`id="wfCandSave"`, `id="wfBoardsSave"`} {
		if strings.Contains(js, gone) || strings.Contains(brd, gone) || strings.Contains(html, gone) {
			t.Errorf("%s 又回来了：两条带上各一枚都叫「保存」的钮并见，用户就得自己猜按哪一枚才真生效", gone)
		}
	}
	// 接监听那一步住在各自的分片里（16h 的 wfBindCandidate / 16i 的 wfBindBoards），不是 12-bind：
	// 拿 12-bind 去问这句永远为假，等于没钉。
	if strings.Contains(js, "wfCandOn('#wfCandSave'") {
		t.Error("简历那枚退役钮的监听还留着：接监听按 id 找元素，找不到就是静默少一半，找到了就是第二把写者")
	}
	if strings.Contains(brd, "$('#wfBoardsSave')") {
		t.Error("看板那枚退役钮的监听还留着：同上，两条带上各一把写盘的钥匙")
	}
	// 钉的是代码形状而不是那句文案：文案裸词会被本轮自己写进注释里的退役说明命中（同一族围栏的老坑）。
	if got := strings.Count(js, "if (c.id) said += '。这枚节点已指向档案 ' + c.id;"); got != 1 {
		t.Errorf("那句回执的收梢 %d 处，应为 1：多一处就是把「再去按一枚保存」那一步补回来，0 处是指向没说清", got)
	}
	// 唯一的写出口：静态标记一枚宿主、绑定一枚，别处不许再多一把 PUT 画布的钥匙。
	if got := strings.Count(html, `id="wfSave"`); got != 1 {
		t.Errorf("静态标记里 #wfSave 有 %d 枚，应为 1：两枚宿主就是两把出口，同名并见那一族换个地方长回来", got)
	}
	if got := strings.Count(bind, "$('#wfSave').addEventListener('click', wfSave);"); got != 1 {
		t.Errorf("那枚「保存」的绑定 %d 处，应为 1：0 处就是按下去没反应那一族", got)
	}
	// 那一条链本身（批次 14 的契约）：一枚「保存」按顺序写完两份，前一半没成就不发后一半。
	saveWin := wfShardWindow(t, host, "function wfSave", "wfSave")
	if got := strings.Count(host, "function wfPaneSave() {"); got != 1 {
		t.Errorf("那把钥匙的定义 %d 处，应为 1：0 处就是窗里那张表在保存时没人写盘，「保存」只剩画布那一半", got)
	}
	pane := wfShardWindow(t, host, "function wfPaneSave", "wfPaneSave")
	for _, need := range []string{"wfSelectedNode ? wfNodeById(wfSelectedNode)", "'wf_resume'", "'wf_source'", "wfCandSave", "wfBrdSave"} {
		if !strings.Contains(pane, need) {
			t.Errorf("那把钥匙少了 %s：那一类节点的窗开着时「保存」不去写它那份文件", need)
		}
	}
	// 认节点还不够，得先问门开没开：wfSelectedNode 关窗以后照样指着那一枚，只认它就等于
	// 替一扇没开的窗 PUT 一份档案——拿内存里那份旧的盖掉别处刚存的那一份（本轮 e2e 就是撞在这上面）。
	for _, gate := range []string{"var pop = $('#wfNodePop');", "if (!pop || pop.hidden) return null;"} {
		if !strings.Contains(pane, gate) {
			t.Errorf("那把钥匙少了开门那一眼 %s：关着窗按「保存」也会去 PUT 一份屏上不存在的表", gate)
		}
	}
	// 校验排在任何写盘之前：那几道画布闸门不过时一份都不许落，表里那些字原地等用户改。
	if wfOrder(saveWin, "if (wfEdit.trigger === 'auto'", "var pane = wfPaneSave();") < 0 {
		t.Error("写盘排在校验之前：自动触发那格没填也会先把档案 PUT 上盘，用户看到的是一次成功其实画布没存")
	}
	// 先窗里那份、再画布——反了就会把画布指向一份还没写成的档案（那道生成闸下一轮报引用对不上）。
	if wfOrder(saveWin, "var pane = wfPaneSave();", "api('PUT', '/api/ai/workflows/'") < 0 {
		t.Error("画布排在窗里那份之前：graph_json 先指向一份盘上还没有的档案，那是一次注定投不出去的保存")
	}
	if got := strings.Count(saveWin, "if (!ok) { settle(); return; }"); got != 1 {
		t.Errorf("前一半没成时收摊那一步 %d 处，应为 1：0 处就是档案保存失败还照旧把画布 PUT 出去", got)
	}
	// 在途那一眼是这一枚钮自己的闸门：一条链还没走完又按一次，就是同一份档案 PUT 两遍、
	// 画布被后到那一次盖掉。只拆 wfEdit 那半边守卫，围栏与屏上都看不出坏。
	if got := strings.Count(saveWin, "if (!wfEdit || wfSaveBusy) return;"); got != 1 {
		t.Errorf("那枚「保存」的在途闸门 %d 处，应为 1：0 处就是连点两下起两条链子", got)
	}
	// 两把钥匙都得回一个 Promise：同步 return 的话上面那道 if (!ok) 等到的永远是 undefined。
	candSave := wfShardWindow(t, js, "function wfCandSave", "wfCandSave")
	if !strings.Contains(candSave, "return api('PUT', '/api/ai/workflows/candidate'") {
		t.Error("简历那一半没把 PUT 回给调用方：「保存」会在档案还没写成时就把画布 PUT 出去")
	}
	if !strings.Contains(candSave, "if (wfCandBusy) return Promise.resolve(false);") {
		t.Error("那一半的在途守卫没回 false：一条 undefined 会被当成「成了」，两次并行就写成两遍档案")
	}
	// 另一族逐字同尺：只钉简历那一半的话，看板开着时「保存」会在那张表还没落盘就把画布 PUT 出去，
	// 而围栏全绿——「凡是窗里那张表都要一并写」这条裁定按整类给，判据也得按整类钉。
	brdSave := wfShardWindow(t, brd, "function wfBrdSave", "wfBrdSave")
	if !strings.Contains(brdSave, "return api('PUT', '/api/ai/workflows/boards'") {
		t.Error("看板那一半没把 PUT 回给调用方：「保存」会在 boards.json 还没写成时就把画布 PUT 出去")
	}
	if !strings.Contains(brdSave, "if (wfBrdBusy) return Promise.resolve(false);") {
		t.Error("看板那一半的在途守卫没回 false：同简历那族，undefined 会被当成「成了」")
	}
	// 保存回执要活得过收尾那一次重画（批次 14 补刀）：一次保存把录入区连同窗一起重画，
	// 而 wfRenderEditor 按「换画布就把读数作废」清 #wfSaveHint——不把那句话搬回来，用户按完保存
	// 只剩一句 toast，warn 档那句「还缺这几项」当场消失，而那正是他下一步要做的。
	if got := strings.Count(host, "function wfHoldHint() {"); got != 1 {
		t.Errorf("那句话的暂存 %d 处，应为 1：0 处就是回执被重画抹掉的那个形状", got)
	}
	if got := strings.Count(host, "function wfRestoreHint(keep) {"); got != 1 {
		t.Errorf("那句话的放回 %d 处，应为 1：只暂存不放回等于没搬", got)
	}
	if got := strings.Count(saveWin, "var keep = wfHoldHint();"); got != 1 {
		t.Errorf("保存成功那一步的暂存 %d 处，应为 1：0 处就是「盘上两份都写了，屏上那句结论没了」", got)
	}
	if !strings.Contains(saveWin, "wfRestoreHint(keep)") {
		t.Error("收尾没把那句回执放回唯一落点：warn 档「还缺这几项」会在重画里静默消失")
	}
	// 记下必须早于重画、放回必须晚于重画——反了就是拿旧的（或空的）那句话盖掉新写的。
	if wfOrder(saveWin, "var keep = wfHoldHint();", "return wfLoadWfs()") < 0 {
		t.Error("回执在重画之后才记下：搬回来的永远是重画以后的空话")
	}
	if wfOrder(saveWin, "return wfLoadWfs()", "wfRestoreHint(keep)") < 0 {
		t.Error("回执在重画之前就放回了：那句话会立刻被 wfRenderEditor 里那条 wfClearHint 抹掉")
	}
	// 在途闸门要盖住这一次重画：settle() 挂在放回回执之后，那枚「保存」在重画落地之前一直 disabled。
	// 提前放开＝用户在这一趟里双击别枚节点，刚开出的那张表会被这次重画整片关掉（填进去的蒸发）。
	if !strings.Contains(saveWin, "wfRestoreHint(keep); settle();") {
		t.Error("保存的在途闸门在重画之前就放开了：那枚钮还会在屏上没画完时可点，此刻双击开出的录入区会被这次重画关掉")
	}
	// 放回挂在 wfSelectWf 那一趟之后，所以它必须把 Promise 交回来；不 return 的话 .then 永远抢在渲染之前。
	if !strings.Contains(host, "return api('GET', '/api/ai/workflows/' + id)") {
		t.Error("选中某条工作流没把那一趟回给调用方：保存收尾会赶在渲染之前放回回执，放回的那一句照样被抹掉")
	}
	// 底带那三个构造器与它的宿主变量一处不许留：留着就是第二条按钮落口，也是没人调的死代码。
	for _, gone := range []string{"function wfNodePopFootHtml", "function wfCanvasFootHtml",
		"function wfResumeFootHtml", "footBox", "canvasSave.addEventListener"} {
		if strings.Contains(site, gone) || strings.Contains(host, gone) || strings.Contains(js, gone) {
			t.Errorf("底部动作带的 %s 又回来了：底带已退役，简历那一排住在正文顶部、招聘源那两枚住顶栏", gone)
		}
	}
	if strings.Contains(form, "wfCandSave") {
		t.Error("录入那张表里还画保存钮：写盘出口只剩顶栏那一枚，表里那一份会把底带一起带回来")
	}
	// 开窗先填顶栏、再画正文：招聘源那两枚仍由工具栏承载，画正文那一步才把简历工具行与两类表的监听接上。
	// 顺序反了，顶栏那组上屏时监听还没接上，第一次点击没反应。
	if wfOrder(host, "wfRenderToolbarActions(node);", "wfRenderNodePopBody(node);") < 0 {
		t.Error("填工具栏排在画正文之后：窗级钮上屏时监听还没接上，第一次点击没反应")
	}
	// 关窗要把那一组一起清掉：留着那一族的钮悬在画布上，下一次双击别的类型时它们接的是一份
	// 屏上已经不存在的表（同一族「旧盖新」的坏法）。
	if got := strings.Count(host, "var tb = $('#wfToolbarNode'); if (tb) tb.innerHTML = '';"); got != 1 {
		t.Errorf("关窗清工具栏那一眼 %d 次，应为 1：0 次就是换一类节点还留着上一类的钮", got)
	}
	// 工具栏的样式档位：左端那一组必须显形（它自己不许跟着退场），且把固定五枚推到右端（图2 的形状）。
	for _, need := range []string{".wf-toolbar-node { display: inline-flex;", "margin-right: auto;"} {
		if !strings.Contains(css, need) {
			t.Errorf("样式里少了 %s：工具栏那一组要么跟着退场（铺满但什么都按不到），要么与固定五枚挤成一团", need)
		}
	}

	// ③ 关闭出口只剩窗头那一枚 ×：底部再放一枚就是两把出口、两份要维护的绑定。
	if strings.Contains(html, `id="wfNodePopCancel"`) {
		t.Error("静态标记里还有 #wfNodePopCancel：底部那枚关闭与窗头那枚 × 是同一件事的两把出口")
	}
	if strings.Contains(bind, "wfNodePopCancel") {
		t.Error("12-bind 还在给不存在的 #wfNodePopCancel 挂监听：这一句只会静默绑空")
	}
	if got := strings.Count(bind, "'#wfNodePopClose').addEventListener('click', wfCloseNodePop)"); got != 1 {
		t.Errorf("窗头那枚 × 的绑定 %d 次，应为 1：0 次是录入区关不掉，2 是一次点击进两遍关闭", got)
	}

	// ④ 预览那扇窗只盖录入区那一格（裁定 A）：wfDialog 必须带宿主，遮罩走 scoped 那一档。
	if !strings.Contains(build, "document.getElementById('wfNodePop')") {
		t.Error("预览窗没把宿主传给 wfDialog：遮罩又会铺满整片视口，把左栏工作流列表与整个工作台外壳一起罩住")
	}
	if got := strings.Count(site, "function wfDialog(title, width, bodyHtml, host)"); got != 1 {
		t.Errorf("wfDialog 的四参形状 %d 处，应为 1（第四枚是宿主）：另起一栋就多一套遮罩档位与 Esc 走法", got)
	}
	if !strings.Contains(site, "overlay.className = 'modal dialog-overlay' + (host ? ' wf-dialog-scoped' : '');") {
		t.Error("遮罩没按有无宿主分档：全局那几扇窗会被一起改成只盖一块区域")
	}
	if !strings.Contains(site, "(host || document.body).appendChild(overlay);") {
		t.Error("窗没挂到宿主上：className 改了而落点还在 body，遮罩依旧盖整页")
	}
	if !strings.Contains(site, "if (!host) box.style.width = width + 'px';") {
		t.Error("定宽那一眼没看宿主：scoped 那扇窗会顶着一张 900px 的卡片挤在录入区里，两边各留一道空")
	}
	for _, need := range []string{
		".modal.wf-dialog-scoped { position: absolute; inset: 0; align-items: stretch; }",
		".modal.wf-dialog-scoped .modal-box { width: 100%;",
	} {
		if !strings.Contains(css, need) {
			t.Errorf("样式里没有 %s：窗那一层没了档位，宿主那条 position:relative 就只是白加的一条", need)
		}
	}
	// 批次 10 之后那三条关窗路里那条「为窗压一条矮画布」的 :has() 档位是死样式（画布本就在录入区
	// 展开时退场了），已删；它回来就等于「画布还留一条 120px 的缝」那种半铺满形状回来了。
	if strings.Contains(css, ":has(.wf-dialog-scoped)") {
		t.Error("样式里还有 :has(.wf-dialog-scoped) 那一条压矮画布的规则：录入区铺满之后它是死样式")
	}

	// ⑤ 窗头念版式的显示名而不是那个 id（用户 2026-11-06「标题统一成“经典”」）：
	//    显示名只有一把读法，取自选中的那枚 option 的文本；id 是给后端看的那一份。
	if got := strings.Count(js, "function wfRsThemeLabel"); got != 1 {
		t.Errorf("16h 里版式显示名的读法 %d 处，应为 1", got)
	}
	if !strings.Contains(js, "sel.options[sel.selectedIndex]") {
		t.Error("显示名没从选中的那枚 option 上取：它就成了第二份版式真身，下拉与窗头会各说各的")
	}
	if got := strings.Count(build, "+ wfRsThemeLabel(), 900"); got != 1 {
		t.Errorf("预览窗标题取显示名 %d 次，应为 1：0 次就是标题又念 id（窗头会写 classic）", got)
	}
}

// TestStatic_HintsLandInOneRowUnderTheToolbar 批次 13 那两句裁定里「提示」的那一半：
// 「框起来的这些内容都不要。在保存的时候提示，执行时提示，运行记录里面如果有问题，以报错形式提示。」
//
// 框掉的是四条常驻读数（#wfCandStatus、#wfCandMissing、#wfRsCandRef 与看板那一族的状态行/接不上的行），
// 它们换成三处「那一刻」的话：保存那一刻、执行那一刻、运行记录那一行。这一枚钉五件事：
//   - 落点只剩工具栏正下方那一格（#wfSaveHint），写者只剩 wfShowHint 一枚，档位由第二枚参数带进来；
//   - 常驻读数那一族在 JS、样式与静态标记里一处不剩（留着就是第二种「一直挂在那儿」的提示形状）；
//   - 两族的话都只是转发薄壳，缺项那句话只有一处编法；
//   - 执行前那一眼只说、不拦，也不 reject（拦下来就把「保证流程跑通」改成跑不通），且三态各说一句；
//   - 运行记录里坏的那一轮整行打标，摘要那一列吃报错色。
func TestStatic_HintsLandInOneRowUnderTheToolbar(t *testing.T) {
	host := jsStripLineComments(readSplitShard(t, wfResumeHostJS))
	js := jsStripLineComments(readSplitShard(t, wfResumeJS))
	boards := jsStripLineComments(readSplitShard(t, wfBoardsJS))
	html := readSplitShard(t, wfResumeHTML)
	css := readSplitShard(t, wfResumeCSS)

	// ① 落点与写者各一枚：#wfSaveHint 只住在静态标记一处，wfShowHint 只在 16f 定义一处。
	countNeedle(t, html, `id="wfSaveHint"`, 1)
	countNeedle(t, host, "function wfShowHint(msg, kind) {", 1)
	// 被现取只能三枚（写、清、以及批次 14 补刀那枚「暂存回执」各一枚）：第四处取它就是第二把写者，
	// 两处会各说各话。wfHoldHint 只读不写——它读的是 className 与 textContent，为的是让保存回执
	// 活得过收尾那一次整编辑器重画（wfRestoreHint 仍然经 wfShowHint 落回去，出口没多一枚）。
	if got := strings.Count(host, "var h = $('#wfSaveHint');"); got != 3 {
		t.Errorf("那一格被现取 %d 次，应为 3：多一处就是有别处绕过 wfShowHint 直接写读数", got)
	}
	// kind 只改色不改位置——缺省那一档必须是正文色，否则「正在读取…」看着像崩了。
	if !strings.Contains(host, "h.className = 'wf-save-hint' + (kind ? ' ' + kind : '');") {
		t.Error("档位没拼在 class 上：三档色退成一档，降级与报错在屏上长成一个样（口径②）")
	}

	// ② 常驻读数那一族整族退役：静态标记没有宿主、JS 不再构造、样式不再认领。
	for _, gone := range []string{`id="wfCandStatus"`, `id="wfCandMissing"`, `id="wfRsCandRef"`,
		`id="wfBrdStatus"`, `id="wfBrdIssues"`} {
		if strings.Contains(html, gone) || strings.Contains(js, gone) || strings.Contains(boards, gone) {
			t.Errorf("%s 又回来了：那一格是常驻读数，用户要的是那一刻说一句话，不要一直挂着", gone)
		}
	}
	for _, gone := range []string{".wf-cand-status", ".wf-cand-missing", ".wf-brd-status", ".wf-brd-issues"} {
		if strings.Contains(css, gone) {
			t.Errorf("样式里还有 %s：没有宿主的读数样式就是死 CSS，而且它一挂回来就诱导出第二条读数带", gone)
		}
	}

	// ③ 两族的话都必须只是转发（薄壳一行，里面直接就是那一枚落点）：转发一丢，那一族就会长回自己的读数带。
	//    只数「这一片里还有没有 wfShowHint」判不出这件事——16h 的预览回执也走它，薄壳被换掉照样命中，
	//    于是屏上多一条读数带而围栏全绿（本轮第一版就是这么绿的）。
	if got := strings.Count(js, "function wfCandSay(msg, kind) { wfShowHint(msg, kind); }"); got != 1 {
		t.Errorf("简历那族的转发薄壳 %d 处，应为 1：0 处就是它绕过唯一落点另找地方说话", got)
	}
	if got := strings.Count(boards, "function wfBrdSay(msg, kind) { wfShowHint(msg, kind); }"); got != 1 {
		t.Errorf("看板那族的转发薄壳 %d 处，应为 1：同上，那一族的「接不上的行」会写进一块不存在的格", got)
	}
	if got := strings.Count(js, "function wfCandGapSentence"); got != 1 {
		t.Errorf("缺项那句话的编法 %d 处，应为 1：两处各编一份，保存时念一句、执行时念另一句", got)
	}

	// ④ 执行前那一眼：只说、不拦，也不 reject——运行请求照旧发出去，且三态各说一句。
	pre := wfShardWindow(t, js, "function wfPreflightCandidate", "wfPreflightCandidate")
	if strings.Contains(pre, "Promise.reject") {
		t.Error("执行前那一眼开始拒这一轮：那会在 wfRunNow 的链上断掉 POST，把「保证流程跑通」改成跑不通")
	}
	if got := strings.Count(pre, "wfCandGapSentence(d.missing || [])"); got != 1 {
		t.Errorf("执行前那一眼现算缺项 %d 处，应为 1：0 处就是「执行时提示」那一半没落地，只有保存时才说", got)
	}
	if got := strings.Count(pre, "wfCandSay("); got != 3 {
		t.Errorf("执行前那一眼的落点 %d 次，应为 3（盘上没档案 / 缺几格 / 读不出来 各一句）：少一档就是把「读不出来」说成「没有」", got)
	}
	run := wfShardWindow(t, host, "function wfRunNow", "wfRunNow")
	if !strings.Contains(run, "wfCanvasHasResume()") {
		t.Error("那一问没看画布上有没有简历节点：只有招聘源的画布也会被告知简历缺项")
	}
	// 聊天录入节点那一轮：POST 多带了 { inputText }（空＝按默认重放）。判据仍钉
	// 「执行前那一问必须排在发运行请求之前」，只是字面跟着新形状走。
	if wfOrder(run, "wfPreflightCandidate()", "return api('POST', '/api/ai/workflows/' + id + '/run', { inputText: text || '' })") < 0 {
		t.Error("发运行请求排在执行前那一问之前：那句话会写在已经点下去的那一轮之后，看着像马后炮")
	}

	// ⑤ 运行记录里坏的那一轮：整行打标（skipped 也算「有问题」），摘要那一列吃报错色。
	if got := strings.Count(host, `' class="wf-run-bad"'`); got != 1 {
		t.Errorf("那一行的打标 %d 处，应为 1：0 处是坏行与正常行同形，2 处是两列各标一遍", got)
	}
	// 运行记录表加了「操作」列，摘要不再是 td:last-child；报错色改挂在 .wf-run-summary 上，
	// 判据跟着类名走，仍钉住「病因那一列要吃报错色」这件事。
	if !strings.Contains(css, ".wf-runs-table tr.wf-run-bad td.wf-run-summary { color: var(--error); }") {
		t.Error("样式里没有整行报错色那一条：病因写在摘要那一列，屏上却与正常行同色（口径②）")
	}
}
