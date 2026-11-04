// 这一条围栏钉的是「站点序列轮询句柄的形状」：一枚招聘源节点占一格，切工作流时整表收干净。
//
// 为什么要在 Go 侧钉一份 JS 的形状：轮询是界面上唯一把「生成中」收回来的机制——它一停，那一格
// 角标就永久停在「生成中」，既不是「未生成」也不是「失败」，是一句没人认领的话（口径②）。
// 上一版句柄是全局一枚 var：第一枚还在生成时右击第二枚的输出口，wfPollFlow 开头先把全局句柄
// clearInterval 掉，第二枚接过同一个名字，第一枚从此再没人读它的状态，只能靠重新选中这条工作流
// （wfLoadSiteFlows 会重画）才发现。这种形状 Go 编译期看不见、任何行为测试也不红，只能跨语言钉。
//
// 四条判据各自钉住一处，缺一处就有一格变异体活着：
//
//	① 句柄表按 node_id 分格，且全局那枚旧变量整族绝迹；
//	② wfPollFlow 里每一枚停机都走 wfPollStop(nid)，不许出现裸 clearInterval，也不许顺手收全表；
//	③ 整表收只住在 wfLoadSiteFlows 里，且收的是 Object.keys 全量；
//	④ 两枚帮手各定义一次，收完顺手删键（不删的话同节点重新生成会叠两个 interval）。
package workflow

import (
	"regexp"
	"strings"
	"testing"
)

// pollFenceJSRel 是被钉的那片前端。分片改名要同时改这里，别默默换成另一份。
const pollFenceJSRel = "src/internal/web/static/split/app.js/16j-workflow-siteflow.js"

// jsFuncBody 抠出 `function <name>(…) {` 那一段的函数体：从函数头起，到第一个「换行 + 两空格 + }」止
// （16j 整片是两空格缩进，函数尾就是这个形状）。
// 认不出来一律判红而不是返回空串——空串会让所有「含住 / 不含住」判据两边都成立，围栏就空转了。
func jsFuncBody(t *testing.T, js, name string) string {
	t.Helper()
	head := "function " + name + "("
	i := strings.Index(js, head)
	if i < 0 {
		t.Fatalf("16j 里认不出 function %s，这条围栏没法定位那一段（函数改名了？），本围栏要跟着改而不是空转", name)
	}
	end := strings.Index(js[i:], "\n  }")
	if end < 0 {
		t.Fatalf("function %s 的函数尾（换行+两空格+}）认不出来，围栏定位失效", name)
	}
	return js[i : i+end]
}

// countOldHandle 数「旧全局句柄」的引用：先把 wfFlowTimers 整词换成占位，再数剩下的 wfFlowTimer。
// Go 的 regexp 是不支持预查的 RE2，`wfFlowTimer(?!s)` 写不出来，所以用换词法而不是硬写前瞻。
func countOldHandle(js string) int {
	return strings.Count(strings.ReplaceAll(js, "wfFlowTimers", "@@MAP@@"), "wfFlowTimer")
}

// TestSiteFlowPollHandlesAreKeyedByNode 句柄必须是「一枚节点一格」的表，全局那一枚要整族绝迹。
//
// 抓住的变异：把表换回 `var wfFlowTimer = null`（本条第一判）、把 nid 换成别的键（第二判）、
// 表名改名（第三判——只换定义不换调用点是编不过的 JS 语法错，所以要在 Go 侧点名，别等浏览器）。
func TestSiteFlowPollHandlesAreKeyedByNode(t *testing.T) {
	js := readRepoFileOrDie(t, repoRootFromPkg(t), pollFenceJSRel)

	if n := countOldHandle(js); n != 0 {
		t.Errorf("16j 里还剩 %d 处全局句柄 wfFlowTimer 的引用：轮询又变回一条命脉了，第二枚节点一点生成就掐死第一枚", n)
	}
	if n := strings.Count(js, "var wfFlowTimers = {};"); n != 1 {
		t.Errorf("句柄表只该声明一次（var wfFlowTimers = {};），现数到 %d 处", n)
	}
	// 起手那一格必须按节点键存放，否则两张角标共用一句柄＝旧病换个写法。
	body := jsFuncBody(t, js, "wfPollFlow")
	if n := strings.Count(body, "wfFlowTimers[nid] = setInterval("); n != 1 {
		t.Errorf("wfPollFlow 里按 nid 存句柄的起手表达式应有 1 处（wfFlowTimers[nid] = setInterval(），现数到 %d 处", n)
	}
	// 键名要真是 nid，不是 wfId／下标之类：换错键同一条工作流上两枚还是会撞在一起。
	for _, bad := range []string{"wfFlowTimers[wfId]", "wfFlowTimers[i]", "wfFlowTimers[0]"} {
		if strings.Contains(body, bad) {
			t.Errorf("wfPollFlow 里出现了 %s：句柄按这个键存就不是一枚节点一格", bad)
		}
	}
}

