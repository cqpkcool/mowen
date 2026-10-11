package web

// 「Qdrant 管理」这条跨语言链的契约围栏：菜单项与覆盖面板（index.html/01）↔ 前端逻辑
// （app.js/12e）↔ 样式（style.css/16）↔ 出口（handler/qdrant_handler.go）↔ 路由声明（routes.go）。
//
// 为什么必须有一整本而不是靠既有的通用围栏：这几层之间没有任何编译期联系，而每一种分叉的症状
// 都恰好是「安静」——id 被改名等于整个功能不接线（一行错都不报），回包键拼错等于那一格永远空着，
// 覆盖范围写错等于面板左缘压住图标条。通用格子（分片命名、行数闸门、死代码、路由表同步）各管一段，
// 没有一条认得「这块面板」这件事。
//
// 判据一律成对写：先钉「该在的在」，再钉「不该在的不在」。后者在这一族里更值钱，因为它守的是
// 用户已经拍掉的东西——网页上传、删库、建库入口都不属于这块面板，而「顺手加一个」在下一轮就会
// 变成第二条需要被拍掉的路。

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	qdrantShard   = "static/split/app.js/12e-qdrant-admin.js"
	qdrantCSSFile = "static/split/style.css/16-qdrant-panel.css"
	qdrantHandler = "handler/qdrant_handler.go"
	qdrantLocalGo = "../kb/qdrant/local.go"
	qdrantBase    = "/api/ai/qdrant/"
)

// TestQdrantShardsAreActuallyConcatenated 最前面这一格管的是「这套东西真的在对外那份文件里吗」。
//
// 分片体系按文件名升序拼接，命名不合规（缺扩展名、前缀撞号）的那一份会被整个跳过——
// 于是所有「分片里有没有那句」的断言都会绿着读一份根本没被打包的文件。
func TestQdrantShardsAreActuallyConcatenated(t *testing.T) {
	for _, c := range []struct{ target, needle string }{
		{"app.js", "function qdrantOpenPanel()"},
		{"style.css", ".qdrant-panel {"},
		{"index.html", `id="qdrantPanel"`},
	} {
		blob := readStatic(t, c.target)
		if !strings.Contains(blob, c.needle) {
			t.Errorf("装配后的 %s 里没有 %s：那份分片没被拼进来（命名或顺序不对）", c.target, c.needle)
		}
	}
	if _, err := os.Stat(filepath.Join("static", "split", "app.js", "12e-qdrant-admin.js")); err != nil {
		t.Fatalf("分片不在了：%v", err)
	}
}

// TestQdrantEndpointAgreesAcrossJsHandlerAndRouteTable 三个动词的完整路径在四处各有出处，
// 任何一处漂移的界面表现都是「按下去 404」或「面板永远读不到数」。
//
// 前端那一路是拼出来的（`'/api/ai/qdrant/' + action`），所以按调用形状分三段钉：
// 只 Contains 整串会被拼接口径盖住——把 start 改错时 stop 那条照样让围栏绿着。
func TestQdrantEndpointAgreesAcrossJsHandlerAndRouteTable(t *testing.T) {
	js := readRepoFile(t, qdrantShard)
	src := readRepoFile(t, qdrantHandler)
	table := readRepoFile(t, "routes.go")

	if !strings.Contains(js, "api('GET', '"+qdrantBase+"status'") {
		t.Errorf("分片里没有 GET 状态那一句调用")
	}
	if !strings.Contains(js, "api('POST', '"+qdrantBase+"' + action)") {
		t.Error("分片里的动作调用不是拼前缀那一种（换成两条整串路径时这条围栏要一起改）")
	}
	// 拼前缀只有在两枚动作字面都成立时才等价于完整路径
	for _, act := range []string{"qdrantAct('start')", "qdrantAct('stop')"} {
		if !strings.Contains(js, act) {
			t.Errorf("分片里没有 %s：拼出来的路径少了这一支，按下去是 404", act)
		}
	}
	for _, p := range []string{"status", "start", "stop"} {
		full := qdrantBase + p
		if !strings.Contains(table, `"`+full+`"`) {
			t.Errorf("RouteTable 没有 %s —— 这条路由没登记，功能地图与真路由就会分叉", full)
		}
		want := `r.` + map[string]string{"status": "Get", "start": "Post", "stop": "Post"}[p] + `("` + full + `"`
		if !strings.Contains(src, want) {
			t.Errorf("handler 没有 %s：RouteTable 声明了却没人注册", want)
		}
	}
	// 反向：出口只有这五条。多一条就是多一个没被拍掉的动作面（删库、建库、上传都属此列）。
	// 第五条（collection-points，GET）是 2026-10-11 用户裁定的「点集合名看向量点样例」读口：
	// 纯读、与 status 同档可任意频率打，不算动作面。
	if n := strings.Count(src, "r.Get(\"") + strings.Count(src, "r.Post(\""); n != 5 {
		t.Errorf("handler 注册了 %d 条路由，期望恰好 5 条（读状态 + 起 + 停 + 删集合 + 读集合点样例）", n)
	}
}

