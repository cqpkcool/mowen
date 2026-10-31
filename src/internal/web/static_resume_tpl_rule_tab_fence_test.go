package web

// 「模板」栏右栏**两级页签 + 数据规则页**的跨语言围栏（2026-10-26）。
//
// 为什么单独成文：static_resume_node_config_contract_test.go 已经顶在体量围栏的 1,000 行天花板上，
// 而这一批判据钉的是一件独立的事——**这一栏只有模板与模板约束两样东西**。
//
// 形状改判的因果：右栏原来是「改模板 / 预览 / 数据 JSON」三条平铺页签，其中「数据 JSON」那一格
// 让人编辑的只是一份**预览用的演示数据**——真正跑画布时数据由上游节点生成，在这一格怎么改都不
// 改变任何运行结果。用户裁定：那一格连同「数据预览」一起撤掉，右栏改成一个模板页（预览 / 代码
// 两个子页签）＋一个数据规则页（JSON Schema），并且「每一个 html 模板页对应一个 json schema，
// 每个 json schema 都由 html 模板推导而来」。
//
// 于是这三条必须钉住，否则改动会在没人报错的情况下漂回去：
//  1. 两级页签各走各的钩子（一级 data-rtp-tab / 二级 data-rtp-sub）：共用一枚钩子的后果是
//     「点二级页签完全没反应」——这一族的老坑（当年 data-rtp="list" 就是这么吃掉整列行的点击的）；
//  2. 数据规则页**只读**：它是模板的派生视图，可编辑就等于养第二份账（模板一动，这一格写的与
//     模板要的就分叉，而分叉之后没有任何一处会报错）；
//  3. schema 与栏目清单是**同一次 GET** 的两个出口，面板上不存第二笔账。
//
// 这些只能钉接线与形状，钉不住「真浏览器里点下去切不切」——那一路在 e2e/verify_resume_tpl_upload.js
// 里量（真 Chrome + 真点击）。

import (
	"strings"
	"testing"
)

// TestResumeTemplateTabsAreTwoLevels 右栏是「HTML模板 / 数据规则」两条一级页签，
// 「HTML模板」下是「模板预览 / 模板代码」两条二级页签，且**两级各走各的钩子**。
func TestResumeTemplateTabsAreTwoLevels(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	shard := readRepoFile(t, "static/split/agentloop.js/04a-resume-template-panel.js")

	// ① 一级两枚、二级两枚，且二级用的是**另一枚**钩子（data-rtp-sub）。
	//    共用 data-rtp-tab 的后果：closest('[data-rtp-tab]') 先命中二级那一枚，
	//    而一级页签上根本没有 'preview'/'code' 这一档 ⇒ 点了完全没反应（最难查的那一族）。
	for _, want := range []string{
		`data-rtp-tab="tpl">HTML模板`,
		`data-rtp-tab="rule">数据规则`,
		`data-rtp-sub="preview">模板预览`,
		`data-rtp-sub="code">模板代码`,
	} {
		if !strings.Contains(shard, want) {
			t.Errorf("骨架缺 %s：两级页签的形状不对（用户 2026-10-26 裁定）", want)
		}
	}
	// 老那三枚平铺页签不许再长回来：留着就是两个入口说同一件事，改一处另一处开始漂。
	for _, bad := range []string{`data-rtp-tab="edit"`, `data-rtp-tab="data"`, `data-rtp-pane="data"`} {
		if strings.Contains(shard, bad) {
			t.Errorf("骨架还留着 %s：三条平铺页签那一版已经撤掉（改模板=模板代码、数据 JSON=数据规则）", bad)
		}
	}

	// ② 委托里两级都要接，且**二级那一支排在一级之后、data-rtp 之前**：
	//    二级那两颗钮的祖先是 .rtp-tabs-sub（它挂着 data-rtp="subtabs"），
	//    落在 closest('[data-rtp]') 之后只会被认成 act='subtabs'，没人认得这一下点击。
	//    ⚠ 比的是那三行**声明**（带变量名），不是裸字符串：注释里也在讲这三个钩子，
	//       按裸串取位置会取到注释那一次，断言就变成了在测注释。
	click := jsFnRange(t, al, "alResumeTemplateBuild")
	order := []string{
		`var tabBtn = e.target.closest ? e.target.closest('[data-rtp-tab]') : null;`,
		`var subBtn = e.target.closest ? e.target.closest('[data-rtp-sub]') : null;`,
		`var t = e.target.closest ? e.target.closest('[data-rtp]') : null;`,
	}
	last := -1
	for i, want := range order {
		at := strings.Index(click, want)
		if at < 0 {
			t.Fatalf("委托里没有这一行 %s：那一级页签根本接不到点击", want)
		}
		if i > 0 && at < last {
			t.Errorf("这一行排在了上一层钩子之前：%s ——点击会被上一层抢走，那一排页签点了没反应", want)
		}
		last = at
	}

	// ③ 状态是**两枚**（tab / sub）而不是合成一枚：一级与二级是两层开关，
	//    合成一枚就得靠「切回 HTML模板 时猜上一次看的是哪一格」——一份看不见的隐式状态。
	st := jsFnRange(t, al, "alRtpState")
	if !strings.Contains(st, "tab: 'tpl'") || !strings.Contains(st, "sub: 'preview'") {
		t.Error("面板状态没有两级各一枚：切回「HTML模板」时会停在一条猜出来的页签上")
	}
	// 重画按两枚算，且「预览格不存在（渲染节点）」时回落到代码格，不许停在一条看不见的页签上。
	paint := jsFnRange(t, al, "alResumeTemplatePaint")
	for _, want := range []string{
		`st.tab === 'rule' ? 'rule' : (st.sub === 'code' ? 'code' : 'preview')`,
		`!st.panel.querySelector('[data-rtp-pane="preview"]')) want = 'code'`,
	} {
		if !strings.Contains(paint, want) {
			t.Errorf("重画少了 %s：两级页签的落格算错了（渲染节点会停在不存在的预览格上）", want)
		}
	}
}

