package web

// 「模板」那一栏的注册与形状、上传浮层那几态的跨语言围栏。
//
// 2026-10-25 从 static_resume_node_config_contract_test.go 拆出：那一片被本批新增的判据顶到 1,060 行，
// 撞上体量围栏（千行）。这一族用例全是「读前端文本再比形状」，函数之间没有共享闭包
// （helper readStatic / readGo / jsFnRange / jsBranchBody 住在 static_contract_test.go 与
// static_e2e_config_contract_test.go，包级可见），所以按「面板自己的形状」与「键名、取值域同源、
// 登记穷尽」切两刀是安全的：判据一条不减，只是各管一段。
// 本片盘点：模板栏注册与重绘后接线、它不是覆盖层、上传浮层的四态、行点击分发、「模板来源」档位提示。

import (
	"regexp"
	"strings"
	"testing"
)

// TestResumeTemplatePanelRegisteredAndRewired 「模板」那一栏必须真的注册在节点弹窗上，
// 且「配置」栏重绘之后重新接线。
//
// 两条各拦一种静默：
//   - 没注册 / 门控写错 = 面板上根本没有这一栏，theme 只能靠手打 workConfig（用户点的入口没了）；
//   - 重绘后不接线 = 切一次节点类型就把刚选的那一行静默退回库里的旧值
//     （04b 里那条既有缺陷 TestWordTemplateUploadRebindsAfterTypeSwitch 的同一个实例，
//     只不过这次失联的是「选中项 → 隐藏格子」的推送而不是按钮监听）。
func TestResumeTemplatePanelRegisteredAndRewired(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	if !strings.Contains(al, "{ id: 'resume-tpl', label: '模板'") {
		t.Fatal("节点弹窗没有注册「模板」这一栏")
	}
	ut := jsFnRange(t, al, "updateTabs")
	if !strings.Contains(ut, "show['resume-tpl']") {
		t.Error("updateTabs 没有开关「模板」这一栏：它会常驻在所有 18 类节点上，plan 节点也去拉模板库")
	}
	for _, typ := range []string{"model-constraint", "template-render"} {
		if !strings.Contains(ut, "'"+typ+"'") {
			t.Errorf("门控里没有 %s：那一类的模板栏被整块藏掉（它是唯一读 theme 的两类之一）", typ)
		}
	}
	// 判据收窄到重绘那一句的近旁（与 Word 模板那本同一口径）：只判「updateTabs 里含有」会被
	// 弹窗打开时那一次调用顶住，删掉重绘后的接线照样绿。
	i := strings.Index(ut, "cfgEl.innerHTML = alNodeConfigTab")
	if i < 0 {
		t.Fatal("updateTabs 里找不到重绘 #alNodeCfg 那一句：本围栏靠它取窗口（形状变了要同步）")
	}
	win := ut[i:min(len(ut), i+260)]
	if !strings.Contains(win, "alBindResumeTemplatePanel(m)") {
		t.Fatal("重绘「配置」栏之后没有重新接线：切一次类型，刚选的模板会静默退回库里那一份")
	}
	// 函数必须在 IIFE 顶层（两格缩进），不许住在画布渲染函数的函数体里。
	// 02 那一片收尾时留着 `{` 没关，02a~02d 与 03 整段其实都在 alRenderCanvasModal 体内（四格缩进）；
	// 面板若跟着住在那儿，就成了那颗函数的局部函数——04b 的 updateTabs 根本调不到它，
	// 真浏览器里的长相是「切类型后一整栏空白」+ 一句 alBindResumeTemplatePanel is not defined
	//（2026-10-21 就是这么抓到的，故判据钉在缩进上：本仓的分片拼接只认文件名序，不认作用域）。
	if !strings.Contains(al, "\n  function alBindResumeTemplatePanel(m) {") {
		t.Error("alBindResumeTemplatePanel 不在 IIFE 顶层（两格缩进）：它会被关进画布函数的体内，节点弹窗调不到")
	}
	bind := jsFnRange(t, al, "alBindResumeTemplatePanel")
	// 幂等三件套：状态挂弹窗实例、骨架只建一次、列表只拉一次。少任一件 = 点一次接线多挂一层。
	// 认的是「在接线那一刻把状态挂到弹窗实例上」那一句，不是「字段名在场就行」：
	// 取状态那个 getter 里也写着 `var st = m && m._rtp`，光查名字会被它蒙过去
	//（2026-10-23 台账 F5 那一格就是这么逃的——把创建那两行换成 window 级单例，围栏照旧绿）。
	if !strings.Contains(bind, "m._rtp = alRtpState()") {
		t.Error("面板状态不是在接线那一刻挂到弹窗实例 m 上：节点弹窗可以叠着开，串台会把 theme 写进另一颗节点")
	}
	if strings.Contains(al, "var _rtp = {") {
		t.Error("模块级那份 _rtp 单例又长回来了：跨弹窗串台（上一颗节点选中的模板会跟着开进下一颗）")
	}
	if !strings.Contains(bind, "st.loaded || st.busy") {
		t.Error("重调时没有「已经拉过就不再拉」的闸：每切一次类型都白发一次 GET /template-library")
	}
	if !strings.Contains(bind, "alRtpPushTheme(m)") {
		t.Error("接线入口没有把选中项推回 theme 那一格：面板显示的与保存写入的变成两笔账")
	}
	// 没有 theme 那一格就不该动手（否则 plan 之类节点也会去拉模板库）。
	if !strings.Contains(bind, "alRtpThemeField(m)") {
		t.Error("接线入口没先取 theme 那一格：判据变成了「这一栏在不在」而不是「这一类读不读 theme」")
	}
	// 删掉选中的那一份后格子必须跟着换，否则保存下去是一个悬空 id。
	del := jsFnRange(t, al, "alResumeTemplateDelete")
	if !strings.Contains(del, "alResumeTemplateSelect(m, st.list[0].id)") {
		t.Error("删掉本节点选中的模板后没有改选：面板与保存下去的 id 会分叉")
	}
}

