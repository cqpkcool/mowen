package web

// 上传表单里那一格「这一趟允许调用的工具」的跨语言围栏（2026-10-27 批次 3，
// 用户裁定「可以设置需要调用那些工具」「有相应的临时工作目录」）。
//
// 为什么单独成文：这一族的后果全是**静默**的，五处少接一处都不会报错，只会把这枚旋钮换成另一件事——
//  1. multipart 字段名漂了 ⇒ 后端取到空名单，交出去的那一趟一个工具都没有，
//     而页面上那几颗 chip 照旧是勾着的（用户以为模型能读文件，其实它只看那份文档）；
//  2. 清单端点写死或读错末段 ⇒ 那一格永远空着，读起来像「这功能没做」；
//  3. 前端把可写的那几颗也列出来 ⇒ 勾上去永远开不出来（后端基座是 PolicyReadOnly），
//     界面上就是挂了几颗按下去什么也不发生的钮；
//  4. chip 的重写判据里混进勾选态 ⇒ 每次重画都 innerHTML 换掉用户刚点中的那枚，
//     一闪而过，分不清「没勾上」还是「被重画换掉」——这种错最难查；
//  5. 会话目录没递进去 ⇒ 工具读的是全局工作区（全体员工的数据），而界面还写着
//     「读到的是这一趟自己的临时目录」。
//
// 判据分两层，各管各的：
//   · 静态（本文件）：选择器、字段名、端点、签名判据、沙箱实参、CSS 承重——防「改回原样」与「再抄一份」；
//   · 真机（e2e/verify_resume_tpl_upload.js 的 1c' 那一段，七格）：列得出几颗、点得上、
//     重画不换掉、页脚那颗钮没被顶出表单、以及**勾中的那颗真进了发给模型的下发清单**。
//     行为那半（真调用、回灌、名单外那颗报死）在 handler/loop_handler_resume_upload_session_test.go。
//
// 名字都从 Go 现取（goIndexOf / 正则），端点从 routes.go 现取，目录名从 common 现取——
// 在本文件里手抄一份字面量，围栏就只会证明「我抄的和我自己抄的」一致。

import (
	"regexp"
	"strings"
	"testing"
)

// callArgsOf 取出那个调用点括号内的实参清单，按**顶层**逗号切（嵌套括号里的逗号不算分隔）。
// 为什么要自己切而不是写一条正则：这一族要看的第三只是 `sess.Dir()`，它自带一对括号，
// `[^,)]+` 那种模式会在它的 `(` 处截断，判据就从「实参对不对」退化成「读不出形状」。
func callArgsOf(t *testing.T, site, what string) []string {
	t.Helper()
	open := strings.Index(site, "(")
	if open < 0 {
		t.Fatalf("%s 后面没有左括号", what)
	}
	depth := 0
	end := -1
	for k := open; k < len(site); k++ {
		switch site[k] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				end = k
			}
		}
		if end >= 0 {
			break
		}
	}
	if end < 0 {
		t.Fatalf("%s 的那一对括号配不平", what)
	}
	var out []string
	depth, cur := 0, strings.Builder{}
	for _, r := range site[open+1 : end] {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(cur.String()))
				cur.Reset()
				continue
			}
		}
		cur.WriteRune(r)
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		out = append(out, s)
	}
	return out
}

// jsBlockOf 取出锚点那一句之后的第一个花括号块（含首尾花括号），按配平数出来。
// 为什么不用 strings.Index("}")：块里还会嵌块（chip 的 forEach 里就有 if），
// 取到第一个 '}' 会得到半句话，于是「这一句在不在块里」的判据静默失真。
func jsBlockOf(t *testing.T, src, anchor, what string) string {
	t.Helper()
	i := strings.Index(src, anchor)
	if i < 0 {
		t.Fatalf("%s 里找不到锚点 %q（%s）：这一族的判据没有了出处", what, anchor, what)
	}
	rest := src[i:]
	open := strings.Index(rest, "{")
	if open < 0 {
		t.Fatalf("%s 的锚点 %q 后面没有花括号", what, anchor)
	}
	depth := 0
	for k := open; k < len(rest); k++ {
		switch rest[k] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return rest[open : k+1]
			}
		}
	}
	t.Fatalf("%s 的锚点 %q 后面那一对花括号配不平", what, anchor)
	return ""
}

