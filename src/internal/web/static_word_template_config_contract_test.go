package web

// 「Word 样式加载」节点旋钮与那条上传路由的跨语言围栏（2026-10-18；2026-10-19、2026-10-20、2026-10-20b 三度改判）。
//
// 2026-10-20 用户裁定后的形状：上传不再落盘——收下 .docx 当场读出样式表，快照由面板存进节点的
// workConfig.templateStyles，节点执行时优先读快照（不碰文件系统）；「模板路径」输入格与
// 「选择目录」按钮随之退场（存量画布手填的路径仍被后端认，但面板不再渲染它）。
//
// 为什么单独成文（与 static_knowledge_config_contract_test.go 同一分层逻辑）：这条链上没有任何
// 编译期信号。后端把 wtMaxStylesKey 的值改成 "maxStyleCount"，前端照旧写 o.maxStyles ——
// go build 过、JS 不报错、面板那一格填了照样存进 work_config_json，只是执行器一个字都不读。
// 于是「条数上限」退化成假旋钮，而它表现的形态是「设了 100 条却只回 40 条」，
// 下一个人会去怀疑截断逻辑而不是键名。
//
// 六段判据各管一段，缺一段就放过一类漂移：
//   - 键名集合：Go 的 wordTemplateConfigKeys ⇔ 读回写进 o 的键 ⇔ 面板标签括号里点名的键（三向）。
//   - 元素 id ⇔ 键名的**配对**：两侧各自从源码推出映射再比对。只比集合相等放过的是「交换律错配」
//     （模板路径那一格读写到白名单），而那恰好是复制粘贴一行分支时最容易犯的形状。
//   - 出厂缺省：面板那句「留空 = 40 条」里的数字只许抄 wtDefaultMaxStyles 的现值，
//     且 Go 侧必须真的在 wordTemplateCfgOf 里用上它（否则提示是空的）。
//   - 目录名同源：自动发现的第二站必须与那颗「上传模板」按钮的落点是同一枚常量，
//     否则「按钮明明按成功了，节点却说一份都没找到」。
//   - 安全边界：本族只有**一条**可达路径（只写、只认 .docx、只落那一个子目录），且读文件留着
//     两段沙箱判定——产品接口全不带鉴权，所以这一段的判据是「窄到什么程度」而不是「有没有开」。
//   - 文案↔实现：面板那几段中文逐句对着 Go 侧的实际操作（点名、清引用、只截不排、边界清单）。
//
// 另两条与既有围栏搭在同一批「形状」上，是**正向补齐**而非重复：接口声明那一格的 codeRefs 逐字对得上
// 盘上的那一行（ifaceSpecs 按位置对齐，漏登记与漂行号都没有编译期信号），
// 以及注入链走 Inject 而不是只写 LastOutput（承重口径 1，同仓 knowledge 踩过同一个坑）。
//
// Go 侧一律走语法树：这条围栏要抓的就是「加一个键 / 少一个键 / 常量改名」，
// 正则版本在常量改名后会静默少认一项，而少认一项让双向比对退化回单向。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// wtGoConfigKeys 用 AST 读 nodes/word_template_config.go 的 wordTemplateConfigKeys，
// 返回每一项**解析后的字符串值**（顺序即表顺序，也即前端渲染顺序）。
func wtGoConfigKeys(t *testing.T) []string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "../loop/nodes/word_template_config.go", nil, 0)
	if err != nil {
		t.Fatalf("解析 ../loop/nodes/word_template_config.go 失败：%v", err)
	}
	strConst := map[string]string{}
	var idents []string
	ast.Inspect(file, func(n ast.Node) bool {
		vs, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		if len(vs.Names) == 1 && len(vs.Values) == 1 {
			if lit, ok := vs.Values[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if s, uerr := strconv.Unquote(lit.Value); uerr == nil {
					strConst[vs.Names[0].Name] = s
				}
			}
		}
		if len(vs.Names) == 1 && vs.Names[0].Name == "wordTemplateConfigKeys" {
			cl, ok := vs.Values[0].(*ast.CompositeLit)
			if !ok {
				t.Errorf("wordTemplateConfigKeys 不再是复合字面量（换成函数或 append 需同步本围栏）")
				return false
			}
			for _, e := range cl.Elts {
				id, ok := e.(*ast.Ident)
				if !ok {
					t.Errorf("wordTemplateConfigKeys 里有一项不是标识符：本围栏只认「标识符 → 同包字符串常量」这一种写法")
					continue
				}
				idents = append(idents, id.Name)
			}
		}
		return true
	})
	// 下限闸：认出 0 项时下面的双向比对会变成「空集 == 空集」，那是最安静的假绿。
	if len(idents) < 3 {
		t.Fatalf("只从 wordTemplateConfigKeys 认出 %d 个键标识符，扫描已脱节：%v", len(idents), idents)
	}
	out := make([]string, 0, len(idents))
	for _, id := range idents {
		v, ok := strConst[id]
		if !ok {
			t.Fatalf("wordTemplateConfigKeys 里的 %s 解不出字符串值：常量被改名或挪去了别的文件，本围栏已失明", id)
		}
		out = append(out, v)
	}
	return out
}

// wtGoConstStr 读某个 Go 文件里 `const NAME = "值"` 的值（四枚键名与那枚目录名都这么住）。
// 找不到就 Fatal：宁可围栏红，也不要「常量改了写法 ⇒ 检查空转 ⇒ 假绿」。
func wtGoConstStr(t *testing.T, relPath, name string) string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^\s*(?:const\s+|var\s+)?` + regexp.QuoteMeta(name) + `\s*=\s*"([^"]*)"`).
		FindStringSubmatch(readGo(t, relPath))
	if m == nil {
		t.Fatalf("未在 %s 里定位字符串常量 %s（改名、改成 iota 或换文件需同步本围栏）", relPath, name)
	}
	return m[1]
}

