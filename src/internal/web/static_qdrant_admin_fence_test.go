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
// 用户已经拍掉的东西——网页上传与 PUT/DELETE 动词不属于这一族，而「顺手加一个」在下一轮就会
// 变成第二条需要被拍掉的路。（2026-10-12 那次裁定把「建库」从禁面放了出来，形状是 POST
// collection-create + 一道逐字输入的清空确认；其余仍然在闸外，见 TestQdrantUnauthorizedFacesStayOut。）
//
// 同日第二次改判（用户拿着「库信息」那一格的截图说「把这块面板按它实现」）：主框架 12e 那块面板
// 现在与画布侧 02d 同权——统计卡片、复制、只读探测、建/清/删集合、集合详情与向量点翻页全都有。
// 于是围栏的形状从「一面读 + 一面读写」变成「两面读写，各画一份」：
//   · 这一本数的是**那块面板自己**（面板 id、覆盖几何、Esc 那层、起停的发起面、归属那句话、读数键表），
//     原本钉「12e 碰不到写出口」的几格反过来钉「12e 也碰得到，且每面各只有一处调用」；
//   · 集合管理那批出口在两位读者手里的对账（键↔读双向、格子有人画、动作有分支、游标不是页码算术、
//     属性转义、危险动作的门槛）搬到了 static_qdrant_kb_collection_fence_test.go——
//     **不共享代码就意味着每一半都要各数一遍**，否则改了 12e 那一份的键名，全仓没有一处会红。
//
// 同日第三次改判（用户拿这块面板的再一张截图，红框圈住 header 那一条，说「删了，按图二实现」）：
// **整面按画布侧「库信息」那一格重画**——状态行与刷新/启动/停止三枚钮从 header 退场，读数从五格
// （服务地址/本机程序/版本/进程/自动拉起）并成三行（地址端口 / 向量服务 / 自动拉起），动作挂回自己那一行
//（copy-server / probe / qd-toggle / qd-refresh 四枚都住在读数行里），起与停合成一枚按 reachable 换面文的钮。
// 三件事由此变成这一族要守的形状：
//   · 「本机程序 / 版本 / 进程」三格没了界面读者 ⇒ exePath、exePresent、startedAtMs 换读者登记
//     （见下面那张 qdrantKeysWithNoFaceReader），并在 e2e 那本套件里逐条点名，没人点就红；
//   · header 那一条不许「顺手加回来」⇒ id 点名表收成四枚，越线的那一枚在两个方向上各红一次；
//   · × 与 Esc 一律保留（覆盖面板没有第二个出口），自动拉起并成第三行留着（§8.15 那条「加了旋钮
//     就要面板看得见」在这块面板上只剩这一个界面出口）。
//
// 那一本是从这一本分出来的（同一天，两批改判把这一族撑到 1,254 行，越过了体量围栏那把 1,000 行的尺）。

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	qdrantShard   = "static/split/app.js/12e-qdrant-admin.js"
	// 标签栏那一片：这块面板的显形/收起与「切回来重拉读数」从 2026-10-29 起住在这里（WORK_TABS 的 qdrant 那一条）。
	qdrantTabsShard = "static/split/app.js/12f-work-tabs.js"
	qdrantCSSFile = "static/split/style.css/16-qdrant-panel.css"
	qdrantHandler = "handler/qdrant_handler.go"
	qdrantLocalGo = "../kb/qdrant/local.go"
	qdrantBase    = "/api/ai/qdrant/"
	// 那本真机套件是这一族唯一「有浏览器、有真进程、有真数据根」的读者。上面那条键表需要它当
	// 第三个读者来对账（面板那三格退场后，exePath 那一族的取证只剩这里）。
	qdrantE2EVerify = "../../../e2e/verify_qdrant_admin.js"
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

