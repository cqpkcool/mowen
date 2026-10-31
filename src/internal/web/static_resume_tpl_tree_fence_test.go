package web

// 「模板库左栏＝就地开合的树」的形状围栏（2026-10-25 用户裁定「右边的树型改成图三那种」）。
//
// 为什么单独成文：这一栏的**导航形状**在 2026-10-24 第七回合被改成「一层层进」（一次只列一层 +
// 行首一枚 `..`），2026-10-25 又改回树。两次都是纯形状，源码里就能判死，而形状最容易
// 在后续改动里被顺手改回去——把渲染换回「只列当前层」、或让 `..` 那一行长回来，
// 都不报错，只有量源码才看得见。所以这一族留在库内当第一道闸。
//
// 判的是这次改判的**承重那七条**，一条对一次真会坏掉的账：
// ① 一次列整棵树（递归渲染 + 目录在前），旧下钻的状态与类名整族退场
// ② 三角与缩进走共用构造器（app.js/01c 那两枚 window.* 出口），不许自己拼一份
// ③ 点目录行＝开合：只改展开集合并重画，不重拉
// ④ 开合不清选中（这一条与 dock 刻意相反，见下面注释）
// ⑤ 整树重拉后把「展开着但已不在树里」的那几层剔掉
// ⑥ 目录行与模板行同一档形状（「改成图三那种」说的是形状，不只是导航）
// ⑦ 三份右键菜单都给「刷新」（树自己不轮询，盘上变了只能靠它要回来）
// ⑧ 三份右键菜单也都给「在资源管理器中打开」，且条目→分发→POST→路由四层都接得上（2026-10-26）
// ⑨ 模板行也给菜单（2026-10-26 用户裁定「右击文件也需要弹出右击菜单」），
//    而菜单里那几条「目录属性」的动作落在**这份模板所在的那一层**（同日那一句
//    「如果是目录的属性，那么把文件所在的上级目录作为操作对象」）

import (
	"strings"
	"testing"
)

// TestResumeTemplateTreeRendersWholeTree 左栏一次列整棵树，旧那套「一层层进」整族不许长回来。
func TestResumeTemplateTreeRendersWholeTree(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	shard := readRepoFile(t, "static/split/agentloop.js/04a-resume-template-panel.js")

	render := jsFnRange(t, al, "alRtpRenderTree")
	if !strings.Contains(render, "(function walk(list, depth)") {
		t.Error("渲染不是**递归整棵树**：一次只列一层的写法会让树退化成一屏平表，三角也就无处可挂")
	}
	if !strings.Contains(render, "if (st.open[n.path]) walk(n.children, depth + 1)") {
		t.Error("子层不再按「这一层是不是展开着」长出来：三角开着而里面空着，或收着却还列着")
	}
	if !strings.Contains(render, "out.push(alRtpRenderDirRow(st, n, depth))") {
		t.Error("渲染里不拼目录行：这一栏没有目录行也就没有树")
	}
	// 反向：下钻那套（浏览层、取当前层、收敛浏览层、`..` 行、旧折叠树的三枚类名）不许回来。
	// 留着任何一枚都是两套导航互相盖——界面上一半按树走、一半按层走。
	for _, gone := range []string{"st.level", "alRtpLevelNodes", "alRtpKeepLevel", "alRtpRenderUpRow",
		"rtp-children", "rtp-toggle", "rtp-empty-sub"} {
		if strings.Contains(shard, gone) {
			t.Errorf("分片里又出现 %s：2026-10-25 起这一栏是就地开合的树，下钻/旧折叠树已整撤", gone)
		}
	}
	// 状态里那一枚展开集合必须存在且叫 open（叫 dir 会和「落点不许有第二处」那条围栏串撞名）。
	if !strings.Contains(shard, "tree: [], open: {} };") {
		t.Error("账本里没有展开集合 open（初值空＝库根恒开）：开合这个动作没有地方记账")
	}
}