// TestResumeTemplateRulePageIsEditableFileBackedSchema 数据规则页显示的是**这一份模板自己的规则文件**
// `<名>.schema.json`（2026-10-26 用户裁定：可修改、每个模板对应一个文件）。
//
// 判据与上一版相反的那一条（只读）已被用户改判：只读的理由是「它是模板的派生视图」，
// 而落盘之后它就不再是派生视图——它是这一份模板对外声明的契约，人可以改宽改严，
// 改完写回那一枚文件；模板改了也不会把它冲掉（盘上有就认盘上那一版）。
func TestResumeTemplateRulePageIsEditableFileBackedSchema(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	hs := readGo(t, "handler/loop_handler_resume_template.go")
	shard := readRepoFile(t, "static/split/agentloop.js/04a-resume-template-panel.js")

	// ① 那一格**不带** readonly，且旁边有一颗「保存规则」钮（能改却无处存＝改了不落地）。
	if strings.Contains(shard, `data-rtp="rule" spellcheck="false" readonly`) {
		t.Error("数据规则那一格还是 readonly：2026-10-26 用户裁定了它可修改（存进 <名>.schema.json）")
	}
	if !strings.Contains(shard, `data-rtp="rulesave"`) {
		t.Error("数据规则那一页没有「保存规则」钮：可改的框没有存的地方，改完等于没改")
	}
	// 那一页必须交代「存的是哪一枚文件、与模板同住同走」，否则改了一份看不见在哪的文件。
	if !strings.Contains(shard, `data-rtp="rulefile"`) || !strings.Contains(shard, "与模板同目录同住") {
		t.Error("那一页没写明规则文件的名字与落点：改的是哪一份文件在界面上看不见")
	}
	// 界面上必须说清两种出处的差别（盘上那一版 / 按模板推导的那一版）：
	// 落盘之后这两版可能不一样，而框里长得一模一样，不说就是一笔糊涂账。
	srcFn := jsFnRange(t, al, "alRtpRuleSrc")
	for _, want := range []string{"盘上那一版", "按这份模板推导的那一版", "已改成自己写的这一版"} {
		if !strings.Contains(srcFn, want) {
			t.Errorf("那一句来源说明缺 %q：盘上那一版与现推那一版在界面上长得一样，不说清就是糊涂账", want)
		}
	}
	// 等待/空态都要有话说——一个空框会被读成「这功能没做」。
	for _, want := range []string{"正在读这份模板的数据规则", "没读到这份模板的数据规则", "先在左边选中一份模板", "它不读数据，也就没有数据规则"} {
		if !strings.Contains(srcFn, want) {
			t.Errorf("那一句来源说明缺 %q：空态与等待态没有交代，空框会被读成功能没做", want)
		}
	}
	// 换选中必须作废草稿（与代码格那条串台同一个形状：改 A 没保存、点中 B 一存就写串了）。
	sel := jsFnRange(t, al, "alResumeTemplateSelect")
	if !strings.Contains(sel, "st.schemaDirty = false") {
		t.Error("换选中没作废数据规则草稿：改 A 的规则不保存、点中 B 再保存，就把 A 写进了 B 的文件")
	}

	// ② schema 与栏目清单（roots）是**同一次 GET** 的两个出口，面板上只有一笔账。
	//    两处各读一次 ⇒ 同一份模板在页面上出现两个形状，改一处另一处就开始漂。
	load := jsFnRange(t, al, "alRtpLoadSchema")
	for _, want := range []string{
		"alResumeTemplateUrl('/schema')",
		"st.roots = (d && d.roots) || []",
		"st.schema = (d && d.schema) || ''",
		"st.schemaFor = id",
		// 盘上那一枚文件的两格账（fromFile / file）：界面念的就是它们，缺一格那一页就开始瞎说。
		"st.schemaFrom = !!(d && d.fromFile)",
		"st.schemaFile = (d && d.file) || ''",
	} {
		if !strings.Contains(load, want) {
			t.Errorf("读规则那一路缺 %s：schema 与栏目清单不是同一次回包，面板上就是两笔账", want)
		}
	}
	// 只对同一份模板读一次；失败也要把归属落下来，否则「重画→再读→失败→再重画」会无限重试。
	if !strings.Contains(load, "if (st.schemaFor === id) return;") || !strings.Contains(load, "st.schemaFailed = true;") {
		t.Error("读规则那一路没有归属账：换模板会重复发 GET，读失败还会无限重试")
	}
	// 两处旧的 roots 专用状态不许再留（它们是上一版「只为勾选框读一次」的账）。
	// ⚠ 带左括号比对：注释里还提到过那枚旧函数名的来历，按裸名取会命中注释自己。
	for _, bad := range []string{"st.rootsFor", "st.rootsBusy", "st.rootsFailed", "alRtpLoadRoots("} {
		if strings.Contains(al, bad) {
			t.Errorf("还留着 %s：栏目清单已经有了一次 GET 的归属账，这是第二套", bad)
		}
	}

	// ③ 后端真的投影了 schema 这一格，前端也真的读了它（少一侧＝界面上读的是空气）。
	if !strings.Contains(hs, `Put("schema"`) {
		t.Error("handler 没有 Put(\"schema\")：前端那一页读的是一枚没投影出去的字段")
	}
	// 推导函数必须是**模板字节**那一趟（带 sha256 缓存），不是另起一份推导。
	if !strings.Contains(hs, "render.DocSchemaOf(") {
		t.Error("handler 的 schema 不是由模板字节推导来的：模板改了这一页不会跟着变")
	}
	// 盘上有规则文件时必须认盘上那一版（顺序反了＝人改过的规则被下一次推导静默冲掉）。
	if !strings.Contains(hs, "render.UserSchemaBytes(") || !strings.Contains(hs, `Put("fromFile"`) {
		t.Error("读规则没有先认盘上那一枚文件：人存过的那一版会被重推的那一版冲掉，且没有任何报错")
	}
	// 保存那一腿（POST /schema）必须真的落盘，且写的是同一枚文件。
	if !strings.Contains(hs, "render.SaveUserSchema(") {
		t.Error("没有保存规则那一腿：可改的框改完无处可存")
	}
	// 路由必须两头都注册（routes.go 那张表 + handler 里的分发），少一处＝404。
	rt := readGo(t, "routes.go")
	if !strings.Contains(rt, `{"/api/ai/workers/:workerId/agentloop/template-library/schema", "agentloop"}`) &&
		!strings.Contains(rt, `{"POST", "/api/ai/workers/:workerId/agentloop/template-library/schema", "agentloop"}`) {
		t.Error("routes.go 没有登记 schema 那条路由")
	}
	rg := readGo(t, "handler/loop_handler.go")
	if !strings.Contains(rg, `r.Post(p+"/template-library/schema"`) {
		t.Error("handler 没有把 POST /template-library/schema 接上分发：那一颗保存钮点下去是 404")
	}

	// ④ 切到数据规则那一页要**先发请求再重画**：先重画会让这一格先念一句
	//    「模板里没有任何引用」（还没读就说结论），下一帧才换成「正在推导…」。
	sw := jsFnRange(t, al, "alResumeTemplateSwitchTab")
	iLoad := strings.Index(sw, "alRtpLoadSchema(m)")
	iPaint := strings.Index(sw, "alResumeTemplatePaint(m)")
	if iLoad < 0 || iPaint < 0 || iLoad > iPaint {
		t.Error("切页签时先重画再发请求：这一格会闪一句「模板里没有任何引用」的假话")
	}
}