// TestQdrantEndpointAgreesAcrossJsHandlerAndRouteTable 每一条出口的完整路径在四处各有出处，
// 任何一处漂移的界面表现都是「按下去 404」或「面板永远读不到数」。
//
// 前端那一路是拼出来的（`'/api/ai/qdrant/' + action`），所以按调用形状分三段钉：
// 只 Contains 整串会被拼接口径盖住——把 start 改错时 stop 那条照样让围栏绿着。
//
// 底下那张表把**十条**都过一遍路由表与 handler 注册行（动词也钉）：库信息族那五条的调用者在
// agentloop.js/02d，不在本分片里，所以那一路只能从「出口侧」判等。少登记一行的症状从来不是报错，
// 而是面板上那枚按钮点了没反应——404 到了前端 catch 里就只剩一句看不出原因的失败。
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
	for _, r := range []struct{ path, verb, upper string }{
		{"status", "Get", "GET"}, {"start", "Post", "POST"}, {"stop", "Post", "POST"},
		{"collection-delete", "Post", "POST"}, {"collection-points", "Get", "GET"},
		{"collection-detail", "Get", "GET"}, {"collection-create", "Post", "POST"},
		{"collection-clear", "Post", "POST"}, {"points-delete", "Post", "POST"},
		{"probe", "Post", "POST"},
	} {
		full := qdrantBase + r.path
		if !strings.Contains(table, `{"`+r.upper+`", "`+full+`"`) {
			t.Errorf("RouteTable 没有 %s %s —— 这条路由没登记，功能地图与真路由就会分叉", r.upper, full)
		}
		want := `r.` + r.verb + `("` + full + `"`
		if !strings.Contains(src, want) {
			t.Errorf("handler 没有 %s：RouteTable 声明了却没人注册", want)
		}
	}
	// 反向：出口只有这十条。多一条就是多一个没被拍掉的动作面（网页上传、按名字批量清库都属此列）。
	// 这十条的形状是 2026-10-12 用户裁定后定下来的：
	//   · 三条纯读 GET（status / collection-detail / collection-points）——同档「可被任意频率打」；
	//   · 六条写 POST（start / stop / collection-delete / collection-create / collection-clear /
	//     points-delete）——建集合与清空是那一批新开的面，清空另有一道逐字输入闸（在 handler）；
	//   · 一条 POST probe——它一个字都不写，走 POST 只是为了带地址的请求体不进访问日志。
	// 想动这张表，先改这一句的裁定，再改代码：反着来的话，这条围栏就只是在钉住旧决定。
	if n := strings.Count(src, "r.Get(\"") + strings.Count(src, "r.Post(\""); n != 10 {
		t.Errorf("handler 注册了 %d 条路由，期望恰好 10 条（读 3 + 写 6 + 探 1，见上面的裁定）", n)
	}
}

// TestKbInfoCollectionDeleteEndpointIsWired 「删除未使用集合」这一枚入口，必须三处同源：
// 画布侧 02d 调用、handler 注册、路由表登记；而主框架 12e 那一面**也**要按得动它
// （2026-10-12 第二次改判：两块面板同权，那块面板不再只是「看集合与起停」）。
//
// 两面各只有一处调用：同一条纪律换了对象——原本数的是「整个画布侧只有一处」，现在多了一块面板，
// 尺子就改成「每一面各一处」。同一面里两处写才是真危险（点一次删两回，第二回拿到的是
// 「集合不存在」那种读不出意思的 400）。
//
// 动词是 POST 而非 DELETE：DeleteCollection 是受控的「删一个指定名字」，不需要幂等覆盖语义，
// 而 DELETE 字面被那一条围栏禁在 qdrantHandler / 12e 分片之外。
//
// 调用者住哪一片跟着 2026-10-12 那一刀搬了一次：库信息族从 agentloop.js/02c 进 02d（体量围栏）。
// 这里读两片拼接，判据「只有一个调用处」才跨片成立。
func TestKbInfoCollectionDeleteEndpointIsWired(t *testing.T) {
	const delBase = qdrantBase + "collection-delete"
	js := readRepoFile(t, "static/split/agentloop.js/02c-kb-manage-panel.js") +
		"\n" + readRepoFile(t, "static/split/agentloop.js/02d-kb-collection-admin.js")
	src := readRepoFile(t, qdrantHandler)
	table := readRepoFile(t, "routes.go")
	js12e := readRepoFile(t, qdrantShard)

	if !strings.Contains(js, "api('POST', '"+delBase+"'") {
		t.Errorf("库信息族没有调用 %s（删集合入口缺失）", delBase)
	}
	// 反向：整个画布侧只有一处调用它。两处写就把「点一次删两回」变成静默可能。
	if n := strings.Count(js, delBase); n != 1 {
		t.Errorf("库信息族里 %s 出现 %d 次，期望恰好 1 次（同一个动作有两个出口就会有一处先漂）", delBase, n)
	}
	if !strings.Contains(src, `r.Post("`+delBase+`"`) {
		t.Errorf("handler 没有注册 %s", delBase)
	}
	if !strings.Contains(table, `"`+delBase+`"`) {
		t.Errorf("路由表没有 %s —— 功能地图与真路由分叉", delBase)
	}
	if strings.Contains(js12e, delBase) {
		t.Errorf("主框架 12e 里出现了整串 %s：那一面走 qpPost 漏斗（前缀 + 路径名），拼整串就是第二条出口", delBase)
	}
	// 反向：那一面必须真递得出这个名字。0 次 = 那块面板上没有删除入口（用户按截图要的那一格没了）。
	if n := strings.Count(js12e, "'collection-delete'"); n != 1 {
		t.Errorf("12e 里递出 'collection-delete' %d 次，期望恰好 1 次（0 次＝那一面没有删除入口，2 次＝同一个动作两个出口）", n)
	}
}