// TestResumeTemplateToolsFieldSharesOneName 勾选那一维的字段名两头同源。
func TestResumeTemplateToolsFieldSharesOneName(t *testing.T) {
	hs := readGoPkg(t, "handler")
	toolsField := goIndexOf(t, hs, "const", "resumeTplToolsField")
	al := readStatic(t, "agentloop.js")
	upload := jsFnRange(t, al, "alResumeTemplateUpload")

	if !strings.Contains(upload, "fd.append('"+toolsField+"'") {
		t.Errorf("上传那趟没有 fd.append('%s'…)：后端按这个名字取勾选名单，缺了它就永远交空名单，"+
			"页面上勾着的那几颗静默丢弃", toolsField)
	}
	// 反向：整个前端只有那一处发这一维（多一处就是第二本账，两处的取值口径必然漂）。
	if n := strings.Count(al, "fd.append('"+toolsField+"'"); n != 1 {
		t.Errorf("前端里 fd.append('%s'…) 出现 %d 次（应为 1）：勾选名单有了第二个出处", toolsField, n)
	}
	// handler 取名单那一只函数必须是这一族的正主，不许出现「另一处直接读 multipart 原始值」。
	if !strings.Contains(hs, "resumeTplToolsOf(c.R.MultipartForm)") {
		t.Error("上传那一路没有调 resumeTplToolsOf：勾选名单没有经过那道去重/拆逗号的口径出处")
	}
}

// TestResumeTemplateToolsListComesFromRegistryOnly 清单只有一个出处（GET /api/tools），且只列只读那一族。
func TestResumeTemplateToolsListComesFromRegistryOnly(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	load := jsFnRange(t, al, "alRtpLoadTools")
	routes := readRepoFile(t, "routes.go")

	// ① 端点从路由表现推：JS 里 api('GET', '<某条>') 认到的那一条必须真在表里。
	mSeg := regexp.MustCompile(`api\('GET',\s*'([^']+)'\)`).FindStringSubmatch(load)
	if mSeg == nil {
		t.Fatal("读取工具清单那一路没有走 api('GET', '…')：端点成了第二份手抄，路由改形状时这边不会跟着红")
	}
	seg := mSeg[1]
	if !strings.Contains(routes, `{"GET", "`+seg+`",`) {
		t.Errorf("前端要的那一条 GET %s 不在路由表里：那一格永远读不到清单，看起来像「这功能没做」", seg)
	}
	// 下限闸：这一族只该有那一条读口。命中数一不对，上面那句 Contains 的判据就失去意义。
	if n := strings.Count(routes, `{"GET", "`+seg+`",`); n != 1 {
		t.Errorf("路由表里 GET %s 有 %d 条（应为 1）：清单端点不止一处出处", seg, n)
	}

	// ② 只读那一族的闸在两侧都在：前端只列 readOnly 为真的那颗，后端基座是 PolicyReadOnly。
	//    缺前者＝把可写的工具摆上界面（勾了永远开不出来，是一枚死旋钮）；
	//    缺后者＝前端一旦漏筛，写类工具就真的进得了那一趟。
	if !strings.Contains(load, "readOnly === true") {
		t.Error("前端不再只筛 readOnly 为真的那颗：可写的工具会被列进界面，而它们永远开不出来")
	}
	if strings.Contains(load, "readOnly !== false") || strings.Contains(load, "readOnly === false") {
		t.Error("前端出现「保留可写工具」那种筛法：这一格只许列只读那一族")
	}
	hs := readGoPkg(t, "handler")
	if !strings.Contains(hs, "tsvc.PolicyReadOnly") {
		t.Error("后端那一路不再按只读基座筛（tsvc.PolicyReadOnly 缺席）：界面上少筛一颗就直接多开一扇写盘的门")
	}
	// ③ 反向：前端不许自己抄一份工具名单（注册表会长工具，抄的那一份当天就陈旧）。
	if regexp.MustCompile(`toolList\s*=\s*\[\s*'`).MatchString(load) {
		t.Error("前端里给 toolList 写死了名字：清单只能从那次 GET 来")
	}
}

