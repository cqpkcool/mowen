package web

// 上传弹窗那一格「发给模型的说明」的跨语言围栏（2026-10-25 批次 4，用户裁定
// 「把这个提示词默认显示到这个页面上。可手动修改」）。
//
// 为什么单独成文：这一族的**后果全是静默的**。那一格少接一处都不会报错，只会把功能换成另一件事：
//  1. 前端自己写一份说明书（而不是 GET 那一条）⇒ 页面上显示的是 A、发出去的是 B，
//     用户改的那一句落进他看不见的地方；
//  2. multipart 字段名漂了 ⇒ 后端取到空串，回落成缺省说明书，界面上看着「我改了」而模型没收到；
//  3. GET 的末段与路由表不同一条 ⇒ 那一格永远空着，读起来像「这一栏没有说明可改」；
//  4. 人改过之后又被重画覆盖 ⇒ 没有回执的丢稿（与数据格那条同源的道理）；
//  5. 那一格拿 st.busy 记账 ⇒ 提交钮被画成按不动，而底下那句等待读数换成「正在整理」。
//
// 行为那半（改过的说明书真进系统提示词、留空回落、超长报死且不落地）在
// handler/loop_handler_resume_template_spec_test.go，那一条要起真 router 才量得到。
// 这一族只钉**接线**：两头用的是同一个名字、同一枚 key、同一个末段，且形状在。
//
// 名字都从 Go 现取（goIndexOf），JSON key 从 Go 那一句 Put 现取，末段从 routes.go 现取——
// 在本文件里手抄一份字面量，围栏就只会证明我抄的和我自己抄的一致。

import (
	"regexp"
	"strings"
	"testing"
)

// TestResumeTemplateSpecWiringSharesOneName 说明书那一条链：路由末段、multipart 字段名、回包 key 三处都同源。
func TestResumeTemplateSpecWiringSharesOneName(t *testing.T) {
	hs := readGoPkg(t, "handler")
	// ↑ 读整包而不是读单本：2026-10-27 把「上传那一刻」那一族拆进 loop_handler_resume_upload.go（同包搬家，一个字节的行为都没改），
	// 而这一格问的是「这一族里有没有这句」——按包读，符号在包内搬家就不会再打破 pin。
	routes := readRepoFile(t, "routes.go")
	upload := jsFnRange(t, readStatic(t, "agentloop.js"), "alResumeTemplateUpload")
	load := jsFnRange(t, readStatic(t, "agentloop.js"), "alRtpLoadSpec")

	// ① multipart 那枚字段名：Go 的常量与前端 append 的字面量必须是同一个串。
	specField := goIndexOf(t, hs, "const", "resumeTplSpecField")
	if !strings.Contains(upload, "fd.append('"+specField+"'") {
		t.Errorf("上传那趟没有 fd.append('%s'…)：后端按这个名字取那一格，缺了它就永远走「留空＝回落缺省」那一条，"+
			"用户在页面上改的字静默丢弃", specField)
	}

	// ② 读口的末段：从路由表现推（不是抄一句 '/upload-spec'）。JS 拼的那一条必须能在表里找到同一条 GET。
	getKinds := map[string]bool{}
	for _, m := range regexp.MustCompile(`\{"GET",\s*"[^"]*template-library/([^"]+)"`).FindAllStringSubmatch(routes, -1) {
		getKinds[m[1]] = true
	}
	// 下限闸：认出 0 条时下面那句「JS 要的末段在集合里」会退化成永远为假而不报因，先钉扫描本身在跑。
	if len(getKinds) < 2 {
		t.Fatalf("只从 routes.go 认出 %d 条 template-library 的 GET 路由，扫描已脱节：%v", len(getKinds), getKinds)
	}
	mKind := regexp.MustCompile(`alResumeTemplateUrl\('/([^']+)'\)`).FindStringSubmatch(load)
	if mKind == nil {
		t.Fatal("读取说明书那一路没有走 alResumeTemplateUrl 拼末段：端点唯一出处失去，路由改形状时这边不会跟着红")
	}
	if !getKinds[mKind[1]] {
		t.Errorf("前端要的那一条 /template-library/%s 不在路由表的 GET 里：那一格永远空着，看起来像「这一栏没有说明可改」", mKind[1])
	}
	// 注册处也要在同源文件里点名这条读口（路由表与 Register 两张名单漂一张就是 404 的现场）。
	if !strings.Contains(readGo(t, "handler/loop_handler.go"), `r.Get(p+"/template-library/`+mKind[1]+`", h.getResumeTemplateUploadSpec)`) {
		t.Errorf("handler 的 Register 没有挂 GET /template-library/%s：路由表列了它，实际没人接", mKind[1])
	}

	// ③ 回包 key 与前端读的那一格同名：key 从 Go 那句 Put 现取（写进 DefaultSpec 的那一行为准）。
	mKey := regexp.MustCompile(`Put\("([^"]+)",\s*tplimport\.DefaultSpec\(\)\)`).FindStringSubmatch(hs)
	if mKey == nil {
		t.Fatal("Go 那一路没有「把 DefaultSpec 放进某一格」这句：读口交出的不是缺省说明书")
	}
	if !strings.Contains(load, "d."+mKey[1]) {
		t.Errorf("前端没读 d.%s：后端投影了那一格，界面上却没有读者，文本框永远是空的", mKey[1])
	}

	// ④ 反向：说明书只有一个出处。前端不许自己写一份正文（哪怕只是一句概括）——
	//    那一份与 tplimport.DefaultSpec 必然漂，而漂了之后用户改的是他看到的、生效的是他没看到的那版。
	for _, ban := range []string{"【这份模板该有哪些栏目】", "【配套数据怎么写】", "【模板怎么写】"} {
		if strings.Contains(readStatic(t, "agentloop.js"), ban) {
			t.Errorf("前端里出现了缺省说明书的那一节标题 %q：页面上的正文只能来自那条 GET，不许在前端另存一份", ban)
		}
	}
}

