package web

// 第 17 轮 · P-5：界面走出来的档案必须把「简历正文」一起带回后端。
//
// 这一支为什么只能钉盘上原文：截图跑通整条链时抓到一条真缺陷——按界面走
// （上传原件 → AI 生成档案 → 保存档案）之后，每一轮都是「定制 0」，队列里写着
// 「简历原件读不出来（…md）：docproc: 不支持的文档格式」。根因不在后端：
//   - extract 那条路由只回草稿、不写盘，草稿里的 resume_text 落盘的唯一机会是随后那次 PUT；
//   - PUT 的「留空沿用盘上那一份」(workflow_candidate_handler.go 的 saveCandidate) 在无档案可沿时
//     等于留空；
//   - 定制步骤 resumeBaseText 在无正文时只能用 docproc 重读原件，而注册表压根没有 .md/.txt 的读者
//     （那条硬事实记在 docproc/registry.go 的 knownExt；extract 那一支是按纯文本特判读字节的）。
//
// 于是「同一份文件，两条路读法不一致」：上传时读得出正文、定制时读不出。症状看着像格式不支持，
// 换格式才是解法——其实解法是保存时把那一份已经读出来的正文带回去。
//
// 判据钉的是「保存那一支发得出 resume_text」这一眼，不钉文案。

import (
	"strings"
	"testing"
)

const wfCandidateShard = "static/split/app.js/16h-workflow-candidate.js"

// TestStatic_CandidateSaveBodyCarriesResumeText 唯一的保存出口必须带 resume_text 与 resume_path。
//
// 这两枚住在共用的 wfCandIdentity 里（2026-11-05 那一版分成两格两条出口时它们就在这一处，
// 窗里只剩一枚保存钮以后更是唯一一条）：谁写档案都必须照样带上正文与原件路径，少一次就抹一次。
func TestStatic_CandidateSaveBodyCarriesResumeText(t *testing.T) {
	js := jsStripLineComments(readSplitShard(t, wfCandidateShard))

	body := wfShardWindow(t, js, "function wfCandIdentity", "wfCandIdentity")
	if got := strings.Count(body, "resume_text: wfCandMeta.resumeText"); got != 1 {
		t.Errorf("保存 body 没带 resume_text（出现 %d 次，应为 1）：界面上存的档案会没有正文，"+
			"定制步骤只能拿 docproc 重读原件，而 .md/.txt 没有读者——每一轮「定制 0」", got)
	}
	// 顺序判据：正文与原件路径同批带回去。少了任一枚，另一枚都救不了那一轮（路径管发附件，正文管定制依据）。
	if !strings.Contains(body, "resume_path: wfCandMeta.resumePath,") {
		t.Errorf("保存 body 少了 resume_path：定制与真投递发不出那份原件")
	}
	// 写出口只有一条（用户 2026-11-05 裁定：投递设置不再单独一格），它必须过这一处。
	for _, fn := range []string{"wfResumeBody"} {
		win := wfShardWindow(t, js, "function "+fn, fn)
		if got := strings.Count(win, "wfCandIdentity()"); got != 1 {
			t.Errorf("%s 没走共用的来历那一处（出现 %d 次，应为 1）：这一条保存会抹掉简历正文或原件路径", fn, got)
		}
	}

	// 取值来源：meta 上那一格必须被「填表」那一步接住（GET 与 extract 草稿都走 wfFillCandForm）。
	fill := wfShardWindow(t, js, "function wfFillCandForm", "wfFillCandForm")
	if got := strings.Count(fill, "wfCandMeta.resumeText = v.resume_text || '';"); got != 1 {
		t.Errorf("填表那一步没接住回包里的 resume_text（出现 %d 次，应为 1）：body 那枚会永远发空串", got)
	}

	// 声明处也要有这一格：漏了它，上面两处读的都是 undefined，界面照旧「保存成功」。
	if got := strings.Count(js, "resumePath: '', resumeText: '' }"); got != 1 {
		t.Errorf("wfCandMeta 的声明里没有 resumeText 这一格（出现 %d 次，应为 1）", got)
	}
}