// TestQdrantProjectedKeysAndShardReadsAreTheSameSet 回包键与前端取值的键必须是**同一集合**。
//
// 两个方向各有各的症状：前端读了后端没投影的键 = 那一格静默空着；后端投影了前端不读的键 =
// 面板上少一格读数而读代码的人以为它有（这条更隐蔽，因为回包一切正常）。
//
// 例外那张表是 2026-10-12 第三次改判留下的：面板整面按画布侧「库信息」那一格重画时，
// 「本机程序 / 版本 / 进程」三格退场，exePath、exePresent、startedAtMs 从此**没有任何界面读者**
// （02d 那一面读的是数据目录，不是这三格）。这三格不是可以顺手删掉的冗余 —— e2e 那本套件
// 拿它们当「装配那句 kbConf.DataRoot 真递到了实现类」的唯一取证（exePath 必须落在**这一次服务**
// 自己的数据根下），删了投影就等于把那条承重判据一起删。所以这里不是放过，而是**换个读者登记**：
// 每一条都必须在 e2e 里被点名，没人点就红。
var qdrantKeysWithNoFaceReader = map[string]string{
	"exePath":     "exePath",
	"exePresent":  "exePresent",
	"startedAtMs": "startedAtMs",
}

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
		t.Fatalf("从 readingJSON 只认出 %d 个键（11 个读数 + autoStart + 5 个集合行），判据本身已经烂掉", len(projected))
	}

	read := regexp.MustCompile(`\b(?:info|d|qdrantInfo|c)\.([a-zA-Z][a-zA-Z0-9]*)\b`)
	found := map[string]bool{}
	for _, m := range read.FindAllStringSubmatch(js, -1) {
		found[m[1]] = true
	}
	if len(found) < 11 {
		t.Fatalf("从分片只认出 %d 个取值键，判据本身已经烂掉：%v", len(found), sortedKeys(found))
	}
	for k := range found {
		if !projected[k] {
			t.Errorf("分片读了 .%s，但 readingJSON 没投影它（回包缺这个键，那一格永远空着）", k)
		}
	}
	e2e := readRepoFile(t, qdrantE2EVerify)
	for k := range projected {
		if found[k] {
			continue
		}
		why, noFace := qdrantKeysWithNoFaceReader[k]
		if !noFace {
			t.Errorf("readingJSON 投了 .%s 却没有一处前端读它（面板上并没有这一格，别以为它在）", k)
			continue
		}
		// 反过来也要有牙：登记过的这三格若哪天连 e2e 都不点了，它就是真死键，该从投影里删掉，
		// 而不是留在这里靠一张例外表长期免检。
		if !strings.Contains(e2e, why) {
			t.Errorf("键 %s 免检的理由（e2e 里点名读它）已经不成立：%s 里没有 %q", k, qdrantE2EVerify, why)
		}
	}
}