// TestResumeTemplatePanelIsNotAnOverlay 这一栏的形状：住在节点弹窗的栏里，不再是盖住画布的浮层。
//
// 用户裁定「工具栏上的简历模板就不要了」，浮层那一族（absolute + inset:0 + .active 开关 + 自带标题栏
// 与关闭钮）整批退场。留着它们的后果不是难看而是**看不见**：栏内没有确定高度时，
// iframe 那条 flex:1 会塌成零字节高，A4 预览一片空白而每一步都显示成功。
func TestResumeTemplatePanelIsNotAnOverlay(t *testing.T) {
	css := readStatic(t, "style.css")
	rule := cssRule(t, ".resume-tpl-panel")
	for _, gone := range []string{"position: absolute", "inset: 0", "z-index"} {
		if strings.Contains(rule, gone) {
			t.Errorf(".resume-tpl-panel 里还有 %q：它已经不是浮层，压在弹窗栏里会变成盖住整张画布", gone)
		}
	}
	if strings.Contains(css, ".resume-tpl-panel.active") {
		t.Error(".active 那一条开关还在：栏的显隐归 .wm-pane，留着就是两套显示判据")
	}
	// iframe 不塌零的保护从「身体上一条写死的 clamp」换成「宿主→面板→身体一路 flex 接满」：
	// .wm-pane 那一格本就 flex:1 1 auto 拉满整栏（04 分片 2026-10-12「不要留那么多空位置」），
	// 宿主与面板若按内容高待着，栏底就空出一条深色带——1080p 实测 262px、屏越高越长
	// （2026-10-22 用户截图「去掉框起来的部分，空白太多了」框的就是那一条）。
	// 判据因此钉整条链：少任何一环 flex:1 1 auto，高度就在这里断，A4 预览当场塌成零字节高
	// （看得见列表、看不见页面）——旧判据只认身体上那条裸 height，接满之后它已换成 height:auto，
	// 按老判据会误放行「把 flex 链拆了只留 height:auto」那种退法。
	// 2026-10-23 链上又长了三环：右栏 .rtp-main、它底下的内容区 .rtp-stage，以及把「两条页签 + 内容区」
	// 整块包住的那一环 .rtp-cover（2026-10-25 之前那张上传录入表单的定位锚就是它，锚已上移到 .rtp-body）。
	// 一并点名是因为新环漏 flex 的长相与新环断掉一样：列表照旧，预览与那张表单一起没了高度。
	for _, sel := range []string{"#alRtpHost", ".resume-tpl-panel", ".resume-tpl-panel .rtp-main", ".resume-tpl-panel .rtp-cover", ".resume-tpl-panel .rtp-stage"} {
		rule := cssRule(t, sel)
		if !strings.Contains(rule, "flex: 1 1 auto") || !strings.Contains(rule, "min-height: 0") {
			t.Errorf("%s 少 flex:1 1 auto 或 min-height:0：高度链断在这一环——栏底空一条深色带，A4 预览也可能塌成零字节高\n%s", sel, rule)
		}
	}
	// 身体那一环：flex 接满 + 一条像素 min-height 兜小窗（栏比它矮时整块交给 .wm-form 滚）。
	body := cssRule(t, ".resume-tpl-panel .rtp-body")
	if !strings.Contains(body, "flex: 1 1 auto") || !regexp.MustCompile(`(?m)^[ \t]*min-height:[ \t]*\d`).MatchString(body) {
		t.Errorf(".rtp-body 接不满（要 flex:1 1 auto + 一条像素 min-height 兜小窗）：栏底空带或预览塌零\n%s", body)
	}
}