// TestResumeTemplateTreeTwistyComesFromSharedSource 三角与缩进那一步都取共用构造器。
func TestResumeTemplateTreeTwistyComesFromSharedSource(t *testing.T) {
	al := readStatic(t, "agentloop.js")

	// agentloop.js 是另一份 IIFE，只能经 window 取（裸调用在渲染那一刻才炸，且只在模板库那一栏）。
	dir := jsFnRange(t, al, "alRtpRenderDirRow")
	if !strings.Contains(dir, "window.mowenTreeTwisty(true,") {
		t.Error("目录行不是用共用那枚三角：两处树会长出两种箭头（收起/展开各自的形状也对不上）")
	}
	if !strings.Contains(dir, "window.mowenTreeIndent") {
		t.Error("缩进不走共用那一步宽度：模板库与 dock 各缩进各的，同一棵树两处不一样深")
	}
	// 叶子同样要那枚**同宽**的空位：不给它，模板行的图标就比目录行左移一格。
	node := jsFnRange(t, al, "alRtpRenderNode")
	if !strings.Contains(node, "window.mowenTreeTwisty(false, false)") {
		t.Error("模板行没有那枚同宽的三角空位：文件图标与目录图标不在同一条竖线上")
	}
	// 不许自己再拼一份 svg：这一族的全部教训就是「同一个形状在两个表面上长成两种东西」。
	if strings.Contains(al, ".rtp-toggle") || strings.Contains(al, "class=\"ftw\"") {
		t.Error("三角又自己拼了一份：轮廓/尺寸必须只有 app.js/01c 一个出处")
	}
}

// TestResumeTemplateTreeToggleLegWithoutRefetch 点目录行＝开合：只改展开集合并重画，不发 GET。
func TestResumeTemplateTreeToggleLegWithoutRefetch(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	build := jsFnRange(t, al, "alResumeTemplateBuild")

	if !strings.Contains(build, "if (act === 'toggle') {") {
		t.Error("click 委托里没有 toggle 这一条腿：目录行画着三角、点下去却什么都没发生")
	}
	if !strings.Contains(build, "if (st.open[pa]) delete st.open[pa]; else st.open[pa] = true;") {
		t.Error("开合没有落在展开集合上：换一次渲染就没了，三角会自己弹回去")
	}
	i := strings.Index(build, "act === 'toggle'")
	if i < 0 {
		t.Fatal("找不到 toggle 这一条腿")
	}
	end := strings.Index(build[i:], "return; }")
	if end < 0 {
		t.Fatal("toggle 这一条腿没有收口（取窗形状变了，需要同步）")
	}
	// 整棵树已经在 st.tree 里；为「看一眼里面」再发一次 GET 是把视觉账记到网络上。
	if strings.Contains(build[i:i+end], "alResumeTemplateAskList") {
		t.Error("开合这一条腿又去重拉整棵树：数据本来就在 st.tree 里，开合不该发请求")
	}
}

// TestResumeTemplateTreeKeepsSelection 开合**不许**清选中：这是这一栏与 dock 刻意相反的一处。
//
// dock 那边（S.fileSel）记的是「哪一条是当前项」；这里的 st.sel 是节点配置里那个 theme 值，
// 会写进 workConfig——它指着的那一层收着也照样保住，只是那一枚 .on 不在可见的行里。
// 清空的下场是：展开一层看一眼再收起来，选中的那套模板没了，而配置格子里仍写着它——两栏开始分叉。
func TestResumeTemplateTreeKeepsSelection(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	build := jsFnRange(t, al, "alResumeTemplateBuild")

	i := strings.Index(build, "act === 'toggle'")
	if i < 0 {
		t.Fatal("找不到 toggle 这一条腿")
	}
	end := strings.Index(build[i:], "return; }")
	if strings.Contains(build[i:i+end], "st.sel =") {
		t.Error("开合这一条腿清了 st.sel：配置格子里那一行还指着选中的模板，两栏从此分叉")
	}
	// 选中的那一份仍按行键画 .on，所以判据得留痕：渲染那一行时比的仍是 st.sel。
	// 行键取**规范 id**（出厂件是裸名 classic），不取盘上那条 path：workConfig.theme 存的是裸名，
	// 按 path 比 = 每台升级过的机器都看着「没选中」，整树重拉那刻还会把选好的版式改成第一枚。
	tpl := jsFnRange(t, al, "alRtpRenderNode")
	if !strings.Contains(tpl, "var key = n.id || n.path;") {
		t.Error("模板行的行键不再取规范 id（n.id，回落 path）：出厂那一行会拿 内置/classic 去和 classic 比")
	}
	if !strings.Contains(tpl, "(key === st.sel)") {
		t.Error("模板行不再按 st.sel 画选中态：收起再展开那一枚高亮就不见了，与上面那条是同一件事的两半")
	}
	if strings.Contains(tpl, "n.path === st.sel") {
		t.Error("选中态退回按盘上路径比：theme 交的是规范 id，比不中就是「用的与选中的分叉」")
	}
}

