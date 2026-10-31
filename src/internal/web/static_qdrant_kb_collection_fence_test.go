package web

// 「Qdrant 集合管理」这一族的跨语言契约围栏：两块面板（主框架 app.js/12e 与画布侧
// agentloop.js/02d，外壳在 02b/02c）↔ 出口（handler/qdrant_handler.go）↔ 实现类
//（kb/qdrant 的 limit 夹顶、kb 的集合名闸）。
//
// 这一本从 static_qdrant_admin_fence_test.go 分出来（2026-10-12，同一天的两次改判把这一族
// 撑到 1,254 行，越过了体量围栏那把 1,000 行的尺）。切口是职责，不是行数：那份数的是**那块面板**
// 自己——菜单行、覆盖几何、Esc 那层、起停的发起面、读数键表；这一份数的是**集合管理那批出口**
// 在两位读者手里的对账（建/清/删、集合详情、向量点页、连通性探测）。
//
// 为什么必须两份读者各数一遍：用户 2026-10-12 拍的是「各画一份」——两块面板不共享代码
//（分属两份产物，共享要把状态袋与模态生命周期跨闭包递，比各抄一遍更容易漂）。
// 于是同一批键名、同一批动作值、同一批格子名在两边各写了一遍，而它们全是字符串：
// 只给一边补围栏，改另一边时全仓无一处会红，屏幕上则是那一格永远停在「—」、那枚按钮点了没反应。
//
// 两边写法处处不同（DOM 一枚住在 index.html、另一枚住在 JS 工厂里；取节点一把叫 qpQs、
// 另一把叫 alKbUploadQs；缩进两格对四格），所以判据也套不过来：拿 data-kbup 的正则扫 12e
// 只会得到空集，而空集上的「每个都在」是永真。下面先画布侧一组、再主框架一组。

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// ── 库信息这一面的集合管理族（2026-10-12：统计卡片 + 集合详情 + 向量点翻页 + 建/清/删）────
//
// 这一组数的是画布侧那一位读者（agentloop.js/02d）：它把出口层那批集合口子用了一遍，
// 还多出四张投影表（detail / probe / 点页 / 点行）。主框架那块面板自己的对账在
// static_qdrant_admin_fence_test.go，两本各有各的读者，一条判据不许互相代签。
// 这批键与动作全是指向字符串的编译期空白——把 Put("segmentsCount") 删掉、或者把 act 分支里的
// 'col-delpts' 改个名，两边都不会报错，屏幕上只是那一格永远是「—」、那枚按钮点了没反应。

// kbColShards 库信息族读的三片（02b 委托 + 02c 外壳 + 02d 本体）。
// 判据一律拿拼起来的那一份量：「只有一处调用」这件事跨片才成立，各数各的会放行「两片各写一处」。
func kbColShards(t *testing.T) string {
	t.Helper()
	return readRepoFile(t, kbUploadShard) + "\n" +
		readRepoFile(t, kbManageShard) + "\n" +
		readRepoFile(t, kbColAdminShard)
}

// goFunc 取 handler 里那一个函数的函数体。顶层函数与方法的收尾都在列首，所以按 `\n}` 切；
// 不能用 `\n\t}`（那是内部块），也不能一路读到文件末尾（detailJSON 后面还有别的表）。
func goFunc(t *testing.T, src, marker string) string {
	t.Helper()
	_, body := cutAt(t, src, marker, marker)
	body, _ = cutAt(t, body, "\n}", marker+" 收尾")
	return body
}

// goPutKeys 取一段 Go 里 Put("k", …) 的键名。三张投影表在这只文件里只以这一种写法落笔，
// 所以「认不出几个键」是可以直接判红的：判据失明比缺一格断言更危险（它会一路绿）。
func goPutKeys(t *testing.T, body, what string, min int) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, m := range regexp.MustCompile(`Put\("([a-zA-Z][a-zA-Z0-9]*)"`).FindAllStringSubmatch(body, -1) {
		out[m[1]] = true
	}
	if len(out) < min {
		t.Fatalf("%s 里只认出 %d 个投影键（期望 >=%d），判据本身已经烂掉：%v", what, len(out), min, sortedKeys(out))
	}
	return out
}

// jsReadsRaw 取一段 JS 里以 `v.` 形式取值的键名，不设下限（有些画家只读其中一种变量）。
func jsReadsRaw(body, v string) map[string]bool {
	out := map[string]bool{}
	for _, m := range regexp.MustCompile(`\b`+regexp.QuoteMeta(v)+`\.([a-zA-Z][a-zA-Z0-9]*)`).FindAllStringSubmatch(body, -1) {
		out[m[1]] = true
	}
	return out
}

// jsReads 同上，但带一枚下限：v 是那一格读数被接进函数时的参数名，各画家一律用一个短名
// （dt/pf/s/d/c），这样 `\b` 能挡住 qd./st. 这种同尾拼写。认不出足够多就是判据本身烂了
// （改名、换写法、或那一段根本没被切出来），必须红而不是绿。
func jsReads(t *testing.T, body, v, what string, min int) map[string]bool {
	t.Helper()
	out := jsReadsRaw(body, v)
	if len(out) < min {
		t.Fatalf("%s 里只认出 %d 个取值键（期望 >=%d），判据本身已经烂掉：%v", what, len(out), min, sortedKeys(out))
	}
	return out
}

// sameKeySet 两头点名。方向各有各的症状：
//
//	· 投了却没人读 = 面板上根本没有这一格，而读代码的人以为它有；
//	· 读了却没投 = 那一格永远画「—」，用户以为库里那项就是空的。
func sameKeySet(t *testing.T, what string, proj, read map[string]bool) {
	t.Helper()
	for k := range read {
		if !proj[k] {
			t.Errorf("%s：界面读 .%s，但回包没投这个键（那一格永远空着）", what, k)
		}
	}
	for k := range proj {
		if !read[k] {
			t.Errorf("%s：回包投了 .%s 却没有一处界面读它（面板上没这一格，别以为它在）", what, k)
		}
	}
}