// TestStatic_CandidateImportIsOneBusyButton 用户 2026-11-07 第二次裁定（逐字）：
// 「把两个内容合并到后面一个按钮，选择了文件后按钮出现动画，且不可点击，上传并经过ai进行转数据」。
// 于是「选择文件」与「从文档导入 · AI 抽取」不再是并见的两枚控件：文件口 hidden 藏在后面那一枚按钮背后，
// 按按钮只把选择器点开，选完由 change 当场上传；在途时按钮转圈（btn-loading）+ disabled。
// 这一枚钉的是「看得见的那一半」：两处各画一枚、绑定接对、动画与禁点排在请求之前、样式真让 spinner 显形。
func TestStatic_CandidateImportIsOneBusyButton(t *testing.T) {
	js := jsStripLineComments(readSplitShard(t, wfCandidateShard))
	css := readSplitShard(t, wfResumeCSS)
	base := readSplitShard(t, "static/split/style.css/01-base-theme-forms.css")

	// ① 屏上只有一枚导入按钮与一枚隐藏文件口：两枚并见正是用户要合并掉的形状，
	//    少一枚是按钮点不开（或选完没上传），多一枚是旧控件回来。按带引号的代码形状数，不数裸文案。
	if got := strings.Count(js, `id="wfCandExtract"`); got != 1 {
		t.Errorf("导入按钮画了 %d 枚，应为 1：0 枚＝没入口，2 枚＝「选择文件」又回来并见", got)
	}
	if got := strings.Count(js, `id="wfCandFile"`); got != 1 {
		t.Errorf("文件口画了 %d 枚，应为 1：两枚同 id 时按 id 接的监听只认第一枚", got)
	}
	if !strings.Contains(js, `<input type="file" id="wfCandFile" class="wf-rs-file" hidden `) {
		t.Error("文件口不是带 hidden 的 input[type=file]：屏上又出现一枚「选择文件」控件，合并没做")
	}
	if !strings.Contains(js, `<button class="btn ghost" id="wfCandExtract" type="button">从文档导入 · AI 抽取</button>`) {
		t.Error("后面那一枚按钮不是「从文档导入 · AI 抽取」：合并到后面那一枚的落点错了")
	}
	if strings.Contains(js, "导入能读正文的格式") {
		t.Error("分片里还留着两枚并见时代那条导入说明：形状已换，别再教用户找「选择文件」")
	}

	// ② 绑定：按钮的 click 只点开选择器，upload 必须挂在文件口的 change 上——
	//    把 upload 挂到按钮 click 会在选完文件之前就发一趟空请求。
	bind := wfShardWindow(t, js, "function wfBindCandidate", "wfBindCandidate")
	if got := strings.Count(bind, "wfCandOn('#wfCandExtract', wfCandPickFile);"); got != 1 {
		t.Errorf("导入按钮没接 wfCandPickFile（出现 %d 次，应为 1）：按下去没有文件选择器", got)
	}
	if got := strings.Count(bind, "fi.addEventListener('change', wfCandUpload);"); got != 1 {
		t.Errorf("文件口的 change 没接 wfCandUpload（出现 %d 次，应为 1）：选完文件不会上传", got)
	}
	pick := wfShardWindow(t, js, "function wfCandPickFile", "wfCandPickFile")
	if !strings.Contains(pick, "if (wfCandBusy) return;") || !strings.Contains(pick, "if (fi) fi.click();") {
		t.Error("那枚按钮不是「在途时拦住 + 点开隐藏文件口」：连点会起两条 extract")
	}

	// ③ 在途那一档：转圈与禁点都必须排在 fetch 之前，且真有动画可转（全局 spin + 工具行让出左内距）。
	up := wfShardWindow(t, js, "function wfCandUpload", "wfCandUpload")
	if wfOrder(up, "btn.disabled = true;", "candidate/extract") < 0 {
		t.Error("禁点没排在上传请求之前：请求在途时按钮还能点，连点起两条链")
	}
	if wfOrder(up, "btn.classList.add('btn-loading');", "candidate/extract") < 0 {
		t.Error("转圈态没排在上传请求之前：用户看不到「正在转数据」那一刻的动画")
	}
	// 行首那一眼要钉整条规则：整片 Contains(".btn-loading::before") 会被 .btn.tiny.btn-loading::before
	// 这个子串骗过去——把主规则换掉之后那一眼照样为真，按钮却只剩一个静止的 disabled。
	if got := strings.Count(base, "\n.btn-loading::before {"); got != 1 {
		t.Errorf("全局 btn-loading 的主伪元素规则 %d 条，应为 1：0 条是 spinner 退场（只剩 disabled）", got)
	}
	if !strings.Contains(base, "@keyframes spin") ||
		!strings.Contains(base, "animation: spin .8s linear infinite;") {
		t.Error("全局 btn-loading 那一枚 spinner 没挂上动画：圈是静止的一枚圆点")
	}
	if !strings.Contains(css, ".wf-rs-tools .btn.btn-loading { padding-left: 22px; }") {
		t.Error("工具行没给 spinner 让出左内距：.wf-rs-tools .btn 的 padding 简写会盖掉全局左内距，圈压在字上")
	}
	if !strings.Contains(css, ".wf-rs-file[hidden] { display: none; }") {
		t.Error("文件口没有 hidden 兜底：作者侧 display 会把 UA 的 [hidden] 顶掉，屏上又见一枚「选择文件」")
	}
}