// TestResumeTemplateTreePrunesOpenOnReload 整树重拉之后必须把「展开着但已经不在树里」的层剔掉。
//
// 这一份模板库是**全员共享**的（数据根下那一个 template/），另一扇窗、另一位员工可能删掉了
// 正展开着的那一层，或直接删了它的父层。不剔的下场是列表上凭空多出一个开着的分支位置，
// 而右键它的「新建目录」会把东西建进一个不存在的父层，后端当场报错。
func TestResumeTemplateTreePrunesOpenOnReload(t *testing.T) {
	al := readStatic(t, "agentloop.js")

	ask := jsFnRange(t, al, "alResumeTemplateAskList")
	if !strings.Contains(ask, "alRtpPruneOpen(m)") {
		t.Error("整树重拉后没有收敛展开集合：删掉那一层之后界面上仍挂着一个开着的空分支")
	}
	keep := jsFnRange(t, al, "alRtpPruneOpen")
	if !strings.Contains(keep, "if (!alRtpDirLive(st.tree, p)) delete st.open[p];") {
		t.Error("收敛不是「按树里还在不在剔」：按别的判据剔会留下指向已消失目录的展开项")
	}
}

// TestResumeTemplateTreeRowShapeIsOneLook 目录行与模板行同一档形状——「改成图三那种」说的是形状。
//
// 这一条是形状层面的对照判据（正对照）：两类的 padding / 圆角 / 字号若不逐字相同，
// 屏幕上就是两种行（一行有圆角铺色、一行通栏），而导航已经是同一套，人只会说「还是不一样」。
func TestResumeTemplateTreeRowShapeIsOneLook(t *testing.T) {
	item := cssRule(t, ".resume-tpl-panel .rtp-item")
	dir := cssRule(t, ".resume-tpl-panel .rtp-dir-row")
	for _, want := range []string{"padding: 3px 8px", "border-radius: 6px", "font-size: 13px", "align-items: center; gap: 4px"} {
		if !strings.Contains(item, want) {
			t.Errorf(".rtp-item 少了 %q：模板行的形状变了，与下面那条对照就失去意义\n%s", want, item)
		}
		if !strings.Contains(dir, want) {
			t.Errorf(".rtp-dir-row 少了 %q：目录行与模板行不是同一档形状，屏幕上又是两种行\n%s", want, dir)
		}
	}
	// 旧的折叠树样式（嵌套容器 / 切换钮 / 层内空态）不许留在 CSS 里：留着没人用是第二份形状账。
	// ⚠ 比的是**选择器那一格**（选择器后紧跟 `{` 或 `,`），不是子串：这一族的撤除理由就用文字点着
	//    这几枚类名写过一遍（见 27 分片顶上那段），按子串比会把注释判成回归。
	css := readRepoFile(t, "static/split/style.css/27-resume-template-panel.css")
	for _, gone := range []string{".rtp-children", ".rtp-toggle", ".rtp-empty-sub", ".rtp-node"} {
		if strings.Contains(css, gone+" {") || strings.Contains(css, gone+",") {
			t.Errorf("样式表里还有 %s 这一条规则：它服务的折叠树已整撤，这一条是没有人走的形状", gone)
		}
	}
}