// TestQdrantAutoStartCellHasOneFunnelAndThreeStates 「启动时自动拉起」那一格（2026-10-12 随
// ai.kb.autoStart 那枚旋钮一起加）钉三条，各挡一种上面那把键表抓不到的形状：
//
//   - **七个出口全走 statusJSON 那一个漏斗**。漏一个出口（或有人新加一条出口时直接 c.Ok(readingJSON(...))）
//     的症状不是那一格空着，而是它**在按完按钮之后退回「—」**：回包里没这一格，而配置一个字都没变。
//     键表对账抓不到这一形——autoStart 明明在表里，只是某一包没带着它走。
//   - **值来自配置**。要是哪天把它塞进 LocalReading 让实现类投（第二个出处），双向键表照样绿，
//     而未装配那条路上的 unavailableLocal 手里没有配置、只能恒答「关」，恰好说反。
//   - **界面按三态读**：true 与 false 各一句，缺席才是「—」。少了那一枚 `=== false`，
//     「后端没说到」和「后端说这次不动它」在屏幕上长成同一句话，而这一族最贵的就是这种合并。
func TestQdrantAutoStartCellHasOneFunnelAndThreeStates(t *testing.T) {
	src := readRepoFile(t, qdrantHandler)
	js := readRepoFile(t, qdrantShard)

	if n := strings.Count(src, "c.Ok(readingJSON("); n != 0 {
		t.Errorf("有 %d 处出口绕过 statusJSON 直接投读数：那些回包不带 autoStart，按完那枚按钮那一格就退回「—」", n)
	}
	// 漏斗被走到的次数＝七条读数出口（状态 / 起 / 停 / 建集合 / 清空 / 删集合 / 删点）。
	// 按字面数而不是「数有几个 route」：加第八条出口时忘了走漏斗，这一格必须红，而不是安静地少一条。
	if n := strings.Count(src, "h.statusJSON("); n != 7 {
		t.Fatalf("走 statusJSON 漏斗的出口有 %d 处，期望 7：少一处就是有一包读数不带那一格，多一处是有人把同一份读数投了两遍", n)
	}
	// 两个构造函数（生产的与注入替身的）都必须现取配置，所以是 2 而不是「至少 1」。
	// 只数「在场」会放过其中一处被写成常量 true 的那一版：替身注入那条路根本不带这个字面，
	// 而 handler 用例是直接换未导出字段来量「关掉的样子」——两处都摸不到构造函数，于是全仓无牙，
	// 用户写 ai.kb.autoStart=false 却在面板上永远看见「开」，只有 e2e 那一格才看得见。
	if n := strings.Count(src, "kb.Shared().Config().AutoStart"); n != 2 {
		t.Errorf("读配置现值的那一处出现 %d 次，期望 2（两个构造函数各一次）：少一处就是有一个构造函数把旋钮写成了常量", n)
	}
	if strings.Contains(src, `Put("autoStart", r.`) {
		t.Error("autoStart 改从 LocalReading 投了：读数里没有这一格，它归配置")
	}

	for _, need := range []string{"info.autoStart", "as === true", "as === false", `qdrantFill('[data-qp-info="auto-start"]'`} {
		if !strings.Contains(js, need) {
			t.Errorf("分片里少了 %s：那一行不再分三态（缺席与「关」合并成一句谎），或根本没人取值", need)
		}
	}
	// 格子在 DOM 里必须真存在——上面那条 id 对账只保证「取了」，这一条保证「取到的是看得见的地方」。
	html := readStatic(t, "index.html")
	if !strings.Contains(html, `data-qp-info="auto-start"`) {
		t.Error("页面里没有 [data-qp-info=auto-start] 那一行（分片填的是空气，面板上不会多出这句话）")
	}
}