// TestKbInfoCollectionDeleteEndpointIsWired 库信息格（agentloop.js/02c，不是主框架 12e 面板）
// 新增的「删除未使用集合」入口，必须三处同源：02c 分片调用、handler 注册、路由表登记；
// 而主框架 12e 分片不得出现它（那一面只管看集合与起停，删集合不归它，见 TestQdrantUnauthorizedFacesStayOut）。
//
// 动词是 POST 而非 DELETE：DeleteCollection 是受控的「删一个指定名字」，不需要幂等覆盖语义，
// 而 DELETE 字面被那一条围栏禁在 qdrantHandler / 12e 分片之外。
func TestKbInfoCollectionDeleteEndpointIsWired(t *testing.T) {
	const delBase = qdrantBase + "collection-delete"
	js02c := readRepoFile(t, "static/split/agentloop.js/02c-kb-manage-panel.js")
	src := readRepoFile(t, qdrantHandler)
	table := readRepoFile(t, "routes.go")
	js12e := readRepoFile(t, qdrantShard)

	if !strings.Contains(js02c, "api('POST', '"+delBase+"'") {
		t.Errorf("02c 分片没有调用 %s（库信息格删集合入口缺失）", delBase)
	}
	if !strings.Contains(src, `r.Post("`+delBase+`"`) {
		t.Errorf("handler 没有注册 %s", delBase)
	}
	if !strings.Contains(table, `"`+delBase+`"`) {
		t.Errorf("路由表没有 %s —— 功能地图与真路由分叉", delBase)
	}
	if strings.Contains(js12e, "collection-delete") {
		t.Errorf("主框架 12e 分片出现了 collection-delete：删集合入口不该出现在那一面板上")
	}
}

// TestQdrantProjectedKeysAndShardReadsAreTheSameSet 回包键与前端取值的键必须是**同一集合**。
//
// 两个方向各有各的症状：前端读了后端没投影的键 = 那一格静默空着；后端投影了前端不读的键 =
// 面板上少一格读数而读代码的人以为它有（这条更隐蔽，因为回包一切正常）。
func TestQdrantProjectedKeysAndShardReadsAreTheSameSet(t *testing.T) {
	js := readRepoFile(t, qdrantShard)
	src := readRepoFile(t, qdrantHandler)

	_, body := cutAt(t, src, "func readingJSON", "readingJSON 投影函数")
	put := regexp.MustCompile(`Put\("([a-zA-Z][a-zA-Z0-9]*)"`)
	projected := map[string]bool{}
	for _, m := range put.FindAllStringSubmatch(body, -1) {
		projected[m[1]] = true
	}
	if len(projected) < 14 {
		t.Fatalf("从 readingJSON 只认出 %d 个键（11 个读数 + 5 个集合行），判据本身已经烂掉", len(projected))
	}

	read := regexp.MustCompile(`\b(?:info|d|qdrantInfo|c)\.([a-zA-Z][a-zA-Z0-9]*)\b`)
	found := map[string]bool{}
	for _, m := range read.FindAllStringSubmatch(js, -1) {
		found[m[1]] = true
	}
	if len(found) < 14 {
		t.Fatalf("从分片只认出 %d 个取值键，判据本身已经烂掉：%v", len(found), sortedKeys(found))
	}
	for k := range found {
		if !projected[k] {
			t.Errorf("分片读了 .%s，但 readingJSON 没投影它（回包缺这个键，那一格永远空着）", k)
		}
	}
	for k := range projected {
		if !found[k] {
			t.Errorf("readingJSON 投了 .%s 却没有一处前端读它（面板上并没有这一格，别以为它在）", k)
		}
	}
}