// TestResumeTemplateTreeMenusAllHaveReload 三份右键菜单（目录行 / 模板行 / 库根空白）都给「刷新」。
//
// 树自己不轮询——模板库是盘上那一棵 template/ 的镜像，别人建了目录、别的窗删了模板，
// 这一栏都不会自己知道。少了这一条，用户要看见新东西只能关掉弹窗重开。
func TestResumeTemplateTreeMenusAllHaveReload(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	show := jsFnRange(t, al, "alRtpCtxShow")
	if n := strings.Count(show, "act: 'reload'"); n < 3 {
		t.Errorf("右键菜单里只有 %d 处「刷新」（目录行 / 模板行 / 库根空白三处都要给）：树没有第二条要回数据的路", n)
	}
	run := jsFnRange(t, al, "alRtpCtxRun")
	if !strings.Contains(run, "act === 'reload'") {
		t.Error("「刷新」那条没有接进分发处：菜单上点得动、点了没反应")
	}
}

// TestResumeTemplateTreeMenusAllHaveRevealInFolder 三份右键菜单也都要给「在资源管理器中打开」，
// 且这一条从条目到 handler 里那两跳**五层都得接上**（2026-10-26 用户点名给模板库补这一条）：
// 条目 → 分发 → 前端那条腿（含空白处递空串） → 路由注册 → handler 内「喂给尺子」与「起文件管理器」。
//
// 为什么按五层钉：这一条的后果长在应用外面（弹的是操作系统那一扇文件管理器窗口），
// 页面里既没有回执也没有可见状态——少一层接线，界面上照样是一张点得动的菜单，
// 而点了什么都不发生，只有源码量得出来。dock「文件」面板那条同名动作当年只钉了文案与分发，
// 于是「换了 act 名、路由没人注册」那种断法在这一栏是查不出的。
//
// 两处共用同一条文案也在这里判（agentloop.js 与 app.js 各三份）：这一条动作在两个树里是同一件事，
// 一个叫「在资源管理器中打开」、另一个叫「打开目录」，读起来就是两套菜单两种规矩。
func TestResumeTemplateTreeMenusAllHaveRevealInFolder(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	show := jsFnRange(t, al, "alRtpCtxShow")
	if n := strings.Count(show, "act: 'explorer'"); n < 3 {
		t.Errorf("右键菜单里只有 %d 处「在资源管理器中打开」（目录行 / 模板行 / 库根空白三处都要给）："+
			"少一处就是那一类目标没有第二条路找到盘上那一层", n)
	}
	run := jsFnRange(t, al, "alRtpCtxRun")
	if !strings.Contains(run, "act === 'explorer'") || !strings.Contains(run, "alRtpReveal(m, tg)") {
		t.Error("explorer 那条没接进分发处（或没递给 alRtpReveal）：菜单上点得动、点了没反应")
	}
	// 腿本身要 POST 到 /reveal，且**逐枚点名目标那一行**：库根那一条递空串（后端据此开模板库根），
	// 少了这一段 ternary，在某一层的空白处点它会开出库根——与「跟着眼睛看着的那一层走」那条口径相反。
	reveal := jsFnRange(t, al, "alRtpReveal")
	if !strings.Contains(reveal, "api('POST', alResumeTemplateUrl('/reveal')") {
		t.Error("alRtpReveal 没有 POST /template-library/reveal：这一条菜单不发请求")
	}
	if !strings.Contains(reveal, `tg.kind === 'root' ? '' : (tg.path || '')`) {
		t.Error("alRtpReveal 递的不是右键那一行的 path（空白处该递空串＝库根）：点开的是别的那一层")
	}
	// 失败那一路也要钉：这一条动作在页面里**没有成功侧的可见回执**（窗开在应用外面），
	// 报错是用户唯一量得到的一格。撤掉它，「点了没反应」就永远是「点了没反应」。
	if !strings.Contains(reveal, "st.error = (e && e.message) || '打不开文件管理器'") {
		t.Error("alRtpReveal 没把后端的报错递进 st.error：文件管理器没开成时界面上一片安静")
	}
	// 三层之外的第四层：后端注册。写了 handler 函数而没 r.Post，前端拿到的是 404，
	// 面板上那行红字用户看不出是「没接上」还是「盘上没这一份」。
	if !strings.Contains(goStripLineComments(readGo(t, "handler/loop_handler.go")), `r.Post(p+"/template-library/reveal"`) {
		t.Error("handler 没注册 POST /template-library/reveal：这条菜单点了必然 404")
	}
	// 第四层之外那两跳：handler 函数体里「body 的 path 真的喂给尺子」与「算出的目录真的交给文件管理器」。
	// 为什么要按函数切区域而不是全文找——全文找会得到「另一个 handler 也调过 openInExplorer」也算过，
	// 而这一格要钉的是这**一条**路由。少任一跳，前端拿到的仍是 200 与一个 dir，界面上毫无异样，
	// 只是文件管理器那一扇窗不开（或永远开库根那一层），而窗开没开在浏览器里量不到。
	open := goFnRange(t, goStripLineComments(readGo(t, "handler/loop_handler_resume_template.go")),
		"func (h *AgentLoopHandler) openTemplateFolder")
	if !strings.Contains(open, `render.TemplateRevealDir(h.resumeTplBaseDir(), c.Body().Str("path"))`) {
		t.Error("openTemplateFolder 没把 body 里的 path 递给 TemplateRevealDir：三类目标会全开同一层（多半是库根）")
	}
	if !strings.Contains(open, `openInExplorer(dir)`) {
		t.Error("openTemplateFolder 算出目录却没起文件管理器：这条菜单回 200 而什么都不开")
	}
	// 与 dock 那一栏同一条文案、同样三份（目录行 / 文件行 / 空白处）。
	app := readStatic(t, "app.js")
	if n := strings.Count(app, "act: 'explorer', label: '在资源管理器中打开'"); n < 3 {
		t.Errorf("dock 文件面板里同名条目只剩 %d 处：两栏共用一条动作，改一处另一处不许悄悄换名", n)
	}
	if !strings.Contains(show, "label: '在资源管理器中打开'") {
		t.Error("模板库那三处的文案与 dock 不一致：同一个动作在两棵树里叫两个名字")
	}
}