// wtGoConstInt 读某个 Go 文件里 `const NAME = 40` 的整数值（条数上限的出厂值）。
func wtGoConstInt(t *testing.T, relPath, name string) string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^\s*(?:const\s+|var\s+)?` + regexp.QuoteMeta(name) + `\s*=\s*(\d+)`).
		FindStringSubmatch(readGo(t, relPath))
	if m == nil {
		t.Fatalf("未在 %s 里定位整数常量 %s（改名需同步本围栏）", relPath, name)
	}
	return m[1]
}

// wtJsGoFuncBody 抽出 Go 文件里某个顶层函数的整块（`func name(...)...{ ... }`，终止串是行首 `}`）。
// 用来把判据限定在真正的函数体里：全文 Contains 会在「默认值只剩一句注释提到」时仍然绿。
func wtJsGoFuncBody(t *testing.T, relPath, name string) string {
	t.Helper()
	body := regexp.MustCompile(`(?s)func ` + regexp.QuoteMeta(name) + `\(.*?\n\}`).FindString(readGo(t, relPath))
	if body == "" {
		t.Fatalf("未在 %s 里定位到函数 %s（改名或换签名需同步本围栏）", relPath, name)
	}
	return body
}

// wtJsReadBackKeyIDs 从 alReadNodeConfig 的 word-template 分支推出「workConfig 键名 → 元素 id」映射。
//
// 映射靠中间变量串起来：`var wtMax = parseInt(val(m, 'alCfgWtMaxStyles'), 10)` 与 `o.maxStyles = wtMax`
// 分两行，逐行 Contains 认不出这种跨行归属，所以先建 tmp→id，再建 key→tmp，最后复合。
//
// templateStyles 是唯一的例外（2026-10-20）：它是机器写入的键——上传回包里的样式快照暂存在
// 弹窗实例 m 的 m._wtPendingStyles，点「保存」时 `o.templateStyles = m._wtPendingStyles` 写入，不来自任何输入框。
// 这类键在本函数里记成哨兵 id "(machine)"，配对与点名判据对它另有说法（见主测试）。
func wtJsReadBackKeyIDs(t *testing.T) map[string]string {
	t.Helper()
	body := jsBranchBody(t, jsFnRange(t, readStatic(t, "agentloop.js"), "alReadNodeConfig"), "word-template")
	tmpToID := map[string]string{}
	for _, m := range regexp.MustCompile(`var (\w+) = [^\n]*?val\(m, '(\w+)'`).FindAllStringSubmatch(body, -1) {
		tmpToID[m[1]] = m[2]
	}
	// 机器键 → 暂存变量名（右侧根标识符）：写法变了（换了暂存变量、或改了写键形状）这里会红，逼着同步本表。
	// 2026-10-20 之后暂存绑在弹窗实例 m 上，故写键是 `o.templateStyles = m._wtPendingStyles`，
	// 右侧根标识符捕获到的就是 "m"。
	machineSrc := map[string]string{"templateStyles": "m"}
	keyToTmp := map[string]string{}
	for _, m := range regexp.MustCompile(`o\.(\w+) = (\w+)\b`).FindAllStringSubmatch(body, -1) {
		keyToTmp[m[1]] = m[2]
	}
	if len(tmpToID) < 2 || len(keyToTmp) < 3 {
		t.Fatalf("读回分支只认出 %d 个取值语句 / %d 处写键（形状已脱节，比对会失真）", len(tmpToID), len(keyToTmp))
	}
	out := map[string]string{}
	for k, tmp := range keyToTmp {
		if want, isMachine := machineSrc[k]; isMachine {
			if tmp != want {
				t.Fatalf("机器键 %s 的暂存变量是 %q，本围栏只认 %s：写法变了要同步 machineSrc 这张表", k, tmp, want)
			}
			out[k] = "(machine)"
			continue
		}
		id, ok := tmpToID[tmp]
		if !ok {
			t.Fatalf("读回把 o.%s 写成了中间变量 %s，而它不是任何 val(m, '…') 的取值：这一键的来源不是一个输入框", k, tmp)
		}
		out[k] = id
	}
	return out
}

// wtJsRenderKeyIDs 从 alNodeConfigTab 的 word-template 块推出「元素 id → workConfig 键名」映射。
//
// 判据住在标签本身：每一格的标签都把后端键名写在括号里（`模板路径(templatePath)`），
// 于是配对有盘上出处，不必在测试里手抄一张对照表（手抄的那张证不了值没被改）。
// 逐行取是因为一个 return 里拼了三格，整块 Contains 会把「A 格的 id 配 B 格的键」看成命中。
func wtJsRenderKeyIDs(t *testing.T) map[string]string {
	t.Helper()
	block := jsTypeBlock(t, readStatic(t, "agentloop.js"), "word-template")
	out := map[string]string{}
	// 一格一行是这一族的形状（出厂三格都把标签与 id 写在同一行）：真出现跨行拼接时这里会认出
	// 「id 与键名标注数量不是 1 对 1」并红，而不是安静地少认一格。
	for _, line := range strings.Split(block, "\n") {
		var ids, keys []string
		for _, m := range regexp.MustCompile(`id="(\w+)"|Field\('(\w+)'`).FindAllStringSubmatch(line, -1) {
			if m[1] != "" {
				ids = append(ids, m[1])
			} else {
				ids = append(ids, m[2])
			}
		}
		for _, m := range regexp.MustCompile(`\(([a-z][a-zA-Z0-9]*)\)`).FindAllStringSubmatch(line, -1) {
			keys = append(keys, m[1])
		}
		if len(ids) == 0 && len(keys) == 0 {
			continue
		}
		if len(ids) != 1 || len(keys) != 1 {
			t.Fatalf("配置 Tab 这一格的 id/键名标注数量不是 1 对 1（id=%v 键=%v）：本围栏靠「一行一格」取配对，请先看清这一行拼了几格", ids, keys)
		}
		if _, dup := out[ids[0]]; dup {
			t.Fatalf("元素 id %s 出现两次：两格共用一个 id 时读回只会拿到先渲染的那一份", ids[0])
		}
		out[ids[0]] = keys[0]
	}
	if len(out) < 2 {
		t.Fatalf("配置 Tab 的 word-template 块只认出 %d 格，扫描已脱节：%v", len(out), out)
	}
	return out
}

// TestWordTemplatePanelKeysMatchBackendWhitelist 键名三向对齐，且两侧推出的配对一致。
//
// templateStyles 是机器写入的键（上传回包 → 保存），没有输入格也没有标签括号可点名，
// 对它的判据是「读回分支必须以 m._wtPendingStyles 那一条写键」而不是「面板渲染了它」——
// 那一条由 wtJsReadBackKeyIDs 的 machineSrc 钉住；它不参与 id 配对与标签点名两向。
func TestWordTemplatePanelKeysMatchBackendWhitelist(t *testing.T) {
	goKeys := wtGoConfigKeys(t)
	read := wtJsReadBackKeyIDs(t)
	render := wtJsRenderKeyIDs(t)

	// 机器键单独核对：后端认它、读回也写它，但走的是暂存变量那条路（上一函数已验形状）。
	const machineKey = "templateStyles"
	var readKeys []string
	for k := range read {
		if k != machineKey {
			readKeys = append(readKeys, k)
		}
	}
	var goPanelKeys []string
	for _, k := range goKeys {
		if k != machineKey {
			goPanelKeys = append(goPanelKeys, k)
		}
	}
	if !containsStr(goKeys, machineKey) {
		t.Fatalf("后端 wordTemplateConfigKeys 不再认 %s：机器键退场要同步拆掉读回分支与 machineSrc", machineKey)
	}
	eqSet(t, "Word 模板面板写回的 workConfig 键 ↔ 后端 wordTemplateConfigKeys（机器键除外）", readKeys, goPanelKeys)

	// 配对方向：id 集合两侧必须同一份（读回用了配置 Tab 没渲染的 id = 永远取空；
	// Tab 渲染了读回不取的 id = 假旋钮），且每个 id 挂到的键名两侧相同。
	var renderIDs, readIDs []string
	for id := range render {
		renderIDs = append(renderIDs, id)
	}
	for _, id := range read {
		if id == "(machine)" {
			continue
		}
		readIDs = append(readIDs, id)
	}
	eqSet(t, "Word 模板配置 Tab 的元素 id ↔ 读回分支取的元素 id", renderIDs, readIDs)
	for key, id := range read {
		if id == "(machine)" {
			continue
		}
		if render[id] != key {
			t.Fatalf("配对错位：读回把 o.%s 取自 %s，而配置 Tab 里 %s 那一格标注的是 %s —— 两格交换了读写目标",
				key, id, id, render[id])
		}
	}
	// 面板渲染的每一枚键都必须在标签上被点名（面板靠标签告诉用户这格落到哪个键）。
	// 机器键没有输入格，点名由上传块与状态行的文案承担，不进这一向。
	for _, k := range goPanelKeys {
		hit := false
		for _, key := range render {
			if key == k {
				hit = true
				break
			}
		}
		if !hit {
			t.Fatalf("后端认 %s 而面板没有任何一格标注它：那一格在画布上永远配不到", k)
		}
	}
}

func containsStr(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

// TestWordTemplateDefaultMaxStylesEchoed 面板那句「留空 = 40 条」里的数字必须是 Go 常量的现值，
// 且那条缺省必须真的被 wordTemplateCfgOf 用上。
//
// 两个失效长相分别是：把常量调成 60 而面板还在说 40（用户按 40 规划上下文，实际灌进 60 条），
// 以及把 cfg 的初始化改回零值（留空 = 上限 0 = 一条都不注入，而面板承诺的是 40）。
func TestWordTemplateDefaultMaxStylesEchoed(t *testing.T) {
	dflt := wtGoConstInt(t, "../loop/nodes/word_template_config.go", "wtDefaultMaxStyles")
	block := jsTypeBlock(t, readStatic(t, "agentloop.js"), "word-template")
	if !strings.Contains(block, "留空 = "+dflt+" 条") {
		t.Fatalf("「条数上限」那格的 hint 没跟上 Go 侧 wtDefaultMaxStyles=%s（留空到底等于几条，画布上只靠这句话交代）", dflt)
	}
	// 反向：这一格里不许出现第二个数字冒充同一格的缺省。
	if n := strings.Count(block, "留空 = "); n != 1 {
		t.Fatalf("word-template 那一块有 %d 句「留空 = 」，本围栏只核对条数上限一格：多出来的那一处是第二出处", n)
	}
	cfg := wtJsGoFuncBody(t, "../loop/nodes/word_template_config.go", "wordTemplateCfgOf")
	if !strings.Contains(cfg, "MaxStyles: wtDefaultMaxStyles") {
		t.Fatal("wordTemplateCfgOf 不再用 wtDefaultMaxStyles 起底：面板承诺的缺省没人执行，留空会退化成上限 0")
	}
}

// wtGoConstRef 读某个 Go 文件里 `const NAME = pkg.Symbol` 这一形式的引用目标（跨包别名）。
// 找不到就 Fatal：宁可围栏红，也不要「常量改了写法 ⇒ 检查空转 ⇒ 假绿」。
func wtGoConstRef(t *testing.T, relPath, name string) string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^\s*const\s+` + regexp.QuoteMeta(name) + `\s*=\s*([A-Za-z_][\w.]*\.[A-Za-z_]\w*)`).
		FindStringSubmatch(readGo(t, relPath))
	if m == nil {
		t.Fatalf("未在 %s 里定位到 `const %s = 包.符号` 这一形式的别名（改成字面量或换包需同步本围栏）", relPath, name)
	}
	return m[1]
}