// TestResumeTemplateSpecBoxIsShownAndEditable 那一格的形状：默认显示、整格可改、打开表单那一刻才读。
func TestResumeTemplateSpecBoxIsShownAndEditable(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	shard := readRepoFile(t, "static/split/agentloop.js/04a-resume-template-panel.js")
	build := jsFnRange(t, al, "alResumeTemplateBuild")
	state := jsFnRange(t, al, "alRtpState")
	load := jsFnRange(t, al, "alRtpLoadSpec")
	ctxRun := jsFnRange(t, al, "alRtpCtxRun")

	// ① 是一整块 textarea（不是 input）：那一份正文有二十几行，一行框看不见后半截就等于「不许改」。
	if !strings.Contains(build, `<textarea class="rtp-spec" data-rtp="spec"`) {
		t.Error("说明书那一格不是 textarea：用户裁定「可手动修改」，一行框改不了二十几行正文")
	}
	// ② 它必须在那颗文件钮的 label **之后**：label 套着的控件都是那颗文件钮的替身，在里面打字会弹文件框。
	labelAt := strings.Index(shard, `<label class="rtp-upload-btn"`)
	labelEnd := -1
	if labelAt >= 0 {
		if i := strings.Index(shard[labelAt:], "</label>"); i >= 0 {
			labelEnd = labelAt + i
		}
	}
	specAt := strings.Index(shard, `data-rtp="spec"`)
	if labelAt < 0 || labelEnd < 0 || specAt < 0 || specAt < labelEnd {
		t.Errorf("说明书那一格不在那颗文件钮的 label 之后（label=%d labelEnd=%d spec=%d）：打字会变成弹文件框",
			labelAt, labelEnd, specAt)
	}
	// ③ 四枚账都在状态里：少一枚就是「拉了没记账」（重复发 GET、或读回来的那份盖掉用户敲的字）。
	for _, k := range []string{"spec: ''", "specLoaded: false", "specLoading: false", "specDirty: false"} {
		if !strings.Contains(state, k) {
			t.Errorf("面板状态少了 %s：那一格的「读过没有／在不在读／人改过没有」没地方记账", k)
		}
	}
	// ④ 入口只在打开表单那一刻：进这一栏不预拉（那一格只服务上传这一条腿），拉两次是白烧一次 GET。
	if !strings.Contains(ctxRun, "alRtpLoadSpec(m)") {
		t.Error("右键「新建模板」没有读那份说明书：表单打开时那一格是空的，用户看不到默认提示词")
	}
	if !strings.Contains(load, "if (st.specLoaded || st.specLoading) return;") {
		t.Error("读取没有去重：每次点开表单都发一次 GET，而在读的时候再发一次会拿到两份回包互相盖")
	}
	// ⑤ 不许占上传的闸门：st.busy 一置，提交钮被画成按不动、底下那句等待读数换成「正在整理」。
	if strings.Contains(load, "st.busy") {
		t.Error("读取说明书动了 st.busy：那枚是上传的闸门，借它会把那颗提交钮画成按不动")
	}
	// ⑥ 人敲过就标脏，且重画只在没脏时写 value（在光标底下换 value 会把正在敲的那一段跳回末尾）。
	if !strings.Contains(build, `k === 'spec'`) || !strings.Contains(build, "st.specDirty = true") {
		t.Error("那一格没有「人敲过就标脏」那一手：GET 回来或任何一次重画会把用户改的说明书整格盖掉")
	}
	paint := jsFnRange(t, al, "alResumeTemplatePaint")
	if !strings.Contains(paint, "!st.specDirty && specBox.value !== st.spec") {
		t.Error("重画没有「只在没改过且值不同才写格子」这一手：要么盖掉用户那份，要么每次重画都动一次 DOM 把光标位置丢了")
	}
	// ⑦ 那一行小字的话由 paint 按状态换（在读／读到／读失败／人已改），骨架里只留空壳。
	//    写死一句就是第二份账：界面上那句话与真实状态可以各说一半。
	if strings.Contains(build, `<span class="rtp-spec-sub">它就是`) {
		t.Error("骨架里把那一行小字写死了：状态话只能出自 alResumeTemplatePaint，两处各一份会说不清现在到底读到了没")
	}
	if !strings.Contains(paint, "rtp-spec-sub") {
		t.Error("重画没管那一行小字：读失败时那一格是空的，而界面上没有任何一句会说破（用户只会以为这功能没做）")
	}
}