// TestKbCollectionAdminEndpointsWiredFromCanvasSide 库信息族那六条出口：画布侧 02d 里真发了
// 这一发（动词对、且整族只有一处调用），handler 真注册了，路由表真登记了，
// 而主框架 12e 那一面也递得到同一条路径（两块面板同权，见文件头那次改判）。
//
// collection-points 与 collection-detail 的调用是**拼出来的**（查询串接在路径后面、points 那一发
// 甚至先拼进 url 变量再递给 api），所以逐条给 needle，不能拿统一的 `api('GET', '路径'` 套。
func TestKbCollectionAdminEndpointsWiredFromCanvasSide(t *testing.T) {
	js := kbColShards(t)
	colJs := readRepoFile(t, kbColAdminShard)
	src := readRepoFile(t, qdrantHandler)
	table := readRepoFile(t, "routes.go")
	js12e := readRepoFile(t, qdrantShard)

	for _, c := range []struct {
		path, verb, needle string
		canvasOnly         bool
	}{
		{"status", "Get", "api('GET', '" + qdrantBase + "status'", false},
		{"probe", "Post", "api('POST', '" + qdrantBase + "probe'", true},
		{"collection-detail", "Get", "api('GET', '" + qdrantBase + "collection-detail?name='", true},
		{"collection-points", "Get", "'" + qdrantBase + "collection-points?name='", true},
		{"collection-create", "Post", "api('POST', '" + qdrantBase + "collection-create'", true},
		{"collection-clear", "Post", "api('POST', '" + qdrantBase + "collection-clear'", true},
		{"points-delete", "Post", "api('POST', '" + qdrantBase + "points-delete'", true},
	} {
		full := qdrantBase + c.path
		// 数的是**调用形状**而不是裸路径：路径在注释里也会被提到（「GET /api/ai/qdrant/status 回包」
		// 这一句就出现过两次），拿它数「只有一个调用处」会天天误报；带上 api('VERB', 前缀就只数真调用。
		if n := strings.Count(js, c.needle); n != 1 {
			t.Errorf("%s 在库信息族里出现 %d 次，期望恰好 1 次（缺了就是按下去 404，两处就是同一个动作两个出口）：%s",
				full, n, c.needle)
		}
		want := `r.` + c.verb + `("` + full + `"`
		if !strings.Contains(src, want) {
			t.Errorf("handler 没有 %s：出口侧没人注册", want)
		}
		if !strings.Contains(table, `{"`+strings.ToUpper(c.verb)+`", "`+full+`"`) {
			t.Errorf("路由表没有 %s %s：功能地图与真路由分叉", strings.ToUpper(c.verb), full)
		}
		// 两块面板现在同权（2026-10-12 第二次改判）：status 那一条两边都在读，其余六条两边也都要递得到。
		// 12e 那一面走 qpGet/qpPost 两条漏斗，路径字面量紧跟一个单引号、不带前缀整串，所以这里
		// 比的是「'名字」而不是 api('VERB', '整串'——后者只画布侧那一种写法成立（它是拼整串的）。
		if c.canvasOnly && !strings.Contains(js12e, "'"+c.path) {
			t.Errorf("主框架 12e 分片递不出 %s：那块面板上这一枚按下去就是没反应", c.path)
		}
	}
	// points 那一发的完整路径住在 url 变量里，动词只在递出去那一句上——单钉这一句才等于钉住了动词。
	if !strings.Contains(colJs, "api('GET', url)") {
		t.Error("02d 没有以 api('GET', url) 递出拼好的点页路径（GET 换错成 POST 时上面那格 needle 抓不到）")
	}
}

// TestKbCollectionDetailAndProbeKeysMatchShardReads 三张只有画布侧读者的投影表逐键对账：
// 集合详情（顶层 + 载荷字段行）与连通性探测。
//
// 详情为什么单独一张表、为什么不回显 name，理由都写在 handler 那三段注释里；这一格钉的是
// 「那张注释说的十格，界面真的画了十格，一格不多一格不少」。
func TestKbCollectionDetailAndProbeKeysMatchShardReads(t *testing.T) {
	src := readRepoFile(t, qdrantHandler)
	js := kbColShards(t)

	det := goFunc(t, src, "func detailJSON")
	rowsPart, topPart := cutAt(t, det, "\treturn jsonx.NewObject().", "detailJSON 顶层那一段")
	paintDetail := jsCanvasFn(t, js, "alKbManageColPaintDetail")
	sameKeySet(t, "集合详情",
		goPutKeys(t, topPart, "detailJSON 顶层", 9),
		jsReads(t, paintDetail, "dt", "alKbManageColPaintDetail", 9))
	sameKeySet(t, "集合详情的载荷字段行",
		goPutKeys(t, rowsPart, "detailJSON 字段行", 3),
		jsReads(t, paintDetail, "pf", "alKbManageColPaintDetail 字段行", 3))

	sameKeySet(t, "连通性探测",
		goPutKeys(t, goFunc(t, src, "func probeJSON"), "probeJSON", 4),
		jsReads(t, jsCanvasFn(t, js, "alKbManagePaintProbe"), "dt", "alKbManagePaintProbe", 4))
}

// TestKbPointPageKeysMatchShardReads 点页那一包：页级四格 + 每行六格，两头各数一遍。
//
// 为什么页级那一格特别要紧：nextOffset/scanned/truncated 任何一枚缺席，界面不是报错而是把
// 「已到末尾」与「库里还有」说反——用户会以为集合只有这一页，或反复点那一枚已经灰掉的下一页。
func TestKbPointPageKeysMatchShardReads(t *testing.T) {
	src := readRepoFile(t, qdrantHandler)
	js := kbColShards(t)

	route := goFunc(t, src, "func (h *QdrantHandler) collectionPointsRoute")
	rowsPart, pagePart := cutAt(t, route, "\tc.Ok(jsonx.NewObject().", "点页顶层那一段")
	sameKeySet(t, "向量点页",
		goPutKeys(t, pagePart, "collectionPointsRoute 顶层", 4),
		jsReads(t, jsCanvasFn(t, js, "alKbManageColAsk"), "d", "alKbManageColAsk", 4))
	sameKeySet(t, "向量点行的载荷格",
		goPutKeys(t, rowsPart, "collectionPointsRoute 点行", 6),
		jsReads(t, jsCanvasFn(t, js, "alKbManageColPaintList"), "s", "alKbManageColPaintList", 6))
}