// TestWordTemplateNodeNeverTouchesDisk 模板节点执行时一个文件都不许碰（2026-10-20 用户裁定第二刀：
// 取数只有一条路——节点内嵌的快照；「快照没有就扫工作目录、留空还自动发现」那条老路整体撤掉）。
//
// 旧判据（节点扫的目录名必须与上传落点同源）随老路一起退场，失效形态也翻了个方向：
// 现在要拦的是「有人把扫盘接回来」。而这件事**没有任何编译期信号**——加回 os.ReadDir 之后
// go build 过、15 条用例里「工作目录里有文件也能跑通」那几条还会照样绿（快照优先），
// 只有「没有快照时」那一条分支会静默改变行为，而那条分支恰好是用户看报错时最信的地方。
// 所以这里直接钉死三样：节点不许导入任何碰盘的包、不许出现任何目录扫描/沙箱判定的调用、
// 面板不许再说任何「去哪儿找文件」的话。
func TestWordTemplateNodeNeverTouchesDisk(t *testing.T) {
	src := readGo(t, "../loop/nodes/word_template.go")
	// ① 导入反向钉：Executor 那一层不需要 os / path/filepath / common / wordproc（读文件那支）。
	// 解快照只要 encoding/json；spi 那一格留着（样式表的结构定义与 StylesJSONOf 都在那儿）。
	for _, banned := range []string{`"os"`, `"path/filepath"`, `"sort"`,
		`internal/common"`, `internal/wordproc"`} {
		if strings.Contains(src, banned) {
			t.Fatalf("节点文件又导入了 %s：执行时不许碰文件系统，模板只从内嵌快照来", banned)
		}
	}
	// ② 调用反向钉：扫盘与沙箱判定那几个名字一个都不许出现。
	for _, banned := range []string{"wtUploadsDirName", "wtWorkDir", "wtLocate", "wtScanDocx", "wtRelDisplay",
		"os.ReadDir", "os.Stat", "EvalSymlinks", "IsWithin", "CleanUserPath",
		"ResolveWorkerWorkingDir", "WorkerDefaultTail", "ResolveWorkingDir", "WorkingDir", "WorkspaceRoot"} {
		if strings.Contains(src, banned) {
			t.Fatalf("节点文件出现了 %q：按工作目录找文件那条老路已撤掉，它不许从任何一扇窗回来", banned)
		}
	}
	// ③ 正向钉：只有一条路的正面表述必须还在——没有快照时的原因里要说到「不做任何文件查找」，
	// 否则用户会去补一个根本没人读的目录（那正是上一版被绕晕的形状）。
	reason := wtJsGoFuncBody(t, "../loop/nodes/word_template.go", "wtNoTemplateReason")
	if !strings.Contains(reason, "不做任何文件查找") {
		t.Fatal("「没有模板」那句原因不再声明本节点不找文件：用户会照旧往工作目录里放 .docx，那地方已经没人读了")
	}
	// 上传侧同样不许落盘（落点常量已经删掉，这里钉的是「又写回工作目录」的另一种写法）。
	h := readGo(t, "handler/loop_handler_word_template.go")
	for _, banned := range []string{"WordTemplateUploadsDir", "os.WriteFile", "MkdirAll", "WorkingDir"} {
		if strings.Contains(h, banned) {
			t.Fatalf("上传 handler 出现了 %q：读快照只许走「系统临时文件 + 用完即删」，不许在工作目录里建任何东西", banned)
		}
	}
	block := jsTypeBlock(t, readStatic(t, "agentloop.js"), "word-template")
	for _, dead := range []string{".tb-uploads", "kb-uploads", "自动发现", "工作目录", "模板路径"} {
		if strings.Contains(block, dead) {
			t.Fatalf("面板还在说 %q：找文件那条老路已退场，文案再说「去哪儿找/落在哪儿」就是在撒谎", dead)
		}
	}
	if !strings.Contains(block, "templateStyles") {
		t.Fatal("面板不再交代快照存进 templateStyles：用户不知道「上传之后样式去了哪儿」，只会以为还是传文件那套")
	}
}