// TestQdrantPanelIdsTheShardQueriesAllExist 双向：分片取的每个 id 都得在 DOM 里，
// 面板区块里的每个 id 都得被分片取到（留一枚没人取的 = 那一格永远不会变）。
//
// 「取到」有两条通道都要认：直接 `$('#id')`，和走 qdrantFill('#id', 值) 那枚唯一漏斗——
// 读数那五格全经它落笔，只认前一种写法会把这五格误判成没人取。认两条的同时把漏斗本身钉死：
// 它必须只有一处、只写 textContent，否则同一格就有了第二个出口，「值缺席写『—』」那条规矩会漏。
func TestQdrantPanelIdsTheShardQueriesAllExist(t *testing.T) {
	js := readRepoFile(t, qdrantShard)
	html := readStatic(t, "index.html")

	queried := map[string]bool{}
	for _, m := range regexp.MustCompile(`\$\('#([A-Za-z0-9_-]+)'\)`).FindAllStringSubmatch(js, -1) {
		queried[m[1]] = true
	}
	for _, m := range regexp.MustCompile(`qdrantFill\('#([A-Za-z0-9_-]+)'`).FindAllStringSubmatch(js, -1) {
		queried[m[1]] = true
	}
	if len(queried) < 12 {
		t.Fatalf("分片只认出 %d 枚 id，判据本身已经烂掉：%v", len(queried), sortedKeys(queried))
	}
	for id := range queried {
		if !strings.Contains(html, `id="`+id+`"`) {
			t.Errorf("分片取的是 #%s，页面里没有这个 id（整块功能静默不接线）", id)
		}
	}
	_, funnel := cutAt(t, js, "function qdrantFill(sel, val) {", "读数那唯一漏斗")
	funnel, _ = cutAt(t, funnel, "\n  }", "漏斗收尾")
	if n := strings.Count(funnel, "$(sel)"); n != 1 {
		t.Errorf("漏斗里 $(sel) 出现 %d 次，期望 1 次", n)
	}
	if n := strings.Count(funnel, "textContent"); n != 1 {
		t.Errorf("漏斗里 textContent 出现 %d 次，期望 1 次（两个出口就会各写一套缺省）", n)
	}
	if n := strings.Count(js, "$(sel)"); n != 1 {
		t.Errorf("整个分片有 %d 处拿变量当选择器，期望只有漏斗那 1 处（第二处就是第二个落笔出口）", n)
	}
	// 面板那一段（从 section 起到 /layout 为止）里的 id 必须全被取到
	_, panel := cutAt(t, html, `<section class="qdrant-panel"`, "Qdrant 覆盖面板区块")
	panel, _ = cutAt(t, panel, "</section><!-- /layout -->", "layout 收尾注释")
	inDom := regexp.MustCompile(`id="(qp[A-Za-z0-9_-]+|qdrantPanel)"`).FindAllStringSubmatch(panel, -1)
	if len(inDom) < 10 {
		t.Fatalf("面板区块只认出 %d 个 id，判据本身已经烂掉", len(inDom))
	}
	for _, m := range inDom {
		if !queried[m[1]] {
			t.Errorf("面板里有 #%s，但分片从不取它（那一格永远不会被更新）", m[1])
		}
	}
}