// TestKbStatusReadsOnCanvasSideAreProjected 库信息那三个画家从 /status 读数里取的键，
// 必须是 readingJSON 真投出去的。
//
// 这一条只做单向（读 ⊆ 投）：主面板 12e 还读 exePath/exePresent/startedAtMs 那几格，
// 画布侧不读，把双向套上来就会逼着这一面多出三格没人要的读数。四格统计卡片读的就是这里，
// 少一格的症状是「集合数 4 / 向量点总数 —」那种半新半旧。
func TestKbStatusReadsOnCanvasSideAreProjected(t *testing.T) {
	src := readRepoFile(t, qdrantHandler)
	js := kbColShards(t)
	projected := goPutKeys(t, goFunc(t, src, "func readingJSON"), "readingJSON", 15)

	got := map[string]bool{}
	for _, fn := range []string{"alKbUploadPaintQdrant", "alKbManagePaintTiles", "alKbManagePaintColTable"} {
		body := jsCanvasFn(t, js, fn)
		for _, v := range []string{"d", "c"} {
			for k := range jsReadsRaw(body, v) {
				got[k] = true
			}
		}
	}
	if len(got) < 12 {
		t.Fatalf("画布侧只认出 %d 个状态取值键（期望 >=12），判据本身已经烂掉：%v", len(got), sortedKeys(got))
	}
	for k := range got {
		if !projected[k] {
			t.Errorf("库信息格读 .%s，但 readingJSON 没投它（那一格永远空着）", k)
		}
	}
}

// TestKbInfoPaneCellsAreAllPainted 库信息格工厂里的每一枚 data-kbup-info 格子，
// 必须真有人取值写它；反之每次取值也必须对得上工厂里的一枚格子。
//
// 「投了没人读」在这一族的表现是那一格永远停在出厂那一眼「—」，而四格统计卡片正是新加的形状——
// 卡片名字打错一个字母，画布上就会多出一张永远不动的卡片，没有任何信号。
// 取值有两条通道都要认：`alKbUploadQs('[data-kbup-info="x"]')` 直取，和 alKbManagePaintTiles
// 里那枚 set('x', 值) 漏斗（四格卡片全走它，只认前一种会把它们误判成没人写）。
// 格子名与动作名一律按 `[a-z0-9-]` 认：把「每页条数」那档写成 `col-size2` 这类带数字的名字
// 是最容易躲过判据的一种漂移（漏掉数字就等价于「这一枚根本不在本族的清单里」）。
func TestKbInfoPaneCellsAreAllPainted(t *testing.T) {
	js := kbColShards(t)
	factory := jsHTMLLits(jsCanvasFn(t, readRepoFile(t, kbColAdminShard), "alKbManageInfoPaneHTML"))
	inDom := map[string]bool{}
	for _, m := range regexp.MustCompile(`data-kbup-info="([a-z0-9-]+)"`).FindAllStringSubmatch(factory, -1) {
		inDom[m[1]] = true
	}
	if len(inDom) < 20 {
		t.Fatalf("工厂里只认出 %d 枚格子（期望 >=20），判据本身已经烂掉：%v", len(inDom), sortedKeys(inDom))
	}
	queried := map[string]bool{}
	for _, m := range regexp.MustCompile(`\[data-kbup-info="([a-z0-9-]+)"\]`).FindAllStringSubmatch(js, -1) {
		queried[m[1]] = true
	}
	for _, m := range regexp.MustCompile(`set\('([a-z0-9-]+)',`).FindAllStringSubmatch(
		jsCanvasFn(t, js, "alKbManagePaintTiles"), -1) {
		queried[m[1]] = true
	}
	for name := range inDom {
		if !queried[name] {
			t.Errorf("工厂里有 [data-kbup-info=%q] 这一格，却没有任何画家写它（它永远停在「—」）", name)
		}
	}
	for name := range queried {
		if !inDom[name] {
			t.Errorf("有画家写 %q，工厂里却没有这一格（取值拿到 null，那一格从此不再变）", name)
		}
	}

	// 上面两条比的是**集合**，对「同一格被写两遍」完全无感：把 alKbManagePaintTiles 里的
	// 某一笔误写成另一格的格子名，两格都仍然「有人写」，而屏幕上是「集合数被刷两遍、
	// 总点数永远停在 —」。所以这里按次数比：四枚统计卡片各恰好一次，多一笔少一笔都红。
	painted := map[string]int{}
	for _, m := range regexp.MustCompile(`set\('(tile-[a-z0-9-]+)',`).FindAllStringSubmatch(
		jsCanvasFn(t, js, "alKbManagePaintTiles"), -1) {
		painted[m[1]]++
	}
	for name, n := range painted {
		if n > 1 {
			t.Errorf("统计卡片 %q 在画家里出现 %d 次：有一格把另一格顶掉了（四枚卡片各恰好一次）", name, n)
		}
	}
	for name := range inDom {
		if strings.HasPrefix(name, "tile-") && painted[name] != 1 {
			t.Errorf("统计卡片 %q 被画了 %d 次（应为 1 次：0 次＝永远停在 —，2 次＝它顶掉了别的格子）", name, painted[name])
		}
	}
}