// TestWordTemplateUploadBlockIsOnFirstScreen 上传那一块必须排在四段说明**之前**，且那句话指向上方。
//
// 这条判据的来历是量出来的，不是猜的（2026-10-19，真 Chrome 1600×620 视口）：这一块的构造把上传控件
// 拼在整段 return 的最后，前面隔着四枚旋钮 + 五段 al-hint，于是面板容器（2026-10-21 两栏化之后是
// .wm-form，style.css/04 的 .wm-config .wm-form overflow-y:auto；在此之前是 .al-tab-panels）在窗口高
// ≤ ~700 CSS px 时装不下它——
// 实测那颗按钮的 rect 是 top 691 / bottom 712，而视口只有 620，用户在第一屏上只看得见
// 「上传模板（只收 .docx…）」那一行 label，label 之下的选文件框与按钮整块落在折叠线以下。
// DOM 里有、滚得到（滚轮实测 scrollTop 0→200 后命中 BUTTON），但**看不见**——这一族唯一的上传出口
// 就此退化成一句文案。用户裁定把它挪到「模板路径」那一格之后（同一件事的两个入口挨着）。
//
// 三段判据各拦一类回归：
//   - 调用恰好一次：删掉就是没有出口；在别处再拼一遍会同时出现两颗按钮、两条 fetch 接线。
//   - 调用排在第一枚 al-hint 之前：位置是这条围栏的全部意义，退回末尾就是复发。
//   - 那句话指向上方：改了摆放而没改「下面那颗按钮」，画布上就指着一段空白。
func TestWordTemplateUploadBlockIsOnFirstScreen(t *testing.T) {
	block := jsTypeBlock(t, readStatic(t, "agentloop.js"), "word-template")
	// 2026-10-20 第三刀（样式清单住进上传框）之后这一处带上了参数：快照原文从配置 Tab 递进去，
	// 首屏就照它画（否则「明明存过却先闪一个空框」）。判据从「无参调用」放宽成「前缀只出现一次」：
	// 本条要钉的是「恰好一个上传块」，不是「它不许知道快照」。
	const call = "alWtTemplateUploadControlsHTML("
	if n := strings.Count(block, call); n != 1 {
		t.Fatalf("配置块里那一枚上传调用现有 %d 处（出厂 1 处）：0 处是没有上传出口，2 处是同一格长出两颗按钮", n)
	}
	iCall := strings.Index(block, call)
	iHint := strings.Index(block, `'<div class="al-hint">`)
	if iHint < 0 {
		t.Fatal("配置块里没有 al-hint（本围栏靠「上传块排在第一段说明之前」取位置，判据来源不见了）")
	}
	if iCall > iHint {
		t.Fatal("上传那一块又排到了说明之后：五段说明压在前面时窗口高 ≤ ~700 CSS px 就看不见那颗按钮（本条正是这么复发的）")
	}
	// 2026-10-20 随「上传选中的模板」那颗按钮一起退场、白名单那一格也退场之后：上传块紧跟的对象
	// 换成「条数上限」那一格——上传块仍须压在全部输入格之前，退到末尾就是旧病复发。
	if iPath := strings.Index(block, "alCfgWtMaxStyles"); iPath < 0 || iCall > iPath {
		t.Fatal("上传那一块不再排在第一个输入格之前：这一族唯一的上传出口又沉到折叠线以下了")
	}
	// 那句话指「上面那格」（dropzone）：2026-10-20 第二轮把独立按钮整颗删掉（选中即上传），
	// 方位词还写着「那颗按钮」的话，用户会去虚线框下面找一颗并不存在的按钮。
	if !strings.Contains(block, "上面那格是本族唯一的一条来路") {
		t.Fatal("那句话没有跟着改成「上面那格」：摆放与入口都换了，文案指着旧位置就是第二处假话")
	}
}