// TestResumeTemplateUploadPanelIsClosableOverlay 那颗上传钮收进「+」点开的一张**录入表单**
// （2026-10-23 两次截图裁定：第一刀收进一张可关的浮层，同日第二刀改判「不采用弹出窗，用 modal-box
// 样式录入框、覆盖整片右栏内容区、提示词录入为 memo」；2026-10-25 第三刀「建界面要覆盖在一整块区域上」：
// 那一整块是**整片面板**，左栏「模板库」那一列也一起盖住）。
//
// 这一族的形状改动全是字符串接线：少任何一处都编译得过去、e2e 那侧也照样能把文件塞进那个 input，
// 而下面这些漏法各有各的静默长相——
//   - 少了 .rtp-upload-form[hidden] 那一条样式 ⇒ .modal-box 那条 display:flex 盖掉 hidden 属性默认的
//     display:none，那张表单**永远关不上**（按 ✕ 与「取消」都完全没变化）；
//   - 少了 .rtp-body 的 position:relative（2026-10-25 起定位锚在它身上，旧版在 .rtp-cover）
//     ⇒ inset:0 的锚落到更外面那层定位上下文上，这张表单盖住整张画布——正是上一条围栏当年禁掉的那个形状；
//     锚退回到 .rtp-cover 则左栏「模板库」那一列整列露在表单旁边（「没盖住」）；
//   - 少顶掉 .modal-box 那四条尺寸（width / max-width / height / max-height 都按屏算）⇒ 它退回居中一小块，
//     盖不满用户圈的那一片；
//   - 把 .rtp-notice 圈进表单那一片 ⇒ 「正在调用模型整理模板…」那一句被自己的表单盖住，同步等待长得像卡死；
//   - 入口与开关各写各的（委托里不落 st.upOpen、paint 不按它落 hidden）⇒ 点「+」什么也不发生；
//   - 提交回到「选完文件即发」⇒ 表单里那颗「取消」永远来不及按，用户换一份文件就白等一趟模型。
func TestResumeTemplateUploadPanelIsClosableOverlay(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	css := readStatic(t, "style.css")
	build := jsFnRange(t, al, "alResumeTemplateBuild")
	paint := jsFnRange(t, al, "alResumeTemplatePaint")
	upload := jsFnRange(t, al, "alResumeTemplateUpload")
	state := jsFnRange(t, al, "alRtpState")
	// 2026-10-25 起那张表单盖的是**整片 .rtp-body**（左栏模板库 + 右栏页签与两格内容），
	// 定位锚因此从 .rtp-cover 上移到 .rtp-body。下面这些判据按「表单整块住在 .rtp-body 里、
	// .rtp-notice 留在它外面」取形（旧的 coverEnd 判据认的是右栏那一块，认不出左栏露着没盖）。

	// ① 三条腿各管一半：**开**只有右键菜单那一条「新建模板」（2026-10-24 用户裁定「那个按钮就不要了」，
	//    栏顶那枚「+」整撤），卡头那枚 ✕ 与页脚那颗「取消」只关（同一个钩子两枚钮），页脚那颗只提交。
	for _, hook := range []string{`data-rtp="upop-pop"`, `data-rtp="upclose"`, `data-rtp="upgo"`} {
		if !strings.Contains(build, hook) {
			t.Errorf("骨架里没有 %s：那张表单少了本体、关或提交的那一半", hook)
		}
	}
	ctxRun := jsFnRange(t, al, "alRtpCtxRun")
	if !strings.Contains(ctxRun, "'newtpl'") || !strings.Contains(ctxRun, ".upOpen = true") {
		t.Error("右键菜单没有「新建模板」那一条把表单打开：那张表单从此没有入口（栏顶那枚「+」已撤，见 04a 口径 5）")
	}
	if !strings.Contains(build, "st.upOpen = false") {
		t.Error("委托没有落 st.upOpen = false：那两枚关的钮点了完全没反应（开关只有这一枚，见 04a 口径 5）")
	}
	if !strings.Contains(build, "act === 'upgo'") {
		t.Error("委托没有认 upgo：页脚那颗「生成 HTML 模板」画出来了却没人接（表单填得再满也发不出去）")
	}
	if !strings.Contains(state, "upOpen: false") {
		t.Error("面板状态没有 upOpen 这一枚、且缺省为关：要么进这一栏就先铺上一张表单，要么开关根本没有记账的地方")
	}
	// ② 显隐唯一的同步点是 paint（与两条页签同一个道理：重画是同步点，委托只改账）。
	if !strings.Contains(paint, "pop.hidden = !st.upOpen") {
		t.Error("重画没有按 st.upOpen 落 hidden：那本账与界面上的显隐变成两笔")
	}
	// ③ 表单里那几件内容必须在表单内，且全片只此一份（两处各一份时 querySelector 只认第一枚，另一枚是死旋钮）。
	formAt := strings.Index(build, `class="rtp-upload-form modal-box"`)
	labelAt := strings.Index(build, `<label class="rtp-upload-btn"`)
	goAt := strings.Index(build, `data-rtp="upgo"`)
	// 表单那一整块必须住在 .rtp-body **里面**（2026-10-25 改判：盖整片面板）。
	// 判据取「// /rtp-body」那一行注释的下标：表单排在它之前＝表单是 .rtp-body 的子项。
	// 旧判据认的是 `// /rtp-cover`（右栏那一块），表单搬进 .rtp-body 之后它必然落在 coverEnd 之后，
	// 按老判据会把这次正确的改判读成「表单跑到盖不住的地方去了」。
	bodyEnd := strings.Index(build, "// /rtp-body")
	if formAt < 0 || labelAt < 0 || goAt < 0 || bodyEnd < 0 || labelAt < formAt || goAt < formAt || goAt > bodyEnd {
		t.Errorf("那颗文件钮或那颗提交钮不在表单那一段里（form=%d label=%d go=%d bodyEnd=%d）：它们要么还住在左栏底，要么这张表单是空的",
			formAt, labelAt, goAt, bodyEnd)
	}
	if n := strings.Count(build, `<label class="rtp-upload-btn"`); n != 1 {
		t.Errorf("那颗文件钮有 %d 枚：data-rtp=\"files\" 出现两份时上传只认第一枚，另一枚填了也没人发", n)
	}
	// ④ 那句同步等待的读数必须留在表单那一片外（2026-10-25 起表单盖的是整片 .rtp-body，
	//    那一句因此从 .rtp-main 里搬到 .rtp-body 之后——仍贴在面板底，只是从右栏宽换成整栏宽）。
	if noticeAt := strings.Index(build, `class="rtp-notice"`); noticeAt >= 0 && noticeAt < bodyEnd {
		t.Errorf(".rtp-notice 被圈进了表单那一片（notice=%d bodyEnd=%d）：表单一开就盖住「正在调用模型整理模板…」", noticeAt, bodyEnd)
	}
	// ⑤ 整理成功自动收起（失败时留着不关，方便重选文件）。
	if !strings.Contains(upload, "st.upOpen = false") {
		t.Error("整理成功后没有收起那张表单：它正盖着刚渲出来的那一份预览")
	}
	// ⑥ 提示词那一格是 memo（2026-10-23 用户裁定），且必须排在 </label> 之后：label 套着的任何控件都是
	//    那颗文件钮的替身，在里面打字会变成「一点就弹文件选择框」。
	promptAt := strings.Index(build, `<textarea class="rtp-prompt" data-rtp="prompt"`)
	if promptAt < 0 {
		t.Error("提示词那一格不是 textarea：用户裁的是 memo（一行 input 写不下「这一份文档要怎么整理」）")
	} else if promptAt < labelAt {
		t.Errorf("提示词那一格排在那颗文件钮之前/之内（prompt=%d label=%d）：它会变成文件钮的替身", promptAt, labelAt)
	}
	if strings.Contains(build, `class="rtp-prompt" type="text"`) {
		t.Error("那枚一行 input 长回来了（class=\"rtp-prompt\" type=\"text\"）：memo 那一格被换回去了")
	}
	// ⑦ 提交只有页脚那一颗（口径 6）：文件格 change 只回显已选文件名，不发请求。
	if strings.Contains(build, `'files') alResumeTemplateUpload(m)`) {
		t.Error("选完文件就发请求：那张表单里的「取消」永远来不及按，换一份文件等于白等一趟模型（提交只认页脚那颗 upgo）")
	}
	// ⑧ 反向钉「不采用弹出窗」：这一趟的代价由表单本身交代（含「要等模型跑完」那句），
	//    提交之后再弹一扇确认窗就是同一件事问两遍。
	if strings.Contains(upload, "confirmDialog(") {
		t.Error("上传那一趟又去问一扇确认窗：页脚那颗「生成 HTML 模板」就是同意本身，表单里那句等待说明已经写在界面上")
	}
	// ⑨ 上一版那张居中小卡不许长回来（四个类名 + 那层遮罩，JS 与 CSS 两侧一起撤）。
	for _, gone := range []string{"rtp-upload-pop", "rtp-pop-card", "rtp-pop-head", "rtp-pop-title", "rtp-pop-close"} {
		if strings.Contains(al, gone) {
			t.Errorf("前端里还有 %s：那张居中浮层的骨架回来了，与这张铺满的表单是两套形状", gone)
		}
		if strings.Contains(css, gone) {
			t.Errorf("样式表里还有 .%s：它已无人书写，留着就是 TestNoDeadCSSClasses 之外第二份没人认领的旧形状", gone)
		}
	}
	// ⑩ 样式那几条承重墙（缺哪条的症状见函数头）。
	form := cssRule(t, ".resume-tpl-panel .rtp-upload-form")
	if !strings.Contains(form, "position: absolute") || !strings.Contains(form, "inset: 0") {
		t.Errorf(".rtp-upload-form 不是贴住内容区的那一层（要 position:absolute + inset:0）：它盖的就不再是那一片\n%s", form)
	}
	for _, stretch := range []string{"width: auto", "max-width: none", "height: auto", "max-height: none"} {
		if !strings.Contains(form, stretch) {
			t.Errorf(".rtp-upload-form 少了 %q：.modal-box 那四条是按屏算的（460px / 92vw / min(88vh,100%%)），少顶一条这张表单就退回居中一小块，盖不满那一片\n%s", stretch, form)
		}
	}
	if !strings.Contains(cssRule(t, ".resume-tpl-panel .rtp-upload-form[hidden]"), "display: none") {
		t.Error("少了 .rtp-upload-form[hidden] 那一条：.modal-box 那条 display:flex 会盖掉 hidden 默认的 display:none，这张表单永远关不上")
	}
	// 定位锚是 .rtp-body（盖整片面板）。少了它，inset:0 锚到更外面那层定位上下文上，
	// 表单要么盖住整张画布（当年禁掉的那个形状），要么退回右栏那一块、左栏那一列又露出来。
	if !strings.Contains(cssRule(t, ".resume-tpl-panel .rtp-body"), "position: relative") {
		t.Error(".rtp-body 没有 position:relative：那张表单的 inset:0 会锚到更外层，盖住整张画布或盖不满整片面板")
	}
	// 反向钉：.rtp-cover 不许再留 position:relative（两个定位上下文＝下一处改动的人认错那一片）。
	if strings.Contains(cssRule(t, ".resume-tpl-panel .rtp-cover"), "position: relative") {
		t.Error(".rtp-cover 还留着 position:relative：定位锚只有 .rtp-body 一处，多一处就是两套判据")
	}
	// ⑪ 栏顶那枚「＋导入」整族不许长回来（2026-10-24 用户裁定「那个按钮就不要了」）：
	//    入口只有一条腿，就是右键菜单那一条「新建模板」。JS 与 CSS 两侧一起钉——只撤 JS 会留下
	//    一条没人写的钮样式，那是 TestNoDeadCSSClasses 之外第二份没人认领的旧形状。
	//    ⚠ 判 `data-rtp="upop"` 不会误伤表单本体那枚 `data-rtp="upop-pop"`：那串里 upop 后面跟的是 `-`，不是闭合引号。
	for _, gone := range []string{"rtp-plus", `data-rtp="upop"`} {
		if strings.Contains(build, gone) {
			t.Errorf("骨架里还有 %s：栏顶那颗常驻钮回来了，导入的入口按裁定只有右键那一条", gone)
		}
		if strings.Contains(css, gone) {
			t.Errorf("样式表里还有 %s：它已无人书写，留着就是没人认领的旧形状", gone)
		}
	}
	// ⑬ 虚线框是**一个容器**（2026-10-25 用户截图裁定「上传文档应该调整到选中框内」）。
	//    原来那一圈虚线长在文件钮自己身上，选完文件那一行因此落在框**外**：框里空着一条，
	//    而那一行是唯一回话「选中的是哪一份」的地方，看着就像没选上。
	//    两头都钉：那一行要在 .rtp-upload-drop 之内（形状），又要在 </label> 之后（内容）——
	//    label 套着的任何控件都是那颗文件钮的替身，而这一行自带一枚「✕ 去掉这份 / 中止」钮，
	//    塞进 label 之后点中止会连带弹一次文件选择框（真 Chrome 里由 e2e 的 filechooser 事件量那一下）。
	//    ⚠ `</label>` 从 dropAt 之后起找：这一片函数里还有别的 label（栏目开关那一族）。
	dropAt := strings.Index(build, `class="rtp-upload-drop"`)
	pickedAt := strings.Index(build, `class="rtp-upload-file" data-rtp="picked"`)
	dropEnd := strings.Index(build, "// /rtp-upload-drop")
	labelEnd := -1
	if dropAt >= 0 {
		if i := strings.Index(build[dropAt:], "</label>"); i >= 0 {
			labelEnd = dropAt + i
		}
	}
	if dropAt < 0 || pickedAt < 0 || labelEnd < 0 || dropEnd < 0 {
		t.Errorf("虚线框那件容器不成形（drop=%d picked=%d labelEnd=%d dropEnd=%d）：已选那一行又落回框外", dropAt, pickedAt, labelEnd, dropEnd)
	} else if !(dropAt < labelEnd && labelEnd < pickedAt && pickedAt < dropEnd) {
		t.Errorf("已选那一行不在「框内、label 之后」那一格（drop=%d labelEnd=%d picked=%d dropEnd=%d）："+
			"排在 label 之前＝那一行连同 ✕/中止 被圈进文件钮，点中止会连带弹文件框；排在 dropEnd 之后＝又回到框外",
			dropAt, labelEnd, pickedAt, dropEnd)
	}
	drop := cssRule(t, ".resume-tpl-panel .rtp-upload-drop")
	if !strings.Contains(drop, "dashed") || !strings.Contains(drop, "border-radius: 8px") {
		t.Errorf(".rtp-upload-drop 没接住那一圈虚线（要 dashed + 圆角）：框在 JS 里有、在屏幕上没有，那一行等于还在框外\n%s", drop)
	}
	// 反向钉：虚线与底色只许有一处——两处各一圈就是框中框。
	btn := cssRule(t, ".resume-tpl-panel .rtp-upload-btn")
	if strings.Contains(btn, "dashed") || strings.Contains(btn, "background:") {
		t.Errorf(".rtp-upload-btn 还自己画一圈框或底色：虚线框现在是外面那件容器，里面这颗钮会套出第二层框\n%s", btn)
	}
}