// TestResumeTemplateSpecPaneKeepsSubmitVisible 样式那两条承重墙：那一格吃内部滚动，不吃表单高度。
//
// 那一份正文有一千多字节。给它 flex:1 1 auto 让它跟着表单长高，就会把下面「整理要求」那一格与
// 那颗提交钮顶出可视区——而提交钮按不到，这一趟就发不出去（这一栏反复中招的「有旋钮看不见」形状）。
// 反过来，把 .rtp-prompt 也改成固定高会让表单底部留下一段空白，两条一起钉。
func TestResumeTemplateSpecPaneKeepsSubmitVisible(t *testing.T) {
	spec := cssRule(t, ".resume-tpl-panel textarea.rtp-spec")
	if !strings.Contains(spec, "height: 220px") {
		t.Errorf(".rtp-spec 没有固定高度（吃内部滚动）：那一格会长成整块表单，把那颗提交钮顶到看不见的地方\n%s", spec)
	}
	if strings.Contains(spec, "flex: 1 1 auto") {
		t.Errorf(".rtp-spec 改用 flex:1 1 auto 了：它和 .rtp-prompt 抢剩下的高度，两个都吃满＝表单溢出、提交钮出画\n%s", spec)
	}
	if !strings.Contains(spec, "overflow") && !strings.Contains(spec, "height: 220px") {
		t.Error(".rtp-spec 既没有固定高也没有内部滚动：正文放不下时没有任何一条路能读到后半截")
	}
	if !strings.Contains(cssRule(t, ".resume-tpl-panel .rtp-prompt"), "flex: 1 1 auto") {
		t.Error(".rtp-prompt 不再吃剩余高度：表单底部会空出一段，而那一格正是写「这一份要怎么整理」的地方")
	}
	// 同一档形状：那一格与提示词那一格必须穿同一套皮（边框/圆角/底色/字号），否则屏幕上看着是两种东西，
	// 而它们其实是同一张表单里相邻的两个输入格。
	prompt := cssRule(t, ".resume-tpl-panel .rtp-prompt")
	for _, want := range []string{"border: 1px solid var(--border-strong", "border-radius: 6px", "background: var(--input-bg", "font-size: 12px"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("对照失去意义：.rtp-prompt 少了 %q\n%s", want, prompt)
		}
		if !strings.Contains(spec, want) {
			t.Errorf(".rtp-spec 少了 %q：与 .rtp-prompt 不是同一档形状，屏幕上就是两格不同款\n%s", want, spec)
		}
	}
	// 那一行「标签 + 状态话」必须横排（与模板名那一行同款），且标签不许被挤走。
	row := cssRule(t, ".resume-tpl-panel .rtp-spec-row")
	if !strings.Contains(row, "display: flex") {
		t.Errorf(".rtp-spec-row 不是 flex：标签与那句状态话会各占一行，那一格上面长出三行字\n%s", row)
	}
	if !strings.Contains(cssRule(t, ".resume-tpl-panel .rtp-spec-tag"), "flex: 0 0 auto") {
		t.Error(".rtp-spec-tag 没钉 flex:0 0 auto：状态话一长就把标签挤成两行")
	}
}