// TestWordTemplateUploadRebindsAfterTypeSwitch 切类型重绘「配置」Tab 之后必须重新接线。
//
// 真 Chrome 里量出来的缺陷（2026-10-20）：`alBindWtTemplateUpload` 只在弹窗打开那一刻绑一次，
// 而 04b 的 `updateTabs` 在改 `#alNodeType` 时会整块重绘 `#alNodeCfg`——
// 旧监听跟着旧 DOM 一起没了，新按钮看着在 DOM 里、点了**完全没反应**：
// 不报错、不发请求、回执恒为空（tmp/audit_wt_upload_b.js 就是这么量到的）。
// 这条没有任何编译期信号：`node --check`、`go build`、本仓 Go 围栏全绿，只有真点一次才看得出来。
// 两处判据各拦一端：重绘那一支必须重新调绑定（少调 = 失联）；
// 绑定函数自己带「同一枚按钮只绑一次」的标记（少了 = 切一次类型就多挂一层监听，点一次发两遍上传）。
func TestWordTemplateUploadRebindsAfterTypeSwitch(t *testing.T) {
	js := readStatic(t, "agentloop.js")
	update := jsFnRange(t, js, "updateTabs")
	// 判据必须收窄到**重绘那一句的近旁**：弹窗打开时本来就还有一次 alBindWtTemplateUpload(m)，
	// 只判「整段 updateTabs 里含有」会被那一次顶住——把重绘那一支里的调用删掉照样绿
	// （本围栏第一轮就是这么存活的，删掉调用后用例仍 PASS）。
	i := strings.Index(update, "cfgEl.innerHTML = alNodeConfigTab")
	if i < 0 {
		t.Fatal("updateTabs 里找不到重绘 #alNodeCfg 那一句：本围栏靠它取窗口（构造形状变了要同步）")
	}
	// 窗口只给 200 字符：两行接线必须紧跟重绘那一句（注释放在重绘句之前就是为了这个）。
	// 窗口开大了会被弹窗打开时那一次调用顶住，删掉重绘后的接线照样绿。
	win := update[i:min(len(update), i+200)]
	if !strings.Contains(win, "alBindWtTemplateUpload(m)") {
		t.Fatal("updateTabs 重绘「配置」Tab 之后没有重新接线：切类型进来的那一次上传按钮是死的（按钮在 DOM 里、点了没反应）")
	}
	if !strings.Contains(win, "alBindKbIngest(m)") {
		t.Fatal("updateTabs 重绘之后没有给知识库那颗「扫描并入库」重新接线：同一条缺陷的另一个实例")
	}
	bind := jsFnRange(t, js, "alBindWtTemplateUpload")
	if !strings.Contains(bind, "wtBound") {
		t.Fatal("alBindWtTemplateUpload 没有「同一枚按钮只接一次线」的标记：重调一次就多挂一层监听，点一次会发两遍上传")
	}
	kb := jsFnRange(t, js, "alBindKbIngest")
	if !strings.Contains(kb, "kbBound") {
		t.Fatal("alBindKbIngest 没有同一枚幂等标记：重调一次就多挂一层监听，点一次会灌两遍库")
	}
}

// TestWordTemplateBindKeepsPendingAcrossTypeSwitch 切类型到别类（本类上传控件已不在 DOM）再切回来，
// 用户「已读出未保存」的快照不能被静默抹掉。
//
// 这一格在 2026-10-20 之后由 alOpenNodeModal 在「开弹窗那一刻」清零，不再由 alBindWtTemplateUpload 清零：
// 后者也会被 updateTabs 在「切类型到别类」时调用，而那时本类控件已从 DOM 消失（pick 为 null），
// 若在那里清零、再把类型切回本类，暂存就被抹掉——表现正是「上传了也保存了却还是没有模板」。
// 判据收窄在 alBindWtTemplateUpload 函数体里「第一个 if (!pick) return;」之前的区间（那段是控件不存在也会执行
// 的区间，在这里清零就是 bug；函数后面引用 m._wtPendingStyles 不算）。反向钉：清零必须仍住在 alOpenNodeModal，
// 且绑定在弹窗实例 m 上（m._wtPendingStyles / m._wtClearEmbed），不再用模块级变量。
func TestWordTemplateBindKeepsPendingAcrossTypeSwitch(t *testing.T) {
	js := readStatic(t, "agentloop.js")
	bind := jsFnRange(t, js, "alBindWtTemplateUpload")
	i := strings.Index(bind, "if (!pick) return;")
	if i < 0 {
		t.Fatal("alBindWtTemplateUpload 里找不到 `if (!pick) return;`：结构已变，需同步本围栏")
	}
	head := bind[:i]
	if strings.Contains(head, "m._wtPendingStyles = ''") || strings.Contains(head, "m._wtClearEmbed = false") {
		t.Fatal("alBindWtTemplateUpload 在 `if (!pick) return;` 之前清零了暂存：切类型到别类会静默抹掉已读出未保存的快照")
	}
	open := jsFnRange(t, js, "alOpenNodeModal")
	if !strings.Contains(open, "m._wtPendingStyles = ''") || !strings.Contains(open, "m._wtClearEmbed = false") {
		t.Fatal("alOpenNodeModal 里不再清零 Word 模板暂存：上一个节点读过没保存会被带进下一个节点的库")
	}
}