// TestResumeTemplateToolChipKeyIsNameListOnly chip 整片重写的判据里不许混进勾选态。
func TestResumeTemplateToolChipKeyIsNameListOnly(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	paint := jsFnRange(t, al, "alRtpToolsPaint")

	// ① 签名那一行只用名字，不用勾选态（勾选态进签名＝每次点一下就整片重写，用户刚点中的那枚被换掉）。
	mSig := regexp.MustCompile(`(?m)^\s*var sig = .*$`).FindString(paint)
	if mSig == "" {
		t.Fatal("重画里找不到那道签名（var sig = …）：chip 现在每次重画都整片重写，勾选态会被换掉")
	}
	if strings.Contains(mSig, "toolSel") {
		t.Error("chip 的重写签名里混进了勾选态（toolSel）：用户点一下就被 innerHTML 换掉，一闪而过最难查")
	}

	// ② 禁用态必须落在签名块**外面**：它在跑那一趟里要每次都同步，而名单没变 ⇒ 签名不变 ⇒ 块内的那次同步永远不执行。
	block := jsBlockOf(t, paint, "if (box.dataset.rtpToolsSig !== sig)", "chip 重写那一段")
	if strings.Contains(block, "cb.disabled = ") {
		t.Error("disabled 的同步写在签名块里面：这一趟跑起来时名单不变，那些 chip 就永远灰不掉（勾了没反应那一族）")
	}
	if !strings.Contains(paint, "cb.disabled = !!st.busy") {
		t.Error("重画不再每次同步 disabled：上传跑起来时那一排 chip 看着还能改，改了却不生效")
	}

	// ③ change 委托先认 chip、再认文件格（两条分支各认各的属性；顺序反了勾选会被文件格那一条抢走）。
	build := jsFnRange(t, al, "alResumeTemplateBuild")
	atChip := strings.Index(build, "getAttribute('data-rtp-tool')")
	atFiles := strings.Index(build, `getAttribute('data-rtp') === 'files'`)
	if atChip < 0 || atFiles < 0 {
		t.Fatal("change 委托里缺一条分支：勾选或选文件有一路接不到")
	}
	if atChip > atFiles {
		t.Error("chip 那一条排在文件格之后：勾选那一下会被 data-rtp 那一条认走")
	}
	// 勾选之后要跟上那一句读数（「勾中 N 颗」）：不重画＝读数停在旧数字，用户分不清点没点上。
	if !strings.Contains(jsBlockOf(t, build, "if (tn)", "勾选那一条分支"), "alRtpToolsPaint(m)") {
		t.Error("勾选那一条分支没有重画工具那一格：上面那句「勾中 N 颗」会停在旧数字")
	}
}