// TestStatic_CandidateImportDraftFillsFormOnly 上传后的草稿只填表、不落盘。
// 后端 extract 只生成草稿（handler/workflow_candidate_handler.go 的注释写得很直白），
// 草稿要人在场核对过才配当档案：这里钉的是它不越顶栏那枚「保存」自己写盘、不抹掉来历、
// 失败不拿空表盖掉手上那份、以及收尾一定把按钮与文件口复原（否则第二次选同一份文件静默无反应）。
func TestStatic_CandidateImportDraftFillsFormOnly(t *testing.T) {
	js := jsStripLineComments(readSplitShard(t, wfCandidateShard))
	up := wfShardWindow(t, js, "function wfCandUpload", "wfCandUpload")

	// ① 真的把文件交给了 AI 抽取那一条路由，而且是 multipart（api() 会 JSON.stringify 整个 body）。
	for _, need := range []string{"if (wfCandBusy) return;", "wfCandBusy = true;",
		"var fd = new FormData();", "fd.append('file', f);",
		"fetch('/api/ai/workflows/candidate/extract', { method: 'POST', body: fd })"} {
		if !strings.Contains(up, need) {
			t.Errorf("上传链少了 %s：选完文件不会真的上传并交给模型转数据", need)
		}
	}
	if !strings.Contains(up, "j.ok !== true") || !strings.Contains(up, "j.data") {
		t.Error("没按 {ok,data} 包络判回包：失败回执会被当成草稿画进表")
	}

	// ② 草稿沿用来历（后端刻意把模型给的 id 抹成空）：换 id 等于另建一个人，投递记录还挂在旧 id 上。
	for _, need := range []string{"c.id = wfCandMeta.id;", "c.created_at = wfCandMeta.createdAt;",
		"c.status = wfCandMeta.status;", "c.resume_path = (d && d.resumePath) || '';"} {
		if !strings.Contains(up, need) {
			t.Errorf("草稿少了 %s：保存时会另建档案或丢掉刚上传的原件", need)
		}
	}
	if got := strings.Count(up, "wfFillCandForm(c);"); got != 1 {
		t.Errorf("草稿填表那一步出现 %d 次，应为 1：0 次＝转完数据屏上没变，2 次＝失败分支也把表抹了", got)
	}
	if strings.Contains(up, "wfCandSave(") || strings.Contains(up, "api('PUT', '/api/ai/workflows/candidate'") {
		t.Error("导入自己写盘了：草稿没经人核对就落档，绕过了顶栏唯一那枚「保存」")
	}

	// ③ 失败只说话、不动表；读数落在工具栏下方那一格（wfCandSay），不许再挂常驻状态行。
	if !strings.Contains(up, "wfCandSay('导入失败：") || !strings.Contains(up, "'err')") {
		t.Error("导入失败没在唯一读数落点点名病因：用户只看到按钮停下来，不知道哪一步坏了")
	}
	catchAt := strings.Index(up, ".catch(function (e) {")
	settleAt := strings.Index(up, ".then(function () {")
	if catchAt < 0 || settleAt < catchAt {
		t.Fatal("上传链里找不到失败分支或收尾那一枚 then：判不出失败时表有没有被抹")
	} else if strings.Contains(up[catchAt:settleAt], "wfFillCandForm") {
		t.Error("失败分支里也去填表：一份读不出来的导入会拿空表盖掉手上那份还能用的档案")
	}
	if strings.Contains(up, "setCandStatus(") || strings.Contains(up, "toast('草稿已生成") {
		t.Error("导入回执写回已退役的常驻状态行／弹 toast：批次 13 之后那些落点不存在")
	}
	if !strings.Contains(up, "wfCandGapSentence((d && d.missing) || [])") {
		t.Error("成功回执没接后端的缺项清单：草稿连姓名都没有时也报成齐活")
	}

	// ④ 收尾排在链尾：按钮可点、转圈摘掉、文件口清空、在途闸门放开，四件都在最后一枚 then 里。
	for _, need := range []string{"wfCandBusy = false;", "btn.disabled = false;",
		"btn.classList.remove('btn-loading');", "if (fi) fi.value = '';"} {
		if !strings.Contains(up, need) {
			t.Errorf("收尾少了 %s：一次导入之后按钮永远转圈／第二次选同一份文件按了没反应", need)
		}
	}
	if wfOrder(up, ".catch(function (e) {", "btn.classList.remove('btn-loading');") < 0 {
		t.Error("复原排在失败分支之前：失败那一支会把按钮永久留在转圈禁点态")
	}
}