// TestWordTemplatePicksAndUploadsInOneStep 「选中即读取样式」是这一族唯一的一条上传出口（2026-10-20 第二轮裁定）。
//
// 形状的来历是真机量出来的、不是设计洁癖：旧形状在 dropzone 下面挂一颗 .btn.tiny.ghost 的
// 「上传选中的模板」，它在深色面板上渲染成灰字、无边框、无底色——用户截图里它跟说明文字长得完全一样。
// 于是用户选完文件、看见框里换成了文件名，以为已经传完，直接点保存 ⇒ 暂存为空 ⇒ 落库没有
// templateStyles ⇒ 重开弹窗就是「还没有内嵌模板」。整条链上没有一处报错，也永远不会有人去查
// 「还有一颗按钮没点」。所以这条围栏反过来钉四件事：
//   - 那块控件里不许再长出一颗上传按钮（谁加回来，就又是那个漏点）；
//   - 选中（change）与拖入（drop）两条路都必须立刻调用同一个上传函数（漏一条 = 拖进来没反应）；
//   - 那个请求必须从绑定函数里发出去（FormData + 那条唯一的上传路由）；
//   - 保存前必须拦「样式还在读」（m._wtBusy）：保存与回执赛跑时落库的照样是一份空模板。
func TestWordTemplatePicksAndUploadsInOneStep(t *testing.T) {
	js := readStatic(t, "agentloop.js")
	ctrl := jsFnRange(t, js, "alWtTemplateUploadControlsHTML")
	if strings.Contains(ctrl, `data-wt="upload"`) {
		t.Fatal("上传块里又长出一颗独立的「上传」按钮：这一族栽过的正是「多一步没人点」——选中即读样式，别再分两步")
	}
	for _, need := range []string{`data-wt="drop"`, `data-wt="pick"`} {
		if !strings.Contains(ctrl, need) {
			t.Fatalf("上传块缺少 %s：这一族唯一的入口就是那格 dropzone", need)
		}
	}
	bind := jsFnRange(t, js, "alBindWtTemplateUpload")
	if n := strings.Count(bind, "alWtUploadFiles(pick.files)"); n != 2 {
		t.Fatalf("选中与拖入两条路各自都要立刻读样式（出厂 2 处调用），现有 %d 处：漏一条就是「拖进来什么都没发生」", n)
	}
	if !strings.Contains(bind, "new FormData()") || !strings.Contains(bind, "word-template/uploads") {
		t.Fatal("绑定函数里发不出那条上传请求（FormData 与路由各缺一样）：用户选了文件也不会有快照")
	}
	if !strings.Contains(bind, "m._wtBusy = true") {
		t.Fatal("读样式期间不再标 m._wtBusy：保存会在回执落地之前跑完，落库的是一份空模板")
	}
	open := jsFnRange(t, js, "alOpenNodeModal")
	if !strings.Contains(open, "m._wtBusy") {
		t.Fatal("保存那一路不再检查 m._wtBusy：样式还在读时点保存会静默存成「没有模板」")
	}
}

// TestWordTemplateJSUsesOnlyOwnGlobals 上传回执里那枚体积格式化必须住在 agentloop.js 自己里面。
//
// 这一条是浏览器里量出来的真缺陷（2026-10-19）：那份回执最初写的是 app.js 的 fmtSize，
// 而 agentloop.js 与 app.js 各住一份 IIFE、app.js 只把 api/esc/toast/fail/cmField/API_WORKER/
// selectWorker 挂到 window（见 agentloop.js 01 的文件头注释），fmtSize 不在其中 ⇒
// 点一次上传得到的整块回执就是「fmtSize is not defined」。
// 跨分片引用在编译期、在 Go 侧围栏、在 node --check 上全都看不见，只有跑到那一句才炸。
func TestWordTemplateJSUsesOnlyOwnGlobals(t *testing.T) {
	js := readStatic(t, "agentloop.js")
	if strings.Contains(js, "fmtSize(") {
		t.Fatal("agentloop.js 又引用了 app.js 闭包里的 fmtSize：那份没挂到 window，运行时是 ReferenceError")
	}
	if n := strings.Count(js, "alWtFileSize("); n < 2 {
		t.Fatalf("体积格式化那枚 helper 现在只有 %d 处出现（要一处定义 + 至少一处调用）：定义与调用只剩一边就是回执上那句「多大」不见了", n)
	}
}