// TestKbCollectionAdminActionsAreAllDispatched 库信息族每枚按钮的 data-kbup 动作值，
// 必须能在 02b 那一份委托里找到对应分支；反之委托里认得的 qd-/col- 分支也必须真被画出来。
//
// 两个方向各有各的症状：孤儿按钮 = 点下去什么都没发生（委托里没这一支），
// 孤儿分支 = 有一串代码在等一个界面上不存在的钮（下一轮改名时没人知道它曾经存在）。
// 委托有两个入口：click 的 `act === 'x'` 与 change 的 `getAttribute('data-kbup') === 'x'`
// （checkbox 与 select 走后者），两条都要认。
//
// 名字一律按 `[a-z0-9-]` 认，不留 `[a-z-]` 那种写法：漏掉数字就等于「qd-newcol2 这一枚根本
// 不在本族清单里」，而挂一枚带后缀的新钮恰恰是改名/复制粘贴最容易产出的形状。
func TestKbCollectionAdminActionsAreAllDispatched(t *testing.T) {
	js := kbColShards(t)
	up := readRepoFile(t, kbUploadShard)

	emitted := map[string]bool{}
	for _, m := range regexp.MustCompile(`data-kbup="(qd-[a-z0-9-]+|col-[a-z0-9-]+)"`).FindAllStringSubmatch(js, -1) {
		emitted[m[1]] = true
	}
	if len(emitted) < 18 {
		t.Fatalf("库里只认出 %d 枚动作值（期望 >=18），判据本身已经烂掉：%v", len(emitted), sortedKeys(emitted))
	}
	branched := map[string]bool{}
	for _, re2 := range []*regexp.Regexp{
		regexp.MustCompile(`act === '(qd-[a-z0-9-]+|col-[a-z0-9-]+)'`),
		regexp.MustCompile(`getAttribute\('data-kbup'\) === '(qd-[a-z0-9-]+|col-[a-z0-9-]+)'`),
	} {
		for _, m := range re2.FindAllStringSubmatch(up, -1) {
			branched[m[1]] = true
		}
	}
	for a := range emitted {
		if !branched[a] {
			t.Errorf("画出了 data-kbup=%q 这一枚钮，02b 委托里没有它的分支（按下去没反应）", a)
		}
	}
	for a := range branched {
		if !emitted[a] {
			t.Errorf("委托里认 %q 这一支，可没有任何一面上画着它（死分支）", a)
		}
	}
}

// TestKbCollectionPagingIsCursorNotPageMath 翻页只许顺着服务端回的游标走，不许界面自己算偏移量。
//
// 后端那句闸（collectionPointsRoute 的注释 + kb/qdrant 的 ScrollPoints）说的是同一件事：
// 带过滤词时实现类是「扫够 N 条才停」，命中密度不均，`页码 × 每页条数` 与真偏移量根本不成比例。
// 界面一旦改成算乘法，症状是「第二页跳掉半屏条目」或「下一页永远重扫同一窗口」——
// 两种都看着像后端的 bug，改的人会在 ScrollPoints 里绕一圈，最后什么都没修。
//
// 每页条数那一档同时跟实现类那个上限对账：选择器里给出比后端夹顶更大的数，就是在骗人
// （后端会静悄悄夹到 50，用户选了 100 却只拿到 50，界面那句「本页 50 条」读起来像少发了一发）。
func TestKbCollectionPagingIsCursorNotPageMath(t *testing.T) {
	js := kbColShards(t)
	col := readRepoFile(t, kbColAdminShard)
	ask := jsCanvasFn(t, js, "alKbManageColAsk")

	for _, need := range []string{
		"var offset = st.offsets[st.page] || '';",
		"'&limit=' + st.size",
		"(offset ? '&offset=' + encodeURIComponent(offset) : '')",
	} {
		if !strings.Contains(ask, need) {
			t.Errorf("点页那一发缺 %s：翻页就不再是「顺着上一发的游标续」", need)
		}
	}
	for _, banned := range []string{"st.page *", "* st.size", "st.size *"} {
		if strings.Contains(col, banned) {
			t.Errorf("02d 里出现了 %s：偏移量被界面自己算出来了（带过滤词时这一发指向错的位置）", banned)
		}
	}
	if !strings.Contains(jsCanvasFn(t, js, "alKbManageColNext"), "st.offsets.push(st.nextOffset)") {
		t.Error("下一页没把服务端游标压进栈里：翻页用的是哪一份游标就没了出处")
	}

	localSrc := readRepoFile(t, "../kb/qdrant/local_collections.go")
	one := regexp.MustCompile(`if limit > (\d+) \{`).FindStringSubmatch(localSrc)
	if one == nil {
		t.Fatal("实现类里那一句 limit 夹顶找不到了：每页条数那一档就没有了尺子")
	}
	floor, err := strconv.Atoi(one[1])
	if err != nil {
		t.Fatalf("夹顶那一句里的 %q 不是个数：%v", one[1], err)
	}
	biggest, offered := 0, 0
	for _, m := range regexp.MustCompile(`<option value="(\d+)">`).FindAllStringSubmatch(js, -1) {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			t.Fatalf("每页条数那一档 %q 不是个数：%v", m[1], err)
		}
		offered++
		if n > biggest {
			biggest = n
		}
	}
	if offered != 3 {
		t.Errorf("每页条数给了 %d 档，期望 3 档（10/20/50）", offered)
	}
	if biggest > floor {
		t.Errorf("每页条数最大给到 %d，超过后端夹顶 %d：选它的那一档拿到的是被静悄悄改过的数", biggest, floor)
	}
}

