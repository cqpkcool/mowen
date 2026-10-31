package web

// 「新建模板」那一格里 `目录/名字` 那串前缀的跨语言围栏（2026-10-24，用户那句「导入到这里面的东西没用去掉」）。
//
// 为什么单独成文：`static_resume_node_config_contract_test.go` 已经顶在体量围栏的 1,000 行天花板上，
// 这一族的判据放不进去；而它钉的是一件独立的事——**落点只有一个出处**。
//
// 形状改判的因果：栏顶原本有一行「导入到：___ ✕」的读数，它背后是 `st.dir` 那枚隐式状态；
// 用户判它没用，于是读数与状态一起撤，「这一份落到哪一层」改由「模板名称」那一格里那串
// `目录/名字` 表达（右键某目录点「新建模板」＝当场把那一层写进前缀）。
// 只剩状态没有读数比没有入口更糟：界面看不出下一份会落到哪一层，而落错的代价是盘上多一层、
// 面板列出的 id 与画布里存的那一条对不上。所以「不许再有第二处落点」这条本身也得钉住。
//
// 这些只能钉接线，钉不住「树上真长出那一层」——那一路在 e2e/verify_resume_tpl_upload.js 的
// 1a‴ 与 4c 两组里量（真盘 + 真树：建目录、前缀跟着右键那一行、删目录撤前缀、把选中的模板移进来）。

import (
	"strings"
	"testing"
)