// TestQdrantPanelIdsTheShardQueriesAllExist 双向：分片取的每个 id 都得在 DOM 里，
// 面板区块里的每个 id 都得被分片取到（留一枚没人取的 = 那一格永远不会变）。
//
// 「取到」有两条通道都要认：直接 `$('#id')`，和走 qdrantFill('#id', 值) 那枚唯一漏斗。
// 认两条的同时把漏斗本身钉死：它必须只有一处、只写 textContent，否则同一格就有了第二个出口，
// 「值缺席写『—』」那条规矩会漏。
//
// 2026-10-12 第三次改判之后 id 只剩四枚（面板容器、信息面、集合表、关闭钮）：读数那几行改按
// data-qp-info 寻址，与统计卡片、那几枚一次性回执、集合面共用同一把尺（也就是与画布侧 02d 同一形状），
// 归 static_qdrant_kb_collection_fence_test.go 的格子表对账。id 一少，「认够 N 枚才算判据没烂」
// 那把尺就没有意义了，所以这里改成**点名列**：面板区块里出现的 id 必须恰好是这几枚。
// 这一改动顺带把那次裁定变成机器可见的 —— header 那条状态行与刷新/启动/停止三枚钮（以及
// 本机程序/版本/进程/原因那四格）不许被「顺手加回来」，加回来就得先改这张表并写下理由。
//
// 2026-10-29 又少一枚：这张面板随维护族一起以标签页打开，自带的 qp-close 退场（出口是标签上那枚 ✕），
// 所以点名表收成三枚。退出这一格的路线是「删掉并写理由」，不是绕开它。
var qdrantPanelDOMIDs = []string{"qdrantPanel", "qpInfo", "qpList"}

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
	// 2026-10-29 标签化后自带的关闭钮退场，这枚下限从 7 落到 6（面板三格 + 菜单三项）。
	if len(queried) < 6 {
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
	inDom := map[string]bool{}
	for _, m := range regexp.MustCompile(`id="(qp[A-Za-z0-9_-]+|qdrantPanel)"`).FindAllStringSubmatch(panel, -1) {
		inDom[m[1]] = true
	}
	if len(inDom) < 3 {
		t.Fatalf("面板区块只认出 %d 个 id，判据本身已经烂掉", len(inDom))
	}
	for _, want := range qdrantPanelDOMIDs {
		if !inDom[want] {
			t.Errorf("面板区块里没有 #%s：结构节点被改名或删除，容器/信息面/集合表少一枚这块面板就不是那个形状了", want)
		}
		if !queried[want] {
			t.Errorf("面板里有 #%s，但分片从不取它（那一格永远不会被更新）", want)
		}
	}
	for id := range inDom {
		if !queried[id] {
			t.Errorf("面板里有 #%s，但分片从不取它（那一格永远不会被更新）", id)
		}
		if !qdrantPanelDOMIDsContains(qdrantPanelDOMIDs, id) {
			t.Errorf("面板区块里多出一枚 #%s：不在点名表里。按 2026-10-12 那次裁定，header 的状态行与起停/刷新三枚钮、"+
				"以及本机程序/版本/进程/原因那四格都已退场，要加回来请先改这张表并写明理由", id)
		}
	}
}

func qdrantPanelDOMIDsContains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// TestQdrantCoverageIsExpressedByGridNotBySecondCopyOfTheRailWidth 覆盖范围只能用网格表达。
//
// 「图标条右侧一直到窗口右缘」这一句的真值住在 .layout 的 grid-template-columns 里；
// 在这份 CSS 再写一遍 42px 就成了第二份，两处一起改才对得齐。分叉的表现看得见但改不动：
// 面板左缘压住图标条半截，或右侧露出一条旧界面。
//
// 四条声明是一件事的四半，少一条就换形状（headless 实测过缺的那几种）：
//
//	· position:absolute —— 承重。在流时它抢下第 1 行第 2 列到末列那整片格子，同容器的左栏与中栏
//	  被自动摆放推进隐式行，于是「覆盖」只剩上半屏（583/860 那一次就是这么来的）；
//	· inset:0 与 grid-row: 1 / -1 —— 竖着到底的那一半（2026-10-30 起标签条搬进顶栏，
//	  工作区只剩一行，覆盖区于是从顶栏下沿一直铺到窗口底）；
//	· grid-column: 2 / -1 —— 从图标条右侧起的那一半，也是 42 只有唯一一个出处的表达法。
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