// TestResumeTemplateTreeFileRowHasMenu 模板行（含出厂那 9 份）也得呼出菜单——2026-10-26 用户裁定
// 「右击文件也需要弹出右击菜单」。
//
// 这一条是**改判**：2026-10-24 那一版把出厂行整排拒在菜单外（contextmenu 里写回执再 return），
// 理由成立（删与移两条后端都执行不了），但代价是这一类目标从此没有菜单——包括那几条**执行得动**的。
// 现在的口径是「照给，只收走删不了的那一条」，而「照给」这件事只有源码量得出来：
// 少这一枚 return，界面与多给一条没有区别（都是一张菜单），少给才是静默的那一半。
func TestResumeTemplateTreeFileRowHasMenu(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	build := jsFnRange(t, al, "alResumeTemplateBuild")

	// ① 出厂行那段回执之后**不许 return**：它原来是这道 return 把这一行整类挡在菜单外的。
	i := strings.Index(build, "if (tg.kind === 'tpl' && tg.builtin)")
	if i < 0 {
		t.Fatal("contextmenu 里没有按 tg.builtin 认出厂行：面板又回到「所有的行都给同一份菜单」")
	}
	tail := build[i:]
	j := strings.Index(tail, "alRtpCtxShow(m, e.clientX, e.clientY, tg)")
	if j < 0 {
		t.Fatal("contextmenu 那段没有把菜单呼出来：少这一行，所有目标一起没有菜单")
	}
	if strings.Contains(tail[:j], "return;") {
		t.Error("出厂行那段回执之后还有一道 return：右键它仍然呼不出菜单（2026-10-26 改判：照给，只删去的那一条不给）")
	}
	// ② 菜单那一侧按 builtin 收走删除这一条（后端 DeleteUserTemplate 按 IsBuiltinSlot 报死），
	//    其余条目照给——「在此…」那几条落在这份模板所在的那一层，与这一份能不能删无关。
	show := jsFnRange(t, al, "alRtpCtxShow")
	if !strings.Contains(show, "if (!target.builtin) items.push({ act: 'del'") {
		t.Error("模板行没有按 builtin 收走删除那一条：右键出厂件会给出一条点了必然报红的红字")
	}
	for _, want := range []string{"act: 'newtpl'", "act: 'newdir'"} {
		if strings.Count(show, want) < 2 {
			t.Errorf("%s 只在一类目标上给了：模板行不给「目录那几条」，这一类目标就没有菜单里那多半的内容", want)
		}
	}
}