// TestKbCollectionNameIsGatedOnBothSides 集合名这一路现在有**用户手填**的入口（新建集合），
// 它会被拼进两处危险的地方：Go 那边拼进 REST 路径，界面这边挂进 data-* 属性。
//
// 三层各闸各的，缺哪一层就是哪种症状：
//
//	· Go 的 kb.CheckCollectionName 漏了引号 ⇒ 名字带 " 时路径切歪，打到别的端点回 404，
//	  而报错文案指着「集合不存在」；
//	· 界面漏了引号 ⇒ 后端放过的名字（比如含引号却被这一层挡下的形状）一旦在两处属性里
//	  提前结束，后面那串就成了用户的属性；这一族的 esc 只换 & < >，双引号原样出去。
//
// 所以这里同时钉：Go 那张标点表里带着两枚引号、alKbAttr 真的换 &quot;、而 esc 本身不换
// （它不换是 alKbAttr 存在的唯一理由；哪天有人把 esc 补全，这一格会红着提醒那是第二份）。
func TestKbCollectionNameIsGatedOnBothSides(t *testing.T) {
	gate := goFunc(t, readRepoFile(t, "../kb/local.go"), "func CheckCollectionName")
	if !strings.Contains(gate, `\"'`) {
		t.Error("CheckCollectionName 那张非法字符表里没有两枚引号：集合名会带着 \" 拼进 data-* 属性")
	}
	js := kbColShards(t)
	attr := jsCanvasFn(t, readRepoFile(t, kbColAdminShard), "alKbAttr")
	if !strings.Contains(attr, `.replace(/"/g, '&quot;')`) {
		t.Error("alKbAttr 不再换双引号：属性值一遇到 \" 就提前结束")
	}
	if n := regexp.MustCompile(`function alKbAttr`).FindAllStringIndex(js, -1); len(n) != 1 {
		t.Errorf("alKbAttr 有 %d 处定义，期望恰好 1 处", len(n))
	}
	escSrc := readRepoFile(t, "static/split/app.js/08-files-trace.js")
	_, escLine := cutAt(t, escSrc, "var esc = function(s)", "esc 的定义")
	escLine, _ = cutAt(t, escLine, "\n", "esc 那一行")
	if strings.Contains(escLine, "&quot;") {
		t.Error("esc 现在也换双引号了：alKbAttr 就成了第二份，请合并并同步本围栏")
	}
	// 属性那一头只许喂 alKbAttr 的结果，不许直接拼原文。
	for _, banned := range []string{
		`data-kbup-qcol="' + c.name`, `data-kbup-col="' + c.name`,
		`data-kbup-id="' + s.id`, `data-kbup-ppick="' + s.id`,
	} {
		if strings.Contains(js, banned) {
			t.Errorf("出现了 %s：集合名/点 id 未经 alKbAttr 就拼进了属性", banned)
		}
	}
	for _, need := range []string{"var nm = alKbAttr(c.name || '')", "var id = alKbAttr(s.id)"} {
		if !strings.Contains(js, need) {
			t.Errorf("缺 %s：属性那两处的转义没了出处", need)
		}
	}
}

// ── 主框架这块面板自己那一半（2026-10-12 第二次改判：两面各画一份 ⇒ 每一半都得各数一遍）────
//
// 上面那八格数的是画布侧 02d。12e 现在把同一批出口、同一批投影表又用了一遍，写法却处处不同
//（DOM 住在 index.html 里而不是 JS 工厂里、取节点走 qpQs、缩进两格而不是四格、动作锚点叫 data-qp），
// 所以画布侧那几条判据一条都套不过来：拿 `data-kbup-info` 的正则扫 12e 只会得到一个空集，
// 而空集上的「每个都在」是永真。下面这五格按 12e 的写法各重写一遍——少哪一格，
// 改了 12e 这一侧的格子名/键名/动作名就全仓无人报，屏幕上则是那枚按钮点了没反应。

// jsPanelFn 抽出 app.js 分片里（缩进两格）的那枚函数体。
// 不能复用 jsCanvasFn：它按 `\n    }`（四格）收尾，而 app.js 的函数体内层块恰好就是这个形状，
// 那样切会在第一个内层块就断掉，「这一段里没有 X」的反面判据于是扫着半截函数假绿。
func jsPanelFn(t *testing.T, src, name string) string {
	t.Helper()
	body := regexp.MustCompile(`(?s)function\s+` + regexp.QuoteMeta(name) + `\(.*?\n  \}`).FindString(src)
	if body == "" {
		t.Fatalf("前端未定位到 app.js 分片内的函数 %s（改名或换缩进需同步本围栏）", name)
	}
	return body
}

// qdrantPanelRegion 取装配后的 index.html 里那块覆盖面板（section 起、/layout 为止）。
// 判据一律只在这段里数：面板复用了画布侧那批全局类名（.kbmp-* 住在 style.css/18 与 /19），
// 只有 data-qp* 是本族独有的锚点；按整份 index.html 数会把同名写法算进来。
func qdrantPanelRegion(t *testing.T) string {
	t.Helper()
	_, after := cutAt(t, readStatic(t, "index.html"), `<section class="qdrant-panel"`, "Qdrant 覆盖面板区块")
	region, _ := cutAt(t, after, "</section><!-- /layout -->", "layout 收尾注释")
	if n := strings.Count(region, "data-qp"); n < 30 {
		t.Fatalf("面板区块只认出 %d 处 data-qp*，判据本身已经烂掉", n)
	}
	return region
}