// TestSiteFlowPollFlowStopsOnlyItsOwnSlot wfPollFlow 内部每一次停机只能收自己那一格。
//
// 为什么禁止裸 clearInterval：句柄存在表里，`clearInterval(wfFlowTimers[nid])` 手写一遍就少一次删键，
// 同节点下次重新生成会叠两个 interval（两条轮询同时往一份缓存里写）；走帮手是唯一会删键的收法。
// 为什么禁止全表收：轮询开头若调 wfPollStopAll，第一枚还在生成时第二枚点一下就把它收干了。
func TestSiteFlowPollFlowStopsOnlyItsOwnSlot(t *testing.T) {
	js := readRepoFileOrDie(t, repoRootFromPkg(t), pollFenceJSRel)
	body := jsFuncBody(t, js, "wfPollFlow")

	if n := strings.Count(body, "clearInterval("); n != 0 {
		t.Errorf("wfPollFlow 里有 %d 处裸 clearInterval：停机只许走会删键的 wfPollStop(nid)", n)
	}
	stops := regexp.MustCompile(`wfPollStop\(([^)]*)\);`)
	alls := strings.Count(body, "wfPollStopAll(")
	if alls != 0 {
		t.Errorf("wfPollFlow 里调了 %d 次 wfPollStopAll：一枚节点开始轮询不许把别的节点的轮询收干", alls)
	}
	var args []string
	for _, m := range stops.FindAllStringSubmatch(body, -1) {
		args = append(args, m[1])
	}
	// 停机点至少四处才铺得满这几条出口：换工作流守卫、超时、状态离开 generating、读数断了。
	// 写死 4 而不是 5：将来加一条出口不该把围栏顶红，但少任何一条真出口该红。
	if len(args) < 4 {
		t.Errorf("wfPollFlow 里的停机点只有 %d 处（已知至少 4 处：守卫／超时／完成／读断），有出口不再收轮询了", len(args))
	}
	for _, a := range args {
		if a != "nid" {
			t.Errorf("wfPollFlow 里有一枚 wfPollStop(%s)：停机参数不是 nid 就等于没收这一格的句柄", a)
		}
	}
}

// TestSiteFlowLoadStopsEveryPollOnSwitch 整表收只住在 wfLoadSiteFlows，且收的是全量。
//
// 这一半是「切工作流后旧轮询一直吃请求」那条老契约的落点：轮询打的是旧 wfId 的接口，
// 工作流都换了还在后台一轮一轮发请求，读回来的还是上一条的角标。
func TestSiteFlowLoadStopsEveryPollOnSwitch(t *testing.T) {
	js := readRepoFileOrDie(t, repoRootFromPkg(t), pollFenceJSRel)
	load := jsFuncBody(t, js, "wfLoadSiteFlows")
	if n := strings.Count(load, "wfPollStopAll();"); n != 1 {
		t.Errorf("wfLoadSiteFlows 里应有 1 处 wfPollStopAll();，现数到 %d 处（切工作流不收干全部轮询＝旧轮询继续吃请求）", n)
	}
	// 单格收法在整表层不许出现：「wfPollStopAll(」里不含「wfPollStop(」，所以两条计数各数各的。
	if n := strings.Count(load, "wfPollStop(nid)"); n != 0 {
		t.Errorf("wfLoadSiteFlows 里出现了 %d 处按节点单收：整表这一层只该走 wfPollStopAll，漏掉的那一格会继续吃请求", n)
	}
	all := jsFuncBody(t, js, "wfPollStopAll")
	if !strings.Contains(all, "Object.keys(wfFlowTimers)") {
		t.Errorf("wfPollStopAll 没有遍历 Object.keys(wfFlowTimers)：没有全量就没有「整表收」，它只收了某一把句柄")
	}
	if !strings.Contains(all, "wfFlowTimers = {};") {
		t.Errorf("wfPollStopAll 收完没有把表清成 {}：旧键留着，下一次读缓存会把已经停掉的句柄当成在跑")
	}
}

// TestSiteFlowPollStopHelpersAreDefinedOnceAndDeleteTheKey 两枚帮手各定义一次，收完删键。
//
// 定义两次＝后一份覆盖前一份，看起来一切正常，实际只有最后一份生效（这条家族第 25 轮踩过）；
// 不删键＝同节点重新生成叠两个 interval，两双眼睛往同一格缓存里写，读数会来回跳。
func TestSiteFlowPollStopHelpersAreDefinedOnceAndDeleteTheKey(t *testing.T) {
	js := readRepoFileOrDie(t, repoRootFromPkg(t), pollFenceJSRel)
	for _, name := range []string{"wfPollStop", "wfPollStopAll"} {
		if n := strings.Count(js, "function "+name+"("); n != 1 {
			t.Errorf("function %s( 定义了 %d 次，应为 1 次（两次就是后一份悄悄盖掉前一份）", name, n)
		}
	}
	stop := jsFuncBody(t, js, "wfPollStop")
	if !strings.Contains(stop, "delete wfFlowTimers[nid];") {
		t.Errorf("wfPollStop 收完没删键：同节点下次重新生成会叠两个 interval")
	}
	if !strings.Contains(stop, "clearInterval(t)") {
		t.Errorf("wfPollStop 里没有 clearInterval(t)：这一枚根本没停，只是把键删了（句柄漏在后台跑）")
	}
}