// TestResumeTemplateUploadTargetIsNameFieldOnly 落点＝名字格里那串前缀，且全栏只有这一个出处。
func TestResumeTemplateUploadTargetIsNameFieldOnly(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	hs := readGoPkg(t, "handler")
	// ↑ 读整包而不是读单本：2026-10-27 把「上传那一刻」那一族拆进 loop_handler_resume_upload.go（同包搬家，一个字节的行为都没改），
	// 而这一格问的是「这一族里有没有这句」——按包读，符号在包内搬家就不会再打破 pin。
	shard := readRepoFile(t, "static/split/agentloop.js/04a-resume-template-panel.js")

	// ① 那一格存在，且它的说明句教的是「写成 目录/名字 就落进那一层」——不这么写用户只会把它当名字框。
	if !strings.Contains(shard, `data-rtp="tplname"`) {
		t.Error("表单里没有「模板名称」那一格：落盘的名字与落到哪一层只能来自文件名")
	}
	if !strings.Contains(shard, "写成 目录/名字 就落进那一层目录") {
		t.Error("那一格没写「写成 目录/名字 就落进那一层」：它现在兼任落点，说明句还只讲名字就是假旋钮")
	}

	// ② 回填与清除比的都是**叶子那一段**（alRtpNameLeaf）而不是整格：
	//   · 按整格判「填过就不动」，会把「只写了目录前缀」当成已填过 ⇒ 选完文件永远填不进名字；
	//   · 按整格判「名字等于那份文件名才清」，去掉文件时会连着那串前缀一起抹掉 ⇒ 落点悄悄回到库根。
	fill := jsFnRange(t, al, "alRtpFillNameFromFile")
	for _, want := range []string{
		"if (alRtpNameLeaf(inp.value).trim()) return;",
		"inp.value = alRtpNameDir(inp.value) + alRtpBaseName(f.name);",
	} {
		if !strings.Contains(fill, want) {
			t.Errorf("回填名字少了 %s：要么把用户敲的名字无声盖掉，要么把右键点定的那一层丢回库根", want)
		}
	}
	clearFn := jsFnRange(t, al, "alResumeTemplateClearPick")
	for _, want := range []string{
		"alRtpNameLeaf(inp.value) === alRtpBaseName(name)",
		"inp.value = alRtpNameDir(inp.value);",
	} {
		if !strings.Contains(clearFn, want) {
			t.Errorf("去掉文件少了 %s：用户自己起的名会被一起清掉，或那串前缀被连着抹回库根", want)
		}
	}

	// ③ 提交交的是**整格**（前缀 + 名字一起）：后端按 id 里那道 `/` 落到那一层。
	if !strings.Contains(jsFnRange(t, al, "alResumeTemplateUpload"), `fd.append('name', nameBox.value.trim())`) {
		t.Error("提交时没把整格交上去：这一格填了等于没填，名字与落到的那一层一起丢")
	}
	if !strings.Contains(hs, `resumeTplNameField = "name"`) || !strings.Contains(hs, "resumeTplNameOf(") {
		t.Error("后端没有接 name 那一格：前端交了它，盘上落的却仍是文件名")
	}

	// ④ 反向：落点不许有第二处。那枚隐式状态与那行读数只要改回来一条，这一族就变成
	//    「两处定义同一个旋钮」——改一处必漏一处。（这里只比**钩子串**：`st.dir` 那个名字还
	//    出现在撤除理由的注释里，按中文文案比会把注释判成回归。）
	// ⚠ 2026-10-24 第七回合「一层层进」新长出来的那枚**浏览层**状态刻意叫 `st.level`，不叫 `st.dir`：
	// 它不是落点（落点仍然只由名字格那串前缀说，浏览层只在打开表单那一刻**给个初值**，之后可改可清），
	// 而且它看得见——左栏列的就是那一层、行首还有一枚 `..` 行，与当年那行没人读的栏顶读数不是一回事。
	// 同名会让这一条反向判据从此量不出东西（每次换层都要写 st.dir），所以改名而不是放宽判据。
	if strings.Contains(al, "st.dir =") || strings.Contains(al, "st.dir=") ||
		strings.Contains(al, "m._rtp.dir =") || strings.Contains(al, "m._rtp.dir=") {
		t.Error("分片里还给那枚落点状态赋值：它已随栏顶那行读数整撤，只剩状态没有读数。"+
			"两种写法都要判——这一栏的账本在别处叫 st（`var st = m._rtp`），而右键那条腿没有局部 st，直接写 m._rtp")
	}
	for _, bad := range []string{`data-rtp="dirtarget"`, `data-rtp="dirclear"`, `data-rtp="cleardir"`, `act: 'importdir'`} {
		if strings.Contains(shard, bad) {
			t.Errorf("模板栏又长出 %s：2026-10-24 用户裁定「导入到」那一行没用，整撤，别再长第二处落点", bad)
		}
	}

	// ⑤ 前缀跟着**右键所在的那一层**走：菜单那条「新建模板」把它写进名字格（只换前缀、留着他敲过的那段名字）。
	// 2026-10-24 第七回合之后，那一层有两个来源，且两条都得钉住——少了后一条，在某一层上右键
	// 「在此新建模板」会把这份悄悄落回库根：界面告诉用户「在这里建」，盘上落的却在别处，
	// 而列表当场又列不出它（正是这一族反复中招的「找不到刚建的那一份」）。
	// 2026-10-25 起这一栏是就地开合的树（不再有「当前浏览的那一层」），空白处的落点恒是库根 ''，
	// 某一层上的落点仍是右键那一行——两条口径都没动，只是前者从 st.level 换成常量。
	// 2026-10-26 起又有第三个来源：**模板行**（用户裁定「右击文件也需要弹出右击菜单，
	// 如果是目录的属性，那么把文件所在的上级目录作为操作对象」）——它的落点是它**所在的那一层**，
	// 于是写前缀认的是那枚 dir 而不是行本身；按行本身写会造出 `mbs/Magic Resume/新模板` 这种 id：
	// 界面说「在这里建」，盘上落的却在一枚根本不存在的文件下面（后端 acceptance 到那一层时先报
	// 「目录创建失败」，而这一趟已经等模型整理完了——代价比落回库根更大：钱花了，东西没落地）。
	ctxRun := jsFnRange(t, al, "alRtpCtxRun")
	if !strings.Contains(ctxRun, "inp.value = dir + '/' + alRtpNameLeaf(inp.value)") {
		t.Error("右键点定的那一层没把前缀写进名字格：表单打开后还是上一层，落点不再跟着右键那一行走")
	}
	if !strings.Contains(ctxRun, `var at = tg.kind === 'root' ? '' : (tg.path || '');`) {
		t.Error("空白处那一条的落点不是库根：在某一层的空白处新建，东西却落到别处")
	}
	if !strings.Contains(ctxRun, `var dir = tg.kind === 'tpl' ? alRtpParentDir(at) : at;`) {
		t.Error("分发处没有那枚「模板行 ⇒ 它所在的那一层」的 dir：右键一份模板再建东西，落点会写进这份模板里面")
	}

	// ⑥ 删掉那枚目录时要跟着撤前缀，且判的是**重拉后的那棵树里那一层还在不在**（不是「刚删的那一枚」）：
	//    删父层时子层是被连锅端的，按后者判会留下一串指向已消失目录的前缀，报错要等到提交那一刻才出现。
	// ⚠ 两半各查各的函数体，不许拼成一段查：helper 自己的声明行 `function alRtpDropDeadNamePrefix(m) {`
	//    就含有「调用点」那串字面量，把它的定义并进来比，把调用点整撤掉照样绿（台账 G5 就是这么活下来的）。
	if !strings.Contains(jsFnRange(t, al, "alRtpDeleteDir"), "alRtpDropDeadNamePrefix(m)") {
		t.Error("删除目录那一路没接上撤前缀这条腿：表单里留着一个盘上已经没有的落点，而界面上没有第二处会说破")
	}
	if !strings.Contains(jsFnRange(t, al, "alRtpDropDeadNamePrefix"), "alRtpDirLive(st.tree,") {
		t.Error("撤前缀那条腿比的不是「刚重拉的那棵树里那一层还在不在」：删父层时子层那一串前缀会留着")
	}

	// ⑦ 移动的方向也跟着右键的那一行目录（2026-10-26 起那一行也可以是**某一枚模板**，目标是它的父层）：
	//    菜单条目只在左栏确实选着一份搬得动的模板时才给（一条点了必然报错的条目就是装饰），
	//    且目标取自那一行而不是任何记账状态。
	ctxShow := jsFnRange(t, al, "alRtpCtxShow")
	if !strings.Contains(ctxShow, "if (alRtpSelMovableInto(m, target.path)) items.push({ act: 'movein'") {
		t.Error("目录那一行的「把选中的模板移进来」没有按「选着的这份搬得动」判给：给了就是死旋钮")
	}
	if !strings.Contains(ctxShow, "if (alRtpSelMovableInto(m, home)) items.push({ act: 'movein'") {
		t.Error("模板那一行的「把选中的模板移进来」没有按「选着的这份搬得动」判给（目标是它所在的那一层）：给了就是死旋钮")
	}
	if !strings.Contains(ctxRun, "alRtpMoveTpl(m, m._rtp.sel, dir)") {
		t.Error("那条 movein 没有把**右键那一行那一层**当目标：移动又回到读某一枚隐式状态的老形状")
	}
}