// TestQdrantCoverageIsExpressedByGridNotBySecondCopyOfTheRailWidth 覆盖范围只能用网格表达。
//
// 「图标条右侧一直到窗口右缘」这一句的真值住在 .layout 的 grid-template-columns 里；
// 在这份 CSS 再写一遍 42px 就成了第二份，两处一起改才对得齐。分叉的表现看得见但改不动：
// 面板左缘压住图标条半截，或右侧露出一条旧界面。
//
// 四条声明是一件事的四半，少一条就换形状（headless 实测过缺的那几种）：
//   · position:absolute —— 承重。在流时它抢下第 1 行第 2 列到末列那整片格子，同容器的左栏与中栏
//     被自动摆放推进隐式行，于是「覆盖」只剩上半屏（583/860 那一次就是这么来的）；
//   · inset:0 与 grid-row: 1 / -1 —— 竖着到底的那一半；缺了就是一块悬在中间的面板；
//   · grid-column: 2 / -1 —— 从图标条右侧起的那一半，也是 42 只有唯一一个出处的表达法。
func TestQdrantCoverageIsExpressedByGridNotBySecondCopyOfTheRailWidth(t *testing.T) {
	css := readRepoFile(t, qdrantCSSFile)
	_, rule := cutAt(t, css, ".qdrant-panel {", "面板默认那条规则")
	rule, _ = cutAt(t, rule, "\n}", "规则收尾花括号")
	for _, need := range []string{
		"display: none;", "position: absolute;", "grid-row: 1 / -1;", "grid-column: 2 / -1;", "inset: 0;",
	} {
		if !strings.Contains(rule, need) {
			t.Errorf("面板默认规则缺 %s（覆盖范围就不再是「图标条右侧到窗口右缘、竖着到底」）", need)
		}
	}
	if !strings.Contains(css, ".qdrant-panel.active { display: flex; }") {
		t.Error("显形那一条不是 display:flex：面板里的 flex 布局会整个塌掉")
	}
	if n := strings.Count(css, "42px"); n != 0 {
		t.Errorf("面板 CSS 里出现了 %d 处 42px：图标条宽度就有了第二个出处", n)
	}
	// 反向：面板节点必须真的住在 .layout 里（在 col-mid 收尾之后、layout 收尾之前）。
	// 挂到 body 下面就变成「盖住顶栏」，那是另一个形状，得另写一套 --topbar-h。
	html := readStatic(t, "index.html")
	_, afterMid := cutAt(t, html, "</section><!-- /col-mid -->", "中栏收尾注释")
	if strings.Index(afterMid, `id="qdrantPanel"`) < 0 {
		t.Fatal("面板区块不在 col-mid 之后：它不是 .layout 的子节点")
	}
	before, _ := cutAt(t, afterMid, "</section><!-- /layout -->", "layout 收尾注释")
	if strings.Contains(before, "<aside") || strings.Contains(before, `class="col `) {
		t.Error("面板区块排在了某个栏之后以外的位置（闭合顺序一变，网格列就落到别处）")
	}
}

// TestQdrantCloseIsItsOwnLayer Esc 与关闭按钮两条路都得只收这一层。
//
// 关键那一格是 stopPropagation：bindModals 在 document 的**冒泡**阶段挂了「Esc 把所有 modal 全关」，
// 这块面板不是 .modal，不截断就会一次按下关掉两层。
func TestQdrantCloseIsItsOwnLayer(t *testing.T) {
	js := readRepoFile(t, qdrantShard)
	for _, need := range []string{
		"if (e.key === 'Escape' && panel && panel.classList.contains('active'))",
		"e.stopPropagation();",
		"}, true);",
	} {
		if !strings.Contains(js, need) {
			t.Errorf("Esc 那一段缺 %s（capture 阶段 + 截断冒泡 + 只在显形时接手，三条少一条就是双层关闭或按了没反应）", need)
		}
	}
	if !strings.Contains(js, "qdrantCloseBtn.addEventListener('click', qdrantClosePanel)") {
		t.Error("关闭那枚按钮没接到关闭函数上")
	}
	if !strings.Contains(js, "panel.classList.add('active')") || !strings.Contains(js, "panel.classList.remove('active')") {
		t.Error("显形/收起不是同一枚 class 的加与删（两块面板就会各自记一份开合状态）")
	}
	// 反向：这块面板不许带 modal 类，否则它会被那套通用弹窗生命周期一起管走
	if strings.Contains(readRepoFile(t, qdrantCSSFile), ".qdrant-panel.modal") {
		t.Error("面板复用了 .modal 类：它会跟着所有弹窗一起被 Esc 清掉")
	}
	html := readStatic(t, "index.html")
	_, head := cutAt(t, html, `id="qdrantPanel"`, "面板节点")
	if strings.Contains(first60(head), "modal") {
		t.Error("面板节点带了 modal 类名")
	}
}