// TestQdrantPanelInfoCellsAreAllPainted 面板 DOM 里每一枚 data-qp-info 格子必须真有人写它，
// 反之每次写它也得对得上 DOM 里的一枚。
//
// 与画布侧同一形状的两条通道都要认：`qpQs('[data-qp-info="x"]')` 直取，和 qpPaintTiles 里那枚
// set('x', 值) 漏斗（四枚统计卡片全走它；只认前一种会把它们整排误判成没人写）。
//
// 为什么还要按**次数**再比一遍四枚卡片：集合那一半比的是集合，对「同一格被写两遍」完全无感——
// 把 set('tile-points' 误写成 set('tile-cols'，两格都仍然「有人写」，而屏幕上是「集合数被刷两遍、
// 向量点总数永远停在 —」。
func TestQdrantPanelInfoCellsAreAllPainted(t *testing.T) {
	js := readRepoFile(t, qdrantShard)
	region := qdrantPanelRegion(t)

	inDom := map[string]bool{}
	for _, m := range regexp.MustCompile(`data-qp-info="([a-z0-9-]+)"`).FindAllStringSubmatch(region, -1) {
		inDom[m[1]] = true
	}
	if len(inDom) < 17 {
		t.Fatalf("面板 DOM 里只认出 %d 枚格子（期望 >=17），判据本身已经烂掉：%v", len(inDom), sortedKeys(inDom))
	}
	queried := map[string]bool{}
	for _, m := range regexp.MustCompile(`\[data-qp-info="([a-z0-9-]+)"\]`).FindAllStringSubmatch(js, -1) {
		queried[m[1]] = true
	}
	tiles := jsPanelFn(t, js, "qpPaintTiles")
	for _, m := range regexp.MustCompile(`set\('([a-z0-9-]+)',`).FindAllStringSubmatch(tiles, -1) {
		queried[m[1]] = true
	}
	if len(queried) < 17 {
		t.Fatalf("分片里只认出 %d 枚被写的格子（期望 >=17），判据本身已经烂掉：%v", len(queried), sortedKeys(queried))
	}
	for name := range inDom {
		if !queried[name] {
			t.Errorf("面板里有 [data-qp-info=%q] 这一格，却没有任何画家写它（它永远停在出厂那一眼「—」）", name)
		}
	}
	for name := range queried {
		if !inDom[name] {
			t.Errorf("有画家写 %q，面板 DOM 里却没有这一格（取值拿到 null，那一格从此不再变）", name)
		}
	}

	painted := map[string]int{}
	for _, m := range regexp.MustCompile(`set\('(tile-[a-z0-9-]+)',`).FindAllStringSubmatch(tiles, -1) {
		painted[m[1]]++
	}
	for name, n := range painted {
		if n > 1 {
			t.Errorf("统计卡片 %q 在画家里出现 %d 次：有一格把另一格顶掉了（四枚卡片各恰好一次）", name, n)
		}
	}
	for name := range inDom {
		if strings.HasPrefix(name, "tile-") && painted[name] != 1 {
			t.Errorf("统计卡片 %q 被画了 %d 次（应为 1 次：0 次＝永远停在 —，2 次＝它顶掉了别的格子）", name, painted[name])
		}
	}
}

// TestQdrantPanelActionsAreAllDispatched 面板上每枚 data-qp 钮（DOM 与集合表画笔两处）都得在
// 那一份委托里有分支；反之委托认得的每个动作值也必须真被画出来。
//
// 两个方向各有各的症状：孤儿按钮 = 点下去什么都没发生；孤儿分支 = 一串代码在等一枚界面上不存在的钮，
// 下一轮改名时没人知道它曾经存在。委托有两个入口：click 的 `act === 'x'` 与 change 的
// `getAttribute('data-qp') === 'x'`（checkbox 与 select 走后者），两条都要认。
//
// 名字一律按 `[a-z0-9-]` 认：漏掉数字就等于「qd-newcol2 这一枚根本不在本族清单里」，
// 而挂一枚带后缀的新钮恰恰是改名/复制粘贴最容易产出的形状。
func TestQdrantPanelActionsAreAllDispatched(t *testing.T) {
	js := readRepoFile(t, qdrantShard)
	blob := qdrantPanelRegion(t) + "\n" + js

	emitted := map[string]bool{}
	for _, m := range regexp.MustCompile(`data-qp="([a-z0-9-]+)"`).FindAllStringSubmatch(blob, -1) {
		emitted[m[1]] = true
	}
	if len(emitted) < 18 {
		t.Fatalf("面板上只认出 %d 枚动作值（期望 >=18），判据本身已经烂掉：%v", len(emitted), sortedKeys(emitted))
	}
	branched := map[string]bool{}
	for _, re2 := range []*regexp.Regexp{
		regexp.MustCompile(`act === '([a-z][a-z0-9-]*)'`),
		regexp.MustCompile(`getAttribute\('data-qp'\) === '([a-z][a-z0-9-]*)'`),
	} {
		for _, m := range re2.FindAllStringSubmatch(js, -1) {
			branched[m[1]] = true
		}
	}
	if len(branched) < 18 {
		t.Fatalf("委托里只认出 %d 个动作分支（期望 >=18），判据本身已经烂掉：%v", len(branched), sortedKeys(branched))
	}
	for a := range emitted {
		if !branched[a] {
			t.Errorf("画出了 data-qp=%q 这一枚钮，委托里没有它的分支（按下去没反应）", a)
		}
	}
	for a := range branched {
		if !emitted[a] {
			t.Errorf("委托里认 %q 这一支，可面板上没画着它（死分支）", a)
		}
	}
}

// TestQdrantPanelReadsMatchProjectedKeys 12e 这三个画家读的四张投影表逐键对账：
// 集合详情（顶层 + 载荷字段行）、连通性探测、向量点页（页级 + 点行）。
//
// 与画布侧那两格比的是同一批键，但读者是另一份代码——**各画一份就意味着改名可以只改一边**：
// 有人把 12e 里的 dt.segmentsCount 写成 dt.segmentCount，画布侧那两格照样全绿，
// 而这块面板的「段数」那一格从此永远停在「—」，用户读成「这个集合没有分段」。
func TestQdrantPanelReadsMatchProjectedKeys(t *testing.T) {
	src := readRepoFile(t, qdrantHandler)
	js := readRepoFile(t, qdrantShard)

	det := goFunc(t, src, "func detailJSON")
	rowsPart, topPart := cutAt(t, det, "\treturn jsonx.NewObject().", "detailJSON 顶层那一段")
	paintDetail := jsPanelFn(t, js, "qpPaintDetail")
	sameKeySet(t, "集合详情（12e）",
		goPutKeys(t, topPart, "detailJSON 顶层", 9),
		jsReads(t, paintDetail, "dt", "qpPaintDetail", 9))
	sameKeySet(t, "集合详情的载荷字段行（12e）",
		goPutKeys(t, rowsPart, "detailJSON 字段行", 3),
		jsReads(t, paintDetail, "pf", "qpPaintDetail 字段行", 3))

	sameKeySet(t, "连通性探测（12e）",
		goPutKeys(t, goFunc(t, src, "func probeJSON"), "probeJSON", 4),
		jsReads(t, jsPanelFn(t, js, "qpPaintProbe"), "dt", "qpPaintProbe", 4))

	route := goFunc(t, src, "func (h *QdrantHandler) collectionPointsRoute")
	pointRows, pagePart := cutAt(t, route, "\tc.Ok(jsonx.NewObject().", "点页顶层那一段")
	sameKeySet(t, "向量点页（12e）",
		goPutKeys(t, pagePart, "collectionPointsRoute 顶层", 4),
		jsReads(t, jsPanelFn(t, js, "qpColAsk"), "pg", "qpColAsk", 4))
	sameKeySet(t, "向量点行（12e）",
		goPutKeys(t, pointRows, "collectionPointsRoute 点行", 6),
		jsReads(t, jsPanelFn(t, js, "qpPaintPoints"), "s", "qpPaintPoints", 6))
}