// TestQdrantCloseIsItsOwnLayer Esc 与标签上那枚关两条路都得只收这一层。
//
// 关键那一格是 stopPropagation：bindModals 在 document 的**冒泡**阶段挂了「Esc 把所有 modal 全关」，
// 这块面板不是 .modal，不截断就会一次按下关掉两层。
//
// 2026-10-29 起面板自带的 ✕ 退场，关的两条路都收进 12f 的 workTabClose('qdrant')（Esc 那一段与
// 标签上的 ✕ 各调一次，收尾住在 WORK_TABS 的 onClose）。显形/收起是 12f 的 workTabShowPanel
// 那一处 classList.toggle —— 本分片再写一遍 add/remove 就是两端各记一份开合状态。
func TestQdrantCloseIsItsOwnLayer(t *testing.T) {
	js := readRepoFile(t, qdrantShard)
	for _, need := range []string{
		"if (e.key === 'Escape' && panel && panel.classList.contains('active'))",
		"e.stopPropagation();",
		"}, true);",
		"workTabClose('qdrant')",
	} {
		if !strings.Contains(js, need) {
			t.Errorf("Esc/关闭那一段缺 %s（capture 阶段 + 截断冒泡 + 只在显形时接手 + 关的是标签，少一条就是双层关闭或按了没反应）", need)
		}
	}
	if strings.Contains(js, "qpCloseBtn") {
		t.Error("分片里还取着 #qpCloseBtn：面板自带的 ✕ 已随标签化退场，出口只剩标签上那枚")
	}
	if strings.Contains(js, "panel.classList.add('active')") || strings.Contains(js, "panel.classList.remove('active')") {
		t.Error("分片自己加/删 active 了：显形与收起只能走 12f 的 workTabShowPanel（两处各记一份开合状态就会有一处先漂）")
	}
	if !strings.Contains(readRepoFile(t, qdrantTabsShard), "classList.toggle('active', on)") {
		t.Error("12f 里没有 .qdrant-panel 的显隐那一处 toggle：这块面板的开合没有出口了")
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
	if n := strings.Count(js, "api('POST'"); n != 2 {
		t.Errorf("分片里有 %d 处 POST 字面量，期望恰好 2 处：起停那一条（qdrantAct）与集合族那一条漏斗（qpPost）。"+
			"第三条就是第二个落笔出口，按下去发两回的就是它", n)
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
	// 开面板必须「先画旧读数、再发读」，否则面板打开的一瞬间是一屏「—」。
	// 2026-10-29 起这一对住在 12f WORK_TABS 的 qdrant.onShow 上（切标签回来也要重拉，放 12e 只覆盖菜单那一条路）。
	tabs := readRepoFile(t, qdrantTabsShard)
	_, onShow := cutAt(t, tabs, "key: 'qdrant'", "qdrant 那条标签定义")
	onShow, _ = cutAt(t, onShow, "\n    }", "定义收尾")
	paintAt := strings.Index(onShow, "qdrantPaint();")
	askAt := strings.Index(onShow, "qdrantAsk();")
	if paintAt < 0 || askAt < 0 || paintAt > askAt {
		t.Errorf("qdrant 标签的 onShow 里 qdrantPaint 没有排在 qdrantAsk 之前（got paint=%d ask=%d）", paintAt, askAt)
	}
	// 读也只有两条字面量：状态那一条（qdrantAsk）与集合面那一条漏斗（qpGet，详情与点页共用它）。
	// 动作失败后补的那一次是「再问一遍」，不是第二处字面量。
	if n := strings.Count(js, "api('GET'"); n != 2 {
		t.Errorf("分片里有 %d 处 GET 字面量，期望恰好 2 处（状态 + 集合面那条漏斗）：多一处就是多一个没人对账的读出口", n)
	}
	if !strings.Contains(js, "return qdrantAsk();") {
		t.Error("起/停失败后没有再问一次状态（面板会停在动作前那一眼）")
	}
	// 成功路径直接用动作的回包当最新读数：补一次 GET 会读到「进程在但 /readyz 还不响」的中间态
	if !strings.Contains(js, "qdrantInfo = d || null;") {
		t.Error("起/停的回包没有直接当作最新读数（面板会画成动作前的那一眼）")
	}
	// 2026-10-12 第三次改判：起与停是**同一枚钮**的两个面文，不是一个 id 两枚钮。
	// 这一族最容易漂的形状是「面文与实发反了」——写着停止却发出 start，按下去什么也没停，
	// 而页面上那一眼看着是对的。所以「画哪一面文」与「发哪一发」必须读同一枚旗子，且两条动作字面都还在。
	toggle := jsPanelFn(t, js, "qpToggleService")
	if n := strings.Count(toggle, "qdrantAct('stop')"); n != 1 {
		t.Errorf("qpToggleService 里 qdrantAct('stop') 出现 %d 次，期望 1 次", n)
	}
	if n := strings.Count(toggle, "qdrantAct('start')"); n != 1 {
		t.Errorf("qpToggleService 里 qdrantAct('start') 出现 %d 次，期望 1 次", n)
	}
	if !strings.Contains(toggle, "qdrantInfo && qdrantInfo.reachable === true") {
		t.Error("那一枚钮发的哪一发不再读 reachable（面文与实发就会各判一次）")
	}
	svc := jsPanelFn(t, js, "qpPaintSvcRow")
	if !strings.Contains(svc, "info && info.reachable === true ? '停止' : '启动'") {
		t.Error("那一枚钮的面文不再按 reachable 换（永远写着「启动」的钮按下去停的是别人）")
	}
	// 反向：那三枚钮不许以 id 的形式回来（它们退场是裁定的一部分，见上面那张 id 点名表）。
	for _, banned := range []string{"#qpStartBtn", "#qpStopBtn", "#qpRefreshBtn", "#qpState"} {
		if strings.Contains(js, banned) {
			t.Errorf("分片里又出现了 %s：header 那一条已经按 2026-10-12 的裁定退场", banned)
		}
	}
	// DOM 那一头同样只有一枚：两枚「停止」画在屏上时，用户永远猜不到按的是哪一枚。
	html := readStatic(t, "index.html")
	_, panel := cutAt(t, html, `<section class="qdrant-panel"`, "Qdrant 覆盖面板区块")
	panel, _ = cutAt(t, panel, "</section><!-- /layout -->", "layout 收尾注释")
	if n := strings.Count(panel, `data-qp="qd-toggle"`); n != 1 {
		t.Errorf("面板里有 %d 枚起停合一的钮，期望恰好 1 枚", n)
	}
	if n := strings.Count(panel, `data-qp="qd-refresh"`); n != 1 {
		t.Errorf("面板里有 %d 枚刷新钮，期望恰好 1 枚（读数那一发有第二处发起点）", n)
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
// 判据是 ASCII 的那几种写法（DELETE 动词 / upload / PUT 动词），中文词只当补充：
// 中文文案里「删」字会出现在解释性句子里，拿它当禁令会一天到晚误报。
//
// 2026-10-12 之后仍然在闸外的是两件事：**网页上传**（那是知识库另一条链，归 02b 那格）与
// **DELETE/PUT 动词**。同日第二次改判给主框架那块面板放开了写口（建/清/删集合、删向量点、
// 只读探测都上了 12e），换来的是**出口名单**变宽，不是动词变宽——这一族所有的写动作仍只有
// POST：DeleteCollection 是受控的「删一个指定名字」，不需要幂等覆盖语义，而 DELETE 字面
// 被下面那串禁令整个拦在分片之外。所以这一格数的不再是「12e 有几条出口」，而是「12e 用什么动词」。
//
// 画布那三片里只有 02d 能拿这套动词禁令：它整片只对本机向量库那十条出口说话。
// 02b/02c 同时是知识库「文档/块」那一条链的读者，而那条链的写侧真用 PUT 与 DELETE
// （逐篇删、块级写），在那两片禁这三个词就是拿 A 族的纪律去闸 B 族——天天误报的围栏第三天就会被加例外。
func TestQdrantUnauthorizedFacesStayOut(t *testing.T) {
	for _, f := range []string{qdrantShard, qdrantHandler, "static/split/index.html/01-head-layout"} {
		blob := readRepoFile(t, f)
		for _, banned := range []string{"'DELETE'", "\"DELETE\"", "r.Delete(", "api('PUT'", "upload", "Upload"} {
			if strings.Contains(blob, banned) {
				t.Errorf("%s 里出现了 %q：这一族的写动作只有 POST，而网页上传归另一格", f, banned)
			}
		}
	}
	blob := readRepoFile(t, kbColAdminShard)
	for _, banned := range []string{"'DELETE'", "\"DELETE\"", "api('PUT'", "api('DELETE'", "api('PATCH'"} {
		if strings.Contains(blob, banned) {
			t.Errorf("%s 里出现了 %s：库信息这一面的写动作只有 POST，动词换成 DELETE/PUT 就会撞上面那把闸", kbColAdminShard, banned)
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