// TestResumeTemplateTreeFileRowDirIsParent 模板行那几条「目录属性」的动作落在**它所在的那一层**
// （2026-10-26 用户裁定「如果是目录的属性，那么把文件所在的上级目录作为操作对象」）。
//
// 三层各有一样会漂的东西，落点 lost 一层就查不出来：
//  ① 行上有没有带上那条可以被算出父层的坐标（出厂件的 data-rtp-list 是裸名 classic，
//     与盘上那条 `内置/classic` 差着一整层——按它算父层会得到库根，
//     「在此新建…」于是把东西建到库根去，界面上却写的是「在此」）；
//  ② 分发处有没有那枚「模板行 ⇒ 它的父层」的 dir；
//  ③ 新建目录 / 移动进来这两条有没有真的用上它（教法写对了而支路没改，效果等于没写）。
func TestResumeTemplateTreeFileRowDirIsParent(t *testing.T) {
	al := readStatic(t, "agentloop.js")

	node := jsFnRange(t, al, "alRtpRenderNode")
	if !strings.Contains(node, `+ '" data-path="' + esc(n.path) + '"'`) {
		t.Error("模板行没挂 data-path（盘上那条真路径）：出厂件的规范 id 是裸名，按它算不出「内置」那一层")
	}
	build := jsFnRange(t, al, "alResumeTemplateBuild")
	if !strings.Contains(build, "path: item.getAttribute('data-path') || item.getAttribute('data-rtp-list')") {
		t.Error("contextmenu 没从 data-path 读盘上路径：右键目标里那一条又退回裸 id，父层算成库根")
	}
	// 与它相反的那一条是删除：它认规范 id（要在 st.list 里找到那一行拿名字），不能用盘上路径。
	if !strings.Contains(jsFnRange(t, al, "alRtpCtxRun"), "alResumeTemplateDelete(m, tg.kind === 'tpl' ? (tg.id || '') : (tg.path || ''))") {
		t.Error("删除没有按规范 id 走：它在 st.list 里按 x.id 找那一行，喂盘上路径会让回执上的名字变成一串路径")
	}
	for _, want := range []string{"alRtpCreateDir(m, dir)", "alRtpMoveTpl(m, m._rtp.sel, dir)"} {
		if !strings.Contains(jsFnRange(t, al, "alRtpCtxRun"), want) {
			t.Errorf("分发处没有 %s：右键模板行的「在此新建… / 把选中的模板移进来」仍然落在这份模板自己身上", want)
		}
	}
	// 与 dock「文件」面板同一口径（07a 的 fileCtxDir 也是「目录＝自己、文件＝它的父层」）：
	// 两棵树各写一套「文件的父层怎么算」，赢面是同一句话在两处慢慢长成两个意思。
	app := readStatic(t, "app.js")
	if !strings.Contains(jsFnRange(t, app, "fileCtxDir"), "return n.isDir ? n.path : fileParentDir(n.path)") {
		t.Error("dock 那一棵树的落点不再是「文件＝它所在那一层」：两棵树同一个动作落在两个不同的地方")
	}
}

// goFnRange 从 Go 源码里切出一枚函数的正文：从 anchor（函数签名那一段）起，到它之后第一条顶格的 `}`。
//
// 与 jsFnRange 同一个理由，只是语言换成 Go：**按区域找**而不是全文找——全文找会让「别的 handler 也调过
// 同名函数」冒充成「这一条路由接上了」，而一条路由的判据只能钉在它自己的 handler 函数体里。
// anchor 找不到时 Fatal 并点名，不许返回空串：空串会让下面每一格都读成「判据不满足」，
// 而真因是那个函数被改名或整段删了（这一格失明）。
func goFnRange(t *testing.T, src, anchor string) string {
	t.Helper()
	i := strings.Index(src, anchor)
	if i < 0 {
		t.Fatalf("Go 源码里找不到 %q —— handler 被改名或整段删了，本族判据在此失明", anchor)
	}
	j := strings.Index(src[i:], "\n}")
	if j < 0 {
		t.Fatalf("函数 %q 之后找不到顶格的收尾花括号：切界失效", anchor)
	}
	return src[i : i+j]
}