// TestQdrantPanelPagingIsCursorNotPageMath 这块面板的翻页也得只顺着服务端回的游标走。
//
// 判据与画布侧那一格同一条理由（带过滤词时实现类是「扫够 N 条才停」，`页码 × 每页条数` 与真偏移量
// 根本不成比例），但必须各数一遍：两份代码不共享，改坏 12e 那一半时画布侧那一格毫无感觉。
// 症状还是那两种「看着像后端 bug」的形状——第二页跳掉半屏条目，或下一页永远重扫同一窗口。
func TestQdrantPanelPagingIsCursorNotPageMath(t *testing.T) {
	js := readRepoFile(t, qdrantShard)
	ask := jsPanelFn(t, js, "qpColAsk")

	for _, need := range []string{
		"var offset = st.offsets[st.page] || '';",
		"'&limit=' + st.size",
		"(offset ? '&offset=' + encodeURIComponent(offset) : '')",
	} {
		if !strings.Contains(ask, need) {
			t.Errorf("这块面板的点页那一发缺 %s：翻页就不再是「顺着上一发的游标续」", need)
		}
	}
	for _, banned := range []string{"st.page *", "* st.size", "st.size *"} {
		if strings.Contains(js, banned) {
			t.Errorf("12e 里出现了 %s：偏移量被界面自己算出来了（带过滤词时这一发指向错的位置）", banned)
		}
	}
	if !strings.Contains(jsPanelFn(t, js, "qpColNext"), "st.offsets.push(st.nextOffset)") {
		t.Error("这块面板的下一页没把服务端游标压进栈里：翻页用的是哪一份游标就没了出处")
	}

	// 每页条数那一档跟实现类的夹顶对账：给出比后端上限更大的数就是在骗人
	//（后端静悄悄夹到 50，用户选了 100 却只拿到 50，界面那句「本页 50 条」读起来像少发了一发）。
	localSrc := readRepoFile(t, "../kb/qdrant/local_collections.go")
	one := regexp.MustCompile(`if limit > (\d+) \{`).FindStringSubmatch(localSrc)
	if one == nil {
		t.Fatal("实现类里那一句 limit 夹顶找不到了：每页条数那一档就没有了尺子")
	}
	floor, err := strconv.Atoi(one[1])
	if err != nil {
		t.Fatalf("夹顶那一句里的 %q 不是个数：%v", one[1], err)
	}
	biggest, offered := 0, 0
	for _, m := range regexp.MustCompile(`<option value="(\d+)">`).FindAllStringSubmatch(qdrantPanelRegion(t), -1) {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			t.Fatalf("每页条数那一档 %q 不是个数：%v", m[1], err)
		}
		offered++
		if n > biggest {
			biggest = n
		}
	}
	if offered != 3 {
		t.Errorf("这块面板的每页条数给了 %d 档，期望 3 档（10/20/50）", offered)
	}
	if biggest > floor {
		t.Errorf("这块面板的每页条数最大给到 %d，超过后端夹顶 %d", biggest, floor)
	}
}

// TestQdrantPanelAttrEscapingForUserNames 集合名与点 id 是这一族唯一两串**用户能自己决定**的值，
// 它们会被拼进 data-qp-col / data-qp-qcol / data-qp-id / data-qp-ppick 与 title。
//
// 与画布侧 alKbAttr 同一条理由，各自钉一份：esc 只换 & < >，双引号原样出去就会撑破属性，
// 而属性一断，后面那串就成了用户写的属性。Go 那道 kb.CheckCollectionName 只是第一层。
func TestQdrantPanelAttrEscapingForUserNames(t *testing.T) {
	js := readRepoFile(t, qdrantShard)
	attr := jsPanelFn(t, js, "qpAttr")
	if !strings.Contains(attr, `.replace(/"/g, '&quot;')`) {
		t.Error("qpAttr 不再换双引号：属性值一遇到 \" 就提前结束")
	}
	if n := regexp.MustCompile(`function qpAttr`).FindAllStringIndex(js, -1); len(n) != 1 {
		t.Errorf("qpAttr 有 %d 处定义，期望恰好 1 处（两份转义就会有一份漏掉双引号）", len(n))
	}
	for _, banned := range []string{
		`data-qp-qcol="' + c.name`, `data-qp-col="' + c.name`,
		`data-qp-id="' + s.id`, `data-qp-ppick="' + s.id`, `title="' + s.sourceName`,
	} {
		if strings.Contains(js, banned) {
			t.Errorf("出现了 %s：集合名/点 id 未经 qpAttr 就拼进了属性", banned)
		}
	}
	for _, need := range []string{"var nm = qpAttr(c.name || '')", "var id = qpAttr(s.id)", "+ esc(c.name || '')"} {
		if !strings.Contains(js, need) {
			t.Errorf("缺 %s：属性那几处的转义没了出处，或屏幕上那一列不再走 esc", need)
		}
	}
}

