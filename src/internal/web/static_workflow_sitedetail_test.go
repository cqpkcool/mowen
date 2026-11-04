package web

import (
	"strings"
	"testing"
)

// TestStatic_SiteFlowDetailJudgesExistenceFromTheServer 钉「查看这一份站点工作流」这一族（第 32 轮 N-18）。
//
// 病因形状：那一条右键菜单项是每一枚招聘源节点都给的，而它进去第一句读的是本地缓存 wfSiteFlows。
// 那张表在每次现读之前会被清空（wfLoadSiteFlows 头三行），整表读不出来时它留着空表 + 一句病因
// wfFlowCause——角标、属性窗、轮询那三处早已改吃 wfFlowCause，只有详情这一处还在拿「缓存里没有」
// 当「这枚还没生成」。于是列表接口断一次（超时、服务重启、那一轮读坏），用户右击看到的是一句
// 「这一份还没生成，没有可看的步骤」，而序列照旧在库里；单节点那一路接口本来分得清「真没生成」（found:false
// + 点名病因）与「读不出来」（500），短路直接把它绕过去了。
//
// 这一路只有三档形状，第四档不该在这里长出腿：交出整份 / found:false 说「还没生成」/ 单行读坏了自己
// 上 500（SiteFlowForNode 对解析不出来的 steps_json 是报错，不交出那一行）。列表回包才带得出的
// stepsCause 是第 25 轮 N-12b 给角标与属性窗那一族的（整表读时坏行照旧交出，所以只能带着病因交），
// 详情这一路压根收不到那一行——在这里补一支 if (d.stepsCause) 就是一条永远走不到的分支冒充覆盖。
//
// 两侧各钉三层：① 存在性只问服务器；② 那句谎的发射形状归零；③ 真没生成时先转述后台那句病因；
// ④ 空表只有一条出口，且这一路不吃列表那一枚字段；⑤ 请求本身断了要点名「读不出来」。
func TestStatic_SiteFlowDetailJudgesExistenceFromTheServer(t *testing.T) {
	site := readSplitShard(t, wfSiteFlowShard)

	// ① 函数体收不出来的话，下面每一格都会拿着整份文件当成「函数体」自证，所以先把它钉死。
	c := strings.Index(site, "function wfShowFlowDetail(nid) {")
	if c < 0 {
		t.Fatal("找不到 wfShowFlowDetail——详情那一路改名了，这一族的判据要跟着重定")
	}
	e := strings.Index(site[c:], "\n  }\n")
	if e < 0 {
		t.Fatal("wfShowFlowDetail 的函数体收不出来")
	}
	body := site[c : c+e]

	// 存在性不许读本地缓存：缓存空只说明「这一轮整表没读到」，不说明「这一份不存在」。
	if strings.Contains(body, "wfSiteFlows") {
		t.Fatal("详情那一路又拿 wfSiteFlows 当存在性判据了：整表读断一次就会被说成「这枚还没生成」")
	}
	if strings.Index(body, "api('GET'") > strings.Index(body, "d.found === false") {
		t.Fatal("问服务器排在判「有没有」之后：绕开接口的那一句先跑，坏读就永远冒充「没有」")
	}

	// ② 退役那句谎按发射形状归零（带引号整串，注释里引用这句话不会把围栏自己判红）。
	if n := strings.Count(site, `toast('这一份还没生成，没有可看的步骤', 'err')`); n != 0 {
		t.Fatalf("「这一份还没生成，没有可看的步骤」又当成发射形状出现（命中 %d 处）：它把一次坏读钉成「没有」", n)
	}

	// ③ 真没生成时先转述后台点名的那句病因，界面不许自己编一份（两处各写一份迟早分叉）。
	if !strings.Contains(body, "toast(d.cause || ") {
		t.Fatal("found:false 那一支不转述后台那句病因：接口点名「哪个站、右击哪里」白丢")
	}

	// ④ 空表只许一条出口，并且这一路不吃列表那一枚字段。
	//    「库里那一行 ready、步骤却读不出来」的形状在单行读那一档是报错（500），交不出那一行；
	//    把 stepsCause 搬进来不会多守住任何东西，只会让下一轮读到一条永远为假的判据。
	const emptyEmit = `'<tr><td colspan="4">（这份序列一步都没记下来）</td></tr>'`
	if n := strings.Count(body, emptyEmit); n != 1 {
		t.Fatalf("「一步都没记下来」那一行的发射支有 %d 条（应为 1）：多一条就是又开了一处不看读数的出口", n)
	}
	if strings.Contains(body, "stepsCause") {
		t.Fatal("详情这一路开始读 stepsCause：单行坏读是 500，那一枚字段只有整表读才带得出，" +
			"这一支分支永远走不到（真坏读的形状钉在角标与属性窗那一族）")
	}
	if !strings.Contains(body, `class="wf-flow-steps"`) {
		t.Fatal("步骤表整张没了：详情这一路的「交出整份」那一档不再是判据")
	}
	if strings.Contains(body, "已验证") {
		t.Fatal("详情弹层里出现「已验证」：逐步列出是一回事，替这一轮担保跑通过是另一回事")
	}

	// ⑤ 请求本身断了（500 / 超时）要点名「读不出来」，不许留白。
	if !strings.Contains(body, "toast('读不出来：'") {
		t.Fatal("详情读失败不点名：用户只看到一个没弹出来的窗，等于把一次坏读洗成一次没点")
	}
}