// TestResumeTemplatePanelRowClickDispatch 列表行与功能钮是两套钩子，委托必须**先认行**再认钮。
//
// 这一条是 2026-10-21 真浏览器里抓出来的：行挂的是 data-rtp-list（li 上没有 data-rtp），钮挂 data-rtp，
// 而委托原先只 closest('[data-rtp]') 再从结果上 hasAttribute('data-rtp-list')——
// 那个结果永远是套着行的 `<ul data-rtp="list">`，于是点任何一行都选不中：
// 面板看着完好、列表也列出了 9 套，点 swiss 之后选中态仍停在 classic，且一句报错都没有。
// 「入口在、点了没反应」正是本族反复中招的那一类，所以判据钉在钩子形状上而不是钉在文案上。
func TestResumeTemplatePanelRowClickDispatch(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	build := jsFnRange(t, al, "alResumeTemplateBuild")
	if !strings.Contains(build, "closest('[data-rtp-list]')") {
		t.Error("列表行没有用 closest('[data-rtp-list]') 取：行上没有 data-rtp，那条路永远认不到 li")
	}
	if strings.Contains(build, "hasAttribute('data-rtp-list')") {
		t.Error("又拿 [data-rtp] 的命中结果去认 data-rtp-list：那是 ul，行永远选不中（真 Chrome 量到过）")
	}
	paint := jsFnRange(t, al, "alResumeTemplatePaint")
	render := jsFnRange(t, al, "alRtpRenderNode")
	// 整棵树交给 alRtpRenderNode 递归拼（目录 + 模板），paint 只负责把结果灌进列表。
	// 所以「那一行的拼装」要去 alRtpRenderNode 里找；模板行用 .rtp-item、目录行用 .rtp-dir，
	// 这里只认模板行（从 <li class="rtp-item" 到 </li> 这一段整看）。
	if !strings.Contains(paint, "alRtpRenderTree(") {
		t.Error("重画没有去渲染模板树：列表仍是平表那一套，目录/嵌套模板列不出来")
	}
	// 取窗 700：2026-10-25 起这一行还带三角那一格与缩进的 padding-left，440 装不下（形状变了要同步窗口，
	// 不是判据变松——窗内照样逐条查钩子）。
	rowHTML := regexp.MustCompile(`(?s)<li class="rtp-item[\s\S]{0,700}?</li>`).FindString(render)
	if rowHTML == "" {
		t.Fatal("渲染里找不到那一行的拼装：本用例的取窗形状变了，需要同步")
	}
	if !strings.Contains(rowHTML, "data-rtp-list=") {
		t.Error("渲染出来的那一行不带 data-rtp-list 钩子：委托取不到 id，点行等于什么都没发生（判据见上一条用例）")
	}
	if strings.Contains(rowHTML, `data-rtp="`) {
		t.Error("行上又挂了 data-rtp：委托里「先认行再认钮」的那条顺序就白写了")
	}
	sel := jsFnRange(t, al, "alResumeTemplateSelect")
	if !strings.Contains(sel, "alRtpPushTheme(m)") {
		t.Error("选中一行后没有把 id 推进 theme 那一格：这一栏就只是另一份显示，不写 workConfig")
	}
	// 删除改走右键菜单（2026-10-24 用户裁定：树上不再放行内操作钮）。行内**不该**再有 data-rtp-del
	// 删除钮；删除动作由右键菜单的 alRtpCtxRun 分发到 alResumeTemplateDelete。拦的静默：面板没接
	// contextmenu＝右键呼不出；分发里没接 alResumeTemplateDelete＝菜单里删不动（后端 DELETE 没发射器）。
	if strings.Contains(render, "data-rtp-del=") {
		t.Error("模板行里又出现了行内删除钮 data-rtp-del：删除已改走右键菜单，行内钮是旧的形状")
	}
	if !strings.Contains(build, "addEventListener('contextmenu'") {
		t.Error("面板没有接 contextmenu：右键菜单呼不出来")
	}
	// 出厂那一行不是「改不动」，而是「能改、不能删也不能移」（2026-10-24 真搬家：它就是「内置」目录里那一份真文件）。
	// 这一对钩子是它唯一的判据：少了渲染侧的 data-builtin，右键菜单会给出厂件挂上移动/删除两条
	// 后端执行不了的动作；少了 contextmenu 侧按 tg.builtin 的那一判，钩子就挂在地上没人读。
	if !strings.Contains(render, `data-builtin="`) {
		t.Error("模板行没有挂 data-builtin：右键那一段认不出出厂件，会给它挂上执行不了的移动与删除")
	}
	if !strings.Contains(build, "tg.builtin") {
		t.Error("contextmenu 没有按 tg.builtin 挡下出厂行：右键它会呼出一排执行不了的条目")
	}
	ctxRun := jsFnRange(t, al, "alRtpCtxRun")
	if !strings.Contains(ctxRun, "alResumeTemplateDelete(") {
		t.Error("右键菜单没有把删除分发到 alResumeTemplateDelete：菜单里删不动（后端 DELETE 路由没有发射器）")
	}
	del := jsFnRange(t, al, "alResumeTemplateDelete")
	if !strings.Contains(del, "alResumeTemplateSelect(m, st.list[0].id)") {
		t.Error("删掉本节点选中的模板后没有改选：面板与保存下去的 id 会分叉")
	}
	if !strings.Contains(del, "st.loaded = false") {
		t.Error("删完没有把 loaded 置回 false：列表还是删之前那一份，面板列得出的与盘上有的变成两笔账")
	}
}