// TestWordTemplateUploadRouteIsNarrow 这一族只有一条可达路径，且它窄到四个方向都各自钉住。
//
// 口径的来历（2026-10-19 用户裁定）：本仓所有产品接口都不带鉴权，所以「能不能新开一条路由」
// 从来不是技术问题而是授权问题。裁定是**开一条、只写不读**，于是这一族原来的判据
// （「明确不开新口子」）作废，换成「只此一条、且只有写的那一面」：
//   - 条数：routes.go 里 word-template 只出现一次，方法只有 POST（多一条读路由 = 能把别人
//     工作目录里的文件名读出来，这一族没有这个需求）；
//   - 落点：只有 common.WordTemplateUploadsDir 一个子目录，且没有任何删除/列目录调用；
//   - 内容：只认 .docx，且整批先验判据再落盘（半批落盘会让账面对不上）；
//   - 读侧：节点不再读盘上的 .docx（模板只来自内嵌快照），所以沙箱判定一并撤掉——
//     反过来钉：节点文件里不许再出现 ReadStyles / 沙箱包含性判定这一类磁盘读取痕迹。
func TestWordTemplateUploadRouteIsNarrow(t *testing.T) {
	routes := readGo(t, "routes.go")
	if n := strings.Count(routes, "word-template/uploads"); n != 1 {
		t.Fatalf("routes.go 里那条上传路由出现 %d 次（出厂 1 次）：多出来的那一处是第二条可达路径", n)
	}
	if n := strings.Count(routes, `"POST", "/api/ai/workers/:workerId/agentloop/word-template/uploads"`); n != 1 {
		t.Fatalf("那条路由不再是「只有 POST 的完整一行」（命中 %d 次）：改方法或改路径要同步本围栏与 handler", n)
	}
	for _, banned := range []string{`"GET", "/api/ai/workers/:workerId/agentloop/word-template`, `"DELETE", "/api/ai/workers/:workerId/agentloop/word-template`} {
		if strings.Contains(routes, banned) {
			t.Fatalf("出现了模板的读/删路由 %q：这一族只有写的一面，开了读面就再也收不回「只有这一格能碰工作目录」", banned)
		}
	}
	if n := strings.Count(routes, "/knowledge/uploads"); n != 1 {
		t.Fatalf("知识库上传路由现有 %d 处，出厂是 1 处：那条与本族是两份账，多一条就要多一张对照表", n)
	}
	h := readGo(t, "handler/loop_handler_word_template.go")
	// 2026-10-20 改判后 handler 不落盘（读快照走系统临时文件 + os.Remove 用完即删），
	// 所以「os.Remove」从禁用表里摘出来；递归删、列目录、灌库仍然一个都不许有。
	for _, banned := range []string{"os.RemoveAll", "ReadDir(", "Ingest("} {
		if strings.Contains(h, banned) {
			t.Fatalf("上传 handler 里出现了 %q：这一格只有「读出样式快照递回面板」这一件事，删除、列目录、灌库都不归它管", banned)
		}
	}
	if !strings.Contains(h, "wtTemplateExt") {
		t.Fatal("上传 handler 不再按那一枚扩展名判据收文件：什么都能传上来，节点那一格就永远读不动")
	}
	// 2026-10-20 改判后节点侧不再有任何按工作目录找文件的逻辑（连沙箱判定都不需要了）：
	// 模板只来自内嵌快照，节点文件里不许再出现「读一个 .docx 文件」或「沙箱包含性判定」的痕迹，
	// 否则就是有人把已撤掉的第二路从窗户爬回来。
	nodeSrc := readGo(t, "../loop/nodes/word_template.go")
	for _, banned := range []string{"ReadStyles(", "common.IsWithin(", "EvalSymlinks", "wtLocate", "wtWorkDir"} {
		if strings.Contains(nodeSrc, banned) {
			t.Fatalf("节点文件出现了 %q：按工作目录找文件那条老路已撤掉，它不许从任何一扇窗回来", banned)
		}
	}
}

// TestWordTemplateInjects 注入链：样式块必须真的递给下一次模型生成。
//
// 承重口径 1：只写 LastOutput 等于没注入——model 节点从不把 last_output 拼进上下文，
// 后果是画布上每一步都「正常」，而下游模型收到的提示词还在要求「照模板排版」。
// knowledge/plan/summarize 那批节点历史上踩的是同一个坑，所以这里两头都钉：
// Inject 与 SetLastOutput 各一次、且注入排在建产出之前（block 与 out 是同一次计算的产物）。
func TestWordTemplateInjects(t *testing.T) {
	exec := wtJsGoFuncBody(t, "../loop/nodes/word_template.go", "(e *WordTemplateExecutor) Execute")
	inj := strings.Index(exec, "ctx.Inject(block)")
	out := strings.Index(exec, "ctx.SetLastOutput(out)")
	if inj < 0 {
		t.Fatal("Execute 不再把样式块递给 ctx.Inject：下游模型收不到这份清单，而画布上每一步都「正常」（承重口径 1）")
	}
	if out < 0 {
		t.Fatal("Execute 不再写 LastOutput：节点执行明细那一屏就是空的，产出也没有可核对的那一份")
	}
	if inj > out {
		t.Fatal("注入排在建产出之后：block 变量被改成了后建的那一份时，模型拿到的清单与账面会分叉")
	}
	// 空表那一支也必须往模型那边递一句：否则提示词还在要求「照模板排版」，而上下文里一条样式都没有。
	if !strings.Contains(exec, "wtEmptyTemplateNotice") {
		t.Fatal("Execute 不再走零条告知分支：模型会凭空编一份样式表，而那比「这份模板确实没东西」坏得多")
	}
}

// TestWordTemplateCopyMatchesExecutor 面板那两段中文必须说中执行器的真实形状。
//
// 两条都是这一族历史上学到的失效形态（「文案很合理但已不成立」）：
//   - 「只砍尾巴、不重排」→ 重排就破坏了「被继承的在前」，整批发不出去；
//   - 「这一层做不到」的边界（pBdr/制表位/页面设置…）→ 不说清，模型就照自己的品味补一份模板里没有的东西。
//
// 白名单那一格 2026-10-20 退场后，原先「差一个字就是 0 条」「based_on/next 当场清掉」这两条判据
// 一并撤掉：没有白名单就不会出现「零条命中」，也不会出现「白名单把父样式切走」的悬空引用。
// 判据两侧都从盘上取，不在测试里手抄：Go 侧只认函数体里那句实际文案/实际操作，JS 侧只认那一块 hint。
func TestWordTemplateCopyMatchesExecutor(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	block := jsTypeBlock(t, al, "word-template")
	// 判据各自限定在**那一个函数体**里：全文 Contains 会让「这句只剩在另一处注释里」照旧绿。
	capBody := wtJsGoFuncBody(t, "../loop/nodes/word_template.go", "wtCap")

	// ① 上限只截不排：判据认那个三索引切片（保持底层数组顺序），排序调用一律算违规。
	if !reHas(capBody, `kept\[:max:max\]`) {
		t.Fatal("wtCap 不再是「只砍尾巴」的切片形状：一旦重排就破坏「被继承的在前」，整批发不出去")
	}
	if strings.Contains(capBody, "sort.Slice") {
		t.Fatal("wtCap 对注入清单动了排序：顺序由 wordproc 读侧唯一负责，两处排序必然漂移")
	}
	if !strings.Contains(block, "只砍尾巴、不重排") {
		t.Fatal("面板缺「只砍尾巴、不重排」那句：这一格的语义只有这一处出口")
	}
	// ② 这份清单的边界（发不出去的属性与不在里面的东西）：两侧必须点名同一批东西。
	inject := wtJsGoFuncBody(t, "../loop/nodes/word_template.go", "wtInjectBlock")
	for _, tok := range []string{"pBdr", "制表位", "页面设置", "页眉页脚", "目录"} {
		if !strings.Contains(inject, tok) {
			t.Fatalf("注入块不再点名 %q：模型收不到「这一层做不到」，会照自己的品味补一份模板里没有的东西", tok)
		}
		if !strings.Contains(block, tok) {
			t.Fatalf("面板缺 %q：用户在画布上读不到这一层的边界，只会以为交付件该有页眉页脚", tok)
		}
	}
}