// TestQdrantPanelFaceSwitchIsOneFunnel 整面 ↔ 集合面换面只有 qpPaintFace 一个落笔点。
//
// 切面是这一族唯一会「整格黑掉」的动作：两处写 hidden 就有一处先漂，漂的结果是两面同时显形
// （画布侧 2026-10-11 那次黑屏就是同一形状），或点「← 返回」后集合面还挂在屏上。
// 数法按**两枚节点的名字**收，不按 `.hidden =` 的出现次数：新建集合表单与清空确认那两格也写
// hidden，那是同面之内的一次性展开，与换面是两件事，混进这条判据就会天天误报。
func TestQdrantPanelFaceSwitchIsOneFunnel(t *testing.T) {
	js := readRepoFile(t, qdrantShard)
	face := jsPanelFn(t, js, "qpPaintFace")
	for _, need := range []string{"faceInfo.hidden = on;", "panel.hidden = !on;"} {
		if n := strings.Count(face, need); n != 1 {
			t.Errorf("qpPaintFace 里 %s 出现 %d 次，期望 1 次", need, n)
		}
	}
	// 反向：漏斗之外不许出现这两枚节点的名字——换面若被人从另一处摸同一个节点，就是第二个出口。
	rest := strings.Replace(js, face, "", 1)
	for _, banned := range []string{"qpInfo", "colpanel"} {
		if n := strings.Count(rest, banned); n != 0 {
			t.Errorf("漏斗之外出现了 %d 处 %q：换面就有了第二个落笔点", n, banned)
		}
	}

	// DOM 那一头：两枚换面节点必须是**兄弟**，不是嵌套。
	// 嵌进去就会连「← 返回」一起被父节点藏掉——那是画布侧踩过的整格黑，两边各钉一遍。
	region := qdrantPanelRegion(t)
	infoLine := regexp.MustCompile(`(?m)^([ \t]*)<div class="kbmp-info" id="qpInfo">`).FindStringSubmatch(region)
	colLine := regexp.MustCompile(`(?m)^([ \t]*)<div class="kbmp-colpanel" data-qp-info="colpanel" hidden>`).FindStringSubmatch(region)
	if infoLine == nil || colLine == nil {
		t.Fatal("换面那两枚节点不再各占一行行首（写法或缩进一变，下面的兄弟判定就没有尺子了）")
	}
	if infoLine[1] != colLine[1] {
		t.Errorf("两枚换面节点的缩进不一样（%q 对 %q）：同一层的兄弟靠的是同一列缩进，缩进一变就说明有一枚被挪进了另一枚里面",
			infoLine[1], colLine[1])
	}
	_, afterInfo := cutAt(t, region, `<div class="kbmp-info" id="qpInfo">`, "信息面那一层")
	beforeCol, _ := cutAt(t, afterInfo, `<div class="kbmp-colpanel"`, "集合面那一层")
	if open, closed := strings.Count(beforeCol, "<div"), strings.Count(beforeCol, "</div>"); closed != open+1 {
		t.Errorf("两面之间 <div> 开了 %d 个、收了 %d 个，期望恰好多收 1 个（那一个是信息面自己的收尾）：两枚换面节点不再是兄弟", open, closed)
	}
	if n := strings.Count(region, `id="qpInfo"`); n != 1 {
		t.Errorf("面板区块里有 %d 处 #qpInfo，期望 1 处：信息面被画两遍时换面就会有一半藏不住", n)
	}
	// 初始态：集合面带着 hidden（不带的话，面板一打开就先闪一屏空的集合面），信息面不带。
	if strings.Contains(region, `<div class="kbmp-info" id="qpInfo" hidden>`) {
		t.Error("信息面默认 hidden：一次状态读都没发生时面板是一片空白")
	}
}

// TestQdrantPanelDestructiveActionsAreGated 三个危险动作的门槛，与「库信息」那一格逐条对齐
// （用户 2026-10-12 的裁定：与库信息一致）。这一格钉的是界面这半，Go 那半在
// TestKbCollectionNameIsGatedOnBothSides 与 handler 的用例里。
//
//	· 删除：在用的那一个根本不给入口（后端也闸着，但前端画一枚钮就是骗人挨一发 400）；
//	  其余各按一次要过一次 window.confirm。
//	· 清空：对**在用**的那一个也开放（那正是「重灌前清库」的入口），代价是必须把名字逐字打一遍，
//	  对不上当场就不发这一发。
//	· 集合表那一列「操作」必须在表头里，否则上面两枚钮没有地方长。
func TestQdrantPanelDestructiveActionsAreGated(t *testing.T) {
	js := readRepoFile(t, qdrantShard)
	src := readRepoFile(t, qdrantHandler)
	region := qdrantPanelRegion(t)

	list := jsPanelFn(t, js, "qdrantPaintList")
	if !strings.Contains(list, "<th>点数</th><th>操作</th>") {
		t.Error("集合表没有「操作」这一列：清空与删除两枚钮没有地方长")
	}
	if !strings.Contains(list, `c.active === true ? '' : '<button class="qp-btn" type="button" data-qp="delcol"`) {
		t.Error("在用的那个集合也画出了删除钮：后端会拒，界面上就该没有这一枚")
	}
	if !strings.Contains(list, `data-qp="clear" data-qp-col="' + nm`) {
		t.Error("清空钮没挂上集合名：那一枚按下去点的是「空名字」，确认框永远对不上")
	}
	// 清空那道逐字闸：界面这一半必须比名字，且把比对结果原样递进 confirm 字段。
	clear := jsPanelFn(t, js, "qpClearSubmit")
	for _, need := range []string{"if (typed !== cl.name) {", "qpPost('collection-clear', { name: cl.name, confirm: typed })"} {
		if !strings.Contains(clear, need) {
			t.Errorf("qpClearSubmit 缺 %s：逐字输入那道闸不再是当场就拦（或拦了却不把名字递出去）", need)
		}
	}
	if !strings.Contains(region, `data-qp-clear="name"`) {
		t.Error("面板 DOM 里没有逐字输入那一格：这道闸就没有输入处")
	}
	if !strings.Contains(jsPanelFn(t, js, "qpDelCol"), "window.confirm('确定删除集合") {
		t.Error("删除集合不再二次确认：一发 POST 就直接删掉整库数据")
	}
	// 反向：Go 那道闸也在，两半各拦一次才是「点错一下删不回」与「绕过界面也删不掉」两件事。
	for _, needle := range []string{`Str("confirm")`, "QD_CLEAR_UNCONFIRMED"} {
		if !strings.Contains(src, needle) {
			t.Errorf("handler 里没有 %q：界面那道逐字闸成了唯一的一道（脚本直接打这条出口就绕过了）", needle)
		}
	}
}