// TestQdrantActionsAreUserInitiatedOnly 起与停改的是这台机器上的进程：读挂在菜单展开上，
// 写只在按钮点击里。页面加载时自启一个向量库，等于每个访问者都被静默改了本机进程。
func TestQdrantActionsAreUserInitiatedOnly(t *testing.T) {
	js := readRepoFile(t, qdrantShard)
	if strings.Contains(js, "addEventListener('DOMContentLoaded'") || strings.Contains(js, "window.addEventListener('load'") {
		t.Fatal("分片里出现了加载期监听：起/停必须由用户动作发起")
	}
	if n := strings.Count(js, "api('POST'"); n != 1 {
		t.Errorf("分片里有 %d 处 POST，只该有 1 处（qdrantAct 那一条）", n)
	}
	getAt := strings.Index(js, "api('GET'")
	postAt := strings.Index(js, "api('POST'")
	openAt := strings.Index(js, "function qdrantOpenPanel()")
	if getAt < 0 || postAt < 0 || openAt < 0 {
		t.Fatalf("读/写/开面板缺一环：GET=%d POST=%d 开面板=%d", getAt, postAt, openAt)
	}
	if postAt < getAt {
		t.Error("写请求的代码出现在读之前：这一族的顺序是「先问，再按」")
	}
	// 开面板必须「先画旧读数、再发读」，否则面板打开的一瞬间是一屏「—」
	paintAt := strings.Index(js[openAt:], "qdrantPaint();")
	askAt := strings.Index(js[openAt:], "qdrantAsk();")
	if paintAt < 0 || askAt < 0 || paintAt > askAt {
		t.Errorf("开面板里 qdrantPaint 没有排在 qdrantAsk 之前（got paint=%d ask=%d）", paintAt, askAt)
	}
	// 读只有 qdrantAsk 一处；动作失败后补的那一次是「再问一遍」，不是第二处字面量
	if n := strings.Count(js, "api('GET'"); n != 1 {
		t.Errorf("分片里有 %d 处 GET 字面量，期望 1 处（唯一出处是 qdrantAsk）", n)
	}
	if !strings.Contains(js, "return qdrantAsk();") {
		t.Error("起/停失败后没有再问一次状态（面板会停在动作前那一眼）")
	}
	// 成功路径直接用动作的回包当最新读数：补一次 GET 会读到「进程在但 /readyz 还不响」的中间态
	if !strings.Contains(js, "qdrantInfo = d || null;") {
		t.Error("起/停的回包没有直接当作最新读数（面板会画成动作前的那一眼）")
	}
}