// TestResumeTemplateModeWarnSaysWhenThemeIsNotRead 渲染节点在 upstream 档必须有那句现场提示。
//
// 为什么单开一条：这一栏是 theme 那一格**唯一**的编辑器，而渲染节点只有在 templateMode=builtin
// 时才读它。不点破就是「选了 swiss、出来 classic」——与「选了没生效」这一类静默同形，
// 且没有任何报错（后端那条 note 写在节点产出里，用户在**编辑**那一刻看不到）。
func TestResumeTemplateModeWarnSaysWhenThemeIsNotRead(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	paint := jsFnRange(t, al, "alResumeTemplatePaint")
	if !strings.Contains(paint, "alRtpPaintModeWarn(m)") {
		t.Fatal("重画时没有刷那句提示：切档位之后它说的还是上一次的档位（或根本不出现）")
	}
	warn := jsFnRange(t, al, "alRtpPaintModeWarn")
	// 只有渲染节点有 #alCfgTrTheme（约束节点无条件读 theme，不该被这句提示误伤）。
	if !strings.Contains(warn, "#alCfgTrTheme") || !strings.Contains(warn, "#alCfgTrMode") {
		t.Error("提示那一段没有按「渲染节点 + 模板来源下拉」取档位：它会挂到约束节点上，或永远读不到档位")
	}
	if !strings.Contains(warn, "'builtin'") {
		t.Error("判据里没有 builtin 这个字面量：提示会连 builtin 档一起显示，说的是假话")
	}
	// 切档位的监听：不接就是「切到 builtin 之后那句红字还挂着」。
	bind := jsFnRange(t, al, "alBindResumeTemplatePanel")
	if !strings.Contains(bind, "#alCfgTrMode") {
		t.Error("接线入口没有给「模板来源」下拉挂 change：切档位后提示不刷新")
	}
	if !strings.Contains(bind, "st.modeBound") {
		t.Error("change 监听没有幂等标记：「配置」栏每次重绘都多挂一层，切一次档重画 N 次")
	}
	// 骨架里那一格与它的 hidden 兜底（本仓没有全局 [hidden] 规则，自带 display 的元素要自己配）。
	if !strings.Contains(al, `class="rtp-warn" data-rtp="warn" hidden`) {
		t.Error("骨架里没有 .rtp-warn 那一格：提示没有落点")
	}
	if !strings.Contains(readStatic(t, "style.css"), ".resume-tpl-panel .rtp-warn[hidden]") {
		t.Error(".rtp-warn 没有 [hidden]{display:none} 兜底：本仓没有全局 [hidden] 规则，那一格会常驻")
	}
}