// TestResumeTemplateToolsSandboxIsThisSessionsDir 工具读的那一圈目录＝这一趟自己的会话目录，且界面上说得出话。
func TestResumeTemplateToolsSandboxIsThisSessionsDir(t *testing.T) {
	hs := readGoPkg(t, "handler")
	// ① 调用点的第三只实参逐字是 sess.Dir()（沙箱唯一出处是档案那枚目录，不是全局工作区）。
	//    ⚠ 只认**调用点**那一处：函数声明那一行 `func newResumeTplTools(…` 的第三个位置是形参声明
	//      （`sessionDir string`），把它当成调用点会把围栏读成「沙箱没递对」。
	site := ""
	for i := 0; i < len(hs); i++ {
		if !strings.HasPrefix(hs[i:], "newResumeTplTools(") || strings.HasSuffix(hs[:i], "func ") {
			continue
		}
		site = hs[i:]
		break
	}
	if site == "" {
		t.Fatal("找不到 newResumeTplTools 的调用点：工具集这一维的接线没有出处了")
	}
	// 实参按**顶层**逗号切：第三只是 `sess.Dir()`，它自己带一对括号，
	// 用 `[^,)]+` 那种正则会在它的 `(` 上截断（本台账 M-S1，2026-10-27 实测读不出形状）。
	args := callArgsOf(t, site, "newResumeTplTools 的调用点")
	if len(args) != 4 {
		t.Fatalf("调用点只有 %d 只实参（应为 4：注册表 / 配置 / 会话目录 / 勾选名单）：%v", len(args), args)
	}
	if args[2] != "sess.Dir()" {
		t.Errorf("工具集的工作目录实参是 %q（应为 sess.Dir()）：勾中的工具会读到全局工作区（全体员工的数据），"+
			"而界面上还写着「读到的是这一趟自己的临时目录」", args[2])
	}

	// ② 那句说明必须点名这一圈（用户勾工具时要知道它读的是哪儿——少这一句就是含糊的承诺）。
	cs := readGoPkg(t, "../common")
	// ⚠ 两种写法都要认：WorkDirName 是行首 `const WorkDirName = "work"`（单条声明），
	//   TempAgentLoopDirName 住在那份一级清单的 const 块里（行首只有名字）。
	//   只按其中一种写正则，另一枚就取不到——本台账 M-S2，2026-10-27 实测 Fatal。
	workName := regexp.MustCompile(`(?m)^\s*(?:const\s+)?WorkDirName\s*=\s*"([^"]+)"`).FindStringSubmatch(cs)
	loopName := regexp.MustCompile(`(?m)^\s*(?:const\s+)?TempAgentLoopDirName\s*=\s*"([^"]+)"`).FindStringSubmatch(cs)
	if workName == nil || loopName == nil {
		t.Fatal("数据根那两个目录名取不到（WorkDirName / TempAgentLoopDirName）：本判据失去出处")
	}
	hint := workName[1] + "/" + loopName[1]
	// ⚠ 判据必须落在**界面那一行**上，不许对整张分片做 Contains：
	//   同一个目录名在源码注释里也出现一次，整文件判据会把「说明句被改成不含路径的含糊话」放过
	//   （本台账 F12 第一版就是这么存活的，2026-10-27 变异实测 GREEN）。
	al := readStatic(t, "agentloop.js")
	hintLines := []string{}
	for _, ln := range strings.Split(al, "\n") {
		if strings.Contains(ln, `class="rtp-upload-hint"`) {
			hintLines = append(hintLines, ln)
		}
	}
	if len(hintLines) != 1 {
		t.Fatalf("界面上那句说明（.rtp-upload-hint）认出 %d 行（应为 1）：判据没有唯一出处", len(hintLines))
	}
	if !strings.Contains(hintLines[0], hint) {
		t.Errorf("界面上那句说明不再点名 %s/：用户勾了工具却不知道模型读的是哪一圈", hint)
	}
}

// TestResumeTemplateToolsChipsCssHoldsShape 那一排 chip 的三条承重样式（定高、皮肤、选择器词汇）。
func TestResumeTemplateToolsChipsCssHoldsShape(t *testing.T) {
	css := readStatic(t, "style.css")

	// ① 容器定高 + 内部滚动：全仓只读工具几十颗，让它按内容长高就把页脚那颗提交钮顶出可视区——
	//    钮按不到，这一趟发不出去（与 .rtp-spec 那一格同一家族的理由）。
	box := jsBlockOf(t, css, ".resume-tpl-panel .rtp-tools {", "工具那一格的容器样式")
	if !strings.Contains(box, "max-height:") || !strings.Contains(box, "overflow: auto") {
		t.Error("那一排 chip 的容器不再定高内部滚动：几十颗会把页脚那颗「生成 HTML 模板」顶出表单")
	}

	// ② 勾选框不许被表单皮肤撑成白条（2026-10-26 中招那一族的基线坑：width:100% + 固定高）。
	skin := declBlockOf(t, css, ".resume-tpl-panel .rtp-tool input {", "chip 里的勾选框")
	if strings.Contains(skin, "width: 100%") || strings.Contains(skin, "height:") {
		t.Errorf("chip 里的 input 又吃到了文本控件的皮（%s）：勾选框会被撑成白条，文字竖排到框下面", skin)
	}

	// ③ 勾中／禁用只用兄弟选择器（input 后面紧跟的那枚 span），并把它钉成正面形态：
	//    改回 :has()（要 Chrome 105+）时这两条串就不在盘上了，所以这一格正向判据就是那条反向判据——
	//    不必再给整张 style.css 划一段搜索域去找 :has(（:has() 在别处有合法用户，按整张查必假红）。
	for _, want := range []string{"input:checked + span", "input:disabled + span"} {
		if !strings.Contains(css, ".rtp-tool "+want) {
			t.Errorf("缺了那条 .rtp-tool %s：勾中与禁用都在 DOM 里落了账，界面上却看不出来"+
				"（若这里改成了 :has()：旧内核上「勾了但看不出来」，这一栏其余规则也全不用它）", want)
		}
	}
}