// TestQdrantOwnershipSentenceIsOneSource 「这不是本程序拉起的」这句话在面板的状态文案里；
// 按「停止」时拿到的解释来自实现类 StopAny 的映像名闸（2026-10-11 用户裁定面板按下去要真的停，
// handler 不再自设 409）。归属这一格与拒绝那一格的解释必须同源，否则按下去给出的说明
// 与看得见的那行字会各说一套。
func TestQdrantOwnershipSentenceIsOneSource(t *testing.T) {
	js := readRepoFile(t, qdrantShard)
	src := readRepoFile(t, qdrantHandler)
	localSrc := readRepoFile(t, qdrantLocalGo)
	const phrase = "不是本程序"
	// 判据住在实现类：netstat/tasklist 反查 + 映像名闸，认准 qdrant 才代停。
	for _, needle := range []string{"listeningPidsOn", "processImageNameOf", "qdrant.exe", "不代停"} {
		if !strings.Contains(localSrc, needle) {
			t.Errorf("kb/qdrant/local.go 里没有 %q —— StopAny 的「认准了才代停」闸不完整，盲杀别人进程的那条路就开了", needle)
		}
	}
	if !strings.Contains(localSrc, "func (l *Local) Stop(") {
		t.Error("退出路径那个 Stop 不见了：Service.Close 必须只能收自己的孩子，不能顺手带走外部实例")
	}
	if !strings.Contains(js, phrase+"拉起的") {
		t.Errorf("面板状态文案里没有 %q（归属这一格与后端那句分叉）", phrase)
	}
	// handler 不得自己再判归属：HTTP 层再挡一道，「按下去真的停」就又变成 409 了
	if strings.Contains(src, "l.Owned(); !ours") {
		t.Error("stopRoute 又开始先问 Owned() 了：判据搬进了实现类，HTTP 层再挡一道就是第二个出处")
	}
	if strings.Contains(js, "/owned") || strings.Contains(js, "Owned()") {
		t.Error("分片自己拼了一份归属判断（判据就有了第二个出处）")
	}
}

// TestQdrantMenuEntryIsAlwaysDrawn 与开机自启那一行相反，这一项**不**按能力收起。
//
// 理由要说清楚：起停对任何形态都是「那一个 exe 在这台机器上跑不跑得起」，
// 走不通时后端一定给一句原因（未装配 / 不在盘上 / 端口已被占用），三种都是看得见的实话。
// 藏掉它的代价才是沉默失败——用户不知道这件事归谁管。
func TestQdrantMenuEntryIsAlwaysDrawn(t *testing.T) {
	html := readStatic(t, "index.html")
	_, after := cutAt(t, html, `id="tsMenuQdrant"`, "Qdrant 菜单项")
	if strings.HasPrefix(after, ` style="display:none;"`) {
		t.Fatalf("菜单项默认收起了（实得 %q）：这一项的口径是常驻，读不到时也画", first60(after))
	}
	if !strings.Contains(html, `id="tsMenuQdrantLabel">Qdrant 管理<`) {
		t.Error("菜单项那句字面不是「Qdrant 管理」")
	}
	js := readRepoFile(t, qdrantShard)
	if strings.Contains(js, "item.style.display = 'none'") {
		t.Error("分片里有把整项收起的代码：这一项不按能力隐藏")
	}
}

// TestQdrantUnauthorizedFacesStayOut 拍掉过的面不许被「顺手加一个」带回来。
//
// 判据是 ASCII 的那几种写法（DELETE / upload / create-collection），中文词只当补充：
// 中文文案里「删」字会出现在解释性句子里，拿它当禁令会一天到晚误报。
func TestQdrantUnauthorizedFacesStayOut(t *testing.T) {
	for _, f := range []string{qdrantShard, qdrantHandler, "static/split/index.html/01-head-layout"} {
		blob := readRepoFile(t, f)
		for _, banned := range []string{"'DELETE'", "\"DELETE\"", "r.Delete(", "api('PUT'", "upload", "Upload"} {
			if strings.Contains(blob, banned) {
				t.Errorf("%s 里出现了 %q：这块面板只管进程与看集合，删库/建库/上传都不归它", f, banned)
			}
		}
	}
}

// TestQdrantStatusIsPureRead 状态那条路由不许动进程：它可以被任意频率打（菜单每展开一次），
// 而起停一次都不该在 GET 里发生。
func TestQdrantStatusIsPureRead(t *testing.T) {
	src := readRepoFile(t, qdrantHandler)
	_, body := cutAt(t, src, "func (h *QdrantHandler) statusRoute", "statusRoute")
	body, _ = cutAt(t, body, "\nfunc ", "下一个函数")
	for _, banned := range []string{".Start(", ".Stop(", ".Owned("} {
		if strings.Contains(body, banned) {
			t.Errorf("statusRoute 里出现了 %s：纯读的那条路由有了副作用", banned)
		}
	}
	if !strings.Contains(body, ".Status(c.R.Context())") {
		t.Error("statusRoute 没有把请求上下文递给 Status()（用户点了停止，扫描那一路却收不到取消）")
	}
}