// TestWordTemplateNodeKindRegistration 这一类在画布上的登记形状：进调色板名单、有配置 Tab、
// 但不进压缩入口名单（它是纯逻辑节点，一次模型都不调）。
//
// 三条各有独立失效长相：不在 AL_PALETTE 就点不出这颗节点；不在 AL_CONFIG_TAB_TYPES 就是
// 「有真旋钮却点开是空的」；进了 AL_COMPACT_TYPES 就是给一个字都不发给模型的节点挂一段压缩口径。
func TestWordTemplateNodeKindRegistration(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	typ := wtNodeTypeKey(t)
	if !wtHas(jsArrayStrings(t, al, "AL_PALETTE"), typ) {
		t.Fatal("word-template 不在 AL_PALETTE：画布上加不出这颗节点")
	}
	if !wtHas(jsArrayStrings(t, al, "AL_CONFIG_TAB_TYPES"), typ) {
		t.Fatal("word-template 不在 AL_CONFIG_TAB_TYPES：它有真旋钮，图标点开却什么都没有")
	}
	for _, ty := range jsArrayStrings(t, al, "AL_COMPACT_TYPES") {
		if ty == typ {
			t.Fatal("word-template 进了压缩入口名单：它不调模型，那一段压缩旋钮没有读取者（假旋钮）")
		}
	}
}

// wtNodeTypeKey 从 Go 常量读这一类的类型键（不在测试里手抄 'word-template'：
// 常量改了名而这里还写着旧串，上面三条判据就会一起指错东西）。
func wtNodeTypeKey(t *testing.T) string {
	t.Helper()
	return wtGoConstStr(t, "../loop/dao/entities.go", "LoopNodeWordTemplate")
}

// wtHas 判断清单里有没有这一项（与 eqSet 的「集合相等」互补：这里要的是单向存在，
// 因为 AL_PALETTE 的完整性由 static_contract_test.go 逐类钉过，本围栏只管这一类）。
func wtHas(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

// TestWordTemplateIfaceCodeRefsLive 接口声明那一格里声称的「代码出处」必须逐字对得上盘上的那一行。
//
// ifaceSpecs 是**按位置**与 ifaceTypeKeys 对齐的（声明里没有类型键），所以这一族的登记没有编译期
// 信号：漏登记只表现为「接口页签说没这一类」，而 codeRefs 漂行只表现为「按图去找实现，找不到」。
// 这里刻意不重抄一遍接口集合（那会长出第二份判据，正成本围栏一直在拆的那个形状），只钉两件事：
//   - 常量在 ifaceTypeKeys 里出现恰好一次（两次 = 名单里挂了两格，矩阵会多出一行）；
//   - 那一格的 codeRefs 每一处都落在它点名的那个符号所在的行上（行号漂一格就算死钉）。
func TestWordTemplateIfaceCodeRefsLive(t *testing.T) {
	src := readGo(t, "../loop/dao/node_iface.go")
	keys := regexp.MustCompile(`(?s)var ifaceTypeKeys = \[\]string\{(.*?)\n\}`).FindStringSubmatch(src)
	if keys == nil {
		t.Fatal("未定位到 ifaceTypeKeys（改名或换写法需同步本围栏）")
	}
	constName := "LoopNodeWordTemplate"
	if n := strings.Count(keys[1], constName); n != 1 {
		t.Fatalf("ifaceTypeKeys 里 %s 出现 %d 次（应为 1）：0 次是矩阵里没有这一类，2 次是名单里挂了两格", constName, n)
	}
	spec := regexp.MustCompile(`(?s)codeRefs: map\[string\]string\{[^}]*word_template\.go:[^}]*\}`).FindString(src)
	if spec == "" {
		t.Fatal("word-template 的 ifaceSpec 没有指向 word_template.go 的 codeRefs：那一格声称的出处无人核对")
	}
	impl := strings.Split(readGo(t, "../loop/nodes/word_template.go"), "\n")
	hits := 0
	for _, m := range regexp.MustCompile(`(src/internal/loop/nodes/word_template\.go):(\d+) ([\w(]+)`).FindAllStringSubmatch(spec, -1) {
		ln, err := strconv.Atoi(m[2])
		if err != nil {
			t.Fatalf("codeRefs 里的行号不是整数：%q", m[2])
		}
		if reason := checkCitation(repoRootOf(t), m[1], m[2]); reason != "" {
			t.Fatalf("codeRefs 是死钉 %s:%d（%s）—— 按图去找实现会扑空：%s", m[1], ln, m[3], reason)
		}
		// 钉到符号名：行号漂到别处（哪怕漂进同一个文件的另一个函数）时，上面那条还绿，这一条必须红。
		if ln-1 >= len(impl) || !strings.Contains(impl[ln-1], m[3]) {
			t.Fatalf("codeRefs 说 %s:%d 是 %s，而那一行没有这个名字：引用漂了", m[1], ln, m[3])
		}
		hits++
	}
	if hits < 4 {
		t.Fatalf("word-template 的 codeRefs 只认出 %d 处（出厂 4 处：正常与跳过两档各自的 Inject 与 SetLastOutput）：扫描已脱节", hits)
	}
}
